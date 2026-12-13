package relay

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAudioValidationReturns400BeforeUpstream(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	previousTransport := client.Transport
	calls := 0
	client.Transport = musicValidationTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("unexpected upstream request")
	})
	t.Cleanup(func() { client.Transport = previousTransport })
	for _, request := range []dto.AudioRequest{
		{Model: "minimax-music-v3.0", Input: " "},
		{Model: "minimax-music-v3.0", Input: "piano", ResponseFormat: "flac"},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
		c.Set(string(constant.ContextKeyChannelType), constant.ChannelTypeTencent)
		c.Set(string(constant.ContextKeyChannelKey), "sk-test")
		c.Set(string(constant.ContextKeyOriginalModel), request.Model)
		info := &relaycommon.RelayInfo{OriginModelName: request.Model, RelayMode: relayconstant.RelayModeAudioSpeech, Request: &request}
		err := AudioHelper(c, info)
		require.NotNil(t, err)
		require.Equal(t, http.StatusBadRequest, err.StatusCode)
	}
	require.Zero(t, calls)
}

type musicValidationTransport func(*http.Request) (*http.Response, error)

func (f musicValidationTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNonMusicAudioConvertErrorReturns400BeforeUpstream(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
	c.Set(string(constant.ContextKeyChannelType), constant.ChannelTypeTencent)
	c.Set(string(constant.ContextKeyChannelKey), "sk-test")
	request := dto.AudioRequest{Model: "minimax-speech-2.8-hd", Input: "hello"}
	c.Set(string(constant.ContextKeyOriginalModel), request.Model)
	info := &relaycommon.RelayInfo{OriginModelName: request.Model, RelayMode: relayconstant.RelayModeAudioSpeech, Request: &request}
	apiErr := AudioHelper(c, info)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.True(t, types.IsSkipRetryError(apiErr))
}

func TestVODMusicSubmissionFailureStopsAudioRelayRetries(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "CreateAigcAudioTask", r.Header.Get("X-TC-Action"))
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
	c.Set(string(constant.ContextKeyChannelType), constant.ChannelTypeTencent)
	c.Set(string(constant.ContextKeyChannelKey), "vod|123|test-id|test-secret")
	c.Set(string(constant.ContextKeyChannelBaseUrl), upstream.URL)
	c.Set(string(constant.ContextKeyOriginalModel), "minimax-music-v2.6")
	c.Set("model_mapping", `{"minimax-music-v2.6":"vod/MiniMaxMusic/2.6"}`)
	request := dto.AudioRequest{Model: "minimax-music-v2.6", Input: "warm guitar"}
	info := &relaycommon.RelayInfo{
		OriginModelName: request.Model, RelayMode: relayconstant.RelayModeAudioSpeech, Request: &request,
		PriceData: types.PriceData{UsePrice: true, ModelPrice: 1.9},
	}
	apiErr := AudioHelper(c, info)
	require.NotNil(t, apiErr)
	require.True(t, types.IsSkipRetryError(apiErr))
	require.Equal(t, types.ErrorCodeVODMusicResultUnknown, apiErr.GetErrorCode())
	service.PresentRelayErrorForUser(c, apiErr)
	c.JSON(apiErr.StatusCode, gin.H{"error": apiErr.ToOpenAIError()})
	require.Equal(t, http.StatusUnprocessableEntity, w.Result().StatusCode)
	require.Equal(t, "false", w.Result().Header.Get("x-should-retry"))
	require.Contains(t, w.Body.String(), "可能已收费")
	require.Contains(t, w.Body.String(), "不要重新生成")
	require.NotContains(t, w.Body.String(), "upstream_crowded")
	require.Equal(t, 1, calls)
}
