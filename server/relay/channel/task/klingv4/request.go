package klingv4

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	Model          = ratio_setting.KlingV4Model
	FlashModel     = ratio_setting.KlingV4FlashModel
	Model45Preview = ratio_setting.KlingV45PreviewModel

	modeTextToVideo      = "text_to_video"
	modeImageToVideo     = "image_to_video"
	modeReferenceToVideo = "reference_to_video"
	modeDraftToVideo     = "draft_to_video"

	MinDurationSeconds       = 3
	MaxDurationSeconds       = 30
	MaxFlashDurationSeconds  = 20
	MaxV45DurationSeconds    = 45
	DefaultDurationSeconds   = 5
	MaxImages                = 10
	MaxV45Images             = 2
	MaxVideos                = 5
	MaxElements              = 7
	MaxVoices                = 3
	MaxTotalMedia            = 15
	MaxImageBytes            = 30_000_000
	MaxVideoBytes            = 300_000_000
	MaxRequestBodyBytes      = 64_000_000
	MaxURLChars              = 8192
	MaxPromptWeightedChars   = 11000
	MaxV45PromptWeightedChar = 22000
	MinVideoDurationSeconds  = 3.0
	MaxVideoDurationSeconds  = 30.0
	MaxFlashVideoDurationSec = 20.0
	klingVideosContextKey    = "kling_v4_videos"
)

var (
	klingAssetIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	klingRefIDRe   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

var (
	AllowedT2VRatios  = []string{"21:9", "16:9", "9:16", "1:1", "4:3", "3:4"}
	AllowedOmniRatios = []string{"21:9", "16:9", "9:16", "1:1", "4:3", "3:4", "adaptive"}

	allowedImageDataMIMEs = map[string]bool{
		"image/jpeg": true,
		"image/jpg":  true,
		"image/png":  true,
	}

	klingLoadManagedVideoMetadata = service.LoadManagedReferenceVideo
	klingLoadVideoMetadata        = service.LoadSeedanceVideoMetadata
)

type contentItem struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	URL       string `json:"url,omitempty"`
	ElementID string `json:"element_id,omitempty"`
	VoiceID   string `json:"voice_id,omitempty"`
	ID        string `json:"id,omitempty"`
}

type watermarkInfo struct {
	Enabled bool `json:"enabled"`
}

type taskOptions struct {
	WatermarkInfo *watermarkInfo `json:"watermark_info,omitempty"`
}

type t2vSettings struct {
	Resolution   string `json:"resolution,omitempty"`
	DynamicRange string `json:"dynamic_range,omitempty"`
	AspectRatio  string `json:"aspect_ratio,omitempty"`
	Duration     int    `json:"duration,omitempty"`
	PromptMode   string `json:"prompt_mode,omitempty"`
}

type t2vRequest struct {
	Prompt   string       `json:"prompt"`
	Settings t2vSettings  `json:"settings"`
	Options  *taskOptions `json:"options,omitempty"`
}

type i2vSettings struct {
	Resolution   string `json:"resolution,omitempty"`
	DynamicRange string `json:"dynamic_range,omitempty"`
	Duration     int    `json:"duration,omitempty"`
	PromptMode   string `json:"prompt_mode,omitempty"`
}

type i2vRequest struct {
	Contents []contentItem `json:"contents"`
	Settings i2vSettings   `json:"settings"`
	Options  *taskOptions  `json:"options,omitempty"`
}

type draftSettings struct {
	Resolution string `json:"resolution,omitempty"`
}

type draftToVideoRequest struct {
	DraftID  string        `json:"draft_id"`
	Settings draftSettings `json:"settings"`
	Options  *taskOptions  `json:"options,omitempty"`
}

type omniSettings struct {
	Audio        string `json:"audio,omitempty"`
	Resolution   string `json:"resolution,omitempty"`
	DynamicRange string `json:"dynamic_range,omitempty"`
	AspectRatio  string `json:"aspect_ratio,omitempty"`
	Duration     int    `json:"duration,omitempty"`
}

type omniRequest struct {
	Contents []contentItem `json:"contents"`
	Settings omniSettings  `json:"settings"`
	Options  *taskOptions  `json:"options,omitempty"`
}

type MediaInput struct {
	Kind string // "image" or "video"
	Role string // "first_frame", "middle_frame", "refer_image", "last_frame", "feature_video", "base_video"
	URL  string
	ID   string
}

type ElementInput struct {
	ElementID string
	ID        string
}

type VoiceInput struct {
	VoiceID string
	ID      string
}

// PlanOptions configures route-specific protocol boundaries shared by official
// Kling Direct (ChannelTypeKlingV4) and Tencent Cloud VOD (vod/Kling/*).
type PlanOptions struct {
	AllowEmptyPromptWithImages                 bool
	AllowSmartDuration                         bool
	DisallowSmartDuration                      bool
	MinDurationSeconds                         int
	MaxFlashDurationSeconds                    int
	AllowedResolutions                         []string
	AllowFlashLastFrame                        bool
	AllowHDR                                   bool
	DisallowOmniReferences                     bool
	DisallowWatermarkTrue                      bool
	DisallowPrecisionPromptMode                bool
	AllowAllRatios                             bool
	AllowSingleUntypedContentImageAsFirstFrame bool
	ResolveUpstream                            func(publicModel, upstreamModel string) (upstream string, isFlash bool, err error)
}

type SubmitPlan struct {
	PublicModel       string
	UpstreamModel     string
	IsFlash           bool
	IsV45Preview      bool
	Mode              string
	DraftID           string
	PromptMode        string
	Prompt            string
	Duration          int
	ReserveDuration   int
	Resolution        string
	DynamicRange      string // "sdr" or "hdr"
	Audio             string // "native" or "original"
	AspectRatio       string
	Watermark         bool
	WatermarkSet      bool
	Images            []MediaInput
	Videos            []MediaInput
	Elements          []ElementInput
	Voices            []VoiceInput
	InputVideoSeconds float64
	OutputRateCNY     float64
	VideoInputRateCNY float64
	HDRRateCNY        float64
	Cost              float64
}

func (p *SubmitPlan) isOmni() bool {
	return len(p.Images) > 0 || len(p.Videos) > 0 || len(p.Elements) > 0 || len(p.Voices) > 0
}

func (p *SubmitPlan) isPureI2V() bool {
	if len(p.Videos) > 0 || len(p.Elements) > 0 || len(p.Voices) > 0 || len(p.Images) == 0 {
		return false
	}
	if !allKeyframesOnly(p.Images) {
		return false
	}
	if p.IsV45Preview {
		return true
	}
	if p.AspectRatio != "" && p.AspectRatio != "adaptive" {
		return false
	}
	if p.Audio != "" && p.Audio != "native" {
		return false
	}
	if p.IsFlash {
		if len(p.Images) != 1 || p.Images[0].Role != "first_frame" || strings.TrimSpace(p.Images[0].ID) != "" {
			return false
		}
	}
	return true
}

func (p *SubmitPlan) requestPath() string {
	modelSlug := p.UpstreamModel
	if modelSlug == "" {
		modelSlug = Model
	}
	if p.Mode == modeDraftToVideo {
		return "/draft-to-video/" + modelSlug
	}
	if !p.isOmni() {
		return "/text-to-video/" + modelSlug
	}
	if p.isPureI2V() {
		return "/image-to-video/" + modelSlug
	}
	return "/omni-video/" + modelSlug
}

