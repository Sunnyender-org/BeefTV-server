package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// enableVideoReconcileSweep mirrors a deployment where the monitor (and so the
// deadline it enforces) is running.
func enableVideoReconcileSweep(t *testing.T) {
	t.Helper()
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
}

func setupVideoDeadlineTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() { model.DB, model.LOG_DB = previousDB, previousLogDB })
	require.NoError(t, db.AutoMigrate(
		&model.Task{}, &model.User{}, &model.Channel{}, &model.Token{},
		&model.VideoSubmission{}, &model.VideoReconciliation{}, &model.VideoPoll{}, &model.Log{},
		&model.VideoBatch{}, &model.VideoBatchItem{}, &model.OnlineTaskOperation{},
	))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "deadline-owner", Quota: 5000}).Error)
	// The three fixtures below are already-reserved money: deduct them the same
	// way the reservation path does, so the assertions are about a real refund.
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 2000).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 343, Type: 54, Name: "deadline-channel", Key: "deadline-key", Status: 1}).Error)
	return db
}

// Three reservations of 1000 are already deducted from the owner's 5000 quota,
// which leaves 2000: the sweep must return exactly one of them.
func deadlineTask(t *testing.T, db *gorm.DB, publicID string, submitTime int64, upstreamID string) model.Task {
	t.Helper()
	task := model.Task{
		TaskID: publicID, Platform: "54", UserId: 1, ChannelId: 343, Quota: 1000,
		Status: model.TaskStatusReconciling, Progress: "0%", SubmitTime: submitTime,
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketDomestic, WalletPreConsumed: 1000,
			VideoDispatchStarted: true, UpstreamTaskID: upstreamID,
		},
	}
	require.NoError(t, db.Create(&task).Error)
	return task
}

func TestResolveUnconfirmedVideoSubmissionsHonoursTheDeadline(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "600")
	now := time.Now().Unix()

	expired := deadlineTask(t, db, "task_deadline_expired", now-3600, "")
	fresh := deadlineTask(t, db, "task_deadline_fresh", now-60, "")
	recoverable := deadlineTask(t, db, "task_deadline_recoverable", now-3600, "cgt-owner")

	require.NoError(t, ResolveUnconfirmedVideoSubmissions(context.Background()))

	var refunded model.Task
	require.NoError(t, db.First(&refunded, expired.ID).Error)
	require.Equal(t, string(model.TaskStatusFailure), string(refunded.Status))
	require.Equal(t, VideoReconcileRefundReason, refunded.FailReason)

	var untouched model.Task
	require.NoError(t, db.First(&untouched, fresh.ID).Error)
	require.Equal(t, string(model.TaskStatusReconciling), string(untouched.Status), "the deadline has not passed yet")

	var live model.Task
	require.NoError(t, db.First(&live, recoverable.ID).Error)
	require.Equal(t, string(model.TaskStatusNotStart), string(live.Status), "a recorded identity is published so polling can continue")
	require.Equal(t, "cgt-owner", live.PrivateData.UpstreamTaskID)

	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 3000, user.Quota, "only the expired reservation comes back")

	var audits []model.VideoReconciliation
	require.NoError(t, db.Find(&audits).Error)
	require.Len(t, audits, 2, "one refund and one rescue")
	require.EqualValues(t, expired.ID, audits[0].TaskID)
	require.True(t, audits[0].ConfirmedFailure)
	require.EqualValues(t, recoverable.ID, audits[1].TaskID)
	require.False(t, audits[1].ConfirmedFailure)
	for _, audit := range audits {
		require.Zero(t, audit.AdminID, "both are system actions, not operator actions")
	}
}

func TestResolveUnconfirmedVideoSubmissionsIsDisabledByZero(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "0")
	task := deadlineTask(t, db, "task_deadline_disabled", time.Now().Add(-24*time.Hour).Unix(), "")

	require.NoError(t, ResolveUnconfirmedVideoSubmissions(context.Background()))

	var stored model.Task
	require.NoError(t, db.First(&stored, task.ID).Error)
	require.Equal(t, string(model.TaskStatusReconciling), string(stored.Status), "zero restores the old unbounded hold")
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 2000, user.Quota)
}

