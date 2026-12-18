package tokenhub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	tasksandai "github.com/QuantumNous/new-api/relay/channel/task/sandai"
	taskcommon "github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	MagiChannelName          = "tokenhub-magi"
	MagiDefaultUpstreamModel = "custom-model-magi-v2"
	MagiUpstreamModelPrefix  = common.TokenHubMagiUpstreamModelPrefix
	MagiGeneratePath         = "/v1/wand/magi-video/generation"
	MagiTaskPathPrefix       = "/v1/wand/magi-video/tasks/"

	magiMaxRequestBodyBytes = 16_000_000
)

// IsMagiModel reports whether any supplied model name targets MAGI-2 on
// TokenHub (either by canonical name / custom-model-magi-* prefix or via a
// configured catalog entry using PayloadSandAIMagi2).
func IsMagiModel(names ...string) bool {
	return ratio_setting.IsTokenHubMagiModel("", names...)
}

type magiPartMedia struct {
	URL string `json:"url"`
}

type magiPart struct {
	Type  string         `json:"type"`
	Text  string         `json:"text,omitempty"`
	Image *magiPartMedia `json:"image,omitempty"`
	Video *magiPartMedia `json:"video,omitempty"`
	Audio *magiPartMedia `json:"audio,omitempty"`
}

// magiCreateRequest matches POST /v1/wand/magi-video/generation.
// Optional scalar fields use pointers so explicit false / 0 values survive marshal.
type magiCreateRequest struct {
	Model         string     `json:"model"`
	Parts         []magiPart `json:"parts"`
	Duration      int        `json:"duration"`
	AspectRatio   string     `json:"aspectRatio"`
	Resolution    string     `json:"resolution,omitempty"`
	EnhancePrompt *bool      `json:"enhancePrompt,omitempty"`
	GenerateAudio *bool      `json:"generateAudio,omitempty"`
	Seed          *int64     `json:"seed,omitempty"`
}

type magiTaskOutput struct {
	VideoURL     string `json:"videoUrl"`
	URLExpiresAt string `json:"urlExpiresAt,omitempty"`
}

type magiTaskError struct {
	Code    any    `json:"code"`
	Message string `json:"message"`
}

type magiUsage struct {
	TotalTokens int `json:"total_tokens"`
}

type magiTaskResponse struct {
	ID            json.RawMessage `json:"id"`
	Status        string          `json:"status,omitempty"`
	Output        *magiTaskOutput `json:"output,omitempty"`
	Error         *magiTaskError  `json:"error,omitempty"`
	CreatedAt     string          `json:"createdAt,omitempty"`
	RequestID     string          `json:"request_id,omitempty"`
	TokenHubUsage *magiUsage      `json:"tokenhub_usage,omitempty"`
	Code          int             `json:"code,omitempty"`
	Message       string          `json:"message,omitempty"`
}

// MagiTaskAdaptor implements TokenHub's MAGI-2 video protocol
// (/v1/wand/magi-video/generation and /v1/wand/magi-video/tasks/{id})
// on ChannelTypeTencent (type 23) while sharing MAGI-2 catalog pricing.
type MagiTaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
	plan        *tasksandai.SubmitPlan
}

func (a *MagiTaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	a.ChannelType = info.ChannelType
	a.apiKey = info.ApiKey
	a.baseURL = resolveBaseURL(info.ApiKey, info.ChannelBaseUrl)
	info.ChannelBaseUrl = a.baseURL
}

func (a *MagiTaskAdaptor) GetModelList() []string {
	return []string{ratio_setting.SandAIMagi2Model}
}

func (a *MagiTaskAdaptor) GetChannelName() string {
	return MagiChannelName
}

func (a *MagiTaskAdaptor) buildPlan(c *gin.Context, info *relaycommon.RelayInfo) (*tasksandai.SubmitPlan, error) {
	plan, err := tasksandai.BuildMagi2Plan(c, info, tasksandai.PlanOptions{
		AllowWatermark:       false,
		DisallowImageToVideo: true,
		RequirePrompt:        true,
		RequireHTTPSMedia:    true,
		AllowUpstreamModel: func(modelName, specID string) bool {
			return strings.TrimSpace(modelName) == "" || strings.TrimSpace(modelName) == specID || IsMagiModel(modelName)
		},
	})
	if err != nil {
		return nil, err
	}
	if 1+len(plan.MediaItems) > tasksandai.MaxContentItems {
		return nil, fmt.Errorf("parts must contain between 1 and %d items", tasksandai.MaxContentItems)
	}
	plan.UpstreamModel = resolveTokenHubMagiUpstreamModel(plan.UpstreamModel)
	return plan, nil
}

