package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The legacy Face names/JSON fields also hold the bounded balance fallback;
// keeping one journal preserves recovery, billing and usage attribution.
// QueueVideoFaceFallback replaces a definitively rejected attempt, without
// releasing its funding or receipt. No network calls happen under these locks.
func QueueVideoFaceFallback(ctx context.Context, expected *Task, plan *VideoSubmitPlan, key, code string, channelLimit int) (bool, error) {
	if expected == nil || plan == nil || plan.TaskID != expected.ID || plan.ChannelID == expected.ChannelId || plan.OriginTaskID != "" {
		return false, errors.New("invalid face fallback plan")
	}
	db := DB.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&VideoAdmissionGate{ID: 1}).Error; err != nil {
		return false, err
	}
	won := false
	var committed Task
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&VideoAdmissionGate{}).Where("id = ?", 1).Update("touched", time.Now().UnixNano()).Error; err != nil {
			return err
		}
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, expected.ID).Error; err != nil {
			return err
		}
		if err := checkVideoPollLease(tx, task.ID); err != nil {
			return err
		}
		if task.PrivateData.VideoSubmitAttempt != expected.PrivateData.VideoSubmitAttempt || task.Status != expected.Status || task.ChannelId != expected.ChannelId || task.GetUpstreamTaskID() != expected.GetUpstreamTaskID() {
			return nil
		}
		if !CanQueueSeedanceFallback(&task, code) || task.PrivateData.BillingState != "" || task.PrivateData.VideoRoutePinned {
			return nil
		}
		for _, prior := range VideoFallbackHistory(&task) {
			if prior.ChannelID == plan.ChannelID {
				return ErrVideoCapacity
			}
		}
		switch task.Status {
		case TaskStatusSubmitting, TaskStatusReconciling, TaskStatusNotStart, TaskStatusSubmitted, TaskStatusQueued, TaskStatusInProgress:
		default:
			return nil
		}
		if task.PrivateData.VideoSubmissionID == "" || plan.SubmissionID != task.PrivateData.VideoSubmissionID || plan.UserID != task.UserId || plan.ModelName != task.Properties.OriginModelName || plan.RoutingGroup != task.Group || plan.Platform != string(task.Platform) || plan.TokenID != task.PrivateData.TokenId {
			return errors.New("face fallback identity mismatch")
		}
		var channel Channel
		if err := tx.First(&channel, plan.ChannelID).Error; err != nil {
			return err
		}
		if channel.Status != common.ChannelStatusEnabled || channel.CooldownUntil > time.Now().Unix() {
			return ErrVideoCapacity
		}
		route, configured := channel.GetSetting().SeedanceRoutes[plan.ModelName]
		if !configured {
			route, configured = channel.GetSetting().SeedanceRoutes[ratio_setting.SeedancePortraitBase(plan.ModelName)]
		}
		if channel.Type != constant.ChannelTypeDoubaoVideo || !configured || (SeedanceFallbackRequiresFaces(&task, code) && !route.FacesVerified) {
			return ErrVideoCapacity
		}
		if !ratio_setting.WorkBuddyRouteAllowsChannel(plan.RoutingGroup, plan.ModelName, channel.GetGroups()) {
			return ErrVideoCapacity
		}
		mapped := plan.ModelName
		var mapping map[string]string
		if raw := channel.GetModelMapping(); raw != "" {
			if err := common.UnmarshalJsonStr(raw, &mapping); err != nil {
				return ErrVideoCapacity
			}
			if mapping[plan.ModelName] != "" {
				mapped = mapping[plan.ModelName]
			}
		}
		if mapped != plan.UpstreamModelName {
			return ErrVideoCapacity
		}
		keyPresent := false
		for index, candidate := range channel.GetKeys() {
			if candidate == key && (!channel.ChannelInfo.IsMultiKey || channel.ChannelInfo.MultiKeyStatusList[index] == 0 || channel.ChannelInfo.MultiKeyStatusList[index] == common.ChannelStatusEnabled) {
				keyPresent = true
				break
			}
		}
		if !keyPresent {
			return ErrVideoCapacity
		}
		var ability int64
		if err := tx.Model(&Ability{}).Where(quotedGroupColumn()+" = ? AND model = ? AND channel_id = ? AND enabled = ?", plan.RoutingGroup, plan.ModelName, plan.ChannelID, true).Count(&ability).Error; err != nil {
			return err
		}
		if ability == 0 {
			return ErrVideoCapacity
		}
		if channelLimit > 0 {
			var running, reserved int64
			if err := videoPollingTasks(tx).Where("channel_id = ?", plan.ChannelID).Count(&running).Error; err != nil {
				return err
			}
			if err := tx.Table("video_submissions AS s").Where("s.channel_id = ? AND s.state IN ?", plan.ChannelID, []string{"submitting", "unknown"}).
				Where("NOT EXISTS (SELECT 1 FROM tasks t WHERE t.task_id = s.public_task_id AND t.user_id = s.user_id)").
				Select("COALESCE(SUM(COALESCE(s.requested_count, 1)), 0)").Scan(&reserved).Error; err != nil {
				return err
			}
			if running+reserved+1 > int64(channelLimit) {
				return ErrVideoCapacity
			}
		}
		oldChannel := task.ChannelId
		rejection := VideoFaceFallback{ChannelID: oldChannel, UpstreamTaskID: task.PrivateData.UpstreamTaskID, ErrorCode: code, CreatedAt: time.Now().Unix()}
		task.PrivateData.VideoFallbackHistory = append(append([]VideoFaceFallback(nil), VideoFallbackHistory(&task)...), rejection)
		if task.PrivateData.VideoFaceFallback == nil {
			task.PrivateData.VideoFaceFallback = &rejection
		}
		task.PrivateData.VideoSubmitAttempt++
		task.PrivateData.VideoFaceRejection = ""
		task.PrivateData.VideoDispatchStarted = false
		task.PrivateData.VideoDispatchStartedAt = 0
		task.PrivateData.UpstreamTaskID = ""
		task.PrivateData.Key = key
		task.PrivateData.CredentialFingerprint = ChannelCredentialFingerprint(key)
		task.PrivateData.VideoSubmissionDiagnostic = ""
		task.PrivateData.VideoSubmissionHTTPStatus = 0
		task.PrivateData.VideoAcceptanceQuota = nil
		task.PrivateData.VideoAcceptanceBillingContext = nil
		task.ChannelId = plan.ChannelID
		task.Properties.UpstreamModelName = plan.UpstreamModelName
		targetAllowsDirect := channel.GetSetting().UsesDirectMediaDelivery() &&
			constant.SupportsDirectMediaTaskPlatform(task.Platform)
		if task.PrivateData.VideoDeliveryManaged {
			task.PrivateData.DirectVideoDelivery = false
			task.PrivateData.DirectVideoDeliveryByChannel = false
		} else if targetAllowsDirect {
			if !task.PrivateData.DirectVideoDelivery {
				task.PrivateData.DirectVideoDeliveryByChannel = true
			}
			task.PrivateData.DirectVideoDelivery = true
		} else if task.PrivateData.DirectVideoDelivery &&
			(task.PrivateData.DirectVideoDeliveryByChannel ||
				channel.Type != constant.ChannelTypeDoubaoVideo ||
				!IsOfficialVolcengineOrBytePlusBaseURL(channel.GetBaseURL())) {
			task.PrivateData.DirectVideoDelivery = false
			task.PrivateData.DirectVideoDeliveryByChannel = false
		}
		task.Status, task.Progress, task.FailReason = TaskStatusSubmitting, "0%", ""
		task.StartTime, task.FinishTime, task.Data = 0, 0, nil
		plan.Attempt, plan.DispatchedAt, plan.CreatedAt = task.PrivateData.VideoSubmitAttempt, 0, time.Now().Unix()
		if err := tx.Save(plan).Error; err != nil {
			return err
		}
		if err := tx.Save(&task).Error; err != nil {
			return err
		}
		// Move the existing reservation's channel attribution, never user money.
		_, column := channelUsedQuotaColumn(normalizeWalletMarket(task.PrivateData.WalletMarket))
		if err := tx.Model(&Channel{}).Where("id = ?", oldChannel).Update(column, gorm.Expr(column+" - ?", task.Quota)).Error; err != nil {
			return err
		}
		if err := tx.Model(&Channel{}).Where("id = ?", task.ChannelId).Update(column, gorm.Expr(column+" + ?", task.Quota)).Error; err != nil {
			return err
		}
		// Invalidate the old poll lease and pause polling until acceptance.
		if tx.Migrator().HasTable(&VideoPoll{}) {
			if err := tx.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Updates(map[string]any{"active": false, "channel_id": task.ChannelId, "lease_id": "", "lease_until": 0}).Error; err != nil {
				return err
			}
		}
		committed = task
		won = true
		return nil
	})
	if won && err == nil {
		*expected = committed
	}
	return won && err == nil, err
}

