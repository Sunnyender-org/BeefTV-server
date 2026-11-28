package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

const (
	PublicPricingSnapshotSchemaVersion = "2026-08-28"
	PublicPricingSnapshotKind          = "beefapi.public_pricing_snapshot"
	PublicPricingCacheTTLSeconds       = 300
	publicDiscoverySiteOrigin          = "https://beefapi.com"
	publicPricingVersionPrefix         = "sha256:"
	publicPricingFallbackUSDCNY        = 6.7814
)

type PublicPricingCanonicalURLs struct {
	PricingJSON             string `json:"pricing_json"`
	PublicPricingAPI        string `json:"public_pricing_api"`
	AuthenticatedPricingAPI string `json:"authenticated_pricing_api"`
	Docs                    string `json:"docs"`
}

type PublicPricingCurrency struct {
	PrimaryCurrency         string   `json:"primary_currency"`
	PrimarySymbol           string   `json:"primary_symbol"`
	SecondaryCurrency       string   `json:"secondary_currency"`
	SecondarySymbol         string   `json:"secondary_symbol"`
	USDToCNY                float64  `json:"usd_to_cny"`
	BaseToPrimaryRate       float64  `json:"base_to_primary_rate"`
	PrimaryToUSD            float64  `json:"primary_to_usd"`
	USDExchangeRateSource   string   `json:"usd_exchange_rate_source"`
	USDExchangeRateLastSync int64    `json:"usd_exchange_rate_last_sync"`
	QuotaPerUSD             float64  `json:"quota_per_usd"`
	QuotaPerCNY             float64  `json:"quota_per_cny"`
	Notes                   []string `json:"notes"`
}

type PublicPricingFormula struct {
	QuotaTypeTokenRatio       int    `json:"quota_type_token_ratio"`
	QuotaTypeFixedPrice       int    `json:"quota_type_fixed_price"`
	TokenPriceUnit            string `json:"token_price_unit"`
	FixedPriceUnit            string `json:"fixed_price_unit"`
	RatioInputUSDFormula      string `json:"ratio_input_usd_formula"`
	RatioOutputUSDFormula     string `json:"ratio_output_usd_formula"`
	FixedPriceUSDFormula      string `json:"fixed_price_usd_formula"`
	CNYConversionFormula      string `json:"cny_conversion_formula"`
	QuotaConversionFormula    string `json:"quota_conversion_formula"`
	AuthenticatedFinalityNote string `json:"authenticated_finality_note"`
}

type PublicModelPriceEstimate struct {
	VideoSecondPrices *ratio_setting.TokenBoxVideoPrice `json:"video_second_prices,omitempty"`
	Group             string                            `json:"group"`
	GroupLabel        string                            `json:"group_label,omitempty"`
	GroupRatio        float64                           `json:"group_ratio"`
	BillingMode       string                            `json:"billing_mode"`
	Unit              string                            `json:"unit"`
	InputCNY          *float64                          `json:"input_cny,omitempty"`
	InputUSD          *float64                          `json:"input_usd,omitempty"`
	OutputCNY         *float64                          `json:"output_cny,omitempty"`
	OutputUSD         *float64                          `json:"output_usd,omitempty"`
	CacheReadCNY      *float64                          `json:"cache_read_cny,omitempty"`
	CacheReadUSD      *float64                          `json:"cache_read_usd,omitempty"`
	CacheWriteCNY     *float64                          `json:"cache_write_cny,omitempty"`
	CacheWriteUSD     *float64                          `json:"cache_write_usd,omitempty"`
	ImageInputCNY     *float64                          `json:"image_input_cny,omitempty"`
	ImageInputUSD     *float64                          `json:"image_input_usd,omitempty"`
	AudioInputCNY     *float64                          `json:"audio_input_cny,omitempty"`
	AudioInputUSD     *float64                          `json:"audio_input_usd,omitempty"`
	AudioOutputCNY    *float64                          `json:"audio_output_cny,omitempty"`
	AudioOutputUSD    *float64                          `json:"audio_output_usd,omitempty"`
	FixedPriceCNY     *float64                          `json:"fixed_price_cny,omitempty"`
	FixedPriceUSD     *float64                          `json:"fixed_price_usd,omitempty"`
	Formula           string                            `json:"formula"`
}

