package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RiskControlUserWhitelistOptionKey    = "RiskControlUserWhitelist"
	CloudSyncAccessModeOptionKey         = "CloudSyncAccessMode"
	CloudSyncAllowlistOptionKey          = "CloudSyncAllowlistUserIDs"
	CloudSyncTrashRetentionDaysOptionKey = "CloudSyncTrashRetentionDays"
	CloudSyncMaxBlobMBOptionKey          = "CloudSyncMaxBlobMB"
	CloudSyncMaxCanvasesOptionKey        = "CloudSyncMaxCanvasesPerUser"
)

var ErrOptionVersionConflict = errors.New("option version conflict")

// validateOptionValue runs key-specific value-range checks before any
// persistence (DB / OptionMap / Go variable) writes.
//
// 关键设计：所有需要范围校验的 key 都集中在这里 pre-validate。失败 = 整个写入
// 链路（DB + OptionMap + 内存变量）一次都不发生，避免三者 split-brain。
//
// 启动时 loadOptionsFromDatabase → updateOptionMap 路径若读到无效旧值，会
// 在 updateOptionMap 里走"log + skip apply"的宽松分支（不 fatal），保证
// 服务能起来；admin/cron 写入路径则严格走 UpdateOption，会把错误返回给调用方。
func parseFiniteAffiliateRateOption(value string) (float64, bool) {
	rate, err := strconv.ParseFloat(value, 64)
	if err != nil || !isFiniteFloat(rate) {
		return 0, false
	}
	if rate < 0 {
		rate = 0
	}
	if rate > 1 {
		rate = 1
	}
	return rate, true
}