func resolveTokenHubMagiUpstreamModel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, ratio_setting.SandAIMagi2Model) {
		return MagiDefaultUpstreamModel
	}
	return trimmed
}

func buildMagiCreateRequest(plan *tasksandai.SubmitPlan) magiCreateRequest {
	parts := make([]magiPart, 0, 1+len(plan.MediaItems))
	parts = append(parts, magiPart{
		Type: "text",
		Text: plan.Prompt,
	})
	for _, item := range plan.MediaItems {
		trimmedURL := strings.TrimSpace(item.URL)
		switch item.Kind {
		case "image_url":
			parts = append(parts, magiPart{
				Type:  "reference_image",
				Image: &magiPartMedia{URL: trimmedURL},
			})
		case "video_url":
			parts = append(parts, magiPart{
				Type:  "reference_video",
				Video: &magiPartMedia{URL: trimmedURL},
			})
		case "audio_url":
			parts = append(parts, magiPart{
				Type:  "reference_audio",
				Audio: &magiPartMedia{URL: trimmedURL},
			})
		}
	}
	audio := plan.GenerateAudio
	return magiCreateRequest{
		Model:         resolveTokenHubMagiUpstreamModel(plan.UpstreamModel),
		Parts:         parts,
		Duration:      plan.Duration,
		AspectRatio:   plan.AspectRatio,
		Resolution:    plan.Resolution,
		EnhancePrompt: plan.EnhancePrompt,
		GenerateAudio: &audio,
		Seed:          plan.Seed,
	}
}

func (a *MagiTaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	plan, err := a.buildPlan(c, info)
	if err != nil {
		var refPrep *relaycommon.ReferenceAssetPrepError
		if errors.As(err, &refPrep) {
			msg := relaycommon.FormatReferenceAssetPrepError(c, info, refPrep)
			return service.TaskErrorWrapperLocal(errors.New(msg), "invalid_reference_media", http.StatusBadRequest)
		}
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	a.plan = plan
	action := constant.TaskActionText2Video
	if plan.Mode == tasksandai.ModeReferenceToVideo {
		action = constant.TaskActionReferenceGenerate
	}
	if info != nil && info.TaskRelayInfo != nil {
		info.Action = action
	}
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model:    info.OriginModelName,
		Prompt:   plan.Prompt,
		Duration: plan.Duration,
	})
	return nil
}

func (a *MagiTaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if base == "" && info != nil {
		base = resolveBaseURL(info.ApiKey, info.ChannelBaseUrl)
	}
	if base == "" {
		return "", errors.New("tokenhub magi video has no upstream base url")
	}
	return base + MagiGeneratePath, nil
}

func (a *MagiTaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	return nil
}

func (a *MagiTaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	plan := a.plan
	if plan == nil {
		var err error
		plan, err = a.buildPlan(c, info)
		if err != nil {
			return nil, err
		}
		a.plan = plan
	}
	if info != nil && strings.TrimSpace(info.UpstreamModelName) != "" {
		plan.UpstreamModel = resolveTokenHubMagiUpstreamModel(info.UpstreamModelName)
	}
	data, err := common.Marshal(buildMagiCreateRequest(plan))
	if err != nil {
		return nil, err
	}
	if len(data) > magiMaxRequestBodyBytes {
		return nil, errors.New("MAGI-2 request payload exceeds maximum size")
	}
	return bytes.NewReader(data), nil
}

func (a *MagiTaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func magiErrorCodeString(raw any) string {
	switch v := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "0" {
			return ""
		}
		return trimmed
	case float64:
		if v != 0 && v == float64(int64(v)) {
			return fmt.Sprintf("%d", int64(v))
		}
	case int:
		if v != 0 {
			return fmt.Sprintf("%d", v)
		}
	case int64:
		if v != 0 {
			return fmt.Sprintf("%d", v)
		}
	}
	return ""
}

