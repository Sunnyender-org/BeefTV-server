package model

import (
	"errors"
	"gorm.io/gorm"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnalyticsResultsAreScopedIdempotentAndAttributionIndependent(t *testing.T) {
	truncateTables(t)
	for _, market := range []string{"global", "domestic"} {
		ctx := AnalyticsRequestContext{UserID: 7001, Market: market}
		RecordAnalyticsResult(AnalyticsEventModelSuccess, "request-1", ctx)
		RecordAnalyticsResult(AnalyticsEventModelSuccess, "request-1", ctx)
		RecordAnalyticsResult(AnalyticsEventModelSuccess, "request-2", ctx)
	}
	var events []AnalyticsEvent
	require.NoError(t, DB.Where("user_id = ?", 7001).Find(&events).Error)
	require.Len(t, events, 4, "per-request facts retain activity across any timezone midnight")
	for _, event := range events {
		require.Empty(t, event.VisitorID, "no invented registration attribution")
		require.NotContains(t, event.EventID, "request-")
		require.Contains(t, event.MetadataText, `"terminal":true`)
		require.Positive(t, event.OccurredAtMS)
	}
	RecordAnalyticsResult(AnalyticsEventModelSuccess, "", AnalyticsRequestContext{UserID: 7002, Market: "global"})
	RecordAnalyticsResult(AnalyticsEventModelSuccess, "req", AnalyticsRequestContext{UserID: 7002, Market: ""})
	var count int64
	require.NoError(t, DB.Model(&AnalyticsEvent{}).Where("user_id = ?", 7002).Count(&count).Error)
	require.Zero(t, count)
}

func TestCheckoutAnalyticsRetainsInternalOrderJoin(t *testing.T) {
	truncateTables(t)
	RecordAnalyticsResult(AnalyticsEventCheckoutCreated, "trade-test-1", AnalyticsRequestContext{UserID: 7003, Market: "global"})
	var event AnalyticsEvent
	require.NoError(t, DB.Where("user_id = ?", 7003).First(&event).Error)
	require.Equal(t, "trade-test-1", event.OrderID)
	require.Equal(t, "topup", event.OrderType)
	require.NotContains(t, event.EventID, "trade-test-1")
}

func TestAsyncTaskAnalyticsOnlyAfterCommittedSuccess(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.Create(&User{Id: 7101, Username: "journey-async-user", Group: "global"}).Error)
	task := Task{TaskID: "async-model-task", UserId: 7101, Status: TaskStatusQueued, PrivateData: TaskPrivateData{WalletMarket: WalletMarketGlobal}}
	require.NoError(t, DB.Create(&task).Error)
	var count int64
	require.NoError(t, DB.Model(&AnalyticsEvent{}).Where("user_id = ?", 7101).Count(&count).Error)
	require.Zero(t, count, "submission is not success")
	task.Status = TaskStatusSuccess
	result, err := CompleteTaskBilling(&task, TaskStatusQueued, 0, false)
	require.NoError(t, err)
	require.True(t, result.Won)
	PublishTaskBillingCommit(&task, result) // replay remains a single logical fact
	var events []AnalyticsEvent
	require.NoError(t, DB.Where("user_id = ?", 7101).Find(&events).Error)
	require.Len(t, events, 1)
	require.Equal(t, AnalyticsEventModelSuccess, events[0].EventType)
	require.Equal(t, "global", events[0].Market)
	require.Equal(t, "/v1/tasks", events[0].Path)
	require.NotContains(t, events[0].EventID, task.TaskID)
}

func TestAsyncTaskAnalyticsExcludesFailureAndRolledBackSuccess(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.Create(&User{Id: 7102, Username: "journey-async-failure", Group: "global"}).Error)
	failed := Task{TaskID: "async-failed", UserId: 7102, Status: TaskStatusQueued, PrivateData: TaskPrivateData{WalletMarket: WalletMarketGlobal}}
	require.NoError(t, DB.Create(&failed).Error)
	failed.Status = TaskStatusFailure
	result, err := CompleteTaskBilling(&failed, TaskStatusQueued, 0, true)
	require.NoError(t, err)
	require.True(t, result.Won)
	pending := Task{TaskID: "async-rollback", UserId: 7102, Status: TaskStatusQueued, PrivateData: TaskPrivateData{WalletMarket: WalletMarketGlobal}}
	require.NoError(t, DB.Create(&pending).Error)
	err = DB.Transaction(func(tx *gorm.DB) error {
		pending.Status = TaskStatusSuccess
		result, err := CompleteTaskBillingWithDB(tx, &pending, TaskStatusQueued, 0, false)
		require.NoError(t, err)
		require.True(t, result.Won)
		return errors.New("artifact commit rolled back")
	})
	require.Error(t, err)
	var persisted Task
	require.NoError(t, DB.First(&persisted, pending.ID).Error)
	require.EqualValues(t, TaskStatusQueued, persisted.Status)
	var count int64
	require.NoError(t, DB.Model(&AnalyticsEvent{}).Where("user_id = ?", 7102).Count(&count).Error)
	require.Zero(t, count, "failed or uncommitted tasks must never activate users")
}
