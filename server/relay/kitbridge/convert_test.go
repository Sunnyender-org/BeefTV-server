package kitbridge

import (
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	rc "github.com/QuantumNous/new-api/relay/common"
	kt "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var formats = []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatClaude, types.RelayFormatGemini}

func fixture(t *testing.T, name string, format types.RelayFormat) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".json")
	require.NoError(t, err)
	return []byte(gjson.GetBytes(b, string(format)).Raw)
}

func testContext(from types.RelayFormat) (*gin.Context, *rc.RelayInfo) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	return c, &rc.RelayInfo{RelayFormat: from, OriginModelName: "model-test", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "model-test"}}
}

func TestRequestMatrix(t *testing.T) {
	for _, from := range formats {
		for _, to := range formats {
			if from == to {
				continue
			}
			t.Run(string(from)+"_to_"+string(to), func(t *testing.T) {
				c, info := testContext(from)
				input := hostRequest(kt.RelayFormat(from))
				require.NoError(t, common.Unmarshal(fixture(t, "requests", from), input))
				out, err := ConvertRequest(c, info, to, input)
				require.NoError(t, err)
				b, err := common.Marshal(out)
				require.NoError(t, err)
				for _, marker := range []string{"SYS_MARKER", "USER_MARKER", "ARG_MARKER", "RESULT_MARKER", "NEXT_MARKER", "lookup"} {
					require.Contains(t, string(b), marker)
				}
				require.Equal(t, to, info.GetFinalRequestRelayFormat())
			})
		}
	}
}

func TestResponseAndStreamMatrix(t *testing.T) {
	for _, from := range formats {
		for _, to := range formats {
			if from == to {
				continue
			}
			t.Run(string(from)+"_to_"+string(to), func(t *testing.T) {
				c, info := testContext(to)
				nonstream, usage, err := ConvertResponse(c, info, from, to, fixture(t, "responses", from))
				require.NoError(t, err)
				require.NotNil(t, usage)
				for _, marker := range []string{"ANSWER_MARKER", "ARG_MARKER", "lookup"} {
					require.Contains(t, string(nonstream.Data), marker)
				}
				state, err := NewStream(c, info, from, to, "resp_test")
				require.NoError(t, err)
				var wire strings.Builder
				for _, chunk := range gjson.ParseBytes(fixture(t, "streams", from)).Array() {
					outputs, err := state.Consume(c, []byte(chunk.Raw))
					require.NoError(t, err)
					for _, out := range outputs {
						wire.Write(out.Data)
					}
				}
				last, err := state.Finalize(c, true)
				require.NoError(t, err)
				for _, out := range last {
					wire.Write(out.Data)
				}
				for _, marker := range []string{"ANSWER_", "MARKER", "ARG_MARKER", "lookup"} {
					require.Contains(t, wire.String(), marker)
				}
				streamUsage, err := state.Usage()
				require.NoError(t, err)
				require.Equal(t, usage, streamUsage, "stream and JSON must settle the same observed usage")
			})
		}
	}
}

func TestTruncatedStreamNeverCompletes(t *testing.T) {
	for _, from := range formats {
		if from == types.RelayFormatOpenAIResponses {
			continue
		}
		t.Run(string(from), func(t *testing.T) {
			c, info := testContext(types.RelayFormatOpenAIResponses)
			state, err := NewStream(c, info, from, types.RelayFormatOpenAIResponses, "resp_truncated")
			require.NoError(t, err)
			chunk := gjson.ParseBytes(fixture(t, "streams", from)).Array()[0]
			raw := chunk.Raw
			if from == types.RelayFormatGemini {
				raw, err = sjson.Delete(raw, "candidates.0.finishReason")
				require.NoError(t, err)
			}
			_, err = state.Consume(c, []byte(raw))
			require.NoError(t, err)
			last, err := state.Finalize(c, true)
			require.Error(t, err)
			for _, out := range last {
				require.NotEqual(t, "response.completed", out.Event)
			}
		})
	}
}

