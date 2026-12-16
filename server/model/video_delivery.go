package model

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrVideoDeliveryUnavailable = errors.New("video delivery task is not available")

// Retrieval and the storage upload are sequential. A slow source or large
// managed video (up to 2 GiB) must fit inside the attempt budget so worker
// transfer (840s) < API transfer client (870s) < presigned PUT (900s) <
// attempt (16m) < lease (17m) < alert age (19m). Leases and cleanup share this bound.
const VideoDeliveryAttemptTimeout = 16 * time.Minute
const videoDeliveryLeaseDuration = VideoDeliveryAttemptTimeout + time.Minute
const VideoDeliveryAlertAgeSeconds = int64((videoDeliveryLeaseDuration + 2*time.Minute) / time.Second)

// An operator can close a historical backup incident without claiming a stored
// object. The task's failed delivery projection and original error stay intact.
const VideoDeliveryFailedAcknowledged = "failed_acknowledged"

// RetryFailedVideoDelivery only requeues storage of an existing successful video.
// The source comes from the stored provider response, never from operator input.
// Task -> delivery lock order matches completion/deletion; billing is untouched.
func RetryFailedVideoDelivery(db *gorm.DB, publicID string) (string, error) {
	state := ""
	err := db.Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", publicID).First(&task).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSuccess || !IsVideoTaskPlatform(task.Platform) || task.Platform == constant.TaskPlatformTokenHub3D || task.ResultHidden() || task.PrivateData.ExternalVideoOutput || task.PrivateData.DirectVideoDelivery || (task.PrivateData.BillingState != "" && task.PrivateData.BillingState != TaskBillingSettled) {
			return ErrVideoDeliveryUnavailable
		}
		var job VideoDelivery
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", task.ID).First(&job).Error; err != nil {
			return err
		}
		if (job.State == "ready" && task.PrivateData.ResultObjectKey != "") || (job.State == "pending" && task.PrivateData.VideoDeliveryState == "pending") {
			state = job.State
			return nil
		}
		if (job.State != "failed" && job.State != VideoDeliveryFailedAcknowledged) || task.PrivateData.VideoDeliveryState != "failed" || task.PrivateData.ResultObjectKey != "" || job.LeaseUntil > time.Now().Unix() {
			return ErrVideoDeliveryUnavailable
		}
		source := job.SourceURL
		if job.LastError == "invalid_source" || source == "" {
			var evidence struct {
				URL     string `json:"url"`
				Content struct {
					VideoURL string `json:"video_url"`
				} `json:"content"`
			}
			if common.Unmarshal(task.Data, &evidence) != nil {
				if job.LastError == "invalid_source" {
					return ErrVideoDeliveryUnavailable
				}
			} else if evidence.Content.VideoURL != "" {
				source = evidence.Content.VideoURL
			} else if evidence.URL != "" {
				source = evidence.URL
			}
			if source == "" && job.LastError != "invalid_source" {
				source = task.DirectVideoSource()
			}
		}
		if source != "" && !allowedDeliverySource(source) {
			return errors.New("video source must be an HTTPS media URL before retrying delivery")
		}
		now := time.Now().Unix()
		r := tx.Model(&VideoDelivery{}).Where("id = ? AND state = ? AND lease_until <= ?", job.ID, job.State, now).Updates(map[string]any{
			"state": "pending", "source_url": source, "last_error": "", "next_attempt": now, "deadline": now + 3600, "lease_id": "", "lease_until": 0,
		})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return ErrVideoDeliveryUnavailable
		}
		task.PrivateData.VideoDeliveryState = "pending"
		state = "pending"
		return tx.Model(&Task{}).Where("id = ?", task.ID).Update("private_data", task.PrivateData).Error
	})
	return state, err
}

