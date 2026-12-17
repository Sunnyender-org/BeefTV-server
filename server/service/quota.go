package service

import (
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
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
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type TokenDetails struct {
	TextTokens  int
	AudioTokens int
}

type QuotaInfo struct {
	InputDetails  TokenDetails
	OutputDetails TokenDetails
	ModelName     string
	UsePrice      bool
	ModelPrice    float64
	ModelRatio    float64
	GroupRatio    float64
}

func hasCustomModelRatio(modelName string, currentRatio float64) bool {
	defaultRatio, exists := ratio_setting.GetDefaultModelRatioMap()[modelName]
	if !exists {
		return true
	}
	return currentRatio != defaultRatio
}

func calculateAudioQuota(info QuotaInfo) int {
	if info.UsePrice {
		modelPrice := decimal.NewFromFloat(info.ModelPrice)
		quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		groupRatio := decimal.NewFromFloat(info.GroupRatio)

		quota := modelPrice.Mul(quotaPerUnit).Mul(groupRatio)
		return common.QuotaFromDecimal(quota)
	}

	completionRatio := decimal.NewFromFloat(ratio_setting.GetCompletionRatio(info.ModelName))
	audioRatio := decimal.NewFromFloat(ratio_setting.GetAudioRatio(info.ModelName))
	audioCompletionRatio := decimal.NewFromFloat(ratio_setting.GetAudioCompletionRatio(info.ModelName))

	groupRatio := decimal.NewFromFloat(info.GroupRatio)
	modelRatio := decimal.NewFromFloat(info.ModelRatio)
	ratio := groupRatio.Mul(modelRatio)

	inputTextTokens := decimal.NewFromInt(int64(info.InputDetails.TextTokens))
	outputTextTokens := decimal.NewFromInt(int64(info.OutputDetails.TextTokens))
	inputAudioTokens := decimal.NewFromInt(int64(info.InputDetails.AudioTokens))
	outputAudioTokens := decimal.NewFromInt(int64(info.OutputDetails.AudioTokens))

	quota := decimal.Zero
	quota = quota.Add(inputTextTokens)
	quota = quota.Add(outputTextTokens.Mul(completionRatio))
	quota = quota.Add(inputAudioTokens.Mul(audioRatio))
	quota = quota.Add(outputAudioTokens.Mul(audioRatio).Mul(audioCompletionRatio))

	quota = quota.Mul(ratio)

	// If ratio is not zero and quota is less than or equal to zero, set quota to 1
	if !ratio.IsZero() && quota.LessThanOrEqual(decimal.Zero) {
		quota = decimal.NewFromInt(1)
	}

	return common.QuotaFromDecimal(quota)
}

func PreWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage) error {
	if relayInfo.UsePrice {
		return nil
	}
	var userQuota int
	var teamAvailable int64
	isTeam := isEnterpriseTeamRelay(relayInfo)
	if isTeam {
		state, err := model.GetBeefTVTeamBillingState(relayInfo.TeamID, relayInfo.UserId, time.Now())
		if err != nil {
			return err
		}
		if model.TeamModelExcluded(state.Member.ExcludedModels, relayInfo.OriginModelName) {
			return model.ErrBeefTVTeamModelExcluded
		}
		teamAvailable = state.EffectiveQuota
		userQuota = clampQuotaInt64ToInt(teamAvailable)
	} else {
		var err error
		userQuota, err = model.GetUserQuotaForMarket(relayInfo.UserId, relayInfo.WalletMarket, false)
		if err != nil {
			return err
		}
	}
	relayInfo.UserQuota = userQuota

	token, err := model.GetTokenByKey(strings.TrimPrefix(relayInfo.TokenKey, "sk-"), false)
	if err != nil {
		return err
	}

	modelName := relayInfo.OriginModelName
	textInputTokens := usage.InputTokenDetails.TextTokens
	textOutTokens := usage.OutputTokenDetails.TextTokens
	audioInputTokens := usage.InputTokenDetails.AudioTokens
	audioOutTokens := usage.OutputTokenDetails.AudioTokens
	groupRatio := ratio_setting.GetGroupRatio(relayInfo.UsingGroup)
	modelRatio, _, _ := ratio_setting.GetModelRatio(modelName)

	autoGroup, exists := common.GetContextKey(ctx, constant.ContextKeyAutoGroup)
	if exists {
		groupRatio = ratio_setting.GetGroupRatio(autoGroup.(string))
		log.Printf("final group ratio: %f", groupRatio)
		relayInfo.UsingGroup = autoGroup.(string)
	}

	actualGroupRatio := groupRatio
	userGroupRatio, ok := ratio_setting.GetGroupGroupRatio(relayInfo.UserGroup, relayInfo.UsingGroup)
	if ok {
		actualGroupRatio = userGroupRatio
	}

	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  modelName,
		UsePrice:   relayInfo.UsePrice,
		ModelRatio: modelRatio,
		GroupRatio: actualGroupRatio,
	}

	quota := calculateAudioQuota(quotaInfo)

	if isTeam {
		if teamAvailable < int64(quota) {
			return model.ErrBeefTVTeamQuotaInsufficient
		}
	} else if userQuota < quota {
		return fmt.Errorf("user quota is not enough, user quota: %s, need quota: %s", logger.FormatQuota(userQuota), logger.FormatQuota(quota))
	}

	if !token.UnlimitedQuota && token.RemainQuota < quota {
		return fmt.Errorf("%w: token remain quota: %s, need quota: %s", model.ErrTokenQuotaInsufficient, logger.FormatQuota(token.RemainQuota), logger.FormatQuota(quota))
	}

	if isTeam {
		now := time.Now()
		bm, err := model.DecreaseTeamQuotaStrict(relayInfo.TeamID, relayInfo.UserId, int64(quota), now)
		if err != nil {
			return err
		}
		relayInfo.BillingSource = BillingSourceTeam
		relayInfo.TeamBillingMonth = bm
		if !relayInfo.IsPlayground && quota > 0 {
			if err := model.DecreaseTokenQuota(relayInfo.TokenId, relayInfo.TokenKey, quota); err != nil {
				_ = model.RefundTeamQuota(relayInfo.TeamID, relayInfo.UserId, int64(quota), bm, true, now)
				return err
			}
		}
		logger.LogInfo(ctx, "realtime streaming team consume quota success, quota: "+fmt.Sprintf("%d", quota))
		return nil
	}

	err = PostConsumeQuota(relayInfo, quota, 0, true)
	if err != nil {
		return err
	}
	logger.LogInfo(ctx, "realtime streaming consume quota success, quota: "+fmt.Sprintf("%d", quota))
	return nil
}

func PostWssConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelName string,
	usage *dto.RealtimeUsage, extraContent string) {

	useTimeSeconds := time.Now().Unix() - relayInfo.StartTime.Unix()
	textInputTokens := usage.InputTokenDetails.TextTokens
	textOutTokens := usage.OutputTokenDetails.TextTokens

	audioInputTokens := usage.InputTokenDetails.AudioTokens
	audioOutTokens := usage.OutputTokenDetails.AudioTokens

	tokenName := ctx.GetString("token_name")
	completionRatio := decimal.NewFromFloat(ratio_setting.GetCompletionRatio(modelName))
	audioRatio := decimal.NewFromFloat(ratio_setting.GetAudioRatio(relayInfo.OriginModelName))
	audioCompletionRatio := decimal.NewFromFloat(ratio_setting.GetAudioCompletionRatio(modelName))

	modelRatio := relayInfo.PriceData.ModelRatio
	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	modelPrice := relayInfo.PriceData.ModelPrice
	usePrice := relayInfo.PriceData.UsePrice

	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  modelName,
		UsePrice:   usePrice,
		ModelRatio: modelRatio,
		GroupRatio: groupRatio,
	}

	quota := calculateAudioQuota(quotaInfo)

	totalTokens := usage.TotalTokens
	var logContent string
	if !usePrice {
		logContent = fmt.Sprintf("模型倍率 %.2f，补全倍率 %.2f，音频倍率 %.2f，音频补全倍率 %.2f，分组倍率 %.2f",
			modelRatio, completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), groupRatio)
	} else {
		logContent = fmt.Sprintf("模型价格 %.2f，分组倍率 %.2f", modelPrice, groupRatio)
	}

	// record all the consume log even if quota is 0
	if totalTokens == 0 {
		// in this case, must be some error happened
		// we cannot just return, because we may have to return the pre-consumed quota
		quota = 0
		logContent += fmt.Sprintf("（可能是上游超时）")
		logger.LogError(ctx, fmt.Sprintf("total tokens is 0, cannot consume quota, userId %d, channelId %d, "+
			"tokenId %d, model %s， pre-consumed quota %d", relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, modelName, relayInfo.FinalPreConsumedQuota))
	} else {
		if !isEnterpriseTeamRelay(relayInfo) {
			model.UpdateUserUsedQuotaAndRequestCountForMarket(relayInfo.UserId, relayInfo.WalletMarket, quota)
		}
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, relayInfo.WalletMarket, quota)
	}

	logModel := modelName
	if extraContent != "" {
		logContent += ", " + extraContent
	}
	other := GenerateWssOtherInfo(ctx, relayInfo, usage, modelRatio, groupRatio,
		completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     usage.InputTokens,
		CompletionTokens: usage.OutputTokens,
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		IsStream:         relayInfo.IsStream,
		Group:            relayInfo.UsingGroup,
		Other:            other,
	})
}

