package ali

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// ValidateHappyWanReferenceVideos enforces HappyWan's 200 MiB per-video ceiling
// for BeefAPI-owned transient video URLs.
func ValidateHappyWanReferenceVideos(ctx context.Context, plan *AliVideoRequest) error {
	if plan == nil {
		return nil
	}
	for _, media := range plan.Input.Media {
		if media.Type != "reference_video" {
			continue
		}
		if err := service.ValidateOwnedReferenceVideoMaxBytes(ctx, media.URL, ratio_setting.HappyWanMaxVideoBytes); err != nil {
			return err
		}
	}
	return nil
}

func happyWanMetadataHasDuration(req relaycommon.TaskSubmitReq) bool {
	if req.Metadata == nil {
		return false
	}
	if params, ok := req.Metadata["parameters"].(map[string]any); ok {
		if _, exists := params["duration"]; exists {
			return true
		}
	}
	return false
}

func normalizeHappyWanRequest(body *AliVideoRequest, req relaycommon.TaskSubmitReq) error {
	p := body.Parameters
	if p == nil {
		return fmt.Errorf("happywan parameters are required")
	}
	// HappyWan does not document prompt_extend or seed; clear adaptor defaults
	// so undocumented parameters are never sent to DashScope.
	p.PromptExtend = nil
	p.Seed = nil

	if p.Size != "" {
		sizes := map[string][2]string{
			// Official HappyWan pixel table
			"854*480": {"480P", "16:9"}, "752*560": {"480P", "4:3"}, "640*640": {"480P", "1:1"},
			"560*752": {"480P", "3:4"}, "480*854": {"480P", "9:16"}, "992*432": {"480P", "21:9"},
			"1280*720": {"720P", "16:9"}, "1112*834": {"720P", "4:3"}, "960*960": {"720P", "1:1"},
			"834*1112": {"720P", "3:4"}, "720*1280": {"720P", "9:16"}, "1470*630": {"720P", "21:9"},
			"1920*1080": {"1080P", "16:9"}, "1664*1248": {"1080P", "4:3"}, "1440*1440": {"1080P", "1:1"},
			"1248*1664": {"1080P", "3:4"}, "1080*1920": {"1080P", "9:16"}, "2206*946": {"1080P", "21:9"},
			// Official HappyWan-Prime 4K pixel table
			"3840*2160": {"4K", "16:9"}, "4096*2160": {"4K", "DCI"}, "3336*2502": {"4K", "4:3"},
			"2880*2880": {"4K", "1:1"}, "2502*3336": {"4K", "3:4"}, "2160*3840": {"4K", "9:16"},
			"4410*1890": {"4K", "21:9"},
			// Legacy Wan pixel aliases
			"832*480": {"480P", "16:9"}, "480*832": {"480P", "9:16"}, "624*624": {"480P", "1:1"},
			"1088*832": {"720P", "4:3"}, "832*1088": {"720P", "3:4"},
			"1632*1248": {"1080P", "4:3"}, "1248*1632": {"1080P", "3:4"},
		}
		dims, ok := sizes[strings.ReplaceAll(strings.ToLower(p.Size), "x", "*")]
		if !ok {
			return fmt.Errorf("unsupported happywan size")
		}
		p.Resolution = dims[0]
		if p.Ratio == "" {
			p.Ratio = dims[1]
		}
		p.Size = ""
	}

	normalizedRes := ratio_setting.NormalizeAliOmniResolution(p.Resolution)
	if normalizedRes == "" {
		if ratio_setting.AliOmniSupports4K(body.Model) {
			return fmt.Errorf("happywan-prime supports 480p, 720p, 1080p or 4k")
		}
		return fmt.Errorf("happywan supports 480p, 720p or 1080p")
	}
	if _, supported := ratio_setting.AliOmniResolutionRatio(body.Model, normalizedRes); !supported {
		if ratio_setting.AliOmniSupports4K(body.Model) {
			return fmt.Errorf("happywan-prime supports 480p, 720p, 1080p or 4k")
		}
		return fmt.Errorf("happywan supports 480p, 720p or 1080p; 4K requires happywan-prime")
	}
	p.Resolution = normalizedRes

	rawDynamicRange := strings.TrimSpace(p.DynamicRange)
	dynamicRangeExplicit := rawDynamicRange != ""
	if req.DynamicRange != nil {
		rawDynamicRange = strings.TrimSpace(*req.DynamicRange)
		dynamicRangeExplicit = rawDynamicRange != ""
	} else if req.Metadata != nil {
		if value, exists := req.Metadata["dynamic_range"]; exists && value != nil {
			s, ok := value.(string)
			if !ok {
				return fmt.Errorf("dynamic_range must be a string")
			}
			rawDynamicRange = strings.TrimSpace(s)
			dynamicRangeExplicit = rawDynamicRange != ""
		}
	}
	normalizedDR, validDR := ratio_setting.NormalizeAliDynamicRange(rawDynamicRange)
	if !validDR {
		return fmt.Errorf("happywan dynamic_range must be sdr or hdr")
	}
	if normalizedDR == "hdr" && !ratio_setting.AliOmniSupportsHDR(body.Model, p.Resolution) {
		return fmt.Errorf("happywan dynamic_range hdr is only supported on happywan-prime at 4K resolution")
	}
	if p.Resolution == "4K" && ratio_setting.AliOmniSupports4K(body.Model) {
		if normalizedDR == "hdr" || dynamicRangeExplicit {
			p.DynamicRange = normalizedDR
		} else {
			p.DynamicRange = ""
		}
	} else {
		p.DynamicRange = ""
	}

	if req.AspectRatio != nil {
		p.Ratio = *req.AspectRatio
	}
	if req.Ratio != nil {
		p.Ratio = *req.Ratio
	}
	p.Ratio = strings.TrimSpace(p.Ratio)
	if p.Ratio == "" {
		p.Ratio = ratio_setting.HappyWanDefaultRatio
	}
	switch strings.ToLower(p.Ratio) {
	case "adaptive":
		p.Ratio = "adaptive"
	case "uhd":
		p.Ratio = "UHD"
	case "dci":
		p.Ratio = "DCI"
	}
	if ratio_setting.HappyWanIs4KOnlyRatio(p.Ratio) {
		if p.Resolution != "4K" || !ratio_setting.AliOmniSupports4K(body.Model) {
			return fmt.Errorf("happywan %s ratio requires 4K resolution on happywan-prime", p.Ratio)
		}
	} else if !common.StringsContains(ratio_setting.HappyWanRatios(), p.Ratio) {
		return fmt.Errorf("unsupported happywan ratio")
	}

	operation, counts, err := normalizeHappyWanMedia(body, req)
	if err != nil {
		return err
	}

	if err := normalizeHappyWanTaskTypeAndOptions(body, req, operation, counts); err != nil {
		return err
	}

	explicitDuration := req.HasDuration() || req.Seconds != "" || happyWanMetadataHasDuration(req)
	if req.HasDuration() && req.Duration != -1 && (req.Duration < ratio_setting.HappyWanMinDuration || req.Duration > ratio_setting.HappyWanMaxDuration) {
		return fmt.Errorf("happywan duration must be -1 or between %d and %d seconds", ratio_setting.HappyWanMinDuration, ratio_setting.HappyWanMaxDuration)
	}
	if p.ReferenceTaskType == "edit" {
		if !explicitDuration {
			p.Duration = -1
		} else if p.Duration != -1 {
			return fmt.Errorf("happywan edit task requires duration -1")
		}
	} else if p.Duration != -1 && (p.Duration < ratio_setting.HappyWanMinDuration || p.Duration > ratio_setting.HappyWanMaxDuration) {
		return fmt.Errorf("happywan duration must be -1 or between %d and %d seconds", ratio_setting.HappyWanMinDuration, ratio_setting.HappyWanMaxDuration)
	}

	if p.Audio == nil {
		defaultAudio := ratio_setting.HappyWanDefaultAudio
		p.Audio = &defaultAudio
	}
	body.Input.Prompt = rewriteWan3ReferenceMentions(body.Input.Prompt, counts)
	return nil
}

