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
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupVideoBatchLogDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedis := common.RedisEnabled
	previousConsume := common.LogConsumeEnabled
	common.RedisEnabled = false
	common.LogConsumeEnabled = true
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.UserWallet{}, &model.Token{}, &model.Channel{}, &model.Task{}, &model.Log{},
		&model.VideoSubmission{}, &model.VideoBatch{}, &model.VideoBatchItem{}, &model.VideoSubmitPlan{},
		&model.VideoQuotaProjection{}, &model.QuotaData{}, &model.VideoPoll{}, &model.VideoPollChannel{},
		&model.VideoDelivery{}, &model.ImageTransfer{},
	))
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedis
		common.LogConsumeEnabled = previousConsume
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// A batch settles and reports item by item: the finished item's receipt must not
// mark a still-running item as reported, and every item keeps its own task id in
// the log history.
func TestPublishVideoBatchLogsKeepsPerItemProgress(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "owner", Quota: 5000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 1, Name: "video-token", Key: "sk-test-key", Status: common.TokenStatusEnabled}).Error)

	finished := model.Task{TaskID: "task_a", UserId: 1, ChannelId: 343, Group: "seedance", Quota: 800, Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{TokenId: 2, FundingRequestID: "task_a", OriginalReservedQuota: 1000, BillingAppliedDelta: -200}}
	waiting := model.Task{TaskID: "task_b", UserId: 1, ChannelId: 343, Group: "seedance", Quota: 1000, Status: model.TaskStatusSubmitting,
		PrivateData: model.TaskPrivateData{TokenId: 2, FundingRequestID: "task_b", OriginalReservedQuota: 1000}}
	require.NoError(t, db.Create(&finished).Error)
	require.NoError(t, db.Create(&waiting).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{ID: "sub-batch", TaskID: finished.ID, Market: "domestic", RequestID: "req-batch", ReservedQuota: 2000, LogVersion: 1}).Error)

	batch := model.VideoBatch{ID: "batch_logs", SubmissionID: "sub-batch", UserID: 1, RequestedCount: 2}
	items := []model.VideoBatchItem{
		{ItemIndex: 0, TaskID: finished.ID, PublicTaskID: "task_a"},
		{ItemIndex: 1, TaskID: waiting.ID, PublicTaskID: "task_b"},
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.CreateVideoBatchWithDB(tx, &batch, items)
	}))

	require.NoError(t, PublishVideoSubmissionLogs(ctx, "sub-batch"))

	var logs []model.Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	type logEntry struct {
		content string
		quota   int
		taskID  string
	}
	entries := make([]logEntry, 0, len(logs))
	for _, row := range logs {
		other, err := common.StrToMap(row.Other)
		require.NoError(t, err)
		entries = append(entries, logEntry{content: row.Content, quota: row.Quota, taskID: fmt.Sprint(other["task_id"])})
	}
	require.Equal(t, []logEntry{
		// Reserved 1000, accepted at 800, final cost 600: each stage reports its
		// own delta, so the history of one item adds up on its own.
		{content: "视频任务预扣", quota: 1000, taskID: "task_a"},
		{content: "视频任务提交额度调整", quota: 200, taskID: "task_a"},
		{content: "视频任务最终费用调整", quota: 200, taskID: "task_a"},
		{content: "视频任务预扣", quota: 1000, taskID: "task_b"},
	}, entries)

	var stored []model.VideoBatchItem
	require.NoError(t, db.Order("item_index").Find(&stored).Error)
	require.Len(t, stored, 2)
	require.Equal(t, 3, stored[0].PublishedLogVersion, "the finished item is fully reported")
	require.Equal(t, 1, stored[1].PublishedLogVersion, "the running item keeps its own progress")

	// Publishing again changes nothing: progress gates the work, and the log
	// history is keyed per task.
	before := len(logs)
	require.NoError(t, PublishVideoSubmissionLogs(ctx, "sub-batch"))
	var after int64
	require.NoError(t, db.Model(&model.Log{}).Count(&after).Error)
	require.Equal(t, int64(before), after)
}

