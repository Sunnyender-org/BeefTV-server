package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
)

// Beefclaw 每日限流黄金用例 (G3 计费相关, CLAUDE.md 要求至少 1-3 个).
// 强制 RedisEnabled=false 走 in-memory 路径 (单测无 Redis)。

// 前 BeefclawDailyLimit 次放行, 第 N+1 次拒绝。
func TestCheckAndIncrBeefclawDaily_InMemoryLimit(t *testing.T) {
	orig := common.RedisEnabled
	common.RedisEnabled = false
	defer func() { common.RedisEnabled = orig }()

	uid := 99990001 // 独特 id 避免跟其他 test 撞 in-memory limiter
	for i := 1; i <= BeefclawDailyLimit; i++ {
		allowed, _ := CheckAndIncrBeefclawDaily(uid)
		if !allowed {
			t.Fatalf("第 %d 次 (<=%d) 应放行, 实际被拒", i, BeefclawDailyLimit)
		}
	}
	allowed, _ := CheckAndIncrBeefclawDaily(uid)
	if allowed {
		t.Fatalf("第 %d 次 (超 %d 上限) 应拒绝, 实际放行",
			BeefclawDailyLimit+1, BeefclawDailyLimit)
	}
}

// 不同用户独立计数: A 用满不影响 B。
func TestCheckAndIncrBeefclawDaily_PerUserIsolation(t *testing.T) {
	orig := common.RedisEnabled
	common.RedisEnabled = false
	defer func() { common.RedisEnabled = orig }()

	uidA, uidB := 99990002, 99990003
	for i := 0; i < BeefclawDailyLimit; i++ {
		CheckAndIncrBeefclawDaily(uidA)
	}
	allowedA, _ := CheckAndIncrBeefclawDaily(uidA)
	if allowedA {
		t.Error("用户 A 已用满, 应拒绝")
	}
	allowedB, _ := CheckAndIncrBeefclawDaily(uidB)
	if !allowedB {
		t.Error("用户 B 独立计数, 不应受 A 影响, 应放行")
	}
}

// 配置 sanity: system 账户 id 与每日上限符合 owner 拍板值。
func TestBeefclawConfig(t *testing.T) {
	if BeefclawSystemUserID != 246 {
		t.Errorf("BeefclawSystemUserID 应为 246 (owner 配), 实际 %d",
			BeefclawSystemUserID)
	}
	if BeefclawDailyLimit != 30 {
		t.Errorf("BeefclawDailyLimit 应为 30 (owner 拍板), 实际 %d",
			BeefclawDailyLimit)
	}
}

// Codex BLOCK#2 回归: model 白名单只放行 BeefclawModel, 伪造 header 想用
// 高价 model 蹭 system 账户 246 必须被拒。
func TestIsBeefclawAllowedModel(t *testing.T) {
	if !IsBeefclawAllowedModel(BeefclawModel) {
		t.Errorf("BeefclawModel %q 应在白名单内", BeefclawModel)
	}
	for _, m := range []string{"gpt-5.4", "claude-opus-4", "gpt-4o", "", "GPT-5.4-MINI"} {
		if IsBeefclawAllowedModel(m) {
			t.Errorf("model %q 不在白名单, 应被拒", m)
		}
	}
}
