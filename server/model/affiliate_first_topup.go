package model

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	FirstTopupReferralMinUnits             = 20
	FirstTopupReferralRewardUnits          = 5
	FirstTopupReferralDelaySeconds   int64 = 24 * 3600
	FirstTopupRewardStatusPending          = "pending"
	FirstTopupRewardStatusGranted          = "granted"
	FirstTopupRewardStatusCancelled        = "cancelled"
	AffiliateLedgerKindFirstTopup          = "first_topup_reward"
	defaultFirstTopupQuotaPerUnit    int64 = 500000
)

func firstTopupQuotaPerUnit() int64 {
	if common.QuotaPerUnit > 0 {
		return int64(common.QuotaPerUnit)
	}
	return defaultFirstTopupQuotaPerUnit
}

func FirstTopupReferralMinQuota() int64 {
	return FirstTopupReferralMinUnits * firstTopupQuotaPerUnit()
}

func FirstTopupReferralRewardQuota() int64 {
	return FirstTopupReferralRewardUnits * firstTopupQuotaPerUnit()
}

// AffiliateFirstTopupReward 记录「受邀注册并完成首笔充值（>= 20 元）后，
// 邀请人与被邀请人各得 5 元算力额度、次日（24h）系统确认后自动发放到账」的双边奖励。
type AffiliateFirstTopupReward struct {
	Id                 int    `json:"id"`
	InviteeUserID      int    `json:"invitee_user_id" gorm:"not null;uniqueIndex:ux_aff_first_topup_invitee"`
	InviterUserID      int    `json:"inviter_user_id" gorm:"not null;index"`
	Market             string `json:"market" gorm:"type:varchar(16);not null;index"`
	TopUpID            int    `json:"top_up_id" gorm:"not null;index"`
	TradeNo            string `json:"trade_no" gorm:"type:varchar(255);not null;index"`
	BaseQuota          int64  `json:"base_quota" gorm:"not null;default:0"`
	InviterRewardQuota int64  `json:"inviter_reward_quota" gorm:"not null;default:0"`
	InviteeRewardQuota int64  `json:"invitee_reward_quota" gorm:"not null;default:0"`
	Status             string `json:"status" gorm:"type:varchar(32);not null;index"`
	CancelReason       string `json:"cancel_reason" gorm:"type:varchar(255);not null;default:''"`
	EligibleAt         int64  `json:"eligible_at" gorm:"bigint;not null;index"`
	GrantedAt          int64  `json:"granted_at" gorm:"bigint"`
	CancelledAt        int64  `json:"cancelled_at" gorm:"bigint"`
	CancelledBy        int    `json:"cancelled_by" gorm:"index"`
	CreatedAt          int64  `json:"created_at" gorm:"bigint;index"`
	UpdatedAt          int64  `json:"updated_at" gorm:"bigint"`
}

func (AffiliateFirstTopupReward) TableName() string {
	return "affiliate_first_topup_rewards"
}

type FirstTopupReferralUserSummary struct {
	MinQuota     int64                      `json:"min_quota"`
	RewardQuota  int64                      `json:"reward_quota"`
	PendingQuota int64                      `json:"pending_quota"`
	GrantedQuota int64                      `json:"granted_quota"`
	PendingCount int64                      `json:"pending_count"`
	GrantedCount int64                      `json:"granted_count"`
	AsInvitee    *AffiliateFirstTopupReward `json:"as_invitee,omitempty"`
}

func hasAffiliateFirstTopupTable(db *gorm.DB) bool {
	return db != nil && db.Migrator().HasTable(&AffiliateFirstTopupReward{})
}