func TestPublishVideoSubmissionLogsWaitsForFalUpscaleInvoiceSettlement(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "owner", Quota: 5000000}).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 5000000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 1, Name: "upscale-token", Key: "sk-upscale-key", Status: common.TokenStatusEnabled, RemainQuota: 5000000}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 445, Type: constant.ChannelTypeFal, Name: "fal"}).Error)

	// Topaz marks the task SUCCESS when generation completes, while BillingState
	// remains empty until the deferred supplier invoice reconciles.
	// Reserved $0.60 * 6.7814 * 2.0 = ¥8.13768 (4,068,840 quota).
	task := model.Task{
		SiteMarket: model.WalletMarketEnterprise,
		TaskID:     "task_topaz_deferred", Platform: constant.TaskPlatformFalUpscale,
		UserId: 1, ChannelId: 445, Group: "企业", Quota: 4068840,
		Action: "upscale_video", Status: model.TaskStatusSuccess,
		Properties: model.Properties{OriginModelName: "topaz-starlight-fast-2"},
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
			TokenId:      2, FundingRequestID: "task_topaz_deferred",
			UpstreamTaskID:        "fal-req-topaz",
			VideoSubmissionID:     "sub-topaz",
			ResultObjectKey:       "videos/ready.mp4",
			VideoDeliveryState:    "ready",
			OriginalReservedQuota: 4068840, WalletPreConsumed: 4068840,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: "topaz-starlight-fast-2",
				BillingCurrency: "CNY",
				VideoSecondBilling: map[string]any{
					"billing_mode": "fal_invoice",
					"usd_cny":      6.7814,
					"markup":       2.0,
				},
			},
		},
	}
	require.NoError(t, db.Create(&task).Error)
	require.True(t, task.FalUpscaleInvoicePending())
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub-topaz", TaskID: task.ID, Market: "enterprise",
		RequestID: "req-topaz", ReservedQuota: 4068840, AcceptedQuota: 4068840, LogVersion: 2,
	}).Error)

	// Running log recovery before invoice reconciliation must only publish up to
	// acceptance (version 2) and must not seal version 3 prematurely.
	require.NoError(t, PublishVideoSubmissionLogs(ctx, "sub-topaz"))
	var sub model.VideoSubmission
	require.NoError(t, db.First(&sub, "id = ?", "sub-topaz").Error)
	require.Equal(t, 2, sub.PublishedLogVersion)

	var logs []model.Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, "超分任务预扣（按供应商账单计费）", logs[0].Content)
	require.Equal(t, 4068840, logs[0].Quota)

	// Settle through the real FinalizePolledTaskBilling -> FinalizeTaskBilling ->
	// RecordTaskBillingCommit path with a $0.40 supplier invoice (2,712,560 quota),
	// exercising the production refund branch (-1,356,280 adjustment).
	invoiceNanoUSD := int64(400_000_000)
	result := &rc.TaskInfo{
		TaskID:                 "fal-req-topaz",
		Status:                 string(model.TaskStatusSuccess),
		SupplierInvoiceNanoUSD: &invoiceNanoUSD,
	}
	won, err := FinalizePolledTaskBilling(ctx, nil, &task, model.TaskStatusSuccess, result)
	require.NoError(t, err)
	require.True(t, won)

	require.NoError(t, db.First(&sub, "id = ?", "sub-topaz").Error)
	require.Equal(t, 3, sub.PublishedLogVersion)

	require.NoError(t, db.Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	require.Equal(t, "超分任务最终费用调整（按供应商账单计费）", logs[1].Content)
	require.Equal(t, model.LogTypeRefund, logs[1].Type)
	require.Equal(t, 1356280, logs[1].Quota)
}

