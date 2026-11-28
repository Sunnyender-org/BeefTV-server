package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	gptimage "github.com/QuantumNous/new-api/relay/channel/gpt_image"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

var (
	errOnlineImageResultURLBlocked     = imagefetch.ErrURLBlocked
	errOnlineImageResultDownloadFailed = imagefetch.ErrDownloadFailed
	errOnlineImageResultTooLarge       = imagefetch.ErrTooLarge
	errOnlineImageResultNotImage       = imagefetch.ErrNotImage
	errOnlineImageResponseTooLarge     = errors.New("online image upstream response exceeds size limit")
)

type onlineImageResultDownloader func(context.Context, string) ([]byte, string, error)

type onlineImageResultNetwork = imagefetch.Network

// ExecuteOnlineExperienceImage runs exactly one already-claimed online image
// operation against one server-selected channel. It deliberately stops below
// ImageHelper: the durable worker owns billing and lifecycle, so this seam may
// reuse provider conversion/transport but must never invoke request billing,
// async retry, or response logging from the synchronous HTTP surface.
func ExecuteOnlineExperienceImage(
	ctx context.Context,
	input service.OnlineExperienceImageExecutionInput,
) (service.OnlineExperienceImageExecutionResult, *types.NewAPIError) {
	return executeOnlineExperienceImage(ctx, input, downloadOnlineImageResultURL)
}