func CalcOpenRouterCacheCreateTokens(usage dto.Usage, priceData types.PriceData) int {
	if priceData.CacheCreationRatio == 1 {
		return 0
	}
	quotaPrice := priceData.ModelRatio / common.QuotaPerUnit
	promptCacheCreatePrice := quotaPrice * priceData.CacheCreationRatio
	promptCacheReadPrice := quotaPrice * priceData.CacheRatio
	completionPrice := quotaPrice * priceData.CompletionRatio

	cost, _ := usage.Cost.(float64)
	totalPromptTokens := float64(usage.PromptTokens)
	completionTokens := float64(usage.CompletionTokens)
	promptCacheReadTokens := float64(usage.PromptTokensDetails.CachedTokens)

	return int(math.Round((cost -
		totalPromptTokens*quotaPrice +
		promptCacheReadTokens*(quotaPrice-promptCacheReadPrice) -
		completionTokens*completionPrice) /
		(promptCacheCreatePrice - quotaPrice)))
}

func PostAudioConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, extraContent string) {

	useTimeSeconds := time.Now().Unix() - relayInfo.StartTime.Unix()
	textInputTokens := usage.PromptTokensDetails.TextTokens
	textOutTokens := usage.CompletionTokenDetails.TextTokens

	audioInputTokens := usage.PromptTokensDetails.AudioTokens
	audioOutTokens := usage.CompletionTokenDetails.AudioTokens

	tokenName := ctx.GetString("token_name")
	completionRatio := decimal.NewFromFloat(ratio_setting.GetCompletionRatio(relayInfo.OriginModelName))
	audioRatio := decimal.NewFromFloat(ratio_setting.GetAudioRatio(relayInfo.OriginModelName))
	audioCompletionRatio := decimal.NewFromFloat(ratio_setting.GetAudioCompletionRatio(relayInfo.OriginModelName))

	modelRatio := relayInfo.PriceData.ModelRatio
	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	modelPrice := relayInfo.PriceData.ModelPrice
	usePrice := relayInfo.PriceData.UsePrice

	quotaInfo := QuotaInfo{
		InputDetails: TokenDetails{
			TextTokens:  textInputTokens,
			AudioTokens: audioInputTokens,
		},
		OutputDetails: TokenDetails{
			TextTokens:  textOutTokens,
			AudioTokens: audioOutTokens,
		},
		ModelName:  relayInfo.OriginModelName,
		UsePrice:   usePrice,
		ModelRatio: modelRatio,
		GroupRatio: groupRatio,
	}

	quota := calculateAudioQuota(quotaInfo)

	totalTokens := usage.TotalTokens
	var logContent string
	if !usePrice {
		logContent = fmt.Sprintf("模型倍率 %.2f，补全倍率 %.2f，音频倍率 %.2f，音频补全倍率 %.2f，分组倍率 %.2f",
			modelRatio, completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), groupRatio)
	} else {
		logContent = fmt.Sprintf("模型价格 %.2f，分组倍率 %.2f", modelPrice, groupRatio)
	}

	// record all the consume log even if quota is 0
	if totalTokens == 0 {
		// in this case, must be some error happened
		// we cannot just return, because we may have to return the pre-consumed quota
		quota = 0
		logContent += fmt.Sprintf("（可能是上游超时）")
		logger.LogError(ctx, fmt.Sprintf("total tokens is 0, cannot consume quota, userId %d, channelId %d, "+
			"tokenId %d, model %s， pre-consumed quota %d", relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, relayInfo.OriginModelName, relayInfo.FinalPreConsumedQuota))
	} else {
		if !isEnterpriseTeamRelay(relayInfo) {
			model.UpdateUserUsedQuotaAndRequestCountForMarket(relayInfo.UserId, relayInfo.WalletMarket, quota)
		}
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, relayInfo.WalletMarket, quota)
	}

	if err := SettleBilling(ctx, relayInfo, quota); err != nil {
		logger.LogError(ctx, "error settling billing: "+err.Error())
	}

	logModel := relayInfo.OriginModelName
	if extraContent != "" {
		logContent += ", " + extraContent
	}
	other := GenerateAudioOtherInfo(ctx, relayInfo, usage, modelRatio, groupRatio,
		completionRatio.InexactFloat64(), audioRatio.InexactFloat64(), audioCompletionRatio.InexactFloat64(), modelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:        relayInfo.ChannelId,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		ModelName:        logModel,
		TokenName:        tokenName,
		Quota:            quota,
		Content:          logContent,
		TokenId:          relayInfo.TokenId,
		UseTimeSeconds:   int(useTimeSeconds),
		IsStream:         relayInfo.IsStream,
		Group:            relayInfo.UsingGroup,
		Other:            other,
	})
}

