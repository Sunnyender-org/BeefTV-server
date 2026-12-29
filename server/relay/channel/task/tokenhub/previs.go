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
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	taskcommon "github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	PrevisChannelName    = "tokenhub-previs"
	PrevisSubmitPath     = "/v1/wand/videos/previs"
	PrevisQueryPath      = "/v1/wand/videos/previs/query"
	previsMaxImages      = 30
	previsMaxPromptRunes = 100_000
	previsMaxURLBytes    = 2048
)

type previsContentItem struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
}

type previsSettings struct {
	AspectRatio    string `json:"aspect_ratio,omitempty"`
	PreviousTaskID string `json:"previous_task_id,omitempty"`
}

type previsCreateRequest struct {
	Model    string              `json:"model"`
	Contents []previsContentItem `json:"contents"`
	Settings *previsSettings     `json:"settings,omitempty"`
}

type previsSubmitResponse struct {
	TaskID    string `json:"task_id"`
	RequestID string `json:"request_id,omitempty"`
	Error     *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

type previsUsagePayload struct {
	InputTokens      int `json:"input_tokens"`
	CachedReadTokens int `json:"cached_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
	OutputTokens     int `json:"output_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type previsQueryResponse struct {
	TaskID         string              `json:"task_id,omitempty"`
	Status         string              `json:"status,omitempty"`
	VideoURL       string              `json:"video_url,omitempty"`
	BlenderURL     string              `json:"blender_url,omitempty"`
	BriefURL       string              `json:"brief_url,omitempty"`
	ErrorMessage   string              `json:"error_message,omitempty"`
	RenderDuration float64             `json:"render_duration,omitempty"`
	Usage          *previsUsagePayload `json:"usage,omitempty"`
	Code           int                 `json:"code,omitempty"`
	Message        string              `json:"message,omitempty"`
}

type previsSubmitPlan struct {
	Model          string
	Pricing        ratio_setting.TokenHubPrevisPricing
	Prompt         string
	ImageURLs      []string
	BlenderURL     string
	PreviousTaskID string
	AspectRatio    string
	ReserveCNY     float64
	Currency       string
}

var resolveOwnedPrevisPreviousTask = service.ResolveOwnedPrevisPreviousTask

// PrevisTaskAdaptor implements Tencent TokenHub WAND-Vega-Previs 1.0 (pro/flash/lite)
// over /v1/wand/videos/previs and /v1/wand/videos/previs/query with exact 1.0x CNY billing.
type PrevisTaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
	plan        *previsSubmitPlan
}

func IsPrevisModel(names ...string) bool {
	return ratio_setting.IsTokenHubPrevisModel("", names...)
}

func validTokenHubTaskID(id string) bool {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || len(trimmed) > 192 {
		return false
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "/\\?# \t\r\n") {
		return false
	}
	return true
}

func validHTTPSMediaURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil
}

func (a *PrevisTaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	a.ChannelType = info.ChannelType
	a.apiKey = info.ApiKey
	a.baseURL = resolveBaseURL(info.ApiKey, info.ChannelBaseUrl)
	info.ChannelBaseUrl = a.baseURL
}

func (a *PrevisTaskAdaptor) GetModelList() []string {
	return []string{
		ratio_setting.WandVegaPrevisProModel,
		ratio_setting.WandVegaPrevisFlashModel,
		ratio_setting.WandVegaPrevisLiteModel,
	}
}

func (a *PrevisTaskAdaptor) GetChannelName() string {
	return PrevisChannelName
}

