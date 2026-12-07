package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTaskUsageViewPaginationAndJournalUnchanged(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	for i, state := range []string{TaskBillingSettled, TaskBillingRefunded, "", TaskBillingSettled} {
		request := []string{"success", "failure", "pending", "equal"}[i]
		actual := []int{40, 0, 100, 100}[i]
		task := Task{TaskID: request, UserId: 2, ChannelId: 343, Group: "seedance", Quota: actual, Status: TaskStatusSuccess,
			PrivateData: TaskPrivateData{FundingRequestID: request, TokenId: 9, BillingState: state, BillingAppliedDelta: int64(actual - 100)}}
		if i == 1 {
			task.Status = TaskStatusFailure
		}
		task.SetData(map[string]interface{}{"usage": map[string]int{"total_tokens": 108900}})
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, db.Create(&Log{UserId: 2, ChannelId: 343, TokenId: 9, Group: "seedance", RequestId: request, Type: LogTypeConsume, Quota: 100, Other: `{"is_task":true}`}).Error)
		if actual < 100 {
			require.NoError(t, db.Create(&Log{UserId: 2, ChannelId: 343, TokenId: 9, Group: "seedance", RequestId: request, Type: LogTypeRefund, Quota: 100 - actual, Other: common.MapToJsonStr(map[string]interface{}{"task_id": request, "actual_quota": actual})}).Error)
		}
	}
	for page, want := range []int{100, 100, 0, 40} {
		rows, total, err := GetUserUsageLogs(2, 0, 0, 0, "", "", page, 1, "", "", false)
		require.NoError(t, err)
		require.EqualValues(t, 4, total)
		require.Len(t, rows, 1)
		require.Equal(t, want, rows[0].Quota)
		other, _ := common.StrToMap(rows[0].Other)
		require.Equal(t, []string{"completed", "pending", "failed", "completed"}[page], other["task_usage_state"])
	}
	rows, total, err := GetUserLogs(2, 0, 0, 0, "", "", 0, 20, "", "", false)
	require.NoError(t, err)
	require.EqualValues(t, 6, total)
	require.Len(t, rows, 6)
	var sum int
	for _, row := range rows {
		if row.Type == LogTypeRefund {
			sum -= row.Quota
		} else {
			sum += row.Quota
		}
	}
	require.Equal(t, 240, sum)
	// Adjustment-shaped rows are not receipts, even when they have no matching
	// reservation. They remain in the raw journal.
	require.NoError(t, db.Create(&Log{UserId: 3, ChannelId: 343, TokenId: 9, RequestId: "success", Type: LogTypeRefund, Quota: 7, Other: `{"task_id":"success","actual_quota":0}`}).Error)
	rows, total, err = GetUserUsageLogs(3, 0, 0, 0, "", "", 0, 20, "", "", false)
	require.NoError(t, err)
	require.EqualValues(t, 0, total)
	require.Empty(t, rows)
	rows, total, err = GetUserLogs(3, 0, 0, 0, "", "", 0, 20, "", "", false)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, 7, rows[0].Quota)
	// Pruned task: the original journal still supplies the correct net receipt.
	require.NoError(t, db.Where("task_id = ?", "success").Delete(&Task{}).Error)
	rows, _, err = GetUserUsageLogs(2, 0, 0, 0, "", "", 0, 20, "", "success", false)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 40, rows[0].Quota)
}

func TestTaskUsageReceiptUsesPaidNetAcrossCompensation(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	for _, tc := range []struct {
		name                                string
		quota, shortfall, latestDelta, want int
	}{
		{"late-refund", 0, 0, -40, 0},
		{"unfunded-overrun", 200, 50, 50, 150},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := Task{TaskID: tc.name, UserId: 2, ChannelId: 343, Group: "seedance", Quota: tc.quota, Status: TaskStatusSuccess, PrivateData: TaskPrivateData{TokenId: 9, FundingRequestID: tc.name, BillingState: TaskBillingSettled, BillingAppliedDelta: int64(tc.latestDelta), BillingShortfallQuota: int64(tc.shortfall)}}
			if tc.quota == 0 {
				task.Status = TaskStatusFailure
				task.PrivateData.BillingState = TaskBillingRefunded
			}
			require.NoError(t, db.Create(&task).Error)
			log := &Log{UserId: 2, ChannelId: 343, TokenId: 9, Group: "seedance", Type: LogTypeConsume, RequestId: tc.name, Quota: 100, Other: `{"is_task":true}`}
			require.NoError(t, projectTaskUsageLogs([]*Log{log}))
			require.Equal(t, tc.want, log.Quota)
			other, _ := common.StrToMap(log.Other)
			require.EqualValues(t, tc.want-100, other["task_adjustment_quota"])
		})
	}
}

