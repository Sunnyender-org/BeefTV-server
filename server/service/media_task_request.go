package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
)

const MediaTaskRefContextKey = "managed_media_task_ref"
const MediaTaskRequestContextKey = "managed_media_request"
const MediaTaskRelayPathContextKey = "managed_media_relay_path"
const MediaTaskTypeContextKey = "managed_media_type"
const MediaTaskAsyncContextKey = "managed_media_async"

// Async media share the original durable submission identity and queue.
func IsManagedAsyncMedia(kind string) bool {
	return kind == "video" || kind == "upscale" || kind == "audio"
}

func ManagedUpscaleTasksEnabled() bool {
	return common.GetEnvOrDefaultBool("MANAGED_UPSCALE_TASKS_ENABLED", false)
}

func ManagedAudioTasksEnabled() bool {
	return common.GetEnvOrDefaultBool("MANAGED_AUDIO_TASKS_ENABLED", false)
}

func MediaProtocol() dto.MediaProtocolDiscovery {
	types := []string{"image"}
	if common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false) {
		types = append(types, "video")
		if ManagedUpscaleTasksEnabled() {
			types = append(types, "upscale")
		}
		if ManagedAudioTasksEnabled() {
			types = append(types, "audio")
		}
	}
	return dto.MediaProtocolDiscovery{
		Version:              ManagedMediaProtocolV1,
		SupportedMediaTypes:  types,
		TaskSubmitURL:        "/v1/media/tasks",
		TaskQueryURLTemplate: "/v1/media/tasks/{task_ref}",
		UploadsURL:           "/v1/media/uploads",
		AsyncSupported:       true,
		SyncCompatEndpoints:  []string{"/v1/images/generations", "/v1/images/edits"},
	}
}

// The wildcard route preserves legacy keys containing slashes after the URL
// parser has decoded them once. Remove only Gin's wildcard separator.
func MediaTaskRefFromContext(c *gin.Context) string {
	return strings.TrimPrefix(c.Param("task_ref"), "/")
}

// MediaTaskCancelRefFromContext extracts the task_ref from
// POST /v1/media/tasks/{task_ref}/cancel while preserving encoded slashes
// inside task_ref itself.
func MediaTaskCancelRefFromContext(c *gin.Context) (string, bool) {
	raw := strings.TrimPrefix(c.Param("task_ref"), "/")
	if !strings.HasSuffix(raw, "/cancel") {
		return "", false
	}
	ref := strings.TrimSuffix(raw, "/cancel")
	if !ValidMediaTaskRef(ref) {
		return "", false
	}
	return ref, true
}

func ValidMediaTaskRef(ref string) bool {
	if len(ref) == 0 || len(ref) > 255 {
		return false
	}
	for _, b := range []byte(ref) {
		if b < 33 || b > 126 {
			return false
		}
	}
	return true
}

