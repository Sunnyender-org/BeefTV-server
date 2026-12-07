package common

import (
	//"os"
	//"strconv"
	"math"
	"sync"
	"time"

	"github.com/google/uuid"
)

var StartTime = time.Now().Unix() // unit: second
var Version = "v0.0.0"            // this hard coding will be replaced automatically when building, no need to manually change
var BuildCommit = "unknown"
var BuildTime = "unknown"
var BuildSource = "local"
var SystemName = "BeefAPI"
var Footer = ""
var Logo = ""
var TopUpLink = ""

// var ChatLink = ""
// var ChatLink2 = ""
var QuotaPerUnit = 500 * 1000.0 // $0.002 / 1K tokens
// 保留旧变量以兼容历史逻辑，实际展示由 general_setting.quota_display_type 控制
var DisplayInCurrencyEnabled = true
var DisplayTokenStatEnabled = true
var DrawingEnabled = true
var TaskEnabled = true
var DataExportEnabled = true
var DataExportInterval = 5         // unit: minute
var DataExportDefaultTime = "hour" // unit: minute
var DefaultCollapseSidebar = false // default value of collapse sidebar

// Any options with "Secret", "Token" in its key won't be return by GetOptions

var SessionSecret = uuid.New().String()
var CryptoSecret = uuid.New().String()

// CryptoSecretConfigured reports whether the secrets above came from the
// operator. Without that they are random per process, and anything derived from
// them (signed URLs, tokens) breaks on restart or on another replica.
var CryptoSecretConfigured = false

var OptionMap map[string]string
var OptionMapRWMutex sync.RWMutex

var ItemsPerPage = 10
var MaxRecentItems = 1000

var PasswordLoginEnabled = true
var PasswordRegisterEnabled = true
var EmailVerificationEnabled = false
var GitHubOAuthEnabled = false
var LinuxDOOAuthEnabled = false
var WeChatAuthEnabled = false
var TelegramOAuthEnabled = false
var TurnstileCheckEnabled = false
var TencentCaptchaEnabled = false
var RegisterEnabled = true

// RegisterIPLimitEnabled gates the "one account per IP at registration" hard
// block (IPv6 collapsed to /64). Default off — historically toggled on when a
// "新用户注册送额度" promo is live to deter farming, off otherwise so legit
// users on NAT / mobile / campus / office IPs aren't false-positive blocked.
// Admin toggle in SystemSetting; persisted via OptionMap["RegisterIPLimitEnabled"].
var RegisterIPLimitEnabled = false

var EmailDomainRestrictionEnabled = false // 是否启用邮箱域名白名单（强约束：只允许列表里的域名）
var EmailDomainBlacklistEnabled = false   // 是否启用邮箱域名黑名单（弱约束：拒绝列表里的域名，用于反薅羊毛）
var EmailAliasRestrictionEnabled = false  // 是否启用邮箱别名限制
var EmailDomainWhitelist = []string{
	"gmail.com",
	"163.com",
	"126.com",
	"qq.com",
	"outlook.com",
	"hotmail.com",
	"icloud.com",
	"yahoo.com",
	"foxmail.com",
}

// EmailDomainBlacklist 注册时拒绝的域名列表。和 Whitelist 是不同语义：
// 白名单是 allowlist（强约束，少量域名），黑名单是 denylist（弱约束，反薅）。
// 默认空，admin 在后台按需配置（mail.tm / temp-mail / 一次性邮箱服务等）。
var EmailDomainBlacklist = []string{}
var EmailLoginAuthServerList = []string{
	"smtp.sendcloud.net",
	"smtp.azurecomm.net",
}

var DebugEnabled bool
var MemoryCacheEnabled bool

var LogConsumeEnabled = true

var TLSInsecureSkipVerify bool

var SMTPServer = ""
var SMTPPort = 587
var SMTPSSLEnabled = false
var SMTPForceAuthLogin = false
var SMTPAccount = ""
var SMTPFrom = ""
var SMTPToken = ""
var SMTPAccountPool = ""
var BeefTVSMTPAccountPool = ""

var GitHubClientId = ""
var GitHubClientSecret = ""
var LinuxDOClientId = ""
var LinuxDOClientSecret = ""
var LinuxDOMinimumTrustLevel = 0

var WeChatServerAddress = ""
var WeChatServerToken = ""
var WeChatAccountQRCodeImageURL = ""

var TurnstileSiteKey = ""
var TurnstileSecretKey = ""