func (p *SubmitPlan) requestBody() any {
	opts := &taskOptions{WatermarkInfo: &watermarkInfo{Enabled: p.Watermark}}
	if p.Mode == modeDraftToVideo {
		return draftToVideoRequest{
			DraftID: p.DraftID,
			Settings: draftSettings{
				Resolution: p.Resolution,
			},
			Options: opts,
		}
	}
	dur := p.Duration
	if dur < 0 {
		dur = 0
	}
	if !p.isOmni() {
		ratio := p.AspectRatio
		if p.IsV45Preview {
			if ratio == "" {
				ratio = "16:9"
			}
		} else if ratio == "" || ratio == "adaptive" {
			ratio = "16:9"
		}
		settings := t2vSettings{
			Resolution:  p.Resolution,
			AspectRatio: ratio,
			Duration:    dur,
			PromptMode:  p.PromptMode,
		}
		if !p.IsFlash && !p.IsV45Preview && p.DynamicRange == "hdr" {
			settings.DynamicRange = "hdr"
		}
		return t2vRequest{
			Prompt:   p.Prompt,
			Settings: settings,
			Options:  opts,
		}
	}

	contents := make([]contentItem, 0, 1+len(p.Images)+len(p.Videos)+len(p.Elements)+len(p.Voices))
	contents = append(contents, contentItem{Type: "prompt", Text: p.Prompt})

	// Kling 4.0 strict ordering: first_frame -> middle_frame -> refer_image -> last_frame -> videos -> elements -> voices.
	appendRole := func(role, prefix string) {
		idx := 0
		for _, img := range p.Images {
			if img.Role != role {
				continue
			}
			idx++
			id := strings.TrimSpace(img.ID)
			if id == "" {
				id = fmt.Sprintf("%s_%d", prefix, idx)
			}
			contents = append(contents, contentItem{
				Type: role,
				URL:  img.URL,
				ID:   id,
			})
		}
	}
	appendRole("first_frame", "first_frame")
	appendRole("middle_frame", "middle_frame")
	appendRole("refer_image", "image")
	appendRole("last_frame", "last_frame")

	if p.isPureI2V() {
		if p.IsFlash && len(contents) == 2 && contents[1].Type == "first_frame" {
			// Official /image-to-video/kling-4.0-flash schema does not take an id field on first_frame.
			contents[1].ID = ""
		}
		settings := i2vSettings{
			Resolution: p.Resolution,
			Duration:   dur,
			PromptMode: p.PromptMode,
		}
		if !p.IsFlash && !p.IsV45Preview && p.DynamicRange == "hdr" {
			settings.DynamicRange = "hdr"
		}
		return i2vRequest{
			Contents: contents,
			Settings: settings,
			Options:  opts,
		}
	}

	for i, vid := range p.Videos {
		typ := "feature_video"
		if vid.Role == "base_video" {
			typ = "base_video"
		}
		id := strings.TrimSpace(vid.ID)
		if id == "" {
			id = fmt.Sprintf("video_%d", i+1)
		}
		contents = append(contents, contentItem{
			Type: typ,
			URL:  vid.URL,
			ID:   id,
		})
	}
	for i, elem := range p.Elements {
		id := strings.TrimSpace(elem.ID)
		if id == "" {
			id = fmt.Sprintf("element_%d", i+1)
		}
		contents = append(contents, contentItem{
			Type:      "element",
			ElementID: elem.ElementID,
			ID:        id,
		})
	}
	for i, voice := range p.Voices {
		id := strings.TrimSpace(voice.ID)
		if id == "" {
			id = fmt.Sprintf("voice_%d", i+1)
		}
		contents = append(contents, contentItem{
			Type:    "voice",
			VoiceID: voice.VoiceID,
			ID:      id,
		})
	}

	ratio := p.AspectRatio
	if ratio == "" {
		ratio = "adaptive"
	}
	settings := omniSettings{
		Audio:       p.Audio,
		Resolution:  p.Resolution,
		AspectRatio: ratio,
		Duration:    p.Duration,
	}
	if !p.IsFlash && p.DynamicRange == "hdr" {
		settings.DynamicRange = "hdr"
	}
	return omniRequest{
		Contents: contents,
		Settings: settings,
		Options:  opts,
	}
}

func resolveKlingV4UpstreamModel(publicModel, upstreamModel string) (string, bool, error) {
	candidates := []string{upstreamModel, publicModel}
	for _, raw := range candidates {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
			trimmed = trimmed[idx+1:]
		}
		lower := strings.ToLower(strings.TrimSpace(trimmed))
		switch lower {
		case Model:
			return Model, false, nil
		case FlashModel:
			return FlashModel, true, nil
		case Model45Preview:
			return Model45Preview, false, nil
		}
	}
	return "", false, fmt.Errorf("unsupported Kling 4.0 video model: %s", publicModel)
}

func publicKlingModelLabel(isV45, isFlash bool, upstreamModel string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(upstreamModel)), "vod/") {
		if isV45 {
			return "Kling 4.5 Preview"
		}
		if isFlash {
			return "Kling 4.0 Flash"
		}
		return "Kling 4.0"
	}
	return upstreamModel
}

func validatePromptLength(prompt string, allowEmpty bool, isV45 bool) error {
	if strings.TrimSpace(prompt) == "" {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("prompt is required")
	}
	var asciiCount, nonASCIICount int
	for _, r := range prompt {
		if r <= unicode.MaxASCII {
			asciiCount++
		} else {
			nonASCIICount++
		}
	}
	if isV45 {
		if float64(asciiCount)/52000.0+float64(nonASCIICount)/22000.0 > 1.0 {
			return fmt.Errorf("prompt exceeds Kling 4.5 Preview length limit (52,000 ASCII or 22,000 non-ASCII characters)")
		}
		return nil
	}
	if float64(asciiCount)/26000.0+float64(nonASCIICount)/11000.0 > 1.0 {
		return fmt.Errorf("prompt exceeds Kling 4.0 length limit (26,000 ASCII or 11,000 non-ASCII characters)")
	}
	return nil
}

func resolveVideoSpecForRequest(info *relaycommon.RelayInfo) (ratio_setting.VideoModelSpec, bool) {
	if info == nil {
		return ratio_setting.VideoModelSpec{}, false
	}
	if info.WalletMarket == "enterprise" && ratio_setting.EnterpriseCNYPricebookEnabled() {
		if spec, ok := ratio_setting.ResolveEnterpriseVideoModel(info.OriginModelName); ok {
			return spec, true
		}
	} else if info.WalletMarket == "global" {
		return ratio_setting.ResolveGlobalUSDVideoModel(info.OriginModelName)
	}
	group := info.UsingGroup
	if group == "" {
		group = info.UserGroup
	}
	if spec, ok := ratio_setting.ResolveVideoCapability(info.OriginModelName, group); ok {
		return spec, true
	}
	return ratio_setting.VideoModelSpec{}, false
}

func buildPlan(c *gin.Context, info *relaycommon.RelayInfo) (*SubmitPlan, error) {
	return BuildPlan(c, info, PlanOptions{
		MinDurationSeconds:      MinDurationSeconds,
		MaxFlashDurationSeconds: MaxFlashDurationSeconds,
		AllowHDR:                true,
	})
}

