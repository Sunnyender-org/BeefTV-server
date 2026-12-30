package tencent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestManagedAudioSelfHosted429SignalsReservoirRequeue(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)

	info := &relaycommon.RelayInfo{
		OriginModelName: "qwen3-tts-beeftv",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeOpenAI,
			ChannelBaseUrl:    "https://139.199.9.183",
			UpstreamModelName: "qwen3-tts-beeftv",
		},
	}
	adaptor := &ManagedAudioTaskAdaptor{}
	adaptor.Init(info)
	require.True(t, adaptor.selfHosted)

	resp := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Retry-After": []string{"7"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":"Utility GPU queue is full (16/16)"}`)),
	}
	_, _, taskErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, taskErr)
	require.Equal(t, http.StatusTooManyRequests, taskErr.StatusCode)
	require.Equal(t, "audio_rate_limited", taskErr.Code)
	require.True(t, c.GetBool("video_submission_rejected"))
	require.Equal(t, "7", c.GetString("video_provider_retry_after"))
}
