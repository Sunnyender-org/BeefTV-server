package fal

import (
	"encoding/base64"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const Model = ratio_setting.FalH3Model
const endpoint = "minimax/h3-max-turbo"

func modelEndpoint(model string) (string, error) {
	if style, ok := ratio_setting.FalH3StyleForModel(model); ok {
		return "minimax/h3-max/styles/" + style.Slug, nil
	}
	if depthSpec, ok := ratio_setting.VideoDepthForModel(model); ok {
		return depthSpec.Endpoint, nil
	}
	switch model {
	case Model, "": // older persisted Turbo tasks may lack an upstream model
		return endpoint, nil
	case ratio_setting.FalH3MaxModel:
		return "minimax/h3-max", nil
	case ratio_setting.FalH3BaseModel, ratio_setting.FalH3BeefTVModel:
		return "minimax/h3", nil
	default:
		return "", fmt.Errorf("unsupported fal video model")
	}
}

type videoRequest struct {
	Prompt              string               `json:"prompt"`
	Duration            *float64             `json:"duration,omitempty"`
	Resolution          string               `json:"resolution"`
	AspectRatio         string               `json:"aspect_ratio,omitempty"`
	ImageURL            string               `json:"image_url,omitempty"`
	EndImageURL         string               `json:"end_image_url,omitempty"`
	MiddleImageURL      string               `json:"middle_image_url,omitempty"`
	MiddleFrameTime     *float64             `json:"middle_frame_time,omitempty"`
	TargetAudioURL      string               `json:"target_audio_url,omitempty"`
	PromptExpansionMode string               `json:"prompt_expansion_mode"`
	ScenePreset         string               `json:"scene_preset,omitempty"`
	Seed                *int                 `json:"seed,omitempty"`
	EnableSafetyChecker *bool                `json:"enable_safety_checker,omitempty"`
	SyncMode            *bool                `json:"sync_mode,omitempty"`
	ReferenceImageURLs  []string             `json:"reference_image_urls,omitempty"`
	ReferenceVideoURLs  []string             `json:"reference_video_urls,omitempty"`
	ReferenceAudioURLs  []string             `json:"reference_audio_urls,omitempty"`
	ReferenceConditions []referenceCondition `json:"reference_conditions,omitempty"`
}

type referenceCondition struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type submitPlan struct {
	ModelName      string
	Style          *styleRequest
	VideoDepth     *videoDepthRequest
	VideoEdit      *videoEditRequest
	Request        videoRequest
	Resolution     string
	Duration       float64
	Cost           float64
	PerSecondCNY   float64
	Endpoint       string
	ReferenceMode  bool
	InvoicePricing *ratio_setting.FalReferencePricing
	// GenerateAudio is the caller's explicit choice, set only on transports
	// that can honor a mute. A nil value means the transport default.
	GenerateAudio *bool
}

// BuildH3Plan preserves the public H3 request and price contract when another
// transport carries the request. Supplier-specific controls remain explicit.
func BuildH3Plan(c *gin.Context, info *relaycommon.RelayInfo) (*submitPlan, error) {
	return buildPlan(c, info)
}

// BuildH3PlanForMuteCapableRoute builds the same plan for a transport that can
// turn the soundtrack off, so an explicit mute reaches that transport instead
// of being rejected. The fal body never carries the field.
func BuildH3PlanForMuteCapableRoute(c *gin.Context, info *relaycommon.RelayInfo) (*submitPlan, error) {
	return buildPlanWithMute(c, info, true)
}

func (p *submitPlan) imageMode() bool { return p.Request.ImageURL != "" || p.Request.EndImageURL != "" }

var firstFrameFields = []string{"image", "image_url", "input_image", "input_reference", "first_frame", "first_frame_url", "first_frame_image", "firstFrameUrl"}

func setFrame(dst *string, v any) error {
	s, err := mediaURL(v)
	if err != nil {
		return err
	}
	if s == "" {
		return nil
	}
	if *dst != "" && *dst != s {
		return fmt.Errorf("multiple images assigned to one keyframe")
	}
	*dst = s
	return nil
}

func buildPlan(c *gin.Context, info *relaycommon.RelayInfo) (*submitPlan, error) {
	return buildPlanWithMute(c, info, false)
}

func buildPlanWithMute(c *gin.Context, info *relaycommon.RelayInfo, allowMute bool) (*submitPlan, error) {
	spec, ok := relaycommon.RequestVideoModel(c, info)
	if !ok || spec.Payload != ratio_setting.PayloadFalH3 || spec.Seconds == nil {
		return nil, fmt.Errorf("fal H3 requires a configured CNY video catalog price")
	}
	modelName := info.UpstreamModelName
	if modelName == "" {
		modelName = info.OriginModelName
	}
	endpoint, err := modelEndpoint(modelName)
	if err != nil || modelName == "" || modelName != spec.ID {
		return nil, fmt.Errorf("unsupported fal video model")
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return nil, err
	}
	meta, _ := raw["metadata"].(map[string]any)
	// Resolve operation early so minimax-h3-beeftv video editing (inpaint / replace_element)
	// bypasses normalizeH3Content (which only handles generation operations and rejects edit ops).
	var requestedEditOp string
	var seenOp string
	for _, src := range []map[string]any{raw, meta} {
		if src == nil {
			continue
		}
		if v, ok := src["resolution"].(string); ok {
			if alias := map[string]string{"768": "768p", "1440": "2k", "2160": "4k"}[v]; alias != "" {
				src["resolution"] = alias
			}
		}
		for _, key := range []string{"operation", "videoEditOperation"} {
			if v, present := src[key]; present && v != nil {
				s, ok := v.(string)
				if !ok {
					return nil, fmt.Errorf("unsupported fal H3 operation")
				}
				norm := strings.ToLower(strings.TrimSpace(s))
				allowedOps := []string{"text_to_video", "image_to_video", "audio_to_video", "reference_to_video"}
				if modelName == ratio_setting.FalH3BeefTVModel {
					allowedOps = append(allowedOps, "inpaint", "replace_element")
				}
				if !common.StringsContains(allowedOps, norm) {
					return nil, fmt.Errorf("unsupported fal H3 operation")
				}
				if seenOp != "" && seenOp != norm {
					return nil, fmt.Errorf("conflicting fal H3 operation values")
				}
				seenOp = norm
				if isH3VideoEditOperation(norm) {
					requestedEditOp = norm
				}
			}
		}
	}
	if requestedEditOp != "" && modelName == ratio_setting.FalH3BeefTVModel {
		return buildH3VideoEditPlan(c, info, raw, meta, spec, requestedEditOp)
	}
	orderedImages := relaycommon.OrderedVideoReferenceImages(raw)
	if err := normalizeH3Content(raw, spec); err != nil {
		return nil, err
	}
	if style, ok := ratio_setting.FalH3StyleForModel(modelName); ok {
		return buildStylePlan(raw, meta, spec, style)
	}
	value := func(key string) any {
		if v, present := raw[key]; present {
			return v
		}
		return meta[key]
	}
	p := &submitPlan{Duration: float64(spec.Seconds.Default), Resolution: spec.DefaultResolution(), Endpoint: endpoint}
	for _, key := range []string{"duration", "seconds"} {
		if v := value(key); v != nil {
			n, err := parseDuration(v)
			if err != nil {
				return nil, err
			}
			p.Duration = n
			break
		}
	}
	minDuration := 0.92
	if ratio_setting.IsFalH3BaseModel(modelName) {
		minDuration = 5
	}
	catalogMin := float64(spec.Seconds.Min)
	if spec.Seconds.FractionalMin > 0 {
		catalogMin = spec.Seconds.FractionalMin
	}
	effectiveMin := max(minDuration, catalogMin)
	effectiveMax := float64(min(15, spec.Seconds.Max))
	if p.Duration < effectiveMin || p.Duration > effectiveMax || ratio_setting.IsFalH3BaseModel(modelName) && p.Duration != math.Trunc(p.Duration) {
		if ratio_setting.IsFalH3BaseModel(modelName) {
			return nil, fmt.Errorf("duration is outside the model's configured range (%g-%gs, whole seconds)", effectiveMin, effectiveMax)
		}
		return nil, fmt.Errorf("duration is outside the model's configured range (%g-%gs)", effectiveMin, effectiveMax)
	}
	if v := value("resolution"); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("resolution must be a string")
		}
		p.Resolution = strings.ToLower(strings.TrimSpace(s))
	}
	resolutions := ratio_setting.FalH3AllowedResolutions(modelName)
	if !common.StringsContains(resolutions, p.Resolution) || !common.StringsContains(spec.Resolutions, p.Resolution) {
		return nil, fmt.Errorf("unsupported fal H3 resolution")
	}
	p.Request.Duration, p.Request.Resolution = &p.Duration, strings.ToUpper(p.Resolution)
	p.Request.Prompt, _ = raw["prompt"].(string)
	if strings.TrimSpace(p.Request.Prompt) == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	p.Request.PromptExpansionMode = "balanced"
	if v := value("prompt_expansion_mode"); v != nil {
		s, ok := v.(string)
		modes := []string{"disabled", "balanced", "quality"}
		if ratio_setting.IsFalH3BaseModel(modelName) {
			modes = append(modes, "fast")
		}
		if !ok || !common.StringsContains(modes, s) {
			return nil, fmt.Errorf("unsupported prompt_expansion_mode")
		}
		p.Request.PromptExpansionMode = s
	}
	if v := value("scene_preset"); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("scene_preset must be a string")
		}
		if norm := ratio_setting.NormalizeVideoScenePreset(s); norm != "" {
			if modelName != ratio_setting.FalH3BeefTVModel {
				return nil, fmt.Errorf("scene_preset is not supported by %s", modelName)
			}
			if !ratio_setting.IsFalH3BeefTVScenePreset(norm) {
				return nil, fmt.Errorf("unsupported scene_preset")
			}
			p.Request.ScenePreset = norm
		}
	}
	for _, field := range []string{"seed", "enable_safety_checker", "sync_mode"} {
		if v := value(field); v != nil {
			data, _ := common.Marshal(v)
			if field == "seed" {
				if err := common.Unmarshal(data, &p.Request.Seed); err != nil {
					return nil, fmt.Errorf("invalid seed")
				}
			} else if field == "sync_mode" {
				if err := common.Unmarshal(data, &p.Request.SyncMode); err != nil {
					return nil, fmt.Errorf("invalid sync_mode")
				}
			} else if err := common.Unmarshal(data, &p.Request.EnableSafetyChecker); err != nil {
				return nil, fmt.Errorf("invalid enable_safety_checker")
			}
		}
	}
	// fal always generates audio, so a mute is rejected rather than silently
	// dropped. A transport that can honor it keeps the explicit choice.
	var mute *bool
	for _, key := range []string{"generate_audio", "audio", "watermark"} {
		v := value(key)
		if v == nil {
			continue
		}
		b, ok := v.(bool)
		if !ok || key == "watermark" && b {
			return nil, fmt.Errorf("%s is not supported by fal H3", key)
		}
		if key == "watermark" {
			continue
		}
		if !allowMute {
			if !b {
				return nil, fmt.Errorf("%s is not supported by fal H3", key)
			}
			continue
		}
		if mute != nil && *mute != b {
			return nil, fmt.Errorf("conflicting audio options")
		}
		choice := b
		mute = &choice
	}
	p.GenerateAudio = mute
	if hasH3ReferencesForModel(raw, meta, modelName) {
		if !ratio_setting.IsFalH3BaseModel(modelName) && spec.Pricing.FalReference == nil {
			return nil, fmt.Errorf("fal reference invoice pricing is not configured")
		}
		if err := buildH3References(c, raw, meta, p, spec, orderedImages); err != nil {
			return nil, err
		}
		p.Cost, err = spec.Pricing.CostSeconds(p.Resolution, p.Duration, 0, len(p.Request.ReferenceImageURLs))
		if !ratio_setting.IsFalH3BaseModel(modelName) {
			snapshot := *spec.Pricing.FalReference
			p.InvoicePricing = &snapshot
			p.Cost = snapshot.ReserveUSD * snapshot.USDCNY * 1.5
		}
		if err != nil || p.Cost <= 0 {
			return nil, fmt.Errorf("fal H3 price is not configured")
		}
		return p, nil
	}
	for _, keys := range []struct {
		dst   *string
		names []string
	}{
		{&p.Request.ImageURL, firstFrameFields},
		{&p.Request.EndImageURL, []string{"end_image_url", "last_frame", "last_frame_url", "last_frame_image", "lastFrameUrl", "image_tail"}},
	} {
		for _, key := range keys.names {
			if err := setFrame(keys.dst, value(key)); err != nil {
				return nil, err
			}
		}
	}
	var images []any
	for _, key := range []string{"images", "image_urls"} {
		if v := value(key); v != nil {
			var ok bool
			images, ok = v.([]any)
			if !ok {
				return nil, fmt.Errorf("%s must be an array", key)
			}
			break
		}
	}
	if len(images) > 2 {
		return nil, fmt.Errorf("fal H3 supports at most two keyframes")
	}
	for i, v := range images {
		dst := &p.Request.ImageURL
		if i == 1 {
			dst = &p.Request.EndImageURL
		}
		if err := setFrame(dst, v); err != nil {
			return nil, err
		}
	}
	if v := value("target_audio_url"); v != nil {
		s, err := mediaURL(v)
		if err != nil {
			return nil, err
		}
		p.Request.TargetAudioURL = s
	}
	if v := value("audio_urls"); v != nil {
		items, ok := v.([]any)
		if !ok || len(items) > 1 {
			return nil, fmt.Errorf("fal H3 supports one target audio")
		}
		for _, item := range items {
			if err := setFrame(&p.Request.TargetAudioURL, item); err != nil {
				return nil, err
			}
		}
	}
	if v := value("content"); v != nil {
		items, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("content must be an array")
		}
		for _, v := range items {
			item, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("invalid content item")
			}
			switch item["type"] {
			case "text":
			case "image_url":
				dst := &p.Request.ImageURL
				if item["role"] == "last_frame" {
					dst = &p.Request.EndImageURL
				} else if item["role"] != nil && item["role"] != "first_frame" {
					return nil, fmt.Errorf("fal H3 supports keyframes, not image references")
				}
				if err := setFrame(dst, item["image_url"]); err != nil {
					return nil, err
				}
			case "audio_url":
				if err := setFrame(&p.Request.TargetAudioURL, item["audio_url"]); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("unsupported fal H3 reference type")
			}
		}
	}
	for _, key := range []string{"video_urls", "reference_images", "reference_image_urls", "reference_videos", "video_url"} {
		if v := value(key); v != nil {
			return nil, fmt.Errorf("%s is not supported by fal H3", key)
		}
	}
	frames := 0
	if p.Request.ImageURL != "" {
		if err := validateImage(p.Request.ImageURL, spec.Images.MaxBytes); err != nil {
			return nil, err
		}
		frames++
	}
	if p.Request.EndImageURL != "" {
		if err := validateImage(p.Request.EndImageURL, spec.Images.MaxBytes); err != nil {
			return nil, err
		}
		frames++
	}
	if frames > spec.Images.Max {
		return nil, fmt.Errorf("too many keyframes for this model")
	}
	if !p.imageMode() {
		ratio := value("aspect_ratio")
		if ratio == nil {
			ratio = value("ratio")
		}
		p.Request.AspectRatio = "16:9"
		if ratio != nil {
			s, ok := ratio.(string)
			if !ok {
				return nil, fmt.Errorf("aspect_ratio must be a string")
			}
			p.Request.AspectRatio = s
		} else if sizeVal, ok := value("size").(string); ok {
			if derived := relaycommon.AspectRatioFromVideoSize(sizeVal); derived != "" {
				p.Request.AspectRatio = derived
			}
		}
		if !common.StringsContains(spec.Ratios, p.Request.AspectRatio) {
			return nil, fmt.Errorf("unsupported fal H3 aspect ratio")
		}
		if p.Request.AspectRatio == "adaptive" {
			return nil, fmt.Errorf("adaptive ratio requires reference-to-video")
		}
	} else if modelName == ratio_setting.FalH3BeefTVModel {
		ratio := value("aspect_ratio")
		if ratio == nil {
			ratio = value("ratio")
		}
		explicitRatio := ""
		if ratio != nil {
			s, ok := ratio.(string)
			if !ok {
				return nil, fmt.Errorf("aspect_ratio must be a string")
			}
			explicitRatio = strings.TrimSpace(s)
		} else if sizeVal, ok := value("size").(string); ok {
			explicitRatio = strings.TrimSpace(relaycommon.AspectRatioFromVideoSize(sizeVal))
		}
		if explicitRatio != "" && explicitRatio != "adaptive" {
			if !common.StringsContains(spec.Ratios, explicitRatio) {
				return nil, fmt.Errorf("unsupported fal H3 aspect ratio")
			}
			p.Request.AspectRatio = explicitRatio
		}
	}
	if p.Request.TargetAudioURL != "" {
		if spec.Audios.Max < 1 || p.Duration < 2 {
			return nil, fmt.Errorf("target audio requires an enabled audio reference and at least two output seconds")
		}
		cache, _ := c.Get("fal_h3_audio")
		measured, _ := cache.(map[string]service.ReferenceAudio)
		if measured == nil {
			measured = map[string]service.ReferenceAudio{}
			c.Set("fal_h3_audio", measured)
		}
		audio, ok := measured[p.Request.TargetAudioURL]
		if !ok {
			var err error
			audio, err = service.LoadReferenceAudio(c.Request.Context(), p.Request.TargetAudioURL)
			if err != nil {
				return nil, fmt.Errorf("target audio cannot be read: %w", err)
			}
			measured[p.Request.TargetAudioURL] = audio
		}
		if audio.DurationSeconds < 2 || audio.SizeBytes > 15000000 || audio.SizeBytes > int64(spec.Audios.MaxBytes) {
			return nil, fmt.Errorf("target audio must be at least two seconds and at most 15 MB")
		}
	}
	p.Cost, err = spec.Pricing.CostSeconds(p.Resolution, p.Duration, 0, frames)
	if err != nil || p.Cost <= 0 {
		return nil, fmt.Errorf("fal H3 price is not configured")
	}
	return p, nil
}