func executeOnlineExperienceImage(
	ctx context.Context,
	input service.OnlineExperienceImageExecutionInput,
	downloader onlineImageResultDownloader,
) (result service.OnlineExperienceImageExecutionResult, executionErr *types.NewAPIError) {
	if downloader == nil {
		downloader = downloadOnlineImageResultURL
	}
	if input.Channel == nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorError(
			errors.New("online image channel is nil"),
			types.ErrorCodeGetChannelFailed,
			http.StatusServiceUnavailable,
		)
	}
	if input.Channel.Type != constant.ChannelTypeOpenAI &&
		input.Channel.Type != constant.ChannelTypeChatGPTWeb &&
		input.Channel.Type != constant.ChannelTypeGptImage &&
		input.Channel.Type != constant.ChannelTypeTencent {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorError(
			fmt.Errorf("unsupported online image channel type %d", input.Channel.Type),
			types.ErrorCodeInvalidApiType,
			http.StatusUnprocessableEntity,
		)
	}
	if input.Channel.Type == constant.ChannelTypeTencent && (input.TaskID == "" || input.UserID <= 0 || model.DB == nil) {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorError(errors.New("Tencent online image execution requires a persisted task"), types.ErrorCodeInvalidRequest, http.StatusBadRequest)
	}

	imageRequest, err := onlineImageRequestFromExecutionInput(input)
	if err != nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorError(
			err,
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
		)
	}
	if dto.TencentImageFamily(input.Model) != "" {
		if input.Channel.Type != constant.ChannelTypeTencent || input.Pricing == nil || input.Pricing.ImagePricing == nil {
			return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorError(errors.New("Tencent image execution requires its frozen price and Tencent channel"), types.ErrorCodeInvalidRequest, http.StatusBadRequest)
		}
		if _, _, err := imageRequest.NormalizeTencentImage(); err != nil {
			return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorError(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest)
		}
	}

	recorder := httptest.NewRecorder()
	ginContext, requestErr := newOnlineImageExecutionContext(ctx, recorder, input, imageRequest)
	if requestErr != nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorError(
			requestErr,
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
		)
	}
	routeInput, routeErr := service.ImageRouteInputFromRequest(*imageRequest, input.Operation)
	if routeErr != nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorError(routeErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest)
	}
	service.SetImageRouteInput(ginContext, routeInput)
	if input.Channel.Type == constant.ChannelTypeTencent {
		service.ObserveOnlineImageIdentity(ginContext, input.TaskID, input.UserID)
	}
	dispatched := false
	defer func() {
		if !dispatched || input.Channel.Type != constant.ChannelTypeTencent || executionErr == nil || executionErr.StatusCode < 500 {
			return
		}
		var safe *service.OnlineExperienceSafeChannelRetryError
		if errors.As(executionErr, &safe) || service.ImageTransportWasNotSent(executionErr) {
			return
		}
		unknown := service.NewOnlineImageResultUnknownError(service.GetSyncImageUpstreamIdentity(ginContext), executionErr)
		executionErr = types.NewErrorWithStatusCode(unknown, types.ErrorCode(service.OnlineImageResultUnknownCode), executionErr.StatusCode, types.ErrOptionWithSkipRetry())
	}()

	if setupErr := middleware.SetupContextForSelectedChannel(ginContext, input.Channel, input.Model); setupErr != nil {
		setupErr.Err = annotateOnlineImageChannelAttempt(ginContext,
			&service.OnlineExperienceSafeChannelRetryError{Cause: setupErr.Err})
		return service.OnlineExperienceImageExecutionResult{}, setupErr
	}

	relayInfo, err := relaycommon.GenRelayInfo(ginContext, types.RelayFormatOpenAIImage, imageRequest, nil)
	if err != nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			&service.OnlineExperienceSafeChannelRetryError{Cause: err},
			types.ErrorCodeGenRelayInfoFailed,
			http.StatusInternalServerError,
		)
	}
	relayInfo.IsPlayground = true
	relayInfo.TokenId = 0
	relayInfo.TokenKey = ""
	relayInfo.TokenUnlimited = false
	relayInfo.ForcePreConsume = false
	relayInfo.InitChannelMeta(ginContext)
	if input.Pricing != nil {
		relayInfo.PriceData = types.PriceData{UsePrice: input.Pricing.UsePrice, ModelPrice: input.Pricing.ModelPrice, ImagePricing: input.Pricing.ImagePricing, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: input.Pricing.GroupRatio}}
	}
	if err := helper.ModelMappedHelper(ginContext, relayInfo, imageRequest); err != nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			&service.OnlineExperienceSafeChannelRetryError{Cause: err},
			types.ErrorCodeChannelModelMappedError,
			http.StatusUnprocessableEntity,
		)
	}

	adaptor := GetAdaptor(relayInfo.ApiType)
	if adaptor == nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			&service.OnlineExperienceSafeChannelRetryError{Cause: fmt.Errorf("invalid online image api type %d", relayInfo.ApiType)},
			types.ErrorCodeInvalidApiType,
			http.StatusInternalServerError,
		)
	}
	adaptor.Init(relayInfo)
	converted, err := adaptor.ConvertImageRequest(ginContext, relayInfo, *imageRequest)
	if err != nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			&service.OnlineExperienceSafeChannelRetryError{Cause: err},
			types.ErrorCodeConvertRequestFailed,
			http.StatusBadRequest,
		)
	}
	relaycommon.AppendRequestConversionFromRequest(relayInfo, converted)

	requestBody, err := onlineImageExecutionRequestBody(converted, relayInfo)
	if err != nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			&service.OnlineExperienceSafeChannelRetryError{Cause: err},
			types.ErrorCodeConvertRequestFailed,
			http.StatusBadRequest,
		)
	}

	if input.Channel.Type == constant.ChannelTypeTencent && strings.HasPrefix(relayInfo.ApiKey, "vod|") {
		recoverable, ok := adaptor.(interface {
			ImageRecoveryConfig(*relaycommon.RelayInfo) (model.ImageRecovery, error)
		})
		if !ok {
			return result, onlineImageExecutorError(errors.New("VOD recovery unavailable"), types.ErrorCodeDoRequestFailed, 503)
		}
		config, err := recoverable.ImageRecoveryConfig(relayInfo)
		if err != nil {
			return result, onlineImageExecutorError(err, types.ErrorCodeDoRequestFailed, 503)
		}
		if err = service.PrepareOnlineImageRecovery(ctx, input.TaskID, input.UserID, config); err != nil {
			return result, onlineImageExecutorError(errors.New("cannot preserve VOD query configuration"), types.ErrorCodeDoRequestFailed, 503)
		}
	}
	dispatched = true
	responseValue, err := adaptor.DoRequest(ginContext, relayInfo, requestBody)
	if err != nil {
		var safeRetry *service.OnlineExperienceSafeChannelRetryError
		if errors.As(err, &safeRetry) {
			return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
				err,
				types.ErrorCodeDoRequestFailed,
				http.StatusBadGateway,
			)
		}
		var statusErr interface {
			OnlineExperienceStatusCode() int
			OnlineExperienceSafeToRetry() bool
		}
		if errors.As(err, &statusErr) {
			statusCode := statusErr.OnlineExperienceStatusCode()
			if statusCode < 400 || statusCode > 599 {
				statusCode = http.StatusBadGateway
			}
			safeErr := error(err)
			if statusErr.OnlineExperienceSafeToRetry() {
				safeErr = &service.OnlineExperienceSafeChannelRetryError{Cause: err}
			}
			return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
				safeErr,
				types.ErrorCodeDoRequestFailed,
				statusCode,
			)
		}
		transportErr := verifiedOnlineImageTransportError(err)
		if transportErr == nil {
			transportErr = errors.New("online image upstream request failed")
		}
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			transportErr,
			types.ErrorCodeDoRequestFailed,
			http.StatusBadGateway,
		)
	}
	response, ok := responseValue.(*http.Response)
	if !ok || response == nil || response.Body == nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			fmt.Errorf("online image executor received %T instead of HTTP response", responseValue),
			types.ErrorCodeBadResponse,
			http.StatusBadGateway,
		)
	}
	defer response.Body.Close()

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		statusErr := error(fmt.Errorf("online image upstream returned status %d", response.StatusCode))
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusTooManyRequests {
			statusErr = &service.OnlineExperienceSafeChannelRetryError{Cause: statusErr}
		}
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			statusErr,
			types.ErrorCodeBadResponseStatusCode,
			response.StatusCode,
		)
	}

	if input.Channel.Type == constant.ChannelTypeTencent {
		normalizer, ok := adaptor.(interface {
			NormalizeImageResponse(*gin.Context, *http.Response, *relaycommon.RelayInfo) (*http.Response, *types.NewAPIError)
		})
		if !ok {
			return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorError(errors.New("Tencent image normalization is unavailable"), types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		normalized, apiErr := normalizer.NormalizeImageResponse(ginContext, response, relayInfo)
		if apiErr != nil {
			var rejection *types.ImageSubmissionRejection
			if !types.IsSkipRetryError(apiErr) && errors.As(apiErr, &rejection) {
				return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
					&service.OnlineExperienceSafeChannelRetryError{Cause: apiErr}, types.ErrorCodeBadResponse, apiErr.StatusCode)
			}
			return service.OnlineExperienceImageExecutionResult{}, apiErr
		}
		response = normalized
		defer response.Body.Close()
	}
	responseBody, err := readOnlineImageExecutionResponse(ctx, input.Channel.Type, response)
	if err != nil {
		var providerStatus interface {
			OnlineExperienceStatusCode() int
			OnlineExperienceSafeToRetry() bool
		}
		if errors.As(err, &providerStatus) {
			statusCode := providerStatus.OnlineExperienceStatusCode()
			if statusCode < 400 || statusCode > 599 {
				statusCode = http.StatusBadGateway
			}
			return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
				err,
				types.ErrorCodeBadResponse,
				statusCode,
			)
		}
		readError := errors.New("online image upstream response could not be read")
		if errors.Is(err, gptimage.ErrImageResponseTooLarge) {
			readError = errOnlineImageResponseTooLarge
		}
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			readError,
			types.ErrorCodeReadResponseBodyFailed,
			http.StatusBadGateway,
		)
	}
	usage, err := onlineImageExecutionUsage(input.Channel.Type, responseBody)
	if err != nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			errors.New("online image upstream usage is invalid"),
			types.ErrorCodeBadResponse,
			http.StatusBadGateway,
		)
	}

	imageBytes, mimeType, err := decodeOnlineImageExecutionResponse(ctx, responseBody, downloader)
	if err != nil {
		return service.OnlineExperienceImageExecutionResult{}, onlineImageExecutorErrorWithChannelContext(ginContext,
			err,
			types.ErrorCodeBadResponse,
			http.StatusBadGateway,
		)
	}
	return service.OnlineExperienceImageExecutionResult{
		Bytes:    imageBytes,
		MimeType: mimeType,
		Usage:    usage,
	}, nil
}

