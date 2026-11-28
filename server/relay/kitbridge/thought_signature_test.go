package kitbridge

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	kt "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const fixtureSignature = "U1lOVEhFVElDX1NJR05BVFVSRQ=="

func signatureJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := common.Marshal(v)
	require.NoError(t, err)
	return b
}

func gemSignedCall(id, value, signature string) map[string]any {
	part := map[string]any{"functionCall": map[string]any{"id": id, "name": "lookup", "args": map[string]any{"value": value}}}
	if signature != "" {
		part["thoughtSignature"] = signature
	}
	return part
}

func chatSignedCall(id, value, signature string, index int) map[string]any {
	call := map[string]any{"id": id, "type": "function", "index": index, "function": map[string]any{"name": "lookup", "arguments": fmt.Sprintf(`{"value":%q}`, value)}}
	if signature != "" {
		call["extra_content"] = map[string]any{"google": map[string]any{"thought_signature": signature}}
	}
	return call
}

func TestThoughtSignatureRequestsPreserveToolOccurrences(t *testing.T) {
	for _, from := range []types.RelayFormat{types.RelayFormatGemini, types.RelayFormatOpenAI} {
		t.Run(string(from), func(t *testing.T) {
			to := types.RelayFormat(types.RelayFormatGemini)
			raw := signatureJSON(t, map[string]any{"model": "gemini-3.8-flash", "messages": []any{
				map[string]any{"role": "assistant", "tool_calls": []any{chatSignedCall("call_a", "A", fixtureSignature, 0), chatSignedCall("call_b", "B", "SECOND_SIGNATURE", 1)}},
				map[string]any{"role": "tool", "tool_call_id": "call_a", "content": "RESULT_A"},
				map[string]any{"role": "tool", "tool_call_id": "call_b", "content": "RESULT_B"},
				map[string]any{"role": "assistant", "tool_calls": []any{chatSignedCall("call_a", "NEXT", "NEXT_SIGNATURE", 0)}},
			}, "max_tokens": 512})
			if from == types.RelayFormatGemini {
				to = types.RelayFormatOpenAI
				raw = signatureJSON(t, map[string]any{"contents": []any{
					map[string]any{"role": "model", "parts": []any{gemSignedCall("call_a", "A", fixtureSignature), gemSignedCall("call_b", "B", "SECOND_SIGNATURE")}},
					map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"id": "call_a", "name": "lookup", "response": map[string]any{"result": "RESULT_A"}}}, map[string]any{"functionResponse": map[string]any{"id": "call_b", "name": "lookup", "response": map[string]any{"result": "RESULT_B"}}}}},
					map[string]any{"role": "model", "parts": []any{gemSignedCall("call_a", "NEXT", "NEXT_SIGNATURE")}},
				}, "generationConfig": map[string]any{"maxOutputTokens": 512}})
			}
			c, info := testContext(from)
			input := hostRequest(kt.RelayFormat(from))
			require.NoError(t, common.Unmarshal(raw, input))
			out, err := ConvertRequest(c, info, to, input)
			require.NoError(t, err)
			calls, err := signatureCalls(signatureJSON(t, out), to, true, false)
			require.NoError(t, err)
			require.Len(t, calls, 3)
			for i, want := range []string{fixtureSignature, "SECOND_SIGNATURE", "NEXT_SIGNATURE"} {
				require.Equal(t, want, calls[i].signature)
			}
			require.Equal(t, "call_a", calls[0].id)
			require.Equal(t, "call_b", calls[1].id)
			require.Equal(t, "call_a", calls[2].id)
		})
	}
}

