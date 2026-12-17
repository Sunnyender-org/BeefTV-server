package common

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Canonical direct media field aliases shared by Kling 4.0 request parsing
// (relay/channel/task/klingv4) and route classification (service/vod_kling).
var (
	KlingV4FirstFrameFields = []string{
		"image", "image_url", "input_image", "input_reference",
		"first_frame", "first_frame_url", "first_frame_image", "firstFrameUrl",
	}
	KlingV4EndFrameFields = []string{
		"end_image_url", "last_frame", "last_frame_url", "last_frame_image", "lastFrameUrl", "image_tail",
	}
	KlingV4ReferenceImageArrayFields = []string{
		"image_urls", "reference_image_urls", "reference_images", "images",
	}
	KlingV4ReferenceVideoArrayFields = []string{
		"video_urls", "reference_video_urls", "reference_videos",
	}
)

// ParseStrictInt parses an integer from JSON float64, int/int64, or numeric string,
// rejecting floats with fractional parts, NaN/Inf, and non-numeric strings.
func ParseStrictInt(v any) (int, error) {
	switch typed := v.(type) {
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed {
			return 0, fmt.Errorf("not an integer")
		}
		return int(typed), nil
	case int:
		return typed, nil
	case int64:
		return int(typed), nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, err
		}
		return n, nil
	default:
		return 0, fmt.Errorf("not an integer")
	}
}

// KlingV4RouteRequirements classifies whether a Kling 4.0 / 4.0-flash request
// requires capabilities exclusive to official Kling Direct (ChannelTypeKlingV4)
// or Tencent Cloud VOD (ChannelTypeTencent with vod/Kling/* mapping).
type KlingV4RouteRequirements struct {
	NeedsDirect bool
	NeedsVOD    bool
}

func klingValueLookup(raw map[string]any) func(string) any {
	meta, _ := raw["metadata"].(map[string]any)
	return func(key string) any {
		if v, ok := raw[key]; ok && v != nil {
			return v
		}
		if meta != nil {
			if v, ok := meta[key]; ok && v != nil {
				return v
			}
		}
		return nil
	}
}

func klingRequestHasImage(value func(string) any) bool {
	for _, key := range KlingV4ReferenceImageArrayFields {
		if hasNonEmptySlice(value(key)) {
			return true
		}
	}
	for _, key := range KlingV4FirstFrameFields {
		if s, ok := value(key).(string); ok && strings.TrimSpace(s) != "" {
			return true
		}
	}
	for _, key := range KlingV4EndFrameFields {
		if s, ok := value(key).(string); ok && strings.TrimSpace(s) != "" {
			return true
		}
	}
	if content, ok := value("content").([]any); ok {
		for _, rawItem := range content {
			item, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(stringField(item["type"]))) {
			case "first_frame", "middle_frame", "last_frame", "image_url":
				return true
			}
		}
	}
	return false
}

func klingExplicitAdaptiveAspectRatio(value func(string) any) bool {
	for _, key := range []string{"aspect_ratio", "ratio", "size"} {
		if s, ok := value(key).(string); ok && strings.TrimSpace(s) != "" {
			return strings.EqualFold(strings.TrimSpace(s), "adaptive")
		}
	}
	return false
}