func TestVideoSubmissionReceiptsFoldRefundsAndAccountSummary(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	for i, name := range []string{"complete", "failed", "pending"} {
		state, actual, status := TaskBillingSettled, 40, TaskStatusSuccess
		if i == 1 {
			state, actual, status = TaskBillingRefunded, 0, TaskStatusFailure
		}
		if i == 2 {
			state, actual, status = "", 100, TaskStatusInProgress
		}
		task := Task{TaskID: name, UserId: 2, ChannelId: 343, Group: "企业", Quota: actual, Status: TaskStatus(status), PrivateData: TaskPrivateData{WalletMarket: WalletMarketEnterprise, TokenId: 9, FundingRequestID: name, BillingState: state}}
		task.SetData(map[string]interface{}{"usage": map[string]int{"total_tokens": 83485}})
		require.NoError(t, db.Create(&task).Error)
		other := common.MapToJsonStr(map[string]interface{}{"video_submission": true, "task_id": name})
		reserveKey := "video-reserve:" + name
		require.NoError(t, db.Create(&Log{UserId: 2, ChannelId: 343, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, CreatedAt: 1000, RequestId: name, Type: LogTypeConsume, Quota: 100, Other: other, BillingKey: &reserveKey}).Error)
		acceptKey := "video-accept:" + name
		require.NoError(t, db.Create(&Log{UserId: 2, ChannelId: 343, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, CreatedAt: 1001, RequestId: name, Type: LogTypeConsume, Quota: 0, Other: other, BillingKey: &acceptKey}).Error)
		if actual < 100 {
			key := "video-terminal:" + name
			require.NoError(t, db.Create(&Log{UserId: 2, ChannelId: 343, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, CreatedAt: 1002, RequestId: name, Type: LogTypeRefund, Quota: 100 - actual, Other: other, BillingKey: &key}).Error)
		}
		if i == 1 {
			require.NoError(t, db.Create(&Log{UserId: 2, ChannelId: 343, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, CreatedAt: 1000, RequestId: name, Type: LogTypeError, Other: `{}`}).Error)
		}
	}
	require.NoError(t, db.Create(&Log{UserId: 2, Market: WalletMarketEnterprise, Type: LogTypeTopup, Quota: 900, CreatedAt: 1000}).Error)
	rows, total, err := GetUserUsageLogs(2, 0, 0, 0, "", "", 0, 30, "", "", false, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 3, total)
	require.Len(t, rows, 3)
	for _, row := range rows {
		require.Equal(t, LogTypeConsume, row.Type)
		require.Equal(t, map[string]int{"complete": 40, "failed": 0, "pending": 100}[row.RequestId], row.Quota)
	}
	summary, err := GetKeyUsageSummary(context.Background(), KeyUsageFilter{UserID: 2, Market: WalletMarketEnterprise, Start: 500, End: 2000})
	require.NoError(t, err)
	require.Equal(t, usageAmount(40), summary.SettledAmount)
	require.Equal(t, usageAmount(100), summary.PendingAmount)
	require.Equal(t, 3, summary.Records)
	// Reused request IDs in a different market must never supply a receipt.
	require.NoError(t, db.Create(&Log{UserId: 2, ChannelId: 343, TokenId: 9, Group: "企业", Market: WalletMarketDomestic, CreatedAt: 1000, RequestId: "complete", Type: LogTypeRefund, Quota: 7, Other: `{}`}).Error)
	rows, total, err = GetUserUsageLogs(2, 0, 0, 0, "", "", 0, 30, "", "", false, WalletMarketDomestic)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, 7, rows[0].Quota)
	// Pruning the task does not turn its refund back into a new positive charge.
	require.NoError(t, db.Where("task_id = ?", "complete").Delete(&Task{}).Error)
	rows, _, err = GetUserUsageLogs(2, 0, 0, 0, "", "", 0, 30, "", "complete", false, WalletMarketEnterprise)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 40, rows[0].Quota)
	var original Log
	require.NoError(t, db.Where("billing_key = ?", "video-reserve:complete").First(&original).Error)
	require.Equal(t, 100, original.Quota)
}

func TestVideoSubmissionPublicTaskIdentityAndOwnership(t *testing.T) {
	for _, mismatch := range []string{"", "user", "channel", "token", "group", "market", "task"} {
		t.Run("mismatch-"+mismatch, func(t *testing.T) {
			db := setupConsumeLogTestDB(t)
			require.NoError(t, db.AutoMigrate(&Task{}))
			task := Task{TaskID: "public-task", UserId: 2, ChannelId: 254, Group: "企业", Quota: 240000, Status: TaskStatusSuccess, PrivateData: TaskPrivateData{WalletMarket: WalletMarketEnterprise, TokenId: 9, FundingRequestID: "public-task", BillingState: TaskBillingSettled}}
			switch mismatch {
			case "user":
				task.UserId = 3
			case "channel":
				task.ChannelId = 255
			case "token":
				task.PrivateData.TokenId = 10
			case "group":
				task.Group = "other"
			case "market":
				task.PrivateData.WalletMarket = WalletMarketDomestic
			case "task":
				task.TaskID = "another-task"
				task.PrivateData.FundingRequestID = "http-request"
			}
			require.NoError(t, db.Create(&task).Error)
			require.NoError(t, db.Create(&Log{UserId: 2, ChannelId: 254, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, CreatedAt: 1000, RequestId: "http-request", Type: LogTypeConsume, Quota: 240000, Other: `{"video_submission":true,"task_id":"public-task"}`}).Error)
			summary, err := GetKeyUsageSummary(context.Background(), KeyUsageFilter{UserID: 2, Market: WalletMarketEnterprise, Start: 500, End: 2000})
			require.NoError(t, err)
			if mismatch == "" {
				require.Equal(t, "0.480000", summary.SettledAmount)
				require.Equal(t, 0, summary.UnknownRecords)
			} else {
				require.Equal(t, "0.000000", summary.SettledAmount)
				require.Equal(t, 1, summary.UnknownRecords)
			}
		})
	}
}

