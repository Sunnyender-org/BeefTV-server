package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type videoReferenceAPIError struct {
	Error videoReferenceAPIErrorBody `json:"error"`
}

type videoReferenceAPIErrorBody struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code,omitempty"`
}

func CreateVideoReferenceUpload(c *gin.Context) {
	userID, tokenID, ok := videoReferenceCaller(c)
	if !ok {
		writeVideoReferenceUploadError(c, http.StatusUnauthorized, "authentication_error", "authentication_error", "请使用有效的 API 密钥")
		return
	}
	var req service.VideoReferenceUploadRequest
	if err := readVideoReferenceUploadJSON(c, &req); err != nil {
		writeVideoReferenceUploadError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "请检查文件类型、大小和校验后再上传")
		return
	}
	if err := service.ValidateVideoReferenceUploadRequest(req); err != nil {
		status, code, message := service.VideoReferenceUploadErrorStatus(err)
		writeVideoReferenceUploadError(c, status, code, code, message)
		return
	}
	reserved := false
	if c.GetInt("role") < common.RoleAdminUser {
		allowed, snap := service.TryReserveReferenceUploadUsage(c.Request.Context(), userID, req.Bytes)
		if !allowed {
			retryAfter := snap.WindowSeconds
			if retryAfter < 60 {
				retryAfter = 60
			} else if retryAfter > 3600 {
				retryAfter = 3600
			}
			c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
			common.SysLog(fmt.Sprintf("media reference upload usage guard blocked user=%d uploads=%d/%d bytes=%d/%d generations=%d", userID, snap.Uploads, snap.AllowedFiles, snap.Bytes, snap.AllowedBytes, snap.Generations))
			writeVideoReferenceUploadError(c, http.StatusTooManyRequests, "rate_limit_error", "upload_without_usage_limit", "近期上传参考素材较多但未发起生成任务，请先使用已上传素材或稍后再试")
			return
		}
		reserved = true
	}
	session, err := service.CreateVideoReferenceUpload(c.Request.Context(), userID, tokenID, req)
	if err != nil {
		if reserved {
			service.ReleaseReferenceUploadUsage(c.Request.Context(), userID, req.Bytes)
		}
		status, code, message := service.VideoReferenceUploadErrorStatus(err)
		writeVideoReferenceUploadError(c, status, code, code, message)
		return
	}
	c.JSON(http.StatusOK, session)
}

func CompleteVideoReferenceUpload(c *gin.Context) {
	userID, tokenID, ok := videoReferenceCaller(c)
	if !ok {
		writeVideoReferenceUploadError(c, http.StatusUnauthorized, "authentication_error", "authentication_error", "请使用有效的 API 密钥")
		return
	}
	var req service.VideoReferenceCompleteRequest
	if err := readVideoReferenceUploadJSON(c, &req); err != nil {
		writeVideoReferenceUploadError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "请检查文件类型、大小和校验后再上传")
		return
	}
	ctx := c.Request.Context()
	if host := strings.TrimSpace(c.Request.Host); host != "" {
		origin := strings.TrimRight(service.ResolveSiteContext(host).PublicOrigin, "/")
		ctx = service.WithMediaReferencePublicOrigin(ctx, origin)
	}
	result, err := service.CompleteVideoReferenceUpload(ctx, userID, tokenID, req.Ticket)
	if err != nil {
		status, code, message := service.VideoReferenceUploadErrorStatus(err)
		writeVideoReferenceUploadError(c, status, code, code, message)
		return
	}
	c.JSON(http.StatusOK, result)
}

