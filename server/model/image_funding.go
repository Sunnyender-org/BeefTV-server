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
	}
	return DecreaseVideoTokenQuotaWithDB(tx, task.PrivateData.TokenId, task.UserId, WalletMarketDomestic, task.Quota)
}

func adjustImageFundingWithDB(tx *gorm.DB, task *Task, actual int, refund bool) (int64, *SubscriptionSettlementSnapshot, error) {
	if actual > task.Quota {
		return 0, nil, errors.New("image result exceeds reserved output price")
	}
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
			return int64(actual - task.Quota), nil, err
		}
		settled, _, err = SettleBillingReservationWithDB(tx, id, int64(actual))
		if err != nil {
			return int64(actual - task.Quota), nil, err
		}
		var subSnapshot *SubscriptionSettlementSnapshot
		if settled != nil {
			if settled.FundingSource != "" {
				task.PrivateData.BillingSource = settled.FundingSource
			}
			if settled.SubscriptionSettled > 0 {
				subSnapshot = ActiveSubscriptionsAlertSnapshotWithDB(tx, task.UserId, settled.SubscriptionSettled)
			}
		}
		return int64(actual - task.Quota), subSnapshot, nil
	}
	// The legacy monthly-card split refunds the wallet overflow first, then
	// the original subscription period. No new membership can absorb this work.
	beforeSub := min(int64(task.Quota), task.PrivateData.SubscriptionPreConsumed)
	afterSub := min(int64(actual), beforeSub)
	walletDelta := (int64(actual) - afterSub) - (int64(task.Quota) - beforeSub)
	if walletDelta < 0 {
		if err := IncreaseUserQuotaForMarketWithDB(tx, task.UserId, WalletMarketDomestic, int(-walletDelta)); err != nil {
			return 0, nil, err
		}
	}
	subDelta, subSnapshot, err := adjustTaskSubscriptionSnapshotWithDB(tx, task, beforeSub, int(afterSub-beforeSub), int(afterSub), refund)
	return subDelta + walletDelta, subSnapshot, err
}
