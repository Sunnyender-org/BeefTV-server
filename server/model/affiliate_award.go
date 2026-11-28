package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AffiliateOrderFreeze locks the effective inviter and rate when a
// global/enterprise order is created. Later rate edits do not change it.
type AffiliateOrderFreeze struct {
	Id                   int     `json:"id"`
	TopUpID              int     `json:"top_up_id" gorm:"uniqueIndex;not null"`
	PaymentTransactionID int     `json:"payment_transaction_id" gorm:"index"`
	Market               string  `json:"market" gorm:"type:varchar(16);not null;index"`
	InviteeUserID        int     `json:"invitee_user_id" gorm:"not null;index"`
	InviterUserID        int     `json:"inviter_user_id" gorm:"index"`
	Rate                 float64 `json:"rate"`
	RateSource           string  `json:"rate_source" gorm:"type:varchar(32);not null;default:''"`
	Currency             string  `json:"currency" gorm:"type:varchar(16)"`
	AwardedQuota         int64   `json:"awarded_quota" gorm:"not null;default:0"`
	ReversedQuota        int64   `json:"reversed_quota" gorm:"not null;default:0"`
	AwardedAt            int64   `json:"awarded_at" gorm:"bigint"`
	CreatedAt            int64   `json:"created_at" gorm:"bigint;index"`
	UpdatedAt            int64   `json:"updated_at" gorm:"bigint"`
}

func (AffiliateOrderFreeze) TableName() string {
	return "affiliate_order_freezes"
}

type AffiliateAward struct {
	Id            int     `json:"id"`
	TopUpID       int     `json:"top_up_id" gorm:"uniqueIndex;not null"`
	UserID        int     `json:"user_id" gorm:"not null;index"`
	Market        string  `json:"market" gorm:"type:varchar(16);not null;index"`
	BaseQuota     int64   `json:"base_quota" gorm:"not null;default:0"`
	Rate          float64 `json:"rate"`
	Amount        int64   `json:"amount" gorm:"not null;default:0"`
	DebtOffset    int64   `json:"debt_offset" gorm:"not null;default:0"`
	CreditedQuota int64   `json:"credited_quota" gorm:"not null;default:0"`
	CreatedAt     int64   `json:"created_at" gorm:"bigint;index"`
}

func (AffiliateAward) TableName() string {
	return "affiliate_awards"
}

type AffiliateClawback struct {
	Id          int    `json:"id"`
	EventKey    string `json:"event_key" gorm:"type:varchar(160);uniqueIndex;not null"`
	TopUpID     int    `json:"top_up_id" gorm:"not null;index"`
	UserID      int    `json:"user_id" gorm:"index"`
	Market      string `json:"market" gorm:"type:varchar(16);not null;index"`
	RefundMinor int64  `json:"refund_minor" gorm:"not null;default:0"`
	Amount      int64  `json:"amount" gorm:"not null;default:0"`
	FromPending int64  `json:"from_pending" gorm:"not null;default:0"`
	ToDebt      int64  `json:"to_debt" gorm:"not null;default:0"`
	CreatedAt   int64  `json:"created_at" gorm:"bigint;index"`
}

func (AffiliateClawback) TableName() string {
	return "affiliate_clawbacks"
}

// AffiliateAwardWriteHook is invoked inside the award transaction after the
// freeze row is locked and before money is written. Tests use it to inject a
// failure and assert payment completion is all-or-none.
var AffiliateAwardWriteHook func() error

// AffiliateReverseWriteHook is invoked inside the refund clawback transaction
// after the freeze row is locked and before money is written.
var AffiliateReverseWriteHook func() error

func FreezeAffiliateForTopUp(topUp *TopUp) error {
	if topUp == nil || topUp.Id <= 0 {
		return errors.New("affiliate freeze requires a saved order")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		return freezeAffiliateForTopUpTx(tx, topUp, nil)
	})
}

