package middleware

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func uploadGuardMsg(c *gin.Context, zh, en string) string {
	if i18n.GetLangFromContext(c) == i18n.LangEn {
		return en
	}
	return zh
}

// MediaReferenceUploadEligibility gates presigned reference-media upload
// creation/completion/resume behind a positive wallet balance so zero-balance
// accounts cannot use object storage without compute eligibility. Admin users
// bypass the balance check for operational testing.
func MediaReferenceUploadEligibility() gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := c.GetInt("id")
		tokenID := c.GetInt("token_id")
		if userID <= 0 || tokenID <= 0 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": gin.H{
					"message": uploadGuardMsg(c, "请使用有效的 API 密钥", "Please use a valid API key"),
					"type":    "authentication_error",
					"code":    "authentication_error",
				},
			})
			return
		}
		if c.GetInt("role") >= common.RoleAdminUser {
			c.Next()
			return
		}
		if common.GetContextKeyInt(c, constant.ContextKeyUserQuota) <= 0 {
			c.Header("Cache-Control", "no-store")
			message := uploadGuardMsg(c, "账户余额不足，请充值后再上传参考素材", "Insufficient account balance. Please top up before uploading reference assets.")
			if common.GetContextKeyInt(c, constant.ContextKeyTeamId) > 0 {
				message = uploadGuardMsg(c, "当前团队共享余额不足或已达到个人团队消费限额，请联系团队管理员或切回个人空间", "Team shared balance is insufficient or your team spend limit has been reached. Please contact your team admin or switch to your personal space.")
			}
			c.AbortWithStatusJSON(http.StatusPaymentRequired, gin.H{
				"error": gin.H{
					"message": message,
					"type":    "insufficient_quota",
					"code":    string(types.ErrorCodeInsufficientUserQuota),
				},
			})
			return
		}
		c.Next()
	}
}

func skipPrivateMediaReferenceResolution(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return true
	}
	switch c.Request.Method {
	case http.MethodGet, http.MethodHead, http.MethodDelete, http.MethodOptions:
		return true
	}
	// Raw binary audio upload routes never accept private reference URLs;
	// skip them to preserve streaming and avoid unnecessary buffering.
	switch c.Request.URL.Path {
	case "/v1/audio/transcriptions", "/v1/audio/translations":
		return true
	}
	return false
}

// resolvePrivateMediaReferencesInRequest expands gateway-issued private
// reference URLs (/v1/media/refs/<token>) inside authenticated POST/PUT/PATCH
// payloads into fresh short-lived COS/R2 signed GET URLs for internal upstream
// dispatch. Fast-paths when no reference marker is present.
func resolvePrivateMediaReferencesInRequest(c *gin.Context) bool {
	if skipPrivateMediaReferenceResolution(c) {
		return true
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		status := http.StatusBadRequest
		code := "invalid_request_body"
		msg := uploadGuardMsg(c, "请求体读取失败，请重试", "Failed to read request body. Please try again.")
		if common.IsRequestBodyTooLargeError(err) {
			status = http.StatusRequestEntityTooLarge
			code = "request_body_too_large"
			msg = err.Error()
		}
		if c.GetString(service.MediaTaskRefContextKey) != "" {
			mediaTaskIngressError(c, status, code, msg)
		} else {
			abortWithOpenAIInvalidRequestMessage(c, status, msg, types.ErrorCode(code))
		}
		return false
	}
	body, err := storage.Bytes()
	if err != nil {
		msg := uploadGuardMsg(c, "请求体读取失败，请重试", "Failed to read request body. Please try again.")
		if c.GetString(service.MediaTaskRefContextKey) != "" {
			mediaTaskIngressError(c, http.StatusBadRequest, "invalid_request_body", msg)
		} else {
			abortWithOpenAIInvalidRequestMessage(c, http.StatusBadRequest, msg, types.ErrorCode("invalid_request_body"))
		}
		return false
	}
	if _, seekErr := storage.Seek(0, io.SeekStart); seekErr == nil {
		c.Request.Body = io.NopCloser(storage)
	}
	if !service.MightContainPrivateMediaReference(body) {
		return true
	}
	callerUserID := c.GetInt("id")
	contentType := strings.TrimSpace(c.GetHeader("Content-Type"))
	var (
		rewritten      []byte
		newContentType string
		changed        bool
		resolveErr     error
	)
	if strings.HasPrefix(strings.ToLower(contentType), "multipart/") {
		newContentType, rewritten, changed, resolveErr = service.ResolvePrivateMediaReferencesInMultipart(c.Request.Context(), callerUserID, contentType, body)
	} else {
		rewritten, changed, resolveErr = service.ResolvePrivateMediaReferencesInJSON(c.Request.Context(), callerUserID, body)
	}
	if resolveErr != nil {
		status, code, message := service.PrivateMediaReferenceErrorStatus(resolveErr)
		if errors.Is(resolveErr, service.ErrPrivateMediaReferenceOwner) {
			message = uploadGuardMsg(c, message, "This reference asset does not belong to the current account. Please upload it again.")
		} else if errors.Is(resolveErr, service.ErrPrivateMediaReferenceInvalid) {
			message = uploadGuardMsg(c, message, "This reference asset link is invalid or expired. Please upload it again.")
		} else {
			message = uploadGuardMsg(c, message, "Unable to read the reference asset right now. Please try again later.")
		}
		if c.GetString(service.MediaTaskRefContextKey) != "" {
			if status >= http.StatusInternalServerError {
				// Release durable task claim on transient 5xx signing failures so the
				// client's task_ref is never permanently burned before upstream dispatch.
				c.Set(service.VideoSubmissionReleaseClaimKey, true)
			}
			mediaTaskIngressError(c, status, code, message)
		} else {
			abortWithOpenAIInvalidRequestMessage(c, status, message, types.ErrorCode(code))
		}
		return false
	}
	if !changed {
		return true
	}
	common.CleanupBodyStorage(c)
	c.Set(common.KeyRequestBody, nil)
	c.Request.Body = io.NopCloser(bytes.NewReader(rewritten))
	c.Request.ContentLength = int64(len(rewritten))
	if newContentType != "" {
		c.Request.Header.Set("Content-Type", newContentType)
		c.Set("_original_multipart_ct", newContentType)
		c.Request.MultipartForm = nil
		c.Request.PostForm = nil
	}
	return true
}

func shouldCountReferenceUploadUsageActivity(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost {
		return false
	}
	path := c.Request.URL.Path
	switch path {
	case "/v1/embeddings", "/v1/rerank", "/v1/moderations", "/v1/responses/compact", "/responses/compact":
		return false
	}
	if strings.HasSuffix(path, "/estimate") ||
		strings.HasSuffix(path, "/fetch") ||
		strings.HasSuffix(path, "/count_tokens") ||
		strings.HasSuffix(path, "/list-by-condition") {
		return false
	}
	return true
}

func recordReferenceUploadUsageActivityFromContext(c *gin.Context) {
	userID := c.GetInt("id")
	if userID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
	defer cancel()
	service.RecordReferenceUploadUsageActivity(ctx, userID)
}
