package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestVideoSubmissionBillingLogsFillQuotaDataOnce(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&QuotaData{}, &VideoQuotaProjection{}))
	common.DataExportEnabled = true
	CacheQuotaDataLock.Lock()
	previous := CacheQuotaData
	CacheQuotaData = make(map[string]*QuotaData)
	CacheQuotaDataLock.Unlock()
	t.Cleanup(func() {
		CacheQuotaDataLock.Lock()
		CacheQuotaData = previous
		CacheQuotaDataLock.Unlock()
	})

	submittedAt := int64(1788920331)
	other := map[string]interface{}{"video_submission": true, "is_task": true, "task_id": "task_video"}
	require.NoError(t, RecordTaskBillingLogOnce(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeConsume, Content: "视频任务预扣",
		ChannelId: 343, ModelName: "seedance-2.5", Quota: 1000, Group: "default",
		Other: other, Market: "domestic", RequestID: "task_video", SubmittedAt: submittedAt,
	}, "video-reserve:task_video"))
	require.NoError(t, RecordTaskBillingLogOnce(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeRefund, Content: "视频任务最终费用调整",
		ChannelId: 343, ModelName: "seedance-2.5", Quota: 300, Group: "default",
		Other: other, Market: "domestic", RequestID: "task_video", SubmittedAt: submittedAt,
	}, "video-terminal:task_video"))
	// Idempotent republish must not double-count the dashboard.
	require.NoError(t, RecordTaskBillingLogOnce(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeConsume, Content: "视频任务预扣",
		ChannelId: 343, ModelName: "seedance-2.5", Quota: 1000, Group: "default",
		Other: other, Market: "domestic", RequestID: "task_video", SubmittedAt: submittedAt,
	}, "video-reserve:task_video"))

	rows, err := GetAllQuotaDates(0, submittedAt+3600, "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "seedance-2.5", rows[0].ModelName)
	require.Equal(t, 700, rows[0].Quota)
	require.Equal(t, 1, rows[0].Count)
	require.Equal(t, submittedAt-submittedAt%3600, rows[0].CreatedAt)

	var logs []Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	require.Equal(t, LogTypeConsume, logs[0].Type)
	require.Equal(t, 1000, logs[0].Quota)
	require.Equal(t, LogTypeRefund, logs[1].Type)
	require.Equal(t, 300, logs[1].Quota)
}

func TestVideoQuotaExportSurvivesLogConflictWithoutProjection(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&QuotaData{}, &VideoQuotaProjection{}))
	common.DataExportEnabled = true

	submittedAt := int64(1788920331)
	key := "video-reserve:task_recover"
	require.NoError(t, db.Create(&Log{
		UserId: 1, Username: "root", Type: LogTypeConsume, ModelName: "seedance-2.5",
		Quota: 1000, RequestId: "task_recover", Market: WalletMarketDomestic,
		BillingKey: &key, CreatedAt: submittedAt,
	}).Error)

	require.NoError(t, RecordTaskBillingLogOnce(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeConsume, Content: "视频任务预扣",
		ChannelId: 343, ModelName: "seedance-2.5", Quota: 1000, Group: "default",
		Other: map[string]interface{}{"video_submission": true, "is_task": true},
		Market: "domestic", RequestID: "task_recover", SubmittedAt: submittedAt,
	}, key))

	rows, err := GetAllQuotaDates(0, submittedAt+3600, "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 1000, rows[0].Quota)
	require.Equal(t, 1, rows[0].Count)
}