func (a *MagiTaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	var parsed magiTaskResponse
	if err := common.Unmarshal(body, &parsed); err != nil {
		return "", body, service.TaskErrorWrapperLocal(errors.New("Upstream video service did not return a valid task response"), "invalid_response", http.StatusBadGateway)
	}
	// Check task ID first: never discard an already-created paid task.
	taskID := tasksandai.ParseTaskID(parsed.ID)
	if tasksandai.ValidTaskID(taskID) {
		video := dto.NewOpenAIVideo()
		video.ID = info.PublicTaskID
		video.TaskID = info.PublicTaskID
		video.Model = info.OriginModelName
		video.CreatedAt = time.Now().Unix()
		c.JSON(http.StatusOK, video)
		return taskID, body, nil
	}
	hasExplicitError := parsed.Code != 0 || (parsed.Error != nil && (magiErrorCodeString(parsed.Error.Code) != "" || strings.TrimSpace(parsed.Error.Message) != ""))
	if hasExplicitError {
		// Record the diagnostic and mark rejected only for definite non-creation
		// error codes (never auto-refund ambiguous 5000/5001/5002 server errors).
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(body)))
		c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		msg, code, status, definiteRejection := SanitizeTokenHubSubmitError("magi", resp.StatusCode, body)
		if definiteRejection {
			c.Set("video_submission_rejected", true)
		}
		return "", body, service.TaskErrorWrapper(errors.New(msg), code, status)
	}
	return "", body, service.TaskErrorWrapperLocal(errors.New("Upstream video service did not return a valid task ID"), "invalid_response", http.StatusBadGateway)
}

// ── Polling ──────────────────────────────────────────────────────────────────

func (a *MagiTaskAdaptor) FetchTask(baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, body, proxy)
}

func (a *MagiTaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, _ := body["task_id"].(string)
	taskID = strings.TrimSpace(taskID)
	if !tasksandai.ValidTaskID(taskID) {
		return nil, errors.New("invalid TokenHub MAGI-2 task ID")
	}
	uri := resolveBaseURL(key, baseURL) + MagiTaskPathPrefix + url.PathEscape(taskID)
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
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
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
		return nil, errors.New("TokenHub MAGI-2 status response is too large")
	}
	var q magiTaskResponse
	if err := common.Unmarshal(data, &q); err != nil {
		return nil, errors.New("invalid TokenHub MAGI-2 status response")
	}
	if q.Code != 0 && strings.TrimSpace(q.Status) == "" {
		return nil, fmt.Errorf("tokenhub magi query failed: %s", taskProviderMessage(q.Message, q.Code))
	}
	if tasksandai.ParseTaskID(q.ID) != taskID {
		return nil, errors.New("TokenHub MAGI-2 task identity mismatch")
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(data)),
	}, nil
}

func (a *MagiTaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	var q magiTaskResponse
	if err := common.Unmarshal(respBody, &q); err != nil {
		return nil, fmt.Errorf("failed to unmarshal tokenhub magi task response: %w", err)
	}
	if q.Code != 0 && strings.TrimSpace(q.Status) == "" {
		return nil, fmt.Errorf("tokenhub magi query failed: %s", taskProviderMessage(q.Message, q.Code))
	}
	taskID := tasksandai.ParseTaskID(q.ID)
	info := &relaycommon.TaskInfo{TaskID: taskID}
	if q.TokenHubUsage != nil && q.TokenHubUsage.TotalTokens > 0 {
		info.TotalTokens = q.TokenHubUsage.TotalTokens
	}
	switch strings.ToLower(strings.TrimSpace(q.Status)) {
	case "queued":
		info.Status = model.TaskStatusSubmitted
		info.Progress = taskcommon.ProgressSubmitted
	case "processing", "running":
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
	case "succeeded":
		if q.Error != nil && (magiErrorCodeString(q.Error.Code) != "" || strings.TrimSpace(q.Error.Message) != "") {
			applyTokenHubMagiFailure(info, magiErrorCodeString(q.Error.Code), q.Error.Message)
			return info, nil
		}
		if q.Output == nil || strings.TrimSpace(q.Output.VideoURL) == "" {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("TokenHub MAGI-2 task succeeded without a video output url")
		}
		videoURL := strings.TrimSpace(q.Output.VideoURL)
		parsed, err := url.Parse(videoURL)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("TokenHub MAGI-2 result has no valid HTTPS video URL")
		}
		info.Status = model.TaskStatusSuccess
		info.Progress = taskcommon.ProgressComplete
		info.Url = videoURL
	case "failed":
		code, msg := "", ""
		if q.Error != nil {
			code = magiErrorCodeString(q.Error.Code)
			msg = q.Error.Message
		}
		applyTokenHubMagiFailure(info, code, msg)
	case "canceled", "cancelled":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.ErrorCode = "video_canceled"
		info.Reason = "Video generation request was canceled"
	default:
		return nil, fmt.Errorf("unknown TokenHub MAGI-2 task status: %s", q.Status)
	}
	return info, nil
}