func normalizeHappyWanMedia(body *AliVideoRequest, req relaycommon.TaskSubmitReq) (string, map[string]int, error) {
	operation := ""
	if req.Operation != nil {
		operation = strings.ToLower(strings.TrimSpace(*req.Operation))
	} else if req.Metadata != nil {
		if rawOp, ok := req.Metadata["operation"].(string); ok {
			operation = strings.ToLower(strings.TrimSpace(rawOp))
		}
	}
	switch operation {
	case "", "text_to_video", "image_to_video", "reference_to_video", "extend", "inpaint", "replace_element", "style_transfer":
	default:
		return "", nil, fmt.Errorf("unsupported happywan operation")
	}

	if len(req.Content) > 0 && string(req.Content) != "null" {
		var items []any
		if err := common.Unmarshal(req.Content, &items); err != nil {
			return "", nil, fmt.Errorf("invalid happywan content")
		}
		raw := map[string]any{"content": items, "metadata": req.Metadata}
		if req.Operation != nil {
			raw["operation"] = *req.Operation
		}
		parsedOp, err := relaycommon.VideoOperation(raw)
		if err != nil {
			return "", nil, err
		}
		if parsedOp != "" {
			operation = strings.ToLower(strings.TrimSpace(parsedOp))
		}
		parsed, _, err := relaycommon.ParseVideoContent(raw)
		if err != nil {
			return "", nil, err
		}
		if len(req.Media) > 0 || len(body.Input.Media) > 0 || req.Image != "" || len(req.Images) > 0 || body.Input.ImgURL != "" || body.Input.FirstFrameURL != "" || body.Input.LastFrameURL != "" || body.Input.AudioURL != "" {
			return "", nil, fmt.Errorf("supply happywan media once")
		}
		if operation == "text_to_video" && len(parsed) > 0 || operation != "" && operation != "text_to_video" && len(parsed) == 0 {
			return "", nil, fmt.Errorf("happywan operation and references disagree")
		}
		hasExplicitFrameRole := false
		for _, item := range parsed {
			if item.Role == "first_frame" || item.Role == "last_frame" {
				hasExplicitFrameRole = true
				break
			}
		}
		for i, item := range parsed {
			role := item.Role
			if role == "" {
				role = "reference_" + strings.TrimSuffix(item.Kind, "_url")
			}
			if operation == "image_to_video" {
				if item.Kind != "image_url" || len(parsed) > 2 {
					return "", nil, fmt.Errorf("happywan image_to_video accepts at most two frame images")
				}
				if !hasExplicitFrameRole && (role == "reference_image" || item.Role == "") {
					role = "first_frame"
					if i == 1 {
						role = "last_frame"
					}
				}
			}
			if (operation == "reference_to_video" || operation == "extend" || operation == "inpaint" || operation == "replace_element" || operation == "style_transfer") &&
				(role == "first_frame" || role == "last_frame") {
				return "", nil, fmt.Errorf("happywan reference/edit/extend mode cannot use frame roles")
			}
			body.Input.Media = append(body.Input.Media, AliVideoMedia{Type: role, URL: item.URL})
		}
	}
	if len(req.Media) > 0 && string(req.Media) != "null" {
		if len(body.Input.Media) > 0 {
			return "", nil, fmt.Errorf("supply media once")
		}
		if err := common.Unmarshal(req.Media, &body.Input.Media); err != nil {
			return "", nil, fmt.Errorf("invalid happywan media")
		}
	}
	images := req.Images
	if len(images) == 0 && req.Image != "" {
		images = []string{req.Image}
	}
	if len(images) == 0 && body.Input.ImgURL != "" {
		images = []string{body.Input.ImgURL}
	}
	if len(images) > 0 {
		if len(body.Input.Media) > 0 {
			return "", nil, fmt.Errorf("do not mix images and media")
		}
		for i, u := range images {
			kind := "reference_image"
			if len(images) <= 2 && operation != "reference_to_video" {
				kind = "first_frame"
				if i == 1 {
					kind = "last_frame"
				}
			}
			body.Input.Media = append(body.Input.Media, AliVideoMedia{Type: kind, URL: u})
		}
	}
	if body.Input.FirstFrameURL != "" {
		body.Input.Media = append(body.Input.Media, AliVideoMedia{Type: "first_frame", URL: body.Input.FirstFrameURL})
	}
	if body.Input.LastFrameURL != "" {
		body.Input.Media = append(body.Input.Media, AliVideoMedia{Type: "last_frame", URL: body.Input.LastFrameURL})
	}
	if body.Input.AudioURL != "" {
		body.Input.Media = append(body.Input.Media, AliVideoMedia{Type: "reference_audio", URL: body.Input.AudioURL})
	}

	if strings.TrimSpace(body.Input.Prompt) == "" && len(body.Input.Media) == 0 {
		return "", nil, fmt.Errorf("happywan requires at least prompt or media")
	}

	counts := map[string]int{}
	limits := ratio_setting.HappyWanMediaLimits()
	for _, m := range body.Input.Media {
		maxCount, ok := limits[m.Type]
		if !ok || strings.TrimSpace(m.URL) == "" {
			return "", nil, fmt.Errorf("invalid happywan media type or URL")
		}
		counts[m.Type]++
		if counts[m.Type] > maxCount {
			return "", nil, fmt.Errorf("too many happywan %s items", m.Type)
		}
		u, err := url.Parse(m.URL)
		allowData := m.Type == "first_frame" || m.Type == "last_frame" || m.Type == "reference_image" || m.Type == "reference_audio"
		if err != nil || !(((u.Scheme == "https" || u.Scheme == "http") && u.Host != "") || (u.Scheme == "data" && allowData)) {
			return "", nil, fmt.Errorf("unsupported happywan media URL")
		}
	}
	// HappyWan supports first_frame alone, last_frame alone, or both together,
	// but frame roles and reference roles are mutually exclusive.
	frameCount := counts["first_frame"] + counts["last_frame"]
	if frameCount > 0 && len(body.Input.Media) > frameCount {
		return "", nil, fmt.Errorf("frame and reference modes cannot be mixed")
	}
	if operation == "text_to_video" && len(body.Input.Media) > 0 {
		return "", nil, fmt.Errorf("happywan text_to_video does not accept media")
	}
	if operation == "image_to_video" && (frameCount == 0 || frameCount != len(body.Input.Media)) {
		return "", nil, fmt.Errorf("happywan image_to_video requires first_frame and/or last_frame images")
	}

	body.Input.ImgURL = ""
	body.Input.FirstFrameURL = ""
	body.Input.LastFrameURL = ""
	body.Input.AudioURL = ""
	return operation, counts, nil
}

