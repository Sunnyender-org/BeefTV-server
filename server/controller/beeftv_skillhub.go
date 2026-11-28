package controller

import (
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func hub(c *gin.Context) *service.SkillHub {
	h, e := service.GetSkillHub()
	if e != nil {
		hubFail(c, e)
		return nil
	}
	return h
}
func hubFail(c *gin.Context, e error) {
	status, reason, message := service.SkillHubHTTPError(e)
	if status >= 500 {
		common.SysLog("skillhub request failed")
	}
	c.AbortWithStatusJSON(status, gin.H{"success": false, "reason": reason, "message": message})
}
func hubOK(c *gin.Context, data any) { c.JSON(http.StatusOK, gin.H{"success": true, "data": data}) }
func hubBind(c *gin.Context, v any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	if e := common.DecodeJson(c.Request.Body, v); e != nil {
		c.AbortWithStatusJSON(400, gin.H{"success": false, "reason": "invalid_json", "message": "请求格式无效"})
		return false
	}
	return true
}
func SkillHubSession(c *gin.Context) {
	hubOK(c, gin.H{"userId": c.GetInt("id"), "username": c.GetString("username"), "displayName": c.GetString("display_name"), "isAdmin": c.GetString("skillhub_authentication") == "session" && c.GetInt("role") >= common.RoleAdminUser, "authentication": c.GetString("skillhub_authentication")})
}
func SkillHubAvailability(c *gin.Context) {
	enabled := service.SkillHubWritesEnabled()
	reason := ""
	if !enabled {
		reason = "skillhub_disabled"
	} else if h, err := service.GetSkillHub(); err != nil || h.Store == nil {
		enabled = false
		reason = "storage_unavailable"
	}
	hubOK(c, gin.H{"publishingEnabled": enabled, "reason": reason, "capabilities": service.SkillHubCapabilities()})
}
func SkillHubNotifications(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, err := h.Notifications(c.GetInt("id"))
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, v)
}
func SkillHubReadNotification(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	if err := h.ReadNotification(c.Param("id"), c.GetInt("id")); err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, gin.H{"read": true})
}
func SkillHubStartAuthorization(c *gin.Context) {
	var req struct {
		ClientName string `json:"clientName"`
	}
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.StartAuthorization(req.ClientName)
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubGetAuthorization(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Authorization(c.Param("userCode"))
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubApproveAuthorization(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	if e := h.ApproveAuthorization(c.Param("userCode"), c.GetInt("id")); e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, gin.H{"status": "approved"})
}
func SkillHubPollAuthorization(c *gin.Context) {
	var req struct {
		DeviceCode string `json:"deviceCode"`
	}
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.PollAuthorization(req.DeviceCode)
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubRevoke(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	if c.GetString("skillhub_authentication") != "publishing" {
		c.AbortWithStatusJSON(400, gin.H{"success": false, "reason": "publishing_token_required", "message": "请提供要撤销的投稿授权"})
		return
	}
	if e := h.Revoke(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")); e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, gin.H{"revoked": true})
}
func SkillHubCatalog(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	page, _ := strconv.Atoi(c.Query("page"))
	size, _ := strconv.Atoi(c.Query("pageSize"))
	v, e := h.Catalog(c.Query("q"), page, size)
	if e != nil {
		hubFail(c, e)
		return
	}
	c.Header("Cache-Control", "public, max-age=60")
	hubOK(c, v)
}
func SkillHubSkill(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Skill(c.Param("skillId"))
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubRelease(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Release(c.Param("skillId"), c.Param("releaseId"))
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubArchive(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	b, v, e := h.Archive(c.Request.Context(), c.Param("skillId"), c.Param("releaseId"))
	if e != nil {
		hubFail(c, e)
		return
	}
	c.Header("ETag", `"`+v.ArchiveSHA256+`"`)
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "beeftv-" + v.SkillID + "-" + v.VersionLabel + ".zip"}))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(200, "application/zip", b)
}
func SkillHubCreateDraft(c *gin.Context) {
	var m service.SkillHubMetadata
	if !hubBind(c, &m) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, replay, e := h.CreateDraft(c.GetInt("id"), m, c.GetHeader("Idempotency-Key"))
	if e != nil {
		hubFail(c, e)
		return
	}
	status := 201
	if replay {
		status = 200
	}
	c.JSON(status, gin.H{"success": true, "data": v})
}
func SkillHubDrafts(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Drafts(c.GetInt("id"), "", false)
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, gin.H{"items": v})
}
func SkillHubGetDraft(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Draft(c.Param("id"), c.GetInt("id"))
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubEditDraft(c *gin.Context) {
	var req struct {
		Revision int `json:"revision"`
		service.SkillHubMetadata
	}
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.EditDraft(c.Param("id"), c.GetInt("id"), req.Revision, req.SkillHubMetadata)
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubUpload(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.SkillHubMaxArchiveBytes+(1<<20))
	if e := c.Request.ParseMultipartForm(8 << 20); e != nil {
		c.AbortWithStatusJSON(413, gin.H{"success": false, "reason": "archive_too_large", "message": "ZIP过大或上传格式无效"})
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	revision, e := strconv.Atoi(c.PostForm("revision"))
	if e != nil {
		c.AbortWithStatusJSON(400, gin.H{"success": false, "reason": "invalid_revision", "message": "请提供稿件版本"})
		return
	}
	f, _, e := c.Request.FormFile("file")
	if e != nil {
		c.AbortWithStatusJSON(400, gin.H{"success": false, "reason": "file_required", "message": "请选择ZIP文件"})
		return
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, service.SkillHubMaxArchiveBytes+1))
	if e != nil {
		hubFail(c, e)
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Upload(c.Request.Context(), c.Param("id"), c.GetInt("id"), revision, b)
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubValidate(c *gin.Context) {
	var req struct {
		Revision int `json:"revision"`
	}
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Validate(c.Request.Context(), c.Param("id"), c.GetInt("id"), req.Revision)
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubPreview(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Draft(c.Param("id"), c.GetInt("id"))
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, gin.H{"submissionId": v.SubmissionID, "author": v.Author, "revision": v.Revision, "previewDigest": v.PreviewDigest, "files": v.Files, "metadata": v.Metadata, "warnings": v.Warnings})
}
func SkillHubSubmit(c *gin.Context) {
	var req struct {
		Revision      int    `json:"revision"`
		PreviewDigest string `json:"previewDigest"`
	}
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Submit(c.Request.Context(), c.Param("id"), c.GetInt("id"), req.Revision, req.PreviewDigest, c.GetHeader("Idempotency-Key"))
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubWithdraw(c *gin.Context) {
	var req struct {
		Revision int `json:"revision"`
	}
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Withdraw(c.Param("id"), c.GetInt("id"), req.Revision)
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
func SkillHubPrivateArchive(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	b, e := h.PrivateArchive(c.Request.Context(), c.Param("id"), c.GetInt("id"), false)
	if e != nil {
		hubFail(c, e)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="skill-draft.zip"`)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(200, "application/zip", b)
}
func SkillHubUnlist(c *gin.Context) {
	var req struct {
		Reason string `json:"reason"`
	}
	if !hubBind(c, &req) {
		return
	}
	h := hub(c)
	if h == nil {
		return
	}
	if e := h.Unlist(c.Param("skillId"), c.Param("releaseId"), req.Reason, c.GetInt("id")); e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, gin.H{"unlisted": true})
}

func SkillHubTrust(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	v, e := h.Trust()
	if e != nil {
		hubFail(c, e)
		return
	}
	hubOK(c, v)
}
