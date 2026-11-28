package openai

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayKitOpenRouterPreservesClaudeOptionsAcrossAttempts(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	info := &rc.RelayInfo{RelayFormat: types.RelayFormatClaude, OriginModelName: "claude-sonnet-4"}
	// Channel retries reuse the Gin context. An OpenRouter attempt must neither
	// inherit another dialect nor leave its private fields on a later channel.
	for i, channelType := range []int{constant.ChannelTypeOpenRouter, constant.ChannelTypeOpenAI, constant.ChannelTypeOpenRouter} {
		info.ChannelMeta = &rc.ChannelMeta{ChannelId: i + 1, ChannelType: channelType, UpstreamModelName: "anthropic/claude-sonnet-4"}
		var request dto.ClaudeRequest
		require.NoError(t, common.Unmarshal([]byte(`{"model":"anthropic/claude-sonnet-4","max_tokens":20000,"thinking":{"type":"enabled","budget_tokens":8192},"system":[{"type":"text","text":"SYSTEM","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hello"}]}`), &request))
		adaptor := &Adaptor{}
		adaptor.Init(info)
		converted, err := adaptor.ConvertClaudeRequest(c, info, &request)
		require.NoError(t, err)
		raw, err := common.Marshal(converted)
		require.NoError(t, err)
		if channelType == constant.ChannelTypeOpenRouter {
			require.Equal(t, "ephemeral", gjson.GetBytes(raw, "messages.0.content.0.cache_control.type").String(), string(raw))
			require.True(t, gjson.GetBytes(raw, "reasoning.enabled").Bool(), string(raw))
			require.EqualValues(t, 8192, gjson.GetBytes(raw, "reasoning.max_tokens").Int(), string(raw))
			require.False(t, gjson.GetBytes(raw, "reasoning.effort").Exists(), string(raw))
		} else {
			require.Equal(t, "SYSTEM", gjson.GetBytes(raw, "messages.0.content").String(), string(raw))
			require.False(t, gjson.GetBytes(raw, "reasoning").Exists(), string(raw))
		}
	}
}
