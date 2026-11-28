package model

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

var (
	ErrVideoCallbackTaskNotFound      = errors.New("video callback task not found")
	ErrVideoCallbackIdentityMismatch  = errors.New("upstream task identity mismatch")
	ErrVideoTaskNotAwaitingAcceptance = errors.New("video task is not awaiting provider acceptance")
)

type videoCallbackAttemptKey struct{}
type videoCallbackStatusKey struct{}

func WithVideoCallbackAttempt(ctx context.Context, attempt int) context.Context {
	return context.WithValue(ctx, videoCallbackAttemptKey{}, attempt)
}

func WithVideoCallbackStatus(ctx context.Context, status string) context.Context {
	return context.WithValue(ctx, videoCallbackStatusKey{}, status)
}

func VideoCallbackStatusFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	status, _ := ctx.Value(videoCallbackStatusKey{}).(string)
	return status
}

// IsIntermediateProviderCallbackStatus reports whether an upstream callback
// explicitly announces a non-terminal queue/running transition (for example,
// BytePlus ModelArk sends `queued` and `running` webhooks before `succeeded` /
// `failed` / `expired`). Such transitions still rescue a lost create response
// and confirm channel webhook liveness, without forcing a redundant GET poll.
func IsIntermediateProviderCallbackStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "queued", "running", "processing", "submitted", "in_progress", "in-progress", "pending", "starting", "queueing", "preparing", "waiting", "in_queue", "created", "not_start", "notstart":
		return true
	default:
		return false
	}
}

// AttachVideoCallbackAcceptance records the provider identity a signed callback
// reported when the synchronous create response was lost, or wakes the active
// poll immediately when an already-accepted task reports completion.
//
// The returned bool is true only when the callback performed initial acceptance
// publication; completion wakeups and repeated callbacks return false.
func AttachVideoCallbackAcceptance(ctx context.Context, publicTaskID string, upstreamTaskID string, source string) (Task, bool, error) {
	var task Task
	attached := false
	publicTaskID = strings.TrimSpace(publicTaskID)
	upstreamTaskID = strings.TrimSpace(upstreamTaskID)
	if publicTaskID == "" || upstreamTaskID == "" {
		return task, false, errors.New("video callback identity missing")
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", publicTaskID).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrVideoCallbackTaskNotFound
			}
			return err
		}
		isVideo := IsVideoTaskPlatform(task.Platform)
		isDurableImage := !isVideo && task.PrivateData.ImageRecovery != nil
		if !isVideo && !isDurableImage {
			return ErrVideoCallbackTaskNotFound
		}
		attempt, _ := ctx.Value(videoCallbackAttemptKey{}).(int)
		if attempt != task.PrivateData.VideoSubmitAttempt {
			return ErrVideoCallbackIdentityMismatch
		}
		existing := strings.TrimSpace(task.PrivateData.UpstreamTaskID)
		if existing != "" && existing != upstreamTaskID {
			return ErrVideoCallbackIdentityMismatch
		}
		if isDurableImage {
			if task.Status == TaskStatusSuccess || task.Status == TaskStatusFailure {
				if existing == "" {
					return ErrVideoTaskNotAwaitingAcceptance
				}
				return nil
			}
			if existing == "" {
				task.PrivateData.UpstreamTaskID = upstreamTaskID
				if err := tx.Model(&task).Update("private_data", task.PrivateData).Error; err != nil {
					return err
				}
				attached = true
			} else if IsIntermediateProviderCallbackStatus(VideoCallbackStatusFromContext(ctx)) {
				return nil
			}
			return tx.Model(&VideoPoll{}).
				Where("task_id = ? AND active = ? AND lease_id <> ?", task.ID, true, "online-initial").
				Updates(map[string]any{"next_poll_at": time.Now().UnixMilli(), "failures": 0}).Error
		}
		switch task.Status {
		case TaskStatusSubmitting, TaskStatusReconciling:
		case TaskStatusSuccess, TaskStatusFailure:
			if existing == "" {
				return ErrVideoTaskNotAwaitingAcceptance
			}
			return nil
		default:
			if existing == "" && strings.TrimSpace(task.GetUpstreamTaskID()) != upstreamTaskID {
				return ErrVideoTaskNotAwaitingAcceptance
			}
			if IsIntermediateProviderCallbackStatus(VideoCallbackStatusFromContext(ctx)) {
				return nil
			}
			return activateVideoPollWithDB(tx, task)
		}
		pending := task
		pending.PrivateData.UpstreamTaskID = upstreamTaskID
		// The callback carries the provider's own accounting, which the poll
		// settles from. Acceptance only re-points the reservation at the
		// accepted amount, exactly like the synchronous path.
		quota := task.Quota
		if task.PrivateData.VideoAcceptanceQuota != nil {
			quota = *task.PrivateData.VideoAcceptanceQuota
		}
		fromStatus := task.Status
		batchID, err := videoBatchIDForTaskWithDB(tx, task.ID)
		if err != nil {
			return err
		}
		switch {
		case task.PrivateData.VideoFaceFallback != nil:
			if err := attachVideoFaceFallbackAcceptanceWithDB(tx, &pending, fromStatus); err != nil {
				return err
			}
		case batchID != "":
			if err := attachVideoBatchTaskAcceptanceWithDB(tx, batchID, &pending, quota, fromStatus); err != nil {
				return err
			}
		case task.PrivateData.VideoSubmissionID != "":
			if err := attachVideoTaskAcceptanceWithDB(tx, task.PrivateData.VideoSubmissionID, &pending, quota, fromStatus); err != nil {
				return err
			}
		default:
			// Legacy tasks predate the submission journal and have no fence row.
			pending.Status = TaskStatusNotStart
			if err := tx.Save(&pending).Error; err != nil {
				return err
			}
		}
		task, attached = pending, true
		if err := activateVideoPollWithDB(tx, task); err != nil {
			return err
		}
		if strings.TrimSpace(source) == "" {
			source = "provider callback"
		}
		return tx.Create(&VideoReconciliation{
			TaskID:    task.ID,
			AdminID:   0, // system: nobody operator-initiated this acceptance
			Reason:    source + " published upstream task " + upstreamTaskID,
			CreatedAt: time.Now().Unix(),
		}).Error
	})
	if err != nil {
		return task, false, err
	}
	if attached {
		_ = InvalidateUserCache(task.UserId)
		invalidateVideoToken(task.PrivateData.TokenId)
	}
	return task, attached, nil
}

