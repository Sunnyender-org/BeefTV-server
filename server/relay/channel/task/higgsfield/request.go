package higgsfield

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	Model          = ratio_setting.HiggsfieldMagi2Model
	EndpointPrefix = "sand/magi-2"

	modeTextToVideo      = "text-to-video"
	modeImageToVideo     = "image-to-video"
	modeReferenceToVideo = "reference-to-video"

	MinDurationSeconds           = 4
	MaxDurationSeconds           = 30
	DefaultDurationSeconds       = 5
	MaxPromptChars               = 15000
	MaxURLChars                  = 8192
	MaxImages                    = 10
	MaxVideos                    = 5
	MaxAudios                    = 5
	MaxImageBytes                = 30 * 1024 * 1024
	MaxVideoBytes                = 200 * 1024 * 1024
	MaxAudioBytes                = 15 * 1024 * 1024
	MinMediaDurationSeconds      = 2.0
	MaxMediaDurationSeconds      = 30.0
	MaxMediaTotalDurationSeconds = 30.0
	MaxSeed                      = 4294967295
)

var (
	AllowedResolutions  = []string{"1080p"}
	AllowedAspectRatios = []string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}
)

// textToVideoRequest matches /sand/magi-2/text-to-video (additionalProperties: false).
type textToVideoRequest struct {
	Prompt        string  `json:"prompt"`
	Duration      *int    `json:"duration,omitempty"`
	Resolution    *string `json:"resolution,omitempty"`
	AspectRatio   *string `json:"aspect_ratio,omitempty"`
	GenerateAudio *bool   `json:"generate_audio,omitempty"`
	Seed          *int64  `json:"seed,omitempty"`
}

// imageToVideoRequest matches /sand/magi-2/image-to-video (additionalProperties: false).
type imageToVideoRequest struct {
	ImageURL      string  `json:"image_url"`
	EndImageURL   *string `json:"end_image_url,omitempty"`
	Prompt        *string `json:"prompt,omitempty"`
	Duration      *int    `json:"duration,omitempty"`
	Resolution    *string `json:"resolution,omitempty"`
	AspectRatio   *string `json:"aspect_ratio,omitempty"`
	GenerateAudio *bool   `json:"generate_audio,omitempty"`
	Seed          *int64  `json:"seed,omitempty"`
}

// referenceToVideoRequest matches /sand/magi-2/reference-to-video (additionalProperties: false).
type referenceToVideoRequest struct {
	ImageURLs     []string `json:"image_urls,omitempty"`
	VideoURLs     []string `json:"video_urls,omitempty"`
	AudioURLs     []string `json:"audio_urls,omitempty"`
	Prompt        *string  `json:"prompt,omitempty"`
	Duration      *int     `json:"duration,omitempty"`
	Resolution    *string  `json:"resolution,omitempty"`
	AspectRatio   *string  `json:"aspect_ratio,omitempty"`
	GenerateAudio *bool    `json:"generate_audio,omitempty"`
	Seed          *int64   `json:"seed,omitempty"`
}

type submitPlan struct {
	Mode          string
	Prompt        string
	Duration      int
	Resolution    string
	AspectRatio   string
	GenerateAudio bool
	Seed          *int64
	FirstFrame    string
	EndFrame      string
	ImageURLs     []string
	VideoURLs     []string
	AudioURLs     []string
	Cost          float64
}

func (p *submitPlan) requestBody() any {
	dur := p.Duration
	res := p.Resolution
	ratio := p.AspectRatio
	audio := p.GenerateAudio
	var promptPtr *string
	if strings.TrimSpace(p.Prompt) != "" {
		trimmed := p.Prompt
		promptPtr = &trimmed
	}
	switch p.Mode {
	case modeImageToVideo:
		req := imageToVideoRequest{
			ImageURL:      p.FirstFrame,
			Prompt:        promptPtr,
			Duration:      &dur,
			Resolution:    &res,
			AspectRatio:   &ratio,
			GenerateAudio: &audio,
			Seed:          p.Seed,
		}
		if p.EndFrame != "" {
			end := p.EndFrame
			req.EndImageURL = &end
		}
		return req
	case modeReferenceToVideo:
		return referenceToVideoRequest{
			ImageURLs:     p.ImageURLs,
			VideoURLs:     p.VideoURLs,
			AudioURLs:     p.AudioURLs,
			Prompt:        promptPtr,
			Duration:      &dur,
			Resolution:    &res,
			AspectRatio:   &ratio,
			GenerateAudio: &audio,
			Seed:          p.Seed,
		}
	default:
		return textToVideoRequest{
			Prompt:        p.Prompt,
			Duration:      &dur,
			Resolution:    &res,
			AspectRatio:   &ratio,
			GenerateAudio: &audio,
			Seed:          p.Seed,
		}
	}
}