// BuildPlan parses, validates, and prices a Kling 4.0 / 4.0-flash video
// submission according to opts (official Kling Direct or Tencent Cloud VOD).
func BuildPlan(c *gin.Context, info *relaycommon.RelayInfo, opts PlanOptions) (*SubmitPlan, error) {
	if info == nil {
		return nil, fmt.Errorf("missing relay context")
	}
	var (
		upstreamModel string
		isFlash       bool
		err           error
	)
	if opts.ResolveUpstream != nil {
		upstreamModel, isFlash, err = opts.ResolveUpstream(info.OriginModelName, info.UpstreamModelName)
	} else {
		upstreamModel, isFlash, err = resolveKlingV4UpstreamModel(info.OriginModelName, info.UpstreamModelName)
	}
	if err != nil {
		return nil, err
	}
	spec, ok := resolveVideoSpecForRequest(info)
	if !ok || spec.Payload != ratio_setting.PayloadKlingV4 || spec.Seconds == nil {
		return nil, fmt.Errorf("Kling 4.0 model %s is not configured in the video pricebook", info.OriginModelName)
	}

	var raw map[string]any
	if err := common.UnmarshalBodyReusable(c, &raw); err != nil || raw == nil {
		return nil, fmt.Errorf("request body must be a JSON object")
	}
	meta, _ := raw["metadata"].(map[string]any)
	value := func(key string) any {
		if v, exists := raw[key]; exists && v != nil {
			return v
		}
		if meta != nil {
			if v, exists := meta[key]; exists && v != nil {
				return v
			}
		}
		return nil
	}

	isV45 := upstreamModel == Model45Preview || common.IsVODKling45PreviewUpstream(upstreamModel)
	displayModel := publicKlingModelLabel(isV45, isFlash, upstreamModel)
	prompt, _ := value("prompt").(string)
	operation, _ := value("operation").(string)
	operation = strings.ToLower(strings.TrimSpace(operation))
	if isV45 {
		switch operation {
		case "", modeTextToVideo, modeImageToVideo, "draft_to_final":
		default:
			return nil, fmt.Errorf("Kling 4.5 Preview only supports text_to_video, image_to_video, and draft_to_final (got %q)", operation)
		}
	} else if opts.DisallowOmniReferences {
		switch operation {
		case "", modeTextToVideo, modeImageToVideo:
		default:
			return nil, fmt.Errorf("Tencent VOD Kling 4.0 only supports text_to_video and image_to_video (got %q)", operation)
		}
	} else {
		switch operation {
		case "", modeTextToVideo, modeImageToVideo, modeReferenceToVideo, "extend", "replace_element", "style_transfer", "inpaint":
		case "draft_to_final":
			return nil, fmt.Errorf("draft_task_id is not supported")
		default:
			return nil, fmt.Errorf("unsupported Kling 4.0 operation: %s", operation)
		}
	}

	if info != nil && info.Action == constant.TaskActionRemix {
		return nil, fmt.Errorf("%s does not support remix", displayModel)
	}
	if isV45 {
		opts.AllowAllRatios = true
		opts.AllowSingleUntypedContentImageAsFirstFrame = true
		opts.AllowHDR = false
		if spec.Seconds.Auto && !opts.DisallowSmartDuration {
			opts.AllowSmartDuration = true
		}
	}

	var draftFlag bool
	if v := value("draft"); v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("draft must be a boolean")
		}
		draftFlag = b
	}
	rawDraftID, err := firstStringField(value, "draft_task_id", "draft_id", "videoDraftTaskId", "draftTaskId")
	if err != nil {
		return nil, err
	}
	resolvedDraftID := ""
	if c != nil {
		resolvedDraftID = strings.TrimSpace(c.GetString("resolved_draft_task_id"))
	}
	effectiveDraftID := resolvedDraftID
	if effectiveDraftID == "" {
		effectiveDraftID = rawDraftID
	}
	if !isV45 {
		if draftFlag {
			return nil, fmt.Errorf("draft mode is not supported for %s", displayModel)
		}
		if effectiveDraftID != "" {
			return nil, fmt.Errorf("draft_task_id is not supported")
		}
	}

	p := &SubmitPlan{
		PublicModel:   info.OriginModelName,
		UpstreamModel: upstreamModel,
		IsFlash:       isFlash,
		IsV45Preview:  isV45,
		Prompt:        strings.TrimSpace(prompt),
		DynamicRange:  "sdr",
		Audio:         "native",
	}

	// Parse media inputs from content[] or direct fields.
	if err := populateMediaInputs(raw, meta, value, operation, opts, p); err != nil {
		return nil, err
	}

	// Draft-to-video path for Kling 4.5 Preview (POST /draft-to-video/kling-4.5-preview).
	// Ownership, 480p check, 14-day expiry, and channel/key pinning are exclusively
	// enforced by ResolveOriginTask, which injects resolved_draft_task_id into Gin
	// context. Never fall back to an unverified client-supplied rawDraftID here.
	if isV45 && (operation == "draft_to_final" || rawDraftID != "" || resolvedDraftID != "") {
		if operation != "" && operation != "draft_to_final" {
			return nil, fmt.Errorf("draft_task_id cannot be combined with operation %q", operation)
		}
		if draftFlag {
			return nil, fmt.Errorf("draft cannot be combined with draft_task_id")
		}
		if resolvedDraftID == "" || !validTaskID(resolvedDraftID) {
			return nil, fmt.Errorf("draft_to_final requires a verified draft_task_id")
		}
		if len(p.Images) > 0 || len(p.Videos) > 0 || len(p.Elements) > 0 || len(p.Voices) > 0 {
			return nil, fmt.Errorf("draft_task_id does not accept media references")
		}
		// Match Seedance draft_to_final compatibility: clients (including shipped
		// BeefTV desktop builds) may forward the original display prompt on
		// draft_to_final nodes. Clear it instead of rejecting; upstream
		// POST /draft-to-video/kling-4.5-preview never receives prompt.
		p.Prompt = ""
		if firstPresent(value("duration"), value("seconds")) != nil {
			return nil, fmt.Errorf("draft_task_id does not allow overriding duration")
		}
		if value("prompt_mode") != nil {
			return nil, fmt.Errorf("draft_task_id does not accept prompt_mode")
		}
		if v := firstPresent(value("aspect_ratio"), value("ratio"), value("size")); v != nil {
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("aspect_ratio must be a string")
			}
			if trimmed := strings.ToLower(strings.TrimSpace(s)); trimmed != "" && trimmed != "adaptive" {
				return nil, fmt.Errorf("draft_task_id does not allow overriding aspect_ratio")
			}
		}
		if v := value("dynamic_range"); v != nil {
			s, ok := v.(string)
			if !ok || (strings.TrimSpace(s) != "" && !strings.EqualFold(strings.TrimSpace(s), "sdr")) {
				return nil, fmt.Errorf("Kling 4.5 Preview only supports sdr dynamic_range")
			}
		}
		if v := value("generate_audio"); v != nil {
			b, ok := v.(bool)
			if !ok || !b {
				return nil, fmt.Errorf("Kling 4.5 Preview always outputs audio; generate_audio=false is not supported")
			}
		}
		if v := value("audio"); v != nil {
			switch typed := v.(type) {
			case string:
				if trimmed := strings.ToLower(strings.TrimSpace(typed)); trimmed != "" && trimmed != "native" {
					return nil, fmt.Errorf("Kling 4.5 Preview only supports native audio")
				}
			case bool:
				if !typed {
					return nil, fmt.Errorf("Kling 4.5 Preview always outputs audio; audio=false is not supported")
				}
			default:
				return nil, fmt.Errorf("audio must be native")
			}
		}
		resolution := "1080p"
		if v := firstPresent(value("resolution"), value("vquality")); v != nil {
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("resolution must be a string")
			}
			if trimmed := strings.ToLower(strings.TrimSpace(s)); trimmed != "" {
				resolution = trimmed
			}
		}
		if resolution != "1080p" {
			return nil, fmt.Errorf("draft_task_id requires 1080p resolution")
		}
		if v := value("watermark"); v != nil {
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("watermark must be a boolean")
			}
			if b && opts.DisallowWatermarkTrue {
				return nil, fmt.Errorf("Tencent VOD %s does not support watermark=true", displayModel)
			}
			p.Watermark = b
			p.WatermarkSet = true
		}
		rate, hasRate := spec.Pricing.Rates["1080p"]
		if !hasRate || rate.Output <= 0 {
			return nil, fmt.Errorf("unpriced resolution 1080p for %s", p.PublicModel)
		}
		originSec := 0
		if c != nil {
			originSec = c.GetInt("draft_origin_duration_seconds")
		}
		if originSec >= MinDurationSeconds && originSec <= MaxV45DurationSeconds {
			p.Duration = originSec
			p.ReserveDuration = originSec
		} else {
			p.Duration = -1
			p.ReserveDuration = MaxV45DurationSeconds
		}
		p.Mode = modeDraftToVideo
		p.DraftID = resolvedDraftID
		p.Resolution = "1080p"
		p.OutputRateCNY = rate.Output
		p.Cost = float64(p.ReserveDuration) * rate.Output
		return p, nil
	}

	if err := validatePromptLength(p.Prompt, opts.AllowEmptyPromptWithImages && len(p.Images) > 0, isV45); err != nil {
		return nil, err
	}
	if err := validateMediaConstraints(c, info, spec, opts, p); err != nil {
		return nil, err
	}

	// Duration
	minSec := opts.MinDurationSeconds
	if minSec <= 0 {
		minSec = MinDurationSeconds
	}
	if !opts.AllowSmartDuration && spec.Seconds.Min > minSec {
		minSec = spec.Seconds.Min
	}
	maxFlash := opts.MaxFlashDurationSeconds
	if maxFlash <= 0 {
		maxFlash = MaxFlashDurationSeconds
	}
	maxSec := spec.Seconds.Max
	if isV45 {
		if maxSec <= 0 || maxSec > MaxV45DurationSeconds {
			maxSec = MaxV45DurationSeconds
		}
	} else if opts.AllowSmartDuration {
		maxSec = MaxDurationSeconds
		if isFlash && maxFlash < maxSec {
			maxSec = maxFlash
		}
	} else if isFlash && maxSec > maxFlash {
		maxSec = maxFlash
	} else if !isFlash && maxSec > MaxDurationSeconds {
		maxSec = MaxDurationSeconds
	}
	duration := spec.Seconds.Default
	if duration < minSec || duration > maxSec {
		duration = DefaultDurationSeconds
	}
	if v := firstPresent(value("duration"), value("seconds")); v != nil {
		parsed, err := relaycommon.ParseStrictInt(v)
		if err != nil {
			return nil, fmt.Errorf("duration must be an integer between %d and %d seconds", minSec, maxSec)
		}
		duration = parsed
	}
	if duration == -1 {
		if !opts.AllowSmartDuration {
			return nil, fmt.Errorf("duration must be between %d and %d seconds for %s", minSec, maxSec, displayModel)
		}
		p.Duration = -1
		p.ReserveDuration = maxSec
	} else {
		if duration < minSec || duration > maxSec {
			return nil, fmt.Errorf("duration must be between %d and %d seconds for %s", minSec, maxSec, displayModel)
		}
		p.Duration = duration
		p.ReserveDuration = duration
	}

	// Resolution: intersect catalog spec.Resolutions with the current route's
	// supported resolutions so VOD-first catalog entries (e.g. "2k" or Flash "1080p")
	// never break Direct callers who omit resolution or leak unsupported values in errors.
	routeResolutions := make([]string, 0, len(spec.Resolutions))
	for _, r := range spec.Resolutions {
		norm := strings.ToLower(strings.TrimSpace(r))
		if norm == "" || common.StringsContains(routeResolutions, norm) {
			continue
		}
		switch {
		case len(opts.AllowedResolutions) > 0:
			if common.StringsContains(opts.AllowedResolutions, norm) {
				routeResolutions = append(routeResolutions, norm)
			}
		case isV45:
			if norm == "480p" || norm == "1080p" {
				routeResolutions = append(routeResolutions, norm)
			}
		case isFlash:
			if norm == "720p" {
				routeResolutions = append(routeResolutions, norm)
			}
		default:
			if norm != "2k" {
				routeResolutions = append(routeResolutions, norm)
			}
		}
	}
	var explicitResolution string
	if v := firstPresent(value("resolution"), value("vquality")); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("resolution must be a string")
		}
		explicitResolution = strings.ToLower(strings.TrimSpace(s))
	}
	if isV45 && draftFlag {
		if explicitResolution == "" {
			explicitResolution = "480p"
		} else if explicitResolution != "480p" {
			return nil, fmt.Errorf("draft mode requires 480p resolution")
		}
	}
	resolution := explicitResolution
	if resolution == "" {
		if len(routeResolutions) > 0 {
			resolution = routeResolutions[0]
		} else if isFlash && len(opts.AllowedResolutions) == 0 {
			resolution = "720p"
		} else {
			resolution = strings.ToLower(strings.TrimSpace(spec.DefaultResolution()))
		}
	}
	if len(opts.AllowedResolutions) > 0 {
		if !common.StringsContains(routeResolutions, resolution) {
			return nil, fmt.Errorf("unsupported resolution %q for %s (supported: %s)", resolution, displayModel, strings.Join(routeResolutions, ", "))
		}
	} else if isFlash {
		if resolution != "" && resolution != "720p" {
			return nil, fmt.Errorf("Kling 4.0 Flash only supports 720p resolution")
		}
		resolution = "720p"
	} else {
		if !common.StringsContains(routeResolutions, resolution) {
			return nil, fmt.Errorf("unsupported resolution %q for %s (supported: %s)", resolution, displayModel, strings.Join(routeResolutions, ", "))
		}
	}
	p.Resolution = resolution

	// Prompt mode (Kling 4.5 Preview only: director | precision)
	if v := value("prompt_mode"); v != nil {
		if !isV45 {
			return nil, fmt.Errorf("prompt_mode is only supported on kling-4.5-preview")
		}
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("prompt_mode must be director or precision")
		}
		mode := strings.ToLower(strings.TrimSpace(s))
		if mode != "" && mode != "director" && mode != "precision" {
			return nil, fmt.Errorf("prompt_mode must be director or precision")
		}
		if mode == "precision" && opts.DisallowPrecisionPromptMode {
			return nil, fmt.Errorf("Tencent VOD %s does not support prompt_mode=precision", displayModel)
		}
		p.PromptMode = mode
	}

	// Dynamic range (SDR / HDR)
	if v := value("dynamic_range"); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("dynamic_range must be sdr or hdr")
		}
		dr := strings.ToLower(strings.TrimSpace(s))
		if dr != "" && dr != "sdr" && dr != "hdr" {
			return nil, fmt.Errorf("dynamic_range must be sdr or hdr")
		}
		if dr != "" {
			p.DynamicRange = dr
		}
	}
	if p.DynamicRange == "hdr" {
		if isV45 {
			return nil, fmt.Errorf("Kling 4.5 Preview only supports sdr dynamic_range")
		}
		if !opts.AllowHDR {
			return nil, fmt.Errorf("HDR output is only supported on direct Kling 4.0 channels")
		}
		if isFlash || (p.Resolution != "1080p" && p.Resolution != "4k") {
			return nil, fmt.Errorf("HDR output is only supported on kling-4.0 at 1080p or 4k")
		}
	}

	// Audio mode: both Direct and Tencent VOD Kling 4.0 always output audio
	// (no mute switch); reject generate_audio=false / audio=false / audio=off up front.
	if v := value("generate_audio"); v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("generate_audio must be a boolean")
		}
		if !b {
			return nil, fmt.Errorf("Kling 4.0 always outputs audio (native or original input video audio); generate_audio=false is not supported")
		}
	}
	if v := value("audio"); v != nil {
		switch typed := v.(type) {
		case string:
			mode := strings.ToLower(strings.TrimSpace(typed))
			if mode == "original" && (opts.DisallowOmniReferences || isV45) {
				return nil, fmt.Errorf("%s does not support audio=original", displayModel)
			}
			if mode != "" && mode != "native" && mode != "original" {
				return nil, fmt.Errorf("audio must be native or original")
			}
			if mode != "" {
				p.Audio = mode
			}
		case bool:
			if !typed {
				return nil, fmt.Errorf("Kling 4.0 always outputs audio; audio=false is not supported")
			}
		default:
			return nil, fmt.Errorf("audio must be native or original")
		}
	}
	if p.Audio == "original" && len(p.Videos) == 0 {
		return nil, fmt.Errorf("audio=original requires at least one reference or base video")
	}
	if p.Audio == "original" && len(p.Voices) > 0 {
		return nil, fmt.Errorf("audio=original cannot be combined with voice references")
	}

	// Aspect ratio
	allowedRatios := AllowedT2VRatios
	if opts.AllowAllRatios || p.isOmni() {
		allowedRatios = AllowedOmniRatios
	}
	if v := firstPresent(value("aspect_ratio"), value("ratio"), value("size")); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("aspect_ratio must be a string")
		}
		trimmed := strings.ToLower(strings.TrimSpace(s))
		if trimmed != "" {
			if !common.StringsContains(allowedRatios, trimmed) {
				return nil, fmt.Errorf("unsupported aspect_ratio %q for %s", trimmed, displayModel)
			}
			p.AspectRatio = trimmed
		}
	}

	// Finalize mode after aspect_ratio & audio so stateless BuildRequestURL matches requestPath().
	if operation == modeImageToVideo && len(p.Images) == 0 {
		return nil, fmt.Errorf("image_to_video requires at least one image input")
	}
	if opts.DisallowOmniReferences {
		if len(p.Images) == 0 {
			p.Mode = modeTextToVideo
		} else {
			p.Mode = modeImageToVideo
		}
	} else if !p.isOmni() {
		p.Mode = modeTextToVideo
	} else if p.isPureI2V() {
		p.Mode = modeImageToVideo
	} else {
		p.Mode = modeReferenceToVideo
	}

	// Watermark
	if v := value("watermark"); v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("watermark must be a boolean")
		}
		if b && opts.DisallowWatermarkTrue {
			return nil, fmt.Errorf("Tencent VOD %s does not support watermark=true", displayModel)
		}
		p.Watermark = b
		p.WatermarkSet = true
	}

	// Pricing calculation (reserves ReserveDuration seconds; smart duration -1 reserves maxSec)
	rate, hasRate := spec.Pricing.Rates[p.Resolution]
	if !hasRate {
		return nil, fmt.Errorf("unpriced resolution %s for %s", p.Resolution, p.PublicModel)
	}
	if len(p.Elements) > 0 && rate.Input <= 0 {
		return nil, fmt.Errorf("video input rate must be configured for %s when referencing elements", p.PublicModel)
	}
	cost, err := spec.Pricing.CostSecondsWithHDR(p.Resolution, float64(p.ReserveDuration), p.InputVideoSeconds, len(p.Images), p.DynamicRange == "hdr")
	if err != nil {
		return nil, err
	}
	p.OutputRateCNY = rate.Output
	p.VideoInputRateCNY = rate.Input
	if p.DynamicRange == "hdr" {
		p.HDRRateCNY = rate.HDR
	}
	p.Cost = cost
	return p, nil
}