var TencentCaptchaAppId = ""
var TencentCaptchaAppSecretKey = ""
var TencentCaptchaSecretId = ""
var TencentCaptchaSecretKey = ""

var AuthAbuseIPBlacklist = []string{}
var TrustedProxyCIDRs = []string{}

var TelegramBotToken = ""
var TelegramBotName = ""

var QuotaForNewUser = 0
var QuotaForInviter = 0
var QuotaForInvitee = 0

// QuotaForInviterRate 邀请人返佣比例。
// 普通充值按被邀请人每次充值到账 quota 的百分比；补给包按实际支付金额折算的 quota。
// 例：0.10 表示被邀请人普通充值到账 100 quota 时，邀请人 AffQuota +10 quota。
// 默认 0 = 关闭返佣。仅作用于充值，不影响既有的注册奖励 QuotaForInviter。
// 只作用于国内站。海外站 / 企业站有独立默认比例，不会读取这个值。
var QuotaForInviterRate = 0.0

// QuotaForInviterRateGlobal is the default overseas USD commission rate.
// Explicit 0 disables. Per-inviter overrides live in affiliate_rate_overrides.
var QuotaForInviterRateGlobal = 0.10

// QuotaForInviterRateEnterprise is the default enterprise CNY commission rate.
var QuotaForInviterRateEnterprise = 0.10

// RegisterDefaultGroup controls which user group newly registered accounts
// are placed into. Empty string falls back to the DB column default
// ("default"). Configurable from the admin console via the option API so
// operators can promote new users into a premium group (e.g. "gpt-vip")
// without a code change.
var RegisterDefaultGroup = ""
var ChannelDisableThreshold = 5.0
var AutomaticDisableChannelEnabled = false
var AutomaticEnableChannelEnabled = false
var ChannelBalanceAlertEnabled = false
var ChannelBalanceAlertEmails = ""
var ChannelBalanceAlertThreshold = 0.0
var ChannelBalanceAlertIntervalMinutes = 60
var ChannelBalanceAlertSuppressSeconds = 86400
var ChannelBalanceAlertAllowedIntervalMinutes = []int{5, 10, 15, 30, 60, 180, 360}
const DefaultQuotaRemindThresholdUnits = 20
const DefaultQuotaRemindThreshold = DefaultQuotaRemindThresholdUnits * 500000
const LegacyQuotaRemindThreshold = 1000

var QuotaRemindThreshold = DefaultQuotaRemindThreshold

func DefaultQuotaRemindThresholdFromUnit() int {
	unit := QuotaPerUnit
	if !(unit > 0) {
		unit = 500000
	}
	return int(math.Round(DefaultQuotaRemindThresholdUnits * unit))
}

func EffectiveDefaultQuotaRemindThreshold() int {
	threshold := QuotaRemindThreshold
	if threshold <= 0 || threshold == LegacyQuotaRemindThreshold {
		return DefaultQuotaRemindThresholdFromUnit()
	}
	if QuotaPerUnit > 0 && QuotaPerUnit != 500000 && threshold == DefaultQuotaRemindThreshold {
		return DefaultQuotaRemindThresholdFromUnit()
	}
	return threshold
}
var PreConsumedQuota = 500

var RetryTimes = 0

// SameChannelRetryTimes caps bounded retries on the same channel when a model
// has only one available channel and encounters a transient pre-output failure.
// Multi-channel pools still fail over to backup channels first.
var SameChannelRetryTimes = GetEnvOrDefault("SAME_CHANNEL_RETRY_TIMES", 3)

//var RootUserEmail = ""

var IsMasterNode bool

var channelBalanceAlertConfigMutex sync.RWMutex

func GetChannelBalanceAlertConfigSnapshot() (enabled bool, emails string, threshold float64, intervalMinutes int, suppressSeconds int) {
	channelBalanceAlertConfigMutex.RLock()
	defer channelBalanceAlertConfigMutex.RUnlock()
	return ChannelBalanceAlertEnabled, ChannelBalanceAlertEmails, ChannelBalanceAlertThreshold, ChannelBalanceAlertIntervalMinutes, ChannelBalanceAlertSuppressSeconds
}

func SetChannelBalanceAlertEnabled(value bool) {
	channelBalanceAlertConfigMutex.Lock()
	defer channelBalanceAlertConfigMutex.Unlock()
	ChannelBalanceAlertEnabled = value
}

func SetChannelBalanceAlertEmails(value string) {
	channelBalanceAlertConfigMutex.Lock()
	defer channelBalanceAlertConfigMutex.Unlock()
	ChannelBalanceAlertEmails = value
}

