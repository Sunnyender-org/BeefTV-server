package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	cloudSyncSessionJSONBodyLimit int64 = (1 << 20) + (64 << 10) // 1 MiB payload + envelope headroom
)

func rejectTeamScopedPreferencesRequest(c *gin.Context) bool {
	if strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyTeamPublicId)) != "" ||
		strings.TrimSpace(c.Query("team_id")) != "" {
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusForbidden,
			Code:       "sync_preferences_personal_only",
			Message:    "偏好设置仅属于个人账号，不支持团队空间或团队绑定密钥访问",
		})
		return true
	}
	return false
}

func parseCloudSyncBoolQuery(raw, name string) (bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false, nil
	}
	switch strings.ToLower(trimmed) {
	case "1", "true":
		return true, nil
	case "0", "false":
		return false, nil
	default:
		return false, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    name + " 参数无效",
		}
	}
}

func GetCloudSyncPreferences(c *gin.Context) {
	if rejectTeamScopedPreferencesRequest(c) {
		return
	}
	resp, err := service.GetCloudSyncPreferences(c.Request.Context(), c.GetInt("id"))
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PutCloudSyncPreferences(c *gin.Context) {
	if rejectTeamScopedPreferencesRequest(c) {
		return
	}
	var req service.CloudSyncPutPreferencesRequest
	if !decodeCloudSyncJSON(c, cloudSyncSmallJSONBodyLimit, &req) {
		return
	}
	resp, err := service.PutCloudSyncPreferences(c.Request.Context(), c.GetInt("id"), req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func ListCloudSyncCanvasSessions(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	includePayload, err := parseCloudSyncBoolQuery(c.Query("include_payload"), "include_payload")
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	resp, err := service.ListCloudSyncCanvasSessionsForSpace(c.Request.Context(), c.GetInt("id"), teamID, c.Param("canvas_id"), includePayload)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PutCloudSyncCanvasSession(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.CloudSyncPutCanvasSessionRequest
	if !decodeCloudSyncJSON(c, cloudSyncSessionJSONBodyLimit, &req) {
		return
	}
	resp, err := service.PutCloudSyncCanvasSessionForSpace(c.Request.Context(), c.GetInt("id"), teamID, c.Param("canvas_id"), c.Param("session_id"), req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func DeleteCloudSyncCanvasSession(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	resp, err := service.DeleteCloudSyncCanvasSessionForSpace(c.Request.Context(), c.GetInt("id"), teamID, c.Param("canvas_id"), c.Param("session_id"))
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}
