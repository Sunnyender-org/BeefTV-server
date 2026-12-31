package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	tasktokenhub "github.com/QuantumNous/new-api/relay/channel/task/tokenhub"
	tencentchannel "github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

type TaskSubmitResult struct {
	UpstreamTaskID               string
	TaskData                     []byte
	Platform                     constant.TaskPlatform
	Quota                        int
	ResultObjectKey              string
	ExternalVideoOutput          bool
	DirectVideoDelivery          bool
	DirectVideoDeliveryByChannel bool
	VideoDeliveryManaged         bool
	ExecPool                     string
	// A batch accepts every item before any provider call, so the submit result
	// carries the batch identity instead of one upstream task.
	Batch      *model.VideoBatch
	BatchItems []model.VideoBatchItem
	// Deferred is a reserved single video whose local receipt is returned
	// before the provider create. Dispatch uses the frozen plan, not this request.
	Deferred       bool
	ReservedTaskID int64
	ModelName      string
	//PerCallPrice   types.PriceData
}

// ResolveOriginTask 处理基于已有任务的提交（draft_to_final / remix）：
// 查找原始任务、从中提取模型名称、将渠道锁定到原始任务的渠道
// （通过 info.LockedChannel，并在多 Key 渠道上固定原始凭证，避免跨账号），
// 以及提取 OtherRatios（时长、分辨率）。
// 该函数在控制器的重试循环之前调用一次，其结果通过 info 字段和上下文持久化。
func ResolveOriginTask(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	// 检测 remix action
	path := c.Request.URL.Path
	if strings.Contains(path, "/v1/videos/") && strings.HasSuffix(path, "/remix") {
		info.Action = constant.TaskActionRemix
	}

	// 提取 remix 任务的 video_id
	if info.Action == constant.TaskActionRemix {
		videoID := c.Param("video_id")
		if strings.TrimSpace(videoID) == "" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("video_id is required"), "invalid_request", http.StatusBadRequest)
		}
		info.OriginTaskID = videoID
	}

	var resolvedOriginTask *model.Task
	var isPrevisPreviousTask bool
	if info.OriginTaskID == "" && c != nil && c.Request != nil && c.Request.Body != nil {
		var raw map[string]any
		if relaycommon.UnmarshalVideoRequest(c, &raw) == nil {
			draftID := extractRawDraftTaskID(raw)
			if draftID == "" {
				if eff, err := relaycommon.ParseSeedanceEffective(raw); err == nil && eff.HasDraftTask() {
					draftID = strings.TrimSpace(*eff.DraftTaskID)
				}
			}
			if draftID != "" {
				rawModel, _ := raw["model"].(string)
				originTask, exist, lookupErr := model.ResolveUserDraftVideoTask(info.UserId, draftID)
				if lookupErr != nil {
					return service.TaskErrorWrapper(lookupErr, "get_origin_task_failed", http.StatusInternalServerError)
				}
				if exist && originTask != nil {
					if !model.TaskMatchesEnterpriseBoundary(originTask, service.ResolveSiteContext(c.Request.Host).Market) {
						return service.TaskErrorWrapperLocal(errors.New("task_origin_not_exist"), "task_not_exist", http.StatusBadRequest)
					}
					if originTask.Status != model.TaskStatusSuccess {
						return service.TaskErrorWrapperLocal(errors.New("draft task is not completed"), "invalid_draft_task", http.StatusBadRequest)
					}
					originIsKling45 := constant.IsKlingV45PreviewModel(originTask.Properties.OriginModelName) ||
						constant.IsKlingV45PreviewModel(originTask.Properties.UpstreamModelName) ||
						common.IsVODKling45PreviewUpstream(originTask.Properties.UpstreamModelName)
					reqIsKling45 := constant.IsKlingV45PreviewModel(rawModel) || constant.IsKlingV45PreviewModel(info.OriginModelName)
					if (originIsKling45 != reqIsKling45) && (strings.TrimSpace(rawModel) != "" || strings.TrimSpace(info.OriginModelName) != "") {
						return service.TaskErrorWrapperLocal(errors.New("draft task model does not match requested model"), "invalid_draft_task", http.StatusBadRequest)
					}
					info.OriginTaskID = originTask.TaskID
					resolvedOriginTask = originTask
					resolvedDraftID := originTask.GetUpstreamTaskID()
					if originIsKling45 {
						isVODOrigin := common.IsVODKlingUpstreamModel(originTask.Properties.UpstreamModelName) || originTask.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTencent))
						originRes := ""
						if originTask.PrivateData.BillingContext != nil && originTask.PrivateData.BillingContext.VideoSecondBilling != nil {
							originRes, _ = originTask.PrivateData.BillingContext.VideoSecondBilling["resolution"].(string)
						}
						if isVODOrigin {
							if strings.TrimSpace(originRes) == "" && len(originTask.Data) > 0 {
								var vodData struct {
									Response struct {
										Task struct {
											Input struct {
												OutputConfig struct {
													Resolution string `json:"Resolution"`
												} `json:"OutputConfig"`
											} `json:"Input"`
										} `json:"AigcVideoTask"`
									} `json:"Response"`
								}
								if common.Unmarshal(originTask.Data, &vodData) == nil {
									originRes = vodData.Response.Task.Input.OutputConfig.Resolution
								}
							}
							if !strings.EqualFold(strings.TrimSpace(originRes), "480p") {
								return service.TaskErrorWrapperLocal(errors.New("基于样片精修仅支持 480p 样片任务，本次未扣费"), "invalid_draft_task", http.StatusBadRequest)
							}
							upstreamID := strings.TrimSpace(originTask.PrivateData.UpstreamTaskID)
							if upstreamID == "" || strings.HasPrefix(upstreamID, "task_") {
								return service.TaskErrorWrapperLocal(errors.New("原样片缺少上游 draft_id，无法转正片，本次未扣费"), "invalid_draft_task", http.StatusBadRequest)
							}
							doneAt := originTask.FinishTime
							if doneAt <= 0 {
								doneAt = originTask.CreatedAt
							}
							if doneAt > 0 && time.Now().Unix() >= doneAt+14*24*3600 {
								return service.TaskErrorWrapperLocal(errors.New("该 480p 样片已超过 14 天转正片有效期，本次未扣费，请重新生成样片"), "invalid_draft_task", http.StatusBadRequest)
							}
							resolvedDraftID = upstreamID
							if sec := model.ExtractDraftTaskDurationSeconds(originTask.Data); sec > 0 && sec <= 45 {
								c.Set("draft_origin_duration_seconds", sec)
							}
						} else {
							klingDraftID, expiresAtMs, outputDur, ok := model.ExtractKlingDraftOutput(originTask.Data)
							if !strings.EqualFold(strings.TrimSpace(originRes), "480p") && expiresAtMs == 0 {
								return service.TaskErrorWrapperLocal(errors.New("基于样片精修仅支持 480p 样片任务，本次未扣费"), "invalid_draft_task", http.StatusBadRequest)
							}
							if !ok || klingDraftID == "" {
								return service.TaskErrorWrapperLocal(errors.New("原样片缺少上游 draft_id，无法转正片，本次未扣费"), "invalid_draft_task", http.StatusBadRequest)
							}
							if expiresAtMs > 0 && time.Now().UnixMilli() >= expiresAtMs {
								return service.TaskErrorWrapperLocal(errors.New("该 480p 样片已超过 14 天转正片有效期，本次未扣费，请重新生成样片"), "invalid_draft_task", http.StatusBadRequest)
							}
							resolvedDraftID = klingDraftID
							if outputDur > 0 && outputDur <= 45 {
								c.Set("draft_origin_duration_seconds", int(math.Ceil(outputDur)))
							}
						}
					}
					c.Set("resolved_draft_task_id", resolvedDraftID)
					if c.GetInt("draft_origin_duration_seconds") <= 0 {
						if sec := model.ExtractDraftTaskDurationSeconds(originTask.Data); sec > 0 {
							c.Set("draft_origin_duration_seconds", sec)
						}
					}
				} else if strings.HasPrefix(draftID, "task_") || constant.IsKlingV45PreviewModel(rawModel) || constant.IsKlingV45PreviewModel(info.OriginModelName) {
					return service.TaskErrorWrapperLocal(errors.New("task_origin_not_exist"), "task_not_exist", http.StatusBadRequest)
				} else {
					c.Set("resolved_draft_task_id", draftID)
				}
			} else if prevRef := extractRawPrevisPreviousTaskID(raw); prevRef != "" {
				rawModel, _ := raw["model"].(string)
				if ratio_setting.IsTokenHubPrevisModel("", rawModel, info.OriginModelName) {
					prevTask, lookupErr := service.ResolveOwnedPrevisPreviousTask(c, prevRef)
					if lookupErr != nil {
						return service.TaskErrorWrapperLocal(errors.New("previous_task_id could not be verified"), "invalid_video_parameters", http.StatusBadRequest)
					}
					if prevTask == nil || !ratio_setting.IsTokenHubPrevisModel("", prevTask.Properties.OriginModelName, prevTask.Properties.UpstreamModelName) {
						return service.TaskErrorWrapperLocal(errors.New("previous_task_id was not found among your WAND Previs tasks"), "previous_task_not_found", http.StatusNotFound)
					}
					if prevTask.Status != model.TaskStatusSuccess {
						return service.TaskErrorWrapperLocal(errors.New("previous_task_id must reference a completed WAND Previs task"), "previous_task_not_ready", http.StatusConflict)
					}
					upstreamPrevID := strings.TrimSpace(prevTask.PrivateData.UpstreamTaskID)
					if upstreamPrevID == "" || upstreamPrevID == strings.TrimSpace(prevTask.TaskID) {
						return service.TaskErrorWrapperLocal(errors.New("previous_task_id is missing upstream context and cannot be continued"), "invalid_video_parameters", http.StatusBadRequest)
					}
					if strings.TrimSpace(rawModel) != "" && strings.TrimSpace(info.OriginModelName) == "" {
						info.OriginModelName = strings.TrimSpace(rawModel)
					}
					info.OriginTaskID = prevTask.TaskID
					resolvedOriginTask = prevTask
					isPrevisPreviousTask = true
					c.Set("resolved_previs_previous_task_id", upstreamPrevID)
				}
			}
		}
	}

	if info.OriginTaskID == "" {
		return nil
	}

	// 查找原始任务
	originTask := resolvedOriginTask
	if originTask == nil {
		var exist bool
		var err error
		originTask, exist, err = model.GetByTaskId(info.UserId, info.OriginTaskID)
		if err != nil {
			return service.TaskErrorWrapper(err, "get_origin_task_failed", http.StatusInternalServerError)
		}
		if !exist || !model.TaskMatchesEnterpriseBoundary(originTask, service.ResolveSiteContext(c.Request.Host).Market) {
			return service.TaskErrorWrapperLocal(errors.New("task_origin_not_exist"), "task_not_exist", http.StatusBadRequest)
		}
	}

	// 从原始任务推导模型名称
	if !isPrevisPreviousTask && info.WalletMarket == model.WalletMarketEnterprise && originTask.Properties.OriginModelName != "" {
		info.OriginModelName = originTask.Properties.OriginModelName
	}
	if info.OriginModelName == "" {
		if originTask.Properties.OriginModelName != "" {
			info.OriginModelName = originTask.Properties.OriginModelName
		} else if originTask.Properties.UpstreamModelName != "" {
			info.OriginModelName = originTask.Properties.UpstreamModelName
		} else {
			var taskData map[string]interface{}
			_ = common.Unmarshal(originTask.Data, &taskData)
			if m, ok := taskData["model"].(string); ok && m != "" {
				info.OriginModelName = m
			}
		}
	}

	if info.WalletMarket == model.WalletMarketEnterprise {
		source, configured := ratio_setting.EnterprisePricedModelSourceGroup(info.OriginModelName)
		if !configured || !model.IsChannelEnabledForGroupModel(source, info.OriginModelName, originTask.ChannelId) {
			return service.TaskErrorWrapperLocal(errors.New("original task resource is no longer available"), "task_not_exist", http.StatusNotFound)
		}
		info.UsingGroup = source
		common.SetContextKey(c, constant.ContextKeyUsingGroup, source)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, source)
	}

	// 锁定到原始任务的渠道（多 Key 渠道固定原始凭证，避免跨账号）
	ch, err := model.GetChannelById(originTask.ChannelId, true)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "channel_not_found", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "task_channel_disable", http.StatusBadRequest)
	}
	if !service.ChannelAllowsCaller(c, ch) {
		c.Set(service.VideoSubmissionReleaseClaimKey, true)
		return service.TaskErrorWrapperLocal(
			errors.New(service.ExternalAPIBlockedMessage(c, service.ExternalAPIGloballyBlocked(c))),
			string(types.ErrorCodeAccessDenied),
			http.StatusForbidden,
		)
	}
	info.LockedChannel = ch

	if info.ChannelMeta == nil {
		info.InitChannelMeta(c)
	}
	if ch.ChannelInfo.IsMultiKey {
		originFP := originTask.OriginCredentialFingerprint()
		pinnedKey, pinnedIdx, ok := ch.FindEnabledKeyByFingerprint(originFP)
		if !ok {
			return service.TaskErrorWrapperLocal(errors.New("the credential of the origin task is unavailable"), "channel_no_available_key", http.StatusBadRequest)
		}
		info.PinnedChannelKeyFingerprint = originFP
		if originTask.ChannelId != info.ChannelId || model.ChannelCredentialFingerprint(info.ApiKey) != originFP || info.ChannelMultiKeyIndex != pinnedIdx {
			if newAPIError := middleware.SetupContextForPinnedChannelCredential(c, ch, info.OriginModelName, pinnedKey, pinnedIdx); newAPIError != nil {
				return service.TaskErrorWrapper(newAPIError, "channel_no_available_key", newAPIError.StatusCode)
			}
			info.InitChannelMeta(c)
		}
	} else if originTask.ChannelId != info.ChannelId {
		newAPIError := middleware.SetupContextForSelectedChannel(c, ch, info.OriginModelName)
		if newAPIError != nil {
			return service.TaskErrorWrapper(newAPIError, "channel_no_available_key", newAPIError.StatusCode)
		}
		info.InitChannelMeta(c)
	}

	// 提取 remix 参数（时长、分辨率 → OtherRatios）
	if info.Action == constant.TaskActionRemix {
		if originTask.PrivateData.BillingContext != nil {
			// 新的 remix 逻辑：直接从原始任务的 BillingContext 中提取 OtherRatios（如果存在）
			for s, f := range originTask.PrivateData.BillingContext.OtherRatios {
				info.PriceData.AddOtherRatio(s, f)
			}
		} else {
			// 旧的 remix 逻辑：直接从 task data 解析 seconds 和 size（如果存在）
			var taskData map[string]interface{}
			_ = common.Unmarshal(originTask.Data, &taskData)
			secondsStr, _ := taskData["seconds"].(string)
			seconds, _ := strconv.Atoi(secondsStr)
			if seconds <= 0 {
				seconds = 4
			}
			if seconds > relaycommon.MaxTaskDurationSeconds {
				seconds = relaycommon.MaxTaskDurationSeconds
			}
			sizeStr, _ := taskData["size"].(string)
			info.PriceData.AddOtherRatio("seconds", float64(seconds))
			info.PriceData.AddOtherRatio("size", 1)
			if sizeStr == "1792x1024" || sizeStr == "1024x1792" {
				info.PriceData.AddOtherRatio("size", 1.666667)
			}
		}
	}

	return nil
}

