package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	TaskBillingSettled  = "settled"
	TaskBillingRefunded = "refunded"
)

// TaskBillingResult describes a funding transition, never an instruction to debit again.
// A WithDB result is publishable only after its enclosing transaction commits.
type TaskBillingResult struct {
	Won           bool
	BeforeQuota   int
	Delta         int
	AppliedDelta  int64
	Market        string
	BillingSource string
	Subscription  *SubscriptionSettlementSnapshot
	tokenKey      string
}

func snapshotTaskSubscriptionPeriod(tx *gorm.DB, task *Task) error {
	if (task.PrivateData.BillingSource != "subscription" && task.PrivateData.BillingSource != "composite") || task.PrivateData.FundingRequestID == "" {
		return nil
	}
	var record SubscriptionPreConsumeRecord
	if err := tx.Where("request_id = ?", task.PrivateData.FundingRequestID).First(&record).Error; err != nil {
		return fmt.Errorf("read task subscription funding: %w", err)
	}
	if record.UserId != task.UserId || record.UserSubscriptionId != task.PrivateData.SubscriptionId {
		return errors.New("task subscription funding owner mismatch")
	}
	if record.Status == "refunded" {
		return ErrSubscriptionPreConsumeRefunded
	}
	if task.PrivateData.SubscriptionPeriodEpoch != nil && *task.PrivateData.SubscriptionPeriodEpoch != record.PeriodEpoch {
		return errors.New("task subscription funding period mismatch")
	}
	epoch := record.PeriodEpoch
	task.PrivateData.SubscriptionPeriodEpoch = &epoch
	return nil
}

// CompleteTaskBilling commits the terminal CAS, original funding adjustment,
// and token quota together. A failed write leaves the task unfinished so the
// existing poller/timeout sweep can retry; no separate recovery worker is needed.
// The task row is the durable idempotency fence, including for legacy callers
// which have already written a terminal status before invoking a refund.
func CompleteTaskBilling(task *Task, fromStatus TaskStatus, actualQuota int, refund bool) (TaskBillingResult, error) {
	return CompleteTaskBillingContext(context.Background(), task, fromStatus, actualQuota, refund)
}

func CompleteTaskBillingContext(ctx context.Context, task *Task, fromStatus TaskStatus, actualQuota int, refund bool) (TaskBillingResult, error) {
	if task == nil {
		return TaskBillingResult{}, errors.New("task is nil")
	}
	pending := *task
	var result TaskBillingResult
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = CompleteTaskBillingWithDB(tx, &pending, fromStatus, actualQuota, refund)
		return err
	})
	if err != nil {
		return TaskBillingResult{}, err
	}
	if result.Won {
		*task = pending
		PublishTaskBillingCommit(task, result)
	}
	return result, nil
}