type PublicVideoPriceLadder struct {
	Currency                    string  `json:"currency"`
	Unit                        string  `json:"unit"`
	Price480pCNY                float64 `json:"480p_cny"`
	Price720pCNY                float64 `json:"720p_cny"`
	Price1080pCNY               float64 `json:"1080p_cny"`
	ReferenceImageCNY           float64 `json:"reference_image_cny"`
	ReferenceVideoCNY           float64 `json:"reference_video_cny,omitempty"`
	MaxDurationSeconds          int     `json:"max_duration_seconds"`
	MaxReferenceDurationSeconds float64 `json:"max_reference_duration_seconds"`
}

type PublicPricingModel struct {
	ModelName              string                                    `json:"model_name"`
	Description            string                                    `json:"description,omitempty"`
	Icon                   string                                    `json:"icon,omitempty"`
	Tags                   string                                    `json:"tags,omitempty"`
	VendorID               int                                       `json:"vendor_id,omitempty"`
	QuotaType              int                                       `json:"quota_type"`
	QuotaTypeLabel         string                                    `json:"quota_type_label"`
	ModelRatio             float64                                   `json:"model_ratio,omitempty"`
	ModelPriceUSD          float64                                   `json:"model_price_usd,omitempty"`
	CompletionRatio        float64                                   `json:"completion_ratio,omitempty"`
	CacheRatio             *float64                                  `json:"cache_ratio,omitempty"`
	CreateCacheRatio       *float64                                  `json:"create_cache_ratio,omitempty"`
	ImageRatio             *float64                                  `json:"image_ratio,omitempty"`
	AudioRatio             *float64                                  `json:"audio_ratio,omitempty"`
	AudioCompletionRatio   *float64                                  `json:"audio_completion_ratio,omitempty"`
	EnableGroups           []string                                  `json:"enable_groups"`
	SupportedEndpointTypes []constant.EndpointType                   `json:"supported_endpoint_types"`
	PriceEstimates         []PublicModelPriceEstimate                `json:"price_estimates"`
	VideoPriceLadder       *PublicVideoPriceLadder                   `json:"video_price_ladder,omitempty"`
	VideoTokenPriceTiers   []ratio_setting.SeedancePriceTier         `json:"video_token_price_tiers,omitempty"`
	GroupVideoTokenPrices  map[string][]ratio_setting.VideoTokenRate `json:"group_video_token_prices,omitempty"`
	// LongContextTier multiplies the price_estimates above once a request's
	// input context exceeds threshold_tokens; the estimates stay the base tier.
	LongContextTier *ratio_setting.LongContextPriceTier `json:"long_context_tier,omitempty"`
}

type PublicPricingSnapshot struct {
	SchemaVersion       string                              `json:"schema_version"`
	Kind                string                              `json:"kind"`
	GeneratedAt         string                              `json:"generated_at"`
	PricingVersion      string                              `json:"pricing_version"`
	CacheTTLSeconds     int                                 `json:"cache_ttl_seconds"`
	CurrencyNote        string                              `json:"currency_note"`
	Currency            PublicPricingCurrency               `json:"currency"`
	PricingFormula      PublicPricingFormula                `json:"pricing_formula"`
	CanonicalURLs       PublicPricingCanonicalURLs          `json:"canonical_urls"`
	PublicGroups        map[string]string                   `json:"public_groups"`
	GroupRatio          map[string]float64                  `json:"group_ratio"`
	Models              []PublicPricingModel                `json:"models"`
	Vendors             []model.PricingVendor               `json:"vendors"`
	SupportedEndpoint   map[string]common.EndpointInfo      `json:"supported_endpoint"`
	OfficialModelPrices map[string]model.OfficialModelPrice `json:"official_model_prices"`
	Disclaimer          string                              `json:"disclaimer"`
}

type PublicAiPluginAPI struct {
	Type                string `json:"type"`
	URL                 string `json:"url"`
	IsUserAuthenticated bool   `json:"is_user_authenticated"`
}