func onlineImageExecutionUsage(channelType int, responseBody []byte) (dto.Usage, error) {
	if channelType != constant.ChannelTypeOpenAI && channelType != constant.ChannelTypeTencent {
		return dto.Usage{}, nil
	}
	var response dto.SimpleResponse
	if err := common.Unmarshal(responseBody, &response); err != nil {
		return dto.Usage{}, err
	}
	usage := response.Usage
	// Keep parity with OpenaiHandlerWithUsage before ImageHelper settles.
	if usage.InputTokens > 0 {
		usage.PromptTokens += usage.InputTokens
	}
	if usage.OutputTokens > 0 {
		usage.CompletionTokens += usage.OutputTokens
	}
	if usage.InputTokensDetails != nil {
		usage.PromptTokensDetails.ImageTokens += usage.InputTokensDetails.ImageTokens
		usage.PromptTokensDetails.TextTokens += usage.InputTokensDetails.TextTokens
	}
	return usage, nil
}

func readOnlineImageExecutionResponse(ctx context.Context, channelType int, response *http.Response) ([]byte, error) {
	if response == nil || response.Body == nil {
		return nil, errors.New("online image upstream response body is unavailable")
	}
	contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if channelType == constant.ChannelTypeGptImage && strings.EqualFold(contentType, "text/event-stream") {
		return gptimage.ParseImageSSEBounded(ctx, response, "b64_json")
	}
	return gptimage.ReadImageResponseBody(response.Body)
}