func populateMediaInputs(raw, meta map[string]any, value func(string) any, operation string, opts PlanOptions, p *SubmitPlan) error {
	contentItems, contentPresent, contentTexts, contentElems, contentVoices, err := parseKlingVideoContent(raw, operation)
	if err != nil {
		return err
	}
	if p.Prompt == "" && len(contentTexts) > 0 {
		p.Prompt = strings.TrimSpace(strings.Join(contentTexts, "\n"))
	}
	hasDirect := hasAnyDirectMediaField(raw, meta)
	if contentPresent && hasDirect {
		return fmt.Errorf("supply video references either via content[] or direct fields, not both")
	}
	if contentPresent {
		imageItems := 0
		for _, item := range contentItems {
			if item.Kind == "image_url" {
				imageItems++
			}
		}
		for _, item := range contentItems {
			switch item.Kind {
			case "audio_url":
				return fmt.Errorf("Kling 4.0 does not accept raw reference audio URLs")
			case "image_url":
				role := normalizeImageRole(item.Role)
				if opts.AllowSingleUntypedContentImageAsFirstFrame && item.Role == "" && imageItems == 1 && operation != modeReferenceToVideo {
					role = "first_frame"
				}
				p.Images = append(p.Images, MediaInput{Kind: "image", Role: role, URL: strings.TrimSpace(item.URL), ID: item.ID})
			case "video_url":
				role := normalizeVideoRole(item.Role, operation)
				p.Videos = append(p.Videos, MediaInput{Kind: "video", Role: role, URL: strings.TrimSpace(item.URL), ID: item.ID})
			}
		}
	} else {
		if u, err := firstStringField(value, relaycommon.KlingV4FirstFrameFields...); err != nil {
			return err
		} else if u != "" {
			p.Images = append(p.Images, MediaInput{Kind: "image", Role: "first_frame", URL: u})
		}
		if u, err := firstStringField(value, relaycommon.KlingV4EndFrameFields...); err != nil {
			return err
		} else if u != "" {
			p.Images = append(p.Images, MediaInput{Kind: "image", Role: "last_frame", URL: u})
		}
		for _, key := range relaycommon.KlingV4ReferenceImageArrayFields {
			if rawVal := value(key); rawVal != nil {
				urls, err := parseStringArray(rawVal, key)
				if err != nil {
					return err
				}
				for _, u := range urls {
					p.Images = append(p.Images, MediaInput{Kind: "image", Role: "refer_image", URL: u})
				}
				break
			}
		}
		if u, err := firstStringField(value, "base_video_url", "video_url"); err != nil {
			return err
		} else if u != "" {
			role := "feature_video"
			if operation == "inpaint" || operation == "replace_element" || operation == "style_transfer" || value("base_video_url") != nil {
				role = "base_video"
			}
			p.Videos = append(p.Videos, MediaInput{Kind: "video", Role: role, URL: u})
		}
		for _, key := range relaycommon.KlingV4ReferenceVideoArrayFields {
			if rawVal := value(key); rawVal != nil {
				urls, err := parseStringArray(rawVal, key)
				if err != nil {
					return err
				}
				for _, u := range urls {
					p.Videos = append(p.Videos, MediaInput{Kind: "video", Role: "feature_video", URL: u})
				}
				break
			}
		}
		if value("audio_urls") != nil || value("reference_audio_urls") != nil || value("target_audio_url") != nil {
			return fmt.Errorf("Kling 4.0 does not accept raw reference audio URLs")
		}
	}

	if directElemsVal := value("elements"); directElemsVal != nil {
		if len(contentElems) > 0 {
			return fmt.Errorf("supply elements either via content[] or elements field, not both")
		}
		parsed, err := parseElementInputs(directElemsVal)
		if err != nil {
			return err
		}
		p.Elements = parsed
	} else if len(contentElems) > 0 {
		p.Elements = contentElems
	}

	if directVoicesVal := value("voices"); directVoicesVal != nil {
		if len(contentVoices) > 0 {
			return fmt.Errorf("supply voices either via content[] or voices field, not both")
		}
		parsed, err := parseVoiceInputs(directVoicesVal)
		if err != nil {
			return err
		}
		p.Voices = parsed
	} else if len(contentVoices) > 0 {
		p.Voices = contentVoices
	}

	if operation == modeTextToVideo && p.isOmni() {
		return fmt.Errorf("text_to_video does not accept image, video, element, or voice references")
	}
	if operation == modeImageToVideo && len(p.Images) == 0 {
		return fmt.Errorf("image_to_video requires at least one frame image")
	}
	if operation == modeReferenceToVideo && !p.isOmni() {
		return fmt.Errorf("reference_to_video requires at least one image, video, element, or voice reference")
	}

	if !p.isOmni() {
		p.Mode = modeTextToVideo
	} else if len(p.Videos) == 0 && len(p.Elements) == 0 && len(p.Voices) == 0 && allKeyframesOnly(p.Images) {
		p.Mode = modeImageToVideo
	} else {
		p.Mode = modeReferenceToVideo
	}
	return nil
}

