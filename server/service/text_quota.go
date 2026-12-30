package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type textQuotaSummary struct {
	PromptTokens          int
	CompletionTokens      int
	TotalTokens           int
	CacheTokens           int
	CacheCreationTokens   int
	CacheCreationTokens5m int
	CacheCreationTokens1h int
	ImageTokens               int
	AudioTokens               int
	BillableAudioTokens       int
	AudioInputSeparateByRatio bool
	ModelName                 string
	TokenName             string
	UseTimeSeconds        int64
	CompletionRatio       float64
	CacheRatio            float64
	ImageRatio            float64
	AudioRatio            float64
	ModelRatio            float64
	GroupRatio            float64
	BuiltInToolGroupRatio float64
	ModelPrice            float64
	CacheCreationRatio    float64
	CacheCreationRatio5m  float64
	CacheCreationRatio1h  float64
	Quota                 int
	IsClaudeUsageSemantic bool
	UsageSemantic         string
	// PromptExcludesCache is the semantic the settlement math actually used:
	// true when prompt tokens were billed without cache tokens (Anthropic
	// usage, or legacy Claude-derived OpenAI usage with a 5m/1h split).
	PromptExcludesCache      bool
	WebSearchPrice           float64
	WebSearchCallCount       int
	ClaudeWebSearchPrice     float64
	ClaudeWebSearchCallCount int
	FileSearchPrice          float64
	FileSearchCallCount      int
	AudioInputPrice          float64
	ImageGenerationCallPrice float64
	// ContextTokens is the full input context length used to pick a long
	// context tier: prompt plus cache read/write for Claude-style usage, where
	// input_tokens excludes cache; the raw prompt total for OpenAI-style usage.
	ContextTokens         int
	LongContextTier       *ratio_setting.LongContextPriceTier
	LongContextTierFrozen bool
}

// resolveLongContextTier picks the surcharge tier for the request's full input
// context. Cache tokens are added back only when the upstream reports them
// outside prompt_tokens, so a heavily cached prompt cannot drop to a cheaper tier.
func resolveLongContextTier(summary textQuotaSummary, cacheExcludedFromPrompt bool) (int, *ratio_setting.LongContextPriceTier) {
	contextTokens := summary.PromptTokens
	if cacheExcludedFromPrompt {
		contextTokens += summary.CacheTokens + cacheWriteTokensTotal(summary)
	}
	if summary.LongContextTierFrozen {
		if summary.LongContextTier == nil || !summary.LongContextTier.Applies(contextTokens) {
			return contextTokens, nil
		}
		return contextTokens, summary.LongContextTier
	}
	tier, ok := ratio_setting.ResolveLongContextPriceTier(summary.ModelName)
	if !ok || !tier.Applies(contextTokens) {
		return contextTokens, nil
	}
	return contextTokens, &tier
}

func cacheWriteTokensTotal(summary textQuotaSummary) int {
	if summary.CacheCreationTokens5m > 0 || summary.CacheCreationTokens1h > 0 {
		splitCacheWriteTokens := summary.CacheCreationTokens5m + summary.CacheCreationTokens1h
		if summary.CacheCreationTokens > splitCacheWriteTokens {
			return summary.CacheCreationTokens
		}
		return splitCacheWriteTokens
	}
	return summary.CacheCreationTokens
}

func hasBillableTextQuotaActivity(summary textQuotaSummary) bool {
	return summary.TotalTokens != 0 ||
		summary.CacheTokens != 0 ||
		cacheWriteTokensTotal(summary) != 0 ||
		summary.ImageTokens != 0 ||
		summary.AudioTokens != 0 ||
		summary.WebSearchCallCount != 0 ||
		summary.ClaudeWebSearchCallCount != 0 ||
		summary.FileSearchCallCount != 0 ||
		summary.ImageGenerationCallPrice > 0
}

func displayInputTokensTotal(summary textQuotaSummary, usage *dto.Usage) int {
	if summary.IsClaudeUsageSemantic {
		totalInputTokens := summary.PromptTokens + summary.CacheTokens + cacheWriteTokensTotal(summary)
		if totalInputTokens > 0 {
			return totalInputTokens
		}
		return summary.PromptTokens
	}
	if usage != nil && usage.UsageSource != "" && usage.InputTokens > 0 {
		return usage.InputTokens
	}
	return summary.PromptTokens
}

func isLegacyClaudeDerivedOpenAIUsage(relayInfo *relaycommon.RelayInfo, usage *dto.Usage) bool {
	if relayInfo == nil || usage == nil {
		return false
	}
	if relayInfo.GetFinalRequestRelayFormat() == types.RelayFormatClaude {
		return false
	}
	if usage.UsageSource != "" || usage.UsageSemantic != "" {
		return false
	}
	return usage.ClaudeCacheCreation5mTokens > 0 || usage.ClaudeCacheCreation1hTokens > 0
}

