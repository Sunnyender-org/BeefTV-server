package tokenhub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	taskcommon "github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// planContextKey marks the first validation pass of one submission. relay_task
// validates before and after channel model mapping, and only the second pass can
// see the real upstream model.
const planContextKey = "tokenhub_kling_video_plan"

// submitPlan freezes everything that decides the URL, the wire body and the
// pre-charge, so a later pass cannot describe a different generation than the
// one that was priced.
type submitPlan struct {
	Model         string
	Mode          string
	Prompt        string
	Image         string
	Resolution    string
	AspectRatio   string
	Duration      int
	Audio         string
	AudioExplicit bool
	Frames        int
}

func (p submitPlan) action() string {
	if p.Mode == submitModeImage {
		return constant.TaskActionImage2Video
	}
	return constant.TaskActionText2Video
}

type TaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
	plan        *submitPlan
}

// resolveBaseURL maps channel type 23 onto the TokenHub host. The type default is
// the Hunyuan TC3 endpoint, and the polling scheduler passes that default, so the
// same resolver has to run on both the submit and the query path.
func resolveBaseURL(apiKey, baseURL string) string {
	if resolved := strings.TrimRight(strings.TrimSpace(tencent.ResolveBaseURL(apiKey, baseURL)), "/"); resolved != "" {
		return resolved
	}
	return strings.TrimRight(tencent.TokenHubBaseURL, "/")
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	a.ChannelType = info.ChannelType
	a.apiKey = info.ApiKey
	a.baseURL = resolveBaseURL(info.ApiKey, info.ChannelBaseUrl)
	// Relay helpers and the polling scheduler read the host from RelayInfo, so the
	// resolved TokenHub host is written back the same way the chat dispatcher does.
	info.ChannelBaseUrl = a.baseURL
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) (taskErr *dto.TaskError) {
	if taskErr := relaycommon.ValidateBasicTaskRequest(c, info, constant.TaskActionGenerate); taskErr != nil {
		return taskErr
	}
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if _, rerun := c.Get(planContextKey); rerun {
		if model := upstreamModelName(info); !IsSupportedModel(model) {
			return service.TaskErrorWrapperLocal(fmt.Errorf("tokenhub kling video does not support model %q", model), "invalid_video_parameters", http.StatusBadRequest)
		}
	}
	plan, err := a.buildPlan(c, info, req)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	a.plan = plan
	c.Set(planContextKey, plan)
	if info != nil && info.TaskRelayInfo != nil {
		// The persisted action is what a deferred batch dispatch has to reconstruct
		// the endpoint from, so it must name the mode this plan froze.
		info.Action = plan.action()
	}
	return nil
}

func upstreamModelName(info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	if name := strings.TrimSpace(info.UpstreamModelName); name != "" {
		return name
	}
	return strings.TrimSpace(info.OriginModelName)
}