func freezeAffiliateForTopUpTx(tx *gorm.DB, topUp *TopUp, payment *PaymentTransaction) error {
	if tx == nil || topUp == nil || topUp.Id <= 0 {
		return errors.New("affiliate freeze requires a saved order")
	}
	market := topUp.WalletMarket()
	if payment != nil && payment.Market != "" {
		market = NormalizeAffiliateMarket(payment.Market)
	}
	if !IsOverseasAffiliateMarket(market) {
		return nil
	}
	var existing AffiliateOrderFreeze
	err := tx.Where("top_up_id = ?", topUp.Id).First(&existing).Error
	if err == nil {
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	var invitee struct {
		InviterId int `gorm:"column:inviter_id"`
	}
	if err := tx.Model(&User{}).Where("id = ?", topUp.UserId).Select("inviter_id").Scan(&invitee).Error; err != nil {
		return err
	}

	now := common.GetTimestamp()
	freeze := &AffiliateOrderFreeze{
		TopUpID:       topUp.Id,
		Market:        market,
		InviteeUserID: topUp.UserId,
		InviterUserID: invitee.InviterId,
		RateSource:    affiliateRateSourceNone,
		Currency:      AffiliateCurrencyForMarket(market),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if payment != nil {
		freeze.PaymentTransactionID = payment.Id
	}
	if invitee.InviterId > 0 {
		resolved, resolveErr := ResolveAffiliateRateWithDB(tx, invitee.InviterId, market)
		if resolveErr != nil {
			return resolveErr
		}
		freeze.Rate = resolved.Rate
		freeze.RateSource = resolved.Source
	}
	createErr := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "top_up_id"}},
		DoNothing: true,
	}).Create(freeze).Error
	return createErr
}

func AwardFrozenAffiliateForTopUp(topUp *TopUp) error {
	if topUp == nil || topUp.Id <= 0 || !IsOverseasAffiliateMarket(topUp.WalletMarket()) {
		return nil
	}
	return awardFrozenAffiliateCommission(topUp.Id)
}

func AwardFrozenAffiliateForTopUpWithDB(tx *gorm.DB, topUp *TopUp) error {
	if tx == nil || topUp == nil || topUp.Id <= 0 || !IsOverseasAffiliateMarket(topUp.WalletMarket()) {
		return nil
	}
	return awardFrozenAffiliateCommissionWithDB(tx, topUp.Id)
}

func awardFrozenAffiliateCommission(topUpID int) error {
	if topUpID <= 0 {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		return awardFrozenAffiliateCommissionWithDB(tx, topUpID)
	})
}

