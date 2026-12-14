package sandai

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
	Model       = ratio_setting.SandAIMagi2Model
	ArkBasePath = "/compatible/ark/api/v3"
	TasksPath   = "/contents/generations/tasks"

	ModeTextToVideo      = "text_to_video"
	ModeImageToVideo     = "image_to_video"
	ModeReferenceToVideo = "reference_to_video"

	modeTextToVideo      = ModeTextToVideo
	modeImageToVideo     = ModeImageToVideo
	modeReferenceToVideo = ModeReferenceToVideo

	MinDurationSeconds           = 4
	MaxDurationSeconds           = 30
	DefaultDurationSeconds       = 5
	MaxPromptChars               = 15000
	MaxURLChars                  = 8192
	MaxImages                    = 10
	MaxVideos                    = 5
	MaxAudios                    = 5
	MaxContentItems              = 21
	MaxImageBytes                = 30_000_000
	MaxImagePixels               = 16_000_000
	MaxVideoBytes                = 200_000_000
	MaxAudioBytes                = 15_000_000
	MaxRequestBodyBytes          = 64_000_000
	MinMediaDurationSeconds      = 2.0
	MaxMediaDurationSeconds      = 30.0
	MaxMediaTotalDurationSeconds = 30.0
	MaxSeed                      = 4294967295
)

var (
	AllowedResolutions  = []string{"1080p"}
	AllowedAspectRatios = []string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}
)

type arkMediaURL struct {
	URL string `json:"url"`
}

type arkContentItem struct {
	Type     string       `json:"type"`
	Text     string       `json:"text,omitempty"`
	Role     string       `json:"role,omitempty"`
	ImageURL *arkMediaURL `json:"image_url,omitempty"`
	VideoURL *arkMediaURL `json:"video_url,omitempty"`
	AudioURL *arkMediaURL `json:"audio_url,omitempty"`
}

// createTaskRequest matches Sand AI POST /compatible/ark/api/v3/contents/generations/tasks.
// Unsupported Ark fields (frames, output_format, camera_fixed, return_last_frame,
// draft, service_tier, callback_url, execution_expires_after, priority,
// safety_identifier, tools) are deliberately absent.
type createTaskRequest struct {
	Model         string           `json:"model"`
	Content       []arkContentItem `json:"content"`
	Duration      int              `json:"duration"`
	Ratio         string           `json:"ratio"`
	Resolution    string           `json:"resolution"`
	GenerateAudio *bool            `json:"generate_audio,omitempty"`
	EnhancePrompt *bool            `json:"enhance_prompt,omitempty"`
	Seed          *int64           `json:"seed,omitempty"`
	Watermark     *bool            `json:"watermark,omitempty"`
}

type SubmitPlan = submitPlan

type PlanOptions struct {
	AllowWatermark       bool
	DisallowImageToVideo bool
	RequirePrompt        bool
	RequireHTTPSMedia    bool
	AllowUpstreamModel   func(modelName, specID string) bool
}

type orderedMediaItem struct {
	Kind string // "image_url", "video_url", "audio_url"
	URL  string
}

type submitPlan struct {
	UpstreamModel string
	Mode          string
	Prompt        string
	Duration      int
	Resolution    string
	AspectRatio   string
	GenerateAudio bool
	EnhancePrompt *bool
	Seed          *int64
	Watermark     *bool
	FirstFrame    string
	EndFrame      string
	MediaItems    []orderedMediaItem
	Cost          float64
}

