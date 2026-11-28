package openaicompat

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestChatStreamToolCallsWithoutIndexesStayDistinct(t *testing.T) {
	state := NewChatToResponsesStreamState("resp_test", "model-test")
	chunk := &dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{
			Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
				ToolCalls: []dto.ToolCallResponse{
					{ID: "call_a", Function: dto.FunctionResponse{Name: "alpha", Arguments: `{"a":`}},
					{ID: "call_b", Function: dto.FunctionResponse{Name: "beta", Arguments: `{"b":`}},
				},
			},
		}},
	}

	events, err := ChatCompletionsStreamChunkToResponsesEvents(chunk, state)
	require.NoError(t, err)

	addedIDs := make([]string, 0, 2)
	for _, event := range events {
		if event.Type == responsesEventOutputItemAdded && event.Payload.Item != nil && event.Payload.Item.Type == responsesOutputTypeFunctionCall {
			addedIDs = append(addedIDs, event.Payload.Item.ID)
		}
	}
	require.Equal(t, []string{"call_a", "call_b"}, addedIDs)
	require.Len(t, state.toolsByIndex, 2)
}

func TestChatStreamToolCallKeepsPublishedSyntheticID(t *testing.T) {
	state := NewChatToResponsesStreamState("resp_test", "model-test")
	first := &dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{
			Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
				ToolCalls: []dto.ToolCallResponse{{Function: dto.FunctionResponse{Name: "alpha"}}},
			},
		}},
	}
	firstEvents, err := ChatCompletionsStreamChunkToResponsesEvents(first, state)
	require.NoError(t, err)

	var publishedID string
	for _, event := range firstEvents {
		if event.Type == responsesEventOutputItemAdded && event.Payload.Item != nil {
			publishedID = event.Payload.Item.ID
		}
	}
	require.NotEmpty(t, publishedID)

	second := &dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{
			Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
				ToolCalls: []dto.ToolCallResponse{{ID: "late_real_id", Function: dto.FunctionResponse{Arguments: `{}`}}},
			},
		}},
	}
	secondEvents, err := ChatCompletionsStreamChunkToResponsesEvents(second, state)
	require.NoError(t, err)

	for _, event := range secondEvents {
		if event.Type == responsesEventFunctionArgsDelta {
			require.Equal(t, publishedID, event.Payload.ItemID)
		}
	}
}
