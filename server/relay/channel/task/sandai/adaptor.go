package sandai

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	sandaiIsOverseasEndpoint = func(rawURL string) bool { return !service.IsDomesticSandAIEndpoint(rawURL) }
	sandaiLookupCachedBridge = service.LookupCachedOverseasReferenceMediaURL
	sandaiBridgeOverseasURL  = service.BridgeOverseasReferenceMediaURL
)

func arkBaseURL(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeSandAI]
	}
	if strings.HasSuffix(strings.ToLower(base), ArkBasePath) {
		return base
	}
	return base + ArkBasePath
}

type TaskAdaptor struct {
	taskcommon.BaseBilling
	baseURL string
	apiKey  string
	plan    *submitPlan
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	base := strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeSandAI]
	}
	a.baseURL = base
	a.apiKey = info.ApiKey
}

func (a *TaskAdaptor) GetModelList() []string {
	return []string{Model}
}

func (a *TaskAdaptor) GetChannelName() string {
	return "SandAI"
}

func (a *TaskAdaptor) resolvedBaseURL(info *relaycommon.RelayInfo) string {
	base := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if base == "" && info != nil {
		base = strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	}
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeSandAI]
	}
	return base
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	p, err := buildPlan(c, info, a.resolvedBaseURL(info))
	if err != nil {
		var refPrep *relaycommon.ReferenceAssetPrepError
		if errors.As(err, &refPrep) {
			msg := relaycommon.FormatReferenceAssetPrepError(c, info, refPrep)
			return service.TaskErrorWrapperLocal(errors.New(msg), "invalid_reference_media", http.StatusBadRequest)
		}
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	a.plan = p
	action := constant.TaskActionText2Video
	switch p.Mode {
	case modeImageToVideo:
		action = constant.TaskActionImage2Video
	case modeReferenceToVideo:
		action = constant.TaskActionReferenceGenerate
	}
	info.Action = action
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model:    info.OriginModelName,
		Prompt:   p.Prompt,
		Duration: p.Duration,
	})
	return nil
}

func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return arkBaseURL(a.resolvedBaseURL(info)) + TasksPath, nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	setHeaders(req, a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	return nil
}

func setHeaders(req *http.Request, key string) {
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	if a.plan == nil {
		p, err := buildPlan(c, info, a.resolvedBaseURL(info))
		if err != nil {
			return nil, err
		}
		a.plan = p
	}
	data, err := common.Marshal(a.plan.requestBody())
	if err != nil {
		return nil, err
	}
	if len(data) > MaxRequestBodyBytes {
		return nil, fmt.Errorf("Sand AI request payload exceeds 64 MB limit")
	}
	return bytes.NewReader(data), nil
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	if body == nil || !sandaiIsOverseasEndpoint(a.resolvedBaseURL(info)) {
		return channel.DoTaskApiRequest(a, c, info, body)
	}
	payload, err := io.ReadAll(io.LimitReader(body, MaxRequestBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(payload) > MaxRequestBodyBytes {
		return nil, fmt.Errorf("Sand AI request payload exceeds maximum size")
	}
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}

	payload, _ = rewriteOverseasContentURLs(ctx, payload, func(reqCtx context.Context, rawURL string) (string, error) {
		if bridged, ok := sandaiLookupCachedBridge(reqCtx, rawURL); ok {
			return bridged, nil
		}
		return "", nil
	})

	resp, err := channel.DoTaskApiRequest(a, c, info, bytes.NewReader(payload))
	if err != nil || resp == nil {
		return resp, err
	}
	if !shouldRetryReferenceDownload(resp.StatusCode) {
		return resp, nil
	}

	respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(respBytes))
	if readErr != nil ||
		strings.TrimSpace(gjson.GetBytes(respBytes, "id").String()) != "" ||
		strings.TrimSpace(gjson.GetBytes(respBytes, "details.generation_id").String()) != "" ||
		!isReferenceDownloadFailureBody(respBytes) {
		return resp, nil
	}

	bridgedPayload, changed := rewriteOverseasContentURLs(ctx, payload, sandaiBridgeOverseasURL)
	if !changed {
		return resp, nil
	}
	return channel.DoTaskApiRequest(a, c, info, bytes.NewReader(bridgedPayload))
}

func shouldRetryReferenceDownload(statusCode int) bool {
	// Sand AI task creation is not idempotent: only bridge and resubmit after an
	// explicit HTTP 400 download-rejection proving no generation task was created.
	return statusCode == http.StatusBadRequest
}

