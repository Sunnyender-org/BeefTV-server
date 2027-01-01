package fal

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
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

type UpscaleAdaptor struct {
	taskcommon.BaseBilling
	baseURL, key string
	plan         *upscalePlan
}

type upscaleRequest struct {
	Model               string   `json:"model"`
	ImageURL            string   `json:"image_url,omitempty"`
	VideoURL            string   `json:"video_url,omitempty"`
	UpscaleFactor       *float64 `json:"upscale_factor,omitempty"`
	OutputFormat        string   `json:"output_format,omitempty"`
	FaceEnhancement     *bool    `json:"face_enhancement,omitempty"`
	EnhancementStrength string   `json:"enhancement_strength,omitempty"`
	H264Output          *bool    `json:"H264_output,omitempty"`
}

type upscaleEstimateMetaRequest struct {
	Width           *int     `json:"width,omitempty"`
	Height          *int     `json:"height,omitempty"`
	DurationSeconds *float64 `json:"duration_seconds,omitempty"`
	FrameRate       *float64 `json:"frame_rate,omitempty"`
}

type upscalePlan struct {
	spec                 ratio_setting.FalUpscaleModel
	request              upscaleRequest
	estimateMeta         *service.UpscaleSourceMeta
	reserveUSD, fx, cost float64
	tier                 string
	durationSeconds      float64
	rateCNY              float64
	currency             string
}

var (
	upscaleBareIPPortPattern = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
	upscaleUnixPathPattern   = regexp.MustCompile(`/(?:app|data|opt|tmp|home|var|usr|etc)/[^\s,;:'"]+`)
	inspectUpscaleSourceFunc = service.InspectUpscaleSourceWithMaxVideoSeconds
)

func inspectUpscaleSource(c *gin.Context, p *upscalePlan) (service.UpscaleSourceMeta, *dto.TaskError) {
	sourceMeta, err := inspectUpscaleSourceFunc(c.Request.Context(), p.request.ImageURL, p.request.VideoURL, p.spec.MaxVideoSeconds)
	if err != nil {
		if service.IsUpscaleSourceUnavailable(err) {
			return service.UpscaleSourceMeta{}, service.TaskErrorWrapperLocal(err, "upscale_unavailable", http.StatusServiceUnavailable)
		}
		return service.UpscaleSourceMeta{}, service.TaskErrorWrapperLocal(err, "invalid_upscale_source", http.StatusBadRequest)
	}
	return sourceMeta, nil
}

func sanitizeUpscaleFailureReason(raw string, fallback string) string {
	cleaned := relaycommon.SanitizePollFailureReason(raw)
	if cleaned == "" {
		return fallback
	}
	lower := strings.ToLower(cleaned)
	if strings.Contains(lower, "traceback") || strings.Contains(lower, "authorization") || strings.Contains(lower, "secret") || strings.Contains(lower, "bearer ") {
		return fallback
	}
	cleaned = upscaleBareIPPortPattern.ReplaceAllString(cleaned, "[internal]")
	cleaned = upscaleUnixPathPattern.ReplaceAllString(cleaned, "[path]")
	cleaned = strings.TrimSpace(cleaned)
	if runes := []rune(cleaned); len(runes) > 240 {
		cleaned = strings.TrimSpace(string(runes[:240]))
	}
	if cleaned == "" || cleaned == "[internal]" || cleaned == "[path]" {
		return fallback
	}
	return cleaned
}

func (a *UpscaleAdaptor) Init(info *relaycommon.RelayInfo) {
	a.baseURL, a.key = strings.TrimRight(info.ChannelBaseUrl, "/"), info.ApiKey
}

func (a *UpscaleAdaptor) GetChannelName() string { return "fal.ai Topaz" }
func (a *UpscaleAdaptor) GetModelList() []string {
	var ids []string
	for _, spec := range ratio_setting.AllFalUpscaleModels() {
		ids = append(ids, spec.ID)
	}
	return ids
}

func buildUpscaleRequest(c *gin.Context, modelName string) (*upscalePlan, error) {
	return buildUpscaleRequestWithMode(c, modelName, false)
}

