package claude

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

func TestStreamResponseClaude2OpenAIAssignsDenseParallelToolIndexes(t *testing.T) {
	info := &ClaudeResponseInfo{}
	first := &dto.ClaudeResponse{
		Type:  "content_block_start",
		Index: common.GetPointer(0),
		ContentBlock: &dto.ClaudeMediaMessage{
			Type: "tool_use",
			Id:   "tool_1",
			Name: "alpha",
		},
	}
	second := &dto.ClaudeResponse{
		Type:  "content_block_start",
		Index: common.GetPointer(1),
		ContentBlock: &dto.ClaudeMediaMessage{
			Type: "tool_use",
			Id:   "tool_2",
			Name: "beta",
		},
	}
	firstDelta := StreamResponseClaude2OpenAI(first, info)
	secondDelta := StreamResponseClaude2OpenAI(second, info)
	if got := *firstDelta.Choices[0].Delta.ToolCalls[0].Index; got != 0 {
		t.Fatalf("first tool index=%d", got)
	}
	if got := *secondDelta.Choices[0].Delta.ToolCalls[0].Index; got != 1 {
		t.Fatalf("second tool index=%d", got)
	}

	arguments := `{"value":2}`
	delta := StreamResponseClaude2OpenAI(&dto.ClaudeResponse{
		Type:  "content_block_delta",
		Index: common.GetPointer(1),
		Delta: &dto.ClaudeMediaMessage{
			Type:        "input_json_delta",
			PartialJson: &arguments,
		},
	}, info)
	if got := *delta.Choices[0].Delta.ToolCalls[0].Index; got != 1 {
		t.Fatalf("second tool delta index=%d", got)
	}
}

func TestStreamResponseClaude2OpenAIFirstToolIndexIgnoresLeadingContent(t *testing.T) {
	info := &ClaudeResponseInfo{}
	text := "working"
	StreamResponseClaude2OpenAI(&dto.ClaudeResponse{
		Type:  "content_block_start",
		Index: common.GetPointer(0),
		ContentBlock: &dto.ClaudeMediaMessage{
			Type: "text",
			Text: &text,
		},
	}, info)
	tool := StreamResponseClaude2OpenAI(&dto.ClaudeResponse{
		Type:  "content_block_start",
		Index: common.GetPointer(2),
		ContentBlock: &dto.ClaudeMediaMessage{
			Type: "tool_use",
			Id:   "tool_after_text",
			Name: "lookup",
		},
	}, info)
	if got := *tool.Choices[0].Delta.ToolCalls[0].Index; got != 0 {
		t.Fatalf("first tool index after leading content=%d", got)
	}
}
