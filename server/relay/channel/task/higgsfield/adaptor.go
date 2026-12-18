package higgsfield

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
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
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	higgsfieldIsOverseasEndpoint = defaultIsOverseasEndpoint
	higgsfieldLookupCachedBridge = func(context.Context, string) (string, bool) { return "", false }
	higgsfieldBridgeOverseasURL  = service.BridgeOverseasReferenceMediaURL
)

func defaultIsOverseasEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || host == "localhost" || net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return false
	}
	for _, suffix := range []string{".local", ".localhost", ".internal", ".lan", ".home", ".test", ".invalid", ".cn", ".myqcloud.com", ".tencentcos.cn"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

var higgsfieldReferenceJSONFields = [...]string{
	"image_url",
	"end_image_url",
	"image_urls",
	"video_urls",
	"audio_urls",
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
		base = constant.ChannelBaseURLs[constant.ChannelTypeHiggsfield]
	}
	a.baseURL = base
	a.apiKey = info.ApiKey
}

func (a *TaskAdaptor) GetModelList() []string {
	return []string{Model}
}

func (a *TaskAdaptor) GetChannelName() string {
	return "Higgsfield"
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
	base := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if base == "" && info != nil {
		base = strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	}
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeHiggsfield]
	}
	mode := modeTextToVideo
	if a.plan != nil && a.plan.Mode != "" {
		mode = a.plan.Mode
	} else if info != nil && info.TaskRelayInfo != nil {
		switch info.Action {
		case constant.TaskActionImage2Video:
			mode = modeImageToVideo
		case constant.TaskActionReferenceGenerate:
			mode = modeReferenceToVideo
		}
	}
	return base + "/" + EndpointPrefix + "/" + mode, nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	setHeaders(req, a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	if info != nil && info.TaskRelayInfo != nil && strings.TrimSpace(info.PublicTaskID) != "" {
		req.Header.Set("Idempotency-Key", strings.TrimSpace(info.PublicTaskID))
	}
	return nil
}