func parseEstimateMeta(mediaType string, metaReq upscaleEstimateMetaRequest, maxVideoSeconds float64) (*service.UpscaleSourceMeta, error) {
	if maxVideoSeconds <= 0 {
		maxVideoSeconds = service.FalUpscaleMaxVideoSeconds
	}
	if mediaType == "image" {
		if metaReq.Width == nil || metaReq.Height == nil {
			return nil, fmt.Errorf("image upscaling requires one image_url and no video options")
		}
		if *metaReq.Width <= 0 || *metaReq.Height <= 0 || int64(*metaReq.Width) > service.FalUpscaleMaxImagePixels/int64(*metaReq.Height) {
			return nil, fmt.Errorf("图片尺寸无效或超过 3200 万像素上限，请压缩分辨率后重试")
		}
		return &service.UpscaleSourceMeta{Width: *metaReq.Width, Height: *metaReq.Height}, nil
	}
	if metaReq.Width == nil || metaReq.Height == nil || metaReq.DurationSeconds == nil {
		return nil, fmt.Errorf("video upscaling requires one video_url and no image options")
	}
	if *metaReq.Width <= 0 || *metaReq.Height <= 0 {
		return nil, fmt.Errorf("视频尺寸无效，请重新导入有效视频后重试")
	}
	if math.IsNaN(*metaReq.DurationSeconds) || math.IsInf(*metaReq.DurationSeconds, 0) || *metaReq.DurationSeconds <= 0 {
		return nil, fmt.Errorf("视频时长无效，请重新导入有效视频后重试")
	}
	if *metaReq.DurationSeconds > maxVideoSeconds {
		return nil, fmt.Errorf("视频时长为 %s 秒，超过当前模型上限（最长 %s），请裁剪视频或切换支持更长时长的模型", service.FormatExceededDurationSecZh(*metaReq.DurationSeconds, maxVideoSeconds), service.FormatMediaDurationLimitZh(maxVideoSeconds))
	}
	fps := 0.0
	if metaReq.FrameRate != nil {
		if math.IsNaN(*metaReq.FrameRate) || math.IsInf(*metaReq.FrameRate, 0) || *metaReq.FrameRate <= 0 {
			return nil, fmt.Errorf("video frame_rate must be positive")
		}
		fps = *metaReq.FrameRate
	}
	return &service.UpscaleSourceMeta{
		Width:           *metaReq.Width,
		Height:          *metaReq.Height,
		DurationSeconds: *metaReq.DurationSeconds,
		FrameRate:       fps,
	}, nil
}