func TestThoughtSignatureJSONResponsesPreserveChoicesAndParallelCalls(t *testing.T) {
	for _, from := range []types.RelayFormat{types.RelayFormatGemini, types.RelayFormatOpenAI} {
		t.Run(string(from), func(t *testing.T) {
			to := types.RelayFormat(types.RelayFormatGemini)
			raw := signatureJSON(t, map[string]any{"choices": []any{
				map[string]any{"index": 2, "message": map[string]any{"role": "assistant", "tool_calls": []any{chatSignedCall("same_id", "A", fixtureSignature, 0), chatSignedCall("call_b", "B", "SECOND_SIGNATURE", 1)}}, "finish_reason": "tool_calls"},
				map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "tool_calls": []any{chatSignedCall("same_id", "OTHER_CHOICE", "OTHER_SIGNATURE", 0)}}, "finish_reason": "tool_calls"},
			}, "usage": map[string]any{"prompt_tokens": 2, "completion_tokens": 3, "total_tokens": 5}})
			if from == types.RelayFormatGemini {
				to = types.RelayFormatOpenAI
				raw = signatureJSON(t, map[string]any{"candidates": []any{
					map[string]any{"index": 2, "content": map[string]any{"role": "model", "parts": []any{gemSignedCall("same_id", "A", fixtureSignature), gemSignedCall("call_b", "B", "SECOND_SIGNATURE")}}, "finishReason": "STOP"},
					map[string]any{"index": 0, "content": map[string]any{"role": "model", "parts": []any{gemSignedCall("same_id", "OTHER_CHOICE", "OTHER_SIGNATURE")}}, "finishReason": "STOP"},
				}, "usageMetadata": map[string]any{"promptTokenCount": 2, "candidatesTokenCount": 3, "totalTokenCount": 5}})
			}
			c, info := testContext(to)
			out, usage, err := ConvertResponse(c, info, from, to, raw)
			require.NoError(t, err)
			require.Equal(t, 5, usage.TotalTokens)
			calls, err := signatureCalls(out.Data, to, false, false)
			require.NoError(t, err)
			require.Len(t, calls, 3)
			for i, want := range []string{fixtureSignature, "SECOND_SIGNATURE", "OTHER_SIGNATURE"} {
				require.Equal(t, want, calls[i].signature)
			}
		})
	}
}

func TestThoughtSignatureBoundaryRejectsWrongCall(t *testing.T) {
	source := []byte(`{"choices":[{"index":0,"message":{"tool_calls":[{"id":"call_a","function":{"name":"lookup","arguments":"{\"value\":1}"},"extra_content":{"google":{"thought_signature":"SIGNATURE"}}}]}}]}`)
	for _, mutation := range []string{
		`{"id":"call_b","name":"lookup","args":{"value":1}}`,
		`{"id":"call_a","name":"other","args":{"value":1}}`,
		`{"id":"call_a","name":"lookup","args":{"value":2}}`,
	} {
		target := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"functionCall":` + mutation + `}]}}]}`)
		_, err := restoreThoughtSignatures(source, target, types.RelayFormatOpenAI, types.RelayFormatGemini, false)
		require.ErrorContains(t, err, "identity or arguments")
	}
	// The same name and args do not authorize swapping two call IDs.
	_, err := restoreThoughtSignatures(source, []byte(`{"candidates":[]}`), types.RelayFormatOpenAI, types.RelayFormatGemini, false)
	require.ErrorContains(t, err, "occurrence count")
}

func TestThoughtSignatureArgumentsDoNotRoundLargeIntegers(t *testing.T) {
	require.False(t, sameArguments(`{"value":9007199254740992}`, `{"value":9007199254740993}`))
	require.False(t, sameArguments(`{"nested":[9007199254740992]}`, `{"nested":[9007199254740993]}`))
	require.True(t, sameArguments(`{"b":2,"a":{"value":9007199254740993}}`, `{"a":{"value":9007199254740993},"b":2}`))
	source := []byte(`{"choices":[{"message":{"tool_calls":[{"id":"call_a","function":{"name":"lookup","arguments":"{\"value\":9007199254740993}"},"extra_content":{"google":{"thought_signature":"SIGNATURE"}}}]}}]}`)
	target := []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call_a","name":"lookup","args":{"value":9007199254740992}}}]}}]}`)
	_, err := restoreThoughtSignatures(source, target, types.RelayFormatOpenAI, types.RelayFormatGemini, false)
	require.ErrorContains(t, err, "identity or arguments")
	c, info := testContext(types.RelayFormatGemini)
	_, _, err = ConvertResponse(c, info, types.RelayFormatOpenAI, types.RelayFormatGemini, source)
	require.ErrorContains(t, err, "identity or arguments")
}

