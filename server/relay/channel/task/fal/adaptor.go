package fal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const taskActionVideoEdit = "video_edit"

type TaskAdaptor struct {
	taskcommon.BaseBilling
	baseURL, apiKey string
	plan            *submitPlan
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.baseURL, a.apiKey = strings.TrimRight(info.ChannelBaseUrl, "/"), info.ApiKey
}
func (a *TaskAdaptor) GetModelList() []string {
	models := []string{Model, ratio_setting.FalH3MaxModel, ratio_setting.FalH3BaseModel, ratio_setting.FalH3BeefTVModel, ratio_setting.VideoDepthSmallBeefTV}
	return append(models, ratio_setting.FalH3StyleModels()...)
}
func (a *TaskAdaptor) GetChannelName() string { return "fal.ai" }
func isOfficialFalHost(rawBase string) bool {
	return ratio_setting.IsOfficialFalHost(rawBase)
}

func normalizeFalQueuePosition(base string, raw *int) *int {
	if raw == nil {
		return nil
	}
	if isOfficialFalHost(base) {
		if *raw < 0 {
			return nil
		}
		pos := *raw + 1
		return &pos
	}
	if *raw <= 0 {
		return nil
	}
	pos := *raw
	return &pos
}

func validateFalH3ChannelBaseURL(originModel, upstreamModel, rawBase string) error {
	if (originModel == ratio_setting.FalH3BeefTVModel || upstreamModel == ratio_setting.FalH3BeefTVModel) && isOfficialFalHost(rawBase) {
		return fmt.Errorf("minimax-h3-beeftv cannot route to official fal.ai")
	}
	if ratio_setting.IsSelfHostedVideoDepthModel(originModel) || ratio_setting.IsSelfHostedVideoDepthModel(upstreamModel) {
		return ratio_setting.ValidateSelfHostedFalBaseURL(rawBase)
	}
	return nil
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	baseURL := a.baseURL
	if baseURL == "" && info != nil {
		baseURL = info.ChannelBaseUrl
	}
	if err := validateFalH3ChannelBaseURL(info.OriginModelName, info.UpstreamModelName, baseURL); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_channel_route", http.StatusServiceUnavailable)
	}
	effectiveModel := info.UpstreamModelName
	if effectiveModel == "" {
		effectiveModel = info.OriginModelName
	}
	if ratio_setting.IsSelfHostedVideoDepthModel(effectiveModel) {
		if a.plan == nil || a.plan.VideoDepth == nil || !strings.EqualFold(a.plan.ModelName, strings.TrimSpace(effectiveModel)) {
			p, err := buildVideoDepthPlan(c, info, effectiveModel)
			if err != nil {
				if service.IsUpscaleSourceUnavailable(err) {
					return service.TaskErrorWrapperLocal(err, "video_depth_unavailable", http.StatusServiceUnavailable)
				}
				return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
			}
			a.plan = p
		}
		info.Action = "depth_capture"
		c.Set("task_request", relaycommon.TaskSubmitReq{
			Model:    info.OriginModelName,
			Duration: int(math.Ceil(a.plan.Duration)),
		})
		return nil
	}
	p, err := buildPlan(c, info)
	if err != nil {
		if service.IsUpscaleSourceUnavailable(err) {
			return service.TaskErrorWrapperLocal(err, "video_source_unavailable", http.StatusServiceUnavailable)
		}
		var refPrep *relaycommon.ReferenceAssetPrepError
		if errors.As(err, &refPrep) {
			msg := relaycommon.FormatReferenceAssetPrepError(c, info, refPrep)
			return service.TaskErrorWrapperLocal(errors.New(msg), "invalid_reference_media", http.StatusBadRequest)
		}
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	if p.InvoicePricing != nil {
		client, err := service.GetHttpClientWithProxy(info.ChannelSetting.Proxy)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "fal_billing_unavailable", http.StatusServiceUnavailable)
		}
		if err := service.CheckFalInvoiceAccess(c.Request.Context(), client, service.FalBillingKey(info.ChannelId), info.ApiKey); err != nil {
			return service.TaskErrorWrapperLocal(fmt.Errorf("fal reference invoice access is unavailable"), "fal_billing_unavailable", http.StatusServiceUnavailable)
		}
	}
	a.plan = p
	action := constant.TaskActionText2Video
	if p.VideoEdit != nil {
		action = taskActionVideoEdit
	} else if p.ReferenceMode {
		action = constant.TaskActionReferenceGenerate
	} else if p.imageMode() {
		action = constant.TaskActionImage2Video
	}
	return relaycommon.ValidateDecodedTaskRequest(c, info, action, relaycommon.TaskSubmitReq{Model: info.OriginModelName, Prompt: p.Request.Prompt, Duration: int(math.Ceil(p.Duration))})
}
func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info == nil {
		return "", fmt.Errorf("missing relay info")
	}
	action := ""
	publicTaskID := ""
	if info.TaskRelayInfo != nil {
		action = info.Action
		publicTaskID = info.PublicTaskID
	}
	upstreamModel := ""
	if info.ChannelMeta != nil {
		upstreamModel = info.UpstreamModelName
	}
	originModel := info.OriginModelName
	if err := validateFalH3ChannelBaseURL(originModel, upstreamModel, a.baseURL); err != nil {
		return "", err
	}
	effectiveModel := upstreamModel
	if effectiveModel == "" {
		effectiveModel = originModel
	}
	isVideoEdit := false
	if a.plan != nil {
		isVideoEdit = a.plan.VideoEdit != nil
	} else {
		isVideoEdit = action == taskActionVideoEdit
	}
	if isVideoEdit && effectiveModel != ratio_setting.FalH3BeefTVModel {
		return "", fmt.Errorf("video_edit is only supported by %s", ratio_setting.FalH3BeefTVModel)
	}
	mode := "text-to-video"
	if (a.plan != nil && a.plan.imageMode()) || (a.plan == nil && action == constant.TaskActionImage2Video) {
		mode = "image-to-video"
	}
	if (a.plan != nil && a.plan.ReferenceMode) || (a.plan == nil && action == constant.TaskActionReferenceGenerate) {
		mode = "reference-to-video"
	}
	endpoint, err := modelEndpoint(effectiveModel)
	if a.plan != nil {
		endpoint = a.plan.Endpoint
	} else if isVideoEdit {
		endpoint = "minimax/h3/video-edit"
	}
	if err != nil {
		return "", err
	}
	var target string
	if (a.plan != nil && (a.plan.Style != nil || a.plan.VideoDepth != nil)) || isVideoEdit || ratio_setting.IsSelfHostedVideoDepthModel(effectiveModel) {
		target = a.baseURL + "/" + endpoint
	} else {
		target = a.baseURL + "/" + endpoint + "/" + mode
	}
	if publicTaskID != "" {
		if cb := service.VideoCallbackURL(publicTaskID); cb != "" {
			target += "?fal_webhook=" + url.QueryEscape(cb)
		}
	}
	return target, nil
}
func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	setHeaders(req, a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	applySelfHostedPriorityHeader(c, req, a.baseURL, info)
	return nil
}
func applySelfHostedPriorityHeader(c *gin.Context, req *http.Request, baseURL string, info *relaycommon.RelayInfo) {
	if c == nil || req == nil || info == nil {
		return
	}
	if ratio_setting.ValidateSelfHostedFalBaseURL(baseURL) != nil {
		return
	}
	if !ratio_setting.IsSelfHostedFalModel(info.OriginModelName) && !ratio_setting.IsSelfHostedFalModel(info.UpstreamModelName) {
		return
	}
	if prio := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeySubmitPriority)); prio != "" {
		req.Header.Set(constant.HeaderBeefTVPriority, prio)
	}
}
func setHeaders(req *http.Request, key string) {
	req.Header.Set("Authorization", "Key "+key)
	req.Header.Set("Accept", "application/json")
}
func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	if a.plan == nil {
		effectiveModel := info.UpstreamModelName
		if effectiveModel == "" {
			effectiveModel = info.OriginModelName
		}
		var err error
		if ratio_setting.IsSelfHostedVideoDepthModel(effectiveModel) {
			a.plan, err = buildVideoDepthPlan(c, info, effectiveModel)
		} else {
			a.plan, err = buildPlan(c, info)
		}
		if err != nil {
			return nil, err
		}
	}
	var request any = a.plan.Request
	if a.plan.VideoDepth != nil {
		request = a.plan.VideoDepth
	} else if a.plan.VideoEdit != nil {
		request = a.plan.VideoEdit
	} else if a.plan.Style != nil {
		request = a.plan.Style
	}
	data, err := common.Marshal(request)
	return bytes.NewReader(data), err
}
func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, body)
}