func SetChannelBalanceAlertThreshold(value float64) {
	channelBalanceAlertConfigMutex.Lock()
	defer channelBalanceAlertConfigMutex.Unlock()
	ChannelBalanceAlertThreshold = value
}

func SetChannelBalanceAlertIntervalMinutes(value int) {
	channelBalanceAlertConfigMutex.Lock()
	defer channelBalanceAlertConfigMutex.Unlock()
	ChannelBalanceAlertIntervalMinutes = value
}

func SetChannelBalanceAlertSuppressSeconds(value int) {
	channelBalanceAlertConfigMutex.Lock()
	defer channelBalanceAlertConfigMutex.Unlock()
	ChannelBalanceAlertSuppressSeconds = value
}

func IsChannelBalanceAlertIntervalAllowed(minutes int) bool {
	for _, allowed := range ChannelBalanceAlertAllowedIntervalMinutes {
		if minutes == allowed {
			return true
		}
	}
	return false
}

var requestInterval int
var RequestInterval time.Duration

var SyncFrequency int // unit is second

var BatchUpdateEnabled = false
var BatchUpdateInterval int

var RelayTimeout int // unit is second

var RelayMaxIdleConns int
var RelayMaxIdleConnsPerHost int

var GeminiSafetySetting string

// https://docs.cohere.com/docs/safety-modes Type; NONE/CONTEXTUAL/STRICT
var CohereSafetySetting string

const (
	RequestIdKey = "X-Oneapi-Request-Id"
)

const (
	RoleGuestUser    = 0
	RoleCommonUser   = 1
	RoleAdvancedUser = 2
	RoleAdminUser    = 10
	RoleRootUser     = 100
)

func IsValidateRole(role int) bool {
	return role == RoleGuestUser || role == RoleCommonUser || role == RoleAdvancedUser || role == RoleAdminUser || role == RoleRootUser
}

var (
	FileUploadPermission    = RoleGuestUser
	FileDownloadPermission  = RoleGuestUser
	ImageUploadPermission   = RoleGuestUser
	ImageDownloadPermission = RoleGuestUser
)

// All duration's unit is seconds
// Shouldn't larger then RateLimitKeyExpirationDuration
var (
	GlobalApiRateLimitEnable   bool
	GlobalApiRateLimitNum      int
	GlobalApiRateLimitDuration int64

	AnalyticsRateLimitEnable         = true
	AnalyticsRateLimitNum            = 60
	AnalyticsRateLimitDuration int64 = 60

	GlobalWebRateLimitEnable   bool
	GlobalWebRateLimitNum      int
	GlobalWebRateLimitDuration int64

	CriticalRateLimitEnable   bool
	CriticalRateLimitNum            = 20
	CriticalRateLimitDuration int64 = 20 * 60

	UploadRateLimitNum            = 10
	UploadRateLimitDuration int64 = 60

	DownloadRateLimitNum            = 10
	DownloadRateLimitDuration int64 = 60

	// Per-user search rate limit (applies after authentication, keyed by user ID)
	SearchRateLimitEnable         = true
	SearchRateLimitNum            = 10
	SearchRateLimitDuration int64 = 60

	RegisterRateLimitEnable         = true
	RegisterRateLimitNum            = 3
	RegisterRateLimitDuration int64 = 60 * 60
)

var RateLimitKeyExpirationDuration = 20 * time.Minute

const (
	UserStatusEnabled  = 1 // don't use 0, 0 is the default value!
	UserStatusDisabled = 2 // also don't use 0
)

const (
	TokenStatusEnabled   = 1 // don't use 0, 0 is the default value!
	TokenStatusDisabled  = 2 // also don't use 0
	TokenStatusExpired   = 3
	TokenStatusExhausted = 4
)

const (
	RedemptionCodeStatusEnabled  = 1 // don't use 0, 0 is the default value!
	RedemptionCodeStatusDisabled = 2 // also don't use 0
	RedemptionCodeStatusUsed     = 3 // also don't use 0
)

const (
	ChannelStatusUnknown          = 0
	ChannelStatusEnabled          = 1 // don't use 0, 0 is the default value!
	ChannelStatusManuallyDisabled = 2 // also don't use 0
	ChannelStatusAutoDisabled     = 3
)

const (
	TopUpStatusPending = "pending"
	TopUpStatusSuccess = "success"
	TopUpStatusFailed  = "failed"
	TopUpStatusExpired = "expired"
)
