package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func init() { service.RegisterVideoFaceFallback(queueSeedanceFaceFallback) }

func queueSeedanceFaceFallback(ctx context.Context, task *model.Task, code string) (bool, error) {
	if task.Platform != constant.TaskPlatform("54") || task.PrivateData.VideoSubmissionID == "" {
		return false, nil
	}
	var current model.Task
	if err := model.DB.WithContext(ctx).First(&current, task.ID).Error; err != nil {
		return false, err
	}
	// A stale response from the first provider must not finalize the new attempt.
	if current.PrivateData.VideoSubmitAttempt != task.PrivateData.VideoSubmitAttempt {
		*task = current
		return true, nil
	}
	if !model.CanQueueSeedanceFallback(&current, code) {
		return false, nil
	}
	var source model.Channel
	if err := model.DB.WithContext(ctx).First(&source, task.ChannelId).Error; err != nil {
		return false, err
	}
	if _, _, ok := service.SeedanceChannelRoute(&source, task.Properties.OriginModelName); !ok {
		return false, nil
	}
	plan, err := seedanceFallbackSourcePlan(ctx, task)
	if err != nil || plan == nil || plan.OriginTaskID != "" {
		return false, err
	}
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/videos", bytes.NewReader(plan.Payload))
	request.Header.Set("Content-Type", "application/json")
	selection, _ := gin.CreateTestContext(httptest.NewRecorder())
	selection.Request = request
	selection.Set("token_site_scope", plan.Market)
	service.ApplyTokenCallerContext(selection, plan.TokenID)
	selection.Set("seedance_managed_callback_url", service.VideoCallbackURLForAttempt(task.TaskID, task.PrivateData.VideoSubmitAttempt))
	excluded := []int{task.ChannelId}
	for _, prior := range model.VideoFallbackHistory(task) {
		excluded = append(excluded, prior.ChannelID)
	}
	for {
		target, err := service.SelectSeedanceCostChannel(selection, plan.RoutingGroup, plan.ModelName, excluded, model.SeedanceFallbackRequiresFaces(task, code))
		if err != nil || target == nil {
			return false, err
		}
		excluded = append(excluded, target.Id)
		_, upstream, compatible := service.SeedanceChannelRoute(target, plan.ModelName)
		if !compatible {
			// A frozen native payload cannot be replayed through WAND.
			continue
		}
		key, index, keyErr := target.GetNextEnabledKey()
		if keyErr != nil || key == "" {
			continue
		}
		next := *plan
		next.ChannelID, next.ChannelKeyIndex, next.CredentialFingerprint = target.Id, index, videoSubmitCredentialFingerprint(key)
		next.UpstreamModelName, next.IsModelMapped = upstream, true
		var body map[string]any
		if err := common.Unmarshal(next.Payload, &body); err != nil {
			return false, err
		}
		body["model"] = upstream
		if callback, _ := body["callback_url"].(string); callback != "" && callback == service.VideoCallbackURLForAttempt(task.TaskID, task.PrivateData.VideoSubmitAttempt) {
			body["callback_url"] = service.VideoCallbackURLForAttempt(task.TaskID, task.PrivateData.VideoSubmitAttempt+1)
		}
		next.Payload, err = common.Marshal(body)
		if err != nil {
			return false, err
		}
		var submission model.VideoSubmission
		if err := model.DB.WithContext(ctx).First(&submission, "id = ?", next.SubmissionID).Error; err != nil {
			return false, err
		}
		buildCtx, cancel := newVideoSubmitRelayContext(ctx, &next, &submission, target, task, key, index, true)
		info, err := relaycommon.GenRelayInfo(buildCtx, types.RelayFormatTask, nil, nil)
		if err == nil {
			info.InitChannelMeta(buildCtx)
			applyVideoSubmitPlanToRelayInfo(info, &next, task)
			adaptor := GetTaskAdaptor(task.Platform)
			adaptor.Init(info)
			var taskErr *dto.TaskError
			taskErr = adaptor.ValidateRequestAndSetAction(buildCtx, info)
			if taskErr == nil {
				next.Payload, taskErr = freezeVideoSubmitPayload(buildCtx, info, adaptor)
			}
			if taskErr != nil {
				err = fmt.Errorf("fallback payload: %s", taskErr.Message)
			}
		}
		cancel()
		if err != nil {
			// This target has not been sent. Try another compatible target, then
			// settle the original explicit rejection if none can be built.
			common.SysLog("seedance face fallback target unavailable task=" + task.TaskID)
			continue
		}
		limit, err := service.VideoChannelInflightLimit(target.Id)
		if err != nil {
			return false, err
		}
		previousAttempt := task.PrivateData.VideoSubmitAttempt
		won, err := model.QueueVideoFaceFallback(ctx, task, &next, key, code, limit)
		if errors.Is(err, model.ErrVideoCapacity) {
			continue
		}
		if err != nil {
			return false, err
		}
		if !won {
			if err := model.DB.WithContext(ctx).First(&current, task.ID).Error; err != nil {
				return false, err
			}
			if current.PrivateData.VideoSubmitAttempt > previousAttempt {
				*task = current
				return true, nil
			}
			return false, nil
		}
		common.SysLog("seedance face fallback queued task=" + task.TaskID + " code=" + code)
		if service.VideoSubmitDispatcher != nil {
			service.VideoSubmitDispatcher(task.ID)
		}
		return true, nil
	}
}

func seedanceFallbackSourcePlan(ctx context.Context, task *model.Task) (*model.VideoSubmitPlan, error) {
	var plan model.VideoSubmitPlan
	err := model.DB.WithContext(ctx).First(&plan, "task_id = ?", task.ID).Error
	if err == nil {
		return &plan, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if !model.DB.Migrator().HasTable(&model.VideoBatchItem{}) {
		return nil, nil
	}
	batchID, err := model.VideoBatchForTask(ctx, task.ID)
	if err != nil || batchID == "" {
		return nil, err
	}
	batch, err := model.GetVideoBatchByID(ctx, batchID)
	if err != nil {
		return nil, err
	}
	var submission model.VideoSubmission
	if err := model.DB.WithContext(ctx).First(&submission, "id = ?", batch.SubmissionID).Error; err != nil {
		return nil, err
	}
	return &model.VideoSubmitPlan{TaskID: task.ID, SubmissionID: batch.SubmissionID, UserID: batch.UserID, TokenID: batch.TokenID, Market: batch.Market, RequestID: submission.RequestID, ChannelID: task.ChannelId, Platform: batch.Platform, RoutingGroup: batch.RoutingGroup, ModelName: batch.ModelName, UpstreamModelName: task.Properties.UpstreamModelName, RequestMethod: http.MethodPost, RequestPath: "/v1/videos", ContentType: "application/json", Payload: service.VideoBatchItemPayload(batch.Payload, task.TaskID)}, nil
}