func validateOptionValue(key, value string) error {
	if strings.HasPrefix(key, operation_setting.ZpayConfigName+".") {
		switch strings.TrimPrefix(key, operation_setting.ZpayConfigName+".") {
		case "gateway":
			return operation_setting.ValidateZpayGateway(value)
		case "pid", "cid", "api_key", "alipay_cid":
			for _, ch := range value {
				if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')) {
					return errors.New("invalid ZPAY credential format")
				}
			}
			return nil
		case "topup_mode", "subscription_mode", "allowlist_user_ids", "alipay_topup_mode", "alipay_subscription_mode", "alipay_allowlist_user_ids":
		default:
			return errors.New("unknown ZPAY setting")
		}
	}

	switch key {
	case ratio_setting.EnterpriseCNYPricebookOptionKey:
		_, err := ratio_setting.ParseEnterpriseCNYPricebook(value)
		return err
	case ratio_setting.EnterpriseModelGroupsOptionKey:
		_, err := ratio_setting.ParseEnterpriseModelGroups(value)
		return err
	case "GlobalTesterInviteURL":
		return ValidateTesterInvite(value)
	case "GlobalTesterEnabled":
		if value != "true" && value != "false" {
			return errors.New("invalid tester enabled value")
		}
	case CloudSyncAccessModeOptionKey:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "", "open", "allowlist", "disabled":
		default:
			return fmt.Errorf("invalid cloud sync access mode: %q", value)
		}
	case CloudSyncAllowlistOptionKey:
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			for _, part := range strings.Split(trimmed, ",") {
				tok := strings.TrimSpace(part)
				if tok == "" {
					return errors.New("cloud sync allowlist contains an empty user id")
				}
				id, err := strconv.Atoi(tok)
				if err != nil || id <= 0 {
					return fmt.Errorf("cloud sync allowlist must contain positive integer user ids: %q", tok)
				}
			}
		}
	case CloudSyncTrashRetentionDaysOptionKey:
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			days, err := strconv.Atoi(trimmed)
			if err != nil || days < 1 || days > 30 {
				return fmt.Errorf("cloud sync trash retention days must be in [1, 30]: %q", value)
			}
		}
	case CloudSyncMaxBlobMBOptionKey:
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			mb, err := strconv.Atoi(trimmed)
			if err != nil || mb < 10 || mb > 2048 {
				return fmt.Errorf("cloud sync max blob MB must be in [10, 2048]: %q", value)
			}
		}
	case CloudSyncMaxCanvasesOptionKey:
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			n, err := strconv.Atoi(trimmed)
			if err != nil || n < 10 || n > 5000 {
				return fmt.Errorf("cloud sync max canvases per user must be in [10, 5000]: %q", value)
			}
		}
	case "TencentCaptchaEnabled":
		if value != "true" && value != "false" {
			return errors.New("invalid Tencent captcha enabled value")
		}
	case "TencentCaptchaAppId":
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			appID, err := strconv.ParseUint(trimmed, 10, 64)
			if err != nil || appID == 0 {
				return errors.New("Tencent CaptchaAppId must be a positive integer")
			}
		}
	case "QuotaForInviterRate", "QuotaForInviterRateGlobal", "QuotaForInviterRateEnterprise":
		rate, err := strconv.ParseFloat(value, 64)
		if err != nil || !isFiniteFloat(rate) || rate < 0 || rate > 1 {
			return fmt.Errorf("invite commission rate must be a number in [0, 1]: %q", value)
		}
	case ratio_setting.LongContextPriceTierOptionKey:
		if _, err := ratio_setting.ParseLongContextPriceTier(value); err != nil {
			return err
		}
	case "EnterpriseAnywayEnabled", "PayPalEnabled", "PayPalSandbox", "GlobalPayPalEnabled", "GlobalPayPalSandbox", "GlobalAnywayEnabled", "GlobalAnywayCardEnabled", "GlobalAnywayFlexibleAmount", "GlobalAnywayCryptoEnabled", "GlobalAnywayCryptoFlexibleAmount":
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("payment boolean option must be true or false: %q", value)
		}
	case "GlobalAnywayMerchantAPIKey":
		if value != "" && !strings.HasPrefix(strings.TrimSpace(value), "ak_") {
			return errors.New("Anyway merchant API key must use the ak_ format")
		}
	case "GlobalAnywayCredit10ProductID":
		if !strings.HasPrefix(strings.TrimSpace(value), "PRD") {
			return errors.New("Anyway product id must use the PRD format")
		}
	case "GlobalAnywayCredit10PaymentLinkID":
		if !strings.HasPrefix(strings.TrimSpace(value), "PL") {
			return errors.New("Anyway payment link id must use the PL format")
		}
	case "GlobalAnywayCredit10PaymentLink":
		parsed, err := url.Parse(strings.TrimSpace(value))
		if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Path == "" || parsed.Path == "/" {
			return errors.New("Anyway payment link must be a hosted HTTPS checkout URL")
		}
		switch strings.ToLower(parsed.Hostname()) {
		case "app.anyway.sh", "pay.anyway.sh", "checkout.anyway.sh":
		default:
			return errors.New("Anyway payment link must use an official anyway.sh checkout host")
		}
	case "GlobalAnywayCryptoProvider":
		if len(strings.TrimSpace(value)) > 64 {
			return errors.New("Anyway crypto provider is too long")
		}
	case "GlobalAnywayCryptoPaymentLinkID":
		if value != "" && !strings.HasPrefix(strings.TrimSpace(value), "PL") {
			return errors.New("Anyway crypto payment link id must use the PL format")
		}
	case "GlobalAnywayCryptoPaymentLink":
		if value == "" {
			break
		}
		parsed, err := url.Parse(strings.TrimSpace(value))
		if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Path == "" || parsed.Path == "/" {
			return errors.New("Anyway crypto payment link must be a hosted HTTPS checkout URL")
		}
		switch strings.ToLower(parsed.Hostname()) {
		case "app.anyway.sh", "pay.anyway.sh", "checkout.anyway.sh":
		default:
			return errors.New("Anyway crypto payment link must use an official anyway.sh checkout host")
		}
	case "PayPalUnitPrice":
		price, err := strconv.ParseFloat(value, 64)
		if err != nil || price <= 0 || price > 100 {
			return fmt.Errorf("paypal unit price must be in (0, 100]: %q", value)
		}
	case "PayPalMinTopUp":
		minimum, err := strconv.Atoi(value)
		if err != nil || minimum < 1 || minimum > 10000 {
			return fmt.Errorf("paypal minimum topup must be an integer in [1, 10000]: %q", value)
		}
	case "performance_setting.relay_ingress_limit_enabled":
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("relay ingress enabled must be true or false: %q", value)
		}
	case "performance_setting.relay_ingress_rate_per_second":
		rate, err := strconv.Atoi(value)
		if err != nil || rate < 1 || rate > performance_setting.MaxRelayIngressRatePerSecond {
			return fmt.Errorf("relay ingress rate per second must be an integer in [1, %d]: %q", performance_setting.MaxRelayIngressRatePerSecond, value)
		}
	case "performance_setting.relay_ingress_burst":
		burst, err := strconv.Atoi(value)
		if err != nil || burst < 1 || burst > performance_setting.MaxRelayIngressBurst {
			return fmt.Errorf("relay ingress burst must be an integer in [1, %d]: %q", performance_setting.MaxRelayIngressBurst, value)
		}
	case "performance_setting.relay_ingress_max_concurrent_per_ip":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 1 || limit > performance_setting.MaxRelayIngressConcurrentPerIP {
			return fmt.Errorf("relay ingress concurrency per IP must be an integer in [1, %d]: %q", performance_setting.MaxRelayIngressConcurrentPerIP, value)
		}
	case "performance_setting.relay_user_concurrency_enabled":
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("relay user concurrency enabled must be true or false: %q", value)
		}
	case "performance_setting.relay_default_max_concurrent_per_user":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 || limit > performance_setting.MaxRelayUserConcurrency {
			return fmt.Errorf("relay default concurrency per user must be an integer in [0, %d]: %q", performance_setting.MaxRelayUserConcurrency, value)
		}
	case "performance_setting.managed_image_async_concurrency":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 1 || limit > performance_setting.MaxManagedImageAsyncConcurrency {
			return fmt.Errorf("managed image async concurrency must be an integer in [1, %d]: %q", performance_setting.MaxManagedImageAsyncConcurrency, value)
		}
	case "performance_setting.image_receipt_spool_slots":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 1 || limit > performance_setting.MaxImageReceiptSpoolSlots {
			return fmt.Errorf("image receipt spool slots must be an integer in [1, %d]: %q", performance_setting.MaxImageReceiptSpoolSlots, value)
		}
	case "performance_setting.video_inflight_global_limit",
		"performance_setting.video_inflight_per_user_limit":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 || limit > performance_setting.MaxVideoInflightLimit {
			return fmt.Errorf("video inflight limit must be an integer in [0, %d]: %q", performance_setting.MaxVideoInflightLimit, value)
		}
	case "performance_setting.relay_media_limit_enabled":
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("relay media limit enabled must be true or false: %q", value)
		}
	case "performance_setting.relay_media_soft_image_limit",
		"performance_setting.relay_media_hard_image_limit":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 || limit > performance_setting.MaxRelayMediaImages {
			return fmt.Errorf("relay media image limit must be an integer in [0, %d]: %q", performance_setting.MaxRelayMediaImages, value)
		}
	case "performance_setting.relay_media_soft_size_mb",
		"performance_setting.relay_media_hard_size_mb":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 || limit > performance_setting.MaxRelayMediaSizeMB {
			return fmt.Errorf("relay media size limit must be an integer in [0, %d]: %q", performance_setting.MaxRelayMediaSizeMB, value)
		}
	case "performance_setting.relay_media_max_inflight_mb":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 || limit > performance_setting.MaxRelayMediaInflightMB {
			return fmt.Errorf("relay media inflight limit must be an integer in [0, %d]: %q", performance_setting.MaxRelayMediaInflightMB, value)
		}
	case "performance_setting.relay_global_concurrency_shadow_limit":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 || limit > performance_setting.MaxRelayGlobalConcurrencyShadow {
			return fmt.Errorf("relay global concurrency shadow limit must be an integer in [0, %d]: %q", performance_setting.MaxRelayGlobalConcurrencyShadow, value)
		}
	case "token_setting.external_api_disabled",
		"token_setting.manual_token_creation_disabled":
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("%s must be true or false: %q", key, value)
		}
	case "token_setting.external_api_max_concurrent_per_user":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 || limit > operation_setting.MaxExternalAPIMaxConcurrentPerUser {
			return fmt.Errorf("external API max concurrent per user must be an integer in [0, %d]: %q", operation_setting.MaxExternalAPIMaxConcurrentPerUser, value)
		}
	case "token_setting.external_api_image_ipm_per_user",
		"token_setting.external_api_request_rpm_per_user":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 || limit > operation_setting.MaxExternalAPIRateLimitPerMinute {
			return fmt.Errorf("%s must be an integer in [0, %d]: %q", key, operation_setting.MaxExternalAPIRateLimitPerMinute, value)
		}
	case operation_setting.ExternalAPIModelLimitsOptionKey:
		parsed, err := operation_setting.ParseExternalAPIModelLimitsJSON(value)
		if err != nil {
			return err
		}
		seenCanon := make(map[string]struct{}, len(parsed))
		for k := range parsed {
			canon := k
			if base, ok := ratio_setting.CompactBaseModelName(k); ok && base != "" {
				canon = base
			}
			if _, dup := seenCanon[canon]; dup {
				return fmt.Errorf("duplicate canonical model key: %q", canon)
			}
			seenCanon[canon] = struct{}{}
		}
	case operation_setting.ZpayConfigName + ".alipay_topup_mode", operation_setting.ZpayConfigName + ".alipay_subscription_mode",
		operation_setting.ZpayConfigName + ".topup_mode", operation_setting.ZpayConfigName + ".subscription_mode",
		operation_setting.EpayWxpayRolloutConfigName + ".topup_mode",
		operation_setting.EpayWxpayRolloutConfigName + ".subscription_mode":
		switch value {
		case operation_setting.EpayWxpayRolloutModeOff,
			operation_setting.EpayWxpayRolloutModeCanary,
			operation_setting.EpayWxpayRolloutModeOn:
			return nil
		default:
			return fmt.Errorf("epay wxpay rollout mode must be off, canary, or on: %q", value)
		}
	case operation_setting.ZpayConfigName + ".alipay_allowlist_user_ids", operation_setting.ZpayConfigName + ".allowlist_user_ids", operation_setting.EpayWxpayRolloutConfigName + ".allowlist_user_ids":
		var userIDs []int
		if err := common.UnmarshalJsonStr(value, &userIDs); err != nil {
			return fmt.Errorf("epay wxpay allowlist must be a JSON integer array: %w", err)
		}
		if userIDs == nil {
			return fmt.Errorf("epay wxpay allowlist must be a JSON array")
		}
		if len(userIDs) > operation_setting.MaxEpayWxpayAllowlistUsers {
			return fmt.Errorf("epay wxpay allowlist exceeds %d users", operation_setting.MaxEpayWxpayAllowlistUsers)
		}
		seen := make(map[int]struct{}, len(userIDs))
		for _, userID := range userIDs {
			if userID <= 0 {
				return fmt.Errorf("epay wxpay allowlist user id must be positive: %d", userID)
			}
			if _, exists := seen[userID]; exists {
				return fmt.Errorf("epay wxpay allowlist contains duplicate user id: %d", userID)
			}
			seen[userID] = struct{}{}
		}
	case operation_setting.PaymentRolloutConfigName + ".mode":
		switch value {
		case operation_setting.PaymentRolloutModeOff,
			operation_setting.PaymentRolloutModeCanary,
			operation_setting.PaymentRolloutModeOn:
			return nil
		default:
			return fmt.Errorf("payment rollout mode must be off, canary, or on: %q", value)
		}
	case operation_setting.PaymentRolloutConfigName + ".allowlist_user_ids":
		var userIDs []int
		if err := common.UnmarshalJsonStr(value, &userIDs); err != nil {
			return fmt.Errorf("payment allowlist must be a JSON integer array: %w", err)
		}
		if userIDs == nil {
			return fmt.Errorf("payment allowlist must be a JSON array")
		}
		if len(userIDs) > operation_setting.MaxPaymentAllowlistUsers {
			return fmt.Errorf("payment allowlist exceeds %d users", operation_setting.MaxPaymentAllowlistUsers)
		}
		seen := make(map[int]struct{}, len(userIDs))
		for _, userID := range userIDs {
			if userID <= 0 {
				return fmt.Errorf("payment allowlist user id must be positive: %d", userID)
			}
			if _, exists := seen[userID]; exists {
				return fmt.Errorf("payment allowlist contains duplicate user id: %d", userID)
			}
			seen[userID] = struct{}{}
		}
	case "online_experience_setting.mode":
		switch value {
		case operation_setting.OnlineExperienceModeOff,
			operation_setting.OnlineExperienceModeCanary,
			operation_setting.OnlineExperienceModeOn:
			return nil
		default:
			return fmt.Errorf("online experience mode must be off, canary, or on: %q", value)
		}
	case "online_experience_setting.canary_percent":
		percent, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("online experience canary percent is not an integer: %q", value)
		}
		if percent < 0 || percent > 100 {
			return fmt.Errorf("online experience canary percent %d out of range [0, 100]", percent)
		}
	case "online_experience_setting.allowlist_user_ids":
		var userIDs []int
		if err := common.UnmarshalJsonStr(value, &userIDs); err != nil {
			return fmt.Errorf("online experience allowlist must be a JSON integer array: %w", err)
		}
		if userIDs == nil {
			return fmt.Errorf("online experience allowlist must be a JSON array")
		}
		if len(userIDs) > operation_setting.MaxOnlineExperienceAllowlistUsers {
			return fmt.Errorf("online experience allowlist exceeds %d users", operation_setting.MaxOnlineExperienceAllowlistUsers)
		}
		seen := make(map[int]struct{}, len(userIDs))
		for _, userID := range userIDs {
			if userID <= 0 {
				return fmt.Errorf("online experience allowlist user id must be positive: %d", userID)
			}
			if _, exists := seen[userID]; exists {
				return fmt.Errorf("online experience allowlist contains duplicate user id: %d", userID)
			}
			seen[userID] = struct{}{}
		}
	case "online_experience_setting.rollout_version":
		if !utf8.ValidString(value) {
			return fmt.Errorf("online experience rollout version must be valid UTF-8")
		}
		if strings.TrimSpace(value) == "" || value != strings.TrimSpace(value) {
			return fmt.Errorf("online experience rollout version must be non-empty without surrounding whitespace")
		}
		if utf8.RuneCountInString(value) > operation_setting.MaxOnlineExperienceRolloutVersionRunes {
			return fmt.Errorf("online experience rollout version exceeds %d characters", operation_setting.MaxOnlineExperienceRolloutVersionRunes)
		}
		for _, r := range value {
			if unicode.IsControl(r) {
				return fmt.Errorf("online experience rollout version contains control characters")
			}
		}
	case "USDExchangeRate":
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmt.Errorf("USDExchangeRate not a float: %q", value)
		}
		if v < 5.0 || v > 10.0 {
			return fmt.Errorf("USDExchangeRate %.4f out of range [5.0, 10.0]", v)
		}
	case "InfiniUSDExchangeRate":
		// 0 = 沿用全局；>0 必须 ∈ [5.0, 10.0]
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmt.Errorf("InfiniUSDExchangeRate not a float: %q", value)
		}
		if v != 0 && (v < 5.0 || v > 10.0) {
			return fmt.Errorf("InfiniUSDExchangeRate %.4f must be 0 or in [5.0, 10.0]", v)
		}
	case "InfiniBFShopWebhookURL":
		// 空 = 关闭未知订单转发。非空必须是 http(s) 地址，否则每笔未知回调都会白跑一次 DNS。
		if value == "" {
			break
		}
		if value != strings.TrimSpace(value) {
			return fmt.Errorf("InfiniBFShopWebhookURL must not have surrounding whitespace")
		}
		parsed, err := url.Parse(value)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return fmt.Errorf("InfiniBFShopWebhookURL must be an http(s) URL: %q", value)
		}
	case "ChannelBalanceAlertThreshold":
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmt.Errorf("ChannelBalanceAlertThreshold not a float: %q", value)
		}
		if v < 0 {
			return fmt.Errorf("ChannelBalanceAlertThreshold %.4f must be >= 0", v)
		}
	case "ChannelBalanceAlertIntervalMinutes":
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("ChannelBalanceAlertIntervalMinutes not an int: %q", value)
		}
		if !common.IsChannelBalanceAlertIntervalAllowed(v) {
			return fmt.Errorf("ChannelBalanceAlertIntervalMinutes %d must be one of %v", v, common.ChannelBalanceAlertAllowedIntervalMinutes)
		}
	case "ChannelBalanceAlertSuppressSeconds":
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("ChannelBalanceAlertSuppressSeconds not an int: %q", value)
		}
		if v < 0 {
			return fmt.Errorf("ChannelBalanceAlertSuppressSeconds %d must be >= 0", v)
		}
	case "RiskControlOpenAIModerationUserCooldownSeconds":
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("RiskControlOpenAIModerationUserCooldownSeconds not an int: %q", value)
		}
		if v < 0 {
			return fmt.Errorf("RiskControlOpenAIModerationUserCooldownSeconds %d must be >= 0", v)
		}
	case "RiskControlOpenAIModerationActionMinScore":
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmt.Errorf("RiskControlOpenAIModerationActionMinScore not a float: %q", value)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("RiskControlOpenAIModerationActionMinScore must be finite: %q", value)
		}
		if v < 0 || v > 1 {
			return fmt.Errorf("RiskControlOpenAIModerationActionMinScore %.4f out of range [0, 1]", v)
		}
	case RiskControlUserWhitelistOptionKey:
		if _, err := setting.ParseRiskControlUserWhitelist(value); err != nil {
			return fmt.Errorf("RiskControlUserWhitelist invalid: %v", err)
		}
	case "subscription_bonus_setting.existing_active_campaign_key":
		if err := operation_setting.ValidateSubscriptionBonusCampaignKey(value); err != nil {
			return err
		}
	case "subscription_bonus_setting.existing_active_bonus":
		v, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("会员存量赠送额度不是整数: %q", value)
		}
		if v <= 0 {
			return fmt.Errorf("会员存量赠送额度必须大于 0")
		}
	case "subscription_bonus_setting.new_purchase_plan_grants":
		var grants []operation_setting.SubscriptionBonusPlanGrant
		if strings.TrimSpace(value) != "" {
			if err := common.UnmarshalJsonStr(value, &grants); err != nil {
				return fmt.Errorf("会员新购赠送配置 JSON 解析失败: %v", err)
			}
		}
		if err := operation_setting.ValidateSubscriptionBonusPlanGrants(grants); err != nil {
			return err
		}
	case "subscription_new_user_discount_setting.enabled":
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("新人月卡优惠启用状态不是布尔值: %q", value)
		}
	case "subscription_new_user_discount_setting.discount":
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmt.Errorf("新人月卡折扣不是数字: %q", value)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 1 {
			return fmt.Errorf("新人月卡折扣必须大于 0 且不超过 1")
		}
	case "subscription_new_user_discount_setting.window_days":
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("新人月卡优惠期不是整数: %q", value)
		}
		if v <= 0 || v > 3650 {
			return fmt.Errorf("新人月卡优惠期必须为 1-3650 天")
		}
	case "SMTPAccountPool":
		if err := common.ValidateSMTPAccountPoolJSON(value); err != nil {
			return err
		}
	case "BeefTVSMTPAccountPool":
		if err := common.ValidateBeefTVSMTPAccountPoolJSON(value); err != nil {
			return err
		}
	case OfficialModelPricesOptionKey:
		if err := ValidateOfficialModelPricesJSON(value); err != nil {
			return err
		}
	case EnterprisePricingDisplayOptionKey:
		if err := ValidateEnterprisePricingDisplayJSON(value); err != nil {
			return err
		}
	case EnterprisePricingSectionOrderOptionKey:
		if err := ValidateEnterprisePricingSectionOrderJSON(value); err != nil {
			return err
		}
	case OfficialUSDPriceReferencesOptionKey:
		if err := ValidateOfficialUSDPriceReferencesJSON(value); err != nil {
			return err
		}
	case ratio_setting.GlobalUSDPricebookOptionKey:
		if _, err := ratio_setting.ParseGlobalUSDPricebook(value); err != nil {
			return err
		}
	case ratio_setting.WorkBuddyCNYPricebookOptionKey:
		if _, err := ratio_setting.ParseWorkBuddyCNYPricebook(value); err != nil {
			return err
		}
	case ratio_setting.VideoCatalogOptionKey:
		if _, err := ratio_setting.ParseVideoCatalog(value); err != nil {
			return err
		}
	case ratio_setting.TokenBoxVideoPriceOptionKey:
		if _, err := ratio_setting.ParseTokenBoxVideoPrice(value); err != nil {
			return err
		}
	case ratio_setting.PricebookBindingsOptionKey:
		if _, err := ratio_setting.ParsePricebookBindings(value); err != nil {
			return err
		}
	case ratio_setting.VideoPriceLadderOptionKey:
		if _, err := ratio_setting.ParseVideoPriceLadder(value); err != nil {
			return err
		}
	case "supply_pack_setting.key", "new_user_pack_setting.key":
		if err := operation_setting.ValidateSupplyPackKey(value); err != nil {
			return err
		}
	case "supply_pack_setting.name", "new_user_pack_setting.name":
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("补给包名称不能为空")
		}
		if len([]rune(value)) > 64 {
			return fmt.Errorf("补给包名称不能超过 64 个字符")
		}
	case "supply_pack_setting.badge", "new_user_pack_setting.badge":
		if len([]rune(value)) > 16 {
			return fmt.Errorf("补给包角标不能超过 16 个字符")
		}
	case "supply_pack_setting.description", "new_user_pack_setting.description":
		if len([]rune(value)) > 256 {
			return fmt.Errorf("补给包描述不能超过 256 个字符")
		}
	case "supply_pack_setting.pay_amount", "supply_pack_setting.grant_amount", "new_user_pack_setting.pay_amount", "new_user_pack_setting.grant_amount":
		v, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("补给包金额不是整数: %q", value)
		}
		if v <= 0 {
			return fmt.Errorf("补给包金额必须大于 0")
		}
		if v > 100000 {
			return fmt.Errorf("补给包金额不能超过 100000")
		}
	case "supply_pack_setting.limit_period", "new_user_pack_setting.limit_period":
		if err := operation_setting.ValidateSupplyPackLimitPeriod(value); err != nil {
			return err
		}
	case "supply_pack_setting.start_at", "supply_pack_setting.end_at", "new_user_pack_setting.start_at", "new_user_pack_setting.end_at":
		v, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("补给包时间不是整数: %q", value)
		}
		if v < 0 {
			return fmt.Errorf("补给包时间不能为负数")
		}
	case "supply_pack_setting.pending_order_ttl_seconds", "new_user_pack_setting.pending_order_ttl_seconds":
		v, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("补给包待支付锁定时间不是整数: %q", value)
		}
		if v < 60 || v > 86400 {
			return fmt.Errorf("补给包待支付锁定时间需在 60 到 86400 秒之间")
		}
	}
	return nil
}