// The sweep must not trust the candidate row it read: a callback that lands
// between the read and the lock is the whole reason the refund re-checks.
func TestResolveUnconfirmedVideoSubmissionsSkipsATaskAttachedMidSweep(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "600")
	task := deadlineTask(t, db, "task_attached_mid_sweep", time.Now().Add(-time.Hour).Unix(), "")

	// The sweep's candidate read saw no upstream identity...
	var candidates []model.Task
	require.NoError(t, db.Select("id", "task_id", "private_data", "submit_time").
		Where("status = ?", model.TaskStatusReconciling).Find(&candidates).Error)
	require.Len(t, candidates, 1)
	require.Empty(t, candidates[0].PrivateData.UpstreamTaskID)

	// ...and a provider callback published it before the refund ran.
	_, attached, err := model.AttachVideoCallbackAcceptance(context.Background(), task.TaskID, "cgt-won-the-race", "provider callback")
	require.NoError(t, err)
	require.True(t, attached)

	_, result, err := model.RefundUnreconciledVideoTask(context.Background(), task.ID, "deadline expired")
	require.NoError(t, err)
	require.False(t, result.Won, "the identity arrived first")

	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 2000, user.Quota, "an attached generation keeps its reservation")
	var stored model.Task
	require.NoError(t, db.First(&stored, task.ID).Error)
	require.Equal(t, "cgt-won-the-race", stored.PrivateData.UpstreamTaskID)
}

// A reconciling task is excluded from polling, so an identity this deployment
// already recorded must be published by the sweep instead of hanging forever.
func TestResolveUnconfirmedVideoSubmissionsRescuesARecordedIdentity(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "600")
	task := deadlineTask(t, db, "task_rescue_me", time.Now().Add(-6*time.Hour).Unix(), "cgt-known-but-unpublished")

	require.NoError(t, ResolveUnconfirmedVideoSubmissions(context.Background()))

	var stored model.Task
	require.NoError(t, db.First(&stored, task.ID).Error)
	require.Equal(t, string(model.TaskStatusNotStart), string(stored.Status), "published, so polling can continue")
	var poll model.VideoPoll
	require.NoError(t, db.First(&poll, "task_id = ?", task.ID).Error)
	require.True(t, poll.Active)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 2000, user.Quota, "a rescue is not a refund")
}

// Every other terminal video path releases reference media; the sweep must too,
// or each timed-out submission leaks its uploads.
func TestResolveUnconfirmedVideoSubmissionsReleasesReferenceMedia(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "600")

	var released [][]string
	restore := SetReferenceVideoCleanupForTest(func(keys []string) bool {
		released = append(released, keys)
		return true
	})
	t.Cleanup(restore)

	task := deadlineTask(t, db, "task_release_media", time.Now().Add(-time.Hour).Unix(), "")
	require.NoError(t, db.Model(&model.Task{}).Where("id = ?", task.ID).
		Update("private_data", model.TaskPrivateData{
			WalletMarket: model.WalletMarketDomestic, VideoDispatchStarted: true,
			ReferenceVideoObjectKeys: []string{"transient/video/ref-a", "transient/video/ref-b"},
		}).Error)

	require.NoError(t, ResolveUnconfirmedVideoSubmissions(context.Background()))

	require.Len(t, released, 1)
	require.Equal(t, []string{"transient/video/ref-a", "transient/video/ref-b"}, released[0])
}

func TestDeadlineSweepPassesQueuedFaceRejectionsToReachExpiredSends(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "600")
	now := time.Now().Unix()
	queued := make([]model.Task, 201)
	for i := range queued {
		queued[i] = model.Task{TaskID: fmt.Sprintf("queued-face-%d", i), Platform: "54", UserId: 1, Status: model.TaskStatusSubmitting, SubmitTime: now - 7200, PrivateData: model.TaskPrivateData{VideoFaceRejection: "InputImageSensitiveContentDetected.PrivacyInformation"}}
	}
	require.NoError(t, db.Create(&queued).Error)
	expired := deadlineTask(t, db, "past-queued-face", now-3600, "")
	require.NoError(t, ResolveUnconfirmedVideoSubmissions(context.Background()))
	var stored model.Task
	require.NoError(t, db.First(&stored, expired.ID).Error)
	require.EqualValues(t, model.TaskStatusFailure, stored.Status, "recoverable work must not starve later expired unknown sends")
}