// RecordFirstTopupReferralReward 在用户充值成功落账后检查是否满足「受邀用户首笔充值 >= 20 元」，
// 若满足则写入一条状态为 pending、将在 24 小时后自动发放到账的双边奖励记录。
func RecordFirstTopupReferralReward(userId int, baseQuota int64, tradeNo string) *AffiliateFirstTopupReward {
	if !hasAffiliateFirstTopupTable(DB) {
		return nil
	}
	tradeNo = strings.TrimSpace(tradeNo)
	if userId <= 0 || tradeNo == "" || baseQuota < FirstTopupReferralMinQuota() {
		return nil
	}

	var topUp TopUp
	if err := DB.Where("trade_no = ?", tradeNo).First(&topUp).Error; err != nil {
		return nil
	}
	if topUp.Status != common.TopUpStatusSuccess || topUp.UserId != userId || topUp.IsSupplyPack() {
		return nil
	}
	market := normalizeWalletMarket(topUp.WalletMarket())
	if market != WalletMarketDomestic && market != WalletMarketEnterprise {
		return nil
	}

	var invitee User
	if err := DB.Select("id", "inviter_id", "status").Where("id = ?", userId).First(&invitee).Error; err != nil {
		return nil
	}
	if invitee.InviterId <= 0 || invitee.InviterId == invitee.Id || invitee.Status != common.UserStatusEnabled {
		return nil
	}

	var inviter User
	if err := DB.Select("id", "status").Where("id = ?", invitee.InviterId).First(&inviter).Error; err != nil {
		return nil
	}
	if inviter.Id <= 0 || inviter.Status != common.UserStatusEnabled {
		return nil
	}

	// 仅首笔有效成功充值可触发：忽略加油包/新客包及已发生退款或争议的历史订单。
	var priorTopUps []TopUp
	if err := DB.Where("user_id = ? AND status = ? AND id != ?", userId, common.TopUpStatusSuccess, topUp.Id).
		Find(&priorTopUps).Error; err != nil {
		return nil
	}
	for i := range priorTopUps {
		if priorTopUps[i].IsSupplyPack() {
			continue
		}
		if isTopUpRefundedOrDisputed(DB, priorTopUps[i].Id) {
			continue
		}
		return nil
	}

	now := common.GetTimestamp()
	if topUp.CompleteTime > 0 {
		now = topUp.CompleteTime
	}
	rewardQuota := FirstTopupReferralRewardQuota()
	record := &AffiliateFirstTopupReward{
		InviteeUserID:      invitee.Id,
		InviterUserID:      inviter.Id,
		Market:             market,
		TopUpID:            topUp.Id,
		TradeNo:            topUp.TradeNo,
		BaseQuota:          baseQuota,
		InviterRewardQuota: rewardQuota,
		InviteeRewardQuota: rewardQuota,
		Status:             FirstTopupRewardStatusPending,
		EligibleAt:         now + FirstTopupReferralDelaySeconds,
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	var existing AffiliateFirstTopupReward
	if err := DB.Where("invitee_user_id = ?", invitee.Id).First(&existing).Error; err == nil {
		if existing.Status != FirstTopupRewardStatusCancelled || existing.TopUpID == topUp.Id {
			return nil
		}
		upd := DB.Model(&AffiliateFirstTopupReward{}).
			Where("id = ? AND status = ?", existing.Id, FirstTopupRewardStatusCancelled).
			Updates(map[string]interface{}{
				"inviter_user_id":      inviter.Id,
				"market":               market,
				"top_up_id":            topUp.Id,
				"trade_no":             topUp.TradeNo,
				"base_quota":           baseQuota,
				"inviter_reward_quota": rewardQuota,
				"invitee_reward_quota": rewardQuota,
				"status":               FirstTopupRewardStatusPending,
				"cancel_reason":        "",
				"eligible_at":          now + FirstTopupReferralDelaySeconds,
				"granted_at":           0,
				"cancelled_at":         0,
				"cancelled_by":         0,
				"updated_at":           now,
			})
		if upd.Error != nil || upd.RowsAffected != 1 {
			return nil
		}
		record.Id = existing.Id
		return record
	}

	res := DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "invitee_user_id"}},
		DoNothing: true,
	}).Create(record)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil
	}
	return record
}

