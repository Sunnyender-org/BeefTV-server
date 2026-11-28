package helper

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

type analyticsTerminalUsage struct {
	CompletionTokens     int64 `json:"completion_tokens"`
	OutputTokens         int64 `json:"output_tokens"`
	CandidatesTokenCount int64 `json:"candidatesTokenCount"`
}

type analyticsTerminalOutput struct {
	Type    string `json:"type"`
	Content any    `json:"content"`
	Result  string `json:"result"`
}

// ObserveAnalyticsTerminal observes protocol termination and non-empty output.
// It persists neither response text nor usage values. HTTP 200, [DONE], EOF and
// input usage alone cannot prove a completed model operation. Unknown protocol
// shapes deliberately stay unverified instead of guessing success.
func ObserveAnalyticsTerminal(c *gin.Context, data string) {
	if c == nil || data == "" || data == "[DONE]" {
		return
	}
	var frame struct {
		Type          string                  `json:"type"`
		Error         any                     `json:"error"`
		Status        string                  `json:"status"`
		Usage         *analyticsTerminalUsage `json:"usage"`
		UsageMetadata *analyticsTerminalUsage `json:"usageMetadata"`
		Content       any                     `json:"content"`
		Response      *struct {
			Status string                    `json:"status"`
			Output []analyticsTerminalOutput `json:"output"`
			Usage  *analyticsTerminalUsage   `json:"usage"`
		} `json:"response"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Text         string `json:"text"`
			Delta        struct {
				Content any `json:"content"`
			} `json:"delta"`
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Delta      any                       `json:"delta"`
		StopReason string                    `json:"stop_reason"`
		Output     []analyticsTerminalOutput `json:"output"`
		Candidates []struct {
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Text         string `json:"text"`
					FunctionCall any    `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if common.UnmarshalJsonStr(data, &frame) != nil {
		return
	}
	if frame.Error != nil || frame.Type == "error" || frame.Type == "response.failed" || frame.Type == "response.incomplete" || frame.Status == "failed" || frame.Status == "incomplete" {
		c.Set("analytics_terminal_rejected", true)
		return
	}
	observeUsage := func(usage *analyticsTerminalUsage) {
		if usage != nil && (usage.CompletionTokens > 0 || usage.OutputTokens > 0 || usage.CandidatesTokenCount > 0) {
			c.Set("analytics_output_observed", true)
		}
	}
	observeOutput := func(output []analyticsTerminalOutput) {
		for _, item := range output {
			if item.Type == "function_call" || item.Type == "custom_tool_call" {
				c.Set("analytics_terminal_rejected", true)
			}
			if analyticsHasText(item.Content) || (item.Type == "image_generation_call" && item.Result != "") {
				c.Set("analytics_output_observed", true)
			}
		}
	}
	observeUsage(frame.Usage)
	observeUsage(frame.UsageMetadata)
	observeOutput(frame.Output)
	if frame.Response != nil {
		observeUsage(frame.Response.Usage)
		observeOutput(frame.Response.Output)
		if frame.Response.Status == "failed" || frame.Response.Status == "incomplete" {
			c.Set("analytics_terminal_rejected", true)
		}
	}
	if frame.Status == "completed" || (frame.Type == "response.completed" && frame.Response != nil && frame.Response.Status == "completed") {
		c.Set("analytics_terminal_success", true)
	}
	observeReason := func(reason string) {
		switch strings.TrimSpace(reason) {
		case "stop", "end_turn", "stop_sequence", "STOP":
			c.Set("analytics_terminal_success", true)
		case "":
		default:
			c.Set("analytics_terminal_rejected", true)
		}
	}
	for _, choice := range frame.Choices {
		observeReason(choice.FinishReason)
		if choice.Text != "" || analyticsHasText(choice.Delta.Content) || analyticsHasText(choice.Message.Content) {
			c.Set("analytics_output_observed", true)
		}
	}
	for _, candidate := range frame.Candidates {
		observeReason(candidate.FinishReason)
		for _, part := range candidate.Content.Parts {
			if part.FunctionCall != nil {
				c.Set("analytics_terminal_rejected", true)
			}
			if part.Text != "" {
				c.Set("analytics_output_observed", true)
			}
		}
	}
	if delta, ok := frame.Delta.(map[string]any); ok {
		reason, _ := delta["stop_reason"].(string)
		observeReason(reason)
		if analyticsHasText(delta["text"]) {
			c.Set("analytics_output_observed", true)
		}
	}
	if frame.Type == "response.output_text.delta" && analyticsHasText(frame.Delta) {
		c.Set("analytics_output_observed", true)
	}
	if analyticsHasText(frame.Content) {
		c.Set("analytics_output_observed", true)
	}
	observeReason(frame.StopReason)
}

func analyticsHasText(value any) bool {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed) != ""
	case []any:
		for _, item := range typed {
			if analyticsHasText(item) {
				return true
			}
		}
	case map[string]any:
		return analyticsHasText(typed["text"])
	}
	return false
}
