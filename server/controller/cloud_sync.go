package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	cloudSyncSmallJSONBodyLimit  int64 = 1 << 20  // 1 MiB
	cloudSyncCanvasJSONBodyLimit int64 = 26 << 20 // 26 MiB (16 MiB payload + 8 MiB drawings + 2 MiB manifest)
)

func writeCloudSyncOK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    data,
	})
}

func writeCloudSyncError(c *gin.Context, err error) {
	var syncErr *service.CloudSyncError
	if errors.As(err, &syncErr) {
		body := gin.H{
			"success": false,
			"code":    syncErr.Code,
			"message": syncErr.Message,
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
	c.JSON(http.StatusInternalServerError, gin.H{
		"success": false,
		"code":    "sync_internal_error",
		"message": "云同步请求处理失败",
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
	// Reject trailing garbage after the first JSON value.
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
			Message:    "include_deleted 参数无效",
		}
	}
}

func GetCloudSyncStatus(c *gin.Context) {
	resp, err := service.GetCloudSyncStatus(c.Request.Context(), c.GetInt("id"))
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PresignCloudSyncBlobUpload(c *gin.Context) {
	var req service.CloudSyncBlobPresignUploadRequest
	if !decodeCloudSyncJSON(c, cloudSyncSmallJSONBodyLimit, &req) {
		return
	}
	resp, err := service.PresignCloudSyncBlobUpload(c.Request.Context(), c.GetInt("id"), req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func ConfirmCloudSyncBlobs(c *gin.Context) {
	var req service.CloudSyncBlobConfirmRequest
	if !decodeCloudSyncJSON(c, cloudSyncSmallJSONBodyLimit, &req) {
		return
	}
	resp, err := service.ConfirmCloudSyncBlobs(c.Request.Context(), c.GetInt("id"), req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PresignCloudSyncBlobDownload(c *gin.Context) {
	var req service.CloudSyncBlobPresignDownloadRequest
	if !decodeCloudSyncJSON(c, cloudSyncSmallJSONBodyLimit, &req) {
		return
	}
	resp, err := service.PresignCloudSyncBlobDownload(c.Request.Context(), c.GetInt("id"), req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func ListCloudSyncCanvases(c *gin.Context) {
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
	resp, err := service.ListCloudSyncCanvases(c.Request.Context(), c.GetInt("id"), includeDeleted, since, cursor, limit)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func GetCloudSyncCanvas(c *gin.Context) {
	includeDeleted, err := parseCloudSyncIncludeDeleted(c.Query("include_deleted"))
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	resp, err := service.GetCloudSyncCanvas(c.Request.Context(), c.GetInt("id"), c.Param("canvas_id"), includeDeleted)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PutCloudSyncCanvas(c *gin.Context) {
	var req service.CloudSyncPutCanvasRequest
	if !decodeCloudSyncJSON(c, cloudSyncCanvasJSONBodyLimit, &req) {
		return
	}
	resp, err := service.PutCloudSyncCanvas(c.Request.Context(), c.GetInt("id"), c.Param("canvas_id"), req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func DeleteCloudSyncCanvas(c *gin.Context) {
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
	resp, err := service.DeleteCloudSyncCanvas(c.Request.Context(), c.GetInt("id"), c.Param("canvas_id"), baseRevision, deviceName)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func ListCloudSyncCanvasRevisions(c *gin.Context) {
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
	resp, err := service.ListCloudSyncCanvasRevisions(c.Request.Context(), c.GetInt("id"), c.Param("canvas_id"), limit)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func GetCloudSyncCanvasRevision(c *gin.Context) {
	rev, err := strconv.ParseInt(strings.TrimSpace(c.Param("rev")), 10, 64)
	if err != nil || rev <= 0 {
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "版本号必须为正整数",
		})
		return
	}
	resp, err := service.GetCloudSyncCanvasRevision(c.Request.Context(), c.GetInt("id"), c.Param("canvas_id"), rev)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}

func PurgeCloudSyncTrash(c *gin.Context) {
	resp, err := service.PurgeCloudSyncTrash(c.Request.Context(), c.GetInt("id"))
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}
