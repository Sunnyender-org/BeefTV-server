package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func taskBillingDeliveryFixture(t *testing.T, market string) (*gorm.DB, Task) {
	t.Helper()
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "false")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&Task{}, &VideoDelivery{}, &User{}, &Token{}, &UserWallet{}))
	user := User{Username: "delivery-billing", Quota: 9000}
	require.NoError(t, db.Create(&user).Error)
	for _, walletMarket := range []string{WalletMarketGlobal, WalletMarketEnterprise} {
		require.NoError(t, db.Create(&UserWallet{UserID: user.Id, Market: walletMarket, Quota: 9000}).Error)
	}
	token := Token{UserId: user.Id, Key: "delivery-billing-test", SiteScope: market, RemainQuota: 9000, UsedQuota: 1000}
	require.NoError(t, db.Create(&token).Error)
	task := Task{TaskID: "delivery-billing", UserId: user.Id, Quota: 1000, Status: TaskStatusSuccess,
		Platform: constant.TaskPlatformFalUpscale, Action: "upscale_video",
		PrivateData: TaskPrivateData{TokenId: token.Id, BillingSource: "wallet", WalletMarket: market,
			ResultURL: "https://cdn.example/original.mp4", VideoSubmitAttempt: 1}}
	require.NoError(t, db.Create(&task).Error)
	return db, task
}

func settleTaskBillingDelivery(t *testing.T, db *gorm.DB, task *Task, from TaskStatus, quota int, refund bool) TaskBillingResult {
	t.Helper()
	var result TaskBillingResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = CompleteTaskBillingWithDB(tx, task, from, quota, refund)
		return err
	}))
	return result
}

func assertTaskBillingDeliveryFunds(t *testing.T, db *gorm.DB, task Task, market string, quota int) {
	t.Helper()
	for _, walletMarket := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		wallet, err := GetUserWalletForMarketWithDB(db, task.UserId, walletMarket)
		require.NoError(t, err)
		want := 9000
		if walletMarket == market {
			want = 10000 - quota
		}
		require.Equal(t, want, wallet.Quota, walletMarket)
	}
	var token Token
	require.NoError(t, db.First(&token, task.PrivateData.TokenId).Error)
	require.Equal(t, 10000-quota, token.RemainQuota)
	require.Equal(t, quota, token.UsedQuota)
}

func TestTaskBillingPreservesConcurrentVideoDelivery(t *testing.T) {
	for _, market := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		for _, order := range []string{"delivery_before_invoice", "invoice_before_delivery"} {
			t.Run(market+"/"+order, func(t *testing.T) {
				db, task := taskBillingDeliveryFixture(t, market)
				// The invoice worker holds this result snapshot while storage and
				// a refreshed provider URL are committed independently.
				stale := task
				task.PrivateData.ResultURL = "https://cdn.example/refreshed.mp4"
				require.NoError(t, enqueueVideoDelivery(db, &task))
				require.NoError(t, db.Model(&Task{}).Where("id = ?", task.ID).Update("private_data", task.PrivateData).Error)
				job, err := ClaimVideoDelivery(db, time.Now().Unix())
				require.NoError(t, err)
				require.NotNil(t, job)
				if order == "delivery_before_invoice" {
					require.NoError(t, CompleteVideoDelivery(db, job, 123))
				}
				invoice := stale
				result := settleTaskBillingDelivery(t, db, &invoice, TaskStatusSuccess, 700, false)
				require.True(t, result.Won)
				require.Equal(t, -300, result.Delta)
				require.EqualValues(t, -300, result.AppliedDelta)
				require.Equal(t, market, result.Market)
				if order == "invoice_before_delivery" {
					require.NoError(t, CompleteVideoDelivery(db, job, 123))
				}
				var saved Task
				require.NoError(t, db.First(&saved, task.ID).Error)
				require.Equal(t, job.ObjectKey, saved.PrivateData.ResultObjectKey)
				require.Equal(t, "ready", saved.PrivateData.VideoDeliveryState)
				require.Equal(t, task.PrivateData.ResultURL, saved.PrivateData.ResultURL)
				require.Equal(t, TaskBillingSettled, saved.PrivateData.BillingState)
				require.Equal(t, 700, saved.Quota)
				assertTaskBillingDeliveryFunds(t, db, task, market, 700)
				// Both the original invoice snapshot and duplicate delivery lose
				// their existing fences, without changing money or media.
				require.False(t, settleTaskBillingDelivery(t, db, &stale, TaskStatusSuccess, 700, false).Won)
				require.Error(t, CompleteVideoDelivery(db, job, 123))
				assertTaskBillingDeliveryFunds(t, db, task, market, 700)
				var delivery VideoDelivery
				require.NoError(t, db.First(&delivery, job.ID).Error)
				require.Equal(t, "ready", delivery.State)
				require.Equal(t, job.ObjectKey, delivery.ObjectKey)
				require.EqualValues(t, 123, delivery.Bytes)
				var count int64
				require.NoError(t, db.Model(&VideoDelivery{}).Count(&count).Error)
				require.EqualValues(t, 1, count)
				// An existing post-settlement compensation still refunds exactly
				// the charged quota and retains the original delivery evidence.
				refund := stale
				refund.Status = TaskStatusFailure
				require.True(t, settleTaskBillingDelivery(t, db, &refund, TaskStatusSuccess, 0, true).Won)
				require.False(t, settleTaskBillingDelivery(t, db, &refund, TaskStatusFailure, 0, true).Won)
				assertTaskBillingDeliveryFunds(t, db, task, market, 0)
				require.NoError(t, db.First(&saved, task.ID).Error)
				require.Equal(t, TaskBillingRefunded, saved.PrivateData.BillingState)
				require.Equal(t, job.ObjectKey, saved.PrivateData.ResultObjectKey)
				require.Equal(t, task.PrivateData.ResultURL, saved.PrivateData.ResultURL)
				require.Equal(t, "ready", saved.PrivateData.VideoDeliveryState)
			})
		}
	}
}

