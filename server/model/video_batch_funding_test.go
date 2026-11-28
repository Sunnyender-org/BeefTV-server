package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func videoBatchFundingDB(t *testing.T) {
	t.Helper()
	videoFundingDB(t)
	require.NoError(t, DB.Migrator().DropTable(&VideoBatchItem{}, &VideoBatch{}))
	require.NoError(t, DB.AutoMigrate(&VideoBatch{}, &VideoBatchItem{}))
}

func videoBatchReservation(t *testing.T, key, market string, perTask, count, tokenAmount int) (*VideoSubmission, *VideoBatch, []*Task, []VideoBatchItem) {
	t.Helper()
	token := Token{UserId: 1, Key: key, Status: common.TokenStatusEnabled, SiteScope: market, RemainQuota: tokenAmount}
	require.NoError(t, DB.Create(&token).Error)
	row := &VideoSubmission{ID: key, RequestHash: key, UserID: 1, TokenID: token.Id, Market: market, PublicTaskID: "task-" + key + "-0"}
	won, err := ClaimVideoSubmission(context.Background(), row)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, AdmitVideoSubmission(context.Background(), row, 254, 0, 0))

	tasks := make([]*Task, 0, count)
	items := make([]VideoBatchItem, 0, count)
	for i := 0; i < count; i++ {
		public := fmt.Sprintf("task-%s-%d", key, i)
		tasks = append(tasks, &Task{
			TaskID: public, Platform: "63", UserId: 1, ChannelId: 254, Quota: perTask,
			Status: TaskStatusNotStart, SubmitTime: time.Now().Unix(), Progress: "0%",
			Properties:  Properties{OriginModelName: "seedance-2.0-fast"},
			PrivateData: TaskPrivateData{TokenId: token.Id, WalletMarket: market},
		})
		items = append(items, VideoBatchItem{ItemIndex: i, PublicTaskID: public})
	}
	return row, &VideoBatch{ID: "batch_" + key, SubmissionID: row.ID, RequestedCount: count}, tasks, items
}

func TestReserveVideoBatchFundsEveryItemOnce(t *testing.T) {
	videoBatchFundingDB(t)
	ctx := context.Background()
	row, batch, tasks, items := videoBatchReservation(t, "batch-ok", WalletMarketDomestic, 1000, 2, 3000)

	require.NoError(t, ReserveVideoBatch(ctx, row.ID, batch, tasks, items, "wallet_only", ""))

	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 3000, user.Quota, "the whole batch is drawn once")
	require.Equal(t, 2000, user.UsedQuota)
	var token Token
	require.NoError(t, DB.First(&token, tasks[0].PrivateData.TokenId).Error)
	require.Equal(t, 1000, token.RemainQuota)

	var stored []Task
	require.NoError(t, DB.Order("id").Find(&stored).Error)
	require.Len(t, stored, 2)
	for _, task := range stored {
		require.Equal(t, TaskStatusSubmitting, task.Status)
		require.Equal(t, row.ID, task.PrivateData.VideoSubmissionID)
		require.Equal(t, int64(1000), task.PrivateData.OriginalReservedQuota)
		require.Equal(t, int64(1000), task.PrivateData.WalletPreConsumed)
		require.Equal(t, "wallet", task.PrivateData.BillingSource)
	}

	_, storedItems, err := GetUserVideoBatch(ctx, 1, WalletMarketDomestic, batch.ID)
	require.NoError(t, err)
	require.Len(t, storedItems, 2)
	for i, item := range storedItems {
		require.Equal(t, i, item.ItemIndex)
		require.Equal(t, stored[i].ID, item.TaskID, "each position keeps its own task")
	}

	var fresh VideoSubmission
	require.NoError(t, DB.First(&fresh, "id = ?", row.ID).Error)
	require.Equal(t, stored[0].ID, fresh.TaskID, "the primary task keeps the existing submission association")
	require.Equal(t, 2000, fresh.ReservedQuota)
}