func (a *TaskAdaptor) buildPlan(c *gin.Context, info *relaycommon.RelayInfo, req relaycommon.TaskSubmitReq) (*submitPlan, error) {
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return nil, err
	}
	if len(req.Content) > 0 && string(req.Content) != "null" || req.Operation != nil || req.Metadata["operation"] != nil {
		items, _, err := relaycommon.ParseVideoContent(raw)
		if err != nil {
			return nil, err
		}
		operation, err := relaycommon.VideoOperation(raw)
		if err != nil {
			return nil, err
		}
		if operation != "" && operation != "text_to_video" && operation != "image_to_video" {
			return nil, errors.New("this Kling route does not support the selected operation")
		}
		if operation == "image_to_video" && len(items) == 0 && TaskFrameCount(req) == 0 {
			return nil, errors.New("image_to_video requires an image")
		}
		if operation == "text_to_video" && TaskFrameCount(req) > 0 {
			return nil, errors.New("text_to_video does not accept an image")
		}
		if len(items) > 1 {
			return nil, errors.New("tokenhub kling image-to-video accepts a single first frame image")
		}
		if len(items) == 1 {
			item := items[0]
			if item.Kind != "image_url" || (item.Role != "" && item.Role != "first_frame" && item.Role != "reference_image") {
				return nil, errors.New("this Kling route supports one image, not other reference media or roles")
			}
			if operation == "text_to_video" {
				return nil, errors.New("text_to_video does not accept an image")
			}
			if len(req.Images) > 0 || req.Image != "" || req.InputReference != "" {
				return nil, errors.New("supply Kling media only once")
			}
			req.Images = []string{item.URL}
		}
	}
	if req.GenerateAudio == nil && req.Metadata != nil {
		if value, exists := req.Metadata["generate_audio"]; exists {
			rawVal, err := common.Marshal(value)
			if err != nil {
				return nil, err
			}
			if err = common.Unmarshal(rawVal, &req.GenerateAudio); err != nil {
				return nil, errors.New("generate_audio must be a boolean")
			}
		}
	}
	spec, hasSpec := relaycommon.RequestVideoCapability(c, info)
	minSec, maxSec, defSec := MinDurationSeconds, MaxDurationSeconds, DefaultDuration
	if hasSpec && spec.Seconds != nil {
		if spec.Seconds.Min > 0 {
			minSec = spec.Seconds.Min
		}
		if spec.Seconds.Max > 0 {
			maxSec = spec.Seconds.Max
		}
		if spec.Seconds.Default > 0 {
			defSec = spec.Seconds.Default
		}
	}
	duration, hasDuration, err := relaycommon.EffectiveVideoDuration(raw)
	if err != nil {
		if strings.Contains(err.Error(), "conflicting") {
			return nil, err
		}
		return nil, fmt.Errorf("duration must be between %d and %d seconds", minSec, maxSec)
	}
	if !hasDuration {
		duration = defSec
	}
	explicitRatio := strings.TrimSpace(firstNonEmpty(deref(req.AspectRatio), deref(req.Ratio)))
	if explicitRatio == "" {
		metaAspectRatio, err := strictMetadataString(req.Metadata, "aspect_ratio")
		if err != nil {
			return nil, err
		}
		metaRatio, err := strictMetadataString(req.Metadata, "ratio")
		if err != nil {
			return nil, err
		}
		explicitRatio = firstNonEmpty(metaAspectRatio, metaRatio)
	}
	resolution := strings.TrimSpace(deref(req.Resolution))
	if resolution == "" {
		metaResolution, err := strictMetadataString(req.Metadata, "resolution")
		if err != nil {
			return nil, err
		}
		resolution = metaResolution
	}
	plan := &submitPlan{
		Model:         upstreamModelName(info),
		Mode:          submitModeText,
		Prompt:        strings.TrimSpace(req.Prompt),
		AspectRatio:   explicitRatio,
		Resolution:    resolution,
		Duration:      duration,
		Audio:         AudioNative,
		AudioExplicit: req.GenerateAudio != nil,
	}
	if plan.Model == "" {
		return nil, errors.New("tokenhub kling video request has no model")
	}
	if plan.Prompt == "" {
		return nil, errors.New("prompt is required")
	}
	// The frame may arrive through the shared frame keys or through the
	// provider-native content array, so both are counted the same way the
	// catalog validator counts them.
	if frames := TaskFrameCount(req); frames > 0 {
		if frames > 1 {
			// Kling takes a single first frame; extra images would be dropped
			// silently, so the request is rejected instead.
			return nil, errors.New("tokenhub kling image-to-video accepts a single first frame image")
		}
		plan.Mode = submitModeImage
		plan.Frames = frames
		plan.Image = TaskFirstFrameURL(req)
		if plan.Image == "" {
			return nil, errors.New("image-to-video requires a first frame image url")
		}
	}
	if plan.Resolution == "" {
		// The catalog order is the contract, exactly as for the other
		// second-priced protocols: the first listed resolution is the billed default.
		if hasSpec {
			plan.Resolution = spec.DefaultResolution()
		} else {
			plan.Resolution = DefaultModelResolution()
		}
	}
	if !common.StringsContains(SupportedResolutions, plan.Resolution) {
		return nil, fmt.Errorf("tokenhub kling video does not support resolution %q", plan.Resolution)
	}
	if plan.Duration < minSec || plan.Duration > maxSec {
		return nil, fmt.Errorf("duration must be between %d and %d seconds", minSec, maxSec)
	}
	if req.GenerateAudio != nil && !bool(*req.GenerateAudio) {
		plan.Audio = AudioOff
	}
	if plan.Mode == submitModeText {
		if plan.AspectRatio == "" && hasSpec && len(spec.Ratios) > 0 {
			plan.AspectRatio = spec.Ratios[0]
		}
		if plan.AspectRatio == "" {
			plan.AspectRatio = DefaultAspectRatio
		}
		if ratio := aspectRatioFromSize(req.Size); ratio != "" && explicitRatio == "" {
			plan.AspectRatio = ratio
		}
	} else {
		// Image-to-video draws its frame from the input image; the protocol has no
		// aspect_ratio field there, so an explicit one is not forwarded.
		plan.AspectRatio = ""
	}
	return plan, nil
}

