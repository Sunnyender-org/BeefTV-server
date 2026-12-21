package ratio_setting

import (
	"crypto/sha256"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

const VideoCatalogOptionKey = "VideoModelCatalog"

// PayloadTokenHubKling is the Tencent Cloud TokenHub Kling video protocol. It is
// served by channel type 23 with a single-token TokenHub key, so its capability
// and channel gates are deliberately separate from the TC3 chat path.
const PayloadTokenHubKling = "tokenhub-kling"

const PayloadFalH3 = "fal-h3"
const FalH3Model = "minimax-h3-max-turbo"
const FalH3MaxModel = "minimax-h3-max"
const FalH3BaseModel = "minimax-h3"
const FalH3BeefTVModel = "minimax-h3-beeftv"

const PayloadHiggsfieldMagi2 = "higgsfield-magi2"
const PayloadSandAIMagi2 = "sandai-magi2"
const HiggsfieldMagi2Model = "magi-2"
const SandAIMagi2Model = HiggsfieldMagi2Model

const PayloadKlingV4 = "kling-v4"
const KlingV4Model = constant.KlingV4VideoModel
const KlingV4FlashModel = constant.KlingV4FlashVideoModel
const KlingV45PreviewModel = constant.KlingV45PreviewVideoModel

const PayloadVODPixVerse = "vod-pixverse"
const PixVerseV7Model = constant.PixVerseV7VideoModel

const PayloadVODVegaLite = "vod-vega-lite"
const WandVegaVideo15LiteModel = constant.WandVegaVideo15LiteModel

func IsKlingV4Payload(payload string) bool {
	return payload == PayloadKlingV4
}

func IsKlingV4FlashModel(id string) bool {
	return constant.IsKlingV4FlashModel(id)
}

func IsKlingV45PreviewModel(id string) bool {
	return constant.IsKlingV45PreviewModel(id)
}

func IsVODPixVersePayload(payload string) bool {
	return payload == PayloadVODPixVerse
}

func IsPixVerseV7Model(id string) bool {
	return constant.IsPixVerseV7Model(id)
}

func IsVODVegaLitePayload(payload string) bool {
	return payload == PayloadVODVegaLite
}

func IsWandVegaVideo15LiteModel(id string) bool {
	return constant.IsWandVegaVideo15LiteModel(id)
}

func IsMagi2Payload(payload string) bool {
	return payload == PayloadHiggsfieldMagi2 || payload == PayloadSandAIMagi2
}

// IsFalH3BaseModel reports whether id follows the base MiniMax H3 FAL contract
// (integer 5–15s output seconds, full omni-reference without fal invoice
// settlement, and /minimax/h3/* queue endpoints).
func IsFalH3BaseModel(id string) bool {
	return id == FalH3BaseModel || id == FalH3BeefTVModel
}

// VideoScenePreset describes one server-declared scene enhancement preset for
// a video model. Clients render controls directly from this declaration instead
// of hardcoding model-specific options.
type VideoScenePreset struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	ShortLabel  string `json:"shortLabel,omitempty"`
	Description string `json:"description,omitempty"`
}

// FalH3BeefTVScenePresets returns the curated scene presets supported by
// self-hosted MiniMax H3 BeefTV. "none" (original style) is the implicit default.
func FalH3BeefTVScenePresets() []VideoScenePreset {
	return []VideoScenePreset{
		{ID: "auto", Label: "智能匹配", ShortLabel: "智能增强", Description: "根据提示词自动匹配合适场景"},
		{ID: "combat", Label: "徒手搏击", Description: "拳脚格斗与近身对抗"},
		{ID: "weapon", Label: "兵器武侠", Description: "刀剑兵刃与武侠打斗"},
		{ID: "gunfu", Label: "现代枪战", Description: "枪械射击与战术动作"},
		{ID: "realism", Label: "写实文戏", Description: "真人表情与自然质感"},
		{ID: "camera", Label: "电影运镜", Description: "推拉摇移与大幅调度"},
		{ID: "anime2d", Label: "2D 动漫", Description: "手绘赛璐璐动漫风格"},
	}
}

// NormalizeVideoScenePreset normalizes a caller-provided scene_preset value.
// Empty string and "none" represent the implicit default and normalize to "".
func NormalizeVideoScenePreset(raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" || norm == "none" {
		return ""
	}
	return norm
}

// IsFalH3BeefTVScenePreset reports whether id is a non-default scene_preset
// accepted by self-hosted MiniMax H3 BeefTV.
func IsFalH3BeefTVScenePreset(id string) bool {
	for _, preset := range FalH3BeefTVScenePresets() {
		if preset.ID == id {
			return true
		}
	}
	return false
}

// FalH3AllowedResolutions returns the protocol-supported output resolution tiers
// for a fal-h3 family model.
func FalH3AllowedResolutions(id string) []string {
	switch id {
	case FalH3BaseModel:
		return []string{"480p", "768p", "2k", "4k"}
	case FalH3BeefTVModel:
		return []string{"480p", "768p", "1080p"}
	default:
		return []string{"480p", "768p", "1080p"}
	}
}

// TokenHubKlingSourceGroup is the domestic group the Kling template seeds; an
// operator may still move the model to another CNY pricebook group.
const TokenHubKlingSourceGroup = "企业"

type VideoReferenceLimits struct {
	Max             int     `json:"max"`
	Min             int     `json:"min"`
	MaxBytes        int     `json:"maxBytes"`
	MaxTotalSeconds float64 `json:"maxTotalSeconds,omitempty"`
	MinWidth        int     `json:"minWidth,omitempty"`
	MaxWidth        int     `json:"maxWidth,omitempty"`
	MinHeight       int     `json:"minHeight,omitempty"`
	MaxHeight       int     `json:"maxHeight,omitempty"`
	MinAspect       float64 `json:"minAspect,omitempty"`
	MaxAspect       float64 `json:"maxAspect,omitempty"`
}
type VideoSeconds struct {
	Min           int     `json:"min"`
	Max           int     `json:"max"`
	Default       int     `json:"fallback"`
	MaxWithImages int     `json:"maxWithImages,omitempty"`
	Auto          bool    `json:"auto,omitempty"` // duration=-1 lets the model pick a length in [min,max]
	FractionalMin float64 `json:"fractional_min,omitempty"`
	Step          float64 `json:"step,omitempty"`
}
type VideoRate struct {
	Output float64 `json:"output"`
	Input  float64 `json:"reference_video"`
	HDR    float64 `json:"hdr,omitempty"`
}

// Prices are exact customer CNY. Tokens means CNY per million billable video
// tokens; seconds means additive output/input charges; combined_seconds applies
// the with-video rate to both output and measured input duration.
type VideoPricing struct {
	Mode                string               `json:"mode"`
	Rates               map[string]VideoRate `json:"rates"`
	ReferenceImage      float64              `json:"reference_image"`
	FreeReferenceImages int                  `json:"free_reference_images,omitempty"`
	MinReferenceSeconds int                  `json:"min_reference_seconds"`
	FalReference        *FalReferencePricing `json:"fal_reference,omitempty"`
}

