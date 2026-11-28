package model

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func videoFundingDB(t *testing.T) {
	pollDB(t)
	if os.Getenv("VIDEO_DELIVERY_TEST_DSN") != "" {
		sql, err := DB.DB()
		require.NoError(t, err)
		sql.SetMaxOpenConns(12)
	}
	require.NoError(t, DB.Migrator().DropTable(&VideoSubmitPlan{}, &VideoSubmission{}, &VideoAdmissionGate{}, &VideoReconciliation{}, &Token{}, &UserWallet{}, &User{}, &Channel{}, &SubscriptionPreConsumeRecord{}, &UserSubscription{}, &SubscriptionPlan{}))
	require.NoError(t, DB.AutoMigrate(&VideoSubmitPlan{}, &VideoSubmission{}, &VideoAdmissionGate{}, &VideoReconciliation{}, &Token{}, &UserWallet{}, &User{}, &Channel{}, &SubscriptionPreConsumeRecord{}, &UserSubscription{}, &SubscriptionPlan{}))
	require.NoError(t, DB.Create(&User{Id: 1, Username: "video-owner", Quota: 5000}).Error)
	require.NoError(t, DB.Create(&Channel{Id: 254, Type: 63, Name: "test-video", Key: "test-provider", Status: 1}).Error)
}
func videoReservation(t *testing.T, key, market string, amount, tokenAmount int) (*VideoSubmission, *Task) {
	token := Token{UserId: 1, Key: key, Status: common.TokenStatusEnabled, SiteScope: market, RemainQuota: tokenAmount}
	require.NoError(t, DB.Create(&token).Error)
	row := &VideoSubmission{ID: key, RequestHash: key, UserID: 1, TokenID: token.Id, Market: market, PublicTaskID: "task-" + key}
	won, err := ClaimVideoSubmission(context.Background(), row)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, AdmitVideoSubmission(context.Background(), row, 254, 0, 0))
	task := &Task{TaskID: row.PublicTaskID, Platform: "63", UserId: 1, ChannelId: 254, Quota: amount, Status: TaskStatusSubmitting, SubmitTime: time.Now().Unix(), Progress: "0%", Properties: Properties{OriginModelName: "grok-imagine-video-1.5"}, PrivateData: TaskPrivateData{TokenId: token.Id, WalletMarket: market}}
	return row, task
}
func TestVideoFundingAtomicWalletTokenAndRestart(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	for _, market := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		t.Run(market, func(t *testing.T) {
			if market != WalletMarketDomestic {
				require.NoError(t, DB.Create(&UserWallet{UserID: 1, Market: market, Quota: 5000}).Error)
			}
			row, task := videoReservation(t, market, market, 1000, 3000)
			require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
			var fresh VideoSubmission
			require.NoError(t, DB.First(&fresh, "id = ?", row.ID).Error)
			require.Equal(t, task.ID, fresh.TaskID)
			replay := *task
			replay.ID = 0
			require.Error(t, ReserveVideoTask(ctx, row.ID, &replay, "wallet_only", ""))
			var token Token
			require.NoError(t, DB.First(&token, task.PrivateData.TokenId).Error)
			require.Equal(t, 2000, token.RemainQuota)
			// Process died before dispatch: recover once, never create a provider call.
			require.NoError(t, DB.Model(task).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
			_, result, err := RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Add(-10*time.Minute).Unix())
			require.NoError(t, err)
			require.True(t, result.Won)
			_, result, err = RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Unix())
			require.NoError(t, err)
			require.False(t, result.Won)
			require.NoError(t, DB.First(&token, token.Id).Error)
			require.Equal(t, 3000, token.RemainQuota)
		})
	}
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
	require.Zero(t, user.UsedQuota)
	var wallets []UserWallet
	require.NoError(t, DB.Find(&wallets).Error)
	for _, w := range wallets {
		require.Equal(t, 5000, w.Quota)
		require.Zero(t, w.UsedQuota)
	}
}
func TestVideoFundingTokenFailureRollsBackWalletAndTask(t *testing.T) {
	videoFundingDB(t)
	row, task := videoReservation(t, "insufficient-token", WalletMarketDomestic, 1000, 500)
	require.ErrorIs(t, ReserveVideoTask(context.Background(), row.ID, task, "wallet_only", ""), ErrTokenQuotaInsufficient)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
	var count int64
	require.NoError(t, DB.Model(&Task{}).Where("task_id = ?", task.TaskID).Count(&count).Error)
	require.Zero(t, count)
}
func TestVideoFundingUnknownDoesNotRefundAndAcceptedSettlesOnce(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "unknown", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	task.PrivateData.VideoDispatchStarted = true
	require.NoError(t, DB.Model(task).Updates(map[string]any{"private_data": task.PrivateData, "submit_time": time.Now().Add(-time.Hour).Unix()}).Error)
	_, r, err := RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Unix())
	require.NoError(t, err)
	require.False(t, r.Won)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 4000, user.Quota)
	require.NoError(t, DB.First(task, task.ID).Error)
	require.Equal(t, TaskStatusReconciling, task.Status)
	row2, task2 := videoReservation(t, "accepted", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row2.ID, task2, "wallet_only", ""))
	task2.PrivateData.UpstreamTaskID = "provider-owned-id"
	require.NoError(t, AttachVideoTaskAcceptance(ctx, row2.ID, task2, 800))
	require.Error(t, AttachVideoTaskAcceptance(ctx, row2.ID, task2, 800), "second attachment cannot repeat delta")
	task2.Status = TaskStatusSuccess
	task2.FinishTime = time.Now().Unix()
	task2.Progress = "100%"
	r, err = CompleteTaskBillingContext(ctx, task2, TaskStatusNotStart, 700, false)
	require.NoError(t, err)
	require.True(t, r.Won)
	r, err = CompleteTaskBillingContext(ctx, task2, TaskStatusNotStart, 700, false)
	require.NoError(t, err)
	require.False(t, r.Won)
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 3300, user.Quota)
	require.Equal(t, 1700, user.UsedQuota)
	require.NoError(t, DB.First(task2, task2.ID).Error)
	usage := TaskUsageDisplayOf(task2)
	require.Equal(t, 1000, usage.ReservedQuota)
	require.Equal(t, 700, usage.ChargedQuota)
	require.Equal(t, -300, usage.AdjustmentQuota)
}
func TestVideoFundingHundredSubmissionsCannotOverdraw(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	// 100 different operations, funds for exactly 50. Same strict transaction as live.
	var rows []*VideoSubmission
	var tasks []*Task
	for i := 0; i < 100; i++ {
		r, task := videoReservation(t, fmt.Sprintf("batch-%d", i), WalletMarketDomestic, 100, 1000)
		rows = append(rows, r)
		tasks = append(tasks, task)
	}
	var success, insufficient atomic.Int32
	var wg sync.WaitGroup
	started := time.Now()
	for i := range rows {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			err := ReserveVideoTask(ctx, rows[i].ID, tasks[i], "wallet_only", "")
			if err == nil {
				success.Add(1)
			} else if err == ErrInsufficientWalletQuota {
				insufficient.Add(1)
			} else {
				t.Errorf("reserve: %v", err)
			}
		}(i)
	}
	wg.Wait()
	require.EqualValues(t, 50, success.Load())
	require.EqualValues(t, 50, insufficient.Load())
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Zero(t, user.Quota)
	require.Equal(t, 5000, user.UsedQuota)
	t.Logf("SUBMIT_PRESSURE requests=100 accepted=%d insufficient=%d seconds=%.3f", success.Load(), insufficient.Load(), time.Since(started).Seconds())
}

