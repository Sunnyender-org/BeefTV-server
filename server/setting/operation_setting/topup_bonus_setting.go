package operation_setting

import (
	"sort"

	"github.com/QuantumNous/new-api/setting/config"
)

// TopupBonusTier 充值赠送单档
//
// Threshold / Bonus 单位均为内部 quota（QuotaPerUnit=500000 quota ≈ $1）。
// 命中规则：充值的"主额度"（baseQuota）落在最高一个 Threshold 不大于 baseQuota
// 的档上即命中。例：threshold 100 USD 表示充满 100 USD 起触发，本档赠送
// Bonus quota；同时满足 200 USD 档则按 200 USD 档计（取最高命中档）。
type TopupBonusTier struct {
	Threshold int64 `json:"threshold"` // 达到该充值额度即命中此档（含）
	Bonus     int64 `json:"bonus"`     // 命中此档对应的赠送额度
}

// TopupBonusSetting 大额充值赠送活动配置
//
// 业务语义：用户充值 X 美元，命中阶梯后额外赠送 Y 美元到余额。和 PromotionSetting
// 不同：Promotion 是按"消费"补返利（消费基数累计达到阈值才触发，且只在活动周期内
// 有效，需要后台扫描器周期结算），Bonus 是按"充值"立即赠送（每次充值落账瞬间结算
// 一次，不依赖任何后台 worker，没有"周期"概念）。
type TopupBonusSetting struct {
	Enabled bool             `json:"enabled"`
	Tiers   []TopupBonusTier `json:"tiers"`
}

// 默认配置：充 100 送 10、充 200 送 30、充 500 送 100、充 1000 送 300
const topupBonusQuotaPerUnit int64 = 500000

func DefaultTopupBonusTiers() []TopupBonusTier {
	return []TopupBonusTier{
		{Threshold: 100 * topupBonusQuotaPerUnit, Bonus: 10 * topupBonusQuotaPerUnit},
		{Threshold: 200 * topupBonusQuotaPerUnit, Bonus: 30 * topupBonusQuotaPerUnit},
		{Threshold: 500 * topupBonusQuotaPerUnit, Bonus: 100 * topupBonusQuotaPerUnit},
		{Threshold: 1000 * topupBonusQuotaPerUnit, Bonus: 300 * topupBonusQuotaPerUnit},
	}
}

var topupBonusSetting = TopupBonusSetting{
	Enabled: false,
	Tiers:   DefaultTopupBonusTiers(),
}

func init() {
	config.GlobalConfig.Register("topup_bonus_setting", &topupBonusSetting)
}

func GetTopupBonusSetting() *TopupBonusSetting {
	return &topupBonusSetting
}

// IsTopupBonusEnabled 当前是否启用充值赠送
func IsTopupBonusEnabled() bool {
	return topupBonusSetting.Enabled
}

// SortedTiers 返回按阈值升序的阶梯拷贝（前端展示和命中逻辑都需要）。
// 防御性去重：如果出现两个相同阈值的档（理论上后端 validateTopupBonusTiersJSON
// 会在保存时拒绝，但旧库行 / 配置直插 / 未来变更可能绕过校验），保留 bonus
// 最大那个，避免 ComputeTopupBonus 行为依赖排序稳定性。
func (s *TopupBonusSetting) SortedTiers() []TopupBonusTier {
	if len(s.Tiers) == 0 {
		return nil
	}
	tiers := make([]TopupBonusTier, len(s.Tiers))
	copy(tiers, s.Tiers)
	sort.SliceStable(tiers, func(i, j int) bool {
		return tiers[i].Threshold < tiers[j].Threshold
	})
	// 同阈值合并：保留更大的 bonus
	deduped := tiers[:0]
	for _, t := range tiers {
		if n := len(deduped); n > 0 && deduped[n-1].Threshold == t.Threshold {
			if t.Bonus > deduped[n-1].Bonus {
				deduped[n-1] = t
			}
			continue
		}
		deduped = append(deduped, t)
	}
	return deduped
}

// ComputeTopupBonus 给定本次充值入账的主额度（quota 单位），返回应额外赠送的
// quota。未启用、无档位或低于最低档时返回 0。
//
// 命中策略：取最高一个 Threshold ≤ baseQuota 的档。例如档位
// [100→15, 200→40, 500→120]：
//   - baseQuota = 99 USD  → 0 USD（未达最低档）
//   - baseQuota = 100 USD → 15 USD
//   - baseQuota = 199 USD → 15 USD
//   - baseQuota = 200 USD → 40 USD
//   - baseQuota = 499 USD → 40 USD
//   - baseQuota = 500 USD → 120 USD
//   - baseQuota = 1000 USD→ 120 USD（封顶为最高档）
func ComputeTopupBonus(baseQuota int64) int64 {
	if !topupBonusSetting.Enabled {
		return 0
	}
	if baseQuota <= 0 {
		return 0
	}
	tiers := topupBonusSetting.SortedTiers()
	if len(tiers) == 0 {
		return 0
	}

	bonus := int64(0)
	for _, t := range tiers {
		if t.Threshold <= 0 {
			// 0 阈值表示"任何充值都送"，允许但跳过非正赠送
			if t.Bonus > 0 {
				bonus = t.Bonus
			}
			continue
		}
		if baseQuota >= t.Threshold {
			if t.Bonus > 0 {
				bonus = t.Bonus
			}
		} else {
			break
		}
	}
	return bonus
}
