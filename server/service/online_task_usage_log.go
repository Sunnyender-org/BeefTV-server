package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const onlineExperienceUsageLogLeaseDuration = time.Minute

type onlineExperienceUsageLogClaim struct {
	Ledger     model.OnlineTaskBillingLedger
	Task       model.Task
	ArtifactID string
	LeaseToken string
}

// FlushOnlineExperienceTaskUsageLogs projects committed billing ledgers into
// the existing consume-log surface. The primary DB ledger is the durable
// outbox; the log DB BillingKey is the idempotent inbox.
func FlushOnlineExperienceTaskUsageLogs(ctx context.Context, limit int) (int, error) {
	if model.DB == nil || model.LOG_DB == nil {
		return 0, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	emitted := 0
	var firstErr error
	for i := 0; i < limit; i++ {
		claim, err := claimOnlineExperienceTaskUsageLog(ctx, common.GetTimestamp())
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			break
		}
		if claim == nil {
			break
		}
		if claim.Ledger.TerminalAt <= 0 {
			claim.Ledger.TerminalAt = common.GetTimestamp()
		}
		var pooledReservation *model.BillingReservation
		if claim.Ledger.BillingReservationRequestId != "" {
			pooledReservation, err = model.GetBillingReservation(claim.Ledger.BillingReservationRequestId)
			if err != nil {
				_ = requeueOnlineExperienceTaskUsageLog(ctx, claim, common.GetTimestamp())
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		var walletSettled int64
		var subscriptionSettled int64
		var allocations []model.BillingReservationAllocation
		if pooledReservation != nil {
			walletSettled = pooledReservation.WalletSettled
			subscriptionSettled = pooledReservation.SubscriptionSettled
			allocations = append(allocations, pooledReservation.Allocations...)
		}
		pricing, _ := decodeOnlineExperienceTaskPricingSnapshot(claim.Ledger.PricingSnapshotJSON)
		err = model.RecordOnlineTaskConsumeLogOnce(model.RecordOnlineTaskConsumeLogParams{
			ImagePricing:                pricing.ImagePricing,
			UserId:                      claim.Ledger.UserId,
			WalletMarket:                claim.Task.PrivateData.WalletMarket,
			TaskID:                      claim.Ledger.TaskID,
			ArtifactID:                  claim.ArtifactID,
			ChannelId:                   claim.Task.ChannelId,
			ModelName:                   claim.Task.Properties.OriginModelName,
			Quota:                       int(claim.Ledger.ActualQuota),
			PromptTokens:                claim.Ledger.UsagePromptTokens,
			CompletionTokens:            claim.Ledger.UsageCompletionTokens,
			UseTimeSeconds:              int(claim.Task.FinishTime - claim.Task.StartTime),
			Group:                       claim.Task.Group,
			FundingSource:               claim.Ledger.FundingSource,
			BillingPreference:           claim.Ledger.BillingPreference,
			ReservedQuota:               claim.Ledger.ReservedQuota,
			WalletReserved:              claim.Ledger.WalletReserved,
			SubscriptionReserved:        claim.Ledger.SubscriptionReserved,
			SubscriptionId:              claim.Ledger.SubscriptionId,
			SubscriptionPeriodEpoch:     claim.Ledger.SubscriptionPeriodEpoch,
			AppliedPostDelta:            claim.Ledger.AppliedPostDelta,
			ShortfallQuota:              claim.Ledger.ShortfallQuota,
			BillingReservationRequestId: claim.Ledger.BillingReservationRequestId,
			WalletSettled:               walletSettled,
			SubscriptionSettled:         subscriptionSettled,
			SubscriptionAllocations:     allocations,
			CreatedAt:                   claim.Ledger.TerminalAt,
		})
		if err != nil {
			_ = requeueOnlineExperienceTaskUsageLog(ctx, claim, common.GetTimestamp())
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := markOnlineExperienceTaskUsageLogEmitted(ctx, claim); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		emitted++
	}
	return emitted, firstErr
}

func claimOnlineExperienceTaskUsageLog(ctx context.Context, now int64) (*onlineExperienceUsageLogClaim, error) {
	leaseToken, err := common.GenerateRandomCharsKey(32)
	if err != nil {
		return nil, err
	}
	var claim *onlineExperienceUsageLogClaim
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ledger model.OnlineTaskBillingLedger
		query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("state = ?", model.OnlineTaskBillingStateSettled).
			Where("(usage_log_state = ? AND usage_log_available_at <= ?) OR (usage_log_state = ? AND usage_log_lease_expires_at <= ?)",
				model.OnlineTaskUsageLogStatePending, now, model.OnlineTaskUsageLogStateEmitting, now).
			Order("usage_log_available_at ASC, id ASC").
			Limit(1).
			Find(&ledger)
		if query.Error != nil {
			return query.Error
		}
		if query.RowsAffected == 0 {
			return nil
		}
		updated := tx.Model(&model.OnlineTaskBillingLedger{}).
			Where("id = ? AND state = ? AND usage_log_state = ?", ledger.ID, model.OnlineTaskBillingStateSettled, ledger.UsageLogState).
			Where("usage_log_lease_expires_at = ?", ledger.UsageLogLeaseExpiresAt).
			Updates(map[string]interface{}{
				"usage_log_state":            model.OnlineTaskUsageLogStateEmitting,
				"usage_log_lease_token":      leaseToken,
				"usage_log_lease_expires_at": now + int64(onlineExperienceUsageLogLeaseDuration/time.Second),
				"usage_log_attempts":         gorm.Expr("usage_log_attempts + ?", 1),
				"updated_at":                 now,
			})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return nil
		}
		var task model.Task
		if err := tx.Where("user_id = ? AND task_id = ?", ledger.UserId, ledger.TaskID).First(&task).Error; err != nil {
			return err
		}
		var operation model.OnlineTaskOperation
		if err := tx.Select("artifact_public_id").Where("user_id = ? AND task_id = ?", ledger.UserId, ledger.TaskID).First(&operation).Error; err != nil {
			return err
		}
		ledger.UsageLogState = model.OnlineTaskUsageLogStateEmitting
		ledger.UsageLogLeaseToken = leaseToken
		claim = &onlineExperienceUsageLogClaim{
			Ledger:     ledger,
			Task:       task,
			ArtifactID: operation.ArtifactPublicID,
			LeaseToken: leaseToken,
		}
		return nil
	})
	return claim, err
}