func TestRecoverVideoSubmissionLogsSkipsPendingFalUpscaleInvoicesWithoutStarvation(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	now := time.Now()
	oldFinish := now.Add(-10 * time.Minute).Unix()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "owner", Quota: 5000000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 1, Name: "upscale-token", Key: "sk-upscale-key", Status: common.TokenStatusEnabled}).Error)

	// Seed 105 invoice-pending Topaz tasks whose acceptance logs (version 2) are
	// already published; they must neither count as BillingLogBacklog nor consume
	// the 100-row recovery scan budget.
	for i := 0; i < 105; i++ {
		pendingTask := model.Task{
			TaskID: fmt.Sprintf("task_pending_%03d", i), Platform: constant.TaskPlatformFalUpscale,
			UserId: 1, ChannelId: 445, Group: "企业", Quota: 678140,
			Action: "upscale_video", Status: model.TaskStatusSuccess, FinishTime: oldFinish,
			Properties:  model.Properties{OriginModelName: "topaz-starlight-fast-2"},
			PrivateData: model.TaskPrivateData{TokenId: 2, FundingRequestID: fmt.Sprintf("task_pending_%03d", i), OriginalReservedQuota: 678140},
		}
		require.NoError(t, db.Create(&pendingTask).Error)
		require.NoError(t, db.Create(&model.VideoSubmission{
			ID: fmt.Sprintf("sub_pending_%03d", i), TaskID: pendingTask.ID, Market: "enterprise",
			RequestID: fmt.Sprintf("req_pending_%03d", i), CreatedAt: int64(100 + i), UpdatedAt: int64(100 + i),
			ReservedQuota: 678140, AcceptedQuota: 678140, LogVersion: 2, PublishedLogVersion: 2,
		}).Error)
	}

	// Seed a 106th submission after all 105 pending rows whose task failed and
	// genuinely owes its version-3 terminal refund log.
	failedTask := model.Task{
		TaskID: "task_failed_106", Platform: constant.TaskPlatformFalUpscale,
		UserId: 1, ChannelId: 445, Group: "企业", Quota: 0,
		Action: "upscale_video", Status: model.TaskStatusFailure, FinishTime: oldFinish,
		Properties: model.Properties{OriginModelName: "topaz-starlight-fast-2"},
		PrivateData: model.TaskPrivateData{
			TokenId: 2, FundingRequestID: "task_failed_106",
			OriginalReservedQuota: 678140, BillingState: model.TaskBillingRefunded, BillingAppliedDelta: -678140,
		},
	}
	require.NoError(t, db.Create(&failedTask).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub_failed_106", TaskID: failedTask.ID, Market: "enterprise",
		RequestID: "req_failed_106", CreatedAt: 500, UpdatedAt: oldFinish,
		ReservedQuota: 678140, AcceptedQuota: 678140, LogVersion: 2, PublishedLogVersion: 2,
	}).Error)

	health, err := model.ReadVideoHealth(ctx, now)
	require.NoError(t, err)
	require.Equal(t, int64(1), health.BillingLogBacklog)

	require.NoError(t, RecoverVideoSubmissionLogs(ctx))

	var recovered model.VideoSubmission
	require.NoError(t, db.First(&recovered, "id = ?", "sub_failed_106").Error)
	require.Equal(t, 3, recovered.PublishedLogVersion)

	health, err = model.ReadVideoHealth(ctx, now)
	require.NoError(t, err)
	require.Zero(t, health.BillingLogBacklog)
}