// Reference inference is settled from the supplier's monetary invoice. The
// reservation and exchange rate are administrator configuration, not client input.
type FalReferencePricing struct {
	USDCNY     float64 `json:"usd_cny"`
	ReserveUSD float64 `json:"reserve_usd"`
}
type VideoModelSpec struct {
	ID                       string               `json:"id"`
	Label                    string               `json:"label"`
	Family                   string               `json:"family"`
	Payload                  string               `json:"payload"`
	SourceGroup              string               `json:"source_group"`
	Images                   VideoReferenceLimits `json:"images"`
	Videos                   VideoReferenceLimits `json:"videos"`
	Audios                   VideoReferenceLimits `json:"audios"` // reference_audio items; zero means the channel rejects audio_url
	Seconds                  *VideoSeconds        `json:"seconds"`
	Resolutions              []string             `json:"resolutions"`
	Ratios                   []string             `json:"ratios"`
	Sizes                    []string             `json:"sizes"`
	ResolutionWithReferences string               `json:"resolutionWithReferences,omitempty"`
	Audio                    bool                 `json:"audio"`
	AudioOnly                bool                 `json:"audioOnly,omitempty"` // 2.5 may send audio_url without image/video
	TaskTypes                []string             `json:"taskTypes,omitempty"` // omni_reference_task_type: auto/reference/edit/extend
	OutputFormats            []string             `json:"outputFormats,omitempty"`
	FrameRatioAdaptive       bool                 `json:"frameRatioAdaptive,omitempty"` // 2.5 first/last-frame ratio must be adaptive
	Unsupported              []string             `json:"unsupported,omitempty"`        // reject these request fields when present
	WebSearch                bool                 `json:"webSearch,omitempty"`          // tools=[{type:web_search}] on text-only Seedance; no add-on price
	OutputUpload             bool                 `json:"outputUpload"`
	InheritsSource           bool                 `json:"inheritsSource"`
	Pricing                  VideoPricing         `json:"pricing"`
}

var videoCatalog = types.NewRWMap[string, VideoModelSpec]()

func VideoCatalogJSON() string { return videoCatalog.MarshalJSONString() }
func UpdateVideoCatalog(raw string) error {
	if _, err := ParseVideoCatalog(raw); err != nil {
		return err
	}
	return videoCatalog.UnmarshalJSON([]byte(raw))
}

// ParseVideoCatalogResilient validates each catalog entry independently,
// returning valid specs alongside per-entry errors for unsupported or invalid
// entries instead of discarding the whole catalog on a single unknown model.
func ParseVideoCatalogResilient(raw string) (map[string]VideoModelSpec, map[string]error, error) {
	var rows map[string]VideoModelSpec
	if err := common.UnmarshalJsonStr(raw, &rows); err != nil {
		return nil, nil, err
	}
	if rows == nil {
		return nil, nil, fmt.Errorf("video catalog must be an object")
	}
	valid := make(map[string]VideoModelSpec, len(rows))
	var skipped map[string]error
	for id, spec := range rows {
		if err := validateVideoModelSpec(id, spec); err != nil {
			if skipped == nil {
				skipped = make(map[string]error)
			}
			skipped[id] = err
			continue
		}
		valid[id] = spec
	}
	return valid, skipped, nil
}

// UpdateVideoCatalogResilient loads all valid entries from a persisted catalog
// JSON while skipping individual unsupported or unrecognized models (for
// example, a newer upstream model ID synced from a shared database) instead of
// dropping the entire in-memory catalog. If the input is non-empty and contains
// zero valid entries, the previous in-memory catalog is preserved. Admin writes
// still use strict ParseVideoCatalog validation.
func UpdateVideoCatalogResilient(raw string) (map[string]error, error) {
	valid, skipped, err := ParseVideoCatalogResilient(raw)
	if err != nil {
		return nil, err
	}
	if len(valid) == 0 && len(skipped) > 0 {
		return skipped, fmt.Errorf("video catalog contains no valid entries (%d skipped)", len(skipped))
	}
	encoded, err := common.Marshal(valid)
	if err != nil {
		return skipped, err
	}
	return skipped, videoCatalog.UnmarshalJSON(encoded)
}

