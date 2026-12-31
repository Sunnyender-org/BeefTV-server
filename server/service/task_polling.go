package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/samber/lo"
)

// TaskPollingAdaptor 定义轮询所需的最小适配器接口，避免 service -> relay 的循环依赖
type TaskPollingAdaptor interface {
	Init(info *relaycommon.RelayInfo)
	FetchTask(baseURL string, key string, body map[string]any, proxy string) (*http.Response, error)
	ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error)
	// AdjustBillingOnComplete 在任务到达终态（成功/失败）时由轮询循环调用。
	// 返回正数触发差额结算（补扣/退还），返回 0 保持预扣费金额不变。
	AdjustBillingOnComplete(task *model.Task, taskResult *relaycommon.TaskInfo) int
}

// GetTaskAdaptorFunc 由 main 包注入，用于获取指定平台的任务适配器。
// 打破 service -> relay -> relay/channel -> service 的循环依赖。
var GetTaskAdaptorFunc func(platform constant.TaskPlatform) TaskPollingAdaptor

// sweepTimedOutTasks 在主轮询之前独立清理超时任务。
// 每次最多处理 100 条，剩余的下个周期继续处理。
// 使用 per-task CAS (UpdateWithStatus) 防止覆盖被正常轮询已推进的任务。
func sweepTimedOutTasks(ctx context.Context) {
	sweepTimedOutPresentationTasks(ctx)
	if constant.TaskTimeoutMinutes <= 0 {
		return
	}
	cutoff := time.Now().Unix() - int64(constant.TaskTimeoutMinutes)*60
	tasks := model.GetTimedOutUnfinishedTasks(cutoff, 100)
	if len(tasks) == 0 {
		return
	}

	const legacyTaskCutoff int64 = 1740182400 // 2026-02-22 00:00:00 UTC
	reason := fmt.Sprintf("任务超时（%d分钟）", constant.TaskTimeoutMinutes)
	legacyReason := "任务超时（旧系统遗留任务，不进行退款，请联系管理员）"
	now := time.Now().Unix()
	timedOutCount := 0

	for _, task := range tasks {
		if task.Platform == constant.TaskPlatformPresentation || task.Platform == constant.TaskPlatformOnlineImage || task.Platform == constant.TaskPlatformOnlineVideoPending || task.PrivateData.ImageRecovery != nil {
			continue
		}
		if model.IsVideoTaskPlatform(task.Platform) {
			// Video tasks require an authoritative terminal result or an audited
			// reconciliation. A local clock cannot establish generation failure.
			continue
		}
		isLegacy := task.SubmitTime > 0 && task.SubmitTime < legacyTaskCutoff

		oldStatus := task.Status
		task.Status = model.TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = now
		if isLegacy {
			task.FailReason = legacyReason
		} else {
			task.FailReason = reason
		}
		var won bool
		var err error
		if !isLegacy && taskRefundAllowed(task) {
			won, err = FinalizeTaskBilling(ctx, task, oldStatus, 0, reason)
		} else {
			won, err = task.UpdateWithStatus(oldStatus)
		}
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("sweepTimedOutTasks CAS update error for task %s: %v", task.TaskID, err))
			continue
		}
		if !won {
			logger.LogInfo(ctx, fmt.Sprintf("sweepTimedOutTasks: task %s already transitioned, skip", task.TaskID))
			continue
		}
		timedOutCount++
	}

	if timedOutCount > 0 {
		logger.LogInfo(ctx, fmt.Sprintf("sweepTimedOutTasks: timed out %d tasks", timedOutCount))
	}
}

func sweepTimedOutPresentationTasks(ctx context.Context) {
	now := time.Now().Unix()
	tasks := model.GetStalePresentationTasks(
		now-PresentationHeartbeatTimeoutSecs,
		now-PresentationDefaultTimeoutSecs,
		100,
	)
	if len(tasks) == 0 {
		return
	}

	timedOutCount := 0
	for _, task := range tasks {
		timedOut, reason := presentationTaskTimedOut(task, now)
		if !timedOut {
			continue
		}
		won, err := failTimedOutPresentationTask(ctx, task, reason, now)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("sweepTimedOutPresentationTasks CAS update error for task %s: %v", task.TaskID, err))
			continue
		}
		if !won {
			logger.LogInfo(ctx, fmt.Sprintf("sweepTimedOutPresentationTasks: task %s already transitioned, skip", task.TaskID))
			continue
		}
		timedOutCount++
	}

	if timedOutCount > 0 {
		logger.LogInfo(ctx, fmt.Sprintf("sweepTimedOutPresentationTasks: timed out %d tasks", timedOutCount))
	}
}

func taskRefundAllowed(task *model.Task) bool {
	if task == nil {
		return false
	}
	if task.Platform == constant.TaskPlatformPresentation {
		return presentationTaskWasPreConsumed(task)
	}
	if task.Platform == constant.TaskPlatformOnlineImage || task.Platform == constant.TaskPlatformOnlineVideoPending {
		return false
	}
	return true
}

func selectPollingTasks(limit int) []*model.Task {
	if VideoPollingEnabled() {
		return model.GetUnfinishedSunoTasks(limit)
	}
	return model.GetAllUnFinishSyncTasks(limit)
}

