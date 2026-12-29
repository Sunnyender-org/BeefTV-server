package controller

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

var completionRatioMetaOptionKeys = []string{
	"ModelPrice",
	"ModelRatio",
	"CompletionRatio",
	"CacheRatio",
	"CreateCacheRatio",
	"ImageRatio",
	"AudioRatio",
	"AudioCompletionRatio",
}

var validateAnywayConfiguration = service.ValidateAnywayConfiguration

func isMaskablePaymentSecretOptionKey(key string) bool {
	return strings.HasPrefix(key, "zpay_setting.") || strings.HasPrefix(key, "Infini") ||
		strings.HasPrefix(key, "Stripe") ||
		strings.HasPrefix(key, "Creem") ||
		strings.HasPrefix(key, "PayPal") ||
		strings.HasPrefix(key, "GlobalAnyway") ||
		strings.HasPrefix(key, "Waffo")
}

func collectModelNamesFromOptionValue(raw string, modelNames map[string]struct{}) {
	if strings.TrimSpace(raw) == "" {
		return
	}

	var parsed map[string]any
	if err := common.UnmarshalJsonStr(raw, &parsed); err != nil {
		return
	}

	for modelName := range parsed {
		modelNames[modelName] = struct{}{}
	}
}

func buildCompletionRatioMetaValue(optionValues map[string]string) string {
	modelNames := make(map[string]struct{})
	for _, key := range completionRatioMetaOptionKeys {
		collectModelNamesFromOptionValue(optionValues[key], modelNames)
	}

	meta := make(map[string]ratio_setting.CompletionRatioInfo, len(modelNames))
	for modelName := range modelNames {
		meta[modelName] = ratio_setting.GetCompletionRatioInfo(modelName)
	}

	jsonBytes, err := common.Marshal(meta)
	if err != nil {
		return "{}"
	}
	return string(jsonBytes)
}

func GetOptions(c *gin.Context) {
	globalAnywayConfig := setting.GetGlobalAnywayConfiguration()
	var options []*model.Option
	optionValues := make(map[string]string)
	hasOfficialModelPrices := false
	beefTVSMTPConfigured := false
	beefTVGoogleClientIDConfigured := false
	beefTVGoogleSecretConfigured := false
	common.OptionMapRWMutex.Lock()
	for k, v := range common.OptionMap {
		value := common.Interface2String(v)
		if k == model.OfficialModelPricesOptionKey {
			hasOfficialModelPrices = true
		}
		if k == "BeefTVSMTPAccountPool" {
			beefTVSMTPConfigured = strings.TrimSpace(value) != ""
			continue
		}
		if k == "google.beeftv_client_id" {
			beefTVGoogleClientIDConfigured = strings.TrimSpace(value) != ""
		}
		if k == "google.beeftv_client_secret" {
			beefTVGoogleSecretConfigured = strings.TrimSpace(value) != ""
			continue
		}
		if k == "SMTPAccountPool" {
			continue
		}
		if k == "TencentCaptchaSecretId" {
			continue
		}
		if strings.HasSuffix(k, "Token") ||
			strings.HasSuffix(k, "Secret") ||
			strings.HasSuffix(k, "Key") ||
			strings.HasSuffix(k, "secret") ||
			strings.HasSuffix(k, "api_key") {
			if isMaskablePaymentSecretOptionKey(k) {
				options = append(options, &model.Option{
					Key:   k,
					Value: "",
				})
			}
			continue
		}
		options = append(options, &model.Option{
			Key:   k,
			Value: value,
		})
		for _, optionKey := range completionRatioMetaOptionKeys {
			if optionKey == k {
				optionValues[k] = value
				break
			}
		}
	}
	common.OptionMapRWMutex.Unlock()
	options = append(options, &model.Option{Key: "BeefTVSMTPAccountPoolConfigured", Value: strconv.FormatBool(beefTVSMTPConfigured)})
	options = append(options, &model.Option{
		Key:   "BeefTVGoogleClientSecretConfigured",
		Value: strconv.FormatBool(beefTVGoogleSecretConfigured),
	})
	options = append(options, &model.Option{
		Key:   "BeefTVGoogleOAuthConfigured",
		Value: strconv.FormatBool(beefTVGoogleClientIDConfigured && beefTVGoogleSecretConfigured),
	})
	options = append(options, &model.Option{
		Key: "TencentCaptchaConfigured",
		Value: strconv.FormatBool(
			strings.TrimSpace(common.TencentCaptchaAppId) != "" &&
				strings.TrimSpace(common.TencentCaptchaAppSecretKey) != "" &&
				strings.TrimSpace(common.TencentCaptchaSecretId) != "" &&
				strings.TrimSpace(common.TencentCaptchaSecretKey) != "",
		),
	})
	options = append(options, &model.Option{
		Key:   "CompletionRatioMeta",
		Value: buildCompletionRatioMetaValue(optionValues),
	})
	options = append(options, &model.Option{
		Key:   "GlobalAnywayMerchantAPIKeyConfigured",
		Value: strconv.FormatBool(strings.TrimSpace(globalAnywayConfig.MerchantAPIKey) != ""),
	})
	if !hasOfficialModelPrices {
		options = append(options, &model.Option{
			Key:   model.OfficialModelPricesOptionKey,
			Value: model.DefaultOfficialModelPricesJSONString(),
		})
	}
	options = append(options, &model.Option{
		Key:   "OfficialModelPricesBuiltin",
		Value: model.DefaultOfficialDisplayPricesJSONString(),
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    options,
	})
	return
}