type PublicAiPluginManifest struct {
	SchemaVersion       string            `json:"schema_version"`
	NameForHuman        string            `json:"name_for_human"`
	NameForModel        string            `json:"name_for_model"`
	DescriptionForHuman string            `json:"description_for_human"`
	DescriptionForModel string            `json:"description_for_model"`
	Auth                map[string]string `json:"auth"`
	API                 PublicAiPluginAPI `json:"api"`
	LogoURL             string            `json:"logo_url"`
	ContactEmail        string            `json:"contact_email"`
	LegalInfoURL        string            `json:"legal_info_url"`
	PricingJSON         string            `json:"pricing_json"`
	LlmsTxt             string            `json:"llms_txt"`
}

var publicPricingSnapshotBuilder = BuildPublicPricingSnapshot

type publicPricingSnapshotSource struct {
	Now                 time.Time
	Pricing             []model.Pricing
	Vendors             []model.PricingVendor
	SupportedEndpoint   map[string]common.EndpointInfo
	OfficialModelPrices map[string]model.OfficialModelPrice
	PublicGroups        map[string]string
	GroupRatio          map[string]float64
	PricingVersion      string
}

func publicURL(path string) string {
	return publicDiscoveryOrigin() + path
}

func publicDiscoveryOrigin() string {
	if origin := strings.TrimSpace(os.Getenv("PUBLIC_DISCOVERY_SITE_ORIGIN")); origin != "" {
		return strings.TrimRight(origin, "/")
	}
	if origin := strings.TrimSpace(system_setting.ServerAddress); origin != "" {
		return strings.TrimRight(origin, "/")
	}
	return publicDiscoverySiteOrigin
}

func publicPricingRound(value float64) float64 {
	return math.Round(value*1_000_000) / 1_000_000
}

func publicPricingFloatPtr(value float64) *float64 {
	rounded := publicPricingRound(value)
	return &rounded
}

func publicPricingUSDCNYRate() float64 {
	if operation_setting.USDExchangeRate > 0 {
		return operation_setting.USDExchangeRate
	}
	return publicPricingFallbackUSDCNY
}

func buildPublicPricingCurrency() PublicPricingCurrency {
	usdToCNY := publicPricingUSDCNYRate()
	generalSetting := operation_setting.GetGeneralSetting()
	baseToPrimaryRate := operation_setting.GetUsdToCurrencyRate(usdToCNY)
	if baseToPrimaryRate <= 0 {
		baseToPrimaryRate = 1
	}

	switch operation_setting.GetQuotaDisplayType() {
	case operation_setting.QuotaDisplayTypeCNY:
		baseToPrimaryRate = usdToCNY
	case operation_setting.QuotaDisplayTypeUSD:
		baseToPrimaryRate = usdToCNY
	case operation_setting.QuotaDisplayTypeCustom:
		if !publicPricingLooksCNY(generalSetting.CustomCurrencySymbol) {
			baseToPrimaryRate = usdToCNY
		}
	}

	primaryToUSD := 1.0
	if usdToCNY > 0 {
		primaryToUSD = 1 / usdToCNY
	}

	quotaPerCNY := 0.0
	if baseToPrimaryRate > 0 {
		quotaPerCNY = common.QuotaPerUnit / baseToPrimaryRate
	}

	return PublicPricingCurrency{
		PrimaryCurrency:         "CNY",
		PrimarySymbol:           "¥",
		SecondaryCurrency:       "USD",
		SecondarySymbol:         "$",
		USDToCNY:                publicPricingRound(usdToCNY),
		BaseToPrimaryRate:       publicPricingRound(baseToPrimaryRate),
		PrimaryToUSD:            publicPricingRound(primaryToUSD),
		USDExchangeRateSource:   "operation_setting.USDExchangeRate, auto-synced from Frankfurter USD/CNY when enabled",
		USDExchangeRateLastSync: operation_setting.USDExchangeRateLastSync,
		QuotaPerUSD:             publicPricingRound(common.QuotaPerUnit),
		QuotaPerCNY:             publicPricingRound(quotaPerCNY),
		Notes: []string{
			"Public BeefAPI prices use the same primary display currency and conversion rate as the public pricing page.",
			"USD equivalents are derived from the primary display amount and usd_to_cny when the primary currency is CNY.",
			"Internal quota accounting uses quota_per_usd; authenticated request logs remain final for a specific account.",
		},
	}
}

func publicPricingLooksCNY(symbol string) bool {
	switch strings.TrimSpace(symbol) {
	case "¥", "￥", "元", "CNY", "RMB":
		return true
	default:
		return false
	}
}