func extractRawPrevisPreviousTaskID(raw map[string]any) string {
	if len(raw) == 0 {
		return ""
	}
	if s, ok := raw["previous_task_id"].(string); ok {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return trimmed
		}
	}
	if meta, ok := raw["metadata"].(map[string]any); ok {
		if s, ok := meta["previous_task_id"].(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

// extractRawDraftTaskID pulls a draft task identifier directly from the decoded
// video request body (top-level, metadata, or content[type=draft_task]) so
// ownership verification in ResolveOriginTask can never be bypassed by an
// unrelated field causing ParseSeedanceEffective to fail.
func extractRawDraftTaskID(raw map[string]any) string {
	if len(raw) == 0 {
		return ""
	}
	lookup := func(m map[string]any) string {
		if len(m) == 0 {
			return ""
		}
		for _, key := range []string{"draft_task_id", "draft_id", "videoDraftTaskId", "draftTaskId"} {
			if s, ok := m[key].(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
		return ""
	}
	if id := lookup(raw); id != "" {
		return id
	}
	if meta, ok := raw["metadata"].(map[string]any); ok {
		if id := lookup(meta); id != "" {
			return id
		}
	}
	if items, ok := raw["content"].([]any); ok {
		for _, item := range items {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := obj["type"].(string)
			if !strings.EqualFold(strings.TrimSpace(typ), "draft_task") {
				continue
			}
			if dt, ok := obj["draft_task"].(map[string]any); ok {
				if s, ok := dt["id"].(string); ok {
					if trimmed := strings.TrimSpace(s); trimmed != "" {
						return trimmed
					}
				}
			}
		}
	}
	return ""
}

// RelayTaskSubmit 完成 task 提交的全部流程（每次尝试调用一次）：
// 刷新渠道元数据 → 确定 platform/adaptor → 验证请求 →
// 估算计费(EstimateBilling) → 计算价格 → 预扣费（仅首次）→
// 构建/发送/解析上游请求 → 提交后计费调整(AdjustBillingOnSubmit)。
// 控制器负责 defer Refund 和成功后 Settle。
func RelayTaskSubmit(c *gin.Context, info *relaycommon.RelayInfo) (*TaskSubmitResult, *dto.TaskError) {
	c.Set("video_channel_capacity_exceeded", false)
	if c.Writer != nil && !c.Writer.Written() {
		c.Writer.Header().Del("Retry-After")
	}
	info.InitChannelMeta(c)
	// An "auto" token has already been routed to a concrete group by the
	// distributor. Group-keyed validation and pricing (TokenBox per-second
	// billing) must see that group, not the literal "auto" placeholder;
	// HandleGroupRatio would only resolve it after validation has run.
	if autoGroup := common.GetContextKeyString(c, constant.ContextKeyAutoGroup); autoGroup != "" {
		info.UsingGroup = autoGroup
	}

	if _, deliveryErr := service.VideoDeliveryPreference(c); deliveryErr != nil {
		return nil, service.TaskErrorWrapperLocal(deliveryErr, "invalid_video_delivery", http.StatusBadRequest)
	}
	// 0. 视频请求数量合同（n）：在计费估算/预扣与出网之前判定，
	// 只有 router 标记过的 OpenAI 兼容视频创建入口参与。
	requestedVideoCount, countErr := validateRequestedVideoCount(c)
	if countErr != nil {
		return nil, service.TaskErrorWrapperLocal(countErr, requestedVideoCountErrorCode(countErr), http.StatusBadRequest)
	}
	if admissionErr := videoBatchAdmission(c, requestedVideoCount); admissionErr != nil {
		return nil, service.TaskErrorWrapperLocal(admissionErr, requestedVideoCountErrorCode(admissionErr), http.StatusBadRequest)
	}

	// 1. 确定 platform → 创建适配器 → 验证请求
	platform := constant.TaskPlatform(c.GetString("platform"))
	if platform == "" {
		platform = GetTaskPlatform(c)
	}
	adaptor := GetTaskAdaptor(platform)
	if adaptor == nil {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("invalid api platform: %s", platform), "invalid_api_platform", http.StatusBadRequest)
	}
	adaptor.Init(info)
	if err := validateCatalogVideoRequest(c, info); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return nil, taskErr
	}

	// 2. 确定模型名称
	modelName := info.OriginModelName
	if modelName == "" {
		modelName = service.CoverTaskActionToModelName(platform, info.Action)
	}

	// 2.5 应用渠道的模型映射（与同步任务对齐）
	info.OriginModelName = modelName
	info.UpstreamModelName = modelName
	if err := helper.ModelMappedHelper(c, info, nil); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
	}
	if err := validateCatalogVideoRequest(c, info); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return nil, taskErr
	}

	info.DirectVideoDelivery = service.ShouldUseDirectVideoDelivery(c, info, platform)
	// Managed video and audio both require owned COS delivery before a
	// reservation can be deducted; the guard is shared because both write
	// through the same keyring, store and delivery URL. Opt-in or channel-configured
	// direct upstream URL delivery skips COS output storage.
	if mediaType := c.GetString(service.MediaTaskTypeContextKey); mediaType == "video" || mediaType == "audio" {
		if !info.DirectVideoDelivery && !service.ManagedMediaStorageReady() {
			c.Set(service.VideoSubmissionReleaseClaimKey, true)
			return nil, service.TaskErrorWrapperLocal(errors.New("managed media cloud storage unavailable"), "media_delivery_unavailable", 503)
		}
		if mediaType == "video" {
			if err := validateManagedVideoRoute(info); err != nil {
				return nil, service.TaskErrorWrapperLocal(err, "incompatible_media_route", 400)
			}
		}
	}
	if err := validateSeedanceReferenceURLs(c, info); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_reference_url", http.StatusBadRequest)
	}
	if err := validateInlineVideoReferenceImageDimensions(c, info); err != nil {
		msg := relaycommon.FormatReferenceAssetPrepError(c, info, err)
		return nil, service.TaskErrorWrapperLocal(errors.New(msg), "invalid_reference_media", http.StatusBadRequest)
	}
	// Measure reference audio before creating a receipt or reserving any quota.
	if err := validateSeedanceReferenceAudio(c, info); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_reference_audio", http.StatusBadRequest)
	}

	if err := validateSeedanceReferenceVideos(c, info); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_reference_video", http.StatusBadRequest)
	}
	if measurer, ok := adaptor.(interface {
		ReferenceVideoURLsForReserve(*gin.Context, *relaycommon.RelayInfo) []string
	}); ok {
		measureManagedReferenceVideosForReserve(c, measurer.ReferenceVideoURLsForReserve(c, info))
	}

	// 3. 预生成公开 task ID（仅首次）
	if info.PublicTaskID == "" {
		info.PublicTaskID = model.GenerateTaskID()
	}

	// 4. 价格计算：基础模型价格
	info.OriginModelName = modelName
	priceData, err := helper.ModelPriceHelperPerCall(c, info)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "model_price_error", http.StatusBadRequest)
	}
	info.PriceData = priceData

	// 5. 计费估算：让适配器根据用户请求提供 OtherRatios（时长、分辨率等）
	//    必须在 ModelPriceHelperPerCall 之后调用（它会重建 PriceData）。
	//    ResolveOriginTask 可能已在 remix 路径中预设了 OtherRatios，此处合并。
	if estimatedRatios := adaptor.EstimateBilling(c, info); len(estimatedRatios) > 0 {
		for k, v := range estimatedRatios {
			info.PriceData.AddOtherRatio(k, v)
		}
	}

	// 6. 将 OtherRatios 应用到基础额度
	if info.ChannelSetting.LaoliVideo != nil || ratio_setting.IsTokenBoxVideoRoute(info.UsingGroup, modelName) || !common.StringsContains(constant.TaskPricePatches, modelName) {
		quotaWithRatios := float64(info.PriceData.Quota)
		for _, ra := range info.PriceData.OtherRatios {
			if ra != 1.0 {
				quotaWithRatios *= ra
			}
		}
		info.PriceData.Quota = common.QuotaFromFloat(quotaWithRatios)
	}

	// Reservation estimates must never enter OtherRatios: those are also used
	// when settling the provider's actual token usage.
	if estimator, ok := adaptor.(interface {
		EstimatePreConsumedQuota(*gin.Context, *relaycommon.RelayInfo) (int, error)
	}); ok {
		quota, err := estimator.EstimatePreConsumedQuota(c, info)
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "video_reservation_estimate_failed", http.StatusBadRequest)
		}
		info.PriceData.Quota = quota
	}

	if err := service.AdmitVideoRequestForModel(c, info.ChannelId, requestedVideoCount, info.OriginModelName); err != nil {
		if errors.Is(err, model.ErrExternalVideoConcurrency) {
			return nil, ExternalAPIConcurrencyTaskError(c)
		}
		c.Header("Retry-After", "5")
		if errors.Is(err, model.ErrVideoCapacity) {
			if errors.Is(err, model.ErrVideoChannelCapacity) {
				c.Set("video_channel_capacity_exceeded", true)
			}
			return nil, service.TaskErrorWrapperLocal(err, "video_capacity_exceeded", http.StatusTooManyRequests)
		}
		return nil, service.TaskErrorWrapperLocal(errors.New("video admission unavailable"), "video_admission_unavailable", http.StatusServiceUnavailable)
	}

	// 7. 预扣费（仅首次 — 重试时 info.Billing 已存在，跳过）
	if service.VideoSubmissionFromContext(c) != nil {
		var payload []byte
		if requestedVideoCount > 1 || c.GetBool(service.VideoSubmitDeferKey) {
			var payloadErr *dto.TaskError
			payload, payloadErr = freezeVideoSubmitPayload(c, info, adaptor)
			if payloadErr != nil {
				return nil, payloadErr
			}
		}
		if requestedVideoCount > 1 {
			// A batch accepts every item now and sends later: the receipt must not
			// wait for provider responses, and one item's failure must not decide
			// the fate of its siblings.
			// The count is a BeefAPI contract field, never an upstream parameter.
			payload = normalizeVideoBatchPayload(payload)
			batch, items, err := service.PrepareVideoBatch(c, info, platform, requestedVideoCount, payload)
			if err != nil {
				if errors.Is(err, model.ErrVideoCapacity) {
					c.Header("Retry-After", "5")
					return nil, service.TaskErrorWrapperLocal(err, "video_capacity_exceeded", http.StatusTooManyRequests)
				}
				return nil, service.VideoReservationTaskError(c, info, err, info.PriceData.Quota*requestedVideoCount)
			}
			return &TaskSubmitResult{Batch: batch, BatchItems: items, Platform: platform}, nil
		}
		if c.GetBool(service.VideoSubmitDeferKey) {
			return deferReservedVideoSubmit(c, info, payload, platform)
		}
		if err := service.PrepareVideoTask(c, info, platform); err != nil {
			return nil, service.VideoReservationTaskError(c, info, err, info.PriceData.Quota)
		}
	} else if info.Billing == nil && !info.PriceData.FreeModel {
		info.ForcePreConsume = true
		if apiErr := service.PreConsumeBilling(c, info.PriceData.Quota, info); apiErr != nil {
			return nil, service.TaskErrorFromAPIError(apiErr)
		}
	}

	return SendReservedVideoTask(c, info, adaptor, platform)
}