func ParseVideoCatalog(raw string) (map[string]VideoModelSpec, error) {
	var rows map[string]VideoModelSpec
	if err := common.UnmarshalJsonStr(raw, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, fmt.Errorf("video catalog must be an object")
	}
	for id, s := range rows {
		if err := validateVideoModelSpec(id, s); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func validateVideoModelSpec(id string, s VideoModelSpec) error {
	if id == "" || id != strings.TrimSpace(id) || len(id) > 200 || s.ID != id || strings.TrimSpace(s.Label) == "" {
		return fmt.Errorf("invalid video model identity: %s", id)
	}
	if s.SourceGroup == "global" || s.SourceGroup == "auto" {
		return fmt.Errorf("video CNY catalog requires a domestic source group")
	}
	switch s.Payload {
	case "grok", "grok-edit":
		if s.Pricing.Mode != "seconds" {
			return fmt.Errorf("Grok requires additive second pricing")
		}
	case "seedance":
		if s.Pricing.Mode != "combined_seconds" && s.Pricing.Mode != "tokens" {
			return fmt.Errorf("Seedance requires combined seconds or token pricing")
		}
	case PayloadFalH3:
		_, style := FalH3StyleForModel(s.ID)
		if s.Seconds == nil || math.IsNaN(s.Seconds.FractionalMin) || math.IsInf(s.Seconds.FractionalMin, 0) || math.IsNaN(s.Seconds.Step) || math.IsInf(s.Seconds.Step, 0) || s.Seconds.Step < 0 {
			return fmt.Errorf("invalid fal H3 duration configuration")
		}
		if s.Seconds.FractionalMin != 0 && (IsFalH3BaseModel(s.ID) || s.Seconds.FractionalMin != .92) {
			return fmt.Errorf("invalid fal H3 fractional duration")
		}
		if s.Pricing.Mode != "seconds" || s.Pricing.MinReferenceSeconds != 0 {
			return fmt.Errorf("fal H3 requires output-second pricing")
		}
		base := IsFalH3BaseModel(s.ID)
		if !base && !style && s.ID != FalH3Model && s.ID != FalH3MaxModel {
			return fmt.Errorf("unsupported fal H3 model")
		}
		if s.ID == FalH3BeefTVModel && (s.Seconds.Min < 5 || s.Seconds.Default < 5) {
			return fmt.Errorf("invalid fal H3 duration configuration")
		}
		fullReferences := !base && s.Pricing.FalReference != nil
		if fullReferences {
			p := s.Pricing.FalReference
			if !validVideoPrice(p.USDCNY, true) || p.USDCNY < 5 || p.USDCNY > 10 || !validVideoPrice(p.ReserveUSD, true) || p.ReserveUSD > 100 {
				return fmt.Errorf("invalid fal reference invoice reservation")
			}
		}
		baseAllowanceInvalid := (s.ID == FalH3BaseModel && s.Pricing.FreeReferenceImages != 5) || (base && s.Pricing.FalReference != nil)
		if !base && !fullReferences && (s.Images.Max > 2 || s.Videos.Max != 0 || s.Audios.Max > 1) || !base && (s.Pricing.ReferenceImage != 0 || s.Pricing.FreeReferenceImages != 0) || (base || fullReferences) && (s.Images.Max > 9 || s.Videos.Max > 3 || s.Audios.Max > 3) || baseAllowanceInvalid || len(s.Ratios) == 0 {
			return fmt.Errorf("invalid fal H3 reference capabilities")
		}
		resolutions := FalH3AllowedResolutions(s.ID)
		for resolution, rate := range s.Pricing.Rates {
			if !common.StringsContains(resolutions, resolution) || rate.Input != 0 {
				return fmt.Errorf("invalid fal H3 price tier")
			}
		}
		if style && (s.Images.Max != 1 || s.Videos.Max != 0 || s.Audios.Max != 0 || s.Seconds.Min != 5 || s.Seconds.FractionalMin != 0 || len(s.Resolutions) != 1 || s.Resolutions[0] != "768p" || s.Pricing.FalReference != nil) {
			return fmt.Errorf("invalid H3 Styles capabilities")
		}
	case PayloadTokenHubKling:
		// A TokenHub Kling generation is priced as generated seconds times the
		// resolution rate; any other mode would misprice it silently.
		if s.Pricing.Mode != "seconds" {
			return fmt.Errorf("TokenHub Kling requires additive second pricing")
		}
	case PayloadHiggsfieldMagi2, PayloadSandAIMagi2:
		if s.Seconds == nil || s.Seconds.Min < 4 || s.Seconds.Max > 30 || s.Seconds.Auto || s.Seconds.FractionalMin != 0 || s.Seconds.Step != 0 {
			return fmt.Errorf("invalid MAGI-2 duration configuration")
		}
		if s.Pricing.Mode != "seconds" || s.Pricing.MinReferenceSeconds != 0 || s.Pricing.FalReference != nil || s.Pricing.ReferenceImage != 0 || s.Pricing.FreeReferenceImages != 0 {
			return fmt.Errorf("MAGI-2 requires output-second pricing")
		}
		if s.Images.Max > 10 || s.Videos.Max > 5 || s.Audios.Max > 5 || len(s.Ratios) == 0 || len(s.Resolutions) == 0 {
			return fmt.Errorf("invalid MAGI-2 reference capabilities")
		}
		for _, ratio := range s.Ratios {
			if !common.StringsContains([]string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}, ratio) {
				return fmt.Errorf("unsupported MAGI-2 ratio")
			}
		}
		for _, resolution := range s.Resolutions {
			if resolution != "1080p" {
				return fmt.Errorf("unsupported MAGI-2 resolution")
			}
		}
		for resolution, rate := range s.Pricing.Rates {
			if resolution != "1080p" || rate.Input != 0 {
				return fmt.Errorf("invalid MAGI-2 price tier")
			}
		}
	case PayloadKlingV4:
		flash := IsKlingV4FlashModel(s.ID)
		v45 := IsKlingV45PreviewModel(s.ID)
		maxSec := 30
		allowedRes := []string{"720p", "1080p", "2k", "4k"}
		maxImg := 10
		maxVid := 5
		if v45 {
			maxSec = 45
			allowedRes = []string{"480p", "1080p"}
			maxImg = 2
			maxVid = 0
		}
		if s.Seconds == nil || s.Seconds.Min < 3 || s.Seconds.Max > maxSec || s.Seconds.FractionalMin != 0 || s.Seconds.Step != 0 {
			return fmt.Errorf("invalid Kling 4.0 duration configuration")
		}
		if s.Pricing.Mode != "kling_v4_seconds" || s.Pricing.MinReferenceSeconds != 0 || s.Pricing.FalReference != nil || s.Pricing.ReferenceImage != 0 || s.Pricing.FreeReferenceImages != 0 {
			return fmt.Errorf("Kling 4.0 requires kling_v4_seconds pricing")
		}
		if s.Images.Max > maxImg || s.Videos.Max > maxVid || s.Audios.Max != 0 || len(s.Ratios) == 0 || len(s.Resolutions) == 0 {
			return fmt.Errorf("invalid Kling 4.0 reference capabilities")
		}
		for _, ratio := range s.Ratios {
			if !common.StringsContains([]string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16", "adaptive"}, ratio) {
				return fmt.Errorf("unsupported Kling 4.0 ratio")
			}
		}
		for _, resolution := range s.Resolutions {
			if !common.StringsContains(allowedRes, resolution) {
				return fmt.Errorf("unsupported Kling 4.0 resolution")
			}
		}
		for resolution, rate := range s.Pricing.Rates {
			if !common.StringsContains(allowedRes, resolution) {
				return fmt.Errorf("invalid Kling 4.0 price tier")
			}
			if rate.HDR != 0 && (flash || v45 || (resolution != "1080p" && resolution != "4k")) {
				return fmt.Errorf("Kling 4.0 HDR pricing is only valid on kling-4.0 1080p and 4k")
			}
		}
	case PayloadVODPixVerse:
		if s.Seconds == nil || s.Seconds.Min < 3 || s.Seconds.Max > 60 || s.Seconds.Default < s.Seconds.Min || s.Seconds.Default > s.Seconds.Max || s.Seconds.Auto || s.Seconds.FractionalMin != 0 || s.Seconds.Step != 0 {
			return fmt.Errorf("invalid PixVerse V7 duration configuration")
		}
		if s.Pricing.Mode != "seconds" || s.Pricing.MinReferenceSeconds != 0 || s.Pricing.FalReference != nil || s.Pricing.ReferenceImage != 0 || s.Pricing.FreeReferenceImages != 0 {
			return fmt.Errorf("PixVerse V7 requires additive second pricing")
		}
		if s.Images.Max > 30 || s.Videos.Max > 5 || s.Audios.Max > 5 || len(s.Ratios) == 0 || len(s.Resolutions) == 0 {
			return fmt.Errorf("invalid PixVerse V7 reference capabilities")
		}
		for _, ratio := range s.Ratios {
			if !common.StringsContains([]string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16", "2:3", "3:2"}, ratio) {
				return fmt.Errorf("unsupported PixVerse V7 ratio")
			}
		}
		for _, resolution := range s.Resolutions {
			if !common.StringsContains([]string{"480p", "720p", "1080p", "2k"}, resolution) {
				return fmt.Errorf("unsupported PixVerse V7 resolution")
			}
		}
		for resolution, rate := range s.Pricing.Rates {
			if !common.StringsContains([]string{"480p", "720p", "1080p", "2k"}, resolution) || rate.HDR != 0 {
				return fmt.Errorf("invalid PixVerse V7 price tier")
			}
		}
	case PayloadVODVegaLite:
		if s.Seconds == nil || s.Seconds.Min < 2 || s.Seconds.Max > 30 || s.Seconds.Default < s.Seconds.Min || s.Seconds.Default > s.Seconds.Max || s.Seconds.FractionalMin != 0 || s.Seconds.Step != 0 {
			return fmt.Errorf("invalid WAND-Vega Video 1.5 Lite duration configuration")
		}
		if s.Pricing.Mode != "seconds" || s.Pricing.MinReferenceSeconds != 0 || s.Pricing.FalReference != nil || s.Pricing.ReferenceImage != 0 || s.Pricing.FreeReferenceImages != 0 {
			return fmt.Errorf("WAND-Vega Video 1.5 Lite requires additive second pricing")
		}
		if s.Images.Max > 10 || s.Videos.Max > 5 || s.Audios.Max > 5 || len(s.Ratios) == 0 || len(s.Resolutions) == 0 {
			return fmt.Errorf("invalid WAND-Vega Video 1.5 Lite reference capabilities")
		}
		for _, ratio := range s.Ratios {
			if !common.StringsContains([]string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}, ratio) {
				return fmt.Errorf("unsupported WAND-Vega Video 1.5 Lite ratio")
			}
		}
		for _, resolution := range s.Resolutions {
			if !common.StringsContains([]string{"480p", "720p", "1080p", "2k", "4k"}, resolution) {
				return fmt.Errorf("unsupported WAND-Vega Video 1.5 Lite resolution")
			}
		}
		for resolution, rate := range s.Pricing.Rates {
			if !common.StringsContains([]string{"480p", "720p", "1080p", "2k", "4k"}, resolution) || rate.HDR != 0 {
				return fmt.Errorf("invalid WAND-Vega Video 1.5 Lite price tier")
			}
		}
	case PayloadTokenHubPrevis:
		if s.Pricing.Mode != "tokens" || s.Pricing.MinReferenceSeconds != 0 || s.Pricing.FalReference != nil || s.Pricing.ReferenceImage != 0 || s.Pricing.FreeReferenceImages != 0 {
			return fmt.Errorf("TokenHub Previs requires token pricing")
		}
		if s.Images.Max > 30 || s.Videos.Max != 0 || s.Audios.Max != 0 || len(s.Ratios) == 0 || len(s.Resolutions) == 0 {
			return fmt.Errorf("invalid TokenHub Previs capabilities")
		}
		for _, ratio := range s.Ratios {
			if !common.StringsContains([]string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}, ratio) {
				return fmt.Errorf("unsupported TokenHub Previs ratio")
			}
		}
		for _, resolution := range s.Resolutions {
			if resolution != "720p" {
				return fmt.Errorf("unsupported TokenHub Previs resolution")
			}
		}
		for resolution, rate := range s.Pricing.Rates {
			if resolution != "720p" || rate.HDR != 0 {
				return fmt.Errorf("invalid TokenHub Previs price tier")
			}
		}
	default:
		return fmt.Errorf("unsupported video protocol: %s", s.Payload)
	}
	if s.InheritsSource != (s.Payload == "grok-edit") || (s.InheritsSource && (s.Videos.Min != 1 || s.Videos.Max != 1)) {
		return fmt.Errorf("invalid editing capability")
	}
	tokenSeedance := s.Payload == "seedance" && s.Pricing.Mode == "tokens"
	magi2 := IsMagi2Payload(s.Payload)
	klingV4 := IsKlingV4Payload(s.Payload)
	pixverseV7 := IsVODPixVersePayload(s.Payload)
	vegaLite := IsVODVegaLitePayload(s.Payload)
	maxSeconds, maxEach, maxBytes, maxTotalSeconds, maxMedia := 15, 12, 100*1024*1024, 15.0, 12
	if tokenSeedance {
		maxSeconds, maxEach, maxBytes, maxTotalSeconds, maxMedia = 30, 30, 200*1024*1024, 30.0, 50
	} else if magi2 {
		maxSeconds, maxEach, maxBytes, maxTotalSeconds, maxMedia = 30, 10, 200*1024*1024, 30.0, 20
	} else if klingV4 {
		maxSeconds, maxEach, maxBytes, maxTotalSeconds, maxMedia = 30, 10, 300*1024*1024, 30.0, 15
		if IsKlingV45PreviewModel(s.ID) {
			maxSeconds = 45
		}
	} else if pixverseV7 {
		maxSeconds, maxEach, maxBytes, maxTotalSeconds, maxMedia = 60, 30, 200*1024*1024, 30.0, 40
	} else if vegaLite {
		maxSeconds, maxEach, maxBytes, maxTotalSeconds, maxMedia = 30, 10, 100*1024*1024, 15.0, 20
	}
	if !s.InheritsSource {
		if s.Seconds == nil || s.Seconds.Min < 1 || s.Seconds.Max > maxSeconds {
			return fmt.Errorf("invalid video duration limits")
		}
		if s.Seconds.Min > s.Seconds.Max {
			return fmt.Errorf("invalid video duration limits")
		}
		if s.Seconds.Auto {
			if s.Seconds.Default != -1 && (s.Seconds.Default < s.Seconds.Min || s.Seconds.Default > s.Seconds.Max) {
				return fmt.Errorf("invalid video duration limits")
			}
		} else if s.Seconds.Default < s.Seconds.Min || s.Seconds.Default > s.Seconds.Max {
			return fmt.Errorf("invalid video duration limits")
		}
	}
	for _, limits := range []VideoReferenceLimits{s.Images, s.Videos, s.Audios} {
		if limits.Min < 0 || limits.Max < limits.Min || limits.Max > maxEach || limits.MaxBytes < 0 || limits.MaxBytes > maxBytes || (limits.Max > 0 && limits.MaxBytes == 0) || limits.MaxTotalSeconds < 0 || limits.MaxTotalSeconds > maxTotalSeconds {
			return fmt.Errorf("invalid reference limits")
		}
		if limits.MinWidth < 0 || limits.MaxWidth < 0 || limits.MinHeight < 0 || limits.MaxHeight < 0 ||
			(limits.MinWidth > 0 && limits.MaxWidth > 0 && limits.MinWidth > limits.MaxWidth) ||
			(limits.MinHeight > 0 && limits.MaxHeight > 0 && limits.MinHeight > limits.MaxHeight) ||
			math.IsNaN(limits.MinAspect) || math.IsInf(limits.MinAspect, 0) || math.IsNaN(limits.MaxAspect) || math.IsInf(limits.MaxAspect, 0) ||
			limits.MinAspect < 0 || limits.MaxAspect < 0 ||
			(limits.MinAspect > 0 && limits.MaxAspect > 0 && limits.MinAspect > limits.MaxAspect) {
			return fmt.Errorf("invalid reference image dimension limits")
		}
	}
	if s.Pricing.MinReferenceSeconds < 0 || s.Pricing.MinReferenceSeconds > 15 || s.Pricing.FreeReferenceImages < 0 || s.Pricing.FreeReferenceImages > s.Images.Max || !validVideoPrice(s.Pricing.ReferenceImage, false) {
		return fmt.Errorf("invalid video reference price")
	}
	if s.Pricing.Mode == "tokens" && s.Pricing.ReferenceImage != 0 {
		return fmt.Errorf("token billing does not add a per-image charge")
	}
	if len(s.Pricing.Rates) == 0 {
		return fmt.Errorf("video prices are required")
	}
	for resolution, rate := range s.Pricing.Rates {
		if !common.StringsContains([]string{"480p", "720p", "768p", "1080p", "2k", "4k"}, resolution) || !validVideoPrice(rate.Output, true) || !validVideoPrice(rate.Input, false) || !validVideoPrice(rate.HDR, false) {
			return fmt.Errorf("invalid video price for %s/%s", id, resolution)
		}
		vodOnlyKlingTier := IsKlingV4Payload(s.Payload) && (resolution == "2k" || (IsKlingV4FlashModel(s.ID) && resolution != "720p"))
		if s.Videos.Max > 0 && rate.Input <= 0 && s.Payload != PayloadFalH3 && !IsMagi2Payload(s.Payload) && !vodOnlyKlingTier {
			return fmt.Errorf("reference video price is required")
		}
	}
	for _, r := range s.Resolutions {
		if _, ok := s.Pricing.Rates[r]; !ok {
			return fmt.Errorf("resolution %s has no price", r)
		}
	}
	media := s.Images.Max + s.Videos.Max
	if tokenSeedance || magi2 || pixverseV7 {
		media += s.Audios.Max
	}
	if media > maxMedia {
		return fmt.Errorf("at most %d media references are supported", maxMedia)
	}
	if err := validateSeedanceCapabilityFields(s, tokenSeedance); err != nil {
		return err
	}
	if s.Seconds != nil && (s.Seconds.MaxWithImages < 0 || (s.Seconds.MaxWithImages > 0 && (s.Seconds.MaxWithImages < s.Seconds.Min || s.Seconds.MaxWithImages > s.Seconds.Max))) {
		return fmt.Errorf("invalid image-reference duration limit")
	}
	if s.Payload == "grok" && (s.Images.Max > 7 || s.Videos.Max > 0) {
		return fmt.Errorf("Grok generation supports up to seven images and no reference video")
	}
	if s.Pricing.Mode == "combined_seconds" {
		for r := range s.Pricing.Rates {
			if r != "720p" && r != "1080p" {
				return fmt.Errorf("this second-based protocol supports 720p and 1080p")
			}
		}
	}
	if !s.InheritsSource && len(s.Resolutions) == 0 {
		return fmt.Errorf("resolutions are required")
	}
	if s.ResolutionWithReferences != "" && !common.StringsContains(s.Resolutions, s.ResolutionWithReferences) {
		return fmt.Errorf("invalid reference resolution")
	}
	return nil
}

