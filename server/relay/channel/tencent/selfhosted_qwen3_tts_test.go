package tencent

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSelfHostedQwen3TTSManagedAudioAndHostGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cap := service.ManagedAudioCapabilityForRoute(constant.ChannelTypeOpenAI, service.SelfHostedQwen3TTSModel, "qwen3-tts")
	require.NotNil(t, cap)
	require.Equal(t, []string{"synthesize"}, cap.Operations)
	require.Equal(t, []string{"audio"}, cap.ReferenceKinds)
	require.Equal(t, 4000, cap.PromptMaxChars)
	require.Contains(t, cap.Controls, "voice")
	require.Contains(t, cap.Controls, "speed")
	require.Contains(t, cap.Controls, "instructions")

	makeCtx := func(body, baseURL, upstream string) (*gin.Context, *relaycommon.RelayInfo) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("managed_media_operation", "synthesize")
		info := &relaycommon.RelayInfo{
			OriginModelName: service.SelfHostedQwen3TTSModel,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_q3_1"},
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeOpenAI,
				ChannelBaseUrl:    baseURL,
				ApiKey:            "gw-token",
				UpstreamModelName: upstream,
			},
		}
		return c, info
	}

	t.Run("rejects empty, official OpenAI, and query/fragment base URLs on validate and deferred dispatch", func(t *testing.T) {
		for _, bad := range []string{"", "https://api.openai.com", "https://openai.com/v1", "api.openai.com", "https://gw.example.com?x=1", "https://gw.example.com#frag"} {
			c, info := makeCtx(`{"model":"qwen3-tts-beeftv","input":"你好","voice":"vivian"}`, bad, service.SelfHostedQwen3TTSModel)
			a := &ManagedAudioTaskAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr, bad)
			require.Equal(t, "invalid_channel_route", taskErr.Code)

			// Deferred dispatch skips ValidateRequestAndSetAction and calls Init -> DoRequest directly
			aDef := &ManagedAudioTaskAdaptor{}
			aDef.Init(info)
			_, urlErr := aDef.BuildRequestURL(info)
			require.Error(t, urlErr, bad)
			service.SetReservedVideoTask(c, &model.Task{TaskID: "task_q3_1"})
			_, reqErr := aDef.DoRequest(c, info, bytes.NewReader([]byte(`{"model":"qwen3-tts-beeftv","input":"你好"}`)))
			require.Error(t, reqErr, bad)
			var preSend *service.VideoSubmitPreSendError
			require.True(t, errors.As(reqErr, &preSend), bad)
		}
	})

	t.Run("builds managed URL-mode payload with default voice, mapped upstream model, and 3s audio clone", func(t *testing.T) {
		// Mapped upstream supplier ID + omitted voice applies advertised default "vivian"
		cDef, infoDef := makeCtx(`{"model":"qwen3-tts-beeftv","input":"欢迎使用自部署高清语音"}`, "https://h3-gateway.example.com", "qwen3-tts")
		aDef := &ManagedAudioTaskAdaptor{}
		aDef.Init(infoDef)
		require.Nil(t, aDef.ValidateRequestAndSetAction(cDef, infoDef))
		var wireDef map[string]any
		require.NoError(t, common.Unmarshal(aDef.body, &wireDef))
		require.Equal(t, "qwen3-tts", wireDef["model"])
		require.Equal(t, "vivian", wireDef["voice"])
		require.Equal(t, "url", wireDef["output_format"])

		body := `{"model":"qwen3-tts-beeftv","input":"欢迎使用自部署高清语音","voice":"vivian","speed":1.2,"instructions":"自然亲切","metadata":{"references":[{"audio_url":"https://media.example.com/ref.wav"}]}}`
		c, info := makeCtx(body, "https://h3-gateway.example.com", service.SelfHostedQwen3TTSModel)
		a := &ManagedAudioTaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, "audio_synthesize", info.Action)

		endpoint, err := a.BuildRequestURL(info)
		require.NoError(t, err)
		require.Equal(t, "https://h3-gateway.example.com/v1/audio/speech", endpoint)

		var wire map[string]any
		require.NoError(t, common.Unmarshal(a.body, &wire))
		require.Equal(t, "url", wire["output_format"])
		require.Equal(t, "mp3", wire["response_format"])
		require.Equal(t, "vivian", wire["voice"])
		_, hasInstrWithRef := wire["instructions"]
		require.False(t, hasInstrWithRef)
		require.InDelta(t, 1.2, wire["speed"], 1e-9)
	})

	t.Run("rejects invalid voice, speed, and image reference", func(t *testing.T) {
		for _, badBody := range []string{
			`{"model":"qwen3-tts-beeftv","input":"你好","voice":"unknown-voice"}`,
			`{"model":"qwen3-tts-beeftv","input":"你好","speed":3.0}`,
			`{"model":"qwen3-tts-beeftv","input":"你好","metadata":{"references":[{"image_url":"https://media.example.com/a.png"}]}}`,
			`{"model":"qwen3-tts-beeftv","input":"你好","metadata":{"references":[{"audio_url":"http://127.0.0.1/internal.wav"}]}}`,
		} {
			c, info := makeCtx(badBody, "https://h3-gateway.example.com", service.SelfHostedQwen3TTSModel)
			a := &ManagedAudioTaskAdaptor{}
			a.Init(info)
			require.NotNil(t, a.ValidateRequestAndSetAction(c, info), badBody)
		}
	})

	t.Run("settles character count from upstream usage or validated input rune count when URL-only", func(t *testing.T) {
		// Case 1: gateway returns explicit extra_info.usage_characters
		c1, info1 := makeCtx(`{"model":"qwen3-tts-beeftv","input":"你好世界"}`, "https://h3-gateway.example.com", service.SelfHostedQwen3TTSModel)
		a1 := &ManagedAudioTaskAdaptor{}
		a1.Init(info1)
		require.Nil(t, a1.ValidateRequestAndSetAction(c1, info1))
		respJSON := `{"status":"completed","data":{"status":2,"audio":"https://cos.example.com/audio/out.mp3"},"extra_info":{"usage_characters":12},"usage":{"chars":12,"total_tokens":999}}`
		id, data, taskErr := a1.DoResponse(c1, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(respJSON))}, info1)
		require.Nil(t, taskErr)
		require.Equal(t, "local:task_q3_1", id)
		var parsed relaycommon.TaskInfo
		require.NoError(t, common.Unmarshal(data, &parsed))
		require.Equal(t, string(model.TaskStatusSuccess), parsed.Status)
		require.Equal(t, "https://cos.example.com/audio/out.mp3", parsed.Url)
		require.Equal(t, 12, parsed.TotalTokens)

		// Case 2: URL-only 200 response omits usage completely -> settles cleanly on validated input rune count (4)
		c2, info2 := makeCtx(`{"model":"qwen3-tts-beeftv","input":"你好世界"}`, "https://h3-gateway.example.com", service.SelfHostedQwen3TTSModel)
		a2 := &ManagedAudioTaskAdaptor{}
		a2.Init(info2)
		require.Nil(t, a2.ValidateRequestAndSetAction(c2, info2))
		urlOnlyJSON := `{"status":"completed","data":{"status":2,"audio":"https://cos.example.com/audio/out2.mp3"}}`
		_, data2, taskErr2 := a2.DoResponse(c2, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(urlOnlyJSON))}, info2)
		require.Nil(t, taskErr2)
		var parsed2 relaycommon.TaskInfo
		require.NoError(t, common.Unmarshal(data2, &parsed2))
		require.Equal(t, 4, parsed2.TotalTokens)

		// Case 3: HTTP 200 with string-shaped {"error":"..."} marks rejected cleanly instead of stranding
		c3, info3 := makeCtx(`{"model":"qwen3-tts-beeftv","input":"你好世界"}`, "https://h3-gateway.example.com", service.SelfHostedQwen3TTSModel)
		a3 := &ManagedAudioTaskAdaptor{}
		a3.Init(info3)
		_, _, errResp := a3.DoResponse(c3, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"error":"unsupported voice"}`))}, info3)
		require.NotNil(t, errResp)
		require.True(t, c3.GetBool("video_submission_rejected"))
		require.Contains(t, errResp.Message, "unsupported voice")
	})

	t.Run("VideoChannelAllowsRequest guards direct and mapped aliases", func(t *testing.T) {
		official := "https://api.openai.com"
		custom := "https://203.0.113.10"
		mapping := `{"beef-tts-alias":"qwen3-tts-beeftv","beef-matting-alias":"birefnet-beeftv"}`
		for _, m := range []string{service.SelfHostedQwen3TTSModel, service.SelfHostedBiRefNetModel} {
			require.False(t, service.VideoChannelAllowsRequest(nil, "企业", m, &model.Channel{Type: constant.ChannelTypeOpenAI, BaseURL: &official}))
			require.False(t, service.VideoChannelAllowsRequest(nil, "企业", m, &model.Channel{Type: constant.ChannelTypeOpenAI}))
			require.False(t, service.VideoChannelAllowsRequest(nil, "企业", m, &model.Channel{Type: constant.ChannelTypeTencent, BaseURL: &custom}))
			require.True(t, service.VideoChannelAllowsRequest(nil, "企业", m, &model.Channel{Type: constant.ChannelTypeOpenAI, BaseURL: &custom}))
		}
		// Public alias mapped to qwen3-tts-beeftv or birefnet-beeftv cannot route to empty/official OpenAI channel
		require.False(t, service.VideoChannelAllowsRequest(nil, "企业", "beef-tts-alias", &model.Channel{Type: constant.ChannelTypeOpenAI, ModelMapping: &mapping}))
		require.False(t, service.VideoChannelAllowsRequest(nil, "企业", "beef-matting-alias", &model.Channel{Type: constant.ChannelTypeOpenAI, BaseURL: &official, ModelMapping: &mapping}))
		require.True(t, service.VideoChannelAllowsRequest(nil, "企业", "beef-tts-alias", &model.Channel{Type: constant.ChannelTypeOpenAI, BaseURL: &custom, ModelMapping: &mapping}))
	})
}
