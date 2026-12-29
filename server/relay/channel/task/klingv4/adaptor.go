package klingv4

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	KlingConcurrencyLimitCode = 1303
)

var (
	validKlingTaskIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

	klingIsOverseasEndpoint = func(rawURL string) bool {
		u, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil {
			return false
		}
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		return strings.Contains(host, "singapore") || strings.Contains(host, "global") || strings.Contains(host, "-sg")
	}
	klingLookupCachedBridge = service.LookupCachedOverseasReferenceMediaURL
	klingBridgeOverseasURL  = service.BridgeOverseasReferenceMediaURL
)

func validTaskID(id string) bool {
	return validKlingTaskIDRe.MatchString(strings.TrimSpace(id))
}

type TaskAdaptor struct {
	taskcommon.BaseBilling
	baseURL string
	apiKey  string
	plan    *SubmitPlan
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	base := strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeKlingV4]
	}
	a.baseURL = base
	a.apiKey = info.ApiKey
}

func (a *TaskAdaptor) GetModelList() []string {
	return []string{Model, FlashModel, Model45Preview}
}

func (a *TaskAdaptor) GetChannelName() string {
	return "KlingV4"
}

func (a *TaskAdaptor) resolvedBaseURL(info *relaycommon.RelayInfo) string {
	base := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if base == "" && info != nil {
		base = strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	}
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeKlingV4]
	}
	return base
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	p, err := buildPlan(c, info)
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
		if hasLastFrame(p.Images) {
			action = constant.TaskActionFirstTailGenerate
		} else {
			action = constant.TaskActionImage2Video
		}
	case modeReferenceToVideo:
		action = constant.TaskActionReferenceGenerate
	case modeDraftToVideo:
		action = constant.TaskActionGenerate
	}
	info.Action = action
	reqDur := p.ReserveDuration
	if reqDur <= 0 {
		reqDur = p.Duration
	}
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model:    info.OriginModelName,
		Prompt:   p.Prompt,
		Duration: reqDur,
	})
	return nil
}

func hasLastFrame(images []MediaInput) bool {
	for _, img := range images {
		if img.Role == "last_frame" {
			return true
		}
	}
	return false
}

func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if a.plan != nil {
		return a.resolvedBaseURL(info) + a.plan.requestPath(), nil
	}
	if info == nil {
		return "", fmt.Errorf("Kling 4.0 relay info is missing")
	}
	upstreamModel, _, err := resolveKlingV4UpstreamModel(info.OriginModelName, info.UpstreamModelName)
	if err != nil {
		return "", err
	}
	path := fmt.Sprintf("/omni-video/%s", upstreamModel)
	switch info.Action {
	case constant.TaskActionText2Video:
		path = fmt.Sprintf("/text-to-video/%s", upstreamModel)
	case constant.TaskActionImage2Video, constant.TaskActionFirstTailGenerate:
		path = fmt.Sprintf("/image-to-video/%s", upstreamModel)
	case constant.TaskActionGenerate:
		if upstreamModel != Model45Preview {
			return "", fmt.Errorf("%s does not support action %q", upstreamModel, info.Action)
		}
		path = fmt.Sprintf("/draft-to-video/%s", upstreamModel)
	default:
		if upstreamModel == Model45Preview {
			return "", fmt.Errorf("Kling 4.5 Preview does not support action %q", info.Action)
		}
	}
	return a.resolvedBaseURL(info) + path, nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	setHeaders(req, a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	return nil
}

func setHeaders(req *http.Request, key string) {
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(key))
	req.Header.Set("Accept", "application/json")
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	if a.plan == nil {
		p, err := buildPlan(c, info)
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
		return nil, fmt.Errorf("Kling 4.0 request payload exceeds 64 MB limit")
	}
	return bytes.NewReader(data), nil
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	if body == nil || !klingIsOverseasEndpoint(a.resolvedBaseURL(info)) {
		return channel.DoTaskApiRequest(a, c, info, body)
	}
	payload, err := io.ReadAll(io.LimitReader(body, MaxRequestBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(payload) > MaxRequestBodyBytes {
		return nil, fmt.Errorf("Kling 4.0 request payload exceeds maximum size")
	}
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}

	payload, _ = rewriteOverseasContentURLs(ctx, payload, func(reqCtx context.Context, rawURL string) (string, error) {
		if bridged, ok := klingLookupCachedBridge(reqCtx, rawURL); ok {
			return bridged, nil
		}
		return "", nil
	})

	resp, err := channel.DoTaskApiRequest(a, c, info, bytes.NewReader(payload))
	if err != nil || resp == nil {
		return resp, err
	}
	if resp.StatusCode != http.StatusBadRequest {
		return resp, nil
	}
	respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(respBytes))
	if readErr != nil ||
		strings.TrimSpace(gjson.GetBytes(respBytes, "data.id").String()) != "" ||
		!isReferenceDownloadFailureBody(respBytes) {
		return resp, nil
	}
	bridgedPayload, changed := rewriteOverseasContentURLs(ctx, payload, klingBridgeOverseasURL)
	if !changed {
		return resp, nil
	}
	return channel.DoTaskApiRequest(a, c, info, bytes.NewReader(bridgedPayload))
}

