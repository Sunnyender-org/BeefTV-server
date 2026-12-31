package helper

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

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
	tierFrozen := exactCNY.ID == ratio_setting.EnterpriseCNYPricebookID ||
		info.UsingGroup == ratio_setting.GlobalUSDPricebookGroup ||
		info.WalletMarket == model.WalletMarketGlobal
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
		var estimatedTokens float64
		if audioTokens, ok := estimateAudioSpeechPreConsumeTokens(c, info, promptTokens, meta, audioRatio, audioCompletionRatio); ok {
			estimatedTokens = audioTokens
		} else {
			inputTokens := common.Max(promptTokens, common.PreConsumedQuota)
			outputTokens := meta.MaxTokens
			if outputTokens == 0 {
				outputTokens = preConsumeOutputTokensFallback
			}
			estimatedTokens = float64(inputTokens + outputTokens)
			// Settlement re-checks the tier against the real usage; the estimate only
			// keeps the reservation close to the surcharged cost for huge prompts.
			if tier := longContextTier; tier != nil && tier.Applies(promptTokens) {
				estimatedTokens = float64(inputTokens)*tier.InputRatio + float64(outputTokens)*tier.OutputRatio
			}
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
		if strings.TrimSpace(request.Input) == "" && len(request.Metadata) > 0 {
			if metaText := extractSeedAudioMetadataTextPrompt(request.Metadata); metaText != "" {
				request.Input = metaText
			}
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
		if (info.ChannelType != constant.ChannelTypeVolcEngine && info.ChannelType != constant.ChannelTypeDoubaoVideo) ||
			(info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) {
			return types.PriceData{}, fmt.Errorf("Seed Audio 1.5 requires an enterprise or global BytePlus/Ark channel")
		}
		isBytePlus := relaycommon.IsBytePlusArkBaseURL(info.ChannelBaseUrl)
		if _, err := ratio_setting.ResolveSeedAudioRateForMarket(info.OriginModelName, info.WalletMarket, isBytePlus, operation_setting.USDExchangeRate); err != nil {
			return types.PriceData{}, err
		}
		if info.WalletMarket == model.WalletMarketGlobal {
			c.Set("billing_currency", "USD")
			c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
			c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
		} else {
			c.Set("billing_currency", "CNY")
			c.Set("pricebook_id", "ark_seed_audio_cny")
			c.Set("pricing_version", "1")
		}
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}

	if spec, ok := ratio_setting.VideoDepthForModel(info.OriginModelName); ok && spec.SelfHosted {
		if info.ChannelType != constant.ChannelTypeFal {
			return types.PriceData{}, fmt.Errorf("video depth capture requires a self-hosted fal channel")
		}
		if info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal && !ratio_setting.IsCNYPricebookGroup(info.UsingGroup) {
			return types.PriceData{}, fmt.Errorf("video depth capture requires a CNY or global USD billing group")
		}
		if err := ratio_setting.ValidateSelfHostedFalBaseURL(info.ChannelBaseUrl); err != nil {
			return types.PriceData{}, err
		}
		if info.WalletMarket == model.WalletMarketGlobal {
			if _, ok := ratio_setting.VideoDepthRateForMarket(info.OriginModelName, info.WalletMarket); !ok {
				return types.PriceData{}, globalUSDPriceNotConfiguredError(c, info.OriginModelName)
			}
			c.Set("billing_currency", "USD")
			c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
			c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
		} else {
			c.Set("billing_currency", "CNY")
			c.Set("pricebook_id", "selfhosted_video_depth_cny")
			c.Set("pricing_version", "1")
		}
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}

	if c.GetString("platform") == string(constant.TaskPlatformFalUpscale) {
		if info.ChannelType != constant.ChannelTypeFal || (info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) {
			return types.PriceData{}, fmt.Errorf("upscale requires the enterprise or global fal channel")
		}
		spec, ok := ratio_setting.FalUpscaleForModel(info.OriginModelName)
		if !ok {
			return types.PriceData{}, fmt.Errorf("unsupported upscale model %q", info.OriginModelName)
		}
		if spec.SelfHosted {
			if err := ratio_setting.ValidateSelfHostedFalBaseURL(info.ChannelBaseUrl); err != nil {
				return types.PriceData{}, err
			}
			if info.WalletMarket == model.WalletMarketGlobal {
				configured := false
				if spec.MediaType == "image" {
					_, configured = ratio_setting.FalUpscaleSelfHostedImagePriceForMarket(spec.ID, info.WalletMarket)
				} else {
					configured = len(ratio_setting.FalUpscaleSelfHostedRatesForMarket(spec.ID, info.WalletMarket)) > 0
				}
				if !configured {
					return types.PriceData{}, globalUSDPriceNotConfiguredError(c, info.OriginModelName)
				}
				c.Set("billing_currency", "USD")
				c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
				c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
			} else {
				c.Set("billing_currency", "CNY")
				c.Set("pricebook_id", "selfhosted_upscale_cny")
				c.Set("pricing_version", "1")
			}
			return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
		}
		if info.WalletMarket != model.WalletMarketEnterprise {
			return types.PriceData{}, fmt.Errorf("Topaz invoice upscaling requires the enterprise fal channel")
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
	if c.GetString("platform") == string(constant.TaskPlatformArkSeed3D) {
		if (info.ChannelType != constant.ChannelTypeVolcEngine && info.ChannelType != constant.ChannelTypeDoubaoVideo) ||
			(info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) {
			return types.PriceData{}, fmt.Errorf("豆包 Seed3D 3.0 仅支持企业或海外火山方舟算力通道")
		}
		if _, ok := ratio_setting.ArkSeed3DForModel(info.OriginModelName); !ok {
			return types.PriceData{}, fmt.Errorf("不支持的 3D 模型 %q", info.OriginModelName)
		}
		if info.WalletMarket == model.WalletMarketGlobal {
			if _, ok := ratio_setting.ArkSeed3DTokenPricePerKForMarket(info.OriginModelName, info.WalletMarket); !ok {
				return types.PriceData{}, globalUSDPriceNotConfiguredError(c, info.OriginModelName)
			}
			c.Set("billing_currency", "USD")
			c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
			c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
		} else {
			c.Set("billing_currency", "CNY")
			c.Set("pricebook_id", "ark_seed3d_cny")
			c.Set("pricing_version", "1")
		}
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}
	if c.GetString("platform") == string(constant.TaskPlatformTokenHub3D) {
		if info.ChannelType != constant.ChannelTypeTencent ||
			(info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) ||
			strings.HasPrefix(strings.TrimSpace(info.ApiKey), "vod|") {
			return types.PriceData{}, fmt.Errorf("混元 3D 仅支持企业或海外算力通道")
		}
		if _, ok := ratio_setting.Hy3DForModel(info.OriginModelName); !ok {
			return types.PriceData{}, fmt.Errorf("不支持的 3D 模型 %q", info.OriginModelName)
		}
		if info.WalletMarket == model.WalletMarketGlobal {
			if _, ok := ratio_setting.Hy3DCreditPriceForMarket(info.OriginModelName, info.WalletMarket); !ok {
				return types.PriceData{}, globalUSDPriceNotConfiguredError(c, info.OriginModelName)
			}
			c.Set("billing_currency", "USD")
			c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
			c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
		} else {
			c.Set("billing_currency", "CNY")
			c.Set("pricebook_id", "tokenhub_3d_cny")
			c.Set("pricing_version", "1")
		}
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}
	if constant.IsMPSTaskPlatform(constant.TaskPlatform(c.GetString("platform"))) {
		if info.ChannelType != constant.ChannelTypeTencent || (info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) {
			return types.PriceData{}, fmt.Errorf("Tencent MPS requires an enterprise or global Tencent channel")
		}
		if info.WalletMarket == model.WalletMarketGlobal {
			if _, ok := ratio_setting.MPSGlobalUSDScaleForModel(info.OriginModelName); !ok {
				return types.PriceData{}, globalUSDPriceNotConfiguredError(c, info.OriginModelName)
			}
		} else if _, ok := info.ChannelSetting.MPSUpscale.EffectiveMarkupForModel(info.OriginModelName); !ok {
			return types.PriceData{}, fmt.Errorf("Tencent MPS pricing markup is invalid")
		}
		if _, _, _, _, err := tencentmps.ParseStorage(info.ApiKey); err != nil {
			return types.PriceData{}, fmt.Errorf("Tencent MPS staging storage is not configured")
		}
		if info.WalletMarket == model.WalletMarketGlobal {
			c.Set("billing_currency", "USD")
			c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
			c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
		} else {
			c.Set("billing_currency", "CNY")
			c.Set("pricebook_id", "mps_video_cny")
			c.Set("pricing_version", "1")
		}
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
	}
	// Resolve "auto" before any group-keyed pricebook check; HandleGroupRatio
	// does the same, but the TokenBox branch below must run ahead of it.
	if autoGroup := common.GetContextKeyString(c, constant.ContextKeyAutoGroup); autoGroup != "" {
		info.UsingGroup = autoGroup
	}
	if spec, ok := relaycommon.RequestVideoModel(c, info); ok {
		wand := info.ChannelType == constant.ChannelTypeTencent &&
			(info.WalletMarket == model.WalletMarketEnterprise || info.WalletMarket == model.WalletMarketGlobal) &&
			relaycommon.WandVideoVersion(info.OriginModelName, info.UpstreamModelName) != ""
		if spec.Payload == ratio_setting.PayloadTokenHubPrevis {
			if info.ChannelType != constant.ChannelTypeTencent ||
				(info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) ||
				strings.HasPrefix(strings.TrimSpace(info.ApiKey), "vod|") {
				return types.PriceData{}, fmt.Errorf("%s 仅支持企业或海外算力通道", info.OriginModelName)
			}
		}
		if !wand && (spec.Payload == ratio_setting.PayloadFalH3 || ratio_setting.IsMagi2Payload(spec.Payload) || ratio_setting.IsKlingV4Payload(spec.Payload) || ratio_setting.IsVODPixVersePayload(spec.Payload) || ratio_setting.IsVODVegaLitePayload(spec.Payload)) && !ratio_setting.VideoSpecAllowsChannel(spec, info.ChannelType) {
			return types.PriceData{}, fmt.Errorf("video billing rule does not match channel protocol")
		}
		if !wand && !(info.ChannelType == constant.ChannelTypeSora && info.ChannelSetting.LaoliVideo != nil) && (((spec.Payload == "grok" || spec.Payload == "grok-edit") && info.ChannelType != constant.ChannelTypeGrokBuild) || (spec.Payload == "seedance" && spec.Pricing.Mode == "tokens" && info.ChannelType != constant.ChannelTypeDoubaoVideo) ||
			(spec.Pricing.Mode == "combined_seconds" && info.ChannelType != constant.ChannelTypeOpenAI)) {
			return types.PriceData{}, fmt.Errorf("video billing rule does not match channel protocol")
		}
		if info.WalletMarket == model.WalletMarketGlobal {
			c.Set("billing_currency", "USD")
			c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
			c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
		} else {
			c.Set("billing_currency", "CNY")
			c.Set("pricebook_id", ratio_setting.VideoCatalogOptionKey)
			c.Set("pricing_version", relaycommon.VideoSpecVersion(spec))
			if info.WalletMarket == model.WalletMarketEnterprise && ratio_setting.EnterpriseCNYPricebookEnabled() {
				c.Set("pricebook_id", ratio_setting.EnterpriseCNYPricebookID)
			}
		}
		p := types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}
		if spec.Pricing.Mode == "tokens" && spec.Payload != ratio_setting.PayloadTokenHubPrevis {
			p.UsePrice = false
			p.ModelPrice = -1
			p.ModelRatio = spec.Pricing.BaseTokenPrice() / 2
			p.Quota = common.QuotaFromFloat(p.ModelRatio / 2 * common.QuotaPerUnit)
		}
		return p, nil
	}
	if previsSpec, ok := ratio_setting.TokenHubPrevisPricingFor(info.OriginModelName); ok {
		if info.ChannelType != constant.ChannelTypeTencent ||
			(info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) ||
			strings.HasPrefix(strings.TrimSpace(info.ApiKey), "vod|") {
			return types.PriceData{}, fmt.Errorf("%s 仅支持企业或海外算力通道", previsSpec.ID)
		}
		if info.WalletMarket == model.WalletMarketGlobal {
			if _, ok := ratio_setting.TokenHubPrevisPricingForMarket(info.OriginModelName, info.WalletMarket); !ok {
				return types.PriceData{}, globalUSDPriceNotConfiguredError(c, info.OriginModelName)
			}
			c.Set("billing_currency", "USD")
			c.Set("pricebook_id", ratio_setting.GlobalUSDPricebookID)
			c.Set("pricing_version", ratio_setting.GlobalUSDPricebookVersion())
		} else {
			c.Set("billing_currency", "CNY")
			c.Set("pricebook_id", "tokenhub_previs_cny")
			c.Set("pricing_version", "1")
		}
		return types.PriceData{ModelPrice: 1, UsePrice: true, Quota: common.QuotaFromFloat(common.QuotaPerUnit), GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}}, nil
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

const (
	seedAudio10MinReserveTokens = 15000.0
	// TokenHub caps Seed Audio 1.0 input at 2000 UTF-8 bytes (~666 CJK chars).
	// Production logs (711+ calls) peak around ~1130 audio tokens/sec (~136k max
	// at 1.0x speed); 300k covers worst-case 2000-byte prompts even at 0.5x speed.
	seedAudio10MaxReserveTokens = 300000.0
	seedAudio10NonASCIITokens   = 500.0
	seedAudio10ASCIITokens      = 120.0
	seedAudio10OverheadTokens   = 8000.0

	// TokenHub music generation settles usage.total_tokens=100000 when token-priced.
	// Fixed-price music takes the usePrice branch and never enters this helper.
	musicAudioTokenModeReserveTokens = 100000.0

	tokenizerTTSMinReserveSeconds  = 20.0
	tokenizerTTSPaddingSeconds     = 15.0
	tokenizerTTSNonASCIISeconds    = 0.45
	tokenizerTTSASCIISeconds       = 0.12
	tokenizerTTSAudioTokensPerMin  = 1000.0
	tokenizerTTSMinSpeedMultiplier = 0.25
)

// estimateAudioSpeechPreConsumeTokens returns an audio-specific token/character
// reservation estimate for TTS models so they do not inherit chat LLM's
// max(chars, 500) + 1024 floor (which 30-70x over-reserves character-billed
// TTS and severely under-reserves audio-token-billed Seed Audio 1.0 and
// tokenizer-billed gpt-4o-mini-tts).
func estimateAudioSpeechPreConsumeTokens(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta, audioRatio, audioCompletionRatio float64) (float64, bool) {
	if info == nil {
		return 0, false
	}
	isManagedAudio := c != nil && c.GetString("platform") == string(constant.TaskPlatformManagedAudio)
	if info.RelayMode != relayconstant.RelayModeAudioSpeech && !isManagedAudio {
		return 0, false
	}

	audioReq, _ := info.Request.(*dto.AudioRequest)
	text := ""
	if meta != nil {
		text = meta.CombineText
	}
	if strings.TrimSpace(text) == "" && audioReq != nil {
		text = audioReq.Input
		if strings.TrimSpace(text) == "" && len(audioReq.Metadata) > 0 {
			text = extractSeedAudioMetadataTextPrompt(audioReq.Metadata)
		}
	}

	upstreamModel := ""
	if info.ChannelMeta != nil {
		upstreamModel = info.UpstreamModelName
	}

	if isSeedAudio10Model(info.OriginModelName) || isSeedAudio10Model(upstreamModel) {
		speed := 1.0
		reqForSpeed := audioReq
		if reqForSpeed == nil && isManagedAudio && c != nil && c.Request != nil {
			var parsed dto.AudioRequest
			if err := common.UnmarshalBodyReusable(c, &parsed); err == nil {
				reqForSpeed = &parsed
			}
		}
		if reqForSpeed != nil {
			if strings.TrimSpace(text) == "" {
				text = reqForSpeed.Input
				if strings.TrimSpace(text) == "" && len(reqForSpeed.Metadata) > 0 {
					text = extractSeedAudioMetadataTextPrompt(reqForSpeed.Metadata)
				}
			}
			speed = extractSeedAudio10Speed(reqForSpeed)
		}
		nonASCII, ascii := countNonASCIIAndASCII(text)
		speechTokens := float64(nonASCII)*seedAudio10NonASCIITokens + float64(ascii)*seedAudio10ASCIITokens
		if speed >= 0.5 && speed < 1.0 {
			speechTokens /= speed
		}
		est := math.Ceil(speechTokens + seedAudio10OverheadTokens)
		if est < seedAudio10MinReserveTokens {
			est = seedAudio10MinReserveTokens
		}
		if est > seedAudio10MaxReserveTokens {
			est = seedAudio10MaxReserveTokens
		}
		return est, true
	}

	if isMiniMaxSpeechModel(info.OriginModelName) || isMiniMaxSpeechModel(upstreamModel) {
		// MiniMax T2A bills each non-ASCII (CJK/full-width) rune as 2 chars and
		// each ASCII rune as 1 char. Sync /v1/audio/speech adaptors also allow
		// metadata.text to overwrite input, so reserve against the larger text.
		weighted := miniMaxWeightedChars(text)
		if audioReq != nil {
			if w := miniMaxWeightedChars(audioReq.Input); w > weighted {
				weighted = w
			}
			if metaText, _ := extractAudioMetadataOverrideTexts(audioReq.Metadata); metaText != "" {
				if w := miniMaxWeightedChars(metaText); w > weighted {
					weighted = w
				}
			}
		}
		if weighted <= 0 {
			weighted = promptTokens
		}
		if weighted < 1 {
			weighted = 1
		}
		return float64(weighted), true
	}

	// Token-priced music generation settles against upstream usage (e.g.
	// TokenHub minimax-music reports total_tokens=100000) rather than prompt
	// character count; fixed-price music takes the usePrice branch above and
	// never enters this helper.
	if isMusicAudioModel(info.OriginModelName) || isMusicAudioModel(upstreamModel) {
		reserve := musicAudioTokenModeReserveTokens
		if strings.EqualFold(strings.TrimSpace(info.OriginModelName), ratio_setting.MurekaMusicV95Model) || strings.EqualFold(strings.TrimSpace(upstreamModel), ratio_setting.MurekaMusicV95Model) {
			// easy-generation and remix-generation consume 300,000 tokens per song;
			// lower-cost modes (lyrics/instrumental 100k, soundtrack 95k) refund unused reserve on settlement.
			reserve = ratio_setting.MurekaMusicV95ReserveTokens
		}
		if float64(promptTokens) > reserve {
			reserve = float64(promptTokens)
		}
		return reserve, true
	}

	// Character-billed TTS models (qwen3-tts-beeftv, OpenAI tts-1*, Volcengine
	// TTS, etc.) set TokenTypeTextNumber on dto.AudioRequest.GetTokenCountMeta().
	// Guard against sync metadata.text / metadata.request.text overrides.
	if meta != nil && meta.TokenType == types.TokenTypeTextNumber {
		chars := promptTokens
		if n := utf8.RuneCountInString(text); n > chars {
			chars = n
		}
		if audioReq != nil {
			if n := utf8.RuneCountInString(audioReq.Input); n > chars {
				chars = n
			}
			metaText, metaReqText := extractAudioMetadataOverrideTexts(audioReq.Metadata)
			if n := utf8.RuneCountInString(metaText); n > chars {
				chars = n
			}
			if n := utf8.RuneCountInString(metaReqText); n > chars {
				chars = n
			}
		}
		if chars < 1 {
			chars = 1
		}
		return float64(chars), true
	}

	// Tokenizer-billed TTS models (e.g. gpt-4o-mini-tts) settle via
	// PostAudioConsumeQuota -> calculateAudioQuota using ratio_setting.GetAudioRatio
	// and GetAudioCompletionRatio even if a token-mode pricebook entry omits
	// audio fields. Reserve against the larger of pricebook and global ratios.
	if info.RelayMode == relayconstant.RelayModeAudioSpeech {
		effAudioRatio := audioRatio
		if r := ratio_setting.GetAudioRatio(info.OriginModelName); r > effAudioRatio {
			effAudioRatio = r
		}
		effAudioCompletionRatio := audioCompletionRatio
		if r := ratio_setting.GetAudioCompletionRatio(info.OriginModelName); r > effAudioCompletionRatio {
			effAudioCompletionRatio = r
		}
		if effAudioRatio > 0 && effAudioCompletionRatio > 0 {
			effectiveText := text
			if audioReq != nil {
				if len(audioReq.Input) > len(effectiveText) {
					effectiveText = audioReq.Input
				}
				if metaText, _ := extractAudioMetadataOverrideTexts(audioReq.Metadata); len(metaText) > len(effectiveText) {
					effectiveText = metaText
				}
			}
			nonASCII, ascii := countNonASCIIAndASCII(effectiveText)
			estSec := float64(nonASCII)*tokenizerTTSNonASCIISeconds + float64(ascii)*tokenizerTTSASCIISeconds + tokenizerTTSPaddingSeconds
			if audioReq != nil && audioReq.Speed != nil && !math.IsNaN(*audioReq.Speed) && !math.IsInf(*audioReq.Speed, 0) && *audioReq.Speed > 0 && *audioReq.Speed < 1.0 {
				speed := *audioReq.Speed
				if speed < tokenizerTTSMinSpeedMultiplier {
					speed = tokenizerTTSMinSpeedMultiplier
				}
				estSec /= speed
			}
			if estSec < tokenizerTTSMinReserveSeconds {
				estSec = tokenizerTTSMinReserveSeconds
			}
			estAudioTokens := math.Ceil(estSec) / 60.0 * tokenizerTTSAudioTokensPerMin
			inputTokens := promptTokens
			if inputTokens < 1 {
				inputTokens = 1
			}
			return math.Ceil(float64(inputTokens) + estAudioTokens*effAudioRatio*effAudioCompletionRatio), true
		}
	}

	return 0, false
}

func isSeedAudio10Model(modelName string) bool {
	switch strings.ToLower(strings.TrimSpace(modelName)) {
	case "seed-audio-1.0", "custom-model-sa-1.0":
		return true
	default:
		return false
	}
}

func isMiniMaxSpeechModel(modelName string) bool {
	m := strings.ToLower(strings.TrimSpace(modelName))
	return strings.HasPrefix(m, "minimax-speech") || strings.HasPrefix(m, "speech-")
}

func isMusicAudioModel(modelName string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(modelName)), "music")
}