func applyTokenHubMagiFailure(info *relaycommon.TaskInfo, rawCode, rawMessage string) {
	info.Status = model.TaskStatusFailure
	info.Progress = taskcommon.ProgressComplete
	code := strings.ToLower(strings.TrimSpace(rawCode))
	msg := strings.TrimSpace(common.MaskSensitiveInfo(relaycommon.SanitizePollFailureReason(relaycommon.StripUpstreamRequestID(rawMessage))))
	switch code {
	case "content_policy_violation", "inputsensitivecontentdetected", "outputsensitivecontentdetected", "1300", "1301":
		info.ErrorCode = "content_moderation_rejected"
		if msg == "" {
			msg = "Request or generated output did not pass content moderation"
		}
	case "generation_timeout", "5002":
		info.ErrorCode = "video_generation_timeout"
		if msg == "" {
			msg = "Video generation timed out"
		}
	case "1100", "1101", "1102", "insufficientbalance", "insufficient_credits":
		info.ErrorCode = "upstream_insufficient_balance"
		msg = "Video generation service is temporarily unavailable"
	case "1000", "1001", "1002", "1003", "1004", "1103", "1202", "1203", "1304", "5000", "5001":
		info.ErrorCode = "video_provider_error"
		msg = "Video generation service is temporarily unavailable"
	default:
		if msg == "" {
			msg = "Video generation failed"
		}
	}
	info.Reason = msg
}

