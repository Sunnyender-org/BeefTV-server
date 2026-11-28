package common

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRelayInfoGetFinalRequestRelayFormatPrefersExplicitFinal(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:             types.RelayFormatOpenAI,
		RequestConversionChain:  []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude},
		FinalRequestRelayFormat: types.RelayFormatOpenAIResponses,
	}

	require.Equal(t, types.RelayFormat(types.RelayFormatOpenAIResponses), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoGetFinalRequestRelayFormatFallsBackToConversionChain(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:            types.RelayFormatOpenAI,
		RequestConversionChain: []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude},
	}

	require.Equal(t, types.RelayFormat(types.RelayFormatClaude), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoGetFinalRequestRelayFormatFallsBackToRelayFormat(t *testing.T) {
	info := &RelayInfo{
		RelayFormat: types.RelayFormatGemini,
	}

	require.Equal(t, types.RelayFormat(types.RelayFormatGemini), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoGetFinalRequestRelayFormatNilReceiver(t *testing.T) {
	var info *RelayInfo
	require.Equal(t, types.RelayFormat(""), info.GetFinalRequestRelayFormat())
}

func TestSettlementChannelIdentityFollowsConcreteAttempt(t *testing.T) {
	info := &RelayInfo{
		PreConsumeChannelType:          constant.ChannelTypeCursorAgentV1,
		PreConsumeCursorRuntimeProfile: dto.CursorNativeRuntimeProfileSand,
		ChannelMeta: &ChannelMeta{
			ChannelType: constant.ChannelTypeAnthropic,
		},
	}
	require.Equal(t, constant.ChannelTypeAnthropic, info.SettlementChannelType())
	require.Empty(t, info.SettlementCursorRuntimeProfile())

	info.PreConsumeChannelType = constant.ChannelTypeAnthropic
	info.ChannelMeta = &ChannelMeta{
		ChannelType: constant.ChannelTypeCursorAgentV1,
		ChannelSetting: dto.ChannelSettings{
			CursorNativeRuntimeProfile: dto.CursorNativeRuntimeProfileSDK,
		},
	}
	require.Equal(t, constant.ChannelTypeCursorAgentV1, info.SettlementChannelType())
	require.Equal(t, dto.CursorNativeRuntimeProfileSDK, info.SettlementCursorRuntimeProfile())
}

func TestBeginChannelAttemptClearsOnlyAttemptState(t *testing.T) {
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Set("cursor_agent_v1_usage_pending", true)
	context.Set(string(constant.ContextKeyCursorAgentV1OutputDeltaCount), 99)
	context.Set("claude_web_search_requests", 2)
	context.Set("image_generation_call", true)
	adminMetadata := map[string]any{"cursor_conversation_hash": "stale", "keep": "value"}
	context.Set(string(constant.ContextKeyAdminMetadata), adminMetadata)
	info := &RelayInfo{
		RelayFormat:                    types.RelayFormatClaude,
		PreConsumeChannelType:          constant.ChannelTypeCursorAgentV1,
		PreConsumeCursorRuntimeProfile: dto.CursorNativeRuntimeProfileSand,
		FinalPreConsumedQuota:          1234,
		UsageReceiptProvider:           "cursor-agent-v1-turn",
		UsageReceiptId:                 "cursor-agent-v1:turn:old",
		UsageReceiptReplay:             true,
		CursorNativeRunId:              9,
		CursorNativeRuntimeProfile:     dto.CursorNativeRuntimeProfileSand,
		FailedUsage:                    &dto.Usage{PromptTokens: 10},
		FinalRequestRelayFormat:        types.RelayFormatOpenAIResponses,
		RequestConversionChain:         []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses},
		ResponsesUsageInfo:             &ResponsesUsageInfo{BuiltInTools: map[string]*BuildInToolInfo{"web_search": {CallCount: 1}}},
		ChannelMeta:                    &ChannelMeta{ChannelType: constant.ChannelTypeAnthropic, ChannelId: 280},
		SendResponseCount:              3,
		ReceivedResponseCount:          4,
		StreamStatus:                   NewStreamStatus(),
	}
	info.StreamStatus.SetEndReason(StreamEndReasonScannerErr, nil)
	info.EnableUpstreamDrainImmediately()
	info.MarkUpstreamSemanticOutput()
	info.MarkBillingDeferredUntilTerminalUsage()

	info.BeginChannelAttempt(context)

	require.Nil(t, info.FailedUsage)
	require.Empty(t, info.UsageReceiptProvider)
	require.Empty(t, info.UsageReceiptId)
	require.False(t, info.UsageReceiptReplay)
	require.Zero(t, info.CursorNativeRunId)
	require.Empty(t, info.CursorNativeRuntimeProfile)
	require.False(t, info.ContinueUpstreamAfterClientDisconnect)
	require.False(t, info.HasUpstreamSemanticOutput())
	require.False(t, info.IsBillingDeferredUntilTerminalUsage())
	require.Empty(t, info.FinalRequestRelayFormat)
	require.Equal(t, []types.RelayFormat{types.RelayFormatClaude}, info.RequestConversionChain)
	require.NotNil(t, info.ResponsesUsageInfo, "request-declared hosted tools survive retries")
	require.Zero(t, info.ResponsesUsageInfo.BuiltInTools["web_search"].CallCount)
	require.Zero(t, info.SendResponseCount)
	require.Zero(t, info.ReceivedResponseCount)
	require.Nil(t, info.StreamStatus)
	require.NotNil(t, info.ClaudeConvertInfo)
	require.Equal(t, LastMessageTypeNone, info.ClaudeConvertInfo.LastMessagesType)
	require.True(t, info.ThinkingContentInfo.IsFirstThinkingContent)
	require.True(t, info.isFirstResponse)
	for _, key := range []string{
		"cursor_agent_v1_usage_pending",
		string(constant.ContextKeyCursorAgentV1OutputDeltaCount),
		"claude_web_search_requests",
		"image_generation_call",
	} {
		value, exists := context.Get(key)
		require.True(t, exists)
		require.Nil(t, value)
	}
	require.NotContains(t, adminMetadata, "cursor_conversation_hash")
	require.Equal(t, "value", adminMetadata["keep"])

	// Request admission and the selected channel survive the attempt reset.
	require.Equal(t, constant.ChannelTypeCursorAgentV1, info.PreConsumeChannelType)
	require.Equal(t, dto.CursorNativeRuntimeProfileSand, info.PreConsumeCursorRuntimeProfile)
	require.Equal(t, 1234, info.FinalPreConsumedQuota)
	require.Equal(t, 280, info.ChannelId)
}

func TestCapturedCancelGuardCannotCancelNextAttempt(t *testing.T) {
	info := &RelayInfo{}
	info.EnableUpstreamDrainAfterClientDisconnect()
	oldGuard := info.CaptureUpstreamCancelGuard()

	info.BeginChannelAttempt(nil)
	info.EnableUpstreamDrainAfterClientDisconnect()
	oldCancelled := false
	oldGuard(func() { oldCancelled = true })

	require.True(t, oldCancelled)
	require.True(t, info.TryMarkUpstreamSemanticOutput(), "old disconnect callback must not mark the new attempt cancelled")
}

func TestBeginChannelAttemptRestoresStandaloneWebSearchBaseline(t *testing.T) {
	info := &RelayInfo{
		RelayMode:   relayconstant.RelayModeWebSearch,
		RelayFormat: types.RelayFormatOpenAIWebSearch,
		ResponsesUsageInfo: &ResponsesUsageInfo{BuiltInTools: map[string]*BuildInToolInfo{
			dto.BuildInToolWebSearch: {
				ToolName:          dto.BuildInToolWebSearch,
				CallCount:         4,
				SearchContextSize: "high",
			},
		}},
	}

	info.BeginChannelAttempt(nil)

	tool, ok := info.ResponsesUsageInfo.WebSearchToolInfo()
	require.True(t, ok)
	require.Equal(t, 1, tool.CallCount)
	require.Equal(t, "high", tool.SearchContextSize)
}

func TestGenRelayInfoWebSearchInitializesSingleBillableCall(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(nil)
	context.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", nil)
	request := &dto.OpenAIWebSearchRequest{
		Model: "gpt-5.6-sol",
		Settings: &dto.OpenAIWebSearchSettings{
			SearchContextSize: "high",
		},
	}

	info := GenRelayInfoWebSearch(context, request)

	require.Equal(t, types.RelayFormat(types.RelayFormatOpenAIWebSearch), info.RelayFormat)
	require.Equal(t, relayconstant.RelayModeWebSearch, info.RelayMode)
	webSearchTool, ok := info.ResponsesUsageInfo.WebSearchToolInfo()
	require.True(t, ok)
	require.Equal(t, dto.BuildInToolWebSearch, webSearchTool.ToolName)
	require.Equal(t, 1, webSearchTool.CallCount)
	require.Equal(t, "high", webSearchTool.SearchContextSize)
}

func TestTencentSupportsStreamOptions(t *testing.T) {
	require.True(t, streamSupportedChannels[constant.ChannelTypeTencent])
	require.True(t, streamSupportedChannels[constant.ChannelTypeCursorAgentV1])
}

func TestInitChannelMetaMergesSensitiveSystemPromptForGroup(t *testing.T) {
	oldEnabled := setting.SensitiveSystemPromptEnabled
	oldOverride := setting.SensitiveSystemPromptOverrideEnabled
	oldGroups := append([]string{}, setting.SensitiveSystemPromptGroups...)
	oldPrompt := setting.SensitiveSystemPrompt
	defer func() {
		setting.SensitiveSystemPromptEnabled = oldEnabled
		setting.SensitiveSystemPromptOverrideEnabled = oldOverride
		setting.SensitiveSystemPromptGroups = oldGroups
		setting.SensitiveSystemPrompt = oldPrompt
	}()

	setting.SensitiveSystemPromptEnabled = true
	setting.SensitiveSystemPromptOverrideEnabled = true
	setting.SensitiveSystemPromptGroupsFromString("gpt-vip")
	setting.SensitiveSystemPrompt = "policy"

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	c.Request = &http.Request{Header: http.Header{}}
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{
		SystemPrompt:         "existing",
		SystemPromptOverride: false,
	})

	info := &RelayInfo{UsingGroup: "gpt-vip"}
	info.InitChannelMeta(c)

	require.NotNil(t, info.ChannelMeta)
	require.Equal(t, "policy\n\nexisting", info.ChannelMeta.ChannelSetting.SystemPrompt)
	require.True(t, info.ChannelMeta.ChannelSetting.SystemPromptOverride)
}