type OptionUpdateRequest struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

func UpdateOption(c *gin.Context) {
	var option OptionUpdateRequest
	err := common.DecodeJson(c.Request.Body, &option)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "无效的参数",
		})
		return
	}
	switch option.Value.(type) {
	case bool:
		option.Value = common.Interface2String(option.Value.(bool))
	case float64:
		option.Value = common.Interface2String(option.Value.(float64))
	case int:
		option.Value = common.Interface2String(option.Value.(int))
	default:
		option.Value = fmt.Sprintf("%v", option.Value)
	}
	switch option.Key {
	case "GitHubOAuthEnabled":
		if option.Value == "true" && common.GitHubClientId == "" {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用 GitHub OAuth，请先填入 GitHub Client Id 以及 GitHub Client Secret！",
			})
			return
		}
	case "discord.enabled":
		if option.Value == "true" && system_setting.GetDiscordSettings().ClientId == "" {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用 Discord OAuth，请先填入 Discord Client Id 以及 Discord Client Secret！",
			})
			return
		}
	case "google.enabled":
		common.OptionMapRWMutex.RLock()
		settings := *system_setting.GetGoogleSettings()
		common.OptionMapRWMutex.RUnlock()
		hasDefault := strings.TrimSpace(settings.ClientId) != "" && strings.TrimSpace(settings.ClientSecret) != ""
		hasDedicated := common.IsDedicatedBeefTVServer() && settings.HasDedicatedBeefTVCredentials()
		if option.Value == "true" && !hasDefault && !hasDedicated {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用 Google OAuth，请先填入 Google Client Id 以及 Google Client Secret！",
			})
			return
		}
	case "oidc.enabled":
		if option.Value == "true" && system_setting.GetOIDCSettings().ClientId == "" {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用 OIDC 登录，请先填入 OIDC Client Id 以及 OIDC Client Secret！",
			})
			return
		}
	case "LinuxDOOAuthEnabled":
		if option.Value == "true" && common.LinuxDOClientId == "" {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用 LinuxDO OAuth，请先填入 LinuxDO Client Id 以及 LinuxDO Client Secret！",
			})
			return
		}
	case "EmailDomainRestrictionEnabled":
		if option.Value == "true" && len(common.EmailDomainWhitelist) == 0 {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用邮箱域名限制，请先填入限制的邮箱域名！",
			})
			return
		}
	case "topup_bonus_setting.tiers":
		// 后端独立校验，避免绕过前端表单直接 curl 塞进非法/恶意配置导致 ComputeTopupBonus
		// 行为异常（重复阈值、bonus 非单调、负值、JSON 损坏等）
		valStr, _ := option.Value.(string)
		if err := validateTopupBonusTiersJSON(valStr); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "topup_bonus_setting.enabled":
		if option.Value == "true" {
			tiers := operation_setting.GetTopupBonusSetting().SortedTiers()
			hasPositive := false
			for _, t := range tiers {
				if t.Threshold > 0 && t.Bonus > 0 {
					hasPositive = true
					break
				}
			}
			if !hasPositive {
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"message": "无法启用大额充值赠送，请先配置至少一档有效的（阈值与赠送均 > 0）阶梯！",
				})
				return
			}
		}
	case "subscription_bonus_setting.new_purchase_plan_grants":
		valStr, _ := option.Value.(string)
		if err := validateSubscriptionBonusPlanGrantsJSON(valStr); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "subscription_bonus_setting.existing_active_grant_enabled":
		if option.Value == "true" {
			setting := operation_setting.GetSubscriptionBonusSetting()
			if err := operation_setting.ValidateSubscriptionBonusCampaignKey(setting.NormalizedCampaignKey()); err != nil {
				c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
				return
			}
			if setting.ExistingActiveBonus <= 0 {
				c.JSON(http.StatusOK, gin.H{"success": false, "message": "无法启用存量会员赠送，请先配置大于 0 的赠送额度"})
				return
			}
		}
	case "subscription_bonus_setting.new_purchase_grant_enabled":
		if option.Value == "true" {
			grants := operation_setting.GetSubscriptionBonusSetting().NewPurchasePlanGrants
			if !operation_setting.HasPositiveSubscriptionBonusPlanGrant(grants) {
				c.JSON(http.StatusOK, gin.H{"success": false, "message": "无法启用新购会员赠送，请先配置至少一个有效会员计划赠送"})
				return
			}
		}
	case "subscription_bonus_setting.enabled":
		if option.Value == "true" {
			setting := operation_setting.GetSubscriptionBonusSetting()
			if setting.ExistingActiveGrantEnabled {
				if err := operation_setting.ValidateSubscriptionBonusCampaignKey(setting.NormalizedCampaignKey()); err != nil {
					c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
					return
				}
				if setting.ExistingActiveBonus <= 0 {
					c.JSON(http.StatusOK, gin.H{"success": false, "message": "无法启用会员赠送活动，请先配置存量会员赠送额度"})
					return
				}
			}
			if setting.NewPurchaseGrantEnabled && !operation_setting.HasPositiveSubscriptionBonusPlanGrant(setting.NewPurchasePlanGrants) {
				c.JSON(http.StatusOK, gin.H{"success": false, "message": "无法启用会员赠送活动，请先配置至少一个新购会员赠送计划"})
				return
			}
		}
	case "subscription_new_user_discount_setting.discount":
		value, err := strconv.ParseFloat(fmt.Sprint(option.Value), 64)
		if err != nil || value <= 0 || value > 1 {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "新人月卡折扣必须大于 0 且不超过 1"})
			return
		}
	case "subscription_new_user_discount_setting.window_days":
		value, err := strconv.Atoi(fmt.Sprint(option.Value))
		if err != nil || value <= 0 || value > 3650 {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "新人月卡优惠期必须为 1-3650 天"})
			return
		}
	case "subscription_new_user_discount_setting.enabled":
		if _, err := strconv.ParseBool(fmt.Sprint(option.Value)); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "新人月卡优惠启用状态必须是 true 或 false"})
			return
		}
	case model.OfficialModelPricesOptionKey:
		valStr, _ := option.Value.(string)
		if err := model.ValidateOfficialModelPricesJSON(valStr); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "OfficialModelPricesBuiltin":
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "OfficialModelPricesBuiltin 为系统只读参考项，请编辑 OfficialModelPrices",
		})
		return
	case model.EnterprisePricingDisplayOptionKey:
		valStr, _ := option.Value.(string)
		if err := model.ValidateEnterprisePricingDisplayJSON(valStr); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case model.EnterprisePricingSectionOrderOptionKey:
		valStr, ok := option.Value.(string)
		if !ok {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "价格页分类排序配置必须是 JSON 字符串",
			})
			return
		}
		if err := model.ValidateEnterprisePricingSectionOrderJSON(valStr); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case model.OfficialUSDPriceReferencesOptionKey:
		valStr, _ := option.Value.(string)
		if err := model.ValidateOfficialUSDPriceReferencesJSON(valStr); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case ratio_setting.EnterpriseCNYPricebookOptionKey:
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请通过企业价格页面保存配置"})
		return
	case ratio_setting.GlobalUSDPricebookOptionKey:
		valStr, _ := option.Value.(string)
		if _, err := ratio_setting.ParseGlobalUSDPricebook(valStr); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case ratio_setting.VideoCatalogOptionKey:
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请通过视频模型价格页面保存配置"})
		return
	case ratio_setting.WorkBuddyCNYPricebookOptionKey:
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Legacy CNY pricebook (WorkBuddyCNYPricebook) is read-only and cannot be updated here",
		})
		return
	case ratio_setting.VideoPriceLadderOptionKey:
		valStr, _ := option.Value.(string)
		if _, err := ratio_setting.ParseVideoPriceLadder(valStr); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "EmailDomainBlacklistEnabled":
		if option.Value == "true" && len(common.EmailDomainBlacklist) == 0 {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用邮箱域名黑名单，请先填入要拒绝的邮箱域名！",
			})
			return
		}
	case "WeChatAuthEnabled":
		if option.Value == "true" && common.WeChatServerAddress == "" {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用微信登录，请先填入微信登录相关配置信息！",
			})
			return
		}
	case "TurnstileCheckEnabled":
		if option.Value == "true" && (strings.TrimSpace(common.TurnstileSiteKey) == "" || strings.TrimSpace(common.TurnstileSecretKey) == "") {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用 Turnstile 校验，请先填入完整的 Turnstile Site Key 与 Secret Key！",
			})

			return
		}
	case "TurnstileSiteKey", "TurnstileSecretKey":
		valStr, _ := option.Value.(string)
		if common.TurnstileCheckEnabled && strings.TrimSpace(valStr) == "" {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "Turnstile 处于启用状态时不能清空 Site Key 或 Secret Key，请先关闭开关！",
			})
			return
		}
	case "TencentCaptchaEnabled":
		if option.Value == "true" && (strings.TrimSpace(common.TencentCaptchaAppId) == "" ||
			strings.TrimSpace(common.TencentCaptchaAppSecretKey) == "" ||
			strings.TrimSpace(common.TencentCaptchaSecretId) == "" ||
			strings.TrimSpace(common.TencentCaptchaSecretKey) == "") {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用腾讯云验证码，请先填入完整的腾讯云验证码配置信息！",
			})
			return
		}
	case "TencentCaptchaAppId", "TencentCaptchaAppSecretKey", "TencentCaptchaSecretId", "TencentCaptchaSecretKey":
		valStr, _ := option.Value.(string)
		if common.TencentCaptchaEnabled && strings.TrimSpace(valStr) == "" {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "腾讯云验证码处于启用状态时不能清空密钥或 AppId，请先关闭开关！",
			})
			return
		}
	case "TelegramOAuthEnabled":
		if option.Value == "true" && common.TelegramBotToken == "" {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "无法启用 Telegram OAuth，请先填入 Telegram Bot Token！",
			})
			return
		}
	case "GroupRatio":
		err = ratio_setting.CheckGroupRatio(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "ImageRatio":
		err = ratio_setting.UpdateImageRatioByJSONString(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "图片倍率设置失败: " + err.Error(),
			})
			return
		}
	case "AudioRatio":
		err = ratio_setting.UpdateAudioRatioByJSONString(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "音频倍率设置失败: " + err.Error(),
			})
			return
		}
	case "AudioCompletionRatio":
		err = ratio_setting.UpdateAudioCompletionRatioByJSONString(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "音频补全倍率设置失败: " + err.Error(),
			})
			return
		}
	case "CreateCacheRatio":
		err = ratio_setting.UpdateCreateCacheRatioByJSONString(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "缓存创建倍率设置失败: " + err.Error(),
			})
			return
		}
	case "ModelRequestRateLimitGroup":
		err = setting.CheckModelRequestRateLimitGroup(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "AutomaticDisableStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "AutomaticRetryStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(option.Value.(string))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "console_setting.api_info":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "ApiInfo")
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "console_setting.announcements":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "Announcements")
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "console_setting.faq":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "FAQ")
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "console_setting.uptime_kuma_groups":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "UptimeKumaGroups")
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	}
	if strings.HasPrefix(option.Key, "GlobalAnyway") {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Anyway 配置必须通过专用原子配置接口更新",
		})
		return
	}
	err = model.UpdateOption(option.Key, option.Value.(string))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