// TaskPollingLoop 主轮询循环，每 15 秒检查一次未完成的任务
func TaskPollingLoop() {
	for {
		time.Sleep(time.Duration(15) * time.Second)
		common.SysLog("任务进度轮询开始")
		ctx := context.TODO()
		sweepTimedOutTasks(ctx)
		allTasks := selectPollingTasks(constant.TaskQueryLimit)
		platformTask := make(map[constant.TaskPlatform][]*model.Task)
		for _, t := range allTasks {
			if t.Status == model.TaskStatusSubmitting || t.Status == model.TaskStatusReconciling {
				continue
			}
			if VideoPollingEnabled() && t.Platform != constant.TaskPlatformSuno {
				continue
			}
			platformTask[t.Platform] = append(platformTask[t.Platform], t)
		}
		for platform, tasks := range platformTask {
			if len(tasks) == 0 {
				continue
			}
			taskChannelM := make(map[int][]string)
			taskM := make(map[string]*model.Task)
			nullTasks := make([]*model.Task, 0)
			for _, task := range tasks {
				upstreamID := task.GetUpstreamTaskID()
				if upstreamID == "" {
					// 统计失败的未完成任务
					nullTasks = append(nullTasks, task)
					continue
				}
				taskM[upstreamID] = task
				taskChannelM[task.ChannelId] = append(taskChannelM[task.ChannelId], upstreamID)
			}
			if len(nullTasks) > 0 {
				if err := failPollingTasks(ctx, nullTasks, "upstream task id is missing"); err != nil {
					logger.LogError(ctx, fmt.Sprintf("Finalize missing task id: %v", err))
				}
			}

			DispatchPlatformUpdate(platform, taskChannelM, taskM)
		}
		common.SysLog("任务进度轮询完成")
	}
}

// DispatchPlatformUpdate 按平台分发轮询更新
func DispatchPlatformUpdate(platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) {
	switch platform {
	case constant.TaskPlatformMidjourney:
		// MJ 轮询由其自身处理，这里预留入口
	case constant.TaskPlatformSuno:
		_ = UpdateSunoTasks(context.Background(), taskChannelM, taskM)
	case constant.TaskPlatformGptImage:
		return
	case constant.TaskPlatformPresentation:
		return
	case constant.TaskPlatformOnlineImage, constant.TaskPlatformOnlineVideoPending:
		return
	default:
		if err := UpdateVideoTasks(context.Background(), platform, taskChannelM, taskM); err != nil {
			common.SysLog(fmt.Sprintf("UpdateVideoTasks fail: %s", err))
		}
	}
}

// UpdateSunoTasks 按渠道更新所有 Suno 任务
func UpdateSunoTasks(ctx context.Context, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	for channelId, taskIds := range taskChannelM {
		err := updateSunoTasks(ctx, channelId, taskIds, taskM)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("渠道 #%d 更新异步任务失败: %s", channelId, err.Error()))
		}
	}
	return nil
}

func updateSunoTasks(ctx context.Context, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, fmt.Sprintf("渠道 #%d 未完成的任务有: %d", channelId, len(taskIds)))
	if len(taskIds) == 0 {
		return nil
	}
	ch, err := model.CacheGetChannel(channelId)
	if err != nil {
		common.SysLog(fmt.Sprintf("CacheGetChannel: %v", err))
		var failedTasks []*model.Task
		for _, upstreamID := range taskIds {
			if task := taskM[upstreamID]; task != nil {
				failedTasks = append(failedTasks, task)
			}
		}
		if failureErr := failPollingTasks(ctx, failedTasks, fmt.Sprintf("获取渠道信息失败，请联系管理员，渠道ID：%d", channelId)); failureErr != nil {
			return failureErr
		}
		return err
	}
	adaptor := GetTaskAdaptorFunc(constant.TaskPlatformSuno)
	if adaptor == nil {
		return errors.New("adaptor not found")
	}
	proxy := ch.GetSetting().Proxy
	resp, err := adaptor.FetchTask(*ch.BaseURL, ch.Key, map[string]any{
		"ids": taskIds,
	}, proxy)
	if err != nil {
		common.SysLog(fmt.Sprintf("Get Task Do req error: %v", err))
		return err
	}
	if resp.StatusCode != http.StatusOK {
		logger.LogError(ctx, fmt.Sprintf("Get Task status code: %d", resp.StatusCode))
		return fmt.Errorf("Get Task status code: %d", resp.StatusCode)
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		common.SysLog(fmt.Sprintf("Get Suno Task parse body error: %v", err))
		return err
	}
	var responseItems dto.TaskResponse[[]dto.SunoDataResponse]
	err = common.Unmarshal(responseBody, &responseItems)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Get Suno Task parse body error2: %v, body: %s", err, string(responseBody)))
		return err
	}
	if !responseItems.IsSuccess() {
		common.SysLog(fmt.Sprintf("渠道 #%d 未完成的任务有: %d, 成功获取到任务数: %s", channelId, len(taskIds), string(responseBody)))
		return err
	}

	for _, responseItem := range responseItems.Data {
		task := taskM[responseItem.TaskID]
		if !taskNeedsUpdate(task, responseItem) {
			continue
		}

		oldStatus := task.Status
		task.Status = lo.If(model.TaskStatus(responseItem.Status) != "", model.TaskStatus(responseItem.Status)).Else(task.Status)
		task.FailReason = lo.If(responseItem.FailReason != "", responseItem.FailReason).Else(task.FailReason)
		task.SubmitTime = lo.If(responseItem.SubmitTime != 0, responseItem.SubmitTime).Else(task.SubmitTime)
		task.StartTime = lo.If(responseItem.StartTime != 0, responseItem.StartTime).Else(task.StartTime)
		task.FinishTime = lo.If(responseItem.FinishTime != 0, responseItem.FinishTime).Else(task.FinishTime)
		if responseItem.FailReason != "" || task.Status == model.TaskStatusFailure {
			logger.LogInfo(ctx, task.TaskID+" 构建失败，"+task.FailReason)
			task.Progress = "100%"
			task.Status = model.TaskStatusFailure
		}
		if responseItem.Status == model.TaskStatusSuccess {
			task.Progress = "100%"
		}
		task.Data = responseItem.Data

		if task.Status == model.TaskStatusFailure || task.Status == model.TaskStatusSuccess {
			_, err = FinalizeTaskBilling(ctx, task, oldStatus, task.Quota, task.FailReason)
		} else {
			_, err = task.UpdateWithStatus(oldStatus)
		}
		if err != nil {
			common.SysLog("UpdateSunoTask task error: " + err.Error())
		}
	}
	return nil
}