// CompleteTaskBillingWithDB joins an existing artifact/idempotency transaction.
// It updates the supplied working copy, but never publishes caches or logs.
// Callers must only expose that copy and publish the result after outer commit.
func CompleteTaskBillingWithDB(tx *gorm.DB, task *Task, fromStatus TaskStatus, actualQuota int, refund bool) (TaskBillingResult, error) {
	var result TaskBillingResult
	if tx == nil || task == nil || task.ID <= 0 || actualQuota < 0 {
		return result, errors.New("persisted task and non-negative final quota are required")
	}
	if task.Status != TaskStatusSuccess && task.Status != TaskStatusFailure {
		return result, errors.New("task billing requires a terminal status")
	}
	if refund != (task.Status == TaskStatusFailure) {
		return result, errors.New("task billing outcome does not match terminal status")
	}
	if refund {
		actualQuota = 0
	}
	var committed Task
	var tokenKey string
	err := func() error {
		var current Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, task.ID).Error; err != nil {
			return err
		}
		if err := checkVideoPollLease(tx, task.ID); err != nil {
			return err
		}
		if current.Status != fromStatus || current.PrivateData.VideoSubmitAttempt != task.PrivateData.VideoSubmitAttempt {
			return nil
		}
		if state := current.PrivateData.BillingState; state != "" && !(refund && state == TaskBillingSettled) {
			return nil
		}
		if current.UserId != task.UserId || current.TaskID != task.TaskID || current.Quota < 0 {
			return errors.New("task billing identity or quota mismatch")
		}
		var user User
		if err := tx.Select("id").Where("id = ?", current.UserId).First(&user).Error; err != nil {
			return err
		}
		result.BeforeQuota = current.Quota
		result.Delta = actualQuota - current.Quota
		// Funding and delivery fields come from the locked row. An invoice
		// worker may predate a completed transfer, so its result snapshot must
		// not erase or replace the persisted object. The first completion can
		// still publish a new provider URL; later settlement keeps the current
		// completed result, filling only locations not yet recorded.
		committed = *task
		// Keep an existing hide and a cancellation's newly requested hide.
		committed.Properties.Deleted = current.Properties.Deleted || task.Properties.Deleted
		committed.PrivateData = current.PrivateData
		if current.Status != TaskStatusSuccess || current.PrivateData.ResultURL == "" {
			committed.PrivateData.ResultURL = task.PrivateData.ResultURL
		}
		if current.PrivateData.ResultObjectKey == "" {
			committed.PrivateData.ResultObjectKey = task.PrivateData.ResultObjectKey
		}
		if execPool := strings.TrimSpace(task.PrivateData.ExecPool); execPool != "" {
			committed.PrivateData.ExecPool = execPool
		}
		if task.PrivateData.VideoSubmissionDiagnostic != "" {
			committed.PrivateData.VideoSubmissionDiagnostic = task.PrivateData.VideoSubmissionDiagnostic
			committed.PrivateData.VideoSubmissionHTTPStatus = task.PrivateData.VideoSubmissionHTTPStatus
		}
		if task.Status == TaskStatusSuccess {
			committed.PrivateData.FailureErrorCode = ""
		} else if task.PrivateData.FailureErrorCode != "" {
			committed.PrivateData.FailureErrorCode = task.PrivateData.FailureErrorCode
		}
		if committed.PrivateData.BillingContext != nil && task.PrivateData.BillingContext != nil && len(task.PrivateData.BillingContext.VideoSecondBilling) > 0 {
			bcCopy := *committed.PrivateData.BillingContext
			merged := make(map[string]any, len(bcCopy.VideoSecondBilling)+len(task.PrivateData.BillingContext.VideoSecondBilling))
			for k, v := range bcCopy.VideoSecondBilling {
				merged[k] = v
			}
			for _, field := range publicVideoSecondBillingKeys {
				if val, exists := task.PrivateData.BillingContext.VideoSecondBilling[field]; exists {
					merged[field] = val
				}
			}
			if len(merged) > 0 {
				bcCopy.VideoSecondBilling = merged
				committed.PrivateData.BillingContext = &bcCopy
			}
		}
		var token Token
		if current.PrivateData.TokenId > 0 {
			lookup := tx.Unscoped().Where("id = ? AND user_id = ?", current.PrivateData.TokenId, current.UserId).Limit(1).Find(&token)
			if lookup.Error != nil {
				return lookup.Error
			}
			tokenKey = token.Key
		}
		market, err := taskFundingMarket(&current, &token, result.Delta != 0)
		if err != nil {
			return err
		}
		result.Market = market
		committed.PrivateData.WalletMarket = market
		var subSnapshot *SubscriptionSettlementSnapshot
		if result.Delta != 0 || current.PrivateData.BillingSource == "subscription" || current.PrivateData.BillingSource == "composite" || current.PrivateData.ImageCompositeFunding || current.PrivateData.BillingReservationRequestID != "" || (current.PrivateData.BillingSource == "team" && refund) {
			if current.PrivateData.BillingSource == "team" {
				teamBillingMonth := current.PrivateData.TeamBillingMonth
				if teamBillingMonth == "" && current.SubmitTime > 0 {
					teamBillingMonth = BeefTVBillingMonthCST(time.Unix(current.SubmitTime, 0))
				}
				if current.PrivateData.TeamID <= 0 {
					err = ErrBeefTVTeamNotFound
				} else if refund {
					err = RefundTeamQuotaWithDB(tx, current.PrivateData.TeamID, current.UserId, int64(current.Quota), teamBillingMonth, true, time.Now())
					result.AppliedDelta = int64(result.Delta)
				} else if result.Delta != 0 {
					err = AdjustTeamQuotaSettlementWithDB(tx, current.PrivateData.TeamID, current.UserId, int64(result.Delta), teamBillingMonth, 0, time.Now())
					result.AppliedDelta = int64(result.Delta)
				}
			} else if current.Platform == constant.TaskPlatformSyncImage && current.PrivateData.ImageRecovery != nil && (current.PrivateData.BillingReservationRequestID != "" || current.PrivateData.BillingSource == "composite" || current.PrivateData.ImageCompositeFunding) {
				result.AppliedDelta, subSnapshot, err = adjustImageFundingWithDB(tx, &committed, actualQuota, refund)
			} else if current.PrivateData.BillingSource == "subscription" {
				fundingDelta := result.Delta
				if refund {
					// Artifact failure may compensate an already settled task.
					// Never refund an overrun that was recorded as unfunded.
					fundingDelta += int(current.PrivateData.BillingShortfallQuota)
				}
				committed.PrivateData.BillingShortfallQuota = 0
				result.AppliedDelta, subSnapshot, err = adjustTaskSubscriptionSnapshotWithDB(tx, &committed, int64(current.Quota), fundingDelta, actualQuota, refund)
			} else if result.Delta < 0 {
				err = IncreaseUserQuotaForMarketWithDB(tx, current.UserId, market, -result.Delta)
				result.AppliedDelta = int64(result.Delta)
			} else {
				err = DecreaseUserQuotaForMarketWithDB(tx, current.UserId, market, result.Delta)
				result.AppliedDelta = int64(result.Delta)
			}
			if err != nil {
				return err
			}
			// Deleted tokens cannot authorize more work. A soft-deleted row is
			// still useful for identifying a legacy task's original market.
			chargedBefore := max(0, current.Quota-int(current.PrivateData.BillingShortfallQuota))
			chargedAfter := max(0, actualQuota-int(committed.PrivateData.BillingShortfallQuota))
			tokenDelta := chargedAfter - chargedBefore
			if tokenDelta != 0 && token.Id > 0 && !token.DeletedAt.Valid {
				updated := tx.Model(&Token{}).Where("id = ? AND user_id = ?", token.Id, current.UserId).Updates(map[string]interface{}{
					"remain_quota":  gorm.Expr("remain_quota - ?", tokenDelta),
					"used_quota":    gorm.Expr("used_quota + ?", tokenDelta),
					"accessed_time": common.GetTimestamp(),
				})
				if updated.Error != nil {
					return updated.Error
				}
				if updated.RowsAffected != 1 {
					return gorm.ErrRecordNotFound
				}
			}
		}
		if current.PrivateData.VideoSubmissionID != "" && result.AppliedDelta != 0 {
			if err := updateVideoUsageWithDB(tx, &current, int(result.AppliedDelta), 0); err != nil {
				return err
			}
		}
		if current.Platform == constant.TaskPlatformSyncImage && current.PrivateData.ImageRecovery != nil {
			usageDelta, count := max(0, actualQuota-int(committed.PrivateData.BillingShortfallQuota)), 1
			if refund {
				usageDelta = 0
				count = 0
				if current.PrivateData.BillingState == TaskBillingSettled {
					usageDelta = -max(0, current.Quota-int(current.PrivateData.BillingShortfallQuota))
				}
			}
			if current.PrivateData.BillingSource != "team" && current.PrivateData.TeamID <= 0 {
				if err := UpdateUserUsedQuotaAndRequestCountDeltaForMarketWithDB(tx, current.UserId, market, usageDelta, count); err != nil {
					return err
				}
			}
			if err := UpdateChannelUsedQuotaWithDB(tx, current.ChannelId, market, usageDelta); err != nil {
				return err
			}
		}
		committed.Quota = actualQuota
		committed.PrivateData.BillingState = TaskBillingSettled
		if refund {
			committed.PrivateData.BillingState = TaskBillingRefunded
		}
		committed.PrivateData.BillingAppliedDelta = result.AppliedDelta
		if err := enqueueVideoDelivery(tx, &committed); err != nil {
			return err
		}
		updated := tx.Model(&Task{}).Where("id = ? AND status = ?", current.ID, fromStatus).Select("*").Updates(&committed)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return errors.New("task billing terminal fence lost")
		}
		billingSource := committed.PrivateData.BillingSource
		if billingSource == "" {
			billingSource = "wallet"
		}
		result.BillingSource = billingSource
		result.Subscription = subSnapshot
		result.Won = true
		return nil
	}()
	if err != nil {
		return TaskBillingResult{}, err
	}
	if result.Won {
		*task = committed
		result.tokenKey = tokenKey
	}
	return result, nil
}