type GlobalAnywayConfigurationRequest struct {
	Enabled bool `json:"enabled"`
	// CardEnabled is optional so older admin clients that do not send the
	// field keep the currently stored card switch instead of clearing it.
	CardEnabled          *bool  `json:"card_enabled"`
	FlexibleAmount       bool   `json:"flexible_amount"`
	MerchantAPIKey       string `json:"merchant_api_key"`
	ProductID            string `json:"product_id"`
	PaymentLinkID        string `json:"payment_link_id"`
	PaymentLink          string `json:"payment_link"`
	CryptoEnabled        bool   `json:"crypto_enabled"`
	CryptoFlexibleAmount bool   `json:"crypto_flexible_amount"`
	CryptoProvider       string `json:"crypto_provider"`
	CryptoPaymentLinkID  string `json:"crypto_payment_link_id"`
	CryptoPaymentLink    string `json:"crypto_payment_link"`
}

func globalAnywayFactsEqual(left, right setting.GlobalAnywayConfiguration) bool {
	return left.FlexibleAmount == right.FlexibleAmount &&
		globalAnywayProviderFactsEqual(left, right)
}

func globalAnywayProviderFactsEqual(left, right setting.GlobalAnywayConfiguration) bool {
	return left.MerchantAPIKey == right.MerchantAPIKey &&
		left.CardEnabled == right.CardEnabled &&
		left.ProductID == right.ProductID &&
		left.PaymentLinkID == right.PaymentLinkID &&
		left.PaymentLink == right.PaymentLink &&
		left.CryptoEnabled == right.CryptoEnabled &&
		left.CryptoFlexibleAmount == right.CryptoFlexibleAmount &&
		left.CryptoProvider == right.CryptoProvider &&
		left.CryptoPaymentLinkID == right.CryptoPaymentLinkID &&
		left.CryptoPaymentLink == right.CryptoPaymentLink
}