// taskNeedsUpdate 检查 Suno 任务是否需要更新
func taskNeedsUpdate(oldTask *model.Task, newTask dto.SunoDataResponse) bool {
	if oldTask.SubmitTime != newTask.SubmitTime {
		return true
	}
	if oldTask.StartTime != newTask.StartTime {
		return true
	}
	if oldTask.FinishTime != newTask.FinishTime {
		return true
	}
	if string(oldTask.Status) != newTask.Status {
		return true
	}
	if oldTask.FailReason != newTask.FailReason {
		return true
	}

	if (oldTask.Status == model.TaskStatusFailure || oldTask.Status == model.TaskStatusSuccess) && oldTask.Progress != "100%" {
		return true
	}

	oldData, _ := common.Marshal(oldTask.Data)
	newData, _ := common.Marshal(newTask.Data)

	sort.Slice(oldData, func(i, j int) bool {
		return oldData[i] < oldData[j]
	})
	sort.Slice(newData, func(i, j int) bool {
		return newData[i] < newData[j]
	})

	if string(oldData) != string(newData) {
		return true
	}
	return false
}

// UpdateVideoTasks 按渠道更新所有视频任务
func UpdateVideoTasks(ctx context.Context, platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	for channelId, taskIds := range taskChannelM {
		if err := updateVideoTasks(ctx, platform, channelId, taskIds, taskM); err != nil {
			logger.LogError(ctx, fmt.Sprintf("Channel #%d failed to update video async tasks: %s", channelId, err.Error()))
		}
	}
	return nil
}

func updateVideoTasks(ctx context.Context, platform constant.TaskPlatform, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, fmt.Sprintf("Channel #%d pending video tasks: %d", channelId, len(taskIds)))
	if len(taskIds) == 0 {
		return nil
	}
	cacheGetChannel, err := model.CacheGetChannel(channelId)
	if err != nil {
		var failedTasks []*model.Task
		for _, upstreamID := range taskIds {
			if task := taskM[upstreamID]; task != nil {
				failedTasks = append(failedTasks, task)
			}
		}
		if failureErr := failPollingTasks(ctx, failedTasks, fmt.Sprintf("Failed to get channel info, channel ID: %d", channelId)); failureErr != nil {
			return failureErr
		}
		return fmt.Errorf("CacheGetChannel failed: %w", err)
	}
	adaptor := GetTaskAdaptorFunc(platform)
	if adaptor == nil {
		return fmt.Errorf("video adaptor not found")
	}
	info := &relaycommon.RelayInfo{}
	info.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelBaseUrl: cacheGetChannel.GetBaseURL(),
	}
	info.ApiKey = cacheGetChannel.Key
	adaptor.Init(info)
	for _, taskId := range taskIds {
		if err := updateVideoSingleTask(ctx, adaptor, cacheGetChannel, taskId, taskM); err != nil {
			logger.LogError(ctx, fmt.Sprintf("Failed to update video task %s: %s", taskId, err.Error()))
		}
		// sleep 1 second between each task to avoid hitting rate limits of upstream platforms
		time.Sleep(1 * time.Second)
	}
	return nil
}