type Option struct {
	Key   string `json:"key" gorm:"primaryKey"`
	Value string `json:"value"`
}

// normalizeDomainList 解析逗号分隔的域名字符串，按 lowercase + TrimSpace
// 归一化每条目并丢弃空白条目。用于 EmailDomainWhitelist / Blacklist 落库后
// 的内存表示，保证比对一致、避免 ["mail.tm", " ", ""] 这种导致全拒/误命中的
// 边界情况。
func normalizeDomainList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return []string{}
	}
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, raw := range parts {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" {
			continue
		}
		result = append(result, entry)
	}
	return result
}

func AllOption() ([]*Option, error) {
	var options []*Option
	var err error
	err = DB.Find(&options).Error
	return options, err
}

func InitOptionMap() {
	common.OptionMapRWMutex.Lock()
	common.OptionMap = make(map[string]string)
	common.OptionMap["GlobalTesterEnabled"] = "true"
	common.OptionMap["GlobalTesterInviteURL"] = DefaultTesterInvite

	// 添加原有的系统配置
	common.OptionMap["FileUploadPermission"] = strconv.Itoa(common.FileUploadPermission)
	common.OptionMap["FileDownloadPermission"] = strconv.Itoa(common.FileDownloadPermission)
	common.OptionMap["ImageUploadPermission"] = strconv.Itoa(common.ImageUploadPermission)
	common.OptionMap["ImageDownloadPermission"] = strconv.Itoa(common.ImageDownloadPermission)
	common.OptionMap["PasswordLoginEnabled"] = strconv.FormatBool(common.PasswordLoginEnabled)
	common.OptionMap["PasswordRegisterEnabled"] = strconv.FormatBool(common.PasswordRegisterEnabled)
	common.OptionMap["EmailVerificationEnabled"] = strconv.FormatBool(common.EmailVerificationEnabled)
	common.OptionMap["GitHubOAuthEnabled"] = strconv.FormatBool(common.GitHubOAuthEnabled)
	common.OptionMap["LinuxDOOAuthEnabled"] = strconv.FormatBool(common.LinuxDOOAuthEnabled)
	common.OptionMap["TelegramOAuthEnabled"] = strconv.FormatBool(common.TelegramOAuthEnabled)
	common.OptionMap["WeChatAuthEnabled"] = strconv.FormatBool(common.WeChatAuthEnabled)
	common.OptionMap["TurnstileCheckEnabled"] = strconv.FormatBool(common.TurnstileCheckEnabled)
	common.OptionMap["TencentCaptchaEnabled"] = strconv.FormatBool(common.TencentCaptchaEnabled)
	common.OptionMap["RegisterEnabled"] = strconv.FormatBool(common.RegisterEnabled)
	common.OptionMap["RegisterIPLimitEnabled"] = strconv.FormatBool(common.RegisterIPLimitEnabled)
	common.OptionMap["AutomaticDisableChannelEnabled"] = strconv.FormatBool(common.AutomaticDisableChannelEnabled)
	common.OptionMap["AutomaticEnableChannelEnabled"] = strconv.FormatBool(common.AutomaticEnableChannelEnabled)
	common.OptionMap["LogConsumeEnabled"] = strconv.FormatBool(common.LogConsumeEnabled)
	common.OptionMap["ErrorLogEnabled"] = strconv.FormatBool(constant.ErrorLogEnabled)
	common.OptionMap["DisplayInCurrencyEnabled"] = strconv.FormatBool(common.DisplayInCurrencyEnabled)
	common.OptionMap["DisplayTokenStatEnabled"] = strconv.FormatBool(common.DisplayTokenStatEnabled)
	common.OptionMap["DrawingEnabled"] = strconv.FormatBool(common.DrawingEnabled)
	common.OptionMap["TaskEnabled"] = strconv.FormatBool(common.TaskEnabled)
	common.OptionMap["DataExportEnabled"] = strconv.FormatBool(common.DataExportEnabled)
	common.OptionMap["ChannelDisableThreshold"] = strconv.FormatFloat(common.ChannelDisableThreshold, 'f', -1, 64)
	common.OptionMap["EmailDomainRestrictionEnabled"] = strconv.FormatBool(common.EmailDomainRestrictionEnabled)
	common.OptionMap["EmailDomainBlacklistEnabled"] = strconv.FormatBool(common.EmailDomainBlacklistEnabled)
	common.OptionMap["EmailAliasRestrictionEnabled"] = strconv.FormatBool(common.EmailAliasRestrictionEnabled)
	common.OptionMap["EmailDomainWhitelist"] = strings.Join(common.EmailDomainWhitelist, ",")
	common.OptionMap["EmailDomainBlacklist"] = strings.Join(common.EmailDomainBlacklist, ",")
	common.OptionMap["SMTPServer"] = ""
	common.OptionMap["SMTPFrom"] = ""
	common.OptionMap["SMTPPort"] = strconv.Itoa(common.SMTPPort)
	common.OptionMap["SMTPAccount"] = ""
	common.OptionMap["SMTPToken"] = ""
	common.OptionMap["SMTPAccountPool"] = ""
	common.OptionMap["BeefTVSMTPAccountPool"] = ""
	common.OptionMap["SMTPSSLEnabled"] = strconv.FormatBool(common.SMTPSSLEnabled)
	common.OptionMap["SMTPForceAuthLogin"] = strconv.FormatBool(common.SMTPForceAuthLogin)
	common.OptionMap["Notice"] = ""
	common.OptionMap["About"] = ""
	common.OptionMap["HomePageContent"] = ""
	common.OptionMap["Footer"] = common.Footer
	common.OptionMap["SystemName"] = common.SystemName
	common.OptionMap["Logo"] = common.Logo
	common.OptionMap["ServerAddress"] = ""
	common.OptionMap["WorkerUrl"] = system_setting.WorkerUrl
	common.OptionMap["WorkerValidKey"] = system_setting.WorkerValidKey
	common.OptionMap["WorkerAllowHttpImageRequestEnabled"] = strconv.FormatBool(system_setting.WorkerAllowHttpImageRequestEnabled)
	common.OptionMap["PayAddress"] = ""
	common.OptionMap["CustomCallbackAddress"] = ""
	common.OptionMap["EpayId"] = ""
	common.OptionMap["EpayKey"] = ""
	common.OptionMap["Price"] = strconv.FormatFloat(operation_setting.Price, 'f', -1, 64)
	common.OptionMap["USDExchangeRate"] = strconv.FormatFloat(operation_setting.USDExchangeRate, 'f', -1, 64)
	common.OptionMap["USDExchangeRateLastSync"] = strconv.FormatInt(operation_setting.USDExchangeRateLastSync, 10)
	common.OptionMap["FXSyncEnabled"] = strconv.FormatBool(operation_setting.FXSyncEnabled())
	common.OptionMap["MinTopUp"] = strconv.Itoa(operation_setting.MinTopUp)
	common.OptionMap["StripeMinTopUp"] = strconv.Itoa(setting.StripeMinTopUp)
	common.OptionMap["StripeApiSecret"] = setting.StripeApiSecret
	common.OptionMap["StripeWebhookSecret"] = setting.StripeWebhookSecret
	common.OptionMap["StripePriceId"] = setting.StripePriceId
	common.OptionMap["StripeUnitPrice"] = strconv.FormatFloat(setting.StripeUnitPrice, 'f', -1, 64)
	common.OptionMap["StripePromotionCodesEnabled"] = strconv.FormatBool(setting.StripePromotionCodesEnabled)
	common.OptionMap["InfiniEnabled"] = strconv.FormatBool(setting.InfiniEnabled)
	common.OptionMap["InfiniBaseURL"] = setting.InfiniBaseURL
	common.OptionMap["InfiniKeyId"] = setting.InfiniKeyId
	common.OptionMap["InfiniSecretKey"] = setting.InfiniSecretKey
	common.OptionMap["InfiniWebhookSecret"] = setting.InfiniWebhookSecret
	common.OptionMap["InfiniUnitPrice"] = strconv.FormatFloat(setting.InfiniUnitPrice, 'f', -1, 64)
	common.OptionMap["InfiniDiscount"] = strconv.FormatFloat(setting.InfiniDiscount, 'f', -1, 64)
	common.OptionMap["InfiniUSDExchangeRate"] = strconv.FormatFloat(setting.InfiniUSDExchangeRate, 'f', -1, 64)
	common.OptionMap["InfiniMinTopUp"] = strconv.Itoa(setting.InfiniMinTopUp)
	common.OptionMap["InfiniNotifyURL"] = setting.InfiniNotifyURL
	common.OptionMap["InfiniReturnURL"] = setting.InfiniReturnURL
	common.OptionMap["InfiniBFShopWebhookURL"] = setting.InfiniBFShopWebhookURL
	common.OptionMap["CreemApiKey"] = setting.CreemApiKey
	common.OptionMap["CreemProducts"] = setting.CreemProducts
	common.OptionMap["CreemTestMode"] = strconv.FormatBool(setting.CreemTestMode)
	common.OptionMap["CreemWebhookSecret"] = setting.CreemWebhookSecret
	common.OptionMap["PayPalEnabled"] = strconv.FormatBool(setting.PayPalEnabled)
	common.OptionMap["PayPalClientID"] = setting.PayPalClientID
	common.OptionMap["PayPalClientSecret"] = setting.PayPalClientSecret
	common.OptionMap["PayPalWebhookID"] = setting.PayPalWebhookID
	common.OptionMap["PayPalSandbox"] = strconv.FormatBool(setting.PayPalSandbox)
	common.OptionMap["PayPalUnitPrice"] = strconv.FormatFloat(setting.PayPalUnitPrice, 'f', -1, 64)
	common.OptionMap["PayPalMinTopUp"] = strconv.Itoa(setting.PayPalMinTopUp)
	common.OptionMap["GlobalPayPalEnabled"] = strconv.FormatBool(setting.GlobalPayPalEnabled)
	common.OptionMap["GlobalPayPalClientID"] = setting.GlobalPayPalClientID
	common.OptionMap["GlobalPayPalClientSecret"] = setting.GlobalPayPalClientSecret
	common.OptionMap["GlobalPayPalWebhookID"] = setting.GlobalPayPalWebhookID
	common.OptionMap["GlobalPayPalSandbox"] = strconv.FormatBool(setting.GlobalPayPalSandbox)
	common.OptionMap["EnterpriseAnywayEnabled"] = strconv.FormatBool(setting.EnterpriseAnywayEnabled.Load())
	common.OptionMap["GlobalAnywayEnabled"] = strconv.FormatBool(setting.GlobalAnywayEnabled)
	common.OptionMap["GlobalAnywayCardEnabled"] = strconv.FormatBool(setting.GlobalAnywayCardEnabled)
	common.OptionMap["GlobalAnywayFlexibleAmount"] = strconv.FormatBool(setting.GlobalAnywayFlexibleAmount)
	common.OptionMap["GlobalAnywayMerchantAPIKey"] = setting.GlobalAnywayMerchantAPIKey
	common.OptionMap["GlobalAnywayCredit10ProductID"] = setting.GlobalAnywayCredit10ProductID
	common.OptionMap["GlobalAnywayCredit10PaymentLinkID"] = setting.GlobalAnywayCredit10PaymentLinkID
	common.OptionMap["GlobalAnywayCredit10PaymentLink"] = setting.GlobalAnywayCredit10PaymentLink
	common.OptionMap["GlobalAnywayCryptoEnabled"] = strconv.FormatBool(setting.GlobalAnywayCryptoEnabled)
	common.OptionMap["GlobalAnywayCryptoFlexibleAmount"] = strconv.FormatBool(setting.GlobalAnywayCryptoFlexibleAmount)
	common.OptionMap["GlobalAnywayCryptoProvider"] = setting.GlobalAnywayCryptoProvider
	common.OptionMap["GlobalAnywayCryptoPaymentLinkID"] = setting.GlobalAnywayCryptoPaymentLinkID
	common.OptionMap["GlobalAnywayCryptoPaymentLink"] = setting.GlobalAnywayCryptoPaymentLink
	common.OptionMap["WaffoEnabled"] = strconv.FormatBool(setting.WaffoEnabled)
	common.OptionMap["WaffoApiKey"] = setting.WaffoApiKey
	common.OptionMap["WaffoPrivateKey"] = setting.WaffoPrivateKey
	common.OptionMap["WaffoPublicCert"] = setting.WaffoPublicCert
	common.OptionMap["WaffoSandboxPublicCert"] = setting.WaffoSandboxPublicCert
	common.OptionMap["WaffoSandboxApiKey"] = setting.WaffoSandboxApiKey
	common.OptionMap["WaffoSandboxPrivateKey"] = setting.WaffoSandboxPrivateKey
	common.OptionMap["WaffoSandbox"] = strconv.FormatBool(setting.WaffoSandbox)
	common.OptionMap["WaffoMerchantId"] = setting.WaffoMerchantId
	common.OptionMap["WaffoNotifyUrl"] = setting.WaffoNotifyUrl
	common.OptionMap["WaffoReturnUrl"] = setting.WaffoReturnUrl
	common.OptionMap["WaffoSubscriptionReturnUrl"] = setting.WaffoSubscriptionReturnUrl
	common.OptionMap["WaffoCurrency"] = setting.WaffoCurrency
	common.OptionMap["WaffoUnitPrice"] = strconv.FormatFloat(setting.WaffoUnitPrice, 'f', -1, 64)
	common.OptionMap["WaffoMinTopUp"] = strconv.Itoa(setting.WaffoMinTopUp)
	common.OptionMap["WaffoPayMethods"] = setting.WaffoPayMethods2JsonString()
	common.OptionMap["TopupGroupRatio"] = common.TopupGroupRatio2JSONString()
	common.OptionMap["Chats"] = setting.Chats2JsonString()
	common.OptionMap["AutoGroups"] = setting.AutoGroups2JsonString()
	common.OptionMap["DefaultUseAutoGroup"] = strconv.FormatBool(setting.DefaultUseAutoGroup)
	common.OptionMap["PayMethods"] = operation_setting.PayMethods2JsonString()
	common.OptionMap["GitHubClientId"] = ""
	common.OptionMap["GitHubClientSecret"] = ""
	common.OptionMap["TelegramBotToken"] = ""
	common.OptionMap["TelegramBotName"] = ""
	common.OptionMap["WeChatServerAddress"] = ""
	common.OptionMap["WeChatServerToken"] = ""
	common.OptionMap["WeChatAccountQRCodeImageURL"] = ""
	common.OptionMap["TurnstileSiteKey"] = ""
	common.OptionMap["TurnstileSecretKey"] = ""
	common.OptionMap["TencentCaptchaAppId"] = ""
	common.OptionMap["TencentCaptchaAppSecretKey"] = ""
	common.OptionMap["TencentCaptchaSecretId"] = ""
	common.OptionMap["TencentCaptchaSecretKey"] = ""
	common.OptionMap["QuotaForNewUser"] = strconv.Itoa(common.QuotaForNewUser)
	common.OptionMap["QuotaForInviter"] = strconv.Itoa(common.QuotaForInviter)
	common.OptionMap["QuotaForInvitee"] = strconv.Itoa(common.QuotaForInvitee)
	common.OptionMap["QuotaForInviterRate"] = strconv.FormatFloat(common.QuotaForInviterRate, 'f', -1, 64)
	common.OptionMap["QuotaForInviterRateGlobal"] = strconv.FormatFloat(common.QuotaForInviterRateGlobal, 'f', -1, 64)
	common.OptionMap["QuotaForInviterRateEnterprise"] = strconv.FormatFloat(common.QuotaForInviterRateEnterprise, 'f', -1, 64)
	common.OptionMap["RegisterDefaultGroup"] = common.RegisterDefaultGroup
	common.OptionMap["QuotaRemindThreshold"] = strconv.Itoa(common.EffectiveDefaultQuotaRemindThreshold())
	channelBalanceAlertEnabled, channelBalanceAlertEmails, channelBalanceAlertThreshold, channelBalanceAlertIntervalMinutes, channelBalanceAlertSuppressSeconds := common.GetChannelBalanceAlertConfigSnapshot()
	common.OptionMap["ChannelBalanceAlertEnabled"] = strconv.FormatBool(channelBalanceAlertEnabled)
	common.OptionMap["ChannelBalanceAlertEmails"] = channelBalanceAlertEmails
	common.OptionMap["ChannelBalanceAlertThreshold"] = strconv.FormatFloat(channelBalanceAlertThreshold, 'f', -1, 64)
	common.OptionMap["ChannelBalanceAlertIntervalMinutes"] = strconv.Itoa(channelBalanceAlertIntervalMinutes)
	common.OptionMap["ChannelBalanceAlertSuppressSeconds"] = strconv.Itoa(channelBalanceAlertSuppressSeconds)
	common.OptionMap["PreConsumedQuota"] = strconv.Itoa(common.PreConsumedQuota)
	common.OptionMap["ModelRequestRateLimitCount"] = strconv.Itoa(setting.ModelRequestRateLimitCount)
	common.OptionMap["ModelRequestRateLimitDurationMinutes"] = strconv.Itoa(setting.ModelRequestRateLimitDurationMinutes)
	common.OptionMap["ModelRequestRateLimitSuccessCount"] = strconv.Itoa(setting.ModelRequestRateLimitSuccessCount)
	common.OptionMap["ModelRequestRateLimitGroup"] = setting.ModelRequestRateLimitGroup2JSONString()
	common.OptionMap["ModelRatio"] = ratio_setting.ModelRatio2JSONString()
	common.OptionMap["ModelPrice"] = ratio_setting.ModelPrice2JSONString()
	common.OptionMap[ratio_setting.EnterpriseCNYPricebookOptionKey] = ratio_setting.EnterpriseCNYPricebookJSON()
	common.OptionMap[ratio_setting.GlobalUSDPricebookOptionKey] = ratio_setting.GlobalUSDPricebook2JSONString()
	common.OptionMap[ratio_setting.WorkBuddyCNYPricebookOptionKey] = ratio_setting.WorkBuddyCNYPricebook2JSONString()
	common.OptionMap[ratio_setting.VideoCatalogOptionKey] = ratio_setting.VideoCatalogJSON()
	common.OptionMap[ratio_setting.VideoPriceLadderOptionKey] = ratio_setting.VideoPriceLadder2JSONString()
	common.OptionMap[ratio_setting.TokenBoxVideoPriceOptionKey] = ratio_setting.TokenBoxVideoPriceJSON()
	common.OptionMap[ratio_setting.PricebookBindingsOptionKey] = ratio_setting.PricebookBindingsJSON()
	common.OptionMap[ratio_setting.LongContextPriceTierOptionKey] = ratio_setting.LongContextPriceTier2JSONString()
	common.OptionMap["CacheRatio"] = ratio_setting.CacheRatio2JSONString()
	common.OptionMap["CreateCacheRatio"] = ratio_setting.CreateCacheRatio2JSONString()
	common.OptionMap[ratio_setting.EnterpriseModelGroupsOptionKey] = ratio_setting.EnterpriseModelGroupsJSON()
	common.OptionMap["GroupRatio"] = ratio_setting.GroupRatio2JSONString()
	common.OptionMap["GroupGroupRatio"] = ratio_setting.GroupGroupRatio2JSONString()
	common.OptionMap["UserUsableGroups"] = setting.UserUsableGroups2JSONString()
	common.OptionMap["CompletionRatio"] = ratio_setting.CompletionRatio2JSONString()
	common.OptionMap["ImageRatio"] = ratio_setting.ImageRatio2JSONString()
	common.OptionMap["AudioRatio"] = ratio_setting.AudioRatio2JSONString()
	common.OptionMap["AudioCompletionRatio"] = ratio_setting.AudioCompletionRatio2JSONString()
	common.OptionMap["TopUpLink"] = common.TopUpLink
	//common.OptionMap["ChatLink"] = common.ChatLink
	//common.OptionMap["ChatLink2"] = common.ChatLink2
	common.OptionMap["QuotaPerUnit"] = strconv.FormatFloat(common.QuotaPerUnit, 'f', -1, 64)
	common.OptionMap["RetryTimes"] = strconv.Itoa(common.RetryTimes)
	common.OptionMap["DataExportInterval"] = strconv.Itoa(common.DataExportInterval)
	common.OptionMap["DataExportDefaultTime"] = common.DataExportDefaultTime
	common.OptionMap["DefaultCollapseSidebar"] = strconv.FormatBool(common.DefaultCollapseSidebar)
	common.OptionMap["MjNotifyEnabled"] = strconv.FormatBool(setting.MjNotifyEnabled)
	common.OptionMap["MjAccountFilterEnabled"] = strconv.FormatBool(setting.MjAccountFilterEnabled)
	common.OptionMap["MjModeClearEnabled"] = strconv.FormatBool(setting.MjModeClearEnabled)
	common.OptionMap["MjForwardUrlEnabled"] = strconv.FormatBool(setting.MjForwardUrlEnabled)
	common.OptionMap["MjActionCheckSuccessEnabled"] = strconv.FormatBool(setting.MjActionCheckSuccessEnabled)
	common.OptionMap["CheckSensitiveEnabled"] = strconv.FormatBool(setting.CheckSensitiveEnabled)
	common.OptionMap["DemoSiteEnabled"] = strconv.FormatBool(operation_setting.DemoSiteEnabled)
	common.OptionMap["SelfUseModeEnabled"] = strconv.FormatBool(operation_setting.SelfUseModeEnabled)
	common.OptionMap["ModelRequestRateLimitEnabled"] = strconv.FormatBool(setting.ModelRequestRateLimitEnabled)
	common.OptionMap["CheckSensitiveOnPromptEnabled"] = strconv.FormatBool(setting.CheckSensitiveOnPromptEnabled)
	common.OptionMap["StopOnSensitiveEnabled"] = strconv.FormatBool(setting.StopOnSensitiveEnabled)
	common.OptionMap["SensitiveWords"] = setting.SensitiveWordsToString()
	common.OptionMap["SensitiveWordsByRole"] = setting.SensitiveWordsByRoleToString()
	common.OptionMap["SensitiveSystemPromptEnabled"] = strconv.FormatBool(setting.SensitiveSystemPromptEnabled)
	common.OptionMap["SensitiveSystemPromptOverrideEnabled"] = strconv.FormatBool(setting.SensitiveSystemPromptOverrideEnabled)
	common.OptionMap["SensitiveSystemPromptGroups"] = setting.SensitiveSystemPromptGroupsToString()
	common.OptionMap["SensitiveSystemPrompt"] = setting.SensitiveSystemPrompt
	common.OptionMap["StreamCacheQueueLength"] = strconv.Itoa(setting.StreamCacheQueueLength)
	common.OptionMap["RiskControlEnabled"] = strconv.FormatBool(setting.RiskControlEnabled)
	common.OptionMap["RiskControlMode"] = setting.RiskControlMode
	common.OptionMap["RiskControlOpenAISafetyIdentifierMode"] = setting.RiskControlOpenAISafetyIdentifierMode
	common.OptionMap["RiskControlOpenAIModerationMode"] = setting.RiskControlOpenAIModerationMode
	common.OptionMap["RiskControlOpenAIModerationBaseURL"] = setting.RiskControlOpenAIModerationBaseURL
	common.OptionMap["RiskControlOpenAIModerationModel"] = setting.RiskControlOpenAIModerationModel
	common.OptionMap["RiskControlOpenAIModerationTimeoutMs"] = strconv.Itoa(setting.RiskControlOpenAIModerationTimeoutMs)
	common.OptionMap["RiskControlOpenAIModerationUserCooldownSeconds"] = strconv.Itoa(setting.RiskControlOpenAIModerationUserCooldownSeconds)
	common.OptionMap["RiskControlOpenAIModerationActionMinScore"] = strconv.FormatFloat(setting.RiskControlOpenAIModerationActionMinScore, 'f', -1, 64)
	common.OptionMap["RiskControlOpenAIModerationActionCategories"] = setting.RiskControlOpenAIModerationActionCategories
	common.OptionMap["RiskControlAutoUserDisableMode"] = setting.RiskControlAutoUserDisableMode
	common.OptionMap[RiskControlUserWhitelistOptionKey] = setting.RiskControlUserWhitelist
	common.OptionMap["RiskControlSecretVersion"] = setting.RiskControlSecretVersion
	common.OptionMap["RiskControlSecret"] = setting.RiskControlSecret
	common.OptionMap["RiskControlFailOpen"] = strconv.FormatBool(setting.RiskControlFailOpen)
	common.OptionMap["RiskControlEventRetentionDays"] = strconv.Itoa(setting.RiskControlEventRetentionDays)
	common.OptionMap["RiskControlContactQQ"] = setting.RiskControlContactQQ
	common.OptionMap["AutomaticDisableKeywords"] = operation_setting.AutomaticDisableKeywordsToString()
	common.OptionMap["AutomaticDisableStatusCodes"] = operation_setting.AutomaticDisableStatusCodesToString()
	common.OptionMap["AutomaticRetryStatusCodes"] = operation_setting.AutomaticRetryStatusCodesToString()
	common.OptionMap["ExposeRatioEnabled"] = strconv.FormatBool(ratio_setting.IsExposeRatioEnabled())

	// 先将环境变量种子同步到性能设置，再导出默认配置，随后由数据库覆盖
	performance_setting.ApplyEnvDefaults()
	// 自动添加所有注册的模型配置
	modelConfigs := config.GlobalConfig.ExportAllConfigs()
	for k, v := range modelConfigs {
		common.OptionMap[k] = v
	}

	common.OptionMapRWMutex.Unlock()
	seedDouble11TopupCampaignOptions()
	loadOptionsFromDatabase()
}