func strictMetadataString(meta map[string]any, key string) (string, error) {
	if meta == nil {
		return "", nil
	}
	v, exists := meta[key]
	if !exists || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", key)
	}
	return strings.TrimSpace(s), nil
}

// DefaultModelResolution is the resolution the released tier launches with when
// no catalog entry supplies an order of its own.
func DefaultModelResolution() string { return SupportedResolutions[0] }

func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	path := TextToVideoPath
	if a.isImageMode(info) {
		path = ImageToVideoPath
	}
	if strings.TrimSpace(a.baseURL) == "" {
		return "", errors.New("tokenhub kling video has no upstream base url")
	}
	return a.baseURL + path, nil
}

// isImageMode prefers the frozen plan and falls back to the action, which is what
// a deferred batch dispatch has: it replays a frozen body against a fresh adaptor.
func (a *TaskAdaptor) isImageMode(info *relaycommon.RelayInfo) bool {
	if a.plan != nil {
		return a.plan.Mode == submitModeImage
	}
	return info != nil && info.Action == constant.TaskActionImage2Video
}

func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	plan := a.plan
	if plan == nil {
		req, err := relaycommon.GetTaskRequest(c)
		if err != nil {
			return nil, err
		}
		if plan, err = a.buildPlan(c, info, req); err != nil {
			return nil, err
		}
	}
	model := upstreamModelName(info)
	if model == "" {
		model = plan.Model
	}
	if !IsSupportedModel(model) {
		return nil, fmt.Errorf("tokenhub kling video does not support model %q", model)
	}
	var payload any
	switch plan.Mode {
	case submitModeImage:
		// V3 image generation defaults to silent upstream. Forward only an
		// explicit choice, and do not add V3-only fields to other Kling models.
		var audio *string
		if model == DefaultModel && plan.AudioExplicit {
			audio = &plan.Audio
		}
		payload = imageToVideoRequest{
			Model: model,
			Contents: []contentItem{
				{Type: contentPrompt, Text: plan.Prompt},
				{Type: contentFirstFrame, URL: plan.Image},
			},
			Settings: imageSettings{Resolution: plan.Resolution, Duration: plan.Duration, Audio: audio},
		}
	default:
		payload = textToVideoRequest{
			Model:  model,
			Prompt: plan.Prompt,
			Settings: textSettings{
				Resolution:  plan.Resolution,
				AspectRatio: plan.AspectRatio,
				Duration:    plan.Duration,
				MultiShot:   false,
				Audio:       plan.Audio,
			},
			Options: map[string]any{},
		}
	}
	data, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(data), nil
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (taskID string, taskData []byte, taskErr *dto.TaskError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	_ = resp.Body.Close()
	code, message, tasks, err := decodeTaskEnvelope(responseBody)
	if err != nil {
		return "", responseBody, service.TaskErrorWrapper(err, "unmarshal_response_failed", http.StatusInternalServerError)
	}
	if code != 0 {
		return "", responseBody, service.TaskErrorWrapperLocal(fmt.Errorf("tokenhub kling submit failed: %s", taskProviderMessage(message, code)), "task_failed", http.StatusBadRequest)
	}
	if len(tasks) == 0 || strings.TrimSpace(tasks[0].ID) == "" {
		return "", responseBody, service.TaskErrorWrapperLocal(errors.New("tokenhub kling response is missing a task id"), "invalid_response", http.StatusBadGateway)
	}

	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = info.PublicTaskID
	openAIVideo.TaskID = info.PublicTaskID
	openAIVideo.Model = info.OriginModelName
	openAIVideo.CreatedAt = time.Now().Unix()
	c.JSON(http.StatusOK, openAIVideo)
	return strings.TrimSpace(tasks[0].ID), responseBody, nil
}

