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
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	Model      = ratio_setting.KlingV4Model
	FlashModel = ratio_setting.KlingV4FlashModel

	modeTextToVideo      = "text_to_video"
	modeImageToVideo     = "image_to_video"
	modeReferenceToVideo = "reference_to_video"

	MinDurationSeconds       = 3
	MaxDurationSeconds       = 30
	MaxFlashDurationSeconds  = 20
	DefaultDurationSeconds   = 5
	MaxImages                = 10
	MaxVideos                = 5
	MaxElements              = 7
	MaxVoices                = 3
	MaxTotalMedia            = 15
	MaxImageBytes            = 30_000_000
	MaxVideoBytes            = 300_000_000
	MaxRequestBodyBytes      = 64_000_000
	MaxURLChars              = 8192
	MaxPromptWeightedChars   = 11000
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

	firstFrameFields = []string{
		"image", "image_url", "input_image", "input_reference",
		"first_frame", "first_frame_url", "first_frame_image", "firstFrameUrl",
	}
	endFrameFields = []string{
		"end_image_url", "last_frame", "last_frame_url", "last_frame_image", "lastFrameUrl", "image_tail",
	}
	referenceImageArrayFields = []string{"image_urls", "reference_image_urls", "reference_images", "images"}
	referenceVideoArrayFields = []string{"video_urls", "reference_video_urls", "reference_videos"}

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
}

