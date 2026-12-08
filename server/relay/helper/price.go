package helper

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

func modelPriceNotConfiguredError(c *gin.Context, modelName string, userId int) error {
	if model.IsAdmin(userId) {
		return errors.New(i18n.T(c, i18n.MsgRelayModelPriceNotConfiguredOps, map[string]any{"Model": modelName}))
	}
	return errors.New(i18n.T(c, i18n.MsgRelayModelPriceNotConfigured, map[string]any{"Model": modelName}))
}

func globalUSDPriceNotConfiguredError(c *gin.Context, modelName string) error {
	return errors.New(i18n.T(c, i18n.MsgRelayGlobalPriceNotConfigured, map[string]any{
		"Model":     modelName,
		"Pricebook": ratio_setting.GlobalUSDPricebookID,
	}))
}

func workBuddyCNYPriceNotConfiguredError(c *gin.Context, modelName string) error {
	return errors.New(i18n.T(c, i18n.MsgRelayWorkBuddyPriceNotConfig, map[string]any{
		"Model":     modelName,
		"Pricebook": ratio_setting.WorkBuddyCNYPricebookID,
	}))
}

// https://docs.claude.com/en/docs/build-with-claude/prompt-caching#1-hour-cache-duration
const claudeCacheCreation1hMultiplier = 6 / 3.75

// preConsumeOutputTokensFallback is the assumed output-token budget when
// the client did NOT specify max_tokens (common for OpenAI chat where the
// caller leaves it unset and lets the model stop naturally). Without this
// the pre-consume estimate completely missed output cost — every request
// would Settle with delta>0 and slowly bleed the wallet. 1024 covers the
// typical 100-2000 token reply with margin without ballooning into the
// "worst-case" territory that would reject users with mid-tier balance on
// expensive long-context models.
//
// Why 1024 and not "MaxTokens × completion_ratio": settle-time Capped
// deduction already protects the user's wallet from going negative on
// output overruns, so pre-consume should target the EXPECTED cost (close
// to actual), not the WORST cost. Worst-case sizing would force users
// like a1542414010 (Claude Opus, completion_ratio=5, MaxTokens=8000) to
// hold ~$1.85 in pre-consume locks for a $0.20 actual cost — and bounce
// them with 402 when they have $1.77 wallet. Bad trade.
const preConsumeOutputTokensFallback = 1024

// HandleGroupRatio checks for "auto_group" in the context and updates the group ratio and relayInfo.UsingGroup if present
func HandleGroupRatio(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) types.GroupRatioInfo {
	groupRatioInfo := types.GroupRatioInfo{
		GroupRatio:        1.0, // default ratio
		GroupSpecialRatio: -1,
	}

	// check auto group
	autoGroup, exists := ctx.Get("auto_group")
	if exists {
		logger.LogDebug(ctx, fmt.Sprintf("final group: %s", autoGroup))
		relayInfo.UsingGroup = autoGroup.(string)
	}
	if relayInfo.WalletMarket == model.WalletMarketEnterprise &&
		(ratio_setting.EnterpriseCNYPricebookEnabled() || relayInfo.RelayMode == relayconstant.RelayModeWebSearch) {
		return groupRatioInfo
	}
	if relayInfo.UsingGroup == ratio_setting.GlobalUSDPricebookGroup {
		return groupRatioInfo
	}
	if ratio_setting.IsCNYPricebookGroup(relayInfo.UsingGroup) && ratio_setting.WorkBuddyCNYPricebookEnabled() {
		return groupRatioInfo
	}

	if relayInfo.WalletMarket == model.WalletMarketEnterprise {
		groupRatioInfo.GroupRatio = ratio_setting.GetGroupRatio(relayInfo.UsingGroup)
		return groupRatioInfo
	}
	// check user group special ratio
	userGroupRatio, ok := ratio_setting.GetGroupGroupRatio(relayInfo.UserGroup, relayInfo.UsingGroup)
	if ok {
		// user group special ratio
		groupRatioInfo.GroupSpecialRatio = userGroupRatio
		groupRatioInfo.GroupRatio = userGroupRatio
		groupRatioInfo.HasSpecialRatio = true
	} else {
		// normal group ratio
		groupRatioInfo.GroupRatio = ratio_setting.GetGroupRatio(relayInfo.UsingGroup)
	}

	return groupRatioInfo
}