func MarkVideoTaskDispatched(ctx context.Context, pending *Task) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, pending.ID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSubmitting || task.PrivateData.VideoDispatchStarted || task.PrivateData.VideoFaceRejection != "" || task.PrivateData.VideoSubmitAttempt != pending.PrivateData.VideoSubmitAttempt || task.ChannelId != pending.ChannelId {
			return errors.New("video dispatch ownership lost")
		}
		pending.PrivateData.VideoDispatchStartedAt = time.Now().Unix()
		return tx.Model(&Task{}).Where("id = ?", task.ID).Update("private_data", pending.PrivateData).Error
	})
}

// ReassignRejectedVideoTaskTarget atomically moves the dispatched channel,
// per-task credential + fingerprint, submission/plan routing rows, and channel
// reservation quota attribution after an explicit upstream rejection (e.g.
// Sand AI HTTP 429) before any upstream task ID was created.
func ReassignRejectedVideoTaskTarget(ctx context.Context, pending *Task, channelID int, key string, keyIndex int) error {
	var updated Task
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, pending.ID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSubmitting || !task.PrivateData.VideoDispatchStarted || task.PrivateData.UpstreamTaskID != "" || task.PrivateData.VideoFaceRejection != "" || task.PrivateData.VideoSubmitAttempt != pending.PrivateData.VideoSubmitAttempt || task.ChannelId != pending.ChannelId {
			return errors.New("video dispatch ownership lost")
		}
		oldChannel := task.ChannelId
		fp := ChannelCredentialFingerprint(key)
		task.ChannelId = channelID
		task.PrivateData.Key = key
		task.PrivateData.CredentialFingerprint = fp
		task.PrivateData.VideoDispatchStartedAt = time.Now().Unix()
		task.PrivateData.VideoSubmissionDiagnostic = ""
		task.PrivateData.VideoSubmissionHTTPStatus = 0
		if err := tx.Model(&Task{}).Where("id = ?", task.ID).Updates(map[string]any{
			"channel_id":   task.ChannelId,
			"private_data": task.PrivateData,
		}).Error; err != nil {
			return err
		}
		if tx.Migrator().HasTable(&VideoSubmitPlan{}) {
			if err := tx.Model(&VideoSubmitPlan{}).Where("task_id = ?", task.ID).Updates(map[string]any{
				"channel_id":             channelID,
				"channel_key_index":      keyIndex,
				"credential_fingerprint": fp,
			}).Error; err != nil {
				return err
			}
		}
		if channelID != oldChannel {
			if task.PrivateData.VideoSubmissionID != "" && tx.Migrator().HasTable(&VideoSubmission{}) {
				if err := tx.Model(&VideoSubmission{}).Where("id = ?", task.PrivateData.VideoSubmissionID).Update("channel_id", channelID).Error; err != nil {
					return err
				}
			}
			_, column := channelUsedQuotaColumn(normalizeWalletMarket(task.PrivateData.WalletMarket))
			if err := tx.Model(&Channel{}).Where("id = ?", oldChannel).Update(column, gorm.Expr(column+" - ?", task.Quota)).Error; err != nil {
				return err
			}
			if err := tx.Model(&Channel{}).Where("id = ?", channelID).Update(column, gorm.Expr(column+" + ?", task.Quota)).Error; err != nil {
				return err
			}
			if tx.Migrator().HasTable(&VideoPoll{}) {
				if err := tx.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Update("channel_id", channelID).Error; err != nil {
					return err
				}
			}
		}
		updated = task
		return nil
	})
	if err != nil {
		return err
	}
	*pending = updated
	return nil
}

