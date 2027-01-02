package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

func TestStatus(c *gin.Context) {
	err := model.PingDB()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"success": false,
			"message": "数据库连接失败",
		})
		return
	}
	// 获取HTTP统计信息
	httpStats := middleware.GetStats()
	c.JSON(http.StatusOK, gin.H{
		"success":    true,
		"message":    "Server is running",
		"http_stats": httpStats,
	})
	return
}

func GetStatus(c *gin.Context) {

	cs := console_setting.GetConsoleSetting()
	site := middleware.GetSiteContext(c)
	isGlobalSite := site.SiteVariant == "global"
	// Read before taking OptionMapRWMutex below; GlobalTesterConfig owns its lock.
	_, discordInviteURL := model.GlobalTesterConfig()
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()

	passkeySetting := system_setting.GetPasskeySettings()
	legalSetting := system_setting.GetLegalSettings()
	captchaStatus := middleware.ActiveCaptchaStatus(c)
	googleSettings := system_setting.GetGoogleSettings()
	googleClientID, googleClientSecret := googleSettings.CredentialsForBrand(site.Brand)

	data := gin.H{
		"version":                     common.Version,
		"build_commit":                common.BuildCommit,
		"build_time":                  common.BuildTime,
		"build_source":                common.BuildSource,
		"start_time":                  common.StartTime,
		"email_verification":          common.EmailVerificationEnabled,
		"github_oauth":                common.GitHubOAuthEnabled,
		"github_client_id":            common.GitHubClientId,
		"google_oauth":                googleSettings.Enabled && googleClientID != "" && googleClientSecret != "",
		"google_client_id":            googleClientID,
		"google_redirect_uri":         oauth.GoogleRedirectURI(c),
		"discord_oauth":               system_setting.GetDiscordSettings().Enabled,
		"discord_client_id":           system_setting.GetDiscordSettings().ClientId,
		"linuxdo_oauth":               common.LinuxDOOAuthEnabled,
		"linuxdo_client_id":           common.LinuxDOClientId,
		"linuxdo_minimum_trust_level": common.LinuxDOMinimumTrustLevel,
		"telegram_oauth":              common.TelegramOAuthEnabled,
		"telegram_bot_name":           common.TelegramBotName,
		"system_name":                 common.SystemName,
		"logo":                        common.Logo,
		"footer_html":                 common.Footer,
		"wechat_qrcode":               common.WeChatAccountQRCodeImageURL,
		"wechat_login":                common.WeChatAuthEnabled,
		"turnstile_check":             captchaStatus.TurnstileEnabled,
		"turnstile_site_key":          captchaStatus.TurnstileSiteKey,
		"tencent_captcha_check":       captchaStatus.TencentEnabled,
		"tencent_captcha_app_id":      captchaStatus.TencentCaptchaAppId,
		"top_up_link":                 common.TopUpLink,
		"docs_link":                   operation_setting.GetGeneralSetting().DocsLink,
		"quota_per_unit":              common.QuotaPerUnit,
		"quota_remind_threshold":      common.EffectiveDefaultQuotaRemindThreshold(),
		// 兼容旧前端：保留 display_in_currency，同时提供新的 quota_display_type
		"display_in_currency":                    operation_setting.IsCurrencyDisplay(),
		"quota_display_type":                     operation_setting.GetQuotaDisplayType(),
		"custom_currency_symbol":                 operation_setting.GetGeneralSetting().CustomCurrencySymbol,
		"custom_currency_exchange_rate":          operation_setting.GetGeneralSetting().CustomCurrencyExchangeRate,
		"enable_batch_update":                    common.BatchUpdateEnabled,
		"enable_drawing":                         common.DrawingEnabled,
		"enable_task":                            common.TaskEnabled,
		"enable_data_export":                     common.DataExportEnabled,
		"data_export_default_time":               common.DataExportDefaultTime,
		"default_collapse_sidebar":               common.DefaultCollapseSidebar,
		"mj_notify_enabled":                      setting.MjNotifyEnabled,
		"chats":                                  setting.Chats,
		"demo_site_enabled":                      operation_setting.DemoSiteEnabled,
		"self_use_mode_enabled":                  operation_setting.SelfUseModeEnabled,
		"default_use_auto_group":                 setting.DefaultUseAutoGroup,
		"token_test_button_visible_to_all_users": operation_setting.IsTokenTestButtonVisibleToAllUsers(),
		"external_api_disabled":                  operation_setting.IsExternalAPIDisabled(),
		"manual_token_creation_disabled":         operation_setting.IsManualTokenCreationDisabled(),

		"usd_exchange_rate":           operation_setting.USDExchangeRate,
		"usd_exchange_rate_last_sync": operation_setting.USDExchangeRateLastSync,
		"price":                       operation_setting.Price,

		// 面板启用开关
		"api_info_enabled":       cs.ApiInfoEnabled,
		"uptime_kuma_enabled":    cs.UptimeKumaEnabled,
		"uptime_kuma_configured": len(console_setting.GetUptimeKumaGroups()) > 0,
		"announcements_enabled":  cs.AnnouncementsEnabled,
		"faq_enabled":            cs.FAQEnabled,

		// 模块管理配置
		"HeaderNavModules":    common.OptionMap["HeaderNavModules"],
		"SidebarModulesAdmin": common.OptionMap["SidebarModulesAdmin"],

		"oidc_enabled":                system_setting.GetOIDCSettings().Enabled,
		"oidc_client_id":              system_setting.GetOIDCSettings().ClientId,
		"oidc_authorization_endpoint": system_setting.GetOIDCSettings().AuthorizationEndpoint,
		"passkey_login":               passkeySetting.Enabled,
		"passkey_display_name":        passkeySetting.RPDisplayName,
		"passkey_rp_id":               passkeySetting.RPID,
		"passkey_origins":             passkeySetting.Origins,
		"passkey_user_verification":   passkeySetting.UserVerification,
		"passkey_attachment":          passkeySetting.AttachmentPreference,
		"setup":                       constant.Setup,
		"user_agreement_enabled":      strings.TrimSpace(legalSetting.UserAgreementForSite(site.Brand, site.SiteVariant)) != "",
		"privacy_policy_enabled":      strings.TrimSpace(legalSetting.PrivacyPolicyForSite(site.Brand, site.SiteVariant)) != "",
		"checkin_enabled":             operation_setting.GetCheckinSetting().Enabled,
		"site_context":                site,
		"dedicated_beeftv":            common.IsDedicatedBeefTVServer(),
	}
	if site.Brand == "beeftv" {
		if !common.IsDedicatedBeefTVServer() {
			// The shared credential store has one passkey per user and the legacy
			// RP belongs to beefapi.com. Re-enrolment here would replace that key.
			data["passkey_login"] = false
			data["passkey_display_name"] = ""
			data["passkey_rp_id"] = ""
			data["passkey_origins"] = ""
		} else if name := strings.TrimSpace(passkeySetting.RPDisplayName); name == "" || strings.EqualFold(name, "BeefAPI") {
			data["passkey_display_name"] = "BeefTV"
		}
		data["system_name"] = "BeefTV"
		data["logo"] = "/beeftv/favicon.svg"
		data["footer_html"] = ""
		beeftvOrigin := strings.TrimRight(site.AppOrigin, "/")
		if beeftvOrigin == "" {
			beeftvOrigin = constant.BeefTVCNOrigin
		}
		data["top_up_link"] = beeftvOrigin + "/console/topup"
		data["docs_link"] = beeftvOrigin + "/help"
	}
	if isGlobalSite {
		data["discord_invite_url"] = discordInviteURL
		anywayConfig := setting.GetGlobalAnywayConfiguration()
		data["global_anyway_flexible_amount"] = anywayConfig.FlexibleAmount
		data["global_anyway_payment_methods"] = anywayConfig.EnabledPaymentMethods()
		data["global_anyway_min_credit_usd"] = setting.AnywayMinCreditUSD
		data["global_anyway_credit_presets_usd"] = append([]int(nil), setting.AnywayCreditPresetAmountsUSD...)
		data["global_anyway_flexible_amount_by_method"] = gin.H{
			setting.AnywayPaymentMethodCard:   anywayConfig.FlexibleAmount,
			setting.AnywayPaymentMethodCrypto: anywayConfig.CryptoFlexibleAmount,
		}
		data["global_anyway_preset_amounts_by_method"] = gin.H{
			setting.AnywayPaymentMethodCard:   creditPresetsForAnywayMethod(anywayConfig, setting.AnywayPaymentMethodCard),
			setting.AnywayPaymentMethodCrypto: creditPresetsForAnywayMethod(anywayConfig, setting.AnywayPaymentMethodCrypto),
		}
		applyGlobalStatusBoundary(data)
		if site.Brand == "beeftv" {
			data["logo"] = "/account-ui/beeftv/favicon.svg"
			data["docs_link"] = "https://github.com/glanderness/BeefTV#readme"
			data["user_agreement_enabled"] = strings.TrimSpace(legalSetting.UserAgreementForSite(site.Brand, site.SiteVariant)) != ""
			data["privacy_policy_enabled"] = strings.TrimSpace(legalSetting.PrivacyPolicyForSite(site.Brand, site.SiteVariant)) != ""
		}
	}

	// 根据启用状态注入可选内容
	if cs.ApiInfoEnabled && !isGlobalSite && site.Brand != "beeftv" {
		data["api_info"] = console_setting.GetApiInfo()
	}
	if cs.AnnouncementsEnabled && !isGlobalSite && site.Brand != "beeftv" {
		data["announcements"] = console_setting.GetAnnouncements()
	}
	if cs.FAQEnabled && !isGlobalSite && site.Brand != "beeftv" {
		data["faq"] = console_setting.GetFAQ()
	}

	// Add enabled custom OAuth providers
	customProviders := oauth.GetEnabledCustomProviders()
	if len(customProviders) > 0 && !isGlobalSite {
		type CustomOAuthInfo struct {
			Id                    int    `json:"id"`
			Name                  string `json:"name"`
			Slug                  string `json:"slug"`
			Icon                  string `json:"icon"`
			ClientId              string `json:"client_id"`
			AuthorizationEndpoint string `json:"authorization_endpoint"`
			Scopes                string `json:"scopes"`
		}
		providersInfo := make([]CustomOAuthInfo, 0, len(customProviders))
		for _, p := range customProviders {
			config := p.GetConfig()
			providersInfo = append(providersInfo, CustomOAuthInfo{
				Id:                    config.Id,
				Name:                  config.Name,
				Slug:                  config.Slug,
				Icon:                  config.Icon,
				ClientId:              config.ClientId,
				AuthorizationEndpoint: config.AuthorizationEndpoint,
				Scopes:                config.Scopes,
			})
		}
		data["custom_oauth_providers"] = providersInfo
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
	return
}

func creditPresetsForAnywayMethod(config setting.GlobalAnywayConfiguration, method string) []int {
	link, ok := config.PaymentLinkForMethod(method)
	if !ok || !link.FlexibleAmount {
		return nil
	}
	return append([]int(nil), setting.AnywayCreditPresetAmountsUSD...)
}

func applyGlobalStatusBoundary(data gin.H) {
	data["github_oauth"] = false
	data["discord_oauth"] = false
	data["linuxdo_oauth"] = false
	data["telegram_oauth"] = false
	data["oidc_enabled"] = false
	data["wechat_login"] = false
	data["passkey_login"] = false
	data["passkey_display_name"] = ""
	data["passkey_rp_id"] = ""
	data["passkey_origins"] = ""
	data["custom_currency_symbol"] = "$"
	data["wechat_qrcode"] = ""
	data["footer_html"] = ""
	data["top_up_link"] = ""
	if common.IsDedicatedBeefTVServer() {
		data["docs_link"] = "https://github.com/glanderness/BeefTV#readme"
	} else {
		data["docs_link"] = "https://global.beefapi.com/docs"
	}
	data["chats"] = ""
	data["api_info_enabled"] = false
	data["announcements_enabled"] = false
	data["faq_enabled"] = false
	data["user_agreement_enabled"] = false
	data["privacy_policy_enabled"] = false
	data["HeaderNavModules"] = `{"home":false,"console":true,"invitation":false,"pricing":{"enabled":false,"requireAuth":false},"docs":false,"about":false}`
}

func GetStatusAdmin(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	data := gin.H{
		"version":           common.Version,
		"build_commit":      common.BuildCommit,
		"build_time":        common.BuildTime,
		"build_source":      common.BuildSource,
		"start_time":        common.StartTime,
		"server_address":    system_setting.ServerAddress,
		"stripe_unit_price": setting.StripeUnitPrice,
		// Gateway and session runtimes may intentionally run different images.
		"runtime_releases": gin.H{
			"reused":       os.Getenv("BEEFAPI_RUNTIME_REUSED") == "true",
			"cpa_image":    os.Getenv("BEEFAPI_CPA_RELEASE_IMAGE"),
			"cursor_image": os.Getenv("BEEFAPI_CURSOR_RELEASE_IMAGE"),
		},
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
}

func GetNotice(c *gin.Context) {
	if middleware.GetSiteContext(c).SiteVariant == "global" {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": ""})
		return
	}
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["Notice"],
	})
	return
}

