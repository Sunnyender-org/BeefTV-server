package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

const TaskStatusSubmitting TaskStatus = "SUBMITTING"
const TaskStatusReconciling TaskStatus = "RECONCILING"

// ReserveVideoTask commits the original funding, API-token debit, Task, and
// submission's Task ID together. The locked unique submission is the fence;
// legacy Task IDs need no risky global uniqueness migration.
func ReserveVideoTask(ctx context.Context, submissionID string, task *Task, preference, order string) error {
	return reserveVideoTask(ctx, submissionID, task, preference, order, false, nil)
}

// ReserveVideoTaskWithPlan commits the send plan with the debit and task. A
// payload storage failure must roll back all funding rather than need a refund.
func ReserveVideoTaskWithPlan(ctx context.Context, submissionID string, task *Task, preference, order string, plan *VideoSubmitPlan) error {
	if plan == nil || plan.SubmissionID != submissionID || plan.UserID != task.UserId || plan.TokenID != task.PrivateData.TokenId || plan.ChannelID != task.ChannelId {
		return errors.New("video send plan ownership mismatch")
	}
	return reserveVideoTask(ctx, submissionID, task, preference, order, false, plan)
}

// ReserveOnlineVideoTask uses the existing video funding transaction for an
// authenticated online placeholder. Only a matching fenced operation may omit
// an API token; ordinary API reservations still require their real token.
func ReserveOnlineVideoTask(ctx context.Context, submissionID string, task *Task, preference, order string) error {
	return reserveVideoTask(ctx, submissionID, task, preference, order, true, nil)
}

func ReserveOnlineVideoTaskWithPlan(ctx context.Context, submissionID string, task *Task, preference, order string, plan *VideoSubmitPlan) error {
	if plan == nil || plan.SubmissionID != submissionID || plan.UserID != task.UserId || plan.TokenID != 0 || plan.ChannelID != task.ChannelId {
		return errors.New("online video send plan ownership mismatch")
	}
	return reserveVideoTask(ctx, submissionID, task, preference, order, true, plan)
}

