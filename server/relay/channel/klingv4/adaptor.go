package klingv4

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

const (
	KlingImageCreatePath      = "/image-generation/kling-4.0"
	KlingLongImageCreatePath  = "/long-image-generation/kling-4.0"
	KlingTasksPath            = "/tasks"
	KlingConcurrencyLimitCode = 1303
	maxKlingImageRespBytes    = 4 << 20
)

var (
	validKlingImageTaskIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

	klingImageIsOverseasEndpoint = func(rawURL string) bool {
		u, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil {
			return false
		}
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		return strings.Contains(host, "singapore") || strings.Contains(host, "global") || strings.Contains(host, "-sg")
	}
	klingImageLookupCachedBridge = service.LookupCachedOverseasReferenceMediaURL
	klingImageBridgeOverseasURL  = service.BridgeOverseasReferenceMediaURL
)

type Adaptor struct {
	openai.Adaptor
	apiKey         string
	baseURL        string
	modelName      string
	isLongImage    bool
	priceQuality   string
	tier           string
	resultType     string
	outputCount    int
	refCount       int
	resultFormat   string
	pricedContract [32]byte
	pollInterval   time.Duration
	pollTimeout    time.Duration
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
	a.Adaptor.Init(info)
	a.apiKey = strings.TrimSpace(info.ApiKey)
	base := strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeKlingV4]
	}
	a.baseURL = base
	info.ChannelBaseUrl = base
	if a.pollInterval <= 0 {
		a.pollInterval = 3 * time.Second
	}
	if a.pollTimeout <= 0 {
		a.pollTimeout = service.SyncImageWait
	}
}

func (a *Adaptor) SetPollTimingForTest(interval, timeout time.Duration) {
	a.pollInterval = interval
	a.pollTimeout = timeout
}

func (a *Adaptor) GetChannelName() string {
	return "KlingV4"
}

func (a *Adaptor) GetModelList() []string {
	return []string{
		constant.KlingV4VideoModel,
		constant.KlingV4FlashVideoModel,
		constant.KlingImage40Model,
		constant.KlingLongImage40Model,
	}
}

func (a *Adaptor) RequiresImageRequestConversion(*relaycommon.RelayInfo) bool {
	return true
}

func (a *Adaptor) SupportsDirectImageMedia(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	return constant.IsKlingV4ImageModel(info.OriginModelName) || constant.IsKlingV4ImageModel(info.UpstreamModelName)
}

func (a *Adaptor) ValidateDirectImageMedia(_ *relaycommon.RelayInfo, r *dto.ImageRequest) error {
	if r == nil {
		return errors.New("image request is required")
	}
	_, err := r.NormalizeKlingImage()
	return err
}

func (a *Adaptor) createPath(info *relaycommon.RelayInfo) string {
	if a.isLongImage {
		return KlingLongImageCreatePath
	}
	if info != nil && (constant.IsKlingLongImageModel(info.OriginModelName) || constant.IsKlingLongImageModel(info.UpstreamModelName)) {
		return KlingLongImageCreatePath
	}
	return KlingImageCreatePath
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info.RelayMode != relayconstant.RelayModeImagesGenerations && info.RelayMode != relayconstant.RelayModeImagesEdits {
		return "", errors.New("Kling 4.0 synchronous adaptor supports image requests only")
	}
	return a.resolvedBaseURL(info) + a.createPath(info), nil
}

func (a *Adaptor) resolvedBaseURL(info *relaycommon.RelayInfo) string {
	base := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if base == "" && info != nil {
		base = strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	}
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeKlingV4]
	}
	return base
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, header *http.Header, info *relaycommon.RelayInfo) error {
	key := a.apiKey
	if key == "" && info != nil {
		key = strings.TrimSpace(info.ApiKey)
	}
	header.Set("Authorization", "Bearer "+key)
	header.Set("Content-Type", "application/json")
	header.Set("Accept", "application/json")
	return nil
}