func setHeaders(req *http.Request, key string) {
	req.Header.Set("Authorization", "Key "+key)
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
	return bytes.NewReader(data), nil
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	if body == nil || !higgsfieldIsOverseasEndpoint(a.baseURL) {
		return channel.DoTaskApiRequest(a, c, info, body)
	}
	payload, err := io.ReadAll(io.LimitReader(body, (16<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(payload) > 16<<20 {
		return nil, fmt.Errorf("Higgsfield request payload exceeds maximum size")
	}
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}

	payload, _ = rewriteOverseasReferenceFields(ctx, payload, func(reqCtx context.Context, rawURL string) (string, error) {
		if bridged, ok := higgsfieldLookupCachedBridge(reqCtx, rawURL); ok {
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
	if readErr != nil || !isReferenceDownloadFailureBody(respBytes) {
		return resp, nil
	}

	bridgedPayload, changed := rewriteOverseasReferenceFields(ctx, payload, higgsfieldBridgeOverseasURL)
	if !changed {
		return resp, nil
	}
	return channel.DoTaskApiRequest(a, c, info, bytes.NewReader(bridgedPayload))
}

func shouldRetryReferenceDownload(statusCode int) bool {
	switch statusCode {
	case http.StatusBadRequest, http.StatusRequestTimeout, http.StatusUnprocessableEntity, http.StatusFailedDependency:
		return true
	default:
		return false
	}
}

func isReferenceDownloadFailureBody(body []byte) bool {
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "output") || strings.Contains(lower, "result") {
		return false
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

func rewriteOverseasReferenceFields(
	ctx context.Context,
	body []byte,
	resolver func(context.Context, string) (string, error),
) ([]byte, bool) {
	if len(body) == 0 || resolver == nil || !gjson.ValidBytes(body) {
		return body, false
	}
	updated := body
	changed := false
	resolved := map[string]string{}

	resolveOne := func(rawURL string) string {
		trimmed := strings.TrimSpace(rawURL)
		if trimmed == "" {
			return ""
		}
		if cached, seen := resolved[trimmed]; seen {
			return cached
		}
		bridged, err := resolver(ctx, trimmed)
		if err != nil {
			common.SysLog(fmt.Sprintf("higgsfield r2 bridge failed: %v", err))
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

	for _, field := range higgsfieldReferenceJSONFields {
		res := gjson.GetBytes(updated, field)
		if !res.Exists() {
			continue
		}
		switch {
		case res.Type == gjson.String:
			if bridged := resolveOne(res.String()); bridged != "" {
				if next, err := sjson.SetBytes(updated, field, bridged); err == nil {
					updated = next
					changed = true
				}
			}
		case res.IsArray():
			for idx, elem := range res.Array() {
				if elem.Type != gjson.String {
					continue
				}
				if bridged := resolveOne(elem.String()); bridged != "" {
					if next, err := sjson.SetBytes(updated, fmt.Sprintf("%s.%d", field, idx), bridged); err == nil {
						updated = next
						changed = true
					}
				}
			}
		}
	}
	return updated, changed
}

type statusResponse struct {
	RequestID string `json:"request_id"`
	Status    string `json:"status"`
	StatusURL string `json:"status_url,omitempty"`
	CancelURL string `json:"cancel_url,omitempty"`
	Error     string `json:"error,omitempty"`
	Video     *struct {
		URL string `json:"url"`
	} `json:"video,omitempty"`
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var q statusResponse
	if err != nil || common.Unmarshal(body, &q) != nil || !validRequestID(q.RequestID) {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Higgsfield did not return a valid request ID"), "invalid_response", http.StatusBadGateway)
	}
	validStatus := resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusAccepted
	if !validStatus || q.Error != "" || (q.Status != "" && q.Status != "queued" && q.Status != "in_progress" && q.Status != "completed") {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("Higgsfield did not accept the video generation request"), "video_submit_failed", http.StatusBadGateway)
	}
	video := dto.NewOpenAIVideo()
	video.ID = info.PublicTaskID
	video.TaskID = info.PublicTaskID
	video.Model = info.OriginModelName
	video.CreatedAt = time.Now().Unix()
	c.JSON(http.StatusOK, video)
	return q.RequestID, body, nil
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
	if !validRequestID(id) {
		return nil, fmt.Errorf("invalid Higgsfield request ID")
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	baseURL := strings.TrimRight(strings.TrimSpace(base), "/")
	if baseURL == "" {
		baseURL = constant.ChannelBaseURLs[constant.ChannelTypeHiggsfield]
	}
	uri := baseURL + "/requests/" + url.PathEscape(id) + "/status"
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
		return nil, fmt.Errorf("Higgsfield status response is too large")
	}
	var q statusResponse
	if err := common.Unmarshal(data, &q); err != nil {
		return nil, fmt.Errorf("invalid Higgsfield status response")
	}
	if q.RequestID != id {
		return nil, fmt.Errorf("Higgsfield request identity mismatch")
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(data)),
	}, nil
}

func (a *TaskAdaptor) ParseTaskResult(data []byte) (*relaycommon.TaskInfo, error) {
	var q statusResponse
	if err := common.Unmarshal(data, &q); err != nil {
		return nil, err
	}
	info := &relaycommon.TaskInfo{TaskID: q.RequestID}
	switch q.Status {
	case "queued":
		info.Status = model.TaskStatusSubmitted
		info.Progress = taskcommon.ProgressSubmitted
	case "in_progress":
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
	case "completed":
		if q.Error != "" {
			info.Status = model.TaskStatusFailure
			info.Progress = taskcommon.ProgressComplete
			info.Reason = strings.TrimSpace(q.Error)
			return info, nil
		}
		if q.Video == nil || strings.TrimSpace(q.Video.URL) == "" {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("Higgsfield request completed without a video result")
		}
		u, err := url.Parse(strings.TrimSpace(q.Video.URL))
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("Higgsfield result has no valid HTTPS video URL")
		}
		info.Status = model.TaskStatusSuccess
		info.Progress = taskcommon.ProgressComplete
		info.Url = strings.TrimSpace(q.Video.URL)
	case "failed":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.Reason = strings.TrimSpace(q.Error)
		if info.Reason == "" {
			info.Reason = "Higgsfield video generation failed"
		}
	case "nsfw":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.ErrorCode = "content_moderation_rejected"
		info.Reason = "Request or generated output did not pass content moderation"
	case "canceled":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.ErrorCode = "video_canceled"
		info.Reason = "Video generation request was canceled before processing"
	default:
		return nil, fmt.Errorf("unknown Higgsfield request status: %s", q.Status)
	}
	return info, nil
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

func validRequestID(id string) bool {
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