// ReassignRejectedImageTaskTarget atomically moves a durable sync-image task's
// channel, recovery base URL / credential fingerprint, and poll channel after
// an explicit pre-creation capacity rejection (such as Kling 4.0 code 1303)
// before any upstream task ID was created. Durable sync-image tasks only apply
// Channel.UsedQuota upon terminal completion (never at reservation time), so
// channel quota counters are not adjusted here.
func ReassignRejectedImageTaskTarget(ctx context.Context, pending *Task, channelID int, baseURL string, credentialFingerprint string) error {
	if pending == nil || pending.ID == 0 || channelID <= 0 || strings.TrimSpace(baseURL) == "" || strings.TrimSpace(credentialFingerprint) == "" {
		return errors.New("invalid image failover target")
	}
	var updated Task
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, pending.ID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSubmitting || task.PrivateData.UpstreamTaskID != "" || task.PrivateData.ImageRecovery == nil || task.ChannelId != pending.ChannelId {
			return errors.New("image dispatch ownership lost")
		}
		oldChannel := task.ChannelId
		task.ChannelId = channelID
		task.PrivateData.ImageRecovery.BaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
		task.PrivateData.ImageRecovery.CredentialFingerprint = strings.TrimSpace(credentialFingerprint)
		task.PrivateData.MediaDispatchStartedAt = time.Now().Unix()
		if err := tx.Model(&Task{}).Where("id = ?", task.ID).Updates(map[string]any{
			"channel_id":   task.ChannelId,
			"private_data": task.PrivateData,
		}).Error; err != nil {
			return err
		}
		if channelID != oldChannel && tx.Migrator().HasTable(&VideoPoll{}) {
			if err := tx.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Update("channel_id", channelID).Error; err != nil {
				return err
			}
		}
		updated = task
		return nil
	})
	if err != nil {
		return err
	}
	*pending = updated
	return nil
}