func PreConsumeTokenQuota(relayInfo *relaycommon.RelayInfo, quota int) error {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if relayInfo.IsPlayground {
		return nil
	}
	//if relayInfo.TokenUnlimited {
	//	return nil
	//}
	token, err := model.GetTokenByKey(relayInfo.TokenKey, false)
	if err != nil {
		return err
	}
	if !relayInfo.TokenUnlimited && token.RemainQuota < quota {
		return fmt.Errorf("%w: token remain quota: %s, need quota: %s", model.ErrTokenQuotaInsufficient, logger.FormatQuota(token.RemainQuota), logger.FormatQuota(quota))
	}
	err = model.DecreaseTokenQuota(relayInfo.TokenId, relayInfo.TokenKey, quota)
	if err != nil {
		return err
	}
	return nil
}

func PostConsumeQuota(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int, sendEmail bool) (err error) {
	return postConsumeQuota(relayInfo, quota, preConsumedQuota, sendEmail, false)
}

// PostConsumeQuotaWallet forces the deduction onto the user's wallet quota regardless of
// relayInfo.BillingSource. Used by side-channel charges (e.g. violation fee) that must never
// consume a user's subscription / monthly-card balance.
func PostConsumeQuotaWallet(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int, sendEmail bool) error {
	return postConsumeQuota(relayInfo, quota, preConsumedQuota, sendEmail, true)
}

