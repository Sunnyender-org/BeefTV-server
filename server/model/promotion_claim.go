package model

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

// PromotionClaim 单用户单周期的消费返利累计记录
//
// 周期由活动配置的 start_at / end_at 决定；若未配置，则回退为自然周（ISO 8601）。
// ConsumedBase 是"自费消费基数"，定义为：
//
//	base = max(旧 base, 本周期所有消费日志累计 quota - 本周期已发放返利总额)
//
// 该值单调递增，保证升档后不会因后续使用返利产生的消费而退档，同时避免用返利额度刷档。
type PromotionClaim struct {
	Id            int    `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId        int    `json:"user_id" gorm:"not null;uniqueIndex:idx_promotion_user_period,priority:1"`
	PeriodKey     string `json:"period_key" gorm:"type:varchar(16);not null;uniqueIndex:idx_promotion_user_period,priority:2"`
	PeriodStart   int64  `json:"period_start" gorm:"bigint;index"`
	PeriodEnd     int64  `json:"period_end" gorm:"bigint"`
	ConsumedBase  int64  `json:"consumed_base" gorm:"not null;default:0"`
	GrantedQuota  int64  `json:"granted_quota" gorm:"not null;default:0"`
	LastTier      int    `json:"last_tier" gorm:"not null;default:-1"`
	LastSettledAt int64  `json:"last_settled_at" gorm:"bigint"`
	CreatedAt     int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt     int64  `json:"updated_at" gorm:"bigint"`
}

func (PromotionClaim) TableName() string {
	return "promotion_claims"
}

// CurrentPromotionPeriodKey 返回某时间戳所属周期的 key，以及起止 Unix 秒（闭区间）。
//
// 结算规则：
//   - 若活动配置了 start_at 和 end_at（均 > 0 且 end > start），整个活动窗口作为
//     单一周期，key 形如 "P-<start_unix>"，周期起止即 setting.StartAt / setting.EndAt。
//   - 否则回退为自然周（ISO 8601，本地时区周一 00:00 起算），key 形如 "2026-W17"。
func CurrentPromotionPeriodKey(ts time.Time) (key string, start, end int64) {
	setting := operation_setting.GetPromotionSetting()
	if setting != nil && setting.StartAt > 0 && setting.EndAt > setting.StartAt {
		key = fmt.Sprintf("P-%d", setting.StartAt)
		return key, setting.StartAt, setting.EndAt
	}

	loc := ts.Location()
	// weekday: Sunday=0, Monday=1 ... Saturday=6
	wd := int(ts.Weekday())
	if wd == 0 {
		wd = 7 // 把周日视为本周第 7 天
	}
	// 本周周一 00:00
	monday := time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, loc).
		AddDate(0, 0, -(wd - 1))
	nextMonday := monday.AddDate(0, 0, 7)
	isoYear, isoWeek := monday.ISOWeek()
	key = fmt.Sprintf("%d-W%02d", isoYear, isoWeek)
	return key, monday.Unix(), nextMonday.Unix() - 1
}

// GetOrCreatePromotionClaim 取用户当前周期的记录，不存在则插入。
func GetOrCreatePromotionClaim(userId int, periodKey string, periodStart, periodEnd int64) (*PromotionClaim, error) {
	claim := &PromotionClaim{}
	err := DB.Where("user_id = ? AND period_key = ?", userId, periodKey).First(claim).Error
	if err == nil {
		return claim, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	now := time.Now().Unix()
	claim = &PromotionClaim{
		UserId:       userId,
		PeriodKey:    periodKey,
		PeriodStart:  periodStart,
		PeriodEnd:    periodEnd,
		ConsumedBase: 0,
		GrantedQuota: 0,
		LastTier:     -1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := DB.Create(claim).Error; err != nil {
		// 并发插入场景下再读一次
		if readErr := DB.Where("user_id = ? AND period_key = ?", userId, periodKey).First(claim).Error; readErr == nil {
			return claim, nil
		}
		return nil, err
	}
	return claim, nil
}

// GetPromotionClaimsForUser 获取用户最近 N 条返利记录（按周期倒序）。
func GetPromotionClaimsForUser(userId, limit int) ([]PromotionClaim, error) {
	if limit <= 0 {
		limit = 12
	}
	var claims []PromotionClaim
	err := DB.Where("user_id = ?", userId).
		Order("period_start DESC").
		Limit(limit).
		Find(&claims).Error
	return claims, err
}

// SumUserConsumeSince 返回用户从 start（含）至 end（含）的消费日志 quota 之和。
// 用于结算时计算本周期消费总额。
func SumUserConsumeSince(userId int, start, end int64) (int64, error) {
	var total int64
	err := LOG_DB.Model(&Log{}).
		Where("user_id = ? AND type = ? AND created_at >= ? AND created_at <= ?",
			userId, LogTypeConsume, start, end).
		Select("COALESCE(SUM(quota), 0)").
		Scan(&total).Error
	return total, err
}

// ListActiveConsumerIds 返回在 [start, end] 区间内有消费日志、且可能未结算到最新档位的用户 ID 列表。
// 以 limit/offset 分页，避免一次把所有活跃用户捞回内存。
func ListActiveConsumerIds(start, end int64, limit, offset int) ([]int, error) {
	if limit <= 0 {
		limit = 500
	}
	var userIds []int
	err := LOG_DB.Model(&Log{}).
		Where("type = ? AND created_at >= ? AND created_at <= ?", LogTypeConsume, start, end).
		Distinct("user_id").
		Order("user_id").
		Limit(limit).
		Offset(offset).
		Pluck("user_id", &userIds).Error
	return userIds, err
}

// PickTier 返回在当前 base 下命中的最高档 index；未命中返回 -1。
// tiers 必须已按 Threshold 升序。
func PickTier(tiers []operation_setting.PromotionTier, base int64) int {
	hit := -1
	for i, t := range tiers {
		if base >= t.Threshold {
			hit = i
		} else {
			break
		}
	}
	return hit
}

// SettleUserPromotion 对指定用户进行一次结算。
//
// 流程：
//  1. 读取/创建 (user, period) 的 claim
//  2. 从日志聚合本周期消费总额 totalConsumed
//  3. candidateBase = totalConsumed - claim.GrantedQuota
//     newBase = max(claim.ConsumedBase, candidateBase)
//  4. newTier = PickTier(newBase)
//  5. 若 newTier > claim.LastTier：补发 delta = tiers[newTier].Cashback - claim.GrantedQuota
//
// 返回本次新发放的返利额度（0 表示未补发）。
// 注意：函数会同时写入 user.quota（事务保证）、records 一条 LogTypeSystem 的返利日志。
func SettleUserPromotion(userId int, periodKey string, periodStart, periodEnd int64, tiers []operation_setting.PromotionTier) (int64, error) {
	if len(tiers) == 0 {
		return 0, nil
	}
	// 保证升序
	sort.Slice(tiers, func(i, j int) bool { return tiers[i].Threshold < tiers[j].Threshold })

	claim, err := GetOrCreatePromotionClaim(userId, periodKey, periodStart, periodEnd)
	if err != nil {
		return 0, err
	}

	totalConsumed, err := SumUserConsumeSince(userId, periodStart, periodEnd)
	if err != nil {
		return 0, err
	}

	// 自费基数 = max(旧 base, 总消费 - 已发返利)，单调递增
	candidate := totalConsumed - claim.GrantedQuota
	if candidate < 0 {
		candidate = 0
	}
	newBase := claim.ConsumedBase
	if candidate > newBase {
		newBase = candidate
	}

	newTier := PickTier(tiers, newBase)
	grant := int64(0)
	if newTier > claim.LastTier {
		target := tiers[newTier].Cashback
		grant = target - claim.GrantedQuota
		if grant < 0 {
			grant = 0
		}
	}

	if grant == 0 && newBase == claim.ConsumedBase && newTier == claim.LastTier {
		// 无变化，跳过写
		return 0, nil
	}

	now := time.Now().Unix()
	updates := map[string]interface{}{
		"consumed_base":   newBase,
		"last_tier":       newTier,
		"last_settled_at": now,
		"updated_at":      now,
	}
	if grant > 0 {
		updates["granted_quota"] = claim.GrantedQuota + grant
	}

	if common.UsingSQLite {
		// SQLite 不支持嵌套事务，直接顺序写
		if err := DB.Model(&PromotionClaim{}).Where("id = ?", claim.Id).Updates(updates).Error; err != nil {
			return 0, err
		}
		if grant > 0 {
			if err := IncreaseUserQuota(userId, int(grant), true); err != nil {
				// 回滚 claim 更新
				rollback := map[string]interface{}{
					"consumed_base": claim.ConsumedBase,
					"last_tier":     claim.LastTier,
					"granted_quota": claim.GrantedQuota,
					"updated_at":    claim.UpdatedAt,
				}
				DB.Model(&PromotionClaim{}).Where("id = ?", claim.Id).Updates(rollback)
				return 0, err
			}
		}
	} else {
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&PromotionClaim{}).Where("id = ?", claim.Id).Updates(updates).Error; err != nil {
				return err
			}
			if grant > 0 {
				if err := tx.Model(&User{}).Where("id = ?", userId).
					Update("quota", gorm.Expr("quota + ?", grant)).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
		if grant > 0 {
			ResetWalletQuotaAlertIfRecovered(userId, WalletMarketDomestic)
			// 事务外异步刷缓存，和 checkin 行为一致
			go func() {
				_ = cacheIncrUserQuota(userId, grant)
			}()
		}
	}

	if grant > 0 {
		RecordActivityRewardNotice(userId, "消费返利已到账",
			fmt.Sprintf("消费返利活动：周期 %s 自费基数 %s 达到档位 %d，发放返利 %s",
				periodKey, formatQuota(newBase), newTier+1, formatQuota(grant)))
	}
	return grant, nil
}

// RollbackAllPromotionGrants 清零所有已发放的返利：从对应用户余额扣回已发额度，
// 并把 promotion_claims 的 granted_quota / last_tier / consumed_base 全部重置。
//
// 返回 (受影响用户数, 扣回总额, 错误)。
// 用于活动规则变更（例如从"自然周"切换到"整个活动窗口"）后，清空历史发放，
// 让所有用户从 0 开始按新规则重新累积。
//
// 注意：此操作无法回滚。调用方必须有 admin 权限并做二次确认。
// 若用户已经花掉部分返利，余额会被扣为负数 —— 这是刻意的诚实簿记，
// 让管理员知道还有多少返利实际已经流出系统。
func RollbackAllPromotionGrants() (affectedUsers int, revoked int64, err error) {
	var claims []PromotionClaim
	if err = DB.Where("granted_quota > 0").Find(&claims).Error; err != nil {
		return 0, 0, err
	}

	for _, claim := range claims {
		grant := claim.GrantedQuota
		if grant <= 0 {
			continue
		}
		// 扣回用户余额（允许走负；同步到 DB + 缓存）
		if err = DecreaseUserQuota(claim.UserId, int(grant), true); err != nil {
			return affectedUsers, revoked, fmt.Errorf("decrease user %d quota: %w", claim.UserId, err)
		}
		now := time.Now().Unix()
		if err = DB.Model(&PromotionClaim{}).Where("id = ?", claim.Id).Updates(map[string]interface{}{
			"granted_quota":   0,
			"last_tier":       -1,
			"consumed_base":   0,
			"last_settled_at": now,
			"updated_at":      now,
		}).Error; err != nil {
			// 扣款已完成但记录未更新 —— 返回错误让调用方知道需要人工核对
			return affectedUsers, revoked, fmt.Errorf("reset claim %d: %w", claim.Id, err)
		}
		RecordLog(claim.UserId, LogTypeSystem,
			fmt.Sprintf("消费返利活动：周期 %s 发放额度 %s 已被管理员回滚",
				claim.PeriodKey, formatQuota(grant)))
		affectedUsers++
		revoked += grant
	}
	return affectedUsers, revoked, nil
}

// PromotionTierStat 单档统计
type PromotionTierStat struct {
	Tier  int   `json:"tier"`  // 0-indexed，对应 SortedTiers 的 index
	Users int64 `json:"users"` // 当前停留在该档的用户数（last_tier == tier 且 granted_quota > 0）
	Quota int64 `json:"quota"` // 该档累计已发额度
}

// PromotionPeriodStat 单周期聚合
type PromotionPeriodStat struct {
	PeriodKey   string `json:"period_key"`
	PeriodStart int64  `json:"period_start"`
	PeriodEnd   int64  `json:"period_end"`
	Users       int64  `json:"users"` // 该周期获得返利的用户数
	Quota       int64  `json:"quota"` // 该周期累计发放
}

// PromotionStatsSummary 全局返利发放统计
type PromotionStatsSummary struct {
	TotalGrantedQuota int64                 `json:"total_granted_quota"` // 累计发放（所有周期）
	GrantedUsers      int64                 `json:"granted_users"`       // 实际拿到返利的用户数（distinct user_id, granted_quota > 0）
	ClaimRows         int64                 `json:"claim_rows"`          // promotion_claims 总行数
	ActiveUsers       int64                 `json:"active_users"`        // 进入过结算流程的 distinct 用户
	TierBreakdown     []PromotionTierStat   `json:"tier_breakdown"`
	PeriodBreakdown   []PromotionPeriodStat `json:"period_breakdown"`
}

// GetPromotionStatsSummary 聚合 promotion_claims 表，返回全局发放总览。
// 仅供 admin 使用，不区分用户。
func GetPromotionStatsSummary() (*PromotionStatsSummary, error) {
	out := &PromotionStatsSummary{
		TierBreakdown:   []PromotionTierStat{},
		PeriodBreakdown: []PromotionPeriodStat{},
	}

	// 总发放 / 总行数 / distinct 用户 / 实际获返利用户
	type agg struct {
		Total       int64
		Rows        int64
		ActiveUsers int64
		Granted     int64
	}
	var a agg
	if err := DB.Model(&PromotionClaim{}).
		Select("COALESCE(SUM(granted_quota),0) AS total, COUNT(*) AS rows, COUNT(DISTINCT user_id) AS active_users").
		Scan(&a).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&PromotionClaim{}).
		Where("granted_quota > 0").
		Distinct("user_id").
		Count(&a.Granted).Error; err != nil {
		return nil, err
	}
	out.TotalGrantedQuota = a.Total
	out.ClaimRows = a.Rows
	out.ActiveUsers = a.ActiveUsers
	out.GrantedUsers = a.Granted

	// 按 last_tier 分组（仅统计真正拿到返利的）
	var tierRows []struct {
		LastTier int
		Users    int64
		Quota    int64
	}
	if err := DB.Model(&PromotionClaim{}).
		Select("last_tier, COUNT(*) AS users, COALESCE(SUM(granted_quota),0) AS quota").
		Where("granted_quota > 0").
		Group("last_tier").
		Order("last_tier ASC").
		Scan(&tierRows).Error; err != nil {
		return nil, err
	}
	for _, r := range tierRows {
		out.TierBreakdown = append(out.TierBreakdown, PromotionTierStat{
			Tier:  r.LastTier,
			Users: r.Users,
			Quota: r.Quota,
		})
	}

	// 按周期聚合（最近 12 个有发放记录的周期）
	var periodRows []struct {
		PeriodKey   string
		PeriodStart int64
		PeriodEnd   int64
		Users       int64
		Quota       int64
	}
	if err := DB.Model(&PromotionClaim{}).
		Select("period_key, MIN(period_start) AS period_start, MAX(period_end) AS period_end, COUNT(*) AS users, COALESCE(SUM(granted_quota),0) AS quota").
		Where("granted_quota > 0").
		Group("period_key").
		Order("period_start DESC").
		Limit(12).
		Scan(&periodRows).Error; err != nil {
		return nil, err
	}
	for _, r := range periodRows {
		out.PeriodBreakdown = append(out.PeriodBreakdown, PromotionPeriodStat{
			PeriodKey:   r.PeriodKey,
			PeriodStart: r.PeriodStart,
			PeriodEnd:   r.PeriodEnd,
			Users:       r.Users,
			Quota:       r.Quota,
		})
	}

	return out, nil
}

// formatQuota 把 quota 转成带单位的人类可读字符串（仅日志用途）。
func formatQuota(quota int64) string {
	if common.QuotaPerUnit <= 0 {
		return fmt.Sprintf("%d quota", quota)
	}
	return fmt.Sprintf("%.4f USD", float64(quota)/common.QuotaPerUnit)
}