func TestReserveVideoBatchRefusesWholeBatchWhenOneShareIsMissing(t *testing.T) {
	videoBatchFundingDB(t)
	ctx := context.Background()
	row, batch, tasks, items := videoBatchReservation(t, "batch-short", WalletMarketDomestic, 3000, 2, 9000)

	err := ReserveVideoBatch(ctx, row.ID, batch, tasks, items, "wallet_only", "")
	require.ErrorIs(t, err, ErrInsufficientWalletQuota)

	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota, "a refused batch moves no money")
	require.Zero(t, user.UsedQuota)
	var token Token
	require.NoError(t, DB.First(&token, tasks[0].PrivateData.TokenId).Error)
	require.Equal(t, 9000, token.RemainQuota)
	var taskCount, batchCount, itemCount int64
	require.NoError(t, DB.Model(&Task{}).Count(&taskCount).Error)
	require.NoError(t, DB.Model(&VideoBatch{}).Count(&batchCount).Error)
	require.NoError(t, DB.Model(&VideoBatchItem{}).Count(&itemCount).Error)
	require.Zero(t, taskCount, "no item may exist for a refused batch")
	require.Zero(t, batchCount)
	require.Zero(t, itemCount)
	var fresh VideoSubmission
	require.NoError(t, DB.First(&fresh, "id = ?", row.ID).Error)
	require.Zero(t, fresh.TaskID)
	require.Zero(t, fresh.ReservedQuota)

	// The same submission can still be retried after the caller tops up.
	require.NoError(t, DB.Model(&User{}).Where("id = ?", 1).Update("quota", 9000).Error)
	require.NoError(t, ReserveVideoBatch(ctx, row.ID, batch, tasks, items, "wallet_only", ""))
}

func TestReserveVideoBatchRefusesMismatchedOwnershipAndIdentity(t *testing.T) {
	videoBatchFundingDB(t)
	ctx := context.Background()

	t.Run("ownership", func(t *testing.T) {
		row, batch, tasks, items := videoBatchReservation(t, "batch-owner", WalletMarketDomestic, 100, 2, 3000)
		tasks[1].UserId = 2
		err := ReserveVideoBatch(ctx, row.ID, batch, tasks, items, "wallet_only", "")
		require.ErrorContains(t, err, "ownership mismatch")
	})

	t.Run("item identity", func(t *testing.T) {
		row, batch, tasks, items := videoBatchReservation(t, "batch-identity", WalletMarketDomestic, 100, 2, 3000)
		items[1].PublicTaskID = "someone-else"
		err := ReserveVideoBatch(ctx, row.ID, batch, tasks, items, "wallet_only", "")
		require.ErrorContains(t, err, "item identity mismatch")
	})

	// Neither refusal may leave a task, a batch or a charge behind.
	var taskCount int64
	require.NoError(t, DB.Model(&Task{}).Count(&taskCount).Error)
	require.Zero(t, taskCount)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
}

func TestReserveVideoBatchReplayCreatesNoSecondBatch(t *testing.T) {
	videoBatchFundingDB(t)
	ctx := context.Background()
	row, batch, tasks, items := videoBatchReservation(t, "batch-replay", WalletMarketDomestic, 1000, 2, 3000)
	require.NoError(t, ReserveVideoBatch(ctx, row.ID, batch, tasks, items, "wallet_only", ""))

	replayTasks := make([]*Task, 0, len(tasks))
	for i, task := range tasks {
		copied := *task
		copied.ID = 0
		copied.TaskID = fmt.Sprintf("task-%s-%d", row.ID, i)
		replayTasks = append(replayTasks, &copied)
	}
	replayBatch := &VideoBatch{ID: batch.ID, SubmissionID: row.ID, RequestedCount: 2}
	replayItems := []VideoBatchItem{{ItemIndex: 0, PublicTaskID: replayTasks[0].TaskID}, {ItemIndex: 1, PublicTaskID: replayTasks[1].TaskID}}
	err := ReserveVideoBatch(ctx, row.ID, replayBatch, replayTasks, replayItems, "wallet_only", "")
	require.ErrorContains(t, err, "not pending")

	var taskCount, batchCount int64
	require.NoError(t, DB.Model(&Task{}).Count(&taskCount).Error)
	require.NoError(t, DB.Model(&VideoBatch{}).Count(&batchCount).Error)
	require.Equal(t, int64(2), taskCount)
	require.Equal(t, int64(1), batchCount)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 3000, user.Quota, "a replay must not charge again")
}