func buildPublicPricingFormula() PublicPricingFormula {
	return PublicPricingFormula{ // #nosec G101 -- Public formula strings mention token pricing units, not credentials.
		QuotaTypeTokenRatio:       0,
		QuotaTypeFixedPrice:       1,
		TokenPriceUnit:            "per_1m_tokens",
		FixedPriceUnit:            "per_request_or_task",
		RatioInputUSDFormula:      "input_usd_equivalent_per_1m_tokens = input_cny_per_1m_tokens * currency.primary_to_usd",
		RatioOutputUSDFormula:     "output_usd_equivalent_per_1m_tokens = output_cny_per_1m_tokens * currency.primary_to_usd",
		FixedPriceUSDFormula:      "fixed_price_usd_equivalent = fixed_price_cny * currency.primary_to_usd",
		CNYConversionFormula:      "input_cny_per_1m_tokens = model_ratio * 2 * group_ratio * currency.base_to_primary_rate",
		QuotaConversionFormula:    "quota = usd * currency.quota_per_usd",
		AuthenticatedFinalityNote: "Public formulas do not include private user-group overrides, request-specific tool surcharges, refunds, or account-specific discounts; authenticated logs are final.",
	}
}

func copyPublicGroupRatio(groupRatio map[string]float64, publicGroups map[string]string) map[string]float64 {
	filtered := make(map[string]float64)
	for group := range publicGroups {
		if ratio, ok := groupRatio[group]; ok {
			filtered[group] = ratio
			continue
		}
		filtered[group] = 1
	}
	return filtered
}

func publicGroupsForModel(item model.Pricing, publicGroups map[string]string) []string {
	if common.StringsContains(item.EnableGroup, "all") {
		groups := make([]string, 0, len(publicGroups))
		for group := range publicGroups {
			groups = append(groups, group)
		}
		sort.Strings(groups)
		if len(groups) == 0 {
			return []string{"all"}
		}
		return groups
	}

	groups := make([]string, 0, len(item.EnableGroup))
	for _, group := range item.EnableGroup {
		if _, ok := publicGroups[group]; ok {
			groups = append(groups, group)
		}
	}
	sort.Strings(groups)
	return groups
}

func publicEnableGroupsForModel(item model.Pricing, publicGroups map[string]string) []string {
	if common.StringsContains(item.EnableGroup, "all") {
		return []string{"all"}
	}
	return publicGroupsForModel(item, publicGroups)
}

func filterPublicPricingByGroups(pricing []model.Pricing, publicGroups map[string]string) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	filtered := make([]model.Pricing, 0, len(pricing))
	for _, item := range pricing {
		if common.StringsContains(item.EnableGroup, "all") {
			filtered = append(filtered, item)
			continue
		}
		for _, group := range item.EnableGroup {
			if _, ok := publicGroups[group]; ok {
				filtered = append(filtered, item)
				break
			}
		}
	}
	return filtered
}

func sortedPricingCopy(pricing []model.Pricing) []model.Pricing {
	copied := append([]model.Pricing(nil), pricing...)
	sort.SliceStable(copied, func(i, j int) bool {
		return copied[i].ModelName < copied[j].ModelName
	})
	return copied
}

func filteredSortedVendorsCopy(vendors []model.PricingVendor, pricing []PublicPricingModel) []model.PricingVendor {
	usedVendorIDs := make(map[int]bool)
	for _, item := range pricing {
		if item.VendorID != 0 {
			usedVendorIDs[item.VendorID] = true
		}
	}

	copied := make([]model.PricingVendor, 0, len(vendors))
	for _, vendor := range vendors {
		if usedVendorIDs[vendor.ID] {
			copied = append(copied, vendor)
		}
	}
	sort.SliceStable(copied, func(i, j int) bool {
		if copied[i].ID == copied[j].ID {
			return copied[i].Name < copied[j].Name
		}
		return copied[i].ID < copied[j].ID
	})
	return copied
}