func TestVideoFundingSubscriptionPreservesOriginalSource(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	now := time.Now().Unix()
	plan := SubscriptionPlan{Title: "video-test-plan", Enabled: true, TotalAmount: 5000, QuotaResetPeriod: SubscriptionResetNever}
	require.NoError(t, DB.Create(&plan).Error)
	sub := UserSubscription{UserId: 1, PlanId: plan.Id, AmountTotal: 5000, Status: "active", StartTime: now - 60, EndTime: now + 3600, LastResetTime: now - 60, NextResetTime: now + 3600}
	require.NoError(t, DB.Create(&sub).Error)
	row, task := videoReservation(t, "sub-reserve", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "subscription_only", ""))
	require.Equal(t, "subscription", task.PrivateData.BillingSource)
	var record SubscriptionPreConsumeRecord
	require.NoError(t, DB.Where("request_id = ?", task.TaskID).First(&record).Error)
	require.EqualValues(t, 1000, record.PreConsumed)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
	task.PrivateData.UpstreamTaskID = "subscription-provider-task"
	require.NoError(t, AttachVideoTaskAcceptance(ctx, row.ID, task, 800))
	task.Status = TaskStatusFailure
	result, err := CompleteTaskBillingContext(ctx, task, TaskStatusNotStart, 0, true)
	require.NoError(t, err)
	require.True(t, result.Won)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	require.Zero(t, sub.AmountUsed)
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
	var token Token
	require.NoError(t, DB.First(&token, task.PrivateData.TokenId).Error)
	require.Equal(t, 3000, token.RemainQuota)
}