// A subscription-funded batch must charge once per position and stay resolvable
// per position: acceptance looks the pre-consume record up by the position's own
// funding request id.
func TestReserveVideoBatchSubscriptionStaysResolvablePerPosition(t *testing.T) {
	videoBatchFundingDB(t)
	ctx := context.Background()
	now := time.Now().Unix()
	plan := SubscriptionPlan{Title: "batch-video-plan", Enabled: true, TotalAmount: 5000, QuotaResetPeriod: SubscriptionResetNever}
	require.NoError(t, DB.Create(&plan).Error)
	sub := UserSubscription{UserId: 1, PlanId: plan.Id, AmountTotal: 5000, Status: "active", StartTime: now - 60, EndTime: now + 3600, LastResetTime: now - 60, NextResetTime: now + 3600}
	require.NoError(t, DB.Create(&sub).Error)

	row, batch, tasks, items := videoBatchReservation(t, "batch-sub", WalletMarketDomestic, 1000, 2, 9000)
	require.NoError(t, ReserveVideoBatch(ctx, row.ID, batch, tasks, items, "subscription_only", ""))

	for _, task := range tasks {
		require.Equal(t, "subscription", task.PrivateData.BillingSource)
		require.EqualValues(t, 1000, task.PrivateData.SubscriptionPreConsumed)
		var record SubscriptionPreConsumeRecord
		require.NoError(t, DB.Where("request_id = ?", task.TaskID).First(&record).Error,
			"every position must own the funding record its acceptance reads")
		require.EqualValues(t, 1000, record.PreConsumed)
		require.Equal(t, sub.Id, record.UserSubscriptionId)
	}
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota, "a subscription batch does not touch the wallet")

	// The acceptance that used to fail with "record not found" now settles both.
	stored, storedItems, err := GetUserVideoBatch(ctx, 1, WalletMarketDomestic, batch.ID)
	require.NoError(t, err)
	require.Len(t, storedItems, 2)
	for _, item := range storedItems {
		var task Task
		require.NoError(t, DB.First(&task, item.TaskID).Error)
		task.PrivateData.UpstreamTaskID = "provider-" + task.TaskID
		require.NoError(t, AttachVideoBatchTaskAcceptance(ctx, stored.ID, &task, 900))
	}
	var accepted int64
	require.NoError(t, DB.Model(&VideoBatchItem{}).Where("batch_id = ? AND accepted_at > 0", batch.ID).Count(&accepted).Error)
	require.EqualValues(t, 2, accepted)
}

// An operator who finds the provider's answer must be able to attach it to any
// position, not only the one the submission points at.
func TestReconcileVideoTaskAttachesProviderIdentityToBatchPosition(t *testing.T) {
	videoBatchFundingDB(t)
	ctx := context.Background()
	row, batch, tasks, items := videoBatchReservation(t, "batch-reconcile", WalletMarketDomestic, 100, 2, 3000)
	require.NoError(t, ReserveVideoBatch(ctx, row.ID, batch, tasks, items, "wallet_only", ""))

	// The second position was dispatched but never confirmed.
	second := tasks[1]
	second.PrivateData.VideoDispatchStarted = true
	second.Status = TaskStatusReconciling
	require.NoError(t, DB.Model(&Task{}).Where("id = ?", second.ID).
		Updates(map[string]any{"status": TaskStatusReconciling, "private_data": second.PrivateData}).Error)
	require.NoError(t, DB.Model(&VideoBatchItem{}).Where("batch_id = ? AND task_id = ?", batch.ID, second.ID).
		Update("dispatched_at", time.Now().Unix()).Error)

	task, result, err := ReconcileVideoTask(ctx, second.TaskID, "provider-answer-1", "support found the provider task", 1, false)
	require.NoError(t, err, "a batch position must be reconcilable like any other task")
	require.Equal(t, TaskStatusNotStart, task.Status)
	require.Equal(t, "provider-answer-1", task.PrivateData.UpstreamTaskID)
	require.True(t, result.Won || result.AppliedDelta == 0)
	var item VideoBatchItem
	require.NoError(t, DB.Where("batch_id = ? AND task_id = ?", batch.ID, second.ID).First(&item).Error)
	require.NotZero(t, item.AcceptedAt, "the position records its acceptance")
}
