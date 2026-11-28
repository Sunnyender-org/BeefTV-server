package controller

import (
	"io"
	"net/http"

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
	session, err := service.CreateVideoReferenceUpload(c.Request.Context(), userID, tokenID, req)
	if err != nil {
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
	result, err := service.CompleteVideoReferenceUpload(c.Request.Context(), userID, tokenID, req.Ticket)
	if err != nil {
		status, code, message := service.VideoReferenceUploadErrorStatus(err)
		writeVideoReferenceUploadError(c, status, code, code, message)
		return
	}
	c.JSON(http.StatusOK, result)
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