// freezeVideoSubmitPayload respects ingress and the native protocol ceiling.
// Seedance accepts inline base64 images: a valid body is not necessarily small
// or URL-only. Validate the final serialized body before reserving any money.
func freezeVideoSubmitPayload(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.TaskAdaptor) ([]byte, *dto.TaskError) {
	requestBody, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		return nil, buildRequestBodyTaskError(c, info, err)
	}
	payload, taskErr := readVideoSubmitPayload(c, requestBody, info)
	if taskErr != nil {
		return nil, taskErr
	}
	hosted, hostErr := hostInlineVideoSubmitPayloadMedia(requestContextFromGin(c), payload)
	if hostErr != nil {
		return nil, inlineMediaHostTaskError(hostErr)
	}
	return hosted, nil
}

func buildRequestBodyTaskError(c *gin.Context, info *relaycommon.RelayInfo, err error) *dto.TaskError {
	var refPrep *relaycommon.ReferenceAssetPrepError
	if errors.As(err, &refPrep) {
		msg := relaycommon.FormatReferenceAssetPrepError(c, info, refPrep)
		return service.TaskErrorWrapperLocal(errors.New(msg), "invalid_reference_media", http.StatusBadRequest)
	}
	var storageErr *service.ReferenceStorageError
	if errors.As(err, &storageErr) {
		msg := relaycommon.FormatReferenceAssetPrepError(c, info, storageErr)
		return service.TaskErrorWrapperLocal(errors.New(msg), "reference_media_storage_unavailable", http.StatusBadRequest)
	}
	return service.TaskErrorWrapper(err, "build_request_failed", http.StatusInternalServerError)
}

