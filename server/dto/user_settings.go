package dto

import "github.com/QuantumNous/new-api/setting/operation_setting"

// ExternalAPIModelLimit mirrors operation_setting.ExternalAPIModelLimit so user
// overrides and global model limits share one definition.
type ExternalAPIModelLimit = operation_setting.ExternalAPIModelLimit

type UserSetting struct {
	NotifyType                       string  `json:"notify_type,omitempty"`                          // QuotaWarningType 额度预警类型
	QuotaWarningDisabled             bool    `json:"quota_warning_disabled,omitempty"`               // QuotaWarningDisabled 是否关闭额度预警
	QuotaWarningThreshold            float64 `json:"quota_warning_threshold,omitempty"`              // QuotaWarningThreshold 额度预警阈值
	WebhookUrl                       string  `json:"webhook_url,omitempty"`                          // WebhookUrl webhook地址
	WebhookSecret                    string  `json:"webhook_secret,omitempty"`                       // WebhookSecret webhook密钥
	NotificationEmail                string  `json:"notification_email,omitempty"`                   // NotificationEmail 通知邮箱地址
	BarkUrl                          string  `json:"bark_url,omitempty"`                             // BarkUrl Bark推送URL
	GotifyUrl                        string  `json:"gotify_url,omitempty"`                           // GotifyUrl Gotify服务器地址
	GotifyToken                      string  `json:"gotify_token,omitempty"`                         // GotifyToken Gotify应用令牌
	GotifyPriority                   int     `json:"gotify_priority"`                                // GotifyPriority Gotify消息优先级
	UpstreamModelUpdateNotifyEnabled bool    `json:"upstream_model_update_notify_enabled,omitempty"` // 是否接收上游模型更新定时检测通知（仅管理员）
	AcceptUnsetRatioModel            bool    `json:"accept_unset_model_ratio_model,omitempty"`       // AcceptUnsetRatioModel 是否接受未设置价格的模型
	RecordIpLog                      bool    `json:"record_ip_log,omitempty"`                        // 是否记录请求和错误日志IP
	SidebarModules                   string  `json:"sidebar_modules,omitempty"`                      // SidebarModules 左侧边栏模块配置
	BillingPreference                string  `json:"billing_preference,omitempty"`                   // BillingPreference 扣费策略（订阅/钱包）
	SubscriptionConsumeOrder         string  `json:"subscription_consume_order,omitempty"`           // 多月卡消耗顺序（expires_first/high_first/low_first）
	Language                         string  `json:"language,omitempty"`                             // Language 用户语言偏好 (zh, en)
	// FeedbackSurveyShownAt records the first time the signed-in user claimed
	// the feedback survey modal. A positive Unix timestamp means never show it again.
	FeedbackSurveyShownAt int64 `json:"feedback_survey_shown_at,omitempty"`
	// RelayMaxConcurrent overrides the default per-user in-flight relay
	// concurrency limit (admin-only). Zero uses the global default.
	RelayMaxConcurrent int `json:"relay_max_concurrent,omitempty"`
	// ExternalAPIMaxConcurrent overrides the global per-user external manual API
	// key concurrency limit (admin-only). Zero follows the global setting.
	ExternalAPIMaxConcurrent int `json:"external_api_max_concurrent,omitempty"`
	// ExternalAPIImageIPM / ExternalAPIRequestRPM override the global per-user
	// external manual API key per-minute image and request caps (admin-only).
	// Zero follows the global setting.
	ExternalAPIImageIPM   int `json:"external_api_image_ipm,omitempty"`
	ExternalAPIRequestRPM int `json:"external_api_request_rpm,omitempty"`
	// ExternalAPIModelLimits overrides per-model external manual API key
	// concurrency and RPM caps for this user (admin-only).
	ExternalAPIModelLimits map[string]ExternalAPIModelLimit `json:"external_api_model_limits,omitempty"`
}

var (
	NotifyTypeEmail   = "email"   // Email 邮件
	NotifyTypeWebhook = "webhook" // Webhook
	NotifyTypeBark    = "bark"    // Bark 推送
	NotifyTypeGotify  = "gotify"  // Gotify 推送
)