func TestPublishVideoSubmissionLogsHandlesPostSettlementDeliveryRefund(t *testing.T) {
	for _, tc := range []struct {
		name            string
		reservedQuota   int
		settledQuota    int
		wantLogCount    int
		wantRefundQuota int
	}{
		{name: "zero-initial-delta", reservedQuota: 500000, settledQuota: 500000, wantLogCount: 2, wantRefundQuota: 500000},
		{name: "nonzero-initial-delta", reservedQuota: 500000, settledQuota: 300000, wantLogCount: 3, wantRefundQuota: 300000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupVideoBatchLogDB(t)
			ctx := context.Background()
			require.NoError(t, db.Create(&model.User{Id: 1, Username: "owner", Quota: 5000000}).Error)
			require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 1, Name: "mps-token", Key: "sk-mps-key", Status: common.TokenStatusEnabled}).Error)

			task := model.Task{
				TaskID: "task_mps_" + tc.name, Platform: constant.TaskPlatformMPSSubtitleErase,
				UserId: 1, ChannelId: 527, Group: "企业", Quota: tc.settledQuota,
				Action: "video_watermark_erase", Status: model.TaskStatusSuccess, FinishTime: time.Now().Unix(),
				Properties: model.Properties{OriginModelName: "video-watermark-erase"},
				PrivateData: model.TaskPrivateData{
					TokenId: 2, FundingRequestID: "req-" + tc.name, VideoSubmissionID: "sub-" + tc.name,
					OriginalReservedQuota: int64(tc.reservedQuota),
					BillingState:          model.TaskBillingSettled,
					BillingAppliedDelta:   int64(tc.settledQuota - tc.reservedQuota),
				},
			}
			require.NoError(t, db.Create(&task).Error)
			require.NoError(t, db.Create(&model.VideoSubmission{
				ID: "sub-" + tc.name, TaskID: task.ID, Market: "enterprise",
				RequestID: "req-" + tc.name, CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
				ReservedQuota: tc.reservedQuota, AcceptedQuota: tc.reservedQuota, LogVersion: 2, PublishedLogVersion: 0,
			}).Error)

			require.NoError(t, PublishVideoSubmissionLogs(ctx, "sub-"+tc.name))
			var sub model.VideoSubmission
			require.NoError(t, db.First(&sub, "id = ?", "sub-"+tc.name).Error)
			require.Equal(t, 3, sub.PublishedLogVersion)

			// Simulate post-settlement permanent delivery failure + wallet refund.
			task.Status = model.TaskStatusFailure
			task.Quota = 0
			task.PrivateData.BillingState = model.TaskBillingRefunded
			task.PrivateData.BillingAppliedDelta = int64(-tc.settledQuota)
			task.PrivateData.VideoDeliveryState = "failed"
			require.NoError(t, db.Save(&task).Error)

			// Verify RecoverVideoSubmissionLogs picks up version-4 delivery refunds.
			require.NoError(t, RecoverVideoSubmissionLogs(ctx))
			require.NoError(t, db.First(&sub, "id = ?", "sub-"+tc.name).Error)
			require.Equal(t, 4, sub.PublishedLogVersion)

			var logs []model.Log
			require.NoError(t, db.Order("id").Find(&logs).Error)
			require.Len(t, logs, tc.wantLogCount)
			last := logs[len(logs)-1]
			require.Equal(t, model.LogTypeRefund, last.Type)
			require.Equal(t, tc.wantRefundQuota, last.Quota)
			require.NotNil(t, last.BillingKey)
			require.Equal(t, "video-delivery-refund:"+task.TaskID, *last.BillingKey)
			require.Contains(t, last.Content, "去水印任务交付失败退款")

			// Net journaled quota across all rows must equal 0.
			net := 0
			for _, l := range logs {
				if l.Type == model.LogTypeConsume {
					net += l.Quota
				} else if l.Type == model.LogTypeRefund {
					net -= l.Quota
				}
			}
			require.Zero(t, net)
		})
	}
}