func TestTaskBillingPublishesNewResultsAndRetainsCompletedLocations(t *testing.T) {
	for _, scenario := range []string{"first_completion", "preassigned_object", "empty_invoice_snapshot", "unrecorded_result"} {
		t.Run(scenario, func(t *testing.T) {
			db, task := taskBillingDeliveryFixture(t, WalletMarketEnterprise)
			task.Status = TaskStatusInProgress
			finish := task
			finish.Status = TaskStatusSuccess
			finish.PrivateData.ResultURL = "https://cdn.example/new-result.mp4"
			finish.PrivateData.ResultObjectKey = "new-object"
			wantURL, wantKey := finish.PrivateData.ResultURL, finish.PrivateData.ResultObjectKey
			switch scenario {
			case "preassigned_object":
				task.PrivateData.ResultObjectKey = "already-owned-object"
				wantKey = task.PrivateData.ResultObjectKey
			case "empty_invoice_snapshot":
				task.Status = TaskStatusSuccess
				task.PrivateData.ResultObjectKey = "already-saved-object"
				task.PrivateData.VideoDeliveryState = "ready"
				finish.PrivateData.ResultURL, finish.PrivateData.ResultObjectKey = "", ""
				wantURL, wantKey = task.PrivateData.ResultURL, task.PrivateData.ResultObjectKey
			case "unrecorded_result":
				task.Status = TaskStatusSuccess
				task.PrivateData.ResultURL = ""
			}
			require.NoError(t, db.Save(&task).Error)
			result := settleTaskBillingDelivery(t, db, &finish, task.Status, task.Quota, false)
			require.True(t, result.Won)
			require.Zero(t, result.Delta)
			require.Equal(t, wantURL, finish.PrivateData.ResultURL)
			require.Equal(t, wantKey, finish.PrivateData.ResultObjectKey)
			var saved Task
			require.NoError(t, db.First(&saved, task.ID).Error)
			require.Equal(t, wantURL, saved.PrivateData.ResultURL)
			require.Equal(t, wantKey, saved.PrivateData.ResultObjectKey)
			require.Equal(t, "ready", saved.PrivateData.VideoDeliveryState)
			assertTaskBillingDeliveryFunds(t, db, task, WalletMarketEnterprise, 1000)
		})
	}
}

func TestTaskBillingDelayedInvoiceDoesNotUnhideResult(t *testing.T) {
	db, task := taskBillingDeliveryFixture(t, WalletMarketEnterprise)
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })
	require.NoError(t, enqueueVideoDelivery(db, &task))
	require.NoError(t, db.Model(&Task{}).Where("id = ?", task.ID).Update("private_data", task.PrivateData).Error)
	invoice := task
	won, err := task.HideTaskResult()
	require.NoError(t, err)
	require.True(t, won)
	require.True(t, task.ResultHidden())
	result := settleTaskBillingDelivery(t, db, &invoice, TaskStatusSuccess, 700, false)
	require.True(t, result.Won)
	var saved Task
	require.NoError(t, db.First(&saved, task.ID).Error)
	require.True(t, saved.ResultHidden(), "an old invoice must not reverse the owner's hide operation")
	require.True(t, invoice.ResultHidden(), "the committed working copy must retain the hide operation too")
	require.Equal(t, TaskBillingSettled, saved.PrivateData.BillingState)
	assertTaskBillingDeliveryFunds(t, db, task, WalletMarketEnterprise, 700)
	var job VideoDelivery
	require.NoError(t, db.Where("task_id = ?", task.ID).First(&job).Error)
	require.Equal(t, "cleanup", job.State)
	require.False(t, settleTaskBillingDelivery(t, db, &invoice, TaskStatusSuccess, 700, false).Won)
	assertTaskBillingDeliveryFunds(t, db, task, WalletMarketEnterprise, 700)
}

func TestTaskBillingCancellationPreservesRequestedHideAndRefundOnce(t *testing.T) {
	db, task := taskBillingDeliveryFixture(t, WalletMarketEnterprise)
	task.Status = TaskStatusQueued
	require.NoError(t, db.Save(&task).Error)
	// Cancellation carries the owner's new hide operation in the same call
	// that refunds the original reservation; the stored row is not hidden yet.
	cancelled := task
	cancelled.Status = TaskStatusFailure
	cancelled.Properties.Deleted = true
	result := settleTaskBillingDelivery(t, db, &cancelled, TaskStatusQueued, 0, true)
	require.True(t, result.Won)
	require.Equal(t, -1000, result.Delta)
	require.True(t, cancelled.ResultHidden(), "the new cancellation must retain its hide operation")
	var saved Task
	require.NoError(t, db.First(&saved, task.ID).Error)
	require.True(t, saved.ResultHidden())
	require.EqualValues(t, TaskStatusFailure, saved.Status)
	require.Equal(t, TaskBillingRefunded, saved.PrivateData.BillingState)
	assertTaskBillingDeliveryFunds(t, db, task, WalletMarketEnterprise, 0)
	require.False(t, settleTaskBillingDelivery(t, db, &cancelled, TaskStatusFailure, 0, true).Won)
	assertTaskBillingDeliveryFunds(t, db, task, WalletMarketEnterprise, 0)
}
