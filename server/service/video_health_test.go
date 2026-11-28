package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestVideoHealthWarningBoundaries(t *testing.T) {
	require.EqualValues(t, 1140, model.VideoDeliveryAlertAgeSeconds)
	require.Empty(t, VideoHealthWarnings(model.VideoHealth{InFlight: 100, OldestPollOverdueSeconds: 119, OldestSavingAgeSeconds: model.VideoDeliveryAlertAgeSeconds - 1, SavingFailed24h: 1}))
	require.Equal(t, []string{"poll_backlog", "repeated_query_errors", "reconciliation_required", "delivery_delayed_or_failed"}, VideoHealthWarnings(model.VideoHealth{OldestPollOverdueSeconds: 120, PollsWithConsecutiveErrors: 1, UnresolvedSubmissions: 1, OldestUnresolvedAgeSeconds: 600, OldestSavingAgeSeconds: model.VideoDeliveryAlertAgeSeconds}))
}

func TestVideoPollMetricsAreBoundedAndExpire(t *testing.T) {
	now := time.Unix(1800000000, 0)
	observeVideoPollMetric(99999, now, 600, 16000, 429, "upstream_http")
	var found *VideoPollMetric
	for _, m := range VideoPollMetricSnapshot(now) {
		if m.ChannelID == 99999 {
			copy := m
			found = &copy
		}
	}
	require.NotNil(t, found)
	require.EqualValues(t, 1, found.Samples)
	require.EqualValues(t, 1, found.RateLimited)
	require.Zero(t, found.DueDelayBuckets[2])
	require.EqualValues(t, 1, found.DueDelayBuckets[3])
	for _, m := range VideoPollMetricSnapshot(now.Add(61 * time.Minute)) {
		require.NotEqual(t, 99999, m.ChannelID)
	}
}

// The unfunded cleanup table is deliberately absent: its failure must not
// prevent funded task recovery in this same monitor iteration.
func TestVideoRecoveryBootsWithPollingDisabled(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoSubmission{}, &model.VideoPoll{}, &model.VideoDelivery{}))
	task.Platform = "63"
	task.Status = model.TaskStatusSubmitting
	task.SubmitTime = time.Now().Add(-time.Hour).Unix()
	require.NoError(t, model.DB.Save(task).Error)
	old := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = old })
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_POLL_SCHEDULER_ENABLED", "false")
	t.Setenv("VIDEO_HEALTH_NOTIFY_ENABLED", "false")
	stop := StartVideoHealthMonitor()
	defer stop()
	require.Eventually(t, func() bool {
		var current model.Task
		return model.DB.First(&current, task.ID).Error == nil && current.Status == model.TaskStatusFailure
	}, 3*time.Second, 10*time.Millisecond)
}

func TestVideoHealthMonitorClosesUnfundedOrphan(t *testing.T) {
	seedAtomicBillingTask(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoAdmissionGate{}, &model.VideoSubmission{}, &model.VideoPoll{}, &model.VideoDelivery{}, &model.VideoReconciliation{}))
	stale := time.Now().Add(-4 * time.Hour).Unix()
	require.NoError(t, model.DB.Create(&model.VideoSubmission{ID: "monitor-orphan", PublicTaskID: "task_monitor_orphan", State: "submitting", CreatedAt: stale, UpdatedAt: stale}).Error)
	old := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = old })
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_POLL_SCHEDULER_ENABLED", "false")
	t.Setenv("VIDEO_HEALTH_NOTIFY_ENABLED", "false")
	stop := StartVideoHealthMonitor()
	defer stop()
	require.Eventually(t, func() bool {
		var row model.VideoSubmission
		return model.DB.First(&row, "id = ?", "monitor-orphan").Error == nil && row.State == "rejected" && row.ResponseCode == 503 && row.TaskID == 0 && row.ReservedQuota == 0
	}, 3*time.Second, 10*time.Millisecond)
}