func collectPrevisImages(req relaycommon.TaskSubmitReq) ([]string, error) {
	seen := make(map[string]bool)
	out := make([]string, 0, len(req.Images)+1)
	appendImage := func(raw string) error {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || seen[trimmed] {
			return nil
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
			comma := strings.IndexByte(trimmed, ',')
			if comma <= 0 {
				return errors.New("image data URI must include a base64 payload")
			}
			header := strings.ToLower(strings.TrimSpace(trimmed[:comma]))
			if !strings.HasPrefix(header, "data:image/") || !strings.Contains(header, ";base64") {
				return errors.New("image data URI must have an image/*;base64 MIME type")
			}
			if len(trimmed)-comma-1 > (10<<20)*4/3+128 {
				return errors.New("image data URI exceeds 10 MB limit")
			}
		} else {
			if !validHTTPSMediaURL(trimmed) {
				return errors.New("image must be an https URL or image data URI")
			}
			if len(trimmed) > previsMaxURLBytes {
				return fmt.Errorf("image URL exceeds %d characters", previsMaxURLBytes)
			}
		}
		seen[trimmed] = true
		out = append(out, trimmed)
		if len(out) > previsMaxImages {
			return fmt.Errorf("WAND Previs supports at most %d reference images", previsMaxImages)
		}
		return nil
	}
	if err := appendImage(req.Image); err != nil {
		return nil, err
	}
	for _, img := range req.Images {
		if err := appendImage(img); err != nil {
			return nil, err
		}
	}
	if len(req.Content) > 0 && string(req.Content) != "null" {
		var items []map[string]any
		if err := json.Unmarshal(req.Content, &items); err != nil {
			return nil, errors.New("invalid content array for WAND Previs")
		}
		for _, item := range items {
			kind := strings.ToLower(strings.TrimSpace(fmt.Sprint(item["type"])))
			switch kind {
			case "text", "prompt", "":
				continue
			case "image_url", "first_frame", "last_frame", "reference_image":
				u := contentItemURL(item)
				if u == "" {
					return nil, errors.New("image content item requires a valid URL")
				}
				if err := appendImage(u); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("WAND Previs does not support %q references (only image references and metadata.blender_url are supported)", kind)
			}
		}
	}
	return out, nil
}

func readPrevisExtraString(c *gin.Context, meta map[string]any, key string) (string, error) {
	val, err := strictMetadataString(meta, key)
	if err != nil {
		return "", err
	}
	if val != "" || c == nil || c.Request == nil {
		return val, nil
	}
	var raw map[string]any
	if err := common.UnmarshalBodyReusable(c, &raw); err != nil || raw == nil {
		return "", nil
	}
	return strictMetadataString(raw, key)
}