func supportedUpstreamModel(modelName, specID string) bool {
	m := strings.TrimSpace(modelName)
	return m == "" || m == specID || m == Model || m == EndpointPrefix
}

func buildPlan(c *gin.Context, info *relaycommon.RelayInfo) (*submitPlan, error) {
	spec, ok := relaycommon.RequestVideoModel(c, info)
	if !ok || spec.Payload != ratio_setting.PayloadHiggsfieldMagi2 || spec.Seconds == nil {
		return nil, fmt.Errorf("Higgsfield MAGI-2 requires a configured CNY video catalog price")
	}
	modelName := info.UpstreamModelName
	if modelName == "" {
		modelName = info.OriginModelName
	}
	if !supportedUpstreamModel(modelName, spec.ID) {
		return nil, fmt.Errorf("unsupported Higgsfield video model")
	}

	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return nil, err
	}
	meta, _ := raw["metadata"].(map[string]any)
	value := func(key string) any {
		if v, present := raw[key]; present {
			return v
		}
		return meta[key]
	}

	operation, err := parseOperation(raw, meta)
	if err != nil {
		return nil, err
	}

	duration := spec.Seconds.Default
	if duration <= 0 {
		duration = DefaultDurationSeconds
	}
	for _, key := range []string{"duration", "seconds"} {
		if v := value(key); v != nil {
			n, err := parseStrictInt(v, key)
			if err != nil {
				return nil, err
			}
			duration = n
			break
		}
	}
	minDuration := max(MinDurationSeconds, spec.Seconds.Min)
	maxDuration := min(MaxDurationSeconds, spec.Seconds.Max)
	if duration < minDuration || duration > maxDuration {
		return nil, fmt.Errorf("duration must be an integer between %d and %d seconds", minDuration, maxDuration)
	}

	resolution := strings.ToLower(strings.TrimSpace(spec.DefaultResolution()))
	if resolution == "" {
		resolution = "1080p"
	}
	if v := value("resolution"); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("resolution must be a string")
		}
		resolution = strings.ToLower(strings.TrimSpace(s))
	}
	if !common.StringsContains(AllowedResolutions, resolution) || !common.StringsContains(spec.Resolutions, resolution) {
		return nil, fmt.Errorf("unsupported Higgsfield MAGI-2 resolution")
	}

	aspectRatio := "16:9"
	if len(spec.Ratios) > 0 {
		aspectRatio = spec.Ratios[0]
	}
	explicitRatio := false
	for _, key := range []string{"aspect_ratio", "ratio"} {
		if v := value(key); v != nil {
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("%s must be a string", key)
			}
			aspectRatio = strings.TrimSpace(s)
			explicitRatio = true
			break
		}
	}
	if !explicitRatio {
		if sizeVal, ok := value("size").(string); ok {
			if derived := relaycommon.AspectRatioFromVideoSize(sizeVal); derived != "" {
				aspectRatio = derived
			}
		}
	}
	if !common.StringsContains(AllowedAspectRatios, aspectRatio) || (len(spec.Ratios) > 0 && !common.StringsContains(spec.Ratios, aspectRatio)) {
		return nil, fmt.Errorf("unsupported Higgsfield MAGI-2 aspect ratio")
	}

	generateAudio := true
	var explicitAudio *bool
	for _, key := range []string{"generate_audio", "audio"} {
		v := value(key)
		if v == nil {
			continue
		}
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("%s must be a boolean", key)
		}
		if explicitAudio != nil && *explicitAudio != b {
			return nil, fmt.Errorf("conflicting audio options")
		}
		choice := b
		explicitAudio = &choice
	}
	if explicitAudio != nil {
		if *explicitAudio && !spec.Audio {
			return nil, fmt.Errorf("audio generation is not supported")
		}
		generateAudio = *explicitAudio
	} else if !spec.Audio {
		generateAudio = false
	}

	if v := value("watermark"); v != nil {
		b, ok := v.(bool)
		if !ok || b {
			return nil, fmt.Errorf("watermark is not supported by Higgsfield MAGI-2")
		}
	}

	var seedPtr *int64
	if v := value("seed"); v != nil {
		n, err := parseStrictInt64(v, "seed")
		if err != nil {
			return nil, err
		}
		if n < 0 || n > MaxSeed {
			return nil, fmt.Errorf("seed must be an integer between 0 and %d", MaxSeed)
		}
		seedPtr = &n
	}

	var prompt string
	if v, exists := raw["prompt"]; exists && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("prompt must be a string")
		}
		prompt = s
	}
	if strings.TrimSpace(prompt) != "" && utf8.RuneCountInString(prompt) > MaxPromptChars {
		return nil, fmt.Errorf("prompt exceeds maximum length of %d characters", MaxPromptChars)
	}

	p := &submitPlan{
		Mode:          modeTextToVideo,
		Prompt:        prompt,
		Duration:      duration,
		Resolution:    resolution,
		AspectRatio:   aspectRatio,
		GenerateAudio: generateAudio,
		Seed:          seedPtr,
	}

	if err := populateMediaInputs(raw, meta, value, operation, p); err != nil {
		return nil, err
	}

	if p.Mode == modeTextToVideo && strings.TrimSpace(p.Prompt) == "" {
		return nil, fmt.Errorf("prompt is required")
	}

	if err := validateMediaLimitsAndDurations(c, p, spec); err != nil {
		return nil, err
	}

	cost, err := priceSubmitPlan(p, spec)
	if err != nil {
		return nil, err
	}
	p.Cost = cost
	return p, nil
}

