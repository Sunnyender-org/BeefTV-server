package common

import (
	"fmt"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"strings"
)

// VideoContentItem is a reference already supplied by the caller. Parsing it
// never fetches media or selects a model; each actual adapter owns its roles.
type VideoContentItem struct{ Kind, Role, URL string }

func VideoOperation(raw map[string]any) (string, error) {
	meta, _ := raw["metadata"].(map[string]any)
	var operation string
	for _, values := range []map[string]any{raw, meta} {
		value, exists := values["operation"]
		if !exists || value == nil {
			continue
		}
		text, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("video operation must be a string")
		}
		text = strings.TrimSpace(text)
		if operation != "" && text != "" && operation != text {
			return "", fmt.Errorf("conflicting video operations")
		}
		if text != "" {
			operation = text
		}
	}
	return operation, nil
}
func ParseVideoContent(raw map[string]any) ([]VideoContentItem, bool, error) {
	meta, _ := raw["metadata"].(map[string]any)
	value, present := raw["content"]
	if !present {
		value, present = meta["content"]
	}
	if !present || value == nil {
		return nil, present, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, true, fmt.Errorf("video content must be an array")
	}
	out := make([]VideoContentItem, 0, len(items))
	seen := map[string]bool{}
	for _, value := range items {
		item, ok := value.(map[string]any)
		if !ok {
			return nil, true, fmt.Errorf("invalid video content item")
		}
		kind, _ := item["type"].(string)
		if kind == "text" || kind == "prompt" {
			continue
		}
		if kind == "draft_task" {
			dt, ok := item["draft_task"].(map[string]any)
			if !ok {
				return nil, true, fmt.Errorf("draft_task content item requires draft_task object")
			}
			id, ok := dt["id"].(string)
			if !ok || strings.TrimSpace(id) == "" {
				return nil, true, fmt.Errorf("draft_task.id must be a non-empty string")
			}
			continue
		}
		role, validRole := item["role"].(string)
		if value, exists := item["role"]; exists && value != nil && !validRole {
			return nil, true, fmt.Errorf("video content role must be a string")
		}
		switch kind {
		case "first_frame", "last_frame":
			role, kind = kind, "image_url"
		case "image_url", "video_url", "audio_url":
		default:
			return nil, true, fmt.Errorf("unsupported video content type")
		}
		switch role {
		case "", "reference_image", "reference_video", "reference_audio", "first_frame", "last_frame", "middle_frame":
		default:
			return nil, true, fmt.Errorf("unsupported video content role")
		}
		if role == "reference_video" && kind != "video_url" || role == "reference_audio" && kind != "audio_url" || role == "reference_image" && kind != "image_url" || ((role == "first_frame" || role == "last_frame" || role == "middle_frame") && kind != "image_url") {
			return nil, true, fmt.Errorf("video reference kind and role disagree")
		}
		if role == "first_frame" || role == "last_frame" || role == "middle_frame" {
			if seen[role] {
				return nil, true, fmt.Errorf("duplicate video frame role")
			}
			seen[role] = true
		}
		source := item[kind]
		if source == nil {
			source = item["url"]
		}
		url, err := mediaURLFromAny(source)
		if err != nil || url == "" {
			return nil, true, fmt.Errorf("video content requires a media URL")
		}
		out = append(out, VideoContentItem{Kind: kind, Role: role, URL: url})
	}
	return out, true, nil
}

// Do not silently drop canonical references in an adapter which still only
// consumes its legacy native fields. Current managed routes validate/translate
// content themselves. Their legacy formats remain unchanged.
func validateUnadaptedVideoContent(c *gin.Context, info *RelayInfo, req TaskSubmitReq) error {
	if info == nil {
		return nil
	}
	switch info.SettlementChannelType() {
	case constant.ChannelTypeUnknown, constant.ChannelTypeKling, constant.ChannelTypeKlingV4, constant.ChannelTypeAli, constant.ChannelTypeTencent, constant.ChannelTypeDoubaoVideo, constant.ChannelTypeVolcEngine, constant.ChannelTypeFal, constant.ChannelTypeHiggsfield, constant.ChannelTypeSandAI, constant.ChannelTypeGrokBuild:
		return nil
	}
	if info.SettlementChannelType() == constant.ChannelTypeOpenAI && ratio_setting.IsTokenBoxVideoRoute(info.UsingGroup, info.OriginModelName) {
		return nil
	}
	if len(req.Content) == 0 || string(req.Content) == "null" {
		return nil
	}
	var raw map[string]any
	if err := UnmarshalVideoRequest(c, &raw); err != nil {
		return err
	}
	items, _, err := ParseVideoContent(raw)
	if err != nil {
		return err
	}
	if len(items) > 0 {
		return fmt.Errorf("selected video route does not support canonical content references")
	}
	return nil
}
