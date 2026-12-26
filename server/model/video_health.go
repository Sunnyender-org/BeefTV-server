package model

import (
	"context"
	"gorm.io/gorm"
	"sort"
	"time"
)

// VideoHealth is an operational projection of the durable owners. It never
// exposes prompts, keys, supplier URLs or wallet/customer identifiers.
type VideoHealth struct {
	UnfundedSubmissionBacklog int64 `json:"unfunded_submission_backlog"`
	BillingLogBacklog         int64 `json:"billing_log_backlog"`
	SavingSamples24h          int   `json:"saving_samples_24h"`
	SavingP95Seconds          int64 `json:"saving_p95_seconds"`
	ObservedAt                int64 `json:"observed_at"`
	InFlight                  int64 `json:"in_flight"`
	OldestTaskAgeSeconds      int64 `json:"oldest_task_age_seconds"`
	// A submitted task that has a provider identity but never reaches a terminal
	// state is polled forever with the reservation held: the deadline sweep does
	// not apply to it, so without a durable age signal nothing would ever say so.
	StalledInFlight              int64                          `json:"stalled_in_flight"`
	OldestStalledAgeSeconds      int64                          `json:"oldest_stalled_age_seconds"`
	PollsDue                     int64                          `json:"polls_due"`
	OldestPollOverdueSeconds     int64                          `json:"oldest_poll_overdue_seconds"`
	PollsWithConsecutiveErrors   int64                          `json:"polls_with_consecutive_errors"`
	QueryFailureExamples         []VideoHealthQueryFailure      `json:"query_failure_examples,omitempty"`
	SuccessfulTasks24h           int64                          `json:"successful_tasks_24h"`
	FailedTasks24h               int64                          `json:"failed_tasks_24h"`
	UnresolvedSubmissions        int64                          `json:"unresolved_submissions"`
	OldestUnresolvedAgeSeconds   int64                          `json:"oldest_unresolved_age_seconds"`
	UnresolvedSubmissionExamples []VideoHealthSubmissionExample `json:"unresolved_submission_examples,omitempty"`
	Saving                       int64                          `json:"saving"`
	SavingFailed24h              int64                          `json:"saving_failed_24h"`
	SavingFailed                 int64                          `json:"saving_failed"`
	SavingFailedAcknowledged     int64                          `json:"saving_failed_acknowledged"`
	SavingFailureExamples        []VideoHealthDeliveryFailure   `json:"saving_failure_examples,omitempty"`
	OldestSavingAgeSeconds       int64                          `json:"oldest_saving_age_seconds"`
}

type VideoHealthSubmissionExample struct {
	TaskID    string `json:"task_id"`
	ChannelID int    `json:"channel_id"`
}

type VideoHealthQueryFailure struct {
	TaskID    string `json:"task_id"`
	ChannelID int    `json:"channel_id"`
	HTTPCode  int    `json:"http_code"`
	ErrorCode string `json:"error_code"`
	Reason    string `json:"reason"`
}

type VideoHealthDeliveryFailure struct {
	TaskID    string `json:"task_id"`
	ChannelID int    `json:"channel_id"`
	Reason    string `json:"reason"`
}

