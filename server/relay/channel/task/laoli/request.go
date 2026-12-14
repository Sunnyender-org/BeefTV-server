// Package laoli translates the gateway's Seedance request into Laoli's video
// protocol. It never forwards native Ark options or invents token usage.
package laoli

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

type Reference struct {
	Type            string   `json:"type"`
	Role            string   `json:"role"`
	Source          string   `json:"source"`
	DurationSeconds *float64 `json:"duration_seconds,omitempty"`
}

type Request struct {
	Model       string      `json:"model"`
	Prompt      string      `json:"prompt"`
	Seconds     int         `json:"seconds"`
	Resolution  string      `json:"resolution"`
	AspectRatio string      `json:"aspect_ratio"`
	References  []Reference `json:"references,omitempty"`
}

type MediaFacts struct {
	DurationSeconds float64
	SizeBytes       int64
}
type Probe func(context.Context, string, string) (MediaFacts, error)
type Plan struct {
	Request     Request
	Cost        float64
	PublicModel string
}

// Prepare measures audio/video rather than trusting client duration hints.
// All references keep their original order, including repeated references.
func Prepare(ctx context.Context, raw map[string]any, spec ratio_setting.VideoModelSpec, probe Probe) (*Plan, error) {
	if spec.Seconds == nil || spec.Pricing.Mode != "seconds" {
		return nil, fmt.Errorf("Laoli requires configured output-second pricing")
	}
	if operation, err := relaycommon.VideoOperation(raw); err != nil {
		return nil, err
	} else if operation != "" {
		normalized, err := relaycommon.NormalizeVideoRequest(raw)
		if err != nil {
			return nil, err
		}
		if err := relaycommon.NormalizeSeedanceOperation(spec, normalized); err != nil {
			return nil, err
		}
		raw = normalized
	}
	if err := validateFields(raw); err != nil {
		return nil, err
	}
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil {
		return nil, err
	}
	prompt, _ := raw["prompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		var parts []string
		for _, item := range eff.Items {
			if item["type"] == "text" {
				if v, ok := item["text"].(string); ok {
					parts = append(parts, v)
				}
			}
		}
		prompt = strings.Join(parts, "\n")
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("prompt must contain 1–4000 characters")
	}
	prompt = eff.AppendImageLabels(prompt)
	if utf8.RuneCountInString(prompt) > 4000 {
		return nil, fmt.Errorf("prompt must contain 1–4000 characters")
	}
	p := &Plan{PublicModel: spec.ID, Request: Request{Prompt: prompt, Seconds: spec.Seconds.Default, Resolution: spec.DefaultResolution(), AspectRatio: "16:9"}}
	if eff.Duration != nil {
		p.Request.Seconds = *eff.Duration
	}
	if p.Request.Seconds < spec.Seconds.Min || p.Request.Seconds > spec.Seconds.Max {
		return nil, fmt.Errorf("seconds must be between %d and %d", spec.Seconds.Min, spec.Seconds.Max)
	}
	if eff.Resolution != nil {
		p.Request.Resolution = *eff.Resolution
	}
	rate, ok := spec.Pricing.Rates[p.Request.Resolution]
	if !ok || !common.StringsContains(spec.Resolutions, p.Request.Resolution) {
		return nil, fmt.Errorf("resolution is not supported")
	}
	if rate.Input != 0 || spec.Pricing.ReferenceImage != 0 {
		return nil, fmt.Errorf("Laoli reference inputs must not carry an extra charge")
	}
	if eff.OmniReferenceTaskType != nil && *eff.OmniReferenceTaskType != "auto" && *eff.OmniReferenceTaskType != "reference" {
		return nil, fmt.Errorf("this model supports reference generation, not editing or extension")
	}
	if eff.Ratio != nil {
		p.Request.AspectRatio = *eff.Ratio
	}
	if !common.StringsContains(spec.Ratios, p.Request.AspectRatio) {
		return nil, fmt.Errorf("aspect ratio is not supported")
	}
	if eff.GenerateAudio != nil && !*eff.GenerateAudio {
		return nil, fmt.Errorf("this model cannot disable generated audio")
	}
	if eff.Watermark != nil && *eff.Watermark {
		return nil, fmt.Errorf("this model does not support enabling a watermark")
	}
	counts := map[string]int{}
	maxTotal := 12
	if spec.ID == "seedance-2.5" {
		maxTotal = 50
	}
	factsCache := map[string]MediaFacts{}
	for _, item := range eff.Items {
		kind, _ := item["type"].(string)
		if kind == "text" {
			continue
		}
		limits := spec.Images
		switch kind {
		case "image_url":
		case "video_url":
			limits = spec.Videos
		case "audio_url":
			limits = spec.Audios
		default:
			return nil, fmt.Errorf("unsupported reference type")
		}
		role, _ := item["role"].(string)
		if role == "first_frame" || role == "last_frame" {
			return nil, fmt.Errorf("this model accepts reference materials only; use reference mode instead of first/last frames")
		}
		if role != "" && role != "reference" && role != "reference_"+strings.TrimSuffix(kind, "_url") {
			return nil, fmt.Errorf("unsupported reference role")
		}
		counts[kind]++
		if counts[kind] > limits.Max {
			return nil, fmt.Errorf("too many %s references", strings.TrimSuffix(kind, "_url"))
		}
		media, _ := item[kind].(map[string]any)
		source, _ := media["url"].(string)
		u, err := url.Parse(source)
		inline := strings.HasPrefix(source, "data:"+strings.TrimSuffix(kind, "_url")+"/")
		if !inline && (err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "") {
			return nil, fmt.Errorf("references require a public HTTPS file URL")
		}
		ref := Reference{Type: strings.TrimSuffix(kind, "_url"), Role: "reference", Source: source}
		if probe == nil {
			return nil, fmt.Errorf("reference media validation is unavailable")
		}
		cacheKey := kind + "\n" + source
		facts, found := factsCache[cacheKey]
		if !found {
			facts, err = probe(ctx, ref.Type, source)
			if err != nil {
				return nil, fmt.Errorf("%s reference %d: %w", ref.Type, counts[kind], err)
			}
			factsCache[cacheKey] = facts
		}
		if facts.SizeBytes <= 0 || facts.SizeBytes > int64(limits.MaxBytes) {
			return nil, fmt.Errorf("%s reference exceeds the supported file size", ref.Type)
		}
		if ref.Type != "image" {
			duration := facts.DurationSeconds
			if math.IsNaN(duration) || math.IsInf(duration, 0) || duration < 2 || duration > float64(spec.Seconds.Max) {
				return nil, fmt.Errorf("%s reference duration must be 2–%d seconds", ref.Type, spec.Seconds.Max)
			}
			ref.DurationSeconds = &duration
		}
		p.Request.References = append(p.Request.References, ref)
		if len(p.Request.References) > maxTotal {
			return nil, fmt.Errorf("at most %d reference materials are supported", maxTotal)
		}
	}
	p.Cost = float64(p.Request.Seconds) * rate.Output
	if math.IsNaN(p.Cost) || math.IsInf(p.Cost, 0) || p.Cost <= 0 {
		return nil, fmt.Errorf("invalid output-second price")
	}
	return p, nil
}