// SanitizeTokenHubSubmitError translates a non-2xx or 2xx-error-envelope TokenHub
// submit response (modality: "magi", "previs", or "3d") into sanitized error copy,
// canonical code, effective HTTP status, and whether the upstream definitely
// rejected creation (safe to refund vs ambiguous 5000/5001/5002/5xx).
func SanitizeTokenHubSubmitError(modality string, statusCode int, body []byte) (message, code string, effectiveStatus int, definiteRejection bool) {
	var parsed magiTaskResponse
	_ = common.Unmarshal(body, &parsed)
	errCode := ""
	errMsg := ""
	if parsed.Error != nil {
		errCode = strings.ToLower(strings.TrimSpace(magiErrorCodeString(parsed.Error.Code)))
		errMsg = strings.TrimSpace(parsed.Error.Message)
	}
	if errCode == "" && parsed.Code != 0 {
		errCode = fmt.Sprintf("%d", parsed.Code)
	}
	if errMsg == "" {
		errMsg = strings.TrimSpace(parsed.Message)
	}

	invalidParamCode := "invalid_video_parameters"
	invalidParamMsg := "Invalid MAGI-2 video generation parameters"
	providerErrCode := "video_provider_error"
	serviceNoun := "Video generation service"
	requestNoun := "Video generation request"
	switch strings.ToLower(strings.TrimSpace(modality)) {
	case "3d":
		invalidParamCode = "invalid_request"
		invalidParamMsg = "Invalid Hunyuan 3D generation parameters"
		providerErrCode = "3d_provider_error"
		serviceNoun = "3D generation service"
		requestNoun = "3D generation request"
	case "previs":
		invalidParamMsg = "Invalid WAND Previs generation parameters"
	}

	switch errCode {
	case "1300", "1301", "content_policy_violation":
		return "Request did not pass content moderation", "content_moderation_rejected", http.StatusBadRequest, true
	case "1200", "1201":
		clean := strings.TrimSpace(common.MaskSensitiveInfo(relaycommon.SanitizePollFailureReason(relaycommon.StripUpstreamRequestID(errMsg))))
		if clean == "" {
			clean = invalidParamMsg
		}
		return clean, invalidParamCode, http.StatusBadRequest, true
	case "1302", "1303":
		return serviceNoun + " is temporarily busy; please retry shortly", "upstream_crowded", http.StatusTooManyRequests, true
	case "1000", "1001", "1002", "1003", "1004", "1100", "1101", "1102", "1103", "1202", "1203", "1304":
		// Map account/auth/arrears/route/IP-policy failures to 502 so callers
		// never see misleading 404/429 and channel error handling still runs
		// (unlike genuine 1302/1303 rate limits which skip shared-channel ban).
		return serviceNoun + " is temporarily unavailable", providerErrCode, http.StatusBadGateway, true
	case "5000", "5001", "5002":
		if statusCode >= 500 {
			return serviceNoun + " is temporarily unavailable", providerErrCode, statusCode, false
		}
		return serviceNoun + " is temporarily unavailable", providerErrCode, http.StatusBadGateway, false
	}

	if statusCode == http.StatusTooManyRequests {
		return serviceNoun + " is temporarily busy; please retry shortly", "upstream_crowded", http.StatusTooManyRequests, true
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden || statusCode == http.StatusNotFound {
		return serviceNoun + " is temporarily unavailable", providerErrCode, http.StatusBadGateway, true
	}
	if statusCode >= 500 {
		return serviceNoun + " is temporarily unavailable", providerErrCode, statusCode, false
	}
	if statusCode == http.StatusBadRequest || statusCode == http.StatusUnprocessableEntity {
		clean := strings.TrimSpace(common.MaskSensitiveInfo(relaycommon.SanitizePollFailureReason(relaycommon.StripUpstreamRequestID(errMsg))))
		if clean == "" {
			clean = invalidParamMsg
		}
		return clean, invalidParamCode, statusCode, true
	}
	return requestNoun + " could not be completed", providerErrCode, http.StatusBadGateway, false
}

// SanitizeMagiSubmitError translates a non-2xx or 2xx-error-envelope TokenHub
// MAGI-2 submit response into clean, sanitized error copy, canonical code, and
// effective HTTP status without leaking upstream JSON envelopes, request_id
// values, or provider hostnames into user replies or persisted task.FailReason.
// Raw provider bodies stay in service.VideoProviderDiagnosticKey for operators.
func SanitizeMagiSubmitError(statusCode int, body []byte) (message, code string, effectiveStatus int) {
	msg, c, status, _ := SanitizeTokenHubSubmitError("magi", statusCode, body)
	return msg, c, status
}

// ── Billing ──────────────────────────────────────────────────────────────────

func (a *MagiTaskAdaptor) EstimateBilling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil {
		return nil
	}
	if c != nil && a.plan.Duration > 0 {
		c.Set("video_second_billing", map[string]any{
			"billing_mode":   "video_seconds",
			"resolution":     a.plan.Resolution,
			"output_seconds": float64(a.plan.Duration),
			"currency":       "CNY",
			"per_second_cny": a.plan.Cost / float64(a.plan.Duration),
		})
	}
	return map[string]float64{"billable_units": a.plan.Cost}
}

func (a *MagiTaskAdaptor) AdjustBillingOnSubmit(_ *relaycommon.RelayInfo, _ []byte) map[string]float64 {
	return nil
}

func (a *MagiTaskAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	return 0
}

// ── OpenAI video projection ──────────────────────────────────────────────────

func (a *MagiTaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	v := dto.NewOpenAIVideo()
	v.ID = task.TaskID
	v.TaskID = task.TaskID
	v.Model = task.Properties.OriginModelName
	v.Status = task.Status.ToVideoStatus()
	v.CreatedAt = task.CreatedAt
	v.CompletedAt = task.UpdatedAt
	v.SetProgressStr(task.Progress)
	if task.Status == model.TaskStatusSuccess {
		v.SetMetadata("url", taskcommon.BuildProxyURL(task.TaskID))
	}
	if task.Status == model.TaskStatusFailure {
		fallbackCode := strings.TrimSpace(task.PrivateData.FailureErrorCode)
		if fallbackCode == "" {
			fallbackCode = "video_generation_failed"
		}
		msg, code := relaycommon.NormalizeTaskPublicError(task.FailReason, fallbackCode)
		v.Error = &dto.OpenAIVideoError{Code: code, Message: msg}
	}
	return common.Marshal(v)
}
