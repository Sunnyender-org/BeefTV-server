package service

import (
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ApplyVideoDeliveryResponse runs after every provider converter. Providers
// describe generation; this projection describes how the client gets its file.
func ApplyVideoDeliveryResponse(body []byte, task *model.Task, apiBase string) ([]byte, error) {
	body = PublicVideoTaskData(body, task)
	if task != nil && task.Status == model.TaskStatusFailure && len(body) > 0 {
		var current struct {
			Error *dto.OpenAIVideoError `json:"error"`
		}
		if common.Unmarshal(body, &current) == nil {
			rawMsg, rawCode := "", ""
			if current.Error != nil {
				rawMsg = strings.TrimSpace(current.Error.Message)
				rawCode = strings.TrimSpace(current.Error.Code)
			}
			if rawMsg == "" {
				rawMsg = strings.TrimSpace(task.FailReason)
			}
			if rawCode == "" || rawCode == "0" || rawCode == "failed" || rawCode == "video_generation_failed" {
				if persistedCode := strings.TrimSpace(task.PrivateData.FailureErrorCode); persistedCode != "" {
					rawCode = persistedCode
				}
			}
			if rawMsg != "" {
				msg, code := relaycommon.NormalizeTaskPublicErrorWithMediaKinds(rawMsg, rawCode, task.PrivateData.ReferenceMediaKinds)
				if current.Error == nil || msg != current.Error.Message || (code != "" && code != current.Error.Code) {
					if updated, err := sjson.SetBytes(body, "error", dto.OpenAIVideoError{Code: code, Message: msg}); err == nil {
						body = updated
					}
				}
			}
		}
	}
	if task == nil || !model.IsVideoTaskPlatform(task.Platform) || task.Status != model.TaskStatusSuccess || task.PrivateData.ExternalVideoOutput {
		return body, nil
	}
	if task.ResultHidden() {
		for _, path := range []string{"metadata.url", "video_url", "metadata.last_frame_url"} {
			var err error
			body, err = sjson.DeleteBytes(body, path)
			if err != nil {
				return nil, err
			}
		}
		return body, nil
	}
	if directURL, directState := ResolveDirectVideoDelivery(task); directState != DirectVideoStateNone {
		switch directState {
		case DirectVideoStatePending:
			for _, path := range []string{"metadata.url", "video_url", "metadata.last_frame_url", "metadata.generation_status"} {
				var err error
				body, err = sjson.DeleteBytes(body, path)
				if err != nil {
					return nil, err
				}
			}
			body, err := sjson.SetBytes(body, "status", dto.VideoStatusInProgress)
			if err != nil {
				return nil, err
			}
			return sjson.SetBytes(body, "metadata.stage", "fetching_result")
		case DirectVideoStateReady:
			body, err := setVideoDeliveryResult(body, task, directURL, dto.VideoStatusCompleted)
			if err != nil {
				return nil, err
			}
			body, err = sjson.DeleteBytes(body, "metadata.delivery_status")
			if err != nil {
				return nil, err
			}
			return sjson.SetBytes(body, "metadata.delivery", VideoDeliveryPreferenceDirect)
		case DirectVideoStateInvalid:
			for _, path := range []string{"metadata.url", "video_url", "metadata.last_frame_url", "metadata.generation_status"} {
				var err error
				body, err = sjson.DeleteBytes(body, path)
				if err != nil {
					return nil, err
				}
			}
			body, err := sjson.SetBytes(body, "status", dto.VideoStatusFailed)
			if err != nil {
				return nil, err
			}
			return sjson.SetBytes(body, "error", dto.OpenAIVideoError{Code: "video_delivery_failed", Message: "The direct media result URL is invalid and cannot be delivered."})
		}
	}
	state := task.PrivateData.VideoDeliveryState
	if state == "" && task.PrivateData.ResultObjectKey == "" {
		return body, nil
	}
	if task.PrivateData.ResultObjectKey == "" {
		status := dto.VideoStatusInProgress
		if state == "failed" {
			status = dto.VideoStatusFailed
		}
		for _, path := range []string{"metadata.url", "video_url", "metadata.last_frame_url", "metadata.generation_status", "completed_at", "error"} {
			var err error
			body, err = sjson.DeleteBytes(body, path)
			if err != nil {
				return nil, err
			}
		}
		body, err := sjson.SetBytes(body, "status", status)
		if err != nil {
			return nil, err
		}
		body, err = sjson.SetBytes(body, "metadata.delivery_status", state)
		if err != nil {
			return nil, err
		}
		if status == dto.VideoStatusInProgress {
			if prog := gjson.GetBytes(body, "progress"); prog.Exists() && prog.Float() >= 100 {
				body, err = sjson.SetBytes(body, "progress", 99)
				if err != nil {
					return nil, err
				}
			}
			return sjson.SetBytes(body, "metadata.stage", "fetching_result")
		}
		body, err = sjson.DeleteBytes(body, "metadata.stage")
		if err != nil {
			return nil, err
		}
		return sjson.SetBytes(body, "error", dto.OpenAIVideoError{Code: "video_delivery_failed", Message: "Video generated but could not be saved; retain the original task"})
	}
	content := strings.TrimRight(apiBase, "/") + "/videos/" + url.PathEscape(task.TaskID) + "/content"
	body, err := setVideoDeliveryResult(body, task, content, dto.VideoStatusCompleted)
	if err != nil {
		return nil, err
	}
	return sjson.SetBytes(body, "metadata.delivery_status", state)
}

func setVideoDeliveryResult(body []byte, task *model.Task, source, status string) ([]byte, error) {
	for _, field := range []struct {
		path  string
		value any
	}{
		{"status", status}, {"progress", 100}, {"completed_at", task.FinishTime},
		{"metadata.url", source}, {"video_url", source},
	} {
		var err error
		body, err = sjson.SetBytes(body, field.path, field.value)
		if err != nil {
			return nil, err
		}
	}
	var err error
	body, err = sjson.DeleteBytes(body, "error")
	if err != nil {
		return nil, err
	}
	return sjson.DeleteBytes(body, "metadata.stage")
}

// StripSelfHostedInternalJSONFields removes gateway-internal attribution fields
// from JSON payloads before returning them to end users.
func StripSelfHostedInternalJSONFields(body []byte) []byte {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return body
	}
	cleaned := body
	for _, path := range []string{"exec_pool", "worker_node", "gateway_meta.exec_pool", "gateway_meta.worker_node"} {
		if gjson.GetBytes(cleaned, path).Exists() {
			if next, err := sjson.DeleteBytes(cleaned, path); err == nil {
				cleaned = next
			}
		}
	}
	return cleaned
}