func filterSupportedEndpointsForPublicModels(supported map[string]common.EndpointInfo, pricing []PublicPricingModel) map[string]common.EndpointInfo {
	if len(supported) == 0 {
		return supported
	}
	usedEndpointTypes := make(map[string]bool)
	for _, item := range pricing {
		for _, endpointType := range item.SupportedEndpointTypes {
			usedEndpointTypes[string(endpointType)] = true
		}
	}
	filtered := make(map[string]common.EndpointInfo)
	for endpointType, endpointInfo := range supported {
		if usedEndpointTypes[endpointType] {
			filtered[endpointType] = endpointInfo
		}
	}
	return filtered
}

func quotaTypeLabel(quotaType int) string {
	switch quotaType {
	case 0:
		return "token_ratio"
	case 1:
		return "fixed_price"
	default:
		return "unknown"
	}
}

func publicGroupRatio(group string, groupRatio map[string]float64) float64 {
	if group == "all" || group == "" {
		return 1
	}
	if ratio, ok := groupRatio[group]; ok {
		return ratio
	}
	return 1
}

func buildPublicPriceEstimates(item model.Pricing, publicGroups map[string]string, groupRatio map[string]float64, currency PublicPricingCurrency) []PublicModelPriceEstimate {
	groups := publicGroupsForModel(item, publicGroups)
	estimates := make([]PublicModelPriceEstimate, 0, len(groups))

	for _, group := range groups {
		ratio := publicGroupRatio(group, groupRatio)
		estimate := PublicModelPriceEstimate{
			Group:      group,
			GroupLabel: publicGroups[group],
			GroupRatio: publicPricingRound(ratio),
		}

		if len(item.GroupVideoTokenPrices[group]) > 0 {
			estimate.BillingMode = "video_tokens"
			estimate.Unit = "per_1m_video_tokens"
			estimate.GroupRatio = 1
			estimate.Formula = "video_cny = actual_video_tokens / 1000000 * group_video_token_prices[group][resolution][output_cny|input_cny]; configured CNY prices are final and do not multiply group or currency ratios"
			estimates = append(estimates, estimate)
			continue
		}
		if price, ok := item.GroupVideoSecondPrices[group]; ok {
			estimate.BillingMode = "video_seconds"
			estimate.Unit = "per_second"
			estimate.GroupRatio = 1
			estimate.VideoSecondPrices = &price
			estimate.Formula = "without reference video: CNY = output_seconds * output_resolution_price; with reference video: CNY = (output_seconds + max(4, sum(ceil(each_reference_video_seconds)))) * input_resolution_price; configured prices are final and do not multiply group ratios"
			estimates = append(estimates, estimate)
			continue
		}
		if item.QuotaType == 1 {
			fixedPrimary := item.ModelPrice * ratio * currency.BaseToPrimaryRate
			imageCount := dto.DefaultImageCount(item.ModelName)
			fixedPrimary *= float64(imageCount)
			estimate.BillingMode = "fixed_price"
			estimate.Unit = "per_request_or_task"
			estimate.FixedPriceCNY = publicPricingFloatPtr(fixedPrimary)
			estimate.FixedPriceUSD = publicPricingFloatPtr(fixedPrimary * currency.PrimaryToUSD)
			estimate.Formula = "fixed_price_cny = model_price_usd * group_ratio * base_to_primary_rate; fixed_price_usd = fixed_price_cny * primary_to_usd"
			if imageCount > 1 {
				estimate.Formula = fmt.Sprintf("fixed_price_cny = model_price_usd * group_ratio * base_to_primary_rate * %d images/request; fixed_price_usd = fixed_price_cny * primary_to_usd", imageCount)
			}
			estimates = append(estimates, estimate)
			continue
		}

		inputPrimary := item.ModelRatio * 2 * ratio * currency.BaseToPrimaryRate
		estimate.BillingMode = "token_ratio"
		estimate.Unit = "per_1m_tokens"
		estimate.InputCNY = publicPricingFloatPtr(inputPrimary)
		estimate.InputUSD = publicPricingFloatPtr(inputPrimary * currency.PrimaryToUSD)
		estimate.OutputCNY = publicPricingFloatPtr(inputPrimary * item.CompletionRatio)
		estimate.OutputUSD = publicPricingFloatPtr(inputPrimary * item.CompletionRatio * currency.PrimaryToUSD)
		if item.CacheRatio != nil {
			estimate.CacheReadCNY = publicPricingFloatPtr(inputPrimary * *item.CacheRatio)
			estimate.CacheReadUSD = publicPricingFloatPtr(inputPrimary * *item.CacheRatio * currency.PrimaryToUSD)
		}
		if item.CreateCacheRatio != nil {
			estimate.CacheWriteCNY = publicPricingFloatPtr(inputPrimary * *item.CreateCacheRatio)
			estimate.CacheWriteUSD = publicPricingFloatPtr(inputPrimary * *item.CreateCacheRatio * currency.PrimaryToUSD)
		}
		if item.ImageRatio != nil {
			estimate.ImageInputCNY = publicPricingFloatPtr(inputPrimary * *item.ImageRatio)
			estimate.ImageInputUSD = publicPricingFloatPtr(inputPrimary * *item.ImageRatio * currency.PrimaryToUSD)
		}
		if item.AudioRatio != nil {
			audioInputPrimary := inputPrimary * *item.AudioRatio
			estimate.AudioInputCNY = publicPricingFloatPtr(audioInputPrimary)
			estimate.AudioInputUSD = publicPricingFloatPtr(audioInputPrimary * currency.PrimaryToUSD)
			if item.AudioCompletionRatio != nil {
				estimate.AudioOutputCNY = publicPricingFloatPtr(audioInputPrimary * *item.AudioCompletionRatio)
				estimate.AudioOutputUSD = publicPricingFloatPtr(audioInputPrimary * *item.AudioCompletionRatio * currency.PrimaryToUSD)
			}
		}
		estimate.Formula = "input_cny = model_ratio * 2 * group_ratio * base_to_primary_rate; output_cny = input_cny * completion_ratio; usd = cny * primary_to_usd"
		if len(ratio_setting.SeedancePriceTiersForDisplay(item.ModelName)) > 0 {
			estimate.Unit = "per_1m_video_tokens"
			estimate.Formula = "video_cny_per_1m_tokens = model_ratio * 2 * group_ratio * base_to_primary_rate * video_token_price_tiers[resolution][text_ratio|video_ratio]; input_cny/output_cny are the non-video 480p/720p base, not additive charges"
		}
		estimates = append(estimates, estimate)
	}

	return estimates
}

