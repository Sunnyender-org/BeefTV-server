package tokenhub

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// The shared media normalizer only understands BeefAPI's own frame keys
// (images / image_urls / frame_images). `content` is the provider-native array
// that each protocol validates itself, so a first frame carried there has to be
// recognised by this adaptor — otherwise an image-to-video request would be sent
// as a text-to-video one and the frame would be dropped silently.

// TaskFrameCount reports how many first frames the request supplies, counting
// the provider-native content array as well as the shared frame keys.
func TaskFrameCount(req relaycommon.TaskSubmitReq) int {
	if len(req.Images) > 0 {
		return len(req.Images)
	}
	if TaskFirstFrameURL(req) != "" {
		return 1
	}
	return 0
}

// TaskFirstFrameURL returns the single first frame of an image-to-video request.
// It reads the shared frame keys first and falls back to the content array.
func TaskFirstFrameURL(req relaycommon.TaskSubmitReq) string {
	for _, candidate := range req.Images {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	if image := strings.TrimSpace(req.Image); image != "" {
		return image
	}
	if req.Metadata != nil {
		if image, ok := req.Metadata["first_frame_image"].(string); ok {
			if trimmed := strings.TrimSpace(image); trimmed != "" {
				return trimmed
			}
		}
	}
	return contentFirstFrameURL(req.Content)
}

// contentFirstFrameURL takes the first usable frame from a content array such as
// [{"type":"prompt","text":"..."},{"type":"first_frame","url":"..."}].
// Items that name a different role (last frame, reference material) are skipped
// so a reference image can never be promoted to a first frame.
func contentFirstFrameURL(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var items []map[string]any
	if err := common.Unmarshal(raw, &items); err != nil {
		return ""
	}
	for _, item := range items {
		url := contentItemURL(item)
		if url == "" {
			continue
		}
		switch contentItemRole(item) {
		case "last_frame", "reference_image", "reference_video", "reference_audio":
			continue
		default:
			return url
		}
	}
	return ""
}

// contentItemURL reads the URL out of one content item, accepting both the
// object form {"image_url":{"url":...}} used by image frames and a bare url.
func contentItemURL(item map[string]any) string {
	if item == nil {
		return ""
	}
	if url, ok := item["url"].(string); ok {
		if trimmed := strings.TrimSpace(url); trimmed != "" {
			return trimmed
		}
	}
	for _, key := range []string{"image_url", "image"} {
		switch value := item[key].(type) {
		case string:
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return trimmed
			}
		case map[string]any:
			if url, ok := value["url"].(string); ok {
				if trimmed := strings.TrimSpace(url); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

// contentItemRole normalises the several keys callers use to name a frame role.
func contentItemRole(item map[string]any) string {
	for _, key := range []string{"role", "frame_type", "position", "frame"} {
		if role, ok := item[key].(string); ok {
			switch strings.ToLower(strings.TrimSpace(role)) {
			case "first", "first_frame", "start", "start_frame", "start_image":
				return "first_frame"
			case "last", "last_frame", "end", "end_frame", "end_image":
				return "last_frame"
			case "reference_image", "reference", "ref_image":
				return "reference_image"
			case "reference_video", "ref_video":
				return "reference_video"
			case "reference_audio", "ref_audio":
				return "reference_audio"
			}
		}
	}
	if itemType, ok := item["type"].(string); ok {
		switch strings.ToLower(strings.TrimSpace(itemType)) {
		case "first_frame", "start_frame":
			return "first_frame"
		case "last_frame", "end_frame":
			return "last_frame"
		case "reference_image":
			return "reference_image"
		}
	}
	return ""
}