func buildUpscaleRequestWithMode(c *gin.Context, modelName string, estimateOnly bool) (*upscalePlan, error) {
	spec, ok := ratio_setting.FalUpscaleForModel(modelName)
	if !ok {
		return nil, fmt.Errorf("unsupported Topaz model")
	}
	var raw map[string]any
	if err := common.UnmarshalBodyReusable(c, &raw); err != nil {
		return nil, fmt.Errorf("invalid upscale request")
	}
	allowed := map[string]bool{"model": true, "clientOperationId": true, "image_url": true, "video_url": true, "upscale_factor": true, "output_format": true, "face_enhancement": true, "enhancement_strength": true, "H264_output": true, "priority": true}
	if estimateOnly {
		allowed["width"] = true
		allowed["height"] = true
		if spec.MediaType == "video" {
			allowed["duration_seconds"] = true
			allowed["frame_rate"] = true
		}
	}
	for name := range raw {
		if !allowed[name] {
			return nil, fmt.Errorf("unsupported upscale field: %s", name)
		}
	}
	if rawPrio, ok := raw["priority"].(string); ok {
		if trimmed := strings.ToLower(strings.TrimSpace(rawPrio)); trimmed == "low" || trimmed == "batch" {
			common.SetContextKey(c, constant.ContextKeySubmitPriority, "low")
		}
	}
	var req upscaleRequest
	var metaReq upscaleEstimateMetaRequest
	data, err := common.Marshal(raw)
	if err != nil || common.Unmarshal(data, &req) != nil || (estimateOnly && common.Unmarshal(data, &metaReq) != nil) {
		return nil, fmt.Errorf("invalid upscale parameter type")
	}
	if req.UpscaleFactor == nil {
		value := 2.0
		req.UpscaleFactor = &value
	}
	if math.IsNaN(*req.UpscaleFactor) || math.IsInf(*req.UpscaleFactor, 0) || *req.UpscaleFactor < 1 || *req.UpscaleFactor > 4 {
		return nil, fmt.Errorf("upscale_factor must be between 1 and 4")
	}
	var estimateMeta *service.UpscaleSourceMeta
	if spec.MediaType == "image" {
		if req.VideoURL != "" || req.H264Output != nil {
			return nil, fmt.Errorf("image upscaling requires one image_url and no video options")
		}
		if estimateOnly {
			meta, metaErr := parseEstimateMeta("image", metaReq, spec.MaxVideoSeconds)
			if metaErr == nil {
				estimateMeta = meta
			} else if req.ImageURL == "" {
				return nil, metaErr
			}
		} else if req.ImageURL == "" {
			return nil, fmt.Errorf("image upscaling requires one image_url and no video options")
		}
		if req.OutputFormat == "" {
			req.OutputFormat = "png"
		}
		if req.OutputFormat != "png" && req.OutputFormat != "jpeg" {
			return nil, fmt.Errorf("output_format must be png or jpeg")
		}
		if spec.SelfHosted {
			if req.FaceEnhancement != nil && *req.FaceEnhancement {
				return nil, fmt.Errorf("face_enhancement is not supported by %s", spec.ID)
			}
			req.FaceEnhancement = nil
		} else if req.FaceEnhancement == nil {
			value := false
			req.FaceEnhancement = &value
		}
		if spec.ID == ratio_setting.TopazWonder {
			if req.EnhancementStrength == "" {
				req.EnhancementStrength = "low"
			}
			if req.EnhancementStrength != "low" && req.EnhancementStrength != "medium" && req.EnhancementStrength != "high" {
				return nil, fmt.Errorf("invalid enhancement_strength")
			}
		} else if req.EnhancementStrength != "" {
			return nil, fmt.Errorf("enhancement_strength requires Wonder 3.5")
		}
	} else {
		if req.ImageURL != "" || req.OutputFormat != "" || req.FaceEnhancement != nil || req.EnhancementStrength != "" {
			return nil, fmt.Errorf("video upscaling requires one video_url and no image options")
		}
		if estimateOnly {
			meta, metaErr := parseEstimateMeta("video", metaReq, spec.MaxVideoSeconds)
			if metaErr == nil {
				estimateMeta = meta
			} else if req.VideoURL == "" {
				return nil, metaErr
			}
		} else if req.VideoURL == "" {
			return nil, fmt.Errorf("video upscaling requires one video_url and no image options")
		}
		if req.H264Output != nil && !*req.H264Output {
			return nil, fmt.Errorf("video output must use H.264")
		}
		value := true
		req.H264Output = &value
	}
	source := req.ImageURL
	if spec.MediaType == "video" {
		source = req.VideoURL
	}
	if source != "" {
		u, err := url.Parse(source)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return nil, fmt.Errorf("source must be a public HTTPS URL without credentials")
		}
	}
	req.Model = spec.ProviderModel
	return &upscalePlan{spec: spec, request: req, estimateMeta: estimateMeta}, nil
}

