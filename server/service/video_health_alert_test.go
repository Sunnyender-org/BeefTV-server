package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestVideoHealthShowsQueryDiagnosisOnStalledReminderOnce(t *testing.T) {
	h := model.VideoHealth{StalledInFlight: 2, OldestStalledAgeSeconds: 8 * 3600,
		PollsWithConsecutiveErrors: 2, QueryFailureExamples: []model.VideoHealthQueryFailure{
			{TaskID: "task-original", ChannelID: 343, HTTPCode: 200, ErrorCode: "permission_error", Reason: "供应商要求 OpenAI 或 composite 分组"},
		}}
	for _, claims := range [][]model.VideoHealthNoticeClaim{
		{{Kind: "reconciliation_required", Level: 2}},
		{{Kind: "reconciliation_required", Level: 2}, {Kind: "repeated_query_errors", Level: 1}},
	} {
		_, body := videoHealthNoticeText(h, claims)
		require.Contains(t, body, "HTTP 200｜permission_error")
		require.Contains(t, body, "供应商要求 OpenAI 或 composite 分组")
		require.Equal(t, 1, strings.Count(body, "task-original"))
		require.Contains(t, body, "确认任务失败后再退款")
	}
	_, body := videoHealthNoticeText(h, []model.VideoHealthNoticeClaim{{Kind: "repeated_query_errors", Level: 0}})
	require.NotContains(t, body, "task-original")
}

func TestVideoHealthAlertsAreActionableAndQuietAfterDelivery(t *testing.T) {
	seedAtomicBillingTask(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoHealthNotice{}))
	now := time.Unix(1800000000, 0)
	var messages []string
	send := func(_ context.Context, title, body string) error {
		messages = append(messages, title+"\n"+body)
		return nil
	}
	h := model.VideoHealth{ObservedAt: now.Unix(), SavingFailed24h: 1}
	require.NoError(t, notifyVideoHealth(context.Background(), h, now, send))
	require.Empty(t, messages, "historical metric alone never pages")
	h.SavingFailed = 1
	h.SavingFailureExamples = []model.VideoHealthDeliveryFailure{{TaskID: "task-owned", ChannelID: 343, Reason: "invalid_source"}}
	require.NoError(t, notifyVideoHealth(context.Background(), h, now, send))
	require.Len(t, messages, 1)
	require.Contains(t, messages[0], "1 条视频已生成")
	require.Contains(t, messages[0], "task-owned｜渠道 343｜原视频来源未通过校验（invalid_source）")
	require.Contains(t, messages[0], "平台副本尚未保存")
	require.Contains(t, messages[0], "核对用户是否已取回视频")
	require.NotContains(t, messages[0], "但尚未交付")
	require.NotContains(t, messages[0], "在途 0")
	for _, delta := range []time.Duration{time.Minute, 30 * time.Minute, 25 * time.Hour} {
		h.ObservedAt = now.Add(delta).Unix()
		require.NoError(t, notifyVideoHealth(context.Background(), h, now.Add(delta), send))
	}
	require.Len(t, messages, 1, "new callers/restarts and the 24-hour boundary never repeat an acknowledged incident")
	h.SavingFailed = 0
	h.ObservedAt = now.Add(26 * time.Hour).Unix()
	require.NoError(t, notifyVideoHealth(context.Background(), h, now.Add(26*time.Hour), send))
	require.Len(t, messages, 2)
	require.True(t, strings.Contains(messages[1], "已恢复"))
	require.NoError(t, notifyVideoHealth(context.Background(), h, now.Add(27*time.Hour), send))
	require.Len(t, messages, 2)
}