// RecordVideoFaceRejection journals a definite provider rejection before routing
// can fail. Recovery may select a target, but must never send this source again.
func RecordVideoFaceRejection(ctx context.Context, expected *Task, code string) (bool, error) {
	owned := false
	var current Task
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, expected.ID).Error; err != nil {
			return err
		}
		if err := checkVideoPollLease(tx, current.ID); err != nil {
			return err
		}
		if current.PrivateData.VideoSubmitAttempt != expected.PrivateData.VideoSubmitAttempt || current.ChannelId != expected.ChannelId || current.Status != expected.Status || current.GetUpstreamTaskID() != expected.GetUpstreamTaskID() || current.PrivateData.BillingState != "" {
			return nil
		}
		switch current.Status {
		case TaskStatusSubmitting, TaskStatusReconciling, TaskStatusNotStart, TaskStatusSubmitted, TaskStatusQueued, TaskStatusInProgress:
		default:
			return nil
		}
		current.PrivateData.VideoFaceRejection = code
		if err := tx.Model(&Task{}).Where("id = ?", current.ID).Update("private_data", current.PrivateData).Error; err != nil {
			return err
		}
		owned = true
		return nil
	})
	if err == nil {
		*expected = current
	}
	return owned, err
}

// A fallback acceptance must keep the first attempt's quote and hold. Batch
// positions already have accepted_at; that first-acceptance fence is not reused.
func AttachVideoFaceFallbackAcceptance(ctx context.Context, pending *Task) error {
	owned := *pending
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return attachVideoFaceFallbackAcceptanceWithDB(tx, &owned, TaskStatusSubmitting)
	})
	if err == nil {
		*pending = owned
	}
	return err
}

func attachVideoFaceFallbackAcceptanceWithDB(tx *gorm.DB, pending *Task, from TaskStatus) error {
	if pending.PrivateData.VideoSubmitAttempt < 1 || pending.PrivateData.VideoFaceFallback == nil {
		return errors.New("face fallback missing")
	}
	task, err := applyVideoTaskAcceptanceWithDB(tx, pending, pending.Quota, from)
	if err != nil {
		return err
	}
	var item VideoBatchItem
	if tx.Migrator().HasTable(&VideoBatchItem{}) {
		if err := tx.Where("task_id = ?", task.ID).Limit(1).Find(&item).Error; err != nil {
			return err
		}
		if item.ID != 0 {
			if err := tx.Model(&VideoBatchItem{}).Where("id = ? AND accepted_at = 0", item.ID).Update("accepted_at", time.Now().Unix()).Error; err != nil {
				return err
			}
		}
	}
	if item.ID == 0 {
		if err := tx.Model(&VideoSubmission{}).Where("id = ? AND task_id = ?", task.PrivateData.VideoSubmissionID, task.ID).Updates(map[string]any{"accepted_quota": task.Quota, "log_version": 2, "updated_at": time.Now().Unix()}).Error; err != nil {
			return err
		}
	}
	if tx.Migrator().HasTable(&VideoPoll{}) {
		poll := VideoPoll{TaskID: task.ID, ChannelID: task.ChannelId, Active: true, NextPollAt: time.Now().UnixMilli()}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "task_id"}}, DoUpdates: clause.AssignmentColumns([]string{"channel_id", "active", "next_poll_at", "lease_id", "lease_until", "failures"})}).Create(&poll).Error; err != nil {
			return err
		}
	}
	*pending = task
	return nil
}
