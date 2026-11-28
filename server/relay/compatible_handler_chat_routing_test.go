package relay

import (
	"testing"

	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/stretchr/testify/require"
)

func TestShouldUseChatCompletionsViaResponsesKeepsCPABackedCodexOnNativeChat(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeChatCompletions,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: appconstant.ChannelTypeCodex,
			ChannelSetting: dto.ChannelSettings{
				CodexExecutionEngine: dto.CodexExecutionEngineCPASidecar,
			},
		},
	}

	require.False(t, shouldUseChatCompletionsViaResponses(info, false))
}

func TestShouldUseChatCompletionsViaResponsesKeepsLegacyCodexBridge(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeChatCompletions,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: appconstant.ChannelTypeCodex,
			ChannelSetting: dto.ChannelSettings{
				CodexExecutionEngine: dto.CodexExecutionEngineLegacy,
			},
		},
	}

	require.True(t, shouldUseChatCompletionsViaResponses(info, false))
}

func TestSyncCPACodexChatStreamModeFromFinalPayload(t *testing.T) {
	tests := []struct {
		name          string
		initialStream bool
		payload       string
		wantStream    bool
	}{
		{name: "override false to true", initialStream: false, payload: `{"stream":true}`, wantStream: true},
		{name: "override true to false", initialStream: true, payload: `{"stream":false}`, wantStream: false},
		{name: "deleted stream defaults false", initialStream: true, payload: `{}`, wantStream: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				RelayMode:         relayconstant.RelayModeChatCompletions,
				IsStream:          tt.initialStream,
				ClientWantsStream: tt.initialStream,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType: appconstant.ChannelTypeCodex,
					ChannelSetting: dto.ChannelSettings{
						CodexExecutionEngine: dto.CodexExecutionEngineCPASidecar,
					},
				},
			}

			err := syncCPACodexChatStreamModeFromFinalPayload(info, []byte(tt.payload))
			require.NoError(t, err)
			require.Equal(t, tt.wantStream, info.IsStream)
			require.Equal(t, tt.wantStream, info.ClientWantsStream)
		})
	}
}

func TestSyncCPACodexChatStreamModeRejectsInvalidOverrideType(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeChatCompletions,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: appconstant.ChannelTypeCodex,
			ChannelSetting: dto.ChannelSettings{
				CodexExecutionEngine: dto.CodexExecutionEngineCPASidecar,
			},
		},
	}

	err := syncCPACodexChatStreamModeFromFinalPayload(info, []byte(`{"stream":"true"}`))
	require.Error(t, err)
}

func TestCPACodexChatParamOverrideSynchronizesStreamMode(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayMode:         relayconstant.RelayModeChatCompletions,
		IsStream:          false,
		ClientWantsStream: false,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: appconstant.ChannelTypeCodex,
			ParamOverride: map[string]any{
				"stream": true,
			},
			ChannelSetting: dto.ChannelSettings{
				CodexExecutionEngine: dto.CodexExecutionEngineCPASidecar,
			},
		},
	}

	payload, err := relaycommon.ApplyParamOverrideWithRelayInfo([]byte(`{"stream":false}`), info)
	require.NoError(t, err)
	require.NoError(t, syncCPACodexChatStreamModeFromFinalPayload(info, payload))
	require.True(t, info.IsStream)
	require.True(t, info.ClientWantsStream)
}

func TestResetChatStreamModeForAttemptClearsPriorCPARetryState(t *testing.T) {
	clientStream := false
	request := &dto.GeneralOpenAIRequest{Stream: &clientStream}
	info := &relaycommon.RelayInfo{
		RelayMode:         relayconstant.RelayModeChatCompletions,
		IsStream:          true,
		ClientWantsStream: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: appconstant.ChannelTypeOpenAI,
		},
	}

	resetChatStreamModeForAttempt(nil, info, request)
	require.False(t, info.IsStream)
	require.False(t, info.ClientWantsStream)

	// A non-CPA retry does not run the CPA final-payload synchronizer, so the
	// per-attempt reset is what prevents stale state from the failed CPA attempt.
	require.NoError(t, syncCPACodexChatStreamModeFromFinalPayload(info, []byte(`{"stream":false}`)))
	require.False(t, info.IsStream)
	require.False(t, info.ClientWantsStream)
}
