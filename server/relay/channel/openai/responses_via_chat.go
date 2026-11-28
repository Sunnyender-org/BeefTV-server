package openai

import (
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// ResponsesPayloadTransformer can rewrite a completed Responses payload or an
// individual Responses stream event before it is sent to the client.
type ResponsesPayloadTransformer func([]byte) ([]byte, error)

func OaiChatToResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	return OaiChatToResponsesHandlerWithTransformer(c, info, resp, nil)
}

func OaiChatToResponsesHandlerWithTransformer(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, transform ResponsesPayloadTransformer) (*dto.Usage, *types.NewAPIError) {
	return channel.RelayKitResponseWithTransform(c, resp, info, types.RelayFormatOpenAI, nil, transform)
}

func OaiChatToResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	return OaiChatToResponsesStreamHandlerWithTransformer(c, info, resp, nil)
}

func OaiChatToResponsesStreamHandlerWithTransformer(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, transform ResponsesPayloadTransformer) (*dto.Usage, *types.NewAPIError) {
	return channel.RelayKitResponseWithTransform(c, resp, info, types.RelayFormatOpenAI, nil, transform)
}