func UpdateGlobalAnywayConfiguration(c *gin.Context) {
	var request GlobalAnywayConfigurationRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的参数"})
		return
	}
	current := setting.GetGlobalAnywayConfiguration()
	// Disabling an active provider is a kill switch. Ignore accompanying fact
	// edits so malformed values can never prevent the shutdown.
	if current.Enabled && !request.Enabled {
		if err := model.DisableGlobalAnyway(); err != nil {
			common.ApiError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": gin.H{"enabled": false}})
		return
	}
	merchantAPIKey := strings.TrimSpace(request.MerchantAPIKey)
	if merchantAPIKey == "" {
		merchantAPIKey = current.MerchantAPIKey
	}
	cardEnabled := current.CardEnabled
	if request.CardEnabled != nil {
		cardEnabled = *request.CardEnabled
	}
	proposed := setting.GlobalAnywayConfiguration{
		Enabled:              request.Enabled,
		CardEnabled:          cardEnabled,
		FlexibleAmount:       request.FlexibleAmount,
		MerchantAPIKey:       merchantAPIKey,
		ProductID:            strings.TrimSpace(request.ProductID),
		PaymentLinkID:        strings.TrimSpace(request.PaymentLinkID),
		PaymentLink:          strings.TrimSpace(request.PaymentLink),
		CryptoEnabled:        request.CryptoEnabled,
		CryptoFlexibleAmount: request.CryptoFlexibleAmount,
		CryptoProvider:       strings.TrimSpace(request.CryptoProvider),
		CryptoPaymentLinkID:  strings.TrimSpace(request.CryptoPaymentLinkID),
		CryptoPaymentLink:    strings.TrimSpace(request.CryptoPaymentLink),
	}
	if current.Enabled && proposed.Enabled && !globalAnywayFactsEqual(current, proposed) {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Anyway 已启用；更换 Key、产品、付款链接或金额模式前必须先关闭支付",
		})
		return
	}
	if !current.Enabled && proposed.MerchantAPIKey != current.MerchantAPIKey {
		pending, err := model.CountPendingPaymentTransactions("anyway")
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if pending > 0 {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": fmt.Sprintf("仍有 %d 笔 Anyway 待支付订单，不能更换 Merchant API Key", pending),
			})
			return
		}
	}
	if proposed.Enabled {
		proposed.CardPresets = setting.AnywayCardPresetLinks
		proposed.CryptoPresets = setting.AnywayCryptoPresetLinks
		if err := validateAnywayConfiguration(c.Request.Context(), proposed); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "Anyway 配置校验失败：" + err.Error()})
			return
		}
	}
	if err := model.UpdateGlobalAnywayConfiguration(proposed); err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"enabled":                     proposed.Enabled,
			"card_enabled":                proposed.CardEnabled,
			"flexible_amount":             proposed.FlexibleAmount,
			"merchant_api_key_configured": proposed.MerchantAPIKey != "",
			"product_id":                  proposed.ProductID,
			"payment_link_id":             proposed.PaymentLinkID,
			"payment_link":                proposed.PaymentLink,
			"crypto_enabled":              proposed.CryptoEnabled,
			"crypto_flexible_amount":      proposed.CryptoFlexibleAmount,
			"crypto_provider":             proposed.CryptoProvider,
			"crypto_payment_link_id":      proposed.CryptoPaymentLinkID,
			"crypto_payment_link":         proposed.CryptoPaymentLink,
		},
	})
}