func videoSubmitPayloadLimit(c *gin.Context, info *relaycommon.RelayInfo) int64 {
	limit := int64(common.RequestBodyLimitMB(c)) << 20
	// Ark's native create protocol documents a 64 MB whole-body maximum,
	// including Base64. The site's larger image-upload ceiling is not a reason
	// to persist arbitrarily large native video requests.
	if info != nil && info.ChannelMeta != nil && info.ChannelType == constant.ChannelTypeDoubaoVideo && limit > 64<<20 {
		limit = 64 << 20
	}
	return limit
}

func readVideoSubmitPayload(c *gin.Context, body io.Reader, info *relaycommon.RelayInfo) ([]byte, *dto.TaskError) {
	limit := videoSubmitPayloadLimit(c, info)
	payload, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "build_request_failed", http.StatusInternalServerError)
	}
	if int64(len(payload)) > limit {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("video request body exceeds the %d MiB request limit; use public media URLs instead of inline base64", limit>>20), "video_request_body_too_large", http.StatusRequestEntityTooLarge)
	}
	return payload, nil
}

// deferReservedVideoSubmit commits the already-validated body, money and task
// identity atomically. Sending runs separately from the client connection.
func deferReservedVideoSubmit(c *gin.Context, info *relaycommon.RelayInfo, payload []byte, platform constant.TaskPlatform) (*TaskSubmitResult, *dto.TaskError) {
	submission := service.VideoSubmissionFromContext(c)
	if submission == nil {
		return nil, service.TaskErrorWrapperLocal(errors.New("video reservation missing"), string(types.ErrorCodeVideoReservationFailed), http.StatusServiceUnavailable)
	}
	contentType := c.Request.Header.Get("Content-Type")
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/json"
	}
	upstreamModel := info.UpstreamModelName
	if strings.TrimSpace(upstreamModel) == "" {
		upstreamModel = info.OriginModelName
	}
	if requestedPriority := extractRequestedSubmitPriority(c.GetHeader(constant.HeaderBeefTVPriority), payload); requestedPriority != "" {
		common.SetContextKey(c, constant.ContextKeySubmitPriority, requestedPriority)
	}
	plan := &model.VideoSubmitPlan{
		SubmissionID:          submission.ID,
		UserID:                submission.UserID,
		TokenID:               submission.TokenID,
		Market:                submission.Market,
		RequestID:             submission.RequestID,
		ChannelID:             info.ChannelId,
		ChannelKeyIndex:       common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex),
		CredentialFingerprint: videoSubmitCredentialFingerprint(info.ApiKey),
		Platform:              string(platform),
		RoutingGroup:          info.UsingGroup,
		ModelName:             info.OriginModelName,
		UpstreamModelName:     upstreamModel,
		OriginTaskID:          info.OriginTaskID,
		RequestMethod:         c.Request.Method,
		RequestPath:           c.Request.URL.Path,
		IsModelMapped:         info.IsModelMapped,
		ContentType:           contentType,
		Payload:               payload,
	}
	if err := service.PrepareVideoTaskWithPlan(c, info, platform, plan); err != nil {
		return nil, service.VideoReservationTaskError(c, info, err, info.PriceData.Quota)
	}
	task := service.ReservedVideoTask(c)
	return &TaskSubmitResult{
		Deferred:       true,
		ReservedTaskID: task.ID,
		Platform:       platform,
		Quota:          info.PriceData.Quota,
		ModelName:      info.OriginModelName,
	}, nil
}

// SendReservedVideoTask performs the provider call for one already-reserved task
// and returns what the provider accepted. Validation, pricing and reservation
// happened before; this is the only part that touches the provider, so the
// synchronous path and the deferred batch sender behave identically. The caller
// must have set the reserved task on the context (service.SetReservedVideoTask)
// so the dispatch marker and the acceptance update target that task.
func SendReservedVideoTask(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.TaskAdaptor, platform constant.TaskPlatform) (*TaskSubmitResult, *dto.TaskError) {
	// 8. 构建请求体
	requestBody, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		return nil, buildRequestBodyTaskError(c, info, err)
	}
	if videoInlineStorageReady() && requestBody != nil {
		payload, taskErr := readVideoSubmitPayload(c, requestBody, info)
		if taskErr != nil {
			return nil, taskErr
		}
		hosted, hostErr := hostInlineVideoSubmitPayloadMedia(requestContextFromGin(c), payload)
		if hostErr != nil {
			return nil, inlineMediaHostTaskError(hostErr)
		}
		requestBody = bytes.NewReader(hosted)
	}
	return SendReservedVideoTaskBody(c, info, adaptor, platform, requestBody)
}

// videoProviderErrorContext resolves the configured reference limits for the model
// this submission used. The public ID owns the row; a channel-mapped submission
// falls back to the upstream name. An unknown model yields a zero context, which
// keeps a provider rejection verbatim rather than quoting a guessed limit.
func videoProviderErrorContext(info *relaycommon.RelayInfo) service.VideoProviderErrorContext {
	if info == nil {
		return service.VideoProviderErrorContext{}
	}
	origin, upstream, _ := relaycommon.RequestVideoCatalogIdentity(info)
	if context := service.VideoProviderErrorContextFor(origin); context != (service.VideoProviderErrorContext{}) {
		return context
	}
	if upstream != "" && upstream != origin {
		return service.VideoProviderErrorContextFor(upstream)
	}
	return service.VideoProviderErrorContext{}
}

