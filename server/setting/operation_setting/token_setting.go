package operation_setting

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/QuantumNous/new-api/setting/config"
)

const (
	MaxExternalAPIMaxConcurrentPerUser  = 10_000
	MaxExternalAPIRateLimitPerMinute    = 100_000
	MaxExternalAPIModelLimitEntries     = 500
	MaxExternalAPIModelLimitUserEntries = 200
	MaxExternalAPIModelNameLen          = 128
	ExternalAPIModelLimitsOptionKey     = "token_setting.external_api_model_limits"
)

// ExternalAPIModelLimit configures per-model external manual API key caps.
// A zero field means "no model-level override for this dimension" (fall back to
// user generic or global default). If both fields are zero the entry is omitted.
type ExternalAPIModelLimit struct {
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	RequestRPM    int `json:"request_rpm,omitempty"`
}

// TokenSetting 令牌与外部 API 调用全局配置
type TokenSetting struct {
	MaxUserTokens                   int                              `json:"max_user_tokens"`                      // 每用户最大令牌数量
	TestButtonVisibleToAllUsers     bool                             `json:"test_button_visible_to_all_users"`     // 令牌测试按钮是否对全部用户可见
	ExternalAPIDisabled             bool                             `json:"external_api_disabled"`                // 全站暂停外部 API Key 调用（不影响 BeefTV 客户端登录托管 Key 与网页体验）
	ManualTokenCreationDisabled     bool                             `json:"manual_token_creation_disabled"`       // 关闭网页端新建外部 API Key（不影响 BeefTV 客户端登录连接与已有 Key 管理）
	ExternalAPIMaxConcurrentPerUser int                              `json:"external_api_max_concurrent_per_user"` // 外部手动 API Key 单用户并发上限（0 = 不额外限制；不影响 BeefTV 客户端与网页体验）
	ExternalAPIImageIPMPerUser      int                              `json:"external_api_image_ipm_per_user"`      // 外部手动 API Key 单用户每分钟生图张数上限 IPM（0 = 不限；按实际张数 n 计数）
	ExternalAPIRequestRPMPerUser    int                              `json:"external_api_request_rpm_per_user"`    // 外部手动 API Key 单用户每分钟总请求次数上限 RPM（0 = 不限；覆盖视频/生图/对话等写提交，不限 GET 查结果）
	ExternalAPIModelLimits          map[string]ExternalAPIModelLimit `json:"external_api_model_limits"`            // 按模型配置的外部手动 API Key 并发与 RPM 独立上限
}

// 默认配置
var tokenSetting = TokenSetting{
	MaxUserTokens:                   1000,                               // 默认每用户最多 1000 个令牌
	TestButtonVisibleToAllUsers:     true,                               // 默认保持现有行为：全部用户可见
	ExternalAPIDisabled:             false,                              // 默认允许外部 API Key 调用
	ManualTokenCreationDisabled:     false,                              // 默认允许手动创建外部 API Key
	ExternalAPIMaxConcurrentPerUser: 0,                                  // 默认不额外限制外部 API Key 并发
	ExternalAPIImageIPMPerUser:      0,                                  // 默认不限制外部 API Key 生图 IPM
	ExternalAPIRequestRPMPerUser:    0,                                  // 默认不限制外部 API Key 总 RPM
	ExternalAPIModelLimits:          map[string]ExternalAPIModelLimit{}, // 默认无按模型独立限制
}

var tokenSettingSnapshot atomic.Pointer[TokenSetting]

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("token_setting", &tokenSetting)
	RefreshTokenSettingSnapshot()
}

// ValidateExternalAPIModelName validates and canonicalizes a model key for
// external API per-model limit maps.
func ValidateExternalAPIModelName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("model name must not be empty")
	}
	if len(trimmed) > MaxExternalAPIModelNameLen {
		return "", fmt.Errorf("model name exceeds %d characters: %q", MaxExternalAPIModelNameLen, trimmed)
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("model name must not contain whitespace or control characters: %q", trimmed)
		}
	}
	return strings.ToLower(trimmed), nil
}

