package ratio_setting

import (
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

const (
	// The public Seedance group: every channel in it is billed by the second
	// with TokenBox prices, so the TokenSpace per-token channel must live in a
	// different group.
	TokenBoxVideoGroup          = "seedance"
	TokenBoxVideoModel          = "doubao-seedance-2-0-260128" // #nosec G101 -- Public upstream model identifier, not a credential.
	TokenBoxVideoPriceOptionKey = "TokenBoxVideoPrice"
	// Upstream bills a reference-video task for at least this many input seconds.
	TokenBoxMinReferenceSeconds = 4
)

// Prices are exact customer CNY per second, independent of procurement and
// account/group discounts. Output* is the rate for tasks without a reference
// video. Input* is the upstream "with video input" rate: once a task carries a
// reference video, every second (generated plus measured input, rounded up per
// reference and floored at TokenBoxMinReferenceSeconds) is billed at it.
type TokenBoxVideoPrice struct {
	Output720p  float64 `json:"output_720p_cny"`
	Output1080p float64 `json:"output_1080p_cny"`
	Input720p   float64 `json:"input_720p_cny"`
	Input1080p  float64 `json:"input_1080p_cny"`
}

var tokenBoxVideoPrices = types.NewRWMap[string, TokenBoxVideoPrice]()

func init() {
	// Verified public upstream prices + 20%; the 0.9 procurement multiplier
	// and unverified negotiated discounts do not change the customer price.
	tokenBoxVideoPrices.Set(TokenBoxVideoModel, TokenBoxVideoPrice{1.188, 2.976, 0.36, 0.60})
}

func ParseTokenBoxVideoPrice(raw string) (map[string]TokenBoxVideoPrice, error) {
	var prices map[string]TokenBoxVideoPrice
	if err := common.UnmarshalJsonStr(raw, &prices); err != nil {
		return nil, err
	}
	if len(prices) == 0 {
		return nil, fmt.Errorf("TokenBox video pricing requires at least one model")
	}
	// The price table is the single list of models sold by the second: a model
	// is per-second priced if and only if it has an entry here.
	for model, p := range prices {
		if strings.TrimSpace(model) == "" || strings.TrimSpace(model) != model {
			return nil, fmt.Errorf("TokenBox video pricing has an empty or whitespace-padded model name")
		}
		for _, v := range []float64{p.Output720p, p.Output1080p, p.Input720p, p.Input1080p} {
			if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 1000 {
				return nil, fmt.Errorf("TokenBox video prices for %s must be finite and in (0,1000]", model)
			}
		}
	}
	return prices, nil
}

func UpdateTokenBoxVideoPrice(raw string) error {
	if _, err := ParseTokenBoxVideoPrice(raw); err != nil {
		return err
	}
	return tokenBoxVideoPrices.UnmarshalJSON([]byte(raw))
}

func TokenBoxVideoPriceJSON() string { return tokenBoxVideoPrices.MarshalJSONString() }

// IsTokenBoxVideoRoute reports whether a request is billed by TokenBox
// per-second pricing. That is the dedicated TokenBox group, or the WorkBuddy
// CNY group when the managed route for the model sources from TokenBox, so a
// WorkBuddy request can only ever reach a TokenBox channel with TokenBox prices.
func IsTokenBoxVideoRoute(usingGroup, model string) bool {
	if s, ok := ResolveVideoModel(model, usingGroup); ok {
		return s.Payload == "seedance" && s.Pricing.Mode == "combined_seconds"
	}
	// The shared seedance group also carries WhatsToken Mini, which settles
	// actual video tokens rather than TokenBox seconds.
	if model == WhatsTokenSeedanceMiniModel {
		return false
	}
	if usingGroup == TokenBoxVideoGroup {
		return true
	}
	if !IsCNYPricebookGroup(usingGroup) {
		return false
	}
	source, ok := WorkBuddyRequiredSourceGroup(model)
	return ok && source == TokenBoxVideoGroup
}

func ResolveTokenBoxVideoPrice(model, group string) (TokenBoxVideoPrice, bool) {
	if !IsTokenBoxVideoRoute(group, model) {
		return TokenBoxVideoPrice{}, false
	}
	if s, ok := ResolveVideoModel(model, group); ok {
		p := s.Pricing
		return TokenBoxVideoPrice{p.Rates["720p"].Output, p.Rates["1080p"].Output, p.Rates["720p"].Input, p.Rates["1080p"].Input}, true
	}
	return tokenBoxVideoPrices.Get(model)
}

func (p TokenBoxVideoPrice) Cost(resolution string, outputSeconds, inputSeconds int) (float64, error) {
	if outputSeconds < 1 || outputSeconds > 15 || inputSeconds < 0 || inputSeconds > 15 {
		return 0, fmt.Errorf("video duration must be 1–15 seconds, total reference duration at most 15 seconds")
	}
	var outputRate, inputRate float64
	switch resolution {
	case "720p":
		outputRate, inputRate = p.Output720p, p.Input720p
	case "1080p":
		outputRate, inputRate = p.Output1080p, p.Input1080p
	default:
		return 0, fmt.Errorf("TokenBox supports priced resolutions 720p and 1080p only")
	}
	if inputSeconds == 0 {
		return float64(outputSeconds) * outputRate, nil
	}
	return float64(outputSeconds+max(inputSeconds, TokenBoxMinReferenceSeconds)) * inputRate, nil
}