func TestResolveUnconfirmedVideoSubmissionsHandlesSyncImageRescueAndDeadline(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "600")
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}))
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 1, Key: "deadline-token", Status: common.TokenStatusEnabled, RemainQuota: 5000, ExpiredTime: -1}).Error)
	now := time.Now().Unix()

	// 1. Durable VOD sync_image with a recorded upstream identity: rescued into IN_PROGRESS and pollable.
	vodRecoverable := model.Task{
		TaskID: "vod-image-rescue", Platform: constant.TaskPlatformSyncImage, UserId: 1, ChannelId: 343, Quota: 1000,
		Status: model.TaskStatusReconciling, Progress: "0%", SubmitTime: now - 3600,
		PrivateData: model.TaskPrivateData{
			TokenId: 2, WalletMarket: model.WalletMarketDomestic, WalletPreConsumed: 1000,
			UpstreamTaskID: "vod-task-123",
			ImageRecovery:  &model.ImageRecovery{OutputCount: 1, RequestID: "req-vod-rescue"},
		},
	}
	require.NoError(t, db.Create(&vodRecoverable).Error)

	// 2. Synchronous managed sync_image without ImageRecovery that recorded an upstream identity
	// before timing out and was already refunded by Relay: closes to FAILURE at the deadline
	// without double-refunding the wallet, and projects as failed instead of unknown.
	caller := MediaTaskCaller{UserID: 1, TokenID: 2, Market: model.WalletMarketDomestic}
	syncUnknown := model.Task{
		TaskID: "sync-image-unknown-with-id", Platform: constant.TaskPlatformSyncImage, UserId: 1, ChannelId: 343, Quota: 0,
		Status: model.TaskStatusReconciling, Progress: "0%", SubmitTime: now - 3600,
		PrivateData: model.TaskPrivateData{
			TokenId: 2, WalletMarket: model.WalletMarketDomestic, MediaProtocol: ManagedMediaProtocolV1,
			MediaDispatchStarted: true, MediaDispatchStartedAt: now - 3600,
			OriginalReservedQuota: 1000, WalletPreConsumed: 1000, BillingState: model.TaskBillingRefunded,
			UpstreamTaskID: "seedream-task-456",
		},
	}
	require.NoError(t, db.Create(&syncUnknown).Error)
	submission := model.ImageSubmission{
		ID: ImageSubmissionIdentity(caller, "sync-unknown-ref"), MediaProtocol: ManagedMediaProtocolV1,
		TaskID: syncUnknown.TaskID, RequestID: "req-sync-unknown", CreatedAt: now - 3600, ResponseCode: 0,
	}
	require.NoError(t, db.Create(&submission).Error)

	require.NoError(t, ResolveUnconfirmedVideoSubmissions(context.Background()))
	// A second sweep must be a no-op and not insert duplicate reconciliation rows.
	require.NoError(t, ResolveUnconfirmedVideoSubmissions(context.Background()))

	var rescued model.Task
	require.NoError(t, db.First(&rescued, vodRecoverable.ID).Error)
	require.Equal(t, string(model.TaskStatusInProgress), string(rescued.Status))
	var poll model.VideoPoll
	require.NoError(t, db.First(&poll, "task_id = ?", vodRecoverable.ID).Error)
	require.True(t, poll.Active)
	require.Zero(t, poll.LeaseUntil)

	var closedSync model.Task
	require.NoError(t, db.First(&closedSync, syncUnknown.ID).Error)
	require.Equal(t, string(model.TaskStatusFailure), string(closedSync.Status))
	require.Equal(t, model.TaskBillingRefunded, closedSync.PrivateData.BillingState)

	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 2000, user.Quota, "already-refunded synchronous image task must not double-refund, and rescued VOD task keeps its reservation")

	projection, err := ResolveManagedImageTask(context.Background(), caller, "sync-unknown-ref")
	require.NoError(t, err)
	require.Equal(t, "failed", projection.Status)
	require.Equal(t, model.TaskBillingRefunded, projection.BillingState)
	require.NotNil(t, projection.Error)
	require.Equal(t, "media_generation_failed", projection.Error.Code)

	var audits []model.VideoReconciliation
	require.NoError(t, db.Order("task_id").Find(&audits).Error)
	require.Len(t, audits, 2)
}