func isReferenceDownloadFailureBody(body []byte) bool {
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "output") || strings.Contains(lower, "result") {
		return false
	}
	if strings.Contains(lower, "image_unavailable") || strings.Contains(lower, "media_unavailable") {
		return true
	}
	hasDownloadSignal := strings.Contains(lower, "failed to download") ||
		strings.Contains(lower, "download failed") ||
		strings.Contains(lower, "downloadfailed") ||
		strings.Contains(lower, "timeout while downloading") ||
		strings.Contains(lower, "could not fetch") ||
		strings.Contains(lower, "unable to fetch") ||
		strings.Contains(lower, "cannot download") ||
		strings.Contains(lower, "download error")
	if !hasDownloadSignal {
		return false
	}
	return strings.Contains(lower, "timeout") ||
		strings.Contains(lower, "timed out") ||
		strings.Contains(lower, "deadline exceeded") ||
		strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "unreachable")
}

func rewriteOverseasContentURLs(
	ctx context.Context,
	body []byte,
	resolver func(context.Context, string) (string, error),
) ([]byte, bool) {
	if len(body) == 0 || resolver == nil || !gjson.ValidBytes(body) {
		return body, false
	}
	items := gjson.GetBytes(body, "content")
	if !items.Exists() || !items.IsArray() {
		return body, false
	}
	updated := body
	changed := false
	resolved := map[string]string{}

	resolveOne := func(rawURL string) string {
		trimmed := strings.TrimSpace(rawURL)
		if trimmed == "" || !strings.HasPrefix(trimmed, "https://") {
			return ""
		}
		if cached, seen := resolved[trimmed]; seen {
			return cached
		}
		bridged, err := resolver(ctx, trimmed)
		if err != nil {
			common.SysLog(fmt.Sprintf("sandai r2 bridge failed: %v", err))
			resolved[trimmed] = ""
			return ""
		}
		bridged = strings.TrimSpace(bridged)
		resolved[trimmed] = bridged
		if bridged != "" && bridged != trimmed {
			return bridged
		}
		return ""
	}

	for idx, elem := range items.Array() {
		kind := elem.Get("type").String()
		if kind != "image_url" && kind != "video_url" && kind != "audio_url" {
			continue
		}
		path := fmt.Sprintf("content.%d.%s.url", idx, kind)
		urlRes := gjson.GetBytes(updated, path)
		if !urlRes.Exists() || urlRes.Type != gjson.String {
			continue
		}
		if bridged := resolveOne(urlRes.String()); bridged != "" {
			if next, err := sjson.SetBytes(updated, path, bridged); err == nil {
				updated = next
				changed = true
			}
		}
	}
	return updated, changed
}

