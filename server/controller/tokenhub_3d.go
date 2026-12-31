package controller

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	tokenHub3DMaxArtifactBytes int64 = 128 << 20
	tokenHub3DDownloadTimeout        = 180 * time.Second
)

func TokenHub3DCapabilities(c *gin.Context) {
	if service.ResolveSiteContext(c.Request.Host).Market != model.WalletMarketEnterprise {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "not_found", "message": "3D capabilities are only available on the enterprise API."}})
		return
	}
	models := ratio_setting.AllHy3DModels()
	seed3dModels := ratio_setting.AllArkSeed3DModels()
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, gin.H{
		"supported_models":  models,
		"seed3d_models":     seed3dModels,
		"credit_price_cny":  ratio_setting.Hy3DCreditPriceCNY,
		"token_price_cny_k": ratio_setting.ArkSeed3DTokenPricePerKCNY,
		"generate_types":    []string{"Normal", "Geometry"},
		"geometry_quality":  []string{"low", "medium", "high", "xhigh", "ultra"},
		"output_formats":    []string{"glb", "obj", "fbx", "stl", "usd", "usdz", "3mf", "zip", "preview"},
		"tex_res":           []string{"2k", "4k", "8k"},
		"polygon_types":     []string{"triangle", "quadrilateral"},
		"face_count":        gin.H{"min": 1000, "max": 2000000},
		"multi_view_types":  []string{"front", "left", "right", "back", "top", "bottom", "left_back", "right_back"},
		"billing":           "credit_cny",
		"billing_summary":   "混元 3D 按实际积分结算（1 积分 = ¥0.12）；豆包 Seed3D 3.0 按实际几何与贴图 Token 结算（¥0.08 / 千 Token，即 ¥80 / 百万 Token），提交预留上限并在完成后退回差额",
	})
}

func ownedTokenHub3DTask(c *gin.Context) *model.Task {
	caller := service.MediaTaskCallerFromContext(c)
	task, exists, err := service.GetOwnedTaskForCaller(caller, c.Param("task_id"))
	if err != nil || !exists || !constant.Is3DTaskPlatform(task.Platform) || task.ResultHidden() || !model.TaskMatchesEnterpriseBoundary(task, service.ResolveSiteContext(c.Request.Host).Market) || (caller.ModelLimited && !caller.AllowedModels[task.Properties.OriginModelName]) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "task_not_found", "message": "3D generation task not found."}})
		return nil
	}
	c.Header("Cache-Control", "private, no-store")
	return task
}

func GetTokenHub3DTask(c *gin.Context) {
	if task := ownedTokenHub3DTask(c); task != nil {
		c.JSON(http.StatusOK, service.TokenHub3DReceipt(task))
	}
}

func TokenHub3DContent(c *gin.Context) {
	task := ownedTokenHub3DTask(c)
	if task == nil {
		return
	}
	writeTokenHub3DContent(c, task)
}

func writeTokenHub3DContent(c *gin.Context, task *model.Task) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	if task.Status != model.TaskStatusSuccess {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "3d_not_ready", "message": "The 3D model is not ready."}})
		return
	}
	targetURL, resolvedFormat, err := service.ResolveTokenHub3DUpstreamContentURL(task, c.Query("format"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "artifact_not_found", "message": err.Error()}})
		return
	}
	downloadCtx, cancel := context.WithTimeout(c.Request.Context(), tokenHub3DDownloadTimeout)
	defer cancel()
	resp, err := service.OpenProtectedTokenHub3DContent(downloadCtx, targetURL)
	if err != nil || resp == nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "3d_delivery_unavailable", "message": "Failed to fetch 3D artifact."}})
		return
	}
	defer resp.Body.Close()
	writeTokenHub3DContentFromResponse(c, task, resolvedFormat, targetURL, resp, tokenHub3DMaxArtifactBytes)
}