func TestRequestViewFilterUsesTypedBillingIdentity(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	sql := LOG_DB.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return excludeTaskAdjustments(tx.Model(&Log{})).Find(&[]*Log{})
	})
	require.NotContains(t, sql, `%"is_task":true%`)
	require.NotContains(t, sql, "video-reserve:%")
	require.Contains(t, sql, videoReserveBillingKeyMin)
	require.Contains(t, sql, videoReserveBillingKeyMax)
	require.Contains(t, sql, videoAcceptBillingKeyMin)
	require.Contains(t, sql, videoTerminalBillingKeyMin)
	require.Contains(t, sql, "IS NULL")
	reserve := "video-reserve:shown"
	accept := "video-accept:task"
	terminal := "video-terminal:task"
	// Production reserve JSON from PublishVideoSubmissionLogs: is_task +
	// task_id + video_submission, without actual_quota. That key must stay a receipt.
	reserveOther := `{"is_task":true,"task_id":"shown","funding_request_id":"shown","video_submission":true,"billing_source":"wallet"}`
	childOther := `{"is_task":true,"task_id":"shown","video_submission":true}`
	require.NoError(t, LOG_DB.Create([]*Log{
		{UserId: 8, Type: LogTypeConsume, RequestId: "plain", Quota: 11, Other: `{}`},
		{UserId: 8, Type: LogTypeConsume, RequestId: "shown", Quota: 100, Other: reserveOther, BillingKey: &reserve},
		{UserId: 8, Type: LogTypeConsume, RequestId: "shown", Quota: 0, Other: childOther, BillingKey: &accept},
		{UserId: 8, Type: LogTypeRefund, RequestId: "shown", Quota: 20, Other: childOther, BillingKey: &terminal},
		{UserId: 8, Type: LogTypeError, RequestId: "shown", Other: `{}`},
		{UserId: 8, Type: LogTypeError, RequestId: "other-error", Other: `{"user_message":"timeout"}`},
		{UserId: 8, Type: LogTypeConsume, RequestId: "orphan-adjust", Quota: 9, Other: `{"task_id":"orphan","actual_quota":0}`},
	}).Error)
	assertReceipts := func(t *testing.T, rows []*Log, total int64) {
		t.Helper()
		require.EqualValues(t, 3, total)
		got := map[string]int{}
		quota := map[string]int{}
		for _, row := range rows {
			got[row.RequestId] = row.Type
			quota[row.RequestId] = row.Quota
		}
		require.Equal(t, map[string]int{"plain": LogTypeConsume, "shown": LogTypeConsume, "other-error": LogTypeError}, got)
		require.Equal(t, 11, quota["plain"])
		require.Equal(t, 80, quota["shown"])
	}
	rows, total, err := GetUserUsageLogs(8, 0, 0, 0, "", "", 0, 20, "", "", false)
	require.NoError(t, err)
	assertReceipts(t, rows, total)
	adminRows, adminTotal, err := GetAllUsageLogs(0, 0, 0, "", "", "", 0, 20, 0, "", "", false)
	require.NoError(t, err)
	assertReceipts(t, adminRows, adminTotal)
}

func TestTaskUsageDeadlineUsesCurrentAttempt(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "60")
	task := Task{TaskID: "deadline-receipt", UserId: 2, ChannelId: 343, Group: "seedance", Status: TaskStatusSubmitting, SubmitTime: 1000, PrivateData: TaskPrivateData{TokenId: 9, FundingRequestID: "deadline-receipt", VideoSubmitAttempt: 1, VideoSubmissionID: "sub", VideoDispatchStarted: true, VideoDispatchStartedAt: 9000}}
	require.NoError(t, db.Create(&task).Error)
	log := Log{UserId: 2, ChannelId: 343, TokenId: 9, Group: "seedance", Type: LogTypeConsume, RequestId: task.TaskID, Quota: 100, Other: `{"is_task":true}`}
	require.NoError(t, projectTaskUsageLogs([]*Log{&log}))
	other, err := common.StrToMap(log.Other)
	require.NoError(t, err)
	require.EqualValues(t, 9060, other["task_reconcile_deadline"])
	task.PrivateData.VideoFaceRejection = "InputImageSensitiveContentDetected.PrivacyInformation"
	require.NoError(t, db.Model(&task).Update("private_data", task.PrivateData).Error)
	log.Other = `{"is_task":true}`
	require.NoError(t, projectTaskUsageLogs([]*Log{&log}))
	other, err = common.StrToMap(log.Other)
	require.NoError(t, err)
	require.NotContains(t, other, "task_reconcile_deadline")
}

