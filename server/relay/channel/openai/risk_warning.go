package openai

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func riskVisibleWarningPrefix(warning string) string {
	warning = strings.TrimSpace(warning)
	if warning == "" {
		return ""
	}
	return warning + "\n\n"
}

func prependRiskVisibleWarningToText(text string, warning string) string {
	prefix := riskVisibleWarningPrefix(warning)
	if prefix == "" {
		return text
	}
	if text == "" {
		return strings.TrimSpace(warning)
	}
	return prefix + text
}

func prependRiskVisibleWarningToOpenAITextResponse(response *dto.OpenAITextResponse, warning string) {
	if response == nil || strings.TrimSpace(warning) == "" {
		return
	}
	for i := range response.Choices {
		message := &response.Choices[i].Message
		message.SetStringContent(prependRiskVisibleWarningToText(message.StringContent(), warning))
	}
}

func buildRiskVisibleWarningChatChunk(c *gin.Context, responseId string, createAt int64, model string, warning string) *dto.ChatCompletionsStreamResponse {
	if strings.TrimSpace(responseId) == "" {
		responseId = helper.GetResponseID(c)
	}
	warningText := riskVisibleWarningPrefix(warning)
	if warningText == "" {
		return nil
	}
	return &dto.ChatCompletionsStreamResponse{
		Id:      responseId,
		Object:  "chat.completion.chunk",
		Created: createAt,
		Model:   model,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Index: 0,
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					Role:    "assistant",
					Content: &warningText,
				},
			},
		},
	}
}

func sendRiskVisibleWarningCompletionStreamData(c *gin.Context, info *relaycommon.RelayInfo, data string) error {
	if info == nil || info.RelayMode != relayconstant.RelayModeCompletions {
		return nil
	}
	warning := service.ConsumeRiskVisibleWarning(c)
	if warning == "" {
		return nil
	}
	payload := map[string]any{
		"id":      helper.GetResponseID(c),
		"object":  "text_completion",
		"created": common.GetTimestamp(),
		"model":   common.GetStringIfEmpty(info.UpstreamModelName, info.OriginModelName),
		"choices": []any{
			map[string]any{
				"text":          riskVisibleWarningPrefix(warning),
				"index":         0,
				"logprobs":      nil,
				"finish_reason": nil,
			},
		},
	}
	var base map[string]any
	if err := common.UnmarshalJsonStr(data, &base); err == nil {
		for _, key := range []string{"id", "object", "created", "model"} {
			if value, ok := base[key]; ok && value != nil && fmt.Sprintf("%v", value) != "" {
				payload[key] = value
			}
		}
	}
	out, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	return helper.StringData(c, string(out))
}

func prependRiskVisibleWarningToCompletionResponseBody(responseBody []byte, warning string) ([]byte, error) {
	if strings.TrimSpace(warning) == "" {
		return responseBody, nil
	}
	var body map[string]any
	if err := common.Unmarshal(responseBody, &body); err != nil {
		return nil, err
	}
	choices, ok := body["choices"].([]any)
	if !ok || len(choices) == 0 {
		return responseBody, nil
	}
	modified := false
	for _, choice := range choices {
		choiceMap, ok := choice.(map[string]any)
		if !ok {
			continue
		}
		text, _ := choiceMap["text"].(string)
		choiceMap["text"] = prependRiskVisibleWarningToText(text, warning)
		modified = true
	}
	if !modified {
		return responseBody, nil
	}
	return common.Marshal(body)
}

func prependRiskVisibleWarningToResponsesBody(responseBody []byte, warning string) ([]byte, error) {
	if strings.TrimSpace(warning) == "" {
		return responseBody, nil
	}
	var body map[string]any
	if err := common.Unmarshal(responseBody, &body); err != nil {
		return nil, err
	}
	if prependRiskVisibleWarningToResponsesObject(body, warning) {
		return common.Marshal(body)
	}
	return responseBody, nil
}