const double11TopupCampaignSeedOptionKey = "double11_2026_topup_campaign_seeded"

func seedDouble11TopupCampaignOptions() {
	if DB == nil || !DB.Migrator().HasTable(&Option{}) {
		return
	}
	var marker Option
	if err := DB.Where(&Option{Key: double11TopupCampaignSeedOptionKey}).First(&marker).Error; err == nil && marker.Value == "true" {
		return
	}
	defaultTiersJSON, err := common.Marshal(operation_setting.DefaultTopupBonusTiers())
	if err != nil {
		return
	}
	seedValues := map[string]string{
		"MinTopUp":                         "20",
		"payment_setting.amount_options":   "[20,50,100,200,500,1000]",
		"topup_bonus_setting.enabled":      "true",
		"topup_bonus_setting.tiers":        string(defaultTiersJSON),
		double11TopupCampaignSeedOptionKey: "true",
	}
	if err := UpdateOptionsAtomically(seedValues); err != nil {
		common.SysLog("seedDouble11TopupCampaignOptions failed: " + err.Error())
	}
}

var externalAPIModelLimitsMu sync.Mutex

func loadOptionsFromDatabase() {
	options, _ := AllOption()
	globalAnywayConfig := setting.GetGlobalAnywayConfiguration()
	globalAnywayValues := make(map[string]string, 11)
	globalAnywaySeen := false
	globalAnywayValid := true
	for _, option := range options {
		if strings.HasPrefix(option.Key, "GlobalAnyway") {
			globalAnywaySeen = true
			if err := validateOptionValue(option.Key, option.Value); err != nil {
				common.SysLog(fmt.Sprintf("loadOptionsFromDatabase: skip invalid Anyway configuration: %v", err))
				globalAnywayValid = false
				continue
			}
			globalAnywayValues[option.Key] = option.Value
			switch option.Key {
			case "GlobalAnywayEnabled":
				globalAnywayConfig.Enabled = option.Value == "true"
			case "GlobalAnywayCardEnabled":
				globalAnywayConfig.CardEnabled = option.Value == "true"
			case "GlobalAnywayFlexibleAmount":
				globalAnywayConfig.FlexibleAmount = option.Value == "true"
			case "GlobalAnywayMerchantAPIKey":
				globalAnywayConfig.MerchantAPIKey = strings.TrimSpace(option.Value)
			case "GlobalAnywayCredit10ProductID":
				globalAnywayConfig.ProductID = strings.TrimSpace(option.Value)
			case "GlobalAnywayCredit10PaymentLinkID":
				globalAnywayConfig.PaymentLinkID = strings.TrimSpace(option.Value)
			case "GlobalAnywayCredit10PaymentLink":
				globalAnywayConfig.PaymentLink = strings.TrimSpace(option.Value)
			case "GlobalAnywayCryptoEnabled":
				globalAnywayConfig.CryptoEnabled = option.Value == "true"
			case "GlobalAnywayCryptoFlexibleAmount":
				globalAnywayConfig.CryptoFlexibleAmount = option.Value == "true"
			case "GlobalAnywayCryptoProvider":
				globalAnywayConfig.CryptoProvider = strings.TrimSpace(option.Value)
			case "GlobalAnywayCryptoPaymentLinkID":
				globalAnywayConfig.CryptoPaymentLinkID = strings.TrimSpace(option.Value)
			case "GlobalAnywayCryptoPaymentLink":
				globalAnywayConfig.CryptoPaymentLink = strings.TrimSpace(option.Value)
			}
			continue
		}
		if option.Key == operation_setting.ExternalAPIModelLimitsOptionKey {
			externalAPIModelLimitsMu.Lock()
			if DB != nil {
				var fresh Option
				if qErr := DB.Where("key = ?", operation_setting.ExternalAPIModelLimitsOptionKey).First(&fresh).Error; qErr == nil {
					option.Value = fresh.Value
				}
			}
			err := updateOptionMap(option.Key, option.Value)
			externalAPIModelLimitsMu.Unlock()
			if err != nil {
				common.SysLog("failed to update option map: " + err.Error())
			}
			continue
		}
		err := updateOptionMap(option.Key, option.Value)
		if err != nil {
			common.SysLog("failed to update option map: " + err.Error())
		}
	}
	if globalAnywaySeen && globalAnywayValid {
		common.OptionMapRWMutex.Lock()
		for key, value := range globalAnywayValues {
			common.OptionMap[key] = value
		}
		common.OptionMapRWMutex.Unlock()
		setting.ApplyGlobalAnywayConfiguration(globalAnywayConfig)
	}
}

