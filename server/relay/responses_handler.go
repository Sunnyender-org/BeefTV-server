package relay

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func ValidateCodexResponsesLitePreflight(_ *gin.Context, _ *relaycommon.RelayInfo) *types.NewAPIError {
	return nil
}

func ResponsesHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	info.InitChannelMeta(c)
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		switch info.ApiType {
		case appconstant.APITypeOpenAI:
		default:
			return types.NewErrorWithStatusCode(
				fmt.Errorf("unsupported endpoint %q for api type %d", "/v1/responses/compact", info.ApiType),
				types.ErrorCodeInvalidRequest,
				http.StatusBadRequest,
				types.ErrOptionWithSkipRetry(),
			)
		}
	}

	responsesReq, newAPIError := openAIResponsesRequestFromRelayRequest(info.Request)
	if newAPIError != nil {
		return newAPIError
	}

	clientWantsStream := responsesReq.IsStream(c)
	info.ClientWantsStream = clientWantsStream
	openai.ResetSummaryCompaction(c, info)

	request, err := common.DeepCopy(responsesReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to GeneralOpenAIRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	// Decode only our versioned, plaintext envelope before any provider conversion.
	// Native ciphertext stays opaque and unchanged.
	portableInput, _, errPortable := relaycommon.ReplayPortableResponsesInput(request.Input)
	if errPortable != nil {
		return types.NewError(errPortable, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	request.Input = portableInput
	if err := openai.ValidateSummaryCompactionHistory(info, request.Input); err != nil {
		return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage(), types.ErrOptionWithStatusCode(http.StatusBadRequest))
	}

	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	adaptor := responsesAdaptorForInfo(info)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)
	var requestBodyBytes []byte
	// Claude always requires Responses-to-Messages conversion, including cache markers.
	// Body passthrough is only meaningful when the wire protocols agree.
	if (model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled) && info.ApiType != appconstant.APITypeAnthropic && info.ApiType != appconstant.APITypeGemini &&
		!openai.UsesSummaryCompaction(info, request.Input) {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		bodyBytes, err := storage.Bytes()
		if err != nil {
			return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		bodyBytes, err = service.ApplyOpenAISafetyIdentifier(c, info, bodyBytes)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		bodyBytes, err = relaycommon.SanitizeOpenAIResponsesPayload(bodyBytes)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		if service.ShouldForceResponsesFreshSession(c) {
			bodyBytes, err = service.SanitizeOpenAIResponsesFreshSessionPayload(bodyBytes)
			if err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
		}
		bodyBytes, err = relaycommon.SanitizeUnsupportedModelParams(bodyBytes, info)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		requestBodyBytes = bodyBytes
	} else {
		convertedRequest, err := adaptor.ConvertOpenAIResponsesRequest(c, info, *request)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
		jsonData, err := common.Marshal(convertedRequest)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		// remove disabled fields for OpenAI Responses API
		jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		jsonData, err = service.ApplyOpenAISafetyIdentifier(c, info, jsonData)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		if info.GetFinalRequestRelayFormat() == types.RelayFormatOpenAIResponses && !c.GetBool(relaycommon.ResponsesUpstreamChatPayloadContextKey) {
			jsonData, err = relaycommon.SanitizeOpenAIResponsesPayload(jsonData)
			if err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
		}
		if service.ShouldForceResponsesFreshSession(c) {
			jsonData, err = service.SanitizeOpenAIResponsesFreshSessionPayload(jsonData)
			if err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
		}

		// apply param override
		if len(info.ParamOverride) > 0 {
			jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
			if err != nil {
				return newAPIErrorFromParamOverride(err)
			}
		}
		jsonData, err = relaycommon.SanitizeUnsupportedModelParams(jsonData, info)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		if common.DebugEnabled {
			println("requestBody: ", string(jsonData))
		}
		requestBodyBytes = jsonData
	}

	if openai.UsesSummaryCompaction(info, request.Input) {
		requestBodyBytes, err = openai.PrepareSummaryCompactionPayload(c, info, requestBodyBytes)
		if err != nil {
			if errors.Is(err, openai.ErrOpaqueCompactionHistory) {
				return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage(), types.ErrOptionWithStatusCode(http.StatusBadRequest))
			}
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}

	var httpResp *http.Response
	resp, err := doResponsesRequest(c, info, requestBodyBytes, adaptor.DoRequest)
	if err != nil {
		// The GPT pre-output probe may return an HTTP-200 SSE error before
		// DoResponse runs. Classify it just like an HTTP rejection so the
		// controller can apply the same history-safe recovery policy.
		apiErr := types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
		return service.NormalizeResponsesEncryptedContextMismatch(c.Request.Context(), apiErr)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	if resp != nil {
		httpResp = resp.(*http.Response)
		info.IsStream = info.IsStream || strings.HasPrefix(httpResp.Header.Get("Content-Type"), "text/event-stream")

		if httpResp.StatusCode != http.StatusOK {
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			newAPIError = service.NormalizeResponsesEncryptedContextMismatch(c.Request.Context(), newAPIError)
			// reset status code 重置状态码
			service.ResetStatusCode(newAPIError, statusCodeMappingStr)
			return newAPIError
		}
	}

	usage, newAPIError := adaptor.DoResponse(c, httpResp, info)
	if newAPIError != nil {
		// reset status code 重置状态码
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return newAPIError
	}

	usageDto := usage.(*dto.Usage)
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		originModelName := info.OriginModelName
		originPriceData := info.PriceData

		_, err := helper.ModelPriceHelper(c, info, info.GetEstimatePromptTokens(), &types.TokenCountMeta{})
		if err != nil {
			info.OriginModelName = originModelName
			info.PriceData = originPriceData
			return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry(), types.ErrOptionWithStatusCode(http.StatusBadRequest))
		}
		service.PostTextConsumeQuota(c, info, usageDto, nil)

		info.OriginModelName = originModelName
		info.PriceData = originPriceData
		return nil
	}

	if strings.HasPrefix(info.OriginModelName, "gpt-4o-audio") {
		service.PostAudioConsumeQuota(c, info, usageDto, "")
	} else {
		service.PostTextConsumeQuota(c, info, usageDto, nil)
	}
	return nil
}