func modelPriceHelper(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta) (types.PriceData, error) {
	if err := videoOnlyRelayError(c, info); err != nil {
		return types.PriceData{}, err
	}
	info.PreConsumeChannelType = common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	info.PreConsumeCursorRuntimeProfile = ""
	if info.PreConsumeChannelType == constant.ChannelTypeCursorAgentV1 {
		if channelSetting, ok := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting); ok {
			info.PreConsumeCursorRuntimeProfile = channelSetting.ResolveCursorAgentV1RuntimeProfile()
		}
	}
	groupRatioInfo := HandleGroupRatio(c, info)
	modelPrice, usePrice := ratio_setting.GetModelPrice(info.OriginModelName, false)
	globalUSDPrice, useGlobalUSDPrice := ratio_setting.ResolveGlobalUSDModelPrice(info.OriginModelName)
	exactCNY := exactCNYPricebookFor(info)
	cnyPrice, useCNYPrice := exactCNY.Price, exactCNY.Configured
	if info.UsingGroup == ratio_setting.GlobalUSDPricebookGroup {
		if !useGlobalUSDPrice {
			return types.PriceData{}, globalUSDPriceNotConfiguredError(c, info.OriginModelName)
		}
		// global_usd_v1 is an exact pricebook. GroupRatio must not silently
		// re-link it to domestic/group multiplier configuration.
		groupRatioInfo = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
		modelPrice = globalUSDPrice.ModelPrice
		usePrice = globalUSDPrice.UsePrice
		c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
		c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
		c.Set("billing_currency", "USD")
	} else {
		useGlobalUSDPrice = false
	}
	if exactCNY.ID != "" {
		if !useCNYPrice {
			return types.PriceData{}, exactCNYPriceNotConfiguredError(c, info)
		}
		groupRatioInfo = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
		modelPrice = cnyPrice.ModelPrice
		usePrice = cnyPrice.UsePrice
		c.Set("pricebook_id", exactCNY.ID)
		c.Set("pricing_version", exactCNY.Version)
		c.Set("billing_currency", "CNY")
	} else {
		useCNYPrice = false
	}
	if !usePrice {
		// Token-priced pricebook entries leave ModelPrice at its zero value.
		// -1 is the shared "not per-request" sentinel that consume logs and the
		// billing breakdown UI rely on; 0 would read as a free per-request price.
		modelPrice = -1
	}

	var longContextTier *types.LongContextPriceTier
	tierFrozen := exactCNY.ID == ratio_setting.EnterpriseCNYPricebookID
	if tierFrozen {
		longContextTier = exactCNY.LongContextTier
	} else if tier, ok := ratio_setting.ResolveLongContextPriceTier(info.OriginModelName); ok {
		longContextTier = &tier
	}
	var preConsumedQuota int
	var modelRatio float64
	var completionRatio float64
	var cacheRatio float64
	var imageRatio float64
	var cacheCreationRatio float64
	var cacheCreationRatio5m float64
	var cacheCreationRatio1h float64
	var audioRatio float64
	var audioCompletionRatio float64
	var freeModel bool
	if !usePrice {
		if useGlobalUSDPrice {
			modelRatio = globalUSDPrice.ModelRatio
			completionRatio = globalUSDPrice.CompletionRatio
			cacheRatio = globalUSDPrice.CacheRatio
			cacheCreationRatio = globalUSDPrice.CacheCreationRatio
			imageRatio = globalUSDPrice.ImageRatio
			audioRatio = globalUSDPrice.AudioRatio
			audioCompletionRatio = globalUSDPrice.AudioCompletionRatio
		} else if useCNYPrice {
			modelRatio = cnyPrice.ModelRatio
			completionRatio = cnyPrice.CompletionRatio
			cacheRatio = cnyPrice.CacheRatio
			cacheCreationRatio = cnyPrice.CacheCreationRatio
			imageRatio = cnyPrice.ImageRatio
			audioRatio = cnyPrice.AudioRatio
			audioCompletionRatio = cnyPrice.AudioCompletionRatio
		} else {
			var success bool
			var matchName string
			modelRatio, success, matchName = ratio_setting.GetModelRatio(info.OriginModelName)
			if !success {
				acceptUnsetRatio := false
				if info.WalletMarket != model.WalletMarketEnterprise && info.UserSetting.AcceptUnsetRatioModel {
					acceptUnsetRatio = true
				}
				if !acceptUnsetRatio {
					return types.PriceData{}, modelPriceNotConfiguredError(c, matchName, info.UserId)
				}
			}
			completionRatio = ratio_setting.GetCompletionRatio(info.OriginModelName)
			cacheRatio, _ = ratio_setting.GetCacheRatio(info.OriginModelName)
			cacheCreationRatio, _ = ratio_setting.GetCreateCacheRatio(info.OriginModelName)
			imageRatio, _ = ratio_setting.GetImageRatio(info.OriginModelName)
			audioRatio = ratio_setting.GetAudioRatio(info.OriginModelName)
			audioCompletionRatio = ratio_setting.GetAudioCompletionRatio(info.OriginModelName)
		}
		cacheCreationRatio5m = cacheCreationRatio
		// 固定1h和5min缓存写入价格的比例
		cacheCreationRatio1h = cacheCreationRatio * claudeCacheCreation1hMultiplier
		ratio := modelRatio * groupRatioInfo.GroupRatio

		// Pre-consume estimate: target the EXPECTED cost, not the worst-
		// case. Settle-time Capped deduction (model/user.go +
		// service/funding_source.go) protects the wallet from going
		// negative on output overruns, so pre-consume can afford to be
		// closer to actual cost — which avoids 402-bouncing users like
		// a1542414010 (Opus, completion_ratio=5, MaxTokens=8000) whose
		// real spend is $0.20 but a worst-case estimate would be $1.85.
		//
		// Formula:
		//   inputTokens  = max(promptTokens, common.PreConsumedQuota)
		//   outputTokens = meta.MaxTokens  OR  fallback when unset
		//   preConsume   = (inputTokens + outputTokens) * ratio
		//
		// We deliberately do NOT multiply outputTokens by completion_ratio
		// here. The old code missed output cost entirely when MaxTokens
		// was 0 — that's the only bit we fix by adding the fallback. For
		// MaxTokens > 0 we keep the old "trust the cap as input-equivalent
		// tokens" behaviour because the alternative (× completion_ratio)
		// rejects too many legitimate requests.
		inputTokens := common.Max(promptTokens, common.PreConsumedQuota)
		outputTokens := meta.MaxTokens
		if outputTokens == 0 {
			outputTokens = preConsumeOutputTokensFallback
		}
		estimatedTokens := float64(inputTokens + outputTokens)
		// Settlement re-checks the tier against the real usage; the estimate only
		// keeps the reservation close to the surcharged cost for huge prompts.
		if tier := longContextTier; tier != nil && tier.Applies(promptTokens) {
			estimatedTokens = float64(inputTokens)*tier.InputRatio + float64(outputTokens)*tier.OutputRatio
		}
		preConsumedQuota = common.QuotaFromFloat(estimatedTokens * ratio)
	} else {
		if meta.ImagePriceRatio != 0 {
			modelPrice = modelPrice * meta.ImagePriceRatio
		}
		preConsumedQuota = common.QuotaFromFloat(modelPrice * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
		// Image settlement multiplies by OtherRatio("n"); reserve the same
		// count up front so a wallet that covers one image cannot admit n.
		// ModelPrice itself stays per-image (n is not folded into it) to avoid
		// double counting at settlement.
		if imgReq, ok := info.Request.(*dto.ImageRequest); ok && imgReq != nil && imgReq.N != nil && *imgReq.N > 1 {
			preConsumedQuota *= int(*imgReq.N)
		}
	}

	// check if free model pre-consume is disabled
	if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
		// if model price or ratio is 0, do not pre-consume quota
		if groupRatioInfo.GroupRatio == 0 {
			preConsumedQuota = 0
			freeModel = true
		} else if usePrice {
			if modelPrice == 0 {
				preConsumedQuota = 0
				freeModel = true
			}
		} else {
			if modelRatio == 0 {
				preConsumedQuota = 0
				freeModel = true
			}
		}
	}

	priceData := types.PriceData{
		LongContextTier: longContextTier, LongContextTierFrozen: tierFrozen,
		FreeModel:            freeModel,
		ModelPrice:           modelPrice,
		ModelRatio:           modelRatio,
		CompletionRatio:      completionRatio,
		GroupRatioInfo:       groupRatioInfo,
		UsePrice:             usePrice,
		CacheRatio:           cacheRatio,
		ImageRatio:           imageRatio,
		AudioRatio:           audioRatio,
		AudioCompletionRatio: audioCompletionRatio,
		CacheCreationRatio:   cacheCreationRatio,
		CacheCreation5mRatio: cacheCreationRatio5m,
		CacheCreation1hRatio: cacheCreationRatio1h,
		QuotaToPreConsume:    preConsumedQuota,
	}

	if common.DebugEnabled {
		println(fmt.Sprintf("model_price_helper result: %s", priceData.ToSetting()))
	}
	info.PriceData = priceData
	return priceData, nil
}

