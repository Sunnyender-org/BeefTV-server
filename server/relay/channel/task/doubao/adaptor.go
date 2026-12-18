package doubao

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
)

// ============================
// Request / Response structures
// ============================

type DraftTask struct {
	ID string `json:"id,omitempty"`
}

type ContentItem struct {
	Type      string     `json:"type,omitempty"`
	Text      string     `json:"text,omitempty"`
	ImageURL  *MediaURL  `json:"image_url,omitempty"`
	VideoURL  *MediaURL  `json:"video_url,omitempty"`
	AudioURL  *MediaURL  `json:"audio_url,omitempty"`
	DraftTask *DraftTask `json:"draft_task,omitempty"`
	Role      string     `json:"role,omitempty"`
}

type MediaURL struct {
	URL string `json:"url,omitempty"`
}

type requestPayload struct {
	Model                 string         `json:"model"`
	DraftTaskID           string         `json:"-"`
	Content               []ContentItem  `json:"content,omitempty"`
	CallbackURL           string         `json:"callback_url,omitempty"`
	ReturnLastFrame       *dto.BoolValue `json:"return_last_frame,omitempty"`
	ServiceTier           string         `json:"service_tier,omitempty"`
	ExecutionExpiresAfter *dto.IntValue  `json:"execution_expires_after,omitempty"`
	GenerateAudio         *dto.BoolValue `json:"generate_audio,omitempty"`
	Draft                 *dto.BoolValue `json:"draft,omitempty"`
	OmniReferenceTaskType string         `json:"omni_reference_task_type,omitempty"`
	OutputFormat          string         `json:"output_format,omitempty"`
	Priority              *dto.IntValue  `json:"priority,omitempty"`
	SafetyIdentifier      string         `json:"safety_identifier,omitempty"`
	Tools                 []struct {
		Type string `json:"type,omitempty"`
	} `json:"tools,omitempty"`
	Resolution  string         `json:"resolution,omitempty"`
	Ratio       string         `json:"ratio,omitempty"`
	Duration    *dto.IntValue  `json:"duration,omitempty"`
	Frames      *dto.IntValue  `json:"frames,omitempty"`
	Seed        *dto.IntValue  `json:"seed,omitempty"`
	CameraFixed *dto.BoolValue `json:"camera_fixed,omitempty"`
	Watermark   *dto.BoolValue `json:"watermark,omitempty"`
}

type responsePayload struct {
	ID string `json:"id"` // task_id
}

