package ali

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
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	aliAsyncImageCreatePath     = "/api/v1/services/aigc/image-generation/generation"
	aliAsyncImageTaskPath       = "/api/v1/tasks/"
	maxAliAsyncImageBytes       = 8 << 20
	aliAsyncTooManyImagesErrMsg = "DashScope returned more images than requested"
)

type aliAsyncImageResultEnvelope struct {
	Create  *AliResponse `json:"create,omitempty"`
	Poll    *AliResponse `json:"poll,omitempty"`
	TaskID  string       `json:"task_id,omitempty"`
	Unknown bool         `json:"unknown,omitempty"`
	HTTP    int          `json:"http,omitempty"`
}

func (a *Adaptor) isAsyncImageV2(info *relaycommon.RelayInfo) bool {
	if a.asyncImageV2 {
		return true
	}
	if info == nil || info.ChannelMeta == nil {
		return false
	}
	return constant.IsAliDashScopeAsyncImageProtocol(info.ChannelType, info.OriginModelName, info.UpstreamModelName, info.ChannelSetting.AliImageProtocol)
}

func (a *Adaptor) RequiresImageRequestConversion(info *relaycommon.RelayInfo) bool {
	return a.isAsyncImageV2(info)
}

func (a *Adaptor) SupportsDirectImageMedia(info *relaycommon.RelayInfo) bool {
	return a.isAsyncImageV2(info)
}

func (a *Adaptor) ValidateDirectImageMedia(info *relaycommon.RelayInfo, r *dto.ImageRequest) error {
	if !a.isAsyncImageV2(info) {
		return errors.New("direct image media is only enabled for dashscope_async_v2 routes")
	}
	if r == nil {
		return errors.New("image request is required")
	}
	_, err := r.NormalizeAliAsyncImage()
	return err
}

func (a *Adaptor) SetAsyncPollTimingForTest(interval, timeout time.Duration) {
	a.pollInterval = interval
	a.pollTimeout = timeout
}

func (a *Adaptor) resolvedAsyncBaseURL(info *relaycommon.RelayInfo) string {
	base := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if base == "" && info != nil {
		base = strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	}
	if base == "" {
		base = "https://dashscope.aliyuncs.com"
	}
	return base
}

func (a *Adaptor) resolvedAsyncAPIKey(info *relaycommon.RelayInfo) string {
	key := strings.TrimSpace(a.apiKey)
	if key == "" && info != nil {
		key = strings.TrimSpace(info.ApiKey)
	}
	return key
}

func (a *Adaptor) convertAsyncImageV2Request(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	sel, err := request.NormalizeAliAsyncImage()
	if err != nil {
		return nil, err
	}
	if info != nil && info.PriceData.ImagePricing != nil {
		priced := info.PriceData.ImagePricing
		if priced.Resolution != "" && priced.Resolution != sel.Tier {
			return nil, errors.New("DashScope async image tier does not match priced contract")
		}
		if priced.OutputCount > 0 && priced.OutputCount != sel.N {
			return nil, errors.New("DashScope async image output count does not match priced contract")
		}
		if priced.ReferenceCount != len(sel.References) {
			return nil, errors.New("DashScope async image reference count does not match priced contract")
		}
	}

	modelName := strings.TrimSpace(request.Model)
	if info != nil && strings.TrimSpace(info.UpstreamModelName) != "" {
		modelName = strings.TrimSpace(info.UpstreamModelName)
	}

	content := make([]AliMediaContent, 0, len(sel.References)+1)
	for _, ref := range sel.References {
		content = append(content, AliMediaContent{Image: ref})
	}
	content = append(content, AliMediaContent{Text: request.Prompt})

	params := map[string]any{
		"n":               sel.N,
		"response_format": "url",
		"prompt_extend":   sel.PromptExtend,
	}
	if sel.DashScopeSize != "" {
		params["size"] = sel.DashScopeSize
	}
	if sel.ConsistentEdit {
		params["consistent_edit"] = true
	}
	if sel.ForceRGBA {
		params["force_rgba"] = true
	}
	if sel.PromptExtend {
		if sel.PromptExtendMode != "" {
			params["prompt_extend_mode"] = sel.PromptExtendMode
		}
		if sel.EnableThinking != nil {
			params["enable_thinking"] = *sel.EnableThinking
		}
	}
	if sel.NegativePrompt != "" {
		params["negative_prompt"] = sel.NegativePrompt
	}
	if sel.Seed != nil {
		params["seed"] = *sel.Seed
	}
	if sel.Watermark != nil {
		params["watermark"] = *sel.Watermark
	}

	a.modelName = modelName
	a.outputCount = sel.N
	a.resultFormat = sel.ResponseFormat
	if strings.TrimSpace(a.requestID) == "" {
		a.requestID = uuid.NewString()
	}

	return map[string]any{
		"model": modelName,
		"input": map[string]any{
			"messages": []map[string]any{
				{
					"role":    "user",
					"content": content,
				},
			},
		},
		"parameters": params,
	}, nil
}