type parsedVideoContentItem struct {
	Kind string
	Role string
	URL  string
	ID   string
}

func parseKlingVideoContent(raw map[string]any, operation string) ([]parsedVideoContentItem, bool, []string, []ElementInput, []VoiceInput, error) {
	meta, _ := raw["metadata"].(map[string]any)
	value, present := raw["content"]
	if !present && meta != nil {
		value, present = meta["content"]
	}
	if !present || value == nil {
		return nil, present, nil, nil, nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, true, nil, nil, nil, fmt.Errorf("video content must be an array")
	}
	out := make([]parsedVideoContentItem, 0, len(items))
	var texts []string
	var elems []ElementInput
	var voices []VoiceInput
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok {
			return nil, true, nil, nil, nil, fmt.Errorf("invalid video content item")
		}
		kind, _ := item["type"].(string)
		kind = strings.ToLower(strings.TrimSpace(kind))
		if kind == "text" || kind == "prompt" {
			if txt, ok := item["text"].(string); ok && strings.TrimSpace(txt) != "" {
				texts = append(texts, strings.TrimSpace(txt))
			}
			continue
		}
		var customID string
		if idVal, exists := item["id"]; exists && idVal != nil {
			s, ok := idVal.(string)
			if !ok {
				return nil, true, nil, nil, nil, fmt.Errorf("video content id must be a string")
			}
			customID = strings.TrimSpace(s)
		}
		switch kind {
		case "element":
			elemID := scalarIDFromAny(item["element_id"])
			if elemID == "" {
				return nil, true, nil, nil, nil, fmt.Errorf("element content item requires element_id")
			}
			elems = append(elems, ElementInput{ElementID: elemID, ID: customID})
			continue
		case "voice":
			voiceID := scalarIDFromAny(item["voice_id"])
			if voiceID == "" {
				return nil, true, nil, nil, nil, fmt.Errorf("voice content item requires voice_id")
			}
			voices = append(voices, VoiceInput{VoiceID: voiceID, ID: customID})
			continue
		}
		role, validRole := item["role"].(string)
		if v, exists := item["role"]; exists && v != nil && !validRole {
			return nil, true, nil, nil, nil, fmt.Errorf("video content role must be a string")
		}
		role = strings.ToLower(strings.TrimSpace(role))
		switch kind {
		case "first_frame", "middle_frame", "last_frame", "refer_image":
			role, kind = kind, "image_url"
		case "feature_video", "base_video":
			role, kind = kind, "video_url"
		case "image_url", "video_url", "audio_url":
		default:
			return nil, true, nil, nil, nil, fmt.Errorf("unsupported video content type %q", kind)
		}
		switch role {
		case "", "reference_image", "refer_image", "reference_video", "feature_video", "base_video", "source", "edit_video", "reference_audio", "first_frame", "last_frame", "middle_frame", "middle_image":
		default:
			return nil, true, nil, nil, nil, fmt.Errorf("unsupported video content role %q", role)
		}
		if (role == "reference_video" || role == "feature_video" || role == "base_video" || role == "source" || role == "edit_video") && kind != "video_url" {
			return nil, true, nil, nil, nil, fmt.Errorf("video reference kind and role disagree")
		}
		if role == "reference_audio" && kind != "audio_url" {
			return nil, true, nil, nil, nil, fmt.Errorf("video reference kind and role disagree")
		}
		if (role == "reference_image" || role == "refer_image" || role == "first_frame" || role == "last_frame" || role == "middle_frame" || role == "middle_image") && kind != "image_url" {
			return nil, true, nil, nil, nil, fmt.Errorf("video reference kind and role disagree")
		}
		if kind == "audio_url" {
			out = append(out, parsedVideoContentItem{Kind: "audio_url"})
			continue
		}
		source := item[kind]
		if source == nil {
			source = item["url"]
		}
		mediaURL := extractMediaURL(source)
		if mediaURL == "" {
			return nil, true, nil, nil, nil, fmt.Errorf("video content requires a media URL")
		}
		_ = operation
		out = append(out, parsedVideoContentItem{Kind: kind, Role: role, URL: mediaURL, ID: customID})
	}
	return out, true, texts, elems, voices, nil
}