func prependRiskVisibleWarningToResponsesObject(response map[string]any, warning string) bool {
	if response == nil || strings.TrimSpace(warning) == "" {
		return false
	}
	output, _ := response["output"].([]any)
	if prependRiskVisibleWarningToResponsesOutput(output, warning) {
		return true
	}
	message := map[string]any{
		"id":     "msg_beefapi_risk_warning",
		"type":   "message",
		"status": "completed",
		"role":   "assistant",
		"content": []any{
			map[string]any{
				"type":        "output_text",
				"text":        strings.TrimSpace(warning),
				"annotations": []any{},
			},
		},
	}
	response["output"] = append([]any{message}, output...)
	return true
}

func prependRiskVisibleWarningToResponsesOutput(output []any, warning string) bool {
	for _, item := range output {
		itemMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if prependRiskVisibleWarningToResponsesItem(itemMap, warning) {
			return true
		}
	}
	return false
}

func prependRiskVisibleWarningToResponsesItem(item map[string]any, warning string) bool {
	if item == nil {
		return false
	}
	content, ok := item["content"].([]any)
	if !ok || len(content) == 0 {
		return false
	}
	for _, part := range content {
		partMap, ok := part.(map[string]any)
		if !ok {
			continue
		}
		partType, _ := partMap["type"].(string)
		if partType != "" && partType != "output_text" && partType != "text" {
			continue
		}
		text, _ := partMap["text"].(string)
		partMap["text"] = prependRiskVisibleWarningToText(text, warning)
		return true
	}
	return false
}

func buildRiskVisibleWarningResponsesDelta(base dto.ResponsesStreamResponse, warning string) (dto.ResponsesStreamResponse, string, error) {
	payload := map[string]any{
		"type":  "response.output_text.delta",
		"delta": riskVisibleWarningPrefix(warning),
	}
	if base.ItemID != "" {
		payload["item_id"] = base.ItemID
	}
	if base.OutputIndex != nil {
		payload["output_index"] = *base.OutputIndex
	}
	if base.ContentIndex != nil {
		payload["content_index"] = *base.ContentIndex
	}
	data, err := common.Marshal(payload)
	if err != nil {
		return dto.ResponsesStreamResponse{}, "", err
	}
	var response dto.ResponsesStreamResponse
	if err := common.Unmarshal(data, &response); err != nil {
		return dto.ResponsesStreamResponse{}, "", err
	}
	return response, string(data), nil
}

func prependRiskVisibleWarningToResponsesStreamFinalEvent(data string, eventType string, warning string) (string, bool, error) {
	switch eventType {
	case "response.output_text.done", "response.content_part.done", dto.ResponsesOutputTypeItemDone, "response.completed":
	default:
		return data, false, nil
	}
	var event map[string]any
	if err := common.UnmarshalJsonStr(data, &event); err != nil {
		return "", false, err
	}
	modified := false
	switch eventType {
	case "response.output_text.done":
		if text, ok := event["text"].(string); ok {
			event["text"] = prependRiskVisibleWarningToText(text, warning)
			modified = true
		}
	case "response.content_part.done":
		part, _ := event["part"].(map[string]any)
		if part != nil {
			partType, _ := part["type"].(string)
			if partType == "" || partType == "output_text" || partType == "text" {
				text, _ := part["text"].(string)
				part["text"] = prependRiskVisibleWarningToText(text, warning)
				modified = true
			}
		}
	case dto.ResponsesOutputTypeItemDone:
		item, _ := event["item"].(map[string]any)
		modified = prependRiskVisibleWarningToResponsesItem(item, warning)
	case "response.completed":
		response, _ := event["response"].(map[string]any)
		modified = prependRiskVisibleWarningToResponsesObject(response, warning)
	}
	if !modified {
		return data, false, nil
	}
	out, err := common.Marshal(event)
	if err != nil {
		return "", false, err
	}
	return string(out), true, nil
}
