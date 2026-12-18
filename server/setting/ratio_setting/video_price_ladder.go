package ratio_setting

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

const (
	VideoPriceLadderOptionKey = "VideoPriceLadder"
	DomesticGrokVideoGroup    = "grok"
	GrokVideoModel            = "grok-imagine-video"
	GrokVideo15Model          = "grok-imagine-video-1.5"
)

// VideoPriceLadder is the exact domestic customer price for one generated
// video second at each supported resolution. ReferenceImageCNY is charged once
// per input/reference image. ReferenceVideoCNY is charged for every measured
// input-video second used by edit/extend modes.
type VideoPriceLadder struct {
	Price480pCNY      float64 `json:"480p_cny"`
	Price720pCNY      float64 `json:"720p_cny"`
	Price1080pCNY     float64 `json:"1080p_cny"`
	ReferenceImageCNY float64 `json:"reference_image_cny"`
	ReferenceVideoCNY float64 `json:"reference_video_cny,omitempty"`
}

var defaultVideoPriceLadder = map[string]VideoPriceLadder{
	GrokVideoModel: {
		Price480pCNY:      0.30,
		Price720pCNY:      0.42,
		Price1080pCNY:     0.42,
		ReferenceImageCNY: 0.012,
		ReferenceVideoCNY: 0.06,
	},
	GrokVideo15Model: {
		Price480pCNY:      0.48,
		Price720pCNY:      0.84,
		Price1080pCNY:     1.50,
		ReferenceImageCNY: 0.06,
	},
}

var videoPriceLadder = types.NewRWMap[string, VideoPriceLadder]()

func init() {
	videoPriceLadder.AddAll(defaultVideoPriceLadder)
}

func validateVideoPrice(model string, price VideoPriceLadder) error {
	if model == "" || model != strings.TrimSpace(model) {
		return fmt.Errorf("video price model names must be non-empty without surrounding whitespace: %q", model)
	}
	values := map[string]float64{
		"480p_cny":  price.Price480pCNY,
		"720p_cny":  price.Price720pCNY,
		"1080p_cny": price.Price1080pCNY,
	}
	for field, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > 1000 {
			return fmt.Errorf("video price %s.%s must be finite and in (0, 1000]", model, field)
		}
	}
	if price.Price720pCNY < price.Price480pCNY || price.Price1080pCNY < price.Price720pCNY {
		return fmt.Errorf("video price %s must be monotonic: 480p <= 720p <= 1080p", model)
	}
	if math.IsNaN(price.ReferenceImageCNY) || math.IsInf(price.ReferenceImageCNY, 0) || price.ReferenceImageCNY < 0 || price.ReferenceImageCNY > 1000 {
		return fmt.Errorf("video price %s.reference_image_cny must be finite and in [0, 1000]", model)
	}
	if math.IsNaN(price.ReferenceVideoCNY) || math.IsInf(price.ReferenceVideoCNY, 0) || price.ReferenceVideoCNY < 0 || price.ReferenceVideoCNY > 1000 {
		return fmt.Errorf("video price %s.reference_video_cny must be finite and in [0, 1000]", model)
	}
	return nil
}

func ParseVideoPriceLadder(jsonStr string) (map[string]VideoPriceLadder, error) {
	parsed := make(map[string]VideoPriceLadder)
	if err := common.UnmarshalJsonStr(jsonStr, &parsed); err != nil {
		return nil, fmt.Errorf("video price ladder must be a JSON object: %w", err)
	}
	if parsed == nil || len(parsed) == 0 {
		return nil, fmt.Errorf("video price ladder must contain at least one model")
	}
	if _, ok := parsed[GrokVideo15Model]; !ok {
		return nil, fmt.Errorf("video price ladder must contain %s", GrokVideo15Model)
	}
	// Existing installations predate video editing and only store the 1.5
	// generation ladder. Add the approved Grok edit ladder during parsing so a
	// deploy cannot expose the route without an input-video price.
	if _, ok := parsed[GrokVideoModel]; !ok {
		parsed[GrokVideoModel] = defaultVideoPriceLadder[GrokVideoModel]
	}
	for model, price := range parsed {
		if err := validateVideoPrice(model, price); err != nil {
			return nil, err
		}
	}
	return parsed, nil
}

func UpdateVideoPriceLadderByJSONString(jsonStr string) error {
	parsed, err := ParseVideoPriceLadder(jsonStr)
	if err != nil {
		return err
	}
	canonical, err := common.Marshal(parsed)
	if err != nil {
		return err
	}
	return videoPriceLadder.UnmarshalJSON(canonical)
}