// ClassifyKlingV4RouteRequirements inspects a parsed video request body so the
// channel gate can route Direct-only options (HDR, omni references, elements,
// voices, video editing, audio=original, watermark=true on 4.0) to ChannelTypeKlingV4
// and VOD-only options (2k, duration=-1, T2V aspect_ratio=adaptive, empty prompt
// with keyframes, or flash last_frame / >720p / >20s) to Tencent VOD when both
// routes are active.
func ClassifyKlingV4RouteRequirements(raw map[string]any, isFlash bool) KlingV4RouteRequirements {
	var req KlingV4RouteRequirements
	if raw == nil {
		return req
	}
	value := klingValueLookup(raw)

	// Dynamic range (HDR is Direct-only)
	if dr, ok := value("dynamic_range").(string); ok && strings.EqualFold(strings.TrimSpace(dr), "hdr") {
		req.NeedsDirect = true
	}

	// Operation (omni reference & video edit operations are Direct-only)
	op, _ := value("operation").(string)
	op = strings.ToLower(strings.TrimSpace(op))
	switch op {
	case "reference_to_video", "extend", "replace_element", "style_transfer", "inpaint":
		req.NeedsDirect = true
	}

	// Elements & voices are Direct-only
	if hasNonEmptySlice(value("elements")) || hasNonEmptySlice(value("voices")) {
		req.NeedsDirect = true
	}

	// Watermark=true on Kling 4.0 (VOD 4.0 does not document LogoAdd; 4.0-flash does)
	if !isFlash {
		if wm, ok := value("watermark").(bool); ok && wm {
			req.NeedsDirect = true
		}
	}

	// Audio flags (audio=original is Direct-only; neither Direct nor VOD supports muting audio)
	if audioStr, ok := value("audio").(string); ok && strings.EqualFold(strings.TrimSpace(audioStr), "original") {
		req.NeedsDirect = true
	}

	// Resolution (2k is VOD-only; >720p on flash is VOD-only)
	var res string
	if s, ok := value("resolution").(string); ok && strings.TrimSpace(s) != "" {
		res = strings.ToLower(strings.TrimSpace(s))
	} else if s, ok := value("vquality").(string); ok && strings.TrimSpace(s) != "" {
		res = strings.ToLower(strings.TrimSpace(s))
	}
	if res == "2k" {
		req.NeedsVOD = true
	}
	if isFlash && (res == "1080p" || res == "2k" || res == "4k") {
		req.NeedsVOD = true
	}

	// Duration (-1 smart duration is VOD-only; >20 on flash is VOD-only)
	durVal := value("duration")
	if durVal == nil {
		durVal = value("seconds")
	}
	if dur, err := ParseStrictInt(durVal); err == nil {
		if dur == -1 {
			req.NeedsVOD = true
		}
		if isFlash && dur > 20 && dur <= 30 {
			req.NeedsVOD = true
		}
	}

	// Direct media fields
	hasImage := false
	for _, key := range KlingV4ReferenceImageArrayFields {
		if hasNonEmptySlice(value(key)) {
			hasImage = true
			req.NeedsDirect = true
		}
	}
	for _, key := range KlingV4ReferenceVideoArrayFields {
		if hasNonEmptySlice(value(key)) {
			req.NeedsDirect = true
		}
	}
	for _, key := range []string{"video_url", "base_video_url"} {
		if s, ok := value(key).(string); ok && strings.TrimSpace(s) != "" {
			req.NeedsDirect = true
		}
	}
	for _, key := range KlingV4FirstFrameFields {
		if s, ok := value(key).(string); ok && strings.TrimSpace(s) != "" {
			hasImage = true
			break
		}
	}
	for _, key := range KlingV4EndFrameFields {
		if s, ok := value(key).(string); ok && strings.TrimSpace(s) != "" {
			hasImage = true
			if isFlash {
				req.NeedsVOD = true
			}
		}
	}

	// Content[] media inspection
	hasTextContent := false
	if content, ok := value("content").([]any); ok {
		imageURLCount := 0
		untypedImageCount := 0
		for _, rawItem := range content {
			item, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			kind := strings.ToLower(strings.TrimSpace(stringField(item["type"])))
			role := strings.ToLower(strings.TrimSpace(stringField(item["role"])))
			switch kind {
			case "text", "prompt":
				if strings.TrimSpace(stringField(item["text"])) != "" {
					hasTextContent = true
				}
			case "element", "voice", "feature_video", "base_video", "video_url", "refer_image":
				req.NeedsDirect = true
			case "first_frame", "middle_frame":
				hasImage = true
			case "last_frame":
				hasImage = true
				if isFlash {
					req.NeedsVOD = true
				}
			case "image_url":
				hasImage = true
				imageURLCount++
				switch role {
				case "":
					untypedImageCount++
				case "refer_image", "reference_image", "reference":
					req.NeedsDirect = true
				case "last_frame", "lastframe", "end_frame":
					if isFlash {
						req.NeedsVOD = true
					}
				}
			}
		}
		if untypedImageCount > 0 && imageURLCount > 1 {
			req.NeedsDirect = true
		}
	}

	// Empty prompt with keyframes is VOD-only (Direct requires a non-empty prompt).
	promptStr, _ := value("prompt").(string)
	if hasImage && strings.TrimSpace(promptStr) == "" && !hasTextContent {
		req.NeedsVOD = true
	}

	// T2V aspect_ratio=adaptive is accepted on VOD (AllowAllRatios) and rejected on Direct T2V.
	if !hasImage && !req.NeedsDirect && klingExplicitAdaptiveAspectRatio(value) {
		req.NeedsVOD = true
	}

	return req
}

// ClassifyKlingV45RouteRequirements inspects a parsed Kling 4.5 Preview request
// body so the channel gate can route Direct-only options (duration=-1 smart
// duration, watermark=true, prompt_mode=precision, T2V aspect_ratio=adaptive)
// to ChannelTypeKlingV4 when an active Direct channel is available.
func ClassifyKlingV45RouteRequirements(raw map[string]any) KlingV4RouteRequirements {
	var req KlingV4RouteRequirements
	if raw == nil {
		return req
	}
	value := klingValueLookup(raw)

	durVal := value("duration")
	if durVal == nil {
		durVal = value("seconds")
	}
	if dur, err := ParseStrictInt(durVal); err == nil && dur == -1 {
		req.NeedsDirect = true
	}
	if wm, ok := value("watermark").(bool); ok && wm {
		req.NeedsDirect = true
	}
	if pm, ok := value("prompt_mode").(string); ok && strings.EqualFold(strings.TrimSpace(pm), "precision") {
		req.NeedsDirect = true
	}
	op := strings.ToLower(strings.TrimSpace(stringField(value("operation"))))
	if op != "draft_to_final" && !klingRequestHasImage(value) && klingExplicitAdaptiveAspectRatio(value) {
		req.NeedsDirect = true
	}
	return req
}

func hasNonEmptySlice(v any) bool {
	s, ok := v.([]any)
	return ok && len(s) > 0
}

func stringField(v any) string {
	s, _ := v.(string)
	return s
}
