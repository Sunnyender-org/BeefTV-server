package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Preserve the synchronous API's existing funding selection while joining the
// debit to the durable task transaction. Video's single-source policy is unchanged.
func reserveImageFundingWithDB(tx *gorm.DB, task *Task, preference, order string, policy ImageFundingPolicy) error {
	if task.Quota < 0 {
		return errors.New("invalid image reservation")
	}
	if normalizeWalletMarket(task.PrivateData.WalletMarket) != WalletMarketDomestic || task.Quota == 0 || (!policy.Pooled && !policy.Composite) {
		return reserveTaskFundingWithDB(tx, task, preference, order, true)
	}
	task.PrivateData.WalletMarket = WalletMarketDomestic
	task.PrivateData.OriginalReservedQuota = int64(task.Quota)
	if policy.Pooled {
		reservation, err := ReserveBillingReservationWithDB(tx, BillingReservationRequest{RequestId: task.TaskID, UserId: task.UserId, ModelName: task.Properties.OriginModelName, GroupName: task.Group, Preference: preference, ConsumeOrder: order, Amount: int64(task.Quota)})
		if err != nil {
			return err
		}
		task.PrivateData.BillingReservationRequestID = reservation.RequestId
		task.PrivateData.BillingSource = reservation.FundingSource
		task.PrivateData.SubscriptionPreConsumed = reservation.SubscriptionReserved
		task.PrivateData.WalletPreConsumed = reservation.WalletReserved
	} else {
		result, err := preConsumeUserSubscriptionWithDB(tx, task.TaskID, task.UserId, task.Properties.OriginModelName, int64(task.Quota), true, order)
		if err != nil {
			return err
		}
		wallet := int64(task.Quota) - result.PreConsumed
		if wallet > 0 {
			if err := DecreaseUserQuotaStrictForMarketWithDB(tx, task.UserId, WalletMarketDomestic, int(wallet)); err != nil {
				return err
			}
		}
		task.PrivateData.SubscriptionId = result.UserSubscriptionId
		task.PrivateData.SubscriptionPreConsumed = result.PreConsumed
		task.PrivateData.SubscriptionPeriodEpoch = common.GetPointer(result.PeriodEpoch)
		task.PrivateData.WalletPreConsumed = wallet
		task.PrivateData.BillingSource = billingFundingSource(result.PreConsumed, wallet)
		task.PrivateData.ImageCompositeFunding = result.UserSubscriptionId > 0 && result.PreConsumed > 0
	}
	return DecreaseVideoTokenQuotaWithDB(tx, task.PrivateData.TokenId, task.UserId, WalletMarketDomestic, task.Quota)
}

func adjustImageFundingWithDB(tx *gorm.DB, task *Task, actual int, refund bool) (int64, *SubscriptionSettlementSnapshot, error) {
	previousShortfall := task.PrivateData.BillingShortfallQuota
	task.PrivateData.BillingShortfallQuota = 0
	if id := task.PrivateData.BillingReservationRequestID; id != "" {
		var original BillingReservation
		if err := tx.Where("request_id = ? AND user_id = ?", id, task.UserId).First(&original).Error; err != nil {
			return 0, nil, err
		}
		if id != task.TaskID || original.ReservedAmount != task.PrivateData.OriginalReservedQuota {
			return 0, nil, errors.New("image funding reservation mismatch")
		}
		var err error
		var settled *BillingReservation
		if refund {
			_, _, err = RefundBillingReservationWithDB(tx, id)
			return -max(int64(0), int64(task.Quota)-previousShortfall), nil, err
		}
		settled, _, err = SettleBillingReservationWithDB(tx, id, int64(actual))
		if err != nil {
			return int64(actual - task.Quota), nil, err
		}
		var subSnapshot *SubscriptionSettlementSnapshot
		appliedDelta := int64(actual - task.Quota)
		if settled != nil {
			if settled.FundingSource != "" {
				task.PrivateData.BillingSource = settled.FundingSource
			}
			if settled.ShortfallAmount > 0 {
				task.PrivateData.BillingShortfallQuota = settled.ShortfallAmount
				appliedDelta -= settled.ShortfallAmount
			}
			if settled.SubscriptionSettled > 0 {
				subSnapshot = ActiveSubscriptionsAlertSnapshotWithDB(tx, task.UserId, settled.SubscriptionSettled)
			}
		}
		return appliedDelta, subSnapshot, nil
	}
	// The legacy monthly-card split refunds the wallet overflow first, then
	// the original subscription period; overruns above the pre-consumed
	// reservation consume remaining same-period subscription headroom first
	// and settle any residual against the domestic wallet without claiming
	// new subscription periods.
	beforeSub := min(int64(task.Quota), task.PrivateData.SubscriptionPreConsumed)
	beforeWallet := int64(task.Quota) - beforeSub
	if !refund && actual > task.Quota {
		overrun := int64(actual - task.Quota)
		var subDelta int64
		var subSnapshot *SubscriptionSettlementSnapshot
		if task.PrivateData.SubscriptionId > 0 {
			var err error
			subDelta, subSnapshot, err = adjustTaskSubscriptionSnapshotWithDB(tx, task, beforeSub, int(overrun), int(beforeSub+overrun), false)
			if err != nil {
				return 0, nil, err
			}
		}
		// Composite policy covers any subscription headroom shortfall from the
		// domestic wallet instead of leaving an unfunded shortfall.
		task.PrivateData.BillingShortfallQuota = 0
		walletDelta := overrun - subDelta
		if walletDelta > 0 {
			if err := DecreaseUserQuotaForMarketWithDB(tx, task.UserId, WalletMarketDomestic, int(walletDelta)); err != nil {
				return 0, nil, err
			}
		}
		afterSub := beforeSub + subDelta
		afterWallet := beforeWallet + walletDelta
		task.PrivateData.SubscriptionPreConsumed = afterSub
		task.PrivateData.WalletPreConsumed = afterWallet
		task.PrivateData.BillingSource = billingFundingSource(afterSub, afterWallet)
		return subDelta + walletDelta, subSnapshot, nil
	}
	afterSub := min(int64(actual), beforeSub)
	walletDelta := (int64(actual) - afterSub) - beforeWallet
	if walletDelta < 0 {
		if err := IncreaseUserQuotaForMarketWithDB(tx, task.UserId, WalletMarketDomestic, int(-walletDelta)); err != nil {
			return 0, nil, err
		}
	} else if walletDelta > 0 {
		if err := DecreaseUserQuotaForMarketWithDB(tx, task.UserId, WalletMarketDomestic, int(walletDelta)); err != nil {
			return 0, nil, err
		}
	}
	if task.PrivateData.SubscriptionId <= 0 || beforeSub <= 0 {
		return walletDelta, nil, nil
	}
	subDelta, subSnapshot, err := adjustTaskSubscriptionSnapshotWithDB(tx, task, beforeSub, int(afterSub-beforeSub), int(afterSub), refund)
	return subDelta + walletDelta, subSnapshot, err
}