func (p *submitPlan) requestBody() createTaskRequest {
	content := make([]arkContentItem, 0, 1+len(p.MediaItems)+2)
	if strings.TrimSpace(p.Prompt) != "" {
		content = append(content, arkContentItem{
			Type: "text",
			Text: p.Prompt,
		})
	}
	switch p.Mode {
	case modeImageToVideo:
		content = append(content, arkContentItem{
			Type:     "image_url",
			Role:     "first_frame",
			ImageURL: &arkMediaURL{URL: p.FirstFrame},
		})
		if p.EndFrame != "" {
			content = append(content, arkContentItem{
				Type:     "image_url",
				Role:     "last_frame",
				ImageURL: &arkMediaURL{URL: p.EndFrame},
			})
		}
	case modeReferenceToVideo:
		for _, item := range p.MediaItems {
			switch item.Kind {
			case "image_url":
				content = append(content, arkContentItem{
					Type:     "image_url",
					Role:     "reference_image",
					ImageURL: &arkMediaURL{URL: item.URL},
				})
			case "video_url":
				content = append(content, arkContentItem{
					Type:     "video_url",
					Role:     "reference_video",
					VideoURL: &arkMediaURL{URL: item.URL},
				})
			case "audio_url":
				content = append(content, arkContentItem{
					Type:     "audio_url",
					Role:     "reference_audio",
					AudioURL: &arkMediaURL{URL: item.URL},
				})
			}
		}
	}
	audio := p.GenerateAudio
	modelName := p.UpstreamModel
	if modelName == "" {
		modelName = Model
	}
	return createTaskRequest{
		Model:         modelName,
		Content:       content,
		Duration:      p.Duration,
		Ratio:         p.AspectRatio,
		Resolution:    p.Resolution,
		GenerateAudio: &audio,
		EnhancePrompt: p.EnhancePrompt,
		Seed:          p.Seed,
		Watermark:     p.Watermark,
	}
}

func (p *submitPlan) imageCount() int {
	if p.Mode == modeImageToVideo {
		n := 0
		if p.FirstFrame != "" {
			n++
		}
		if p.EndFrame != "" {
			n++
		}
		return n
	}
	n := 0
	for _, item := range p.MediaItems {
		if item.Kind == "image_url" {
			n++
		}
	}
	return n
}

func supportedUpstreamModel(modelName, specID string) bool {
	m := strings.TrimSpace(modelName)
	return m == "" || m == specID || m == Model
}

func buildPlan(c *gin.Context, info *relaycommon.RelayInfo, baseURL string) (*submitPlan, error) {
	return BuildMagi2Plan(c, info, PlanOptions{
		AllowWatermark:     !sandaiIsOverseasEndpoint(baseURL),
		AllowUpstreamModel: supportedUpstreamModel,
	})
}