func TestFaceFallbackReceiptShowsFinalChannelAndSettlementWithoutRewritingJournal(t *testing.T) {
	for _, tc := range []struct {
		name, billing string
		quota         int
		status        TaskStatus
		pruned        bool
	}{
		{"success", TaskBillingSettled, 40, TaskStatusSuccess, false},
		{"refunded", TaskBillingRefunded, 0, TaskStatusFailure, false},
		{"pending", "", 100, TaskStatusInProgress, false},
		{"multi-balance", TaskBillingSettled, 40, TaskStatusSuccess, false},
		{"pruned-success", TaskBillingSettled, 40, TaskStatusSuccess, true},
		{"pruned-refund", TaskBillingRefunded, 0, TaskStatusFailure, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupConsumeLogTestDB(t)
			require.NoError(t, db.AutoMigrate(&Task{}, &Channel{}))
			require.NoError(t, db.Create(&Channel{Id: 431, Name: "WhatsToken"}).Error)
			task := Task{TaskID: tc.name, UserId: 2, ChannelId: 431, Group: "企业", Quota: tc.quota, Status: tc.status,
				PrivateData: TaskPrivateData{WalletMarket: WalletMarketEnterprise, TokenId: 9, FundingRequestID: tc.name, BillingState: tc.billing, VideoSubmissionID: "submission", VideoSubmitAttempt: 1, VideoFaceFallback: &VideoFaceFallback{ChannelID: 415}}}
			if tc.name == "multi-balance" {
				task.PrivateData.VideoSubmitAttempt = 2
				task.PrivateData.VideoFallbackHistory = []VideoFaceFallback{{ChannelID: 415, ErrorCode: SeedanceInsufficientBalanceCode}, {ChannelID: 424, ErrorCode: SeedanceInsufficientBalanceCode}}
			}
			task.SetData(map[string]any{"usage": map[string]int{"total_tokens": 48437}})
			if !tc.pruned {
				require.NoError(t, db.Create(&task).Error)
			}
			reserve := "video-reserve:" + tc.name
			other := common.MapToJsonStr(map[string]any{"is_task": true, "video_submission": true, "task_id": tc.name, "admin_info": map[string]any{"is_multi_key": true, "multi_key_index": 1}})
			log := Log{UserId: 2, ChannelId: 415, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, CreatedAt: 1000, RequestId: tc.name, Type: LogTypeConsume, Quota: 100, Other: other, BillingKey: &reserve}
			require.NoError(t, db.Create(&log).Error)
			if tc.billing != "" {
				terminal := "video-terminal:" + tc.name
				require.NoError(t, db.Create(&Log{UserId: 2, ChannelId: 431, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, CreatedAt: 1001, RequestId: tc.name, Type: LogTypeRefund, Quota: 100 - tc.quota, Other: other, BillingKey: &terminal}).Error)
			}
			rows, total, err := GetAllUsageLogs(0, 0, 0, "", "", "", 0, 20, 0, "", "", false)
			require.NoError(t, err)
			require.EqualValues(t, 1, total)
			require.Len(t, rows, 1)
			require.Equal(t, 431, rows[0].ChannelId)
			require.Equal(t, tc.quota, rows[0].Quota)
			info, err := common.StrToMap(rows[0].Other)
			require.NoError(t, err)
			admin := info["admin_info"].(map[string]any)
			if tc.name == "multi-balance" {
				require.Equal(t, []any{float64(415), float64(424), float64(431)}, admin["use_channel"])
			} else {
				require.Equal(t, []any{float64(415), float64(431)}, admin["use_channel"])
			}
			require.NotContains(t, admin, "is_multi_key")
			if !tc.pruned && tc.billing != "" {
				if tc.status == TaskStatusSuccess && tc.billing == TaskBillingSettled {
					require.Equal(t, 48437, rows[0].CompletionTokens)
				} else {
					require.Equal(t, 0, rows[0].CompletionTokens)
				}
			}
			userRows, _, err := GetUserUsageLogs(2, 0, 0, 0, "", "", 0, 20, "", "", false, WalletMarketEnterprise)
			require.NoError(t, err)
			userInfo, _ := common.StrToMap(userRows[0].Other)
			require.NotContains(t, userInfo, "admin_info")
			var original Log
			require.NoError(t, db.First(&original, log.Id).Error)
			require.Equal(t, 415, original.ChannelId)
			require.Equal(t, 100, original.Quota)
		})
	}
}

func TestFaceFallbackReceiptRetainsOwnershipAndJournaledChannelChecks(t *testing.T) {
	for _, mismatch := range []string{"source", "attempt", "submission", "user", "token", "group", "market"} {
		t.Run(mismatch, func(t *testing.T) {
			db := setupConsumeLogTestDB(t)
			require.NoError(t, db.AutoMigrate(&Task{}))
			task := Task{TaskID: "face", UserId: 2, ChannelId: 431, Group: "企业", Quota: 40, Status: TaskStatusSuccess,
				PrivateData: TaskPrivateData{WalletMarket: WalletMarketEnterprise, TokenId: 9, BillingState: TaskBillingSettled, VideoSubmissionID: "sub", VideoSubmitAttempt: 1, VideoFaceFallback: &VideoFaceFallback{ChannelID: 415}}}
			switch mismatch {
			case "source":
				task.PrivateData.VideoFaceFallback.ChannelID = 999
			case "attempt":
				task.PrivateData.VideoSubmitAttempt = 0
			case "submission":
				task.PrivateData.VideoSubmissionID = ""
			case "user":
				task.UserId = 3
			case "token":
				task.PrivateData.TokenId = 10
			case "group":
				task.Group = "other"
			case "market":
				task.PrivateData.WalletMarket = WalletMarketDomestic
			}
			require.NoError(t, db.Create(&task).Error)
			log := &Log{UserId: 2, ChannelId: 415, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, RequestId: "http", Type: LogTypeConsume, Quota: 100, Other: `{"video_submission":true,"task_id":"face"}`}
			require.NoError(t, projectTaskUsageLogs([]*Log{log}))
			require.Equal(t, 415, log.ChannelId)
			require.Equal(t, 100, log.Quota)
		})
	}
}

func TestPrunedTypedVideoReceiptRejectsMismatchedSettlementIdentity(t *testing.T) {
	for _, mismatch := range []string{"group", "task", "user", "token", "market", "billing-key"} {
		t.Run(mismatch, func(t *testing.T) {
			db := setupConsumeLogTestDB(t)
			require.NoError(t, db.AutoMigrate(&Task{}))
			reserveKey, terminalKey := "video-reserve:pruned-identity", "video-terminal:pruned-identity"
			other := `{"video_submission":true,"task_id":"pruned-identity"}`
			reserve := &Log{UserId: 2, ChannelId: 415, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, RequestId: "request", Type: LogTypeConsume, Quota: 100, Other: other, BillingKey: &reserveKey}
			terminal := Log{UserId: 2, ChannelId: 999, TokenId: 9, Group: "企业", Market: WalletMarketEnterprise, RequestId: "request", Type: LogTypeRefund, Quota: 60, Other: other, BillingKey: &terminalKey}
			switch mismatch {
			case "group":
				terminal.Group = "其他"
			case "task":
				terminal.Other = `{"video_submission":true,"task_id":"unrelated"}`
			case "user":
				terminal.UserId = 3
			case "token":
				terminal.TokenId = 10
			case "market":
				terminal.Market = WalletMarketDomestic
			case "billing-key":
				otherKey := "video-terminal:unrelated"
				terminal.BillingKey = &otherKey
			}
			require.NoError(t, db.Create(&terminal).Error)
			require.NoError(t, projectTaskUsageLogs([]*Log{reserve}))
			require.Equal(t, 100, reserve.Quota)
			require.Equal(t, 415, reserve.ChannelId)
		})
	}
}