func (a *UpscaleAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if info.ChannelType != constant.ChannelTypeFal || c.GetString("platform") != string(constant.TaskPlatformFalUpscale) ||
		(info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) {
		return service.TaskErrorWrapperLocal(fmt.Errorf("Topaz requires the enterprise media-upscale endpoint and a fal channel"), "invalid_upscale_channel", 400)
	}
	estimateOnly := taskcommon.IsEstimateOnly(c)
	p, err := buildUpscaleRequestWithMode(c, info.OriginModelName, estimateOnly)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_upscale_parameters", 400)
	}
	if !p.spec.SelfHosted && info.WalletMarket != model.WalletMarketEnterprise {
		return service.TaskErrorWrapperLocal(fmt.Errorf("Topaz invoice upscaling requires the enterprise wallet market"), "invalid_upscale_channel", 400)
	}
	if info.UpstreamModelName != "" && info.UpstreamModelName != info.OriginModelName {
		return service.TaskErrorWrapperLocal(fmt.Errorf("Topaz model mapping must preserve model identity"), "invalid_upscale_model", 400)
	}
	if a.plan != nil && a.plan.spec.ID == info.OriginModelName {
		info.Action = "upscale_" + a.plan.spec.MediaType
		return nil
	}
	if p.spec.SelfHosted {
		baseURL := a.baseURL
		if baseURL == "" {
			baseURL = info.ChannelBaseUrl
		}
		if err := ratio_setting.ValidateSelfHostedFalBaseURL(baseURL); err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_channel_route", http.StatusServiceUnavailable)
		}
		var sourceMeta service.UpscaleSourceMeta
		if !estimateOnly || p.spec.MediaType == "video" {
			if estimateOnly && p.estimateMeta != nil {
				sourceMeta = *p.estimateMeta
			} else {
				var taskErr *dto.TaskError
				sourceMeta, taskErr = inspectUpscaleSource(c, p)
				if taskErr != nil {
					return taskErr
				}
			}
		} else if p.estimateMeta != nil {
			sourceMeta = *p.estimateMeta
		}
		if p.spec.MediaType == "video" && p.spec.MaxVideoSeconds > 0 && sourceMeta.DurationSeconds > p.spec.MaxVideoSeconds {
			return service.TaskErrorWrapperLocal(
				fmt.Errorf("视频时长为 %s 秒，超过当前模型上限（最长 %s），请裁剪视频或切换支持更长时长的模型", service.FormatExceededDurationSecZh(sourceMeta.DurationSeconds, p.spec.MaxVideoSeconds), service.FormatMediaDurationLimitZh(p.spec.MaxVideoSeconds)),
				"invalid_upscale_source",
				http.StatusBadRequest,
			)
		}
		cost, tier, costErr := ratio_setting.FalUpscaleSelfHostedCostForMarket(p.spec.ID, info.WalletMarket, sourceMeta.Width, sourceMeta.Height, *p.request.UpscaleFactor, sourceMeta.DurationSeconds)
		if costErr != nil {
			return service.TaskErrorWrapperLocal(costErr, "invalid_upscale_source", http.StatusBadRequest)
		}
		p.cost = cost
		p.tier = tier
		p.durationSeconds = sourceMeta.DurationSeconds
		p.currency = "CNY"
		if info.WalletMarket == model.WalletMarketGlobal {
			p.currency = "USD"
		}
		if p.spec.MediaType == "video" {
			p.rateCNY = ratio_setting.FalUpscaleSelfHostedRatesForMarket(p.spec.ID, info.WalletMarket)[tier]
		} else {
			p.rateCNY = cost
		}
		a.plan = p
		info.Action = "upscale_" + p.spec.MediaType
		info.UpstreamModelName = info.OriginModelName
		return nil
	}
	settings := info.ChannelSetting.FalUpscale
	if settings == nil {
		return service.TaskErrorWrapperLocal(fmt.Errorf("Topaz invoice reservation is not configured"), "fal_billing_unavailable", 503)
	}
	maxReserveUSD := settings.ReserveUSD[info.OriginModelName]
	if _, err = ratio_setting.FalUpscaleReservation(info.OriginModelName, settings.USDCNY, maxReserveUSD); err != nil {
		return service.TaskErrorWrapperLocal(err, "fal_billing_unavailable", 503)
	}
	var sourceMeta service.UpscaleSourceMeta
	if estimateOnly && p.estimateMeta != nil {
		sourceMeta = *p.estimateMeta
	} else {
		var taskErr *dto.TaskError
		sourceMeta, taskErr = inspectUpscaleSource(c, p)
		if taskErr != nil {
			return taskErr
		}
	}
	reserveUSD := ratio_setting.EstimateFalUpscaleReserveUSD(info.OriginModelName, *p.request.UpscaleFactor, sourceMeta.Width, sourceMeta.Height, sourceMeta.DurationSeconds, maxReserveUSD, sourceMeta.FrameRate)
	p.cost, err = ratio_setting.FalUpscaleReservation(info.OriginModelName, settings.USDCNY, reserveUSD)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "fal_billing_unavailable", 503)
	}
	p.fx, p.reserveUSD = settings.USDCNY, reserveUSD
	a.plan = p
	info.Action = "upscale_" + p.spec.MediaType
	info.UpstreamModelName = info.OriginModelName
	return nil
}