func markOnlineExperienceTaskUsageLogEmitted(ctx context.Context, claim *onlineExperienceUsageLogClaim) error {
	if claim == nil {
		return errors.New("online experience usage log claim is nil")
	}
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ledger model.OnlineTaskBillingLedger
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND state = ? AND usage_log_state = ? AND usage_log_lease_token = ?",
				claim.Ledger.ID, model.OnlineTaskBillingStateSettled, model.OnlineTaskUsageLogStateEmitting, claim.LeaseToken).
			First(&ledger).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrOnlineExperienceTaskLeaseLost
		}
		if err != nil {
			return err
		}

		if common.LogConsumeEnabled && common.DataExportEnabled {
			var user model.User
			err := tx.Unscoped().Select("username").Where("id = ?", ledger.UserId).First(&user).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if _, err := model.ProjectOnlineTaskQuotaDataOnceWithDB(tx, model.OnlineTaskQuotaProjectionParams{
				TaskID:    ledger.TaskID,
				Market:    claim.Task.PrivateData.WalletMarket,
				UserID:    ledger.UserId,
				Username:  user.Username,
				ModelName: claim.Task.Properties.OriginModelName,
				Quota:     int(ledger.ActualQuota),
				CreatedAt: claim.Ledger.TerminalAt,
				TokenUsed: ledger.UsagePromptTokens + ledger.UsageCompletionTokens,
			}); err != nil {
				return err
			}
		}

		result := tx.Model(&model.OnlineTaskBillingLedger{}).
			Where("id = ? AND state = ? AND usage_log_state = ? AND usage_log_lease_token = ?",
				ledger.ID, model.OnlineTaskBillingStateSettled, model.OnlineTaskUsageLogStateEmitting, claim.LeaseToken).
			Updates(map[string]interface{}{
				"usage_log_state":            model.OnlineTaskUsageLogStateEmitted,
				"usage_log_lease_token":      "",
				"usage_log_lease_expires_at": int64(0),
				"updated_at":                 common.GetTimestamp(),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		return nil
	})
}

func requeueOnlineExperienceTaskUsageLog(ctx context.Context, claim *onlineExperienceUsageLogClaim, now int64) error {
	if claim == nil {
		return nil
	}
	backoff := int64(claim.Ledger.UsageLogAttempts+1) * 5
	if backoff > 300 {
		backoff = 300
	}
	return model.DB.WithContext(ctx).Model(&model.OnlineTaskBillingLedger{}).
		Where("id = ? AND usage_log_state = ? AND usage_log_lease_token = ?",
			claim.Ledger.ID, model.OnlineTaskUsageLogStateEmitting, claim.LeaseToken).
		Updates(map[string]interface{}{
			"usage_log_state":            model.OnlineTaskUsageLogStatePending,
			"usage_log_available_at":     now + backoff,
			"usage_log_lease_token":      "",
			"usage_log_lease_expires_at": int64(0),
			"updated_at":                 now,
		}).Error
}