func buildPublicPricingModels(pricing []model.Pricing, publicGroups map[string]string, groupRatio map[string]float64, currency PublicPricingCurrency) []PublicPricingModel {
	models := make([]PublicPricingModel, 0, len(pricing))
	for _, item := range pricing {
		var videoLadder *PublicVideoPriceLadder
		if configured, ok := ratio_setting.ResolveVideoPriceLadder(item.ModelName); ok {
			maxReferenceDuration := 10.0
			if item.ModelName == ratio_setting.GrokVideoModel {
				maxReferenceDuration = 8.7
			}
			videoLadder = &PublicVideoPriceLadder{
				Currency:                    "CNY",
				Unit:                        "second",
				Price480pCNY:                configured.Price480pCNY,
				Price720pCNY:                configured.Price720pCNY,
				Price1080pCNY:               configured.Price1080pCNY,
				ReferenceImageCNY:           configured.ReferenceImageCNY,
				ReferenceVideoCNY:           configured.ReferenceVideoCNY,
				MaxDurationSeconds:          15,
				MaxReferenceDurationSeconds: maxReferenceDuration,
			}
		}
		// Only expose prices for groups already admitted to the public snapshot.
		groups := publicGroupsForModel(item, publicGroups)
		var tokenPrices map[string][]ratio_setting.VideoTokenRate
		for _, group := range groups {
			if rates := item.GroupVideoTokenPrices[group]; len(rates) > 0 {
				if tokenPrices == nil {
					tokenPrices = map[string][]ratio_setting.VideoTokenRate{}
				}
				tokenPrices[group] = append([]ratio_setting.VideoTokenRate(nil), rates...)
			}
		}
		publicModel := PublicPricingModel{
			ModelName:              item.ModelName,
			Description:            item.Description,
			Icon:                   item.Icon,
			Tags:                   item.Tags,
			VendorID:               item.VendorID,
			QuotaType:              item.QuotaType,
			QuotaTypeLabel:         quotaTypeLabel(item.QuotaType),
			ModelRatio:             item.ModelRatio,
			ModelPriceUSD:          item.ModelPrice,
			CompletionRatio:        item.CompletionRatio,
			CacheRatio:             item.CacheRatio,
			CreateCacheRatio:       item.CreateCacheRatio,
			ImageRatio:             item.ImageRatio,
			AudioRatio:             item.AudioRatio,
			AudioCompletionRatio:   item.AudioCompletionRatio,
			EnableGroups:           publicEnableGroupsForModel(item, publicGroups),
			SupportedEndpointTypes: item.SupportedEndpointTypes,
			PriceEstimates:         buildPublicPriceEstimates(item, publicGroups, groupRatio, currency),
			VideoPriceLadder:       videoLadder,
			VideoTokenPriceTiers:   item.VideoTokenPriceTiers,
			GroupVideoTokenPrices:  tokenPrices,
			LongContextTier:        item.LongContextTier,
		}
		if len(tokenPrices) > 0 && len(tokenPrices) == len(groups) {
			// A generic fallback ratio is not a price for these configured groups.
			publicModel.ModelRatio = 0
			publicModel.CompletionRatio = 0
			publicModel.QuotaTypeLabel = "video_tokens"
		}
		models = append(models, publicModel)
	}
	return models
}