func writeTokenHub3DContentFromResponse(c *gin.Context, task *model.Task, resolvedFormat, targetURL string, resp *http.Response, maxBytes int64) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "3d_delivery_unavailable", "message": fmt.Sprintf("Upstream artifact returned %d.", resp.StatusCode)}})
		return
	}
	if resp.ContentLength > maxBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{"code": "artifact_too_large", "message": "3D artifact exceeds 128 MB limit."}})
		return
	}
	rawCT := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	isZipURL := false
	if u, parseErr := url.Parse(strings.TrimSpace(targetURL)); parseErr == nil {
		isZipURL = strings.HasSuffix(strings.ToLower(u.Path), ".zip")
	}
	// Only auto-extract self-contained single-file mesh formats from Seed3D ZIP
	// archives. Multi-file formats (obj, fbx, usd) carry sidecar .mtl/textures
	// inside the ZIP, so serving the intact .zip archive preserves all assets.
	canExtractSingleMesh := resolvedFormat == "glb" || resolvedFormat == "stl" || resolvedFormat == "3mf" || resolvedFormat == "usdz"
	needsZipExtract := task != nil && task.Platform == constant.TaskPlatformArkSeed3D && canExtractSingleMesh &&
		(isZipURL || rawCT == "application/zip" || rawCT == "application/x-zip-compressed" || rawCT == "application/octet-stream" || rawCT == "")

	var src io.Reader = resp.Body
	contentLength := resp.ContentLength
	if contentLength < 0 || needsZipExtract {
		// Spool before committing 200 so an oversize mesh returns 413 instead of a
		// silently truncated 200, and so Seed3D ZIP archives can be safely unpacked
		// and CRC-verified before writing response headers.
		tmp, err := os.CreateTemp("", "beeftv-3d-*")
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "3d_delivery_unavailable", "message": "Failed to buffer 3D artifact."}})
			return
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		written, copyErr := io.Copy(tmp, io.LimitReader(resp.Body, maxBytes+1))
		if copyErr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "3d_delivery_unavailable", "message": "Failed reading 3D artifact from upstream."}})
			return
		}
		if written > maxBytes {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{"code": "artifact_too_large", "message": "3D artifact exceeds 128 MB limit."}})
			return
		}
		if _, seekErr := tmp.Seek(0, io.SeekStart); seekErr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "3d_delivery_unavailable", "message": "Failed preparing 3D artifact."}})
			return
		}
		if needsZipExtract && looksLikeZipFile(tmp) {
			extractedFile, extLen, extStatus, extCode, extErr := extractMeshFromSeed3DZip(tmp, written, resolvedFormat, maxBytes)
			if extErr != nil {
				c.JSON(extStatus, gin.H{"error": gin.H{"code": extCode, "message": extErr.Error()}})
				return
			}
			if extractedFile != nil {
				defer os.Remove(extractedFile.Name())
				defer extractedFile.Close()
				src = extractedFile
				contentLength = extLen
				isZipURL = false
				rawCT = ""
			} else {
				// Direct USDZ container (itself a ZIP without nested .usdz): serve intact.
				if _, seekErr := tmp.Seek(0, io.SeekStart); seekErr != nil {
					c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "3d_delivery_unavailable", "message": "Failed preparing 3D artifact."}})
					return
				}
				contentLength = written
				src = tmp
			}
		} else {
			if _, seekErr := tmp.Seek(0, io.SeekStart); seekErr != nil {
				c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "3d_delivery_unavailable", "message": "Failed preparing 3D artifact."}})
				return
			}
			contentLength = written
			src = tmp
		}
	}
	contentType := "application/octet-stream"
	isZipPayload := isZipURL || rawCT == "application/zip" || rawCT == "application/x-zip-compressed"
	switch resolvedFormat {
	case "glb":
		contentType = "model/gltf-binary"
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.glb"`, task.TaskID))
	case "obj":
		if isZipPayload {
			contentType = "application/zip"
			c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-obj.zip"`, task.TaskID))
		} else {
			contentType = "text/plain; charset=utf-8"
			c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.obj"`, task.TaskID))
		}
	case "mtl":
		contentType = "text/plain; charset=utf-8"
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.mtl"`, task.TaskID))
	case "zip":
		contentType = "application/zip"
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.zip"`, task.TaskID))
	case "fbx":
		if isZipPayload {
			contentType = "application/zip"
			c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-fbx.zip"`, task.TaskID))
		} else {
			contentType = "application/octet-stream"
			c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.fbx"`, task.TaskID))
		}
	case "stl":
		contentType = "model/stl"
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.stl"`, task.TaskID))
	case "3mf":
		contentType = "model/3mf"
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.3mf"`, task.TaskID))
	case "usd":
		if isZipPayload {
			contentType = "application/zip"
			c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-usd.zip"`, task.TaskID))
		} else {
			contentType = "application/octet-stream"
			c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.usd"`, task.TaskID))
		}
	case "usdz":
		contentType = "model/vnd.usdz+zip"
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.usdz"`, task.TaskID))
	case "preview":
		switch rawCT {
		case "image/png", "image/jpeg", "image/webp":
			contentType = rawCT
		default:
			contentType = "image/png"
		}
	}
	c.Header("Content-Type", contentType)
	if contentLength >= 0 {
		c.Header("Content-Length", fmt.Sprintf("%d", contentLength))
	}
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(tokenHub3DDownloadTimeout))
	c.Status(http.StatusOK)
	if _, err := io.Copy(c.Writer, src); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed streaming 3D artifact for %s: %v", task.TaskID, err))
	}
}

