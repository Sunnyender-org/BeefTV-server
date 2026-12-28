package ratio_setting

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

const (
	WorkBuddyCNYPricebookOptionKey = "WorkBuddyCNYPricebook"
	WorkBuddyCNYPricebookID        = "workbuddy_cny_v1"
	WorkBuddyCNYPricebookGroup     = "workbuddy"
)

// WorkBuddyCNYModelPrice is the authoritative customer sell price for one
// WorkBuddy-managed model. Values are CNY per 1M tokens.
type WorkBuddyCNYModelPrice struct {
	InputCNY      float64  `json:"input_cny"`
	OutputCNY     float64  `json:"output_cny"`
	AudioInputCNY *float64 `json:"audio_input_cny,omitempty"`
	CacheReadCNY  *float64 `json:"cache_read_cny,omitempty"`
	CacheWriteCNY *float64 `json:"cache_write_cny,omitempty"`
	FixedCNY      *float64 `json:"fixed_cny,omitempty"`
}

type WorkBuddyCNYResolvedPrice struct {
	ModelPrice           float64
	UsePrice             bool
	ModelRatio           float64
	CompletionRatio      float64
	CacheRatio           float64
	CacheCreationRatio   float64
	ImageRatio           float64
	AudioRatio           float64
	AudioCompletionRatio float64
}

var workBuddyCNYPricebook = types.NewRWMap[string, WorkBuddyCNYModelPrice]()

// Source group each managed model must be served from. SourceGroupSelf means "the CNY pricebook group itself":
// the channel only has to carry the CNY group the request is using. Seedance routes also require their supplier source group on the carrying channel.
const SourceGroupSelf = ""

var workBuddyCurrentRouteGroups = map[string]string{
	"dola-seedream-5-5-261028":       SourceGroupSelf,
	"dola-seedream-5-0-pro-260628":   SourceGroupSelf,
	"dola-seedream-5-0-flash-260915": SourceGroupSelf,
	"seedream-5-0-260128":            SourceGroupSelf,
	"seedream-5-0-lite-260128":       SourceGroupSelf,
	"seedream-4-5-251128":            SourceGroupSelf,
	"seedream-4-0-250828":            SourceGroupSelf,
	constant.MidjourneyV82Model:      SourceGroupSelf,
	Wan3VideoModel:                   "wan",
	Wan3VideoPrimeModel:              "wan",
	HappyWanVideoModel:               "wan",
	HappyWanVideoPrimeModel:          "wan",
	"tencent-og-image2":              SourceGroupSelf,
	"tencent-og-image2.5-flare":      SourceGroupSelf,
	"tencent-og-image2.5-sunburst":   SourceGroupSelf,
	"tencent-og-image2.6-flare":      SourceGroupSelf,
	"tencent-og-image2.6-sunburst":   SourceGroupSelf,
	"claude-sonnet-5":                SourceGroupSelf,
	"claude-opus-5":                  SourceGroupSelf,
	"claude-fable-5":                 SourceGroupSelf,
	"gpt-5.6-terra":                  SourceGroupSelf,
	"gpt-5.6-sol":                    SourceGroupSelf,
	"gpt-image-2":                    SourceGroupSelf,
	"gpt-image-2.5-sunburst":         SourceGroupSelf,
	"gpt-image-2.5-flare":            SourceGroupSelf,
	"gpt-image-2.6-sunburst":         SourceGroupSelf,
	"gpt-image-2.6-flare":            SourceGroupSelf,
	"gpt-image-2-firefly":            SourceGroupSelf,
	"nano-banana-2":                  SourceGroupSelf,
	constant.NanoBanana3Model:        SourceGroupSelf,
	"nano-banana-pro":                SourceGroupSelf,
	"remove-bg":                      SourceGroupSelf,
	"aurora-upscaler-creative":       SourceGroupSelf,
	"aurora-upscaler-precise":        SourceGroupSelf,
	"grok-4.6":                       SourceGroupSelf,
	"grok-4.7":                       SourceGroupSelf,
	"grok-4.7-build-fast":            SourceGroupSelf,
	"grok-imagine-video":             SourceGroupSelf,
	"grok-imagine-video-1.5":         SourceGroupSelf,
	TokenBoxVideoModel:               TokenBoxVideoGroup,
	WhatsTokenSeedanceMiniModel:      "seedance",
}