func (a *Adaptor) doAsyncImageV2Request(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	body, err := io.ReadAll(requestBody)
	if err != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
	}
	base := a.resolvedAsyncBaseURL(info)
	apiKey := a.resolvedAsyncAPIKey(info)
	if apiKey == "" {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("DashScope API key is missing")}
	}
	if strings.TrimSpace(a.requestID) == "" {
		a.requestID = uuid.NewString()
	}

	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	resp, err := a.postAsyncImageV2(ctx, base, apiKey, info, body)
	if err != nil {
		return nil, err
	}
	defer service.CloseResponseBodyGracefully(resp)

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxAliAsyncImageBytes+1))
	if err != nil || len(respBody) > maxAliAsyncImageBytes {
		return nil, errors.New("invalid DashScope submission response; result unknown")
	}

	if resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusRequestTimeout {
		return nil, fmt.Errorf("DashScope upstream HTTP %d; result unknown", resp.StatusCode)
	}

	var created AliResponse
	if err := common.Unmarshal(respBody, &created); err != nil {
		return aliAsyncImageEnvelopeResponse(aliAsyncImageResultEnvelope{
			Create: &AliResponse{AliError: AliError{Code: strconv.Itoa(resp.StatusCode), Message: "DashScope rejected submission"}},
			HTTP:   resp.StatusCode,
		}), nil
	}

	if resp.StatusCode != http.StatusOK || created.Code != "" || created.Output.Code != "" || (created.Message != "" && strings.TrimSpace(created.Output.TaskId) == "") {
		return aliAsyncImageEnvelopeResponse(aliAsyncImageResultEnvelope{
			Create: &created,
			HTTP:   resp.StatusCode,
		}), nil
	}

	taskID := strings.TrimSpace(created.Output.TaskId)
	if taskID == "" {
		return nil, errors.New("DashScope omitted output.task_id; result unknown")
	}
	reqID := strings.TrimSpace(created.RequestId)
	if reqID == "" {
		reqID = a.requestID
	}
	if c != nil {
		if err := service.SetSyncImageUpstreamIdentity(c, taskID, reqID); err != nil {
			c.Set("sync_image_poll_stop_reason", "identity_persist_failed")
			return aliAsyncImageUnknownResponse(taskID), nil
		}
		if c.GetBool("durable_sync_image") && c.GetString(service.MediaTaskRefContextKey) != "" {
			c.Set("sync_image_poll_stop_reason", "managed_async_handoff")
			return aliAsyncImageUnknownResponse(taskID), nil
		}
	}

	interval := a.pollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	timeout := a.pollTimeout
	if timeout <= 0 {
		timeout = service.SyncImageWait
	}
	wait := interval
	pollCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	lastReason := "wait_timeout"
	for {
		timer := time.NewTimer(wait)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			if c != nil {
				c.Set("sync_image_poll_stop_reason", lastReason)
			}
			return aliAsyncImageUnknownResponse(taskID), nil
		case <-timer.C:
		}

		queryCtx, queryCancel := context.WithTimeout(pollCtx, 30*time.Second)
		pollResp, pollStatus, retryAfter, pollErr := a.queryAsyncImageV2Task(queryCtx, base, apiKey, info, taskID)
		queryCancel()
		if pollErr != nil {
			lastReason = "query_transport"
			wait = nextAliPollBackoff(wait, retryAfter, interval)
			continue
		}
		if pollStatus == http.StatusTooManyRequests || pollStatus == http.StatusBadGateway || pollStatus == http.StatusServiceUnavailable || pollStatus == http.StatusGatewayTimeout || pollResp == nil {
			lastReason = "query_rate_limited"
			wait = nextAliPollBackoff(wait, retryAfter, interval)
			continue
		}
		if pollStatus != http.StatusOK {
			if c != nil {
				c.Set("sync_image_poll_stop_reason", "query_rejected")
			}
			return aliAsyncImageEnvelopeResponse(aliAsyncImageResultEnvelope{
				Poll:    pollResp,
				TaskID:  taskID,
				Unknown: true,
				HTTP:    pollStatus,
			}), nil
		}
		if strings.TrimSpace(pollResp.RequestId) != "" && c != nil {
			if err := service.SetSyncImageUpstreamIdentity(c, taskID, pollResp.RequestId); err != nil {
				c.Set("sync_image_poll_stop_reason", "identity_persist_failed")
				return aliAsyncImageUnknownResponse(taskID), nil
			}
		}

		switch strings.ToUpper(strings.TrimSpace(pollResp.Output.TaskStatus)) {
		case "SUCCEEDED":
			return aliAsyncImageEnvelopeResponse(aliAsyncImageResultEnvelope{Poll: pollResp, TaskID: taskID, HTTP: http.StatusOK}), nil
		case "FAILED", "CANCELED":
			return aliAsyncImageEnvelopeResponse(aliAsyncImageResultEnvelope{Poll: pollResp, TaskID: taskID, HTTP: http.StatusOK}), nil
		case "PENDING", "RUNNING", "":
			lastReason = "wait_timeout"
			wait = nextAliPollBackoff(wait, retryAfter, interval)
		case "UNKNOWN":
			if c != nil {
				c.Set("sync_image_poll_stop_reason", "query_status_unknown")
			}
			return aliAsyncImageUnknownResponse(taskID), nil
		default:
			if c != nil {
				c.Set("sync_image_poll_stop_reason", "query_status_unrecognized")
			}
			return aliAsyncImageUnknownResponse(taskID), nil
		}
	}
}

