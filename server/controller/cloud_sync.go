package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	cloudSyncSmallJSONBodyLimit  int64 = 1 << 20  // 1 MiB
	cloudSyncCanvasJSONBodyLimit int64 = 26 << 20 // 26 MiB (16 MiB payload + 8 MiB drawings + 2 MiB manifest)
)

// resolveCloudSyncTeamID resolves the target cloud sync space for a request
// while enforcing team-bound API key scope (TokenAuth sets ContextKeyTeamPublicId
// when a token belongs to a fixed Studio team) and rejecting conflicting team
// selectors between query and header.
func parseCloudSyncTeamID(c *gin.Context) (string, *service.CloudSyncError) {
	ctxTeam := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyTeamPublicId))
	queryTeam := strings.TrimSpace(c.Query("team_id"))
	headerTeam := strings.TrimSpace(c.GetHeader(constant.HeaderBeefTVTeamID))
	if queryTeam != "" && headerTeam != "" && queryTeam != headerTeam {
		return "", &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "请求头与查询参数中的 team_id 不一致",
		}
	}
	if ctxTeam != "" {
		if (queryTeam != "" && queryTeam != ctxTeam) || (headerTeam != "" && headerTeam != ctxTeam) {
			return "", &service.CloudSyncError{
				HTTPStatus: http.StatusForbidden,
				Code:       "sync_team_access_denied",
				Message:    "当前 API Key 已绑定固定团队空间，不允许切换至其他团队",
			}
		}
		return ctxTeam, nil
	}
	if queryTeam != "" {
		return queryTeam, nil
	}
	return headerTeam, nil
}

func resolveCloudSyncTeamID(c *gin.Context) (string, bool) {
	teamID, syncErr := parseCloudSyncTeamID(c)
	if syncErr != nil {
		writeCloudSyncError(c, syncErr)
		return "", false
	}
	return teamID, true
}

func writeCloudSyncOK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    data,
	})
}

func writeCloudSyncError(c *gin.Context, err error) {
	isGlobal := middleware.GetSiteContext(c).Market == service.SiteMarketGlobal
	var syncErr *service.CloudSyncError
	if errors.As(err, &syncErr) {
		if syncErr.Code == "sync_quota_exceeded" ||
			syncErr.Code == "sync_member_storage_quota_exceeded" ||
			syncErr.Code == "sync_download_quota_exceeded" {
			teamID := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyTeamPublicId))
			if teamID == "" {
				teamID = strings.TrimSpace(c.Query("team_id"))
			}
			if teamID == "" {
				teamID = strings.TrimSpace(c.GetHeader(constant.HeaderBeefTVTeamID))
			}
			recordCloudSyncLimitLog(c.GetInt("id"), teamID, syncErr)
		}
		msg := syncErr.Message
		if isGlobal {
			msg = service.LocalizeCloudSyncErrorMessage(syncErr.Code, msg)
		}
		body := gin.H{
			"success": false,
			"code":    syncErr.Code,
			"message": msg,
		}
		if syncErr.Data != nil {
			body["data"] = syncErr.Data
		}
		if len(syncErr.MissingSHA256) > 0 {
			body["missing_sha256s"] = syncErr.MissingSHA256
		}
		c.JSON(syncErr.HTTPStatus, body)
		return
	}
	fallbackMsg := "云同步请求处理失败"
	if isGlobal {
		fallbackMsg = "Cloud sync request failed."
	}
	c.JSON(http.StatusInternalServerError, gin.H{
		"success": false,
		"code":    "sync_internal_error",
		"message": fallbackMsg,
	})
}

func decodeCloudSyncJSON(c *gin.Context, maxBytes int64, dst any) bool {
	if c.Request == nil || c.Request.Body == nil {
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "请求体不能为空",
		})
		return false
	}
	limited := http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
	dec := json.NewDecoder(limited)
	if err := dec.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeCloudSyncError(c, &service.CloudSyncError{
				HTTPStatus: http.StatusRequestEntityTooLarge,
				Code:       "sync_payload_too_large",
				Message:    "请求体超过大小限制",
			})
			return false
		}
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "请求体 JSON 格式无效",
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