func updateVideoSingleTask(ctx context.Context, adaptor TaskPollingAdaptor, ch *model.Channel, taskId string, taskM map[string]*model.Task) error {
	baseURL := constant.ChannelBaseURLs[ch.Type]
	if ch.GetBaseURL() != "" {
		baseURL = ch.GetBaseURL()
	}
	proxy := ch.GetSetting().Proxy

	task := taskM[taskId]
	if task == nil {
		logger.LogError(ctx, fmt.Sprintf("Task %s not found in taskM", taskId))
		return fmt.Errorf("task %s not found", taskId)
	}
	key := ch.Key

	privateData := task.PrivateData
	if constant.IsMPSTaskPlatform(task.Platform) {
		baseURL = tencentmps.ResolveEndpoint(ch.GetBaseURL())
	}
	if task.Properties.VideoProvider == "laoli" && privateData.VideoProviderBaseURL != "" {
		baseURL = privateData.VideoProviderBaseURL
	}
	if privateData.Key != "" {
		key = privateData.Key
	} else if (ch.Type == constant.ChannelTypeDoubaoVideo ||
		ch.Type == constant.ChannelTypeHiggsfield ||
		ch.Type == constant.ChannelTypeSandAI ||
		ch.Type == constant.ChannelTypeKlingV4 ||
		ratio_setting.IsTokenHubMagiRoute(ch.Type, ch.Key, task.Group, task.Properties.OriginModelName, task.Properties.UpstreamModelName) ||
		ratio_setting.IsTokenHubPrevisRoute(ch.Type, ch.Key, task.Group, task.Properties.OriginModelName, task.Properties.UpstreamModelName) ||
		constant.Is3DTaskPlatform(task.Platform) ||
		ratio_setting.IsVODMagiRoute(ch.Type, ch.Key, task.Group, task.Properties.OriginModelName, task.Properties.UpstreamModelName) ||
		ratio_setting.IsVODKlingRoute(ch.Type, ch.Key, task.Group, task.Properties.OriginModelName, task.Properties.UpstreamModelName) ||
		ratio_setting.IsVODPixVerseRoute(ch.Type, ch.Key, task.Group, task.Properties.OriginModelName, task.Properties.UpstreamModelName) ||
		constant.IsMPSTaskPlatform(task.Platform)) && ch.ChannelInfo.IsMultiKey {
		return fmt.Errorf("video task is missing its stored channel credential")
	}
	taskModel := task.Properties.UpstreamModelName
	if taskModel == "" {
		taskModel = task.Properties.OriginModelName
	}
	body := map[string]any{
		"task_id":        task.GetUpstreamTaskID(),
		"public_task_id": task.TaskID,
		"action":         task.Action,
		"channel_id":     task.ChannelId,
		"model":          taskModel,
		"origin_model":   task.Properties.OriginModelName,
		// Lets the adaptor apply TokenBox-only status quirks without guessing from model names.
		"tokenbox_video": ratio_setting.IsTokenBoxVideoRoute(task.Group, task.Properties.OriginModelName),
		"laoli_video":    task.Properties.VideoProvider == "laoli",
	}
	if ch.Type == constant.ChannelTypeFal && task.PrivateData.BillingContext != nil {
		body["fal_billing"] = task.PrivateData.BillingContext.VideoSecondBilling
		body["submit_time"] = task.SubmitTime
	}
	if ch.Type == constant.ChannelTypeTencent && task.PrivateData.BillingContext != nil {
		body["wand_video_billing"] = task.PrivateData.BillingContext.WandVideoBilling
	}
	var resp *http.Response
	var err error
	if cancellable, ok := adaptor.(ContextTaskPollingAdaptor); ok {
		resp, err = cancellable.FetchTaskWithContext(ctx, baseURL, key, body, proxy)
	} else {
		resp, err = adaptor.FetchTask(baseURL, key, body, proxy)
	}
	if err != nil {
		return fmt.Errorf("fetchTask failed for task %s: %w", taskId, err)
	}
	if resp == nil || resp.Body == nil {
		return errors.New("empty video status response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		queryErr := &videoPollHTTPError{Status: resp.StatusCode, RetryAfter: videoPollRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
		if relaycommon.IsWhatsTokenBaseURL(baseURL) {
			queryErr.Cause = relaycommon.NewWhatsTokenPollQueryError(fmt.Sprint(resp.StatusCode), "", "")
		}
		return queryErr
	}
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxManagedVideoBytes+1))
	if len(responseBody) > MaxManagedVideoBytes {
		return errors.New("video status response too large")
	}
	if err != nil {
		return fmt.Errorf("readAll failed for task %s: %w", taskId, err)
	}

	redactedResponseBody := RedactVideoResponseBody(responseBody)
	if ch.Type == constant.ChannelTypeFal {
		logger.LogDebug(ctx, fmt.Sprintf("fal status response for task %s: %d bytes", taskId, len(responseBody)))
	} else {
		logger.LogDebug(ctx, fmt.Sprintf("updateVideoSingleTask response: %s", string(redactedResponseBody)))
	}

	snap := task.Snapshot()

	taskResult := &relaycommon.TaskInfo{}
	// try parse as New API response format
	var responseItems dto.TaskResponse[model.Task]
	parsedNewAPI := false
	if err = common.Unmarshal(responseBody, &responseItems); err == nil && responseItems.IsSuccess() {
		t := responseItems.Data
		t.Data = RedactVideoResponseBody(t.Data)
		logger.LogDebug(ctx, fmt.Sprintf("updateVideoSingleTask parsed as new api response format: task_id=%s status=%s", t.TaskID, t.Status))
		taskResult.TaskID = t.TaskID
		taskResult.Status = string(t.Status)
		taskResult.Url = t.GetResultURL()
		taskResult.Progress = t.Progress
		taskResult.Reason = t.FailReason
		task.Data = PolledTaskData(t.Data, taskResult)
		parsedNewAPI = true
	} else if taskResult, err = parsePolledTaskResult(ctx, adaptor, responseBody); err != nil {
		return &videoPollHTTPError{Status: resp.StatusCode, RetryAfter: videoPollRetryAfter(resp.Header.Get("Retry-After"), time.Now()), Cause: fmt.Errorf("parseTaskResult failed for task %s: %w", taskId, err)}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if taskResult == nil {
		return errors.New("nil video status result")
	}
	if taskResult.Status == model.TaskStatusFailure && IsSeedanceInputFaceRestriction(taskResult.ErrorCode) {
		if taskResult.TaskID != "" && taskResult.TaskID != task.GetUpstreamTaskID() {
			return errors.New("video status identity mismatch")
		}
		if handled, err := TryVideoFaceFallback(ctx, task, taskResult.ErrorCode); err != nil || handled {
			return err
		}
	}
	if !parsedNewAPI {
		task.Data = PolledTaskData(redactedResponseBody, taskResult)
	}
	if err := FinalizeManagedVideoTask(ctx, task, taskResult); err != nil {
		return fmt.Errorf("finalize managed video task %s: %w", taskId, err)
	}

	if ch.Type == constant.ChannelTypeFal {
		logger.LogDebug(ctx, fmt.Sprintf("fal task %s status=%s", taskId, taskResult.Status))
	} else {
		logger.LogDebug(ctx, fmt.Sprintf("updateVideoSingleTask taskResult: %+v", taskResult))
	}

	now := time.Now().Unix()
	if taskResult == nil || taskResult.Status == "" {
		return errors.New("upstream status is unknown; retain pending task")
	}

	task.Status = model.TaskStatus(taskResult.Status)
	switch taskResult.Status {
	case model.TaskStatusSubmitted:
		task.Progress = taskcommon.ProgressSubmitted
		if taskResult.QueuePosition != nil && *taskResult.QueuePosition > 0 {
			pos := *taskResult.QueuePosition
			task.PrivateData.QueuePosition = &pos
		} else {
			task.PrivateData.QueuePosition = nil
		}
	case model.TaskStatusQueued:
		task.Progress = taskcommon.ProgressQueued
		if taskResult.QueuePosition != nil && *taskResult.QueuePosition > 0 {
			pos := *taskResult.QueuePosition
			task.PrivateData.QueuePosition = &pos
		} else {
			task.PrivateData.QueuePosition = nil
		}
	case model.TaskStatusInProgress:
		task.Progress = taskcommon.ProgressInProgress
		task.PrivateData.QueuePosition = nil
		if task.StartTime == 0 {
			task.StartTime = now
		}
	case model.TaskStatusSuccess:
		task.Progress = taskcommon.ProgressComplete
		task.PrivateData.QueuePosition = nil
		task.PrivateData.FailureErrorCode = ""
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		if task.PrivateData.ExternalVideoOutput {
			// The caller owns retrieval. Never persist or proxy its presigned PUT URL.
			task.PrivateData.ResultURL = ""
			task.PrivateData.LastFrameURL = ""
		} else if strings.HasPrefix(taskResult.Url, "data:") {
			// data: URI (e.g. Vertex base64 encoded video) — keep in Data, not in ResultURL
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		} else if taskResult.Url != "" {
			// Direct upstream URL (e.g. Kling, Ali, Doubao, etc.)
			task.PrivateData.ResultURL = taskResult.Url
		} else {
			// No URL from adaptor — construct proxy URL using public task ID
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}
		if !task.PrivateData.ExternalVideoOutput && strings.TrimSpace(taskResult.LastFrameURL) != "" {
			task.PrivateData.LastFrameURL = strings.TrimSpace(taskResult.LastFrameURL)
		}
	case model.TaskStatusFailure:
		logger.LogJson(ctx, fmt.Sprintf("Task %s failed", taskId), task)
		task.Status = model.TaskStatusFailure
		task.Progress = taskcommon.ProgressComplete
		task.PrivateData.QueuePosition = nil
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		task.FailReason = taskResult.Reason
		if errCode := strings.TrimSpace(taskResult.ErrorCode); errCode != "" &&
			len(errCode) <= 128 &&
			!strings.ContainsAny(errCode, " \t\r\n") &&
			(strings.TrimSpace(key) == "" || !strings.Contains(errCode, strings.TrimSpace(key))) &&
			(strings.TrimSpace(task.PrivateData.Key) == "" || !strings.Contains(errCode, strings.TrimSpace(task.PrivateData.Key))) {
			task.PrivateData.FailureErrorCode = errCode
		}
		logger.LogInfo(ctx, fmt.Sprintf("Task %s failed: %s", task.TaskID, task.FailReason))
		taskResult.Progress = taskcommon.ProgressComplete
	default:
		return fmt.Errorf("unknown task status %s for task %s", taskResult.Status, task.TaskID)
	}
	if execPool := relaycommon.NormalizeSelfHostedExecPool(taskResult.ExecPool); execPool != "" {
		task.PrivateData.ExecPool = execPool
	}
	if taskResult.Progress != "" {
		task.Progress = taskResult.Progress
	}

	isDone := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
	if isDone {
		_, err := FinalizePolledTaskBilling(ctx, adaptor, task, snap.Status, taskResult)
		return err
	}
	if !snap.Equal(task.Snapshot()) {
		_, err := model.UpdatePolledTask(ctx, task, snap.Status)
		return err
	}

	return nil
}

