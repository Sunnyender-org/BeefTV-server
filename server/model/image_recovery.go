package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// ImageRecovery stores query configuration only. Task is the sole lifecycle and
// billing record; VideoPoll is the existing durable scheduling/lease owner.
// No original request, prompt, reference URL or credential is retained here.
type ImageRecovery struct {
	// Persist transport with the original task so recovery cannot fall back to
	// gateway media downloads after a deployment or storage switch change.
	MediaProtocol         string `json:"media_protocol,omitempty"`
	BaseURL               string `json:"base_url"`
	CredentialFingerprint string `json:"credential_fingerprint"`
	SubAppID              int64  `json:"sub_app_id"`
	ModelName             string `json:"model_name"`
	OutputCount           int    `json:"output_count"`
	OutputFormat          string `json:"output_format,omitempty"`
	ResultFormat          string `json:"result_format,omitempty"`
	Pricing               string `json:"pricing"`
	RequestID             string `json:"request_id"`
}

type ImageFundingPolicy struct {
	Pooled    bool
	Composite bool
}

func ReserveImageTask(ctx context.Context, task *Task, submissionID, preference, order string, leaseUntil int64, policy ...ImageFundingPolicy) (*VideoPoll, error) {
	if task == nil || task.Platform != constant.TaskPlatformSyncImage || task.PrivateData.ImageRecovery == nil || task.UserId <= 0 || task.PrivateData.TokenId <= 0 {
		return nil, errors.New("invalid durable image task")
	}
	task.Status = TaskStatusSubmitting
	task.PrivateData.Key = ""
	task.PrivateData.FundingRequestID = task.TaskID
	poll := &VideoPoll{ChannelID: task.ChannelId, LeaseID: common.GetUUID(), LeaseUntil: leaseUntil, NextPollAt: leaseUntil, Active: true}
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if submissionID != "" {
			r := tx.Model(&ImageSubmission{}).Where("id = ? AND task_id = ? AND response_code = ?", submissionID, "", 0).Update("task_id", task.TaskID)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return errors.New("image submission ownership lost")
			}
		}
		var funding ImageFundingPolicy
		if len(policy) > 0 {
			funding = policy[0]
		}
		if err := reserveImageFundingWithDB(tx, task, preference, order, funding); err != nil {
			return err
		}
		if err := tx.Create(task).Error; err != nil {
			return err
		}
		poll.TaskID = task.ID
		return tx.Create(poll).Error
	})
	if err == nil {
		_ = InvalidateUserCache(task.UserId)
		invalidateVideoToken(task.PrivateData.TokenId)
	}
	return poll, err
}

// An unfinished create without an accepted ID is reconciliation work, not
// permission for another paid create. The reservation remains attached.
func ReleaseImagePoll(ctx context.Context, poll VideoPoll) error {
	return DB.WithContext(ctx).Model(&VideoPoll{}).Where("task_id = ? AND lease_id = ?", poll.TaskID, poll.LeaseID).Updates(map[string]any{"lease_until": 0, "next_poll_at": time.Now().UnixMilli()}).Error
}