func ReadVideoHealth(ctx context.Context, now time.Time) (VideoHealth, error) {
	h := VideoHealth{ObservedAt: now.Unix()}
	db := DB.WithContext(ctx)
	var oldest struct{ Value int64 }
	if err := videoPollingTasks(db).Count(&h.InFlight).Error; err != nil {
		return h, err
	}
	if err := videoPollingTasks(db).Select("COALESCE(MIN(submit_time),0) AS value").Scan(&oldest).Error; err != nil {
		return h, err
	}
	if oldest.Value > 0 {
		h.OldestTaskAgeSeconds = max(int64(0), now.Unix()-oldest.Value)
	}
	// Anything still in flight well past any legitimate generation is stalled,
	// whether it is polling a provider that never answers or waiting on an
	// operator. Age alone never fails a task; it only has to be visible.
	stalledBefore := now.Add(-time.Duration(VideoStalledTaskAgeSeconds()) * time.Second).Unix()
	if err := videoPollingTasks(db).Where("submit_time < ?", stalledBefore).Count(&h.StalledInFlight).Error; err != nil {
		return h, err
	}
	if err := videoPollingTasks(db).Where("submit_time < ?", stalledBefore).Select("COALESCE(MIN(submit_time),0) AS value").Scan(&oldest).Error; err != nil {
		return h, err
	}
	if oldest.Value > 0 {
		h.OldestStalledAgeSeconds = max(int64(0), now.Unix()-oldest.Value)
	}
	due := func() *gorm.DB {
		return db.Model(&VideoPoll{}).Where("active = ? AND next_poll_at < ?", true, now.UnixMilli())
	}
	if err := due().Count(&h.PollsDue).Error; err != nil {
		return h, err
	}
	if err := due().Select("COALESCE(MIN(next_poll_at),0) AS value").Scan(&oldest).Error; err != nil {
		return h, err
	}
	if oldest.Value > 0 {
		h.OldestPollOverdueSeconds = max(int64(0), (now.UnixMilli()-oldest.Value)/1000)
	}
	if err := db.Model(&VideoPoll{}).Where("active = ? AND failures >= ?", true, 5).Count(&h.PollsWithConsecutiveErrors).Error; err != nil {
		return h, err
	}
	if h.PollsWithConsecutiveErrors > 0 {
		if err := db.Table("video_polls AS p").Joins("JOIN tasks t ON t.id = p.task_id").
			Select("t.task_id, p.channel_id, p.last_http_code AS http_code, p.last_error_code AS error_code, p.last_error_detail AS reason").
			Where("p.active = ? AND p.failures >= ? AND t.status NOT IN ?", true, 5, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).
			Order("t.submit_time ASC, t.id ASC").Limit(5).Scan(&h.QueryFailureExamples).Error; err != nil {
			return h, err
		}
	}
	for _, item := range []struct {
		state TaskStatus
		count *int64
	}{{TaskStatusSuccess, &h.SuccessfulTasks24h}, {TaskStatusFailure, &h.FailedTasks24h}} {
		if err := videoTasks(db).Where("status = ? AND finish_time >= ?", item.state, now.Add(-24*time.Hour).Unix()).Count(item.count).Error; err != nil {
			return h, err
		}
	}
	unfunded := unfundedVideoSubmissions(db).Where("created_at < ? AND updated_at < ?", now.Add(-10*time.Minute).Unix(), now.Add(-10*time.Minute).Unix())
	if err := unfunded.Count(&h.UnfundedSubmissionBacklog).Error; err != nil {
		return h, err
	}
	// Submissions that already published terminal billing logs (version >= 3)
	// or belonged to a task row that was later purged (s.task_id > 0 with no
	// matching task) are historical records, not active reconciliation work.
	unresolved := func() *gorm.DB {
		return db.Table("video_submissions AS s").Joins("LEFT JOIN tasks t ON t.id = s.task_id").
			Where("s.id NOT IN (?)", unfundedVideoSubmissions(db).Select("video_submissions.id")).
			Where("s.published_log_version < ?", 3).
			Where("(s.state = ? OR (s.state = ? AND s.created_at < ?)) AND ((t.id IS NULL AND s.task_id = ?) OR t.status IN ?)",
				"unknown", "submitting", now.Add(-10*time.Minute).Unix(), 0, []TaskStatus{TaskStatusSubmitting, TaskStatusReconciling})
	}
	if err := unresolved().Count(&h.UnresolvedSubmissions).Error; err != nil {
		return h, err
	}
	// A single unresolved submission ages into an alert on its own; the count
	// alone cannot say how long a customer's money has been held.
	if err := unresolved().Select("COALESCE(MIN(COALESCE(NULLIF(t.submit_time, 0), s.created_at)),0) AS value").Scan(&oldest).Error; err != nil {
		return h, err
	}
	if oldest.Value > 0 {
		h.OldestUnresolvedAgeSeconds = max(int64(0), now.Unix()-oldest.Value)
	}
	if h.UnresolvedSubmissions > 0 {
		if err := unresolved().Select("s.public_task_id AS task_id, s.channel_id").
			Order("COALESCE(NULLIF(t.submit_time, 0), s.created_at) ASC, s.id ASC").
			Limit(5).Scan(&h.UnresolvedSubmissionExamples).Error; err != nil {
			return h, err
		}
	}
	saving := func() *gorm.DB {
		return db.Table("video_deliveries AS d").Joins("JOIN tasks t ON t.id = d.task_id").Where("d.state = ?", "pending")
	}
	if err := saving().Count(&h.Saving).Error; err != nil {
		return h, err
	}
	if err := saving().Select("COALESCE(MIN(t.finish_time),0) AS value").Scan(&oldest).Error; err != nil {
		return h, err
	}
	if oldest.Value > 0 {
		h.OldestSavingAgeSeconds = max(int64(0), now.Unix()-oldest.Value)
	}
	if err := db.Table("video_deliveries AS d").Joins("JOIN tasks t ON t.id = d.task_id").Where("d.state = ? AND t.finish_time >= ?", "failed", now.Add(-24*time.Hour).Unix()).Count(&h.SavingFailed24h).Error; err != nil {
		return h, err
	}
	// Current unfulfilled deliveries are actionable even after 24 hours. Deleted
	// tasks transition their delivery to cleanup/cancelled via the task lifecycle.
	failed := func() *gorm.DB {
		return db.Table("video_deliveries AS d").Joins("JOIN tasks t ON t.id = d.task_id").
			Where("d.state = ? AND t.status = ?", "failed", TaskStatusSuccess)
	}
	if err := failed().Count(&h.SavingFailed).Error; err != nil {
		return h, err
	}
	if err := db.Table("video_deliveries AS d").Joins("JOIN tasks t ON t.id = d.task_id").
		Where("d.state = ? AND t.status = ?", VideoDeliveryFailedAcknowledged, TaskStatusSuccess).
		Count(&h.SavingFailedAcknowledged).Error; err != nil {
		return h, err
	}
	if h.SavingFailed > 0 {
		if err := failed().Select("t.task_id, t.channel_id, d.last_error AS reason").Order("d.id DESC").Limit(5).Scan(&h.SavingFailureExamples).Error; err != nil {
			return h, err
		}
	}
	terminalSQL, terminalArgs := TaskTerminalLogReadySQL("t")
	cutoff := now.Add(-time.Minute).Unix()
	backlogSQL := "SELECT COUNT(*) FROM (" +
		"SELECT s.id FROM video_submissions AS s JOIN tasks t ON t.id = s.task_id WHERE s.task_id > 0 AND s.log_version > s.published_log_version AND s.updated_at < ? " +
		"UNION " +
		"SELECT s.id FROM video_submissions AS s JOIN tasks t ON t.id = s.task_id WHERE s.task_id > 0 AND s.published_log_version < ? AND " + terminalSQL + " AND t.finish_time < ?" +
		") AS backlog"
	backlogArgs := make([]any, 0, len(terminalArgs)+3)
	backlogArgs = append(backlogArgs, cutoff, 3)
	backlogArgs = append(backlogArgs, terminalArgs...)
	backlogArgs = append(backlogArgs, cutoff)
	if err := db.Raw(backlogSQL, backlogArgs...).Scan(&h.BillingLogBacklog).Error; err != nil {
		return h, err
	}
	var samples []struct{ Seconds int64 }
	if err := db.Table("video_deliveries AS d").Joins("JOIN tasks t ON t.id = d.task_id").Select("d.completed_at - t.finish_time AS seconds").Where("d.completed_at >= ? AND t.finish_time > ? AND d.completed_at >= t.finish_time", now.Add(-24*time.Hour).Unix(), 0).Order("d.completed_at DESC").Limit(10000).Scan(&samples).Error; err != nil {
		return h, err
	}
	h.SavingSamples24h = len(samples)
	if len(samples) > 0 {
		sort.Slice(samples, func(i, j int) bool { return samples[i].Seconds < samples[j].Seconds })
		h.SavingP95Seconds = samples[(len(samples)*95+99)/100-1].Seconds
	}
	return h, nil
}

// Per-channel aggregates are bounded by configured providers, never by task ID.
// These are current-state counts, not attempt error rates or generation SLAs.
type VideoChannelHealth struct {
	ChannelID         int   `json:"channel_id"`
	InFlight          int64 `json:"in_flight"`
	OldestSubmittedAt int64 `json:"oldest_submitted_at"`
}

func ReadVideoChannelHealth(ctx context.Context) ([]VideoChannelHealth, error) {
	var rows []VideoChannelHealth
	err := videoPollingTasks(DB.WithContext(ctx)).Select("channel_id, COUNT(*) AS in_flight, MIN(submit_time) AS oldest_submitted_at").Group("channel_id").Order("channel_id").Scan(&rows).Error
	return rows, err
}