func SyncOptions(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		common.SysLog("syncing options from database")
		loadOptionsFromDatabase()
	}
}

// UpdateOptionsAtomically validates every value first, writes all rows in one transaction, and only then applies
// them to memory. Used where several options must change together (pricebook bindings plus the group ratio and
// usable-group entries they depend on): a failure leaves neither the database nor the process half-updated.
func UpdateOptionsAtomically(values map[string]string) error {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := validateZpayOptionWrite(key, values[key]); err != nil {
			return err
		}
		if err := validateLegacyVideoPriceWrite(key, values[key]); err != nil {
			return err
		}
		if err := validateOptionValue(key, values[key]); err != nil {
			return err
		}
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		for _, key := range keys {
			var option Option
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("key = ?", key).First(&option).Error; err != nil {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return fmt.Errorf("lock option %s: %w", key, err)
				}
				option = Option{Key: key}
			}
			option.Value = values[key]
			if err := tx.Save(&option).Error; err != nil {
				return fmt.Errorf("save option %s: %w", key, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := updateOptionMap(key, values[key]); err != nil {
			return err
		}
	}
	return nil
}

func UpdateOption(key string, value string) error {
	if err := validateZpayOptionWrite(key, value); err != nil {
		return err
	}
	if err := validateLegacyVideoPriceWrite(key, value); err != nil {
		return err
	}
	// Pre-validate value-range constraints before any persistence write.
	// Failing here = no DB / OptionMap / variable touched (避免 split-brain)。
	if err := validateOptionValue(key, value); err != nil {
		return err
	}

	if key == operation_setting.ExternalAPIModelLimitsOptionKey {
		externalAPIModelLimitsMu.Lock()
		defer externalAPIModelLimitsMu.Unlock()
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: key, Value: "{}"}).Error; err != nil {
				return err
			}
			var option Option
			if err := forUpdateTx(tx).Where("key = ?", key).First(&option).Error; err != nil {
				return err
			}
			return tx.Model(&Option{}).Where("key = ?", key).Update("value", value).Error
		})
		if err != nil {
			return fmt.Errorf("Save option %s: %w", key, err)
		}
		return updateOptionMap(key, value)
	}

	// Save to database first
	option := Option{
		Key: key,
	}
	// https://gorm.io/docs/update.html#Save-All-Fields
	if err := DB.FirstOrCreate(&option, Option{Key: key}).Error; err != nil {
		return fmt.Errorf("FirstOrCreate option %s: %w", key, err)
	}
	option.Value = value
	// Save is a combination function.
	// If save value does not contain primary key, it will execute Create,
	// otherwise it will execute Update (with all fields).
	if err := DB.Save(&option).Error; err != nil {
		return fmt.Errorf("Save option %s: %w", key, err)
	}
	// Update OptionMap
	return updateOptionMap(key, value)
}

// MutateExternalAPIModelLimitsOption atomically updates token_setting.external_api_model_limits
// under a database row lock (SELECT ... FOR UPDATE on Postgres/MySQL, writer txn on SQLite)
// so concurrent admin edits and Root PUT /api/option/ writes cannot lose updates.
// The in-memory snapshot is updated only after the DB transaction commits.
func MutateExternalAPIModelLimitsOption(mutate func(current map[string]operation_setting.ExternalAPIModelLimit) (map[string]operation_setting.ExternalAPIModelLimit, error)) (map[string]operation_setting.ExternalAPIModelLimit, error) {
	if DB == nil {
		return nil, errors.New("database is nil")
	}
	externalAPIModelLimitsMu.Lock()
	defer externalAPIModelLimitsMu.Unlock()
	var finalMap map[string]operation_setting.ExternalAPIModelLimit
	var encoded string
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: operation_setting.ExternalAPIModelLimitsOptionKey, Value: "{}"}).Error; err != nil {
			return err
		}
		var option Option
		if err := forUpdateTx(tx).Where("key = ?", operation_setting.ExternalAPIModelLimitsOptionKey).First(&option).Error; err != nil {
			return err
		}
		current := map[string]operation_setting.ExternalAPIModelLimit{}
		if trimmed := strings.TrimSpace(option.Value); trimmed != "" {
			parsed, parseErr := operation_setting.ParseExternalAPIModelLimitsJSON(trimmed)
			if parseErr != nil {
				return parseErr
			}
			current = parsed
		}

		updated, mutateErr := mutate(current)
		if mutateErr != nil {
			return mutateErr
		}
		normalized, normErr := operation_setting.ValidateAndNormalizeExternalAPIModelLimits(updated, operation_setting.MaxExternalAPIModelLimitEntries)
		if normErr != nil {
			return normErr
		}
		rawBytes, marshalErr := json.Marshal(normalized)
		if marshalErr != nil {
			return marshalErr
		}
		encoded = string(rawBytes)
		if err := validateOptionValue(operation_setting.ExternalAPIModelLimitsOptionKey, encoded); err != nil {
			return err
		}
		if err := tx.Model(&Option{}).
			Where("key = ?", operation_setting.ExternalAPIModelLimitsOptionKey).
			Update("value", encoded).Error; err != nil {
			return err
		}
		finalMap = normalized
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := updateOptionMap(operation_setting.ExternalAPIModelLimitsOptionKey, encoded); err != nil {
		return nil, err
	}
	return finalMap, nil
}

