package common

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

func TestSanitizeOpenAIResponsesPayloadFillsMissingMessageContent(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5",
		"input":[
			{"type":"message","role":"user"},
			{"type":"message","role":"assistant","content":null},
			{"role":"user"},
			{"type":"function_call_output","call_id":"call_123","output":"ok"}
		]
	}`)

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	if !gjson.GetBytes(output, "input.0.content").Exists() {
		t.Fatalf("first message content missing after sanitize: %s", string(output))
	}
	if got := gjson.GetBytes(output, "input.0.content").String(); got != "" {
		t.Fatalf("first message content = %q, want empty string; payload=%s", got, string(output))
	}
	if !gjson.GetBytes(output, "input.1.content").Exists() {
		t.Fatalf("second message content missing after sanitize: %s", string(output))
	}
	if got := gjson.GetBytes(output, "input.1.content").String(); got != "" {
		t.Fatalf("second message content = %q, want empty string; payload=%s", got, string(output))
	}
	if !gjson.GetBytes(output, "input.2.content").Exists() {
		t.Fatalf("untyped EasyInputMessage content missing after sanitize: %s", string(output))
	}
	if got := gjson.GetBytes(output, "input.3.type").String(); got != "function_call_output" {
		t.Fatalf("non-message item changed unexpectedly: %s", string(output))
	}
}

func TestSanitizeOpenAIResponsesPayloadPreservesResponsesLiteAdditionalTools(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5.6-sol",
		"input":[
			{"type":"additional_tools","role":"developer","tools":[{"type":"function","name":"shell"}]},
			{"type":"message","role":"developer","content":[{"type":"input_text","text":"instructions"}]}
		]
	}`)

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	if gjson.GetBytes(output, "input.0.content").Exists() {
		t.Fatalf("Responses Lite additional_tools gained forbidden content: %s", string(output))
	}
	if got := gjson.GetBytes(output, "input.0.tools.0.name").String(); got != "shell" {
		t.Fatalf("Responses Lite additional_tools lost tools, got %q; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.1.content.0.text").String(); got != "instructions" {
		t.Fatalf("Responses Lite developer message changed, got %q; payload=%s", got, string(output))
	}
}

