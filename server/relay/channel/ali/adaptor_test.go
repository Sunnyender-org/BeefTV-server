package ali

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
)

func TestAliGetRequestURLUsesCurrentResponsesPath(t *testing.T) {
	a := &Adaptor{}
	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeResponses,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl: "https://ws-demo.cn-beijing.maas.aliyuncs.com/",
		},
	}
	u, err := a.GetRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://ws-demo.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/responses", u)

	claudeOmniInfo := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl:    "https://ws-demo.cn-beijing.maas.aliyuncs.com/",
			UpstreamModelName: "qwen3.8-omni-flash",
		},
	}
	uOmni, err := a.GetRequestURL(claudeOmniInfo)
	require.NoError(t, err)
	require.Equal(t, "https://ws-demo.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/chat/completions", uOmni)

	claudeQwenInfo := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl:    "https://dashscope.aliyuncs.com",
			UpstreamModelName: "qwen3-max",
		},
	}
	uQwen, err := a.GetRequestURL(claudeQwenInfo)
	require.NoError(t, err)
	require.Equal(t, "https://dashscope.aliyuncs.com/apps/anthropic/v1/messages", uQwen)
}

func TestRequestOpenAI2AliPreservesOmittedTopPAndClampsExplicit(t *testing.T) {
	omitted := requestOpenAI2Ali(dto.GeneralOpenAIRequest{Model: "qwen3.8-omni-flash"})
	require.Nil(t, omitted.TopP)

	inRange := requestOpenAI2Ali(dto.GeneralOpenAIRequest{Model: "qwen3.8-omni-flash", TopP: lo.ToPtr(0.8)})
	require.NotNil(t, inRange.TopP)
	require.Equal(t, 0.8, *inRange.TopP)

	tooHigh := requestOpenAI2Ali(dto.GeneralOpenAIRequest{Model: "qwen3.8-omni-flash", TopP: lo.ToPtr(1.0)})
	require.NotNil(t, tooHigh.TopP)
	require.Equal(t, 0.999, *tooHigh.TopP)

	tooLow := requestOpenAI2Ali(dto.GeneralOpenAIRequest{Model: "qwen3.8-omni-flash", TopP: lo.ToPtr(0.0)})
	require.NotNil(t, tooLow.TopP)
	require.Equal(t, 0.001, *tooLow.TopP)
}

func TestQwen38OmniFlashRequestFieldsRoundTrip(t *testing.T) {
	raw := `{
		"model": "qwen3.8-omni-flash",
		"reasoning_effort": "medium",
		"use_multichannel": true,
		"thinking_budget": 2048,
		"enable_search": true,
		"modalities": ["text"],
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "video_url", "video_url": {"url": "https://example.com/a.mp4", "fps": 2}},
					{"type": "input_audio", "input_audio": {"data": "https://example.com/a.wav", "format": "wav"}},
					{"type": "text", "text": "describe"}
				]
			}
		]
	}`
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.Unmarshal([]byte(raw), &req))
	require.Equal(t, "medium", req.ReasoningEffort)
	require.Equal(t, "true", string(req.UseMultichannel))
	require.Equal(t, "2048", string(req.ThinkingBudget))
	require.JSONEq(t, `["text"]`, string(req.Modalities))

	parts := req.Messages[0].ParseContent()
	require.Len(t, parts, 3)
	vid := parts[0].GetVideoUrl()
	require.NotNil(t, vid)
	require.Equal(t, "https://example.com/a.mp4", vid.Url)
	require.NotNil(t, vid.FPS)
	require.Equal(t, 2.0, *vid.FPS)

	converted := requestOpenAI2Ali(req)
	require.Nil(t, converted.TopP)
	require.Nil(t, converted.EnableSearch)
	encoded, err := common.Marshal(converted)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, common.Unmarshal(encoded, &out))
	require.Equal(t, "medium", out["reasoning_effort"])
	require.Equal(t, true, out["use_multichannel"])
	require.Equal(t, float64(2048), out["thinking_budget"])
	_, hasTopP := out["top_p"]
	require.False(t, hasTopP)
	_, hasEnableSearch := out["enable_search"]
	require.False(t, hasEnableSearch)
}

func TestRequestOpenAI2AliNormalizesInputAudioWithoutMutatingCaller(t *testing.T) {
	raw := `{
		"model": "qwen3.8-omni-flash",
		"stream": false,
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "input_audio", "input_audio": {"data": "UklGRiQAAABXQVZF", "format": "wav"}},
					{"type": "input_audio", "input_audio": {"data": "data:audio/wav;base64,ALREADY", "format": "wav"}},
					{"type": "input_audio", "input_audio": {"data": "https://example.com/clip.mp3", "format": "mp3"}},
					{"type": "input_audio", "input_audio": {"url": "https://example.com/only-url.wav", "format": "wav"}},
					{"type": "input_audio", "input_audio": {"data": "RAWUNKNOWN", "format": ""}},
					{"type": "video_url", "video_url": {"url": "data:video/mp4;base64,AAAA", "fps": 2}},
					{"type": "text", "text": "describe"}
				]
			}
		]
	}`
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.Unmarshal([]byte(raw), &req))

	converted := requestOpenAI2Ali(req)
	encoded, err := common.Marshal(converted)
	require.NoError(t, err)

	var out struct {
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, common.Unmarshal(encoded, &out))
	require.Len(t, out.Messages, 1)
	parts := out.Messages[0].Content
	require.Len(t, parts, 7)

	require.Equal(t, "data:audio/wav;base64,UklGRiQAAABXQVZF", parts[0]["input_audio"].(map[string]any)["data"])
	require.Equal(t, "wav", parts[0]["input_audio"].(map[string]any)["format"])
	require.Equal(t, "data:audio/wav;base64,ALREADY", parts[1]["input_audio"].(map[string]any)["data"])
	require.Equal(t, "https://example.com/clip.mp3", parts[2]["input_audio"].(map[string]any)["data"])
	require.Equal(t, "https://example.com/only-url.wav", parts[3]["input_audio"].(map[string]any)["data"])
	_, hasURL := parts[3]["input_audio"].(map[string]any)["url"]
	require.False(t, hasURL)
	require.Equal(t, "data:;base64,RAWUNKNOWN", parts[4]["input_audio"].(map[string]any)["data"])
	require.Equal(t, float64(2), parts[5]["video_url"].(map[string]any)["fps"])

	// Caller's original request must remain untouched (copy-on-write).
	origPart0 := req.Messages[0].Content.([]any)[0].(map[string]any)["input_audio"].(map[string]any)
	require.Equal(t, "UklGRiQAAABXQVZF", origPart0["data"])

	// MediaContent / *MessageInputAudio slice form is also normalized without mutating caller.
	origAudio := &dto.MessageInputAudio{Data: "UklGRiQAAABXQVZF", Format: "mp3"}
	mediaReq := dto.GeneralOpenAIRequest{
		Model: "qwen3.8-omni-flash",
		Messages: []dto.Message{
			{
				Role: "user",
				Content: []dto.MediaContent{
					{Type: dto.ContentTypeInputAudio, InputAudio: origAudio},
				},
			},
		},
	}
	convertedMedia := requestOpenAI2Ali(mediaReq)
	outAudio := convertedMedia.Messages[0].Content.([]dto.MediaContent)[0].InputAudio.(*dto.MessageInputAudio)
	require.Equal(t, "data:audio/mpeg;base64,UklGRiQAAABXQVZF", outAudio.Data)
	require.Equal(t, "UklGRiQAAABXQVZF", origAudio.Data)
}