func onlineImageRequestFromExecutionInput(input service.OnlineExperienceImageExecutionInput) (*dto.ImageRequest, error) {
	request := &dto.ImageRequest{
		Model:     strings.TrimSpace(input.Request.Model),
		Prompt:    input.Request.Prompt,
		N:         input.Request.N,
		Size:      optionalOnlineImageExecutionString(input.Request.Size),
		Quality:   optionalOnlineImageExecutionString(input.Request.Quality),
		Watermark: input.Request.Watermark,
	}
	// OpenAI-compatible GPT image endpoints return base64 by default and some
	// strict providers reject response_format altogether. The browser-backed
	// image adaptors still need an explicit format for their synthesized
	// OpenAI response, and never forward this field to a type-1 upstream.
	if input.Channel != nil && input.Channel.Type != constant.ChannelTypeOpenAI && input.Channel.Type != constant.ChannelTypeTencent {
		request.ResponseFormat = "b64_json"
	}
	if input.Request.Background != nil {
		encoded, err := common.Marshal(*input.Request.Background)
		if err != nil {
			return nil, err
		}
		request.Background = encoded
	}
	if input.Request.OutputFormat != nil {
		encoded, err := common.Marshal(*input.Request.OutputFormat)
		if err != nil {
			return nil, err
		}
		request.OutputFormat = encoded
	}
	if input.Request.InputFidelity != nil {
		encoded, err := common.Marshal(*input.Request.InputFidelity)
		if err != nil {
			return nil, err
		}
		request.InputFidelity = encoded
	}
	if input.Request.OutputCompression != nil {
		encoded, err := common.Marshal(*input.Request.OutputCompression)
		if err != nil {
			return nil, err
		}
		request.OutputCompression = encoded
	}

	if input.Operation == constant.GptImageActionEdit {
		sources := onlineImageExecutionSources(input)
		if len(sources) == 0 {
			return nil, errors.New("online image edit source is unavailable")
		}
		uris := make([]string, 0, len(sources))
		for _, source := range sources {
			if len(source.Bytes) == 0 {
				return nil, errors.New("online image edit source is unavailable")
			}
			mimeType := strings.TrimSpace(source.MimeType)
			if mimeType == "" {
				mimeType = http.DetectContentType(source.Bytes)
			}
			uris = append(uris, "data:"+mimeType+";base64,"+base64.StdEncoding.EncodeToString(source.Bytes))
		}
		encoded, err := common.Marshal(uris[0])
		if err != nil {
			return nil, err
		}
		request.Image = encoded
		if len(uris) > 1 {
			encodedList, err := common.Marshal(uris[1:])
			if err != nil {
				return nil, err
			}
			request.Images = encodedList
		}
	}
	return request, nil
}

func onlineImageExecutionSources(input service.OnlineExperienceImageExecutionInput) []service.OnlineExperienceImageSource {
	if len(input.Sources) > 0 {
		return input.Sources
	}
	if input.Source != nil {
		return []service.OnlineExperienceImageSource{*input.Source}
	}
	return nil
}