func extractMediaURL(source any) string {
	switch typed := source.(type) {
	case string:
		return strings.TrimSpace(typed)
	case map[string]any:
		if s, ok := typed["url"].(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func scalarIDFromAny(v any) string {
	switch typed := v.(type) {
	case string:
		return strings.TrimSpace(typed)
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed || typed < 0 {
			return ""
		}
		return strconv.FormatInt(int64(typed), 10)
	case int:
		if typed < 0 {
			return ""
		}
		return strconv.Itoa(typed)
	case int64:
		if typed < 0 {
			return ""
		}
		return strconv.FormatInt(typed, 10)
	case json.Number:
		s := strings.TrimSpace(typed.String())
		if s != "" && !strings.ContainsAny(s, ".eE-") {
			return s
		}
	}
	return ""
}

func parseElementInputs(v any) ([]ElementInput, error) {
	slice, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("elements must be an array")
	}
	out := make([]ElementInput, 0, len(slice))
	for i, item := range slice {
		var elemID, refID string
		switch typed := item.(type) {
		case string:
			elemID = strings.TrimSpace(typed)
		case map[string]any:
			elemID = scalarIDFromAny(typed["element_id"])
			if rawID, exists := typed["id"]; exists && rawID != nil {
				s, ok := rawID.(string)
				if !ok {
					return nil, fmt.Errorf("elements[%d].id must be a string", i)
				}
				refID = strings.TrimSpace(s)
			}
		default:
			return nil, fmt.Errorf("elements[%d] must be an object with element_id", i)
		}
		if elemID == "" {
			return nil, fmt.Errorf("elements[%d].element_id is required", i)
		}
		out = append(out, ElementInput{ElementID: elemID, ID: refID})
	}
	return out, nil
}

func parseVoiceInputs(v any) ([]VoiceInput, error) {
	slice, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("voices must be an array")
	}
	out := make([]VoiceInput, 0, len(slice))
	for i, item := range slice {
		var voiceID, refID string
		switch typed := item.(type) {
		case string:
			voiceID = strings.TrimSpace(typed)
		case map[string]any:
			voiceID = scalarIDFromAny(typed["voice_id"])
			if rawID, exists := typed["id"]; exists && rawID != nil {
				s, ok := rawID.(string)
				if !ok {
					return nil, fmt.Errorf("voices[%d].id must be a string", i)
				}
				refID = strings.TrimSpace(s)
			}
		default:
			return nil, fmt.Errorf("voices[%d] must be an object with voice_id", i)
		}
		if voiceID == "" {
			return nil, fmt.Errorf("voices[%d].voice_id is required", i)
		}
		out = append(out, VoiceInput{VoiceID: voiceID, ID: refID})
	}
	return out, nil
}

func normalizeImageRole(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "first_frame", "firstframe", "start_frame":
		return "first_frame"
	case "middle_frame", "middleframe", "middle_image":
		return "middle_frame"
	case "last_frame", "lastframe", "end_frame":
		return "last_frame"
	default:
		return "refer_image"
	}
}

