package fal

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type videoEditRequest struct {
	Prompt        string    `json:"prompt"`
	VideoURL      string    `json:"video_url"`
	Operation     string    `json:"operation,omitempty"`
	Resolution    string    `json:"resolution"`
	Duration      *float64  `json:"duration,omitempty"`
	Seed          *int      `json:"seed,omitempty"`
	EditMode      string    `json:"edit_mode,omitempty"`
	TargetQuery   string    `json:"target_query,omitempty"`
	EditBox       []float64 `json:"edit_box,omitempty"`
	EditPoint     []float64 `json:"edit_point,omitempty"`
	EditDX        *float64  `json:"edit_dx,omitempty"`
	EditDY        *float64  `json:"edit_dy,omitempty"`
	TargetRGB     []float64 `json:"target_rgb,omitempty"`
	PreserveAudio *bool     `json:"preserve_audio,omitempty"`
}

// videoEditProbeFunc inspects the source video to verify size/duration bounds and compute accurate billing.
// Tests replace it with an in-memory stub.
var videoEditProbeFunc = func(ctx context.Context, source string, maxBytes int64) (service.ReferenceVideoMetadata, error) {
	if maxBytes > 0 {
		return service.LoadManagedToolVideoWithMaxBytes(ctx, source, maxBytes)
	}
	return service.LoadManagedToolVideo(ctx, source)
}

func isH3VideoEditOperation(op string) bool {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "inpaint", "replace_element":
		return true
	default:
		return false
	}
}

func extractH3VideoEditURL(raw, meta map[string]any, maxBytes int) (string, error) {
	candidates := make([]string, 0, 2)
	addCandidate := func(v any) error {
		if v == nil {
			return nil
		}
		if m, ok := v.(map[string]any); ok {
			v = m["url"]
		}
		if s, ok := v.(string); ok {
			trimmed := strings.TrimSpace(s)
			if trimmed == "" {
				return nil
			}
			if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
				encoded, ok := cutInlineVideoBase64(trimmed)
				if !ok {
					return fmt.Errorf("minimax-h3-beeftv video edit only accepts MP4/MOV video data URIs or public HTTPS URLs")
				}
				if maxBytes > 0 && len(encoded) > base64.StdEncoding.EncodedLen(maxBytes) {
					return fmt.Errorf("source video exceeds the size limit (max %.0f MB)", float64(maxBytes)/(1024*1024))
				}
				candidates = append(candidates, trimmed)
				return nil
			}
		}
		u, err := mediaURL(v)
		if err != nil {
			return err
		}
		if u != "" {
			if strings.HasPrefix(strings.ToLower(u), "data:") {
				return fmt.Errorf("minimax-h3-beeftv video edit only accepts a video URL")
			}
			candidates = append(candidates, u)
		}
		return nil
	}
	for _, src := range []map[string]any{raw, meta} {
		if src == nil {
			continue
		}
		for _, key := range []string{"video_url", "input_video_url"} {
			if err := addCandidate(src[key]); err != nil {
				return "", err
			}
		}
		for _, key := range []string{"reference_video_urls", "reference_videos", "video_urls"} {
			if v := src[key]; v != nil {
				items, ok := v.([]any)
				if !ok {
					return "", fmt.Errorf("%s must be an array", key)
				}
				for _, item := range items {
					if err := addCandidate(item); err != nil {
						return "", err
					}
				}
			}
		}
		if rawContent, exists := src["content"]; exists && rawContent != nil {
			items, ok := rawContent.([]any)
			if !ok {
				return "", fmt.Errorf("content must be an array")
			}
			for _, item := range items {
				m, ok := item.(map[string]any)
				if !ok {
					return "", fmt.Errorf("invalid content item")
				}
				itemType, _ := m["type"].(string)
				switch itemType {
				case "text":
				case "video_url":
					if err := addCandidate(m["video_url"]); err != nil {
						return "", err
					}
				default:
					return "", fmt.Errorf("minimax-h3-beeftv video edit only accepts a single source video reference")
				}
			}
		}
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("a source video is required for minimax-h3-beeftv video edit")
	}
	first := candidates[0]
	for _, other := range candidates[1:] {
		if other != first {
			return "", fmt.Errorf("minimax-h3-beeftv video edit accepts exactly one source video")
		}
	}
	return first, nil
}