func validateSeedanceCapabilityFields(s VideoModelSpec, tokenSeedance bool) error {
	if !tokenSeedance {
		audioOnlyAllowed := IsMagi2Payload(s.Payload)
		vegaLite := IsVODVegaLitePayload(s.Payload)
		autoDurationAllowed := IsKlingV4Payload(s.Payload) || vegaLite
		if (s.AudioOnly && !audioOnlyAllowed) || s.WebSearch || (s.FrameRatioAdaptive && !vegaLite) || (s.Seconds != nil && s.Seconds.Auto && !autoDurationAllowed) || (len(s.TaskTypes) > 0 && !vegaLite) || (len(s.OutputFormats) > 0 && !vegaLite) || len(s.Unsupported) > 0 {
			return fmt.Errorf("extended Seedance token capabilities are not valid for this protocol")
		}
		if vegaLite {
			for _, taskType := range s.TaskTypes {
				if !common.StringsContains([]string{"auto", "reference", "edit", "extend"}, taskType) {
					return fmt.Errorf("unsupported WAND-Vega Video 1.5 Lite task type: %s", taskType)
				}
			}
			for _, format := range s.OutputFormats {
				if !common.StringsContains([]string{"mp4", "mov"}, strings.ToLower(strings.TrimSpace(format))) {
					return fmt.Errorf("unsupported WAND-Vega Video 1.5 Lite output format: %s", format)
				}
			}
		}
		if s.AudioOnly && s.Audios.Max <= 0 {
			return fmt.Errorf("audio-only generation requires reference audio")
		}
		return nil
	}
	if s.WebSearch && common.StringsContains(s.Unsupported, "tools") {
		return fmt.Errorf("webSearch conflicts with unsupported tools")
	}
	if s.AudioOnly && s.Audios.Max <= 0 {
		return fmt.Errorf("audio-only generation requires reference audio")
	}
	for _, taskType := range s.TaskTypes {
		if !common.StringsContains([]string{"auto", "reference", "edit", "extend"}, taskType) {
			return fmt.Errorf("unsupported video task type")
		}
	}
	for _, format := range s.OutputFormats {
		if !common.StringsContains([]string{"mp4", "mov"}, format) {
			return fmt.Errorf("unsupported video output format")
		}
	}
	for _, field := range s.Unsupported {
		if !common.StringsContains([]string{"seed", "camera_fixed", "frames", "draft", "service_tier", "tools"}, field) {
			return fmt.Errorf("unsupported video capability flag")
		}
	}
	for _, ratio := range s.Ratios {
		if !common.StringsContains([]string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "adaptive"}, ratio) {
			return fmt.Errorf("unsupported video ratio")
		}
	}
	return nil
}