func taskProviderMessage(message string, code int) string {
	if trimmed := strings.TrimSpace(message); trimmed != "" {
		return fmt.Sprintf("%s (code=%d)", trimmed, code)
	}
	return fmt.Sprintf("upstream code=%d", code)
}

func (a *TaskAdaptor) GetModelList() []string { return ModelList }

func (a *TaskAdaptor) GetChannelName() string { return ChannelName }

// ── Polling ──────────────────────────────────────────────────────────────────

func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseUrl, key, body, proxy)
}

// FetchTaskWithContext is required: the polling scheduler refuses an adaptor that
// cannot cancel an in-flight query when its lease expires.
func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, _ := body["task_id"].(string)
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, errors.New("tokenhub kling query requires a task_id")
	}
	uri := resolveBaseURL(key, baseUrl) + TaskPathPrefix + url.PathEscape(taskID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	return client.Do(req)
}

func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	code, message, tasks, err := decodeTaskEnvelope(respBody)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal tokenhub task response: %w", err)
	}
	if code != 0 {
		// A non-zero envelope code is a query failure, not a verdict on the video:
		// reporting it as a failure would refund a generation that may still be
		// running, so the poller retries with backoff instead.
		return nil, fmt.Errorf("tokenhub kling query failed: %s", taskProviderMessage(message, code))
	}
	if len(tasks) == 0 {
		return nil, errors.New("tokenhub kling query returned no task")
	}
	task := tasks[0]
	info := &relaycommon.TaskInfo{Code: 0, TaskID: strings.TrimSpace(task.ID), Reason: strings.TrimSpace(task.Message)}
	switch task.Status {
	case statusSubmitted:
		info.Status = model.TaskStatusSubmitted
		info.Progress = taskcommon.ProgressSubmitted
	case statusProcessing:
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
	case statusSucceeded:
		outputURL := videoOutputURL(task.Outputs)
		if outputURL == "" {
			// Publishing this as success would hand the caller an empty video and
			// settle the charge, so it stays pending until the provider agrees.
			return nil, errors.New("tokenhub kling task succeeded without a video output url")
		}
		info.Status = model.TaskStatusSuccess
		info.Progress = taskcommon.ProgressComplete
		info.Url = outputURL
	case statusFailed:
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		if info.Reason == "" {
			info.Reason = "tokenhub kling task failed"
		}
	default:
		return nil, fmt.Errorf("unknown tokenhub kling task status: %s", task.Status)
	}
	return info, nil
}

// ── Billing ──────────────────────────────────────────────────────────────────

// EstimateBilling pre-charges the exact catalog price: generated seconds times
// the resolution rate. The catalog price path (relay/helper/price.go:369-378)
// deliberately sets the base quota to one unit, so the exact CNY amount has to
// travel as a multiplier, exactly like the other second-priced protocol
// (relay/channel/task/grok_build/request.go:41-45). Without a catalog entry the
// operator's per-call price is the per-second price, which is what the generic
// seconds multiplier expresses.
func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil {
		return nil
	}
	spec, ok := relaycommon.RequestVideoModel(c, info)
	if !ok {
		return map[string]float64{"seconds": float64(a.plan.Duration)}
	}
	cost, err := spec.Pricing.Cost(a.plan.Resolution, a.plan.Duration, 0, a.plan.Frames)
	if err != nil {
		return map[string]float64{"seconds": float64(a.plan.Duration)}
	}
	if c != nil {
		c.Set("video_second_billing", map[string]any{
			"billing_mode":    "video_seconds",
			"resolution":      a.plan.Resolution,
			"output_seconds":  a.plan.Duration,
			"currency":        "CNY",
			"per_second_cny":  spec.Pricing.Rates[a.plan.Resolution].Output,
			"reference_count": a.plan.Frames,
		})
	}
	return map[string]float64{"billable_units": cost}
}