var workBuddyLegacyRouteGroups = map[string]string{
	"gpt-5.5":  SourceGroupSelf,
	"grok-4.5": SourceGroupSelf,
}

// resolveSourceGroup turns SourceGroupSelf into the current CNY provision group so callers keep seeing a concrete name.
func resolveSourceGroup(group string) string {
	if group == SourceGroupSelf {
		return CNYProvisionGroup()
	}
	return group
}

// IsSelfSourcedRoute reports whether the model is served from the CNY pricebook group itself (any bound CNY group counts).
func IsSelfSourcedRoute(model string) bool {
	if s, ok := ConfiguredVideoModel(model); ok {
		return s.SourceGroup == SourceGroupSelf
	}
	if group, ok := workBuddyCurrentRouteGroups[model]; ok {
		return group == SourceGroupSelf
	}
	group, ok := workBuddyLegacyRouteGroups[model]
	return ok && group == SourceGroupSelf
}

func GetWorkBuddyCurrentRouteGroups() map[string]string {
	copy := make(map[string]string, len(workBuddyCurrentRouteGroups))
	for model, group := range workBuddyCurrentRouteGroups {
		copy[model] = resolveSourceGroup(group)
	}
	for id, s := range videoCatalog.ReadAll() {
		copy[id] = resolveSourceGroup(s.SourceGroup)
	}
	return copy
}

func WorkBuddyRequiredSourceGroup(model string) (string, bool) {
	if s, ok := ConfiguredVideoModel(model); ok {
		return resolveSourceGroup(s.SourceGroup), true
	}
	if group, ok := workBuddyCurrentRouteGroups[model]; ok {
		return resolveSourceGroup(group), true
	}
	group, ok := workBuddyLegacyRouteGroups[model]
	return resolveSourceGroup(group), ok
}

func WorkBuddyRouteAllowsChannel(usingGroup string, model string, channelGroups []string) bool {
	if !IsCNYPricebookGroup(usingGroup) {
		return true
	}
	required, ok := WorkBuddyRequiredSourceGroup(model)
	if !ok {
		return false
	}
	selfSourced := IsSelfSourcedRoute(model)
	hasUsingGroup := false
	hasSourceGroup := false
	for _, group := range channelGroups {
		group = strings.TrimSpace(group)
		if group == usingGroup {
			hasUsingGroup = true
		}
		if group == required {
			hasSourceGroup = true
		}
	}
	return hasUsingGroup && (selfSourced || hasSourceGroup)
}

func validateWorkBuddyCNYModelPrice(model string, price WorkBuddyCNYModelPrice) error {
	if model == "" || model != strings.TrimSpace(model) {
		return fmt.Errorf("WorkBuddy pricebook model names must be non-empty without surrounding whitespace: %q", model)
	}
	if price.FixedCNY != nil {
		if math.IsNaN(*price.FixedCNY) || math.IsInf(*price.FixedCNY, 0) || *price.FixedCNY <= 0 {
			return fmt.Errorf("WorkBuddy price %s.fixed_cny must be finite and greater than zero", model)
		}
		if price.InputCNY != 0 || price.OutputCNY != 0 || price.AudioInputCNY != nil {
			return fmt.Errorf("WorkBuddy fixed price %s cannot also set token prices", model)
		}
		return nil
	}
	if math.IsNaN(price.InputCNY) || math.IsInf(price.InputCNY, 0) || price.InputCNY <= 0 {
		return fmt.Errorf("WorkBuddy price %s.input_cny must be finite and greater than zero", model)
	}
	if math.IsNaN(price.OutputCNY) || math.IsInf(price.OutputCNY, 0) || price.OutputCNY < 0 {
		return fmt.Errorf("WorkBuddy price %s.output_cny must be finite and non-negative", model)
	}
	if price.AudioInputCNY != nil && (math.IsNaN(*price.AudioInputCNY) || math.IsInf(*price.AudioInputCNY, 0) || *price.AudioInputCNY <= 0) {
		return fmt.Errorf("WorkBuddy price %s.audio_input_cny must be finite and greater than zero", model)
	}
	for field, value := range map[string]*float64{
		"cache_read_cny":  price.CacheReadCNY,
		"cache_write_cny": price.CacheWriteCNY,
	} {
		if value != nil && (math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0) {
			return fmt.Errorf("WorkBuddy price %s.%s must be finite and non-negative", model, field)
		}
	}
	if price.CacheReadCNY == nil || price.CacheWriteCNY == nil {
		return fmt.Errorf("WorkBuddy price %s must explicitly set cache_read_cny and cache_write_cny (zero is allowed)", model)
	}
	return nil
}