func TestThoughtSignatureExactDecimalArguments(t *testing.T) {
	for _, pair := range [][2]string{{`1.0`, `1`}, {`1e3`, `1000`}, {`-0.01`, `-1e-2`}, {`-0`, `0`}, {`2e1000000000`, `20e999999999`}} {
		require.True(t, sameArguments(`{"value":`+pair[0]+`}`, `{"value":`+pair[1]+`}`))
	}
	require.False(t, sameArguments(`{"value":1e1000000000}`, `{"value":1e1000000001}`))
	require.False(t, sameArguments(`{"value":1.000000000000000000001}`, `{"value":1}`))
	c, info := testContext(types.RelayFormatOpenAI)
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"gemini-3.8-flash","messages":[{"role":"assistant","tool_calls":[{"id":"call_a","type":"function","function":{"name":"lookup","arguments":"{\"value\":1.0}"},"extra_content":{"google":{"thought_signature":"DECIMAL_SIGNATURE"}}}]}],"max_tokens":512}`), &req))
	converted, err := ConvertRequest(c, info, types.RelayFormatGemini, &req)
	require.NoError(t, err)
	wire := signatureJSON(t, converted)
	require.Equal(t, "DECIMAL_SIGNATURE", gjson.GetBytes(wire, "contents.0.parts.0.thoughtSignature").String())
	require.Equal(t, int64(1), gjson.GetBytes(wire, "contents.0.parts.0.functionCall.args.value").Int())
	out, _, err := ConvertResponse(c, info, types.RelayFormatOpenAI, types.RelayFormatGemini, []byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_a","type":"function","function":{"name":"lookup","arguments":"{\"value\":1.0}"},"extra_content":{"google":{"thought_signature":"DECIMAL_SIGNATURE"}}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`))
	require.NoError(t, err)
	require.Equal(t, "DECIMAL_SIGNATURE", gjson.GetBytes(out.Data, "candidates.0.content.parts.0.thoughtSignature").String())
}

func TestThoughtSignatureGeminiOptionalArgumentsRetainKitNullSemantics(t *testing.T) {
	for _, tc := range []struct{ field, expected string }{{"", "null"}, {`,"args":null`, "null"}, {`,"args":{}`, "{}"}} {
		raw := []byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"call_a","name":"lookup"` + tc.field + `},"thoughtSignature":"NO_ARGS_SIGNATURE"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`)
		c, info := testContext(types.RelayFormatOpenAI)
		out, _, err := ConvertResponse(c, info, types.RelayFormatGemini, types.RelayFormatOpenAI, raw)
		require.NoError(t, err)
		calls, err := signatureCalls(out.Data, types.RelayFormatOpenAI, false, false)
		require.NoError(t, err)
		require.Len(t, calls, 1)
		require.Equal(t, tc.expected, calls[0].args)
		require.Equal(t, "NO_ARGS_SIGNATURE", calls[0].signature)
		state, err := NewStream(c, info, types.RelayFormatGemini, types.RelayFormatOpenAI, "fixture")
		require.NoError(t, err)
		outputs, err := state.Consume(c, raw)
		require.NoError(t, err)
		calls = nil
		for _, output := range outputs {
			converted, err := signatureCalls(output.Data, types.RelayFormatOpenAI, false, true)
			require.NoError(t, err)
			calls = append(calls, converted...)
		}
		require.Len(t, calls, 1)
		require.Equal(t, tc.expected, calls[0].args)
		require.Equal(t, "NO_ARGS_SIGNATURE", calls[0].signature)
		_, err = state.Finalize(c, true)
		require.NoError(t, err)
	}
	// Missing arguments mean the kit's null value, never permission to sign {}.
	source := []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call_a","name":"lookup"},"thoughtSignature":"NO_ARGS_SIGNATURE"}]}}]}`)
	target := []byte(`{"choices":[{"message":{"tool_calls":[{"id":"call_a","function":{"name":"lookup","arguments":"{}"}}]}}]}`)
	_, err := restoreThoughtSignatures(source, target, types.RelayFormatGemini, types.RelayFormatOpenAI, false)
	require.ErrorContains(t, err, "identity or arguments")
}