const (
	// Five immediate retries keep a transient Codex capacity blip on the selected
	// channel. Every retry excludes the account that was just rejected, so a
	// multi-account channel rotates through its remaining accounts first. If the
	// channel runs out of accounts or all retry attempts are rejected, the
	// controller excludes only this request's channel and selects another one;
	// no persistent channel or account cooldown is applied.
	codexSameChannelOverloadRetryLimit = 5
	codexEarlyStreamProbeLimit         = 256 << 10
	codexOverloadErrorBodyLimit        = 64 << 10
)

type responsesDoRequest func(*gin.Context, *relaycommon.RelayInfo, io.Reader) (any, error)

func doResponsesRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	requestBody []byte,
	doRequest responsesDoRequest,
) (any, error) {
	if doRequest == nil {
		return nil, fmt.Errorf("responses request function is nil")
	}
	resp, err := doRequest(c, info, bytes.NewReader(requestBody))
	if err != nil {
		return resp, err
	}
	if httpResp, ok := resp.(*http.Response); ok {
		if apiErr := probeOpenAIPreOutput(c, info, httpResp); apiErr != nil {
			return nil, apiErr
		}
	}
	return resp, nil
}

// probeCodexOverloadResponse recognises an upstream overload that arrived
// before any generated output was committed, in either of the two shapes the
// CPA sidecar can deliver it: an HTTP error status whose JSON body carries the
// overload (the upstream refused on the wire, or the sidecar buffered the
// handshake and failed the attempt itself), or an HTTP 200 event stream whose
// first substantive event is the overload. Non-overload responses are handed
// back untouched, with any consumed bytes replayed.
func probeCodexOverloadResponse(resp *http.Response) *types.NewAPIError {
	if resp == nil || resp.Body == nil {
		return nil
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return probeCodexOverloadErrorResponse(resp)
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))), "text/event-stream") {
		return nil
	}
	return probeCodexEarlyStreamOverload(resp)
}