func ParseWorkBuddyCNYPricebook(jsonStr string) (map[string]WorkBuddyCNYModelPrice, error) {
	parsed := make(map[string]WorkBuddyCNYModelPrice)
	if err := common.UnmarshalJsonStr(jsonStr, &parsed); err != nil {
		return nil, fmt.Errorf("WorkBuddy CNY pricebook must be a JSON object: %w", err)
	}
	if parsed == nil {
		return nil, fmt.Errorf("WorkBuddy CNY pricebook must be a JSON object")
	}
	for model, price := range parsed {
		if err := validateWorkBuddyCNYModelPrice(model, price); err != nil {
			return nil, err
		}
	}
	return parsed, nil
}

func UpdateWorkBuddyCNYPricebookByJSONString(jsonStr string) error {
	if _, err := ParseWorkBuddyCNYPricebook(jsonStr); err != nil {
		return err
	}
	return workBuddyCNYPricebook.UnmarshalJSON([]byte(jsonStr))
}

func WorkBuddyCNYPricebook2JSONString() string {
	return workBuddyCNYPricebook.MarshalJSONString()
}

func GetWorkBuddyCNYPricebookCopy() map[string]WorkBuddyCNYModelPrice {
	return workBuddyCNYPricebook.ReadAll()
}

func WorkBuddyCNYPricebookEnabled() bool {
	return len(GetWorkBuddyCNYPricebookCopy()) > 0
}

func ResolveWorkBuddyCNYModelPrice(model string) (WorkBuddyCNYResolvedPrice, bool) {
	if model == constant.MidjourneyV82Model {
		if price, ok := workBuddyCNYPricebook.Get(model + "/standard/1K"); ok {
			return resolveCNYModelPrice(price), true
		}
	}
	price, ok := workBuddyCNYPricebook.Get(constant.ImageDefaultPriceKey(model))
	if !ok {
		return WorkBuddyCNYResolvedPrice{}, false
	}
	return resolveCNYModelPrice(price), true
}

func resolveCNYModelPrice(price WorkBuddyCNYModelPrice) WorkBuddyCNYResolvedPrice {
	if price.FixedCNY != nil {
		return WorkBuddyCNYResolvedPrice{ModelPrice: *price.FixedCNY, UsePrice: true}
	}
	resolved := WorkBuddyCNYResolvedPrice{
		ModelRatio:           price.InputCNY / 2,
		CompletionRatio:      price.OutputCNY / price.InputCNY,
		ImageRatio:           1,
		AudioRatio:           1,
		AudioCompletionRatio: price.OutputCNY / price.InputCNY,
	}
	if price.AudioInputCNY != nil {
		resolved.AudioRatio = *price.AudioInputCNY / price.InputCNY
	}
	if price.CacheReadCNY != nil {
		resolved.CacheRatio = *price.CacheReadCNY / price.InputCNY
	}
	if price.CacheWriteCNY != nil {
		resolved.CacheCreationRatio = *price.CacheWriteCNY / price.InputCNY
	}
	return resolved
}

func WorkBuddyCNYPricebookVersion() string {
	return WorkBuddyCNYPricebookVersionForJSON(WorkBuddyCNYPricebook2JSONString())
}

func WorkBuddyCNYPricebookVersionForJSON(raw string) string {
	parsed, err := ParseWorkBuddyCNYPricebook(raw)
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