func TestExplicitZeroBudgetRejectedForClaude(t *testing.T) {
	c, info := testContext(types.RelayFormatOpenAIResponses)
	_, err := ConvertRequest(c, info, types.RelayFormatClaude, &dto.OpenAIResponsesRequest{Model: "claude-sonnet-5-5", Input: []byte(`"hello"`), MaxOutputTokens: common.GetPointer(uint(0))})
	require.Error(t, err)
	require.Contains(t, err.Error(), "positive output token budget")
}

func TestPortableAndPlaintextCompaction(t *testing.T) {
	for _, to := range formats {
		if to == types.RelayFormatOpenAIResponses {
			continue
		}
		for _, summary := range []string{fmt.Sprintf(`{"type":"compaction","encrypted_content":%q}`, rc.EncodePortableCompaction("SUMMARY_MARKER")), `{"type":"compaction_summary","summary":"SUMMARY_MARKER"}`} {
			t.Run(string(to)+summary[:20], func(t *testing.T) {
				c, info := testContext(types.RelayFormatOpenAIResponses)
				out, err := ConvertRequest(c, info, to, &dto.OpenAIResponsesRequest{Model: "model-test", Input: []byte("[" + summary + "]")})
				require.NoError(t, err)
				b, err := common.Marshal(out)
				require.NoError(t, err)
				require.Contains(t, string(b), "SUMMARY_MARKER")
			})
		}
	}
}

func TestOpaqueCompactionCannotCrossProtocol(t *testing.T) {
	for _, to := range formats {
		if to == types.RelayFormatOpenAIResponses {
			continue
		}
		for _, kind := range []string{"compaction", "compaction_summary", "context_compaction"} {
			c, info := testContext(types.RelayFormatOpenAIResponses)
			_, err := ConvertRequest(c, info, to, &dto.OpenAIResponsesRequest{Model: "model-test", Input: []byte(fmt.Sprintf(`[{"type":%q,"encrypted_content":"gAAAA_opaque"}]`, kind))})
			require.ErrorContains(t, err, "opaque")
		}
	}
}

func TestResponsesToolsMatchIndexAndItemID(t *testing.T) {
	for _, to := range formats {
		c, info := testContext(to)
		state, err := NewStream(c, info, types.RelayFormatOpenAIResponses, to, "resp_alias")
		require.NoError(t, err)
		for _, event := range []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{}"}`,
			`{"type":"response.completed","response":{"id":"resp_alias","status":"completed","output":[],"usage":{"input_tokens":4,"output_tokens":1,"total_tokens":5}}}`,
		} {
			_, err = state.Consume(c, []byte(event))
			require.NoError(t, err)
		}
		_, err = state.Finalize(c, true)
		require.NoError(t, err)
	}
}

func TestUsagePatchPreservesProviderDetails(t *testing.T) {
	usage := &dto.Usage{PromptTokens: 40, CompletionTokens: 7, TotalTokens: 47}
	out, err := PatchUsage(Output{Data: []byte(`{"usageMetadata":{"promptTokensDetails":[{"modality":"IMAGE","tokenCount":12}],"promptTokenCount":0}}`)}, types.RelayFormatGemini, usage)
	require.NoError(t, err)
	require.Equal(t, int64(12), gjson.GetBytes(out.Data, "usageMetadata.promptTokensDetails.0.tokenCount").Int())
	require.Equal(t, int64(40), gjson.GetBytes(out.Data, "usageMetadata.promptTokenCount").Int())
}

func TestResponsesTerminalRequiresResponse(t *testing.T) {
	for _, to := range formats {
		c, info := testContext(to)
		state, err := NewStream(c, info, types.RelayFormatOpenAIResponses, to, "resp_invalid")
		require.NoError(t, err)
		_, err = state.Consume(c, []byte(`{"type":"response.completed"}`))
		require.ErrorContains(t, err, "response object")
		last, err := state.Finalize(c, false)
		require.Error(t, err)
		for _, out := range last {
			require.NotEqual(t, "response.completed", out.Event)
		}
	}
}

