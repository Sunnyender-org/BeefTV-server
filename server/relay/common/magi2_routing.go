package common

import "strings"

// Canonical MAGI-2 direct request field lists shared by both the Sand AI /
// TokenHub MAGI-2 plan builder and the pre-selection routing gate so supported
// aliases never diverge between routing and validation.
var (
	Magi2FirstFrameFields = []string{
		"image", "image_url", "input_image", "input_reference",
		"first_frame", "first_frame_url", "first_frame_image", "firstFrameUrl",
	}
	Magi2EndFrameFields = []string{
		"end_image_url", "last_frame", "last_frame_url", "last_frame_image", "lastFrameUrl", "image_tail",
	}
	Magi2ReferenceImageArrayFields = []string{"image_urls", "reference_image_urls", "reference_images", "images"}
	Magi2ReferenceVideoArrayFields = []string{"video_urls", "reference_video_urls", "reference_videos"}
	Magi2ReferenceAudioArrayFields = []string{"audio_urls", "reference_audio_urls"}
)

// Magi2SandAIRequirements captures capabilities requested by a MAGI-2 payload
// that Tencent (TokenHub or VOD) MAGI-2 routes do not support and must route
// to Sand AI when an active Sand AI route is available.
type Magi2SandAIRequirements struct {
	NeedsSandAI            bool
	NeedsDomesticWatermark bool
	HasReferenceVideo      bool
}

// ClassifyMagi2SandAIRequirements inspects a parsed video request body using
// the exact same keyframe vs. reference classification rules as sandai/media.go.
func ClassifyMagi2SandAIRequirements(raw map[string]any) Magi2SandAIRequirements {
	var req Magi2SandAIRequirements
	if raw == nil {
		return req
	}
	meta, _ := raw["metadata"].(map[string]any)
	value := func(key string) any {
		if v, exists := raw[key]; exists {
			return v
		}
		return meta[key]
	}

	if b, ok := value("watermark").(bool); ok && b {
		req.NeedsDomesticWatermark = true
		req.NeedsSandAI = true
	}

	if !magi2RawHasPrompt(raw, meta) {
		req.NeedsSandAI = true
	}

	op, err := VideoOperation(raw)
	if err != nil {
		return req
	}
	if v, ok := value("videoEditOperation").(string); ok && strings.TrimSpace(v) != "" && op == "" {
		op = strings.TrimSpace(v)
	}
	if op == "image_to_video" {
		req.NeedsSandAI = true
		return req
	}

	items, contentPresent, err := ParseVideoContent(raw)
	if err != nil {
		return req
	}
	if contentPresent {
		var imageCount int
		var hasExplicitRef bool
		for _, item := range items {
			if item.Role == "first_frame" || item.Role == "last_frame" {
				req.NeedsSandAI = true
			}
			if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(item.URL)), "https://") {
				req.NeedsSandAI = true
			}
			switch item.Kind {
			case "image_url":
				imageCount++
			case "video_url":
				hasExplicitRef = true
				req.HasReferenceVideo = true
			case "audio_url":
				hasExplicitRef = true
			}
			switch item.Role {
			case "reference_image", "reference_audio":
				hasExplicitRef = true
			case "reference_video":
				hasExplicitRef = true
				req.HasReferenceVideo = true
			}
		}
		if len(items) > 0 && !hasExplicitRef && op != "reference_to_video" && op != "audio_to_video" && imageCount <= 2 {
			req.NeedsSandAI = true
		}
		return req
	}

	for _, key := range Magi2FirstFrameFields {
		if magi2ExtractURL(value(key)) != "" {
			req.NeedsSandAI = true
		}
	}
	for _, key := range Magi2EndFrameFields {
		if magi2ExtractURL(value(key)) != "" {
			req.NeedsSandAI = true
		}
	}

	for _, key := range Magi2ReferenceVideoArrayFields {
		if arr, ok := value(key).([]any); ok {
			for _, elem := range arr {
				if u := magi2ExtractURL(elem); u != "" {
					req.HasReferenceVideo = true
					if !strings.HasPrefix(strings.ToLower(u), "https://") {
						req.NeedsSandAI = true
					}
				}
			}
		}
	}
	for _, fields := range [][]string{Magi2ReferenceImageArrayFields, Magi2ReferenceAudioArrayFields} {
		for _, key := range fields {
			if arr, ok := value(key).([]any); ok {
				for _, elem := range arr {
					if u := magi2ExtractURL(elem); u != "" && !strings.HasPrefix(strings.ToLower(u), "https://") {
						req.NeedsSandAI = true
					}
				}
			}
		}
	}
	if u := magi2ExtractURL(value("video_url")); u != "" {
		req.HasReferenceVideo = true
		if !strings.HasPrefix(strings.ToLower(u), "https://") {
			req.NeedsSandAI = true
		}
	}
	if u := magi2ExtractURL(value("target_audio_url")); u != "" && !strings.HasPrefix(strings.ToLower(u), "https://") {
		req.NeedsSandAI = true
	}
	return req
}

func magi2RawHasPrompt(raw, meta map[string]any) bool {
	if s, ok := raw["prompt"].(string); ok && strings.TrimSpace(s) != "" {
		return true
	}
	src := raw["content"]
	if src == nil {
		src = meta["content"]
	}
	items, ok := src.([]any)
	if !ok {
		return false
	}
	for _, entry := range items {
		obj, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := obj["type"].(string)
		if kind != "text" && kind != "prompt" {
			continue
		}
		if txt, ok := obj["text"].(string); ok && strings.TrimSpace(txt) != "" {
			return true
		}
	}
	return false
}

func magi2ExtractURL(v any) string {
	if v == nil {
		return ""
	}
	if obj, ok := v.(map[string]any); ok {
		return magi2ExtractURL(obj["url"])
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}