func (a *PrevisTaskAdaptor) buildPlan(c *gin.Context, info *relaycommon.RelayInfo) (*previsSubmitPlan, *dto.TaskError) {
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	modelName := upstreamModelName(info)
	if modelName == "" && info != nil {
		modelName = strings.TrimSpace(info.OriginModelName)
	}
	if modelName == "" {
		modelName = strings.TrimSpace(req.Model)
	}
	market := model.WalletMarketEnterprise
	if info != nil && info.WalletMarket != "" {
		market = info.WalletMarket
	}
	pricing, ok := ratio_setting.TokenHubPrevisPricingForMarket(modelName, market)
	if !ok {
		if market == model.WalletMarketGlobal {
			return nil, service.TaskErrorWrapperLocal(fmt.Errorf("WAND Previs USD pricing is not configured for %q", modelName), "billing_unavailable", http.StatusServiceUnavailable)
		}
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("unsupported TokenHub Previs model %q", modelName), "invalid_video_parameters", http.StatusBadRequest)
	}
	currency := "CNY"
	if market == model.WalletMarketGlobal {
		currency = "USD"
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return nil, service.TaskErrorWrapperLocal(errors.New("prompt is required for WAND Previs"), "invalid_video_parameters", http.StatusBadRequest)
	}
	if utf8.RuneCountInString(prompt) > previsMaxPromptRunes {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("prompt exceeds %d characters", previsMaxPromptRunes), "invalid_video_parameters", http.StatusBadRequest)
	}
	imageURLs, err := collectPrevisImages(req)
	if err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	blenderURL, err := readPrevisExtraString(c, req.Metadata, "blender_url")
	if err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	if blenderURL != "" {
		if !validHTTPSMediaURL(blenderURL) {
			return nil, service.TaskErrorWrapperLocal(errors.New("blender_url must be an https URL"), "invalid_video_parameters", http.StatusBadRequest)
		}
		if len(blenderURL) > previsMaxURLBytes {
			return nil, service.TaskErrorWrapperLocal(fmt.Errorf("blender_url exceeds %d characters", previsMaxURLBytes), "invalid_video_parameters", http.StatusBadRequest)
		}
	}
	previousTaskRef, err := readPrevisExtraString(c, req.Metadata, "previous_task_id")
	if err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	upstreamPrevID := ""
	if previousTaskRef != "" {
		if blenderURL != "" {
			return nil, service.TaskErrorWrapperLocal(errors.New("blender_url is only supported on the initial turn and cannot be combined with previous_task_id"), "invalid_video_parameters", http.StatusBadRequest)
		}
		if resolved := strings.TrimSpace(c.GetString("resolved_previs_previous_task_id")); validTokenHubTaskID(resolved) {
			upstreamPrevID = resolved
		} else {
			prevTask, lookupErr := resolveOwnedPrevisPreviousTask(c, previousTaskRef)
			if lookupErr != nil {
				return nil, service.TaskErrorWrapperLocal(errors.New("previous_task_id could not be verified"), "invalid_video_parameters", http.StatusBadRequest)
			}
			if prevTask == nil || !IsPrevisModel(prevTask.Properties.OriginModelName, prevTask.Properties.UpstreamModelName) {
				return nil, service.TaskErrorWrapperLocal(errors.New("previous_task_id was not found among your WAND Previs tasks"), "previous_task_not_found", http.StatusNotFound)
			}
			if prevTask.Status != model.TaskStatusSuccess {
				return nil, service.TaskErrorWrapperLocal(errors.New("previous_task_id must reference a completed WAND Previs task"), "previous_task_not_ready", http.StatusConflict)
			}
			upstreamPrevID = strings.TrimSpace(prevTask.PrivateData.UpstreamTaskID)
			if !validTokenHubTaskID(upstreamPrevID) || upstreamPrevID == strings.TrimSpace(prevTask.TaskID) {
				return nil, service.TaskErrorWrapperLocal(errors.New("previous_task_id is missing upstream context and cannot be continued"), "invalid_video_parameters", http.StatusBadRequest)
			}
		}
	}
	ratio := ""
	if req.AspectRatio != nil {
		ratio = strings.TrimSpace(*req.AspectRatio)
	} else if req.Ratio != nil {
		ratio = strings.TrimSpace(*req.Ratio)
	}
	if ratio == "" {
		if r := relaycommon.AspectRatioFromVideoSize(req.Size); r != "" {
			ratio = r
		}
	}
	if ratio == "" {
		ratio = "16:9"
	}
	if !common.StringsContains([]string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}, ratio) {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("unsupported aspect ratio %q for WAND Previs", ratio), "invalid_video_parameters", http.StatusBadRequest)
	}
	return &previsSubmitPlan{
		Model:          pricing.ID,
		Pricing:        pricing,
		Prompt:         prompt,
		ImageURLs:      imageURLs,
		BlenderURL:     blenderURL,
		PreviousTaskID: upstreamPrevID,
		AspectRatio:    ratio,
		ReserveCNY:     pricing.ReserveCNY,
		Currency:       currency,
	}, nil
}

func (a *PrevisTaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if taskErr := relaycommon.ValidateBasicTaskRequest(c, info, constant.TaskActionGenerate); taskErr != nil {
		return taskErr
	}
	plan, taskErr := a.buildPlan(c, info)
	if taskErr != nil {
		return taskErr
	}
	a.plan = plan
	action := constant.TaskActionText2Video
	if len(plan.ImageURLs) > 0 {
		action = constant.TaskActionImage2Video
	}
	modelName := plan.Model
	if info != nil && info.TaskRelayInfo != nil {
		info.Action = action
		if strings.TrimSpace(info.OriginModelName) != "" {
			modelName = info.OriginModelName
		}
	}
	planRatio := plan.AspectRatio
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model:       modelName,
		Prompt:      plan.Prompt,
		AspectRatio: &planRatio,
	})
	return nil
}

func (a *PrevisTaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if base == "" && info != nil {
		base = resolveBaseURL(info.ApiKey, info.ChannelBaseUrl)
	}
	if base == "" {
		return "", errors.New("tokenhub previs has no upstream base url")
	}
	return base + PrevisSubmitPath, nil
}

func (a *PrevisTaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	return nil
}

