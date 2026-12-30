package openaicompat

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

func ResponsesResponseToChatCompletionsResponse(resp *dto.OpenAIResponsesResponse, id string) (*dto.OpenAITextResponse, *dto.Usage, error) {
	if resp == nil {
		return nil, nil, errors.New("response is nil")
	}

	text := ExtractOutputTextFromResponses(resp)

	usage := &dto.Usage{}
	if resp.Usage != nil {
		if resp.Usage.InputTokens != 0 {
			usage.PromptTokens = resp.Usage.InputTokens
			usage.InputTokens = resp.Usage.InputTokens
		}
		if resp.Usage.OutputTokens != 0 {
			usage.CompletionTokens = resp.Usage.OutputTokens
			usage.OutputTokens = resp.Usage.OutputTokens
		}
		if resp.Usage.TotalTokens != 0 {
			usage.TotalTokens = resp.Usage.TotalTokens
		} else {
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		}
		if resp.Usage.InputTokensDetails != nil {
			usage.PromptTokensDetails.CachedTokens = resp.Usage.InputTokensDetails.CachedTokens
			usage.PromptTokensDetails.CachedCreationTokens = resp.Usage.InputTokensDetails.GetCacheCreationTokens()
			usage.PromptTokensDetails.ImageTokens = resp.Usage.InputTokensDetails.ImageTokens
			usage.PromptTokensDetails.AudioTokens = resp.Usage.InputTokensDetails.AudioTokens
		}
		if resp.Usage.CompletionTokenDetails.ReasoningTokens != 0 {
			usage.CompletionTokenDetails.ReasoningTokens = resp.Usage.CompletionTokenDetails.ReasoningTokens
		}
	}

	created := resp.CreatedAt

	type accumulatedToolCall struct {
		id        string
		name      string
		arguments string
	}
	toolCallOrder := make([]string, 0)
	toolCallsByID := make(map[string]*accumulatedToolCall)
	for _, out := range resp.Output {
		if out.Type != "function_call" {
			continue
		}
		callID := strings.TrimSpace(out.CallId)
		if callID == "" {
			callID = strings.TrimSpace(out.ID)
		}
		if callID == "" {
			continue
		}
		call := toolCallsByID[callID]
		if call == nil {
			call = &accumulatedToolCall{id: callID}
			toolCallsByID[callID] = call
			toolCallOrder = append(toolCallOrder, callID)
		}
		if call.name == "" {
			call.name = strings.TrimSpace(out.Name)
		}
		if out.Arguments != "" {
			if call.arguments != "" && strings.HasPrefix(out.Arguments, call.arguments) {
				call.arguments = out.Arguments
			} else {
				call.arguments += out.Arguments
			}
		}
	}

	toolCalls := make([]dto.ToolCallResponse, 0, len(toolCallOrder))
	for _, callID := range toolCallOrder {
		call := toolCallsByID[callID]
		if call.name == "" {
			return nil, nil, errors.New("responses function_call has empty name")
		}
		var arguments any
		if err := common.Unmarshal([]byte(call.arguments), &arguments); err != nil {
			return nil, nil, errors.New("responses function_call has invalid JSON arguments")
		}
		toolCalls = append(toolCalls, dto.ToolCallResponse{
			ID:   call.id,
			Type: "function",
			Function: dto.FunctionResponse{
				Name:      call.name,
				Arguments: call.arguments,
			},
		})
	}

	finishReason := "stop"
	if len(toolCalls) > 0 {
		finishReason = "tool_calls"
	}

	msg := dto.Message{
		Role:    "assistant",
		Content: text,
	}
	if len(toolCalls) > 0 {
		msg.SetToolCalls(toolCalls)
	}

	out := &dto.OpenAITextResponse{
		Id:      id,
		Object:  "chat.completion",
		Created: created,
		Model:   resp.Model,
		Choices: []dto.OpenAITextResponseChoice{
			{
				Index:        0,
				Message:      msg,
				FinishReason: finishReason,
			},
		},
		Usage: *usage,
	}

	return out, usage, nil
}

func ExtractOutputTextFromResponses(resp *dto.OpenAIResponsesResponse) string {
	if resp == nil || len(resp.Output) == 0 {
		return ""
	}

	var sb strings.Builder

	// Prefer assistant message outputs.
	for _, out := range resp.Output {
		if out.Type != "message" {
			continue
		}
		if out.Role != "" && out.Role != "assistant" {
			continue
		}
		for _, c := range out.Content {
			if c.Type == "output_text" && c.Text != "" {
				sb.WriteString(c.Text)
			}
		}
	}
	if sb.Len() > 0 {
		return sb.String()
	}
	for _, out := range resp.Output {
		for _, c := range out.Content {
			if c.Text != "" {
				sb.WriteString(c.Text)
			}
		}
	}
	return sb.String()
}
