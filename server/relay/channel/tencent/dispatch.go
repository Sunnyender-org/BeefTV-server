package tencent

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const TokenHubBaseURL = "https://tokenhub.tencentmaas.com" // #nosec G101 -- public upstream base URL, not a credential.

// DispatchAdaptor keeps the legacy Tencent TC3 channel contract while routing
// single-token TokenHub credentials through the OpenAI-compatible adaptor.
type DispatchAdaptor struct {
	channel.Adaptor
}

func IsTokenHubAPIKey(apiKey string) bool {
	return !strings.Contains(strings.TrimSpace(apiKey), "|")
}

func ResolveBaseURL(apiKey, baseURL string) string {
	if IsTokenHubAPIKey(apiKey) && (baseURL == "" || baseURL == constant.ChannelBaseURLs[constant.ChannelTypeTencent]) {
		return TokenHubBaseURL
	}
	return baseURL
}

func (a *DispatchAdaptor) Init(info *relaycommon.RelayInfo) {
	if strings.HasPrefix(info.ApiKey, "vod|") {
		if info.RelayMode == relayconstant.RelayModeAudioSpeech {
			a.Adaptor = &VODMusicAdaptor{}
		} else {
			a.Adaptor = &VODImageAdaptor{}
		}
	} else if !IsTokenHubAPIKey(info.ApiKey) {
		a.Adaptor = &Adaptor{}
	} else {
		a.Adaptor = &TokenHubAdaptor{}
		info.ChannelBaseUrl = ResolveBaseURL(info.ApiKey, info.ChannelBaseUrl)
	}
	a.Adaptor.Init(info)
}

func (a *DispatchAdaptor) GetModelList() []string {
	return ModelList
}

func (a *DispatchAdaptor) GetChannelName() string {
	return ChannelName
}

// Extension endpoints have a different body contract even on passthrough channels.
func (a *DispatchAdaptor) RequiresImageRequestConversion(info *relaycommon.RelayInfo) bool {
	return info.PriceData.ImagePricing != nil || strings.HasPrefix(info.ApiKey, "vod|") || (IsTokenHubAPIKey(info.ApiKey) && isTokenHubOGModel(tokenHubEffectiveModel(info)))
}

func (a *DispatchAdaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	if info.PriceData.ImagePricing != nil && !strings.HasPrefix(info.ApiKey, "vod|") && (!IsTokenHubAPIKey(info.ApiKey) || !isTokenHubOGModel(tokenHubEffectiveModel(info))) {
		return nil, errors.New("priced Tencent image models require VOD OG or TokenHub OG credentials and mapping")
	}
	return a.Adaptor.ConvertImageRequest(c, info, request)
}

// The durable worker owns delivery/billing and only needs normalized results.
func (a *DispatchAdaptor) NormalizeImageResponse(c *gin.Context, response *http.Response, info *relaycommon.RelayInfo) (*http.Response, *types.NewAPIError) {
	if vod, ok := a.Adaptor.(*VODImageAdaptor); ok {
		return vod.NormalizeImageResponse(c, response, info)
	}
	if _, ok := a.Adaptor.(*TokenHubAdaptor); ok && isTokenHubOGModel(tokenHubEffectiveModel(info)) {
		return normalizeTokenHubOGResponse(c, response, info)
	}
	return nil, types.NewOpenAIError(errors.New("unsupported Tencent online image model"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

func (a *DispatchAdaptor) ImageRecoveryConfig(info *relaycommon.RelayInfo) (model.ImageRecovery, error) {
	if vod, ok := a.Adaptor.(*VODImageAdaptor); ok {
		return vod.ImageRecoveryConfig(info)
	}
	return model.ImageRecovery{}, errors.New("image recovery requires Tencent VOD")
}
func (a *DispatchAdaptor) NormalizeRecoveryResult(c *gin.Context, response *http.Response, info *relaycommon.RelayInfo) (*http.Response, bool, *types.NewAPIError) {
	return a.Adaptor.(*VODImageAdaptor).NormalizeRecoveryResult(c, response, info)
}