func isReferenceDownloadFailureBody(body []byte) bool {
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "output") || strings.Contains(lower, "result") {
		return false
	}
	hasDownload := strings.Contains(lower, "download") || strings.Contains(lower, "fetch") || strings.Contains(lower, "timeout")
	return hasDownload && (strings.Contains(lower, "timeout") || strings.Contains(lower, "timed out") || strings.Contains(lower, "unreachable") || strings.Contains(lower, "failed to download") || strings.Contains(lower, "download failed"))
}

func rewriteOverseasContentURLs(ctx context.Context, body []byte, resolver func(context.Context, string) (string, error)) ([]byte, bool) {
	if len(body) == 0 || resolver == nil || !gjson.ValidBytes(body) {
		return body, false
	}
	items := gjson.GetBytes(body, "contents")
	if !items.Exists() || !items.IsArray() {
		return body, false
	}
	updated := body
	changed := false
	seen := map[string]string{}
	for idx, elem := range items.Array() {
		typ := elem.Get("type").String()
		if typ == "prompt" || typ == "element" || typ == "voice" {
			continue
		}
		path := fmt.Sprintf("contents.%d.url", idx)
		raw := strings.TrimSpace(gjson.GetBytes(updated, path).String())
		if !strings.HasPrefix(raw, "https://") {
			continue
		}
		bridged, ok := seen[raw]
		if !ok {
			res, err := resolver(ctx, raw)
			if err != nil {
				common.SysLog(fmt.Sprintf("klingv4 r2 bridge failed: %v", err))
				seen[raw] = ""
				continue
			}
			bridged = strings.TrimSpace(res)
			seen[raw] = bridged
		}
		if bridged != "" && bridged != raw {
			if next, err := sjson.SetBytes(updated, path, bridged); err == nil {
				updated = next
				changed = true
			}
		}
	}
	return updated, changed
}

type createResponse struct {
	Code      int    `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
	Data      struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"data"`
}

type pollTaskOutput struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	URL       string          `json:"url,omitempty"`
	Duration  json.RawMessage `json:"duration,omitempty"`
	ExpiresAt int64           `json:"expires_at,omitempty"`
}

type pollTaskUsage struct {
	InputDuration  json.RawMessage `json:"input_duration,omitempty"`
	OutputDuration json.RawMessage `json:"output_duration,omitempty"`
}

type pollTaskItem struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	Message       string `json:"message"`
	TaskStatusMsg string `json:"task_status_msg,omitempty"`
	FailReason    string `json:"fail_reason,omitempty"`
	Error         *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Outputs []pollTaskOutput `json:"outputs,omitempty"`
	Usage   *pollTaskUsage   `json:"usage,omitempty"`
}