func CreateVideoReferenceFromSyncBlob(c *gin.Context) {
	userID, tokenID, ok := videoReferenceCaller(c)
	if !ok {
		writeVideoReferenceUploadError(c, http.StatusUnauthorized, "authentication_error", "authentication_error", "请使用有效的 API 密钥")
		return
	}
	teamPublicID, teamErr := parseCloudSyncTeamID(c)
	if teamErr != nil {
		writeVideoReferenceUploadError(c, teamErr.HTTPStatus, videoReferenceErrorType(teamErr.HTTPStatus), teamErr.Code, teamErr.Message)
		return
	}
	var req service.VideoReferenceFromSyncBlobRequest
	if err := readVideoReferenceUploadJSON(c, &req); err != nil {
		writeVideoReferenceUploadError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "请检查文件类型、大小和校验后再上传")
		return
	}
	if err := service.ValidateVideoReferenceFromSyncBlobRequest(req); err != nil {
		status, code, message := service.VideoReferenceUploadErrorStatus(err)
		writeVideoReferenceUploadError(c, status, videoReferenceErrorType(status), code, message)
		return
	}
	reserved := false
	if c.GetInt("role") < common.RoleAdminUser {
		allowed, snap := service.TryReserveReferenceUploadUsage(c.Request.Context(), userID, req.Bytes)
		if !allowed {
			retryAfter := snap.WindowSeconds
			if retryAfter < 60 {
				retryAfter = 60
			} else if retryAfter > 3600 {
				retryAfter = 3600
			}
			c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
			common.SysLog(fmt.Sprintf("media reference upload usage guard blocked user=%d uploads=%d/%d bytes=%d/%d generations=%d", userID, snap.Uploads, snap.AllowedFiles, snap.Bytes, snap.AllowedBytes, snap.Generations))
			writeVideoReferenceUploadError(c, http.StatusTooManyRequests, "rate_limit_error", "upload_without_usage_limit", "近期上传参考素材较多但未发起生成任务，请先使用已上传素材或稍后再试")
			return
		}
		reserved = true
	}
	ctx := c.Request.Context()
	if host := strings.TrimSpace(c.Request.Host); host != "" {
		origin := strings.TrimRight(service.ResolveSiteContext(host).PublicOrigin, "/")
		ctx = service.WithMediaReferencePublicOrigin(ctx, origin)
	}
	result, err := service.CreateVideoReferenceFromSyncBlob(ctx, userID, tokenID, teamPublicID, req)
	if err != nil {
		if reserved {
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
			service.ReleaseReferenceUploadUsage(releaseCtx, userID, req.Bytes)
			cancel()
		}
		status, code, message := service.VideoReferenceUploadErrorStatus(err)
		writeVideoReferenceUploadError(c, status, videoReferenceErrorType(status), code, message)
		return
	}
	c.JSON(http.StatusOK, result)
}

func videoReferenceErrorType(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "authentication_error"
	case status == http.StatusPaymentRequired:
		return "insufficient_quota_error"
	case status == http.StatusForbidden:
		return "permission_error"
	case status == http.StatusNotFound:
		return "not_found_error"
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status == http.StatusServiceUnavailable:
		return "video_reference_upload_unavailable"
	case status >= http.StatusInternalServerError:
		return "server_error"
	default:
		return "invalid_request_error"
	}
}

// RejectPublicMediaReference blocks direct public downloads of gateway-private
// reference handles minted by /v1/media/uploads/complete.
func RejectPublicMediaReference(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	writeVideoReferenceUploadError(c, http.StatusForbidden, "permission_error", "media_reference_private", "该参考素材链接仅限 BeefTV 算力接口内部调用，不支持公网直接下载")
}

func videoReferenceCaller(c *gin.Context) (int, int, bool) {
	userID := c.GetInt("id")
	tokenID := c.GetInt("token_id")
	return userID, tokenID, userID > 0 && tokenID > 0
}

func ResumeVideoReferenceUpload(c *gin.Context) { resumeVideoReferenceUpload(c, false) }
func AbortVideoReferenceUpload(c *gin.Context)  { resumeVideoReferenceUpload(c, true) }

func resumeVideoReferenceUpload(c *gin.Context, abort bool) {
	userID, tokenID, ok := videoReferenceCaller(c)
	if !ok {
		writeVideoReferenceUploadError(c, http.StatusUnauthorized, "authentication_error", "authentication_error", "请使用有效的 API 密钥")
		return
	}
	var req service.VideoReferenceCompleteRequest
	if err := readVideoReferenceUploadJSON(c, &req); err != nil {
		writeVideoReferenceUploadError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "请检查上传请求后重试")
		return
	}
	result, err := service.ResumeVideoReferenceUpload(c.Request.Context(), userID, tokenID, req.Ticket, abort)
	if err != nil {
		status, code, message := service.VideoReferenceUploadErrorStatus(err)
		writeVideoReferenceUploadError(c, status, code, code, message)
		return
	}
	c.JSON(http.StatusOK, result)
}

func readVideoReferenceUploadJSON(c *gin.Context, dest any) error {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, service.VideoReferenceMaxJSONBytes()))
	if err != nil {
		return err
	}
	return service.DecodeVideoReferenceUploadJSON(body, dest)
}

func writeVideoReferenceUploadError(c *gin.Context, status int, errType, code, message string) {
	c.JSON(status, videoReferenceAPIError{Error: videoReferenceAPIErrorBody{
		Message: message,
		Type:    errType,
		Code:    code,
	}})
}