// UpdateWorkBuddyCNYPricebookOption performs a database-backed compare-and-swap.
// The DB row is the concurrency source of truth; the in-memory pricebook is
// updated only after the transaction commits.
func UpdateWorkBuddyCNYPricebookOption(expectedVersion string, value string) error {
	if err := validateLegacyVideoPriceWrite(ratio_setting.WorkBuddyCNYPricebookOptionKey, value); err != nil {
		return err
	}
	if expectedVersion == "" {
		return errors.New("expected WorkBuddy pricebook version is required")
	}
	if err := validateOptionValue(ratio_setting.WorkBuddyCNYPricebookOptionKey, value); err != nil {
		return err
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var option Option
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("key = ?", ratio_setting.WorkBuddyCNYPricebookOptionKey).First(&option).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			option = Option{Key: ratio_setting.WorkBuddyCNYPricebookOptionKey, Value: "{}"}
			if err := tx.Create(&option).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		currentVersion := ratio_setting.WorkBuddyCNYPricebookVersionForJSON(option.Value)
		if currentVersion == "" || currentVersion != expectedVersion {
			return ErrOptionVersionConflict
		}
		return tx.Model(&Option{}).
			Where("key = ?", ratio_setting.WorkBuddyCNYPricebookOptionKey).
			Update("value", value).Error
	})
	if err != nil {
		return err
	}
	return updateOptionMap(ratio_setting.WorkBuddyCNYPricebookOptionKey, value)
}

func GetWorkBuddyCNYPricebookOption() (map[string]ratio_setting.WorkBuddyCNYModelPrice, string, error) {
	raw := "{}"
	var option Option
	err := DB.Where("key = ?", ratio_setting.WorkBuddyCNYPricebookOptionKey).First(&option).Error
	if err == nil {
		raw = option.Value
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", err
	}
	prices, err := ratio_setting.ParseWorkBuddyCNYPricebook(raw)
	if err != nil {
		return nil, "", err
	}
	return prices, ratio_setting.WorkBuddyCNYPricebookVersionForJSON(raw), nil
}

func GetVideoPriceLadderOption() (map[string]ratio_setting.VideoPriceLadder, string, error) {
	raw := ratio_setting.VideoPriceLadder2JSONString()
	var option Option
	err := DB.Where("key = ?", ratio_setting.VideoPriceLadderOptionKey).First(&option).Error
	if err == nil {
		raw = option.Value
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", err
	}
	prices, err := ratio_setting.ParseVideoPriceLadder(raw)
	if err != nil {
		return nil, "", err
	}
	return prices, ratio_setting.VideoPriceLadderVersionForJSON(raw), nil
}

func UpdateVideoPriceLadderOption(expectedVersion string, value string) error {
	if err := validateLegacyVideoPriceWrite(ratio_setting.VideoPriceLadderOptionKey, value); err != nil {
		return err
	}
	if expectedVersion == "" {
		return errors.New("expected video price ladder version is required")
	}
	if err := validateOptionValue(ratio_setting.VideoPriceLadderOptionKey, value); err != nil {
		return err
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var option Option
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("key = ?", ratio_setting.VideoPriceLadderOptionKey).First(&option).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			option = Option{Key: ratio_setting.VideoPriceLadderOptionKey, Value: ratio_setting.VideoPriceLadder2JSONString()}
			if err := tx.Create(&option).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		currentVersion := ratio_setting.VideoPriceLadderVersionForJSON(option.Value)
		if currentVersion == "" || currentVersion != expectedVersion {
			return ErrOptionVersionConflict
		}
		return tx.Model(&Option{}).
			Where("key = ?", ratio_setting.VideoPriceLadderOptionKey).
			Update("value", value).Error
	})
	if err != nil {
		return err
	}
	return updateOptionMap(ratio_setting.VideoPriceLadderOptionKey, value)
}

func UpdateGlobalAnywayConfiguration(config setting.GlobalAnywayConfiguration) error {
	config.MerchantAPIKey = strings.TrimSpace(config.MerchantAPIKey)
	config.ProductID = strings.TrimSpace(config.ProductID)
	config.PaymentLinkID = strings.TrimSpace(config.PaymentLinkID)
	config.PaymentLink = strings.TrimSpace(config.PaymentLink)
	config.CryptoProvider = strings.TrimSpace(config.CryptoProvider)
	config.CryptoPaymentLinkID = strings.TrimSpace(config.CryptoPaymentLinkID)
	config.CryptoPaymentLink = strings.TrimSpace(config.CryptoPaymentLink)
	values := map[string]string{
		"GlobalAnywayEnabled":               strconv.FormatBool(config.Enabled),
		"GlobalAnywayCardEnabled":           strconv.FormatBool(config.CardEnabled),
		"GlobalAnywayFlexibleAmount":        strconv.FormatBool(config.FlexibleAmount),
		"GlobalAnywayMerchantAPIKey":        config.MerchantAPIKey,
		"GlobalAnywayCredit10ProductID":     config.ProductID,
		"GlobalAnywayCredit10PaymentLinkID": config.PaymentLinkID,
		"GlobalAnywayCredit10PaymentLink":   config.PaymentLink,
		"GlobalAnywayCryptoEnabled":         strconv.FormatBool(config.CryptoEnabled),
		"GlobalAnywayCryptoFlexibleAmount":  strconv.FormatBool(config.CryptoFlexibleAmount),
		"GlobalAnywayCryptoProvider":        config.CryptoProvider,
		"GlobalAnywayCryptoPaymentLinkID":   config.CryptoPaymentLinkID,
		"GlobalAnywayCryptoPaymentLink":     config.CryptoPaymentLink,
	}
	keys := make([]string, 0, len(values))
	for key, value := range values {
		if err := validateOptionValue(key, value); err != nil {
			return err
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if err := DB.Transaction(func(tx *gorm.DB) error {
		for _, key := range keys {
			var option Option
			err := tx.Where("key = ?", key).First(&option).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				if err := tx.Create(&Option{Key: key, Value: values[key]}).Error; err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			if err := tx.Model(&option).Update("value", values[key]).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	common.OptionMapRWMutex.Lock()
	for _, key := range keys {
		common.OptionMap[key] = values[key]
	}
	common.OptionMapRWMutex.Unlock()
	setting.ApplyGlobalAnywayConfiguration(config)
	return nil
}

func DisableGlobalAnyway() error {
	const key = "GlobalAnywayEnabled"
	const value = "false"
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var option Option
		err := tx.Where("key = ?", key).First(&option).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Create(&Option{Key: key, Value: value}).Error
		}
		if err != nil {
			return err
		}
		return tx.Model(&option).Update("value", value).Error
	}); err != nil {
		return err
	}
	common.OptionMapRWMutex.Lock()
	common.OptionMap[key] = value
	common.OptionMapRWMutex.Unlock()
	config := setting.GetGlobalAnywayConfiguration()
	config.Enabled = false
	setting.ApplyGlobalAnywayConfiguration(config)
	return nil
}

func UpdateRiskControlUserWhitelistOption(userID int, whitelisted bool) (string, bool, error) {
	const maxAttempts = 5
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var option Option
		err := DB.Where("key = ?", RiskControlUserWhitelistOptionKey).First(&option).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			nextValue, changed, setErr := setting.SetRiskControlUserWhitelistValue("", userID, whitelisted)
			if setErr != nil {
				return "", false, setErr
			}
			if !changed {
				return nextValue, false, updateOptionMap(RiskControlUserWhitelistOptionKey, nextValue)
			}
			createErr := DB.Create(&Option{
				Key:   RiskControlUserWhitelistOptionKey,
				Value: nextValue,
			}).Error
			if createErr == nil {
				return nextValue, true, updateOptionMap(RiskControlUserWhitelistOptionKey, nextValue)
			}
			lastErr = createErr
			continue
		}
		if err != nil {
			return "", false, err
		}

		currentValue := option.Value
		nextValue, changed, setErr := setting.SetRiskControlUserWhitelistValue(currentValue, userID, whitelisted)
		if setErr != nil {
			return "", false, setErr
		}
		if !changed {
			return currentValue, false, updateOptionMap(RiskControlUserWhitelistOptionKey, currentValue)
		}

		result := DB.Model(&Option{}).
			Where("key = ? AND value = ?", RiskControlUserWhitelistOptionKey, currentValue).
			Update("value", nextValue)
		if result.Error != nil {
			return "", false, result.Error
		}
		if result.RowsAffected == 1 {
			return nextValue, true, updateOptionMap(RiskControlUserWhitelistOptionKey, nextValue)
		}
	}
	if lastErr != nil {
		return "", false, fmt.Errorf("update %s after retries: %w", RiskControlUserWhitelistOptionKey, lastErr)
	}
	return "", false, fmt.Errorf("update %s after retries", RiskControlUserWhitelistOptionKey)
}

