package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

type settlementCleaner struct {
	mockAdaptor
	cleanup func(*model.Task)
}

func (a *settlementCleaner) AfterTaskSettled(task *model.Task) { a.cleanup(task) }

func TestProviderCleanupRunsAfterWinningSettlementOnly(t *testing.T) {
	truncate(t)
	seedUser(t, 1, 10000)
	seedToken(t, 1, 1, "cleanup-test", 5000)
	seedChannel(t, 1)
	task := makeTask(1, 1, 100, 1, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)
	stale := *task
	task.Status = model.TaskStatusFailure
	calls := 0
	a := &settlementCleaner{cleanup: func(got *model.Task) {
		calls++
		var stored model.Task
		require.NoError(t, model.DB.First(&stored, got.ID).Error)
		require.EqualValues(t, model.TaskStatusFailure, stored.Status)
	}}
	won, err := FinalizePolledTaskBilling(context.Background(), a, task, model.TaskStatusInProgress, &rc.TaskInfo{Status: model.TaskStatusFailure})
	require.NoError(t, err)
	require.True(t, won)
	require.Equal(t, 1, calls)
	stale.Status = model.TaskStatusFailure
	won, err = FinalizePolledTaskBilling(context.Background(), a, &stale, model.TaskStatusInProgress, &rc.TaskInfo{Status: model.TaskStatusFailure})
	require.NoError(t, err)
	require.False(t, won)
	require.Equal(t, 1, calls)
}