func postConsumeQuota(relayInfo *relaycommon.RelayInfo, quota int, preConsumedQuota int, sendEmail bool, forceWallet bool) (err error) {
	hadPositivePreQuota := relayInfo != nil && relayInfo.UserQuota > 0
	preBalance := 0
	if relayInfo != nil {
		preBalance = relayInfo.UserQuota
	}

	// 1) Consume from team shared pool, wallet quota, OR subscription item.
	useTeam := isEnterpriseTeamRelay(relayInfo)
	useSubscription := !useTeam && !forceWallet && relayInfo != nil && relayInfo.BillingSource == BillingSourceSubscription
	if useTeam {
		if quota != 0 {
			now := time.Now()
			billingMonth := relayInfo.TeamBillingMonth
			if billingMonth == "" {
				if !relayInfo.StartTime.IsZero() {
					billingMonth = model.BeefTVBillingMonthCST(relayInfo.StartTime)
				} else {
					billingMonth = model.BeefTVBillingMonthCST(now)
				}
			}
			if err := model.AdjustTeamQuotaSettlement(relayInfo.TeamID, relayInfo.UserId, int64(quota), billingMonth, 0, now); err != nil {
				return err
			}
		}
		relayInfo.BillingSource = BillingSourceTeam
	} else if useSubscription {
		if relayInfo.SubscriptionId == 0 {
			return errors.New("subscription id is missing")
		}
		delta := int64(quota)
		if delta != 0 {
			if err := model.PostConsumeUserSubscriptionDelta(relayInfo.SubscriptionId, delta); err != nil {
				return err
			}
			relayInfo.SubscriptionPostDelta += delta
		}
	} else {
		// Wallet settle path. The upstream model already ran, so charge the
		// complete actual delta even when this market wallet becomes negative.
		if quota > 0 {
			err = model.DecreaseUserQuotaForMarket(relayInfo.UserId, relayInfo.WalletMarket, quota)
		} else {
			err = model.IncreaseUserQuotaForMarket(relayInfo.UserId, relayInfo.WalletMarket, -quota)
		}
		if err != nil {
			return err
		}
		if relayInfo != nil && hadPositivePreQuota {
			relayInfo.UserQuota = preBalance - (quota + preConsumedQuota)
		}
	}

	if !relayInfo.IsPlayground {
		if quota > 0 {
			err = model.DecreaseTokenQuota(relayInfo.TokenId, relayInfo.TokenKey, quota)
		} else {
			err = model.IncreaseTokenQuota(relayInfo.TokenId, relayInfo.TokenKey, -quota)
		}
		if err != nil {
			return err
		}
	}

	if sendEmail && !useTeam {
		actualTotal := quota + preConsumedQuota
		if actualTotal != 0 {
			if useSubscription {
				PublishQuotaSettlementAlert(buildRelaySettlementAlertEvent(relayInfo, actualTotal))
			} else {
				settingCopy := relayInfo.UserSetting
				var walletAfter *int
				if hadPositivePreQuota {
					after := preBalance - actualTotal
					walletAfter = &after
				}
				PublishQuotaSettlementAlert(model.QuotaSettlementEvent{
					UserID:        relayInfo.UserId,
					UserEmail:     relayInfo.UserEmail,
					UserSetting:   &settingCopy,
					Market:        relayInfo.WalletMarket,
					SiteBrand:     relayInfo.SiteBrand,
					BillingSource: BillingSourceWallet,
					WalletAfter:   walletAfter,
				})
			}
		}
	}

	return nil
}

func init() {
	model.TaskBillingSettledHook = PublishQuotaSettlementAlert
}

func EffectiveQuotaWarningThreshold(userSetting dto.UserSetting) int {
	if userSetting.QuotaWarningDisabled {
		return 0
	}
	if userSetting.QuotaWarningThreshold > 0 {
		return int(userSetting.QuotaWarningThreshold)
	}
	return common.EffectiveDefaultQuotaRemindThreshold()
}