func nextAliPollBackoff(current, retryAfter, base time.Duration) time.Duration {
	if retryAfter > 0 {
		if retryAfter > 10*time.Second {
			return 10 * time.Second
		}
		return retryAfter
	}
	next := current * 2
	if next < base {
		next = base
	}
	if next > 8*time.Second {
		next = 8 * time.Second
	}
	return next
}

func (a *Adaptor) postAsyncImageV2(ctx context.Context, base, apiKey string, info *relaycommon.RelayInfo, body []byte) (*http.Response, error) {
	if !isValidAliAsyncImageBaseURL(base) {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("DashScope async image base URL is invalid")}
	}
	proxy := ""
	if info != nil {
		proxy = info.ChannelSetting.Proxy
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+aliAsyncImageCreatePath, bytes.NewReader(body))
	if err != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-DashScope-Async", "enable")
	if a.requestID != "" {
		req.Header.Set("X-Request-ID", a.requestID)
	}
	return client.Do(req)
}

func (a *Adaptor) queryAsyncImageV2Task(ctx context.Context, base, apiKey string, info *relaycommon.RelayInfo, taskID string) (*AliResponse, int, time.Duration, error) {
	if !isValidAliAsyncImageBaseURL(base) {
		return nil, 0, 0, errors.New("DashScope async image base URL is invalid")
	}
	proxy := ""
	if info != nil {
		proxy = info.ChannelSetting.Proxy
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, 0, 0, err
	}
	uri := strings.TrimRight(base, "/") + aliAsyncImageTaskPath + url.PathEscape(taskID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, 0, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, 0, err
	}
	defer service.CloseResponseBodyGracefully(resp)
	retryAfter := parseRetryAfterSeconds(resp.Header.Get("Retry-After"))
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAliAsyncImageBytes+1))
	if err != nil || len(data) > maxAliAsyncImageBytes {
		return nil, resp.StatusCode, retryAfter, errors.New("invalid DashScope status body")
	}
	var parsed AliResponse
	if err := common.Unmarshal(data, &parsed); err != nil {
		return nil, resp.StatusCode, retryAfter, err
	}
	return &parsed, resp.StatusCode, retryAfter, nil
}

func parseRetryAfterSeconds(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}