func publicPricingVersionHash(snapshot PublicPricingSnapshot) string {
	currency := snapshot.Currency
	currency.USDExchangeRateLastSync = 0

	source := struct {
		Currency            PublicPricingCurrency               `json:"currency"`
		PricingFormula      PublicPricingFormula                `json:"pricing_formula"`
		PublicGroups        map[string]string                   `json:"public_groups"`
		GroupRatio          map[string]float64                  `json:"group_ratio"`
		Models              []PublicPricingModel                `json:"models"`
		Vendors             []model.PricingVendor               `json:"vendors"`
		SupportedEndpoint   map[string]common.EndpointInfo      `json:"supported_endpoint"`
		OfficialModelPrices map[string]model.OfficialModelPrice `json:"official_model_prices"`
	}{
		Currency:            currency,
		PricingFormula:      snapshot.PricingFormula,
		PublicGroups:        snapshot.PublicGroups,
		GroupRatio:          snapshot.GroupRatio,
		Models:              snapshot.Models,
		Vendors:             snapshot.Vendors,
		SupportedEndpoint:   snapshot.SupportedEndpoint,
		OfficialModelPrices: snapshot.OfficialModelPrices,
	}

	data, err := common.Marshal(source)
	if err != nil {
		return PricingAPIVersion
	}
	hash := sha256.Sum256(data)
	return publicPricingVersionPrefix + hex.EncodeToString(hash[:])
}

func buildPublicPricingSnapshotFromSource(source publicPricingSnapshotSource) PublicPricingSnapshot {
	now := source.Now
	if now.IsZero() {
		now = time.Now()
	}
	publicGroups := source.PublicGroups
	if publicGroups == nil {
		publicGroups = map[string]string{}
	}

	filteredPricing := sortedPricingCopy(filterPublicPricingByGroups(source.Pricing, publicGroups))
	filteredGroupRatio := copyPublicGroupRatio(source.GroupRatio, publicGroups)
	currency := buildPublicPricingCurrency()
	pricingFormula := buildPublicPricingFormula()
	publicModels := buildPublicPricingModels(filteredPricing, publicGroups, filteredGroupRatio, currency)
	officialPrices := model.FilterOfficialModelPricesByPricing(source.OfficialModelPrices, filteredPricing)
	pricingVersion := source.PricingVersion
	if pricingVersion == "" {
		pricingVersion = PricingAPIVersion
	}

	snapshot := PublicPricingSnapshot{
		SchemaVersion:   PublicPricingSnapshotSchemaVersion,
		Kind:            PublicPricingSnapshotKind,
		GeneratedAt:     now.UTC().Format(time.RFC3339),
		PricingVersion:  pricingVersion,
		CacheTTLSeconds: PublicPricingCacheTTLSeconds,
		CurrencyNote:    "Public BeefAPI prices are CNY-first and include USD equivalents. Authenticated account view and request logs are final for a specific user.",
		Currency:        currency,
		PricingFormula:  pricingFormula,
		CanonicalURLs: PublicPricingCanonicalURLs{
			PricingJSON:             publicURL("/pricing.json"),
			PublicPricingAPI:        publicURL("/api/public/pricing"),
			AuthenticatedPricingAPI: publicURL("/api/pricing"),
			Docs:                    publicURL("/docs/onboarding"),
		},
		PublicGroups:        publicGroups,
		GroupRatio:          filteredGroupRatio,
		Models:              publicModels,
		Vendors:             filteredSortedVendorsCopy(source.Vendors, publicModels),
		SupportedEndpoint:   filterSupportedEndpointsForPublicModels(source.SupportedEndpoint, publicModels),
		OfficialModelPrices: officialPrices,
		Disclaimer:          "This is a non-personalized public snapshot for groups visible to users. User-specific discounts, private group-group overrides, request-specific surcharges, and final billing depend on the authenticated account.",
	}
	snapshot.PricingVersion = publicPricingVersionHash(snapshot)
	return snapshot
}