func TestSanitizeOpenAIResponsesPayloadCollapsesEmptyMessageContentArray(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5",
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"   "} ]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}
		]
	}`)

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	if got := gjson.GetBytes(output, "input.0.content").String(); got != "" {
		t.Fatalf("first message content = %q, want empty string; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.1.content.0.text").String(); got != "hello" {
		t.Fatalf("valid content item should stay intact, got %q; payload=%s", got, string(output))
	}
}

func TestSanitizeOpenAIResponsesPayloadKeepsValidResponsesInput(t *testing.T) {
	inputMap := map[string]any{
		"model": "gpt-5",
		"input": []any{
			map[string]any{
				"type":    "message",
				"role":    "user",
				"content": "hi",
			},
		},
	}
	input, err := common.Marshal(inputMap)
	if err != nil {
		t.Fatalf("Marshal input failed: %v", err)
	}

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	if got := gjson.GetBytes(output, "input.0.content").String(); got != "hi" {
		t.Fatalf("content = %q, want hi; payload=%s", got, string(output))
	}
}

func TestSanitizeOpenAIResponsesPayloadStripsCompactionOutputOnlyFields(t *testing.T) {
	input := []byte(`{"model":"gpt-5.4","input":[{"id":"cmp_123","type":"compaction","encrypted_content":"opaque","content":[],"created_by":"server","quality":"full","role":"assistant","size":123,"status":"completed"}]}`)
	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}
	want := `{"model":"gpt-5.4","input":[{"id":"cmp_123","type":"compaction","encrypted_content":"opaque"}]}`
	assertJSONEqual(t, want, string(output))
}

func TestSanitizeOpenAIResponsesPayloadDropsOrphanedImageGenerationCalls(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5.6-sol",
		"input":[
			{"type":"image_generation_call","status":"completed"},
			{"type":"image_generation_call","id":"   ","result":"  ","status":"completed"},
			{"type":"image_generation_call","id":null,"result":false,"status":"completed"},
			{"type":"image_generation_call","id":0,"result":{},"status":"completed"},
			{"type":"image_generation_call","id":[],"result":[],"status":"completed"},
			{"type":"image_generation_call","id":"ig_upstream","status":"completed","role":"assistant","content":null},
			{"type":"image_generation_call","result":"AA==","output_format":"png","status":"completed","role":"assistant","content":[]},
			{"type":"image_generation_call","id":"ig_with_bad_result","result":false,"status":"completed"},
			{"type":"image_generation_call","id":0,"result":"AQ==","output_format":"png","status":"completed"},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"continue"}]}
		]
	}`)

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	if got := gjson.GetBytes(output, "input.#").Int(); got != 5 {
		t.Fatalf("sanitized input length = %d, want 5; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.0.id").String(); got != "ig_upstream" {
		t.Fatalf("id-backed image item id = %q, want ig_upstream; payload=%s", got, string(output))
	}
	if gjson.GetBytes(output, "input.0.role").Exists() || gjson.GetBytes(output, "input.0.content").Exists() {
		t.Fatalf("image generation history item retained message-only fields; payload=%s", string(output))
	}
	if got := gjson.GetBytes(output, "input.1.result").String(); got != "AA==" {
		t.Fatalf("inline image item result = %q, want AA==; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.1.output_format").String(); got != "png" {
		t.Fatalf("inline image item output_format = %q, want png; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.2.id").String(); got != "ig_with_bad_result" {
		t.Fatalf("id-backed image item with invalid result changed, got %q; payload=%s", got, string(output))
	}
	if gjson.GetBytes(output, "input.2.result").Exists() {
		t.Fatalf("invalid non-string result should be removed; payload=%s", string(output))
	}
	if gjson.GetBytes(output, "input.3.id").Exists() {
		t.Fatalf("invalid non-string id should be removed; payload=%s", string(output))
	}
	if got := gjson.GetBytes(output, "input.3.result").String(); got != "AQ==" {
		t.Fatalf("inline result paired with invalid id changed, got %q; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.4.content.0.text").String(); got != "continue" {
		t.Fatalf("following user message changed, got %q; payload=%s", got, string(output))
	}
}

func TestSanitizeOpenAIResponsesPayloadStringifiesFunctionCallArguments(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5",
		"input":[
			{"type":"function_call","call_id":"call_123","name":"lookup","arguments":{"query":"beefapi","limit":0}}
		]
	}`)

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	arguments := gjson.GetBytes(output, "input.0.arguments")
	if arguments.Type != gjson.String {
		t.Fatalf("arguments should be a string after sanitize, got %s; payload=%s", arguments.Type.String(), string(output))
	}
	argsJSON := arguments.String()
	if !gjson.Valid(argsJSON) {
		t.Fatalf("arguments string should contain valid JSON, got %q; payload=%s", argsJSON, string(output))
	}
	if got := gjson.Get(argsJSON, "query").String(); got != "beefapi" {
		t.Fatalf("arguments.query = %q, want beefapi; arguments=%s", got, argsJSON)
	}
	if got := gjson.Get(argsJSON, "limit").Int(); got != 0 {
		t.Fatalf("arguments.limit = %d, want 0; arguments=%s", got, argsJSON)
	}
}

func TestSanitizeOpenAIResponsesPayloadStringifiesToolCallArguments(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5",
		"input":[
			{"type":"mcp_call","id":"mcp_1","server_label":"demo","name":"lookup","arguments":{"payload":"ok"}},
			{"type":"mcp_approval_request","id":"approval_1","server_label":"demo","name":"lookup","arguments":{"server":"demo","tool":"lookup"}},
			{"type":"mcp_tool_call","id":"legacy_mcp_1","server_label":"demo","name":"lookup","arguments":{"query":"weather"}}
		]
	}`)

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	for i, path := range []string{"input.0.arguments", "input.1.arguments", "input.2.arguments"} {
		arguments := gjson.GetBytes(output, path)
		if arguments.Type != gjson.String {
			t.Fatalf("arguments %d should be a string after sanitize, got %s; payload=%s", i, arguments.Type.String(), string(output))
		}
		if !gjson.Valid(arguments.String()) {
			t.Fatalf("arguments %d should contain valid JSON, got %q; payload=%s", i, arguments.String(), string(output))
		}
	}
	if got := gjson.Get(gjson.GetBytes(output, "input.0.arguments").String(), "payload").String(); got != "ok" {
		t.Fatalf("mcp call payload = %q, want ok; payload=%s", got, string(output))
	}
	if got := gjson.Get(gjson.GetBytes(output, "input.1.arguments").String(), "server").String(); got != "demo" {
		t.Fatalf("mcp approval server = %q, want demo; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.2.type").String(); got != "mcp_call" {
		t.Fatalf("legacy mcp_tool_call type = %q, want mcp_call; payload=%s", got, string(output))
	}
	if got := gjson.Get(gjson.GetBytes(output, "input.2.arguments").String(), "query").String(); got != "weather" {
		t.Fatalf("legacy mcp query = %q, want weather; payload=%s", got, string(output))
	}
}

func TestSanitizeOpenAIResponsesPayloadMovesCustomToolCallArgumentsToInput(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5",
		"input":[
			{"type":"custom_tool_call","call_id":"call_custom","name":"apply_patch","arguments":{"cmd":"patch"}},
			{"type":"custom_tool_call","call_id":"call_custom_text","name":"shell","arguments":"ls -la"},
			{"type":"custom_tool_call","call_id":"call_custom_input","name":"shell","input":"pwd","arguments":"ignored"}
		]
	}`)

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	for _, path := range []string{"input.0.arguments", "input.1.arguments", "input.2.arguments"} {
		if gjson.GetBytes(output, path).Exists() {
			t.Fatalf("%s should be removed for custom_tool_call; payload=%s", path, string(output))
		}
	}
	if got := gjson.Get(gjson.GetBytes(output, "input.0.input").String(), "cmd").String(); got != "patch" {
		t.Fatalf("custom object arguments should move to input JSON, got %q; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.1.input").String(); got != "ls -la" {
		t.Fatalf("custom string arguments should move to input, got %q; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.2.input").String(); got != "pwd" {
		t.Fatalf("existing custom input should be preserved, got %q; payload=%s", got, string(output))
	}
}

func TestSanitizeOpenAIResponsesPayloadDropsUnsupportedArguments(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5",
		"input":[
			{"type":"message","role":"user","content":"hi","arguments":"bad"},
			{"type":"function_call_output","call_id":"call_123","output":"ok","arguments":"bad"},
			{"type":"custom_tool_call_output","call_id":"call_custom","output":"ok","arguments":"bad"}
		]
	}`)

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	for _, path := range []string{"input.0.arguments", "input.1.arguments", "input.2.arguments"} {
		if gjson.GetBytes(output, path).Exists() {
			t.Fatalf("%s should be removed from item type that does not support arguments; payload=%s", path, string(output))
		}
	}
}