func updateOptionMap(key string, value string) (err error) {
	// Bootstrap path（loadOptionsFromDatabase）会直接调用此函数，绕过
	// UpdateOption 的 pre-validate。这里再校验一次，但策略是宽松的：失败
	// 时 log + skip apply（OptionMap 和 Go 变量都不动），保证启动不被旧的
	// 脏数据 fatal 掉。Admin/cron 写入路径已经在 UpdateOption 里严格校验过，
	// 不会到这条分支。
	if key != ratio_setting.VideoCatalogOptionKey {
		if err := validateOptionValue(key, value); err != nil {
			common.SysLog(fmt.Sprintf("updateOptionMap: skip invalid %s=%q: %v", key, value, err))
			return nil
		}
	}

	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	common.OptionMap[key] = value

	// 检查是否是模型配置 - 使用更规范的方式处理
	if handleConfigUpdate(key, value) {
		return nil // 已由配置系统处理
	}

	// 处理传统配置项...
	if strings.HasSuffix(key, "Permission") {
		intValue, _ := strconv.Atoi(value)
		switch key {
		case "FileUploadPermission":
			common.FileUploadPermission = intValue
		case "FileDownloadPermission":
			common.FileDownloadPermission = intValue
		case "ImageUploadPermission":
			common.ImageUploadPermission = intValue
		case "ImageDownloadPermission":
			common.ImageDownloadPermission = intValue
		}
	}
	if strings.HasSuffix(key, "Enabled") || key == "DefaultCollapseSidebar" || key == "DefaultUseAutoGroup" || key == "SMTPForceAuthLogin" {
		boolValue := value == "true"
		switch key {
		case "PasswordRegisterEnabled":
			common.PasswordRegisterEnabled = boolValue
		case "PasswordLoginEnabled":
			common.PasswordLoginEnabled = boolValue
		case "EmailVerificationEnabled":
			common.EmailVerificationEnabled = boolValue
		case "GitHubOAuthEnabled":
			common.GitHubOAuthEnabled = boolValue
		case "LinuxDOOAuthEnabled":
			common.LinuxDOOAuthEnabled = boolValue
		case "WeChatAuthEnabled":
			common.WeChatAuthEnabled = boolValue
		case "TelegramOAuthEnabled":
			common.TelegramOAuthEnabled = boolValue
		case "TurnstileCheckEnabled":
			common.TurnstileCheckEnabled = boolValue
		case "TencentCaptchaEnabled":
			common.TencentCaptchaEnabled = boolValue
		case "RegisterEnabled":
			common.RegisterEnabled = boolValue
		case "RegisterIPLimitEnabled":
			common.RegisterIPLimitEnabled = boolValue
		case "EmailDomainRestrictionEnabled":
			common.EmailDomainRestrictionEnabled = boolValue
		case "EmailDomainBlacklistEnabled":
			common.EmailDomainBlacklistEnabled = boolValue
		case "EmailAliasRestrictionEnabled":
			common.EmailAliasRestrictionEnabled = boolValue
		case "AutomaticDisableChannelEnabled":
			common.AutomaticDisableChannelEnabled = boolValue
		case "AutomaticEnableChannelEnabled":
			common.AutomaticEnableChannelEnabled = boolValue
		case "ChannelBalanceAlertEnabled":
			common.SetChannelBalanceAlertEnabled(boolValue)
		case "LogConsumeEnabled":
			common.LogConsumeEnabled = boolValue
		case "ErrorLogEnabled":
			constant.ErrorLogEnabled = boolValue
		case "DisplayInCurrencyEnabled":
			// 兼容旧字段：同步到新配置 general_setting.quota_display_type（运行时生效）
			// true -> USD, false -> TOKENS
			newVal := "USD"
			if !boolValue {
				newVal = "TOKENS"
			}
			if cfg := config.GlobalConfig.Get("general_setting"); cfg != nil {
				_ = config.UpdateConfigFromMap(cfg, map[string]string{"quota_display_type": newVal})
			}
		case "DisplayTokenStatEnabled":
			common.DisplayTokenStatEnabled = boolValue
		case "DrawingEnabled":
			common.DrawingEnabled = boolValue
		case "TaskEnabled":
			common.TaskEnabled = boolValue
		case "DataExportEnabled":
			common.DataExportEnabled = boolValue
		case "DefaultCollapseSidebar":
			common.DefaultCollapseSidebar = boolValue
		case "MjNotifyEnabled":
			setting.MjNotifyEnabled = boolValue
		case "MjAccountFilterEnabled":
			setting.MjAccountFilterEnabled = boolValue
		case "MjModeClearEnabled":
			setting.MjModeClearEnabled = boolValue
		case "MjForwardUrlEnabled":
			setting.MjForwardUrlEnabled = boolValue
		case "MjActionCheckSuccessEnabled":
			setting.MjActionCheckSuccessEnabled = boolValue
		case "CheckSensitiveEnabled":
			setting.CheckSensitiveEnabled = boolValue
		case "DemoSiteEnabled":
			operation_setting.DemoSiteEnabled = boolValue
		case "SelfUseModeEnabled":
			operation_setting.SelfUseModeEnabled = boolValue
		case "CheckSensitiveOnPromptEnabled":
			setting.CheckSensitiveOnPromptEnabled = boolValue
		case "ModelRequestRateLimitEnabled":
			setting.ModelRequestRateLimitEnabled = boolValue
		case "StopOnSensitiveEnabled":
			setting.StopOnSensitiveEnabled = boolValue
		case "SensitiveSystemPromptEnabled":
			setting.SensitiveSystemPromptEnabled = boolValue
		case "SensitiveSystemPromptOverrideEnabled":
			setting.SensitiveSystemPromptOverrideEnabled = boolValue
		case "SMTPSSLEnabled":
			common.SMTPSSLEnabled = boolValue
		case "SMTPForceAuthLogin":
			common.SMTPForceAuthLogin = boolValue
		case "WorkerAllowHttpImageRequestEnabled":
			system_setting.WorkerAllowHttpImageRequestEnabled = boolValue
		case "DefaultUseAutoGroup":
			setting.DefaultUseAutoGroup = boolValue
		case "ExposeRatioEnabled":
			ratio_setting.SetExposeRatioEnabled(boolValue)
		}
	}
	switch key {
	case "EmailDomainWhitelist":
		common.EmailDomainWhitelist = normalizeDomainList(value)
	case "EmailDomainBlacklist":
		common.EmailDomainBlacklist = normalizeDomainList(value)
	case "SMTPServer":
		common.SMTPServer = value
	case "SMTPPort":
		intValue, _ := strconv.Atoi(value)
		common.SMTPPort = intValue
	case "SMTPAccount":
		common.SMTPAccount = value
	case "SMTPFrom":
		common.SMTPFrom = value
	case "SMTPToken":
		common.SMTPToken = value
	case "SMTPAccountPool":
		common.SMTPAccountPool = value
	case "BeefTVSMTPAccountPool":
		common.BeefTVSMTPAccountPool = value
	case "ServerAddress":
		system_setting.ServerAddress = value
	case "WorkerUrl":
		system_setting.WorkerUrl = value
	case "WorkerValidKey":
		system_setting.WorkerValidKey = value
	case "PayAddress":
		operation_setting.PayAddress = value
	case "Chats":
		err = setting.UpdateChatsByJsonString(value)
	case "AutoGroups":
		err = setting.UpdateAutoGroupsByJsonString(value)
	case "CustomCallbackAddress":
		operation_setting.CustomCallbackAddress = value
	case "EpayId":
		operation_setting.EpayId = value
	case "EpayKey":
		operation_setting.EpayKey = value
	case "Price":
		operation_setting.Price, _ = strconv.ParseFloat(value, 64)
	case "USDExchangeRate":
		// pre-validated by validateOptionValue
		operation_setting.USDExchangeRate, _ = strconv.ParseFloat(value, 64)
	case "USDExchangeRateLastSync":
		operation_setting.USDExchangeRateLastSync, _ = strconv.ParseInt(value, 10, 64)
	case "FXSyncEnabled":
		operation_setting.SetFXSyncEnabled(value == "true")
	case "MinTopUp":
		operation_setting.MinTopUp, _ = strconv.Atoi(value)
	case "StripeApiSecret":
		setting.StripeApiSecret = value
	case "StripeWebhookSecret":
		setting.StripeWebhookSecret = value
	case "StripePriceId":
		setting.StripePriceId = value
	case "StripeUnitPrice":
		setting.StripeUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "StripeMinTopUp":
		setting.StripeMinTopUp, _ = strconv.Atoi(value)
	case "StripePromotionCodesEnabled":
		setting.StripePromotionCodesEnabled = value == "true"
	case "InfiniEnabled":
		setting.InfiniEnabled = value == "true"
	case "InfiniBaseURL":
		setting.InfiniBaseURL = value
	case "InfiniKeyId":
		setting.InfiniKeyId = value
	case "InfiniSecretKey":
		setting.InfiniSecretKey = value
	case "InfiniWebhookSecret":
		setting.InfiniWebhookSecret = value
	case "InfiniUnitPrice":
		setting.InfiniUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "InfiniDiscount":
		v, err := strconv.ParseFloat(value, 64)
		if err == nil && v > 0 && v <= 1 {
			setting.InfiniDiscount = v
		}
	case "InfiniUSDExchangeRate":
		// pre-validated by validateOptionValue
		setting.InfiniUSDExchangeRate, _ = strconv.ParseFloat(value, 64)
	case "InfiniMinTopUp":
		setting.InfiniMinTopUp, _ = strconv.Atoi(value)
	case "InfiniNotifyURL":
		setting.InfiniNotifyURL = value
	case "InfiniReturnURL":
		setting.InfiniReturnURL = value
	case "InfiniBFShopWebhookURL":
		setting.InfiniBFShopWebhookURL = value
	case "CreemApiKey":
		setting.CreemApiKey = value
	case "CreemProducts":
		setting.CreemProducts = value
	case "CreemTestMode":
		setting.CreemTestMode = value == "true"
	case "CreemWebhookSecret":
		setting.CreemWebhookSecret = value
	case "PayPalEnabled":
		setting.PayPalEnabled = value == "true"
	case "PayPalClientID":
		setting.PayPalClientID = strings.TrimSpace(value)
	case "PayPalClientSecret":
		setting.PayPalClientSecret = strings.TrimSpace(value)
	case "PayPalWebhookID":
		setting.PayPalWebhookID = strings.TrimSpace(value)
	case "PayPalSandbox":
		setting.PayPalSandbox = value == "true"
	case "PayPalUnitPrice":
		setting.PayPalUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "PayPalMinTopUp":
		setting.PayPalMinTopUp, _ = strconv.Atoi(value)
	case "GlobalPayPalEnabled":
		setting.GlobalPayPalEnabled = value == "true"
	case "GlobalPayPalClientID":
		setting.GlobalPayPalClientID = strings.TrimSpace(value)
	case "GlobalPayPalClientSecret":
		setting.GlobalPayPalClientSecret = strings.TrimSpace(value)
	case "GlobalPayPalWebhookID":
		setting.GlobalPayPalWebhookID = strings.TrimSpace(value)
	case "GlobalPayPalSandbox":
		setting.GlobalPayPalSandbox = value == "true"
	case "EnterpriseAnywayEnabled":
		setting.EnterpriseAnywayEnabled.Store(value == "true")
	case "GlobalAnywayEnabled":
		config := setting.GetGlobalAnywayConfiguration()
		config.Enabled = value == "true"
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayCardEnabled":
		config := setting.GetGlobalAnywayConfiguration()
		config.CardEnabled = value == "true"
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayFlexibleAmount":
		config := setting.GetGlobalAnywayConfiguration()
		config.FlexibleAmount = value == "true"
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayMerchantAPIKey":
		config := setting.GetGlobalAnywayConfiguration()
		config.MerchantAPIKey = strings.TrimSpace(value)
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayCredit10ProductID":
		config := setting.GetGlobalAnywayConfiguration()
		config.ProductID = strings.TrimSpace(value)
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayCredit10PaymentLinkID":
		config := setting.GetGlobalAnywayConfiguration()
		config.PaymentLinkID = strings.TrimSpace(value)
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayCredit10PaymentLink":
		config := setting.GetGlobalAnywayConfiguration()
		config.PaymentLink = strings.TrimSpace(value)
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayCryptoEnabled":
		config := setting.GetGlobalAnywayConfiguration()
		config.CryptoEnabled = value == "true"
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayCryptoFlexibleAmount":
		config := setting.GetGlobalAnywayConfiguration()
		config.CryptoFlexibleAmount = value == "true"
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayCryptoProvider":
		config := setting.GetGlobalAnywayConfiguration()
		config.CryptoProvider = strings.TrimSpace(value)
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayCryptoPaymentLinkID":
		config := setting.GetGlobalAnywayConfiguration()
		config.CryptoPaymentLinkID = strings.TrimSpace(value)
		setting.ApplyGlobalAnywayConfiguration(config)
	case "GlobalAnywayCryptoPaymentLink":
		config := setting.GetGlobalAnywayConfiguration()
		config.CryptoPaymentLink = strings.TrimSpace(value)
		setting.ApplyGlobalAnywayConfiguration(config)
	case "WaffoEnabled":
		setting.WaffoEnabled = value == "true"
	case "WaffoApiKey":
		setting.WaffoApiKey = value
	case "WaffoPrivateKey":
		setting.WaffoPrivateKey = value
	case "WaffoPublicCert":
		setting.WaffoPublicCert = value
	case "WaffoSandboxPublicCert":
		setting.WaffoSandboxPublicCert = value
	case "WaffoSandboxApiKey":
		setting.WaffoSandboxApiKey = value
	case "WaffoSandboxPrivateKey":
		setting.WaffoSandboxPrivateKey = value
	case "WaffoSandbox":
		setting.WaffoSandbox = value == "true"
	case "WaffoMerchantId":
		setting.WaffoMerchantId = value
	case "WaffoNotifyUrl":
		setting.WaffoNotifyUrl = value
	case "WaffoReturnUrl":
		setting.WaffoReturnUrl = value
	case "WaffoSubscriptionReturnUrl":
		setting.WaffoSubscriptionReturnUrl = value
	case "WaffoCurrency":
		setting.WaffoCurrency = value
	case "WaffoUnitPrice":
		setting.WaffoUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "WaffoMinTopUp":
		setting.WaffoMinTopUp, _ = strconv.Atoi(value)
	case "TopupGroupRatio":
		err = common.UpdateTopupGroupRatioByJSONString(value)
	case "GitHubClientId":
		common.GitHubClientId = value
	case "GitHubClientSecret":
		common.GitHubClientSecret = value
	case "LinuxDOClientId":
		common.LinuxDOClientId = value
	case "LinuxDOClientSecret":
		common.LinuxDOClientSecret = value
	case "LinuxDOMinimumTrustLevel":
		common.LinuxDOMinimumTrustLevel, _ = strconv.Atoi(value)
	case "Footer":
		common.Footer = value
	case "SystemName":
		common.SystemName = value
	case "Logo":
		common.Logo = value
	case "WeChatServerAddress":
		common.WeChatServerAddress = value
	case "WeChatServerToken":
		common.WeChatServerToken = value
	case "WeChatAccountQRCodeImageURL":
		common.WeChatAccountQRCodeImageURL = value
	case "TelegramBotToken":
		common.TelegramBotToken = value
	case "TelegramBotName":
		common.TelegramBotName = value
	case "TurnstileSiteKey":
		common.TurnstileSiteKey = value
	case "TurnstileSecretKey":
		common.TurnstileSecretKey = value
	case "TencentCaptchaAppId":
		common.TencentCaptchaAppId = strings.TrimSpace(value)
	case "TencentCaptchaAppSecretKey":
		common.TencentCaptchaAppSecretKey = strings.TrimSpace(value)
	case "TencentCaptchaSecretId":
		common.TencentCaptchaSecretId = strings.TrimSpace(value)
	case "TencentCaptchaSecretKey":
		common.TencentCaptchaSecretKey = strings.TrimSpace(value)
	case "QuotaForNewUser":
		common.QuotaForNewUser, _ = strconv.Atoi(value)
	case "QuotaForInviter":
		common.QuotaForInviter, _ = strconv.Atoi(value)
	case "QuotaForInvitee":
		common.QuotaForInvitee, _ = strconv.Atoi(value)
	case "QuotaForInviterRate":
		if rate, ok := parseFiniteAffiliateRateOption(value); ok {
			common.QuotaForInviterRate = rate
		}
	case "QuotaForInviterRateGlobal":
		if rate, ok := parseFiniteAffiliateRateOption(value); ok {
			common.QuotaForInviterRateGlobal = rate
		}
	case "QuotaForInviterRateEnterprise":
		if rate, ok := parseFiniteAffiliateRateOption(value); ok {
			common.QuotaForInviterRateEnterprise = rate
		}
	case "RegisterDefaultGroup":
		common.RegisterDefaultGroup = strings.TrimSpace(value)
	case "QuotaRemindThreshold":
		parsed, parseErr := strconv.Atoi(strings.TrimSpace(value))
		if parseErr != nil || parsed <= 0 || parsed == common.LegacyQuotaRemindThreshold {
			common.QuotaRemindThreshold = common.DefaultQuotaRemindThresholdFromUnit()
			common.OptionMap["QuotaRemindThreshold"] = strconv.Itoa(common.QuotaRemindThreshold)
		} else {
			common.QuotaRemindThreshold = parsed
		}
	case "ChannelBalanceAlertEmails":
		common.SetChannelBalanceAlertEmails(value)
	case "ChannelBalanceAlertThreshold":
		parsedValue, _ := strconv.ParseFloat(value, 64)
		common.SetChannelBalanceAlertThreshold(parsedValue)
	case "ChannelBalanceAlertIntervalMinutes":
		parsedValue, _ := strconv.Atoi(value)
		common.SetChannelBalanceAlertIntervalMinutes(parsedValue)
	case "ChannelBalanceAlertSuppressSeconds":
		parsedValue, _ := strconv.Atoi(value)
		common.SetChannelBalanceAlertSuppressSeconds(parsedValue)
	case "PreConsumedQuota":
		common.PreConsumedQuota, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitCount":
		setting.ModelRequestRateLimitCount, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitDurationMinutes":
		setting.ModelRequestRateLimitDurationMinutes, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitSuccessCount":
		setting.ModelRequestRateLimitSuccessCount, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitGroup":
		err = setting.UpdateModelRequestRateLimitGroupByJSONString(value)
	case "RetryTimes":
		common.RetryTimes, _ = strconv.Atoi(value)
	case "DataExportInterval":
		common.DataExportInterval, _ = strconv.Atoi(value)
	case "DataExportDefaultTime":
		common.DataExportDefaultTime = value
	case "ModelRatio":
		err = ratio_setting.UpdateModelRatioByJSONString(value)
	case ratio_setting.EnterpriseCNYPricebookOptionKey:
		err = ratio_setting.UpdateEnterpriseCNYPricebook(value)
	case ratio_setting.EnterpriseModelGroupsOptionKey:
		err = ratio_setting.UpdateEnterpriseModelGroups(value)
	case "GroupRatio":
		err = ratio_setting.UpdateGroupRatioByJSONString(value)
	case "GroupGroupRatio":
		err = ratio_setting.UpdateGroupGroupRatioByJSONString(value)
	case "UserUsableGroups":
		err = setting.UpdateUserUsableGroupsByJSONString(value)
	case "CompletionRatio":
		err = ratio_setting.UpdateCompletionRatioByJSONString(value)
	case "ModelPrice":
		err = ratio_setting.UpdateModelPriceByJSONString(value)
	case ratio_setting.GlobalUSDPricebookOptionKey:
		err = ratio_setting.UpdateGlobalUSDPricebookByJSONString(value)
	case ratio_setting.WorkBuddyCNYPricebookOptionKey:
		err = ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(value)
	case ratio_setting.VideoPriceLadderOptionKey:
		err = ratio_setting.UpdateVideoPriceLadderByJSONString(value)
	case ratio_setting.VideoCatalogOptionKey:
		var skipped map[string]error
		skipped, err = ratio_setting.UpdateVideoCatalogResilient(value)
		for modelID, skipErr := range skipped {
			common.SysError(fmt.Sprintf("skipped unsupported VideoModelCatalog entry %q: %v", modelID, skipErr))
		}
	case ratio_setting.TokenBoxVideoPriceOptionKey:
		err = ratio_setting.UpdateTokenBoxVideoPrice(value)
	case ratio_setting.PricebookBindingsOptionKey:
		err = ratio_setting.UpdatePricebookBindings(value)
	case ratio_setting.LongContextPriceTierOptionKey:
		err = ratio_setting.UpdateLongContextPriceTierByJSONString(value)
	case "CacheRatio":
		err = ratio_setting.UpdateCacheRatioByJSONString(value)
	case "CreateCacheRatio":
		err = ratio_setting.UpdateCreateCacheRatioByJSONString(value)
	case "ImageRatio":
		err = ratio_setting.UpdateImageRatioByJSONString(value)
	case "AudioRatio":
		err = ratio_setting.UpdateAudioRatioByJSONString(value)
	case "AudioCompletionRatio":
		err = ratio_setting.UpdateAudioCompletionRatioByJSONString(value)
	case "TopUpLink":
		common.TopUpLink = value
	//case "ChatLink":
	//	common.ChatLink = value
	//case "ChatLink2":
	//	common.ChatLink2 = value
	case "ChannelDisableThreshold":
		common.ChannelDisableThreshold, _ = strconv.ParseFloat(value, 64)
	case "QuotaPerUnit":
		common.QuotaPerUnit, _ = strconv.ParseFloat(value, 64)
	case "SensitiveWords":
		setting.SensitiveWordsFromString(value)
	case "SensitiveWordsByRole":
		setting.SensitiveWordsByRoleFromString(value)
	case "SensitiveWordsByGroup":
		setting.SensitiveWordsByRoleFromLegacyGroupString(value)
	case "SensitiveSystemPromptGroups":
		setting.SensitiveSystemPromptGroupsFromString(value)
	case "SensitiveSystemPrompt":
		setting.SensitiveSystemPrompt = value
	case "AutomaticDisableKeywords":
		operation_setting.AutomaticDisableKeywordsFromString(value)
	case "AutomaticDisableStatusCodes":
		err = operation_setting.AutomaticDisableStatusCodesFromString(value)
	case "AutomaticRetryStatusCodes":
		err = operation_setting.AutomaticRetryStatusCodesFromString(value)
	case "StreamCacheQueueLength":
		setting.StreamCacheQueueLength, _ = strconv.Atoi(value)
	case "RiskControlEnabled":
		setting.RiskControlEnabled, _ = strconv.ParseBool(value)
	case "RiskControlMode":
		setting.RiskControlMode = setting.NormalizeRiskControlMode(value)
	case "RiskControlOpenAISafetyIdentifierMode":
		setting.RiskControlOpenAISafetyIdentifierMode = setting.NormalizeRiskControlMode(value)
	case "RiskControlOpenAIModerationMode":
		setting.RiskControlOpenAIModerationMode = setting.NormalizeRiskControlMode(value)
	case "RiskControlOpenAIModerationBaseURL":
		setting.RiskControlOpenAIModerationBaseURL = strings.TrimRight(strings.TrimSpace(value), "/")
	case "RiskControlOpenAIModerationAPIKey":
		setting.RiskControlOpenAIModerationAPIKey = strings.TrimSpace(value)
	case "RiskControlOpenAIModerationModel":
		setting.RiskControlOpenAIModerationModel = strings.TrimSpace(value)
	case "RiskControlOpenAIModerationTimeoutMs":
		setting.RiskControlOpenAIModerationTimeoutMs, _ = strconv.Atoi(value)
	case "RiskControlOpenAIModerationUserCooldownSeconds":
		setting.RiskControlOpenAIModerationUserCooldownSeconds, _ = strconv.Atoi(value)
	case "RiskControlOpenAIModerationActionMinScore":
		setting.RiskControlOpenAIModerationActionMinScore, _ = strconv.ParseFloat(value, 64)
	case "RiskControlOpenAIModerationActionCategories":
		setting.RiskControlOpenAIModerationActionCategories = strings.TrimSpace(value)
	case "RiskControlAutoUserDisableMode":
		setting.RiskControlAutoUserDisableMode = setting.NormalizeRiskControlMode(value)
	case RiskControlUserWhitelistOptionKey:
		setting.RiskControlUserWhitelist = strings.TrimSpace(value)
	case "RiskControlSecretVersion":
		setting.RiskControlSecretVersion = strings.TrimSpace(value)
	case "RiskControlSecret":
		setting.RiskControlSecret = strings.TrimSpace(value)
	case "RiskControlFailOpen":
		setting.RiskControlFailOpen, _ = strconv.ParseBool(value)
	case "RiskControlEventRetentionDays":
		setting.RiskControlEventRetentionDays, _ = strconv.Atoi(value)
	case "RiskControlContactQQ":
		setting.RiskControlContactQQ = strings.TrimSpace(value)
	case "PayMethods":
		err = operation_setting.UpdatePayMethodsByJsonString(value)
	case "WaffoPayMethods":
		// WaffoPayMethods is read directly from OptionMap via setting.GetWaffoPayMethods().
		// The value is already stored in OptionMap at the top of this function (line: common.OptionMap[key] = value).
		// No additional in-memory variable to update.
	}
	return err
}