func TestVideoAcceptConsumeDoesNotIncreaseRequestCount(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&QuotaData{}, &VideoQuotaProjection{}))
	common.DataExportEnabled = true

	submittedAt := int64(1788920331)
	other := map[string]interface{}{"video_submission": true, "is_task": true, "task_id": "task_accept"}
	require.NoError(t, RecordTaskBillingLogOnce(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeConsume, Content: "视频任务预扣",
		ChannelId: 343, ModelName: "seedance-2.5", Quota: 1000, Group: "default",
		Other: other, Market: "domestic", RequestID: "task_accept", SubmittedAt: submittedAt,
	}, "video-reserve:task_accept"))
	require.NoError(t, RecordTaskBillingLogOnce(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeConsume, Content: "视频任务提交额度调整",
		ChannelId: 343, ModelName: "seedance-2.5", Quota: 200, Group: "default",
		Other: other, Market: "domestic", RequestID: "task_accept", SubmittedAt: submittedAt,
	}, "video-accept:task_accept"))

	rows, err := GetAllQuotaDates(0, submittedAt+3600, "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 1200, rows[0].Quota)
	require.Equal(t, 1, rows[0].Count)
}

func TestRegularTaskBillingLogsDoNotExportQuotaData(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&QuotaData{}, &VideoQuotaProjection{}))
	common.DataExportEnabled = true
	CacheQuotaDataLock.Lock()
	previous := CacheQuotaData
	CacheQuotaData = make(map[string]*QuotaData)
	CacheQuotaDataLock.Unlock()
	t.Cleanup(func() {
		CacheQuotaDataLock.Lock()
		CacheQuotaData = previous
		CacheQuotaDataLock.Unlock()
	})

	RecordTaskBillingLog(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeRefund, Content: "settled",
		ChannelId: 343, ModelName: "suno", Quota: 400, Group: "default",
		Other: map[string]interface{}{"task_id": "task_suno", "actual_quota": 0},
		Market: "domestic", RequestID: "task_suno",
	})
	rows, err := GetAllQuotaDates(0, common.GetTimestamp()+3600, "")
	require.NoError(t, err)
	require.Empty(t, rows)
	var n int64
	require.NoError(t, db.Model(&Log{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
}

func TestSyncImageBillingLogFillsQuotaDataOnce(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&QuotaData{}, &VideoQuotaProjection{}))
	common.DataExportEnabled = true

	submittedAt := int64(1788920331)
	other := map[string]interface{}{"is_task": true, "task_id": "task_img_1", "billing_state": "settled"}
	require.NoError(t, RecordTaskBillingLogOnce(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeConsume, Content: "图片生成完成",
		ChannelId: 460, ModelName: "gpt-image-2.6", Quota: 150000, Group: "企业",
		Other: other, Market: WalletMarketEnterprise, RequestID: "req_img_1", SubmittedAt: submittedAt,
	}, "sync-image:task_img_1"))
	// Replay must be idempotent and never double-count quota_data.
	require.NoError(t, RecordTaskBillingLogOnce(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeConsume, Content: "图片生成完成",
		ChannelId: 460, ModelName: "gpt-image-2.6", Quota: 150000, Group: "企业",
		Other: other, Market: WalletMarketEnterprise, RequestID: "req_img_1", SubmittedAt: submittedAt,
	}, "sync-image:task_img_1"))
	// Refunded sync-image task (quota=0) must not create a quota_data row.
	require.NoError(t, RecordTaskBillingLogOnce(RecordTaskBillingLogParams{
		UserId: 1, LogType: LogTypeConsume, Content: "图片生成失败，原预扣已退回。",
		ChannelId: 460, ModelName: "midjourney-v8.2", Quota: 0, Group: "企业",
		Other: map[string]interface{}{"is_task": true, "task_id": "task_img_fail", "billing_state": "refunded"},
		Market: WalletMarketEnterprise, RequestID: "req_img_fail", SubmittedAt: submittedAt,
	}, "sync-image:task_img_fail"))

	rows, err := GetAllQuotaDates(0, submittedAt+3600, "", WalletMarketEnterprise)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "gpt-image-2.6", rows[0].ModelName)
	require.Equal(t, WalletMarketEnterprise, rows[0].Market)
	require.Equal(t, 150000, rows[0].Quota)
	require.Equal(t, 1, rows[0].Count)
	require.Equal(t, submittedAt-submittedAt%3600, rows[0].CreatedAt)
}