func TestThoughtSignatureJSONChoiceOrderMayChangeWithoutCrossingSignatures(t *testing.T) {
	source := []byte(`{"choices":[{"index":2,"message":{"tool_calls":[{"id":"call_shared","function":{"name":"lookup","arguments":"{}"},"extra_content":{"google":{"thought_signature":"CHOICE_TWO"}}}]}},{"index":0,"message":{"tool_calls":[{"id":"call_shared","function":{"name":"lookup","arguments":"{}"},"extra_content":{"google":{"thought_signature":"CHOICE_ZERO"}}}]}}]}`)
	target := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"functionCall":{"id":"call_shared","name":"lookup","args":{}}}]}},{"index":2,"content":{"parts":[{"functionCall":{"id":"call_shared","name":"lookup","args":{}}}]}}]}`)
	out, err := restoreThoughtSignatures(source, target, types.RelayFormatOpenAI, types.RelayFormatGemini, false)
	require.NoError(t, err)
	require.Equal(t, "CHOICE_ZERO", gjson.GetBytes(out, "candidates.0.content.parts.0.thoughtSignature").String())
	require.Equal(t, "CHOICE_TWO", gjson.GetBytes(out, "candidates.1.content.parts.0.thoughtSignature").String())
}

func TestGeminiFunctionCallOptionalIDPreservesExplicitEmpty(t *testing.T) {
	for _, fixture := range []string{`{"name":"lookup","args":{}}`, `{"id":"","name":"lookup","args":{}}`, `{"id":"call_a","name":"lookup","args":{}}`} {
		var call dto.FunctionCall
		require.NoError(t, common.Unmarshal([]byte(fixture), &call))
		out := signatureJSON(t, call)
		require.Equal(t, gjson.Get(fixture, "id").Exists(), gjson.GetBytes(out, "id").Exists())
		require.Equal(t, gjson.Get(fixture, "id").String(), gjson.GetBytes(out, "id").String())
	}
}

func TestThoughtSignatureAbsentRetainsBypassAndOtherProtocols(t *testing.T) {
	target := []byte(`{"contents":[{"role":"model","parts":[{"functionCall":{"id":"call_a","name":"lookup","args":{}},"thoughtSignature":"BYPASS_FIXTURE"}]}]}`)
	for _, signature := range []string{"", `,"extra_content":{"google":{"thought_signature":null}}`, `,"extra_content":{"google":{"thought_signature":""}}`} {
		source := []byte(`{"messages":[{"role":"assistant","tool_calls":[{"id":"call_a","function":{"name":"lookup","arguments":"{}"}` + signature + `]}]}`)
		out, err := restoreThoughtSignatures(source, target, types.RelayFormatOpenAI, types.RelayFormatGemini, true)
		require.NoError(t, err)
		require.Equal(t, target, out)
	}
	for _, to := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
		c, info := testContext(types.RelayFormatGemini)
		var req dto.GeminiChatRequest
		require.NoError(t, common.Unmarshal([]byte(`{"contents":[{"role":"model","parts":[{"functionCall":{"id":"call_a","name":"lookup","args":{}},"thoughtSignature":"SIGNATURE"}]}],"generationConfig":{"maxOutputTokens":512}}`), &req))
		out, err := ConvertRequest(c, info, to, &req)
		require.NoError(t, err)
		require.NotContains(t, string(signatureJSON(t, out)), "SIGNATURE")
	}
}

func TestThoughtSignatureChatStreamBuffersSignatureAndArguments(t *testing.T) {
	c, info := testContext(types.RelayFormatGemini)
	state, err := NewStream(c, info, types.RelayFormatOpenAI, types.RelayFormatGemini, "fixture")
	require.NoError(t, err)
	packets := []string{
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"lookup","arguments":"{\"value\":"}},{"index":1,"id":"call_b","type":"function","function":{"name":"lookup","arguments":""},"extra_content":{"google":{"thought_signature":"SECOND"}}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"FIRST"}}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{\"value\":2}"}},{"index":0,"function":{"arguments":"1}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`,
	}
	var toolOutputs []signatureCall
	for _, raw := range packets {
		outputs, err := state.Consume(c, []byte(raw))
		require.NoError(t, err)
		for _, output := range outputs {
			calls, err := signatureCalls(output.Data, types.RelayFormatGemini, false, true)
			require.NoError(t, err)
			toolOutputs = append(toolOutputs, calls...)
		}
	}
	_, err = state.Finalize(c, true)
	require.NoError(t, err)
	require.Len(t, toolOutputs, 2)
	require.Equal(t, "call_a", toolOutputs[0].id)
	require.Equal(t, "FIRST", toolOutputs[0].signature)
	require.Equal(t, "call_b", toolOutputs[1].id)
	require.Equal(t, "SECOND", toolOutputs[1].signature)
	usage, err := state.Usage()
	require.NoError(t, err)
	require.Equal(t, 5, usage.TotalTokens)
}

