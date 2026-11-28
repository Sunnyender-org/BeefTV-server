package claude

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/kitbridge"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

type Adaptor struct {
}

func (a *Adaptor) ConvertGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (any, error) {
	return convertKitClaudeRequest(c, info, request)
}

func convertKitClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request any) (*dto.ClaudeRequest, error) {
	converted, err := kitbridge.ConvertRequest(c, info, types.RelayFormatClaude, request)
	if err != nil {
		return nil, err
	}
	req := converted.(*dto.ClaudeRequest)
	if err := normalizeClaudeThinking(req); err != nil {
		return nil, err
	}
	return req, nil
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	if err := normalizeClaudeThinking(request); err != nil {
		return nil, err
	}
	return request, nil
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	path := "/v1/messages"
	if info != nil && info.RelayMode == relayconstant.RelayModeClaudeCountTokens {
		path = "/v1/messages/count_tokens"
	}
	requestURL := fmt.Sprintf("%s%s", info.ChannelBaseUrl, path)
	if info != nil && info.RelayMode == relayconstant.RelayModeClaudeCountTokens {
		parsedURL, err := url.Parse(requestURL)
		if err != nil {
			return "", err
		}
		query := parsedURL.Query()
		query.Set("beta", "true")
		parsedURL.RawQuery = query.Encode()
		return parsedURL.String(), nil
	}
	if !shouldAppendClaudeBetaQuery(info) {
		return requestURL, nil
	}

	parsedURL, err := url.Parse(requestURL)
	if err != nil {
		return "", err
	}
	query := parsedURL.Query()
	query.Set("beta", "true")
	parsedURL.RawQuery = query.Encode()
	return parsedURL.String(), nil
}

func shouldAppendClaudeBetaQuery(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	if info.IsClaudeBetaQuery {
		return true
	}
	if info.ChannelOtherSettings.ClaudeBetaQuery {
		return true
	}
	return false
}

func CommonClaudeHeadersOperation(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) {
	// common headers operation
	anthropicBeta := c.Request.Header.Get("anthropic-beta")
	if anthropicBeta != "" {
		req.Set("anthropic-beta", anthropicBeta)
	}
	model_setting.GetClaudeSettings().WriteHeaders(info.OriginModelName, req)
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	req.Set("x-api-key", info.ApiKey)
	anthropicVersion := c.Request.Header.Get("anthropic-version")
	if anthropicVersion == "" {
		anthropicVersion = "2023-06-01"
	}
	req.Set("anthropic-version", anthropicVersion)
	CommonClaudeHeadersOperation(c, req, info)
	if info != nil && info.RelayMode == relayconstant.RelayModeClaudeCountTokens {
		req.Set("anthropic-beta", mergeClaudeCountTokensBeta(req.Get("anthropic-beta")))
	}
	return nil
}

func mergeClaudeCountTokensBeta(existing string) string {
	const tokenCountingBeta = "token-counting-2024-11-01"
	parts := make([]string, 0, 4)
	seen := map[string]struct{}{}
	for _, item := range strings.Split(existing, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		parts = append(parts, item)
		seen[item] = struct{}{}
	}
	if _, ok := seen[tokenCountingBeta]; !ok {
		parts = append(parts, tokenCountingBeta)
	}
	return strings.Join(parts, ",")
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	converted, err := convertKitClaudeRequest(c, info, request)
	if err != nil {
		return nil, err
	}
	applyOpenAIClaudePromptCache(converted)
	return converted, nil
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, nil
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	remoteCompactionV2 := PrepareResponsesRemoteCompactionV2(c, info, &request)
	// Remote compaction has its own prompt and completion contract. Preserve
	// that host-owned path rather than applying normal generation cache policy.
	if remoteCompactionV2 {
		converted, err := RequestResponses2ClaudeMessage(c, request)
		if err != nil {
			return nil, err
		}
		ApplyResponsesCompactionClaudeRequest(converted)
		info.IsStream = false
		return converted, nil
	}
	converted, err := convertKitClaudeRequest(c, info, &request)
	if err != nil {
		return nil, err
	}
	applyOpenAIClaudePromptCache(converted)
	return converted, nil
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	if IsResponsesRemoteCompactionV2(c) && info != nil && info.ClientWantsStream {
		stopKeepAlive := channel.StartDownstreamStreamingKeepAlive(c, info)
		if stopKeepAlive != nil {
			defer stopKeepAlive()
		}
	}
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	if IsResponsesRemoteCompactionV2(c) {
		if info.ClientWantsStream {
			return ClaudeResponsesCompactionStreamHandler(c, resp, info)
		}
		return ClaudeResponsesCompactionHandler(c, resp, info)
	}
	if info.RelayFormat != types.RelayFormatClaude {
		return channel.RelayKitResponse(c, resp, info, types.RelayFormatClaude, func(data string) *types.NewAPIError {
			var chunk dto.ClaudeResponse
			if err := common.UnmarshalJsonStr(data, &chunk); err != nil {
				return types.NewError(err, types.ErrorCodeBadResponseBody)
			}
			if !info.IsStream && info.RelayFormat == types.RelayFormatOpenAI {
				recordClaudeWebSearchUsage(c, chunk.Usage)
			}
			if chunk.Message != nil {
			}
			return claimClaudeSemanticOutput(info, &chunk)
		})
	}
	info.FinalRequestRelayFormat = types.RelayFormatClaude
	if info.IsStream {
		return ClaudeStreamHandler(c, resp, info)
	} else {
		return ClaudeHandler(c, resp, info)
	}
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