func isTopUpRefundedOrDisputed(db *gorm.DB, topUpID int) bool {
	if db == nil || topUpID <= 0 {
		return false
	}
	if db.Migrator().HasTable(&PaymentTransaction{}) {
		var payment PaymentTransaction
		if err := db.Select("id", "status", "risk_status", "refund_amount_minor").
			Where("top_up_id = ?", topUpID).
			First(&payment).Error; err == nil {
			if payment.RefundAmountMinor > 0 ||
				payment.Status == PaymentStatusRefunded ||
				payment.Status == PaymentStatusPartiallyRefunded ||
				strings.EqualFold(payment.RiskStatus, "disputed") {
				return true
			}
		}
	}
	if db.Migrator().HasTable(&AffiliateAdminRefundFact{}) {
		var refundCount int64
		if err := db.Model(&AffiliateAdminRefundFact{}).
			Where("top_up_id = ?", topUpID).
			Count(&refundCount).Error; err == nil && refundCount > 0 {
			return true
		}
	}
	return false
}

func CancelPendingFirstTopupRewardForOrderTx(tx *gorm.DB, topUpID int, reason string) error {
	if !hasAffiliateFirstTopupTable(tx) || topUpID <= 0 {
		return nil
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "order_refunded"
	}
	var rows []AffiliateFirstTopupReward
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("top_up_id = ? AND status IN ?", topUpID, []string{FirstTopupRewardStatusPending, FirstTopupRewardStatusGranted}).
		Find(&rows).Error; err != nil {
		return err
	}
	now := common.GetTimestamp()
	for i := range rows {
		if err := cancelOrClawbackFirstTopupRewardRowTx(tx, &rows[i], 0, reason, now); err != nil {
			return err
		}
	}
	return nil
}

func cancelOrClawbackFirstTopupRewardRowTx(tx *gorm.DB, row *AffiliateFirstTopupReward, adminID int, reason string, now int64) error {
	if row == nil || (row.Status != FirstTopupRewardStatusPending && row.Status != FirstTopupRewardStatusGranted) {
		return nil
	}
	prevStatus := row.Status
	updates := map[string]interface{}{
		"status":        FirstTopupRewardStatusCancelled,
		"cancel_reason": reason,
		"cancelled_at":  now,
		"updated_at":    now,
	}
	if adminID > 0 {
		updates["cancelled_by"] = adminID
	}
	res := tx.Model(&AffiliateFirstTopupReward{}).
		Where("id = ? AND status = ?", row.Id, prevStatus).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("奖励状态已变更，无法取消")
	}
	if prevStatus == FirstTopupRewardStatusGranted {
		market := normalizeWalletMarket(row.Market)
		if row.InviterRewardQuota > 0 {
			if err := DecreaseUserQuotaForMarketWithDB(tx, row.InviterUserID, market, int(row.InviterRewardQuota)); err != nil {
				return err
			}
		}
		if row.InviteeRewardQuota > 0 {
			if err := DecreaseUserQuotaForMarketWithDB(tx, row.InviteeUserID, market, int(row.InviteeRewardQuota)); err != nil {
				return err
			}
		}
		if IsOverseasAffiliateMarket(market) && tx.Migrator().HasTable(&AffiliateLedger{}) {
			if row.InviterRewardQuota > 0 {
				if err := insertAffiliateLedgerWithDB(tx, AffiliateLedger{
					UserID:    row.InviterUserID,
					Market:    market,
					Kind:      AffiliateLedgerKindRefund,
					Amount:    -row.InviterRewardQuota,
					Content:   fmt.Sprintf("订单退款扣回首充拉新奖励 -%s", logger.LogQuota(int(row.InviterRewardQuota))),
					TopUpID:   row.TopUpID,
					RelatedID: row.Id,
					CreatedAt: now,
				}); err != nil {
					return err
				}
			}
			if row.InviteeRewardQuota > 0 {
				if err := insertAffiliateLedgerWithDB(tx, AffiliateLedger{
					UserID:    row.InviteeUserID,
					Market:    market,
					Kind:      AffiliateLedgerKindRefund,
					Amount:    -row.InviteeRewardQuota,
					Content:   fmt.Sprintf("订单退款扣回受邀首充奖励 -%s", logger.LogQuota(int(row.InviteeRewardQuota))),
					TopUpID:   row.TopUpID,
					RelatedID: row.Id,
					CreatedAt: now,
				}); err != nil {
					return err
				}
			}
		}
	}
	row.Status = FirstTopupRewardStatusCancelled
	row.CancelReason = reason
	row.CancelledAt = now
	if adminID > 0 {
		row.CancelledBy = adminID
	}
	row.UpdatedAt = now
	return nil
}