func normalizeVideoRole(raw, operation string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "base_video", "source", "edit_video":
		return "base_video"
	case "feature_video", "reference_video", "reference":
		return "feature_video"
	default:
		if operation == "inpaint" || operation == "replace_element" || operation == "style_transfer" {
			return "base_video"
		}
		return "feature_video"
	}
}

func allKeyframesOnly(images []MediaInput) bool {
	if len(images) == 0 {
		return false
	}
	for _, img := range images {
		if img.Role != "first_frame" && img.Role != "middle_frame" && img.Role != "last_frame" {
			return false
		}
	}
	return true
}

func validateMediaConstraints(c *gin.Context, info *relaycommon.RelayInfo, spec ratio_setting.VideoModelSpec, opts PlanOptions, p *SubmitPlan) error {
	if p.IsV45Preview {
		if len(p.Videos) > 0 {
			return fmt.Errorf("Kling 4.5 Preview does not support video references or video editing")
		}
		if len(p.Elements) > 0 {
			return fmt.Errorf("Kling 4.5 Preview does not support element references")
		}
		if len(p.Voices) > 0 {
			return fmt.Errorf("Kling 4.5 Preview does not support voice references")
		}
		if len(p.Images) > MaxV45Images {
			return fmt.Errorf("Kling 4.5 Preview supports at most %d keyframe images (first_frame and optional last_frame)", MaxV45Images)
		}
	}
	if opts.DisallowOmniReferences {
		if len(p.Videos) > 0 {
			return fmt.Errorf("Tencent VOD Kling 4.0 does not support video references or video editing")
		}
		if len(p.Elements) > 0 {
			return fmt.Errorf("Tencent VOD Kling 4.0 does not support element references")
		}
		if len(p.Voices) > 0 {
			return fmt.Errorf("Tencent VOD Kling 4.0 does not support voice references")
		}
	}
	maxImg := min(spec.Images.Max, MaxImages)
	if len(p.Images) > maxImg {
		return fmt.Errorf("at most %d images are supported", maxImg)
	}
	maxVid := min(spec.Videos.Max, MaxVideos)
	if len(p.Videos) > maxVid {
		return fmt.Errorf("at most %d reference videos are supported", maxVid)
	}
	if len(p.Elements) > MaxElements {
		return fmt.Errorf("at most %d elements are supported", MaxElements)
	}
	if len(p.Voices) > MaxVoices {
		return fmt.Errorf("at most %d voices are supported", MaxVoices)
	}
	if p.IsFlash && len(p.Voices) > 0 {
		return fmt.Errorf("Kling 4.0 Flash does not support voice references; use kling-4.0 instead")
	}
	if len(p.Images)+len(p.Videos)+len(p.Elements)+len(p.Voices) > MaxTotalMedia {
		return fmt.Errorf("combined image, video, element, and voice reference count must not exceed %d", MaxTotalMedia)
	}

	usedIDs := make(map[string]bool, len(p.Images)+len(p.Videos)+len(p.Elements)+len(p.Voices))
	registerID := func(id, field string) error {
		if !klingRefIDRe.MatchString(id) {
			return fmt.Errorf("%s reference id %q is invalid", field, id)
		}
		if usedIDs[id] {
			return fmt.Errorf("duplicate reference id %q", id)
		}
		usedIDs[id] = true
		return nil
	}

	var firstCount, middleCount, referCount, lastCount int
	for i, img := range p.Images {
		if p.IsV45Preview && img.Role != "first_frame" && img.Role != "last_frame" {
			return fmt.Errorf("Kling 4.5 Preview image-to-video only supports first_frame and optional last_frame")
		}
		if opts.DisallowOmniReferences && img.Role == "refer_image" {
			return fmt.Errorf("Tencent VOD Kling 4.0 only supports keyframe images (first_frame, middle_frame, last_frame)")
		}
		if p.IsFlash && img.Role == "middle_frame" {
			return fmt.Errorf("Kling 4.0 Flash does not support middle_frame; use kling-4.0 instead")
		}
		if p.IsFlash && img.Role == "last_frame" && !opts.AllowFlashLastFrame {
			return fmt.Errorf("Kling 4.0 Flash does not support last_frame; use kling-4.0 instead")
		}
		var defaultID string
		switch img.Role {
		case "first_frame":
			firstCount++
			defaultID = fmt.Sprintf("first_frame_%d", firstCount)
		case "middle_frame":
			middleCount++
			defaultID = fmt.Sprintf("middle_frame_%d", middleCount)
		case "last_frame":
			lastCount++
			defaultID = fmt.Sprintf("last_frame_%d", lastCount)
		default:
			referCount++
			defaultID = fmt.Sprintf("image_%d", referCount)
		}
		id := strings.TrimSpace(img.ID)
		if id == "" {
			id = defaultID
		}
		if err := registerID(id, fmt.Sprintf("image[%d]", i)); err != nil {
			return err
		}
		if err := validateImageInput(img.URL, i); err != nil {
			return err
		}
	}
	if firstCount > 1 {
		return fmt.Errorf("at most one first_frame image is allowed")
	}
	if lastCount > 1 {
		return fmt.Errorf("at most one last_frame image is allowed")
	}
	if (p.IsFlash || p.IsV45Preview) && lastCount > 0 && firstCount == 0 {
		return fmt.Errorf("%s requires first_frame when last_frame is provided", publicKlingModelLabel(p.IsV45Preview, p.IsFlash, p.UpstreamModel))
	}

	for i, elem := range p.Elements {
		if !klingAssetIDRe.MatchString(elem.ElementID) {
			return fmt.Errorf("elements[%d].element_id is invalid", i)
		}
		id := strings.TrimSpace(elem.ID)
		if id == "" {
			id = fmt.Sprintf("element_%d", i+1)
		}
		if err := registerID(id, fmt.Sprintf("elements[%d]", i)); err != nil {
			return err
		}
	}
	for i, voice := range p.Voices {
		if !klingAssetIDRe.MatchString(voice.VoiceID) {
			return fmt.Errorf("voices[%d].voice_id is invalid", i)
		}
		id := strings.TrimSpace(voice.ID)
		if id == "" {
			id = fmt.Sprintf("voice_%d", i+1)
		}
		if err := registerID(id, fmt.Sprintf("voices[%d]", i)); err != nil {
			return err
		}
	}

	if len(p.Videos) == 0 {
		return nil
	}

	for i, vid := range p.Videos {
		id := strings.TrimSpace(vid.ID)
		if id == "" {
			id = fmt.Sprintf("video_%d", i+1)
		}
		if err := registerID(id, fmt.Sprintf("video[%d]", i)); err != nil {
			return err
		}
	}

	var baseCount int
	maxSingleVid := MaxVideoDurationSeconds
	maxTotalVid := MaxVideoDurationSeconds
	if p.IsFlash {
		maxSingleVid = MaxFlashVideoDurationSec
		maxTotalVid = MaxFlashVideoDurationSec
	}
	if spec.Videos.MaxTotalSeconds > 0 && spec.Videos.MaxTotalSeconds < maxTotalVid {
		maxTotalVid = spec.Videos.MaxTotalSeconds
	}
	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}

	var totalSec float64
	videoURLs := make([]string, 0, len(p.Videos))
	for i, vid := range p.Videos {
		if vid.Role == "base_video" {
			baseCount++
		}
		if err := validateHTTPSURL(vid.URL, fmt.Sprintf("video[%d]", i)); err != nil {
			return err
		}
		meta, err := probeReferenceVideo(c, reqCtx, vid.URL)
		if err != nil {
			return &relaycommon.ReferenceAssetPrepError{
				Kind:    "video",
				Ordinal: i + 1,
				Role:    vid.Role,
				Err:     err,
			}
		}
		if meta.SizeBytes > int64(MaxVideoBytes) {
			return &relaycommon.ReferenceAssetPrepError{
				Kind:    "video",
				Ordinal: i + 1,
				Role:    vid.Role,
				Err:     fmt.Errorf("reference video exceeds %d MB size limit", MaxVideoBytes/(1024*1024)),
			}
		}
		dur := meta.DurationSeconds
		if dur < MinVideoDurationSeconds || dur > maxSingleVid {
			return &relaycommon.ReferenceAssetPrepError{
				Kind:    "video",
				Ordinal: i + 1,
				Role:    vid.Role,
				Err:     fmt.Errorf("duration %.2fs must be between %.0fs and %.0fs", dur, MinVideoDurationSeconds, maxSingleVid),
			}
		}
		totalSec += dur
		videoURLs = append(videoURLs, vid.URL)
	}
	if baseCount > 1 {
		return fmt.Errorf("at most one base_video is allowed")
	}
	if totalSec > maxTotalVid+0.05 {
		return fmt.Errorf("total reference video duration %.2fs exceeds %.0fs limit", totalSec, maxTotalVid)
	}
	p.InputVideoSeconds = math.Ceil(totalSec)
	if c != nil {
		c.Set(klingVideosContextKey, videoURLs)
	}
	return nil
}

