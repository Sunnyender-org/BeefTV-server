package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func decodeBeefTVMediaJSON(c *gin.Context, dst any) bool {
	if c.Request == nil || c.Request.Body == nil {
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "请求体不能为空",
		})
		return false
	}
	limited := http.MaxBytesReader(c.Writer, c.Request.Body, cloudSyncSmallJSONBodyLimit)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeCloudSyncError(c, &service.CloudSyncError{
				HTTPStatus: http.StatusRequestEntityTooLarge,
				Code:       "media_payload_too_large",
				Message:    "请求体超过大小限制",
			})
			return false
		}
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "请求参数格式无效或包含不支持的字段",
		})
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "请求体包含多余内容",
		})
		return false
	}
	return true
}

func mergeBeefTVMediaTeamID(c *gin.Context, baseTeamID, bodyTeamID string) (string, bool) {
	bodyTeam := strings.TrimSpace(bodyTeamID)
	if bodyTeam == "" {
		return baseTeamID, true
	}
	ctxTeam := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyTeamPublicId))
	if ctxTeam != "" && bodyTeam != ctxTeam {
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusForbidden,
			Code:       "sync_team_access_denied",
			Message:    "当前 API Key 已绑定固定团队空间，不允许切换至其他团队",
		})
		return "", false
	}
	if baseTeamID != "" && baseTeamID != bodyTeam {
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "请求体与查询参数中的 team_id 不一致",
		})
		return "", false
	}
	return bodyTeam, true
}

func writeBeefTVMediaAccepted(c *gin.Context, data any) {
	c.JSON(http.StatusAccepted, gin.H{
		"success": true,
		"data":    data,
	})
}

func CreateBeefTVMediaComposeJob(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.BeefTVMediaComposeRequest
	if !decodeBeefTVMediaJSON(c, &req) {
		return
	}
	teamID, ok = mergeBeefTVMediaTeamID(c, teamID, req.TeamID)
	if !ok {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.CreateBeefTVMediaComposeJob(ctx, c.GetInt("id"), teamID, req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeBeefTVMediaAccepted(c, resp)
}

func CreateBeefTVMediaEditJob(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.BeefTVMediaEditRequest
	if !decodeBeefTVMediaJSON(c, &req) {
		return
	}
	teamID, ok = mergeBeefTVMediaTeamID(c, teamID, req.TeamID)
	if !ok {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.CreateBeefTVMediaEditJob(ctx, c.GetInt("id"), teamID, req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeBeefTVMediaAccepted(c, resp)
}

func CreateBeefTVMediaTranscribeJob(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.BeefTVMediaTranscribeRequest
	if !decodeBeefTVMediaJSON(c, &req) {
		return
	}
	teamID, ok = mergeBeefTVMediaTeamID(c, teamID, req.TeamID)
	if !ok {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.CreateBeefTVMediaTranscribeJob(ctx, c.GetInt("id"), teamID, req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeBeefTVMediaAccepted(c, resp)
}

func GetBeefTVMediaJob(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.GetBeefTVMediaJobForSpace(ctx, c.GetInt("id"), teamID, c.Param("job_id"))
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func GetBeefTVMediaQuota(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.GetBeefTVMediaQuotaForSpace(ctx, c.GetInt("id"), teamID)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func InspectBeefTVMedia(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.BeefTVMediaInspectRequest
	if !decodeBeefTVMediaJSON(c, &req) {
		return
	}
	teamID, ok = mergeBeefTVMediaTeamID(c, teamID, req.TeamID)
	if !ok {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.InspectBeefTVMedia(ctx, c.GetInt("id"), teamID, req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}