func reserveVideoTask(ctx context.Context, submissionID string, task *Task, preference, order string, online bool, plan *VideoSubmitPlan) error {
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		// Serialize the reservation -> Task handover with admission counts.
		// Otherwise separate READ COMMITTED counts can miss both sides.
		if err := tx.Model(&VideoAdmissionGate{}).Where("id = ?", 1).Update("touched", time.Now().UnixNano()).Error; err != nil {
			return err
		}
		// Write before reads also serializes SQLite owners.
		if err := tx.Model(&VideoSubmission{}).Where("id = ? AND state = ?", submissionID, "submitting").Update("updated_at", time.Now().Unix()).Error; err != nil {
			return err
		}
		var submission VideoSubmission
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&submission, "id = ?", submissionID).Error; err != nil {
			return err
		}
		if submission.State != "submitting" || submission.TaskID != 0 || submission.PublicTaskID != task.TaskID || submission.UserID != task.UserId || submission.ChannelID != task.ChannelId {
			return errors.New("video funding ownership mismatch")
		}
		if online {
			var existing Task
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND task_id = ? AND user_id = ? AND status = ?", task.ID, task.TaskID, task.UserId, TaskStatusQueued).First(&existing).Error; err != nil {
				return err
			}
			var operation OnlineTaskOperation
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ? AND dispatch_phase = ?", task.TaskID, task.UserId, OnlineTaskDispatchPhaseVideoExecuting).First(&operation).Error; err != nil {
				return err
			}
			if existing.PrivateData.VideoSubmissionID != "" || task.PrivateData.TokenId != 0 || normalizeWalletMarket(existing.PrivateData.WalletMarket) != normalizeWalletMarket(task.PrivateData.WalletMarket) {
				return errors.New("online video funding ownership mismatch")
			}
			// Reservation replaces the placeholder's provider snapshot, not its
			// creation identity or market index used by task lists.
			task.CreatedAt, task.SiteMarket = existing.CreatedAt, existing.SiteMarket
		}
		task.Status = TaskStatusSubmitting
		task.PrivateData.VideoSubmissionID = submissionID
		task.PrivateData.FundingRequestID = task.TaskID
		if err := reserveTaskFundingWithDB(tx, task, preference, order, !online); err != nil {
			return err
		}

		if err := updateVideoUsageWithDB(tx, task, task.Quota, 1); err != nil {
			return err
		}
		if online {
			if err := tx.Save(task).Error; err != nil {
				return err
			}
		} else if err := tx.Create(task).Error; err != nil {
			return err
		}
		if plan != nil {
			plan.TaskID, plan.CreatedAt, plan.DispatchedAt = task.ID, time.Now().Unix(), 0
			if err := tx.Create(plan).Error; err != nil {
				return err
			}
		}
		r := tx.Model(&VideoSubmission{}).Where("id = ? AND task_id = ? AND state = ?", submissionID, 0, "submitting").Updates(map[string]any{"task_id": task.ID, "reserved_quota": task.Quota, "log_version": 1})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errors.New("video funding fence lost")
		}
		return nil
	})
	if err == nil {
		_ = InvalidateUserCache(task.UserId)
		invalidateVideoToken(task.PrivateData.TokenId)
	}
	return err
}
func DecreaseVideoTokenQuotaWithDB(tx *gorm.DB, tokenID, userID int, market string, quota int) error {
	var token Token
	if err := tx.Where("id = ? AND user_id = ?", tokenID, userID).First(&token).Error; err != nil {
		return err
	}
	if token.EffectiveSiteScope() != market {
		return errors.New("video token market mismatch")
	}
	r := tx.Model(&Token{}).Where("id = ? AND user_id = ? AND status = ? AND (expired_time <= ? OR expired_time > ?) AND (unlimited_quota = ? OR remain_quota >= ?)", tokenID, userID, common.TokenStatusEnabled, 0, time.Now().Unix(), true, quota).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota - ?", quota), "used_quota": gorm.Expr("used_quota + ?", quota), "accessed_time": time.Now().Unix()})
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrTokenQuotaInsufficient
	}
	return nil
}
func invalidateVideoToken(id int) {
	if !common.RedisEnabled {
		return
	}
	var token Token
	if DB.First(&token, id).Error == nil {
		_ = cacheDeleteToken(token.Key)
	}
}

// AttachVideoTaskAcceptance adjusts only the initial reservation delta and
// publishes provider identity. Pollers cannot see SUBMITTING rows before this.
func AttachVideoTaskAcceptance(ctx context.Context, submissionID string, pending *Task, quota int) error {
	var acceptedQuota int
	var initialQuota int
	var market string
	var billingSource string
	if pending != nil {
		initialQuota = pending.Quota
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		return attachVideoTaskAcceptanceWithDB(tx, submissionID, pending, quota, TaskStatusSubmitting)
	})
	if err == nil {
		_ = InvalidateUserCache(pending.UserId)
		invalidateVideoToken(pending.PrivateData.TokenId)
		acceptedQuota = pending.Quota
		market = pending.PrivateData.WalletMarket
		billingSource = pending.PrivateData.BillingSource
		if acceptedQuota < initialQuota {
			if billingSource == "team" {
				// Team pool refunds never trigger personal wallet alert resets.
			} else if billingSource != "subscription" {
				ResetWalletQuotaAlertIfRecovered(pending.UserId, market)
			} else {
				ResetUserSubscriptionQuotaAlertsIfRecovered(pending.UserId)
			}
		}
	}
	return err
}