func probeReferenceVideo(c *gin.Context, ctx context.Context, rawURL string) (service.ReferenceVideoMetadata, error) {
	if c != nil && c.GetString(service.MediaTaskTypeContextKey) == "video" {
		return klingLoadManagedVideoMetadata(ctx, rawURL)
	}
	return klingLoadVideoMetadata(ctx, rawURL)
}

func validateImageInput(raw string, idx int) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("image[%d] url is required", idx)
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		if !strings.HasPrefix(trimmed, "data:") {
			return fmt.Errorf("image[%d] data URL must use lowercase data:image/<type>;base64,... format", idx)
		}
		semi := strings.Index(trimmed, ";base64,")
		if semi < 5 {
			return fmt.Errorf("image[%d] data URL must be base64-encoded jpg/png", idx)
		}
		mime := strings.TrimSpace(trimmed[5:semi])
		if mime != strings.ToLower(mime) {
			return fmt.Errorf("image[%d] data URL must use lowercase data:image/<type>;base64,... format", idx)
		}
		if !allowedImageDataMIMEs[mime] {
			return fmt.Errorf("image[%d] format %q is unsupported by Kling 4.0 (use jpg or png)", idx, mime)
		}
		b64 := trimmed[semi+len(";base64,"):]
		decodedLen := base64.StdEncoding.DecodedLen(len(b64))
		if decodedLen <= 0 || decodedLen > MaxImageBytes {
			return fmt.Errorf("image[%d] exceeds Kling 4.0 30MB limit", idx)
		}
		return nil
	}
	return validateHTTPSURL(trimmed, fmt.Sprintf("image[%d]", idx))
}

func validateHTTPSURL(raw, label string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > MaxURLChars {
		return fmt.Errorf("%s URL is empty or too long", label)
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return fmt.Errorf("%s must be a valid HTTPS URL", label)
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || strings.TrimSpace(u.Host) == "" || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("%s must be a valid HTTPS URL", label)
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" || host == "localhost" || host == "localhost.localdomain" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("%s must be a public HTTPS URL", label)
	}
	ipHost, _, _ := strings.Cut(host, "%")
	if ip := common.ParseIP(ipHost); ip != nil {
		if !(&common.SSRFProtection{}).IsIPAccessAllowed(ip) {
			return fmt.Errorf("%s must be a public HTTPS URL", label)
		}
		if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return fmt.Errorf("%s must be a public HTTPS URL", label)
		}
	}
	return nil
}

func hasAnyDirectMediaField(raw, meta map[string]any) bool {
	allKeys := make([]string, 0, len(relaycommon.KlingV4FirstFrameFields)+len(relaycommon.KlingV4EndFrameFields)+len(relaycommon.KlingV4ReferenceImageArrayFields)+len(relaycommon.KlingV4ReferenceVideoArrayFields)+5)
	allKeys = append(allKeys, relaycommon.KlingV4FirstFrameFields...)
	allKeys = append(allKeys, relaycommon.KlingV4EndFrameFields...)
	allKeys = append(allKeys, relaycommon.KlingV4ReferenceImageArrayFields...)
	allKeys = append(allKeys, relaycommon.KlingV4ReferenceVideoArrayFields...)
	allKeys = append(allKeys, "video_url", "base_video_url", "audio_urls", "reference_audio_urls", "target_audio_url")
	for _, m := range []map[string]any{raw, meta} {
		for _, k := range allKeys {
			if v, ok := m[k]; ok && v != nil {
				return true
			}
		}
	}
	return false
}

func firstPresent(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

func firstStringField(value func(string) any, keys ...string) (string, error) {
	for _, key := range keys {
		v := value(key)
		if v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("%s must be a string", key)
		}
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return trimmed, nil
		}
	}
	return "", nil
}

func parseStringArray(v any, field string) ([]string, error) {
	slice, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array of strings", field)
	}
	out := make([]string, 0, len(slice))
	for _, item := range slice {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%s must contain only strings", field)
		}
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out, nil
}