func awardFrozenAffiliateCommissionWithDB(tx *gorm.DB, topUpID int) error {
	if tx == nil || topUpID <= 0 {
		return nil
	}
	var freeze AffiliateOrderFreeze
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("top_up_id = ?", topUpID).First(&freeze).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if freeze.AwardedAt > 0 {
		return nil
	}
	if AffiliateAwardWriteHook != nil {
		if hookErr := AffiliateAwardWriteHook(); hookErr != nil {
			return hookErr
		}
	}
	if !IsOverseasAffiliateMarket(freeze.Market) {
		now := common.GetTimestamp()
		return tx.Model(&freeze).Updates(map[string]interface{}{"awarded_at": now, "updated_at": now}).Error
	}

	var topUp TopUp
	if err := tx.Where("id = ?", topUpID).First(&topUp).Error; err != nil {
		return err
	}
	if topUp.Status != common.TopUpStatusSuccess {
		return nil
	}

	baseQuota, err := overseasAffiliateBaseQuota(tx, &freeze, &topUp)
	if err != nil {
		return err
	}
	reward := int64(0)
	if freeze.InviterUserID > 0 && freeze.Rate > 0 && baseQuota > 0 {
		reward = decimal.NewFromInt(baseQuota).Mul(decimal.NewFromFloat(freeze.Rate)).IntPart()
	}
	if reward > MaxSingleQuotaIncrease {
		common.SysLog(fmt.Sprintf("refused suspicious overseas aff reward: top_up=%d inviter=%d reward=%d",
			topUpID, freeze.InviterUserID, reward))
		reward = 0
	}

	now := common.GetTimestamp()
	award := &AffiliateAward{
		TopUpID:   topUpID,
		UserID:    freeze.InviterUserID,
		Market:    freeze.Market,
		BaseQuota: baseQuota,
		Rate:      freeze.Rate,
		Amount:    reward,
		CreatedAt: now,
	}
	createResult := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "top_up_id"}},
		DoNothing: true,
	}).Create(award)
	if createResult.Error != nil {
		return createResult.Error
	}
	if createResult.RowsAffected == 0 {
		return nil
	}

	var credited, debtOffset int64
	if reward > 0 && freeze.InviterUserID > 0 {
		credited, debtOffset, err = creditOverseasAffiliateWithDB(tx, freeze.InviterUserID, freeze.Market, reward)
		if err != nil {
			return err
		}
		if err := insertAffiliateLedgerWithDB(tx, AffiliateLedger{
			UserID:    freeze.InviterUserID,
			Market:    freeze.Market,
			Kind:      AffiliateLedgerKindAward,
			Amount:    reward,
			Content:   fmt.Sprintf("邀请用户 %d 充值获得返佣 %s（比例 %.2f%% [%s]）", freeze.InviteeUserID, logger.LogQuota(int(reward)), freeze.Rate*100, freeze.RateSource),
			TopUpID:   topUpID,
			RelatedID: award.Id,
			CreatedAt: now,
		}); err != nil {
			return err
		}
		if debtOffset > 0 {
			if err := insertAffiliateLedgerWithDB(tx, AffiliateLedger{
				UserID:    freeze.InviterUserID,
				Market:    freeze.Market,
				Kind:      AffiliateLedgerKindDebtOffset,
				Amount:    debtOffset,
				Content:   fmt.Sprintf("退款待抵 %s 已从本次返佣扣除", logger.LogQuota(int(debtOffset))),
				TopUpID:   topUpID,
				RelatedID: award.Id,
				CreatedAt: now,
			}); err != nil {
				return err
			}
		}
	}

	if err := tx.Model(award).Updates(map[string]interface{}{
		"debt_offset":    debtOffset,
		"credited_quota": credited,
	}).Error; err != nil {
		return err
	}
	return tx.Model(&AffiliateOrderFreeze{}).Where("id = ?", freeze.Id).Updates(map[string]interface{}{
		"awarded_quota": reward,
		"awarded_at":    now,
		"updated_at":    now,
	}).Error
}

func overseasAffiliateBaseQuota(tx *gorm.DB, freeze *AffiliateOrderFreeze, topUp *TopUp) (int64, error) {
	if freeze.PaymentTransactionID > 0 {
		var payment PaymentTransaction
		if err := tx.Select("id", "payment_amount_minor", "quota_granted", "market", "product_id").
			Where("id = ?", freeze.PaymentTransactionID).First(&payment).Error; err != nil {
			return 0, err
		}
		if payment.Market == WalletMarketEnterprise && payment.ProductID == EnterpriseCardCreditProductID {
			return payment.QuotaGranted, nil
		}
		return AffiliateQuotaFromPaidMinor(payment.PaymentAmountMinor), nil
	}
	if topUp.Money > 0 {
		return AffiliateQuotaFromMoney(topUp.Money), nil
	}
	return 0, nil
}

func reverseAffiliateForPaymentRefundTx(tx *gorm.DB, payment *PaymentTransaction, previousRefundMinor, newRefundMinor int64, eventKey string) error {
	if tx == nil || payment == nil || payment.TopUpID <= 0 {
		return nil
	}
	if !IsOverseasAffiliateMarket(payment.Market) {
		return nil
	}
	deltaMinor := newRefundMinor - previousRefundMinor
	if deltaMinor <= 0 {
		return nil
	}
	return reverseOverseasAffiliateTx(tx, payment.TopUpID, payment.PaymentAmountMinor, deltaMinor, newRefundMinor, eventKey)
}

