package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const beeftvSandboxMaxJSONBodyBytes int64 = 8 << 20 // 8 MiB (fits base64-encoded 4 MiB skill bundle + escaped stdin/args)

func decodeBeefTVSandboxJSON(c *gin.Context, dst any) bool {
	if c.Request == nil || c.Request.Body == nil {
		writeCloudSyncError(c, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "请求体不能为空",
		})
		return false
	}
	limited := http.MaxBytesReader(c.Writer, c.Request.Body, beeftvSandboxMaxJSONBodyBytes)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeCloudSyncError(c, &service.CloudSyncError{
				HTTPStatus: http.StatusRequestEntityTooLarge,
				Code:       "sandbox_payload_too_large",
				Message:    "请求体超过 6 MiB 大小限制",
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

func RunBeefTVSkillScriptInSandbox(c *gin.Context) {
	teamID, ok := resolveCloudSyncTeamID(c)
	if !ok {
		return
	}
	var req service.BeefTVSandboxRunRequest
	if !decodeBeefTVSandboxJSON(c, &req) {
		return
	}
	teamID, ok = mergeBeefTVMediaTeamID(c, teamID, req.TeamID)
	if !ok {
		return
	}
	resp, err := service.RunBeefTVSkillScriptInSandbox(c.Request.Context(), c.GetInt("id"), teamID, req)
	if err != nil {
		writeCloudSyncError(c, err)
		return
	}
	writeCloudSyncOK(c, resp)
}