func looksLikeZipFile(f *os.File) bool {
	if f == nil {
		return false
	}
	var magic [4]byte
	n, err := f.ReadAt(magic[:], 0)
	if err != nil || n < 4 {
		return false
	}
	return bytes.Equal(magic[:], []byte{'P', 'K', 0x03, 0x04})
}

// extractMeshFromSeed3DZip decompresses the target single-file mesh from a Seed3D
// ZIP into a temporary file, enforcing actual decompressed byte limits (preventing
// zip-bomb/lying-header truncation) and verifying CRC32 before HTTP 200 is sent.
// For wantFormat=="usdz", if the ZIP has no nested .usdz entry (meaning the file
// itself is already a USDZ archive), it returns (nil, 0, 0, "", nil) so the caller
// streams the original archive directly.
func extractMeshFromSeed3DZip(f *os.File, zipSize int64, wantFormat string, maxBytes int64) (*os.File, int64, int, string, error) {
	zr, err := zip.NewReader(f, zipSize)
	if err != nil {
		return nil, 0, http.StatusBadGateway, "3d_delivery_unavailable", fmt.Errorf("Failed reading 3D zip archive.")
	}
	wantFmt := strings.ToLower(strings.TrimSpace(wantFormat))
	wantExt := "." + wantFmt
	var chosen *zip.File
	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() || !entry.Mode().IsRegular() {
			continue
		}
		cleanName := path.Clean("/" + strings.ReplaceAll(entry.Name, "\\", "/"))
		if strings.Contains(cleanName, "/__MACOSX/") || strings.HasPrefix(path.Base(cleanName), "._") {
			continue
		}
		if strings.EqualFold(path.Ext(cleanName), wantExt) {
			chosen = entry
			break
		}
	}
	if chosen == nil {
		if wantFmt == "usdz" {
			return nil, 0, 0, "", nil
		}
		return nil, 0, http.StatusBadGateway, "3d_delivery_unavailable", fmt.Errorf("3D archive does not contain a %s file.", wantExt)
	}
	rc, err := chosen.Open()
	if err != nil {
		return nil, 0, http.StatusBadGateway, "3d_delivery_unavailable", fmt.Errorf("Failed opening extracted 3D artifact.")
	}
	outTmp, err := os.CreateTemp("", "beeftv-3d-extract-*")
	if err != nil {
		_ = rc.Close()
		return nil, 0, http.StatusBadGateway, "3d_delivery_unavailable", fmt.Errorf("Failed buffering extracted 3D artifact.")
	}
	written, copyErr := io.Copy(outTmp, io.LimitReader(rc, maxBytes+1))
	closeErr := rc.Close()
	if written > maxBytes {
		_ = outTmp.Close()
		_ = os.Remove(outTmp.Name())
		return nil, 0, http.StatusRequestEntityTooLarge, "artifact_too_large", fmt.Errorf("Extracted 3D artifact exceeds 128 MB limit.")
	}
	if copyErr != nil || closeErr != nil {
		_ = outTmp.Close()
		_ = os.Remove(outTmp.Name())
		return nil, 0, http.StatusBadGateway, "3d_delivery_unavailable", fmt.Errorf("Extracted 3D artifact is corrupted.")
	}
	if _, seekErr := outTmp.Seek(0, io.SeekStart); seekErr != nil {
		_ = outTmp.Close()
		_ = os.Remove(outTmp.Name())
		return nil, 0, http.StatusBadGateway, "3d_delivery_unavailable", fmt.Errorf("Failed preparing extracted 3D artifact.")
	}
	return outTmp, written, http.StatusOK, "", nil
}