// SendReservedVideoTaskBody sends an already-built body for one reserved task.
// A batch reuses the payload it froze at acceptance instead of rebuilding it from
// a request that no longer exists.
func SendReservedVideoTaskBody(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.TaskAdaptor, platform constant.TaskPlatform, requestBody io.Reader) (*TaskSubmitResult, *dto.TaskError) {
	// Reset per-attempt rejection state so a 4xx/429 on an earlier attempt can
	// never leak into an ambiguous failure on a later attempt.
	c.Set("video_submission_rejected", false)
	// 9. 发送请求
	if err := service.MarkVideoDispatch(c, info); err != nil {
		return nil, service.TaskErrorWrapperLocal(errors.New("video dispatch unavailable"), "video_dispatch_unavailable", 503)
	}
	if info != nil && common.GetContextKeyString(c, constant.ContextKeySubmitPriority) == "" {
		requested := extractRequestedSubmitPriority(c.GetHeader(constant.HeaderBeefTVPriority), nil)
		prio := ClassifyVideoSubmitPriority(info.TokenId, info.OriginModelName, info.UpstreamModelName, requested)
		common.SetContextKey(c, constant.ContextKeySubmitPriority, prio)
	}
	return sendDispatchedVideoTaskBody(c, info, adaptor, platform, requestBody)
}

func sendDispatchedVideoTaskBody(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.TaskAdaptor, platform constant.TaskPlatform, requestBody io.Reader) (*TaskSubmitResult, *dto.TaskError) {
	c.Set("video_submission_rejected", false)
	isSelfHostedManagedAudio := platform == constant.TaskPlatformManagedAudio && info != nil && info.ChannelMeta != nil && info.ChannelType == constant.ChannelTypeOpenAI && service.ResolveSelfHostedUtilityOpenAIModel(info.OriginModelName, info.UpstreamModelName) != ""
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		var preSend *service.VideoSubmitPreSendError
		if errors.As(err, &preSend) {
			c.Set("video_submission_rejected", true)
		} else if isSelfHostedManagedAudio {
			// Self-hosted utility speech is a synchronous in-house GPU endpoint with
			// no asynchronous callback or third-party vendor charge on timeout.
			c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(err.Error()))
			c.Set("video_submission_rejected", true)
			if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "deadline exceeded") {
				return nil, service.TaskErrorWrapper(errors.New("语音合成推理超时，本次未扣费，请缩短文本或稍后重试"), "audio_provider_timeout", http.StatusGatewayTimeout)
			}
			return nil, service.TaskErrorWrapper(errors.New("语音服务暂时连接失败，本次未扣费，请稍后重试"), "audio_provider_error", http.StatusBadGateway)
		}
		return nil, service.TaskErrorWrapper(err, "do_request_failed", http.StatusInternalServerError)
	}
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	isTokenHubMagi := ratio_setting.IsTokenHubMagiRoute(info.ChannelType, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName)
	isTokenHubPrevis := ratio_setting.IsTokenHubPrevisRoute(info.ChannelType, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName)
	isTokenHub3D := platform == constant.TaskPlatformTokenHub3D
	isArkSeed3D := platform == constant.TaskPlatformArkSeed3D
	if resp != nil && resp.StatusCode != http.StatusOK &&
		info.ChannelType != constant.ChannelTypeKlingV4 &&
		!(info.ChannelType == constant.ChannelTypeSora && info.ChannelSetting.LaoliVideo != nil && resp.StatusCode == http.StatusAccepted) &&
		!(platform == constant.TaskPlatformFalUpscale && resp.StatusCode == http.StatusAccepted) &&
		!((info.ChannelType == constant.ChannelTypeHiggsfield || info.ChannelType == constant.ChannelTypeSandAI || isTokenHubMagi || isTokenHubPrevis || isTokenHub3D || isArkSeed3D) && (resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusAccepted)) {
		if service.IsDefiniteVideoCreateRejection(resp.StatusCode) {
			c.Set("video_submission_rejected", true)
		}
		responseBody, responseReadErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(responseBody)))
		c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		if resp.StatusCode == http.StatusTooManyRequests {
			c.Set("video_provider_retry_after", resp.Header.Get("Retry-After"))
		}
		if service.VideoProviderExplicitlyUnavailable(info.ChannelBaseUrl, resp.StatusCode, responseBody) ||
			(platform == constant.TaskPlatformManagedAudio && service.ManagedAudioExplicitlyRejected(resp.StatusCode, responseBody)) ||
			(platform == constant.TaskPlatformArkSeedAudio && responseReadErr == nil && len(responseBody) <= 1<<20 && service.ArkSeedAudioExplicitlyRejected(resp.StatusCode, responseBody)) ||
			isSelfHostedManagedAudio {
			c.Set("video_submission_rejected", true)
		}
		if platform == constant.TaskPlatformArkSeedAudio {
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusPaymentRequired || resp.StatusCode == http.StatusForbidden || resp.StatusCode >= http.StatusInternalServerError {
				return nil, service.TaskErrorWrapper(fmt.Errorf("status_code=%d, %s", resp.StatusCode, strings.TrimSpace(string(responseBody))), "seed_audio_upstream_error", resp.StatusCode)
			}
			return nil, service.TaskErrorWrapperLocal(errors.New(service.DescribeArkSeedAudioError(resp.StatusCode, responseBody)), "seed_audio_rejected", resp.StatusCode)
		}
		if responseReadErr == nil && len(responseBody) <= 1<<20 && info.ChannelType == constant.ChannelTypeDoubaoVideo {
			if code := service.SeedanceBalanceRejectionForResponse(info.ChannelBaseUrl, resp.StatusCode, responseBody); code != "" {
				return nil, service.TaskErrorWrapper(fmt.Errorf("%s", string(responseBody)), code, resp.StatusCode)
			}
		}
		if (resp.StatusCode == 400 || resp.StatusCode == 403 || resp.StatusCode == 422) && info.ChannelType == constant.ChannelTypeDoubaoVideo {
			if code := service.SeedanceFaceRestrictionCode(responseBody); code != "" {
				message := string(responseBody)
				if translatedMsg, translated := service.VideoProviderErrorMessage(c, responseBody, videoProviderErrorContext(info)); translated {
					message = translatedMsg
				}
				return nil, service.TaskErrorWrapper(fmt.Errorf("%s", message), code, resp.StatusCode)
			}
		}
		if isVideoReferenceAttributionPlatform(platform) &&
			(resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) &&
			responseReadErr == nil && len(responseBody) <= 1<<20 {
			if message, attributed := attributeVideoReferenceImageDimensionRejection(c, info, responseBody); attributed {
				return nil, service.TaskErrorWrapper(errors.New(message), "invalid_reference_media", resp.StatusCode)
			}
		}
		// A recognised provider constraint becomes one actionable sentence that quotes
		// the model's configured ceiling. An unrecognised body is returned verbatim,
		// so the original still reaches the client instead of being paraphrased into
		// something wrong.
		if message, translated := service.VideoProviderErrorMessage(c, responseBody, videoProviderErrorContext(info)); translated {
			// The caller gets one actionable sentence; the provider's own body stays
			// with the task record so an operator can still read the original.
			return nil, service.TaskErrorWrapper(fmt.Errorf("%s", message), "video_provider_constraint", resp.StatusCode)
		}
		if info.WalletMarket == model.WalletMarketEnterprise && relaycommon.WandVideoVersion(info.OriginModelName, info.UpstreamModelName) != "" {
			return nil, service.TaskErrorWrapper(errors.New("Video request could not be completed. Contact support with the task ID."), "video_provider_error", resp.StatusCode)
		}
		if isArkSeed3D {
			var parsed struct {
				Error *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			_ = common.Unmarshal(responseBody, &parsed)
			msg := ""
			if parsed.Error != nil {
				msg = strings.TrimSpace(common.MaskSensitiveInfo(relaycommon.StripUpstreamRequestID(parsed.Error.Message)))
			}
			callerStatus := resp.StatusCode
			code := "seed3d_rejected"
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode >= http.StatusInternalServerError {
				code = "seed3d_upstream_error"
				if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
					callerStatus = http.StatusBadGateway
				}
				if msg == "" {
					msg = "Seed3D 3.0 upstream service is temporarily unavailable."
				}
			} else if msg == "" {
				msg = "Invalid Doubao Seed3D 3.0 generation parameters."
			}
			return nil, service.TaskErrorWrapper(errors.New(msg), code, callerStatus)
		}
		if isTokenHubMagi || isTokenHubPrevis || isTokenHub3D {
			modality := "magi"
			if isTokenHub3D {
				modality = "3d"
			} else if isTokenHubPrevis {
				modality = "previs"
			}
			msg, code, status, _ := tasktokenhub.SanitizeTokenHubSubmitError(modality, resp.StatusCode, responseBody)
			return nil, service.TaskErrorWrapper(errors.New(msg), code, status)
		}
		if isSelfHostedManagedAudio {
			msg := sanitizeSelfHostedManagedAudioError(resp.StatusCode, responseBody)
			code := "invalid_audio_parameters"
			callerStatus := resp.StatusCode
			if resp.StatusCode == http.StatusTooManyRequests {
				code = "audio_rate_limited"
				if retryAfter := strings.TrimSpace(resp.Header.Get("Retry-After")); retryAfter != "" {
					c.Set("video_provider_retry_after", retryAfter)
				}
			} else if resp.StatusCode >= 500 || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				code = "audio_provider_error"
				if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
					callerStatus = http.StatusBadGateway
				}
			}
			return nil, service.TaskErrorWrapper(errors.New(msg), code, callerStatus)
		}
		if platform == constant.TaskPlatformManagedAudio {
			msg, code, status := tencentchannel.SanitizeManagedAudioSubmitError(resp.StatusCode, responseBody)
			return nil, service.TaskErrorWrapper(errors.New(msg), code, status)
		}
		return nil, service.TaskErrorWrapper(fmt.Errorf("%s", string(responseBody)), "fail_to_fetch_task", resp.StatusCode)
	}

	// 10. 返回 OtherRatios 给下游（header 必须在 DoResponse 写 body 之前设置）
	otherRatios := info.PriceData.OtherRatios
	if otherRatios == nil {
		otherRatios = map[string]float64{}
	}
	ratiosJSON, _ := common.Marshal(otherRatios)
	c.Header("X-New-Api-Other-Ratios", string(ratiosJSON))
	service.SetCompatVideoDeliveryHeader(c, info.DirectVideoDelivery)

	// 11. 解析响应
	upstreamTaskID, taskData, taskErr := adaptor.DoResponse(c, resp, info)
	if taskErr != nil {
		if c.Writer != nil && !c.Writer.Written() {
			c.Writer.Header().Del(service.DirectVideoDeliveryHeader)
		}
		return nil, taskErr
	}

	// 11. 提交后计费调整：让适配器根据上游实际返回调整 OtherRatios
	finalQuota := info.PriceData.Quota
	if adjustedRatios := adaptor.AdjustBillingOnSubmit(info, taskData); len(adjustedRatios) > 0 {
		// 基于调整后的 ratios 重新计算 quota
		if adjustedQuota, ok := recalcQuotaFromRatios(info, adjustedRatios); ok {
			finalQuota = adjustedQuota
			info.PriceData.OtherRatios = adjustedRatios
			info.PriceData.Quota = finalQuota
		}
	}

	deliveryPref, deliveryPrefErr := service.VideoDeliveryPreference(c)
	videoDeliveryManaged := deliveryPrefErr == nil && deliveryPref == service.VideoDeliveryPreferenceManaged
	directByChannel := info.DirectVideoDelivery &&
		!(deliveryPrefErr == nil && deliveryPref == service.VideoDeliveryPreferenceDirect && service.IsDirectVideoDeliveryRoute(info))
	return &TaskSubmitResult{
		UpstreamTaskID:               upstreamTaskID,
		TaskData:                     taskData,
		Platform:                     platform,
		Quota:                        finalQuota,
		ResultObjectKey:              info.ManagedVideoObjectKey,
		ExternalVideoOutput:          info.ExternalVideoOutput,
		DirectVideoDelivery:          info.DirectVideoDelivery,
		DirectVideoDeliveryByChannel: directByChannel,
		VideoDeliveryManaged:         videoDeliveryManaged,
		ExecPool:                     relaycommon.NormalizeSelfHostedExecPool(common.GetContextKeyString(c, constant.ContextKeyExecPool)),
	}, nil
}

