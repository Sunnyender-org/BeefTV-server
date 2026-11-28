// service/openaicompat/chat_to_responses_websearch_test.go
//
// Phase 2.6 web search injection: ChatCompletionsRequestToResponsesRequest
// 把 Chat Completions 的 web_search_options 翻译成 Responses API 的
// hosted web_search_preview tool。
//
// 跑: go test ./service/openaicompat/... -run TestWebSearch -v

package openaicompat

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

// minimal req helper — Responses converter 要求 model 非空。
// 注意：json.RawMessage 类型字面量 OK（项目规则只禁 marshal/unmarshal 调用，
// 类型定义可继续从 encoding/json 引）；下面 marshal/unmarshal 全走 common.*。
func newChatReq(model string) *dto.GeneralOpenAIRequest {
	return &dto.GeneralOpenAIRequest{
		Model: model,
		Messages: []dto.Message{
			{Role: "user", Content: json.RawMessage(`"hello"`)},
		},
	}
}

// 找 tools[] 里第一个 type==web_search_preview 的 entry，找不到返 nil。
func findWebSearchTool(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	if len(raw) == 0 {
		return nil
	}
	var tools []map[string]any
	if err := common.Unmarshal(raw, &tools); err != nil {
		t.Fatalf("tools is not []map: %v (raw=%s)", err, string(raw))
	}
	for _, tool := range tools {
		if tt, _ := tool["type"].(string); tt == dto.BuildInToolWebSearchPreview {
			return tool
		}
	}
	return nil
}

// 基础注入：web_search_options 非空 → tools 里出现 web_search_preview。
func TestWebSearchOptions_InjectsHostedTool(t *testing.T) {
	req := newChatReq("gpt-5.5")
	req.WebSearchOptions = &dto.WebSearchOptions{
		SearchContextSize: "medium",
	}

	out, err := ChatCompletionsRequestToResponsesRequest(req)
	if err != nil {
		t.Fatalf("convert failed: %v", err)
	}

	tool := findWebSearchTool(t, out.Tools)
	if tool == nil {
		t.Fatalf("expected web_search_preview tool injected, got tools=%s", string(out.Tools))
	}
	if size, _ := tool["search_context_size"].(string); size != "medium" {
		t.Errorf("expected search_context_size=medium, got %v", tool["search_context_size"])
	}
}

// user_location 透传 (Codex / Claude Code 同协议)。
func TestWebSearchOptions_PassesUserLocation(t *testing.T) {
	req := newChatReq("gpt-5.5")
	req.WebSearchOptions = &dto.WebSearchOptions{
		SearchContextSize: "high",
		UserLocation:      json.RawMessage(`{"type":"approximate","approximate":{"country":"CN","city":"Beijing","timezone":"Asia/Shanghai"}}`),
	}

	out, err := ChatCompletionsRequestToResponsesRequest(req)
	if err != nil {
		t.Fatalf("convert failed: %v", err)
	}

	tool := findWebSearchTool(t, out.Tools)
	if tool == nil {
		t.Fatalf("expected web_search_preview tool, got nil")
	}
	loc, ok := tool["user_location"].(map[string]any)
	if !ok {
		t.Fatalf("expected user_location object, got %T (%v)", tool["user_location"], tool["user_location"])
	}
	approx, ok := loc["approximate"].(map[string]any)
	if !ok {
		t.Fatalf("expected user_location.approximate object, got %T", loc["approximate"])
	}
	if country, _ := approx["country"].(string); country != "CN" {
		t.Errorf("expected country=CN, got %v", approx["country"])
	}
	if city, _ := approx["city"].(string); city != "Beijing" {
		t.Errorf("expected city=Beijing, got %v", approx["city"])
	}
}

// 没 web_search_options → 不注入 (现状测试)。
func TestWebSearchOptions_NoInjectWhenNil(t *testing.T) {
	req := newChatReq("gpt-5.5")
	// 不设 WebSearchOptions

	out, err := ChatCompletionsRequestToResponsesRequest(req)
	if err != nil {
		t.Fatalf("convert failed: %v", err)
	}
	if findWebSearchTool(t, out.Tools) != nil {
		t.Errorf("expected no web_search_preview tool, got tools=%s", string(out.Tools))
	}
}

// caller 已经在 tools 里自己塞了 web_search_preview → 不双重注入。
func TestWebSearchOptions_NoDoubleInjectWhenCallerHasTool(t *testing.T) {
	req := newChatReq("gpt-5.5")
	req.WebSearchOptions = &dto.WebSearchOptions{
		SearchContextSize: "low",
	}
	req.Tools = []dto.ToolCallRequest{
		{Type: dto.BuildInToolWebSearchPreview},
	}

	out, err := ChatCompletionsRequestToResponsesRequest(req)
	if err != nil {
		t.Fatalf("convert failed: %v", err)
	}

	var tools []map[string]any
	if err := common.Unmarshal(out.Tools, &tools); err != nil {
		t.Fatalf("tools not []map: %v", err)
	}
	count := 0
	for _, tool := range tools {
		if tt, _ := tool["type"].(string); tt == dto.BuildInToolWebSearchPreview {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected exactly 1 web_search_preview tool, got %d (tools=%s)", count, string(out.Tools))
	}
}

// 与 function tools 共存：web_search_preview + function 两条都在。
func TestWebSearchOptions_CoexistsWithFunctionTools(t *testing.T) {
	req := newChatReq("gpt-5.5")
	req.WebSearchOptions = &dto.WebSearchOptions{
		SearchContextSize: "medium",
	}
	req.Tools = []dto.ToolCallRequest{
		{
			Type: "function",
			Function: dto.FunctionRequest{
				Name:        "generate_image",
				Description: "Generate an image",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"}}}`),
			},
		},
	}

	out, err := ChatCompletionsRequestToResponsesRequest(req)
	if err != nil {
		t.Fatalf("convert failed: %v", err)
	}

	var tools []map[string]any
	if err := common.Unmarshal(out.Tools, &tools); err != nil {
		t.Fatalf("tools not []map: %v", err)
	}
	if len(tools) != 2 {
		t.Errorf("expected 2 tools (function + web_search_preview), got %d (%s)", len(tools), string(out.Tools))
	}
	if findWebSearchTool(t, out.Tools) == nil {
		t.Errorf("expected web_search_preview present")
	}
}

// SearchContextSize 空字符串 → 不带该字段 (留给上游 default)。
func TestWebSearchOptions_EmptyContextSizeOmitted(t *testing.T) {
	req := newChatReq("gpt-5.5")
	req.WebSearchOptions = &dto.WebSearchOptions{
		SearchContextSize: "",
	}

	out, err := ChatCompletionsRequestToResponsesRequest(req)
	if err != nil {
		t.Fatalf("convert failed: %v", err)
	}
	tool := findWebSearchTool(t, out.Tools)
	if tool == nil {
		t.Fatalf("expected web_search_preview tool injected")
	}
	if _, has := tool["search_context_size"]; has {
		t.Errorf("expected search_context_size omitted when empty, got %v", tool["search_context_size"])
	}
}
