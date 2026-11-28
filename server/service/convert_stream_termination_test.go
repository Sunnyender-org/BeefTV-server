package service

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestBuildClaudeStreamTerminationClosesOpenTextBlock(t *testing.T) {
	info := &relaycommon.RelayInfo{
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{
			LastMessagesType: relaycommon.LastMessageTypeText,
			Index:            2,
		},
	}
	usage := &dto.Usage{
		PromptTokens:     11,
		CompletionTokens: 7,
	}

	responses := BuildClaudeStreamTermination(info, usage, "")
	require.Len(t, responses, 3)
	require.Equal(t, "content_block_stop", responses[0].Type)
	require.NotNil(t, responses[0].Index)
	require.Equal(t, 2, *responses[0].Index)
	require.Equal(t, "message_delta", responses[1].Type)
	require.NotNil(t, responses[1].Delta)
	require.NotNil(t, responses[1].Delta.StopReason)
	require.Equal(t, "end_turn", *responses[1].Delta.StopReason)
	require.NotNil(t, responses[1].Usage)
	require.Equal(t, 11, responses[1].Usage.InputTokens)
	require.Equal(t, 7, responses[1].Usage.OutputTokens)
	require.Equal(t, "message_stop", responses[2].Type)
	require.True(t, info.ClaudeConvertInfo.Done)
	require.Equal(t, relaycommon.LastMessageTypeNone, info.ClaudeConvertInfo.LastMessagesType)
}

func TestBuildClaudeStreamTerminationClosesAllOpenToolBlocks(t *testing.T) {
	info := &relaycommon.RelayInfo{
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{
			FinishReason:           "tool_calls",
			LastMessagesType:       relaycommon.LastMessageTypeTools,
			ToolCallBaseIndex:      3,
			ToolCallMaxIndexOffset: 2,
		},
	}

	responses := BuildClaudeStreamTermination(info, nil, "")
	require.Len(t, responses, 5)
	require.Equal(t, "content_block_stop", responses[0].Type)
	require.Equal(t, 3, *responses[0].Index)
	require.Equal(t, "content_block_stop", responses[1].Type)
	require.Equal(t, 4, *responses[1].Index)
	require.Equal(t, "content_block_stop", responses[2].Type)
	require.Equal(t, 5, *responses[2].Index)
	require.Equal(t, "message_delta", responses[3].Type)
	require.NotNil(t, responses[3].Delta)
	require.NotNil(t, responses[3].Delta.StopReason)
	require.Equal(t, "tool_use", *responses[3].Delta.StopReason)
	require.Equal(t, "message_stop", responses[4].Type)
	require.True(t, info.ClaudeConvertInfo.Done)
	require.Zero(t, info.ClaudeConvertInfo.ToolCallBaseIndex)
	require.Zero(t, info.ClaudeConvertInfo.ToolCallMaxIndexOffset)
}
