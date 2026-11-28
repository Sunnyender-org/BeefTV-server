package relay

import (
	"bytes"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

func WebSearchHelper(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if info == nil {
		return types.NewError(
			fmt.Errorf("web search relay info is nil"),
			types.ErrorCodeInvalidRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	info.InitChannelMeta(c)
	if !IsWebSearchChannelTypeSupported(info.ChannelType) {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("unsupported endpoint %q for channel type %d", "/v1/alpha/search", info.ChannelType),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	request, ok := info.Request.(*dto.OpenAIWebSearchRequest)
	if !ok || request == nil {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected dto.OpenAIWebSearchRequest, got %T", info.Request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	bodyBytes, err := storage.Bytes()
	if err != nil {
		return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	bodyBytes, err = buildOpenAIWebSearchRequestBody(bodyBytes, request.Model)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(
			fmt.Errorf("invalid api type: %d", info.ApiType),
			types.ErrorCodeInvalidApiType,
			types.ErrOptionWithSkipRetry(),
		)
	}
	adaptor.Init(info)
	info.ClientWantsStream = false
	info.IsStream = false

	rawResponse, err := adaptor.DoRequest(c, info, bytes.NewReader(bodyBytes))
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	if rawResponse == nil {
		return types.NewError(
			fmt.Errorf("web search upstream returned nil response"),
			types.ErrorCodeBadResponseBody,
			types.ErrOptionWithSkipRetry(),
		)
	}
	httpResponse, ok := rawResponse.(*http.Response)
	if !ok || httpResponse == nil {
		return types.NewError(
			fmt.Errorf("invalid web search response type %T", rawResponse),
			types.ErrorCodeBadResponseBody,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if httpResponse.StatusCode != http.StatusOK {
		if handled, usage, bridgeErr := trySearchResponsesBridge(c, info, request, bodyBytes, httpResponse); handled {
			if bridgeErr != nil {
				return bridgeErr
			}
			service.PostTextConsumeQuota(c, info, usage, nil)
			return nil
		}
		apiErr := service.RelayErrorHandler(c.Request.Context(), httpResponse, false)
		service.ResetStatusCode(apiErr, c.GetString("status_code_mapping"))
		return apiErr
	}

	usage, apiErr := adaptor.DoResponse(c, httpResponse, info)
	if apiErr != nil {
		service.ResetStatusCode(apiErr, c.GetString("status_code_mapping"))
		return apiErr
	}
	usageDTO, ok := usage.(*dto.Usage)
	if !ok || usageDTO == nil {
		return types.NewError(
			fmt.Errorf("invalid web search usage type %T", usage),
			types.ErrorCodeBadResponseBody,
			types.ErrOptionWithSkipRetry(),
		)
	}
	service.PostTextConsumeQuota(c, info, usageDTO, nil)
	return nil
}

func IsWebSearchChannelTypeSupported(channelType int) bool {
	return channelType == appconstant.ChannelTypeOpenAI ||
		channelType == appconstant.ChannelTypeCodex
}

func buildOpenAIWebSearchRequestBody(body []byte, model string) ([]byte, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, fmt.Errorf("web search request body is empty")
	}
	if model == "" {
		return nil, fmt.Errorf("web search model is empty")
	}
	updated, err := sjson.SetBytes(body, "model", model)
	if err != nil {
		return nil, fmt.Errorf("replace web search model: %w", err)
	}
	return updated, nil
}