func GetAbout(c *gin.Context) {
	if middleware.GetSiteContext(c).SiteVariant == "global" {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": ""})
		return
	}
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["About"],
	})
	return
}

func GetUserAgreement(c *gin.Context) {
	site := middleware.GetSiteContext(c)
	common.OptionMapRWMutex.RLock()
	agreement := system_setting.GetLegalSettings().UserAgreementForSite(site.Brand, site.SiteVariant)
	common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    agreement,
	})
	return
}

func GetPrivacyPolicy(c *gin.Context) {
	site := middleware.GetSiteContext(c)
	common.OptionMapRWMutex.RLock()
	policy := system_setting.GetLegalSettings().PrivacyPolicyForSite(site.Brand, site.SiteVariant)
	common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    policy,
	})
	return
}

func GetMidjourney(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["Midjourney"],
	})
	return
}

func GetHomePageContent(c *gin.Context) {
	if middleware.GetSiteContext(c).SiteVariant == "global" {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": ""})
		return
	}
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["HomePageContent"],
	})
	return
}

var sendSiteEmailFn = service.SendSiteEmail

func SendEmailVerification(c *gin.Context) {
	email := model.NormalizeEmail(c.Query("email"))
	if err := common.Validate.Var(email, "required,email"); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的参数",
		})
		return
	}
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的邮箱地址",
		})
		return
	}
	localPart := parts[0]
	if err := common.CheckEmailDomainPolicy(email); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if common.EmailAliasRestrictionEnabled {
		containsSpecialSymbols := strings.Contains(localPart, "+") || strings.Contains(localPart, ".")
		if containsSpecialSymbols {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "管理员已启用邮箱地址别名限制，您的邮箱地址由于包含特殊符号而被拒绝。",
			})
			return
		}
	}

	if model.IsEmailAlreadyTaken(email) {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "邮箱地址已被占用",
		})
		return
	}
	code := common.GenerateVerificationCode(6)
	common.RegisterVerificationCodeWithKey(email, code, common.EmailVerificationPurpose)
	subject, content := service.BuildEmailVerificationMail(middleware.GetSiteContext(c), common.SystemName, code, common.VerificationValidMinutes)
	err := sendSiteEmailFn(middleware.GetSiteContext(c), subject, email, content)
	if err != nil {
		common.ConsumeVerificationCodeWithKey(email, code, common.EmailVerificationPurpose)
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func SendPasswordResetEmail(c *gin.Context) {
	email := model.NormalizeEmail(c.Query("email"))
	if err := common.Validate.Var(email, "required,email"); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的参数",
		})
		return
	}
	if user, err := model.GetUniqueUserByEmail(email); err == nil {
		storedEmail := model.NormalizeEmail(user.Email)
		code := common.GenerateVerificationCode(0)
		common.RegisterVerificationCodeWithKey(storedEmail, code, common.PasswordResetPurpose)
		site := middleware.GetSiteContext(c)
		link := service.BuildPasswordResetLink(site, system_setting.ServerAddress, storedEmail, code)
		subject, content := service.BuildPasswordResetMail(site, common.SystemName, link, common.VerificationValidMinutes)
		// Keep the mailbox spelling on file for delivery, including legacy mixed-case local parts.
		if sendErr := sendSiteEmailFn(site, subject, strings.TrimSpace(user.Email), content); sendErr != nil {
			// Clean up the unsent code so a failed delivery does not leave an active token behind.
			common.ConsumeVerificationCodeWithKey(storedEmail, code, common.PasswordResetPurpose)
			logger.LogError(c.Request.Context(), fmt.Sprintf("failed to send password reset email to %s: %s", storedEmail, sendErr.Error()))
		}
	} else if !errors.Is(err, model.ErrEmailIdentityNotFound) {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("skip password reset email for %s: %s", email, err.Error()))
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

type PasswordResetRequest struct {
	Email string `json:"email"`
	Token string `json:"token"`
}

func ResetPassword(c *gin.Context) {
	var req PasswordResetRequest
	err := json.NewDecoder(c.Request.Body).Decode(&req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的参数",
		})
		return
	}
	req.Email = model.NormalizeEmail(req.Email)
	req.Token = strings.TrimSpace(req.Token)
	if req.Email == "" || req.Token == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的参数",
		})
		return
	}
	if !common.ConsumeVerificationCodeWithKey(req.Email, req.Token, common.PasswordResetPurpose) {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "重置链接非法或已过期",
		})
		return
	}
	password := common.GenerateVerificationCode(12)
	err = model.ResetUserPasswordByEmail(req.Email, password)
	if err != nil {
		if errors.Is(err, model.ErrEmailIdentityNotFound) || errors.Is(err, model.ErrEmailIdentityAmbiguous) {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "重置链接非法或已过期",
			})
			return
		}
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    password,
	})
	return
}