func ReverseOverseasAffiliateRefund(topUpID int, originalPayMinor, deltaMinor, totalRefundMinor int64, eventKey string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		return reverseOverseasAffiliateTx(tx, topUpID, originalPayMinor, deltaMinor, totalRefundMinor, eventKey)
	})
}

func overseasAffiliateReversalQuota(awardedQuota, originalPayMinor, totalRefundMinor int64) int64 {
	if awardedQuota <= 0 || originalPayMinor <= 0 || totalRefundMinor <= 0 {
		return 0
	}
	if totalRefundMinor >= originalPayMinor {
		return awardedQuota
	}
	target := decimal.NewFromInt(awardedQuota).
		Mul(decimal.NewFromInt(totalRefundMinor)).
		Div(decimal.NewFromInt(originalPayMinor)).
		IntPart()
	if target > awardedQuota {
		return awardedQuota
	}
	if target < 0 {
		return 0
	}
	return target
}

func reverseOverseasAffiliateTx(tx *gorm.DB, topUpID int, originalPayMinor, deltaMinor, totalRefundMinor int64, eventKey string) error {
	if tx == nil || topUpID <= 0 || deltaMinor <= 0 {
		return nil
	}
	eventKey = strings.TrimSpace(eventKey)
	if eventKey == "" {
		eventKey = fmt.Sprintf("topup:%d:refund:%d", topUpID, totalRefundMinor)
	}
	var freeze AffiliateOrderFreeze
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("top_up_id = ?", topUpID).First(&freeze).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if freeze.AwardedQuota <= 0 || freeze.InviterUserID <= 0 {
		return nil
	}
	if originalPayMinor <= 0 {
		return nil
	}
	if AffiliateReverseWriteHook != nil {
		if hookErr := AffiliateReverseWriteHook(); hookErr != nil {
			return hookErr
		}
	}

	targetReversed := overseasAffiliateReversalQuota(freeze.AwardedQuota, originalPayMinor, totalRefundMinor)
	delta := targetReversed - freeze.ReversedQuota
	if delta <= 0 {
		return nil
	}

	now := common.GetTimestamp()
	clawback := &AffiliateClawback{
		EventKey:    eventKey,
		TopUpID:     topUpID,
		UserID:      freeze.InviterUserID,
		Market:      freeze.Market,
		RefundMinor: totalRefundMinor,
		Amount:      delta,
		CreatedAt:   now,
	}
	createResult := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "event_key"}},
		DoNothing: true,
	}).Create(clawback)
	if createResult.Error != nil {
		return createResult.Error
	}
	if createResult.RowsAffected == 0 {
		return nil
	}

	fromPending, toDebt, err := clawbackOverseasAffiliateWithDB(tx, freeze.InviterUserID, freeze.Market, delta)
	if err != nil {
		return err
	}
	if err := tx.Model(clawback).Updates(map[string]interface{}{
		"from_pending": fromPending,
		"to_debt":      toDebt,
	}).Error; err != nil {
		return err
	}
	if err := tx.Model(&AffiliateOrderFreeze{}).Where("id = ?", freeze.Id).Updates(map[string]interface{}{
		"reversed_quota": gorm.Expr("reversed_quota + ?", delta),
		"updated_at":     now,
	}).Error; err != nil {
		return err
	}
	content := fmt.Sprintf("订单退款扣回邀请返佣 %s", logger.LogQuota(int(delta)))
	if toDebt > 0 {
		content = fmt.Sprintf("订单退款扣回邀请返佣 %s，其中 %s 记为待抵",
			logger.LogQuota(int(delta)), logger.LogQuota(int(toDebt)))
	}
	return insertAffiliateLedgerWithDB(tx, AffiliateLedger{
		UserID:    freeze.InviterUserID,
		Market:    freeze.Market,
		Kind:      AffiliateLedgerKindRefund,
		Amount:    -delta,
		Content:   content,
		TopUpID:   topUpID,
		RelatedID: clawback.Id,
		CreatedAt: now,
	})
}