func validVideoPrice(v float64, positive bool) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 10000 && (!positive || v > 0)
}
func ConfiguredVideoModel(id string) (VideoModelSpec, bool) { return videoCatalog.Get(id) }
func VideoCatalogApplies(group string, s VideoModelSpec) bool {
	return group != "global" && ((s.Family == "grok" && UsesDomesticVideoPriceLadder(group)) || IsCNYPricebookGroup(group) || (s.SourceGroup != "" && group == s.SourceGroup))
}
func ResolveVideoModel(id, group string) (VideoModelSpec, bool) {
	s, ok := ConfiguredVideoModel(id)
	return s, ok && VideoCatalogApplies(group, s)
}

// ResolveVideoCapability includes legacy Mini limits without promoting its
// synthesized display price into the relay's authoritative billing catalog.
func ResolveVideoCapability(id, group string) (VideoModelSpec, bool) {
	if spec, stored := ConfiguredVideoModel(id); stored {
		return spec, VideoCatalogApplies(group, spec)
	}
	if id != WhatsTokenSeedanceMiniModel {
		return VideoModelSpec{}, false
	}
	spec := seedanceMiniVideoSpec()
	return spec, VideoCatalogApplies(group, spec)
}

// VideoTokenRate is an exact CNY price per million tokens, not a group multiplier.
type VideoTokenRate struct {
	Resolution string  `json:"resolution"`
	OutputCNY  float64 `json:"output_cny"`
	InputCNY   float64 `json:"input_cny"`
}

// Public pricing projects the same configured price that submission freezes.
// Legacy models deliberately keep their existing ratio/group price path.
func ConfiguredVideoTokenPrices(id, group string) []VideoTokenRate {
	s, ok := ResolveVideoModel(id, group)
	if !ok || s.Pricing.Mode != "tokens" {
		return nil
	}
	rows := make([]VideoTokenRate, 0, len(s.Resolutions))
	for _, resolution := range s.Resolutions {
		rate := s.Pricing.Rates[resolution]
		rows = append(rows, VideoTokenRate{resolution, rate.Output, rate.Input})
	}
	return rows
}