func calculateTextQuotaSummary(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage) textQuotaSummary {
	summary := textQuotaSummary{
		ModelName:            relayInfo.OriginModelName,
		TokenName:            ctx.GetString("token_name"),
		UseTimeSeconds:       time.Now().Unix() - relayInfo.StartTime.Unix(),
		CompletionRatio:      relayInfo.PriceData.CompletionRatio,
		CacheRatio:           relayInfo.PriceData.CacheRatio,
		ImageRatio:           relayInfo.PriceData.ImageRatio,
		AudioRatio:           relayInfo.PriceData.AudioRatio,
		ModelRatio:           relayInfo.PriceData.ModelRatio,
		GroupRatio:           relayInfo.PriceData.GroupRatioInfo.GroupRatio,
		ModelPrice:           relayInfo.PriceData.ModelPrice,
		CacheCreationRatio:   relayInfo.PriceData.CacheCreationRatio,
		CacheCreationRatio5m: relayInfo.PriceData.CacheCreation5mRatio,
		CacheCreationRatio1h: relayInfo.PriceData.CacheCreation1hRatio,
		UsageSemantic:        usageSemanticFromUsage(relayInfo, usage),
	}
	summary.IsClaudeUsageSemantic = summary.UsageSemantic == "anthropic"

	if usage == nil {
		usage = &dto.Usage{
			PromptTokens:     relayInfo.GetEstimatePromptTokens(),
			CompletionTokens: 0,
			TotalTokens:      relayInfo.GetEstimatePromptTokens(),
		}
	}

	summary.PromptTokens = usage.PromptTokens
	summary.CompletionTokens = usage.CompletionTokens
	summary.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	summary.CacheTokens = usage.PromptTokensDetails.CachedTokens
	summary.CacheCreationTokens = usage.PromptTokensDetails.GetCacheCreationTokens()
	summary.CacheCreationTokens5m = usage.ClaudeCacheCreation5mTokens
	summary.CacheCreationTokens1h = usage.ClaudeCacheCreation1hTokens
	summary.ImageTokens = usage.PromptTokensDetails.ImageTokens
	summary.AudioTokens = usage.PromptTokensDetails.AudioTokens
	legacyClaudeDerived := isLegacyClaudeDerivedOpenAIUsage(relayInfo, usage)
	isOpenRouterClaudeBilling := relayInfo.ChannelMeta != nil &&
		relayInfo.ChannelType == constant.ChannelTypeOpenRouter &&
		summary.IsClaudeUsageSemantic

	if isOpenRouterClaudeBilling {
		summary.PromptTokens -= summary.CacheTokens
		isUsingCustomSettings := relayInfo.PriceData.UsePrice || hasCustomModelRatio(summary.ModelName, relayInfo.PriceData.ModelRatio)
		if summary.CacheCreationTokens == 0 && relayInfo.PriceData.CacheCreationRatio != 1 && usage.Cost != 0 && !isUsingCustomSettings {
			maybeCacheCreationTokens := CalcOpenRouterCacheCreateTokens(*usage, relayInfo.PriceData)
			if maybeCacheCreationTokens >= 0 && summary.PromptTokens >= maybeCacheCreationTokens {
				summary.CacheCreationTokens = maybeCacheCreationTokens
			}
		}
		summary.PromptTokens -= summary.CacheCreationTokens
	}
	// OpenAI-style prompt_tokens already contains cache tokens; Claude-style
	// input_tokens (including OpenRouter Claude after the subtraction above) do not.
	summary.PromptExcludesCache = summary.IsClaudeUsageSemantic || legacyClaudeDerived
	summary.LongContextTierFrozen = relayInfo.PriceData.LongContextTierFrozen
	if summary.LongContextTierFrozen {
		summary.LongContextTier = relayInfo.PriceData.LongContextTier
	}
	summary.ContextTokens, summary.LongContextTier = resolveLongContextTier(summary, summary.PromptExcludesCache)

	dPromptTokens := decimal.NewFromInt(int64(summary.PromptTokens))
	dCacheTokens := decimal.NewFromInt(int64(summary.CacheTokens))
	dImageTokens := decimal.NewFromInt(int64(summary.ImageTokens))
	dAudioTokens := decimal.NewFromInt(int64(summary.AudioTokens))
	dCompletionTokens := decimal.NewFromInt(int64(summary.CompletionTokens))
	dCachedCreationTokens := decimal.NewFromInt(int64(summary.CacheCreationTokens))
	dCompletionRatio := decimal.NewFromFloat(summary.CompletionRatio)
	dCacheRatio := decimal.NewFromFloat(summary.CacheRatio)
	dImageRatio := decimal.NewFromFloat(summary.ImageRatio)
	dAudioRatio := decimal.NewFromFloat(summary.AudioRatio)
	dModelRatio := decimal.NewFromFloat(summary.ModelRatio)
	dGroupRatio := decimal.NewFromFloat(summary.GroupRatio)
	builtInToolGroupRatio := summary.GroupRatio
	if relayInfo.WalletMarket == model.WalletMarketEnterprise {
		builtInToolGroupRatio = 1
	}
	summary.BuiltInToolGroupRatio = builtInToolGroupRatio
	dBuiltInToolGroupRatio := decimal.NewFromFloat(builtInToolGroupRatio)
	dModelPrice := decimal.NewFromFloat(summary.ModelPrice)
	dCacheCreationRatio := decimal.NewFromFloat(summary.CacheCreationRatio)
	dCacheCreationRatio5m := decimal.NewFromFloat(summary.CacheCreationRatio5m)
	dCacheCreationRatio1h := decimal.NewFromFloat(summary.CacheCreationRatio1h)
	dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)

	ratio := dModelRatio.Mul(dGroupRatio)

	var dWebSearchQuota decimal.Decimal
	if relayInfo.ResponsesUsageInfo != nil {
		if webSearchTool, exists := relayInfo.ResponsesUsageInfo.WebSearchToolInfo(); exists && webSearchTool.CallCount > 0 {
			summary.WebSearchCallCount = webSearchTool.CallCount
			summary.WebSearchPrice = operation_setting.GetWebSearchPricePerThousandForMarket(relayInfo.WalletMarket, summary.ModelName, webSearchTool.SearchContextSize)
			dWebSearchQuota = decimal.NewFromFloat(summary.WebSearchPrice).
				Mul(decimal.NewFromInt(int64(webSearchTool.CallCount))).
				Div(decimal.NewFromInt(1000)).Mul(dBuiltInToolGroupRatio).Mul(dQuotaPerUnit)
		}
	} else if strings.HasSuffix(summary.ModelName, "search-preview") {
		searchContextSize := ctx.GetString("chat_completion_web_search_context_size")
		if searchContextSize == "" {
			searchContextSize = "medium"
		}
		summary.WebSearchCallCount = 1
		summary.WebSearchPrice = operation_setting.GetWebSearchPricePerThousandForMarket(relayInfo.WalletMarket, summary.ModelName, searchContextSize)
		dWebSearchQuota = decimal.NewFromFloat(summary.WebSearchPrice).
			Div(decimal.NewFromInt(1000)).Mul(dBuiltInToolGroupRatio).Mul(dQuotaPerUnit)
	}

	var dClaudeWebSearchQuota decimal.Decimal
	summary.ClaudeWebSearchCallCount = ctx.GetInt("claude_web_search_requests")
	if summary.ClaudeWebSearchCallCount > 0 {
		summary.ClaudeWebSearchPrice = operation_setting.GetClaudeWebSearchPricePerThousandForMarket(relayInfo.WalletMarket)
		dClaudeWebSearchQuota = decimal.NewFromFloat(summary.ClaudeWebSearchPrice).
			Div(decimal.NewFromInt(1000)).Mul(dBuiltInToolGroupRatio).Mul(dQuotaPerUnit).
			Mul(decimal.NewFromInt(int64(summary.ClaudeWebSearchCallCount)))
	}

	var dFileSearchQuota decimal.Decimal
	if relayInfo.ResponsesUsageInfo != nil {
		if fileSearchTool, exists := relayInfo.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolFileSearch]; exists && fileSearchTool.CallCount > 0 {
			summary.FileSearchCallCount = fileSearchTool.CallCount
			summary.FileSearchPrice = operation_setting.GetFileSearchPricePerThousandForMarket(relayInfo.WalletMarket)
			dFileSearchQuota = decimal.NewFromFloat(summary.FileSearchPrice).
				Mul(decimal.NewFromInt(int64(fileSearchTool.CallCount))).
				Div(decimal.NewFromInt(1000)).Mul(dBuiltInToolGroupRatio).Mul(dQuotaPerUnit)
		}
	}

	var dImageGenerationCallQuota decimal.Decimal
	if ctx.GetBool("image_generation_call") {
		summary.ImageGenerationCallPrice = operation_setting.GetGPTImage1PriceOnceCallForMarket(relayInfo.WalletMarket, ctx.GetString("image_generation_call_quality"), ctx.GetString("image_generation_call_size"))
		dImageGenerationCallQuota = decimal.NewFromFloat(summary.ImageGenerationCallPrice).Mul(dBuiltInToolGroupRatio).Mul(dQuotaPerUnit)
	}

	var audioInputQuota decimal.Decimal
	if !relayInfo.PriceData.UsePrice {
		baseTokens := dPromptTokens

		var cachedTokensWithRatio decimal.Decimal
		if !dCacheTokens.IsZero() {
			if !summary.IsClaudeUsageSemantic && !legacyClaudeDerived {
				baseTokens = baseTokens.Sub(dCacheTokens)
			}
			cachedTokensWithRatio = dCacheTokens.Mul(dCacheRatio)
		}

		var cachedCreationTokensWithRatio decimal.Decimal
		hasSplitCacheCreationTokens := summary.CacheCreationTokens5m > 0 || summary.CacheCreationTokens1h > 0
		if !dCachedCreationTokens.IsZero() || hasSplitCacheCreationTokens {
			if !summary.IsClaudeUsageSemantic && !legacyClaudeDerived {
				// OpenAI-style prompt_tokens already includes cache-write tokens.
				// A zero pricebook cache-write rate means "no separate cache-write
				// tier (billed at 1.0x input rate)", so normalize the effective
				// ratio to 1.0 for both settlement math and audit log metadata.
				if dCacheCreationRatio.LessThanOrEqual(decimal.Zero) {
					summary.CacheCreationRatio = 1
					dCacheCreationRatio = decimal.NewFromInt(1)
				}
				baseTokens = baseTokens.Sub(dCachedCreationTokens)
				cachedCreationTokensWithRatio = dCachedCreationTokens.Mul(dCacheCreationRatio)
			} else {
				remaining := summary.CacheCreationTokens - summary.CacheCreationTokens5m - summary.CacheCreationTokens1h
				if remaining < 0 {
					remaining = 0
				}
				cachedCreationTokensWithRatio = decimal.NewFromInt(int64(remaining)).Mul(dCacheCreationRatio)
				cachedCreationTokensWithRatio = cachedCreationTokensWithRatio.Add(decimal.NewFromInt(int64(summary.CacheCreationTokens5m)).Mul(dCacheCreationRatio5m))
				cachedCreationTokensWithRatio = cachedCreationTokensWithRatio.Add(decimal.NewFromInt(int64(summary.CacheCreationTokens1h)).Mul(dCacheCreationRatio1h))
			}
		}

		var imageTokensWithRatio decimal.Decimal
		if !dImageTokens.IsZero() {
			baseTokens = baseTokens.Sub(dImageTokens)
			imageTokensWithRatio = dImageTokens.Mul(dImageRatio)
		}

		var audioTokensWithRatio decimal.Decimal
		if dAudioTokens.GreaterThan(decimal.Zero) && baseTokens.GreaterThan(decimal.Zero) {
			billableAudioTokens := dAudioTokens
			if billableAudioTokens.GreaterThan(baseTokens) {
				billableAudioTokens = baseTokens
			}
			summary.AudioInputPrice = operation_setting.GetGeminiInputAudioPricePerMillionTokensForMarket(relayInfo.WalletMarket, summary.ModelName)
			if summary.AudioInputPrice > 0 {
				summary.BillableAudioTokens = int(billableAudioTokens.IntPart())
				baseTokens = baseTokens.Sub(billableAudioTokens)
				audioInputQuota = decimal.NewFromFloat(summary.AudioInputPrice).
					Div(decimal.NewFromInt(1000000)).Mul(billableAudioTokens).Mul(dBuiltInToolGroupRatio).Mul(dQuotaPerUnit)
			} else if summary.AudioRatio > 0 && summary.AudioRatio != 1 {
				summary.BillableAudioTokens = int(billableAudioTokens.IntPart())
				summary.AudioInputSeparateByRatio = true
				inputTier := 1.0
				if summary.LongContextTier != nil && summary.LongContextTier.InputRatio > 0 {
					inputTier = summary.LongContextTier.InputRatio
				}
				summary.AudioInputPrice = summary.ModelRatio * 2 * summary.AudioRatio * inputTier
				baseTokens = baseTokens.Sub(billableAudioTokens)
				audioTokensWithRatio = billableAudioTokens.Mul(dAudioRatio)
			}
		}

		completionQuota := dCompletionTokens.Mul(dCompletionRatio)
		if tier := summary.LongContextTier; tier != nil {
			dInputTierRatio := decimal.NewFromFloat(tier.InputRatio)
			dCacheTierRatio := decimal.NewFromFloat(tier.CacheRatio)
			baseTokens = baseTokens.Mul(dInputTierRatio)
			imageTokensWithRatio = imageTokensWithRatio.Mul(dInputTierRatio)
			audioTokensWithRatio = audioTokensWithRatio.Mul(dInputTierRatio)
			cachedTokensWithRatio = cachedTokensWithRatio.Mul(dCacheTierRatio)
			cachedCreationTokensWithRatio = cachedCreationTokensWithRatio.Mul(decimal.NewFromFloat(tier.EffectiveCacheCreationRatio()))
			completionQuota = completionQuota.Mul(decimal.NewFromFloat(tier.OutputRatio))
		}
		promptQuota := baseTokens.Add(cachedTokensWithRatio).Add(imageTokensWithRatio).Add(audioTokensWithRatio).Add(cachedCreationTokensWithRatio)
		quotaCalculateDecimal := promptQuota.Add(completionQuota).Mul(ratio)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(dWebSearchQuota)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(dClaudeWebSearchQuota)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(dFileSearchQuota)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(audioInputQuota)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(dImageGenerationCallQuota)

		if len(relayInfo.PriceData.OtherRatios) > 0 {
			for _, otherRatio := range relayInfo.PriceData.OtherRatios {
				quotaCalculateDecimal = quotaCalculateDecimal.Mul(decimal.NewFromFloat(otherRatio))
			}
		}

		if !ratio.IsZero() && quotaCalculateDecimal.LessThanOrEqual(decimal.Zero) {
			quotaCalculateDecimal = decimal.NewFromInt(1)
		}
		summary.Quota = common.QuotaFromDecimal(quotaCalculateDecimal)
	} else {
		quotaCalculateDecimal := dModelPrice.Mul(dQuotaPerUnit).Mul(dGroupRatio)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(dWebSearchQuota)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(dClaudeWebSearchQuota)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(dFileSearchQuota)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(audioInputQuota)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(dImageGenerationCallQuota)
		if len(relayInfo.PriceData.OtherRatios) > 0 {
			for _, otherRatio := range relayInfo.PriceData.OtherRatios {
				quotaCalculateDecimal = quotaCalculateDecimal.Mul(decimal.NewFromFloat(otherRatio))
			}
		}
		if p := relayInfo.PriceData.ImagePricing; p != nil {
			// Reference inputs are charged once per request, independently of n.
			quotaCalculateDecimal = quotaCalculateDecimal.Add(decimal.NewFromFloat(p.ReferencePrice).
				Mul(decimal.NewFromInt(int64(p.ReferenceCount))).Mul(dQuotaPerUnit).Mul(dGroupRatio))
		}
		summary.Quota = common.QuotaFromDecimal(quotaCalculateDecimal)
	}

	if !hasBillableTextQuotaActivity(summary) {
		summary.Quota = 0
	} else if !ratio.IsZero() && summary.Quota == 0 {
		summary.Quota = 1
	}

	return summary
}

