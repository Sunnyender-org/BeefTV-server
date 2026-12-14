package fal

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"math"
	"strings"
)

type styleRequest struct {
	Prompt      string  `json:"prompt"`
	Duration    float64 `json:"duration"`
	ImageURL    string  `json:"image_url,omitempty"`
	AspectRatio string  `json:"aspect_ratio,omitempty"`
	Seed        *int    `json:"seed,omitempty"`
	DamageLevel string  `json:"damage_level,omitempty"`
}

func buildStylePlan(raw, meta map[string]any, spec ratio_setting.VideoModelSpec, style ratio_setting.FalH3Style) (*submitPlan, error) {
	value := func(key string) any {
		if v, ok := raw[key]; ok {
			return v
		}
		return meta[key]
	}
	for _, key := range []string{"end_image_url", "last_frame_url", "middle_image_url", "middle_frame_time", "target_audio_url", "audio_urls", "video_urls", "reference_image_urls", "reference_video_urls", "reference_audio_urls", "reference_conditions", "prompt_expansion_mode", "enable_safety_checker", "sync_mode"} {
		if value(key) != nil {
			return nil, fmt.Errorf("%s is not supported by H3 Styles", key)
		}
	}
	if v := value("scene_preset"); v != nil {
		s, ok := v.(string)
		if !ok || ratio_setting.NormalizeVideoScenePreset(s) != "" {
			return nil, fmt.Errorf("scene_preset is not supported by H3 Styles")
		}
	}
	for _, key := range []string{"operation", "videoEditOperation"} {
		if v := value(key); v != nil && v != "text_to_video" && v != "image_to_video" {
			return nil, fmt.Errorf("unsupported H3 Styles operation")
		}
	}
	p := &submitPlan{Duration: float64(spec.Seconds.Default), Resolution: "768p", Endpoint: "minimax/h3-max/styles/" + style.Slug}
	p.Request.Prompt, _ = raw["prompt"].(string)
	if strings.TrimSpace(p.Request.Prompt) == "" {
		return nil, fmt.Errorf("prompt is required")
	}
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
	minSec := max(5, spec.Seconds.Min)
	maxSec := min(15, spec.Seconds.Max)
	if p.Duration < float64(minSec) || p.Duration > float64(maxSec) || p.Duration != math.Trunc(p.Duration) {
		return nil, fmt.Errorf("duration is outside the model's configured whole-second range (%d-%ds)", minSec, maxSec)
	}
	if v := value("resolution"); v != nil && v != "768p" && v != "768P" {
		return nil, fmt.Errorf("H3 Styles outputs 768p")
	}
	for _, key := range append([]string{"image_urls", "images"}, firstFrameFields...) {
		if v := value(key); v != nil {
			if items, ok := v.([]any); ok {
				if len(items) > 1 {
					return nil, fmt.Errorf("H3 Styles accepts one first frame")
				}
				if len(items) == 0 {
					continue
				}
				v = items[0]
			}
			if err := setFrame(&p.Request.ImageURL, v); err != nil {
				return nil, err
			}
		}
	}
	// Shared client content is only a first-frame alias for this endpoint.
	// Reject additional media/roles locally before any paid supplier request.
	if content := value("content"); content != nil {
		items, ok := content.([]any)
		if !ok || len(items) > 1 {
			return nil, fmt.Errorf("H3 Styles accepts one first frame")
		}
		for _, value := range items {
			item, ok := value.(map[string]any)
			if !ok || item["type"] != "image_url" || item["role"] != "first_frame" {
				return nil, fmt.Errorf("H3 Styles content requires a first_frame image")
			}
			for key := range item {
				if key != "type" && key != "role" && key != "image_url" {
					return nil, fmt.Errorf("unsupported H3 Styles content field")
				}
			}
			if err := setFrame(&p.Request.ImageURL, item["image_url"]); err != nil {
				return nil, err
			}
		}
	}
	if err := validateImage(p.Request.ImageURL, spec.Images.MaxBytes); err != nil {
		return nil, err
	}
	if v := value("seed"); v != nil {
		data, _ := common.Marshal(v)
		if common.Unmarshal(data, &p.Request.Seed) != nil {
			return nil, fmt.Errorf("invalid seed")
		}
	}
	p.Request.AspectRatio = "16:9"
	explicitRatio := ""
	for _, key := range []string{"aspect_ratio", "ratio"} {
		if v := value(key); v != nil {
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("invalid aspect ratio")
			}
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				explicitRatio = trimmed
				break
			}
		}
	}
	if explicitRatio != "" {
		p.Request.AspectRatio = explicitRatio
	} else if sizeVal, ok := value("size").(string); ok {
		if derived := relaycommon.AspectRatioFromVideoSize(sizeVal); derived != "" {
			p.Request.AspectRatio = derived
		}
	}
	if !common.StringsContains(spec.Ratios, p.Request.AspectRatio) {
		return nil, fmt.Errorf("unsupported style aspect ratio")
	}
	damage := ""
	if style.Slug == "vhs" {
		damage = "medium"
	}
	if v := value("damage_level"); v != nil {
		s, ok := v.(string)
		if !ok || style.Slug != "vhs" || !common.StringsContains([]string{"light", "medium", "heavy"}, s) {
			return nil, fmt.Errorf("invalid VHS damage_level")
		}
		damage = s
	}
	p.Style = &styleRequest{Prompt: p.Request.Prompt, Duration: p.Duration, ImageURL: p.Request.ImageURL, AspectRatio: p.Request.AspectRatio, Seed: p.Request.Seed, DamageLevel: damage}
	var err error
	p.Cost, err = spec.Pricing.CostSeconds("768p", p.Duration, 0, 0)
	if err != nil || p.Cost <= 0 {
		return nil, fmt.Errorf("H3 Styles price is not configured")
	}
	return p, nil
}