type arkTaskResponse struct {
	ID      json.RawMessage `json:"id"`
	Model   string          `json:"model,omitempty"`
	Status  string          `json:"status,omitempty"`
	Content *struct {
		VideoURL string `json:"video_url"`
	} `json:"content,omitempty"`
	Error *struct {
		Code    string `json:"code"`
		Type    string `json:"type,omitempty"`
		Param   string `json:"param,omitempty"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Duration int `json:"duration,omitempty"`
}

func ParseTaskID(raw json.RawMessage) string {
	return parseTaskID(raw)
}

func parseTaskID(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var asString string
	if common.Unmarshal(trimmed, &asString) == nil {
		return strings.TrimSpace(asString)
	}
	var asInt int64
	if common.Unmarshal(trimmed, &asInt) == nil && asInt > 0 {
		return strconv.FormatInt(asInt, 10)
	}
	return ""
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var q arkTaskResponse
	if err != nil || common.Unmarshal(body, &q) != nil {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Upstream video service did not return a valid task response"), "invalid_response", http.StatusBadGateway)
	}
	taskID := parseTaskID(q.ID)
	if !validTaskID(taskID) {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Upstream video service did not return a valid task ID"), "invalid_response", http.StatusBadGateway)
	}
	validHTTP := resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusAccepted
	status := strings.ToLower(strings.TrimSpace(q.Status))
	if !validHTTP || q.Error != nil || (status != "" && status != "queued" && status != "running" && status != "processing" && status != "succeeded") {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Upstream video service did not accept the video generation request"), "video_submit_failed", http.StatusBadGateway)
	}
	video := dto.NewOpenAIVideo()
	video.ID = info.PublicTaskID
	video.TaskID = info.PublicTaskID
	video.Model = info.OriginModelName
	video.CreatedAt = time.Now().Unix()
	c.JSON(http.StatusOK, video)
	return taskID, body, nil
}

func (a *TaskAdaptor) EstimateBilling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil {
		return nil
	}
	c.Set("video_second_billing", map[string]any{
		"billing_mode":   "video_seconds",
		"resolution":     a.plan.Resolution,
		"output_seconds": float64(a.plan.Duration),
		"currency":       "CNY",
		"per_second_cny": a.plan.Cost / float64(a.plan.Duration),
	})
	return map[string]float64{"billable_units": a.plan.Cost}
}

func (a *TaskAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}

func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	id, _ := body["task_id"].(string)
	if !validTaskID(id) {
		return nil, fmt.Errorf("invalid Sand AI task ID")
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	uri := arkBaseURL(base) + TasksPath + "/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	setHeaders(req, key)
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
		return nil, fmt.Errorf("Sand AI status response is too large")
	}
	var q arkTaskResponse
	if err := common.Unmarshal(data, &q); err != nil {
		return nil, fmt.Errorf("invalid Sand AI status response")
	}
	if parseTaskID(q.ID) != id {
		return nil, fmt.Errorf("Sand AI task identity mismatch")
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(data)),
	}, nil
}

func (a *TaskAdaptor) ParseTaskResult(data []byte) (*relaycommon.TaskInfo, error) {
	var q arkTaskResponse
	if err := common.Unmarshal(data, &q); err != nil {
		return nil, err
	}
	taskID := parseTaskID(q.ID)
	info := &relaycommon.TaskInfo{TaskID: taskID}
	switch strings.ToLower(strings.TrimSpace(q.Status)) {
	case "queued":
		info.Status = model.TaskStatusSubmitted
		info.Progress = taskcommon.ProgressSubmitted
	case "running", "processing":
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
	case "succeeded":
		if q.Error != nil && (strings.TrimSpace(q.Error.Code) != "" || strings.TrimSpace(q.Error.Message) != "") {
			applyArkTaskFailure(info, q.Error.Code, q.Error.Message)
			return info, nil
		}
		if q.Content == nil || strings.TrimSpace(q.Content.VideoURL) == "" {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("Sand AI task succeeded without a video result")
		}
		videoURL := strings.TrimSpace(q.Content.VideoURL)
		u, err := url.Parse(videoURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("Sand AI result has no valid HTTPS video URL")
		}
		info.Status = model.TaskStatusSuccess
		info.Progress = taskcommon.ProgressComplete
		info.Url = videoURL
	case "failed":
		code, msg := "", ""
		if q.Error != nil {
			code = q.Error.Code
			msg = q.Error.Message
		}
		applyArkTaskFailure(info, code, msg)
	case "expired":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.ErrorCode = "video_generation_timeout"
		if q.Error != nil && strings.TrimSpace(q.Error.Message) != "" {
			info.Reason = strings.TrimSpace(q.Error.Message)
		} else {
			info.Reason = "Video generation task expired"
		}
	case "cancelled", "canceled":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.ErrorCode = "video_canceled"
		info.Reason = "Video generation request was canceled"
	default:
		return nil, fmt.Errorf("unknown Sand AI task status: %s", q.Status)
	}
	return info, nil
}

func applyArkTaskFailure(info *relaycommon.TaskInfo, rawCode, rawMessage string) {
	info.Status = model.TaskStatusFailure
	info.Progress = taskcommon.ProgressComplete
	code := strings.ToLower(strings.TrimSpace(rawCode))
	msg := strings.TrimSpace(rawMessage)
	switch code {
	case "inputsensitivecontentdetected", "outputsensitivecontentdetected", "content_policy_violation":
		info.ErrorCode = "content_moderation_rejected"
		if msg == "" {
			msg = "Request or generated output did not pass content moderation"
		}
	case "generation_timeout":
		info.ErrorCode = "video_generation_timeout"
		if msg == "" {
			msg = "Video generation timed out"
		}
	case "insufficientbalance", "insufficient_credits":
		info.ErrorCode = "upstream_insufficient_balance"
		msg = "Video generation service is temporarily unavailable"
	default:
		if msg == "" {
			msg = "Video generation failed"
		}
	}
	info.Reason = msg
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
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

func ValidTaskID(id string) bool {
	return validTaskID(id)
}

func validTaskID(id string) bool {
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