// The envelope is client transport-neutral. Existing provider validators still
// own provider business rules, pointer zero values and the original pricing.
func DecodeMediaTaskRequest(body []byte) (dto.MediaTaskRequest, []byte, string, error) {
	var req dto.MediaTaskRequest
	if len(body) > int(MaxDirectImageResponseBytes) || common.Unmarshal(body, &req) != nil {
		return req, nil, "", errors.New("invalid media task JSON")
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(body, &fields) != nil {
		return req, nil, "", errors.New("invalid media task JSON")
	}
	for field := range fields {
		switch field {
		case "task_ref", "media_type", "model", "operation", "input", "options", "async", "webhook":
		default:
			return req, nil, "", fmt.Errorf("unsupported media task field %s", field)
		}
	}
	if rawAsync, hasAsync := fields["async"]; hasAsync && string(rawAsync) != "null" {
		var asyncFlag bool
		if common.Unmarshal(rawAsync, &asyncFlag) != nil {
			return req, nil, "", errors.New("invalid media task async flag")
		}
		req.Async = asyncFlag
	}
	if rawWebhook, hasWebhook := fields["webhook"]; hasWebhook && string(rawWebhook) != "null" {
		var webhookFields map[string]json.RawMessage
		if common.Unmarshal(rawWebhook, &webhookFields) != nil || webhookFields == nil {
			return req, nil, "", errors.New("invalid media task webhook")
		}
		for key := range webhookFields {
			if key != "url" && key != "secret" {
				return req, nil, "", fmt.Errorf("unsupported media webhook field %s", key)
			}
		}
		if err := ValidateMediaWebhookConfig(req.Webhook); err != nil {
			return req, nil, "", err
		}
		req.Webhook.URL = strings.TrimSpace(req.Webhook.URL)
	} else {
		req.Webhook = nil
	}
	if _, hasTaskRef := fields["task_ref"]; hasTaskRef && !ValidMediaTaskRef(req.TaskRef) {
		return req, nil, "", errors.New("invalid task_ref")
	}
	if (req.MediaType != "image" && req.MediaType != "video" && req.MediaType != "upscale" && req.MediaType != "audio") || strings.TrimSpace(req.Model) == "" {
		return req, nil, "", errors.New("supported media_type and model are required")
	}
	if req.MediaType == "image" && req.Operation != "generate" && req.Operation != "edit" {
		return req, nil, "", errors.New("unsupported image operation")
	}
	input := map[string]json.RawMessage{}
	if common.Unmarshal(fields["input"], &input) != nil {
		return req, nil, "", errors.New("invalid media task input")
	}
	for field := range input {
		if field != "prompt" && field != "references" {
			return req, nil, "", fmt.Errorf("unsupported media input field %s", field)
		}
	}
	if req.MediaType == "audio" {
		return decodeManagedAudioRequest(req)
	}
	if req.MediaType == "video" {
		return decodeManagedVideoRequest(req, input)
	}
	if req.MediaType == "upscale" {
		return decodeManagedUpscaleRequest(req, input)
	}
	out := map[string]json.RawMessage{}
	for key, value := range req.Options {
		switch key {
		case "delivery":
			var rawDelivery string
			if common.Unmarshal(value, &rawDelivery) != nil {
				return req, nil, "", errors.New("invalid image delivery option; use direct or managed")
			}
			if _, err := NormalizeImageDeliveryOption(rawDelivery); err != nil {
				return req, nil, "", err
			}
			// Delivery preference is gateway-only; never forward it to upstream providers.
			continue
		case "n", "size", "quality", "style", "background", "output_format", "output_compression", "moderation", "partial_images", "stream", "layer_decomposition", "layer_decomposition_options", "sequential_image_generation", "sequential_image_generation_options", "optimize_prompt_options", "safety_identifier", "logo_add", "watermark", "input_fidelity", "seed", "revise", "footnote", "complexity", "frame_count", "frame_duration_ms", "svg", "aspect_ratio", "resolution", "result_type", "series_amount", "prompt_extend", "prompt_extend_mode", "enable_thinking", "consistent_edit", "negative_prompt", "force_rgba":
		case "thinking_level", "task":
			if !constant.IsNanoBanana3Model(req.Model) {
				return req, nil, "", fmt.Errorf("unsupported media option %s", key)
			}
		case "skill", "length", "style_refer_image", "subject_refer_image":
			if !constant.IsKlingLongImageModel(req.Model) {
				return req, nil, "", fmt.Errorf("unsupported media option %s", key)
			}
		case "elements":
			if !constant.IsKlingStandardImageModel(req.Model) {
				return req, nil, "", fmt.Errorf("unsupported media option %s", key)
			}
		default:
			return req, nil, "", fmt.Errorf("unsupported media option %s", key)
		}
		out[key] = value
	}
	if raw, ok := out["stream"]; ok {
		var stream bool
		if common.Unmarshal(raw, &stream) != nil || stream {
			return req, nil, "", errors.New("media tasks return results through task queries; stream must be false")
		}
	}
	if raw, ok := out["n"]; ok {
		var n uint
		if common.Unmarshal(raw, &n) != nil || n < 1 || n > dto.MaxImageN {
			return req, nil, "", errors.New("invalid image output count")
		}
	}
	for _, optKey := range []string{"style_refer_image", "subject_refer_image"} {
		if rawOpt, ok := out[optKey]; ok && string(rawOpt) != "null" {
			var optURL string
			if common.Unmarshal(rawOpt, &optURL) != nil || !IsDirectMediaOrPrivateRefHTTPS(optURL, "image") {
				return req, nil, "", fmt.Errorf("%s requires a public HTTPS URL", optKey)
			}
		}
	}
	out["model"], _ = common.Marshal(req.Model)
	out["prompt"], _ = common.Marshal(req.Input.Prompt)
	references := []string{}
	mask := ""
	styleRef := ""
	subjectRef := ""
	if raw, exists := input["references"]; exists && string(raw) != "null" {
		var items []map[string]json.RawMessage
		if common.Unmarshal(raw, &items) != nil {
			return req, nil, "", errors.New("invalid media references")
		}
		for _, item := range items {
			for key := range item {
				if key != "kind" && key != "role" && key != "url" {
					return req, nil, "", errors.New("unsupported media reference field")
				}
			}
		}
	}
	for _, ref := range req.Input.References {
		if ref.Kind != "image" || !IsDirectMediaOrPrivateRefHTTPS(ref.URL, "image") {
			return req, nil, "", errors.New("image references require public HTTPS URLs")
		}
		switch ref.Role {
		case "reference":
			references = append(references, ref.URL)
		case "mask":
			if mask != "" {
				return req, nil, "", errors.New("only one mask is supported")
			}
			mask = ref.URL
		case "style_refer_image":
			if !constant.IsKlingLongImageModel(req.Model) {
				return req, nil, "", errors.New("unsupported image reference role")
			}
			if styleRef != "" {
				return req, nil, "", errors.New("only one style_refer_image is supported")
			}
			styleRef = ref.URL
		case "subject_refer_image":
			if !constant.IsKlingLongImageModel(req.Model) {
				return req, nil, "", errors.New("unsupported image reference role")
			}
			if subjectRef != "" {
				return req, nil, "", errors.New("only one subject_refer_image is supported")
			}
			subjectRef = ref.URL
		default:
			return req, nil, "", errors.New("unsupported image reference role")
		}
	}
	if len(references) > 128 {
		return req, nil, "", errors.New("too many image references")
	}
	hasAnyRef := len(references) > 0 || styleRef != "" || subjectRef != ""
	path := "/v1/images/generations"
	if req.Operation == "edit" {
		path = "/v1/images/edits"
		if !hasAnyRef {
			return req, nil, "", errors.New("image edit requires a reference")
		}
	} else if hasAnyRef || mask != "" {
		return req, nil, "", errors.New("references require the edit operation")
	}
	if len(references) > 0 {
		out["image"], _ = common.Marshal(references)
	}
	if styleRef != "" {
		if _, exists := out["style_refer_image"]; exists {
			return req, nil, "", errors.New("style_refer_image cannot be specified in both references and options")
		}
		out["style_refer_image"], _ = common.Marshal(styleRef)
	}
	if subjectRef != "" {
		if _, exists := out["subject_refer_image"]; exists {
			return req, nil, "", errors.New("subject_refer_image cannot be specified in both references and options")
		}
		out["subject_refer_image"], _ = common.Marshal(subjectRef)
	}
	if mask != "" {
		out["mask"], _ = common.Marshal(mask)
	}
	normalized, err := common.Marshal(out)
	return req, normalized, path, err
}
