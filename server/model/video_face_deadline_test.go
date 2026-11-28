package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDeadlineMustNotRefundQueuedOrInflightFaceFallback(t *testing.T) {
	for _, inflight := range []bool{false, true} {
		name := "queued"
		if inflight {
			name = "claimed-and-sent"
		}
		t.Run(name, func(t *testing.T) {
			enableVideoReconcileSweep(t)
			task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
			require.NoError(t, DB.AutoMigrate(&VideoReconciliation{}, &OnlineTaskOperation{}))
			task.SubmitTime = time.Now().Add(-2 * time.Hour).Unix()
			require.NoError(t, DB.Model(&Task{}).Where("id = ?", task.ID).Update("submit_time", task.SubmitTime).Error)
			ctx := context.Background()
			won, err := QueueVideoFaceFallback(ctx, task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
			require.NoError(t, err)
			require.True(t, won)
			if inflight {
				claimed, _, pending, err := ClaimVideoSubmitPlan(ctx, task.ID)
				require.NoError(t, err)
				require.True(t, claimed)
				pending.PrivateData.VideoDispatchStarted = true
				require.NoError(t, MarkVideoTaskDispatched(ctx, pending))
			} else {
				_, recovered, err := RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Add(-10*time.Minute).Unix())
				require.NoError(t, err)
				require.False(t, recovered.Won, "canonical stale recovery retains an unsent plan")
			}
			fresh, result, err := RefundUnreconciledVideoTask(ctx, task.ID, "review deadline sweep")
			require.NoError(t, err)
			var user User
			require.NoError(t, DB.First(&user, 1).Error)
			t.Logf("inflight=%t refunded=%t status=%s wallet=%d attempt=%d", inflight, result.Won, fresh.Status, user.Quota, fresh.PrivateData.VideoSubmitAttempt)
			if !inflight {
				claimable, _, _, err := ClaimVideoSubmitPlan(ctx, task.ID)
				require.NoError(t, err)
				require.True(t, claimable, "queued fallback remains claimable")
			}
			require.False(t, result.Won, "the old submission deadline must not refund queued or fresh in-flight fallback")
		})
	}
}

func TestCurrentFallbackUnknownSendExpiresOnce(t *testing.T) {
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "60")
	task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
	require.NoError(t, DB.AutoMigrate(&VideoReconciliation{}, &OnlineTaskOperation{}))
	ctx := context.Background()
	won, err := QueueVideoFaceFallback(ctx, task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
	require.NoError(t, err)
	require.True(t, won)
	won, _, pending, err := ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	require.True(t, won)
	// A legacy fallback without the new send timestamp uses the current plan fence.
	require.Equal(t, plan.DispatchedAt, int64(0))
	require.Greater(t, VideoTaskReconcileDeadline(pending), time.Now().Unix())
	pending.PrivateData.VideoDispatchStarted = true
	require.NoError(t, MarkVideoTaskDispatched(ctx, pending))
	require.NotZero(t, pending.PrivateData.VideoDispatchStartedAt)
	sentAt := time.Now().Add(-2 * time.Minute).Unix()
	pending.PrivateData.VideoDispatchStartedAt = sentAt
	require.NoError(t, DB.Model(pending).Update("private_data", pending.PrivateData).Error)
	require.Equal(t, sentAt+60, VideoTaskReconcileDeadline(pending))
	_, result, err := RefundUnreconciledVideoTask(ctx, task.ID, "current send expired")
	require.NoError(t, err)
	require.True(t, result.Won)
	_, result, err = RefundUnreconciledVideoTask(ctx, task.ID, "current send expired")
	require.NoError(t, err)
	require.False(t, result.Won)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
}

func TestFallbackTargetSourceGroupIsRecheckedAtCommit(t *testing.T) {
	task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
	task.Group = "workbuddy"
	plan.RoutingGroup = "workbuddy"
	require.NoError(t, DB.Model(task).Update("group", task.Group).Error)
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", plan.ChannelID).Update("group", "workbuddy").Error)
	require.NoError(t, DB.Create(&Ability{Group: "workbuddy", Model: plan.ModelName, ChannelId: plan.ChannelID, Enabled: true}).Error)
	won, err := QueueVideoFaceFallback(context.Background(), task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
	require.ErrorIs(t, err, ErrVideoCapacity)
	require.False(t, won)
	require.Zero(t, task.PrivateData.VideoSubmitAttempt)
}
