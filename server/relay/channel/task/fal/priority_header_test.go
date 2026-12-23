package fal

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestApplySelfHostedPriorityHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(c, constant.ContextKeySubmitPriority, "low")

	info := &relaycommon.RelayInfo{
		OriginModelName: "video-depth-anything-small-beeftv",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "video-depth-anything-small-beeftv"},
	}

	reqSelf := httptest.NewRequest(http.MethodPost, "http://139.199.9.183:18090/depth-anything/video-depth-anything-small", nil)
	applySelfHostedPriorityHeader(c, reqSelf, "http://139.199.9.183:18090", info)
	require.Equal(t, "low", reqSelf.Header.Get(constant.HeaderBeefTVPriority))

	// Never send internal priority header to official fal.ai / fal.run!
	reqOfficial := httptest.NewRequest(http.MethodPost, "https://queue.fal.run/fal-ai/minimax-h3", nil)
	applySelfHostedPriorityHeader(c, reqOfficial, "https://queue.fal.run", info)
	require.Empty(t, reqOfficial.Header.Get(constant.HeaderBeefTVPriority))

	// Never send to non-self-hosted model even on a custom base URL.
	reqOtherModel := httptest.NewRequest(http.MethodPost, "https://proxy.example.com/model", nil)
	applySelfHostedPriorityHeader(c, reqOtherModel, "https://proxy.example.com", &relaycommon.RelayInfo{
		OriginModelName: "fal-ai/topaz/upscale/video",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "fal-ai/topaz/upscale/video"},
	})
	require.Empty(t, reqOtherModel.Header.Get(constant.HeaderBeefTVPriority))
}