func (p *Plan) Body(upstreamModel string) ([]byte, error) {
	switch upstreamModel {
	case "sd-native-full-2.0", "sd-native-full-2.5", "原生不卡人脸-全参2.0", "原生不卡人脸-全参2.5":
	default:
		return nil, fmt.Errorf("unsupported Laoli model mapping")
	}
	if (p.PublicModel == "seedance-2.0") != (upstreamModel == "sd-native-full-2.0" || upstreamModel == "原生不卡人脸-全参2.0") {
		return nil, fmt.Errorf("Laoli model mapping changes model version")
	}
	request := p.Request
	request.Model = upstreamModel
	return common.Marshal(request)
}

func validateFields(raw map[string]any) error {
	allowed := map[string]bool{"model": true, "prompt": true, "seconds": true, "duration": true, "resolution": true, "ratio": true, "aspect_ratio": true, "size": true, "content": true, "metadata": true, "image": true, "images": true, "reference_images": true, "reference_image_urls": true, "input_references": true, "reference_videos": true, "reference_audios": true, "generate_audio": true, "watermark": true, "omni_reference_task_type": true, "n": true}
	metaAllowed := map[string]bool{"duration": true, "resolution": true, "ratio": true, "aspect_ratio": true, "size": true, "content": true, "generate_audio": true, "watermark": true, "omni_reference_task_type": true}
	for key := range raw {
		if !allowed[relaycommon.NormalizeVideoAlias(key)] && key != "image_urls" && !relaycommon.IsVideoCompatDecoration(key) {
			return fmt.Errorf("unsupported Laoli parameter %s", key)
		}
	}
	if rawSize, exists := raw["size"]; exists && rawSize != nil {
		s, ok := rawSize.(string)
		if !ok || relaycommon.AspectRatioFromVideoSize(s) == "" {
			return fmt.Errorf("unsupported Laoli parameter size")
		}
	}
	if n, ok := raw["n"]; ok {
		v, err := relaycommon.ParseVideoInt(n)
		if err != nil || v != 1 {
			return fmt.Errorf("only one video per request is supported")
		}
	}
	meta, _ := raw["metadata"].(map[string]any)
	if encoded, ok := raw["metadata"].(string); ok && strings.TrimSpace(encoded) != "" {
		if err := common.UnmarshalJsonStr(encoded, &meta); err != nil {
			return fmt.Errorf("invalid metadata")
		}
	}
	if meta != nil {
		for key := range meta {
			if !metaAllowed[key] && !relaycommon.IsVideoCompatDecoration(key) {
				return fmt.Errorf("unsupported Laoli metadata %s", key)
			}
		}
		if metaSize, exists := meta["size"]; exists && metaSize != nil {
			s, ok := metaSize.(string)
			if !ok || relaycommon.AspectRatioFromVideoSize(s) == "" {
				return fmt.Errorf("unsupported Laoli metadata size")
			}
		}
	}
	return nil
}