func parseDuration(value any) (float64, error) {
	var raw string
	if text, ok := value.(string); ok {
		raw = strings.TrimSpace(text)
	} else {
		data, err := common.Marshal(value)
		if err != nil {
			return 0, fmt.Errorf("invalid duration")
		}
		raw = string(data)
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("duration must be a finite number")
	}
	return n, nil
}

func mediaURL(v any) (string, error) {
	if v == nil {
		return "", nil
	}
	if item, ok := v.(map[string]any); ok {
		return mediaURL(item["url"])
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("media must be a URL or data URI")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if strings.HasPrefix(s, "data:image/") || strings.HasPrefix(s, "data:audio/") {
		if !strings.Contains(s, ";base64,") {
			return "", fmt.Errorf("media data URI must use base64")
		}
		return s, nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("media requires a public HTTPS URL or base64 data URI")
	}
	if err := common.ValidateURLWithFetchSetting(s, true, false, false, false, nil, nil, []string{"443"}, true); err != nil {
		return "", fmt.Errorf("media URL is not public HTTPS: %w", err)
	}
	return s, nil
}

func validateImage(raw string, maxBytes int) error {
	if !strings.HasPrefix(raw, "data:") {
		return nil
	}
	header, encoded, ok := strings.Cut(raw, ",")
	if !ok || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
		return fmt.Errorf("keyframe must be an image data URI")
	}
	if maxBytes <= 0 || len(encoded) > base64.StdEncoding.EncodedLen(maxBytes) {
		return fmt.Errorf("keyframe exceeds the image size limit")
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(decoded) == 0 || len(decoded) > maxBytes {
		return fmt.Errorf("invalid image base64 or size")
	}
	return nil
}