func AdminCancelFirstTopupReferralReward(adminID int, rewardID int, reason string) (*AffiliateFirstTopupReward, error) {
	if !hasAffiliateFirstTopupTable(DB) {
		return nil, errors.New("首充邀请奖励表未初始化")
	}
	if adminID <= 0 || rewardID <= 0 {
		return nil, errors.New("参数无效")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "admin_cancelled"
	}
	var updated AffiliateFirstTopupReward
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", rewardID).
			First(&updated).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errors.New("奖励记录不存在")
			}
			return err
		}
		if updated.Status != FirstTopupRewardStatusPending && updated.Status != FirstTopupRewardStatusGranted {
			return fmt.Errorf("当前状态为 %s，无法取消", updated.Status)
		}
		now := common.GetTimestamp()
		return cancelOrClawbackFirstTopupRewardRowTx(tx, &updated, adminID, reason, now)
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func SettleDueFirstTopupReferralRewards(now int64) (int, error) {
	if !hasAffiliateFirstTopupTable(DB) {
		return 0, nil
	}
	if now <= 0 {
		now = common.GetTimestamp()
	}
	var ids []int
	if err := DB.Model(&AffiliateFirstTopupReward{}).
		Where("status = ? AND eligible_at <= ?", FirstTopupRewardStatusPending, now).
		Order("eligible_at asc, id asc").
		Limit(200).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	settled := 0
	for _, id := range ids {
		ok, err := settleSingleFirstTopupReferralReward(id, now)
		if err != nil {
			common.SysError(fmt.Sprintf("settle first topup referral reward %d failed: %v", id, err))
			continue
		}
		if ok {
			settled++
		}
	}
	return settled, nil
}

func SettleDueFirstTopupReferralRewardsForUser(userID int, now int64) (int, error) {
	if !hasAffiliateFirstTopupTable(DB) || userID <= 0 {
		return 0, nil
	}
	if now <= 0 {
		now = common.GetTimestamp()
	}
	var ids []int
	if err := DB.Model(&AffiliateFirstTopupReward{}).
		Where("status = ? AND eligible_at <= ? AND (inviter_user_id = ? OR invitee_user_id = ?)",
			FirstTopupRewardStatusPending, now, userID, userID).
		Order("eligible_at asc, id asc").
		Limit(50).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	settled := 0
	for _, id := range ids {
		ok, err := settleSingleFirstTopupReferralReward(id, now)
		if err != nil {
			common.SysError(fmt.Sprintf("settle first topup referral reward %d for user %d failed: %v", id, userID, err))
			continue
		}
		if ok {
			settled++
		}
	}
	return settled, nil
}

