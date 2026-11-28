package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"net/http"
	"regexp"
	"strings"
)

var imageModelAdmissionRejected = regexp.MustCompile(`^Model "[^"\r\n]+" is not supported by any configured account in this group$`)

// These exact envelopes were observed on the active Junli/Duomi routes.
// A nested status code or an arbitrary model-not-found message is not evidence.
func classifyLegacyImageTerminalRejection(err *types.NewAPIError, status int) string {
	if status == http.StatusNotFound && err.ToOpenAIError().Type == "model_not_found" && imageModelAdmissionRejected.MatchString(err.RawError()) {
		return types.ImageRejectionModelUnavailable
	}
	if status != http.StatusBadGateway {
		return ""
	}
	const capacity = "provider request failed: 上游任务已明确失败: custom upstream temporary error: 503 "
	const modelMissing = "provider request failed: 上游任务已明确失败: custom upstream rejected request parameters: 400 "
	prefix := ""
	reason := ""
	if strings.HasPrefix(err.RawError(), capacity) {
		prefix = capacity
		reason = types.ImageRejectionCapacity
	}
	if strings.HasPrefix(err.RawError(), modelMissing) {
		prefix = modelMissing
		reason = types.ImageRejectionModelUnavailable
	}
	if prefix == "" {
		return ""
	}
	var body map[string]map[string]string
	if common.Unmarshal([]byte(strings.TrimPrefix(err.RawError(), prefix)), &body) != nil || len(body) != 1 {
		return ""
	}
	e := body["error"]
	if reason == types.ImageRejectionCapacity && len(e) == 2 && e["type"] == "api_error" && e["message"] == "No available compatible accounts" {
		return reason
	}
	if reason == types.ImageRejectionModelUnavailable && len(e) == 3 && e["type"] == "service_error" && e["code"] == "request_failed" && e["message"] == "Model not found" {
		return reason
	}
	return ""
}