func (a *UpscaleAdaptor) EstimateBilling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil {
		return nil
	}
	if a.plan.spec.SelfHosted {
		currency := a.plan.currency
		if currency == "" {
			currency = "CNY"
		}
		details := map[string]any{
			"billing_mode": service.SelfHostedUpscaleBillingMode,
			"media_type":   a.plan.spec.MediaType,
			"tier":         a.plan.tier,
			"currency":     currency,
		}
		if currency == "USD" {
			details["output_price_usd"] = a.plan.cost
		} else {
			details["output_price_cny"] = a.plan.cost
		}
		if a.plan.spec.MediaType == "video" {
			details["resolution"] = a.plan.tier
			details["output_seconds"] = a.plan.durationSeconds
			if currency == "USD" {
				details["per_second_usd"] = a.plan.rateCNY
			} else {
				details["per_second_cny"] = a.plan.rateCNY
			}
		}
		c.Set("video_second_billing", details)
		return map[string]float64{"billable_units": a.plan.cost}
	}
	c.Set("video_second_billing", map[string]any{"billing_mode": "fal_invoice", "media_type": a.plan.spec.MediaType, "usd_cny": a.plan.fx, "reserve_usd": a.plan.reserveUSD, "markup": ratio_setting.FalUpscaleMarkup, "currency": "CNY"})
	return map[string]float64{"billable_units": a.plan.cost}
}

func (a *UpscaleAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	spec, ok := ratio_setting.FalUpscaleForModel(info.UpstreamModelName)
	if !ok {
		return "", fmt.Errorf("invalid frozen Topaz model")
	}
	if spec.SelfHosted {
		if err := ratio_setting.ValidateSelfHostedFalBaseURL(a.baseURL); err != nil {
			return "", err
		}
	}
	return a.baseURL + "/" + spec.Endpoint, nil
}

func (a *UpscaleAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	setHeaders(req, a.key)
	req.Header.Set("Content-Type", "application/json")
	applySelfHostedPriorityHeader(c, req, a.baseURL, info)
	return nil
}

func (a *UpscaleAdaptor) BuildRequestBody(_ *gin.Context, _ *relaycommon.RelayInfo) (io.Reader, error) {
	if a.plan == nil {
		return nil, fmt.Errorf("upscale request was not validated")
	}
	if a.plan.spec.MediaType == "image" && a.plan.request.ImageURL == "" || a.plan.spec.MediaType == "video" && a.plan.request.VideoURL == "" {
		return nil, fmt.Errorf("upscale submission requires source media URL")
	}
	data, err := common.Marshal(a.plan.request)
	return bytes.NewReader(data), err
}

func (a *UpscaleAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, body)
}

type upscaleResult struct {
	RequestID     string       `json:"request_id"`
	Status        string       `json:"status"`
	QueuePosition *int         `json:"queue_position,omitempty"`
	Error         string       `json:"error,omitempty"`
	Image         *upscaleFile `json:"image,omitempty"`
	Video         *upscaleFile `json:"video,omitempty"`
	ExecPool      string       `json:"exec_pool,omitempty"`
}
type upscaleFile struct {
	URL         string `json:"url"`
	ContentType string `json:"content_type,omitempty"`
}

func (a *UpscaleAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	var q upscaleResult
	if err != nil || len(data) > 1<<20 || common.Unmarshal(data, &q) != nil || !validID(q.RequestID) || q.Error != "" || (resp.StatusCode != 200 && resp.StatusCode != 202) || (q.Status != "" && q.Status != "IN_QUEUE" && q.Status != "IN_PROGRESS" && q.Status != "COMPLETED") {
		return "", nil, service.TaskErrorWrapperLocal(fmt.Errorf("fal acceptance could not be confirmed; retain the original task"), "upscale_submission_unknown", 502)
	}
	if q.Status == "" {
		q.Status = "IN_QUEUE"
	}
	// Store only the identity and status; supplier URLs and logs do not belong in
	// the create receipt. Queries always reconstruct the trusted application URL.
	var qPos *int
	if q.Status == "IN_QUEUE" {
		qPos = normalizeFalQueuePosition(a.baseURL, q.QueuePosition)
	}
	data, _ = common.Marshal(upscaleResult{RequestID: q.RequestID, Status: q.Status, QueuePosition: qPos})
	c.JSON(http.StatusAccepted, service.FalUpscaleReceipt(c.Request.Context(), &model.Task{TaskID: info.PublicTaskID, Status: model.TaskStatusSubmitted, Properties: model.Properties{OriginModelName: info.OriginModelName}, PrivateData: model.TaskPrivateData{QueuePosition: qPos}, SubmitTime: time.Now().Unix()}))
	return q.RequestID, data, nil
}

