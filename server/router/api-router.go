package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

	// Import oauth package to register providers via init()
	_ "github.com/QuantumNous/new-api/oauth"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func SetApiRouter(router *gin.Engine) {
	apiRouter := router.Group("/api")
	apiRouter.Use(middleware.RouteTag("api"))
	apiRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	apiRouter.Use(middleware.BodyStorageCleanup()) // 清理请求体存储

	// Analytics has its own public ingestion budget and must not consume the
	// global API budget. Gin snapshots the parent handler chain here, before the
	// global limiter is attached below.
	analyticsRoute := apiRouter.Group("/analytics")
	analyticsRoute.Use(middleware.CORS(), middleware.AnalyticsRateLimit())
	// Gin does not run group middleware for an unregistered OPTIONS method.
	analyticsRoute.OPTIONS("/*path", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	analyticsRoute.POST("/events", controller.RecordAnalyticsEvent)
	analyticsRoute.POST("/events/batch", controller.RecordAnalyticsEvents)

	// Signed read-only status polling for the standalone enterprise WeChat QR
	// launch page runs in its own isolated rate-limit namespace so 3s browser
	// polling never starves GlobalAPIRateLimit or desktop device-auth buckets.
	apiRouter.GET("/payments/enterprise/topup-launch/status", middleware.EnterpriseTopUpLaunchStatusRateLimit(), controller.GetEnterpriseTopUpLaunchStatus)

	// Unauthenticated / BFF endpoints that read a request body get a hard body
	// cap so a single request cannot drive unbounded memory/disk use (GHSA-v828-m3pf-vq9q).
	anonymousRequestBodyLimit := middleware.AnonymousRequestBodyLimit()

	// Server-to-server Web OAuth token exchange/revocation from the BeefTV Web BFF
	// shares a single BFF egress IP, so it uses its own isolated WebAuthServerRateLimit
	// before GlobalAPIRateLimit attaches below.
	webOAuthServerRoute := apiRouter.Group("/oauth/web")
	webOAuthServerRoute.Use(middleware.RequireEnterpriseSite(), middleware.DisableCache(), middleware.WebAuthServerRateLimit())
	{
		webOAuthServerRoute.GET("/methods", controller.GetWebAuthMethods)
		webOAuthServerRoute.POST("/direct-login", anonymousRequestBodyLimit, controller.DirectLoginWebOAuth)
		webOAuthServerRoute.POST("/token", anonymousRequestBodyLimit, controller.ExchangeWebOAuthToken)
		webOAuthServerRoute.POST("/revoke", anonymousRequestBodyLimit, controller.RevokeWebOAuthToken)
	}

	// Enterprise partner ticket exchange and S2S reconciliation/orders endpoints
	// run in isolated JSON 429 rate-limit buckets before GlobalAPIRateLimit so
	// office NAT egress IPs and partner allowlists are never throttled by shared
	// /api limits or empty-body 429 responses.
	bizPartnerRoute := apiRouter.Group("/beeftv/partner")
	bizPartnerRoute.Use(middleware.BizPartnerResponseHeaders())
	{
		bizPartnerRoute.POST("/exchange", middleware.BizPartnerExchangeRateLimit(), anonymousRequestBodyLimit, controller.ExchangeBizPartnerTicket)
		bizPartnerRoute.GET("/reconciliation", middleware.BizPartnerS2SRateLimit(), controller.GetBizPartnerReconciliation)
		bizPartnerRoute.GET("/orders", middleware.BizPartnerS2SRateLimit(), controller.ListBizPartnerOrders)
	}

	apiRouter.Use(middleware.GlobalAPIRateLimit())
	SetSkillHubRouter(apiRouter)
	SetEcosystemRouter(apiRouter)

	// Dedicated read-only admin analytics MCP (Streamable HTTP).
	// Authenticated exclusively via ANALYTICS_MCP_TOKENS; fails closed when unset.
	analyticsMCPRoute := apiRouter.Group("/admin/analytics")
	analyticsMCPRoute.Use(middleware.AdminAnalyticsMCPAuth())
	analyticsMCPRoute.Match([]string{"POST", "GET", "DELETE"}, "/mcp", gin.WrapH(controller.NewAdminAnalyticsMCPHandler()))
	apiRouter.GET("/support/wechat/callback", controller.WeComKFCallback)
	apiRouter.POST("/support/wechat/callback", anonymousRequestBodyLimit, controller.WeComKFCallback)
	apiRouter.GET("/support/wechat/feedback", controller.WeComKFFeedback)
	apiRouter.GET("/support/wechat/feedback/:id/media", controller.WeComKFFeedbackMedia)
	apiRouter.GET("/support/wechat/pending", controller.WeComKFPending)
	apiRouter.POST("/support/wechat/reply", controller.WeComKFReply)
	apiRouter.POST("/support/wechat/handoff", controller.WeComKFHandoff)
	apiRouter.GET("/support/wechat/messages", middleware.RootAuth(), controller.ListWeComKFMessages)
	apiRouter.GET("/enterprise/workspace", middleware.UserAuth(), controller.GetEnterpriseWorkspace)

	apiRouter.GET("/beeftv/showcase", controller.GetBeefTVShowcaseCatalog)
	beeftvRoute := apiRouter.Group("/beeftv")
	beeftvRoute.Use(middleware.UserAuth())
	{
		beeftvRoute.GET("/membership", controller.GetBeefTVMembership)
		beeftvRoute.POST("/membership/subscribe", middleware.AuthenticatedCriticalRateLimit(), controller.SubscribeBeefTVMembership)
		beeftvRoute.GET("/membership/orders", controller.ListBeefTVMembershipOrders)
		beeftvRoute.POST("/membership/orders/checkout", middleware.AuthenticatedCriticalRateLimit(), controller.CreateBeefTVMembershipCheckout)
		beeftvRoute.POST("/membership/orders/reconcile", middleware.EpayReconcileRateLimit(), controller.ReconcileBeefTVMembershipOrder)
		beeftvRoute.GET("/teams", controller.ListBeefTVTeams)
		beeftvRoute.POST("/teams", middleware.AuthenticatedCriticalRateLimit(), controller.CreateBeefTVTeam)
		beeftvRoute.POST("/teams/invites/accept", middleware.AuthenticatedCriticalRateLimit(), controller.AcceptBeefTVTeamInvite)
		beeftvRoute.GET("/teams/:public_id", controller.GetBeefTVTeamDetail)
		beeftvRoute.PUT("/teams/:public_id", controller.UpdateBeefTVTeam)
		beeftvRoute.POST("/teams/:public_id/wallet/transfer", middleware.AuthenticatedCriticalRateLimit(), controller.TransferBeefTVTeamWallet)
		beeftvRoute.POST("/teams/:public_id/seats", middleware.AuthenticatedCriticalRateLimit(), controller.AddBeefTVTeamSeats)
		beeftvRoute.GET("/teams/:public_id/ledger", controller.ListBeefTVTeamLedger)
		beeftvRoute.GET("/teams/:public_id/usage-logs", controller.GetBeefTVTeamUsageLogs)
		beeftvRoute.GET("/teams/:public_id/invites", controller.ListBeefTVTeamInvites)
		beeftvRoute.POST("/teams/:public_id/invites", middleware.AuthenticatedCriticalRateLimit(), controller.CreateBeefTVTeamInvite)
		beeftvRoute.DELETE("/teams/:public_id/invites/:invite_id", controller.RevokeBeefTVTeamInvite)
		beeftvRoute.PUT("/teams/:public_id/members/:user_id", controller.UpdateBeefTVTeamMember)
		beeftvRoute.DELETE("/teams/:public_id/members/:user_id", controller.RemoveBeefTVTeamMember)
		beeftvRoute.POST("/cloud-sync/trash/purge", middleware.AuthenticatedCriticalRateLimit(), controller.PurgeCloudSyncTrashWeb)
		beeftvRoute.GET("/realtime/voice/status", middleware.DisableCache(), controller.GetRealtimeVoiceStatus)
		beeftvRoute.POST("/realtime/voice/token", middleware.DisableCache(), middleware.RealtimeVoiceMintRateLimit(), controller.CreateRealtimeVoiceToken)
	}
	beeftvAdminRoute := apiRouter.Group("/beeftv/admin")
	beeftvAdminRoute.Use(middleware.AdminAuth())
	{
		beeftvAdminRoute.GET("/membership/plans", controller.AdminListBeefTVPlans)
		beeftvAdminRoute.GET("/teams", controller.AdminListBeefTVTeams)
		beeftvAdminRoute.GET("/teams/:public_id", controller.AdminGetBeefTVTeamDetail)
		beeftvAdminRoute.GET("/users/:user_id/overview", controller.AdminGetUserBeefTVOverview)
		beeftvAdminRoute.POST("/teams/:public_id/members", controller.AdminAddBeefTVTeamMember)
		beeftvAdminRoute.PUT("/teams/:public_id/members/:user_id", controller.AdminUpdateBeefTVTeamMember)
		beeftvAdminRoute.DELETE("/teams/:public_id/members/:user_id", controller.AdminRemoveBeefTVTeamMember)
		beeftvAdminRoute.GET("/cloud-sync/overview", controller.AdminGetCloudSyncOverview)
		beeftvAdminRoute.GET("/showcase", controller.AdminListBeefTVShowcaseCases)
		beeftvAdminRoute.POST("/showcase", controller.AdminCreateBeefTVShowcaseCase)
		beeftvAdminRoute.PUT("/showcase/:id", controller.AdminUpdateBeefTVShowcaseCase)
		beeftvAdminRoute.DELETE("/showcase/:id", controller.AdminDeleteBeefTVShowcaseCase)
		beeftvAdminRoute.POST("/showcase/reorder", controller.AdminReorderBeefTVShowcaseCases)
	}
	beeftvRootRoute := apiRouter.Group("/beeftv/admin")
	beeftvRootRoute.Use(middleware.RootAuth())
	{
		beeftvRootRoute.PUT("/membership/plans/:code", controller.AdminUpdateBeefTVPlan)
		beeftvRootRoute.POST("/membership/grant", controller.AdminGrantBeefTVMembership)
		beeftvRootRoute.PUT("/teams/:public_id", controller.AdminUpdateBeefTVTeam)
		beeftvRootRoute.PUT("/users/:user_id/cloud-sync-override", controller.AdminSetUserCloudSyncOverride)
		beeftvRootRoute.PUT("/cloud-sync/config", controller.AdminUpdateCloudSyncConfig)
		beeftvRootRoute.POST("/cloud-sync/gc", controller.AdminRunCloudSyncGC)
		beeftvRootRoute.POST("/partners", controller.AdminUpsertBizPartner)
		beeftvRootRoute.POST("/partners/:code/migrations", controller.AdminImportBizPartnerMigrations)
	}
	{
		apiRouter.GET("/setup", controller.GetSetup)
		apiRouter.POST("/setup", anonymousRequestBodyLimit, controller.PostSetup)
		apiRouter.GET("/status", controller.GetStatus)
		apiRouter.GET("/enterprise/catalog", middleware.TryUserAuth(), controller.GetEnterpriseCatalog)
		apiRouter.GET("/status-center", controller.GetStatusCenter)
		// Operator projection: channel inventory and recent error samples are
		// only reachable through an authenticated administrator session.
		apiRouter.GET("/status-center/internal", middleware.AdminAuth(), controller.GetStatusCenterInternal)
		apiRouter.GET("/compute/h3", middleware.UserAuth(), middleware.DisableCache(), controller.GetComputeH3Status)
		apiRouter.GET("/compute/h3/internal", middleware.AdminAuth(), middleware.DisableCache(), controller.GetComputeH3StatusInternal)
		apiRouter.GET("/status/admin", middleware.AdminAuth(), controller.GetStatusAdmin)
		apiRouter.GET("/uptime/status", controller.GetUptimeKumaStatus)
		apiRouter.GET("/models", middleware.UserAuth(), controller.DashboardListModels)
		apiRouter.GET("/status/test", middleware.AdminAuth(), controller.TestStatus)
		apiRouter.GET("/notice", controller.GetNotice)
		apiRouter.GET("/user-agreement", controller.GetUserAgreement)
		apiRouter.GET("/privacy-policy", controller.GetPrivacyPolicy)
		apiRouter.GET("/about", controller.GetAbout)
		//apiRouter.GET("/midjourney", controller.GetMidjourney)
		apiRouter.GET("/home_page_content", controller.GetHomePageContent)
		apiRouter.GET("/pricing", middleware.TryUserAuth(), controller.GetPricing)
		apiRouter.GET("/public/pricing", controller.GetPublicPricingSnapshot)
		apiRouter.GET("/public/answers", controller.GetPublicAnswerIndexJSON)
		apiRouter.GET("/public/answers/:slug", controller.GetPublicAnswerJSON)
		apiRouter.GET("/verification", middleware.EmailVerificationRateLimit(), middleware.TurnstileCheck(), controller.SendEmailVerification)
		apiRouter.GET("/reset_password", middleware.CriticalRateLimit(), middleware.TurnstileCheck(), controller.SendPasswordResetEmail)
		apiRouter.POST("/user/reset", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.ResetPassword)
		// OAuth routes - specific routes must come before :provider wildcard
		apiRouter.GET("/oauth/state", middleware.CriticalRateLimit(), controller.GenerateOAuthCode)
		apiRouter.POST("/oauth/email/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.AccountSecurityRateLimit(), anonymousRequestBodyLimit, controller.EmailBind)
		// Anonymous device-authorization endpoints. All four read a JSON
		// body without authentication, so all four carry the anonymous body
		// cap. /code keeps CriticalRateLimit thresholds in an isolated per-IP
		// namespace ("DAC") so device-row creation stays bounded without
		// colliding with login/register CT. /complete and /cancel require a
		// 48-char cryptographic device_code and use an isolated per-IP
		// lifecycle bucket ("DAL"). Authenticated browser approve/deny actions
		// use an isolated per-user bucket after UserAuth.
		apiRouter.POST("/oauth/device/code", middleware.DesktopAuthCodeRateLimit(), anonymousRequestBodyLimit, controller.StartDesktopAuth)
		apiRouter.POST("/oauth/device/token", anonymousRequestBodyLimit, controller.PollDesktopAuthToken)
		apiRouter.POST("/oauth/device/complete", middleware.DesktopAuthLifecycleRateLimit(), anonymousRequestBodyLimit, controller.CompleteDesktopAuth)
		apiRouter.POST("/oauth/device/cancel", middleware.DesktopAuthLifecycleRateLimit(), anonymousRequestBodyLimit, controller.CancelDesktopAuth)
		apiRouter.GET("/oauth/device/session", middleware.UserAuth(), controller.GetDesktopAuthSession)
		apiRouter.POST("/oauth/device/session", middleware.UserAuth(), middleware.DesktopAuthSessionRateLimit(), controller.ApproveDesktopAuth)
		apiRouter.POST("/oauth/device/session/deny", middleware.UserAuth(), middleware.DesktopAuthSessionRateLimit(), controller.DenyDesktopAuth)
		// BeefTV Web Edition OAuth browser authorize endpoint (behind GlobalAPIRateLimit + UserAuth)
		apiRouter.POST("/oauth/web/authorize", middleware.RequireEnterpriseSite(), middleware.DisableCache(), middleware.UserAuth(), middleware.WebAuthAuthorizeRateLimit(), anonymousRequestBodyLimit, controller.AuthorizeWebOAuth)
		// Non-standard OAuth (WeChat, Telegram) - keep original routes
		apiRouter.GET("/oauth/wechat", middleware.CriticalRateLimit(), controller.WeChatAuth)
		apiRouter.POST("/oauth/wechat/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.AccountSecurityRateLimit(), anonymousRequestBodyLimit, controller.WeChatBind)
		apiRouter.GET("/oauth/telegram/login", middleware.CriticalRateLimit(), controller.TelegramLogin)
		apiRouter.GET("/oauth/telegram/bind", middleware.CriticalRateLimit(), controller.TelegramBind)
		// Standard OAuth providers (GitHub, Discord, OIDC, LinuxDO) - unified route
		apiRouter.GET("/oauth/:provider", middleware.CriticalRateLimit(), controller.HandleOAuth)
		apiRouter.GET("/ratio_config", middleware.CriticalRateLimit(), controller.GetRatioConfig)

		apiRouter.POST("/stripe/webhook", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.StripeWebhook)
		apiRouter.POST("/payments/stripe/webhook", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.GlobalStripeWebhook)
		apiRouter.POST("/payments/anyway/webhook", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.AnywayWebhook)
		apiRouter.POST("/payments/wechat/notify", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.WeChatPayNativeNotify)
		apiRouter.POST("/payments/alipay/notify", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.AlipayDirectNotify)
		apiRouter.GET("/payments/alipay/return", middleware.CriticalRateLimit(), controller.AlipayDirectReturn)
		apiRouter.GET("/payments/alipay/return/embed", middleware.CriticalRateLimit(), controller.AlipayDirectReturn)
		apiRouter.POST("/infini/webhook", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.InfiniWebhook)
		apiRouter.POST("/creem/webhook", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.CreemWebhook)
		apiRouter.POST("/paypal/webhook", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.PayPalWebhook)
		apiRouter.GET("/paypal/return", middleware.CriticalRateLimit(), controller.PayPalReturn)
		apiRouter.POST("/waffo/webhook", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.WaffoWebhook)

		// Universal secure verification routes
		apiRouter.POST("/verify", middleware.UserAuth(), middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.UniversalVerify)

		userRoute := apiRouter.Group("/user")
		{
			userRoute.POST("/register", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Register)
			userRoute.POST("/login", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Login)
			userRoute.POST("/login/2fa", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.Verify2FALogin)
			userRoute.POST("/passkey/login/begin", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.PasskeyLoginBegin)
			userRoute.POST("/passkey/login/finish", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.PasskeyLoginFinish)
			//userRoute.POST("/tokenlog", middleware.CriticalRateLimit(), controller.TokenLog)
			userRoute.GET("/session", middleware.DisableCache(), controller.GetUserSession)
			userRoute.GET("/logout", controller.Logout)
			userRoute.GET("/epay/return", middleware.CriticalRateLimit(), controller.EpayTopUpReturn)
			userRoute.GET("/epay/notify", middleware.WebhookRateLimit(), controller.EpayNotify)
			userRoute.POST("/epay/notify", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.EpayNotify)
			userRoute.GET("/groups", controller.GetUserGroups)

			selfRoute := userRoute.Group("/")
			selfRoute.Use(middleware.UserAuth())
			{
				selfRoute.GET("/self/groups", controller.GetUserGroups)
				selfRoute.GET("/self", controller.GetSelf)
				selfRoute.GET("/models", controller.GetUserModels)
				selfRoute.PUT("/self", middleware.AuthenticatedCriticalRateLimit(), controller.UpdateSelf)
				selfRoute.DELETE("/self", controller.DeleteSelf)
				// Read-only owner token: never rotates, so a client already
				// configured with the token keeps working. Keep it separate from
				// the mint below.
				// DisableCache mirrors the other credential-read routes
				// (channel key, token key, self key usage): the body is a
				// secret and must not be stored by any intermediary.
				selfRoute.GET("/token/self", middleware.DisableCache(), controller.GetSelfAccessToken)
				// Bind-code issuance is account-scoped, so it lives here rather
				// than on the anonymous /api/verification route.
				selfRoute.GET("/email/bind/code", middleware.CriticalRateLimit(), middleware.EmailVerificationRateLimit(), controller.SendEmailBindVerification)
				// start/resend/confirm. start and resend carry a JSON body and
				// mint a credential, so they get the same body cap and rate
				// limits as the compatibility mint above; confirm is the existing
				// account-security-limited /api/oauth/email/bind.
				selfRoute.POST("/email/bind/start", middleware.CriticalRateLimit(), middleware.EmailVerificationRateLimit(), anonymousRequestBodyLimit, controller.StartEmailBindFlow)
				selfRoute.POST("/email/bind/resend", middleware.CriticalRateLimit(), middleware.EmailVerificationRateLimit(), anonymousRequestBodyLimit, controller.ResendEmailBindProof)
				// The mint also returns the secret in its body, so it needs the
				// same no-store treatment. Its GET shape and rotation contract
				// are unchanged.
				selfRoute.GET("/token", middleware.DisableCache(), controller.GenerateAccessToken)
				selfRoute.GET("/passkey", controller.PasskeyStatus)
				selfRoute.POST("/passkey/register/begin", controller.PasskeyRegisterBegin)
				selfRoute.POST("/passkey/register/finish", controller.PasskeyRegisterFinish)
				selfRoute.POST("/passkey/verify/begin", controller.PasskeyVerifyBegin)
				selfRoute.POST("/passkey/verify/finish", controller.PasskeyVerifyFinish)
				selfRoute.DELETE("/passkey", controller.PasskeyDelete)
				selfRoute.GET("/aff", controller.GetAffCode)
				selfRoute.GET("/topup/info", controller.GetTopUpInfo)
				selfRoute.GET("/topup/self", controller.GetUserTopUps)
				selfRoute.POST("/topup/reconcile", middleware.EpayReconcileRateLimit(), controller.ReconcileEpayTopUp)
				selfRoute.POST("/topup/resume", middleware.CriticalRateLimit(), controller.ResumeEnterpriseEpayTopUp)
				selfRoute.POST("/topup", middleware.CriticalRateLimit(), controller.TopUp)
				selfRoute.POST("/pay", middleware.CriticalRateLimit(), controller.RequestEpay)
				selfRoute.POST("/amount", controller.RequestAmount)
				selfRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.RequestStripePay)
				selfRoute.POST("/infini/pay", middleware.CriticalRateLimit(), controller.RequestInfiniPay)
				selfRoute.POST("/infini/amount", controller.RequestInfiniAmount)
				selfRoute.POST("/stripe/amount", controller.RequestStripeAmount)
				selfRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.RequestCreemPay)
				selfRoute.POST("/paypal/pay", middleware.CriticalRateLimit(), controller.RequestPayPalPay)
				selfRoute.POST("/paypal/amount", controller.RequestPayPalAmount)
				selfRoute.POST("/waffo/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPay)
				selfRoute.POST("/aff_transfer", controller.TransferAffQuota)
				selfRoute.PUT("/setting", controller.UpdateUserSetting)
				selfRoute.POST("/feedback_survey/claim", controller.ClaimFeedbackSurvey)

				// 2FA routes
				selfRoute.GET("/2fa/status", controller.Get2FAStatus)
				selfRoute.POST("/2fa/setup", controller.Setup2FA)
				selfRoute.POST("/2fa/enable", controller.Enable2FA)
				selfRoute.POST("/2fa/disable", controller.Disable2FA)
				selfRoute.POST("/2fa/backup_codes", controller.RegenerateBackupCodes)

				// Check-in routes
				selfRoute.GET("/checkin", controller.GetCheckinStatus)
				selfRoute.POST("/checkin", middleware.TurnstileCheck(), controller.DoCheckin)

				// Weekly consumption cashback promotion
				selfRoute.GET("/promotion", controller.GetPromotionStatus)
				selfRoute.GET("/tester", controller.GetGlobalTesterSelf)
				selfRoute.GET("/recharge-discount", controller.GetSelfRechargeDiscount)
				selfRoute.POST("/recharge-discount/seen", controller.MarkSelfRechargeDiscountSeen)

				// Affiliate / commission — summary, invitees list, rewards log
				selfRoute.GET("/aff/summary", controller.GetAffiliateSummary)
				selfRoute.GET("/aff/invitees", controller.ListAffiliateInvitees)
				selfRoute.GET("/aff/rewards", controller.ListAffiliateRewards)
				selfRoute.GET("/aff/transfers", controller.ListAffiliateTransfers)
				selfRoute.GET("/aff/withdrawals", controller.ListAffiliateWithdrawals)

				// Custom OAuth bindings
				selfRoute.GET("/oauth/bindings", controller.GetUserOAuthBindings)
				selfRoute.DELETE("/oauth/bindings/:provider_id", controller.UnbindCustomOAuth)
			}

			adminRoute := userRoute.Group("/")
			adminRoute.Use(middleware.AdminAuth())
			{
				adminRoute.GET("/", controller.GetAllUsers)
				adminRoute.GET("/topup", controller.GetAllTopUps)
				adminRoute.POST("/topup/complete", controller.AdminCompleteTopUp)
				adminRoute.POST("/topup/reconcile-anyway", middleware.AuthenticatedCriticalRateLimit(), controller.AdminReconcileEnterpriseCardTopUp)
				adminRoute.POST("/topup/:trade_no/refund_fact", middleware.AuthenticatedCriticalRateLimit(), controller.AdminRecordAffiliateRefundFact)
				adminRoute.GET("/search", controller.SearchUsers)
				adminRoute.GET("/testers", controller.ListGlobalTesters)
				adminRoute.GET("/recharge-discounts", controller.GetUserRechargeDiscounts)
				adminRoute.POST("/recharge-discounts/grant", middleware.AuthenticatedCriticalRateLimit(), controller.GrantUserRechargeDiscounts)
				adminRoute.GET("/:id/tester", controller.GetGlobalTesterAdmin)
				adminRoute.POST("/:id/tester", middleware.AuthenticatedCriticalRateLimit(), controller.ManageGlobalTester)
				adminRoute.GET("/:id/oauth/bindings", controller.GetUserOAuthBindingsByAdmin)
				adminRoute.DELETE("/:id/oauth/bindings/:provider_id", controller.UnbindCustomOAuthByAdmin)
				adminRoute.DELETE("/:id/bindings/:binding_type", controller.AdminClearUserBinding)
				adminRoute.GET("/:id", controller.GetUser)
				adminRoute.POST("/", controller.CreateUser)
				adminRoute.POST("/manage", controller.ManageUser)
				adminRoute.POST("/:id/wallets/:market/adjust", controller.AdjustUserWallet)
				adminRoute.PUT("/", controller.UpdateUser)
				adminRoute.PUT("/:id/concurrency", controller.SetUserConcurrency)
				adminRoute.PUT("/:id/aff_rate", controller.SetUserAffRate)
				adminRoute.PUT("/:id/risk_control_whitelist", controller.SetUserRiskControlWhitelist)
				adminRoute.PUT("/:id/payment_risk", controller.AdminUpdateUserPaymentRisk)
				adminRoute.PUT("/:id/inviter", controller.SetUserInviter)
				adminRoute.POST("/:id/aff_withdraw", controller.AdminCreateAffiliateWithdrawal)
				adminRoute.POST("/aff/first_topup/:id/cancel", middleware.AuthenticatedCriticalRateLimit(), controller.AdminCancelFirstTopupReferralReward)
				adminRoute.GET("/:id/aff_credits", controller.AdminListAffiliateManualCredits)
				adminRoute.POST("/:id/aff_credits", middleware.AuthenticatedCriticalRateLimit(), controller.AdminCreateAffiliateManualCredit)
				adminRoute.POST("/:id/aff_credits/:credit_id/reverse", middleware.AuthenticatedCriticalRateLimit(), controller.AdminReverseAffiliateManualCredit)
				adminRoute.DELETE("/:id", controller.DeleteUser)
				adminRoute.DELETE("/:id/reset_passkey", controller.AdminResetPasskey)

				// Admin 2FA routes
				adminRoute.GET("/2fa/stats", controller.Admin2FAStats)
				adminRoute.DELETE("/:id/2fa", controller.AdminDisable2FA)
			}
		}

		apiRouter.GET("/payments/enterprise/topup-launch", middleware.CriticalRateLimit(), controller.LaunchEnterpriseTopUp)
		paymentRoute := apiRouter.Group("/payments")
		paymentRoute.Use(middleware.UserAuth())
		paymentRoute.POST("/checkout", middleware.CriticalRateLimit(), controller.CreateGlobalPaymentCheckout)
		paymentRoute.POST("/enterprise/checkout", middleware.CriticalRateLimit(), controller.CreateEnterpriseCardCheckout)
		paymentRoute.POST("/enterprise/reconcile", middleware.EpayReconcileRateLimit(), controller.ReconcileEnterpriseCardTopUp)
		paymentRoute.POST("/enterprise/wechat/native", middleware.CriticalRateLimit(), controller.CreateEnterpriseWeChatNativeTopUp)
		paymentRoute.POST("/enterprise/wechat/reconcile", middleware.EpayReconcileRateLimit(), controller.ReconcileEnterpriseWeChatNativeTopUp)
		paymentRoute.POST("/enterprise/alipay/checkout", middleware.CriticalRateLimit(), controller.CreateEnterpriseAlipayDirectTopUp)
		paymentRoute.POST("/enterprise/alipay/reconcile", middleware.EpayReconcileRateLimit(), controller.ReconcileEnterpriseAlipayDirectTopUp)

		paymentAdminRoute := apiRouter.Group("/payments/admin")
		paymentAdminRoute.Use(middleware.AdminAuth())
		paymentAdminRoute.GET("/g2m/strong-attribution-preview", controller.GetG2MStrongAttributionPreview)

		// Subscription billing (plans, purchase, admin management)
		// Public: plan list is needed on the homepage for unauthenticated
		// visitors to preview tiers and new-user discounts. Login-gated
		// purchase/refresh/admin endpoints stay in the UserAuth group below.
		apiRouter.GET("/topup/new-user-pack", controller.GetNewUserPackPreview)
		apiRouter.GET("/subscription/plans", middleware.TryUserAuth(), controller.GetSubscriptionPlans)
		subscriptionRoute := apiRouter.Group("/subscription")
		subscriptionRoute.Use(middleware.UserAuth())
		{
			subscriptionRoute.GET("/self", controller.GetSubscriptionSelf)
			subscriptionRoute.PUT("/self/preference", controller.UpdateSubscriptionPreference)
			subscriptionRoute.POST("/self/refresh", middleware.CriticalRateLimit(), controller.ClaimSubscriptionDailyRefresh)
			subscriptionRoute.GET("/order/:trade_no/status", controller.GetSubscriptionPaymentOrderStatus)
			subscriptionRoute.POST("/epay/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestEpay)
			subscriptionRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestStripePay)
			subscriptionRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestCreemPay)
			subscriptionRoute.POST("/paypal/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestPayPalPay)
			subscriptionRoute.POST("/infini/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestInfiniPay)
		}
		subscriptionAdminRoute := apiRouter.Group("/subscription/admin")
		subscriptionAdminRoute.Use(middleware.AdminAuth())
		{
			subscriptionAdminRoute.GET("/plans", controller.AdminListSubscriptionPlans)
			subscriptionAdminRoute.POST("/plans", controller.AdminCreateSubscriptionPlan)
			subscriptionAdminRoute.PUT("/plans/:id", controller.AdminUpdateSubscriptionPlan)
			subscriptionAdminRoute.PATCH("/plans/:id", controller.AdminUpdateSubscriptionPlanStatus)
			subscriptionAdminRoute.POST("/bind", controller.AdminBindSubscription)

			// Cross-user listing for 月卡复盘 (admin review of all
			// user subscriptions with pagination + filters).
			subscriptionAdminRoute.GET("/user_subscriptions", controller.AdminListAllUserSubscriptions)
			// User subscription management (admin)
			subscriptionAdminRoute.GET("/users/:id/subscriptions", controller.AdminListUserSubscriptions)
			subscriptionAdminRoute.POST("/users/:id/subscriptions", controller.AdminCreateUserSubscription)
			subscriptionAdminRoute.POST("/user_subscriptions/:id/invalidate", controller.AdminInvalidateUserSubscription)
			subscriptionAdminRoute.DELETE("/user_subscriptions/:id", controller.AdminDeleteUserSubscription)
		}

		riskAdminRoute := apiRouter.Group("/risk/admin")
		riskAdminRoute.Use(middleware.AdminAuth())
		{
			riskAdminRoute.GET("/events", controller.AdminListRiskEvents)
			riskAdminRoute.GET("/review_items", controller.AdminListRiskReviewItems)
			riskAdminRoute.GET("/review_items/:id", controller.AdminGetRiskReviewItem)
			riskAdminRoute.POST("/review_items/:id/action", controller.AdminApplyRiskReviewAction)
		}
		riskRootRoute := apiRouter.Group("/risk/root")
		riskRootRoute.Use(middleware.RootAuth())
		{
			riskRootRoute.GET("/moderation_provider", controller.AdminGetRiskModerationProvider)
			riskRootRoute.PUT("/moderation_provider/key", controller.AdminUpdateRiskModerationAPIKey)
			riskRootRoute.POST("/moderation_provider/test", controller.AdminTestRiskModerationProvider)
		}

		externalAPIConcurrencyRoute := apiRouter.Group("/admin/external-api-concurrency")
		{
			externalAPIConcurrencyRoute.GET("", middleware.AdminAuth(), controller.GetExternalAPIConcurrency)
			externalAPIConcurrencyRoute.GET("/", middleware.AdminAuth(), controller.GetExternalAPIConcurrency)
			externalAPIConcurrencyRoute.PUT("/models", middleware.RootAuth(), controller.UpsertExternalAPIModelLimit)
		}

		businessRoute := apiRouter.Group("/business")
		businessRoute.Use(middleware.AdminAuth())
		{
			businessRoute.GET("/summary", controller.GetBusinessSummary)
			businessRoute.GET("/users", controller.GetBusinessUsers)
			businessRoute.GET("/renewals", controller.GetBusinessRenewals)
			businessRoute.GET("/renewals/backfill/preview", controller.PreviewBusinessRenewalBackfill)
			businessRoute.POST("/renewals/backfill", controller.BackfillBusinessRenewalCycles)
			businessRoute.GET("/funnel", controller.GetBusinessFunnel)
			businessRoute.GET("/journey", controller.GetBusinessJourney)
			businessRoute.GET("/journey/timeline", controller.GetBusinessJourneyTimeline)
			businessRoute.GET("/journey/insights", controller.GetBusinessJourneyInsights)
			businessRoute.GET("/geo/catalog", controller.GetBusinessGEOCatalog)
			businessRoute.GET("/geo/observations", controller.ListBusinessGEOObservations)
			businessRoute.GET("/geo/observations/:id", controller.GetBusinessGEOObservation)
			businessRoute.POST("/geo/observations", controller.UpsertBusinessGEOObservation)
			businessRoute.POST("/geo/observations/batch", controller.UpsertBusinessGEOObservations)
			businessRoute.DELETE("/geo/observations/:id", controller.DeleteBusinessGEOObservation)
			businessRoute.GET("/activities", controller.GetBusinessActivities)
			businessRoute.GET("/costs", controller.ListBusinessCosts)
			businessRoute.POST("/costs", controller.CreateBusinessCost)
			businessRoute.PUT("/costs/:id", controller.UpdateBusinessCost)
			businessRoute.DELETE("/costs/:id", controller.DeleteBusinessCost)
			businessRoute.POST("/lark/sync", controller.SyncBusinessLark)
			businessRoute.GET("/upstream-margin", controller.GetBusinessUpstreamMargin)
		}

		// Subscription payment callbacks (no auth)
		apiRouter.GET("/subscription/epay/notify", middleware.WebhookRateLimit(), controller.SubscriptionEpayNotify)
		apiRouter.POST("/subscription/epay/notify", middleware.WebhookRateLimit(), anonymousRequestBodyLimit, controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/return", controller.SubscriptionEpayReturn)
		apiRouter.POST("/subscription/epay/return", anonymousRequestBodyLimit, controller.SubscriptionEpayReturn)
		optionRoute := apiRouter.Group("/option")
		optionRoute.Use(middleware.RootAuth())
		{
			optionRoute.GET("/enterprise_pricebook", controller.GetEnterprisePricebook)
			optionRoute.PUT("/enterprise_pricebook", controller.SaveEnterprisePricebook)
			optionRoute.GET("/enterprise_pricing_preview", controller.GetEnterprisePricingPreview)
			optionRoute.GET("/video-models", controller.GetVideoCatalog)
			optionRoute.PUT("/video-models", controller.SaveVideoCatalog)
			optionRoute.GET("/", controller.GetOptions)
			optionRoute.PUT("/", controller.UpdateOption)
			optionRoute.PUT("/anyway", controller.UpdateGlobalAnywayConfiguration)
			optionRoute.GET("/channel_affinity_cache", controller.GetChannelAffinityCacheStats)
			optionRoute.DELETE("/channel_affinity_cache", controller.ClearChannelAffinityCache)
			optionRoute.POST("/rest_model_ratio", controller.ResetModelRatio)
			optionRoute.POST("/migrate_console_setting", controller.MigrateConsoleSetting) // 用于迁移检测的旧键，下个版本会删除
			optionRoute.GET("/promotion/stats", controller.GetPromotionStats)              // 返利发放总览（admin）
			optionRoute.POST("/promotion/rollback", controller.RollbackAllPromotions)      // 清零所有已发放的消费返利
			optionRoute.GET("/supply_pack/stats", controller.GetSupplyPackStats)           // 补给包销量与购买记录
			optionRoute.GET("/subscription_bonus/stats", controller.GetSubscriptionBonusStats)
			optionRoute.GET("/subscription_bonus/claims", controller.ListSubscriptionBonusClaimRecords)
			optionRoute.POST("/subscription_bonus/grant_existing_active", controller.GrantExistingActiveSubscriptionBonus)
			optionRoute.POST("/email_preview", controller.PreviewTransactionalEmails) // 手动派发 4 套事务邮件模板预览给指定收件人
		}

		// Custom OAuth provider management (root only)
		customOAuthRoute := apiRouter.Group("/custom-oauth-provider")
		customOAuthRoute.Use(middleware.RootAuth())
		{
			customOAuthRoute.POST("/discovery", controller.FetchCustomOAuthDiscovery)
			customOAuthRoute.GET("/", controller.GetCustomOAuthProviders)
			customOAuthRoute.GET("/:id", controller.GetCustomOAuthProvider)
			customOAuthRoute.POST("/", controller.CreateCustomOAuthProvider)
			customOAuthRoute.PUT("/:id", controller.UpdateCustomOAuthProvider)
			customOAuthRoute.DELETE("/:id", controller.DeleteCustomOAuthProvider)
		}
		performanceRoute := apiRouter.Group("/performance")
		performanceRoute.Use(middleware.RootAuth())
		{
			performanceRoute.GET("/stats", controller.GetPerformanceStats)
			performanceRoute.DELETE("/disk_cache", controller.ClearDiskCache)
			performanceRoute.POST("/reset_stats", controller.ResetPerformanceStats)
			performanceRoute.POST("/gc", controller.ForceGC)
			performanceRoute.GET("/logs", controller.GetLogFiles)
			performanceRoute.DELETE("/logs", controller.CleanupLogFiles)
		}
		ratioSyncRoute := apiRouter.Group("/ratio_sync")
		ratioSyncRoute.Use(middleware.RootAuth())
		{
			ratioSyncRoute.GET("/channels", controller.GetSyncableChannels)
			ratioSyncRoute.POST("/fetch", controller.FetchUpstreamRatios)
		}
		channelRoute := apiRouter.Group("/channel")
		channelRoute.Use(middleware.AdminAuth())
		{
			channelRoute.GET("/", controller.GetAllChannels)
			channelRoute.GET("/search", controller.SearchChannels)
			channelRoute.GET("/models", controller.ChannelListModels)
			channelRoute.GET("/models_enabled", controller.EnabledListModels)
			channelRoute.GET("/pricing", controller.ChannelListPricing)
			channelRoute.GET("/balance_alert/config", controller.GetChannelBalanceAlertConfig)
			channelRoute.PUT("/balance_alert/config", controller.UpdateChannelBalanceAlertConfig)
			channelRoute.GET("/balance_alert/preview", controller.PreviewChannelBalanceAlertSites)
			channelRoute.POST("/balance_alert/check", controller.CheckChannelBalanceAlertSites)
			channelRoute.POST("/balance_alert/test", controller.TestChannelBalanceAlertEmail)
			channelRoute.GET("/:id", controller.GetChannel)
			channelRoute.POST("/:id/key", middleware.RootAuth(), middleware.CriticalRateLimit(), middleware.DisableCache(), middleware.SecureVerificationRequired(), controller.GetChannelKey)
			channelRoute.GET("/test", controller.TestAllChannels)
			channelRoute.GET("/test/:id", controller.TestChannel)
			channelRoute.GET("/update_balance", controller.UpdateAllChannelsBalance)
			channelRoute.GET("/update_balance/:id", controller.UpdateChannelBalance)
			channelRoute.POST("/", controller.AddChannel)
			channelRoute.PUT("/", controller.UpdateChannel)
			channelRoute.DELETE("/disabled", controller.DeleteDisabledChannel)
			channelRoute.POST("/tag/disabled", controller.DisableTagChannels)
			channelRoute.POST("/tag/enabled", controller.EnableTagChannels)
			channelRoute.PUT("/tag", controller.EditTagChannels)
			channelRoute.DELETE("/:id", controller.DeleteChannel)
			channelRoute.POST("/batch", controller.DeleteChannelBatch)
			channelRoute.POST("/fix", controller.FixChannelsAbilities)
			channelRoute.GET("/fetch_models/:id", controller.FetchUpstreamModels)
			channelRoute.POST("/fetch_models", middleware.RootAuth(), controller.FetchModels)
			channelRoute.POST("/ollama/pull", controller.OllamaPullModel)
			channelRoute.POST("/ollama/pull/stream", controller.OllamaPullModelStream)
			channelRoute.DELETE("/ollama/delete", controller.OllamaDeleteModel)
			channelRoute.GET("/ollama/version/:id", controller.OllamaVersion)
			channelRoute.POST("/batch/tag", controller.BatchSetChannelTag)
			channelRoute.POST("/batch/external_api", controller.BatchSetChannelExternalAPIDisabled)
			channelRoute.GET("/tag/models", controller.GetTagModels)
			channelRoute.POST("/copy/:id", controller.CopyChannel)
			channelRoute.POST("/multi_key/manage", controller.ManageMultiKeys)
			channelRoute.POST("/upstream_updates/apply", controller.ApplyChannelUpstreamModelUpdates)
			channelRoute.POST("/upstream_updates/apply_all", controller.ApplyAllChannelUpstreamModelUpdates)
			channelRoute.POST("/upstream_updates/detect", controller.DetectChannelUpstreamModelUpdates)
			channelRoute.POST("/upstream_updates/detect_all", controller.DetectAllChannelUpstreamModelUpdates)
		}
		tokenRoute := apiRouter.Group("/token")
		tokenRoute.Use(middleware.UserAuth())
		{
			tokenRoute.GET("/", controller.GetAllTokens)
			tokenRoute.GET("/search", middleware.SearchRateLimit(), controller.SearchTokens)
			tokenRoute.GET("/:id", controller.GetToken)
			tokenRoute.POST("/:id/key", middleware.TokenKeyReadRateLimit(), middleware.DisableCache(), controller.GetTokenKey)
			tokenRoute.POST("/:id/test", middleware.TokenTestRateLimit(), controller.TestToken)
			tokenRoute.POST("/", controller.AddToken)
			tokenRoute.PUT("/", controller.UpdateToken)
			tokenRoute.DELETE("/:id", controller.DeleteToken)
			tokenRoute.POST("/batch", controller.DeleteTokenBatch)
			tokenRoute.POST("/batch/keys", middleware.TokenKeyReadRateLimit(), middleware.DisableCache(), controller.GetTokenKeysBatch)
		}

		usageRoute := apiRouter.Group("/usage")
		usageRoute.Use(middleware.CORS())
		usageRoute.GET("/self", middleware.UserAuth(), middleware.UsageQueryRateLimit(), middleware.DisableCache(), controller.GetSelfKeyUsage)
		{
			tokenUsageRoute := usageRoute.Group("/token")
			tokenUsageRoute.Use(middleware.TokenAuthReadOnly(), middleware.UsageQueryRateLimit())
			{
				tokenUsageRoute.GET("/", controller.GetTokenUsage)
			}
		}

		redemptionRoute := apiRouter.Group("/redemption")
		redemptionRoute.Use(middleware.AdminAuth())
		{
			redemptionRoute.GET("/", controller.GetAllRedemptions)
			redemptionRoute.GET("/search", controller.SearchRedemptions)
			redemptionRoute.GET("/:id", controller.GetRedemption)
			redemptionRoute.POST("/", controller.AddRedemption)
			redemptionRoute.PUT("/", controller.UpdateRedemption)
			redemptionRoute.DELETE("/invalid", controller.DeleteInvalidRedemption)
			redemptionRoute.DELETE("/:id", controller.DeleteRedemption)
		}
		logRoute := apiRouter.Group("/log")
		logRoute.GET("/", middleware.AdminAuth(), controller.GetAllLogs)
		logRoute.DELETE("/", middleware.AdminAuth(), controller.DeleteHistoryLogs)
		logRoute.GET("/stat", middleware.AdminAuth(), controller.GetLogsStat)
		logRoute.GET("/self/stat", middleware.UserAuth(), controller.GetLogsSelfStat)
		logRoute.GET("/channel_affinity_usage_cache", middleware.AdminAuth(), controller.GetChannelAffinityUsageCacheStats)
		logRoute.GET("/search", middleware.AdminAuth(), controller.SearchAllLogs)
		logRoute.GET("/self", middleware.UserAuth(), controller.GetUserLogs)
		logRoute.GET("/self/search", middleware.UserAuth(), middleware.SearchRateLimit(), controller.SearchUserLogs)

		dataRoute := apiRouter.Group("/data")
		dataRoute.GET("/", middleware.AdminAuth(), controller.GetAllQuotaDates)
		dataRoute.GET("/users", middleware.AdminAuth(), controller.GetQuotaDatesByUser)
		dataRoute.GET("/self", middleware.UserAuth(), controller.GetUserQuotaDates)

		logRoute.Use(middleware.CORS())
		{
			logRoute.GET("/token", middleware.TokenAuthReadOnly(), middleware.UsageQueryRateLimit(), controller.GetLogByKey)
		}
		groupRoute := apiRouter.Group("/group")
		groupRoute.Use(middleware.AdminAuth())
		{
			groupRoute.GET("/", controller.GetGroups)
		}

		prefillGroupRoute := apiRouter.Group("/prefill_group")
		prefillGroupRoute.Use(middleware.AdminAuth())
		{
			prefillGroupRoute.GET("/", controller.GetPrefillGroups)
			prefillGroupRoute.POST("/", controller.CreatePrefillGroup)
			prefillGroupRoute.PUT("/", controller.UpdatePrefillGroup)
			prefillGroupRoute.DELETE("/:id", controller.DeletePrefillGroup)
		}

		mjRoute := apiRouter.Group("/mj")
		mjRoute.GET("/self", middleware.UserAuth(), controller.GetUserMidjourney)
		mjRoute.GET("/", middleware.AdminAuth(), controller.GetAllMidjourney)

		taskRoute := apiRouter.Group(constant.TaskAPIRelativePath)
		{
			taskRoute.GET("/video_health", middleware.AdminAuth(), controller.GetVideoHealth)
			taskRoute.POST("/video_health/test_notification", middleware.RootAuth(), middleware.CriticalRateLimit(), controller.TestVideoHealthNotification)
			taskRoute.POST("/video_reconcile", middleware.RootAuth(), middleware.CriticalRateLimit(), controller.ReconcileVideoTask)
			taskRoute.GET("/provider_callbacks", middleware.RootAuth(), middleware.CriticalRateLimit(), controller.GetProviderCallbackURLs)
			// The provider cannot authenticate; the signed task URL is the credential.
			taskRoute.POST(constant.VideoCallbackRelativePath+":task_id", middleware.VideoCallbackRateLimit(), controller.VideoCallback)
			taskRoute.POST(constant.ProviderCallbackRelativePath+":provider", middleware.VideoCallbackRateLimit(), controller.ProviderCallback)
			taskRoute.GET("/self", middleware.UserAuth(), controller.GetUserTask)
			taskRoute.GET("/self/stat", middleware.UserAuth(), controller.GetUserTaskStat)
			taskRoute.GET("/", middleware.AdminAuth(), controller.GetAllTask)
		}

		chatRoute := apiRouter.Group("/chat")
		chatRoute.Use(middleware.UserAuth())
		{
			chatRoute.GET("/sessions", controller.GetChatSessions)
			chatRoute.POST("/sessions", controller.CreateChatSession)
			chatRoute.GET("/sessions/:session_id", controller.GetChatSession)
			chatRoute.PATCH("/sessions/:session_id", controller.UpdateChatSession)
			chatRoute.DELETE("/sessions/:session_id", controller.DeleteChatSession)
			chatRoute.GET("/sessions/:session_id/messages", controller.GetChatMessages)
			chatRoute.POST("/sessions/:session_id/messages", controller.CreateChatMessage)
			chatRoute.PATCH("/messages/:message_id", controller.UpdateChatMessage)
			chatRoute.DELETE("/messages/:message_id", controller.DeleteChatMessage)
		}

		// Browser previews/download links cannot attach the dashboard-only
		// New-Api-User header that UserAuth requires. Keep mutating/listing
		// artifact APIs on UserAuth, but allow the read-only file stream to use
		// a validated session or API token.
		apiRouter.GET("/artifacts/:artifact_id/download", middleware.TokenOrUserAuth(), controller.DownloadArtifact)

		artifactRoute := apiRouter.Group("/artifacts")
		artifactRoute.Use(middleware.UserAuth())
		{
			artifactRoute.POST("", controller.CreateArtifact)
			artifactRoute.POST("/", controller.CreateArtifact)
			artifactRoute.GET("", controller.ListArtifacts)
			artifactRoute.GET("/", controller.ListArtifacts)
			artifactRoute.POST("/:artifact_id/image-edits", middleware.Distribute(), controller.CreateArtifactImageEdit)
			artifactRoute.GET("/:artifact_id", controller.GetArtifact)
			artifactRoute.DELETE("/:artifact_id", controller.DeleteArtifact)
		}

		onlineRoute := apiRouter.Group("/online")
		onlineRoute.Use(middleware.UserAuth())
		{
			onlineRoute.GET("/bootstrap", controller.GetOnlineExperienceBootstrap)
			onlineRoute.GET("/media/capabilities", controller.GetOnlineMediaCapabilities)
			onlineRoute.POST("/image/quote", controller.QuoteOnlineExperienceImage)
			onlineRoute.GET("/storage", controller.GetOnlineStorage)
			onlineRoute.POST("/video/quote", controller.QuoteOnlineExperienceVideo)
			onlineRoute.POST("/tasks", controller.SubmitOnlineExperienceTask)
			onlineRoute.POST("/tasks/recover", controller.RecoverOnlineExperienceTask)
			onlineRoute.GET("/tasks", controller.ListOnlineExperienceTasks)
			onlineRoute.GET("/tasks/:task_id", controller.GetOnlineTask)
			onlineRoute.POST("/tasks/:task_id/cancel", controller.CancelOnlineExperienceTask)
			onlineRoute.GET("/drafts/:session_id", controller.GetOnlineDraft)
			onlineRoute.PUT("/drafts/:session_id", controller.PutOnlineDraft)
			onlineRoute.GET("/drafts/:session_id/copies", controller.ListOnlineDraftCopies)
			onlineRoute.POST("/migrations/legacy-history", controller.ImportOnlineLegacyHistory)
		}

		presentationRoute := apiRouter.Group("/presentations")
		presentationRoute.Use(middleware.UserAuth())
		{
			presentationRoute.POST("/jobs", controller.CreatePresentationJob)
			presentationRoute.GET("/jobs/:task_id", controller.GetPresentationJob)
		}

		vendorRoute := apiRouter.Group("/vendors")
		vendorRoute.Use(middleware.AdminAuth())
		{
			vendorRoute.GET("/", controller.GetAllVendors)
			vendorRoute.GET("/search", controller.SearchVendors)
			vendorRoute.GET("/:id", controller.GetVendorMeta)
			vendorRoute.POST("/", controller.CreateVendorMeta)
			vendorRoute.PUT("/", controller.UpdateVendorMeta)
			vendorRoute.DELETE("/:id", controller.DeleteVendorMeta)
		}

		modelsRoute := apiRouter.Group("/models")
		modelsRoute.Use(middleware.AdminAuth())
		{
			modelsRoute.GET("/sync_upstream/preview", controller.SyncUpstreamPreview)
			modelsRoute.POST("/sync_upstream", controller.SyncUpstreamModels)
			modelsRoute.GET("/missing", controller.GetMissingModels)
			modelsRoute.GET("/", controller.GetAllModelsMeta)
			modelsRoute.GET("/search", controller.SearchModelsMeta)
			modelsRoute.GET("/:id", controller.GetModelMeta)
			modelsRoute.POST("/", controller.CreateModelMeta)
			modelsRoute.PUT("/", controller.UpdateModelMeta)
			modelsRoute.DELETE("/:id", controller.DeleteModelMeta)
		}

		// Deployments (model deployment management)
		deploymentsRoute := apiRouter.Group("/deployments")
		deploymentsRoute.Use(middleware.AdminAuth())
		{
			deploymentsRoute.GET("/settings", controller.GetModelDeploymentSettings)
			deploymentsRoute.POST("/settings/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/", controller.GetAllDeployments)
			deploymentsRoute.GET("/search", controller.SearchDeployments)
			deploymentsRoute.POST("/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/hardware-types", controller.GetHardwareTypes)
			deploymentsRoute.GET("/locations", controller.GetLocations)
			deploymentsRoute.GET("/available-replicas", controller.GetAvailableReplicas)
			deploymentsRoute.POST("/price-estimation", controller.GetPriceEstimation)
			deploymentsRoute.GET("/check-name", controller.CheckClusterNameAvailability)
			deploymentsRoute.POST("/", controller.CreateDeployment)

			deploymentsRoute.GET("/:id", controller.GetDeployment)
			deploymentsRoute.GET("/:id/logs", controller.GetDeploymentLogs)
			deploymentsRoute.GET("/:id/containers", controller.ListDeploymentContainers)
			deploymentsRoute.GET("/:id/containers/:container_id", controller.GetContainerDetails)
			deploymentsRoute.PUT("/:id", controller.UpdateDeployment)
			deploymentsRoute.PUT("/:id/name", controller.UpdateDeploymentName)
			deploymentsRoute.POST("/:id/extend", controller.ExtendDeployment)
			deploymentsRoute.DELETE("/:id", controller.DeleteDeployment)
		}
	}
}