// WebSearchPriceHelper prices the standalone /v1/alpha/search endpoint as one
// web-search call only. The endpoint does not return model token usage, so it
// must not inherit the text relay's 1024-output-token fallback or a configured
// per-call model price.
func WebSearchPriceHelper(c *gin.Context, info *relaycommon.RelayInfo) (types.PriceData, error) {
	if info == nil {
		return types.PriceData{}, fmt.Errorf("web search relay info is nil")
	}
	webSearchTool, ok := info.ResponsesUsageInfo.WebSearchToolInfo()
	if !ok || webSearchTool == nil {
		return types.PriceData{}, fmt.Errorf("web search billing metadata is missing")
	}

	if info.RelayMode == 0 {
		info.RelayMode = relayconstant.RelayModeWebSearch
	}
	groupRatioInfo := HandleGroupRatio(c, info)
	if info.WalletMarket == model.WalletMarketEnterprise && c != nil {
		c.Set("billing_currency", "CNY")
	}
	preConsumedQuota := webSearchQuotaToPreConsume(
		info.WalletMarket,
		info.OriginModelName,
		webSearchTool.SearchContextSize,
		webSearchTool.CallCount,
		groupRatioInfo.GroupRatio,
	)
	priceData := types.PriceData{
		FreeModel:         preConsumedQuota == 0,
		ModelPrice:        0,
		ModelRatio:        0,
		CompletionRatio:   0,
		UsePrice:          false,
		QuotaToPreConsume: preConsumedQuota,
		GroupRatioInfo:    groupRatioInfo,
	}
	info.PriceData = priceData
	return priceData, nil
}