type queueResponse struct {
	RequestID          string             `json:"request_id"`
	Status             string             `json:"status"`
	QueuePosition      *int               `json:"queue_position,omitempty"`
	Error              string             `json:"error,omitempty"`
	ExpandedPrompt     *string            `json:"expanded_prompt,omitempty"`
	ScenePresetApplied *string            `json:"scene_preset_applied,omitempty"`
	Seed               *int               `json:"seed,omitempty"`
	Timings            map[string]float64 `json:"timings,omitempty"`
	ExecPool           string             `json:"exec_pool,omitempty"`
	InvoiceNanoUSD     *int64             `json:"invoice_nano_usd,omitempty"`
	Video              *struct {
		URL         string `json:"url"`
		ContentType string `json:"content_type,omitempty"`
	} `json:"video,omitempty"`
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var q queueResponse
	if err != nil || common.Unmarshal(body, &q) != nil || !validID(q.RequestID) {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("fal did not return a valid request ID"), "invalid_response", http.StatusBadGateway)
	}
	if resp.StatusCode != http.StatusOK || q.Error != "" || q.Status != "" && q.Status != "IN_QUEUE" && q.Status != "IN_PROGRESS" && q.Status != "COMPLETED" {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("fal did not accept the video generation request"), "video_submit_failed", http.StatusBadGateway)
	}
	video := dto.NewOpenAIVideo()
	video.ID, video.TaskID, video.Model, video.CreatedAt = info.PublicTaskID, info.PublicTaskID, info.OriginModelName, time.Now().Unix()
	if q.Status == "" || q.Status == "IN_QUEUE" {
		if qPos := normalizeFalQueuePosition(a.baseURL, q.QueuePosition); qPos != nil {
			video.SetMetadata("queue_position", *qPos)
		}
	}
	c.JSON(http.StatusOK, video)
	return q.RequestID, body, nil
}
func validID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if r != '-' && r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil {
		return nil
	}
	currency := "CNY"
	if info != nil && info.WalletMarket == model.WalletMarketGlobal {
		currency = "USD"
	}
	if a.plan.VideoDepth != nil {
		details := map[string]any{
			"billing_mode":   service.SelfHostedUpscaleBillingMode,
			"media_type":     "video",
			"output_seconds": a.plan.Duration,
			"currency":       currency,
		}
		if currency == "USD" {
			details["per_second_usd"] = a.plan.PerSecondCNY
			details["output_price_usd"] = a.plan.Cost
			if math.Round(a.plan.Duration*a.plan.PerSecondCNY*10000)/10000 < ratio_setting.VideoDepthMinChargeUSD {
				details["minimum_charge_usd"] = ratio_setting.VideoDepthMinChargeUSD
			}
		} else {
			details["per_second_cny"] = a.plan.PerSecondCNY
			details["output_price_cny"] = a.plan.Cost
			if math.Round(a.plan.Duration*a.plan.PerSecondCNY*10000)/10000 < ratio_setting.VideoDepthMinChargeCNY {
				details["minimum_charge_cny"] = ratio_setting.VideoDepthMinChargeCNY
			}
		}
		c.Set("video_second_billing", details)
		return map[string]float64{"billable_units": a.plan.Cost}
	}
	details := map[string]any{"billing_mode": "video_seconds", "resolution": a.plan.Resolution, "output_seconds": a.plan.Duration, "currency": currency}
	if currency == "USD" {
		details["per_second_usd"] = a.plan.Cost / a.plan.Duration
	} else {
		details["per_second_cny"] = a.plan.Cost / a.plan.Duration
	}
	if p := a.plan.InvoicePricing; p != nil {
		details["billing_mode"] = "fal_invoice"
		details["usd_cny"] = p.USDCNY
		details["markup"] = 1.5
		details["reserve_usd"] = p.ReserveUSD
	}
	c.Set("video_second_billing", details)
	return map[string]float64{"billable_units": a.plan.Cost}
}
func (a *TaskAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}
func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	id, _ := body["task_id"].(string)
	if !validID(id) {
		return nil, fmt.Errorf("invalid fal request ID")
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	// Queue requests belong to the application, not its text/image subroute.
	modelName, _ := body["model"].(string)
	originModelName, _ := body["origin_model"].(string)
	if err := validateFalH3ChannelBaseURL(originModelName, modelName, base); err != nil {
		return nil, err
	}
	endpoint, err := modelEndpoint(modelName)
	if err != nil {
		return nil, err
	}
	if _, ok := ratio_setting.FalH3StyleForModel(modelName); ok {
		endpoint = "minimax/h3-max"
	}
	path := strings.TrimRight(base, "/") + "/" + endpoint + "/requests/" + url.PathEscape(id)
	fetch := func(uri string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
		if err != nil {
			return nil, err
		}
		setHeaders(req, key)
		return client.Do(req)
	}
	resp, err := fetch(path + "/status")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return resp, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if len(data) > 1<<20 {
		return nil, fmt.Errorf("fal queue status is too large")
	}
	var q queueResponse
	if err := common.Unmarshal(data, &q); err != nil {
		return nil, fmt.Errorf("invalid fal queue status")
	}
	if q.RequestID != id {
		return nil, fmt.Errorf("fal queue request identity mismatch")
	}
	// Fal can return 202 while the original request is still queued or running.
	// Normalize only a verified nonterminal receipt for the shared poller.
	if resp.StatusCode == http.StatusAccepted && !pendingQueueResponse(q, id) {
		return nil, fmt.Errorf("invalid fal accepted queue status")
	}
	if q.Status == "COMPLETED" && q.Error == "" {
		result, err := fetch(path)
		if err != nil {
			return nil, err
		}
		if result.StatusCode >= 500 || result.StatusCode == 429 || result.StatusCode == 404 {
			return result, nil
		}
		resultLimit := int64(service.MaxInlineVideoBytes)
		if result.StatusCode == http.StatusAccepted {
			resultLimit = 1 << 20
		}
		payload, err := io.ReadAll(io.LimitReader(result.Body, resultLimit+1))
		if closeErr := result.Body.Close(); err == nil {
			err = closeErr
		}
		if int64(len(payload)) > resultLimit {
			return nil, fmt.Errorf("fal video result is too large")
		}
		if err != nil {
			return nil, err
		}
		if result.StatusCode == http.StatusAccepted {
			var pending queueResponse
			if common.Unmarshal(payload, &pending) != nil || !pendingQueueResponse(pending, id) {
				return nil, fmt.Errorf("invalid fal accepted result status")
			}
			q = pending
		} else if result.StatusCode == http.StatusUnprocessableEntity {
			q.Error = "fal video generation failed"
		} else if result.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fal result query returned HTTP %d", result.StatusCode)
		} else {
			var output queueResponse
			if err := common.Unmarshal(payload, &output); err != nil {
				return nil, fmt.Errorf("invalid fal video result")
			}
			q.Video = output.Video
			q.Error = output.Error
			q.ExpandedPrompt, q.ScenePresetApplied, q.Seed, q.Timings = output.ExpandedPrompt, output.ScenePresetApplied, output.Seed, output.Timings
			if pool := relaycommon.NormalizeSelfHostedExecPool(output.ExecPool); pool != "" {
				q.ExecPool = pool
			}
			if billing, ok := body["fal_billing"].(map[string]any); ok && billing["billing_mode"] == "fal_invoice" && q.Error == "" {
				channelID, _ := body["channel_id"].(int)
				submittedAt, _ := body["submit_time"].(int64)
				invoice, err := service.ReadFalInvoice(ctx, client, service.FalBillingKey(channelID), id, time.Unix(submittedAt, 0))
				if err != nil {
					return nil, err
				}
				q.InvoiceNanoUSD = &invoice.NanoUSD
			}
		}
	}
	if q.Status == "IN_QUEUE" {
		q.QueuePosition = normalizeFalQueuePosition(base, q.QueuePosition)
	} else {
		q.QueuePosition = nil
	}
	data, err = common.Marshal(q)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data))}, nil
}

