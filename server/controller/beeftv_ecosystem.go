package controller

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func serveEcosystemArchive(c *gin.Context, rc io.ReadCloser, view service.EcosystemSubmissionView, publicCache bool) {
	defer func() { _ = rc.Close() }()
	if publicCache {
		c.Header("Cache-Control", "public, max-age=300")
	} else {
		c.Header("Cache-Control", "no-store")
	}
	if view.ArchiveSHA256 != "" {
		etag := fmt.Sprintf(`"%s"`, view.ArchiveSHA256)
		c.Header("ETag", etag)
		if publicCache && strings.TrimSpace(c.GetHeader("If-None-Match")) == etag {
			c.Status(http.StatusNotModified)
			return
		}
	}
	fileName := service.EcosystemDownloadFilename(view)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fileName))
	if view.ArchiveBytes > 0 {
		c.DataFromReader(http.StatusOK, view.ArchiveBytes, "application/zip", rc, nil)
		return
	}
	c.Header("Content-Type", "application/zip")
	_, _ = io.Copy(c.Writer, rc)
}

func ecosystemListPublic(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		h := hub(c)
		if h == nil {
			return
		}
		page, _ := strconv.Atoi(c.Query("page"))
		size, _ := strconv.Atoi(c.Query("pageSize"))
		res, err := h.ListApprovedEcosystemItems(kind, c.Query("q"), page, size)
		if err != nil {
			c.Header("Cache-Control", "no-store")
			hubFail(c, err)
			return
		}
		c.Header("Cache-Control", "public, max-age=60")
		hubOK(c, res)
	}
}

func ecosystemDownloadPublic(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		h := hub(c)
		if h == nil {
			return
		}
		rc, view, err := h.OpenApprovedEcosystemArchive(c.Request.Context(), kind, c.Param("id"))
		if err != nil {
			hubFail(c, err)
			return
		}
		serveEcosystemArchive(c, rc, view, true)
	}
}

func EcosystemListPlugins(c *gin.Context)      { ecosystemListPublic(service.EcosystemKindPlugin)(c) }
func EcosystemDownloadPlugin(c *gin.Context)   { ecosystemDownloadPublic(service.EcosystemKindPlugin)(c) }
func EcosystemListShowcases(c *gin.Context)    { ecosystemListPublic(service.EcosystemKindShowcase)(c) }
func EcosystemDownloadShowcase(c *gin.Context) { ecosystemDownloadPublic(service.EcosystemKindShowcase)(c) }

func EcosystemCreateSubmission(c *gin.Context) {
	var req service.EcosystemDraftInput
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, err := h.CreateEcosystemDraft(c.GetInt("id"), req)
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, v)
}

func EcosystemListSubmissions(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	items, err := h.ListUserEcosystemSubmissions(c.GetInt("id"), c.Query("kind"))
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, gin.H{"items": items})
}

func EcosystemGetSubmission(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, err := h.GetUserEcosystemSubmission(c.Param("id"), c.GetInt("id"))
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, v)
}

func EcosystemUploadSubmission(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	id := c.Param("id")
	ownerID := c.GetInt("id")
	kind, err := h.EcosystemUploadPreflight(id, ownerID)
	if err != nil {
		hubFail(c, err)
		return
	}
	maxBytes := service.EcosystemUploadLimit(kind)
	if maxBytes <= 0 {
		maxBytes = service.EcosystemMaxPluginArchiveBytes
	}
	var raw []byte
	ct := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes+(1<<20))
		if pErr := c.Request.ParseMultipartForm(8 << 20); pErr != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(pErr, &maxBytesErr) {
				c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "reason": "archive_too_large", "message": fmt.Sprintf("压缩包不能超过 %d MiB", maxBytes>>20)})
				return
			}
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "reason": "file_required", "message": "请以 multipart 字段 file 上传 ZIP 压缩包"})
			return
		}
		if c.Request.MultipartForm != nil {
			defer func() { _ = c.Request.MultipartForm.RemoveAll() }()
		}
		fileHeader, fErr := c.FormFile("file")
		if fErr != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "reason": "file_required", "message": "请以 multipart 字段 file 上传 ZIP 压缩包"})
			return
		}
		f, openErr := fileHeader.Open()
		if openErr != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "reason": "file_unreadable", "message": "无法读取上传文件"})
			return
		}
		defer func() { _ = f.Close() }()
		raw, err = io.ReadAll(io.LimitReader(f, maxBytes+1))
	} else {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes+1)
		raw, err = io.ReadAll(io.LimitReader(c.Request.Body, maxBytes+1))
	}
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "reason": "archive_too_large", "message": fmt.Sprintf("压缩包不能超过 %d MiB", maxBytes>>20)})
			return
		}
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "reason": "file_unreadable", "message": "读取上传内容失败"})
		return
	}
	if int64(len(raw)) > maxBytes {
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "reason": "archive_too_large", "message": fmt.Sprintf("压缩包不能超过 %d MiB", maxBytes>>20)})
		return
	}
	v, err := h.UploadEcosystemArchive(c.Request.Context(), id, ownerID, raw)
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, v)
}

func EcosystemSubmitSubmission(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, err := h.SubmitEcosystemSubmission(c.Param("id"), c.GetInt("id"))
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, v)
}

func EcosystemWithdrawSubmission(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, err := h.WithdrawEcosystemSubmission(c.Param("id"), c.GetInt("id"))
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, v)
}

func EcosystemAdminListSubmissions(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	items, err := h.AdminListEcosystemSubmissions(c.Query("status"), c.Query("kind"))
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, gin.H{"items": items})
}

func EcosystemAdminDownloadArchive(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	rc, view, err := h.AdminOpenEcosystemArchive(c.Request.Context(), c.Param("id"))
	if err != nil {
		hubFail(c, err)
		return
	}
	serveEcosystemArchive(c, rc, view, false)
}

func EcosystemAdminReviewSubmission(c *gin.Context) {
	var req service.EcosystemReviewInput
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, err := h.AdminReviewEcosystemSubmission(c.Param("id"), c.GetInt("id"), req)
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, v)
}

func EcosystemAdminUnlistSubmission(c *gin.Context) {
	var req service.EcosystemUnlistInput
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, err := h.AdminUnlistEcosystemSubmission(c.Param("id"), c.GetInt("id"), req)
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, v)
}
