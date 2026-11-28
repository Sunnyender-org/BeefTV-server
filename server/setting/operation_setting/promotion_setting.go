package operation_setting

import (
	"sort"

	"github.com/QuantumNous/new-api/setting/config"
)

// PromotionTier 消费返利单档
// Threshold / Cashback 单位均为内部 quota（QuotaPerUnit=500000 quota ≈ $1）
type PromotionTier struct {
	Threshold int64 `json:"threshold"` // 达到该消费基数即命中此档（含）
	Cashback  int64 `json:"cashback"`  // 命中此档后对应的累计返利额度
}

// PromotionSetting 消费返利活动配置
// 若配置了 start_at / end_at，则以整个活动窗口作为单一周期结算；否则回退为自然周（ISO 8601）。
// 返利采用"补差价累进"：用户本周期自费基数达到更高档，则补发 (该档返利 − 已发返利)。
// 自费基数 = max(旧基数, 本周期消费日志累计 − 本周期已发返利)，单调递增防止返利刷档。
type PromotionSetting struct {
	Enabled      bool            `json:"enabled"`        // 是否启用
	StartAt      int64           `json:"start_at"`       // 活动起始 Unix 秒，<=0 表示不限制
	EndAt        int64           `json:"end_at"`         // 活动截止 Unix 秒，<=0 表示永久
	Tiers        []PromotionTier `json:"tiers"`          // 阶梯列表，按 Threshold 升序
	ScanInterval int             `json:"scan_interval"`  // 结算扫描间隔（秒），默认 300
	BatchSize    int             `json:"batch_size"`     // 每轮处理用户数上限，默认 500
}

// 默认配置：Ender 首版促销
// - 满 20 USD 返 3 USD
// - 满 50 USD 返 10 USD
// - 满 100 USD 返 25 USD
// - 满 200 USD 返 50 USD
// 内部 quota：1 USD = 500000 quota（QuotaPerUnit）。
const promotionQuotaPerUnit int64 = 500000

var promotionSetting = PromotionSetting{
	Enabled: false,
	StartAt: 0,
	EndAt:   0,
	Tiers: []PromotionTier{
		{Threshold: 20 * promotionQuotaPerUnit, Cashback: 3 * promotionQuotaPerUnit},
		{Threshold: 50 * promotionQuotaPerUnit, Cashback: 10 * promotionQuotaPerUnit},
		{Threshold: 100 * promotionQuotaPerUnit, Cashback: 25 * promotionQuotaPerUnit},
		{Threshold: 200 * promotionQuotaPerUnit, Cashback: 50 * promotionQuotaPerUnit},
	},
	ScanInterval: 300,
	BatchSize:    500,
}

func init() {
	config.GlobalConfig.Register("promotion_setting", &promotionSetting)
}

// GetPromotionSetting 返回当前配置的指针（config manager 从数据库热更新此指针指向对象）
func GetPromotionSetting() *PromotionSetting {
	return &promotionSetting
}

// IsPromotionEnabled 当前是否启用返利
func IsPromotionEnabled() bool {
	return promotionSetting.Enabled
}

// SortedTiers 返回按阈值升序的阶梯拷贝
func (p *PromotionSetting) SortedTiers() []PromotionTier {
	if len(p.Tiers) == 0 {
		return nil
	}
	tiers := make([]PromotionTier, len(p.Tiers))
	copy(tiers, p.Tiers)
	sort.Slice(tiers, func(i, j int) bool {
		return tiers[i].Threshold < tiers[j].Threshold
	})
	return tiers
}

// InWindow 当前时间戳是否落在活动起止窗口内
func (p *PromotionSetting) InWindow(nowUnix int64) bool {
	if p.StartAt > 0 && nowUnix < p.StartAt {
		return false
	}
	if p.EndAt > 0 && nowUnix > p.EndAt {
		return false
	}
	return true
}

// ResolveScanInterval 返回实际使用的扫描间隔秒数（带下限 60s）
func (p *PromotionSetting) ResolveScanInterval() int {
	if p.ScanInterval < 60 {
		return 300
	}
	return p.ScanInterval
}

// ResolveBatchSize 返回实际使用的批次大小（带下限 50）
func (p *PromotionSetting) ResolveBatchSize() int {
	if p.BatchSize < 50 {
		return 500
	}
	return p.BatchSize
}
