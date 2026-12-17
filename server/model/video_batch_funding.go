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

// ReserveVideoBatch commits the whole batch in one transaction: every task, its
// fixed position and the funding for all of them. Either the caller gets N funded
// tasks, or nothing moved — a batch never half-accepts, and it never draws from
// two funding sources (delivery plan §5.2). It deliberately does not reuse
// ReserveVideoTask in a loop: that transaction fences a single submission task
// and would leave earlier items charged when a later one is refused.
func ReserveVideoBatch(ctx context.Context, submissionID string, batch *VideoBatch, tasks []*Task, items []VideoBatchItem, preference, order string) error {
	if batch == nil || len(tasks) == 0 || len(tasks) != len(items) {
		return errors.New("video batch needs one item per task")
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		// Serialize the reservation -> Task handover with admission counts.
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
		if submission.State != "submitting" || submission.TaskID != 0 {
			return errors.New("video batch submission is not pending")
		}
		primary := tasks[0]
		if submission.UserID != primary.UserId || submission.ChannelID != primary.ChannelId || submission.PublicTaskID != primary.TaskID {
			return errors.New("video batch ownership mismatch")
		}
		market := normalizeWalletMarket(primary.PrivateData.WalletMarket)
		total := 0
		for _, task := range tasks {
			if task == nil || strings.TrimSpace(task.TaskID) == "" || task.Quota < 0 {
				return errors.New("invalid video batch reservation")
			}
			if normalizeWalletMarket(task.PrivateData.WalletMarket) != market ||
				task.UserId != primary.UserId || task.ChannelId != primary.ChannelId ||
				task.PrivateData.TokenId != primary.PrivateData.TokenId ||
				task.PrivateData.TeamID != primary.PrivateData.TeamID {
				return errors.New("video batch funding ownership mismatch")
			}
			total += task.Quota
		}
		for i, task := range tasks {
			if items[i].PublicTaskID != task.TaskID || items[i].ItemIndex != i {
				return errors.New("video batch item identity mismatch")
			}
		}
		batch.UserID, batch.TokenID, batch.Market = primary.UserId, primary.PrivateData.TokenId, market
		if batch.RequestedCount != len(tasks) {
			return errors.New("video batch count mismatch")
		}

		// One funding source for the whole batch: a short source refuses every
		// item instead of quietly splitting the batch across two accounts.
		source := "wallet"
		teamBillingMonth := ""
		if market == WalletMarketEnterprise && primary.PrivateData.TeamID > 0 {
			names := make([]string, len(tasks))
			for i, task := range tasks {
				names[i] = task.Properties.OriginModelName
			}
			month, err := DecreaseTeamQuotaStrictWithDB(tx, primary.PrivateData.TeamID, primary.UserId, int64(total), time.Now(), names...)
			if err != nil {
				return err
			}
			// DecreaseTeamQuotaStrictWithDB accounts for 1 request; align counts to len(tasks)
			// so per-item failures cleanly decrement 1 request count each.
			if extra := len(tasks) - 1; extra > 0 {
				if err := tx.Model(&BeefTVTeam{}).Where("id = ?", primary.PrivateData.TeamID).
					Update("request_count", gorm.Expr("request_count + ?", extra)).Error; err != nil {
					return err
				}
				if err := tx.Model(&BeefTVTeamMember{}).Where("team_id = ? AND user_id = ?", primary.PrivateData.TeamID, primary.UserId).
					Update("request_count", gorm.Expr("request_count + ?", extra)).Error; err != nil {
					return err
				}
			}
			source = "team"
			teamBillingMonth = month
			if total > 0 {
				if err := DecreaseVideoTokenQuotaWithDB(tx, primary.PrivateData.TokenId, primary.UserId, market, total); err != nil {
					return err
				}
			}
		} else if total > 0 {
			wallet := func() error {
				if err := DecreaseUserQuotaStrictForMarketWithDB(tx, primary.UserId, market, total); err != nil {
					return err
				}
				source = "wallet"
				return nil
			}
			// One subscription record per position, keyed by that position's own
			// funding request id: acceptance, settlement and refund all look the
			// record up by FundingRequestID, so a single batch-level record would
			// make every position unresolvable.
			subscription := func() error {
				for _, task := range tasks {
					var result *SubscriptionPreConsumeResult
					err := tx.Transaction(func(inner *gorm.DB) error {
						var err error
						result, err = PreConsumeUserSubscriptionWithDB(inner, task.TaskID, primary.UserId, primary.Properties.OriginModelName, 0, int64(task.Quota), order)
						return err
					})
					if err != nil {
						return err
					}
					task.PrivateData.SubscriptionId = result.UserSubscriptionId
					task.PrivateData.SubscriptionPeriodEpoch = common.GetPointer(result.PeriodEpoch)
					task.PrivateData.SubscriptionPreConsumed = result.PreConsumed
				}
				source = "subscription"
				return nil
			}
			var fundingErr error
			if market != WalletMarketDomestic {
				fundingErr = wallet()
			} else {
				var user User
				if err := tx.Select("id", "quota").First(&user, primary.UserId).Error; err != nil {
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
			if err := DecreaseVideoTokenQuotaWithDB(tx, primary.PrivateData.TokenId, primary.UserId, market, total); err != nil {
				return err
			}
		}

		for i, task := range tasks {
			task.Status = TaskStatusSubmitting
			task.PrivateData.VideoSubmissionID = submissionID
			task.PrivateData.FundingRequestID = task.TaskID
			task.PrivateData.WalletMarket = market
			task.PrivateData.BillingSource = source
			if source == "team" {
				task.PrivateData.TeamBillingMonth = teamBillingMonth
			}
			if task.PrivateData.OriginalReservedQuota <= 0 {
				task.PrivateData.OriginalReservedQuota = int64(task.Quota)
			}
			// Each task records its own share of the single funding decision, so
			// its later settlement or refund moves only that share. Subscription
			// shares were recorded from the pre-consume results above.
			if source != "subscription" {
				task.PrivateData.WalletPreConsumed = int64(task.Quota)
			}
			if err := updateVideoUsageWithDB(tx, task, task.Quota, 1); err != nil {
				return err
			}
			if err := tx.Create(task).Error; err != nil {
				return err
			}
			items[i].TaskID = task.ID
		}
		if err := CreateVideoBatchWithDB(tx, batch, items); err != nil {
			return err
		}
		// The primary task keeps the submission association the existing fences,
		// refunds and reconciliation paths already read.
		r := tx.Model(&VideoSubmission{}).Where("id = ? AND task_id = ? AND state = ?", submissionID, 0, "submitting").Updates(map[string]any{
			"task_id": primary.ID, "reserved_quota": total, "log_version": 1, "updated_at": time.Now().Unix(),
		})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errors.New("video batch funding fence lost")
		}
		submission.TaskID, submission.ReservedQuota = primary.ID, total
		return nil
	})
	if err == nil {
		_ = InvalidateUserCache(tasks[0].UserId)
		invalidateVideoToken(tasks[0].PrivateData.TokenId)
	}
	return err
}