// validateTopupBonusTiersJSON 校验大额充值赠送阶梯 JSON：
// 1. 合法 JSON 数组
// 2. 每档 threshold > 0、bonus >= 0
// 3. 阈值严格递增（不允许相等，避免 ComputeTopupBonus 排序非稳定时行为依赖输入顺序）
// 4. bonus 非递减（防止配置反转——高档反而送少没意义）
//
// 即便管理员绕过前端用 curl 直传，这里也会兜住非法配置。空数组/全空白允许通过
// （保存空配置本身合法，启用开关那一侧会再校验是否有可用档位）。
func validateTopupBonusTiersJSON(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return nil
	}
	var tiers []operation_setting.TopupBonusTier
	if err := common.UnmarshalJsonStr(trimmed, &tiers); err != nil {
		return fmt.Errorf("大额充值赠送阶梯 JSON 解析失败: %v", err)
	}
	sort.Slice(tiers, func(i, j int) bool {
		return tiers[i].Threshold < tiers[j].Threshold
	})
	for i, t := range tiers {
		if t.Threshold <= 0 {
			return fmt.Errorf("第 %d 档阈值必须大于 0", i+1)
		}
		if t.Bonus < 0 {
			return fmt.Errorf("第 %d 档赠送额度不能为负", i+1)
		}
		if i > 0 {
			if t.Threshold == tiers[i-1].Threshold {
				return fmt.Errorf("第 %d 档阈值与上一档重复", i+1)
			}
			if t.Bonus < tiers[i-1].Bonus {
				return fmt.Errorf("第 %d 档赠送额度小于上一档（应随档位递增）", i+1)
			}
		}
	}
	return nil
}

func validateSubscriptionBonusPlanGrantsJSON(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return nil
	}
	var grants []operation_setting.SubscriptionBonusPlanGrant
	if err := common.UnmarshalJsonStr(trimmed, &grants); err != nil {
		return fmt.Errorf("会员新购赠送配置 JSON 解析失败: %v", err)
	}
	return operation_setting.ValidateSubscriptionBonusPlanGrants(grants)
}