// AdjustBillingOnSubmit is a no-op: the submit answer echoes no parameter that
// changes the price, and the requested duration is what Kling renders.
func (a *TaskAdaptor) AdjustBillingOnSubmit(_ *relaycommon.RelayInfo, _ []byte) map[string]float64 {
	return nil
}

// AdjustBillingOnComplete keeps the pre-charge. A catalog-priced video is
// submitted with UsePrice=true (relay/helper/price.go:369-378), which freezes
// PerCallBilling on the task (service/video_task_submit.go:41) and makes the
// polling settlement return the reserved amount before it ever asks the adaptor
// (service/task_polling.go:644-646). Re-deriving a quota here would apply a
// second, unreviewed pricing rule to an amount that is already exact.
func (a *TaskAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	return 0
}

// ── OpenAI video projection ──────────────────────────────────────────────────

func (a *TaskAdaptor) ConvertToOpenAIVideo(originTask *model.Task) ([]byte, error) {
	var (
		code    int
		message string
		tasks   []queryTask
		err     error
	)
	if len(bytes.TrimSpace(originTask.Data)) > 0 || originTask.Status == model.TaskStatusSuccess || originTask.Status == "" {
		code, message, tasks, err = decodeTaskEnvelope(originTask.Data)
		if err != nil {
			return nil, fmt.Errorf("unmarshal tokenhub task data failed: %w", err)
		}
	}
	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = originTask.TaskID
	openAIVideo.TaskID = originTask.TaskID
	openAIVideo.Model = originTask.Properties.OriginModelName
	openAIVideo.Status = originTask.Status.ToVideoStatus()
	openAIVideo.SetProgressStr(originTask.Progress)
	openAIVideo.CreatedAt = originTask.CreatedAt
	openAIVideo.CompletedAt = originTask.UpdatedAt
	if len(tasks) > 0 {
		task := tasks[0]
		if task.CreateTime > 0 {
			openAIVideo.CreatedAt = int64(task.CreateTime)
		}
		if task.UpdateTime > 0 {
			openAIVideo.CompletedAt = int64(task.UpdateTime)
		}
		if outputURL := videoOutputURL(task.Outputs); outputURL != "" {
			openAIVideo.SetMetadata("url", outputURL)
		}
		if seconds := videoOutputDuration(task.Outputs); seconds != "" {
			openAIVideo.Seconds = seconds
		}
		if task.Status == statusFailed {
			reason := strings.TrimSpace(task.Message)
			if reason == "" {
				reason = originTask.FailReason
			}
			openAIVideo.Error = &dto.OpenAIVideoError{Message: reason, Code: strconv.Itoa(code)}
		}
	}
	if code != 0 {
		openAIVideo.Error = &dto.OpenAIVideoError{Message: message, Code: strconv.Itoa(code)}
	} else if originTask.Status == model.TaskStatusFailure && openAIVideo.Error == nil {
		openAIVideo.Error = &dto.OpenAIVideoError{
			Message: firstNonEmpty(originTask.FailReason, "tokenhub kling task failed"),
			Code:    "failed",
		}
	}
	return common.Marshal(openAIVideo)
}

// ── helpers ──────────────────────────────────────────────────────────────────

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// aspectRatioFromSize keeps the classic OpenAI video clients working: they send
// a pixel size instead of an aspect ratio.
func aspectRatioFromSize(size string) string {
	switch strings.TrimSpace(size) {
	case "1280x720", "1920x1080", "3840x2160":
		return "16:9"
	case "720x1280", "1080x1920", "2160x3840":
		return "9:16"
	case "1024x1024", "512x512":
		return "1:1"
	}
	return ""
}