// PolledTaskData ensures task.Data stored in PostgreSQL json columns is always
// valid JSON even when an upstream returns a plain-text terminal error.
func PolledTaskData(redactedBody []byte, taskResult *relaycommon.TaskInfo) []byte {
	var raw any
	if len(strings.TrimSpace(string(redactedBody))) > 0 && common.Unmarshal(redactedBody, &raw) == nil && raw != nil {
		return redactedBody
	}
	if taskResult == nil {
		return nil
	}
	payload := map[string]any{}
	if taskResult.TaskID != "" {
		payload["id"] = taskResult.TaskID
	}
	if taskResult.Status == model.TaskStatusFailure {
		payload["status"] = "failed"
		errObj := map[string]any{
			"message": relaycommon.SanitizePollFailureReason(taskResult.Reason),
		}
		if taskResult.ErrorCode != "" {
			errObj["code"] = taskResult.ErrorCode
		}
		payload["error"] = errObj
	} else if taskResult.Status != "" {
		payload["status"] = strings.ToLower(taskResult.Status)
	}
	b, err := common.Marshal(payload)
	if err != nil {
		return nil
	}
	return b
}

// RedactVideoResponseBody is the shared storage/log projection for background
// polling and realtime GET. Provider payloads are parsed before this redaction.
func RedactVideoResponseBody(body []byte) []byte {
	var root any
	if err := common.Unmarshal(body, &root); err != nil || root == nil {
		if sanitized := relaycommon.SanitizePollFailureReason(string(body)); sanitized != "" && sanitized != strings.TrimSpace(string(body)) {
			return []byte(sanitized)
		}
		return body
	}
	if m, ok := root.(map[string]any); ok && m != nil {
		resp, _ := m["response"].(map[string]any)
		if resp != nil {
			delete(resp, "bytesBase64Encoded")
			if v, ok := resp["video"].(string); ok {
				resp["video"] = truncateBase64(v)
			}
			if vs, ok := resp["videos"].([]any); ok {
				for i := range vs {
					if vm, ok := vs[i].(map[string]any); ok {
						delete(vm, "bytesBase64Encoded")
					}
				}
			}
		}
		for _, field := range []string{"video", "image"} {
			if video, ok := m[field].(map[string]any); ok {
				if rawURL, ok := video["url"].(string); ok {
					video["url"] = redactVideoURL(rawURL)
				}
			}
		}
		if errObj, ok := m["error"].(map[string]any); ok {
			if msg, ok := errObj["message"].(string); ok {
				errObj["message"] = relaycommon.SanitizePollFailureReason(msg)
			}
		}
		if msg, ok := m["message"].(string); ok {
			m["message"] = relaycommon.SanitizePollFailureReason(msg)
		}
		if outObj, ok := m["output"].(map[string]any); ok {
			if msg, ok := outObj["message"].(string); ok {
				outObj["message"] = relaycommon.SanitizePollFailureReason(msg)
			}
		}
	}
	root = scrubCallbackSecretsValue(root, videoCallbackPrefix())
	b, err := common.Marshal(root)
	if err != nil {
		return body
	}
	return b
}