func (a *UpscaleAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}

func (a *UpscaleAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	id, _ := body["task_id"].(string)
	name, _ := body["model"].(string)
	spec, ok := ratio_setting.FalUpscaleForModel(name)
	if !ok || !validID(id) {
		return nil, fmt.Errorf("invalid upscale task identity")
	}
	if spec.SelfHosted {
		if err := ratio_setting.ValidateSelfHostedFalBaseURL(base); err != nil {
			return nil, err
		}
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	// fal's official SDK polls/cancels the parent application (owner/alias).
	root := strings.TrimRight(base, "/") + "/" + spec.EffectivePollRoot() + id
	status, code, err := upscaleQuery(ctx, client, http.MethodGet, root+"/status", key)
	if err != nil {
		return nil, err
	}
	if code != 200 && code != 202 {
		return nil, fmt.Errorf("fal status returned HTTP %d", code)
	}
	var q upscaleResult
	if common.Unmarshal(status, &q) != nil || q.RequestID != id {
		return nil, fmt.Errorf("fal status identity mismatch")
	}
	if q.Status == "COMPLETED" && q.Error == "" {
		data, code, err := upscaleQuery(ctx, client, http.MethodGet, root, key)
		if err != nil {
			return nil, err
		}
		if code == 422 {
			if spec.SelfHosted {
				q.Error = "Upscaling failed"
			} else {
				q.Error = "Topaz upscaling failed"
			}
		} else if code != 200 {
			return nil, fmt.Errorf("fal result returned HTTP %d", code)
		} else {
			var output upscaleResult
			if common.Unmarshal(data, &output) != nil {
				return nil, fmt.Errorf("invalid Topaz result")
			}
			if output.Error != "" {
				q.Error = output.Error
			} else {
				q.Image, q.Video = output.Image, output.Video
				if pool := relaycommon.NormalizeSelfHostedExecPool(output.ExecPool); pool != "" {
					q.ExecPool = pool
				}
				if (spec.MediaType == "image" && (q.Image == nil || q.Video != nil)) || (spec.MediaType == "video" && (q.Video == nil || q.Image != nil)) {
					return nil, relaycommon.NewTerminalSuccessMissingOutputError("Topaz result media type mismatch")
				}
			}
			// Delivery queries never wait for the separate billing API. The
			// durable task poll reconciles the original invoice after completion.
		}
	}
	if q.Status == "IN_QUEUE" {
		q.QueuePosition = normalizeFalQueuePosition(base, q.QueuePosition)
	} else {
		q.QueuePosition = nil
	}
	data, err := common.Marshal(q)
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data))}, err
}

func upscaleQuery(ctx context.Context, client *http.Client, method, target, key string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid fal queue URL")
	}
	setHeaders(req, key)
	copyClient := *client
	copyClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := copyClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("fal queue query failed")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil || len(data) > 1<<20 {
		return nil, resp.StatusCode, fmt.Errorf("invalid fal queue response")
	}
	return data, resp.StatusCode, nil
}

func (a *UpscaleAdaptor) ParseTaskResult(data []byte) (*relaycommon.TaskInfo, error) {
	var q upscaleResult
	if common.Unmarshal(data, &q) != nil || !validID(q.RequestID) {
		return nil, fmt.Errorf("invalid Topaz status")
	}
	result := &relaycommon.TaskInfo{
		TaskID:   q.RequestID,
		ExecPool: relaycommon.NormalizeSelfHostedExecPool(q.ExecPool),
	}
	switch q.Status {
	case "IN_QUEUE":
		result.Status, result.Progress = model.TaskStatusSubmitted, taskcommon.ProgressSubmitted
		if q.QueuePosition != nil && *q.QueuePosition > 0 {
			pos := *q.QueuePosition
			result.QueuePosition = &pos
		}
	case "IN_PROGRESS", "CANCELLATION_REQUESTED":
		result.Status, result.Progress = model.TaskStatusInProgress, taskcommon.ProgressInProgress
	case "CANCELLED":
		result.Status, result.Progress, result.Reason = model.TaskStatusFailure, taskcommon.ProgressComplete, sanitizeUpscaleFailureReason(q.Error, "Upscaling cancelled")
		return result, nil
	case "ERROR", "FAILED":
		result.Status, result.Progress, result.Reason = model.TaskStatusFailure, taskcommon.ProgressComplete, sanitizeUpscaleFailureReason(q.Error, "Upscaling failed")
		return result, nil
	case "COMPLETED":
		if q.Error != "" {
			result.Status, result.Progress, result.Reason = model.TaskStatusFailure, taskcommon.ProgressComplete, sanitizeUpscaleFailureReason(q.Error, "Upscaling failed")
			return result, nil
		}
		file := q.Image
		if q.Video != nil {
			if file != nil {
				return nil, fmt.Errorf("ambiguous Topaz output")
			}
			file = q.Video
		}
		if file == nil {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("Topaz completion is missing result")
		}
		u, err := url.Parse(file.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("invalid Topaz result URL")
		}
		ct := normalizedMediaType(file.ContentType)
		if q.Image != nil && ct != "" && ct != "image/png" && ct != "image/jpeg" || q.Video != nil && ct != "" && ct != "video/mp4" {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("invalid Topaz output format")
		}
		result.Status, result.Progress, result.Url = model.TaskStatusSuccess, taskcommon.ProgressComplete, file.URL
	default:
		return nil, fmt.Errorf("unknown Topaz queue status")
	}
	return result, nil
}