// TaskBillingSettledHook is registered by service to run non-transactional
// post-commit checks (such as low-balance alerts) after a paid task settles.
var TaskBillingSettledHook func(event QuotaSettlementEvent)

// TaskTerminalHook is registered by the relay dispatcher to wake durable
// video submit queues immediately when an upstream slot becomes free.
var TaskTerminalHook func(channelID int)

// PublishTaskBillingCommit publishes derived state only after a successful
// outer commit. No wallet or token quota is written here.
func PublishTaskBillingCommit(task *Task, result TaskBillingResult) {
	if task == nil || !result.Won {
		return
	}
	if (task.Status == TaskStatusSuccess || task.Status == TaskStatusFailure) && TaskTerminalHook != nil {
		TaskTerminalHook(task.ChannelId)
	}
	if task.Status == TaskStatusSuccess && task.ID > 0 && strings.TrimSpace(task.TaskID) != "" {
		// A submitted/queued task is never a successful model call. This owner
		// runs only after the terminal CAS (and any artifact transaction) commits.
		RecordAnalyticsResult(AnalyticsEventModelSuccess, "task:"+task.TaskID, AnalyticsRequestContext{
			UserID: task.UserId, Market: result.Market, Path: "/v1/tasks",
		})
	}
	_ = InvalidateUserCache(task.UserId)
	if common.RedisEnabled && result.tokenKey != "" {
		_ = cacheDeleteToken(result.tokenKey)
	}
	source := result.BillingSource
	if source == "" {
		source = task.PrivateData.BillingSource
	}
	if source == "" {
		source = "wallet"
	}
	if result.AppliedDelta < 0 {
		if source != "subscription" && source != "team" {
			ResetWalletQuotaAlertIfRecovered(task.UserId, result.Market)
		}
		if source == "subscription" || source == "composite" || task.PrivateData.SubscriptionId > 0 || task.PrivateData.SubscriptionPreConsumed > 0 || task.PrivateData.BillingReservationRequestID != "" {
			ResetUserSubscriptionQuotaAlertsIfRecovered(task.UserId)
		}
	}
	if task.Status == TaskStatusSuccess && task.Quota > 0 && source != "team" && TaskBillingSettledHook != nil {
		TaskBillingSettledHook(QuotaSettlementEvent{
			UserID:        task.UserId,
			Market:        result.Market,
			BillingSource: source,
			Subscription:  result.Subscription,
		})
	}
}