func formatEmailWalletQuota(market string, quota int) string {
	sign := ""
	value := float64(quota) / common.QuotaPerUnit
	if value < 0 {
		sign = "-"
		value = -value
	}
	prefix := "$"
	switch market {
	case model.WalletMarketEnterprise:
		prefix = "¥"
	case model.WalletMarketGlobal:
		prefix = "$"
	default:
		switch operation_setting.GetQuotaDisplayType() {
		case operation_setting.QuotaDisplayTypeCNY:
			prefix = "¥"
			value *= operation_setting.USDExchangeRate
		case operation_setting.QuotaDisplayTypeCustom:
			symbol := operation_setting.GetGeneralSetting().CustomCurrencySymbol
			if symbol == "" {
				symbol = "¤"
			}
			rate := operation_setting.GetGeneralSetting().CustomCurrencyExchangeRate
			if rate <= 0 {
				rate = 1
			}
			prefix = symbol
			value *= rate
		case operation_setting.QuotaDisplayTypeTokens:
			return strconv.Itoa(quota)
		}
	}
	formatted := strconv.FormatFloat(value, 'f', 4, 64)
	if dot := strings.IndexByte(formatted, '.'); dot >= 0 {
		for len(formatted)-1-dot > 2 && formatted[len(formatted)-1] == '0' {
			formatted = formatted[:len(formatted)-1]
		}
	}
	return sign + prefix + formatted
}

func quotaNotifyTopUpLink(userID int, walletMarket string, siteBrand string) string {
	if walletMarket == model.WalletMarketEnterprise {
		if siteBrand == "beeftv" || (siteBrand == "" && accountEmailAudience(userID) == "beeftv") {
			return constant.BeefTVCNOrigin + "/console/topup"
		}
		return strings.TrimRight(SiteContextForMarket(walletMarket).AppOrigin, "/") + "/console/topup"
	}
	if walletMarket == model.WalletMarketGlobal {
		return strings.TrimRight(SiteContextForMarket(walletMarket).AppOrigin, "/") + "/console/topup"
	}
	if base := strings.TrimRight(system_setting.ServerAddress, "/"); base != "" {
		return base + "/console/topup"
	}
	return strings.TrimRight(SiteContextForMarket(model.WalletMarketDomestic).AppOrigin, "/") + "/console/topup"
}

func buildQuotaExceedNotify(prompt string, formattedBalance string, topUpLink string, notifyType string) dto.Notify {
	if notifyType == "" {
		notifyType = dto.NotifyTypeEmail
	}
	var content string
	var values []interface{}
	if notifyType == dto.NotifyTypeBark {
		content = "{{value}}，剩余额度：{{value}}，请及时充值"
		values = []interface{}{prompt, formattedBalance}
	} else if notifyType == dto.NotifyTypeGotify {
		content = "{{value}}，当前剩余额度为 {{value}}，请及时充值。"
		values = []interface{}{prompt, formattedBalance}
	} else {
		content = "{{value}}，当前剩余额度为 {{value}}，为了不影响您的使用，请及时充值。<br/>充值链接：<a href='{{value}}'>{{value}}</a>"
		values = []interface{}{prompt, formattedBalance, topUpLink, topUpLink}
	}
	return dto.NewNotify(dto.NotifyTypeQuotaExceed, prompt, content, values)
}

func validateQuotaNotifyRecipient(userID int, userEmail string, userSetting dto.UserSetting) (notifyType string, ok bool) {
	notifyType = userSetting.NotifyType
	if notifyType == "" {
		notifyType = dto.NotifyTypeEmail
	}
	switch notifyType {
	case dto.NotifyTypeEmail:
		if strings.TrimSpace(userSetting.NotificationEmail) == "" && strings.TrimSpace(userEmail) == "" {
			auditTransactionalEmail("notify_"+dto.NotifyTypeQuotaExceed, userID, "", "skipped_empty_recipient", nil)
			return notifyType, false
		}
	case dto.NotifyTypeWebhook:
		if strings.TrimSpace(userSetting.WebhookUrl) == "" {
			return notifyType, false
		}
	case dto.NotifyTypeBark:
		if strings.TrimSpace(userSetting.BarkUrl) == "" {
			return notifyType, false
		}
	case dto.NotifyTypeGotify:
		if strings.TrimSpace(userSetting.GotifyUrl) == "" || strings.TrimSpace(userSetting.GotifyToken) == "" {
			return notifyType, false
		}
	}
	return notifyType, true
}

func effectiveQuotaAlertSettingForMarket(market string, userSetting dto.UserSetting) dto.UserSetting {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case model.WalletMarketGlobal, model.WalletMarketEnterprise:
		userSetting.NotifyType = dto.NotifyTypeEmail
		userSetting.NotificationEmail = ""
	}
	return userSetting
}