func (a *Adaptor) ConvertImageRequest(_ *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	if info.RelayMode != relayconstant.RelayModeImagesGenerations && info.RelayMode != relayconstant.RelayModeImagesEdits {
		return nil, errors.New("Kling 4.0 synchronous adaptor supports image requests only")
	}
	if strings.TrimSpace(a.apiKey) == "" {
		return nil, errors.New("Kling 4.0 API key is missing")
	}
	if !constant.IsKlingV4ImageModel(info.OriginModelName) {
		return nil, errors.New("Kling 4.0 image channel only supports kling-image-4.0 and kling-long-image-4.0")
	}
	selectionReq := request
	selectionReq.Model = info.OriginModelName
	sel, err := selectionReq.NormalizeKlingImage()
	if err != nil {
		return nil, err
	}
	if !info.PriceData.UsePrice || info.PriceData.ModelPrice <= 0 || info.PriceData.ImagePricing == nil {
		return nil, errors.New("Kling 4.0 image model requires an explicit per-image price for each resolution tier")
	}
	expectedQuality := sel.PriceQuality
	if expectedQuality == "" {
		expectedQuality = "standard"
	}
	totalRefs := sel.TotalReferenceCount()
	if info.PriceData.ImagePricing.Quality != expectedQuality || info.PriceData.ImagePricing.Resolution != sel.Tier || info.PriceData.ImagePricing.OutputCount != sel.MaxOutputs || info.PriceData.ImagePricing.ReferenceCount != totalRefs {
		return nil, errors.New("Kling 4.0 image request tier, quality, output count, or reference count does not match priced contract")
	}

	var payload map[string]any
	if sel.IsLongImage {
		contents := make([]map[string]any, 0, 1+totalRefs)
		contents = append(contents, map[string]any{
			"type": "prompt",
			"text": strings.TrimSpace(request.Prompt),
		})
		for i, img := range sel.Images {
			contents = append(contents, map[string]any{
				"type": "refer_image",
				"url":  img,
				"id":   fmt.Sprintf("image_%d", i+1),
			})
		}
		if sel.StyleReferImage != "" {
			contents = append(contents, map[string]any{
				"type": "style_refer_image",
				"url":  sel.StyleReferImage,
				"id":   "style_1",
			})
		}
		if sel.SubjectReferImage != "" {
			contents = append(contents, map[string]any{
				"type": "subject_refer_image",
				"url":  sel.SubjectReferImage,
				"id":   "subject_1",
			})
		}
		settings := map[string]any{
			"skill":      sel.Skill,
			"resolution": sel.Resolution,
		}
		if sel.Skill == "ecommerce" {
			settings["length"] = sel.Length
		}
		payload = map[string]any{
			"contents": contents,
			"settings": settings,
			"options": map[string]any{
				"watermark_info": map[string]any{
					"enabled": sel.Watermark,
				},
			},
		}
	} else {
		contents := make([]map[string]any, 0, 1+totalRefs)
		contents = append(contents, map[string]any{
			"type": "prompt",
			"text": strings.TrimSpace(request.Prompt),
		})
		for i, img := range sel.Images {
			contents = append(contents, map[string]any{
				"type": "refer_image",
				"url":  img,
				"id":   fmt.Sprintf("image_%d", i+1),
			})
		}
		for _, elem := range sel.Elements {
			contents = append(contents, map[string]any{
				"type":       "element",
				"element_id": elem.ElementID,
				"id":         elem.ID,
			})
		}
		settings := map[string]any{
			"result_type":  sel.ResultType,
			"resolution":   sel.Resolution,
			"aspect_ratio": sel.AspectRatio,
		}
		if sel.ResultType == "series" {
			settings["series_amount"] = sel.MaxOutputs
		} else {
			settings["n"] = sel.MaxOutputs
		}
		payload = map[string]any{
			"contents": contents,
			"settings": settings,
			"options": map[string]any{
				"watermark_info": map[string]any{
					"enabled": sel.Watermark,
				},
			},
		}
	}

	a.modelName = info.OriginModelName
	a.isLongImage = sel.IsLongImage
	a.priceQuality = expectedQuality
	a.tier = sel.Tier
	a.resultType = sel.ResultType
	a.outputCount = sel.MaxOutputs
	a.refCount = totalRefs
	a.resultFormat = sel.ResponseFormat
	a.pricedContract = klingImageContractHash(sel.IsLongImage, expectedQuality, sel.Resolution, sel.ResultType, sel.MaxOutputs, totalRefs)
	return payload, nil
}