func isCallbackURLFieldName(key string) bool {
	switch key {
	case "callback_url", "CallbackUrl", "callbackUrl", "NotifyUrl", "notify_url", "fal_webhook":
		return true
	default:
		return false
	}
}

func isInternalCallbackURL(raw string, callbackPrefix string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	return (callbackPrefix != "" && strings.HasPrefix(trimmed, callbackPrefix)) ||
		strings.Contains(trimmed, VideoCallbackPath) ||
		strings.Contains(trimmed, ProviderCallbackPath)
}

func scrubCallbackURLString(raw string, callbackPrefix string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	lower := strings.ToLower(trimmed)
	hasCallbackHint := strings.Contains(lower, "fal_webhook") ||
		strings.Contains(trimmed, VideoCallbackPath) ||
		strings.Contains(trimmed, ProviderCallbackPath) ||
		strings.Contains(lower, "video_callback") ||
		strings.Contains(lower, "provider_callback") ||
		(callbackPrefix != "" && strings.Contains(trimmed, callbackPrefix))
	if !hasCallbackHint {
		return raw
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme == "" && parsed.Host == "" && !strings.HasPrefix(trimmed, "/")) {
		return raw
	}
	if isInternalCallbackURL(trimmed, callbackPrefix) {
		if parsed.RawQuery != "" || parsed.Fragment != "" {
			parsed.RawQuery = "REDACTED"
			parsed.Fragment = ""
			return parsed.String()
		}
		return raw
	}
	if parsed.RawQuery == "" {
		return raw
	}
	values, qErr := url.ParseQuery(parsed.RawQuery)
	if qErr != nil {
		parsed.RawQuery = "REDACTED"
		parsed.Fragment = ""
		return parsed.String()
	}
	changed := false
	for k, vals := range values {
		if strings.EqualFold(k, "fal_webhook") {
			delete(values, k)
			changed = true
			continue
		}
		for _, v := range vals {
			if isInternalCallbackURL(v, callbackPrefix) {
				delete(values, k)
				changed = true
				break
			}
		}
	}
	if !changed {
		return raw
	}
	parsed.RawQuery = values.Encode()
	return parsed.String()
}

