package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type putOnlineDraftRequest struct {
	Version         *int64 `json:"version"`
	Text            string `json:"text"`
	ClientUpdatedAt *int64 `json:"client_updated_at"`
}

func GetOnlineDraft(c *gin.Context) {
	userID := c.GetInt("id")
	sessionID := c.Param("session_id")
	draft, err := service.GetOnlineDraft(userID, sessionID)
	if writeOnlineOwnedSessionError(c, err) {
		return
	}
	c.Header("ETag", strconv.FormatInt(draft.Version, 10))
	common.ApiSuccess(c, draft)
}

func ListOnlineDraftCopies(c *gin.Context) {
	userID := c.GetInt("id")
	sessionID := c.Param("session_id")
	copies, err := service.ListOnlineDraftCopies(userID, sessionID)
	if writeOnlineOwnedSessionError(c, err) {
		return
	}
	common.ApiSuccess(c, gin.H{"items": copies})
}

func PutOnlineDraft(c *gin.Context) {
	userID := c.GetInt("id")
	sessionID := c.Param("session_id")
	var req putOnlineDraftRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		writeOnlineAPIError(c, http.StatusBadRequest, "请求格式不正确", nil)
		return
	}
	expectedVersion, ok := resolveOnlineDraftExpectedVersion(c.GetHeader("If-Match"), req.Version)
	if !ok {
		writeOnlineAPIError(c, http.StatusBadRequest, "请带上草稿版本后再保存。", nil)
		return
	}
	var clientUpdatedAt int64
	if req.ClientUpdatedAt != nil {
		clientUpdatedAt = *req.ClientUpdatedAt
	}
	result, err := service.PutOnlineDraft(userID, sessionID, expectedVersion, req.Text, clientUpdatedAt)
	if writeOnlineOwnedSessionError(c, err) {
		return
	}
	if result.Conflict {
		payload := gin.H{}
		if result.Copy != nil {
			payload["copy_id"] = result.Copy.CopyID
			payload["text"] = result.Copy.Text
		}
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"message": "草稿已在其他设备更新，当前内容未覆盖。",
			"error": gin.H{
				"code":    "DRAFT_CONFLICT",
				"message": "草稿已在其他设备更新，当前内容未覆盖。",
			},
			"data": payload,
		})
		return
	}
	c.Header("ETag", strconv.FormatInt(result.Draft.Version, 10))
	common.ApiSuccess(c, result.Draft)
}

func resolveOnlineDraftExpectedVersion(ifMatch string, bodyVersion *int64) (int64, bool) {
	headerVersion, headerPresent, headerOK := parseOnlineDraftIfMatch(ifMatch)
	if headerPresent && !headerOK {
		return 0, false
	}
	if headerPresent && bodyVersion != nil && headerVersion != *bodyVersion {
		return 0, false
	}
	if headerPresent {
		return headerVersion, true
	}
	if bodyVersion != nil {
		return *bodyVersion, true
	}
	return 0, false
}

func parseOnlineDraftIfMatch(raw string) (int64, bool, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, true
	}
	if raw == "*" {
		return 0, true, false
	}
	raw = strings.TrimPrefix(raw, "W/")
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, `"`)
	version, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, true, false
	}
	return version, true, true
}

func writeOnlineOwnedSessionError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeOnlineAPIError(c, http.StatusNotFound, "会话不存在", nil)
		return true
	}
	writeOnlineAPIError(c, http.StatusInternalServerError, "暂时无法完成操作，请稍后重试。", nil)
	return true
}

func writeOnlineAPIError(c *gin.Context, status int, message string, data any) {
	payload := gin.H{
		"success": false,
		"message": message,
	}
	if data != nil {
		payload["data"] = data
	}
	c.JSON(status, payload)
}
