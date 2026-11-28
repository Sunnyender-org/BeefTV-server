package model

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const UsageReceiptProviderCursorTurn = "cursor-agent-v1-turn"

// UsageReceiptRefund records a refund to the FIRST request's funding buckets,
// not a negative settlement on whichever wallet/card a later HTTP request uses.
type UsageReceiptRefund struct {
	Amount       int64
	Wallet       int64
	Subscription int64
	Absorbed     int64
	Token        int64
}

func cursorTurnOriginalFundingWithDB(tx *gorm.DB, prior UsageBillingReceipt) (int64, int64, error) {
	var reservation BillingReservation
	if err := tx.Where("request_id = ?", prior.FundingRequestId).Limit(1).Find(&reservation).Error; err != nil {
		return 0, 0, err
	}
	if reservation.Id != 0 {
		if prior.FundingKind != "pooled" {
			return 0, 0, ErrUsageBillingReceiptConflict
		}
		if reservation.UserId != prior.UserId || reservation.ReservedAmount != prior.Quota || reservation.SubscriptionReserved+reservation.WalletReserved != prior.Quota {
			return 0, 0, ErrUsageBillingReceiptConflict
		}
		return reservation.WalletReserved, reservation.SubscriptionReserved, nil
	}
	if prior.FundingKind == "pooled" {
		return 0, 0, ErrUsageBillingReceiptConflict
	}
	var sub SubscriptionPreConsumeRecord
	if err := tx.Where("request_id = ?", prior.FundingRequestId).Limit(1).Find(&sub).Error; err != nil {
		return 0, 0, err
	}
	if sub.Id != 0 && (sub.UserId != prior.UserId || sub.PreConsumed < 0 || sub.PreConsumed > prior.Quota || sub.Status == "refunded") {
		return 0, 0, ErrUsageBillingReceiptConflict
	}
	if (prior.FundingKind == "subscription" || prior.FundingKind == "composite") && sub.Id == 0 {
		return 0, 0, ErrUsageBillingReceiptConflict
	}
	if prior.FundingKind == "wallet" && sub.Id != 0 {
		return 0, 0, ErrUsageBillingReceiptConflict
	}
	return prior.Quota - sub.PreConsumed, sub.PreConsumed, nil
}

// Called only after winning provisional -> final CAS, in that same transaction.
// Pooled/subscription charges must match the first reservation. A trusted
// wallet can instead have settled its provisional estimate after admission.
func refundCursorTurnProvisionalWithDB(tx *gorm.DB, prior UsageBillingReceipt, final int64) (UsageReceiptRefund, error) {
	out := UsageReceiptRefund{Amount: prior.Quota - final}
	if out.Amount <= 0 || prior.FundingRequestId == "" {
		return out, fmt.Errorf("invalid provisional refund")
	}
	var reservation BillingReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("request_id = ?", prior.FundingRequestId).Limit(1).Find(&reservation).Error; err != nil {
		return out, err
	}
	if reservation.Id != 0 {
		if prior.WalletMarket != WalletMarketDomestic || reservation.UserId != prior.UserId || reservation.ReservedAmount != prior.Quota {
			return out, ErrUsageBillingReceiptConflict
		}
		// A provisional estimate was settled at exactly its reserved amount.
		// Reprice it atomically through the existing allocation/refund engine.
		// No other request can see this transient state inside the transaction.
		if reservation.State == BillingReservationStateSettled && reservation.ActualAmount == prior.Quota {
			reopened := tx.Model(&BillingReservation{}).Where("id = ? AND state = ? AND actual_amount = ? AND version = ?", reservation.Id, BillingReservationStateSettled, prior.Quota, reservation.Version).Updates(map[string]any{"state": BillingReservationStateReserved, "version": gorm.Expr("version + 1")})
			if reopened.Error != nil {
				return out, reopened.Error
			}
			if reopened.RowsAffected != 1 {
				return out, ErrUsageBillingReceiptConflict
			}
		} else if reservation.State != BillingReservationStateReserved {
			return out, ErrUsageBillingReceiptConflict
		}
		settled, _, err := SettleBillingReservationWithDB(tx, prior.FundingRequestId, final)
		if err != nil {
			return out, err
		}
		out.Wallet = reservation.WalletReserved - settled.WalletSettled
		out.Subscription = reservation.SubscriptionReserved - settled.SubscriptionSettled
		for _, allocation := range settled.Allocations {
			out.Absorbed += allocation.AbsorbedAmount
		}
	} else {
		var sub SubscriptionPreConsumeRecord
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("request_id = ?", prior.FundingRequestId).Limit(1).Find(&sub).Error; err != nil {
			return out, err
		}
		subAmount := int64(0)
		if sub.Id != 0 {
			if sub.UserId != prior.UserId || prior.WalletMarket != WalletMarketDomestic || sub.PreConsumed > prior.Quota || sub.Status == "refunded" {
				return out, ErrUsageBillingReceiptConflict
			}
			subAmount = sub.PreConsumed
		}
		out.Wallet = minInt64(out.Amount, prior.Quota-subAmount)
		out.Subscription = out.Amount - out.Wallet
		if out.Wallet > 0 {
			if err := IncreaseUserQuotaForMarketWithDB(tx, prior.UserId, prior.WalletMarket, int(out.Wallet)); err != nil {
				return out, err
			}
		}
		if out.Subscription > 0 {
			var membership UserSubscription
			if err := forUpdateTx(tx).Where("id = ? AND user_id = ?", sub.UserSubscriptionId, prior.UserId).First(&membership).Error; err != nil {
				return out, err
			}
			if membership.ResetEpoch == sub.PeriodEpoch {
				res := tx.Model(&UserSubscription{}).Where("id = ? AND reset_epoch = ? AND amount_used >= ?", membership.Id, sub.PeriodEpoch, out.Subscription).Updates(map[string]any{"amount_used": gorm.Expr("amount_used - ?", out.Subscription), "updated_at": common.GetTimestamp()})
				if res.Error != nil {
					return out, res.Error
				}
				if res.RowsAffected != 1 {
					return out, ErrUsageBillingReceiptConflict
				}
				recordSubscriptionCreditDeltaBestEffortWithDB(tx, prior.UserId, makeSubCreditWatermarkEntry(membership, membership.AmountUsed-out.Subscription, out.Subscription, getDBTimestampTx(tx)))
			} else {
				out.Absorbed = out.Subscription
			}
			if err := tx.Model(&SubscriptionPreConsumeRecord{}).Where("id = ?", sub.Id).Updates(map[string]any{"settled_amount": subAmount - out.Subscription, "status": "settled", "updated_at": common.GetTimestamp()}).Error; err != nil {
				return out, err
			}
		}
	}
	if prior.TokenId > 0 && prior.FundingTokenQuota > 0 {
		tokenRefund := minInt64(out.Amount, prior.FundingTokenQuota)
		out.Token = tokenRefund
		res := tx.Model(&Token{}).Where("id = ? AND user_id = ?", prior.TokenId, prior.UserId).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota + ?", tokenRefund), "used_quota": gorm.Expr("used_quota - ?", tokenRefund), "accessed_time": common.GetTimestamp()})
		if res.Error != nil {
			return out, res.Error
		}
		if res.RowsAffected != 1 {
			return out, ErrUsageBillingReceiptConflict
		}
	}
	return out, nil
}