// Provider response URLs need no per-domain configuration. These are the
// anonymous sources the Worker can fetch; other results use server retrieval.
var videoSourceHostname = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?\.?$`)

func allowedDeliverySource(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") || u.Fragment != "" || !videoSourceHostname.MatchString(u.Hostname()) || strings.HasPrefix(u.Path, "/v1/videos/") || strings.HasPrefix(u.Path, "/v1/images/proxy") {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, suffix := range []string{".localhost", ".local", ".internal", ".lan", ".home"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

// VideoDelivery is a durable outbox, independent from generation and its ledger.
// URLs and lease material must never be returned by public task APIs.
type VideoDelivery struct {
	ID          int64  `gorm:"primaryKey"`
	TaskID      int64  `gorm:"uniqueIndex"`
	SourceURL   string `gorm:"type:text"`
	ObjectKey   string `gorm:"type:varchar(191)"`
	State       string `gorm:"type:varchar(20);index:idx_video_delivery_due"`
	NextAttempt int64  `gorm:"index:idx_video_delivery_due"`
	LeaseID     string `gorm:"type:varchar(64)"`
	LeaseUntil  int64
	Attempts    int
	Deadline    int64
	CompletedAt int64 `gorm:"index"`
	Bytes       int64
	LastError   string `gorm:"type:varchar(80)"`
	COSState    string `gorm:"type:varchar(20);default:''"`
	COSAttempts int
}

// DirectVideoURLValidator lets package service inject its full read-time URL
// safety validator (including owned COS buckets and ServerAddress checks) so
// write-time channel-direct fallback and read-time projection enforce the exact
// same URL contract without a circular import.
var DirectVideoURLValidator func(string) bool

func enqueueVideoDelivery(tx *gorm.DB, task *Task) error {
	// Image upscales and 3D mesh tasks share task scheduling and funding, never MP4 delivery.
	if (task.Platform == constant.TaskPlatformFalUpscale && task.Action == "upscale_image") || task.Platform == constant.TaskPlatformTokenHub3D {
		return nil
	}
	if !common.GetEnvOrDefaultBool("SEEDANCE_MANAGED_DELIVERY", false) && task.PrivateData.MediaProtocol != constant.ManagedMediaProtocolV1 {
		return nil
	}
	// If a channel-configured direct video finishes with an unsafe or
	// credential-bearing URL while managed outbox delivery is enabled, fall
	// back to managed COS transfer before terminal settlement rather than
	// leaving a paid task undeliverable.
	if task.Status == TaskStatusSuccess &&
		IsVideoTaskPlatform(task.Platform) &&
		!task.ResultHidden() &&
		!task.PrivateData.ExternalVideoOutput &&
		task.PrivateData.DirectVideoDelivery &&
		task.PrivateData.DirectVideoDeliveryByChannel &&
		task.PrivateData.VideoDeliveryState == "" &&
		strings.TrimSpace(task.PrivateData.ResultObjectKey) == "" {
		source := task.DirectVideoSource()
		validDirect := allowedDeliverySource(source) && !videoSourceContainsCredential(source, task.PrivateData.Key)
		if validDirect && DirectVideoURLValidator != nil {
			validDirect = DirectVideoURLValidator(source)
		}
		if !validDirect {
			task.PrivateData.DirectVideoDelivery = false
			task.PrivateData.DirectVideoDeliveryByChannel = false
		}
	}
	if task.Status != TaskStatusSuccess || !IsVideoTaskPlatform(task.Platform) || task.PrivateData.ExternalVideoOutput || task.PrivateData.DirectVideoDelivery || task.PrivateData.VideoDeliveryState != "" || task.ResultHidden() || (task.PrivateData.BillingState != "" && task.PrivateData.BillingState != TaskBillingSettled) {
		return nil
	}
	now := time.Now().Unix()
	job := VideoDelivery{TaskID: task.ID, SourceURL: task.DirectVideoSource(), ObjectKey: "transient/video/v1/" + strings.ReplaceAll(common.GetUUID(), "-", ""), State: "pending", NextAttempt: now, Deadline: now + 3600}
	if common.COSPrimaryVideoEnabled() || task.Platform == constant.TaskPlatformManagedAudio || task.Platform == constant.TaskPlatformArkSeedAudio || task.PrivateData.MediaProtocol == constant.ManagedMediaProtocolV1 {
		job.ObjectKey = strings.Replace(job.ObjectKey, "transient/video/v1/", common.COSPrimaryVideoPrefix, 1)
	}
	if task.PrivateData.ResultObjectKey != "" {
		// An adaptor may already have uploaded the completed result. Reuse it
		// and queue only its delivery copy instead of downloading it again.
		job.ObjectKey, job.State, job.CompletedAt = task.PrivateData.ResultObjectKey, "ready", now
		if common.GetEnvOrDefaultBool("COS_VIDEO_DELIVERY_ENABLED", false) && !common.IsCOSPrimaryVideoKey(job.ObjectKey) {
			job.COSState = "pending"
		}
		job.SourceURL = ""
	} else if !allowedDeliverySource(job.SourceURL) || videoSourceContainsCredential(job.SourceURL, task.PrivateData.Key) {
		// Empty source means resolve/download the original provider task with
		// server credentials. Never send an API endpoint or secret to Worker.
		job.SourceURL = ""
	}
	task.PrivateData.VideoDeliveryState = job.State
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&job).Error
}

// EnsureVideoDelivery adds a missing outbox only for the authenticated caller's
// completed task. Legacy rows with no billing state keep that state unchanged.
// It never creates generation or changes its ledger.
func EnsureVideoDelivery(db *gorm.DB, task *Task) error {
	if task == nil || task.ID <= 0 {
		return ErrVideoDeliveryUnavailable
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var current Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, task.ID).Error; err != nil {
			return err
		}
		if !IsVideoTaskPlatform(current.Platform) || current.Platform == constant.TaskPlatformTokenHub3D || current.Status != TaskStatusSuccess || (current.PrivateData.BillingState != "" && current.PrivateData.BillingState != TaskBillingSettled) || current.ResultHidden() || current.PrivateData.ExternalVideoOutput || current.PrivateData.DirectVideoDelivery {
			return ErrVideoDeliveryUnavailable
		}
		before := current.PrivateData.VideoDeliveryState
		if err := enqueueVideoDelivery(tx, &current); err != nil {
			return err
		}
		if current.PrivateData.VideoDeliveryState != before {
			if err := tx.Model(&Task{}).Where("id = ? AND status = ?", current.ID, TaskStatusSuccess).Update("private_data", current.PrivateData).Error; err != nil {
				return err
			}
		}
		task.PrivateData = current.PrivateData
		return nil
	})
}

// DirectVideoSource is an adaptor's download URL, not a reconstructed API URL.
// Older archived Ark results keep that URL in their stored response.
func (task *Task) DirectVideoSource() string {
	source := task.PrivateData.ResultURL
	if source == "" {
		var legacy struct {
			URL     string `json:"url"`
			Content struct {
				VideoURL string `json:"video_url"`
			} `json:"content"`
		}
		if common.Unmarshal(task.Data, &legacy) == nil {
			source = legacy.Content.VideoURL
			if source == "" {
				source = legacy.URL
			}
		}
	}
	u, err := url.Parse(strings.TrimSpace(source))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path == "/v1/videos/"+task.TaskID+"/content" || videoSourceContainsCredential(source, task.PrivateData.Key) {
		return ""
	}
	return strings.TrimSpace(source)
}

func videoSourceContainsCredential(source, credential string) bool {
	if credential == "" {
		return false
	}
	decoded, _ := url.QueryUnescape(source)
	return strings.Contains(source, credential) || strings.Contains(decoded, credential)
}

// Claims use a compare-and-swap, portable across all supported databases.
func ClaimVideoDelivery(db *gorm.DB, now int64) (*VideoDelivery, error) {
	var candidates []VideoDelivery
	due := db.Where("next_attempt <= ? AND lease_until <= ?", now, now)
	if common.GetEnvOrDefaultBool("COS_VIDEO_DELIVERY_ENABLED", false) {
		due = due.Where("state IN ? OR (state = ? AND cos_state = ?)", []string{"pending", "cleanup"}, "ready", "pending")
	} else {
		due = due.Where("state IN ?", []string{"pending", "cleanup"})
	}
	if err := due.Order("CASE WHEN state = 'ready' THEN 1 ELSE 0 END,next_attempt,id").Limit(8).Find(&candidates).Error; err != nil {
		return nil, err
	}
	for _, job := range candidates {
		lease := common.GetUUID()
		claim := db.Model(&VideoDelivery{}).Where("id = ? AND state = ? AND lease_until <= ? AND next_attempt <= ?", job.ID, job.State, now, now)
		counter := "attempts"
		if job.State == "ready" {
			claim = claim.Where("cos_state = ?", "pending")
			counter = "cos_attempts"
		}
		leaseUntil := now + int64(videoDeliveryLeaseDuration/time.Second)
		r := claim.Updates(map[string]any{"lease_id": lease, "lease_until": leaseUntil, counter: gorm.Expr(counter + " + 1")})
		if r.Error != nil {
			return nil, r.Error
		}
		if r.RowsAffected == 1 {
			job.LeaseID = lease
			if job.State == "ready" {
				job.COSAttempts++
			} else {
				job.Attempts++
			}
			return &job, nil
		}
	}
	return nil, nil
}

func MPSDeliveryRefundReason(code string) string {
	if code == "result_too_large" {
		return "输出视频体积超过单任务交付上限（2 GiB），已自动退回本次费用"
	}
	return "输出视频保存失败，已自动退回本次费用"
}

func MPSDeliveryRefundPendingReason(code string) string {
	if code == "result_too_large" {
		return "输出视频体积超过单任务交付上限（2 GiB），费用退回处理中，请稍后刷新查看"
	}
	return "输出视频保存失败，费用退回处理中，请稍后刷新查看"
}

func RetryVideoDelivery(db *gorm.DB, job *VideoDelivery, now int64, code string) error {
	_, _, err := RetryVideoDeliveryWithCompensation(db, job, now, code)
	return err
}

func RetryVideoDeliveryWithCompensation(db *gorm.DB, job *VideoDelivery, now int64, code string) (TaskBillingResult, *Task, error) {
	state := job.State
	if state == "pending" && now >= job.Deadline {
		state = "failed"
		if code == "transfer_retry" && job.LastError != "" {
			code = job.LastError
		}
	}
	delay := int64(5)
	for i := 1; i < job.Attempts && delay < 300; i++ {
		delay *= 2
	}
	if delay > 300 {
		delay = 300
	}
	var (
		billingRes   TaskBillingResult
		refundedTask *Task
	)
	err := db.Transaction(func(tx *gorm.DB) error {
		var task Task
		if state == "failed" {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, job.TaskID).Error; err != nil {
				return err
			}
		}
		r := tx.Model(&VideoDelivery{}).Where("id = ? AND state = ? AND lease_id = ?", job.ID, job.State, job.LeaseID).Updates(map[string]any{"state": state, "next_attempt": now + delay, "lease_id": "", "lease_until": 0, "last_error": code})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 || state != "failed" {
			return nil
		}
		task.PrivateData.VideoDeliveryState = "failed"
		task.PrivateData.VideoDeliveryErrorCode = code
		if err := tx.Model(&Task{}).Where("id = ?", task.ID).Update("private_data", task.PrivateData).Error; err != nil {
			return err
		}
		if constant.IsMPSTaskPlatform(task.Platform) && task.Status == TaskStatusSuccess && task.PrivateData.BillingState == TaskBillingSettled {
			finishTime := now
			if realNow := time.Now().Unix(); finishTime <= 0 || finishTime > realNow {
				finishTime = realNow
			}
			refund := task
			refund.Status = TaskStatusFailure
			refund.FinishTime = finishTime
			refund.FailReason = MPSDeliveryRefundReason(code)
			res, err := CompleteTaskBillingWithDB(tx, &refund, TaskStatusSuccess, 0, true)
			if err != nil {
				return err
			}
			if res.Won {
				billingRes = res
				refundedTask = &refund
			}
		}
		return nil
	})
	if err != nil {
		return TaskBillingResult{}, nil, err
	}
	if billingRes.Won && refundedTask != nil {
		PublishTaskBillingCommit(refundedTask, billingRes)
	}
	return billingRes, refundedTask, nil
}

func CompleteVideoDelivery(db *gorm.DB, job *VideoDelivery, size int64) error {
	if job == nil || size <= 0 {
		return errors.New("invalid video delivery receipt")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, job.TaskID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSuccess || (task.PrivateData.BillingState != "" && task.PrivateData.BillingState != TaskBillingSettled) || task.Properties.Deleted {
			return ErrVideoDeliveryUnavailable
		}
		now := time.Now().Unix()
		updates := map[string]any{"state": "ready", "completed_at": now, "bytes": size, "lease_id": "", "lease_until": 0, "last_error": "", "source_url": ""}
		if common.GetEnvOrDefaultBool("COS_VIDEO_DELIVERY_ENABLED", false) && !common.IsCOSPrimaryVideoKey(job.ObjectKey) {
			updates["cos_state"], updates["next_attempt"], updates["deadline"] = "pending", now, now+3600
		}
		r := tx.Model(&VideoDelivery{}).Where("id = ? AND state = ? AND lease_id = ?", job.ID, "pending", job.LeaseID).Updates(updates)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errors.New("video delivery lease lost")
		}
		task.PrivateData.ResultObjectKey = job.ObjectKey
		task.PrivateData.VideoDeliveryState = "ready"
		// Update only private_data; never replay a stale task or touch funding.
		return tx.Model(&Task{}).Where("id = ? AND status = ?", task.ID, TaskStatusSuccess).Update("private_data", task.PrivateData).Error
	})
}

func CancelVideoDelivery(db *gorm.DB, job *VideoDelivery) error {
	return db.Model(&VideoDelivery{}).Where("id = ? AND state = ? AND lease_id = ?", job.ID, "cleanup", job.LeaseID).Updates(map[string]any{"state": "cancelled", "source_url": "", "lease_id": "", "lease_until": 0, "last_error": "task_unavailable"}).Error
}

// Wait past the longest delivery attempt before deleting, including an upload whose
// HTTP response was lost. Cleanup itself is durable and never touches billing.
func scheduleVideoCleanup(tx *gorm.DB, taskID int64) error {
	return tx.Model(&VideoDelivery{}).Where("task_id = ? AND state NOT IN ?", taskID, []string{"cleanup", "cancelled"}).Updates(map[string]any{"state": "cleanup", "source_url": "", "lease_id": "", "lease_until": 0, "next_attempt": time.Now().Unix() + int64(videoDeliveryLeaseDuration/time.Second)}).Error
}
func ScheduleVideoDeliveryCleanup(db *gorm.DB, job *VideoDelivery) error {
	return scheduleVideoCleanup(db, job.TaskID)
}