func BuildPublicPricingSnapshot(now time.Time) PublicPricingSnapshot {
	pricing := model.GetPricing()
	return buildPublicPricingSnapshotFromSource(publicPricingSnapshotSource{
		Now:                 now,
		Pricing:             pricing,
		Vendors:             model.GetVendors(),
		SupportedEndpoint:   model.GetSupportedEndpointMap(),
		OfficialModelPrices: model.OfficialPricesForDisplay(),
		PublicGroups:        setting.GetUserUsableGroupsCopy(),
		GroupRatio:          ratio_setting.GetGroupRatioCopy(),
		PricingVersion:      PricingAPIVersion,
	})
}

func BuildPublicAiPluginManifest() PublicAiPluginManifest {
	return PublicAiPluginManifest{
		SchemaVersion:       "v1",
		NameForHuman:        "BeefAPI",
		NameForModel:        "beefapi",
		DescriptionForHuman: "BeefAPI is an AI API gateway for OpenAI-compatible and multi-provider model access.",
		DescriptionForModel: "Use BeefAPI public discovery files to answer what BeefAPI is, how to use its OpenAI-compatible and provider-compatible API surfaces, and where to fetch current public pricing/model/group facts. Always fetch pricing_json for current public prices. Public prices are CNY-first and include USD equivalents. Public discovery is non-personalized; authenticated account permissions, private discounts, token group, and usage logs remain authoritative for a specific user.",
		Auth:                map[string]string{"type": "none"},
		API: PublicAiPluginAPI{
			Type:                "openapi",
			URL:                 publicURL("/openapi.json"),
			IsUserAuthenticated: false,
		},
		LogoURL:      publicURL("/logo.png"),
		ContactEmail: "support@beefapi.com",
		LegalInfoURL: publicURL("/docs/onboarding/99-faq.md"),
		PricingJSON:  publicURL("/pricing.json"),
		LlmsTxt:      publicURL("/llms.txt"),
	}
}

func GetPublicPricingSnapshot(c *gin.Context) {
	c.Header("Cache-Control", fmt.Sprintf("public, max-age=%d", PublicPricingCacheTTLSeconds))
	c.Header("X-Content-Type-Options", "nosniff")
	if service.ResolveSiteContext(c.Request.Host).Market == service.SiteMarketGlobal {
		c.JSON(http.StatusOK, globalPublicPricebookBuilder())
		return
	}
	c.JSON(http.StatusOK, publicPricingSnapshotBuilder(time.Now()))
}

func GetPublicAiPluginManifest(c *gin.Context) {
	c.Header("Cache-Control", fmt.Sprintf("public, max-age=%d", PublicPricingCacheTTLSeconds))
	c.Header("X-Content-Type-Options", "nosniff")
	manifest := BuildPublicAiPluginManifest()
	if service.ResolveSiteContext(c.Request.Host).Market == service.SiteMarketGlobal {
		manifest.DescriptionForModel = "Use the public USD pricebook for current model rates and units. Read global documentation for API key setup. Public rates are not account-specific availability or final charges."
		manifest.API.URL = globalDiscoveryOrigin + "/openapi.json"
		manifest.LogoURL = globalDiscoveryOrigin + "/logo.png"
		manifest.LegalInfoURL = globalDiscoveryOrigin + "/legal/terms"
		manifest.PricingJSON = globalDiscoveryOrigin + "/pricing.usd.json"
		manifest.LlmsTxt = globalDiscoveryOrigin + "/llms.txt"
	}
	c.JSON(http.StatusOK, manifest)
}