func scrubCallbackSecretsValue(v any, callbackPrefix string) any {
	switch typed := v.(type) {
	case map[string]any:
		for k, child := range typed {
			if str, ok := child.(string); ok {
				if isCallbackURLFieldName(k) && isInternalCallbackURL(str, callbackPrefix) {
					delete(typed, k)
					continue
				}
				if (k == "SessionContext" || k == "session_context") && strings.HasPrefix(strings.TrimSpace(str), TaskCallbackContextPrefix) {
					delete(typed, k)
					continue
				}
			}
			typed[k] = scrubCallbackSecretsValue(child, callbackPrefix)
		}
		return typed
	case []any:
		for i := range typed {
			typed[i] = scrubCallbackSecretsValue(typed[i], callbackPrefix)
		}
		return typed
	case string:
		return scrubCallbackURLString(typed, callbackPrefix)
	default:
		return v
	}
}

func redactVideoURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.RawQuery == "" {
		return raw
	}
	parsed.RawQuery = "REDACTED"
	parsed.Fragment = ""
	return parsed.String()
}

func FinalizeManagedVideoTask(ctx context.Context, task *model.Task, taskResult *relaycommon.TaskInfo) error {
	if task == nil || taskResult == nil || strings.TrimSpace(task.PrivateData.ResultObjectKey) == "" {
		return nil
	}
	switch model.TaskStatus(taskResult.Status) {
	case model.TaskStatusSuccess:
		if _, err := ValidateManagedVideoObject(ctx, task.PrivateData.ResultObjectKey); err != nil {
			return err
		}
		taskResult.Url = taskcommon.BuildProxyURL(task.TaskID)
	case model.TaskStatusFailure:
		if err := DeleteManagedVideoObject(ctx, task.PrivateData.ResultObjectKey); err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("delete failed managed video object for task %s: %s", task.TaskID, err.Error()))
		}
	}
	return nil
}

func truncateBase64(s string) string {
	const maxKeep = 256
	if len(s) <= maxKeep {
		return s
	}
	return s[:maxKeep] + "..."
}

// FinalizePolledTaskBilling is shared by background polling and realtime GET.
// Topaz delivery may finish before its invoice; funding still uses the same CAS.
func FinalizePolledTaskBilling(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, fromStatus model.TaskStatus, taskResult *relaycommon.TaskInfo) (won bool, err error) {
	defer func() {
		if won && err == nil {
			if cleaner, ok := adaptor.(interface{ AfterTaskSettled(*model.Task) }); ok {
				cleaner.AfterTaskSettled(task)
			}
			NotifyMediaWebhookWorker()
		}
	}()
	actualQuota, reason := task.Quota, task.FailReason
	if task.Status == model.TaskStatusSuccess && isWan3Task(task) {
		if _, err := wan3FinalQuota(task, taskResult); err != nil {
			return false, err
		}
	}
	if task.Status == model.TaskStatusSuccess && isKlingV4Task(task) {
		if _, _, err := klingV4FinalQuota(task, taskResult); err != nil {
			return false, err
		}
	}
	if task.Status == model.TaskStatusSuccess && isPixVerseV7Task(task) {
		if _, _, err := pixverseV7FinalQuota(task, taskResult); err != nil {
			return false, err
		}
	}
	if task.Status == model.TaskStatusSuccess && isWandVega15LiteTask(task) {
		if _, _, err := vega15LiteFinalQuota(task, taskResult); err != nil {
			return false, err
		}
	}
	if task.Status == model.TaskStatusSuccess {
		// The billed model is trusted submission state. A supplier may omit or
		// alias its response model; that must not turn missing usage into a
		// successful settlement at the reserved amount.
		bc := task.PrivateData.BillingContext
		if task.Platform == constant.TaskPlatformFalUpscale {
			if taskResult == nil || taskResult.TaskID != task.GetUpstreamTaskID() {
				return false, errors.New("Topaz result identity mismatch")
			}
			// Publish generation and storage first. Invoice availability must not
			// choose a second delivery path or leave successful media unqueued.
			if fromStatus != model.TaskStatusSuccess {
				transfer, prepareErr := prepareFalUpscaleImageTransfer(task)
				if prepareErr != nil {
					return false, prepareErr
				}
				published, publishErr := model.PublishFalUpscaleResult(ctx, task, fromStatus, transfer)
				if publishErr != nil || !published {
					return published, publishErr
				}
				ReleaseTaskReferenceVideos(ctx, task)
				fromStatus = model.TaskStatusSuccess
				if isSelfHostedUpscaleTask(task) {
					return FinalizeTaskBilling(ctx, task, fromStatus, task.Quota, "自部署超分固定人民币结算")
				}
				if taskResult.SupplierInvoiceNanoUSD == nil {
					return true, nil
				}
			} else {
				if isSelfHostedUpscaleTask(task) {
					return FinalizeTaskBilling(ctx, task, fromStatus, task.Quota, "自部署超分固定人民币结算")
				}
				if taskResult.SupplierInvoiceNanoUSD == nil {
					return false, nil
				}
			}
			if !isFalInvoiceTask(task) {
				return false, errors.New("original Topaz invoice snapshot is missing")
			}
		}
		if isFalInvoiceTask(task) {
			q, err := falInvoiceFinalQuota(task, taskResult)
			if err != nil {
				return false, err
			}
			markup, _ := bc.VideoSecondBilling["markup"].(float64)
			return FinalizeTaskBilling(ctx, task, fromStatus, q, fmt.Sprintf("fal 实际美元账单按冻结汇率加价 %g%%", (markup-1)*100))
		}
		if isMPSVideoTask(task) {
			q, err := mpsVideoFinalQuota(task, taskResult)
			if err != nil {
				return false, err
			}
			ReleaseTaskReferenceVideos(ctx, task)
			return FinalizeTaskBilling(ctx, task, fromStatus, q, "腾讯云 MPS 实际输出时长按官方单价结算")
		}
		if isArkSeedAudioTask(task) {
			q, err := arkSeedAudioFinalQuota(task, taskResult)
			if err != nil {
				return false, err
			}
			ReleaseTaskReferenceVideos(ctx, task)
			return FinalizeTaskBilling(ctx, task, fromStatus, q, "Seed Audio 1.5 按实际输出时长官方原价结算")
		}
		if isTokenHub3DTask(task) {
			q, err := tokenHub3DFinalQuota(task)
			if err != nil {
				return false, err
			}
			return FinalizeTaskBilling(ctx, task, fromStatus, q, "腾讯云混元 3D 按实际积分官方原价结算")
		}
		if isArkSeed3DTask(task) {
			q, err := arkSeed3DFinalQuota(task)
			if err != nil {
				return false, err
			}
			return FinalizeTaskBilling(ctx, task, fromStatus, q, "火山方舟豆包 Seed3D 3.0 按实际 Token 官方原价结算")
		}
		if isTokenHubPrevisTask(task) {
			q, err := tokenHubPrevisFinalQuota(task, taskResult)
			if err != nil {
				return false, err
			}
			return FinalizeTaskBilling(ctx, task, fromStatus, q, "腾讯云 WAND Previs 按实际 Token 与渲染时长官方原价结算")
		}
		if bc != nil && !bc.PerCallBilling && (len(ratio_setting.SeedancePriceTiers(bc.OriginModelName)) > 0 || bc.PricebookID == ratio_setting.VideoCatalogOptionKey || bc.PricebookID == ratio_setting.EnterpriseCNYPricebookID || bc.PricebookID == ratio_setting.GlobalUSDPricebookID) &&
			(taskResult == nil || taskResult.TotalTokens <= 0) {
			return false, errors.New("successful video task is missing billable token usage")
		}
		actualQuota, reason = taskBillingOnCompleteQuota(adaptor, task, taskResult)
		if isWan3Task(task) {
			attachWan3VideoSecondBilling(task, taskResult, actualQuota)
		} else if isKlingV4Task(task) {
			attachKlingV4VideoSecondBilling(task, taskResult, actualQuota)
		} else if isPixVerseV7Task(task) {
			attachPixVerseV7VideoSecondBilling(task, taskResult, actualQuota)
		} else if isWandVega15LiteTask(task) {
			attachVega15LiteVideoSecondBilling(task, taskResult, actualQuota)
		} else if bc != nil && !bc.PerCallBilling && taskResult != nil && taskResult.TotalTokens > 0 {
			if expectedQuota, tokenReason := taskQuotaByTokens(task, taskResult.TotalTokens); tokenReason != "" && actualQuota == expectedQuota {
				attachVideoTokenBilling(task, taskResult, actualQuota)
			}
		}
	}
	return FinalizeTaskBilling(ctx, task, fromStatus, actualQuota, reason)
}

