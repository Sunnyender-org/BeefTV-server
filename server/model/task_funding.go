package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// reserveTaskFundingWithDB is the existing async single-source reservation.
// The caller must commit its durable Task and dispatch fence in this transaction.
func reserveTaskFundingWithDB(tx *gorm.DB, task *Task, preference, order string, apiToken bool) error {
	market := normalizeWalletMarket(task.PrivateData.WalletMarket)
	task.PrivateData.WalletMarket = market
	task.PrivateData.BillingSource = "wallet"
	quota := task.Quota
	if quota < 0 {
		return errors.New("invalid task reservation")
	}
	if task.PrivateData.OriginalReservedQuota <= 0 {
		task.PrivateData.OriginalReservedQuota = int64(quota)
	}
	if market == WalletMarketEnterprise && task.PrivateData.TeamID > 0 {
		// Strict team isolation: enterprise team requests spend ONLY the team pool
		// and NEVER fall back to the member's personal wallet.
		billingMonth, err := DecreaseTeamQuotaStrictWithDB(tx, task.PrivateData.TeamID, task.UserId, int64(quota), time.Now(), task.Properties.OriginModelName)
		if err != nil {
			return err
		}
		task.PrivateData.BillingSource = "team"
		task.PrivateData.TeamBillingMonth = billingMonth
		task.PrivateData.WalletPreConsumed = int64(quota)
		if quota > 0 && apiToken {
			if err := DecreaseVideoTokenQuotaWithDB(tx, task.PrivateData.TokenId, task.UserId, market, quota); err != nil {
				return err
			}
		}
		return nil
	}
	if quota > 0 {
		wallet := func() error {
			if err := DecreaseUserQuotaStrictForMarketWithDB(tx, task.UserId, market, quota); err != nil {
				return err
			}
			task.PrivateData.BillingSource = "wallet"
			task.PrivateData.WalletPreConsumed = int64(quota)
			return nil
		}
		subscription := func() error {
			var result *SubscriptionPreConsumeResult
			err := tx.Transaction(func(inner *gorm.DB) error {
				var err error
				result, err = PreConsumeUserSubscriptionWithDB(inner, task.TaskID, task.UserId, task.Properties.OriginModelName, 0, int64(quota), order)
				return err
			})
			if err != nil {
				return err
			}
			task.PrivateData.BillingSource = "subscription"
			task.PrivateData.SubscriptionId = result.UserSubscriptionId
			task.PrivateData.SubscriptionPreConsumed = result.PreConsumed
			task.PrivateData.SubscriptionPeriodEpoch = common.GetPointer(result.PeriodEpoch)
			return nil
		}
		var fundingErr error
		if market != WalletMarketDomestic {
			fundingErr = wallet()
		} else {
			// Preserve async ForcePreConsume policy: one source, never a new split.
			var user User
			if err := tx.Select("id", "quota").First(&user, task.UserId).Error; err != nil {
				return err
			}
			if user.Quota < 0 {
				return ErrInsufficientWalletQuota
			}
			switch common.NormalizeBillingPreference(preference) {
			case "wallet_only":
				fundingErr = wallet()
			case "subscription_only":
				fundingErr = subscription()
			case "wallet_first":
				fundingErr = wallet()
				if errors.Is(fundingErr, ErrInsufficientWalletQuota) {
					fundingErr = subscription()
				}
			default:
				fundingErr = subscription()
				if errors.Is(fundingErr, ErrNoActiveSubscription) || errors.Is(fundingErr, ErrSubscriptionQuotaInsufficient) {
					fundingErr = wallet()
				}
			}
		}
		if fundingErr != nil {
			return fundingErr
		}
		if apiToken {
			if err := DecreaseVideoTokenQuotaWithDB(tx, task.PrivateData.TokenId, task.UserId, market, quota); err != nil {
				return err
			}
		}
	}
	return nil
}