func settleSingleFirstTopupReferralReward(rewardID int, now int64) (bool, error) {
	var grantedRow *AffiliateFirstTopupReward
	err := DB.Transaction(func(tx *gorm.DB) error {
		var row AffiliateFirstTopupReward
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", rewardID).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if row.Status != FirstTopupRewardStatusPending || row.EligibleAt > now {
			return nil
		}

		cancelReason := verifyFirstTopupRewardEligibilityTx(tx, &row)
		if cancelReason != "" {
			return tx.Model(&AffiliateFirstTopupReward{}).
				Where("id = ? AND status = ?", row.Id, FirstTopupRewardStatusPending).
				Updates(map[string]interface{}{
					"status":        FirstTopupRewardStatusCancelled,
					"cancel_reason": cancelReason,
					"cancelled_at":  now,
					"updated_at":    now,
				}).Error
		}

		res := tx.Model(&AffiliateFirstTopupReward{}).
			Where("id = ? AND status = ? AND eligible_at <= ?", row.Id, FirstTopupRewardStatusPending, now).
			Updates(map[string]interface{}{
				"status":     FirstTopupRewardStatusGranted,
				"granted_at": now,
				"updated_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return nil
		}

		market := normalizeWalletMarket(row.Market)
		if row.InviterRewardQuota > 0 {
			if err := IncreaseUserQuotaForMarketWithDB(tx, row.InviterUserID, market, int(row.InviterRewardQuota)); err != nil {
				return err
			}
		}
		if row.InviteeRewardQuota > 0 {
			if err := IncreaseUserQuotaForMarketWithDB(tx, row.InviteeUserID, market, int(row.InviteeRewardQuota)); err != nil {
				return err
			}
		}

		if IsOverseasAffiliateMarket(market) && tx.Migrator().HasTable(&AffiliateLedger{}) {
			if row.InviterRewardQuota > 0 {
				if err := insertAffiliateLedgerWithDB(tx, AffiliateLedger{
					UserID:    row.InviterUserID,
					Market:    market,
					Kind:      AffiliateLedgerKindFirstTopup,
					Amount:    row.InviterRewardQuota,
					Content:   fmt.Sprintf("邀请好友 #%d 完成首笔充值，首充奖励 %s 已发放到钱包余额", row.InviteeUserID, logger.LogQuota(int(row.InviterRewardQuota))),
					TopUpID:   row.TopUpID,
					RelatedID: row.Id,
					CreatedAt: now,
				}); err != nil {
					return err
				}
			}
			if row.InviteeRewardQuota > 0 {
				if err := insertAffiliateLedgerWithDB(tx, AffiliateLedger{
					UserID:    row.InviteeUserID,
					Market:    market,
					Kind:      AffiliateLedgerKindFirstTopup,
					Amount:    row.InviteeRewardQuota,
					Content:   fmt.Sprintf("通过邀请链接注册并完成首笔充值，首充奖励 %s 已发放到钱包余额", logger.LogQuota(int(row.InviteeRewardQuota))),
					TopUpID:   row.TopUpID,
					RelatedID: row.Id,
					CreatedAt: now,
				}); err != nil {
					return err
				}
			}
		}

		row.Status = FirstTopupRewardStatusGranted
		row.GrantedAt = now
		row.UpdatedAt = now
		grantedRow = &row
		return nil
	})
	if err != nil || grantedRow == nil {
		return false, err
	}

	market := normalizeWalletMarket(grantedRow.Market)
	if grantedRow.InviterRewardQuota > 0 {
		ResetWalletQuotaAlertIfRecovered(grantedRow.InviterUserID, market)
	}
	if grantedRow.InviteeRewardQuota > 0 {
		ResetWalletQuotaAlertIfRecovered(grantedRow.InviteeUserID, market)
	}
	if market == WalletMarketDomestic {
		go func(inviterID, inviteeID int, inviterBonus, inviteeBonus int64) {
			if inviterBonus > 0 {
				_ = cacheIncrUserQuota(inviterID, inviterBonus)
			}
			if inviteeBonus > 0 {
				_ = cacheIncrUserQuota(inviteeID, inviteeBonus)
			}
		}(grantedRow.InviterUserID, grantedRow.InviteeUserID, grantedRow.InviterRewardQuota, grantedRow.InviteeRewardQuota)
	}

	if grantedRow.InviterRewardQuota > 0 {
		inviterContent := fmt.Sprintf("邀请用户 #%d 完成首笔充值赠送 %s", grantedRow.InviteeUserID, logger.LogQuota(int(grantedRow.InviterRewardQuota)))
		RecordActivityReward(ActivityRewardNotification{
			UserId:  grantedRow.InviterUserID,
			Title:   "邀请好友首充奖励已到账",
			Content: inviterContent,
			Market:  market,
		}, inviterContent)
	}
	if grantedRow.InviteeRewardQuota > 0 {
		inviteeContent := fmt.Sprintf("受邀注册（邀请用户 #%d）并完成首笔充值赠送 %s", grantedRow.InviterUserID, logger.LogQuota(int(grantedRow.InviteeRewardQuota)))
		RecordActivityReward(ActivityRewardNotification{
			UserId:  grantedRow.InviteeUserID,
			Title:   "受邀首充奖励已到账",
			Content: inviteeContent,
			Market:  market,
		}, inviteeContent)
	}
	return true, nil
}