func normalizedMediaType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(trimmed)
	if err != nil {
		return strings.ToLower(trimmed)
	}
	return strings.ToLower(strings.TrimSpace(mediaType))
}

func pendingQueueResponse(q queueResponse, id string) bool {
	return q.RequestID == id && q.Error == "" && (q.Status == "IN_QUEUE" || q.Status == "IN_PROGRESS" || q.Status == "CANCELLATION_REQUESTED")
}

func (a *TaskAdaptor) ParseTaskResult(data []byte) (*relaycommon.TaskInfo, error) {
	var q queueResponse
	if err := common.Unmarshal(data, &q); err != nil {
		return nil, err
	}
	info := &relaycommon.TaskInfo{
		TaskID:   q.RequestID,
		ExecPool: relaycommon.NormalizeSelfHostedExecPool(q.ExecPool),
	}
	switch q.Status {
	case "IN_QUEUE":
		info.Status, info.Progress = model.TaskStatusSubmitted, taskcommon.ProgressSubmitted
		if q.QueuePosition != nil && *q.QueuePosition > 0 {
			pos := *q.QueuePosition
			info.QueuePosition = &pos
		}
	case "IN_PROGRESS", "CANCELLATION_REQUESTED":
		info.Status, info.Progress = model.TaskStatusInProgress, taskcommon.ProgressInProgress
	case "CANCELLED":
		info.Status, info.Progress, info.Reason = model.TaskStatusFailure, taskcommon.ProgressComplete, q.Error
		if info.Reason == "" {
			info.Reason = "video task cancelled"
		}
	case "ERROR":
		info.Status, info.Progress, info.Reason = model.TaskStatusFailure, taskcommon.ProgressComplete, q.Error
		if info.Reason == "" {
			info.Reason = "fal video generation failed"
		}
	case "COMPLETED":
		if q.Error != "" {
			info.Status, info.Progress, info.Reason = model.TaskStatusFailure, taskcommon.ProgressComplete, q.Error
			return info, nil
		}
		if q.Video == nil {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("fal queue completed without a video result")
		}
		u, err := url.Parse(q.Video.URL)
		inline := strings.HasPrefix(q.Video.URL, "data:video/mp4;base64,") && len(q.Video.URL) <= service.MaxInlineVideoBytes
		ct := normalizedMediaType(q.Video.ContentType)
		if !inline && (err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil) || ct != "" && ct != "video/mp4" {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("fal result has no valid HTTPS video URL")
		}
		info.Status, info.Progress, info.Url = model.TaskStatusSuccess, taskcommon.ProgressComplete, q.Video.URL
		info.SupplierInvoiceNanoUSD = q.InvoiceNanoUSD
	default:
		return nil, fmt.Errorf("unknown fal queue status")
	}
	return info, nil
}
func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	v := dto.NewOpenAIVideo()
	v.ID, v.TaskID, v.Model = task.TaskID, task.TaskID, task.Properties.OriginModelName
	v.Status, v.CreatedAt, v.CompletedAt = task.Status.ToVideoStatus(), task.CreatedAt, task.UpdatedAt
	v.SetProgressStr(task.Progress)
	if v.Status == dto.VideoStatusQueued && task.PrivateData.QueuePosition != nil && *task.PrivateData.QueuePosition > 0 {
		v.SetMetadata("queue_position", *task.PrivateData.QueuePosition)
	}
	if task.Status == model.TaskStatusSuccess {
		v.SetMetadata("url", taskcommon.BuildProxyURL(task.TaskID))
		var result queueResponse
		if common.Unmarshal(task.Data, &result) == nil {
			if result.ExpandedPrompt != nil {
				v.SetMetadata("expanded_prompt", *result.ExpandedPrompt)
			}
			if result.ScenePresetApplied != nil {
				v.SetMetadata("scene_preset_applied", *result.ScenePresetApplied)
			}
			if result.Seed != nil {
				v.SetMetadata("seed", *result.Seed)
			}
			if result.Timings != nil {
				v.SetMetadata("timings", result.Timings)
			}
		}
	}
	if task.Status == model.TaskStatusFailure {
		msg, code := relaycommon.NormalizeTaskPublicError(task.FailReason, "video_generation_failed")
		v.Error = &dto.OpenAIVideoError{Code: code, Message: msg}
	}
	return common.Marshal(v)
}