func VideoCatalogVersion() string {
	raw, _ := common.Marshal(EffectiveVideoCatalog())
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// Legacy tables are read only until the operator saves a model in the catalog.
// Each configured model then has exactly one authoritative price/spec object.
func EffectiveVideoCatalog() map[string]VideoModelSpec {
	rows := map[string]VideoModelSpec{}
	for _, id := range []string{GrokVideo15Model, GrokVideoModel, TokenBoxVideoModel, WhatsTokenSeedanceMiniModel} {
		s := VideoTemplate("seedance")
		s.ID = id
		s.Label = id
		if id == GrokVideo15Model || id == GrokVideoModel {
			s = VideoTemplate("grok")
			if id == GrokVideoModel {
				s = VideoTemplate("grok-edit")
			}
			s.ID = id
			s.Label = id
			if p, ok := videoPriceLadder.Get(id); ok {
				s.Pricing = VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{"480p": {Output: p.Price480pCNY, Input: p.ReferenceVideoCNY}, "720p": {Output: p.Price720pCNY, Input: p.ReferenceVideoCNY}, "1080p": {Output: p.Price1080pCNY, Input: p.ReferenceVideoCNY}}, ReferenceImage: p.ReferenceImageCNY}
			} else {
				continue
			}
		} else if id == TokenBoxVideoModel {
			p, ok := tokenBoxVideoPrices.Get(id)
			if !ok {
				continue
			}
			s.Pricing = VideoPricing{Mode: "combined_seconds", Rates: map[string]VideoRate{"720p": {Output: p.Output720p, Input: p.Input720p}, "1080p": {Output: p.Output1080p, Input: p.Input1080p}}, MinReferenceSeconds: 4}
		} else {
			s = seedanceMiniVideoSpec()
			p, ok := ResolveWorkBuddyCNYModelPrice(id)
			if !ok || p.ModelRatio <= 0 {
				continue
			}
			for _, t := range SeedancePriceTiers(id) {
				s.Pricing.Rates[t.Resolution] = VideoRate{Output: p.ModelRatio * 2 * t.TextRatio, Input: p.ModelRatio * 2 * t.VideoRatio}
			}
		}
		switch id {
		case GrokVideo15Model:
			s.Label = "Grok 视频"
		case GrokVideoModel:
			s.Label = "Grok 视频编辑"
		case TokenBoxVideoModel:
			s.Label = "Seedance 2.0"
		case WhatsTokenSeedanceMiniModel:
			s.Label = "Seedance 2.0 Mini"
		}
		rows[id] = s
	}
	for id, s := range videoCatalog.ReadAll() {
		rows[id] = s
	}
	return rows
}
func VideoTemplate(kind string) VideoModelSpec {
	s := VideoModelSpec{Family: "seedance", Payload: "seedance", SourceGroup: TokenBoxVideoGroup, Images: VideoReferenceLimits{Max: 9, MaxBytes: 40 * 1024 * 1024, MinWidth: 300, MaxWidth: 6000, MinHeight: 300, MaxHeight: 6000, MinAspect: 0.4, MaxAspect: 2.5}, Videos: VideoReferenceLimits{Max: 3, MaxBytes: 50 * 1024 * 1024, MaxTotalSeconds: 15}, Seconds: &VideoSeconds{Min: 4, Max: 15, Default: 4}, Resolutions: []string{"720p", "1080p"}, Ratios: []string{"16:9", "9:16", "1:1", "4:3", "3:4"}, Sizes: []string{}, Audio: true, Pricing: VideoPricing{Mode: "combined_seconds", Rates: map[string]VideoRate{}, MinReferenceSeconds: 4}}
	if kind == "grok" || kind == "grok-edit" {
		s.Sizes = []string{"720x1280", "1280x720", "1024x1792", "1792x1024"}
		s.Family = "grok"
		s.Payload = kind
		s.SourceGroup = ""
		s.Images = VideoReferenceLimits{Max: 7, MaxBytes: 40 * 1024 * 1024}
		s.Videos = VideoReferenceLimits{}
		s.Seconds = &VideoSeconds{Min: 1, Max: 15, Default: 6, MaxWithImages: 10}
		s.Resolutions = []string{"480p", "720p", "1080p"}
		s.ResolutionWithReferences = "720p"
		s.Audio = true
		s.OutputUpload = true
		s.Pricing = VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{}}
		if kind == "grok-edit" {
			s.Images = VideoReferenceLimits{}
			s.Videos = VideoReferenceLimits{Min: 1, Max: 1, MaxBytes: 50 * 1024 * 1024, MaxTotalSeconds: 8.7}
			s.Seconds = nil
			s.Resolutions = []string{}
			s.ResolutionWithReferences = ""
			s.Audio = false
			s.InheritsSource = true
		}
	}
	if kind == PayloadTokenHubKling {
		// Kling image-to-video takes exactly one first frame and no reference
		// video, and the released TokenHub tier only publishes a 720p rate.
		s.Family = "kling"
		s.Payload = PayloadTokenHubKling
		s.SourceGroup = TokenHubKlingSourceGroup
		s.Images = VideoReferenceLimits{Max: 1, MaxBytes: 30 * 1024 * 1024}
		s.Videos = VideoReferenceLimits{}
		s.Audios = VideoReferenceLimits{}
		s.Seconds = &VideoSeconds{Min: 3, Max: 15, Default: 5}
		s.Resolutions = []string{"720p"}
		s.Ratios = []string{"16:9", "9:16", "1:1"}
		s.Sizes = []string{}
		s.Audio = true
		s.OutputUpload = false
		s.InheritsSource = false
		s.Pricing = VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{}}
	}
	if kind == PayloadFalH3 {
		s = VideoModelSpec{ID: FalH3Model, Label: "MiniMax H3 Max Turbo", Family: "minimax", Payload: PayloadFalH3, SourceGroup: "企业",
			Images:      VideoReferenceLimits{Max: 2, MaxBytes: 30 * 1024 * 1024, MaxWidth: 8000, MaxHeight: 8000},
			Audios:      VideoReferenceLimits{Max: 1, MaxBytes: 15 * 1024 * 1024},
			Seconds:     &VideoSeconds{Min: 1, Max: 15, Default: 5},
			Resolutions: []string{"768p", "480p", "1080p"}, Ratios: []string{"16:9", "9:16", "1:1", "21:9", "4:3", "3:4"},
			Audio: true, Pricing: VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{}}}
	}
	if kind == PayloadHiggsfieldMagi2 {
		s = VideoModelSpec{ID: HiggsfieldMagi2Model, Label: "MAGI-2", Family: "sand", Payload: PayloadHiggsfieldMagi2, SourceGroup: "企业",
			Images:      VideoReferenceLimits{Max: 10, MaxBytes: 30 * 1024 * 1024},
			Videos:      VideoReferenceLimits{Max: 5, MaxBytes: 200 * 1024 * 1024, MaxTotalSeconds: 30},
			Audios:      VideoReferenceLimits{Max: 5, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 30},
			Seconds:     &VideoSeconds{Min: 4, Max: 30, Default: 5},
			Resolutions: []string{"1080p"}, Ratios: []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"},
			Audio: true, AudioOnly: true, Pricing: VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{}}}
	}
	if kind == PayloadSandAIMagi2 {
		s = VideoModelSpec{ID: SandAIMagi2Model, Label: "MAGI-2", Family: "sand", Payload: PayloadSandAIMagi2, SourceGroup: "企业",
			Images:      VideoReferenceLimits{Max: 10, MaxBytes: 30_000_000, MinWidth: 16, MaxWidth: 10000, MinHeight: 16, MaxHeight: 10000, MinAspect: 0.01, MaxAspect: 100},
			Videos:      VideoReferenceLimits{Max: 5, MaxBytes: 200_000_000, MaxTotalSeconds: 30},
			Audios:      VideoReferenceLimits{Max: 5, MaxBytes: 15_000_000, MaxTotalSeconds: 30},
			Seconds:     &VideoSeconds{Min: 4, Max: 30, Default: 5},
			Resolutions: []string{"1080p"}, Ratios: []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"},
			Audio: true, AudioOnly: true, Pricing: VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{}}}
	}
	if kind == PayloadKlingV4 {
		s = VideoModelSpec{ID: KlingV4Model, Label: "Kling 4.0", Family: "kling", Payload: PayloadKlingV4, SourceGroup: "企业",
			Images:      VideoReferenceLimits{Max: 10, MaxBytes: 30_000_000, MinWidth: 300, MinHeight: 300, MinAspect: 0.4, MaxAspect: 2.5},
			Videos:      VideoReferenceLimits{Max: 5, MaxBytes: 300_000_000, MaxTotalSeconds: 30},
			Audios:      VideoReferenceLimits{},
			Seconds:     &VideoSeconds{Min: 3, Max: 30, Default: 5},
			Resolutions: []string{"1080p", "720p", "4k"}, Ratios: []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "adaptive"},
			Audio: true, Pricing: VideoPricing{Mode: "kling_v4_seconds", Rates: map[string]VideoRate{}}}
	}
	if kind == PayloadTokenHubPrevis {
		return WandVegaPrevisTemplate(WandVegaPrevisProModel)
	}
	return s
}

func KlingV4FlashTemplate() VideoModelSpec {
	s := VideoTemplate(PayloadKlingV4)
	s.ID = KlingV4FlashModel
	s.Label = "Kling 4.0 Flash"
	s.Videos.MaxTotalSeconds = 20
	s.Seconds = &VideoSeconds{Min: 3, Max: 20, Default: 5}
	s.Resolutions = []string{"720p"}
	return s
}

func KlingV45PreviewTemplate() VideoModelSpec {
	s := VideoTemplate(PayloadKlingV4)
	s.ID = KlingV45PreviewModel
	s.Label = "Kling 4.5 Preview"
	s.Images = VideoReferenceLimits{Max: 2, MaxBytes: 30_000_000, MinWidth: 300, MinHeight: 300, MinAspect: 0.4, MaxAspect: 2.5}
	s.Videos = VideoReferenceLimits{}
	s.Audios = VideoReferenceLimits{}
	s.Seconds = &VideoSeconds{Min: 3, Max: 45, Default: 5, Auto: true}
	s.Resolutions = []string{"1080p", "480p"}
	return s
}