func walletAlertShortCircuitMargin() int {
	margin := int(common.QuotaPerUnit)
	if margin <= 0 {
		margin = 500_000
	}
	return margin
}

func evaluateSubscriptionQuotaBelowThreshold(userSetting dto.UserSetting, sub *model.SubscriptionSettlementSnapshot, margin int64) (remaining int64, effectiveThreshold int64, below bool) {
	if sub == nil || sub.AmountTotal <= 0 || sub.Consumed <= 0 {
		return 0, 0, false
	}
	threshold := EffectiveQuotaWarningThreshold(userSetting)
	if threshold <= 0 {
		return 0, 0, false
	}
	effectiveThreshold = int64(threshold)
	if effectiveThreshold >= sub.AmountTotal {
		effectiveThreshold = sub.AmountTotal / 5
	}
	if effectiveThreshold <= 0 {
		return 0, 0, false
	}
	remaining = sub.AmountTotal - sub.UsedAfter
	if margin < 0 {
		margin = 0
	}
	return remaining, effectiveThreshold, remaining < effectiveThreshold+margin
}

// PublishQuotaSettlementAlert is the single post-settlement notification owner
// for both wallet and subscription low-balance alerts across all consumption paths.
func PublishQuotaSettlementAlert(event model.QuotaSettlementEvent) {
	if event.UserID <= 0 {
		return
	}
	source := strings.TrimSpace(event.BillingSource)
	if source == "" {
		source = BillingSourceWallet
	}
	if source == model.OnlineTaskFundingSourceFree {
		return
	}
	market := strings.TrimSpace(event.Market)
	if market == "" {
		market = model.WalletMarketDomestic
	}

	if (source == BillingSourceSubscription || source == BillingSourceComposite) && event.Subscription != nil {
		shouldCheckSub := true
		if event.UserSetting != nil {
			_, _, shouldCheckSub = evaluateSubscriptionQuotaBelowThreshold(*event.UserSetting, event.Subscription, int64(walletAlertShortCircuitMargin()))
		}
		if shouldCheckSub {
			subCopy := *event.Subscription
			eventCopy := event
			eventCopy.Market = market
			eventCopy.Subscription = &subCopy
			gopool.Go(func() {
				dispatchSubscriptionQuotaAlert(eventCopy)
			})
		}
	}

	if source == BillingSourceSubscription || source == BillingSourceTeam {
		return
	}
	if event.UserSetting != nil {
		threshold := EffectiveQuotaWarningThreshold(*event.UserSetting)
		if threshold <= 0 {
			return
		}
		if event.WalletAfter != nil && *event.WalletAfter >= threshold+walletAlertShortCircuitMargin() {
			return
		}
	}
	CheckAndSendWalletQuotaNotifyAsync(event.UserID, market, event.SiteBrand)
}