func (a *PrevisTaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	plan := a.plan
	if plan == nil {
		var taskErr *dto.TaskError
		plan, taskErr = a.buildPlan(c, info)
		if taskErr != nil {
			return nil, errors.New(taskErr.Message)
		}
		a.plan = plan
	}
	contents := make([]previsContentItem, 0, len(plan.ImageURLs)+2)
	if plan.Prompt != "" {
		contents = append(contents, previsContentItem{Type: "text", Text: plan.Prompt})
	}
	for _, img := range plan.ImageURLs {
		contents = append(contents, previsContentItem{Type: "image_url", URL: img})
	}
	if plan.BlenderURL != "" {
		contents = append(contents, previsContentItem{Type: "blender_url", URL: plan.BlenderURL})
	}
	payload := previsCreateRequest{
		Model:    plan.Model,
		Contents: contents,
		Settings: &previsSettings{
			AspectRatio:    plan.AspectRatio,
			PreviousTaskID: plan.PreviousTaskID,
		},
	}
	data, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(data), nil
}

func (a *PrevisTaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *PrevisTaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	if resp == nil || resp.Body == nil || info == nil {
		return "", nil, service.TaskErrorWrapperLocal(errors.New("Upstream previs service returned an empty response"), "invalid_response", http.StatusBadGateway)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	var parsed previsSubmitResponse
	if err := common.Unmarshal(body, &parsed); err != nil {
		return "", body, service.TaskErrorWrapperLocal(errors.New("Upstream previs service did not return valid JSON"), "invalid_response", http.StatusBadGateway)
	}
	// Check task_id first: never discard an already-created paid task even if
	// the upstream envelope also includes a non-empty message or warning code.
	taskID := strings.TrimSpace(parsed.TaskID)
	if validTokenHubTaskID(taskID) {
		video := dto.NewOpenAIVideo()
		if info.TaskRelayInfo != nil {
			video.ID = info.PublicTaskID
			video.TaskID = info.PublicTaskID
		}
		video.Model = info.OriginModelName
		video.CreatedAt = time.Now().Unix()
		c.JSON(http.StatusOK, video)
		return taskID, body, nil
	}
	hasExplicitError := parsed.Code != 0 || (parsed.Error != nil && (magiErrorCodeString(parsed.Error.Code) != "" || strings.TrimSpace(parsed.Error.Message) != ""))
	if hasExplicitError {
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(body)))
		c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		msg, code, status, definiteRejection := SanitizeTokenHubSubmitError("previs", resp.StatusCode, body)
		if definiteRejection {
			c.Set("video_submission_rejected", true)
		}
		return "", body, service.TaskErrorWrapper(errors.New(msg), code, status)
	}
	return "", body, service.TaskErrorWrapperLocal(errors.New("Upstream previs service did not return task_id"), "invalid_response", http.StatusBadGateway)
}

func (a *PrevisTaskAdaptor) FetchTask(baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, body, proxy)
}

func (a *PrevisTaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID := strings.TrimSpace(bodyString(body, "task_id"))
	if !validTokenHubTaskID(taskID) {
		return nil, errors.New("invalid TokenHub Previs task ID")
	}
	reqBytes, _ := common.Marshal(map[string]string{"task_id": taskID})
	uri := resolveBaseURL(key, baseURL) + PrevisQueryPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uri, bytes.NewReader(reqBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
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
		return nil, errors.New("TokenHub Previs status response is too large")
	}
	var q previsQueryResponse
	if err := common.Unmarshal(data, &q); err != nil {
		return nil, errors.New("invalid TokenHub Previs status response")
	}
	if q.Code != 0 && strings.TrimSpace(q.Status) == "" {
		return nil, fmt.Errorf("tokenhub previs query failed: %s", taskProviderMessage(q.Message, q.Code))
	}
	if strings.TrimSpace(q.TaskID) == "" {
		q.TaskID = taskID
		if enriched, mErr := common.Marshal(q); mErr == nil {
			data = enriched
		}
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(data)),
	}, nil
}