func updateVideoUsageWithDB(tx *gorm.DB, task *Task, quota, count int) error {
	market := normalizeWalletMarket(task.PrivateData.WalletMarket)
	isTeamBilled := task.PrivateData.BillingSource == "team" || (market == WalletMarketEnterprise && task.PrivateData.TeamID > 0)
	if !isTeamBilled {
		updates := map[string]any{"used_quota": gorm.Expr("used_quota + ?", quota), "request_count": gorm.Expr("request_count + ?", count)}
		if market == WalletMarketDomestic {
			if err := tx.Model(&User{}).Where("id = ?", task.UserId).Updates(updates).Error; err != nil {
				return err
			}
		} else {
			if err := ensureUserWalletWithDB(tx, task.UserId, market); err != nil {
				return err
			}
			if err := tx.Model(&UserWallet{}).Where("user_id = ? AND market = ?", task.UserId, market).Updates(updates).Error; err != nil {
				return err
			}
		}
	}
	_, column := channelUsedQuotaColumn(market)
	return tx.Model(&Channel{}).Where("id = ?", task.ChannelId).Update(column, gorm.Expr(column+" + ?", quota)).Error
}

func attachVideoTaskAcceptanceWithDB(tx *gorm.DB, submissionID string, pending *Task, quota int, fromStatus TaskStatus) error {
	task, err := applyVideoTaskAcceptanceWithDB(tx, pending, quota, fromStatus)
	if err != nil {
		return err
	}
	r := tx.Model(&VideoSubmission{}).Where("id = ? AND task_id = ?", submissionID, task.ID).Updates(map[string]any{"updated_at": time.Now().Unix(), "accepted_quota": quota, "log_version": 2})
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return errors.New("video submission disappeared")
	}
	*pending = task
	return nil
}

// AttachVideoBatchTaskAcceptance publishes the provider identity for one batch
// position. The item row is the association: a batch has no single submission
// task column to move, and the item fence makes a second acceptance for the same
// position impossible.
func AttachVideoBatchTaskAcceptance(ctx context.Context, batchID string, pending *Task, quota int) error {
	return AttachVideoBatchTaskAcceptanceFrom(ctx, batchID, pending, quota, TaskStatusSubmitting)
}

// AttachVideoBatchTaskAcceptanceFrom is the same acceptance for a position that
// is currently reconciling: an operator who found the provider's answer must be
// able to attach it instead of being told the submission disappeared.
func AttachVideoBatchTaskAcceptanceFrom(ctx context.Context, batchID string, pending *Task, quota int, fromStatus TaskStatus) error {
	initialQuota := 0
	if pending != nil {
		initialQuota = pending.Quota
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		return attachVideoBatchTaskAcceptanceWithDB(tx, batchID, pending, quota, fromStatus)
	})
	if err == nil {
		_ = InvalidateUserCache(pending.UserId)
		invalidateVideoToken(pending.PrivateData.TokenId)
		if pending.Quota < initialQuota {
			if pending.PrivateData.BillingSource == "team" {
				// Team pool refunds never reset personal wallet alerts.
			} else if pending.PrivateData.BillingSource != "subscription" {
				ResetWalletQuotaAlertIfRecovered(pending.UserId, pending.PrivateData.WalletMarket)
			} else {
				ResetUserSubscriptionQuotaAlertsIfRecovered(pending.UserId)
			}
		}
	}
	return err
}

func attachVideoBatchTaskAcceptanceWithDB(tx *gorm.DB, batchID string, pending *Task, quota int, fromStatus TaskStatus) error {
	task, err := applyVideoTaskAcceptanceWithDB(tx, pending, quota, fromStatus)
	if err != nil {
		return err
	}
	r := tx.Model(&VideoBatchItem{}).Where("batch_id = ? AND task_id = ? AND accepted_at = 0", batchID, task.ID).Update("accepted_at", time.Now().Unix())
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return errors.New("video batch item acceptance fence lost")
	}
	*pending = task
	return nil
}