func TestThoughtSignatureGeminiStreamPartialAndAnonymousCalls(t *testing.T) {
	for _, id := range []string{"call_partial", ""} {
		c, info := testContext(types.RelayFormatOpenAI)
		state, err := NewStream(c, info, types.RelayFormatGemini, types.RelayFormatOpenAI, "fixture")
		require.NoError(t, err)
		first := []byte(fmt.Sprintf(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":%q,"name":"lookup","partialArgs":[{"jsonPath":"$.value","stringValue":"A"}],"willContinue":true},"thoughtSignature":"PARTIAL_SIGNATURE"}]}}]}`, id))
		outputs, err := state.Consume(c, first)
		require.NoError(t, err)
		for _, output := range outputs {
			require.Empty(t, gjson.GetBytes(output.Data, "choices.0.delta.tool_calls").Array())
		}
		last := []byte(fmt.Sprintf(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":%q,"partialArgs":[{"jsonPath":"$.value","stringValue":"B"}],"willContinue":false}},{"functionCall":{"name":"lookup","args":{"value":"SECOND"}},"thoughtSignature":"ANONYMOUS_SIGNATURE"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`, id))
		outputs, err = state.Consume(c, last)
		require.NoError(t, err)
		var calls []signatureCall
		for _, output := range outputs {
			part, err := signatureCalls(output.Data, types.RelayFormatOpenAI, false, true)
			require.NoError(t, err)
			calls = append(calls, part...)
		}
		require.Len(t, calls, 2)
		require.Equal(t, "PARTIAL_SIGNATURE", calls[0].signature)
		require.True(t, sameArguments(`{"value":"AB"}`, calls[0].args))
		require.Equal(t, "ANONYMOUS_SIGNATURE", calls[1].signature)
		require.NotEqual(t, calls[0].id, calls[1].id)
		_, err = state.Finalize(c, true)
		require.NoError(t, err)
	}
}

func TestThoughtSignatureStreamConflictsAndRetryIsolation(t *testing.T) {
	c, info := testContext(types.RelayFormatGemini)
	initial := []byte(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"lookup","arguments":"{}"},"extra_content":{"google":{"thought_signature":"FIRST"}}}]}}]}`)
	for _, changed := range []string{
		`{"index":0,"id":"call_a","function":{"name":"other"}}`,
		`{"index":1,"id":"call_a"}`,
		`{"index":0,"id":"call_a","extra_content":{"google":{"thought_signature":"OTHER"}}}`,
		`{"index":0,"id":"call_a","extra_content":{"google":{"thought_signature":{}}}}`,
	} {
		state, err := NewStream(c, info, types.RelayFormatOpenAI, types.RelayFormatGemini, "fixture")
		require.NoError(t, err)
		_, err = state.Consume(c, initial)
		require.NoError(t, err)
		_, err = state.Consume(c, []byte(`{"choices":[{"index":0,"delta":{"tool_calls":[`+changed+`]}}]}`))
		require.Error(t, err)
	}
	// A partial first attempt on the same context cannot contaminate a retry.
	first, err := NewStream(c, info, types.RelayFormatOpenAI, types.RelayFormatGemini, "attempt_one")
	require.NoError(t, err)
	_, err = first.Consume(c, initial)
	require.NoError(t, err)
	_, err = first.Finalize(c, true)
	require.Error(t, err)
	retry, err := NewStream(c, info, types.RelayFormatOpenAI, types.RelayFormatGemini, "attempt_two")
	require.NoError(t, err)
	_, err = retry.Consume(c, []byte(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}]}`))
	require.NoError(t, err)
	outputs, err := retry.Consume(c, []byte(`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`))
	require.NoError(t, err)
	for _, output := range outputs {
		require.NotContains(t, string(output.Data), "FIRST")
	}
	_, err = retry.Finalize(c, true)
	require.NoError(t, err)
}