func probeCodexOverloadErrorResponse(resp *http.Response) *types.NewAPIError {
	originalBody := resp.Body
	buffered, readErr := io.ReadAll(io.LimitReader(originalBody, codexOverloadErrorBodyLimit+1))
	replay := func() {
		resp.Body = &replayResponseBody{
			Reader: io.MultiReader(bytes.NewReader(buffered), originalBody),
			Closer: originalBody,
		}
	}
	if readErr != nil || len(buffered) > codexOverloadErrorBodyLimit {
		replay()
		return nil
	}
	var payload struct {
		Error *types.OpenAIError `json:"error"`
	}
	if err := common.Unmarshal(buffered, &payload); err != nil || payload.Error == nil {
		replay()
		return nil
	}
	apiErr := types.WithOpenAIError(*payload.Error, resp.StatusCode)
	if !service.IsServerOverloadedRelayError(apiErr) {
		replay()
		return nil
	}
	_ = originalBody.Close()
	return apiErr
}

type replayResponseBody struct {
	io.Reader
	io.Closer
}

func probeCodexEarlyStreamOverload(resp *http.Response) *types.NewAPIError {
	return probeEarlyStreamFailure(resp, false)
}

// Reuse the bounded, byte-preserving Codex prelude probe, but return early
// provider errors to the outer Relay loop rather than adding an inner retry.
func probeOpenAIPreOutput(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
	return probeOpenAIPreOutputWithTimeout(c, info, resp, channel.OpenAIPreOutputTimeout)
}