func parseFloatSliceOption(v any, expectedLen int, minVal, maxVal float64, name string) ([]float64, error) {
	items, ok := v.([]any)
	if !ok || len(items) != expectedLen {
		return nil, fmt.Errorf("%s must be an array of %d numbers", name, expectedLen)
	}
	out := make([]float64, expectedLen)
	for i, item := range items {
		f, err := parseDuration(item)
		if err != nil || f < minVal || f > maxVal {
			return nil, fmt.Errorf("%s values must be between %g and %g", name, minVal, maxVal)
		}
		out[i] = f
	}
	return out, nil
}

func buildH3VideoEditPlan(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	raw, meta map[string]any,
	spec ratio_setting.VideoModelSpec,
	operation string,
) (*submitPlan, error) {
	value := func(key string) any {
		if v, present := raw[key]; present {
			return v
		}
		return meta[key]
	}
	prompt, _ := raw["prompt"].(string)
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	// Reject keyframes, extra non-video reference arrays, and unsupported audio/watermark toggles cleanly
	for _, key := range []string{
		"image", "image_url", "images", "image_urls", "input_image", "input_reference",
		"first_frame", "first_frame_url", "end_image_url", "last_frame", "last_frame_url",
		"middle_image_url", "middle_frame_time", "target_audio_url",
		"reference_conditions", "reference_image_urls", "reference_images", "reference_audio_urls", "audio_urls",
	} {
		if value(key) != nil {
			return nil, fmt.Errorf("%s is not supported for minimax-h3-beeftv video edit", key)
		}
	}
	for _, key := range []string{"generate_audio", "audio", "watermark"} {
		v := value(key)
		if v == nil {
			continue
		}
		b, ok := v.(bool)
		if !ok || (key == "watermark" && b) || (key != "watermark" && !b) {
			return nil, fmt.Errorf("%s is not supported by fal H3", key)
		}
	}
	videoURL, err := extractH3VideoEditURL(raw, meta, spec.Videos.MaxBytes)
	if err != nil {
		return nil, err
	}

	resolution := spec.DefaultResolution()
	if v := value("resolution"); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("resolution must be a string")
		}
		resolution = strings.ToLower(strings.TrimSpace(s))
	}
	allowedRes := ratio_setting.FalH3AllowedResolutions(spec.ID)
	if !common.StringsContains(allowedRes, resolution) || !common.StringsContains(spec.Resolutions, resolution) {
		return nil, fmt.Errorf("unsupported fal H3 resolution")
	}

	// Always validate optional duration hint and probe the real source video so duration bounds
	// and billing always match the full edited output produced by the H3 gateway.
	maxEditSec := float64(min(15, spec.Seconds.Max))
	for _, key := range []string{"duration", "seconds"} {
		if v := value(key); v != nil {
			n, err := parseDuration(v)
			if err != nil {
				return nil, err
			}
			if n != -1 && (n < 1 || n > maxEditSec) {
				return nil, fmt.Errorf("video edit duration must be -1 (adaptive) or between 1 and %gs", maxEditSec)
			}
			break
		}
	}
	var srcDur float64
	if encoded, inline := cutInlineVideoBase64(videoURL); inline {
		if spec.Videos.MaxBytes > 0 && len(encoded) > base64.StdEncoding.EncodedLen(spec.Videos.MaxBytes) {
			return nil, fmt.Errorf("source video exceeds the size limit (max %.0f MB)", float64(spec.Videos.MaxBytes)/(1024*1024))
		}
		data, decErr := base64.StdEncoding.DecodeString(encoded)
		if decErr != nil {
			return nil, fmt.Errorf("invalid MP4 base64")
		}
		measured, mErr := service.MeasureReferenceVideo(c.Request.Context(), data)
		if mErr != nil {
			return nil, fmt.Errorf("could not probe source video duration: %w", mErr)
		}
		srcDur = measured.DurationSeconds
	} else {
		vmeta, err := videoEditProbeFunc(c.Request.Context(), videoURL, int64(spec.Videos.MaxBytes))
		if err != nil {
			return nil, fmt.Errorf("could not probe source video duration: %w", err)
		}
		if spec.Videos.MaxBytes > 0 && vmeta.SizeBytes > int64(spec.Videos.MaxBytes) {
			return nil, fmt.Errorf("source video exceeds the size limit (max %.0f MB)", float64(spec.Videos.MaxBytes)/(1024*1024))
		}
		srcDur = vmeta.DurationSeconds
	}
	if srcDur <= 0 {
		return nil, fmt.Errorf("could not read source video duration")
	}
	if srcDur > maxEditSec+0.75 {
		return nil, fmt.Errorf("source video duration (%.1fs) exceeds maximum video edit duration (%gs)", srcDur, maxEditSec)
	}
	dur := math.Round(math.Max(1.0, math.Min(maxEditSec, srcDur))*100) / 100

	req := &videoEditRequest{
		Prompt:     prompt,
		VideoURL:   videoURL,
		Operation:  operation,
		Resolution: strings.ToUpper(resolution),
		Duration:   &dur,
	}
	if v := value("seed"); v != nil {
		data, _ := common.Marshal(v)
		if err := common.Unmarshal(data, &req.Seed); err != nil {
			return nil, fmt.Errorf("invalid seed")
		}
	}
	if v := value("edit_mode"); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("edit_mode must be a string")
		}
		norm := strings.ToLower(strings.TrimSpace(s))
		if norm != "" && !common.StringsContains([]string{"auto", "remove", "look", "replace", "move"}, norm) {
			return nil, fmt.Errorf("unsupported edit_mode (allowed: auto, remove, look, replace, move)")
		}
		req.EditMode = norm
	}
	if v := value("target_query"); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("target_query must be a string")
		}
		req.TargetQuery = strings.TrimSpace(s)
	}
	if v := value("edit_box"); v != nil {
		box, err := parseFloatSliceOption(v, 4, 0, 1, "edit_box")
		if err != nil {
			return nil, err
		}
		if box[0] >= box[2] || box[1] >= box[3] {
			return nil, fmt.Errorf("edit_box requires x0 < x1 and y0 < y1")
		}
		req.EditBox = box
	}
	if v := value("edit_point"); v != nil {
		pt, err := parseFloatSliceOption(v, 2, 0, 1, "edit_point")
		if err != nil {
			return nil, err
		}
		req.EditPoint = pt
	}
	if v := value("edit_dx"); v != nil {
		f, err := parseDuration(v)
		if err != nil || f < -0.5 || f > 0.5 {
			return nil, fmt.Errorf("edit_dx must be between -0.5 and 0.5")
		}
		req.EditDX = &f
	}
	if v := value("edit_dy"); v != nil {
		f, err := parseDuration(v)
		if err != nil || f < -0.5 || f > 0.5 {
			return nil, fmt.Errorf("edit_dy must be between -0.5 and 0.5")
		}
		req.EditDY = &f
	}
	if v := value("target_rgb"); v != nil {
		rgb, err := parseFloatSliceOption(v, 3, 0, 255, "target_rgb")
		if err != nil {
			return nil, err
		}
		req.TargetRGB = rgb
	}
	if v := value("preserve_audio"); v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("preserve_audio must be a boolean")
		}
		req.PreserveAudio = &b
	}

	cost, err := spec.Pricing.CostSeconds(resolution, dur, 0, 0)
	if err != nil || cost <= 0 {
		return nil, fmt.Errorf("fal H3 price is not configured")
	}
	return &submitPlan{
		ModelName:     spec.ID,
		Endpoint:      "minimax/h3/video-edit",
		Resolution:    resolution,
		Duration:      dur,
		Cost:          cost,
		ReferenceMode: true,
		VideoEdit:     req,
		Request: videoRequest{
			Prompt:     prompt,
			Duration:   &dur,
			Resolution: strings.ToUpper(resolution),
		},
	}, nil
}