func (a *Adaptor) NormalizeImageResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*http.Response, *types.NewAPIError) {
	service.LimitDirectImageResponse(c, resp)
	defer service.CloseResponseBodyGracefully(resp)
	var env aliAsyncImageResultEnvelope
	if err := common.DecodeJson(resp.Body, &env); err != nil {
		return nil, types.NewErrorWithStatusCode(errors.New("invalid DashScope image result"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if env.Unknown {
		return nil, types.NewErrorWithStatusCode(errors.New("DashScope image result is unknown; query the original task instead of resubmitting"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if env.Create != nil {
		code := env.Create.Code
		if code == "" {
			code = env.Create.Output.Code
		}
		msg := env.Create.Message
		if msg == "" {
			msg = env.Create.Output.Message
		}
		if msg == "" {
			msg = "DashScope rejected image generation request"
		}
		status := env.HTTP
		if status < 400 || status >= 600 {
			status = http.StatusBadRequest
		}
		return nil, types.WithOpenAIError(types.OpenAIError{
			Message: msg,
			Type:    "ali_error",
			Code:    code,
		}, status)
	}
	if env.Poll == nil {
		return nil, types.NewErrorWithStatusCode(errors.New("DashScope image result missing task payload"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	status := strings.ToUpper(strings.TrimSpace(env.Poll.Output.TaskStatus))
	if status != "SUCCEEDED" {
		code := strings.TrimSpace(env.Poll.Output.Code)
		if code == "" {
			code = status
		}
		msg := strings.TrimSpace(env.Poll.Output.Message)
		if msg == "" {
			msg = fmt.Sprintf("DashScope image task ended with status %s", status)
		}
		return nil, types.WithOpenAIError(types.OpenAIError{
			Message: msg,
			Type:    "ali_error",
			Code:    code,
		}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	var images []map[string]string
	for _, choice := range env.Poll.Output.Choices {
		for _, part := range choice.Message.Content {
			img := strings.TrimSpace(part.Image)
			if img != "" {
				images = append(images, map[string]string{"url": img})
			}
		}
	}
	if len(images) == 0 {
		for _, res := range env.Poll.Output.Results {
			u := strings.TrimSpace(res.Url)
			if u != "" {
				images = append(images, map[string]string{"url": u})
			}
		}
	}
	if len(images) == 0 {
		return nil, types.NewErrorWithStatusCode(errors.New("DashScope task succeeded with no images"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	maxAllowed := a.outputCount
	if maxAllowed <= 0 || maxAllowed > constant.AliAsyncImageMaxOutputs {
		maxAllowed = constant.AliAsyncImageMaxOutputs
	}
	if len(images) > maxAllowed {
		return nil, types.NewErrorWithStatusCode(errors.New(aliAsyncTooManyImagesErrMsg), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if info != nil && info.PriceData.ImagePricing == nil {
		info.PriceData.AddOtherRatio("n", float64(len(images)))
	}
	out, err := common.Marshal(map[string]any{
		"created":    time.Now().Unix(),
		"data":       images,
		"task_id":    env.TaskID,
		"request_id": env.Poll.RequestId,
		"usage":      &dto.Usage{PromptTokens: 1, TotalTokens: 1},
	})
	if err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(out)),
	}, nil
}

func (a *Adaptor) doAsyncImageV2Response(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	normalized, apiErr := a.NormalizeImageResponse(c, resp, info)
	if apiErr != nil {
		return nil, apiErr
	}
	return openai.OpenaiHandlerWithUsage(c, info, normalized)
}

func aliAsyncImageEnvelopeResponse(env aliAsyncImageResultEnvelope) *http.Response {
	body, _ := common.Marshal(env)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func aliAsyncImageUnknownResponse(taskID string) *http.Response {
	return aliAsyncImageEnvelopeResponse(aliAsyncImageResultEnvelope{
		TaskID:  taskID,
		Unknown: true,
	})
}

func isValidAliAsyncImageBaseURL(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if strings.Contains(u.Path, "..") {
		return false
	}
	return true
}

func isAliSubmissionUnconfirmed(code, msg string) bool {
	return strings.EqualFold(strings.TrimSpace(code), "submission_unconfirmed") ||
		strings.Contains(strings.ToLower(msg), "submission_unconfirmed")
}

// Keep unused import check satisfied in builds where relayconstant is referenced by adaptor.go.
var _ = relayconstant.RelayModeImagesGenerations