// CancelTask requests upstream cancellation on a FAL queue (self-hosted H3/depth
// or official fal.ai) and immediately checks the status endpoint once so queued
// tasks that terminate synchronously (such as self-hosted h3_gateway.py) can be
// refunded without waiting for the next background poll tick.
func CancelTask(ctx context.Context, base, key, id, proxy, originModel, upstreamModel string) (confirmedCancelled bool, alreadyCompleted bool, notCancellable bool, err error) {
	if !validID(id) {
		return false, false, false, fmt.Errorf("invalid fal request ID")
	}
	modelName := strings.TrimSpace(upstreamModel)
	if modelName == "" {
		modelName = strings.TrimSpace(originModel)
	}
	if strings.TrimSpace(base) == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeFal]
	}
	if err := validateFalH3ChannelBaseURL(originModel, modelName, base); err != nil {
		return false, false, false, err
	}
	endpointPath, err := modelEndpoint(modelName)
	if err != nil {
		return false, false, false, err
	}
	if _, ok := ratio_setting.FalH3StyleForModel(modelName); ok {
		endpointPath = "minimax/h3-max"
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return false, false, false, fmt.Errorf("fal cancellation unavailable")
	}
	reqRoot := strings.TrimRight(base, "/") + "/" + endpointPath + "/requests/" + url.PathEscape(id)
	return cancelFalQueueRequest(ctx, client, reqRoot, key, id)
}