func usageSemanticFromUsage(relayInfo *relaycommon.RelayInfo, usage *dto.Usage) string {
	if usage != nil && usage.UsageSemantic != "" {
		return usage.UsageSemantic
	}
	if relayInfo != nil && relayInfo.GetFinalRequestRelayFormat() == types.RelayFormatClaude {
		return "anthropic"
	}
	return "openai"
}

func AttachAdminMetadataToOther(ctx *gin.Context, other map[string]interface{}) {
	if ctx == nil || other == nil {
		return
	}
	raw, ok := common.GetContextKey(ctx, constant.ContextKeyAdminMetadata)
	if !ok || raw == nil {
		return
	}
	sanitized, keep := sanitizeAdminMetadataValue("", raw)
	if !keep {
		return
	}
	adminInfo := map[string]interface{}{}
	if existing, ok := other["admin_info"].(map[string]interface{}); ok {
		for key, value := range existing {
			adminInfo[key] = value
		}
	}
	if sanitizedMap, ok := sanitized.(map[string]any); ok {
		for key, value := range sanitizedMap {
			adminInfo[key] = value
		}
	} else {
		adminInfo["metadata"] = sanitized
	}
	if len(adminInfo) > 0 {
		other["admin_info"] = adminInfo
	}
}

func sanitizeAdminMetadataValue(key string, value any) (any, bool) {
	if isSensitiveAdminMetadataKey(key) {
		return nil, false
	}
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for childKey, childValue := range typed {
			if sanitized, keep := sanitizeAdminMetadataValue(childKey, childValue); keep {
				out[childKey] = sanitized
			}
		}
		return out, len(out) > 0
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			if sanitized, keep := sanitizeAdminMetadataValue("", item); keep {
				out = append(out, sanitized)
			}
		}
		return out, len(out) > 0
	default:
		return value, true
	}
}

