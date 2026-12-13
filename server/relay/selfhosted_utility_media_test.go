package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSelfHostedBiRefNetAndQwen3TTSEndpointsAndGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("endpoint discovery exposes media-only endpoints (never chat)", func(t *testing.T) {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeAudioSpeech}, common.GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, service.SelfHostedQwen3TTSModel))
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration}, common.GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, service.SelfHostedBiRefNetModel))
	})

	t.Run("birefnet-beeftv supports managed-media-v1 and direct JSON edits while enforcing constraints", func(t *testing.T) {
		one := uint(1)
		two := uint(2)
		adaptor := &openai.Adaptor{}

		makeEditCtx := func(path string, managed bool) (*gin.Context, *relaycommon.RelayInfo) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
			c.Request.Header.Set("Content-Type", "application/json")
			if managed {
				c.Request.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
			}
			mode := relayconstant.RelayModeImagesEdits
			if strings.HasSuffix(path, "/generations") {
				mode = relayconstant.RelayModeImagesGenerations
			}
			info := &relaycommon.RelayInfo{
				RelayMode:       mode,
				OriginModelName: service.SelfHostedBiRefNetModel,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       constant.ChannelTypeOpenAI,
					ChannelBaseUrl:    "https://203.0.113.10",
					UpstreamModelName: service.SelfHostedBiRefNetModel,
				},
			}
			return c, info
		}

		// Valid managed-media-v1 edit with empty prompt & 1 HTTPS image succeeds WITHOUT manual image_media_protocol setting
		c, info := makeEditCtx("/v1/images/edits", true)
		req := &dto.ImageRequest{
			Model:  service.SelfHostedBiRefNetModel,
			Prompt: "",
			N:      &one,
			Image:  []byte(`["https://media.example.com/subject.png"]`),
		}
		require.Nil(t, prepareDirectImageRoute(c, info, adaptor, req))
		converted, err := convertImageForRoute(c, info, adaptor, *req)
		require.NoError(t, err)
		fields, ok := converted.(map[string]json.RawMessage)
		require.True(t, ok)
		require.Equal(t, `"birefnet-beeftv"`, string(fields["model"]))

		// Direct JSON /v1/images/edits (without managed header) also converts to JSON instead of failing MultipartForm()
		cDir, infoDir := makeEditCtx("/v1/images/edits", false)
		require.Nil(t, prepareDirectImageRoute(cDir, infoDir, adaptor, req))
		convertedDir, err := convertImageForRoute(cDir, infoDir, adaptor, *req)
		require.NoError(t, err)
		fieldsDir, okDir := convertedDir.(map[string]json.RawMessage)
		require.True(t, okDir)
		require.Equal(t, `""`, string(fieldsDir["prompt"]))

		// Rejects /v1/images/generations
		cGen, infoGen := makeEditCtx("/v1/images/generations", true)
		reqGen := &dto.ImageRequest{Model: service.SelfHostedBiRefNetModel, Prompt: "cutout", N: &one}
		apiErr := prepareDirectImageRoute(cGen, infoGen, adaptor, reqGen)
		require.NotNil(t, apiErr)
		require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)

		// Rejects n > 1, mask, and >1 reference images
		for _, bad := range []*dto.ImageRequest{
			{Model: service.SelfHostedBiRefNetModel, N: &two, Image: []byte(`["https://media.example.com/a.png"]`)},
			{Model: service.SelfHostedBiRefNetModel, N: &one, Image: []byte(`["https://media.example.com/a.png"]`), Mask: []byte(`"https://media.example.com/m.png"`)},
			{Model: service.SelfHostedBiRefNetModel, N: &one, Image: []byte(`["https://media.example.com/a.png","https://media.example.com/b.png"]`)},
			{Model: service.SelfHostedBiRefNetModel, N: &one, Image: []byte(`["http://127.0.0.1/private.png"]`)},
		} {
			cBad, infoBad := makeEditCtx("/v1/images/edits", true)
			badErr := prepareDirectImageRoute(cBad, infoBad, adaptor, bad)
			require.NotNil(t, badErr)
			require.Equal(t, http.StatusBadRequest, badErr.StatusCode)
		}

		// Rejects official api.openai.com base_url in both prepareDirectImageRoute and GetRequestURL
		cOff, infoOff := makeEditCtx("/v1/images/edits", true)
		infoOff.ChannelBaseUrl = "https://api.openai.com"
		offErr := prepareDirectImageRoute(cOff, infoOff, adaptor, req)
		require.NotNil(t, offErr)
		require.Equal(t, http.StatusServiceUnavailable, offErr.StatusCode)
		_, urlErr := adaptor.GetRequestURL(infoOff)
		require.Error(t, urlErr)
	})

	t.Run("direct /v1/audio/speech qwen3-tts-beeftv validates SSRF/inputs and bills strictly by character count", func(t *testing.T) {
		adaptor := &openai.Adaptor{}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)

		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeAudioSpeech,
			OriginModelName: service.SelfHostedQwen3TTSModel,
			Request: &dto.AudioRequest{
				Model: service.SelfHostedQwen3TTSModel,
				Input: "你好世界",
			},
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeOpenAI,
				ChannelBaseUrl:    "https://203.0.113.10",
				UpstreamModelName: service.SelfHostedQwen3TTSModel,
			},
		}

		// Rejects private IP ref_audio SSRF (both metadata.references and top-level ref_audio)
		_, errBadRef := adaptor.ConvertAudioRequest(c, info, dto.AudioRequest{
			Model:    service.SelfHostedQwen3TTSModel,
			Input:    "你好世界",
			Metadata: []byte(`{"references":[{"audio_url":"http://169.254.169.254/latest/meta-data"}]}`),
		})
		require.Error(t, errBadRef)
		_, errBadTopRef := adaptor.ConvertAudioRequest(c, info, dto.AudioRequest{
			Model:    service.SelfHostedQwen3TTSModel,
			Input:    "你好世界",
			RefAudio: []byte(`"http://169.254.169.254/latest/meta-data"`),
		})
		require.Error(t, errBadTopRef)

		// Valid request normalizes default voice to auto when ref_audio is present, allowlists wire fields,
		// and omits instructions so the Base zero-shot cloning model never rejects or stalls on ref_audio+instructions.
		r, err := adaptor.ConvertAudioRequest(c, info, dto.AudioRequest{
			Model:        service.SelfHostedQwen3TTSModel,
			Input:        "你好世界",
			Instructions: "温柔自然",
			RefAudio:     []byte(`"https://media.example.com/ref.wav"`),
		})
		require.NoError(t, err)
		bodyBytes, _ := io.ReadAll(r)
		var wire map[string]any
		require.NoError(t, common.Unmarshal(bodyBytes, &wire))
		require.Equal(t, "auto", wire["voice"])
		require.NotContains(t, wire, "ref_audio")
		require.NotContains(t, wire, "instructions")
		require.Contains(t, wire, "metadata")

		// Reject SSE stream_format so clients cannot corrupt MP3 output or bypass character-only billing.
		_, err = adaptor.ConvertAudioRequest(c, info, dto.AudioRequest{
			Model:        service.SelfHostedQwen3TTSModel,
			Input:        "你好世界",
			StreamFormat: "sse",
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "stream_format")

		// Reject unsupported commercial voice and include every allowed self-hosted speaker in the error message.
		_, err = adaptor.ConvertAudioRequest(c, info, dto.AudioRequest{
			Model: service.SelfHostedQwen3TTSModel,
			Input: "你好世界",
			Voice: "Cherry",
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), `unsupported voice "Cherry" for qwen3-tts-beeftv`)
		for _, allowed := range service.SelfHostedQwen3TTSSpeakers {
			require.Contains(t, err.Error(), allowed)
		}

		// OpenaiTTSHandler must emit character-only usage (PromptTokens=4, AudioTokens=0) — never duration-derived AudioTokens!
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"audio/mpeg"}},
			Body:       io.NopCloser(bytes.NewReader(bytes.Repeat([]byte{0x41}, 50000))),
		}
		usage := openai.OpenaiTTSHandler(c, resp, info)
		require.Equal(t, 4, usage.PromptTokens)
		require.Equal(t, 0, usage.CompletionTokens)
		require.Equal(t, 4, usage.TotalTokens)
		require.Equal(t, 0, usage.CompletionTokenDetails.AudioTokens)
		require.Equal(t, 0, usage.PromptTokensDetails.AudioTokens)
	})

	t.Run("self-hosted managed audio non-200 error sanitization preserves actionable 4xx and masks IPs, ports, credentials, and 5xx", func(t *testing.T) {
		msg400 := sanitizeSelfHostedManagedAudioError(http.StatusBadRequest, []byte(`{"error":"Unsupported voice foo on 10.0.0.5:18090"}`))
		require.Contains(t, msg400, "Unsupported voice foo")
		require.NotContains(t, msg400, "10.0.0.5")
		require.NotContains(t, msg400, "18090")

		msg400Secret := sanitizeSelfHostedManagedAudioError(http.StatusBadRequest, []byte(`{"error":"bad header Authorization: Bearer sk-secret-123"}`))
		require.NotContains(t, msg400Secret, "sk-secret-123")
		require.NotContains(t, msg400Secret, "Bearer")

		msg400Trace := sanitizeSelfHostedManagedAudioError(http.StatusBadRequest, []byte(`{"error":"Traceback (most recent call last): ValueError"}`))
		require.NotContains(t, msg400Trace, "Traceback")

		msg500 := sanitizeSelfHostedManagedAudioError(http.StatusInternalServerError, []byte(`{"error":"CUDA OOM on 198.51.100.7"}`))
		require.Equal(t, relaycommon.ManagedAudioInternalTaskPublicMessage, msg500)
		require.NotContains(t, msg500, "198.51.100.7")

		msg401 := sanitizeSelfHostedManagedAudioError(http.StatusUnauthorized, []byte(`{"error":"invalid gateway token sk-secret"}`))
		require.Equal(t, relaycommon.ManagedAudioInternalTaskPublicMessage, msg401)
		require.NotContains(t, msg401, "sk-secret")
	})
}
