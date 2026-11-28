package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskUsageDisplayOfReceiptStates(t *testing.T) {
	pending := TaskUsageDisplayOf(&Task{
		Quota:  100,
		Status: TaskStatusInProgress,
		PrivateData: TaskPrivateData{
			WalletPreConsumed: 100,
		},
	})
	require.Equal(t, TaskUsagePending, pending.State)
	require.Equal(t, 100, pending.ReservedQuota)
	require.Equal(t, 100, pending.ChargedQuota)
	require.Zero(t, pending.AdjustmentQuota)

	settled := TaskUsageDisplayOf(&Task{
		Quota:  40,
		Status: TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			WalletPreConsumed:     100,
			BillingState:          TaskBillingSettled,
			BillingShortfallQuota: 0,
		},
	})
	require.Equal(t, TaskUsageCompleted, settled.State)
	require.Equal(t, 100, settled.ReservedQuota)
	require.Equal(t, 40, settled.ChargedQuota)
	require.Equal(t, -60, settled.AdjustmentQuota)

	overrun := TaskUsageDisplayOf(&Task{
		Quota:  200,
		Status: TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			WalletPreConsumed:     100,
			BillingState:          TaskBillingSettled,
			BillingShortfallQuota: 50,
		},
	})
	require.Equal(t, TaskUsageCompleted, overrun.State)
	require.Equal(t, 100, overrun.ReservedQuota)
	require.Equal(t, 150, overrun.ChargedQuota)
	require.Equal(t, 50, overrun.AdjustmentQuota)

	refunded := TaskUsageDisplayOf(&Task{
		Quota:  0,
		Status: TaskStatusFailure,
		PrivateData: TaskPrivateData{
			WalletPreConsumed: 100,
			BillingState:      TaskBillingRefunded,
		},
	})
	require.Equal(t, TaskUsageFailed, refunded.State)
	require.Equal(t, 100, refunded.ReservedQuota)
	require.Zero(t, refunded.ChargedQuota)
	require.Equal(t, -100, refunded.AdjustmentQuota)
}

func TestTaskUsageDisplayOfKeepsSuccessPendingUntilSettled(t *testing.T) {
	got := TaskUsageDisplayOf(&Task{
		Quota:  100,
		Status: TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			WalletPreConsumed: 100,
		},
	})
	require.Equal(t, TaskUsagePending, got.State)
	require.Equal(t, 100, got.ReservedQuota)
	require.Equal(t, 100, got.ChargedQuota)
}

func TestTaskUsageDisplayOfLegacySuccessWithoutFunding(t *testing.T) {
	got := TaskUsageDisplayOf(&Task{
		Quota:  80,
		Status: TaskStatusSuccess,
	})
	require.Equal(t, TaskUsageCompleted, got.State)
	require.Equal(t, 80, got.ReservedQuota)
	require.Equal(t, 80, got.ChargedQuota)
	require.Zero(t, got.AdjustmentQuota)
}

func TestTaskUsageDisplayOfKeepsOriginalReserveAfterAcceptance(t *testing.T) {
	got := TaskUsageDisplayOf(&Task{
		Quota:  700,
		Status: TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			OriginalReservedQuota: 1000,
			WalletPreConsumed:     800,
			BillingState:          TaskBillingSettled,
		},
	})
	require.Equal(t, TaskUsageCompleted, got.State)
	require.Equal(t, 1000, got.ReservedQuota)
	require.Equal(t, 700, got.ChargedQuota)
	require.Equal(t, -300, got.AdjustmentQuota)
}

func TestTaskUsageDisplayOfSumsCompositeReserve(t *testing.T) {
	got := TaskUsageDisplayOf(&Task{
		Quota:  70,
		Status: TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			WalletPreConsumed:       40,
			SubscriptionPreConsumed: 60,
			BillingState:            TaskBillingSettled,
		},
	})
	require.Equal(t, 100, got.ReservedQuota)
	require.Equal(t, 70, got.ChargedQuota)
	require.Equal(t, -30, got.AdjustmentQuota)
}

func TestHydrateOriginalReservedQuotaUsesVideoSubmissionHold(t *testing.T) {
	videoFundingDB(t)
	row, task := videoReservation(t, "hydrate-reserve", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(context.Background(), row.ID, task, "wallet_only", ""))
	task.PrivateData.UpstreamTaskID = "hydrate-provider"
	require.NoError(t, AttachVideoTaskAcceptance(context.Background(), row.ID, task, 800))
	require.NoError(t, DB.First(task, task.ID).Error)
	task.PrivateData.OriginalReservedQuota = 0
	HydrateOriginalReservedQuota([]*Task{task})
	require.EqualValues(t, 1000, task.PrivateData.OriginalReservedQuota)
	usage := TaskUsageDisplayOf(task)
	require.Equal(t, 1000, usage.ReservedQuota)
	require.Equal(t, TaskUsagePending, usage.State)
}

func TestTaskUsageDisplayOfReconstructsReservedFromAppliedDelta(t *testing.T) {
	got := TaskUsageDisplayOf(&Task{
		Quota:  40,
		Status: TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			BillingState:        TaskBillingSettled,
			BillingAppliedDelta: -60,
		},
	})
	require.Equal(t, 100, got.ReservedQuota)
	require.Equal(t, 40, got.ChargedQuota)
	require.Equal(t, -60, got.AdjustmentQuota)
}