func taskFundingMarket(task *Task, token *Token, changesFunds bool) (string, error) {
	if source := task.PrivateData.BillingSource; source != "" && source != "wallet" && source != "subscription" && source != "team" && !(source == "composite" && task.Platform == constant.TaskPlatformSyncImage && task.PrivateData.ImageRecovery != nil) {
		return "", fmt.Errorf("unsupported async task funding source %q", source)
	}
	market := strings.TrimSpace(task.PrivateData.WalletMarket)
	if market == "" {
		switch {
		case task.PrivateData.BillingSource == "team":
			market = WalletMarketEnterprise
		case task.PrivateData.BillingSource == "subscription":
			market = WalletMarketDomestic
		case token != nil && token.Id > 0:
			market = token.EffectiveSiteScope()
		case task.Platform == constant.TaskPlatformPresentation:
			// Legacy session-authenticated presentations were domestic-only.
			market = WalletMarketDomestic
		case task.Quota == 0 && !changesFunds:
			market = WalletMarketDomestic // no funds to move
		default:
			return "", errors.New("legacy task wallet market is unknown; original token or funding metadata is required")
		}
	}
	if market != WalletMarketDomestic && market != WalletMarketGlobal && market != WalletMarketEnterprise {
		return "", errors.New("invalid task wallet market")
	}
	if task.PrivateData.BillingSource == "team" && (market != WalletMarketEnterprise || task.PrivateData.TeamID <= 0) {
		return "", errors.New("team task funding requires enterprise market and valid team")
	}
	if (task.PrivateData.BillingSource == "subscription" || task.PrivateData.BillingSource == "composite" || task.PrivateData.BillingReservationRequestID != "") && market != WalletMarketDomestic {
		return "", errors.New("global tasks cannot spend a domestic subscription")
	}
	return market, nil
}