func klingImageContractHash(isLongImage bool, priceQuality, resolution, resultType string, outputCount, refCount int) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%t|%s|%s|%s|%d|%d",
		isLongImage,
		strings.ToLower(strings.TrimSpace(priceQuality)),
		strings.ToLower(strings.TrimSpace(resolution)),
		strings.ToLower(strings.TrimSpace(resultType)),
		outputCount,
		refCount,
	)))
}

type klingImageCreateEnvelope struct {
	Code      int    `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
	Error     *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Data struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"data"`
}

type klingImageOutput struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
	URL  string `json:"url,omitempty"`
}

type klingImageTaskItem struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	Message       string `json:"message,omitempty"`
	TaskStatusMsg string `json:"task_status_msg,omitempty"`
	FailReason    string `json:"fail_reason,omitempty"`
	Error         *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Outputs []klingImageOutput `json:"outputs,omitempty"`
}

type klingImagePollEnvelope struct {
	Code      int    `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
	Error     *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Data []klingImageTaskItem `json:"data"`
}

type klingImageResultEnvelope struct {
	Create  *klingImageCreateEnvelope `json:"create,omitempty"`
	Poll    *klingImagePollEnvelope   `json:"poll,omitempty"`
	TaskID  string                    `json:"task_id,omitempty"`
	Unknown bool                      `json:"unknown,omitempty"`
}

func klingImageEnvelopeResponse(env klingImageResultEnvelope) *http.Response {
	body, _ := common.Marshal(env)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func klingImageUnknownResponse(taskID string) *http.Response {
	return klingImageEnvelopeResponse(klingImageResultEnvelope{TaskID: taskID, Unknown: true})
}

func verifyKlingImageBodyContract(body []byte, expected [32]byte, isLongImage bool) error {
	var submitted struct {
		Contents []struct {
			Type string `json:"type"`
		} `json:"contents"`
		Settings struct {
			Skill        string          `json:"skill"`
			Length       string          `json:"length"`
			ResultType   string          `json:"result_type"`
			Resolution   string          `json:"resolution"`
			N            int             `json:"n"`
			SeriesAmount json.RawMessage `json:"series_amount"`
		} `json:"settings"`
	}
	if err := common.Unmarshal(body, &submitted); err != nil {
		return errors.New("invalid Kling Image 4.0 request body")
	}
	if isLongImage {
		refs := 0
		for _, item := range submitted.Contents {
			switch strings.ToLower(strings.TrimSpace(item.Type)) {
			case "refer_image", "style_refer_image", "subject_refer_image":
				refs++
			case "element":
				return errors.New("Kling Long Image 4.0 overrides must not add element references")
			}
		}
		skill := strings.ToLower(strings.TrimSpace(submitted.Settings.Skill))
		priceQuality := ""
		switch skill {
		case "webpage":
			priceQuality = "webpage"
		case "ecommerce":
			length := strings.ToLower(strings.TrimSpace(submitted.Settings.Length))
			if length == "" {
				length = "medium"
			}
			priceQuality = "ecommerce_" + length
		default:
			return errors.New("Kling Long Image 4.0 overrides must preserve settings.skill")
		}
		if klingImageContractHash(true, priceQuality, submitted.Settings.Resolution, "single", 1, refs) != expected {
			return errors.New("Kling Long Image 4.0 overrides must not alter skill, length, resolution, or reference count")
		}
		return nil
	}
	refs := 0
	for _, item := range submitted.Contents {
		typ := strings.ToLower(strings.TrimSpace(item.Type))
		if typ == "refer_image" || typ == "element" {
			refs++
		}
	}
	resultType := strings.ToLower(strings.TrimSpace(submitted.Settings.ResultType))
	if resultType == "" {
		resultType = "single"
	}
	outCount := submitted.Settings.N
	if resultType == "series" {
		if err := common.Unmarshal(submitted.Settings.SeriesAmount, &outCount); err != nil {
			return errors.New("Kling Image 4.0 overrides must preserve series_amount")
		}
	}
	if klingImageContractHash(false, "standard", submitted.Settings.Resolution, resultType, outCount, refs) != expected {
		return errors.New("Kling Image 4.0 overrides must not alter resolution, output count, or reference count")
	}
	return nil
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, reader io.Reader) (any, error) {
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
	}
	if err := verifyKlingImageBodyContract(body, a.pricedContract, a.isLongImage); err != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
	}

	base := a.resolvedBaseURL(info)
	overseas := klingImageIsOverseasEndpoint(base)
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	if overseas {
		body = rewriteKlingImageCachedRefs(ctx, body)
	}

	resp, reqErr := a.postCreate(ctx, base, info, body)
	if reqErr != nil {
		return nil, reqErr
	}
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxKlingImageRespBytes+1))
	_ = resp.Body.Close()
	if readErr != nil || len(respBody) > maxKlingImageRespBytes {
		return nil, errors.New("invalid Kling Image 4.0 submission response; result unknown")
	}

	// Retry once via overseas R2 bridge only if Kling overseas rejected reference download before creating a task.
	if overseas && resp.StatusCode == http.StatusBadRequest && !hasKlingCreateTaskID(respBody) && looksLikeKlingDownloadError(respBody) {
		if bridged, changed, bridgeErr := bridgeKlingImageRefs(ctx, body); bridgeErr == nil && changed {
			resp2, err2 := a.postCreate(ctx, base, info, bridged)
			if err2 != nil {
				return nil, err2
			}
			b2, r2 := io.ReadAll(io.LimitReader(resp2.Body, maxKlingImageRespBytes+1))
			_ = resp2.Body.Close()
			if r2 != nil || len(b2) > maxKlingImageRespBytes {
				return nil, errors.New("invalid Kling Image 4.0 submission response; result unknown")
			}
			resp = resp2
			respBody = b2
		}
	}

	if resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusRequestTimeout {
		return nil, fmt.Errorf("Kling Image 4.0 upstream HTTP %d; result unknown", resp.StatusCode)
	}

	var created klingImageCreateEnvelope
	if err := common.Unmarshal(respBody, &created); err != nil {
		if resp.StatusCode == http.StatusTooManyRequests {
			return klingImageEnvelopeResponse(klingImageResultEnvelope{
				Create: &klingImageCreateEnvelope{Code: KlingConcurrencyLimitCode, Message: "rate limit exceeded"},
			}), nil
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return klingImageEnvelopeResponse(klingImageResultEnvelope{
				Create: &klingImageCreateEnvelope{Code: resp.StatusCode, Message: "Kling Image 4.0 rejected submission"},
			}), nil
		}
		return nil, errors.New("invalid Kling Image 4.0 submission response; result unknown")
	}
	if constant.IsKlingAmbiguousServerCode(created.Code) {
		return nil, fmt.Errorf("Kling Image 4.0 upstream server error (code %d); result unknown", created.Code)
	}
	if (constant.IsKlingRetryableFailoverCode(created.Code) || resp.StatusCode == http.StatusTooManyRequests) && strings.TrimSpace(created.Data.ID) == "" {
		if !constant.IsKlingRetryableFailoverCode(created.Code) {
			created.Code = KlingConcurrencyLimitCode
		}
		return klingImageEnvelopeResponse(klingImageResultEnvelope{Create: &created}), nil
	}
	if created.Code != 0 || (created.Error != nil && created.Error.Message != "") || resp.StatusCode != http.StatusOK {
		if created.Code == 0 && resp.StatusCode != http.StatusOK {
			created.Code = resp.StatusCode
		}
		return klingImageEnvelopeResponse(klingImageResultEnvelope{Create: &created}), nil
	}

	taskID := strings.TrimSpace(created.Data.ID)
	if !validKlingImageTaskIDRe.MatchString(taskID) {
		return nil, errors.New("Kling Image 4.0 omitted valid task ID; result unknown")
	}
	if err := service.SetSyncImageUpstreamIdentity(c, taskID, created.RequestID); err != nil {
		c.Set("sync_image_poll_stop_reason", "identity_persist_failed")
		return klingImageUnknownResponse(taskID), nil
	}
	if c.GetBool("durable_sync_image") && c.GetString(service.MediaTaskRefContextKey) != "" {
		c.Set("sync_image_poll_stop_reason", "managed_async_handoff")
		return klingImageUnknownResponse(taskID), nil
	}

	pollCtx, cancel := context.WithTimeout(ctx, a.pollTimeout)
	defer cancel()
	lastReason := "wait_timeout"
	for {
		timer := time.NewTimer(a.pollInterval)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			c.Set("sync_image_poll_stop_reason", lastReason)
			return klingImageUnknownResponse(taskID), nil
		case <-timer.C:
		}

		queryCtx, queryCancel := context.WithTimeout(pollCtx, 15*time.Second)
		pollResp, pollStatus, pollErr := a.queryTask(queryCtx, base, info, taskID)
		queryCancel()
		if pollErr != nil {
			lastReason = "query_transport"
			continue
		}
		if pollStatus == http.StatusTooManyRequests || pollStatus >= 500 || pollResp == nil {
			lastReason = "query_response_invalid"
			continue
		}
		if pollResp.RequestID != "" {
			if err := service.SetSyncImageUpstreamIdentity(c, taskID, pollResp.RequestID); err != nil {
				c.Set("sync_image_poll_stop_reason", "identity_persist_failed")
				return klingImageUnknownResponse(taskID), nil
			}
		}
		if pollResp.Code != 0 {
			if pollResp.Code == 1302 || pollResp.Code == KlingConcurrencyLimitCode || constant.IsKlingAmbiguousServerCode(pollResp.Code) {
				lastReason = "query_rate_limited"
				continue
			}
			c.Set("sync_image_poll_stop_reason", "query_rejected")
			return klingImageEnvelopeResponse(klingImageResultEnvelope{Poll: pollResp, TaskID: taskID, Unknown: true}), nil
		}
		if len(pollResp.Data) == 0 || strings.TrimSpace(pollResp.Data[0].ID) != taskID {
			c.Set("sync_image_poll_stop_reason", "query_task_mismatch")
			return klingImageUnknownResponse(taskID), nil
		}
		switch strings.ToLower(strings.TrimSpace(pollResp.Data[0].Status)) {
		case "succeeded", "failed":
			return klingImageEnvelopeResponse(klingImageResultEnvelope{Poll: pollResp, TaskID: taskID, Unknown: false}), nil
		case "submitted", "processing", "pending", "":
			lastReason = "wait_timeout"
		default:
			c.Set("sync_image_poll_stop_reason", "query_status_unrecognized")
			return klingImageUnknownResponse(taskID), nil
		}
	}
}

func (a *Adaptor) postCreate(ctx context.Context, base string, info *relaycommon.RelayInfo, body []byte) (*http.Response, error) {
	proxy := ""
	if info != nil {
		proxy = info.ChannelSetting.Proxy
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+a.createPath(info), bytes.NewReader(body))
	if err != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
	}
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return client.Do(req)
}

func (a *Adaptor) queryTask(ctx context.Context, base string, info *relaycommon.RelayInfo, taskID string) (*klingImagePollEnvelope, int, error) {
	proxy := ""
	if info != nil {
		proxy = info.ChannelSetting.Proxy
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, 0, err
	}
	uri := base + KlingTasksPath + "?task_ids=" + url.QueryEscape(taskID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer service.CloseResponseBodyGracefully(resp)
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxKlingImageRespBytes+1))
	if err != nil || len(data) > maxKlingImageRespBytes {
		return nil, resp.StatusCode, errors.New("invalid Kling Image 4.0 status body")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	var parsed klingImagePollEnvelope
	if err := common.Unmarshal(data, &parsed); err != nil {
		return nil, resp.StatusCode, err
	}
	return &parsed, resp.StatusCode, nil
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	normalized, err := a.NormalizeImageResponse(c, resp, info)
	if err != nil {
		return nil, err
	}
	return openai.OpenaiHandlerWithUsage(c, info, normalized)
}

func (a *Adaptor) NormalizeImageResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*http.Response, *types.NewAPIError) {
	service.LimitDirectImageResponse(c, resp)
	defer service.CloseResponseBodyGracefully(resp)

	var env klingImageResultEnvelope
	if resp == nil || resp.Body == nil || common.DecodeJson(resp.Body, &env) != nil {
		return nil, types.NewErrorWithStatusCode(errors.New("invalid Kling Image 4.0 result"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if env.Unknown {
		return nil, types.NewErrorWithStatusCode(errors.New("Kling Image 4.0 result is unknown; query the original task instead of resubmitting"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if env.Create != nil {
		msg := strings.TrimSpace(env.Create.Message)
		if env.Create.Error != nil && strings.TrimSpace(env.Create.Error.Message) != "" {
			msg = strings.TrimSpace(env.Create.Error.Message)
		}
		if msg == "" {
			msg = fmt.Sprintf("Kling Image 4.0 rejected submission (code %d)", env.Create.Code)
		}
		if constant.IsKlingRetryableFailoverCode(env.Create.Code) {
			return nil, types.NewErrorWithStatusCode(
				&types.ImageSubmissionRejection{Reason: types.ImageRejectionCapacity, Cause: errors.New(msg)},
				types.ErrorCodeBadResponseStatusCode,
				http.StatusTooManyRequests,
			)
		}
		switch env.Create.Code {
		case 1000, 1001, 1002, 1003, 1004, 1103, 1305:
			return nil, types.NewErrorWithStatusCode(
				fmt.Errorf("Kling Image 4.0 upstream authorization error (code %d)", env.Create.Code),
				types.ErrorCodeBadResponseStatusCode,
				http.StatusBadGateway,
				types.ErrOptionWithSkipRetry(),
			)
		}
		return nil, types.NewErrorWithStatusCode(errors.New(msg), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if env.Poll == nil || len(env.Poll.Data) == 0 {
		return nil, types.NewErrorWithStatusCode(errors.New("Kling Image 4.0 result is missing task data"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	item := env.Poll.Data[0]
	status := strings.ToLower(strings.TrimSpace(item.Status))
	if status == "failed" {
		msg := extractKlingImageTaskError(item)
		return nil, types.NewErrorWithStatusCode(errors.New(msg), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if status != "succeeded" {
		return nil, types.NewErrorWithStatusCode(errors.New("Kling Image 4.0 task did not complete"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}

	urls := make([]string, 0, len(item.Outputs))
	for _, out := range item.Outputs {
		if strings.EqualFold(strings.TrimSpace(out.Type), "image") && strings.TrimSpace(out.URL) != "" {
			urls = append(urls, strings.TrimSpace(out.URL))
		}
	}
	if len(urls) == 0 {
		return nil, types.NewErrorWithStatusCode(errors.New("Kling Image 4.0 succeeded with no image outputs"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if a.outputCount > 0 && len(urls) > a.outputCount {
		return nil, types.NewErrorWithStatusCode(errors.New("Kling Image 4.0 returned more images than requested"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if info != nil && info.PriceData.ImagePricing != nil && len(urls) > info.PriceData.ImagePricing.OutputCount {
		return nil, types.NewErrorWithStatusCode(errors.New("Kling Image 4.0 returned more images than priced"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}

	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	downloadCtx, cancelDownload := service.StableOpenAIImageContext(ctx)
	defer cancelDownload()

	images := make([]map[string]string, 0, len(urls))
	for _, rawURL := range urls {
		if a.resultFormat == "b64_json" && !(service.COSImageTransferEnabled() && c != nil && c.GetBool("durable_sync_image")) {
			encoded, err := downloadKlingImageBase64(downloadCtx, rawURL)
			if err != nil {
				return nil, types.NewErrorWithStatusCode(errors.New("Kling Image 4.0 generated image but download failed; do not resubmit"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
			images = append(images, map[string]string{"b64_json": encoded})
		} else {
			images = append(images, map[string]string{"url": rawURL})
		}
	}

	body, _ := common.Marshal(map[string]any{
		"created":    time.Now().Unix(),
		"data":       images,
		"task_id":    env.TaskID,
		"request_id": env.Poll.RequestID,
		"usage":      &dto.Usage{PromptTokens: 1, TotalTokens: 1},
	})
	if info != nil {
		info.PriceData.AddOtherRatio("n", float64(len(images)))
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}, nil
}

func extractKlingImageTaskError(item klingImageTaskItem) string {
	if item.Error != nil && strings.TrimSpace(item.Error.Message) != "" {
		return strings.TrimSpace(item.Error.Message)
	}
	for _, cand := range []string{item.Message, item.TaskStatusMsg, item.FailReason} {
		if trimmed := strings.TrimSpace(cand); trimmed != "" {
			return trimmed
		}
	}
	return "Kling Image 4.0 generation failed"
}

func downloadKlingImageBase64(ctx context.Context, rawURL string) (string, error) {
	body, _, handled, err := service.FetchStableOpenAIImageURL(ctx, rawURL)
	if !handled {
		body, _, err = imagefetch.Download(ctx, rawURL, service.MaxStableOpenAIImageBytes)
		if err == nil {
			_, err = imagefetch.Validate(body)
		}
	}
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(body), nil
}

func hasKlingCreateTaskID(body []byte) bool {
	var parsed klingImageCreateEnvelope
	return common.Unmarshal(body, &parsed) == nil && strings.TrimSpace(parsed.Data.ID) != ""
}

func looksLikeKlingDownloadError(body []byte) bool {
	lower := strings.ToLower(string(body))
	hasDownload := strings.Contains(lower, "download") || strings.Contains(lower, "fetch") || strings.Contains(lower, "timeout") || strings.Contains(lower, "unreachable") || strings.Contains(lower, "failed to get")
	hasFailure := strings.Contains(lower, "fail") || strings.Contains(lower, "error") || strings.Contains(lower, "timeout") || strings.Contains(lower, "unreachable") || strings.Contains(lower, "invalid") || strings.Contains(lower, "cannot")
	return hasDownload && hasFailure
}

func isKlingImageURLContentType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "refer_image", "style_refer_image", "subject_refer_image":
		return true
	default:
		return false
	}
}

func rewriteKlingImageCachedRefs(ctx context.Context, body []byte) []byte {
	var parsed struct {
		Contents []struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"contents"`
	}
	if common.Unmarshal(body, &parsed) != nil {
		return body
	}
	updated := body
	for i, item := range parsed.Contents {
		if !isKlingImageURLContentType(item.Type) || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(item.URL)), "http") {
			continue
		}
		if bridged, ok := klingImageLookupCachedBridge(ctx, item.URL); ok && bridged != "" && bridged != item.URL {
			if next, err := sjson.SetBytes(updated, "contents."+strconv.Itoa(i)+".url", bridged); err == nil {
				updated = next
			}
		}
	}
	return updated
}

func bridgeKlingImageRefs(ctx context.Context, body []byte) ([]byte, bool, error) {
	var parsed struct {
		Contents []struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"contents"`
	}
	if err := common.Unmarshal(body, &parsed); err != nil {
		return body, false, err
	}
	updated := body
	changed := false
	for i, item := range parsed.Contents {
		if !isKlingImageURLContentType(item.Type) || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(item.URL)), "http") {
			continue
		}
		bridged, err := klingImageBridgeOverseasURL(ctx, item.URL)
		if err != nil {
			common.SysLog(fmt.Sprintf("klingv4 image r2 bridge skipped: %v", err))
			continue
		}
		if bridged != "" && bridged != item.URL {
			next, setErr := sjson.SetBytes(updated, "contents."+strconv.Itoa(i)+".url", bridged)
			if setErr != nil {
				return body, false, setErr
			}
			updated = next
			changed = true
		}
	}
	return updated, changed, nil
}

var _ channel.Adaptor = (*Adaptor)(nil)