func TestThoughtSignatureStreamChoicesKeepSameIDsSeparate(t *testing.T) {
	for _, from := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatGemini} {
		to := types.RelayFormat(types.RelayFormatGemini)
		raw := []byte(`{"choices":[{"index":2,"delta":{"tool_calls":[{"index":0,"id":"call_shared","function":{"name":"lookup","arguments":"{}"},"extra_content":{"google":{"thought_signature":"CHOICE_TWO"}}}]},"finish_reason":"tool_calls"},{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_shared","function":{"name":"lookup","arguments":"{}"},"extra_content":{"google":{"thought_signature":"CHOICE_ZERO"}}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`)
		if from == types.RelayFormatGemini {
			to = types.RelayFormatOpenAI
			raw = []byte(`{"candidates":[{"index":2,"content":{"parts":[{"functionCall":{"id":"call_shared","name":"lookup","args":{}},"thoughtSignature":"CHOICE_TWO"}]},"finishReason":"STOP"},{"index":0,"content":{"parts":[{"functionCall":{"id":"call_shared","name":"lookup","args":{}},"thoughtSignature":"CHOICE_ZERO"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`)
		}
		c, info := testContext(to)
		state, err := NewStream(c, info, from, to, "fixture")
		require.NoError(t, err)
		outputs, err := state.Consume(c, raw)
		require.NoError(t, err)
		seen := map[int]string{}
		for _, output := range outputs {
			calls, err := signatureCalls(output.Data, to, false, true)
			require.NoError(t, err)
			for _, call := range calls {
				seen[call.group] = call.signature
			}
		}
		require.Equal(t, map[int]string{0: "CHOICE_ZERO", 2: "CHOICE_TWO"}, seen)
		_, err = state.Finalize(c, true)
		require.NoError(t, err)
	}
}