func TestVideoHealthDeliveryTextPreservesFailureWithoutAssumingCustomerDelivery(t *testing.T) {
	h := model.VideoHealth{SavingFailed: 2, SavingFailureExamples: []model.VideoHealthDeliveryFailure{
		{TaskID: "original-a", ChannelID: 343, Reason: "invalid_source"},
		{TaskID: "original-b", ChannelID: 417, Reason: "transfer_retry"},
	}}
	_, body := videoHealthNoticeText(h, []model.VideoHealthNoticeClaim{{Kind: "delivery_delayed_or_failed", Level: 2}})
	require.Contains(t, body, "2 条视频已生成，但平台副本尚未保存")
	require.Contains(t, body, "original-a｜渠道 343｜原视频来源未通过校验")
	require.Contains(t, body, "original-b｜渠道 417｜转存重试后仍未保存")
	require.Contains(t, body, "核对用户是否已取回视频")
	require.NotContains(t, body, "来源尚未配置")
	require.NotContains(t, body, "但尚未交付")
	require.Contains(t, body, "不要重新生成或重复扣费")
}

func TestVideoHealthTransientQueriesDoNotPage(t *testing.T) {
	seedAtomicBillingTask(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoHealthNotice{}))
	now := time.Unix(1800000000, 0)
	calls := 0
	send := func(context.Context, string, string) error { calls++; return nil }
	h := model.VideoHealth{ObservedAt: now.Unix(), PollsDue: 30, OldestPollOverdueSeconds: 121, PollsWithConsecutiveErrors: 1}
	require.NoError(t, notifyVideoHealth(context.Background(), h, now, send))
	h = model.VideoHealth{ObservedAt: now.Add(time.Minute).Unix()}
	require.NoError(t, notifyVideoHealth(context.Background(), h, now.Add(time.Minute), send))
	require.Zero(t, calls)
}

func TestVideoHealthLongRunningTaskDoesNotClaimZeroUnknownSubmissions(t *testing.T) {
	title, body := videoHealthNoticeText(model.VideoHealth{
		InFlight: 1, OldestTaskAgeSeconds: 90000, StalledInFlight: 1, OldestStalledAgeSeconds: 90000,
	}, []model.VideoHealthNoticeClaim{{Kind: "reconciliation_required", Level: 1}})
	require.Contains(t, title, "需要处理")
	require.Contains(t, body, "1 条在途任务已超过 6 小时（最久 25 小时）")
	require.NotContains(t, body, "结果不明")
}

// A single stranded submission already holds a customer's money; the count
// alone cannot page for it, because the first incident of the kind already
// acknowledged the level. Its age is what has to escalate.
func TestVideoHealthPagesOnTheAgeOfASingleUnresolvedSubmission(t *testing.T) {
	// The alert only promises a refund where the deadline is actually enforced.
	enableVideoReconcileSweep(t)
	seedAtomicBillingTask(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoHealthNotice{}))
	now := time.Unix(1800000000, 0)
	var messages []string
	send := func(_ context.Context, _ string, body string) error {
		messages = append(messages, body)
		return nil
	}
	// A previous incident of this kind was already acknowledged at level 1.
	require.NoError(t, model.DB.Where("kind = ?", "reconciliation_required").Delete(&model.VideoHealthNotice{}).Error)
	require.NoError(t, model.DB.Create(&model.VideoHealthNotice{
		Kind: "reconciliation_required", ObservedAt: now.Add(-2 * time.Hour).Unix(),
		ActiveSince: now.Add(-2 * time.Hour).Unix(), Level: 1, NotifiedLevel: 1,
		LastSentAt: now.Add(-2 * time.Hour).Unix(),
	}).Error)

	h := model.VideoHealth{ObservedAt: now.Unix(), UnresolvedSubmissions: 1, OldestUnresolvedAgeSeconds: 16 * 60}
	require.NoError(t, notifyVideoHealth(context.Background(), h, now, send))
	require.Len(t, messages, 1, "one submission stuck for 16 minutes must page on its own")
	require.Contains(t, messages[0], "最久已等待 16 分钟")
	require.Contains(t, messages[0], "自动全额退款")

	// It keeps reminding while the money stays held, on the configured interval.
	remind := func(after time.Duration, age int64) {
		at := now.Add(after)
		require.NoError(t, notifyVideoHealth(context.Background(), model.VideoHealth{
			ObservedAt: at.Unix(), UnresolvedSubmissions: 1, OldestUnresolvedAgeSeconds: age,
		}, at, send))
	}
	remind(29*time.Minute, 45*60)
	require.Len(t, messages, 1, "reminders respect their interval")
	remind(31*time.Minute, 47*60)
	require.Len(t, messages, 2, "an acknowledged incident must not silence a still-open one")

	// Fresh and recently resolved submissions stay quiet.
	messages = nil
	require.NoError(t, model.DB.Model(&model.VideoHealthNotice{}).Where("kind = ?", "reconciliation_required").Updates(map[string]any{"notified_level": 0, "last_sent_at": 0}).Error)
	require.NoError(t, notifyVideoHealth(context.Background(), model.VideoHealth{ObservedAt: now.Add(time.Hour).Unix(), UnresolvedSubmissions: 0}, now.Add(time.Hour), send))
	require.Empty(t, messages)
}