type responseTask struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Status  string `json:"status"`
	Content struct {
		VideoURL     string `json:"video_url"`
		LastFrameURL string `json:"last_frame_url"`
	} `json:"content"`
	Seed            int            `json:"seed"`
	Resolution      string         `json:"resolution"`
	Duration        int            `json:"duration"`
	Ratio           string         `json:"ratio"`
	OutputFormat    string         `json:"output_format"`
	GenerateAudio   *dto.BoolValue `json:"generate_audio"`
	Draft           *dto.BoolValue `json:"draft"`
	DraftTaskID     string         `json:"draft_task_id"`
	FramesPerSecond int            `json:"framespersecond"`
	ServiceTier     string         `json:"service_tier"`
	Tools           []struct {
		Type string `json:"type"`
	} `json:"tools"`
	Usage struct {
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
		ToolUsage        *struct {
			WebSearch *int `json:"web_search"`
		} `json:"tool_usage"`
	} `json:"usage"`
	Error struct {
		Code    string `json:"code"`
		Type    string `json:"type"`
		Param   string `json:"param"`
		Message string `json:"message"`
	} `json:"error"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// ============================
// Adaptor implementation
// ============================

type TaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType        int
	channelID          int
	apiKey             string
	baseURL            string
	proxyURL           string
	accessKeyID        string
	secretAccessKey    string
	arkAssetMode       string
	referenceTransport map[string]string
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.ChannelType = info.ChannelType
	a.baseURL = info.ChannelBaseUrl
	a.apiKey = info.ApiKey
	a.referenceTransport = info.ChannelSetting.SeedanceReferenceTransport
	if info.ChannelMeta != nil {
		a.channelID = info.ChannelId
		a.proxyURL = info.ChannelSetting.Proxy
		a.arkAssetMode = strings.TrimSpace(strings.ToLower(info.ChannelSetting.SeedanceArkAssetMode))
		a.accessKeyID = strings.TrimSpace(info.ChannelOtherSettings.VolcengineAccessKeyID)
		a.secretAccessKey = strings.TrimSpace(info.ChannelOtherSettings.VolcengineSecretAccessKey)
	}
}

// ValidateRequestAndSetAction parses body, validates fields and sets default action.
func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) (taskErr *dto.TaskError) {
	if taskErr = relaycommon.ValidateBasicTaskRequest(c, info, constant.TaskActionGenerate); taskErr != nil {
		return taskErr
	}
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	body, err := a.convertToRequestPayload(c, info, &req)
	if err == nil {
		a.applyCatalogResolution(body, c, info)
		err = a.catalogPayloadError(body, c, info)
	}
	if err == nil {
		_, err = body.billingRatio(a.billedModelName(body, c, info))
	}
	if err == nil {
		err = a.adaptWhatsTokenRatio(c, body)
	}
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if info != nil && info.TaskRelayInfo != nil {
		info.Action = seedanceTaskAction(body)
	}
	return nil
}

func seedanceTaskAction(body *requestPayload) string {
	if body == nil {
		return constant.TaskActionGenerate
	}
	isDraft := strings.TrimSpace(body.DraftTaskID) != ""
	if !isDraft && strings.TrimSpace(body.OmniReferenceTaskType) != "" {
		return constant.TaskActionReferenceGenerate
	}
	items := make([]model.VideoActionMedia, 0, len(body.Content))
	for _, item := range body.Content {
		if item.Type == "text" || item.Type == "draft_task" {
			continue
		}
		items = append(items, model.VideoActionMedia{Kind: item.Type, Role: item.Role})
	}
	return model.ClassifyVideoTaskAction(items, isDraft)
}

// BuildRequestURL constructs the upstream URL.
func (a *TaskAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	return fmt.Sprintf("%s/api/v3/contents/generations/tasks", a.baseURL), nil
}

// BuildRequestHeader sets required headers.
func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	return nil
}

// EstimateBilling uses the non-video 480p/720p ModelRatio as the base rate.
// Extra factors are frozen by the task billing context for final settlement.
func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil
	}
	body, err := a.convertToRequestPayload(c, info, &req)
	if err != nil {
		return nil // BuildRequestBody rejects the same invalid payload before sending.
	}
	a.applyCatalogResolution(body, c, info)
	if err := a.catalogPayloadError(body, c, info); err != nil {
		return nil
	}
	ratio, err := body.billingRatio(a.billedModelName(body, c, info))
	if err != nil {
		return nil
	}
	if spec, ok := relaycommon.RequestVideoModel(c, info); ok && spec.Pricing.Mode == "tokens" {
		rate, priced := spec.Pricing.Rates[body.Resolution]
		if !priced {
			return nil
		}
		amount := rate.Output
		for _, item := range body.Content {
			if item.Type == "video_url" && item.VideoURL != nil && strings.TrimSpace(item.VideoURL.URL) != "" {
				amount = rate.Input
			}
		}
		ratio = amount / spec.Pricing.BaseTokenPrice()
	}
	if ratio == 1 {
		return nil
	}
	return map[string]float64{"video_token_tier": ratio}
}

// The price selector uses the typed payload that is actually sent upstream.
func (r *requestPayload) billingRatio(modelName string) (float64, error) {
	spec, configured := ratio_setting.ConfiguredVideoModel(modelName)
	draftAllowed := configured && spec.SupportsDraft480p() && strings.EqualFold(r.Resolution, "480p")
	if (len(ratio_setting.SeedancePriceTiers(modelName)) > 0 || (configured && spec.Pricing.Mode == "tokens")) &&
		((r.Draft != nil && bool(*r.Draft) && !draftAllowed) || (r.ServiceTier != "" && r.ServiceTier != "default")) {
		return 0, errors.New("draft, non-default service tiers and tools do not yet have configured video token prices")
	}
	videoInput := false
	for _, item := range r.Content {
		if item.Type == "video_url" && item.VideoURL != nil && strings.TrimSpace(item.VideoURL.URL) != "" {
			videoInput = true
		}
	}
	return ratio_setting.SeedanceTokenPriceRatio(modelName, r.Resolution, videoInput)
}

// BuildRequestBody converts request into Doubao specific format.
func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil, err
	}

	body, err := a.convertToRequestPayload(c, info, &req)
	if err != nil {
		return nil, errors.Wrap(err, "convert request payload failed")
	}
	a.applyCatalogResolution(body, c, info)
	if info.IsModelMapped {
		body.Model = info.UpstreamModelName
	} else {
		info.UpstreamModelName = body.Model
	}
	if !relaycommon.WhatsTokenPortraitMappingAllowed(info.OriginModelName, a.baseURL, body.Model) {
		return nil, fmt.Errorf("portrait video model has no compatible supplier mapping")
	}
	if err := a.catalogPayloadError(body, c, info); err != nil {
		return nil, err
	}
	if _, err := body.billingRatio(a.billedModelName(body, c, info)); err != nil {
		return nil, err
	}
	if err := a.adaptWhatsTokenRatio(c, body); err != nil {
		return nil, err
	}
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	if err := a.hostOfficialReferenceImages(ctx, body); err != nil {
		return nil, err
	}
	data, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(data), nil
}

// DoRequest delegates to common helper after registering reference media in the
// provider's Ark Asset Library when IAM credentials are configured on the channel
// (either up-front or lazily on PrivacyInformation fallback), or bridges COS
// reference URLs to R2 edge on direct overseas download timeouts.
func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	if cfg, ok := a.resolveArkAssetConfig(info); ok {
		if a.resolveArkAssetMode(info) == dto.SeedanceArkAssetModePrivacyFallback && requestBody != nil {
			return a.doPrivacyFallbackTaskRequest(c, info, cfg, requestBody)
		}
		return a.doAlwaysArkAssetTaskRequest(c, info, cfg, requestBody)
	}
	return a.doDirectOverseasTaskRequest(c, info, requestBody)
}

// DoResponse handles upstream response, returns taskID etc.
func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (taskID string, taskData []byte, taskErr *dto.TaskError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		taskErr = service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
		return
	}
	_ = resp.Body.Close()

	// Parse Doubao response
	var dResp responsePayload
	if err := common.Unmarshal(responseBody, &dResp); err != nil {
		taskErr = service.TaskErrorWrapper(errors.Wrapf(err, "body: %s", responseBody), "unmarshal_response_body_failed", http.StatusInternalServerError)
		return
	}

	if dResp.ID == "" {
		if code := service.SeedanceFaceRestrictionCode(responseBody); code != "" {
			c.Set("video_submission_rejected", true)
			c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(responseBody)))
			c.Set(service.VideoProviderStatusKey, resp.StatusCode)
			message := string(responseBody)
			if translatedMsg, translated := service.VideoProviderErrorMessage(c, responseBody, service.VideoProviderErrorContext{}); translated {
				message = translatedMsg
			}
			taskErr = service.TaskErrorWrapper(fmt.Errorf("%s", message), code, http.StatusBadRequest)
			return
		}
		taskErr = service.TaskErrorWrapper(fmt.Errorf("task_id is empty"), "invalid_response", http.StatusInternalServerError)
		return
	}

	ov := dto.NewOpenAIVideo()
	ov.ID = info.PublicTaskID
	ov.TaskID = info.PublicTaskID
	ov.CreatedAt = time.Now().Unix()
	ov.Model = info.OriginModelName

	c.JSON(http.StatusOK, ov)
	return dResp.ID, responseBody, nil
}

// FetchTask fetch task status
func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseUrl, key, body, proxy)
}

func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid task_id")
	}

	uri := fmt.Sprintf("%s/api/v3/contents/generations/tasks/%s", baseUrl, taskID)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil || !relaycommon.IsViduSeedanceBaseURL(baseUrl) || resp.StatusCode != http.StatusBadRequest {
		return resp, err
	}
	return viduPollResponse(resp, taskID)
}

// The common poller retries non-200 queries before reading their bodies.
// Only this exact Vidu generation rejection is a terminal task result.
func viduPollResponse(resp *http.Response, taskID string) (*http.Response, error) {
	defer resp.Body.Close()
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	var result responseTask
	if len(raw) <= limit && common.Unmarshal(raw, &result) == nil && result.viduFrameRejection() && (result.ID == "" || result.ID == taskID) {
		resp.StatusCode = http.StatusOK
		resp.Status = "200 OK"
	}
	return resp, nil
}

func (r responseTask) viduFrameRejection() bool {
	return r.Status == "" && r.Error.Type == "BadRequest" && r.Error.Param == "ratio" && r.Error.Code == "InvalidParameter.TaskTypeConstraint"
}

func (a *TaskAdaptor) GetModelList() []string {
	return ModelList
}

func (a *TaskAdaptor) GetChannelName() string {
	return ChannelName
}

func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	resTask := responseTask{}
	if err := common.Unmarshal(respBody, &resTask); err != nil {
		if relaycommon.IsWhatsTokenBaseURL(a.baseURL) {
			if code, reason, ok := relaycommon.ParseWhatsTokenPollRejection("", "", string(respBody)); ok {
				resTask.Status = "failed"
				resTask.Error.Code = code
				resTask.Error.Message = reason
			} else {
				return nil, errors.Wrap(err, "unmarshal task result failed")
			}
		} else {
			return nil, errors.Wrap(err, "unmarshal task result failed")
		}
	}

	taskResult := relaycommon.TaskInfo{
		Code:   0,
		TaskID: resTask.ID,
	}
	// WhatsToken can return the original moderation rejection or input media
	// failure as an error-only HTTP 200 response. Only these observed task
	// rejections are terminal; account errors, rate limits and incomplete
	// responses do not establish task failure.
	if resTask.Status == "" && relaycommon.IsWhatsTokenBaseURL(a.baseURL) {
		errCode := taskcommon.DefaultString(resTask.Error.Code, resTask.Code)
		errMsg := taskcommon.DefaultString(resTask.Error.Message, resTask.Message)
		if code, reason, ok := relaycommon.ParseWhatsTokenPollRejection(errCode, resTask.Error.Type, errMsg); ok {
			resTask.Status = "failed"
			resTask.Error.Code = code
			resTask.Error.Message = reason
		} else if errCode != "" || resTask.Error.Type != "" || errMsg != "" {
			return nil, relaycommon.NewWhatsTokenPollQueryError(errCode, resTask.Error.Type, errMsg)
		}
	}

	// Vidu may return this terminal frame rejection without a status.
	// Other error-only replies remain retryable polling failures.
	if relaycommon.IsViduSeedanceBaseURL(a.baseURL) && resTask.viduFrameRejection() {
		resTask.Status = "failed"
	}
	// Map Doubao status to internal status
	switch resTask.Status {
	case "pending", "queued":
		taskResult.Status = model.TaskStatusQueued
		taskResult.Progress = "10%"
	case "processing", "running":
		taskResult.Status = model.TaskStatusInProgress
		taskResult.Progress = "50%"
	case "succeeded":
		taskResult.Status = model.TaskStatusSuccess
		taskResult.Progress = "100%"
		taskResult.Url = strings.TrimSpace(resTask.Content.VideoURL)
		if !relaycommon.IsDeliverableHTTPSMediaURL(taskResult.Url) {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("doubao task succeeded without valid HTTPS video_url")
		}
		// 解析 usage 信息用于按倍率计费
		taskResult.CompletionTokens = resTask.Usage.CompletionTokens
		taskResult.TotalTokens = resTask.Usage.TotalTokens
		if taskResult.TotalTokens == 0 {
			taskResult.TotalTokens = resTask.Usage.CompletionTokens
		}
		if res := strings.TrimSpace(resTask.Resolution); res != "" {
			taskResult.BillingResolution = res
		}
		if resTask.Duration > 0 {
			dur := float64(resTask.Duration)
			taskResult.BillableSeconds = dur
			taskResult.BillableOutputSeconds = &dur
		}
		spec, configured := ratio_setting.ConfiguredVideoModel(resTask.Model)
		if taskResult.TotalTokens <= 0 && (relaycommon.IsViduSeedanceBaseURL(a.baseURL) || relaycommon.IsBytePlusArkBaseURL(a.baseURL) || relaycommon.BytePlusSeedanceFamily(resTask.Model) != "" || len(ratio_setting.SeedancePriceTiers(resTask.Model)) > 0 || (configured && spec.Pricing.Mode == "tokens")) {
			return nil, errors.New("successful video task is missing billable token usage")
		}
	case "failed", "cancelled", "expired":
		taskResult.Status = model.TaskStatusFailure
		taskResult.Progress = "100%"
		if policyMsg, policyCode, ok := relaycommon.TranslateUpstreamMediaPolicyErrorFromPoll(resTask.Error.Code, resTask.Error.Message, true); ok {
			taskResult.Reason = policyMsg
			if resTask.Status == "failed" {
				taskResult.ErrorCode = taskcommon.DefaultString(resTask.Error.Code, policyCode)
			}
		} else {
			taskResult.Reason = relaycommon.SanitizePollFailureReason(resTask.Error.Message)
			if resTask.Status == "failed" {
				taskResult.ErrorCode = resTask.Error.Code
			}
		}
		if taskResult.Reason == "" {
			taskResult.Reason = "video task " + resTask.Status
		}
	default:
		return nil, errors.New("upstream video status is unknown; retain pending task")
	}

	return &taskResult, nil
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(originTask *model.Task) ([]byte, error) {
	var dResp responseTask
	if len(bytes.TrimSpace(originTask.Data)) == 0 && originTask.Status == model.TaskStatusSuccess {
		return nil, errors.New("successful doubao task is missing result data")
	}
	if len(bytes.TrimSpace(originTask.Data)) > 0 {
		if err := common.Unmarshal(originTask.Data, &dResp); err != nil && originTask.Status != model.TaskStatusFailure {
			return nil, errors.Wrap(err, "unmarshal doubao task data failed")
		}
	}

	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = originTask.TaskID
	openAIVideo.TaskID = originTask.TaskID
	if official := model.OfficialVideoTaskID(originTask); official != "" {
		openAIVideo.SetMetadata("official_task_id", official)
	}
	openAIVideo.Status = originTask.Status.ToVideoStatus()
	openAIVideo.SetProgressStr(originTask.Progress)
	openAIVideo.SetMetadata("url", dResp.Content.VideoURL)
	if originTask.PrivateData.ResultObjectKey != "" || originTask.PrivateData.VideoDeliveryState != "" {
		openAIVideo.SetMetadata("url", taskcommon.BuildProxyURL(originTask.TaskID))
	}
	if state := originTask.PrivateData.VideoDeliveryState; state != "" {
		openAIVideo.SetMetadata("delivery_status", state)
		if state == "ready" || originTask.PrivateData.ResultObjectKey != "" {
			openAIVideo.SetMetadata("generation_status", originTask.Status.ToVideoStatus())
		}
		if state == "pending" {
			openAIVideo.Status = dto.VideoStatusInProgress
			openAIVideo.SetMetadata("stage", "saving")
		}
		if state == "failed" {
			openAIVideo.Status = dto.VideoStatusFailed
			openAIVideo.Error = &dto.OpenAIVideoError{Code: "video_delivery_failed", Message: "Video generated but could not be saved. Contact support; do not regenerate automatically."}
		}
	}
	if strings.TrimSpace(dResp.Content.LastFrameURL) != "" {
		openAIVideo.SetMetadata("last_frame_url", dResp.Content.LastFrameURL)
	}
	if dResp.Duration != 0 {
		openAIVideo.SetMetadata("duration", dResp.Duration)
	}
	if dResp.Resolution != "" {
		openAIVideo.SetMetadata("resolution", dResp.Resolution)
	}
	if dResp.Ratio != "" {
		openAIVideo.SetMetadata("ratio", dResp.Ratio)
	}
	if dResp.OutputFormat != "" {
		openAIVideo.SetMetadata("output_format", dResp.OutputFormat)
	}
	if dResp.FramesPerSecond != 0 {
		openAIVideo.SetMetadata("framespersecond", dResp.FramesPerSecond)
	}
	if dResp.GenerateAudio != nil {
		openAIVideo.SetMetadata("generate_audio", bool(*dResp.GenerateAudio))
	}
	if dResp.Draft != nil && bool(*dResp.Draft) {
		openAIVideo.SetMetadata("draft", true)
	}
	if dResp.DraftTaskID != "" {
		openAIVideo.SetMetadata("draft_task_id", dResp.DraftTaskID)
	}
	if dResp.Usage.TotalTokens > 0 || dResp.Usage.CompletionTokens > 0 {
		usage := map[string]any{
			"completion_tokens": dResp.Usage.CompletionTokens,
			"total_tokens":      dResp.Usage.TotalTokens,
		}
		if dResp.Usage.ToolUsage != nil && dResp.Usage.ToolUsage.WebSearch != nil {
			usage["tool_usage"] = map[string]any{"web_search": *dResp.Usage.ToolUsage.WebSearch}
		}
		openAIVideo.SetMetadata("usage", usage)
	}
	openAIVideo.CreatedAt = originTask.CreatedAt
	openAIVideo.CompletedAt = originTask.UpdatedAt
	if originTask.PrivateData.VideoDeliveryState == "pending" {
		openAIVideo.CompletedAt = 0
	}
	openAIVideo.Model = originTask.Properties.OriginModelName

	if originTask.Status == model.TaskStatusFailure {
		msg, code := relaycommon.NormalizeTaskPublicError(
			strings.TrimSpace(taskcommon.DefaultString(dResp.Error.Message, originTask.FailReason)),
			strings.TrimSpace(taskcommon.DefaultString(dResp.Error.Code, dResp.Status)),
		)
		openAIVideo.Error = &dto.OpenAIVideoError{
			Message: msg,
			Code:    code,
		}
	}

	return common.Marshal(openAIVideo)
}