func PixVerseV7Template() VideoModelSpec {
	return VideoModelSpec{
		ID:          PixVerseV7Model,
		Label:       "PixVerse V7",
		Family:      "pixverse",
		Payload:     PayloadVODPixVerse,
		SourceGroup: "企业",
		Images:      VideoReferenceLimits{Max: 30, MaxBytes: 30_000_000},
		Videos:      VideoReferenceLimits{Max: 5, MaxBytes: 200_000_000, MaxTotalSeconds: 30},
		Audios:      VideoReferenceLimits{Max: 5, MaxBytes: 15_000_000, MaxTotalSeconds: 30},
		Seconds:     &VideoSeconds{Min: 3, Max: 60, Default: 5},
		Resolutions: []string{"1080p", "720p", "480p", "2k"},
		Ratios:      []string{"16:9", "4:3", "1:1", "3:4", "9:16", "2:3", "3:2", "21:9"},
		Sizes:       []string{},
		Audio:       true,
		Pricing:     VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{}},
	}
}

func WandVegaVideo15LiteTemplate() VideoModelSpec {
	return VideoModelSpec{
		ID:                 WandVegaVideo15LiteModel,
		Label:              "WAND-Vega Video 1.5 Lite",
		Family:             "vega",
		Payload:            PayloadVODVegaLite,
		SourceGroup:        "企业",
		Images:             VideoReferenceLimits{Max: 10, MaxBytes: 20_000_000},
		Videos:             VideoReferenceLimits{Max: 5, MaxBytes: 100_000_000, MaxTotalSeconds: 15},
		Audios:             VideoReferenceLimits{Max: 5, MaxBytes: 15_000_000, MaxTotalSeconds: 15},
		Seconds:            &VideoSeconds{Min: 2, Max: 30, Default: 5, Auto: true},
		Resolutions:        []string{"1080p", "720p", "480p", "2k", "4k"},
		Ratios:             []string{"adaptive", "16:9", "9:16", "4:3", "3:4", "1:1", "21:9"},
		Sizes:              []string{},
		OutputFormats:      []string{"mp4", "mov"},
		TaskTypes:          []string{"auto", "reference", "edit", "extend"},
		FrameRatioAdaptive: true,
		Audio:              true,
		Pricing:            VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{}},
	}
}

// EffectiveImageDimensionBounds returns the canonical image dimension/aspect
// limits for a video model spec, deriving payload defaults directly from
// VideoTemplate(s.Payload).Images when the stored spec omits explicit bounds.
func (s VideoModelSpec) EffectiveImageDimensionBounds() (minW, maxW, minH, maxH int, minAspect, maxAspect float64, ok bool) {
	lim := s.Images
	if lim.MinWidth == 0 && lim.MaxWidth == 0 && lim.MinHeight == 0 && lim.MaxHeight == 0 && lim.MinAspect == 0 && lim.MaxAspect == 0 {
		switch s.Payload {
		case "seedance", PayloadFalH3, PayloadSandAIMagi2, PayloadKlingV4:
			lim = VideoTemplate(s.Payload).Images
		default:
			return 0, 0, 0, 0, 0, 0, false
		}
	}
	if lim.MinWidth == 0 && lim.MaxWidth == 0 && lim.MinHeight == 0 && lim.MaxHeight == 0 && lim.MinAspect == 0 && lim.MaxAspect == 0 {
		return 0, 0, 0, 0, 0, 0, false
	}
	return lim.MinWidth, lim.MaxWidth, lim.MinHeight, lim.MaxHeight, lim.MinAspect, lim.MaxAspect, true
}
func (p VideoPricing) Cost(resolution string, output, input, images int) (float64, error) {
	return p.CostSeconds(resolution, float64(output), float64(input), images)
}

func (p VideoPricing) CostSeconds(resolution string, output, input float64, images int) (float64, error) {
	return p.CostSecondsWithHDR(resolution, output, input, images, false)
}

func (p VideoPricing) CostSecondsWithHDR(resolution string, output, input float64, images int, hdr bool) (float64, error) {
	r, ok := p.Rates[resolution]
	if !ok || output < 0 || input < 0 || images < 0 || math.IsNaN(output) || math.IsNaN(input) || math.IsInf(output, 0) || math.IsInf(input, 0) {
		return 0, fmt.Errorf("unpriced video parameters")
	}
	if p.Mode == "tokens" {
		return 0, fmt.Errorf("token video requires actual usage")
	}
	cost := output * r.Output
	if input > 0 {
		switch p.Mode {
		case "combined_seconds":
			cost = (output + max(input, float64(p.MinReferenceSeconds))) * r.Input
		case "kling_v4_seconds":
			if r.Input <= 0 {
				return 0, fmt.Errorf("unpriced reference video parameters")
			}
			cost = max(output*2, input+output) * r.Input
		default:
			cost += input * r.Input
		}
	}
	if hdr {
		if r.HDR <= 0 || math.IsNaN(r.HDR) || math.IsInf(r.HDR, 0) {
			return 0, fmt.Errorf("unpriced HDR video parameters")
		}
		cost += output * r.HDR
	}
	return cost + float64(max(0, images-p.FreeReferenceImages))*p.ReferenceImage, nil
}

// DefaultResolution is the billed and upstream resolution when the client omits one.
// Catalog order is the contract: Mini/Fast keep 480p first, 2.0/2.5 keep 720p first.
func (s VideoModelSpec) DefaultResolution() string {
	if len(s.Resolutions) > 0 {
		return s.Resolutions[0]
	}
	if s.Pricing.Mode == "combined_seconds" {
		return "720p"
	}
	return "480p"
}

// SupportsDraft480p reports whether the model accepts Seedance 2.5 draft mode
// at the configured 480p token tier. Flash variants do not support draft mode.
func (s VideoModelSpec) SupportsDraft480p() bool {
	if s.Payload != "seedance" || s.Pricing.Mode != "tokens" || common.StringsContains(s.Unsupported, "draft") {
		return false
	}
	lowerID := strings.ToLower(strings.TrimSpace(s.ID))
	if (!strings.Contains(lowerID, "2.5") && !strings.Contains(lowerID, "2-5")) || strings.Contains(lowerID, "flash") {
		return false
	}
	if !common.StringsContains(s.Resolutions, "480p") {
		return false
	}
	if len(s.Pricing.Rates) > 0 {
		_, ok := s.Pricing.Rates["480p"]
		return ok
	}
	return true
}

// EffectiveDefaultResolution returns 480p for valid Seedance 2.5 draft requests
// when the caller omits resolution, and DefaultResolution() otherwise.
func (s VideoModelSpec) EffectiveDefaultResolution(draft *bool) string {
	if draft != nil && *draft && s.SupportsDraft480p() {
		return "480p"
	}
	return s.DefaultResolution()
}

func (p VideoPricing) BaseTokenPrice() float64 {
	keys := make([]string, 0, len(p.Rates))
	for k := range p.Rates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return 0
	}
	return p.Rates[keys[0]].Output
}

// Discovery and distributor share the protocol gate. A group may contain both
// OpenAI-compatible per-second suppliers and Doubao token suppliers.
func VideoCatalogAllowsChannel(group, id string, channelType int) bool {
	s, ok := ResolveVideoCapability(id, group)
	if !ok {
		return true
	}
	return VideoSpecAllowsChannel(s, channelType)
}

