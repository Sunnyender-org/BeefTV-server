package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// Convert only transport. The existing selected video adapter owns model
// capabilities, provider fields, pricing and the original durable submission.
func decodeManagedVideoRequest(req dto.MediaTaskRequest, input map[string]json.RawMessage) (dto.MediaTaskRequest, []byte, string, error) {
	fail := func(message string) (dto.MediaTaskRequest, []byte, string, error) {
		return req, nil, "", errors.New(message)
	}
	if seedSpec, isSeedAudio := ratio_setting.SeedAudioForModel(req.Model); isSeedAudio {
		if seedSpec.MediaType != "video" || req.Operation != seedSpec.Operation {
			return fail("requested operation is not supported by this model")
		}
	}
	if ratio_setting.IsSelfHostedVideoDepthModel(req.Model) && req.Operation != "depth_capture" {
		return fail("requested operation is not supported by this model")
	}
	switch req.Operation {
	case "text_to_video", "image_to_video", "reference_to_video", "audio_to_video", "edit", "inpaint", "replace_element", "style_transfer", "extend", "draft_to_final", "subtitle_erase", "watermark_erase", "privacy_protect", "smart_erase", "video_translation", "depth_capture":
	default:
		return fail("unsupported video operation")
	}
	out := map[string]json.RawMessage{}
	for key, value := range req.Options {
		switch key {
		case "delivery":
			var rawDelivery string
			if common.Unmarshal(value, &rawDelivery) != nil {
				return fail("invalid video delivery option; use direct or managed")
			}
			if _, err := NormalizeVideoDeliveryOption(rawDelivery); err != nil {
				return fail(err.Error())
			}
			// Delivery preference is gateway-only; never forward it to upstream providers.
			continue
		case "seconds", "duration", "size", "resolution", "aspect_ratio", "ratio", "generate_audio", "audio", "dynamic_range", "watermark", "draft", "draft_task_id", "return_last_frame", "reference_task_type", "seed", "enhance_prompt", "prompt_extend", "mode", "middle_frame_time", "prompt_expansion_mode", "scene_preset", "damage_level", "enable_safety_checker", "tools", "web_search", "erase_type", "erase_method", "subtitle_model", "watermark_model", "privacy_model", "privacy_targets", "region", "auto_areas", "custom_areas", "ocr_extract", "subtitle_lang", "subtitle_format", "translate", "translate_dst_lang", "subtitle_embed_id", "use_original_pos", "use_original_size":
		case "elements", "voices":
			if !constant.IsKlingV4VideoModel(req.Model) || constant.IsKlingV45PreviewModel(req.Model) {
				return fail(fmt.Sprintf("unsupported video option %s", key))
			}
		case "prompt_mode":
			if !constant.IsKlingV45PreviewModel(req.Model) {
				return fail(fmt.Sprintf("unsupported video option %s", key))
			}
		case "blender_url", "previous_task_id":
			if !ratio_setting.IsTokenHubPrevisModel("", req.Model) {
				return fail(fmt.Sprintf("unsupported video option %s", key))
			}
		case "omni_reference_task_type":
			if !isManagedSeedanceVideoModel(req.Model) {
				return fail(fmt.Sprintf("unsupported video option %s", key))
			}
		case "edit_mode", "target_query", "edit_box", "edit_point", "edit_dx", "edit_dy", "target_rgb", "preserve_audio":
			if req.Model != ratio_setting.FalH3BeefTVModel || (req.Operation != "inpaint" && req.Operation != "replace_element") {
				return fail(fmt.Sprintf("unsupported video option %s", key))
			}
		case "target_language", "dialogue_enhancement", "glossaries", "subtitle_url", "output_format", "sample_rate":
			if req.Operation != "video_translation" && !(key == "output_format" && (req.Operation == "depth_capture" || ratio_setting.IsHappyWanVideoModel(req.Model) || isManagedVideoOutputFormatSupported(req.Model))) {
				return fail(fmt.Sprintf("unsupported video option %s", key))
			}
		default:
			return fail(fmt.Sprintf("unsupported video option %s", key))
		}
		out[key] = value
	}
	if rawWebSearch, hasWebSearch := out["web_search"]; hasWebSearch {
		delete(out, "web_search")
		if string(rawWebSearch) != "null" {
			var enabled bool
			if common.Unmarshal(rawWebSearch, &enabled) != nil {
				return fail("invalid web_search option")
			}
			if enabled {
				if rawTools, hasTools := out["tools"]; hasTools && string(rawTools) != "null" {
					return fail("web_search cannot be combined with tools")
				}
				out["tools"] = json.RawMessage(`[{"type":"web_search"}]`)
			}
		}
	}
	if rawTools, hasTools := out["tools"]; hasTools {
		if string(rawTools) == "null" {
			delete(out, "tools")
		} else {
			if req.Operation != "text_to_video" || len(req.Input.References) > 0 {
				return fail("web_search is only supported for text_to_video without references")
			}
			var tools []map[string]any
			if common.Unmarshal(rawTools, &tools) != nil || len(tools) != 1 || len(tools[0]) != 1 || tools[0]["type"] != "web_search" {
				return fail("tools only supports [{\"type\":\"web_search\"}]")
			}
		}
	}
	if raw, exists := input["references"]; exists && string(raw) != "null" {
		var items []map[string]json.RawMessage
		if common.Unmarshal(raw, &items) != nil {
			return fail("invalid media references")
		}
		for _, item := range items {
			for key := range item {
				if key != "kind" && key != "role" && key != "url" {
					return fail("unsupported media reference field")
				}
			}
		}
	}
	if req.Operation == "subtitle_erase" || req.Operation == "watermark_erase" || req.Operation == "privacy_protect" || req.Operation == "smart_erase" {
		if req.Input.Prompt != "" || len(req.Input.References) != 1 {
			return fail(req.Operation + " requires one source video reference and no prompt")
		}
		ref := req.Input.References[0]
		if ref.Kind != "video" || (ref.Role != "source" && ref.Role != "reference" && ref.Role != "reference_video") || !IsDirectMediaOrPrivateRefHTTPS(ref.URL, "video") {
			return fail(req.Operation + " requires a public HTTPS video source")
		}
		out["model"], _ = common.Marshal(req.Model)
		out["operation"], _ = common.Marshal(req.Operation)
		out["video_url"], _ = common.Marshal(ref.URL)
		body, err := common.Marshal(out)
		return req, body, "/v1/video-subtitle-erase/tasks", err
	}
	if req.Operation == "video_translation" {
		if spec, ok := ratio_setting.SeedAudioForModel(req.Model); !ok || spec.MediaType != "video" || spec.Operation != "video_translation" {
			return fail("requested operation is not supported by this model")
		}
		if req.Input.Prompt != "" || len(req.Input.References) == 0 || len(req.Input.References) > 2 {
			return fail("video_translation requires one source video reference and optional subtitle reference")
		}
		videoURL := ""
		subtitleURL := ""
		for _, ref := range req.Input.References {
			if !IsDirectMediaOrPrivateRefHTTPS(ref.URL, ref.Kind) {
				return fail("video_translation references require public HTTPS URLs")
			}
			switch ref.Kind {
			case "video":
				if ref.Role != "" && ref.Role != "source" && ref.Role != "reference" && ref.Role != "reference_video" {
					return fail("video_translation requires a valid video reference role")
				}
				if videoURL != "" {
					return fail("video_translation accepts exactly one video reference")
				}
				videoURL = ref.URL
			case "subtitle":
				if ref.Role != "" && ref.Role != "subtitle" && ref.Role != "reference" {
					return fail("video_translation requires a valid subtitle reference role")
				}
				if subtitleURL != "" {
					return fail("video_translation accepts at most one subtitle reference")
				}
				subtitleURL = ref.URL
			default:
				return fail("video_translation only accepts video and subtitle references")
			}
		}
		if videoURL == "" {
			return fail("video_translation requires a source video reference")
		}
		out["model"], _ = common.Marshal(req.Model)
		out["operation"], _ = common.Marshal(req.Operation)
		out["video_url"], _ = common.Marshal(videoURL)
		if subtitleURL != "" {
			if _, hasOpt := out["subtitle_url"]; hasOpt {
				return fail("video_translation cannot specify both subtitle reference and subtitle_url option")
			}
			out["subtitle_url"], _ = common.Marshal(subtitleURL)
		} else if rawSubOpt, hasOpt := out["subtitle_url"]; hasOpt && string(rawSubOpt) != "null" {
			var optURL string
			if common.Unmarshal(rawSubOpt, &optURL) != nil || !IsDirectMediaOrPrivateRefHTTPS(optURL, "subtitle") {
				return fail("video_translation subtitle_url must be a public HTTPS URL")
			}
		}
		body, err := common.Marshal(out)
		return req, body, "/v1/videos", err
	}
	if req.Operation == "depth_capture" {
		if !ratio_setting.IsSelfHostedVideoDepthModel(req.Model) {
			return fail("requested operation is not supported by this model")
		}
		if rawFormat, hasFormat := out["output_format"]; hasFormat {
			var format string
			if common.Unmarshal(rawFormat, &format) != nil || !strings.EqualFold(strings.TrimSpace(format), "mp4") {
				return fail("depth_capture only supports mp4 output_format")
			}
			delete(out, "output_format")
		}
		if len(out) > 0 {
			return fail("depth_capture does not accept extra video options")
		}
		if req.Input.Prompt != "" || len(req.Input.References) != 1 {
			return fail("depth_capture requires one source video reference and no prompt")
		}
		ref := req.Input.References[0]
		if ref.Kind != "video" || (ref.Role != "" && ref.Role != "source" && ref.Role != "reference" && ref.Role != "reference_video") || !IsDirectMediaOrPrivateRefHTTPS(ref.URL, "video") {
			return fail("depth_capture requires a public HTTPS video source")
		}
		out["model"], _ = common.Marshal(req.Model)
		out["operation"], _ = common.Marshal(req.Operation)
		out["video_url"], _ = common.Marshal(ref.URL)
		body, err := common.Marshal(out)
		return req, body, "/v1/videos", err
	}
	isKlingV4 := constant.IsKlingV4VideoModel(req.Model) && !constant.IsKlingV45PreviewModel(req.Model)
	content := []map[string]any{}
	frames := map[string]bool{}
	for _, ref := range req.Input.References {
		if !IsDirectMediaOrPrivateRefHTTPS(ref.URL, ref.Kind) {
			return fail("video references require public HTTPS URLs")
		}
		role := ref.Role
		switch ref.Kind {
		case "image", "video", "audio":
		default:
			return fail("unsupported video reference kind")
		}
		if role == "reference" {
			role = "reference_" + ref.Kind
		}
		if isKlingV4 && ref.Kind == "video" && (role == "base_video" || role == "source" || role == "edit_video") {
			role = "base_video"
		} else if req.Model == ratio_setting.FalH3BeefTVModel && (req.Operation == "inpaint" || req.Operation == "replace_element") && ref.Kind == "video" && (role == "" || role == "video" || role == "source" || role == "edit_video") {
			role = "reference_video"
		} else if role != "reference_"+ref.Kind {
			if ref.Kind != "image" || (role != "first_frame" && role != "last_frame" && role != "middle_frame") {
				return fail("video reference kind and role disagree")
			}
			// Kling 4.0 supports multiple middle_frame keyframes (up to 10 total frames).
			if !(isKlingV4 && role == "middle_frame") {
				if frames[role] {
					return fail("duplicate video frame role")
				}
				frames[role] = true
			}
		}
		kind := ref.Kind + "_url"
		content = append(content, map[string]any{"type": kind, "role": role, kind: map[string]string{"url": ref.URL}})
	}
	hasKlingRefOptions := false
	if isKlingV4 {
		for _, optKey := range []string{"elements", "voices"} {
			if rawOpt, exists := out[optKey]; exists && len(rawOpt) > 0 && string(rawOpt) != "null" && string(rawOpt) != "[]" {
				hasKlingRefOptions = true
				break
			}
		}
	}
	hasPrevisContextOption := false
	if ratio_setting.IsTokenHubPrevisModel("", req.Model) {
		for _, optKey := range []string{"blender_url", "previous_task_id"} {
			if rawOpt, exists := out[optKey]; exists && len(rawOpt) > 0 && string(rawOpt) != "null" && string(rawOpt) != `""` {
				hasPrevisContextOption = true
				break
			}
		}
	}
	if (req.Operation == "text_to_video" || req.Operation == "draft_to_final") && (len(content) != 0 || hasKlingRefOptions) {
		return fail(req.Operation + " does not accept references")
	}
	if req.Operation != "text_to_video" && req.Operation != "draft_to_final" && len(content) == 0 && !hasKlingRefOptions && !(req.Operation == "edit" && hasPrevisContextOption) {
		return fail("selected video operation requires references")
	}
	if req.Operation == "draft_to_final" {
		rawDraftID, exists := out["draft_task_id"]
		var draftID string
		if !exists || common.Unmarshal(rawDraftID, &draftID) != nil || draftID == "" {
			return fail("draft_to_final requires options.draft_task_id")
		}
	}
	out["model"], _ = common.Marshal(req.Model)
	if req.Operation != "draft_to_final" || req.Input.Prompt != "" {
		out["prompt"], _ = common.Marshal(req.Input.Prompt)
	}
	out["operation"], _ = common.Marshal(req.Operation)
	if len(content) > 0 {
		out["content"], _ = common.Marshal(content)
	}
	body, err := common.Marshal(out)
	return req, body, "/v1/videos", err
}

func isManagedVideoOutputFormatSupported(modelName string) bool {
	trimmed := strings.TrimSpace(modelName)
	if trimmed == "" {
		return false
	}
	if spec, ok := ratio_setting.ConfiguredVideoModel(trimmed); ok && len(spec.OutputFormats) > 0 {
		return true
	}
	if spec, ok := ratio_setting.ResolveEnterpriseVideoModel(trimmed); ok && len(spec.OutputFormats) > 0 {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "seedance-2.5") || strings.Contains(lower, "seedance-2-5")
}

func isManagedSeedanceVideoModel(modelName string) bool {
	trimmed := strings.TrimSpace(modelName)
	if trimmed == "" {
		return false
	}
	if spec, ok := ratio_setting.ConfiguredVideoModel(trimmed); ok && spec.Payload == "seedance" {
		return true
	}
	if spec, ok := ratio_setting.ResolveEnterpriseVideoModel(trimmed); ok && spec.Payload == "seedance" {
		return true
	}
	return strings.Contains(strings.ToLower(trimmed), "seedance")
}
