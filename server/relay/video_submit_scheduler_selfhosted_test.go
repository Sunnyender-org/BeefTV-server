package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestSelfHostedUtilityChannelUsesReservoirWatermarkAndPriority(t *testing.T) {
	ch := &model.Channel{
		Id:      537,
		Type:    constant.ChannelTypeOpenAI,
		BaseURL: strPtr("https://139.199.9.183"),
		Models:  "birefnet-beeftv,qwen3-tts-beeftv",
	}
	require.True(t, IsSelfHostedUtilityChannel(ch))
	require.True(t, IsSelfHostedGatewayChannel(ch))
	require.False(t, IsSelfHostedFalChannel(ch))

	t.Setenv("VIDEO_DISPATCH_CHANNEL_LIMITS", "{}")
	limit, err := ResolveVideoDispatchMaxInflight(ch)
	require.NoError(t, err)
	require.Equal(t, DefaultSelfHostedDispatchMaxInflight, limit)

	t.Setenv("VIDEO_DISPATCH_CHANNEL_LIMITS", `{"537":9}`)
	limit, err = ResolveVideoDispatchMaxInflight(ch)
	require.NoError(t, err)
	require.Equal(t, 9, limit)

	t.Setenv("VIDEO_DISPATCH_CHANNEL_LIMITS", `{"537":0}`)
	limit, err = ResolveVideoDispatchMaxInflight(ch)
	require.NoError(t, err)
	require.Equal(t, 0, limit)

	// External official OpenAI channel must NOT be classified as self-hosted gateway.
	official := &model.Channel{
		Id:      999,
		Type:    constant.ChannelTypeOpenAI,
		BaseURL: strPtr("https://api.openai.com"),
		Models:  "gpt-image-1",
	}
	require.False(t, IsSelfHostedGatewayChannel(official))

	// qwen3-tts-beeftv is classified as a batchable self-hosted tool so external API bursts queue as low priority.
	require.True(t, ratio_setting.IsSelfHostedBatchToolModel("qwen3-tts-beeftv"))
	require.Contains(t, ratio_setting.SelfHostedBatchToolModelIDs(), "qwen3-tts-beeftv")
	got := classifyVideoSubmitPriorityWithLookup(123, "qwen3-tts-beeftv", "qwen3-tts-beeftv", "", func(int) bool { return true })
	require.Equal(t, VideoSubmitPriorityLow, got)
	gotFirstParty := classifyVideoSubmitPriorityWithLookup(123, "qwen3-tts-beeftv", "qwen3-tts-beeftv", "", func(int) bool { return false })
	require.Equal(t, VideoSubmitPriorityHigh, gotFirstParty)
}

func strPtr(s string) *string { return &s }
