package operation_setting

import (
	"strings"

	"github.com/QuantumNous/new-api/setting/config"
)

const (
	// DefaultArtifactStorageLimitBytes is the approved online workspace cap:
	// 100,000,000 bytes (100 MB decimal, matching the UI).
	DefaultArtifactStorageLimitBytes int64 = 100_000_000
	// LegacyDefaultArtifactStorageLimitBytes identifies the previous compiled default.
	LegacyDefaultArtifactStorageLimitBytes int64 = 1 << 30
)

type QuotaSetting struct {
	EnableFreeModelPreConsume bool `json:"enable_free_model_pre_consume"` // 是否对免费模型启用预消耗
	// ArtifactStorageLimitBytes can impose a stricter online storage cap; the
	// first release always limits new work to at most 100 MB per user.
	ArtifactStorageLimitBytes int64 `json:"artifact_storage_limit_bytes"`
	// EnableSubscriptionWalletFallback 开启后，subscription_first 计费偏好将启用"月卡 fallback"：
	// 每次请求先消耗订阅(月卡)当日剩余额度，缺口自动溢出到钱包余额。关闭时维持旧的二选一行为。
	EnableSubscriptionWalletFallback bool `json:"enable_subscription_wallet_fallback"`
	// EnableSubscriptionOverageAbsorbsSub 开启后，composite (月卡 fallback) 模式下 settle 阶段
	// 的实扣超出预扣部分 (delta>0) 会先尝试加到订阅(月卡)桶里 (capped at 当日 headroom + epoch
	// guard)，吃不下/跨日才落钱包。关闭时维持旧行为 (整笔 delta 走钱包)。
	// 修复用户投诉"我有月卡为啥还在扣钱包"——see docs/monthly-card-overage-sub-first-plan.md
	EnableSubscriptionOverageAbsorbsSub bool `json:"enable_subscription_overage_absorbs_sub"`
	// SubscriptionPoolMode controls the durable request-level multi-membership
	// reservation path: off / canary / on. Canary is limited to the explicit
	// user allowlist so schema and reconciliation can be observed before a
	// full rollout.
	SubscriptionPoolMode             string `json:"subscription_pool_mode"`
	SubscriptionPoolAllowlistUserIds []int  `json:"subscription_pool_allowlist_user_ids"`
}

// 默认配置
var quotaSetting = QuotaSetting{
	EnableFreeModelPreConsume:           true,
	ArtifactStorageLimitBytes:           DefaultArtifactStorageLimitBytes,
	EnableSubscriptionWalletFallback:    false,
	EnableSubscriptionOverageAbsorbsSub: true,
	SubscriptionPoolMode:                "off",
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("quota_setting", &quotaSetting)
}

func GetQuotaSetting() *QuotaSetting {
	return &quotaSetting
}

func IsSubscriptionPoolEnabledForUser(userId int) bool {
	switch strings.ToLower(strings.TrimSpace(quotaSetting.SubscriptionPoolMode)) {
	case "on":
		return true
	case "canary":
		for _, allowedUserId := range quotaSetting.SubscriptionPoolAllowlistUserIds {
			if allowedUserId == userId {
				return true
			}
		}
	}
	return false
}