func VideoPriceLadder2JSONString() string {
	return videoPriceLadder.MarshalJSONString()
}

func GetVideoPriceLadderCopy() map[string]VideoPriceLadder {
	return videoPriceLadder.ReadAll()
}

func VideoPriceLadderVersion() string {
	return VideoPriceLadderVersionForJSON(VideoPriceLadder2JSONString())
}

func VideoPriceLadderVersionForJSON(raw string) string {
	parsed, err := ParseVideoPriceLadder(raw)
	if err != nil {
		return ""
	}
	canonical, err := common.Marshal(parsed)
	if err != nil {
		return ""
	}
	hash := sha256.Sum256(canonical)
	return "sha256:" + hex.EncodeToString(hash[:])
}

func ResolveVideoPriceLadder(model string) (VideoPriceLadder, bool) {
	if spec, ok := ConfiguredVideoModel(model); ok && spec.Pricing.Mode == "seconds" {
		p := spec.Pricing
		return VideoPriceLadder{Price480pCNY: p.Rates["480p"].Output, Price720pCNY: p.Rates["720p"].Output, Price1080pCNY: p.Rates["1080p"].Output, ReferenceImageCNY: p.ReferenceImage, ReferenceVideoCNY: p.Rates["720p"].Input}, true
	}

	return videoPriceLadder.Get(model)
}

func VideoResolutionPriceCNY(price VideoPriceLadder, resolution string) float64 {
	switch strings.ToLower(strings.TrimSpace(resolution)) {
	case "720p":
		return price.Price720pCNY
	case "1080p":
		return price.Price1080pCNY
	default:
		return price.Price480pCNY
	}
}

func UsesDomesticVideoPriceLadder(group string) bool {
	return group == DomesticGrokVideoGroup || IsCNYPricebookGroup(group)
}

// VideoUSDShape describes how a USD video pricebook entry scales: the saved
// per_request_usd is the 480p per-second price, and every other billable unit
// is a fixed multiple of it taken from the xAI list price ratios.
type VideoUSDShape struct {
	ResolutionMultipliers map[string]float64 `json:"resolution_multipliers"`
	HDRMultipliers        map[string]float64 `json:"hdr_multipliers,omitempty"`
	InputImageRatio       float64            `json:"input_image_ratio"`
	InputVideoSecondRatio float64            `json:"input_video_second_ratio"`
}

var videoUSDShapes = map[string]VideoUSDShape{
	Wan3VideoModel:      {ResolutionMultipliers: map[string]float64{"480p": 1, "720p": 2, "1080p": 4}},
	Wan3VideoPrimeModel: {ResolutionMultipliers: map[string]float64{"480p": 1, "720p": 2, "1080p": 4}},
	HappyWanVideoModel:  {ResolutionMultipliers: map[string]float64{"480p": 1, "720p": 2, "1080p": 4}},
	HappyWanVideoPrimeModel: {
		ResolutionMultipliers: map[string]float64{
			"480p":  1,
			"720p":  2,
			"1080p": 4,
			"4k":    HappyWanPrime4KResolutionRatio,
		},
		HDRMultipliers: map[string]float64{
			"4k": HappyWanPrime4KHDRSurchargeRatio,
		},
		InputVideoSecondRatio: HappyWanPrimeInputVideoRatio,
	},
	// xAI list: 480p $0.08/s, 720p $0.14/s, 1080p $0.25/s, image input $0.01, video input $0.01/s.
	GrokVideo15Model: {
		ResolutionMultipliers: map[string]float64{"480p": 1, "720p": 1.75, "1080p": 3.125},
		InputImageRatio:       0.125,
		InputVideoSecondRatio: 0.125,
	},
	// xAI list: 480p $0.05/s, 720p $0.07/s, image input $0.002, video input $0.01/s.
	GrokVideoModel: {
		ResolutionMultipliers: map[string]float64{"480p": 1, "720p": 1.4, "1080p": 3.125},
		InputImageRatio:       0.04,
		InputVideoSecondRatio: 0.2,
	},
}

func ResolveVideoUSDShape(model string) (VideoUSDShape, bool) {
	shape, ok := videoUSDShapes[model]
	return shape, ok
}

func IsUSDVideoModel(model string) bool {
	_, ok := videoUSDShapes[model]
	return ok
}