func miniMaxWeightedChars(s string) int {
	nonASCII, ascii := countNonASCIIAndASCII(s)
	return nonASCII*2 + ascii
}

func countNonASCIIAndASCII(s string) (nonASCII int, ascii int) {
	for _, r := range s {
		if r > 127 {
			nonASCII++
		} else {
			ascii++
		}
	}
	return nonASCII, ascii
}

func extractAudioMetadataOverrideTexts(raw []byte) (topText string, requestText string) {
	if len(raw) == 0 {
		return "", ""
	}
	var payload struct {
		Text    string `json:"text"`
		Request *struct {
			Text string `json:"text"`
		} `json:"request"`
	}
	if err := common.Unmarshal(raw, &payload); err != nil {
		return "", ""
	}
	if payload.Request != nil {
		requestText = payload.Request.Text
	}
	return payload.Text, requestText
}

func extractSeedAudioMetadataTextPrompt(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var payload struct {
		TextPrompt string `json:"text_prompt"`
	}
	if err := common.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.TextPrompt)
}

func extractSeedAudio10Speed(req *dto.AudioRequest) float64 {
	if req == nil {
		return 1.0
	}
	// Match buildTokenHubSeedAudioRequest precedence: metadata.audio_config.speech_rate
	// takes priority over top-level request.Speed.
	if len(req.Metadata) > 0 {
		var payload struct {
			AudioConfig *struct {
				SpeechRate *float64 `json:"speech_rate"`
			} `json:"audio_config"`
		}
		if err := common.Unmarshal(req.Metadata, &payload); err == nil && payload.AudioConfig != nil && payload.AudioConfig.SpeechRate != nil {
			v := *payload.AudioConfig.SpeechRate
			if !math.IsNaN(v) && !math.IsInf(v, 0) {
				return normalizeSeedAudio10Speed(v)
			}
		}
	}
	if req.Speed != nil && !math.IsNaN(*req.Speed) && !math.IsInf(*req.Speed, 0) {
		return normalizeSeedAudio10Speed(*req.Speed)
	}
	return 1.0
}

func normalizeSeedAudio10Speed(v float64) float64 {
	if v >= 0.5 && v <= 2.0 {
		return v
	}
	converted := 1.0 + v/100.0
	if converted < 0.5 {
		return 0.5
	}
	if converted > 2.0 {
		return 2.0
	}
	return converted
}