func newOnlineImageExecutionContext(
	ctx context.Context,
	recorder *httptest.ResponseRecorder,
	input service.OnlineExperienceImageExecutionInput,
	request *dto.ImageRequest,
) (*gin.Context, error) {
	relayMode := relayconstant.RelayModeImagesGenerations
	path := "/v1/images/generations"
	method := http.MethodPost
	var body io.Reader = http.NoBody
	if input.Operation == constant.GptImageActionEdit {
		relayMode = relayconstant.RelayModeImagesEdits
		path = "/v1/images/edits"
		var multipartBody bytes.Buffer
		writer := multipart.NewWriter(&multipartBody)
		fields := map[string]string{
			"model":  request.Model,
			"prompt": request.Prompt,
		}
		if request.ResponseFormat != "" {
			fields["response_format"] = request.ResponseFormat
		}
		if input.Request.N != nil {
			fields["n"] = strconv.FormatUint(uint64(*input.Request.N), 10)
		}
		if request.Size != "" {
			fields["size"] = request.Size
		}
		if request.Quality != "" {
			fields["quality"] = request.Quality
		}
		if input.Request.Background != nil {
			fields["background"] = *input.Request.Background
		}
		if input.Request.OutputFormat != nil {
			fields["output_format"] = *input.Request.OutputFormat
		}
		if input.Request.OutputCompression != nil {
			fields["output_compression"] = strconv.Itoa(*input.Request.OutputCompression)
		}
		if input.Request.InputFidelity != nil {
			fields["input_fidelity"] = *input.Request.InputFidelity
		}
		if input.Request.Watermark != nil {
			fields["watermark"] = strconv.FormatBool(*input.Request.Watermark)
		}
		for name, value := range fields {
			if err := writer.WriteField(name, value); err != nil {
				return nil, err
			}
		}
		sources := onlineImageExecutionSources(input)
		if len(sources) == 0 {
			return nil, errors.New("online image edit source is unavailable")
		}
		for _, source := range sources {
			filename := strings.TrimSpace(source.Filename)
			if filename == "" {
				filename = "source.png"
			}
			fieldName := "image"
			if len(sources) > 1 {
				fieldName = "image[]"
			}
			part, err := writer.CreateFormFile(fieldName, filename)
			if err != nil {
				return nil, err
			}
			if _, err := part.Write(source.Bytes); err != nil {
				return nil, err
			}
		}
		if err := writer.Close(); err != nil {
			return nil, err
		}
		body = bytes.NewReader(multipartBody.Bytes())
		httpRequest, err := http.NewRequestWithContext(ctx, method, path, body)
		if err != nil {
			return nil, err
		}
		httpRequest.Header.Set("Content-Type", writer.FormDataContentType())
		ginContext, _ := gin.CreateTestContext(recorder)
		ginContext.Request = httpRequest
		setOnlineImageExecutionContextValues(ginContext, input, relayMode)
		return ginContext, nil
	}

	httpRequest, err := http.NewRequestWithContext(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	ginContext, _ := gin.CreateTestContext(recorder)
	ginContext.Request = httpRequest
	setOnlineImageExecutionContextValues(ginContext, input, relayMode)
	return ginContext, nil
}

func setOnlineImageExecutionContextValues(c *gin.Context, input service.OnlineExperienceImageExecutionInput, relayMode int) {
	common.SetContextKey(c, constant.ContextKeyUserId, input.UserID)
	common.SetContextKey(c, constant.ContextKeyUserGroup, input.RoutingGroup)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, input.RoutingGroup)
	common.SetContextKey(c, constant.ContextKeyTokenGroup, input.RoutingGroup)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, input.Model)
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
	c.Set(common.RequestIdKey, input.TaskID)
	c.Set("relay_mode", relayMode)
	c.Set("online_experience_worker", true)
}

func onlineImageExecutionRequestBody(converted any, info *relaycommon.RelayInfo) (io.Reader, error) {
	switch value := converted.(type) {
	case *bytes.Buffer:
		return bytes.NewReader(value.Bytes()), nil
	case io.Reader:
		return value, nil
	default:
		payload, err := common.Marshal(value)
		if err != nil {
			return nil, err
		}
		if len(info.ParamOverride) > 0 {
			payload, err = relaycommon.ApplyImageParamOverride(payload, info)
			if err != nil {
				return nil, err
			}
		}
		return bytes.NewReader(payload), nil
	}
}