func TestResponsesReasoningItemPrecedesSummary(t *testing.T) {
	c, info := testContext(types.RelayFormatOpenAIResponses)
	state, err := NewStream(c, info, types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, "resp_reasoning")
	require.NoError(t, err)
	outputs, err := state.Consume(c, []byte(`{"choices":[{"index":0,"delta":{"reasoning_content":"Fixture reasoning."}}]}`))
	require.NoError(t, err)
	var itemID string
	for _, out := range outputs {
		root := gjson.ParseBytes(out.Data)
		switch out.Event {
		case "response.output_item.added":
			require.Equal(t, "reasoning", root.Get("item.type").String())
			require.True(t, root.Get("item.summary").IsArray(), "Codex must accept the reasoning item before summary deltas")
			require.Empty(t, root.Get("item.summary").Array())
			itemID = root.Get("item.id").String()
			require.NotEmpty(t, itemID)
		case "response.reasoning_summary_part.added", "response.reasoning_summary_text.delta":
			require.NotEmpty(t, itemID)
			require.Equal(t, itemID, root.Get("item_id").String())
		}
	}
	require.NotEmpty(t, itemID)
}

func TestResponsesEmptyTerminalArgumentsFailClosed(t *testing.T) {
	for _, to := range formats {
		c, info := testContext(to)
		state, err := NewStream(c, info, types.RelayFormatOpenAIResponses, to, "resp_empty_args")
		require.NoError(t, err)
		for _, raw := range []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{}"}`,
		} {
			_, err = state.Consume(c, []byte(raw))
			require.NoError(t, err)
		}
		// An explicitly empty terminal snapshot contradicts the usable deltas;
		// never claim successful completion of an invalid final tool call.
		_, err = state.Consume(c, []byte(`{"type":"response.completed","response":{"id":"resp_empty_args","status":"completed","output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":""}]}}`))
		require.ErrorContains(t, err, "invalid JSON arguments")
		last, err := state.Finalize(c, false)
		require.Error(t, err)
		for _, out := range last {
			require.NotEqual(t, "response.completed", out.Event)
		}
	}
}

func TestGeminiUsageCandidateCountIsNonnegative(t *testing.T) {
	for _, test := range []struct{ reasoning, candidates int }{{3, 4}, {7, 0}, {9, 0}} {
		usage := &dto.Usage{PromptTokens: 40, CompletionTokens: 7, TotalTokens: 47}
		usage.CompletionTokenDetails.ReasoningTokens = test.reasoning
		out, err := PatchUsage(Output{Data: []byte(`{}`)}, types.RelayFormatGemini, usage)
		require.NoError(t, err)
		require.EqualValues(t, test.candidates, gjson.GetBytes(out.Data, "usageMetadata.candidatesTokenCount").Int())
		require.EqualValues(t, test.reasoning, gjson.GetBytes(out.Data, "usageMetadata.thoughtsTokenCount").Int())
		require.EqualValues(t, 47, gjson.GetBytes(out.Data, "usageMetadata.totalTokenCount").Int(), "public normalization must not change settled upstream usage")
	}
}

func TestWarningIsNotRepeatedInTerminalDelta(t *testing.T) {
	first, err := PatchWarning(Output{Data: []byte(`{"choices":[{"delta":{"content":"answer"}}]}`)}, types.RelayFormatOpenAI, "warning", false)
	require.NoError(t, err)
	last, err := PatchWarning(Output{Data: []byte(`{"choices":[{"delta":{"content":""},"finish_reason":"stop"}]}`)}, types.RelayFormatOpenAI, "warning", true)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(gjson.GetBytes(first.Data, "choices.0.delta.content").String()+gjson.GetBytes(last.Data, "choices.0.delta.content").String(), "warning"))
	terminal, err := PatchWarning(Output{Event: "response.completed", Data: []byte(`{"response":{"output":[{"content":[{"text":"answer"}]}]}}`)}, types.RelayFormatOpenAIResponses, "warning", true)
	require.NoError(t, err)
	require.Equal(t, "warning\n\nanswer", gjson.GetBytes(terminal.Data, "response.output.0.content.0.text").String())
}
