package fal

import (
	"fmt"
	"strings"

	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// Translate the shared canvas content to the existing H3 parser's fields.
// The existing parser still owns dimensions, duration, invoice and pricing.
func normalizeH3Content(raw map[string]any, spec ratio_setting.VideoModelSpec) error {
	// Retain resolution choices saved by older clients. The existing catalog
	// still decides whether the resolved tier is available on this H3 route.
	meta, _ := raw["metadata"].(map[string]any)
	for _, values := range []map[string]any{raw, meta} {
		if value, ok := values["resolution"].(string); ok {
			if alias := map[string]string{"768": "768p", "1440": "2k", "2160": "4k"}[value]; alias != "" {
				values["resolution"] = alias
			}
		}
	}
	items, present, err := rc.ParseVideoContent(raw)
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	operation, err := rc.VideoOperation(raw)
	if err != nil {
		return err
	}
	switch operation {
	case "", "text_to_video", "image_to_video", "audio_to_video", "reference_to_video":
	default:
		return fmt.Errorf("unsupported H3 operation")
	}
	for _, values := range []map[string]any{raw, meta} {
		for _, key := range []string{"image", "image_url", "images", "image_urls", "first_frame_url", "last_frame_url", "middle_image_url", "target_audio_url", "reference_conditions", "reference_image_urls", "reference_video_urls", "reference_audio_urls"} {
			if value, ok := values[key]; ok && value != nil {
				return fmt.Errorf("supply video references only once")
			}
		}
	}
	// Remove only the consumed copy, never the original request or fingerprint.
	delete(raw, "content")
	if meta != nil {
		delete(meta, "content")
	}
	if operation == "text_to_video" && len(items) > 0 {
		return fmt.Errorf("text_to_video does not accept references")
	}
	if operation == "image_to_video" && len(items) == 0 {
		return fmt.Errorf("image_to_video requires an image")
	}
	if operation == "reference_to_video" && len(items) == 0 {
		return fmt.Errorf("reference_to_video requires references")
	}
	// Resolve role defaults before choosing the provider mode and reservation.
	// Legacy unlabeled single images are first frames; explicit image_to_video
	// with up to two unlabeled/reference images maps them to start/end frames;
	// an explicit reference operation retains reference intent.
	hasExplicitFrame := false
	imageCount := 0
	audioCount := 0
	for _, item := range items {
		switch item.Kind {
		case "image_url":
			imageCount++
		case "audio_url":
			audioCount++
		}
		if item.Role == "first_frame" || item.Role == "last_frame" || item.Role == "middle_frame" {
			hasExplicitFrame = true
		}
	}
	implicitPairFrames := operation == "image_to_video" && !hasExplicitFrame && imageCount <= 2 && audioCount <= 1 && len(items) == imageCount+audioCount
	imageIndex := 0
	for i := range items {
		if items[i].Kind == "image_url" {
			if implicitPairFrames && (items[i].Role == "" || items[i].Role == "reference_image") {
				items[i].Role = "first_frame"
				if imageIndex == 1 {
					items[i].Role = "last_frame"
				}
				imageIndex++
				continue
			}
			if items[i].Role == "" {
				items[i].Role = "first_frame"
				if operation == "reference_to_video" {
					items[i].Role = "reference_image"
				}
			}
		}
	}
	hasMiddle := false
	references := 0
	audios := 0
	images := 0
	for _, item := range items {
		if item.Kind == "image_url" {
			images++
		}
		switch item.Role {
		case "first_frame", "last_frame", "middle_frame":
			hasMiddle = hasMiddle || item.Role == "middle_frame"
		default:
			if item.Kind == "audio_url" {
				audios++
			} else {
				references++
			}
		}
	}
	if operation == "image_to_video" && images == 0 {
		return fmt.Errorf("image_to_video requires an image")
	}
	if operation == "audio_to_video" && audios == 0 {
		return fmt.Errorf("audio_to_video requires audio")
	}
	referenceMode := operation == "reference_to_video" || references > 0 || audios > 1 || hasMiddle
	if _, style := ratio_setting.FalH3StyleForModel(spec.ID); style {
		if operation != "" && operation != "text_to_video" && operation != "image_to_video" {
			return fmt.Errorf("unsupported H3 Styles operation")
		}
		for _, item := range items {
			if item.Kind != "image_url" || item.Role != "first_frame" && !(item.Role == "reference_image" && operation == "image_to_video") {
				return fmt.Errorf("H3 Styles content requires one first frame image")
			}
		}
		referenceMode = false
	}
	// Old unlabeled single-image content means a first frame; labeled reference
	// images retain reference intent unless image_to_video was explicitly chosen.
	if operation == "image_to_video" {
		referenceMode = false
	}
	conditions := []any{}
	byKind := map[string][]any{}
	for _, item := range items {
		role := item.Role
		if role == "reference_image" && !referenceMode && len(items)-audios == 1 {
			role = "first_frame"
		}
		switch role {
		case "first_frame", "last_frame", "middle_frame":
			key := map[string]string{"first_frame": "first_frame_url", "last_frame": "last_frame_url", "middle_frame": "middle_image_url"}[role]
			if raw[key] != nil {
				return fmt.Errorf("duplicate H3 frame role")
			}
			raw[key] = item.URL
		default:
			if item.Kind == "audio_url" && !referenceMode {
				if raw["target_audio_url"] != nil {
					return fmt.Errorf("frame mode accepts one target audio")
				}
				raw["target_audio_url"] = item.URL
				continue
			}
			if !referenceMode {
				return fmt.Errorf("unsupported media in H3 frame mode")
			}
			kind := strings.TrimSuffix(item.Kind, "_url")
			byKind[kind] = append(byKind[kind], item.URL)
			conditions = append(conditions, map[string]any{"type": kind, "url": item.URL})
		}
	}
	if referenceMode {
		raw["operation"] = "reference_to_video"
		if ratio_setting.IsFalH3BaseModel(spec.ID) {
			for kind, urls := range byKind {
				raw["reference_"+kind+"_urls"] = urls
			}
		} else if len(conditions) > 0 {
			raw["reference_conditions"] = conditions
		}
	}
	if raw["middle_image_url"] != nil && raw["middle_frame_time"] == nil {
		if value, ok := meta["middle_frame_time"]; ok {
			raw["middle_frame_time"] = value
		}
	}
	return nil
}