// recalcQuotaFromRatios 根据 adjustedRatios 重新计算 quota。
// 公式: baseQuota × ∏(ratio) — 其中 baseQuota 是不含 OtherRatios 的基础额度。
func recalcQuotaFromRatios(info *relaycommon.RelayInfo, ratios map[string]float64) (int, bool) {
	// 从 PriceData 获取不含 OtherRatios 的基础价格
	baseQuota := float64(info.PriceData.Quota)
	// 先除掉原有的 OtherRatios 恢复基础额度
	for _, ra := range info.PriceData.OtherRatios {
		if ra != 1.0 && ra > 0 {
			baseQuota /= ra
		}
	}
	// 应用新的 ratios
	result := float64(baseQuota)
	for _, ra := range ratios {
		if !(ra > 0) || math.IsInf(ra, 0) {
			return 0, false
		}
		if ra != 1.0 {
			result *= ra
		}
	}
	return common.QuotaFromFloat(result), true
}

var fetchRespBuilders = map[int]func(c *gin.Context) (respBody []byte, taskResp *dto.TaskError){
	relayconstant.RelayModeSunoFetchByID:  sunoFetchByIDRespBodyBuilder,
	relayconstant.RelayModeSunoFetch:      sunoFetchRespBodyBuilder,
	relayconstant.RelayModeVideoFetchByID: videoFetchByIDRespBodyBuilder,
}

func RelayTaskFetch(c *gin.Context, relayMode int) (taskResp *dto.TaskError) {
	respBuilder, ok := fetchRespBuilders[relayMode]
	if !ok {
		taskResp = service.TaskErrorWrapperLocal(errors.New("invalid_relay_mode"), "invalid_relay_mode", http.StatusBadRequest)
	}

	respBody, taskErr := respBuilder(c)
	if taskErr != nil {
		return taskErr
	}
	if len(respBody) == 0 {
		respBody = []byte("{\"code\":\"success\",\"data\":null}")
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	_, err := io.Copy(c.Writer, bytes.NewBuffer(respBody))
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
		return
	}
	return
}

func sunoFetchRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	userId := c.GetInt("id")
	var condition = struct {
		IDs    []any  `json:"ids"`
		Action string `json:"action"`
	}{}
	err := c.BindJSON(&condition)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "invalid_request", http.StatusBadRequest)
		return
	}
	var tasks []any
	if len(condition.IDs) > 0 {
		taskModels, err := model.GetByTaskIds(userId, condition.IDs)
		if err != nil {
			taskResp = service.TaskErrorWrapper(err, "get_tasks_failed", http.StatusInternalServerError)
			return
		}
		model.HydrateOriginalReservedQuota(taskModels)
		for _, task := range taskModels {
			if !model.TaskMatchesEnterpriseBoundary(task, service.ResolveSiteContext(c.Request.Host).Market) {
				continue
			}
			tasks = append(tasks, taskModel2DtoForSite(c, task))
		}
	} else {
		tasks = make([]any, 0)
	}
	respBody, err = common.Marshal(dto.TaskResponse[[]any]{
		Code: "success",
		Data: tasks,
	})
	return
}

func sunoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskId := c.Param("id")
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskId)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist || !model.TaskMatchesEnterpriseBoundary(originTask, service.ResolveSiteContext(c.Request.Host).Market) {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	model.HydrateOriginalReservedQuota([]*model.Task{originTask})
	respBody, err = common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: taskModel2DtoForSite(c, originTask),
	})
	return
}

func videoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskId := c.Param("task_id")
	if taskId == "" {
		taskId = c.GetString("task_id")
	}
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskId)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist || !model.TaskMatchesEnterpriseBoundary(originTask, service.ResolveSiteContext(c.Request.Host).Market) {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}
	if service.DenySeedanceVideoAccessForCaller(originTask, service.MediaTaskCallerFromContext(c)) {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusNotFound)
		return
	}
	service.EnsureOfficialVideoTaskID(c.Request.Context(), originTask)
	if originTask.Status == model.TaskStatusSuccess && !originTask.ResultHidden() && !originTask.PrivateData.ExternalVideoOutput && !originTask.PrivateData.DirectVideoDelivery {
		if err := model.EnsureVideoDelivery(model.DB.WithContext(c.Request.Context()), originTask); err != nil {
			logger.LogWarn(c.Request.Context(), "Original video backup could not be queued")
		}
	}
	if originTask.PrivateData.DirectVideoDelivery && strings.TrimSpace(originTask.PrivateData.ResultObjectKey) == "" {
		c.Header(service.DirectVideoDeliveryHeader, service.VideoDeliveryPreferenceDirect)
	}

	isOpenAIVideoAPI := strings.HasPrefix(c.Request.RequestURI, "/v1/videos/")
	if service.VideoPollingEnabled() && ((originTask.Status != model.TaskStatusSuccess && originTask.Status != model.TaskStatusFailure) ||
		originTask.PrivateData.VideoDeliveryState == "pending" ||
		(originTask.Status == model.TaskStatusSuccess && originTask.PrivateData.DirectVideoDelivery && originTask.PrivateData.BillingState != "" && originTask.PrivateData.BillingState != model.TaskBillingSettled)) {
		c.Header("Retry-After", strconv.Itoa(service.VideoPollSuggestedInterval()))
		c.Header("Cache-Control", "no-store")
	}

	// Gemini/Vertex 支持实时查询：用户 fetch 时直接从上游拉取最新状态
	if realtimeResp := tryRealtimeFetch(c.Request.Context(), originTask, isOpenAIVideoAPI); len(realtimeResp) > 0 {
		respBody = realtimeResp
		return
	}

	// OpenAI Video API 格式: 走各 adaptor 的 ConvertToOpenAIVideo
	if isOpenAIVideoAPI {
		adaptor := GetTaskAdaptor(originTask.Platform)
		if adaptor == nil {
			taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("invalid channel id: %d", originTask.ChannelId), "invalid_channel_id", http.StatusBadRequest)
			return
		}
		if converter, ok := adaptor.(channel.OpenAIVideoConverter); ok {
			openAIVideoData, err := converter.ConvertToOpenAIVideo(originTask)
			if err == nil && originTask.Properties.VideoProvider == "laoli" && originTask.Status == model.TaskStatusSuccess && !originTask.ResultHidden() {
				// Desktop clients fetch metadata.url directly. Use the recognized
				// site origin so enterprise credentials stay on their own host;
				// never expose an upstream URL or trust forwarded host headers.
				site := service.ResolveSiteContext(c.Request.Host)
				contentURL := strings.TrimRight(site.APIBase, "/") + "/videos/" + url.PathEscape(originTask.TaskID) + "/content"
				openAIVideoData, err = sjson.SetBytes(openAIVideoData, "metadata.url", contentURL)
			}
			if err == nil {
				openAIVideoData, err = service.ApplyVideoDeliveryResponse(openAIVideoData, originTask, service.ResolveSiteContext(c.Request.Host).APIBase)
			}
			if err != nil {
				taskResp = service.TaskErrorWrapper(err, "convert_to_openai_video_failed", http.StatusInternalServerError)
				return
			}
			respBody = openAIVideoData
			return
		}
		taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("not_implemented:%s", originTask.Platform), "not_implemented", http.StatusNotImplemented)
		return
	}

	// 通用 TaskDto 格式
	model.HydrateOriginalReservedQuota([]*model.Task{originTask})
	respBody, err = common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: taskModel2DtoForSite(c, originTask),
	})
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
	}
	return
}

// tryRealtimeFetch 尝试从上游实时拉取 Gemini/Vertex 任务状态。
// 仅当渠道类型为 Gemini 或 Vertex 时触发；其他渠道或出错时返回 nil。
// 当非 OpenAI Video API 时，还会构建自定义格式的响应体。
func tryRealtimeFetch(ctx context.Context, task *model.Task, isOpenAIVideoAPI bool) []byte {
	if task.Status == model.TaskStatusSubmitting || task.Status == model.TaskStatusReconciling {
		return realtimeTaskResponse(task, isOpenAIVideoAPI)
	}
	if task == nil {
		return nil
	}
	previous := *task
	channelModel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		return nil
	}
	if channelModel.Type != constant.ChannelTypeVertexAi && channelModel.Type != constant.ChannelTypeGemini &&
		channelModel.Type != constant.ChannelTypeGrokBuild {
		return nil
	}
	// Terminal rows are durable facts. Preserve this route's response shape
	// without reopening completed tasks or querying the upstream again.
	if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
		return realtimeTaskResponse(task, isOpenAIVideoAPI)
	}

	if service.VideoPollingEnabled() {
		return nil
	}
	baseURL := constant.ChannelBaseURLs[channelModel.Type]
	if channelModel.GetBaseURL() != "" {
		baseURL = channelModel.GetBaseURL()
	}
	proxy := channelModel.GetSetting().Proxy
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(channelModel.Type)))
	if adaptor == nil {
		return nil
	}

	resp, err := adaptor.FetchTask(baseURL, channelModel.Key, map[string]any{
		"task_id":      task.GetUpstreamTaskID(),
		"action":       task.Action,
		"channel_id":   task.ChannelId,
		"model":        task.Properties.UpstreamModelName,
		"origin_model": task.Properties.OriginModelName,
		// Lets the adaptor apply TokenBox-only status quirks without guessing from model names.
		"tokenbox_video": ratio_setting.IsTokenBoxVideoRoute(task.Group, task.Properties.OriginModelName),
		"laoli_video":    task.Properties.VideoProvider == "laoli",
	}, proxy)
	if err != nil || resp == nil {
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}

	ti, err := adaptor.ParseTaskResult(body)
	if err != nil || ti == nil {
		return nil
	}
	if err := service.FinalizeManagedVideoTask(ctx, task, ti); err != nil {
		return nil
	}

	snap := task.Snapshot()

	// 将上游最新状态更新到 task
	task.Data = service.PolledTaskData(service.RedactVideoResponseBody(body), ti)
	if ti.Status != "" {
		task.Status = model.TaskStatus(ti.Status)
	}
	if ti.Progress != "" {
		task.Progress = ti.Progress
	}
	if task.Status == model.TaskStatusFailure {
		task.FailReason = ti.Reason
	}
	if strings.HasPrefix(ti.Url, "data:") {
		// data: URI — kept in Data, not ResultURL
	} else if task.PrivateData.ExternalVideoOutput {
		task.PrivateData.ResultURL = ""
	} else if ti.Url != "" {
		task.PrivateData.ResultURL = ti.Url
	} else if task.Status == model.TaskStatusSuccess {
		// No URL from adaptor — construct proxy URL using public task ID
		task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
	}

	if execPool := relaycommon.NormalizeSelfHostedExecPool(ti.ExecPool); execPool != "" {
		task.PrivateData.ExecPool = execPool
	}
	var won bool
	if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
		task.Progress = "100%"
		task.FinishTime = common.GetTimestamp()
		won, err = service.FinalizePolledTaskBilling(ctx, adaptor, task, snap.Status, ti)
	} else if !snap.Equal(task.Snapshot()) {
		won, err = task.UpdateWithStatus(snap.Status)
	} else {
		won = true
	}
	if err != nil || !won {
		*task = previous
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("realtime task %s finalization failed: %v", task.TaskID, err))
		} else if current, exists, loadErr := model.GetByTaskId(task.UserId, task.TaskID); loadErr == nil && exists {
			*task = *current
		}
		// Never expose an upstream terminal whose funds failed to commit.
		return realtimeTaskResponse(task, isOpenAIVideoAPI)
	}
	return realtimeTaskResponse(task, isOpenAIVideoAPI)
}

func realtimeTaskResponse(task *model.Task, isOpenAIVideoAPI bool) []byte {
	// OpenAI Video API 由调用者的 ConvertToOpenAIVideo 分支处理
	if isOpenAIVideoAPI {
		return nil
	}

	// 非 OpenAI Video API: 构建自定义格式响应
	format := detectVideoFormat(task.Data)
	out := map[string]any{
		"error":    nil,
		"format":   format,
		"metadata": nil,
		"status":   mapTaskStatusToSimple(task.Status),
		"task_id":  task.TaskID,
		"url":      task.GetResultURL(),
	}
	respBody, _ := common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: out,
	})
	return respBody
}

