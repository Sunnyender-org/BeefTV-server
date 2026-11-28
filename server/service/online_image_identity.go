package service

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const OnlineImageResultUnknownCode = "image_result_unknown"
const onlineImageUnknownMessage = "图片结果暂未确认，请勿重复提交，请查询当前任务。"

type OnlineImageResultUnknownError struct {
	Identity SyncImageUpstreamIdentity
	Cause    error
}

func NewOnlineImageResultUnknownError(identity SyncImageUpstreamIdentity, cause error) *OnlineImageResultUnknownError {
	if !syncImageIdentityPattern.MatchString(identity.TaskID) {
		identity.TaskID = ""
	}
	if !syncImageIdentityPattern.MatchString(identity.RequestID) {
		identity.RequestID = ""
	}
	return &OnlineImageResultUnknownError{Identity: identity, Cause: cause}
}

func (e *OnlineImageResultUnknownError) Error() string { return OnlineImageUnknownMessage(e.Identity) }
func (e *OnlineImageResultUnknownError) Unwrap() error { return e.Cause }

func OnlineImageUnknownMessage(identity SyncImageUpstreamIdentity) string {
	message := onlineImageUnknownMessage
	if syncImageIdentityPattern.MatchString(identity.TaskID) {
		message += " 上游任务 ID: " + identity.TaskID
	}
	if syncImageIdentityPattern.MatchString(identity.RequestID) {
		message += " 请求 ID: " + identity.RequestID
	}
	return message
}

var safeOnlineImageUnknownMessage = regexp.MustCompile("^" + regexp.QuoteMeta(onlineImageUnknownMessage) + `(?: 上游任务 ID: [A-Za-z0-9_-]{1,200})?(?: 请求 ID: [A-Za-z0-9_-]{1,200})?$`)

func SafeOnlineImageUnknownMessage(message string) string {
	if safeOnlineImageUnknownMessage.MatchString(message) {
		return message
	}
	return onlineImageUnknownMessage
}

// Shared by a running worker and restart recovery. Keep presentation and the
// validated original identity in the same terminal transaction as the refund.
func prepareOnlineImageFailure(modelName, code, message string, data *model.TaskPrivateData, identity SyncImageUpstreamIdentity) (string, string) {
	if constant.TencentImageFamily(modelName) != "" && (code == onlineExperienceErrorWorkerTimeout || code == "storage_failed") {
		code = OnlineImageResultUnknownCode
	}
	if code != OnlineImageResultUnknownCode {
		return code, message
	}
	if identity.TaskID == "" {
		identity.TaskID = data.UpstreamTaskID
	}
	if identity.RequestID == "" {
		identity.RequestID = data.UpstreamRequestID
	}
	identity = NewOnlineImageResultUnknownError(identity, nil).Identity
	data.UpstreamTaskID = identity.TaskID
	data.UpstreamRequestID = identity.RequestID
	return code, OnlineImageUnknownMessage(identity)
}

type observedImageTaskIDKey struct{}

// Persist accepted provider identity before polling so an interrupted online
// worker retains the original task. Lock only the task row and preserve other
// private data; cancellation and terminal updates use the same row lock.
func ObserveOnlineImageIdentity(c *gin.Context, taskID string, userID int) {
	if c == nil {
		return
	}
	if c.Request != nil && strings.TrimSpace(taskID) != "" {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), observedImageTaskIDKey{}, strings.TrimSpace(taskID)))
	}
	c.Set(syncImageIdentityContextKey+"_observer", func(identity SyncImageUpstreamIdentity) error {
		return persistOnlineImageIdentity(c.Request.Context(), taskID, userID, identity)
	})
}

func ObservedImageTaskID(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	taskID, _ := c.Request.Context().Value(observedImageTaskIDKey{}).(string)
	return strings.TrimSpace(taskID)
}

func persistOnlineImageIdentity(ctx context.Context, taskID string, userID int, identity SyncImageUpstreamIdentity) error {
	if identity.TaskID == "" && identity.RequestID == "" {
		return nil
	}
	if model.DB == nil || taskID == "" || userID <= 0 {
		return errors.New("online image task identity is unavailable")
	}
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ?", taskID, userID).First(&task).Error; err != nil {
			return err
		}
		if identity.TaskID != "" {
			if task.PrivateData.ImageRecovery != nil && task.PrivateData.UpstreamTaskID != "" && task.PrivateData.UpstreamTaskID != identity.TaskID {
				return errors.New("original image identity changed")
			}
			task.PrivateData.UpstreamTaskID = identity.TaskID
		}
		if identity.RequestID != "" {
			task.PrivateData.UpstreamRequestID = identity.RequestID
		}
		updates := map[string]any{"private_data": task.PrivateData}
		if task.PrivateData.ImageRecovery != nil && task.Status == model.TaskStatusSubmitting && task.PrivateData.UpstreamTaskID != "" {
			updates["status"] = model.TaskStatusInProgress
		}
		return tx.Model(&task).Updates(updates).Error
	})
}