// applyVideoTaskAcceptanceWithDB locks one reserved task, moves the reservation
// delta and writes what the provider accepted. It decides nothing about how the
// caller records the association: a single submission and a batch position
// record it differently.
func applyVideoTaskAcceptanceWithDB(tx *gorm.DB, pending *Task, quota int, fromStatus TaskStatus) (Task, error) {
	var task Task
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, pending.ID).Error; err != nil {
		return task, err
	}
	if task.Status != fromStatus || task.TaskID != pending.TaskID || task.PrivateData.VideoSubmitAttempt != pending.PrivateData.VideoSubmitAttempt || task.ChannelId != pending.ChannelId {
		return task, errors.New("video acceptance fence lost")
	}
	delta := quota - task.Quota
	if quota < 0 {
		return task, errors.New("invalid accepted quota")
	}
	if task.PrivateData.BillingSource == "subscription" {
		if _, err := adjustTaskSubscriptionWithDB(tx, &task, delta, quota, false); err != nil {
			return task, err
		}
		task.PrivateData.SubscriptionPreConsumed = int64(quota)
	} else if task.PrivateData.BillingSource == "team" {
		if task.PrivateData.TeamID <= 0 {
			return task, ErrBeefTVTeamNotFound
		}
		if delta != 0 {
			if err := AdjustTeamQuotaSettlementWithDB(tx, task.PrivateData.TeamID, task.UserId, int64(delta), task.PrivateData.TeamBillingMonth, 0, time.Now()); err != nil {
				return task, err
			}
		}
		task.PrivateData.WalletPreConsumed = int64(quota)
	} else {
		if delta < 0 {
			if err := IncreaseUserQuotaForMarketWithDB(tx, task.UserId, task.PrivateData.WalletMarket, -delta); err != nil {
				return task, err
			}
		} else if delta > 0 {
			if err := DecreaseUserQuotaForMarketWithDB(tx, task.UserId, task.PrivateData.WalletMarket, delta); err != nil {
				return task, err
			}
		}
		task.PrivateData.WalletPreConsumed = int64(quota)
	}
	if delta != 0 {
		var token Token
		lookup := tx.Unscoped().Where("id = ? AND user_id = ?", task.PrivateData.TokenId, task.UserId).Limit(1).Find(&token)
		if lookup.Error != nil {
			return task, lookup.Error
		}
		if token.Id > 0 && !token.DeletedAt.Valid {
			r := tx.Model(&Token{}).Where("id = ? AND user_id = ?", token.Id, task.UserId).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota - ?", delta), "used_quota": gorm.Expr("used_quota + ?", delta)})
			if r.Error != nil {
				return task, r.Error
			}
			if r.RowsAffected != 1 {
				return task, errors.New("video token settlement fence lost")
			}
		}
	}
	task.PrivateData.UpstreamTaskID = pending.PrivateData.UpstreamTaskID
	task.PrivateData.ResultObjectKey = pending.PrivateData.ResultObjectKey
	task.PrivateData.ExternalVideoOutput = pending.PrivateData.ExternalVideoOutput
	task.PrivateData.DirectVideoDelivery = pending.PrivateData.DirectVideoDelivery
	task.PrivateData.DirectVideoDeliveryByChannel = pending.PrivateData.DirectVideoDeliveryByChannel
	task.PrivateData.VideoDeliveryManaged = pending.PrivateData.VideoDeliveryManaged
	if execPool := strings.TrimSpace(pending.PrivateData.ExecPool); execPool != "" {
		task.PrivateData.ExecPool = execPool
	}
	task.PrivateData.ReferenceVideoObjectKeys = pending.PrivateData.ReferenceVideoObjectKeys
	if len(pending.PrivateData.ReferenceMediaKinds) > 0 {
		task.PrivateData.ReferenceMediaKinds = append([]string(nil), pending.PrivateData.ReferenceMediaKinds...)
	}
	task.PrivateData.BillingContext = pending.PrivateData.BillingContext
	task.PrivateData.VideoAcceptanceQuota = nil
	task.PrivateData.VideoAcceptanceBillingContext = nil
	if delta != 0 {
		if err := updateVideoUsageWithDB(tx, &task, delta, 0); err != nil {
			return task, err
		}
	}
	task.Data = pending.Data
	task.Quota = quota
	task.Status = TaskStatusNotStart
	if err := tx.Save(&task).Error; err != nil {
		return task, err
	}
	return task, nil
}
