package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Beefclaw 客服 agent 免费化 (Phase 3, owner 2026-05-21)
//
// 设计: support 请求 (前端带 X-Beefclaw-Support: 1 header) 的扣费对象从真实
// 用户换成 system 账户, 真实用户只受每日条数限流。不动 relay 计费核心 —
// controller/playground.go 在 GetUserCache 前把 userId 替换成 system 账户即可。
//
// 限流降级原则 (Codex G3 review 修正): Redis 异常**不无脑放行** —— 免费化后
// 放行 = system 账户 246 无上限计费, Redis 一挂就是无界损失。改为降级到
// in-memory limiter, 仍受 BeefclawDailyLimit 约束 (单实例近似, 重启清零 =
// 略放宽但有界)。仍保转化漏斗友好: 不误拦正常用户, 只是把"无界放行"收成
// "有界放宽"。
const (
	// support 请求扣这个 system 账户钱包, 不碰真实用户额度。
	// owner 在 admin 后台建好该用户 (id=246) 并充值。
	// 设 0 = 免费功能禁用, 照旧扣真实用户钱包 (graceful fallback)。
	BeefclawSystemUserID = 246

	// 每个真实用户每日 Beefclaw 免费消息上限 (owner 2026-05-21 拍板 30)。
	BeefclawDailyLimit = 30

	// Beefclaw 请求后端硬锁的 group —— **不信任前端传的 group 字段**。
	// Codex review BLOCK fix: 防伪造 X-Beefclaw-Support header + group=
	// claude-vip 把高价 channel 计费转嫁到 system 账户 246。gpt-plus 含
	// gpt-5.4-mini, 价格可控。
	BeefclawGroup = "gpt-plus"

	// Beefclaw 请求后端硬锁的 model —— **不信任前端传的 model 字段**。
	// Codex review BLOCK#2 fix: 防伪造 X-Beefclaw-Support header 把
	// system 账户 246 当任意 model 的免费 playground。锁死 gpt-5.4-mini
	// (cheap mini, 跟正常 Beefclaw 用户消耗一致, 成本死封)。
	BeefclawModel = "gpt-5.4-mini"
)

// IsBeefclawAllowedModel 校验 Beefclaw 请求的 model 是否在白名单内。
// 当前只允许 BeefclawModel 单一值; 留函数形态便于将来扩白名单。
func IsBeefclawAllowedModel(model string) bool {
	return model == BeefclawModel
}

var (
	beefclawMemLimiter  common.InMemoryRateLimiter
	beefclawLimiterOnce sync.Once
)

func beefclawLimiter() *common.InMemoryRateLimiter {
	beefclawLimiterOnce.Do(func() {
		// 25h 覆盖跨天清理窗口
		beefclawMemLimiter.Init(25 * time.Hour)
	})
	return &beefclawMemLimiter
}

// CheckAndIncrBeefclawDaily 检查并递增真实用户当日 Beefclaw 用量。
//
// 返回 (allowed, used):
//   - allowed=false 表示已达 BeefclawDailyLimit, caller 应拒绝并提示用户
//   - used 是当前累计条数 (Redis 路径有真实值; in-memory 路径返 0)
//
// Redis 可用走 Redis (多实例安全 + 重启不丢); Redis 未配置或 INCR 报错都
// 降级到 in-memory 滑动窗口 —— **始终有 BeefclawDailyLimit 上限**, 不会
// 因基础设施异常而无上限放行 (免费化后无上限 = 系统账户 246 无界损失)。
func CheckAndIncrBeefclawDaily(userId int) (bool, int) {
	date := time.Now().Format("20060102")
	key := fmt.Sprintf("beefclaw:daily:%d:%s", userId, date)

	if common.RedisEnabled && common.RDB != nil {
		ctx := context.Background()
		cnt, err := common.RDB.Incr(ctx, key).Result()
		if err != nil {
			// Codex G3 BLOCK fix: Redis INCR 报错不再 return true 无脑放行,
			// 降级到 in-memory limiter (仍受 BeefclawDailyLimit 约束)。
			common.SysLog(
				"beefclaw daily limit: redis incr 失败, 降级 in-memory limiter: " +
					err.Error(),
			)
			allowed := beefclawLimiter().Request(key, BeefclawDailyLimit, 86400)
			return allowed, 0
		}
		// 首次创建 key → 设过期 (自然日近似, 25h 覆盖跨天)
		if cnt == 1 {
			if expErr := common.RDB.Expire(ctx, key, 25*time.Hour).Err(); expErr != nil {
				common.SysLog(
					"beefclaw daily limit: redis expire 失败 (不影响计数): " +
						expErr.Error(),
				)
			}
		}
		return int(cnt) <= BeefclawDailyLimit, int(cnt)
	}

	// 无 Redis: in-memory 滑动 24h 窗口 (单实例 prod 够用; 重启清零 = 放宽)
	allowed := beefclawLimiter().Request(key, BeefclawDailyLimit, 86400)
	return allowed, 0
}
