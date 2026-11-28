package openai

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"net/http"
)

func OaiResponsesToChatHandler(c *gin.Context, info *rc.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	return channel.RelayKitResponse(c, resp, info, types.RelayFormatOpenAIResponses, nil)
}
func OaiResponsesToChatStreamHandler(c *gin.Context, info *rc.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	return channel.RelayKitResponse(c, resp, info, types.RelayFormatOpenAIResponses, nil)
}
func OaiResponsesStreamToChatNonStreamHandler(c *gin.Context, info *rc.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	return channel.RelayKitBufferedResponses(c, resp, info)
}
