package operation_setting

import (
	"sync/atomic"

	"github.com/QuantumNous/new-api/setting/config"
)

const (
	MaxExternalAPIMaxConcurrentPerUser = 10_000
	MaxExternalAPIRateLimitPerMinute   = 100_000
)

// TokenSetting 令牌与外部 API 调用全局配置
type TokenSetting struct {
	MaxUserTokens                   int  `json:"max_user_tokens"`                     // 每用户最大令牌数量
	TestButtonVisibleToAllUsers     bool `json:"test_button_visible_to_all_users"`    // 令牌测试按钮是否对全部用户可见
	ExternalAPIDisabled             bool `json:"external_api_disabled"`               // 全站暂停外部 API Key 调用（不影响 BeefTV 客户端登录托管 Key 与网页体验）
	ManualTokenCreationDisabled     bool `json:"manual_token_creation_disabled"`      // 关闭网页端新建外部 API Key（不影响 BeefTV 客户端登录连接与已有 Key 管理）
	ExternalAPIMaxConcurrentPerUser int  `json:"external_api_max_concurrent_per_user"` // 外部手动 API Key 单用户并发上限（0 = 不额外限制；不影响 BeefTV 客户端与网页体验）
	ExternalAPIImageIPMPerUser      int  `json:"external_api_image_ipm_per_user"`      // 外部手动 API Key 单用户每分钟生图张数上限 IPM（0 = 不限；按实际张数 n 计数）
	ExternalAPIRequestRPMPerUser    int  `json:"external_api_request_rpm_per_user"`    // 外部手动 API Key 单用户每分钟总请求次数上限 RPM（0 = 不限；覆盖视频/生图/对话等写提交，不限 GET 查结果）
}

// 默认配置
var tokenSetting = TokenSetting{
	MaxUserTokens:                   1000,  // 默认每用户最多 1000 个令牌
	TestButtonVisibleToAllUsers:     true,  // 默认保持现有行为：全部用户可见
	ExternalAPIDisabled:             false, // 默认允许外部 API Key 调用
	ManualTokenCreationDisabled:     false, // 默认允许手动创建外部 API Key
	ExternalAPIMaxConcurrentPerUser: 0,     // 默认不额外限制外部 API Key 并发
	ExternalAPIImageIPMPerUser:      0,     // 默认不限制外部 API Key 生图 IPM
	ExternalAPIRequestRPMPerUser:    0,     // 默认不限制外部 API Key 总 RPM
}

var tokenSettingSnapshot atomic.Pointer[TokenSetting]

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("token_setting", &tokenSetting)
	RefreshTokenSettingSnapshot()
}

// RefreshTokenSettingSnapshot publishes an immutable copy of tokenSetting after
// option updates or database startup loads so hot request paths read lock-free.
func RefreshTokenSettingSnapshot() {
	snapshot := tokenSetting
	tokenSettingSnapshot.Store(&snapshot)
}

// GetTokenSetting 获取令牌配置（仅供配置反射与测试使用；请求热路径请使用 snapshot 访问器）
func GetTokenSetting() *TokenSetting {
	return &tokenSetting
}

// GetTokenSettingSnapshot 返回当前最新的并发安全令牌配置快照
func GetTokenSettingSnapshot() TokenSetting {
	if snapshot := tokenSettingSnapshot.Load(); snapshot != nil {
		return *snapshot
	}
	return TokenSetting{
		MaxUserTokens:               1000,
		TestButtonVisibleToAllUsers: true,
	}
}

// GetMaxUserTokens 获取每用户最大令牌数量
func GetMaxUserTokens() int {
	return GetTokenSettingSnapshot().MaxUserTokens
}

// IsTokenTestButtonVisibleToAllUsers 返回令牌测试按钮是否对全部用户可见
func IsTokenTestButtonVisibleToAllUsers() bool {
	return GetTokenSettingSnapshot().TestButtonVisibleToAllUsers
}

// IsExternalAPIDisabled 返回是否已全局暂停外部 API Key 调用
func IsExternalAPIDisabled() bool {
	return GetTokenSettingSnapshot().ExternalAPIDisabled
}

// IsManualTokenCreationDisabled 返回是否已关闭网页端新建外部 API Key 入口
func IsManualTokenCreationDisabled() bool {
	return GetTokenSettingSnapshot().ManualTokenCreationDisabled
}

// GetExternalAPIMaxConcurrentPerUser 返回外部手动 API Key 单用户并发上限（0 表示不额外限制）
func GetExternalAPIMaxConcurrentPerUser() int {
	v := GetTokenSettingSnapshot().ExternalAPIMaxConcurrentPerUser
	if v < 0 {
		return 0
	}
	if v > MaxExternalAPIMaxConcurrentPerUser {
		return MaxExternalAPIMaxConcurrentPerUser
	}
	return v
}

// GetExternalAPIImageIPMPerUser 返回外部手动 API Key 单用户每分钟生图张数上限 IPM（0 表示不限）
func GetExternalAPIImageIPMPerUser() int {
	v := GetTokenSettingSnapshot().ExternalAPIImageIPMPerUser
	if v < 0 {
		return 0
	}
	if v > MaxExternalAPIRateLimitPerMinute {
		return MaxExternalAPIRateLimitPerMinute
	}
	return v
}

// GetExternalAPIRequestRPMPerUser 返回外部手动 API Key 单用户每分钟写请求上限 RPM（0 表示不限）
func GetExternalAPIRequestRPMPerUser() int {
	v := GetTokenSettingSnapshot().ExternalAPIRequestRPMPerUser
	if v < 0 {
		return 0
	}
	if v > MaxExternalAPIRateLimitPerMinute {
		return MaxExternalAPIRateLimitPerMinute
	}
	return v
}