func dispatchSubscriptionQuotaAlert(event model.QuotaSettlementEvent) {
	if event.UserID <= 0 || event.Subscription == nil || model.DB == nil {
		return
	}
	market := strings.TrimSpace(event.Market)
	if market == "" {
		market = model.WalletMarketDomestic
	}
	var user model.User
	err := model.DB.Select("id", "email", "status", "setting").First(&user, event.UserID).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			common.SysError(fmt.Sprintf("failed to load user %d for subscription quota notify: %s", event.UserID, err.Error()))
		}
		return
	}
	if user.Status != common.UserStatusEnabled {
		return
	}
	userEmail := user.Email
	userSetting := effectiveQuotaAlertSettingForMarket(market, user.GetSetting())
	_, _, below := evaluateSubscriptionQuotaBelowThreshold(userSetting, event.Subscription, int64(walletAlertShortCircuitMargin()))
	if !below {
		return
	}
	notifyType, ok := validateQuotaNotifyRecipient(event.UserID, userEmail, userSetting)
	if !ok {
		return
	}
	userThreshold := EffectiveQuotaWarningThreshold(userSetting)
	claimed, claimToken, periodKey, verifiedRemaining, claimErr := model.ClaimSubscriptionQuotaAlert(
		event.Subscription.SubscriptionID,
		event.UserID,
		event.Subscription.Pooled,
		userThreshold,
	)
	if claimErr != nil {
		common.SysError(fmt.Sprintf("failed to claim subscription quota notify slot for user %d: %s", event.UserID, claimErr.Error()))
		return
	}
	if !claimed {
		return
	}

	prompt := "您的订阅额度即将用尽"
	topUpLink := quotaNotifyTopUpLink(event.UserID, market, event.SiteBrand)
	balance := formatEmailWalletQuota(market, int(verifiedRemaining))
	notifyData := buildQuotaExceedNotify(prompt, balance, topUpLink, notifyType)
	if err := NotifyUser(event.UserID, userEmail, userSetting, notifyData, market, event.SiteBrand); err != nil {
		if releaseErr := model.ReleaseSubscriptionQuotaAlert(
			event.UserID,
			claimToken,
			periodKey,
			userThreshold,
		); releaseErr != nil {
			common.SysError(fmt.Sprintf("failed to release subscription quota alert slot for user %d: %s", event.UserID, releaseErr.Error()))
		}
		common.SysError(fmt.Sprintf("failed to send subscription quota notify to user %d: %s", event.UserID, err.Error()))
	}
}

func CheckAndSendWalletQuotaNotifyAsync(userID int, walletMarket string, siteBrand string) {
	if userID <= 0 {
		return
	}
	gopool.Go(func() {
		if err := CheckAndSendWalletQuotaNotify(userID, walletMarket, siteBrand); err != nil {
			common.SysError(fmt.Sprintf("failed to send quota notify to user %d: %s", userID, err.Error()))
		}
	})
}

func CheckAndSendWalletQuotaNotify(userID int, walletMarket string, siteBrand string) error {
	if userID <= 0 || model.DB == nil {
		return nil
	}
	alertCtx, err := model.GetUserQuotaAlertContext(userID, walletMarket)
	if err != nil {
		return err
	}
	if alertCtx == nil || alertCtx.Status != common.UserStatusEnabled {
		return nil
	}
	userSetting := effectiveQuotaAlertSettingForMarket(walletMarket, alertCtx.Setting)
	threshold := EffectiveQuotaWarningThreshold(userSetting)
	if threshold <= 0 {
		return nil
	}
	if alertCtx.Quota >= threshold && alertCtx.NotifiedAt == 0 && alertCtx.NotifiedThreshold == 0 {
		return nil
	}
	notifyType, ok := validateQuotaNotifyRecipient(userID, alertCtx.Email, userSetting)
	if !ok {
		return nil
	}

	claimed, claimToken, currentQuota, err := model.ClaimWalletQuotaAlert(
		userID,
		walletMarket,
		threshold,
		alertCtx.Quota,
		alertCtx.NotifiedAt,
		alertCtx.NotifiedThreshold,
	)
	if err != nil || !claimed {
		return err
	}

	prompt := "您的额度即将用尽"
	topUpLink := quotaNotifyTopUpLink(userID, walletMarket, siteBrand)
	balance := formatEmailWalletQuota(walletMarket, currentQuota)
	notifyData := buildQuotaExceedNotify(prompt, balance, topUpLink, notifyType)
	if err := NotifyUser(userID, alertCtx.Email, userSetting, notifyData, walletMarket, siteBrand); err != nil {
		if releaseErr := model.ReleaseWalletQuotaAlert(userID, walletMarket, claimToken, threshold); releaseErr != nil {
			common.SysError(fmt.Sprintf("failed to release quota alert slot for user %d: %s", userID, releaseErr.Error()))
		}
		return err
	}
	return nil
}

func checkAndSendSubscriptionQuotaNotify(relayInfo *relaycommon.RelayInfo) {
	if relayInfo == nil {
		return
	}
	PublishQuotaSettlementAlert(buildRelaySettlementAlertEvent(relayInfo, 0))
}