type pollResponse struct {
	Code      int            `json:"code"`
	Message   string         `json:"message"`
	RequestID string         `json:"request_id,omitempty"`
	Data      []pollTaskItem `json:"data"`
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(body)))
		c.Set(service.VideoProviderStatusKey, resp.StatusCode)
	}
	// HTTP 5xx / 408 outcomes are ambiguous: never mark video_submission_rejected
	// so deferred dispatch does not auto-refund or double-create.
	if resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusRequestTimeout {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Upstream video service returned HTTP %d", resp.StatusCode), "upstream_server_error", http.StatusBadGateway)
	}
	isDefinitive4xx := func(status int) bool {
		return status >= http.StatusBadRequest && status < http.StatusInternalServerError &&
			status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
	}
	clientStatusFor4xx := func(status int) int {
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return http.StatusBadGateway
		}
		return status
	}
	var parsed createResponse
	if err != nil || common.Unmarshal(body, &parsed) != nil {
		if resp.StatusCode == http.StatusTooManyRequests {
			c.Set("video_submission_rejected", true)
			return "", nil, service.TaskErrorWrapper(fmt.Errorf("Kling 4.0 rate limit reached (HTTP 429)"), "rate_limit_exceeded", http.StatusTooManyRequests)
		}
		if isDefinitive4xx(resp.StatusCode) {
			c.Set("video_submission_rejected", true)
			return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Kling 4.0 rejected submission (HTTP %d)", resp.StatusCode), "video_submit_failed", clientStatusFor4xx(resp.StatusCode))
		}
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Upstream video service did not return a valid task response"), "invalid_response", http.StatusBadGateway)
	}
	if constant.IsKlingAmbiguousServerCode(parsed.Code) {
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(body)))
		c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Kling 4.0 upstream server error (code %d)", parsed.Code), "upstream_server_error", http.StatusBadGateway)
	}
	if (resp.StatusCode == http.StatusTooManyRequests || constant.IsKlingRetryableFailoverCode(parsed.Code)) && strings.TrimSpace(parsed.Data.ID) == "" {
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(body)))
		c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		c.Set("video_submission_rejected", true)
		code := parsed.Code
		if code == 0 {
			code = KlingConcurrencyLimitCode
		}
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("Kling 4.0 capacity/rate limit reached (code %d)", code), "rate_limit_exceeded", http.StatusTooManyRequests)
	}
	if parsed.Code != 0 {
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(body)))
		c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		c.Set("video_submission_rejected", true)
		status := http.StatusBadRequest
		switch parsed.Code {
		case 1000, 1001, 1002, 1003, 1004, 1103, 1305:
			status = http.StatusBadGateway
		}
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Kling 4.0 rejected submission (code %d)", parsed.Code), "video_submit_failed", status)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		if isDefinitive4xx(resp.StatusCode) {
			c.Set("video_submission_rejected", true)
			return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Kling 4.0 rejected submission (HTTP %d)", resp.StatusCode), "video_submit_failed", clientStatusFor4xx(resp.StatusCode))
		}
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Upstream video service returned HTTP %d", resp.StatusCode), "video_submit_failed", http.StatusBadGateway)
	}
	taskID := strings.TrimSpace(parsed.Data.ID)
	if !validTaskID(taskID) {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Upstream video service did not return a valid task ID"), "invalid_response", http.StatusBadGateway)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.Data.Status))
	if status != "" && status != "submitted" && status != "processing" && status != "succeeded" {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Upstream video service returned unexpected initial status %q", status), "video_submit_failed", http.StatusBadGateway)
	}
	video := dto.NewOpenAIVideo()
	video.ID = info.PublicTaskID
	video.TaskID = info.PublicTaskID
	video.Model = info.OriginModelName
	video.CreatedAt = time.Now().Unix()
	c.JSON(http.StatusOK, video)
	return taskID, body, nil
}

func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil {
		return nil
	}
	billSec := a.plan.ReserveDuration
	if billSec <= 0 {
		billSec = a.plan.Duration
	}
	totalSeconds := float64(billSec)
	if a.plan.InputVideoSeconds > 0 {
		totalSeconds = math.Max(float64(billSec)*2, a.plan.InputVideoSeconds+float64(billSec))
	}
	currency := "CNY"
	if info != nil && info.WalletMarket == model.WalletMarketGlobal {
		currency = "USD"
	}
	billing := map[string]any{
		"billing_mode":        "kling_v4_seconds",
		"resolution":          a.plan.Resolution,
		"dynamic_range":       a.plan.DynamicRange,
		"output_seconds":      float64(billSec),
		"input_video_seconds": a.plan.InputVideoSeconds,
		"total_seconds":       totalSeconds,
		"currency":            currency,
	}
	if currency == "USD" {
		billing["output_price_usd"] = a.plan.OutputRateCNY
		billing["video_input_price_usd"] = a.plan.VideoInputRateCNY
		billing["hdr_price_usd"] = a.plan.HDRRateCNY
	} else {
		billing["output_price_cny"] = a.plan.OutputRateCNY
		billing["video_input_price_cny"] = a.plan.VideoInputRateCNY
		billing["hdr_price_cny"] = a.plan.HDRRateCNY
	}
	if a.plan.Duration == -1 || a.plan.Mode == modeDraftToVideo {
		billing["smart_duration"] = true
	}
	if billSec > 0 {
		if currency == "USD" {
			billing["per_second_usd"] = a.plan.Cost / float64(billSec)
		} else {
			billing["per_second_cny"] = a.plan.Cost / float64(billSec)
		}
	}
	reserveCost := a.plan.Cost
	// When referencing Kling elements, up to 3 elements may be video-character
	// elements (3-8s each, within the official 30s / Flash 20s total input video
	// cap) billed at max(output*2, totalInput+output) * inputRate. Reserve up to
	// that worst-case input ceiling for all element requests (including
	// video+element combinations); settlement uses Kling's actual
	// usage.input_duration and automatically refunds the unused buffer.
	if len(a.plan.Elements) > 0 && a.plan.VideoInputRateCNY > 0 {
		maxTotalInput := MaxVideoDurationSeconds
		if a.plan.IsFlash {
			maxTotalInput = MaxFlashVideoDurationSec
		}
		videoElemSlots := len(a.plan.Elements)
		if videoElemSlots > 3 {
			videoElemSlots = 3
		}
		worstInput := math.Min(maxTotalInput, a.plan.InputVideoSeconds+float64(videoElemSlots)*8.0)
		hdrCost := 0.0
		if a.plan.DynamicRange == "hdr" {
			hdrCost = float64(a.plan.Duration) * a.plan.HDRRateCNY
		}
		worstTotalSec := math.Max(float64(a.plan.Duration)*2, worstInput+float64(a.plan.Duration))
		ceiling := worstTotalSec*a.plan.VideoInputRateCNY + hdrCost
		if ceiling > reserveCost {
			reserveCost = ceiling
		}
	}
	c.Set("video_second_billing", billing)
	return map[string]float64{"billable_units": reserveCost}
}

