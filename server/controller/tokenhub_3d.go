package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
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
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, gin.H{
		"supported_models": models,
		"credit_price_cny": ratio_setting.Hy3DCreditPriceCNY,
		"generate_types":   []string{"Normal", "Geometry"},
		"output_formats":   []string{"glb", "obj", "fbx", "stl", "usdz", "preview"},
		"tex_res":          []string{"2k", "4k", "8k"},
		"polygon_types":    []string{"triangle", "quadrilateral"},
		"face_count":       gin.H{"min": 1000, "max": 2000000},
		"multi_view_types": []string{"front", "left", "right", "back", "top", "bottom", "left_back", "right_back"},
		"billing":          "credit_cny",
		"billing_summary":  "按混元 3D 官方实际消耗积分结算（1 积分 = ¥0.12），多扣预留退回",
	})
}

func ownedTokenHub3DTask(c *gin.Context) *model.Task {
	caller := service.MediaTaskCallerFromContext(c)
	task, exists, err := service.GetOwnedTaskForCaller(caller, c.Param("task_id"))
	if err != nil || !exists || task.Platform != constant.TaskPlatformTokenHub3D || task.ResultHidden() || !model.TaskMatchesEnterpriseBoundary(task, service.ResolveSiteContext(c.Request.Host).Market) || (caller.ModelLimited && !caller.AllowedModels[task.Properties.OriginModelName]) {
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
	var src io.Reader = resp.Body
	contentLength := resp.ContentLength
	if contentLength < 0 {
		// Chunked or unknown-length upstream response: spool before committing 200
		// so an oversize mesh returns 413 instead of a silently truncated 200.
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
		contentLength = written
		src = tmp
	}
	rawCT := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	isZipURL := false
	if u, parseErr := url.Parse(strings.TrimSpace(targetURL)); parseErr == nil {
		isZipURL = strings.HasSuffix(strings.ToLower(u.Path), ".zip")
	}
	contentType := "application/octet-stream"
	switch resolvedFormat {
	case "glb":
		contentType = "model/gltf-binary"
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.glb"`, task.TaskID))
	case "obj":
		if isZipURL || rawCT == "application/zip" || rawCT == "application/x-zip-compressed" {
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
		contentType = "application/octet-stream"
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.fbx"`, task.TaskID))
	case "stl":
		contentType = "model/stl"
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.stl"`, task.TaskID))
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