func (a *UpscaleAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	return common.Marshal(service.FalUpscaleReceipt(context.Background(), task))
}

// Cancellation is a request, not proof of a terminal failure or a refund.
func CancelUpscale(ctx context.Context, base, key, id, proxy string, modelName ...string) error {
	if !validID(id) {
		return fmt.Errorf("invalid upscale request ID")
	}
	pollRoot := "topaz/upscale/requests/"
	if len(modelName) > 0 {
		name := strings.TrimSpace(modelName[0])
		spec, ok := ratio_setting.FalUpscaleForModel(name)
		if !ok {
			return fmt.Errorf("unknown upscale model for cancellation")
		}
		if spec.SelfHosted {
			if err := ratio_setting.ValidateSelfHostedFalBaseURL(base); err != nil {
				return err
			}
		}
		pollRoot = spec.EffectivePollRoot()
	}
	if strings.TrimSpace(base) == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeFal]
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return fmt.Errorf("fal cancellation unavailable")
	}
	data, status, err := upscaleQuery(ctx, client, http.MethodPut, strings.TrimRight(base, "/")+"/"+pollRoot+id+"/cancel", key)
	if err != nil || (status != 200 && status != 202) {
		return fmt.Errorf("fal cancellation could not be confirmed")
	}
	var ack struct {
		Status    string `json:"status"`
		Success   bool   `json:"success"`
		RequestID string `json:"request_id"`
	}
	if common.Unmarshal(data, &ack) != nil || (!ack.Success && ack.Status != "CANCELLATION_REQUESTED" && ack.Status != "CANCELLED") || (ack.RequestID != "" && ack.RequestID != id) {
		return fmt.Errorf("fal cancellation acknowledgement is invalid")
	}
	return nil
}

// CancelUpscaleWithConfirm sends PUT .../cancel and performs one follow-up
// status GET so queued self-hosted upscale tasks that cancel synchronously can
// be finalized and refunded immediately.
func CancelUpscaleWithConfirm(ctx context.Context, base, key, id, proxy string, modelName ...string) (confirmedCancelled bool, alreadyCompleted bool, notCancellable bool, err error) {
	if !validID(id) {
		return false, false, false, fmt.Errorf("invalid upscale request ID")
	}
	pollRoot := "topaz/upscale/requests/"
	if len(modelName) > 0 {
		name := strings.TrimSpace(modelName[0])
		spec, ok := ratio_setting.FalUpscaleForModel(name)
		if !ok {
			return false, false, false, fmt.Errorf("unknown upscale model for cancellation")
		}
		if spec.SelfHosted {
			if err := ratio_setting.ValidateSelfHostedFalBaseURL(base); err != nil {
				return false, false, false, err
			}
		}
		pollRoot = spec.EffectivePollRoot()
	}
	if strings.TrimSpace(base) == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeFal]
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return false, false, false, fmt.Errorf("fal cancellation unavailable")
	}
	reqRoot := strings.TrimRight(base, "/") + "/" + pollRoot + url.PathEscape(id)
	return cancelFalQueueRequest(ctx, client, reqRoot, key, id)
}