// handleConfigUpdate 处理分层配置更新，返回是否已处理
func handleConfigUpdate(key, value string) bool {
	parts := strings.SplitN(key, ".", 2)
	if len(parts) != 2 {
		return false // 不是分层配置
	}

	configName := parts[0]
	configKey := parts[1]

	// 获取配置对象
	cfg := config.GlobalConfig.Get(configName)
	if cfg == nil {
		return false // 未注册的配置
	}

	// 更新配置
	configMap := map[string]string{
		configKey: value,
	}
	if err := config.UpdateConfigFromMap(cfg, configMap); err != nil {
		common.SysError(fmt.Sprintf("failed to update config %s.%s: %v", configName, configKey, err))
		return false
	}

	// 特定配置的后处理
	if configName == "performance_setting" {
		// 同步磁盘缓存配置到 common 包
		performance_setting.UpdateAndSync()
	}
	if configName == "online_experience_setting" {
		operation_setting.RefreshOnlineExperienceSettingSnapshot()
	}
	if configName == "token_setting" {
		operation_setting.RefreshTokenSettingSnapshot()
	}
	if configName == operation_setting.EpayWxpayRolloutConfigName {
		operation_setting.RefreshEpayWxpayRolloutSettingSnapshot()
	}
	if configName == operation_setting.ZpayConfigName {
		operation_setting.RefreshZpaySettingSnapshot()
	}
	if configName == operation_setting.PaymentRolloutConfigName {
		operation_setting.RefreshPaymentRolloutSettingSnapshot()
	}

	return true // 已处理
}