func TestThoughtSignatureGeminiAnonymousPartialCannotAbsorbSignedCall(t *testing.T) {
	c, info := testContext(types.RelayFormatOpenAI)
	state, err := NewStream(c, info, types.RelayFormatGemini, types.RelayFormatOpenAI, "fixture")
	require.NoError(t, err)
	_, err = state.Consume(c, []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup","partialArgs":[{"jsonPath":"$.value","stringValue":"FIRST"}],"willContinue":true}}]}}]}`))
	require.NoError(t, err)
	outputs, err := state.Consume(c, []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup","args":{"value":"SECOND"}},"thoughtSignature":"SECOND_SIGNATURE"}]},"finishReason":"STOP"}]}`))
	require.ErrorContains(t, err, "ambiguous")
	require.Empty(t, outputs)
}

func TestThoughtSignatureChatStreamMatchesKitOccurrenceAllocation(t *testing.T) {
	for _, signed := range []bool{false, true} {
		for _, shape := range []string{"missing_index", "null_index", "reused_index"} {
			t.Run(fmt.Sprintf("%s/signed_%v", shape, signed), func(t *testing.T) {
				c, info := testContext(types.RelayFormatGemini)
				state, err := NewStream(c, info, types.RelayFormatOpenAI, types.RelayFormatGemini, "fixture")
				require.NoError(t, err)
				signatures := []string{"", ""}
				if signed {
					signatures = []string{"FIRST", "SECOND"}
				}
				a, b := chatSignedCall("call_a", "A", signatures[0], 0), chatSignedCall("call_b", "B", signatures[1], 0)
				packets := [][]any{{a}, {b}}
				if shape != "reused_index" {
					if shape == "missing_index" {
						delete(a, "index")
						delete(b, "index")
					} else {
						a["index"] = nil
						b["index"] = nil
					}
					packets = [][]any{{a, b}}
				}
				for _, calls := range packets {
					_, err = state.Consume(c, signatureJSON(t, map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": calls}}}}))
					require.NoError(t, err)
				}
				outputs, err := state.Consume(c, []byte(`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`))
				require.NoError(t, err)
				var calls []signatureCall
				for _, output := range outputs {
					part, err := signatureCalls(output.Data, types.RelayFormatGemini, false, true)
					require.NoError(t, err)
					calls = append(calls, part...)
				}
				require.Len(t, calls, 2)
				for i, wantID := range []string{"call_a", "call_b"} {
					require.Equal(t, wantID, calls[i].id)
					require.Equal(t, signatures[i], calls[i].signature)
				}
				require.True(t, sameArguments(`{"value":"A"}`, calls[0].args))
				require.True(t, sameArguments(`{"value":"B"}`, calls[1].args))
				_, err = state.Finalize(c, true)
				require.NoError(t, err)
			})
		}
	}
}

func TestThoughtSignatureGeminiPartialArgumentsCheckedAtCompletion(t *testing.T) {
	for _, tc := range []struct {
		name, number, finalArgs, signature string
		wantError                          bool
	}{
		{"exact_integer", "9007199254740992", "", "SIGNATURE", false},
		{"rounded_integer", "9007199254740993", "", "SIGNATURE", true},
		{"decimal", "1.0", "", "SIGNATURE", false},
		{"unsigned_rounding_compatible", "9007199254740993", "", "", false},
		{"changed_final_args", "1", `,"args":{"value":2}`, "SIGNATURE", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := testContext(types.RelayFormatOpenAI)
			state, err := NewStream(c, info, types.RelayFormatGemini, types.RelayFormatOpenAI, "fixture")
			require.NoError(t, err)
			signature := ""
			if tc.signature != "" {
				signature = `,"thoughtSignature":"` + tc.signature + `"`
			}
			_, err = state.Consume(c, []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call_a","name":"lookup","partialArgs":[{"jsonPath":"$.value","numberValue":`+tc.number+`}],"willContinue":true}`+signature+`}]}}]}`))
			require.NoError(t, err)
			outputs, err := state.Consume(c, []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call_a","willContinue":false`+tc.finalArgs+`}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`))
			if tc.wantError {
				require.ErrorContains(t, err, "arguments")
				require.Empty(t, outputs)
				return
			}
			require.NoError(t, err)
			var calls []signatureCall
			for _, output := range outputs {
				part, err := signatureCalls(output.Data, types.RelayFormatOpenAI, false, true)
				require.NoError(t, err)
				calls = append(calls, part...)
			}
			require.Len(t, calls, 1)
			require.Equal(t, tc.signature, calls[0].signature)
			_, err = state.Finalize(c, true)
			require.NoError(t, err)
		})
	}
}

func TestThoughtSignatureGeminiAnonymousCallsAcrossChunksKeepOccurrence(t *testing.T) {
	c, info := testContext(types.RelayFormatOpenAI)
	state, err := NewStream(c, info, types.RelayFormatGemini, types.RelayFormatOpenAI, "fixture")
	require.NoError(t, err)
	for _, signature := range []string{"FIRST", "SECOND"} {
		outputs, err := state.Consume(c, []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup","args":{"value":"SAME"}},"thoughtSignature":"`+signature+`"}]}}]}`))
		require.NoError(t, err)
		var calls []signatureCall
		for _, output := range outputs {
			part, err := signatureCalls(output.Data, types.RelayFormatOpenAI, false, true)
			require.NoError(t, err)
			calls = append(calls, part...)
		}
		require.Len(t, calls, 1)
		require.Equal(t, signature, calls[0].signature)
	}
	_, err = state.Consume(c, []byte(`{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`))
	require.NoError(t, err)
	_, err = state.Finalize(c, true)
	require.NoError(t, err)
}

func TestThoughtSignatureGeminiCompletedIDCannotReuseSignature(t *testing.T) {
	c, info := testContext(types.RelayFormatOpenAI)
	state, err := NewStream(c, info, types.RelayFormatGemini, types.RelayFormatOpenAI, "fixture")
	require.NoError(t, err)
	_, err = state.Consume(c, []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call_a","name":"lookup","args":{}},"thoughtSignature":"FIRST"}]}}]}`))
	require.NoError(t, err)
	outputs, err := state.Consume(c, []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call_a","name":"lookup","args":{}}}]},"finishReason":"STOP"}]}`))
	require.ErrorContains(t, err, "completion")
	require.Empty(t, outputs)
}

func TestThoughtSignatureGeminiLateSignatureAndNestedPartials(t *testing.T) {
	for _, id := range []string{"call_a", ""} {
		c, info := testContext(types.RelayFormatOpenAI)
		state, err := NewStream(c, info, types.RelayFormatGemini, types.RelayFormatOpenAI, "fixture")
		require.NoError(t, err)
		_, err = state.Consume(c, []byte(fmt.Sprintf(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":%q,"name":"lookup","partialArgs":[{"jsonPath":"$.values[1].count","numberValue":1.0},{"jsonPath":"$['odd.key'][\"say\\\"hi\"]","stringValue":"A"},{"jsonPath":"$.flag","boolValue":false},{"jsonPath":"$.empty","nullValue":null}],"willContinue":true}}]}}]}`, id)))
		require.NoError(t, err)
		outputs, err := state.Consume(c, []byte(fmt.Sprintf(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":%q,"partialArgs":[{"jsonPath":"$.values[1].count","numberValue":2},{"jsonPath":"$['odd.key'][\"say\\\"hi\"]","stringValue":"B"}],"willContinue":false},"thoughtSignature":"LATE"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`, id)))
		require.NoError(t, err)
		var calls []signatureCall
		for _, output := range outputs {
			part, err := signatureCalls(output.Data, types.RelayFormatOpenAI, false, true)
			require.NoError(t, err)
			calls = append(calls, part...)
		}
		require.Len(t, calls, 1)
		require.Equal(t, "LATE", calls[0].signature)
		require.True(t, sameArguments(`{"values":[null,{"count":2}],"odd.key":{"say\"hi":"AB"},"flag":false,"empty":null}`, calls[0].args))
		_, err = state.Finalize(c, true)
		require.NoError(t, err)
	}
}

func TestThoughtSignatureGeminiPartMetadataAfterCallIsAllowed(t *testing.T) {
	c, info := testContext(types.RelayFormatOpenAI)
	state, err := NewStream(c, info, types.RelayFormatGemini, types.RelayFormatOpenAI, "fixture")
	require.NoError(t, err)
	_, err = state.Consume(c, []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call_a","name":"lookup","args":{}},"thoughtSignature":"FIRST"}]}}]}`))
	require.NoError(t, err)
	_, err = state.Consume(c, []byte(`{"candidates":[{"content":{"parts":[{"thoughtSignature":"PART_METADATA"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`))
	require.NoError(t, err)
	_, err = state.Finalize(c, true)
	require.NoError(t, err)
}