func webSearchQuotaToPreConsume(walletMarket, modelName, contextSize string, callCount int, groupRatio float64) int {
	if callCount <= 0 {
		return 0
	}
	return common.QuotaFromDecimal(
		decimal.NewFromFloat(operation_setting.GetWebSearchPricePerThousandForMarket(walletMarket, modelName, contextSize)).
			Mul(decimal.NewFromInt(int64(callCount))).
			Div(decimal.NewFromInt(1000)).
			Mul(decimal.NewFromFloat(groupRatio)).
			Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
	)
}

// ModelPriceHelperPerCall 按次/按量计费的 PriceHelper (MJ、Task)
func ModelPriceHelperPerCall(c *gin.Context, info *relaycommon.RelayInfo) (types.PriceData, error) {
	if c.GetString("platform") == string(constant.TaskPlatformManagedAudio) {
		var request dto.AudioRequest
		if err := common.UnmarshalBodyReusable(c, &request); err != nil {
			return types.PriceData{}, err
		}
		chars := len([]rune(request.Input))
		price, err := modelPriceHelper(c, info, chars, request.GetTokenCountMeta())
		if err == nil && info.ChannelMeta != nil && strings.HasPrefix(info.ApiKey, "vod|") && (!price.UsePrice || price.ModelPrice <= 0) {
			return types.PriceData{}, errors.New("VOD audio requires an explicit per-request price")
		}
		price.Quota = price.QuotaToPreConsume
		return price, err
	}

	if c.GetString("platform") == string(constant.TaskPlatformArkSeedAudio) {
		if (info.ChannelType != constant.ChannelTypeVolcEngine && info.ChannelType != constant.ChannelTypeDoubaoVideo) || info.WalletMarket != model.WalletMarketEnterprise {
			return types.PriceData{}, fmt.Errorf("Seed Audio 1.5 requires an enterprise BytePlus/Ark channel")
		}
		isBytePlus := relaycommon.IsBytePlusArkBaseURL(info.ChannelBaseUrl)
		if _, err := ratio_setting.ResolveSeedAudioRateCNYPerMin(info.OriginModelName, isBytePlus, operation_setting.USDExchangeRate); err != nil {
			return types.PriceData{}, err
		}
		c.Set("billing_currency", "CNY")
		c.Set("pricebook_id", "ark_seed_audio_cny")
		c.Set("pricing_version", "1")
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}

	if spec, ok := ratio_setting.VideoDepthForModel(info.OriginModelName); ok && spec.SelfHosted {
		if info.ChannelType != constant.ChannelTypeFal {
			return types.PriceData{}, fmt.Errorf("video depth capture requires a self-hosted fal channel")
		}
		if info.WalletMarket != model.WalletMarketEnterprise && !ratio_setting.IsCNYPricebookGroup(info.UsingGroup) {
			return types.PriceData{}, fmt.Errorf("video depth capture requires a CNY billing group")
		}
		if err := ratio_setting.ValidateSelfHostedFalBaseURL(info.ChannelBaseUrl); err != nil {
			return types.PriceData{}, err
		}
		c.Set("billing_currency", "CNY")
		c.Set("pricebook_id", "selfhosted_video_depth_cny")
		c.Set("pricing_version", "1")
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}

	if c.GetString("platform") == string(constant.TaskPlatformFalUpscale) {
		if info.ChannelType != constant.ChannelTypeFal || info.WalletMarket != model.WalletMarketEnterprise {
			return types.PriceData{}, fmt.Errorf("upscale requires the enterprise fal channel")
		}
		spec, ok := ratio_setting.FalUpscaleForModel(info.OriginModelName)
		if !ok {
			return types.PriceData{}, fmt.Errorf("unsupported upscale model %q", info.OriginModelName)
		}
		if spec.SelfHosted {
			if err := ratio_setting.ValidateSelfHostedFalBaseURL(info.ChannelBaseUrl); err != nil {
				return types.PriceData{}, err
			}
			c.Set("billing_currency", "CNY")
			c.Set("pricebook_id", "selfhosted_upscale_cny")
			c.Set("pricing_version", "1")
			return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
		}
		settings := info.ChannelSetting.FalUpscale
		if settings == nil {
			return types.PriceData{}, fmt.Errorf("Topaz invoice reservation is not configured")
		}
		if _, err := ratio_setting.FalUpscaleReservation(info.OriginModelName, settings.USDCNY, settings.ReserveUSD[info.OriginModelName]); err != nil {
			return types.PriceData{}, err
		}
		c.Set("billing_currency", "CNY")
		c.Set("pricebook_id", "fal_upscale_invoice")
		c.Set("pricing_version", "1")
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}
	if constant.IsMPSTaskPlatform(constant.TaskPlatform(c.GetString("platform"))) {
		if info.ChannelType != constant.ChannelTypeTencent || info.WalletMarket != model.WalletMarketEnterprise {
			return types.PriceData{}, fmt.Errorf("Tencent MPS requires an enterprise Tencent channel")
		}
		if _, ok := info.ChannelSetting.MPSUpscale.EffectiveMarkup(); !ok {
			return types.PriceData{}, fmt.Errorf("Tencent MPS pricing markup is invalid")
		}
		if _, _, _, _, err := tencentmps.ParseStorage(info.ApiKey); err != nil {
			return types.PriceData{}, fmt.Errorf("Tencent MPS staging storage is not configured")
		}
		c.Set("billing_currency", "CNY")
		c.Set("pricebook_id", "mps_video_cny")
		c.Set("pricing_version", "1")
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}
	// Resolve "auto" before any group-keyed pricebook check; HandleGroupRatio
	// does the same, but the TokenBox branch below must run ahead of it.
	if autoGroup := common.GetContextKeyString(c, constant.ContextKeyAutoGroup); autoGroup != "" {
		info.UsingGroup = autoGroup
	}
	if spec, ok := relaycommon.RequestVideoModel(c, info); ok {
		wand := info.ChannelType == constant.ChannelTypeTencent && info.WalletMarket == model.WalletMarketEnterprise && relaycommon.WandVideoVersion(info.OriginModelName, info.UpstreamModelName) != ""
		if !wand && (spec.Payload == ratio_setting.PayloadFalH3 || ratio_setting.IsMagi2Payload(spec.Payload) || ratio_setting.IsKlingV4Payload(spec.Payload)) && !ratio_setting.VideoSpecAllowsChannel(spec, info.ChannelType) {
			return types.PriceData{}, fmt.Errorf("video billing rule does not match channel protocol")
		}
		if !wand && !(info.ChannelType == constant.ChannelTypeSora && info.ChannelSetting.LaoliVideo != nil) && (((spec.Payload == "grok" || spec.Payload == "grok-edit") && info.ChannelType != constant.ChannelTypeGrokBuild) || (spec.Payload == "seedance" && spec.Pricing.Mode == "tokens" && info.ChannelType != constant.ChannelTypeDoubaoVideo) ||
			(spec.Pricing.Mode == "combined_seconds" && info.ChannelType != constant.ChannelTypeOpenAI)) {
			return types.PriceData{}, fmt.Errorf("video billing rule does not match channel protocol")
		}
		c.Set("billing_currency", "CNY")
		c.Set("pricebook_id", ratio_setting.VideoCatalogOptionKey)
		c.Set("pricing_version", relaycommon.VideoSpecVersion(spec))
		if info.WalletMarket == model.WalletMarketEnterprise && ratio_setting.EnterpriseCNYPricebookEnabled() {
			c.Set("pricebook_id", ratio_setting.EnterpriseCNYPricebookID)
		}
		p := types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}
		if spec.Pricing.Mode == "tokens" {
			p.UsePrice = false
			p.ModelPrice = -1
			p.ModelRatio = spec.Pricing.BaseTokenPrice() / 2
			p.Quota = common.QuotaFromFloat(p.ModelRatio / 2 * common.QuotaPerUnit)
		}
		return p, nil
	}
	if ratio_setting.IsTokenBoxVideoRoute(info.UsingGroup, info.OriginModelName) {
		if info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeOpenAI {
			return types.PriceData{}, fmt.Errorf("TokenBox video pricing requires an OpenAI channel")
		}
		if _, ok := ratio_setting.ResolveTokenBoxVideoPrice(info.OriginModelName, info.UsingGroup); !ok {
			return types.PriceData{}, fmt.Errorf("model has no TokenBox video price")
		}
		c.Set("billing_currency", "CNY")
		c.Set("pricebook_id", ratio_setting.TokenBoxVideoPriceOptionKey)
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}
	groupRatioInfo := HandleGroupRatio(c, info)

	modelPrice, success := ratio_setting.GetModelPrice(info.OriginModelName, true)
	usePrice := success
	var modelRatio float64
	if info.UsingGroup == ratio_setting.GlobalUSDPricebookGroup {
		globalPrice, configured := ratio_setting.ResolveGlobalUSDModelPrice(info.OriginModelName)
		if !configured {
			return types.PriceData{}, globalUSDPriceNotConfiguredError(c, info.OriginModelName)
		}
		// Preserve the existing per-call/token reservation formulas below;
		// only the saved market pricebook may supply their inputs.
		modelPrice, modelRatio, usePrice = globalPrice.ModelPrice, globalPrice.ModelRatio, globalPrice.UsePrice
		success = true
		groupRatioInfo = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
		c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
		c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
		c.Set("billing_currency", "USD")
	}

	// Exact pricebooks own the per-call price for their groups; the operator
	// price and group multipliers must not leak into pricebook billing.
	exactCNY := exactCNYPricebookFor(info)
	if exactCNY.ID != "" {
		cnyPrice, useCNYPrice := exactCNY.Price, exactCNY.Configured
		// Token-video tasks settle total upstream usage at the frozen base rate.
		// Keep this restricted to known Doubao video tiers; other task types still
		// require their fixed/second price, and missing catalog prices fail closed.
		if useCNYPrice && !cnyPrice.UsePrice &&
			info.ChannelMeta != nil && info.ChannelType == constant.ChannelTypeDoubaoVideo &&
			len(ratio_setting.SeedancePriceTiers(info.OriginModelName)) > 0 && cnyPrice.ModelRatio > 0 {
			c.Set("pricebook_id", exactCNY.ID)
			c.Set("pricing_version", exactCNY.Version)
			c.Set("billing_currency", "CNY")
			return types.PriceData{
				ModelPrice: -1, ModelRatio: cnyPrice.ModelRatio, UsePrice: false,
				Quota:          common.QuotaFromFloat(cnyPrice.ModelRatio / 2 * common.QuotaPerUnit),
				GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1},
			}, nil
		}
		if !useCNYPrice || !cnyPrice.UsePrice {
			if _, videoPriced := ratio_setting.ResolveVideoPriceLadder(info.OriginModelName); videoPriced && exactCNY.ID != ratio_setting.EnterpriseCNYPricebookID {
				groupRatioInfo = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
				c.Set("pricebook_id", ratio_setting.VideoPriceLadderOptionKey)
				c.Set("pricing_version", ratio_setting.VideoPriceLadderVersion())
				c.Set("billing_currency", "CNY")
				return types.PriceData{
					ModelPrice:     1,
					UsePrice:       true,
					Quota:          common.QuotaFromFloat(common.QuotaPerUnit),
					GroupRatioInfo: groupRatioInfo,
				}, nil
			}
			return types.PriceData{}, exactCNYPriceNotConfiguredError(c, info)
		}
		groupRatioInfo = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
		quota := common.QuotaFromFloat(cnyPrice.ModelPrice * common.QuotaPerUnit)
		c.Set("pricebook_id", exactCNY.ID)
		c.Set("pricing_version", exactCNY.Version)
		c.Set("billing_currency", "CNY")
		return types.PriceData{
			ModelPrice:     cnyPrice.ModelPrice,
			UsePrice:       true,
			Quota:          quota,
			GroupRatioInfo: groupRatioInfo,
		}, nil
	}

	if !success {
		defaultPrice, ok := ratio_setting.GetDefaultModelPriceMap()[info.OriginModelName]
		if ok {
			modelPrice = defaultPrice
			usePrice = true
		} else {
			var ratioSuccess bool
			var matchName string
			modelRatio, ratioSuccess, matchName = ratio_setting.GetModelRatio(info.OriginModelName)
			acceptUnsetRatio := false
			if info.WalletMarket != model.WalletMarketEnterprise && info.UserSetting.AcceptUnsetRatioModel {
				acceptUnsetRatio = true
			}
			if !ratioSuccess && !acceptUnsetRatio {
				return types.PriceData{}, modelPriceNotConfiguredError(c, matchName, info.UserId)
			}
		}
	}

	var quota int
	freeModel := false

	if usePrice {
		quota = common.QuotaFromFloat(modelPrice * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
		if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
			if groupRatioInfo.GroupRatio == 0 || modelPrice == 0 {
				quota = 0
				freeModel = true
			}
		}
	} else {
		// 按量计费：以模型倍率的一半作为预扣额度
		quota = common.QuotaFromFloat(modelRatio / 2 * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
		modelPrice = -1
		if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
			if groupRatioInfo.GroupRatio == 0 || modelRatio == 0 {
				quota = 0
				freeModel = true
			}
		}
	}

	priceData := types.PriceData{
		FreeModel:      freeModel,
		ModelPrice:     modelPrice,
		ModelRatio:     modelRatio,
		UsePrice:       usePrice,
		Quota:          quota,
		GroupRatioInfo: groupRatioInfo,
	}
	return priceData, nil
}

func ContainPriceOrRatio(modelName string) bool {
	_, ok := ratio_setting.GetModelPrice(modelName, false)
	if ok {
		return true
	}
	_, ok, _ = ratio_setting.GetModelRatio(modelName)
	if ok {
		return true
	}
	return false
}