func TestVideoOperatorAttachPreservesProgressAndAudit(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	task := Task{TaskID: "old-running", Platform: "54", UserId: 1, ChannelId: 254, Status: TaskStatusInProgress, Progress: "70%", SubmitTime: time.Now().Add(-25 * time.Hour).Unix(), PrivateData: TaskPrivateData{UpstreamTaskID: "provider-existing"}}
	require.NoError(t, DB.Create(&task).Error)
	resumed, _, err := ReconcileVideoTask(ctx, task.TaskID, "provider-existing", "Provider confirms original task still running.", 9, false)
	require.NoError(t, err)
	require.EqualValues(t, TaskStatusInProgress, resumed.Status)
	require.Equal(t, "70%", resumed.Progress)
	_, _, err = ReconcileVideoTask(ctx, task.TaskID, "wrong-provider-task", "Provider evidence does not match this task.", 9, false)
	require.Error(t, err)
	row, paid := videoReservation(t, "operator-refund", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, paid, "wallet_only", ""))
	require.NoError(t, DB.Model(paid).Update("status", TaskStatusReconciling).Error)
	_, result, err := ReconcileVideoTask(ctx, paid.TaskID, "", "Provider has confirmed generation failure.", 9, true)
	require.NoError(t, err)
	require.True(t, result.Won)
	_, result, err = ReconcileVideoTask(ctx, paid.TaskID, "", "Repeated confirmation must not refund again.", 9, true)
	require.Error(t, err)
	require.False(t, result.Won)
	var count int64
	require.NoError(t, DB.Model(&VideoReconciliation{}).Where("task_id = ?", paid.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
}
func TestVideoAcceptanceArchivedTokenMatchesTerminalPolicy(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "deleted-token", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, DB.Delete(&Token{}, task.PrivateData.TokenId).Error)
	task.PrivateData.UpstreamTaskID = "accepted-before-key-deletion"
	require.NoError(t, AttachVideoTaskAcceptance(ctx, row.ID, task, 800), "deleting a key cannot abandon already accepted work")
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 4200, user.Quota)
	task.Status = TaskStatusSuccess
	result, err := CompleteTaskBillingContext(ctx, task, TaskStatusNotStart, 700, false)
	require.NoError(t, err)
	require.True(t, result.Won)
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 4300, user.Quota)
}

func TestSeedanceIncidentPrechargeRefundAndActualSettlement(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed=%t", failed), func(t *testing.T) {
			videoFundingDB(t)
			const initial = 100000000 // synthetic CNY 200 wallet
			const reserved = 59788053 // estimated from 30s, 1080p, 16:9 at CNY78/M
			const actual = 56940975   // historical provider usage 1,460,025 tokens
			require.NoError(t, DB.Model(&User{}).Where("id = ?", 1).Update("quota", initial).Error)
			row, task := videoReservation(t, "incident-settle", WalletMarketDomestic, reserved, initial)
			require.NoError(t, ReserveVideoTask(context.Background(), row.ID, task, "wallet_only", ""))
			task.PrivateData.UpstreamTaskID = "synthetic-upstream"
			require.NoError(t, AttachVideoTaskAcceptance(context.Background(), row.ID, task, reserved))
			charge := actual
			task.Status = TaskStatusSuccess
			if failed {
				charge = 0
				task.Status = TaskStatusFailure
			}
			result, err := CompleteTaskBilling(task, TaskStatusNotStart, charge, failed)
			require.NoError(t, err)
			require.True(t, result.Won)
			result, err = CompleteTaskBilling(task, TaskStatusNotStart, charge, failed)
			require.NoError(t, err)
			require.False(t, result.Won)
			var user User
			require.NoError(t, DB.First(&user, 1).Error)
			require.Equal(t, initial-charge, user.Quota)
			var token Token
			require.NoError(t, DB.First(&token, task.PrivateData.TokenId).Error)
			require.Equal(t, initial-charge, token.RemainQuota)
		})
	}
}