func cancelFalQueueRequest(ctx context.Context, client *http.Client, reqRoot, key, id string) (confirmedCancelled bool, alreadyCompleted bool, notCancellable bool, err error) {
	data, status, err := upscaleQuery(ctx, client, http.MethodPut, reqRoot+"/cancel", key)
	if err != nil {
		return false, false, false, fmt.Errorf("fal cancellation could not be confirmed")
	}
	if status == http.StatusBadRequest || status == http.StatusConflict || status == http.StatusUnprocessableEntity {
		statusData, statusCode, statusErr := upscaleQuery(ctx, client, http.MethodGet, reqRoot+"/status", key)
		if statusErr == nil && (statusCode == http.StatusOK || statusCode == http.StatusAccepted) {
			var q queueResponse
			if common.Unmarshal(statusData, &q) == nil && (q.RequestID == "" || q.RequestID == id) {
				switch strings.ToUpper(strings.TrimSpace(q.Status)) {
				case "CANCELLED":
					return true, false, false, nil
				case "COMPLETED":
					return false, true, false, nil
				case "IN_QUEUE", "IN_PROGRESS", "CANCELLATION_REQUESTED":
					return false, false, true, nil
				}
			}
		}
		return false, false, false, fmt.Errorf("fal cancellation could not be confirmed")
	}
	if status != http.StatusOK && status != http.StatusAccepted {
		return false, false, false, fmt.Errorf("fal cancellation could not be confirmed")
	}
	var ack struct {
		Status    string `json:"status"`
		Success   bool   `json:"success"`
		RequestID string `json:"request_id"`
	}
	if common.Unmarshal(data, &ack) != nil || (ack.RequestID != "" && ack.RequestID != id) {
		return false, false, false, fmt.Errorf("fal cancellation acknowledgement is invalid")
	}
	switch strings.ToUpper(strings.TrimSpace(ack.Status)) {
	case "COMPLETED":
		return false, true, false, nil
	case "CANCELLED":
		return true, false, false, nil
	}
	if !ack.Success && !strings.EqualFold(strings.TrimSpace(ack.Status), "CANCELLATION_REQUESTED") {
		return false, false, false, fmt.Errorf("fal cancellation acknowledgement is invalid")
	}
	// Self-hosted h3_gateway marks queued jobs CANCELLED synchronously while
	// returning CANCELLATION_REQUESTED in the cancel ACK for FAL compatibility.
	// Confirm once via status GET before ever triggering a refund.
	statusData, statusCode, statusErr := upscaleQuery(ctx, client, http.MethodGet, reqRoot+"/status", key)
	if statusErr != nil || (statusCode != http.StatusOK && statusCode != http.StatusAccepted) {
		return false, false, false, nil
	}
	var q queueResponse
	if common.Unmarshal(statusData, &q) != nil || (q.RequestID != "" && q.RequestID != id) {
		return false, false, false, nil
	}
	switch strings.ToUpper(strings.TrimSpace(q.Status)) {
	case "CANCELLED":
		return true, false, false, nil
	case "COMPLETED":
		return false, true, false, nil
	default:
		return false, false, false, nil
	}
}