func VideoSpecAllowsChannel(s VideoModelSpec, channelType int) bool {
	switch s.Payload {
	case "grok", "grok-edit":
		return channelType == constant.ChannelTypeGrokBuild
	case "seedance":
		if s.Pricing.Mode == "tokens" {
			return channelType == constant.ChannelTypeDoubaoVideo
		}
		return channelType == constant.ChannelTypeOpenAI
	case PayloadTokenHubKling:
		// Without this gate the model cannot be selected on any channel, because
		// discovery and the distributor both enforce the protocol/channel pair.
		return channelType == constant.ChannelTypeTencent
	case PayloadFalH3:
		return channelType == constant.ChannelTypeFal
	case PayloadHiggsfieldMagi2:
		return channelType == constant.ChannelTypeHiggsfield
	case PayloadSandAIMagi2:
		return channelType == constant.ChannelTypeSandAI || channelType == constant.ChannelTypeTencent
	case PayloadKlingV4:
		return channelType == constant.ChannelTypeKlingV4 || channelType == constant.ChannelTypeTencent
	case PayloadVODPixVerse:
		return channelType == constant.ChannelTypeTencent
	case PayloadVODVegaLite:
		return channelType == constant.ChannelTypeTencent
	case PayloadTokenHubPrevis:
		return channelType == constant.ChannelTypeTencent
	}
	return false
}

// IsTokenHubPrevisModel reports whether any supplied model name targets TokenHub WAND-Vega-Previs.
func IsTokenHubPrevisModel(group string, names ...string) bool {
	for _, raw := range names {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if _, ok := TokenHubPrevisPricingFor(m); ok || strings.HasPrefix(strings.ToLower(m), "wand-vega-previs-") {
			return true
		}
		if group != "" {
			if spec, ok := ResolveVideoCapability(m, group); ok && spec.Payload == PayloadTokenHubPrevis {
				return true
			}
		}
		if spec, ok := ConfiguredVideoModel(m); ok && spec.Payload == PayloadTokenHubPrevis {
			return true
		}
	}
	return false
}

// IsTokenHubPrevisRoute reports whether a request or task targets TokenHub's
// native WAND Previs API on ChannelTypeTencent (excluding TC3 "vod|" keys).
func IsTokenHubPrevisRoute(channelType int, apiKey, group string, names ...string) bool {
	if channelType != constant.ChannelTypeTencent || strings.HasPrefix(strings.TrimSpace(apiKey), "vod|") {
		return false
	}
	return IsTokenHubPrevisModel(group, names...)
}

// IsTokenHubMagiModel reports whether any supplied model name targets MAGI-2
// (either by canonical name / custom-model-magi-* prefix or by a configured
// catalog entry using PayloadSandAIMagi2).
func IsTokenHubMagiModel(group string, names ...string) bool {
	for _, raw := range names {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if common.IsTokenHubMagiModel(m) {
			return true
		}
		if group != "" {
			if spec, ok := ResolveVideoCapability(m, group); ok && spec.Payload == PayloadSandAIMagi2 {
				return true
			}
		}
		if spec, ok := ConfiguredVideoModel(m); ok && spec.Payload == PayloadSandAIMagi2 {
			return true
		}
	}
	return false
}

// IsTokenHubMagiRoute reports whether a request or task targets TokenHub's
// native MAGI-2 video API on ChannelTypeTencent (excluding TC3 "vod|" keys).
func IsTokenHubMagiRoute(channelType int, apiKey, group string, names ...string) bool {
	if channelType != constant.ChannelTypeTencent || strings.HasPrefix(strings.TrimSpace(apiKey), "vod|") {
		return false
	}
	return IsTokenHubMagiModel(group, names...)
}

// IsVODMagiRoute reports whether a request or task targets Tencent Cloud VOD's
// native MAGI-2 CreateAigcVideoTask API on ChannelTypeTencent with a "vod|" key.
func IsVODMagiRoute(channelType int, apiKey, group string, names ...string) bool {
	if channelType != constant.ChannelTypeTencent || !strings.HasPrefix(strings.TrimSpace(apiKey), "vod|") {
		return false
	}
	return common.IsVODMagiUpstreamModel(names...) || IsTokenHubMagiModel(group, names...)
}

const Seedance20FastModel = "seedance-2.0-fast"

// IsKlingV4CatalogModel reports whether any supplied model name targets Kling 4.0
// or 4.0 Flash (either by canonical constant or a catalog entry using PayloadKlingV4).
func IsKlingV4CatalogModel(group string, names ...string) bool {
	for _, raw := range names {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if constant.IsKlingV4VideoModel(m) || common.IsVODKlingUpstreamModel(m) {
			return true
		}
		if group != "" {
			if spec, ok := ResolveVideoCapability(m, group); ok && IsKlingV4Payload(spec.Payload) {
				return true
			}
		}
		if spec, ok := ConfiguredVideoModel(m); ok && IsKlingV4Payload(spec.Payload) {
			return true
		}
	}
	return false
}

// IsVODPixVerseRoute reports whether a request or task targets Tencent Cloud VOD's
// native PixVerse CreateAigcVideoTask API on ChannelTypeTencent with a "vod|" key.
func IsVODPixVerseCatalogModel(group string, names ...string) bool {
	for _, raw := range names {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if constant.IsPixVerseV7Model(m) || common.IsVODPixVerseUpstreamModel(m) {
			return true
		}
		if group != "" {
			if spec, ok := ResolveVideoCapability(m, group); ok && IsVODPixVersePayload(spec.Payload) {
				return true
			}
		}
		if spec, ok := ConfiguredVideoModel(m); ok && IsVODPixVersePayload(spec.Payload) {
			return true
		}
	}
	return false
}

func IsVODPixVerseRoute(channelType int, apiKey, group string, names ...string) bool {
	if channelType != constant.ChannelTypeTencent || !strings.HasPrefix(strings.TrimSpace(apiKey), "vod|") {
		return false
	}
	return common.IsVODPixVerseUpstreamModel(names...) || IsVODPixVerseCatalogModel(group, names...)
}

// IsVODKlingRoute reports whether a request or task targets Tencent Cloud VOD's
// native Kling 4.x CreateAigcVideoTask API on ChannelTypeTencent with a "vod|" key.
func IsVODKlingRoute(channelType int, apiKey, group string, names ...string) bool {
	if channelType != constant.ChannelTypeTencent || !strings.HasPrefix(strings.TrimSpace(apiKey), "vod|") {
		return false
	}
	return common.IsVODKlingUpstreamModel(names...) || IsKlingV4CatalogModel(group, names...)
}

// Capability defaults are shared by the legacy catalog and enterprise pricing.
// They must not disappear when the independent WorkBuddy pricebook is empty.
func seedance20TokenVideoSpec(id, label string) VideoModelSpec {
	s := VideoTemplate("seedance")
	s.ID = id
	s.Label = label
	s.Resolutions = []string{"480p", "720p"}
	s.Ratios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "adaptive"}
	s.Seconds = &VideoSeconds{Min: 4, Max: 15, Default: 4, Auto: true}
	s.Images = VideoReferenceLimits{Max: 9, MaxBytes: 30 * 1024 * 1024}
	s.Videos = VideoReferenceLimits{Max: 3, MaxBytes: 200 * 1024 * 1024, MaxTotalSeconds: 15}
	// WhatsToken Mini accepts reference_audio items; TokenBox only forwards image_url/video_url.
	s.Audios = VideoReferenceLimits{Max: 3, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 15}
	s.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	s.Unsupported = []string{"seed", "camera_fixed", "frames"}
	s.WebSearch = true
	s.Pricing = VideoPricing{Mode: "tokens", Rates: map[string]VideoRate{}}
	return s
}

func seedanceFastVideoSpec() VideoModelSpec {
	return seedance20TokenVideoSpec(Seedance20FastModel, "Seedance 2.0 Fast")
}

func seedanceMiniVideoSpec() VideoModelSpec {
	return seedance20TokenVideoSpec(WhatsTokenSeedanceMiniModel, "Seedance 2.0 Mini")
}