func (a *TaskAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}

func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	id, _ := body["task_id"].(string)
	if !validTaskID(id) {
		return nil, fmt.Errorf("invalid Kling 4.0 task ID")
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	resolvedBase := strings.TrimRight(strings.TrimSpace(base), "/")
	if resolvedBase == "" {
		resolvedBase = constant.ChannelBaseURLs[constant.ChannelTypeKlingV4]
	}
	uri := resolvedBase + "/tasks?task_ids=" + url.QueryEscape(id)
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
		return nil, fmt.Errorf("Kling 4.0 status response is too large")
	}
	var parsed pollResponse
	if err := common.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("invalid Kling 4.0 status response")
	}
	if parsed.Code != 0 {
		return nil, fmt.Errorf("Kling 4.0 status query error (code %d)", parsed.Code)
	}
	if len(parsed.Data) == 0 || strings.TrimSpace(parsed.Data[0].ID) != id {
		return nil, fmt.Errorf("Kling 4.0 task identity mismatch")
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(data)),
	}, nil
}

func (a *TaskAdaptor) ParseTaskResult(data []byte) (*relaycommon.TaskInfo, error) {
	var parsed pollResponse
	if err := common.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	if parsed.Code != 0 {
		return nil, fmt.Errorf("Kling 4.0 poll error code %d", parsed.Code)
	}
	if len(parsed.Data) == 0 {
		return nil, fmt.Errorf("Kling 4.0 poll response missing task item")
	}
	item := parsed.Data[0]
	info := &relaycommon.TaskInfo{TaskID: strings.TrimSpace(item.ID)}
	switch strings.ToLower(strings.TrimSpace(item.Status)) {
	case "submitted":
		info.Status = model.TaskStatusSubmitted
		info.Progress = taskcommon.ProgressSubmitted
	case "processing":
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
	case "succeeded":
		videoURL := ""
		var outputDurationRaw json.RawMessage
		for _, out := range item.Outputs {
			if strings.EqualFold(strings.TrimSpace(out.Type), "video") && strings.TrimSpace(out.URL) != "" {
				videoURL = strings.TrimSpace(out.URL)
				outputDurationRaw = out.Duration
				break
			}
		}
		if videoURL == "" {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("Kling 4.0 task succeeded without a video output")
		}
		info.Status = model.TaskStatusSuccess
		info.Progress = taskcommon.ProgressComplete
		info.Url = videoURL
		if item.Usage != nil {
			if outSec, ok := parseDurationNumber(item.Usage.OutputDuration); ok && outSec > 0 {
				v := outSec
				info.BillableOutputSeconds = &v
				info.BillableSeconds = outSec
			}
			if inSec, ok := parseDurationNumber(item.Usage.InputDuration); ok && inSec >= 0 {
				v := inSec
				info.BillableInputSeconds = &v
			}
		}
		if info.BillableOutputSeconds == nil {
			if outSec, ok := parseDurationNumber(outputDurationRaw); ok && outSec > 0 {
				v := outSec
				info.BillableOutputSeconds = &v
				info.BillableSeconds = outSec
			}
		}
	case "failed":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		msg := ""
		if item.Error != nil {
			msg = strings.TrimSpace(item.Error.Message)
		}
		if msg == "" {
			for _, cand := range []string{item.Message, item.TaskStatusMsg, item.FailReason} {
				if trimmed := strings.TrimSpace(cand); trimmed != "" {
					msg = trimmed
					break
				}
			}
		}
		if msg == "" {
			msg = "Kling 4.0 video generation failed"
		}
		info.Reason = msg
	default:
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
	}
	return info, nil
}

func parseDurationNumber(raw json.RawMessage) (float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var num float64
	if json.Unmarshal(trimmed, &num) == nil && !math.IsNaN(num) && !math.IsInf(num, 0) {
		return num, true
	}
	var str string
	if json.Unmarshal(trimmed, &str) == nil {
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(str), 64); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
			return parsed, true
		}
	}
	return 0, false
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