func stripGatewayMetaInternalFields(body []byte) []byte {
	return StripSelfHostedInternalJSONFields(body)
}

// Provider payloads can contain a credential-bearing URI or internal routing
// attribution. Public responses retain protocol fields, but never return the
// task's server-held credential or internal execution pool fields.
func PublicVideoTaskData(body []byte, task *model.Task) []byte {
	if len(body) == 0 {
		return body
	}
	if task == nil || !model.IsVideoTaskPlatform(task.Platform) || task.PrivateData.Key == "" {
		return StripSelfHostedInternalJSONFields(body)
	}
	var value any
	if common.Unmarshal(body, &value) != nil {
		return nil
	}
	var clean func(any) any
	clean = func(v any) any {
		switch x := v.(type) {
		case string:
			decoded, _ := url.QueryUnescape(x)
			if strings.Contains(x, task.PrivateData.Key) || strings.Contains(decoded, task.PrivateData.Key) {
				return ""
			}
		case map[string]any:
			delete(x, "exec_pool")
			delete(x, "worker_node")
			for k, item := range x {
				x[k] = clean(item)
			}
		case []any:
			for i, item := range x {
				x[i] = clean(item)
			}
		}
		return v
	}
	out, err := common.Marshal(clean(value))
	if err != nil {
		return nil
	}
	return out
}