func parseCloudSyncIncludeDeleted(raw string) (bool, error) {
	return parseCloudSyncBoolQuery(raw, "include_deleted")
}

func GetCloudSyncStatus(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.GetCloudSyncStatusForSpace(ctx, c.GetInt("id"), teamID)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PresignCloudSyncBlobUpload(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.CloudSyncBlobPresignUploadRequest
	if !decodeCloudSyncJSON(c, cloudSyncSmallJSONBodyLimit, &req) {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.PresignCloudSyncBlobUploadForSpace(ctx, c.GetInt("id"), teamID, req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func ConfirmCloudSyncBlobs(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.CloudSyncBlobConfirmRequest
	if !decodeCloudSyncJSON(c, cloudSyncSmallJSONBodyLimit, &req) {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.ConfirmCloudSyncBlobsForSpace(ctx, c.GetInt("id"), teamID, req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func ImportCloudSyncBlob(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.CloudSyncBlobImportRequest
	if !decodeCloudSyncJSON(c, cloudSyncSmallJSONBodyLimit, &req) {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.ImportCloudSyncBlobForSpace(ctx, c.GetInt("id"), teamID, req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PresignCloudSyncBlobDownload(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.CloudSyncBlobPresignDownloadRequest
	if !decodeCloudSyncJSON(c, cloudSyncSmallJSONBodyLimit, &req) {
		return
	}
	ctx := service.WithCloudSyncMarket(c.Request.Context(), middleware.GetSiteContext(c).Market)
	resp, err := service.PresignCloudSyncBlobDownloadForSpace(ctx, c.GetInt("id"), teamID, req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func ListCloudSyncCanvases(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	includeDeleted, err := parseCloudSyncIncludeDeleted(c.Query("include_deleted"))
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	var since int64
	if raw := strings.TrimSpace(c.Query("since")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeCloudSyncError(c, &service.CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "invalid_request",
				Message:    "since 参数无效",
			})
			return
		}
		since = v
	}
	var limit int
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			writeCloudSyncError(c, &service.CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "invalid_request",
				Message:    "limit 参数无效",
			})
			return
		}
		limit = v
	}
	cursor := strings.TrimSpace(c.Query("cursor"))
	resp, err := service.ListCloudSyncCanvasesForSpace(c.Request.Context(), c.GetInt("id"), teamID, includeDeleted, since, cursor, limit)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func GetCloudSyncCanvas(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	includeDeleted, err := parseCloudSyncIncludeDeleted(c.Query("include_deleted"))
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	resp, err := service.GetCloudSyncCanvasForSpace(c.Request.Context(), c.GetInt("id"), teamID, c.Param("canvas_id"), includeDeleted)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PutCloudSyncCanvas(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.CloudSyncPutCanvasRequest
	if !decodeCloudSyncJSON(c, cloudSyncCanvasJSONBodyLimit, &req) {
		return
	}
	resp, err := service.PutCloudSyncCanvasForSpace(c.Request.Context(), c.GetInt("id"), teamID, c.Param("canvas_id"), req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	summary := truncateAuditTextUTF8(req.Summary, 240)
	if req.RestoreFromRevision > 0 || strings.HasPrefix(summary, "恢复自 v") {
		title := truncateAuditTextUTF8(resp.Title, 120)
		if title == "" {
			title = resp.CanvasID
		}
		restoreDesc := summary
		if req.RestoreFromRevision > 0 {
			restoreDesc = fmt.Sprintf("恢复自 v%d", req.RestoreFromRevision)
		}
		extra := map[string]interface{}{
			"canvas_id":      resp.CanvasID,
			"canvas_title":   title,
			"cloud_revision": resp.CloudRevision,
			"summary":        restoreDesc,
		}
		if req.RestoreFromRevision > 0 {
			extra["restore_from_revision"] = req.RestoreFromRevision
		}
		recordCloudSyncEventLog(c.GetInt("id"), teamID, "restore_revision",
			fmt.Sprintf("云空间恢复画布历史版本「%s」（%s，%s -> 新版本 v%d，%s）",
				title, resp.CanvasID, restoreDesc, resp.CloudRevision, formatCloudSpaceLabel(teamID, "")),
			extra,
		)
	}
	writeCloudSyncOK(c, resp)
}

func DeleteCloudSyncCanvas(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var baseRevision *int64
	if raw := strings.TrimSpace(c.Query("base_revision")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			writeCloudSyncError(c, &service.CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "invalid_request",
				Message:    "base_revision 必须为正整数",
			})
			return
		}
		baseRevision = &v
	}
	deviceName := strings.TrimSpace(c.Query("device_name"))
	if deviceName == "" {
		deviceName = strings.TrimSpace(c.GetHeader("X-Device-Name"))
	}
	resp, err := service.DeleteCloudSyncCanvasForSpace(c.Request.Context(), c.GetInt("id"), teamID, c.Param("canvas_id"), baseRevision, deviceName)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	if !resp.AlreadyDeleted {
		title := truncateAuditTextUTF8(resp.Title, 120)
		nameLabel := resp.CanvasID
		if title != "" {
			nameLabel = fmt.Sprintf("「%s」（%s）", title, resp.CanvasID)
		}
		extra := map[string]interface{}{
			"canvas_id":      resp.CanvasID,
			"cloud_revision": resp.CloudRevision,
			"device_name":    truncateAuditTextUTF8(deviceName, 80),
		}
		if title != "" {
			extra["canvas_title"] = title
		}
		recordCloudSyncEventLog(c.GetInt("id"), teamID, "delete_canvas",
			fmt.Sprintf("云空间删除画布 %s（版本 v%d，已移入回收站，%s）",
				nameLabel, resp.CloudRevision, formatCloudSpaceLabel(teamID, "")),
			extra,
		)
	}
	writeCloudSyncOK(c, resp)
}

func ListCloudSyncCanvasRevisions(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var limit int
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			writeCloudSyncError(c, &service.CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "invalid_request",
				Message:    "limit 参数无效",
			})
			return
		}
		limit = v
	}
	resp, err := service.ListCloudSyncCanvasRevisionsForSpace(c.Request.Context(), c.GetInt("id"), teamID, c.Param("canvas_id"), limit)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func GetCloudSyncCanvasRevision(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	rev, err := strconv.ParseInt(strings.TrimSpace(c.Param("rev")), 10, 64)
	if err != nil || rev <= 0 {
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "版本号必须为正整数",
		})
		return
	}
	resp, err := service.GetCloudSyncCanvasRevisionForSpace(c.Request.Context(), c.GetInt("id"), teamID, c.Param("canvas_id"), rev)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PurgeCloudSyncTrash(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	resp, err := service.PurgeCloudSyncTrashForSpace(c.Request.Context(), c.GetInt("id"), teamID)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	recordCloudSyncPurgeTrashLog(c.GetInt("id"), teamID, resp)
	writeCloudSyncOK(c, resp)
}

// PurgeCloudSyncTrashWeb exposes one-click trash cleanup to logged-in browser
// users on beeftv.cn (/console/membership) for their personal or managed team space.
func PurgeCloudSyncTrashWeb(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
		return
	}
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	if c.Request != nil && c.Request.Body != nil && c.Request.ContentLength != 0 {
		var body struct {
			TeamID string `json:"team_id"`
		}
		limited := http.MaxBytesReader(c.Writer, c.Request.Body, cloudSyncSmallJSONBodyLimit)
		dec := json.NewDecoder(limited)
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeCloudSyncError(c, &service.CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "invalid_request",
				Message:    "请求体 JSON 格式无效",
			})
			return
		}
		bodyTeam := strings.TrimSpace(body.TeamID)
		if bodyTeam != "" {
			if teamID != "" && teamID != bodyTeam {
				writeCloudSyncError(c, &service.CloudSyncError{
					HTTPStatus: http.StatusBadRequest,
					Code:       "invalid_request",
					Message:    "请求体与查询参数中的 team_id 不一致",
				})
				return
			}
			teamID = bodyTeam
		}
	}
	resp, err := service.PurgeCloudSyncTrashForSpace(c.Request.Context(), c.GetInt("id"), teamID)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	recordCloudSyncPurgeTrashLog(c.GetInt("id"), teamID, resp)
	writeCloudSyncOK(c, resp)
}