// A task that reached the provider and never finished holds the same money as an
// unresolved submission, and has no deadline to expire it. It has to keep
// reminding, otherwise the only remaining exit is an operator noticing by hand.
func TestVideoHealthKeepsRemindingWhileATaskNeverFinishes(t *testing.T) {
	enableVideoReconcileSweep(t)
	seedAtomicBillingTask(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoHealthNotice{}))
	now := time.Unix(1800000000, 0)
	var messages []string
	send := func(_ context.Context, _ string, body string) error {
		messages = append(messages, body)
		return nil
	}
	require.NoError(t, model.DB.Where("kind = ?", "reconciliation_required").Delete(&model.VideoHealthNotice{}).Error)

	stalled := func(at time.Time) model.VideoHealth {
		return model.VideoHealth{ObservedAt: at.Unix(), InFlight: 1, OldestTaskAgeSeconds: 7 * 3600, StalledInFlight: 1, OldestStalledAgeSeconds: 7 * 3600}
	}
	require.NoError(t, notifyVideoHealth(context.Background(), stalled(now), now, send))
	require.Len(t, messages, 1)
	require.Contains(t, messages[0], "1 条在途任务已超过 6 小时")
	require.Contains(t, messages[0], "勿仅按等待时长推断失败")

	// No unresolved submission is involved: the reminder comes from the stall.
	require.NoError(t, notifyVideoHealth(context.Background(), stalled(now.Add(31*time.Minute)), now.Add(31*time.Minute), send))
	require.Len(t, messages, 2, "a task that never finishes must not go quiet")

	// A healthy long generation stays a single notification.
	messages = nil
	require.NoError(t, model.DB.Model(&model.VideoHealthNotice{}).Where("kind = ?", "reconciliation_required").Updates(map[string]any{"notified_level": 0, "last_sent_at": 0}).Error)
	healthy := func(at time.Time) model.VideoHealth {
		return model.VideoHealth{ObservedAt: at.Unix(), InFlight: 1, OldestTaskAgeSeconds: 3 * 60}
	}
	require.NoError(t, notifyVideoHealth(context.Background(), healthy(now), now, send))
	require.NoError(t, notifyVideoHealth(context.Background(), healthy(now.Add(time.Hour)), now.Add(time.Hour), send))
	require.Empty(t, messages, "a three-minute-old generation is not an incident")
}

func TestVideoHealthWaitsForAcceptanceAndOnlyRecoversNotifiedIncidents(t *testing.T) {
	seedAtomicBillingTask(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoHealthNotice{}))
	require.NoError(t, model.DB.Where("kind = ?", "reconciliation_required").Delete(&model.VideoHealthNotice{}).Error)
	now := time.Unix(1800000000, 0)
	var messages []string
	send := func(_ context.Context, title, body string) error {
		messages = append(messages, title+"\n"+body)
		return nil
	}
	observe := func(after time.Duration, count, age int64) {
		at := now.Add(after)
		h := model.VideoHealth{
			ObservedAt: at.Unix(), UnresolvedSubmissions: count, OldestUnresolvedAgeSeconds: age,
			UnresolvedSubmissionExamples: []model.VideoHealthSubmissionExample{{TaskID: "task-late", ChannelID: 343}},
		}
		require.NoError(t, notifyVideoHealth(context.Background(), h, at, send))
	}
	observe(0, 1, 175)
	observe(time.Minute, 1, 235)
	observe(5*time.Minute, 0, 0)
	require.Empty(t, messages, "a delayed callback produces neither an alert nor a recovery")
	observe(10*time.Minute, 1, 599)
	require.Empty(t, messages)
	observe(11*time.Minute, 1, 600)
	require.Len(t, messages, 1)
	require.Contains(t, messages[0], "task-late｜渠道 343")
	require.Contains(t, messages[0], "/console/task")
	observe(12*time.Minute, 1, 660)
	require.Len(t, messages, 1)
	observe(13*time.Minute, 0, 0)
	observe(14*time.Minute, 0, 0)
	require.Len(t, messages, 2, "one recovery for the aggregate incident")
	require.Contains(t, messages[1], "已恢复")
	observe(15*time.Minute, 1, 120)
	observe(16*time.Minute, 0, 0)
	require.Len(t, messages, 2, "a subsequent transient remains quiet")
}