// Prefer the adaptor's actual quota, then the frozen token price; otherwise
// retain the amount already charged at submission.
func taskBillingOnCompleteQuota(adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) (int, string) {
	if isWan3Task(task) {
		q, _ := wan3FinalQuota(task, taskResult)
		if task.PrivateData.BillingContext != nil && ratio_setting.IsHappyWanVideoModel(task.PrivateData.BillingContext.OriginModelName) {
			return q, "HappyWan actual video seconds"
		}
		return q, "Wan 3 actual video seconds"
	}
	if isKlingV4Task(task) {
		q, _, _ := klingV4FinalQuota(task, taskResult)
		return q, "Kling 4.0 actual video seconds"
	}
	if isPixVerseV7Task(task) {
		q, _, _ := pixverseV7FinalQuota(task, taskResult)
		return q, "PixVerse V7 actual video seconds"
	}
	if isWandVega15LiteTask(task) {
		q, _, _ := vega15LiteFinalQuota(task, taskResult)
		return q, "HappyWan Lite actual video seconds"
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.PerCallBilling {
		if bc.VideoSecondBilling != nil {
			return task.Quota, "按秒计费"
		}
		return task.Quota, "按次计费"
	}
	if actualQuota := adaptor.AdjustBillingOnComplete(task, taskResult); actualQuota > 0 {
		return actualQuota, "adaptor计费调整"
	}
	if taskResult.TotalTokens > 0 {
		return taskQuotaByTokens(task, taskResult.TotalTokens)
	}
	return task.Quota, "预扣费准确"
}

func failPollingTasks(ctx context.Context, tasks []*model.Task, reason string) error {
	var failures error
	for _, task := range tasks {
		from := task.Status
		if from == model.TaskStatusSuccess || from == model.TaskStatusFailure {
			continue
		}
		task.Status = model.TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = time.Now().Unix()
		task.FailReason = reason
		var err error
		if taskRefundAllowed(task) {
			_, err = FinalizeTaskBilling(ctx, task, from, 0, reason)
		} else {
			_, err = task.UpdateWithStatus(from)
		}
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("task %s: %w", task.TaskID, err))
		} else {
			NotifyMediaWebhookWorker()
		}
	}
	return failures
}