// detectVideoFormat 从 Gemini/Vertex 原始响应中探测视频格式
func detectVideoFormat(rawBody []byte) string {
	var raw map[string]any
	if err := common.Unmarshal(rawBody, &raw); err != nil {
		return "mp4"
	}
	respObj, ok := raw["response"].(map[string]any)
	if !ok {
		return "mp4"
	}
	vids, ok := respObj["videos"].([]any)
	if !ok || len(vids) == 0 {
		return "mp4"
	}
	v0, ok := vids[0].(map[string]any)
	if !ok {
		return "mp4"
	}
	mt, ok := v0["mimeType"].(string)
	if !ok || mt == "" || strings.Contains(mt, "mp4") {
		return "mp4"
	}
	return mt
}

// mapTaskStatusToSimple 将内部 TaskStatus 映射为简化状态字符串
func mapTaskStatusToSimple(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failed"
	case model.TaskStatusQueued, model.TaskStatusSubmitted:
		return "queued"
	default:
		return "processing"
	}
}

func taskModel2DtoForSite(c *gin.Context, task *model.Task) *dto.TaskDto {
	row := TaskModel2Dto(task)
	row.FailReason = service.TaskFailReasonForSite(c, row.FailReason, task.ChannelId)
	return row
}

func TaskModel2Dto(task *model.Task) *dto.TaskDto {
	properties := task.Properties
	data := service.PublicVideoTaskData(task.Data, task)
	officialTaskID := model.OfficialVideoTaskID(task)
	if task.PrivateData.WalletMarket == model.WalletMarketEnterprise {
		properties.UpstreamModelName = ""
		properties.VideoProvider = ""
		officialTaskID = ""
		if model.IsVideoTaskPlatform(task.Platform) {
			// Video clients use the public receipt and result_url. Raw provider
			// responses can identify the mapped model and belong in operator views.
			data = nil
		}
	}
	secondBilling := model.PublicTaskVideoSecondBilling(task)
	usage := model.TaskUsageDisplayOf(task)
	publicPlatform := model.PublicTaskPlatform(task.Platform)
	if task.Platform == constant.TaskPlatformArkSeedAudio && task.Action == "video_translation" {
		publicPlatform = "video"
	}
	status := string(task.Status)
	progress := task.Progress
	finishTime := task.FinishTime
	failReason := task.PublicFailReason()
	resultURL := task.GetResultURL()
	if directURL, directState := service.ResolveDirectVideoDelivery(task); directState != service.DirectVideoStateNone {
		switch directState {
		case service.DirectVideoStateHidden:
			resultURL = ""
			data = nil
		case service.DirectVideoStatePending:
			status = string(model.TaskStatusInProgress)
			resultURL = ""
			data = nil
		case service.DirectVideoStateReady:
			resultURL = directURL
		case service.DirectVideoStateInvalid:
			status = string(model.TaskStatusFailure)
			resultURL = ""
			data = nil
			failReason = "The direct media result URL is invalid and cannot be delivered."
		}
	} else if task.Status == model.TaskStatusSuccess &&
		model.IsVideoTaskPlatform(task.Platform) &&
		!task.ResultHidden() &&
		!task.PrivateData.ExternalVideoOutput &&
		!task.PrivateData.DirectVideoDelivery &&
		strings.TrimSpace(task.PrivateData.ResultObjectKey) == "" {
		switch task.PrivateData.VideoDeliveryState {
		case "pending":
			status = string(model.TaskStatusInProgress)
			resultURL = ""
			data = nil
			finishTime = 0
			failReason = ""
			if trimmed := strings.TrimSpace(progress); trimmed == "100%" || trimmed == "100" {
				progress = "99%"
			}
		case "failed":
			status = string(model.TaskStatusFailure)
			resultURL = ""
			data = nil
			failReason = "Video generated but could not be saved; retain the original task"
		}
	}
	return &dto.TaskDto{
		VideoSecondBilling: secondBilling,
		Market:             task.PrivateData.WalletMarket,
		ID:                 task.ID,
		CreatedAt:          task.CreatedAt,
		UpdatedAt:          task.UpdatedAt,
		TaskID:             task.TaskID,
		OfficialTaskID:     officialTaskID,
		ModelName:          task.Properties.OriginModelName,
		Platform:           publicPlatform,
		UserId:             task.UserId,
		Group:              task.Group,
		ChannelId:          task.ChannelId,
		Quota:              task.Quota,
		ReservedQuota:      usage.ReservedQuota,
		ChargedQuota:       usage.ChargedQuota,
		AdjustmentQuota:    usage.AdjustmentQuota,
		UsageState:         usage.State,
		ReconcileDeadline:  model.VideoTaskReconcileDeadline(task),
		Action:             model.PublicTaskAction(task),
		Status:             status,
		FailReason:         failReason,
		ResultURL:          resultURL,
		SubmitTime:         task.SubmitTime,
		StartTime:          task.StartTime,
		FinishTime:         finishTime,
		Progress:           progress,
		Properties:         properties,
		Username:           task.Username,
		Data:               data,
	}
}

// TaskModel2AdminDto retains supplier evidence for an authenticated operator.
// API-key and customer endpoints must use TaskModel2Dto instead.
func TaskModel2AdminDto(task *model.Task) *dto.TaskDto {
	row := TaskModel2Dto(task)
	row.Platform = string(task.Platform)
	row.Properties = task.Properties
	row.OfficialTaskID = model.AdminUpstreamTaskID(task)
	row.Data = service.PublicVideoTaskData(task.Data, task)
	if bc := task.PrivateData.BillingContext; bc != nil && len(bc.VideoSecondBilling) > 0 {
		row.VideoSecondBilling = bc.VideoSecondBilling
	}
	return row
}

var selfHostedBareIPv4Pattern = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)

func sanitizeSelfHostedManagedAudioError(statusCode int, raw []byte) string {
	if statusCode >= 500 || statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return relaycommon.ManagedAudioInternalTaskPublicMessage
	}
	if statusCode == http.StatusTooManyRequests {
		return "当前音频生成通道繁忙，本次未扣费，请稍后重试"
	}
	var detail string
	var objErr struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if common.Unmarshal(raw, &objErr) == nil {
		detail = strings.TrimSpace(objErr.Error.Message)
		if detail == "" {
			detail = strings.TrimSpace(objErr.Message)
		}
	}
	if detail == "" {
		var strErr struct {
			Error string `json:"error"`
		}
		if common.Unmarshal(raw, &strErr) == nil {
			detail = strings.TrimSpace(strErr.Error)
		}
	}
	if detail == "" {
		return "音频服务拒绝了这次请求，请调整参数或内容后重试"
	}
	lower := strings.ToLower(detail)
	if strings.Contains(lower, "traceback") || strings.Contains(lower, "authorization") || strings.Contains(lower, "bearer ") || strings.Contains(lower, "sk-") || strings.Contains(lower, "secret") || strings.Contains(lower, "token=") || strings.Contains(lower, "api_key") || strings.Contains(lower, "apikey") || strings.Contains(lower, "password") {
		return "音频服务拒绝了这次请求，请调整参数或内容后重试"
	}
	// Scrub IP:port BEFORE common.MaskSensitiveInfo so port numbers are not left behind.
	detail = strings.TrimSpace(selfHostedBareIPv4Pattern.ReplaceAllString(detail, "[redacted]"))
	detail = strings.TrimSpace(common.MaskSensitiveInfo(detail))
	if runes := []rune(detail); len(runes) > 200 {
		detail = string(runes[:200]) + "…"
	}
	normalized, _ := relaycommon.NormalizeTaskPublicError(detail, "")
	if strings.TrimSpace(normalized) == "" {
		return "音频服务拒绝了这次请求，请调整参数或内容后重试"
	}
	return normalized
}

// ExternalAPIConcurrencyTaskError builds the 429 TaskError returned when an
// async video/task submission hits the caller's external API concurrency limit.
// Keeping this in one helper ensures headers, claim-release flag, and
// UserFacing stay aligned across production and regression tests.
func ExternalAPIConcurrencyTaskError(c *gin.Context) *dto.TaskError {
	c.Header("Retry-After", "5")
	c.Header("X-BeefAPI-Limit-Scope", "external-api-concurrency")
	c.Header("x-should-retry", "true")
	c.Set(service.VideoSubmissionReleaseClaimKey, true)
	limitErr := service.TaskErrorWrapperLocal(
		errors.New(service.ExternalAPIConcurrencyLimitMessage(c)),
		"external_api_concurrency_limit_reached",
		http.StatusTooManyRequests,
	)
	limitErr.UserFacing = true
	return limitErr
}