func adjustTaskSubscriptionWithDB(tx *gorm.DB, task *Task, delta, actualQuota int, refund bool) (int64, error) {
	applied, _, err := adjustTaskSubscriptionSnapshotWithDB(tx, task, int64(task.Quota), delta, actualQuota, refund)
	return applied, err
}

func adjustTaskSubscriptionSnapshotWithDB(tx *gorm.DB, task *Task, preConsumedInSub int64, delta, actualQuota int, refund bool) (int64, *SubscriptionSettlementSnapshot, error) {
	var sub UserSubscription
	if err := forUpdateTx(tx).Where("id = ? AND user_id = ?", task.PrivateData.SubscriptionId, task.UserId).First(&sub).Error; err != nil {
		return 0, nil, err
	}
	if err := snapshotTaskSubscriptionPeriod(tx, task); err != nil {
		return 0, nil, err
	}
	epoch := task.PrivateData.SubscriptionPeriodEpoch
	if epoch == nil {
		// A never-reset membership is unambiguous. For older tasks that
		// demonstrably precede the current period, absorb the old refund;
		// do not guess that an unknown reservation belongs to today's usage.
		legacyEpoch := int64(0)
		if sub.ResetEpoch != 0 {
			if task.SubmitTime <= 0 || sub.LastResetTime <= task.SubmitTime {
				return 0, nil, errors.New("legacy task subscription period is unknown")
			}
			if delta > 0 {
				task.PrivateData.BillingShortfallQuota = int64(delta)
			}
			return 0, nil, nil
		}
		epoch = &legacyEpoch
		task.PrivateData.SubscriptionPeriodEpoch = epoch
	}
	applied := false
	usedBeforeDelta := sub.AmountUsed
	var appliedInt64 int64
	if delta > 0 && *epoch != sub.ResetEpoch {
		// Match the existing durable subscription settle contract: an
		// unfunded overrun after period reset is auditable shortfall, not an
		// infrastructure failure or permission to debit another period/wallet.
		task.PrivateData.BillingShortfallQuota = int64(delta)
	} else if delta > 0 && sub.AmountTotal > 0 && int64(delta) > sub.AmountTotal-sub.AmountUsed {
		headroom := sub.AmountTotal - sub.AmountUsed
		if headroom > 0 {
			var err error
			applied, err = PostConsumeUserSubscriptionDeltaIfSamePeriodWithDB(tx, sub.Id, headroom, *epoch)
			if err != nil {
				return 0, nil, err
			}
			if applied {
				appliedInt64 = headroom
			}
		}
		task.PrivateData.BillingShortfallQuota = int64(delta) - appliedInt64
	} else {
		var err error
		applied, err = PostConsumeUserSubscriptionDeltaIfSamePeriodWithDB(tx, sub.Id, int64(delta), *epoch)
		if err != nil {
			return 0, nil, err
		}
		if applied && delta != 0 {
			appliedInt64 = int64(delta)
		}
	}
	if task.PrivateData.FundingRequestID != "" {
		status := "settled"
		settledAmount := int64(actualQuota) - task.PrivateData.BillingShortfallQuota
		if refund {
			status = "refunded"
			settledAmount = int64(actualQuota)
		}
		if settledAmount < 0 {
			settledAmount = 0
		}
		if err := tx.Model(&SubscriptionPreConsumeRecord{}).Where("request_id = ?", task.PrivateData.FundingRequestID).Updates(map[string]interface{}{
			"status": status, "settled_amount": settledAmount, "updated_at": common.GetTimestamp(),
		}).Error; err != nil {
			return 0, nil, err
		}
	}
	var snapshot *SubscriptionSettlementSnapshot
	if !refund && sub.AmountTotal > 0 && *epoch == sub.ResetEpoch {
		consumed := preConsumedInSub + appliedInt64
		if consumed > 0 {
			snapshot = &SubscriptionSettlementSnapshot{
				SubscriptionID: sub.Id,
				AmountTotal:    sub.AmountTotal,
				UsedAfter:      usedBeforeDelta + appliedInt64,
				Consumed:       consumed,
			}
		}
	}
	return appliedInt64, snapshot, nil
}