func decodeOnlineImageExecutionResponse(ctx context.Context, payload []byte, downloader onlineImageResultDownloader) ([]byte, string, error) {
	var response dto.ImageResponse
	if err := common.Unmarshal(payload, &response); err != nil {
		return nil, "", errors.New("online image upstream returned invalid JSON")
	}
	if len(response.Data) == 0 {
		return nil, "", errors.New("online image upstream returned no image data")
	}
	encoded := strings.TrimSpace(response.Data[0].B64Json)
	urlValue := ""
	if encoded == "" {
		urlValue = strings.TrimSpace(response.Data[0].Url)
		if strings.HasPrefix(urlValue, "data:") {
			comma := strings.Index(urlValue, ",")
			if comma > 0 && strings.Contains(urlValue[:comma], ";base64") {
				encoded = urlValue[comma+1:]
			}
		}
	}
	var imageBytes []byte
	if encoded != "" {
		var err error
		imageBytes, err = decodeOnlineImageBase64(encoded)
		if err != nil {
			return nil, "", err
		}
	} else if urlValue != "" {
		if downloader == nil {
			return nil, "", errOnlineImageResultDownloadFailed
		}
		var err error
		imageBytes, _, err = downloader(ctx, urlValue)
		if err != nil {
			return nil, "", err
		}
	} else {
		return nil, "", errors.New("online image upstream omitted image result")
	}
	mimeType := strings.TrimSpace(strings.SplitN(http.DetectContentType(imageBytes), ";", 2)[0])
	if !strings.HasPrefix(strings.ToLower(mimeType), "image/") {
		return nil, "", errOnlineImageResultNotImage
	}
	return imageBytes, mimeType, nil
}

func decodeOnlineImageBase64(encoded string) ([]byte, error) {
	maxBytes := int(service.MaxArtifactUploadFileSize)
	if len(encoded) > base64.StdEncoding.EncodedLen(maxBytes) {
		return nil, errOnlineImageResultTooLarge
	}
	imageBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(imageBytes) == 0 {
		return nil, errors.New("online image upstream returned invalid base64")
	}
	if int64(len(imageBytes)) > service.MaxArtifactUploadFileSize {
		return nil, errOnlineImageResultTooLarge
	}
	return imageBytes, nil
}

func downloadOnlineImageResultURL(ctx context.Context, rawURL string) ([]byte, string, error) {
	return imagefetch.Download(ctx, rawURL, service.MaxArtifactUploadFileSize)
}

func downloadOnlineImageResultURLWithNetwork(ctx context.Context, rawURL string, network onlineImageResultNetwork) ([]byte, string, error) {
	return imagefetch.DownloadWithNetwork(ctx, rawURL, service.MaxArtifactUploadFileSize, network)
}

func onlineImageExecutorError(err error, code types.ErrorCode, status int) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		err,
		code,
		status,
		types.ErrOptionWithNoRecordErrorLog(),
	)
}

func verifiedOnlineImageTransportError(err error) error {
	if err == nil {
		return nil
	}
	var marker *service.OnlineExperienceChannelTransportError
	if errors.As(err, &marker) {
		return err
	}
	var apiErr *types.NewAPIError
	if errors.As(err, &apiErr) && apiErr.GetErrorCode() == types.ErrorCodeDoRequestFailed {
		return &service.OnlineExperienceChannelTransportError{Cause: err}
	}
	return nil
}

func onlineImageExecutorErrorWithChannelContext(c *gin.Context, err error, code types.ErrorCode, status int) *types.NewAPIError {
	return onlineImageExecutorError(annotateOnlineImageChannelAttempt(c, err), code, status)
}

func annotateOnlineImageChannelAttempt(c *gin.Context, err error) error {
	if err == nil || c == nil || !common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey) {
		return err
	}
	index := common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
	var safeRetry *service.OnlineExperienceSafeChannelRetryError
	if errors.As(err, &safeRetry) {
		safeRetry.ChannelKeyIndex = index
		safeRetry.HasChannelKeyIndex = true
	}
	var attempt *service.OnlineExperienceChannelAttemptError
	if errors.As(err, &attempt) && attempt.HasChannelKeyIndex {
		return err
	}
	return &service.OnlineExperienceChannelAttemptError{
		Cause:              err,
		ChannelKeyIndex:    index,
		HasChannelKeyIndex: true,
	}
}

func optionalOnlineImageExecutionString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