// WakeActivePollByUpstreamTaskID wakes an active non-terminal poll row when an
// account-level webhook (e.g. Tencent VOD NotificationUrl) arrives without a
// signed SessionContext token.
func WakeActivePollByUpstreamTaskID(ctx context.Context, provider string, upstreamTaskID string) (Task, bool, error) {
	var matched Task
	upstreamTaskID = strings.TrimSpace(upstreamTaskID)
	if upstreamTaskID == "" {
		return matched, false, nil
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	q := DB.WithContext(ctx).Table("tasks").
		Select("tasks.*").
		Joins("JOIN video_polls ON video_polls.task_id = tasks.id").
		Where("video_polls.active = ? AND tasks.status NOT IN ?", true, []TaskStatus{TaskStatusSuccess, TaskStatusFailure})
	switch provider {
	case "vod", "tencent":
		q = q.Where("tasks.platform IN ?", []constant.TaskPlatform{
			constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTencent)),
			constant.TaskPlatformManagedAudio,
			constant.TaskPlatformSyncImage,
			constant.TaskPlatformOnlineImage,
		})
	case "mps":
		q = q.Where("tasks.platform IN ?", []constant.TaskPlatform{
			constant.TaskPlatformMPSUpscale,
			constant.TaskPlatformMPSSubtitleErase,
		})
	default:
		return Task{}, false, nil
	}
	const pageSize = 500
	var afterID int64
	for {
		var candidates []Task
		if err := q.Session(&gorm.Session{}).Where("tasks.id > ?", afterID).Order("tasks.id ASC").Limit(pageSize).Find(&candidates).Error; err != nil {
			return matched, false, err
		}
		if len(candidates) == 0 {
			break
		}
		for i := range candidates {
			if strings.TrimSpace(candidates[i].GetUpstreamTaskID()) == upstreamTaskID {
				matched = candidates[i]
				break
			}
		}
		if matched.ID != 0 || len(candidates) < pageSize {
			break
		}
		afterID = candidates[len(candidates)-1].ID
	}
	if matched.ID == 0 {
		return Task{}, false, nil
	}
	if IsIntermediateProviderCallbackStatus(VideoCallbackStatusFromContext(ctx)) {
		return matched, false, nil
	}
	now := time.Now().UnixMilli()
	res := DB.WithContext(ctx).Model(&VideoPoll{}).
		Where("task_id = ? AND active = ? AND lease_id <> ?", matched.ID, true, "online-initial").
		Updates(map[string]any{"next_poll_at": now, "failures": 0})
	if res.Error != nil {
		return matched, false, res.Error
	}
	if res.RowsAffected == 0 {
		return matched, false, nil
	}
	return matched, true, nil
}

// VideoTaskAcceptanceState reports whether this exact provider identity is
// already published, and whether the amount the callback accepted still matches
// the quota this caller would apply. A callback can win the race against a slow
// synchronous response: that is the same acceptance, not a fence violation, so
// the caller must not turn it into a client-visible failure. A differing quota
// is the caller's business: acceptance cannot re-run, so the adjustment has to
// be reconciled somewhere the caller can see it.
func VideoTaskAcceptanceState(taskID int64, upstreamTaskID string, quota int) (accepted bool, quotaMatches bool) {
	if taskID <= 0 || strings.TrimSpace(upstreamTaskID) == "" {
		return false, false
	}
	var task Task
	if err := DB.Select("id", "private_data", "quota").First(&task, taskID).Error; err != nil {
		return false, false
	}
	if task.PrivateData.UpstreamTaskID != upstreamTaskID {
		return false, false
	}
	acceptedQuota := task.Quota
	if task.PrivateData.VideoAcceptanceQuota != nil {
		acceptedQuota = *task.PrivateData.VideoAcceptanceQuota
	}
	return true, acceptedQuota == quota
}

// activateVideoPollWithDB makes a recovered or completed-callback task pollable
// immediately without disturbing an active worker's lease.
func activateVideoPollWithDB(tx *gorm.DB, task Task) error {
	now := time.Now().UnixMilli()
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&VideoPoll{
		TaskID: task.ID, ChannelID: task.ChannelId, NextPollAt: now, Active: true,
	}).Error; err != nil {
		return err
	}
	return tx.Model(&VideoPoll{}).Where("task_id = ?", task.ID).
		Updates(map[string]any{"active": true, "next_poll_at": now, "failures": 0}).Error
}