func priceSubmitPlan(p *submitPlan, spec ratio_setting.VideoModelSpec) (float64, error) {
	imageCount := len(p.ImageURLs)
	if p.FirstFrame != "" {
		imageCount++
	}
	if p.EndFrame != "" {
		imageCount++
	}
	cost, err := spec.Pricing.CostSeconds(p.Resolution, float64(p.Duration), 0, imageCount)
	if err != nil || cost <= 0 {
		return 0, fmt.Errorf("Higgsfield MAGI-2 price is not configured")
	}
	return cost, nil
}

func parseOperation(raw, meta map[string]any) (string, error) {
	op, err := relaycommon.VideoOperation(raw)
	if err != nil {
		return "", err
	}
	for _, values := range []map[string]any{raw, meta} {
		if v, exists := values["videoEditOperation"]; exists && v != nil {
			s, ok := v.(string)
			if !ok {
				return "", fmt.Errorf("videoEditOperation must be a string")
			}
			s = strings.TrimSpace(s)
			if op != "" && s != "" && op != s {
				return "", fmt.Errorf("conflicting video operations")
			}
			if s != "" {
				op = s
			}
		}
	}
	switch op {
	case "", "text_to_video", "image_to_video", "reference_to_video", "audio_to_video":
		return op, nil
	default:
		return "", fmt.Errorf("unsupported Higgsfield MAGI-2 operation")
	}
}

func parseStrictInt(value any, field string) (int, error) {
	n, err := parseStrictInt64(value, field)
	if err != nil {
		return 0, err
	}
	if n < math.MinInt32 || n > math.MaxInt32 {
		return 0, fmt.Errorf("%s is out of integer range", field)
	}
	return int(n), nil
}

func parseStrictInt64(value any, field string) (int64, error) {
	switch v := value.(type) {
	case int:
		return int64(v), nil
	case int64:
		return v, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
		return int64(v), nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
		n, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
		return n, nil
	default:
		data, err := common.Marshal(value)
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
		var n int64
		if err := common.Unmarshal(data, &n); err != nil {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
		return n, nil
	}
}

func minPositive(a, b int) int {
	if b > 0 && b < a {
		return b
	}
	return a
}

func minPositiveFloat(a, b float64) float64 {
	if b > 0 && b < a {
		return b
	}
	return a
}