func TestWandVegaVideoTokensProjectionCoversLiveHistoricalShortfallAndPruned(t *testing.T) {
	// Raw Tencent VOD WAND payload carries supplier CompletionTokens (636000)
	// and has no top-level `usage`. Retail 24fps pixel tokens for 1280x720x8s
	// are 172800 (1280 * 720 * 24 * 8 / 1024).
	wandVODPayload := map[string]any{
		"Response": map[string]any{
			"AigcVideoTask": map[string]any{
				"Status": "FINISH",
				"Input": map[string]any{
					"ModelName":    "wand-vega-video",
					"ModelVersion": "1.0-pro",
					"OutputConfig": map[string]any{
						"Duration":   8,
						"Resolution": "720P",
					},
				},
				"Output": map[string]any{
					"FileInfos": []map[string]any{
						{
							"FileUrl":   "https://example.com/out.mp4",
							"UsageType": "",
							"MetaData": map[string]any{
								"Width":  1280,
								"Height": 720,
							},
						},
					},
					"Usage": map[string]any{
						"CompletionTokens": 636000,
						"InputSeconds":     0,
						"OutputSeconds":    8,
						"TotalSeconds":     8,
					},
				},
			},
		},
	}

	t.Run("live_modern_wand_projects_retail_tokens_for_user_admin_and_key_usage", func(t *testing.T) {
		db := setupConsumeLogTestDB(t)
		require.NoError(t, db.AutoMigrate(&Task{}, &Channel{}))
		require.NoError(t, db.Create(&Channel{Id: 486, Name: "Tencent-VOD-WAND"}).Error)

		task := Task{
			TaskID:    "task_wand_modern",
			Platform:  constant.TaskPlatform("23"),
			UserId:    14001,
			ChannelId: 486,
			Group:     "企业",
			Quota:     3974400,
			Status:    TaskStatusSuccess,
			Properties: Properties{
				OriginModelName:   "seedance-2.0",
				UpstreamModelName: "vod/wand-vega-video/1.0-pro",
			},
			PrivateData: TaskPrivateData{
				WalletMarket:     WalletMarketEnterprise,
				TokenId:          12154,
				FundingRequestID: "task_wand_modern",
				BillingState:     TaskBillingSettled,
				BillingContext: &TaskBillingContext{
					OriginModelName: "seedance-2.0",
					BillingCurrency: "CNY",
					ModelPrice:      -1,
					ModelRatio:      25.5,
					GroupRatio:      1,
					OtherRatios:     map[string]float64{"video_token_tier": 46.0 / 51.0},
					VideoSecondBilling: map[string]any{
						"billing_mode":          "video_tokens",
						"currency":              "CNY",
						"output_seconds":        8,
						"price_per_million_cny": 46,
						"resolution":            "720p",
						"settled_amount_cny":    7.9488,
						"total_tokens":          172800,
					},
				},
			},
		}
		task.SetData(wandVODPayload)
		require.NoError(t, db.Create(&task).Error)

		reserveKey := "video-reserve:task_wand_modern"
		terminalKey := "video-terminal:task_wand_modern"
		reserveOther := `{"is_task":true,"video_submission":true,"task_id":"task_wand_modern"}`
		terminalOther := `{"is_task":true,"video_submission":true,"task_id":"task_wand_modern","video_second_billing":{"billing_mode":"video_tokens","currency":"CNY","output_seconds":8,"price_per_million_cny":46,"resolution":"720p","settled_amount_cny":7.9488,"total_tokens":172800}}`
		require.NoError(t, db.Create(&Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			CreatedAt: 1000, RequestId: "req-wand-modern", ModelName: "seedance-2.0",
			Type: LogTypeConsume, Quota: 4194855, Other: reserveOther, BillingKey: &reserveKey,
		}).Error)
		require.NoError(t, db.Create(&Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			CreatedAt: 1589, RequestId: "req-wand-modern", ModelName: "seedance-2.0",
			Type: LogTypeRefund, Quota: 220455, Other: terminalOther, BillingKey: &terminalKey,
		}).Error)

		userRows, total, err := GetUserUsageLogs(14001, 0, 0, 0, "", "", 0, 20, "", "req-wand-modern", false, WalletMarketEnterprise)
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		require.Len(t, userRows, 1)
		require.Equal(t, 3974400, userRows[0].Quota)
		require.Equal(t, 172800, userRows[0].CompletionTokens)

		adminRows, adminTotal, err := GetAllUsageLogs(0, 0, 0, "", "", "", 0, 20, 0, "", "req-wand-modern", false, WalletMarketEnterprise)
		require.NoError(t, err)
		require.EqualValues(t, 1, adminTotal)
		require.Len(t, adminRows, 1)
		require.Equal(t, 172800, adminRows[0].CompletionTokens)

		keyRows, _, err := GetKeyUsagePage(context.Background(), KeyUsageFilter{
			UserID: 14001, Market: WalletMarketEnterprise, Start: 500, End: 2000, Limit: 20,
		})
		require.NoError(t, err)
		require.Len(t, keyRows, 1)
		require.Equal(t, 172800, keyRows[0].OutputTokens)
	})

	t.Run("live_historical_wand_without_stored_video_second_billing_derives_retail_tokens", func(t *testing.T) {
		db := setupConsumeLogTestDB(t)
		require.NoError(t, db.AutoMigrate(&Task{}))

		task := Task{
			TaskID:    "task_wand_legacy",
			Platform:  constant.TaskPlatform("23"),
			UserId:    14001,
			ChannelId: 486,
			Group:     "企业",
			Quota:     3974400,
			Status:    TaskStatusSuccess,
			Properties: Properties{
				OriginModelName:   "seedance-2.0",
				UpstreamModelName: "vod/wand-vega-video/1.0-pro",
			},
			PrivateData: TaskPrivateData{
				WalletMarket:     WalletMarketEnterprise,
				TokenId:          12154,
				FundingRequestID: "task_wand_legacy",
				BillingState:     TaskBillingSettled,
				BillingContext: &TaskBillingContext{
					OriginModelName: "seedance-2.0",
					BillingCurrency: "CNY",
					ModelPrice:      -1,
					ModelRatio:      25.5,
					GroupRatio:      1,
					OtherRatios:     map[string]float64{"video_token_tier": 46.0 / 51.0},
				},
			},
		}
		task.SetData(wandVODPayload)
		require.NoError(t, db.Create(&task).Error)

		reserveKey := "video-reserve:task_wand_legacy"
		log := &Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-wand-legacy", Type: LogTypeConsume, Quota: 4194855,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_wand_legacy"}`, BillingKey: &reserveKey,
		}
		require.NoError(t, projectTaskUsageLogs([]*Log{log}))
		require.Equal(t, 3974400, log.Quota)
		require.Equal(t, 172800, log.CompletionTokens)
	})

	t.Run("historical_wand_with_nil_bc_or_mismatched_quota_fails_closed", func(t *testing.T) {
		db := setupConsumeLogTestDB(t)
		require.NoError(t, db.AutoMigrate(&Task{}))

		nilBCTask := Task{
			TaskID: "task_wand_nil_bc", Platform: constant.TaskPlatform("23"),
			UserId: 14001, ChannelId: 486, Group: "企业", Quota: 3974400, Status: TaskStatusSuccess,
			PrivateData: TaskPrivateData{
				WalletMarket: WalletMarketEnterprise, TokenId: 12154,
				FundingRequestID: "task_wand_nil_bc", BillingState: TaskBillingSettled,
			},
		}
		nilBCTask.SetData(wandVODPayload)
		require.NoError(t, db.Create(&nilBCTask).Error)

		mismatchTask := Task{
			TaskID: "task_wand_mismatch", Platform: constant.TaskPlatform("23"),
			UserId: 14001, ChannelId: 486, Group: "企业", Quota: 123456, Status: TaskStatusSuccess,
			PrivateData: TaskPrivateData{
				WalletMarket: WalletMarketEnterprise, TokenId: 12154,
				FundingRequestID: "task_wand_mismatch", BillingState: TaskBillingSettled,
				BillingContext: &TaskBillingContext{
					OriginModelName: "seedance-2.0",
					BillingCurrency: "CNY",
					ModelPrice:      -1,
					ModelRatio:      25.5,
					GroupRatio:      1,
					OtherRatios:     map[string]float64{"video_token_tier": 46.0 / 51.0},
					VideoSecondBilling: map[string]any{
						"billing_mode":          "video_tokens",
						"currency":              "CNY",
						"price_per_million_cny": 46,
						"total_tokens":          172800,
					},
				},
			},
		}
		mismatchTask.SetData(wandVODPayload)
		require.NoError(t, db.Create(&mismatchTask).Error)

		nilKey := "video-reserve:task_wand_nil_bc"
		nilLog := &Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-wand-nil-bc", Type: LogTypeConsume, Quota: 4194855,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_wand_nil_bc"}`, BillingKey: &nilKey,
		}
		mismatchKey := "video-reserve:task_wand_mismatch"
		mismatchLog := &Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-wand-mismatch", Type: LogTypeConsume, Quota: 4194855,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_wand_mismatch"}`, BillingKey: &mismatchKey,
		}
		require.NoError(t, projectTaskUsageLogs([]*Log{nilLog, mismatchLog}))
		require.Equal(t, 0, nilLog.CompletionTokens)
		require.Equal(t, 0, mismatchLog.CompletionTokens)
	})

	t.Run("live_wand_shortfall_still_projects_tokens_while_suppressing_formula", func(t *testing.T) {
		db := setupConsumeLogTestDB(t)
		require.NoError(t, db.AutoMigrate(&Task{}))

		task := Task{
			TaskID:    "task_wand_shortfall",
			Platform:  constant.TaskPlatform("23"),
			UserId:    14001,
			ChannelId: 486,
			Group:     "企业",
			Quota:     3974400,
			Status:    TaskStatusSuccess,
			PrivateData: TaskPrivateData{
				WalletMarket:          WalletMarketEnterprise,
				TokenId:               12154,
				FundingRequestID:      "task_wand_shortfall",
				BillingState:          TaskBillingSettled,
				BillingShortfallQuota: 100000,
				BillingContext: &TaskBillingContext{
					OriginModelName: "seedance-2.0",
					VideoSecondBilling: map[string]any{
						"billing_mode":          "video_tokens",
						"currency":              "CNY",
						"output_seconds":        8,
						"price_per_million_cny": 46,
						"resolution":            "720p",
						"total_tokens":          172800,
					},
				},
			},
		}
		task.SetData(wandVODPayload)
		require.NoError(t, db.Create(&task).Error)

		reserveKey := "video-reserve:task_wand_shortfall"
		log := &Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-wand-shortfall", Type: LogTypeConsume, Quota: 3874400,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_wand_shortfall"}`, BillingKey: &reserveKey,
		}
		require.NoError(t, projectTaskUsageLogs([]*Log{log}))
		other, err := common.StrToMap(log.Other)
		require.NoError(t, err)
		require.NotContains(t, other, "video_second_billing")
		require.Equal(t, 172800, log.CompletionTokens)
	})

	t.Run("failed_refunded_and_non_token_modes_stay_zero_tokens", func(t *testing.T) {
		db := setupConsumeLogTestDB(t)
		require.NoError(t, db.AutoMigrate(&Task{}))

		failedWand := Task{
			TaskID:    "task_wand_failed",
			Platform:  constant.TaskPlatform("23"),
			UserId:    14001,
			ChannelId: 486,
			Group:     "企业",
			Quota:     0,
			Status:    TaskStatusFailure,
			PrivateData: TaskPrivateData{
				WalletMarket:     WalletMarketEnterprise,
				TokenId:          12154,
				FundingRequestID: "task_wand_failed",
				BillingState:     TaskBillingRefunded,
				BillingContext: &TaskBillingContext{
					OriginModelName: "seedance-2.0",
					VideoSecondBilling: map[string]any{
						"billing_mode":          "video_tokens",
						"currency":              "CNY",
						"price_per_million_cny": 46,
						"total_tokens":          172800,
					},
				},
			},
		}
		failedWand.SetData(wandVODPayload)
		require.NoError(t, db.Create(&failedWand).Error)

		refundedDoubao := Task{
			TaskID:    "task_doubao_refunded",
			Platform:  constant.TaskPlatform("54"),
			UserId:    14001,
			ChannelId: 452,
			Group:     "企业",
			Quota:     0,
			Status:    TaskStatusFailure,
			PrivateData: TaskPrivateData{
				WalletMarket:     WalletMarketEnterprise,
				TokenId:          12154,
				FundingRequestID: "task_doubao_refunded",
				BillingState:     TaskBillingRefunded,
			},
		}
		refundedDoubao.SetData(map[string]any{"usage": map[string]int{"total_tokens": 48437}})
		require.NoError(t, db.Create(&refundedDoubao).Error)

		secondsTask := Task{
			TaskID:    "task_video_seconds",
			Platform:  constant.TaskPlatform("23"),
			UserId:    14001,
			ChannelId: 459,
			Group:     "企业",
			Quota:     4050000,
			Status:    TaskStatusSuccess,
			PrivateData: TaskPrivateData{
				WalletMarket:     WalletMarketEnterprise,
				TokenId:          12154,
				FundingRequestID: "task_video_seconds",
				BillingState:     TaskBillingSettled,
				BillingContext: &TaskBillingContext{
					OriginModelName: "wan-3.0",
					VideoSecondBilling: map[string]any{
						"billing_mode":     "video_seconds",
						"currency":         "CNY",
						"output_seconds":   10,
						"output_price_cny": 0.81,
						"total_tokens":     172800,
					},
				},
			},
		}
		require.NoError(t, db.Create(&secondsTask).Error)

		modelessTask := Task{
			TaskID:    "task_modeless_receipt",
			Platform:  constant.TaskPlatform("23"),
			UserId:    14001,
			ChannelId: 459,
			Group:     "企业",
			Quota:     4050000,
			Status:    TaskStatusSuccess,
			PrivateData: TaskPrivateData{
				WalletMarket:     WalletMarketEnterprise,
				TokenId:          12154,
				FundingRequestID: "task_modeless_receipt",
				BillingState:     TaskBillingSettled,
				BillingContext: &TaskBillingContext{
					OriginModelName: "wan-3.0",
					VideoSecondBilling: map[string]any{
						"currency":     "CNY",
						"total_tokens": 172800,
					},
				},
			},
		}
		require.NoError(t, db.Create(&modelessTask).Error)

		failedWandKey := "video-reserve:task_wand_failed"
		failedWandLog := &Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-wand-failed", Type: LogTypeConsume, Quota: 4194855,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_wand_failed"}`, BillingKey: &failedWandKey,
		}
		refundedDoubaoKey := "video-reserve:task_doubao_refunded"
		refundedDoubaoLog := &Log{
			UserId: 14001, ChannelId: 452, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-doubao-refunded", Type: LogTypeConsume, Quota: 1000000,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_doubao_refunded"}`, BillingKey: &refundedDoubaoKey,
		}
		secondsKey := "video-reserve:task_video_seconds"
		secondsLog := &Log{
			UserId: 14001, ChannelId: 459, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-video-seconds", Type: LogTypeConsume, Quota: 4050000,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_video_seconds"}`, BillingKey: &secondsKey,
		}
		modelessKey := "video-reserve:task_modeless_receipt"
		modelessLog := &Log{
			UserId: 14001, ChannelId: 459, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-modeless", Type: LogTypeConsume, Quota: 4050000,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_modeless_receipt"}`, BillingKey: &modelessKey,
		}
		require.NoError(t, projectTaskUsageLogsForAdmin([]*Log{failedWandLog, refundedDoubaoLog, secondsLog, modelessLog}))
		require.Equal(t, 0, failedWandLog.CompletionTokens)
		require.Equal(t, 0, refundedDoubaoLog.CompletionTokens)
		require.Equal(t, 0, secondsLog.CompletionTokens)
		require.Equal(t, 0, modelessLog.CompletionTokens)
	})

	t.Run("pruned_tasks_project_tokens_for_settled_only_and_not_full_refund", func(t *testing.T) {
		db := setupConsumeLogTestDB(t)
		require.NoError(t, db.AutoMigrate(&Task{}))

		// 1. Pruned video_submission with video_tokens adjustment.
		resSettledKey := "video-reserve:task_pruned_wand"
		termSettledKey := "video-terminal:task_pruned_wand"
		resSettled := Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-pruned-wand", Type: LogTypeConsume, Quota: 4194855,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_pruned_wand"}`, BillingKey: &resSettledKey,
		}
		termSettled := Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-pruned-wand", Type: LogTypeRefund, Quota: 220455,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_pruned_wand","video_second_billing":{"billing_mode":"video_tokens","currency":"CNY","output_seconds":8,"price_per_million_cny":46,"resolution":"720p","settled_amount_cny":7.9488,"total_tokens":172800}}`, BillingKey: &termSettledKey,
		}
		require.NoError(t, db.Create(&resSettled).Error)
		require.NoError(t, db.Create(&termSettled).Error)

		// 2. Pruned video_submission fully refunded (net == 0) keeps 0 tokens.
		resRefundKey := "video-reserve:task_pruned_refund"
		termRefundKey := "video-terminal:task_pruned_refund"
		resRefund := Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-pruned-refund", Type: LogTypeConsume, Quota: 4194855,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_pruned_refund"}`, BillingKey: &resRefundKey,
		}
		termRefund := Log{
			UserId: 14001, ChannelId: 486, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-pruned-refund", Type: LogTypeRefund, Quota: 4194855,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_pruned_refund","video_second_billing":{"billing_mode":"video_tokens","currency":"CNY","price_per_million_cny":46,"total_tokens":172800}}`, BillingKey: &termRefundKey,
		}
		require.NoError(t, db.Create(&resRefund).Error)
		require.NoError(t, db.Create(&termRefund).Error)

		// 3. Pruned legacy adjustment with actual_total_tokens.
		resLegacy := Log{
			UserId: 14001, ChannelId: 343, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-pruned-legacy", Type: LogTypeConsume, Quota: 100,
			Other: `{"is_task":true}`,
		}
		termLegacy := Log{
			UserId: 14001, ChannelId: 343, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-pruned-legacy", Type: LogTypeRefund, Quota: 60,
			Other: `{"task_id":"legacy-1","actual_quota":40,"actual_total_tokens":108900}`,
		}
		require.NoError(t, db.Create(&resLegacy).Error)
		require.NoError(t, db.Create(&termLegacy).Error)

		// 4. Pruned video_seconds adjustment carrying total_tokens stays 0.
		resSecKey := "video-reserve:task_pruned_seconds"
		termSecKey := "video-terminal:task_pruned_seconds"
		resSec := Log{
			UserId: 14001, ChannelId: 459, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-pruned-seconds", Type: LogTypeConsume, Quota: 4500000,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_pruned_seconds"}`, BillingKey: &resSecKey,
		}
		termSec := Log{
			UserId: 14001, ChannelId: 459, TokenId: 12154, Group: "企业", Market: WalletMarketEnterprise,
			RequestId: "req-pruned-seconds", Type: LogTypeRefund, Quota: 450000,
			Other: `{"is_task":true,"video_submission":true,"task_id":"task_pruned_seconds","video_second_billing":{"billing_mode":"video_seconds","currency":"CNY","output_seconds":10,"output_price_cny":0.81,"total_tokens":172800}}`, BillingKey: &termSecKey,
		}
		require.NoError(t, db.Create(&resSec).Error)
		require.NoError(t, db.Create(&termSec).Error)

		require.NoError(t, projectTaskUsageLogs([]*Log{&resSettled, &resRefund, &resLegacy, &resSec}))
		require.Equal(t, 3974400, resSettled.Quota)
		require.Equal(t, 172800, resSettled.CompletionTokens)
		require.Equal(t, 0, resRefund.Quota)
		require.Equal(t, 0, resRefund.CompletionTokens)
		require.Equal(t, 40, resLegacy.Quota)
		require.Equal(t, 108900, resLegacy.CompletionTokens)
		require.Equal(t, 4050000, resSec.Quota)
		require.Equal(t, 0, resSec.CompletionTokens)
	})
}

func TestExcludeTaskAdjustmentsForUserScopesReservationSubquery(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))

	sql := LOG_DB.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return excludeTaskAdjustmentsForUser(tx.Model(&Log{}), 42).Find(&[]*Log{})
	})
	require.NotContains(t, sql, `%"is_task":true%`)
	require.Contains(t, sql, "reservation.user_id = 42")
	require.Contains(t, sql, "reservation.request_id <> ''")
	require.Contains(t, sql, videoReserveBillingKeyMin)
	require.Contains(t, sql, videoReserveBillingKeyMax)

	reserve42 := "video-reserve:u42-task"
	emptyReqReserve42 := "video-reserve:u42-empty-req"
	require.NoError(t, LOG_DB.Create([]*Log{
		{UserId: 42, Type: LogTypeConsume, RequestId: "shared-req", Quota: 100, BillingKey: &reserve42, Other: `{"is_task":true,"video_submission":true,"task_id":"u42-task"}`},
		{UserId: 42, Type: LogTypeConsume, RequestId: "", Quota: 50, BillingKey: &emptyReqReserve42, Other: `{"is_task":true,"video_submission":true}`},
		{UserId: 42, Type: LogTypeError, RequestId: "shared-req", Other: `{}`},
		{UserId: 42, Type: LogTypeError, RequestId: "unrelated-err", Other: `{"user_message":"upstream failed"}`},
		{UserId: 99, Type: LogTypeError, RequestId: "shared-req", Other: `{"user_message":"other user error"}`},
	}).Error)

	rows42, total42, err := GetUserUsageLogs(42, 0, 0, 0, "", "", 0, 20, "", "", false)
	require.NoError(t, err)
	require.EqualValues(t, 3, total42)
	got42 := map[string]int{}
	for _, r := range rows42 {
		got42[r.RequestId] = r.Type
	}
	require.Equal(t, map[string]int{"shared-req": LogTypeConsume, "": LogTypeConsume, "unrelated-err": LogTypeError}, got42)

	rows99, total99, err := GetUserUsageLogs(99, 0, 0, 0, "", "", 0, 20, "", "", false)
	require.NoError(t, err)
	require.EqualValues(t, 1, total99)
	require.Len(t, rows99, 1)
	require.Equal(t, LogTypeError, rows99[0].Type)
	require.Equal(t, "shared-req", rows99[0].RequestId)
}