func TestRecoverVideoSubmissionLogsCoversAllThreeSplitBranches(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "owner", Quota: 5000000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 1, Name: "vid-token", Key: "sk-vid-key", Status: common.TokenStatusEnabled}).Error)

	// Branch 1: log_version > published_log_version (accepted, still running).
	t1 := model.Task{
		TaskID: "task_split_lag", Platform: constant.TaskPlatform("54"),
		UserId: 1, ChannelId: 343, Group: "企业", Quota: 1000, Status: model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{TokenId: 2, FundingRequestID: "req-lag", OriginalReservedQuota: 1000},
	}
	require.NoError(t, db.Create(&t1).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub-lag", TaskID: t1.ID, Market: "enterprise", RequestID: "req-lag",
		CreatedAt: now - 30, UpdatedAt: now - 30, ReservedQuota: 1000, AcceptedQuota: 1000,
		LogVersion: 2, PublishedLogVersion: 0,
	}).Error)

	// Branch 2: published_log_version < 3 and terminal task ready.
	t2 := model.Task{
		TaskID: "task_split_term", Platform: constant.TaskPlatform("54"),
		UserId: 1, ChannelId: 343, Group: "企业", Quota: 800, Status: model.TaskStatusSuccess, FinishTime: now - 20,
		PrivateData: model.TaskPrivateData{TokenId: 2, FundingRequestID: "req-term", OriginalReservedQuota: 1000, BillingState: model.TaskBillingSettled, BillingAppliedDelta: -200},
	}
	require.NoError(t, db.Create(&t2).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub-term", TaskID: t2.ID, Market: "enterprise", RequestID: "req-term",
		CreatedAt: now - 20, UpdatedAt: now - 20, ReservedQuota: 1000, AcceptedQuota: 1000,
		LogVersion: 2, PublishedLogVersion: 2,
	}).Error)

	// Branch 3: published_log_version < 4 and post-settlement delivery refund ready.
	t3 := model.Task{
		TaskID: "task_split_refund", Platform: constant.TaskPlatform("54"),
		UserId: 1, ChannelId: 343, Group: "企业", Quota: 0, Status: model.TaskStatusFailure, FinishTime: now - 10,
		PrivateData: model.TaskPrivateData{TokenId: 2, FundingRequestID: "req-refund", OriginalReservedQuota: 1000, BillingState: model.TaskBillingRefunded, BillingAppliedDelta: -1000, VideoDeliveryState: "failed"},
	}
	require.NoError(t, db.Create(&t3).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub-refund", TaskID: t3.ID, Market: "enterprise", RequestID: "req-refund",
		CreatedAt: now - 10, UpdatedAt: now - 10, ReservedQuota: 1000, AcceptedQuota: 1000,
		LogVersion: 2, PublishedLogVersion: 3,
	}).Error)

	// Rejected row with task_id = 0 must be ignored cleanly.
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub-rejected", TaskID: 0, Market: "enterprise", RequestID: "req-rej",
		CreatedAt: now - 5, UpdatedAt: now - 5, ReservedQuota: 0, AcceptedQuota: 0,
		LogVersion: 0, PublishedLogVersion: 0, State: "rejected",
	}).Error)

	// Run twice to confirm idempotency and zero duplicate receipts.
	require.NoError(t, RecoverVideoSubmissionLogs(ctx))
	var firstLogs []model.Log
	require.NoError(t, db.Find(&firstLogs).Error)
	require.NoError(t, RecoverVideoSubmissionLogs(ctx))
	var secondLogs []model.Log
	require.NoError(t, db.Find(&secondLogs).Error)
	require.Len(t, secondLogs, len(firstLogs))

	var s1, s2, s3, sRej model.VideoSubmission
	require.NoError(t, db.First(&s1, "id = ?", "sub-lag").Error)
	require.NoError(t, db.First(&s2, "id = ?", "sub-term").Error)
	require.NoError(t, db.First(&s3, "id = ?", "sub-refund").Error)
	require.NoError(t, db.First(&sRej, "id = ?", "sub-rejected").Error)
	require.Equal(t, 2, s1.PublishedLogVersion)
	require.Equal(t, 3, s2.PublishedLogVersion)
	require.Equal(t, 4, s3.PublishedLogVersion)
	require.Equal(t, 0, sRej.PublishedLogVersion)
}