func probeOpenAIPreOutputWithTimeout(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, timeout time.Duration) *types.NewAPIError {
	if info == nil {
		return nil
	}
	// A unary client can still receive SSE from an upstream. Do not impose a
	// generation deadline on unary headers, but bound its confirmed SSE prelude.
	if !info.OpenAIPreOutputProbe && resp != nil && channel.CanProbeOpenAIPreOutput(c, info, resp.Request) &&
		resp.Body != nil && resp.StatusCode == http.StatusOK &&
		strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		info.OpenAIPreOutputProbe = true
		info.EnableUpstreamOutputTracking()
		cancelBeforeOutput := info.CaptureUpstreamCancelGuard()
		body := resp.Body
		timer := time.AfterFunc(timeout, func() { cancelBeforeOutput(func() { _ = body.Close() }) })
		defer timer.Stop()
	}
	if !info.OpenAIPreOutputProbe {
		return nil
	}
	defer func() { info.OpenAIPreOutputProbe = false }()
	if resp != nil && resp.StatusCode == http.StatusOK &&
		strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return probeEarlyStreamFailure(resp, true, info.TryMarkUpstreamSemanticOutput)
	}
	if !info.TryMarkUpstreamSemanticOutput() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return types.NewOpenAIError(fmt.Errorf("upstream response raced pre-output cancellation"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	return nil
}

func probeEarlyStreamFailure(resp *http.Response, allowEarlyFailure bool, admitCallbacks ...func() bool) *types.NewAPIError {
	if resp == nil || resp.Body == nil || resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil
	}

	originalBody := resp.Body
	limited := &io.LimitedReader{R: originalBody, N: codexEarlyStreamProbeLimit}
	reader := bufio.NewReader(limited)
	var buffered bytes.Buffer
	var dataLines []string
	var eventType string
	classify := func(data string) (*types.NewAPIError, bool) {
		// Match the downstream Responses parser: SSE event supplies the type
		// only when the JSON payload omits it. Normalize for classification
		// alone; the buffered wire bytes must remain untouched for replay.
		if eventType != "" && gjson.Valid(data) && gjson.Get(data, "type").String() == "" {
			var err error
			data, err = sjson.Set(data, "type", eventType)
			if err != nil {
				return nil, false
			}
		}
		return classifyEarlyStreamFrame(data, resp.StatusCode, allowEarlyFailure)
	}

	replay := func() {
		resp.Body = &replayResponseBody{
			Reader: io.MultiReader(bytes.NewReader(buffered.Bytes()), reader, originalBody),
			Closer: originalBody,
		}
	}
	admit := func() *types.NewAPIError {
		replay()
		if len(admitCallbacks) > 0 && !admitCallbacks[0]() {
			_ = originalBody.Close()
			// We have seen output or an unknown/truncated frame. Even if the
			// timer won, it is never safe to turn these bytes into a replay.
			return types.NewOpenAIError(fmt.Errorf("upstream output raced cancellation"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		return nil
	}

	for buffered.Len() <= codexEarlyStreamProbeLimit {
		line, readErr := reader.ReadString('\n')
		buffered.WriteString(line)
		if allowEarlyFailure && resp.Request != nil && resp.Request.Context().Err() != nil &&
			!errors.Is(context.Cause(resp.Request.Context()), channel.ErrOpenAIPreOutputTimeout) {
			_ = originalBody.Close()
			return types.NewErrorWithStatusCode(resp.Request.Context().Err(), service.RelayErrorCodeClientDisconnected, 499, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		if limited.N == 0 {
			return admit()
		}
		trimmed := strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(trimmed, "event:"):
			eventType = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		case strings.HasPrefix(trimmed, "data:"):
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
		case trimmed == "":
			if len(dataLines) > 0 {
				data := strings.Join(dataLines, "\n")
				dataLines = dataLines[:0]
				if overloadErr, lifecycleOnly := classify(data); overloadErr != nil {
					_ = originalBody.Close()
					return overloadErr
				} else if !lifecycleOnly {
					return admit()
				}
			}
			eventType = ""
		}
		if readErr != nil {
			if len(dataLines) > 0 {
				data := strings.Join(dataLines, "\n")
				if overloadErr, lifecycleOnly := classify(data); overloadErr != nil {
					_ = originalBody.Close()
					return overloadErr
				} else if !lifecycleOnly {
					return admit()
				}
			}
			if allowEarlyFailure {
				_ = originalBody.Close()
				if errors.Is(readErr, context.Canceled) &&
					(resp.Request == nil || !errors.Is(context.Cause(resp.Request.Context()), channel.ErrOpenAIPreOutputTimeout)) {
					return types.NewErrorWithStatusCode(readErr, service.RelayErrorCodeClientDisconnected, 499, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
				}
				return types.NewOpenAIError(fmt.Errorf("upstream stream ended before usable output"), types.ErrorCodeEmptyResponse, http.StatusBadGateway)
			}
			replay()
			return nil
		}
	}

	return admit()
}

func classifyEarlyStreamFrame(data string, status int, allowEarlyFailure bool) (*types.NewAPIError, bool) {
	if !gjson.Valid(data) {
		return nil, strings.TrimSpace(data) == ""
	}
	if gjson.Get(data, "response.usage.output_tokens").Int() > 0 || gjson.Get(data, "usage.completion_tokens").Int() > 0 {
		return nil, false
	}
	for _, path := range []string{"response.output", "output", "tool_calls", "function_call", "web_search_call", "item", "choices.0.message.tool_calls", "choices.0.message.function_call", "choices.0.message.content"} {
		v := gjson.Get(data, path)
		if v.Exists() && v.Type != gjson.Null && v.Raw != "[]" && v.Raw != "\"\"" {
			return nil, false
		}
	}
	if !allowEarlyFailure {
		return classifyCodexEarlyStreamFrame(data, status)
	}
	errJSON := gjson.Get(data, "error")
	if !errJSON.Exists() {
		errJSON = gjson.Get(data, "response.error")
	}
	if errJSON.IsObject() {
		// An error embedded in an unknown envelope or alongside choices can
		// contain work we do not understand. Keep the conservative replay gate.
		eventType := gjson.Get(data, "type").String()
		if (eventType != "" && eventType != "error" && eventType != "response.error" && eventType != "response.failed") ||
			len(gjson.Get(data, "choices").Array()) > 0 {
			return nil, false
		}
		var upstreamErr types.OpenAIError
		if common.UnmarshalJsonStr(errJSON.Raw, &upstreamErr) == nil {
			// Explicit capacity/server failures are retryable; validation/auth
			// errors keep a client-error status rather than being retried as 5xx.
			code := fmt.Sprint(upstreamErr.Code)
			s := http.StatusBadRequest
			if strings.Contains(code, "rate_limit") || code == "server_is_overloaded" || code == "overloaded_error" {
				s = http.StatusTooManyRequests
			} else if code == "server_error" || code == "internal_error" {
				s = http.StatusBadGateway
			}
			return types.WithOpenAIError(upstreamErr, s), false
		}
	}
	if gjson.Get(data, "object").String() == "chat.completion.chunk" {
		choices := gjson.Get(data, "choices")
		if !choices.IsArray() {
			return nil, false
		}
		for _, choice := range choices.Array() {
			if choice.Get("finish_reason").Type != gjson.Null {
				return nil, false
			}
			delta := choice.Get("delta")
			if !delta.IsObject() {
				return nil, false
			}
			safe := true
			delta.ForEach(func(k, v gjson.Result) bool {
				if k.String() != "role" && !(k.String() == "content" && (v.Type == gjson.Null || v.String() == "")) {
					safe = false
				}
				return true
			})
			if !safe {
				return nil, false
			}
		}
		return nil, true
	}
	return classifyCodexEarlyStreamFrame(data, status)
}

func classifyCodexEarlyStreamFrame(data string, upstreamStatus int) (*types.NewAPIError, bool) {
	data = strings.TrimSpace(data)
	if data == "" {
		return nil, true
	}
	if data == "[DONE]" {
		return nil, false
	}

	var frame struct {
		Type     string             `json:"type"`
		Error    *types.OpenAIError `json:"error"`
		Response *struct {
			Error *types.OpenAIError `json:"error"`
		} `json:"response"`
	}
	if err := common.UnmarshalJsonStr(data, &frame); err != nil {
		return nil, false
	}

	var upstreamErr *types.OpenAIError
	switch frame.Type {
	case "error", "response.error":
		upstreamErr = frame.Error
	case "response.failed":
		if frame.Response != nil {
			upstreamErr = frame.Response.Error
		}
	case "response.created", "response.in_progress", "response.queued",
		// The Codex WebSocket transport prefixes the response with account
		// metadata frames that carry no generated output. They arrive before
		// response.created, so treating them as substantive would end the probe
		// before the overload event can be seen.
		"codex.rate_limits", "codex.response.metadata":
		return nil, true
	default:
		// Any output item, delta, or unknown protocol event ends the safe retry
		// window. Replaying after this point could duplicate text or tool calls.
		return nil, false
	}
	if upstreamErr == nil {
		return nil, false
	}
	status := upstreamStatus
	if status >= http.StatusOK && status < http.StatusMultipleChoices {
		status = http.StatusServiceUnavailable
	}
	apiErr := types.WithOpenAIError(*upstreamErr, status)
	if !service.IsServerOverloadedRelayError(apiErr) {
		return nil, false
	}
	return apiErr, false
}

func openAIResponsesRequestFromRelayRequest(request any) (*dto.OpenAIResponsesRequest, *types.NewAPIError) {
	switch req := request.(type) {
	case *dto.OpenAIResponsesRequest:
		return req, nil
	case *dto.OpenAIResponsesCompactionRequest:
		return &dto.OpenAIResponsesRequest{
			Model:              req.Model,
			Input:              req.Input,
			ClientMetadata:     req.ClientMetadata,
			Instructions:       req.Instructions,
			Tools:              req.Tools,
			ParallelToolCalls:  req.ParallelToolCalls,
			Reasoning:          req.Reasoning,
			ServiceTier:        req.ServiceTier,
			Text:               req.Text,
			PreviousResponseID: req.PreviousResponseID,
			PromptCacheKey:     req.PromptCacheKey,
		}, nil
	default:
		return nil, types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected dto.OpenAIResponsesRequest or dto.OpenAIResponsesCompactionRequest, got %T", request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
}