func TestSanitizeOpenAIResponsesPayloadFillsEmptyFunctionCallArguments(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5",
		"input":[
			{"type":"function_call","call_id":"call_missing","name":"missing"},
			{"type":"function_call","call_id":"call_empty","name":"empty","arguments":"   "}
		]
	}`)

	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}

	if got := gjson.GetBytes(output, "input.0.arguments").String(); got != "{}" {
		t.Fatalf("missing arguments = %q, want {}; payload=%s", got, string(output))
	}
	if got := gjson.GetBytes(output, "input.1.arguments").String(); got != "{}" {
		t.Fatalf("empty arguments = %q, want {}; payload=%s", got, string(output))
	}
}

func TestSanitizeOpenAIResponsesPayloadReturnsOriginalWhenAlreadyValid(t *testing.T) {
	input := []byte(`{"model":"gpt-5.6-sol","input":[{"type":"message","role":"user","content":"hello"}]}`)
	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}
	if !sameByteSlice(input, output) {
		t.Fatalf("valid payload was re-marshaled: %s", output)
	}
}

func TestSanitizeOpenAIResponsesPayloadKeepsValidImageCallAndDropsInvalidSiblingField(t *testing.T) {
	input := []byte(`{"model":"gpt-5.6-sol","input":[{"type":"image_generation_call","id":"img_1","result":""}]}`)
	output, err := SanitizeOpenAIResponsesPayload(input)
	if err != nil {
		t.Fatalf("SanitizeOpenAIResponsesPayload returned error: %v", err)
	}
	if sameByteSlice(input, output) {
		t.Fatal("partially invalid image generation call incorrectly returned original payload")
	}
	var payload map[string]any
	if err := common.Unmarshal(output, &payload); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	items, ok := payload["input"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("input = %#v, want one retained item", payload["input"])
	}
	item, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("item = %#v", items[0])
	}
	if item["id"] != "img_1" {
		t.Fatalf("id = %#v", item["id"])
	}
	if _, exists := item["result"]; exists {
		t.Fatalf("empty result was not removed: %#v", item)
	}
}

func sameByteSlice(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return &a[0] == &b[0]
}