func TestVideoHealthBurstAndShortRefundDeadlineBypassNormalWait(t *testing.T) {
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "600")
	require.Empty(t, VideoHealthWarnings(model.VideoHealth{UnresolvedSubmissions: 1, OldestUnresolvedAgeSeconds: 299}))
	require.Contains(t, VideoHealthWarnings(model.VideoHealth{UnresolvedSubmissions: 1, OldestUnresolvedAgeSeconds: 300}), "reconciliation_required")
	require.Contains(t, VideoHealthWarnings(model.VideoHealth{UnresolvedSubmissions: 5, OldestUnresolvedAgeSeconds: 120}), "reconciliation_required")
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "0")
	require.Empty(t, VideoHealthWarnings(model.VideoHealth{UnresolvedSubmissions: 4, OldestUnresolvedAgeSeconds: 599}))
	require.Contains(t, VideoHealthWarnings(model.VideoHealth{UnresolvedSubmissions: 1, OldestUnresolvedAgeSeconds: 600}), "reconciliation_required")
}

func TestVideoHealthStallDoesNotPageYoungUnresolvedSubmissions(t *testing.T) {
	seedAtomicBillingTask(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoHealthNotice{}))
	require.NoError(t, model.DB.Where("kind = ?", "reconciliation_required").Delete(&model.VideoHealthNotice{}).Error)
	now := time.Unix(1800000000, 0)
	var messages []string
	send := func(_ context.Context, _ string, body string) error {
		messages = append(messages, body)
		return nil
	}
	for _, delta := range []time.Duration{0, 31 * time.Minute} {
		at := now.Add(delta)
		h := model.VideoHealth{
			ObservedAt: at.Unix(), StalledInFlight: 1, OldestStalledAgeSeconds: 7 * 3600,
			UnresolvedSubmissions: 1, OldestUnresolvedAgeSeconds: 120,
			UnresolvedSubmissionExamples: []model.VideoHealthSubmissionExample{{TaskID: "task-young", ChannelID: 343}},
		}
		require.NoError(t, notifyVideoHealth(context.Background(), h, at, send))
	}
	require.Len(t, messages, 2, "stall alert and reminder remain active")
	for _, body := range messages {
		require.Contains(t, body, "视频长时间未结束")
		require.NotContains(t, body, "task-young")
		require.NotContains(t, body, "视频受理待核对")
		require.NotContains(t, body, "退款")
	}
}

func TestVideoUnfundedCleanupNoticeDoesNotPromiseRefund(t *testing.T) {
	title, body := videoHealthNoticeText(model.VideoHealth{UnfundedSubmissionBacklog: 1}, []model.VideoHealthNoticeClaim{{Kind: "submission_cleanup_pending", Level: 1}})
	require.Contains(t, title, "需要处理")
	require.Contains(t, body, "未扣费")
	require.Contains(t, body, "提交记录清理异常")
	require.NotContains(t, body, "自动全额退款")
	require.NotContains(t, body, "尚未确认供应商")
	require.Equal(t, []string{"submission_cleanup_pending"}, VideoHealthWarnings(model.VideoHealth{UnfundedSubmissionBacklog: 1}))
}
