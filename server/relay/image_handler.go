package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func ImageHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	if service.DirectImageMedia(c) && c.GetString(service.MediaTaskRefContextKey) == "" {
		return directImageRequestError(errors.New("managed media submissions require /v1/media/tasks"))
	}
	c.Set(service.SyncImageAuditResultContextKey, "")
	info.InitChannelMeta(c)
	if info.ApiType == constant.APITypeTencent && strings.HasPrefix(info.ApiKey, "vod|") &&
		constant.TencentImageFallbackModel(info.OriginModelName) != "" && c.GetBool(service.ImageResultUnknownKey) && !c.GetBool(service.ImageTimeoutFailoverKey) {
		return types.NewErrorWithStatusCode(&service.OnlineExperienceSafeChannelRetryError{Cause: fmt.Errorf("previous image result is unknown; Tencent fallback cannot start another generation")}, types.ErrorCodeDoRequestFailed, http.StatusServiceUnavailable)
	}
	if err := service.SetSyncImageUpstreamIdentity(c, "", ""); err != nil {
		return types.NewErrorWithStatusCode(fmt.Errorf("cannot reset image upstream identity: %w", err), types.ErrorCodeDoRequestFailed, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
	}
	c.Set("image_attempt_count", c.GetInt("image_attempt_count")+1)
	c.Set(service.ImageNoRetryKey, false)
	c.Set(service.ImagePollingTimeoutKey, false)

	imageReq, ok := info.Request.(*dto.ImageRequest)
	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid request type, expected dto.ImageRequest, got %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if info.PriceData.ImagePricing != nil && dto.TencentImageFamily(info.OriginModelName) != "" && info.ApiType != constant.APITypeTencent {
		return types.NewErrorWithStatusCode(&service.OnlineExperienceSafeChannelRetryError{Cause: fmt.Errorf("priced Tencent image tiers require a Tencent OG channel")}, types.ErrorCodeConvertRequestFailed, http.StatusServiceUnavailable)
	}
	if info.PriceData.ImagePricing != nil && constant.IsKlingV4ImageModel(info.OriginModelName) && info.ApiType != constant.APITypeKlingV4 {
		return types.NewErrorWithStatusCode(&service.OnlineExperienceSafeChannelRetryError{Cause: fmt.Errorf("priced Kling Image 4.0 tiers require a Kling 4.0 channel")}, types.ErrorCodeConvertRequestFailed, http.StatusServiceUnavailable)
	}
	if info.PriceData.ImagePricing != nil && constant.IsNanoBanana3Model(info.OriginModelName) && info.ApiType != constant.APITypeTencent {
		return types.NewErrorWithStatusCode(&service.OnlineExperienceSafeChannelRetryError{Cause: fmt.Errorf("priced Nano Banana 3 tiers require a Tencent VOD channel")}, types.ErrorCodeConvertRequestFailed, http.StatusServiceUnavailable)
	}

	request, err := copyImageRequestForRoute(c, imageReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to ImageRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	request.Quality = dto.DefaultImageQuality(request.Model, request.Quality)
	image2 := strings.EqualFold(strings.TrimSpace(request.Model), "gpt-image-2")
	image2Low := image2 && request.Quality == "low"
	multipartImage2 := image2 && strings.Contains(c.GetHeader("Content-Type"), "multipart/form-data")
	if multipartImage2 && c.Request.MultipartForm != nil {
		c.Request.MultipartForm.Value["quality"] = []string{request.Quality}
	}

	_, managedImageRoute := info.ChannelSetting.ImageRoutes[info.OriginModelName]
	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if info.PriceData.ImagePricing != nil && info.PriceData.ImagePricing.TierMode == "area_1k_2k" &&
		!constant.IsAliDashScopeAsyncImageProtocol(info.ChannelType, info.OriginModelName, info.UpstreamModelName, info.ChannelSetting.AliImageProtocol) {
		return types.NewErrorWithStatusCode(&service.OnlineExperienceSafeChannelRetryError{Cause: fmt.Errorf("priced area_1k_2k image tiers require an opted-in DashScope async v2 channel")}, types.ErrorCodeConvertRequestFailed, http.StatusServiceUnavailable)
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)
	if apiErr := prepareDirectImageRoute(c, info, adaptor, request); apiErr != nil {
		return apiErr
	}
	slots := relaycommon.ImageReferenceSlots(request)
	if err := validateImageReferenceURLSchemes(slots); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	info.ImageReferenceSlots = slots
	relaycommon.SetImageReferenceSlots(c, slots)

	targetURL := info.ChannelBaseUrl
	if resolvedURL, urlErr := adaptor.GetRequestURL(info); urlErr == nil && strings.TrimSpace(resolvedURL) != "" {
		targetURL = resolvedURL
	}
	overseasTarget := !service.IsDurableSyncImage(info) && isOverseasImageEndpoint(targetURL)

	var (
		requestBody io.Reader
		jsonPayload []byte
	)

	if (info.PriceData.ImagePricing != nil || managedImageRoute) && c.Request.MultipartForm != nil && request.Size != "" {
		c.Request.MultipartForm.Value["size"] = []string{request.Size}
	}
	requiresConversion := info.ImageMediaProtocol == service.ManagedMediaProtocolV1 || isSelfHostedBiRefNetRoute(info, adaptor)
	if extension, ok := adaptor.(interface {
		RequiresImageRequestConversion(*relaycommon.RelayInfo) bool
	}); ok {
		requiresConversion = requiresConversion || extension.RequiresImageRequestConversion(info)
	}
	if !requiresConversion && !multipartImage2 && !(managedImageRoute && strings.Contains(c.GetHeader("Content-Type"), "multipart/form-data")) && (model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled || managedImageRoute) {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		requestBody = common.ReaderOnly(storage)
		seedreamPassThrough := constant.ResolveSeedreamFamily(info.OriginModelName, request.Model) != ""
		if image2Low || managedImageRoute || info.PriceData.ImagePricing != nil || seedreamPassThrough {
			// Retain unknown passthrough fields while making the default explicit.
			var body map[string]json.RawMessage
			if err := common.DecodeJson(requestBody, &body); err != nil || body == nil {
				return types.NewErrorWithStatusCode(fmt.Errorf("invalid image JSON body"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			if image2Low {
				body["quality"] = json.RawMessage(`"low"`)
			}
			if seedreamPassThrough {
				body["watermark"], _ = common.Marshal(request.Watermark != nil && *request.Watermark)
			}
			if managedImageRoute || info.PriceData.ImagePricing != nil || seedreamPassThrough {
				body["model"], _ = common.Marshal(request.Model)
				if request.Size != "" {
					body["size"], _ = common.Marshal(request.Size)
				}
			}
			data, err := common.Marshal(body)
			if err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
			if len(info.ParamOverride) > 0 {
				data, err = relaycommon.ApplyImageParamOverride(data, info)
				if err != nil {
					return newAPIErrorFromParamOverride(err)
				}
			}
			jsonPayload = data
			requestBody = bytes.NewReader(data)
		} else if overseasTarget && len(slots) > 0 && strings.Contains(strings.ToLower(c.GetHeader("Content-Type")), "application/json") {
			rawBytes, readErr := io.ReadAll(common.ReaderOnly(storage))
			if readErr != nil {
				return types.NewErrorWithStatusCode(readErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			jsonPayload = rawBytes
			requestBody = bytes.NewReader(rawBytes)
		}
	} else {
		convertedRequest, err := convertImageForRoute(c, info, adaptor, *request)
		if err != nil {
			var reference *service.ImageReferenceUploadError
			if errors.As(err, &reference) {
				return service.ImageReferencePreparationAPIError(err)
			}
			if paramErr := types.NewInvalidParameterAPIError(err); paramErr != nil {
				return paramErr
			}
			// Convert failures are caused by client input (bad model, bad N,
			// missing prompt, kill switch, …) — surface as 4xx so clients
			// can distinguish "bad request" from "server failed". Defaulting
			// to 500 here meant gpt_image's `n>1` rejection looked like a
			// server outage to OpenAI-compatible clients.
			return types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)

		switch convertedRequest.(type) {
		case *bytes.Buffer:
			requestBody = convertedRequest.(io.Reader)
		default:
			jsonData, err := common.Marshal(convertedRequest)
			if err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}

			// apply param override
			if len(info.ParamOverride) > 0 {
				jsonData, err = relaycommon.ApplyImageParamOverride(jsonData, info)
				if err != nil {
					return newAPIErrorFromParamOverride(err)
				}
			}

			if common.DebugEnabled {
				logger.LogDebug(c, fmt.Sprintf("image request body size: %d bytes", len(jsonData)))
			}
			jsonPayload = jsonData
			requestBody = bytes.NewBuffer(jsonData)
		}
	}

	if service.IsDurableSyncImage(info) {
		return durableSyncImage(c, info, adaptor, requestBody)
	}

	rawPayloadBeforeWarm := jsonPayload
	var warmReplacements []service.OverseasReferenceReplacement
	if overseasTarget && len(jsonPayload) > 0 && c != nil && c.Request != nil {
		if warmed, replacements := service.RewriteCachedOverseasReferenceJSON(c.Request.Context(), jsonPayload); len(replacements) > 0 {
			jsonPayload = warmed
			requestBody = bytes.NewReader(jsonPayload)
			warmReplacements = replacements
			recordImageSlotReplacements(c, info, replacements)
		}
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	// This attempt's audit material. controller.Relay publishes one task-log row
	// per client request once the last retry has settled; nothing here changes
	// what the caller receives.
	dispatched := false
	settledQuota := 0
	capture := &syncImageCapture{}
	defer func() {
		if !dispatched {
			return
		}
		identity := service.GetSyncImageUpstreamIdentity(c)
		service.StashSyncImageAudit(c, service.SyncImageTaskResult{
			UpstreamTaskID:      identity.TaskID,
			UpstreamRequestID:   identity.RequestID,
			Action:              syncImageTaskAction(info),
			UpstreamBody:        capture.Bytes(),
			Err:                 newAPIError,
			Quota:               settledQuota,
			ValidatedImageToken: c.GetString(service.SyncImageAuditResultContextKey),
		})
	}()

	if err := service.PrepareManagedImageTask(c, info); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeDoRequestFailed, 503, types.ErrOptionWithSkipRetry())
	}
	if err := service.MarkManagedImageDispatched(c); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeDoRequestFailed, 503, types.ErrOptionWithSkipRetry())
	}
	// Committed to the upstream send from here on.
	dispatched = true
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
		service.ApplyImageRetryPolicy(c, newAPIError, 0)
		return newAPIError
	}
	var httpResp *http.Response
	prepareSyncImageResponse := func(rawResp any) {
		if rawResp == nil {
			return
		}
		httpResp = rawResp.(*http.Response)
		service.LimitDirectImageResponse(c, httpResp)
		info.IsStream = info.IsStream || strings.HasPrefix(httpResp.Header.Get("Content-Type"), "text/event-stream")
		if httpResp.Body != nil {
			httpResp.Body, capture = tapSyncImageResponse(httpResp.Body)
		}
		if httpResp.StatusCode == http.StatusCreated && info.ApiType == constant.APITypeReplicate {
			// replicate channel returns 201 Created when using Prefer: wait, treat it as success.
			httpResp.StatusCode = http.StatusOK
		}
	}
	if resp != nil {
		prepareSyncImageResponse(resp)
		if httpResp.StatusCode != http.StatusOK {
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			warmFallbackAttempted := false
			if overseasTarget && len(warmReplacements) > 0 && service.ShouldInvalidateOverseasBridgeFailure(newAPIError, warmReplacements) {
				service.InvalidateOverseasReferenceReplacements(warmReplacements)
				warmReplacements = nil
				// Evicting the cached R2 URL is always safe, but re-sending
				// DoRequest is only safe on deterministic pre-generation 4xx
				// rejections (400 / 422); never replay on 5xx / 408.
				isDeterministicPreGen := httpResp.StatusCode == http.StatusBadRequest || httpResp.StatusCode == http.StatusUnprocessableEntity
				if isDeterministicPreGen && len(rawPayloadBeforeWarm) > 0 && (c.Writer == nil || !c.Writer.Written()) {
					warmFallbackAttempted = true
					common.SysLog(fmt.Sprintf("image upstream download failed on cached r2 bridge, evicted cache and falling back to cos channel=%d model=%s", info.ChannelId, info.OriginModelName))
					jsonPayload = rawPayloadBeforeWarm
					capture = &syncImageCapture{}
					retryResp, retryErr := adaptor.DoRequest(c, info, bytes.NewReader(jsonPayload))
					if retryErr != nil {
						newAPIError = types.NewErrorWithStatusCode(retryErr, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
						service.ApplyImageRetryPolicy(c, newAPIError, 0)
						return newAPIError
					}
					if retryResp != nil {
						prepareSyncImageResponse(retryResp)
						if httpResp.StatusCode != http.StatusOK {
							newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
						} else {
							newAPIError = nil
						}
					}
				}
			}
			if httpResp.StatusCode != http.StatusOK && !warmFallbackAttempted && overseasTarget && len(jsonPayload) > 0 && (c.Writer == nil || !c.Writer.Written()) && service.ShouldBridgeOverseasReferenceTimeout(newAPIError, info.ImageReferenceSlots) {
				bridgedPayload, replacements, bridgeErr := service.BridgeOverseasReferenceJSON(c.Request.Context(), jsonPayload)
				if bridgeErr != nil {
					common.SysLog(fmt.Sprintf("image overseas r2 bridge failed channel=%d model=%s bridged=%d err=%v", info.ChannelId, info.OriginModelName, len(replacements), bridgeErr))
				}
				if len(replacements) > 0 {
					common.SysLog(fmt.Sprintf("image upstream download timed out on cos, bridged %d reference(s) to r2 edge channel=%d model=%s", len(replacements), info.ChannelId, info.OriginModelName))
					jsonPayload = bridgedPayload
					recordImageSlotReplacements(c, info, replacements)
					capture = &syncImageCapture{}
					retryResp, retryErr := adaptor.DoRequest(c, info, bytes.NewReader(jsonPayload))
					if retryErr != nil {
						newAPIError = types.NewErrorWithStatusCode(retryErr, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
						service.ApplyImageRetryPolicy(c, newAPIError, 0)
						return newAPIError
					}
					if retryResp != nil {
						prepareSyncImageResponse(retryResp)
						if httpResp.StatusCode != http.StatusOK {
							newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
							if service.ShouldRetryUpstreamReferenceDownloadTimeout(newAPIError, info.ImageReferenceSlots) {
								// Allow one bounded backoff retry on the bridged URLs (2 retries total).
								if waitErr := imageRefDownloadRetryWait(c.Request.Context(), 0); waitErr == nil {
									common.SysLog(fmt.Sprintf("image overseas reference download retry channel=%d model=%s attempt=2", info.ChannelId, info.OriginModelName))
									capture = &syncImageCapture{}
									retry2Resp, retry2Err := adaptor.DoRequest(c, info, bytes.NewReader(jsonPayload))
									if retry2Err != nil {
										newAPIError = types.NewErrorWithStatusCode(retry2Err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
										service.ApplyImageRetryPolicy(c, newAPIError, 0)
										return newAPIError
									}
									if retry2Resp != nil {
										prepareSyncImageResponse(retry2Resp)
										if httpResp.StatusCode != http.StatusOK {
											newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
										} else {
											newAPIError = nil
										}
									}
								}
							}
							if httpResp.StatusCode != http.StatusOK {
								allBridged := append(append([]service.OverseasReferenceReplacement(nil), warmReplacements...), replacements...)
								if service.ShouldInvalidateOverseasBridgeFailure(newAPIError, allBridged) {
									service.InvalidateOverseasReferenceReplacements(allBridged)
								}
							}
						} else {
							newAPIError = nil
						}
					}
				}
			}
			// Universal reference download timeout retry for domestic/non-overseas channels (e.g. Volcengine Seedream #541).
			// Strictly limited to deterministic pre-generation 4xx statuses (never replay 408/5xx).
			isDomesticRefDownloadRetryStatus := httpResp.StatusCode == http.StatusBadRequest || httpResp.StatusCode == http.StatusUnprocessableEntity || httpResp.StatusCode == http.StatusFailedDependency
			if isDomesticRefDownloadRetryStatus && !warmFallbackAttempted && !overseasTarget && len(jsonPayload) > 0 && (c.Writer == nil || !c.Writer.Written()) && service.ShouldRetryUpstreamReferenceDownloadTimeout(newAPIError, info.ImageReferenceSlots) {
				for attempt := 0; attempt < len(imageRefDownloadRetryBackoffs); attempt++ {
					if waitErr := imageRefDownloadRetryWait(c.Request.Context(), attempt); waitErr != nil {
						break
					}
					common.SysLog(fmt.Sprintf("image upstream reference download timeout retry channel=%d model=%s attempt=%d", info.ChannelId, info.OriginModelName, attempt+1))
					capture = &syncImageCapture{}
					retryResp, retryErr := adaptor.DoRequest(c, info, bytes.NewReader(jsonPayload))
					if retryErr != nil {
						newAPIError = types.NewErrorWithStatusCode(retryErr, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
						service.ApplyImageRetryPolicy(c, newAPIError, 0)
						return newAPIError
					}
					if retryResp != nil {
						prepareSyncImageResponse(retryResp)
						if httpResp.StatusCode == http.StatusOK {
							newAPIError = nil
							break
						}
						newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
						isStillDeterministic4xx := httpResp.StatusCode == http.StatusBadRequest || httpResp.StatusCode == http.StatusUnprocessableEntity || httpResp.StatusCode == http.StatusFailedDependency
						if !isStillDeterministic4xx || !service.ShouldRetryUpstreamReferenceDownloadTimeout(newAPIError, info.ImageReferenceSlots) {
							break
						}
					}
				}
			}
			// Bounded 429 retry for self-hosted BiRefNet matting when the utility gateway queue briefly fills.
			if httpResp.StatusCode == http.StatusTooManyRequests && isSelfHostedBiRefNetRoute(info, adaptor) && len(jsonPayload) > 0 && (c.Writer == nil || !c.Writer.Written()) {
				for attempt := 0; attempt < maxSelfHostedBiRefNet429Retries; attempt++ {
					delay := selfHostedBiRefNetRetryDelay(httpResp.Header.Get("Retry-After"), attempt)
					if waitErr := imageWaitWithContext(c.Request.Context(), delay); waitErr != nil {
						break
					}
					common.SysLog(fmt.Sprintf("self-hosted utility image 429 retry channel=%d model=%s attempt=%d delay=%s", info.ChannelId, info.OriginModelName, attempt+1, delay))
					capture = &syncImageCapture{}
					retryResp, retryErr := adaptor.DoRequest(c, info, bytes.NewReader(jsonPayload))
					if retryErr != nil {
						newAPIError = types.NewErrorWithStatusCode(retryErr, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
						service.ApplyImageRetryPolicy(c, newAPIError, 0)
						return newAPIError
					}
					if retryResp != nil {
						prepareSyncImageResponse(retryResp)
						if httpResp.StatusCode == http.StatusOK {
							newAPIError = nil
							break
						}
						newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
						if httpResp.StatusCode != http.StatusTooManyRequests {
							break
						}
					}
				}
			}
			if httpResp.StatusCode != http.StatusOK {
				markImageAccountSidecarNoRetry(info, newAPIError)
				responseStatus := service.NormalizeImageRejectionStatus(newAPIError, httpResp.StatusCode)
				service.ApplyImageRetryPolicy(c, newAPIError, responseStatus)
				// reset status code 重置状态码
				service.ResetStatusCode(newAPIError, statusCodeMappingStr)
				return newAPIError
			}
		}
	}

	deliveryHeaderPreSet := false
	if c.Writer != nil {
		if pref, prefErr := service.ImageDeliveryPreference(c); prefErr == nil && pref != "" && !service.DirectImageMedia(c) {
			c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
			deliveryHeaderPreSet = true
		}
	}
	usage, newAPIError := adaptor.DoResponse(c, httpResp, info)
	if newAPIError != nil {
		if deliveryHeaderPreSet && c.Writer != nil && !c.Writer.Written() {
			c.Writer.Header().Del(service.DirectImageDeliveryHeader)
		}
		service.ApplyImageRetryPolicy(c, newAPIError, newAPIError.StatusCode)
		// reset status code 重置状态码
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return newAPIError
	}

	imageN := uint(1)
	if request.N != nil {
		imageN = *request.N
	}
	if constant.SeedreamFamily(info.OriginModelName) != "" && info.PriceData.ImagePricing != nil {
		imageN = uint(info.PriceData.ImagePricing.OutputCount)
	}

	// n is handled via OtherRatio so it is applied exactly once in quota
	// calculation (both price-based and ratio-based paths).
	// Adaptors may have already set a more accurate count from the
	// upstream response; only set the default when they haven't.
	if actualN, hasN := info.PriceData.OtherRatios["n"]; hasN && actualN > 0 {
		imageN = uint(actualN)
	} else {
		info.PriceData.AddOtherRatio("n", float64(imageN))
	}

	if usage.(*dto.Usage).TotalTokens == 0 {
		usage.(*dto.Usage).TotalTokens = 1
	}
	if usage.(*dto.Usage).PromptTokens == 0 {
		usage.(*dto.Usage).PromptTokens = 1
	}

	quality := strings.TrimSpace(request.Quality)
	if quality == "" {
		quality = "standard"
	}

	var logContent []string

	if len(request.Size) > 0 {
		logContent = append(logContent, fmt.Sprintf("大小 %s", request.Size))
	}
	if len(quality) > 0 {
		logContent = append(logContent, fmt.Sprintf("品质 %s", quality))
	}
	if imageN > 0 {
		logContent = append(logContent, fmt.Sprintf("生成数量 %d", imageN))
	}

	settledQuota = service.PostTextConsumeQuota(c, info, usage.(*dto.Usage), logContent)
	// Only a delivered result resolves uncertainty from earlier attempts. A
	// later rejection cannot prove that the first provider did not generate.
	c.Set(service.ImageResultUnknownKey, false)
	return nil
}

// syncImageTaskAction names what the request asked the provider to do, so the
// task log can tell 生成图片 from 编辑图片.
func syncImageTaskAction(info *relaycommon.RelayInfo) string {
	if info != nil && info.RelayMode == relayconstant.RelayModeImagesEdits {
		return constant.GptImageActionEdit
	}
	return constant.GptImageActionGenerate
}

func markImageAccountSidecarNoRetry(info *relaycommon.RelayInfo, relayErr *types.NewAPIError) {
	if info == nil || relayErr == nil || !isImageAccountSidecarBaseURL(info.ChannelBaseUrl) {
		return
	}
	var retryPolicy struct {
		SafeToRetry *bool `json:"safe_to_retry"`
	}
	if common.Unmarshal(relayErr.Metadata, &retryPolicy) == nil && retryPolicy.SafeToRetry != nil && !*retryPolicy.SafeToRetry {
		types.MarkSkipRetryError(relayErr)
	}
}

func isImageAccountSidecarBaseURL(baseURL string) bool {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	isProviderPath := strings.HasSuffix(baseURL, "/providers/leonardo") ||
		strings.HasSuffix(baseURL, "/providers/adobe")
	return isProviderPath &&
		(strings.Contains(baseURL, "://image-account-sidecar:") || strings.Contains(baseURL, "://image-account-sidecar/"))
}

var isOverseasImageEndpoint = service.IsOverseasUpstreamEndpoint

var imageRefDownloadRetryBackoffs = []time.Duration{
	1 * time.Second,
	2 * time.Second,
}

const maxSelfHostedBiRefNet429Retries = 2

var imageRefDownloadRetryWait = func(ctx context.Context, attempt int) error {
	if attempt < 0 || attempt >= len(imageRefDownloadRetryBackoffs) {
		return nil
	}
	return imageWaitWithContext(ctx, imageRefDownloadRetryBackoffs[attempt])
}

var imageWaitWithContext = func(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func selfHostedBiRefNetRetryDelay(retryAfterHeader string, attempt int) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfterHeader)); err == nil && secs > 0 {
		if secs > 5 {
			secs = 5
		}
		return time.Duration(secs) * time.Second
	}
	if attempt == 0 {
		return 1500 * time.Millisecond
	}
	return 3 * time.Second
}

func validateImageReferenceURLSchemes(slots []relaycommon.ReferenceMediaSlot) error {
	for _, slot := range slots {
		for _, raw := range slot.URLs {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			lower := strings.ToLower(trimmed)
			if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "data:") {
				continue
			}
			if slot.Kind == "mask" {
				if slot.Ordinal > 0 {
					return fmt.Errorf("第 %d 张遮罩图链接格式无效，请先上传图片获取公网 HTTPS 链接后重试", slot.Ordinal)
				}
				return errors.New("遮罩图链接格式无效，请先上传图片获取公网 HTTPS 链接后重试")
			}
			if slot.Ordinal > 0 {
				return fmt.Errorf("第 %d 张参考图链接格式无效，请先上传图片获取公网 HTTPS 链接后重试", slot.Ordinal)
			}
			return errors.New("参考图链接格式无效，请先上传图片获取公网 HTTPS 链接后重试")
		}
	}
	return nil
}

func recordImageSlotReplacements(c *gin.Context, info *relaycommon.RelayInfo, replacements []service.OverseasReferenceReplacement) {
	if info == nil || len(info.ImageReferenceSlots) == 0 || len(replacements) == 0 {
		return
	}
	for _, rep := range replacements {
		relaycommon.AddReferenceSlotAlias(info.ImageReferenceSlots, rep.OriginalURL, rep.BridgedURL)
	}
	relaycommon.SetImageReferenceSlots(c, info.ImageReferenceSlots)
}