// BuildMagi2Plan validates and prices a MAGI-2 submission using the canonical
// Sand AI / MAGI-2 catalog contract so sibling suppliers (e.g. TokenHub) share
// identical request parsing, media duration/size probing, and CNY pricing.
func BuildMagi2Plan(c *gin.Context, info *relaycommon.RelayInfo, opts PlanOptions) (*SubmitPlan, error) {
	spec, ok := relaycommon.RequestVideoModel(c, info)
	if !ok || spec.Payload != ratio_setting.PayloadSandAIMagi2 || spec.Seconds == nil {
		return nil, fmt.Errorf("MAGI-2 requires a configured CNY video catalog price")
	}
	modelName := strings.TrimSpace(info.UpstreamModelName)
	if modelName == "" {
		modelName = strings.TrimSpace(info.OriginModelName)
	}
	allowUpstream := opts.AllowUpstreamModel
	if allowUpstream == nil {
		allowUpstream = supportedUpstreamModel
	}
	if !allowUpstream(modelName, spec.ID) {
		return nil, fmt.Errorf("unsupported MAGI-2 video model")
	}
	if modelName == "" {
		modelName = Model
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
		if trimmed := strings.ToLower(strings.TrimSpace(s)); trimmed != "" {
			resolution = trimmed
		}
	}
	if !common.StringsContains(AllowedResolutions, resolution) || !common.StringsContains(spec.Resolutions, resolution) {
		return nil, fmt.Errorf("unsupported MAGI-2 resolution")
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
		return nil, fmt.Errorf("unsupported MAGI-2 aspect ratio")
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

	enhancePrompt, err := parseEnhancePrompt(value)
	if err != nil {
		return nil, err
	}

	var watermarkPtr *bool
	if v := value("watermark"); v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("watermark must be a boolean")
		}
		if b {
			if !opts.AllowWatermark {
				return nil, fmt.Errorf("watermark is not supported on this MAGI-2 route")
			}
			enabled := true
			watermarkPtr = &enabled
		}
	}

	var seedPtr *int64
	if v := value("seed"); v != nil {
		n, err := parseStrictInt64(v, "seed")
		if err != nil {
			return nil, err
		}
		if n != -1 {
			if n < 0 || n > MaxSeed {
				return nil, fmt.Errorf("seed must be -1 or an integer between 0 and %d", MaxSeed)
			}
			seedPtr = &n
		}
	}

	var prompt string
	if v, exists := raw["prompt"]; exists && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("prompt must be a string")
		}
		prompt = s
	}
	if strings.TrimSpace(prompt) == "" {
		if textFromContent, err := extractPromptFromContent(raw, meta); err != nil {
			return nil, err
		} else if textFromContent != "" {
			prompt = textFromContent
		}
	}
	if strings.TrimSpace(prompt) != "" && utf8.RuneCountInString(prompt) > MaxPromptChars {
		return nil, fmt.Errorf("prompt exceeds maximum length of %d characters", MaxPromptChars)
	}

	p := &submitPlan{
		UpstreamModel: modelName,
		Mode:          modeTextToVideo,
		Prompt:        prompt,
		Duration:      duration,
		Resolution:    resolution,
		AspectRatio:   aspectRatio,
		GenerateAudio: generateAudio,
		EnhancePrompt: enhancePrompt,
		Seed:          seedPtr,
		Watermark:     watermarkPtr,
	}

	if err := populateMediaInputs(raw, meta, value, operation, p); err != nil {
		return nil, err
	}

	if opts.DisallowImageToVideo && p.Mode == modeImageToVideo {
		return nil, fmt.Errorf("first_frame and last_frame are not supported on this MAGI-2 route; use reference_image instead")
	}

	if (p.Mode == modeTextToVideo || opts.RequirePrompt) && strings.TrimSpace(p.Prompt) == "" {
		return nil, fmt.Errorf("prompt is required")
	}

	if err := validateMediaLimitsAndDurations(c, p, spec, opts.RequireHTTPSMedia); err != nil {
		return nil, err
	}

	if req := p.requestBody(); len(req.Content) == 0 || len(req.Content) > MaxContentItems {
		return nil, fmt.Errorf("content must contain between 1 and %d items", MaxContentItems)
	}

	cost, err := priceSubmitPlan(p, spec)
	if err != nil {
		return nil, err
	}
	p.Cost = cost
	return p, nil
}

func parseEnhancePrompt(value func(string) any) (*bool, error) {
	var result *bool
	apply := func(b bool) error {
		if result != nil && *result != b {
			return fmt.Errorf("conflicting prompt enhancement options")
		}
		choice := b
		result = &choice
		return nil
	}
	for _, key := range []string{"enhance_prompt", "prompt_extend"} {
		v := value(key)
		if v == nil {
			continue
		}
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("%s must be a boolean", key)
		}
		if err := apply(b); err != nil {
			return nil, err
		}
	}
	if v := value("prompt_expansion_mode"); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("prompt_expansion_mode must be a string")
		}
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "":
		case "disabled":
			if err := apply(false); err != nil {
				return nil, err
			}
		case "fast", "balanced", "quality":
			if err := apply(true); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unsupported prompt_expansion_mode")
		}
	}
	return result, nil
}

func extractPromptFromContent(raw, meta map[string]any) (string, error) {
	src := raw["content"]
	if src == nil {
		src = meta["content"]
	}
	items, ok := src.([]any)
	if !ok {
		return "", nil
	}
	var found string
	for _, entry := range items {
		obj, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := obj["type"].(string)
		if kind != "text" && kind != "prompt" {
			continue
		}
		txt, ok := obj["text"].(string)
		if !ok {
			return "", fmt.Errorf("text content item must contain a string text field")
		}
		if strings.TrimSpace(txt) == "" {
			continue
		}
		if found != "" {
			return "", fmt.Errorf("at most one text prompt item is supported")
		}
		found = txt
	}
	return found, nil
}

func priceSubmitPlan(p *submitPlan, spec ratio_setting.VideoModelSpec) (float64, error) {
	cost, err := spec.Pricing.CostSeconds(p.Resolution, float64(p.Duration), 0, p.imageCount())
	if err != nil || cost <= 0 {
		return 0, fmt.Errorf("MAGI-2 price is not configured")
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
		return "", fmt.Errorf("unsupported MAGI-2 operation")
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