func normalizeHappyWanTaskTypeAndOptions(body *AliVideoRequest, req relaycommon.TaskSubmitReq, operation string, counts map[string]int) error {
	p := body.Parameters

	if req.Watermark != nil {
		p.Watermark = req.Watermark
	}
	if req.Audio != nil && req.GenerateAudio == nil {
		p.Audio = req.Audio
	}
	if req.ReturnLastFrame != nil {
		val := bool(*req.ReturnLastFrame)
		p.ReturnLastFrame = &val
	} else if req.Metadata != nil {
		if value, exists := req.Metadata["return_last_frame"]; exists {
			encoded, _ := common.Marshal(value)
			var ret bool
			if common.Unmarshal(encoded, &ret) != nil {
				return fmt.Errorf("return_last_frame must be boolean")
			}
			p.ReturnLastFrame = &ret
		}
	}

	if req.OutputFormat != nil {
		p.OutputFormat = *req.OutputFormat
	} else if p.OutputFormat == "" && req.Metadata != nil {
		if value, exists := req.Metadata["output_format"]; exists {
			s, ok := value.(string)
			if !ok {
				return fmt.Errorf("output_format must be a string")
			}
			p.OutputFormat = s
		}
	}
	if p.OutputFormat != "" {
		trimmedFmt := strings.ToLower(strings.TrimSpace(p.OutputFormat))
		if trimmedFmt != "mp4" && trimmedFmt != "mov" {
			return fmt.Errorf("happywan output_format must be mp4 or mov")
		}
		if p.Resolution == "4K" && trimmedFmt != "mp4" {
			return fmt.Errorf("happywan 4K only supports mp4 output_format")
		}
		p.OutputFormat = trimmedFmt
	}

	taskType := strings.ToLower(strings.TrimSpace(p.ReferenceTaskType))
	if req.ReferenceTaskType != nil {
		taskType = strings.ToLower(strings.TrimSpace(*req.ReferenceTaskType))
	} else if taskType == "" && req.Metadata != nil {
		if value, exists := req.Metadata["reference_task_type"]; exists {
			s, ok := value.(string)
			if !ok {
				return fmt.Errorf("reference_task_type must be a string")
			}
			taskType = strings.ToLower(strings.TrimSpace(s))
		}
	}
	if taskType != "" {
		switch taskType {
		case "auto", "reference", "edit", "extend":
		default:
			return fmt.Errorf("unsupported happywan reference_task_type")
		}
	}

	switch operation {
	case "text_to_video", "image_to_video":
		if taskType != "" && taskType != "auto" {
			return fmt.Errorf("happywan %s requires reference_task_type auto", operation)
		}
		taskType = "auto"
	case "reference_to_video":
		if taskType == "" {
			taskType = "reference"
		} else if taskType != "auto" && taskType != "reference" {
			return fmt.Errorf("happywan reference_to_video cannot use reference_task_type %s", taskType)
		}
	case "extend":
		if taskType == "" {
			taskType = "extend"
		} else if taskType != "extend" {
			return fmt.Errorf("happywan extend requires reference_task_type extend")
		}
	case "inpaint", "replace_element", "style_transfer":
		if taskType == "" {
			taskType = "edit"
		} else if taskType != "edit" {
			return fmt.Errorf("happywan %s requires reference_task_type edit", operation)
		}
	default:
		if taskType == "" {
			taskType = "auto"
		}
	}

	frameCount := counts["first_frame"] + counts["last_frame"]
	if frameCount > 0 && taskType != "auto" {
		return fmt.Errorf("happywan frame-guided tasks require reference_task_type auto")
	}
	if ratio_setting.HappyWanIs4KOnlyRatio(p.Ratio) && (operation == "image_to_video" || frameCount > 0) {
		return fmt.Errorf("happywan image_to_video does not support UHD or DCI ratio")
	}
	if taskType == "edit" {
		if counts["reference_video"] == 0 {
			return fmt.Errorf("happywan edit task requires at least one reference_video")
		}
		if p.Ratio != "adaptive" {
			return fmt.Errorf("happywan edit task requires ratio adaptive")
		}
	}
	if taskType == "extend" {
		if counts["reference_video"] == 0 || counts["reference_image"] > 0 || counts["reference_audio"] > 0 || frameCount > 0 {
			return fmt.Errorf("happywan extend task accepts only reference_video media")
		}
		if p.Ratio != "adaptive" {
			return fmt.Errorf("happywan extend task requires ratio adaptive")
		}
	}
	if taskType == "reference" && counts["reference_image"]+counts["reference_video"]+counts["reference_audio"] == 0 {
		return fmt.Errorf("happywan reference task requires at least one reference media item")
	}

	p.ReferenceTaskType = taskType
	return nil
}