func (a *PrevisTaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	var q previsQueryResponse
	if err := common.Unmarshal(respBody, &q); err != nil {
		return nil, fmt.Errorf("failed to unmarshal tokenhub previs status: %w", err)
	}
	info := &relaycommon.TaskInfo{TaskID: strings.TrimSpace(q.TaskID)}
	if q.Usage != nil {
		if q.Usage.TotalTokens > 0 {
			info.TotalTokens = q.Usage.TotalTokens
		} else {
			info.TotalTokens = max(q.Usage.InputTokens, q.Usage.CachedReadTokens+q.Usage.CacheWriteTokens) + q.Usage.OutputTokens
		}
	}
	switch strings.ToLower(strings.TrimSpace(q.Status)) {
	case "queued", "submitted":
		info.Status = model.TaskStatusSubmitted
		info.Progress = taskcommon.ProgressSubmitted
	case "processing", "running", "in_progress":
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
	case "success", "succeeded":
		videoURL := strings.TrimSpace(q.VideoURL)
		if !validHTTPSMediaURL(videoURL) {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("TokenHub Previs result has no valid HTTPS video_url")
		}
		info.Status = model.TaskStatusSuccess
		info.Progress = taskcommon.ProgressComplete
		info.Url = videoURL
	case "failed", "failure":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.ErrorCode = "video_generation_failed"
		msg := strings.TrimSpace(common.MaskSensitiveInfo(relaycommon.SanitizePollFailureReason(relaycommon.StripUpstreamRequestID(q.ErrorMessage))))
		if msg == "" {
			msg = "WAND Previs generation failed"
		}
		info.Reason = msg
	default:
		return nil, fmt.Errorf("unknown TokenHub Previs status: %s", q.Status)
	}
	return info, nil
}

func (a *PrevisTaskAdaptor) EstimateBilling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil || a.plan.ReserveCNY <= 0 {
		return nil
	}
	currency := a.plan.Currency
	if currency == "" {
		currency = "CNY"
	}
	if c != nil {
		meta := map[string]any{
			"billing_mode": service.TokenHubPrevisBillingMode,
			"currency":     currency,
		}
		if currency == "USD" {
			meta["input_usd_per_m"] = a.plan.Pricing.InputCNYPerM
			meta["cache_write_usd_per_m"] = a.plan.Pricing.CacheWritePerM
			meta["cache_hit_usd_per_m"] = a.plan.Pricing.CacheHitPerM
			meta["output_usd_per_m"] = a.plan.Pricing.OutputCNYPerM
			meta["render_usd_per_min"] = a.plan.Pricing.RenderCNYPerMin
			meta["reserve_usd"] = a.plan.ReserveCNY
		} else {
			meta["input_cny_per_m"] = a.plan.Pricing.InputCNYPerM
			meta["cache_write_cny_per_m"] = a.plan.Pricing.CacheWritePerM
			meta["cache_hit_cny_per_m"] = a.plan.Pricing.CacheHitPerM
			meta["output_cny_per_m"] = a.plan.Pricing.OutputCNYPerM
			meta["render_cny_per_min"] = a.plan.Pricing.RenderCNYPerMin
			meta["reserve_cny"] = a.plan.ReserveCNY
		}
		c.Set("video_second_billing", meta)
	}
	return map[string]float64{"billable_units": a.plan.ReserveCNY}
}

func (a *PrevisTaskAdaptor) AdjustBillingOnSubmit(_ *relaycommon.RelayInfo, _ []byte) map[string]float64 {
	return nil
}

func (a *PrevisTaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	if task == nil {
		return nil, errors.New("task is nil")
	}
	v := dto.NewOpenAIVideo()
	v.ID = task.TaskID
	v.TaskID = task.TaskID
	v.Model = task.Properties.OriginModelName
	v.Status = task.Status.ToVideoStatus()
	v.CreatedAt = task.CreatedAt
	v.CompletedAt = task.UpdatedAt
	v.SetProgressStr(task.Progress)
	var q previsQueryResponse
	_ = common.Unmarshal(task.Data, &q)
	if task.Status == model.TaskStatusSuccess && !task.ResultHidden() {
		v.SetMetadata("url", taskcommon.BuildProxyURL(task.TaskID))
		taskKey := strings.TrimSpace(task.PrivateData.Key)
		if validHTTPSMediaURL(q.BlenderURL) && (taskKey == "" || !strings.Contains(q.BlenderURL, taskKey)) {
			v.SetMetadata("blender_url", strings.TrimSpace(q.BlenderURL))
		}
		if validHTTPSMediaURL(q.BriefURL) && (taskKey == "" || !strings.Contains(q.BriefURL, taskKey)) {
			v.SetMetadata("brief_url", strings.TrimSpace(q.BriefURL))
		}
		if q.RenderDuration > 0 {
			v.SetMetadata("render_duration", q.RenderDuration)
		}
		if q.Usage != nil {
			v.SetMetadata("usage", q.Usage)
		}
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