type i2vRequest struct {
	Contents []contentItem `json:"contents"`
	Settings i2vSettings   `json:"settings"`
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

type mediaInput struct {
	Kind string // "image" or "video"
	Role string // "first_frame", "middle_frame", "refer_image", "last_frame", "feature_video", "base_video"
	URL  string
	ID   string
}

type elementInput struct {
	ElementID string
	ID        string
}

type voiceInput struct {
	VoiceID string
	ID      string
}

type submitPlan struct {
	PublicModel       string
	UpstreamModel     string
	IsFlash           bool
	Mode              string
	Prompt            string
	Duration          int
	Resolution        string
	DynamicRange      string // "sdr" or "hdr"
	Audio             string // "native" or "original"
	AspectRatio       string
	Watermark         bool
	Images            []mediaInput
	Videos            []mediaInput
	Elements          []elementInput
	Voices            []voiceInput
	InputVideoSeconds float64
	OutputRateCNY     float64
	VideoInputRateCNY float64
	HDRRateCNY        float64
	Cost              float64
}

func (p *submitPlan) isOmni() bool {
	return len(p.Images) > 0 || len(p.Videos) > 0 || len(p.Elements) > 0 || len(p.Voices) > 0
}

func (p *submitPlan) isPureI2V() bool {
	if len(p.Videos) > 0 || len(p.Elements) > 0 || len(p.Voices) > 0 || len(p.Images) == 0 {
		return false
	}
	if !allKeyframesOnly(p.Images) {
		return false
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

func (p *submitPlan) requestPath() string {
	modelSlug := p.UpstreamModel
	if modelSlug == "" {
		modelSlug = Model
	}
	if !p.isOmni() {
		return "/text-to-video/" + modelSlug
	}
	if p.isPureI2V() {
		return "/image-to-video/" + modelSlug
	}
	return "/omni-video/" + modelSlug
}

func (p *submitPlan) requestBody() any {
	opts := &taskOptions{WatermarkInfo: &watermarkInfo{Enabled: p.Watermark}}
	if !p.isOmni() {
		ratio := p.AspectRatio
		if ratio == "" || ratio == "adaptive" {
			ratio = "16:9"
		}
		settings := t2vSettings{
			Resolution:  p.Resolution,
			AspectRatio: ratio,
			Duration:    p.Duration,
		}
		if !p.IsFlash && p.DynamicRange == "hdr" {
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
			Duration:   p.Duration,
		}
		if !p.IsFlash && p.DynamicRange == "hdr" {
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
		}
	}
	return "", false, fmt.Errorf("unsupported Kling 4.0 video model: %s", publicModel)
}

func validatePromptLength(prompt string) error {
	if strings.TrimSpace(prompt) == "" {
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

func buildPlan(c *gin.Context, info *relaycommon.RelayInfo) (*submitPlan, error) {
	if info == nil {
		return nil, fmt.Errorf("missing relay context")
	}
	upstreamModel, isFlash, err := resolveKlingV4UpstreamModel(info.OriginModelName, info.UpstreamModelName)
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

	prompt, _ := value("prompt").(string)
	operation, _ := value("operation").(string)
	operation = strings.ToLower(strings.TrimSpace(operation))
	switch operation {
	case "", modeTextToVideo, modeImageToVideo, modeReferenceToVideo, "extend", "replace_element", "style_transfer", "inpaint":
	default:
		return nil, fmt.Errorf("unsupported Kling 4.0 operation: %s", operation)
	}

	p := &submitPlan{
		PublicModel:   info.OriginModelName,
		UpstreamModel: upstreamModel,
		IsFlash:       isFlash,
		Prompt:        strings.TrimSpace(prompt),
		DynamicRange:  "sdr",
		Audio:         "native",
	}

	// Parse media inputs from content[] or direct fields.
	if err := populateMediaInputs(raw, meta, value, operation, p); err != nil {
		return nil, err
	}
	if err := validatePromptLength(p.Prompt); err != nil {
		return nil, err
	}
	if err := validateMediaConstraints(c, info, spec, p); err != nil {
		return nil, err
	}

	// Duration
	minSec := max(spec.Seconds.Min, MinDurationSeconds)
	maxSec := spec.Seconds.Max
	if isFlash && maxSec > MaxFlashDurationSeconds {
		maxSec = MaxFlashDurationSeconds
	} else if !isFlash && maxSec > MaxDurationSeconds {
		maxSec = MaxDurationSeconds
	}
	duration := spec.Seconds.Default
	if duration < minSec || duration > maxSec {
		duration = DefaultDurationSeconds
	}
	if v := firstPresent(value("duration"), value("seconds")); v != nil {
		parsed, err := parseStrictInt(v)
		if err != nil {
			return nil, fmt.Errorf("duration must be an integer between %d and %d seconds", minSec, maxSec)
		}
		duration = parsed
	}
	if duration < minSec || duration > maxSec {
		return nil, fmt.Errorf("duration must be between %d and %d seconds for %s", minSec, maxSec, upstreamModel)
	}
	p.Duration = duration

	// Resolution
	resolution := strings.ToLower(strings.TrimSpace(spec.DefaultResolution()))
	if v := firstPresent(value("resolution"), value("vquality")); v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("resolution must be a string")
		}
		if trimmed := strings.ToLower(strings.TrimSpace(s)); trimmed != "" {
			resolution = trimmed
		}
	}
	if isFlash {
		if resolution != "" && resolution != "720p" {
			return nil, fmt.Errorf("Kling 4.0 Flash only supports 720p resolution")
		}
		resolution = "720p"
	} else {
		if !common.StringsContains(spec.Resolutions, resolution) {
			return nil, fmt.Errorf("unsupported resolution %q for %s (supported: %s)", resolution, upstreamModel, strings.Join(spec.Resolutions, ", "))
		}
	}
	p.Resolution = resolution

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
		if isFlash || (p.Resolution != "1080p" && p.Resolution != "4k") {
			return nil, fmt.Errorf("HDR output is only supported on kling-4.0 at 1080p or 4k")
		}
	}

	// Audio mode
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
	if p.isOmni() {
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
				return nil, fmt.Errorf("unsupported aspect_ratio %q for %s", trimmed, upstreamModel)
			}
			p.AspectRatio = trimmed
		}
	}

	// Finalize mode after aspect_ratio & audio so stateless BuildRequestURL matches requestPath().
	if !p.isOmni() {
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
		p.Watermark = b
	}

	// Pricing calculation
	rate, hasRate := spec.Pricing.Rates[p.Resolution]
	if !hasRate {
		return nil, fmt.Errorf("unpriced resolution %s for %s", p.Resolution, p.PublicModel)
	}
	if len(p.Elements) > 0 && rate.Input <= 0 {
		return nil, fmt.Errorf("video input rate must be configured for %s when referencing elements", p.PublicModel)
	}
	cost, err := spec.Pricing.CostSecondsWithHDR(p.Resolution, float64(p.Duration), p.InputVideoSeconds, len(p.Images), p.DynamicRange == "hdr")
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

func populateMediaInputs(raw, meta map[string]any, value func(string) any, operation string, p *submitPlan) error {
	contentItems, contentPresent, contentElems, contentVoices, err := parseKlingVideoContent(raw, operation)
	if err != nil {
		return err
	}
	hasDirect := hasAnyDirectMediaField(raw, meta)
	if contentPresent && hasDirect {
		return fmt.Errorf("supply video references either via content[] or direct fields, not both")
	}
	if contentPresent {
		for _, item := range contentItems {
			switch item.Kind {
			case "audio_url":
				return fmt.Errorf("Kling 4.0 does not accept raw reference audio URLs")
			case "image_url":
				role := normalizeImageRole(item.Role)
				p.Images = append(p.Images, mediaInput{Kind: "image", Role: role, URL: strings.TrimSpace(item.URL), ID: item.ID})
			case "video_url":
				role := normalizeVideoRole(item.Role, operation)
				p.Videos = append(p.Videos, mediaInput{Kind: "video", Role: role, URL: strings.TrimSpace(item.URL), ID: item.ID})
			}
		}
	} else {
		if u, err := firstStringField(value, firstFrameFields...); err != nil {
			return err
		} else if u != "" {
			p.Images = append(p.Images, mediaInput{Kind: "image", Role: "first_frame", URL: u})
		}
		if u, err := firstStringField(value, endFrameFields...); err != nil {
			return err
		} else if u != "" {
			p.Images = append(p.Images, mediaInput{Kind: "image", Role: "last_frame", URL: u})
		}
		for _, key := range referenceImageArrayFields {
			if rawVal := value(key); rawVal != nil {
				urls, err := parseStringArray(rawVal, key)
				if err != nil {
					return err
				}
				for _, u := range urls {
					p.Images = append(p.Images, mediaInput{Kind: "image", Role: "refer_image", URL: u})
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
			p.Videos = append(p.Videos, mediaInput{Kind: "video", Role: role, URL: u})
		}
		for _, key := range referenceVideoArrayFields {
			if rawVal := value(key); rawVal != nil {
				urls, err := parseStringArray(rawVal, key)
				if err != nil {
					return err
				}
				for _, u := range urls {
					p.Videos = append(p.Videos, mediaInput{Kind: "video", Role: "feature_video", URL: u})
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

func parseKlingVideoContent(raw map[string]any, operation string) ([]parsedVideoContentItem, bool, []elementInput, []voiceInput, error) {
	meta, _ := raw["metadata"].(map[string]any)
	value, present := raw["content"]
	if !present && meta != nil {
		value, present = meta["content"]
	}
	if !present || value == nil {
		return nil, present, nil, nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, true, nil, nil, fmt.Errorf("video content must be an array")
	}
	out := make([]parsedVideoContentItem, 0, len(items))
	var elems []elementInput
	var voices []voiceInput
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok {
			return nil, true, nil, nil, fmt.Errorf("invalid video content item")
		}
		kind, _ := item["type"].(string)
		kind = strings.ToLower(strings.TrimSpace(kind))
		if kind == "text" || kind == "prompt" {
			continue
		}
		var customID string
		if idVal, exists := item["id"]; exists && idVal != nil {
			s, ok := idVal.(string)
			if !ok {
				return nil, true, nil, nil, fmt.Errorf("video content id must be a string")
			}
			customID = strings.TrimSpace(s)
		}
		switch kind {
		case "element":
			elemID := scalarIDFromAny(item["element_id"])
			if elemID == "" {
				return nil, true, nil, nil, fmt.Errorf("element content item requires element_id")
			}
			elems = append(elems, elementInput{ElementID: elemID, ID: customID})
			continue
		case "voice":
			voiceID := scalarIDFromAny(item["voice_id"])
			if voiceID == "" {
				return nil, true, nil, nil, fmt.Errorf("voice content item requires voice_id")
			}
			voices = append(voices, voiceInput{VoiceID: voiceID, ID: customID})
			continue
		}
		role, validRole := item["role"].(string)
		if v, exists := item["role"]; exists && v != nil && !validRole {
			return nil, true, nil, nil, fmt.Errorf("video content role must be a string")
		}
		role = strings.ToLower(strings.TrimSpace(role))
		switch kind {
		case "first_frame", "middle_frame", "last_frame", "refer_image":
			role, kind = kind, "image_url"
		case "feature_video", "base_video":
			role, kind = kind, "video_url"
		case "image_url", "video_url", "audio_url":
		default:
			return nil, true, nil, nil, fmt.Errorf("unsupported video content type %q", kind)
		}
		switch role {
		case "", "reference_image", "refer_image", "reference_video", "feature_video", "base_video", "source", "edit_video", "reference_audio", "first_frame", "last_frame", "middle_frame":
		default:
			return nil, true, nil, nil, fmt.Errorf("unsupported video content role %q", role)
		}
		if (role == "reference_video" || role == "feature_video" || role == "base_video" || role == "source" || role == "edit_video") && kind != "video_url" {
			return nil, true, nil, nil, fmt.Errorf("video reference kind and role disagree")
		}
		if role == "reference_audio" && kind != "audio_url" {
			return nil, true, nil, nil, fmt.Errorf("video reference kind and role disagree")
		}
		if (role == "reference_image" || role == "refer_image" || role == "first_frame" || role == "last_frame" || role == "middle_frame") && kind != "image_url" {
			return nil, true, nil, nil, fmt.Errorf("video reference kind and role disagree")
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
			return nil, true, nil, nil, fmt.Errorf("video content requires a media URL")
		}
		_ = operation
		out = append(out, parsedVideoContentItem{Kind: kind, Role: role, URL: mediaURL, ID: customID})
	}
	return out, true, elems, voices, nil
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

func parseElementInputs(v any) ([]elementInput, error) {
	slice, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("elements must be an array")
	}
	out := make([]elementInput, 0, len(slice))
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
		out = append(out, elementInput{ElementID: elemID, ID: refID})
	}
	return out, nil
}

func parseVoiceInputs(v any) ([]voiceInput, error) {
	slice, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("voices must be an array")
	}
	out := make([]voiceInput, 0, len(slice))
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
		out = append(out, voiceInput{VoiceID: voiceID, ID: refID})
	}
	return out, nil
}

func normalizeImageRole(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "first_frame", "firstframe", "start_frame":
		return "first_frame"
	case "middle_frame", "middleframe":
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

func allKeyframesOnly(images []mediaInput) bool {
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

func validateMediaConstraints(c *gin.Context, info *relaycommon.RelayInfo, spec ratio_setting.VideoModelSpec, p *submitPlan) error {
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
		if p.IsFlash && (img.Role == "middle_frame" || img.Role == "last_frame") {
			return fmt.Errorf("Kling 4.0 Flash does not support %s; use kling-4.0 instead", img.Role)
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
		semi := strings.Index(trimmed, ";base64,")
		if semi < 5 {
			return fmt.Errorf("image[%d] data URL must be base64-encoded jpg/png", idx)
		}
		mime := strings.ToLower(strings.TrimSpace(trimmed[5:semi]))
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
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || strings.TrimSpace(u.Host) == "" {
		return fmt.Errorf("%s must be a valid HTTPS URL", label)
	}
	return nil
}

func hasAnyDirectMediaField(raw, meta map[string]any) bool {
	allKeys := make([]string, 0, len(firstFrameFields)+len(endFrameFields)+len(referenceImageArrayFields)+len(referenceVideoArrayFields)+4)
	allKeys = append(allKeys, firstFrameFields...)
	allKeys = append(allKeys, endFrameFields...)
	allKeys = append(allKeys, referenceImageArrayFields...)
	allKeys = append(allKeys, referenceVideoArrayFields...)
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

func parseStrictInt(v any) (int, error) {
	switch typed := v.(type) {
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed {
			return 0, fmt.Errorf("not an integer")
		}
		return int(typed), nil
	case int:
		return typed, nil
	case int64:
		return int(typed), nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, err
		}
		return n, nil
	default:
		return 0, fmt.Errorf("not an integer")
	}
}