func verifyFirstTopupRewardEligibilityTx(tx *gorm.DB, row *AffiliateFirstTopupReward) string {
	var topUp TopUp
	if err := tx.Select("id", "status").Where("id = ?", row.TopUpID).First(&topUp).Error; err != nil {
		return "order_not_found"
	}
	if topUp.Status != common.TopUpStatusSuccess {
		return "order_not_succeeded"
	}
	if isTopUpRefundedOrDisputed(tx, row.TopUpID) {
		return "order_refunded"
	}
	var inviter User
	if err := tx.Select("id", "status").Where("id = ?", row.InviterUserID).First(&inviter).Error; err != nil || inviter.Status != common.UserStatusEnabled {
		return "inviter_disabled"
	}
	var invitee User
	if err := tx.Select("id", "status").Where("id = ?", row.InviteeUserID).First(&invitee).Error; err != nil || invitee.Status != common.UserStatusEnabled {
		return "invitee_disabled"
	}
	return ""
}

func GetFirstTopupReferralSummary(userID int, market string) (FirstTopupReferralUserSummary, error) {
	summary := FirstTopupReferralUserSummary{
		MinQuota:    FirstTopupReferralMinQuota(),
		RewardQuota: FirstTopupReferralRewardQuota(),
	}
	if !hasAffiliateFirstTopupTable(DB) || userID <= 0 {
		return summary, nil
	}
	_, _ = SettleDueFirstTopupReferralRewardsForUser(userID, common.GetTimestamp())

	normalizedMarket := normalizeWalletMarket(market)
	var asInviter []AffiliateFirstTopupReward
	if err := DB.Where("inviter_user_id = ? AND market = ?", userID, normalizedMarket).Find(&asInviter).Error; err != nil {
		return summary, err
	}
	for _, item := range asInviter {
		switch item.Status {
		case FirstTopupRewardStatusPending:
			summary.PendingCount++
			summary.PendingQuota += item.InviterRewardQuota
		case FirstTopupRewardStatusGranted:
			summary.GrantedCount++
			summary.GrantedQuota += item.InviterRewardQuota
		}
	}

	var asInvitee AffiliateFirstTopupReward
	if err := DB.Where("invitee_user_id = ? AND market = ?", userID, normalizedMarket).First(&asInvitee).Error; err == nil {
		summary.AsInvitee = &asInvitee
		switch asInvitee.Status {
		case FirstTopupRewardStatusPending:
			summary.PendingQuota += asInvitee.InviteeRewardQuota
		case FirstTopupRewardStatusGranted:
			summary.GrantedQuota += asInvitee.InviteeRewardQuota
		}
	}
	return summary, nil
}

func GetFirstTopupRewardsByInviteeIDs(inviterID int, market string, inviteeIDs []int) (map[int]AffiliateFirstTopupReward, error) {
	result := make(map[int]AffiliateFirstTopupReward, len(inviteeIDs))
	if !hasAffiliateFirstTopupTable(DB) || len(inviteeIDs) == 0 {
		return result, nil
	}
	query := DB.Where("invitee_user_id IN ?", inviteeIDs)
	if inviterID > 0 {
		query = query.Where("inviter_user_id = ?", inviterID)
	}
	if strings.TrimSpace(market) != "" {
		query = query.Where("market = ?", normalizeWalletMarket(market))
	}
	var rows []AffiliateFirstTopupReward
	if err := query.Find(&rows).Error; err != nil {
		return result, err
	}
	for _, row := range rows {
		result[row.InviteeUserID] = row
	}
	return result, nil
}

func StartFirstTopupReferralSettlementWorker() {
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		_, _ = SettleDueFirstTopupReferralRewards(common.GetTimestamp())
		for range ticker.C {
			_, _ = SettleDueFirstTopupReferralRewards(common.GetTimestamp())
		}
	}()
}