func isSensitiveAdminMetadataKey(key string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return false
	}
	for _, marker := range []string{"token", "cookie", "authorization", "profilearn", "profile_arn", "profile arn", "accesskey", "secret"} {
		if strings.Contains(key, marker) {
			return true
		}
	}
	return false
}

// PostTextConsumeQuota settles the request and returns the quota that the
// consume log records, so a caller that also publishes a task-log row can
// show the same number the 使用记录 page shows. Callers that only settle
// ignore the result.
func PostTextConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, extraContent []string) int {
	originUsage := usage
	if usage == nil {
		extraContent = append(extraContent, "上游无计费信息")
	}
	if originUsage != nil {
		ObserveChannelAffinityUsageCacheByRelayFormat(ctx, usage, relayInfo.GetFinalRequestRelayFormat())
	}

	adminRejectReason := common.GetContextKeyString(ctx, constant.ContextKeyAdminRejectReason)
	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)
	hasUsageReceipt := relayInfo != nil && strings.TrimSpace(relayInfo.UsageReceiptId) != ""
	var usageReceiptClaim *model.UsageBillingReceiptClaim
	settlementQuota := summary.Quota
	usageStatsQuota := summary.Quota
	usageReceiptFloorApplied := false

	dBuiltInToolGroupRatio := decimal.NewFromFloat(summary.BuiltInToolGroupRatio)
	if summary.WebSearchCallCount > 0 {
		extraContent = append(extraContent, fmt.Sprintf("Web Search 调用 %d 次，调用花费 %s", summary.WebSearchCallCount, decimal.NewFromFloat(summary.WebSearchPrice).Mul(decimal.NewFromInt(int64(summary.WebSearchCallCount))).Div(decimal.NewFromInt(1000)).Mul(dBuiltInToolGroupRatio).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).String()))
	}
	if summary.ClaudeWebSearchCallCount > 0 {
		extraContent = append(extraContent, fmt.Sprintf("Claude Web Search 调用 %d 次，调用花费 %s", summary.ClaudeWebSearchCallCount, decimal.NewFromFloat(summary.ClaudeWebSearchPrice).Div(decimal.NewFromInt(1000)).Mul(dBuiltInToolGroupRatio).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Mul(decimal.NewFromInt(int64(summary.ClaudeWebSearchCallCount))).String()))
	}
	if summary.FileSearchCallCount > 0 {
		extraContent = append(extraContent, fmt.Sprintf("File Search 调用 %d 次，调用花费 %s", summary.FileSearchCallCount, decimal.NewFromFloat(summary.FileSearchPrice).Mul(decimal.NewFromInt(int64(summary.FileSearchCallCount))).Div(decimal.NewFromInt(1000)).Mul(dBuiltInToolGroupRatio).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).String()))
	}
	if summary.AudioInputPrice > 0 && summary.BillableAudioTokens > 0 {
		audioGroupRatio := dBuiltInToolGroupRatio
		if summary.AudioInputSeparateByRatio {
			audioGroupRatio = decimal.NewFromFloat(summary.GroupRatio)
		}
		extraContent = append(extraContent, fmt.Sprintf("Audio Input 花费 %s", decimal.NewFromFloat(summary.AudioInputPrice).Div(decimal.NewFromInt(1000000)).Mul(decimal.NewFromInt(int64(summary.BillableAudioTokens))).Mul(audioGroupRatio).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).String()))
	}
	if summary.ImageGenerationCallPrice > 0 {
		extraContent = append(extraContent, fmt.Sprintf("Image Generation Call 花费 %s", decimal.NewFromFloat(summary.ImageGenerationCallPrice).Mul(dBuiltInToolGroupRatio).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).String()))
	}

	if !hasBillableTextQuotaActivity(summary) && !hasUsageReceipt {
		extraContent = append(extraContent, "上游没有返回计费信息，无法扣费（可能是上游超时）")
		logger.LogError(ctx, fmt.Sprintf("total tokens is 0, cannot consume quota, userId %d, channelId %d, tokenId %d, model %s， pre-consumed quota %d", relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, summary.ModelName, relayInfo.FinalPreConsumedQuota))
	} else {
		if claim, err := advanceTextUsageReceipt(ctx, relayInfo, summary, model.UsageBillingReceiptStateFinal); err != nil {
			logger.LogError(ctx, "usage receipt claim failed; skipping duplicate-risk settlement: "+err.Error())
			refundUnappliedUsageReceipt(ctx, relayInfo)
			return 0
		} else if claim != nil && !claim.Applied {
			logger.LogInfo(ctx, fmt.Sprintf(
				"usage receipt already settled; refunded replay pre-consume provider=%s receipt=%s",
				relayInfo.UsageReceiptProvider,
				relayInfo.UsageReceiptId,
			))
			refundUnappliedUsageReceipt(ctx, relayInfo)
			return 0
		} else {
			usageReceiptClaim = claim
		}
		if usageReceiptClaim != nil {
			settlementQuota = int(usageReceiptClaim.Delta)
			usageStatsQuota = settlementQuota
			// A negative adjustment has already refunded the ORIGINAL funding
			// transaction atomically with the receipt. B only releases its own
			// admission reserve; never apply that negative delta to B's card.
			if usageReceiptClaim.Refund.Amount > 0 {
				settlementQuota = 0
			}
			if usageReceiptClaim.FloorApplied {
				usageReceiptFloorApplied = true
				summary.Quota = int(usageReceiptClaim.Receipt.Quota)
			}
		}
		if usageReceiptClaim == nil {
			if !isEnterpriseTeamRelay(relayInfo) {
				model.UpdateUserUsedQuotaAndRequestCountForMarket(relayInfo.UserId, relayInfo.WalletMarket, summary.Quota)
			}
			model.UpdateChannelUsedQuota(relayInfo.ChannelId, relayInfo.WalletMarket, summary.Quota)
		}
	}

	settleErr := SettleBilling(ctx, relayInfo, settlementQuota)
	if settleErr != nil {
		logger.LogError(ctx, "error settling billing: "+settleErr.Error())
	}
	if usageReceiptClaim != nil {
		requestCountDelta := 0
		if usageReceiptClaim.Created {
			requestCountDelta = 1
		}
		if !isEnterpriseTeamRelay(relayInfo) {
			model.UpdateUserUsedQuotaAndRequestCountDeltaForMarket(relayInfo.UserId, relayInfo.WalletMarket, usageStatsQuota, requestCountDelta)
		}
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, relayInfo.WalletMarket, usageStatsQuota)
	}

	logModel := summary.ModelName
	if strings.HasPrefix(logModel, "gpt-4-gizmo") {
		logModel = "gpt-4-gizmo-*"
		extraContent = append(extraContent, fmt.Sprintf("模型 %s", summary.ModelName))
	}
	if strings.HasPrefix(logModel, "gpt-4o-gizmo") {
		logModel = "gpt-4o-gizmo-*"
		extraContent = append(extraContent, fmt.Sprintf("模型 %s", summary.ModelName))
	}

	logContent := strings.Join(extraContent, ", ")
	var other map[string]interface{}
	if summary.IsClaudeUsageSemantic {
		other = GenerateClaudeOtherInfo(ctx, relayInfo,
			summary.ModelRatio, summary.GroupRatio, summary.CompletionRatio,
			summary.CacheTokens, summary.CacheRatio,
			summary.CacheCreationTokens, summary.CacheCreationRatio,
			summary.CacheCreationTokens5m, summary.CacheCreationRatio5m,
			summary.CacheCreationTokens1h, summary.CacheCreationRatio1h,
			summary.ModelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	} else {
		other = GenerateTextOtherInfo(ctx, relayInfo, summary.ModelRatio, summary.GroupRatio, summary.CompletionRatio, summary.CacheTokens, summary.CacheRatio, summary.ModelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	}
	if relayInfo.PriceData.ImagePricing != nil {
		other["image_pricing"] = *relayInfo.PriceData.ImagePricing
	}
	// Persist the semantic the settlement actually used. "openai" prompt_tokens
	// include cache tokens; "anthropic" input tokens exclude them. Receipts
	// cannot infer this reliably from the other fields (Claude usage relayed
	// through OpenAI-compatible formats keeps the 5m/1h split under "openai").
	if summary.PromptExcludesCache {
		other["usage_semantic"] = "anthropic"
	} else if summary.UsageSemantic != "" {
		other["usage_semantic"] = summary.UsageSemantic
	}
	if usageReceiptFloorApplied {
		ctx.Set("analytics_usage_incomplete", true)
	}
	if usageReceiptClaim != nil {
		other["usage_estimated"] = false
		other["usage_receipt_state"] = model.UsageBillingReceiptStateFinal
		if usageReceiptFloorApplied {
			other["usage_reconciliation_mode"] = "provisional_floor"
			other["usage_provisional_floor_applied"] = true
		}
	}
	if adminRejectReason != "" {
		other["reject_reason"] = adminRejectReason
	}
	if relayInfo.UsageReceiptId != "" {
		other["usage_receipt_provider"] = relayInfo.UsageReceiptProvider
		other["usage_receipt_id"] = relayInfo.UsageReceiptId
		if relayInfo.UsageReceiptReplay {
			other["usage_receipt_replay"] = true
		}
	}
	if tier := summary.LongContextTier; tier != nil {
		other["long_context_tier"] = map[string]interface{}{
			"threshold_tokens":     tier.ThresholdTokens,
			"context_tokens":       summary.ContextTokens,
			"input_ratio":          tier.InputRatio,
			"output_ratio":         tier.OutputRatio,
			"cache_ratio":          tier.CacheRatio,
			"cache_creation_ratio": tier.EffectiveCacheCreationRatio(),
		}
	}
	if summary.ImageTokens != 0 {
		other["image"] = true
		other["image_ratio"] = summary.ImageRatio
		other["image_output"] = summary.ImageTokens
	}
	if summary.WebSearchCallCount > 0 {
		other["web_search"] = true
		other["web_search_call_count"] = summary.WebSearchCallCount
		other["web_search_price"] = summary.WebSearchPrice
	} else if summary.ClaudeWebSearchCallCount > 0 {
		other["web_search"] = true
		other["web_search_call_count"] = summary.ClaudeWebSearchCallCount
		other["web_search_price"] = summary.ClaudeWebSearchPrice
	}
	if summary.FileSearchCallCount > 0 {
		other["file_search"] = true
		other["file_search_call_count"] = summary.FileSearchCallCount
		other["file_search_price"] = summary.FileSearchPrice
	}
	if summary.AudioInputPrice > 0 && summary.BillableAudioTokens > 0 {
		other["audio_input_seperate_price"] = true
		other["audio_input_token_count"] = summary.BillableAudioTokens
		other["audio_input_price"] = summary.AudioInputPrice
	}
	if summary.ImageGenerationCallPrice > 0 {
		other["image_generation_call"] = true
		other["image_generation_call_price"] = summary.ImageGenerationCallPrice
	}
	if summary.CacheCreationTokens > 0 {
		other["cache_creation_tokens"] = summary.CacheCreationTokens
		other["cache_creation_ratio"] = summary.CacheCreationRatio
	}
	if summary.CacheCreationTokens5m > 0 {
		other["cache_creation_tokens_5m"] = summary.CacheCreationTokens5m
		other["cache_creation_ratio_5m"] = summary.CacheCreationRatio5m
	}
	if summary.CacheCreationTokens1h > 0 {
		other["cache_creation_tokens_1h"] = summary.CacheCreationTokens1h
		other["cache_creation_ratio_1h"] = summary.CacheCreationRatio1h
	}
	cacheWriteTokens := cacheWriteTokensTotal(summary)
	if cacheWriteTokens > 0 {
		// cache_write_tokens: normalized cache creation total for UI display.
		// If split 5m/1h values are present, this is their sum; otherwise it falls back
		// to cache_creation_tokens.
		other["cache_write_tokens"] = cacheWriteTokens
	}
	displayInputTokens := displayInputTokensTotal(summary, usage)
	if displayInputTokens > 0 && displayInputTokens != summary.PromptTokens {
		// input_tokens_total is display-only. prompt_tokens remains the billable normal
		// input bucket, while cache read/write tokens are billed through their own fields.
		other["input_tokens_total"] = displayInputTokens
	}
	AttachAdminMetadataToOther(ctx, other)
	logParams := model.RecordConsumeLogParams{
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     summary.PromptTokens,
		CompletionTokens: summary.CompletionTokens,
		ModelName:        logModel,
		TokenName:        summary.TokenName,
		Quota:            summary.Quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(summary.UseTimeSeconds),
		IsStream:         relayInfo.IsStream,
		Group:            relayInfo.UsingGroup,
		Other:            other,
	}
	if usageReceiptClaim != nil {
		if err := model.UpsertUsageReceiptConsumeLog(ctx, relayInfo.UserId, usageReceiptBillingKey(relayInfo), logParams); err != nil {
			logger.LogError(ctx, "failed to upsert usage receipt consume log: "+err.Error())
		}
		return summary.Quota
	}
	model.RecordConsumeLog(ctx, relayInfo.UserId, logParams)
	return summary.Quota
}

func claimTextUsageReceipt(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, summary textQuotaSummary) (*model.UsageBillingReceiptClaim, error) {
	return advanceTextUsageReceipt(ctx, relayInfo, summary, model.UsageBillingReceiptStateFinal)
}

func advanceTextUsageReceipt(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, summary textQuotaSummary, state string) (*model.UsageBillingReceiptClaim, error) {
	if relayInfo == nil || strings.TrimSpace(relayInfo.UsageReceiptId) == "" {
		return nil, nil
	}
	provider := strings.TrimSpace(relayInfo.UsageReceiptProvider)
	if provider == "" {
		provider = "upstream"
	}
	rawFingerprint := fmt.Sprintf(
		"%d|%d|%s|%d|%d|%d|%d|%d|%d|%d|%d|%d",
		relayInfo.UserId,
		relayInfo.TokenId,
		strings.TrimSpace(summary.ModelName),
		summary.Quota,
		summary.PromptTokens,
		summary.CompletionTokens,
		summary.CacheTokens,
		summary.CacheCreationTokens,
		summary.CacheCreationTokens5m,
		summary.CacheCreationTokens1h,
		summary.ImageTokens,
		summary.AudioTokens,
	)
	fingerprintSum := sha256.Sum256([]byte(rawFingerprint))
	tokenReserved := int64(0)
	if !relayInfo.IsPlayground && relayInfo.TokenId > 0 {
		tokenReserved = int64(relayInfo.FinalPreConsumedQuota)
	}
	receipt := model.UsageBillingReceipt{
		Provider:          provider,
		ReceiptId:         relayInfo.UsageReceiptId,
		Fingerprint:       hex.EncodeToString(fingerprintSum[:]),
		RequestId:         ctx.GetString(common.RequestIdKey),
		FundingRequestId:  relayInfo.RequestId,
		WalletMarket:      relayInfo.WalletMarket,
		FundingTokenQuota: tokenReserved,
		UserId:            relayInfo.UserId,
		TokenId:           relayInfo.TokenId,
		ChannelId:         relayInfo.ChannelId,
		ModelName:         summary.ModelName,
		Quota:             int64(summary.Quota),
		State:             state,
	}
	return model.AdvanceUsageBillingReceipt(receipt)
}

func usageReceiptBillingKey(relayInfo *relaycommon.RelayInfo) string {
	provider := ""
	receiptId := ""
	if relayInfo != nil {
		provider = relayInfo.UsageReceiptProvider
		receiptId = relayInfo.UsageReceiptId
	}
	return model.UsageReceiptBillingKey(provider, receiptId)
}

func refundUnappliedUsageReceipt(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) {
	if relayInfo == nil || relayInfo.Billing == nil {
		return
	}
	if session, ok := relayInfo.Billing.(*BillingSession); ok {
		if err := session.RefundImmediately(ctx); err != nil {
			logger.LogError(ctx, "failed to refund duplicate usage receipt pre-consume: "+err.Error())
		}
		return
	}
	relayInfo.Billing.Refund(ctx)
}