// ValidateExternalAPIModelLimitValues checks bounds on a single model limit entry.
func ValidateExternalAPIModelLimitValues(modelName string, limit ExternalAPIModelLimit) error {
	if limit.MaxConcurrent < 0 || limit.MaxConcurrent > MaxExternalAPIMaxConcurrentPerUser {
		return fmt.Errorf("model %q max_concurrent must be an integer in [0, %d]: %d", modelName, MaxExternalAPIMaxConcurrentPerUser, limit.MaxConcurrent)
	}
	if limit.RequestRPM < 0 || limit.RequestRPM > MaxExternalAPIRateLimitPerMinute {
		return fmt.Errorf("model %q request_rpm must be an integer in [0, %d]: %d", modelName, MaxExternalAPIRateLimitPerMinute, limit.RequestRPM)
	}
	return nil
}

// ValidateAndNormalizeExternalAPIModelLimits validates every key/value pair,
// rejects duplicate case-folded keys, enforces maxEntries, and returns a fresh
// normalized map containing only entries with at least one positive cap.
func ValidateAndNormalizeExternalAPIModelLimits(raw map[string]ExternalAPIModelLimit, maxEntries int) (map[string]ExternalAPIModelLimit, error) {
	if maxEntries <= 0 {
		maxEntries = MaxExternalAPIModelLimitEntries
	}
	out := make(map[string]ExternalAPIModelLimit, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for key, val := range raw {
		normKey, err := ValidateExternalAPIModelName(key)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[normKey]; dup {
			return nil, fmt.Errorf("duplicate model key (case-insensitive): %q", normKey)
		}
		seen[normKey] = struct{}{}
		if err := ValidateExternalAPIModelLimitValues(normKey, val); err != nil {
			return nil, err
		}
		if val.MaxConcurrent > 0 || val.RequestRPM > 0 {
			out[normKey] = val
		}
	}
	if len(out) > maxEntries {
		return nil, fmt.Errorf("external API model limits exceed maximum of %d entries", maxEntries)
	}
	return out, nil
}

// ParseExternalAPIModelLimitsJSON strictly decodes a JSON object into a
// validated, normalized model limits map (rejecting null, arrays, trailing junk).
func ParseExternalAPIModelLimitsJSON(raw string) (map[string]ExternalAPIModelLimit, error) {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("external API model limits must be a JSON object")
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("external API model limits must be a JSON object")
	}
	var parsed map[string]ExternalAPIModelLimit
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("invalid external API model limits JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("invalid trailing content in external API model limits JSON")
	}
	if parsed == nil {
		return nil, fmt.Errorf("external API model limits must be a JSON object")
	}
	return ValidateAndNormalizeExternalAPIModelLimits(parsed, MaxExternalAPIModelLimitEntries)
}

// cloneNormalizedModelLimits produces a fresh immutable-ready copy for snapshot
// publication (silently clamping out-of-range legacy DB values so startup never fails).
func cloneNormalizedModelLimits(src map[string]ExternalAPIModelLimit) map[string]ExternalAPIModelLimit {
	out := make(map[string]ExternalAPIModelLimit, len(src))
	for key, val := range src {
		normKey, err := ValidateExternalAPIModelName(key)
		if err != nil {
			continue
		}
		mc := val.MaxConcurrent
		if mc < 0 {
			mc = 0
		} else if mc > MaxExternalAPIMaxConcurrentPerUser {
			mc = MaxExternalAPIMaxConcurrentPerUser
		}
		rpm := val.RequestRPM
		if rpm < 0 {
			rpm = 0
		} else if rpm > MaxExternalAPIRateLimitPerMinute {
			rpm = MaxExternalAPIRateLimitPerMinute
		}
		if mc > 0 || rpm > 0 {
			out[normKey] = ExternalAPIModelLimit{
				MaxConcurrent: mc,
				RequestRPM:    rpm,
			}
		}
	}
	return out
}

// RefreshTokenSettingSnapshot publishes an immutable copy of tokenSetting after
// option updates or database startup loads so hot request paths read lock-free.
func RefreshTokenSettingSnapshot() {
	snapshot := tokenSetting
	snapshot.ExternalAPIModelLimits = cloneNormalizedModelLimits(tokenSetting.ExternalAPIModelLimits)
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
		ExternalAPIModelLimits:      map[string]ExternalAPIModelLimit{},
	}
}

// GetExternalAPIModelLimits 返回按模型外部 API 限流配置的浅拷贝（安全可变）
func GetExternalAPIModelLimits() map[string]ExternalAPIModelLimit {
	snap := GetTokenSettingSnapshot()
	out := make(map[string]ExternalAPIModelLimit, len(snap.ExternalAPIModelLimits))
	for k, v := range snap.ExternalAPIModelLimits {
		out[k] = v
	}
	return out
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
