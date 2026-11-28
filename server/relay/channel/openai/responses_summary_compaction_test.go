package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const summaryCompactionInput = `[{"type":"message","role":"user","content":"Keep project Cedar and pending unit test."},{"type":"compaction_trigger"}]`
const summaryCompactionResult = `{"id":"resp_summary","status":"completed","model":"MiniMax-M3","output":[{"type":"reasoning","summary":[]},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Project Cedar; next: add the unit test."}]}],"usage":{"input_tokens":41,"output_tokens":12,"total_tokens":53}}`

func summaryInfo() *relaycommon.RelayInfo {
	info := newResponsesRelayInfo(true)
	info.ChannelType = constant.ChannelTypeOpenAI
	info.ChannelSetting.ResponsesCompactionSummary = true
	info.Request = &dto.OpenAIResponsesRequest{Input: []byte(summaryCompactionInput)}
	return info
}

func TestSummaryCompactionPrepareAfterOverrides(t *testing.T) {
	c, _ := newResponsesRiskTestContext()
	info := summaryInfo()
	body := `{"model":"MiniMax-M3","input":` + summaryCompactionInput + `,"stream":true,"text":{"format":{"type":"json_object"}},"tools":[{"type":"function","name":"shell"}],"tool_choice":"required","parallel_tool_calls":true,"context_management":[{"type":"compaction"}],"truncation":"auto","max_output_tokens":0}`
	out, err := PrepareSummaryCompactionPayload(c, info, []byte(body))
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(out, "stream").Bool())
	require.False(t, info.IsStream)
	require.True(t, info.ClientWantsStream)
	for _, key := range []string{"tools", "tool_choice", "parallel_tool_calls", "text", "context_management", "truncation"} {
		require.False(t, gjson.GetBytes(out, key).Exists(), key)
	}
	require.NotContains(t, string(out), "compaction_trigger")
	require.Contains(t, string(out), "summary text only")
	require.Equal(t, int64(0), gjson.GetBytes(out, "max_output_tokens").Int())
	require.True(t, gjson.GetBytes(out, "max_output_tokens").Exists())
}

func TestSummaryCompactionCapabilityIsExplicit(t *testing.T) {
	info := summaryInfo()
	require.True(t, UsesSummaryCompaction(info, []byte(summaryCompactionInput)))
	info.ChannelSetting.ResponsesCompactionSummary = false
	require.False(t, UsesSummaryCompaction(info, []byte(summaryCompactionInput)))
	info.ChannelSetting.ResponsesCompactionSummary = true
	info.ChannelType = constant.ChannelTypeCodex
	require.False(t, UsesSummaryCompaction(info, []byte(summaryCompactionInput)))
}

func TestSummaryCompactionRejectsOpaqueHistoryAndStoredContinuation(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","input":[{"type":"compaction","encrypted_content":"gAAAA_native"},{"type":"compaction_trigger"}]}`,
		`{"model":"m","input":` + summaryCompactionInput + `,"previous_response_id":"resp_old"}`,
		`{"model":"m","input":` + summaryCompactionInput + `,"conversation":"conv_old"}`,
		`{"model":"m","input":[]}`,
	} {
		c, w := newResponsesRiskTestContext()
		_, err := PrepareSummaryCompactionPayload(c, summaryInfo(), []byte(body))
		require.Error(t, err)
		require.Empty(t, w.Body.String())
	}
}

func TestSummaryCompactionRejectsOpaqueOrdinaryContinuation(t *testing.T) {
	info := summaryInfo()
	for _, kind := range []string{"compaction", "compaction_summary", "context_compaction"} {
		input := []byte(`[{"type":"` + kind + `","encrypted_content":"gAAAA_native"},{"role":"user","content":"Continue"}]`)
		require.False(t, UsesSummaryCompaction(info, input))
		require.ErrorIs(t, ValidateSummaryCompactionHistory(info, input), ErrOpaqueCompactionHistory)
	}
	input := []byte(`[{"type":"compaction","encrypted_content":"` + relaycommon.EncodePortableCompaction("Project Cedar") + `"},{"role":"user","content":"Continue"}]`)
	replayed, _, err := relaycommon.ReplayPortableResponsesInput(input)
	require.NoError(t, err)
	require.NoError(t, ValidateSummaryCompactionHistory(info, replayed))
	require.NoError(t, ValidateSummaryCompactionHistory(info, []byte(`"ordinary input"`)))
	info.ChannelSetting.ResponsesCompactionSummary = false
	require.NoError(t, ValidateSummaryCompactionHistory(info, []byte(`[{"type":"compaction","encrypted_content":"gAAAA_native"}]`)))
}

func TestSummaryCompactionEndToEndAndReplay(t *testing.T) {
	c, w := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := summaryInfo()
	_, err := PrepareSummaryCompactionPayload(c, info, []byte(`{"model":"MiniMax-M3","stream":true,"input":`+summaryCompactionInput+`}`))
	require.NoError(t, err)
	usage, apiErr := (&Adaptor{}).DoResponse(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(summaryCompactionResult))}, info)
	require.Nil(t, apiErr)
	require.Equal(t, 41, usage.(*dto.Usage).PromptTokens)
	require.Equal(t, 12, usage.(*dto.Usage).CompletionTokens)
	done := 0
	var envelope string
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		event := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if gjson.Get(event, "type").String() == "response.output_item.done" {
			done++
			require.Equal(t, "compaction", gjson.Get(event, "item.type").String())
			envelope = gjson.Get(event, "item.encrypted_content").String()
		}
		if gjson.Get(event, "type").String() == "response.completed" {
			require.Equal(t, 1, len(gjson.Get(event, "response.output").Array()))
			require.Equal(t, "compaction", gjson.Get(event, "response.output.0.type").String())
		}
	}
	require.Equal(t, 1, done)
	require.True(t, strings.HasPrefix(envelope, relaycommon.PortableCompactionPrefix))
	input, _ := common.Marshal([]map[string]string{{"type": "compaction", "encrypted_content": envelope}})
	replayed, changed, err := relaycommon.ReplayPortableResponsesInput(input)
	require.NoError(t, err)
	require.True(t, changed)
	require.Contains(t, string(replayed), "Project Cedar; next: add the unit test.")
}

func TestSummaryCompactionRejectsUnusableResults(t *testing.T) {
	for _, body := range []string{
		strings.Replace(summaryCompactionResult, `"status":"completed"`, `"status":"incomplete"`, 1),
		`{"status":"completed","output":[]}`,
		`{"status":"completed","output":[{"type":"function_call","name":"shell"}]}`,
		strings.Replace(summaryCompactionResult, `"output_text"`, `"refusal"`, 1),
		strings.Replace(summaryCompactionResult, "Project Cedar; next: add the unit test.", "<tool_call>shell</tool_call>", 1),
		`{"status":"failed","error":{"type":"server_error","message":"no"}}`,
	} {
		c, w := newResponsesRiskTestContext()
		_, err := summaryCompactionResponse(c, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, summaryInfo())
		require.NotNil(t, err)
		require.Empty(t, w.Body.String())
	}
}

func TestNativeCompactionRejectsOrdinaryTwoItemCompletion(t *testing.T) {
	c, w := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := summaryInfo()
	info.ChannelSetting.ResponsesCompactionSummary = false
	body := `data: {"type":"response.created","response":{"id":"resp_summary","status":"in_progress","output":[]}}` + "\n\n" + `data: {"type":"response.completed","response":` + summaryCompactionResult + `}` + "\n\n"
	_, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, err)
	require.Equal(t, "invalid_compaction_response", string(err.GetErrorCode()))
	require.NotContains(t, w.Body.String(), `"type":"response.completed"`)
	require.Contains(t, w.Body.String(), "response.failed")
}

func TestNativeCompactionContractPreservesValidCiphertext(t *testing.T) {
	for _, count := range []int{0, 1, 2} {
		response := dto.ResponsesStreamResponse{Type: "response.completed", Response: &dto.OpenAIResponsesResponse{Output: []dto.ResponsesOutput{{Type: "compaction", EncryptedContent: "native_blob"}}}}
		err := validateResponsesCompactionCompletion(response, count, true)
		if count == 1 {
			require.Nil(t, err)
		} else {
			require.NotNil(t, err)
		}
	}
}

func TestNativeCompactionUnaryAndAggregatedValidation(t *testing.T) {
	for _, aggregate := range []bool{false, true} {
		for _, output := range []string{
			`[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ordinary answer"}]}]`,
			`[{"type":"compaction","encrypted_content":""}]`,
			`[{"type":"compaction","encrypted_content":"native_blob"},{"type":"compaction","encrypted_content":"duplicate"}]`,
			`[{"type":"compaction","encrypted_content":"native_blob"}]`,
		} {
			c, w := newResponsesRiskTestContext()
			c.Set("risk_visible_warning", "")
			info := summaryInfo()
			info.ChannelSetting.ResponsesCompactionSummary = false
			info.ClientWantsStream = false
			body := `{"id":"resp_native","status":"completed","output":` + output + `,"usage":{"input_tokens":4,"output_tokens":2,"total_tokens":6}}`
			handler := OaiResponsesHandler
			if aggregate {
				body = "data: {\"type\":\"response.completed\",\"response\":" + body + "}\n\n"
				handler = OaiResponsesStreamToNonStreamHandler
			}
			_, apiErr := handler(c, info, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))})
			valid := output == `[{"type":"compaction","encrypted_content":"native_blob"}]`
			if valid {
				require.Nil(t, apiErr)
				require.Contains(t, w.Body.String(), `"encrypted_content":"native_blob"`)
			} else {
				require.NotNil(t, apiErr)
				require.Equal(t, "invalid_compaction_response", string(apiErr.GetErrorCode()))
				require.Empty(t, w.Body.String())
			}
		}
	}
}

func TestSummaryCompactionRetryResetsState(t *testing.T) {
	c, _ := newResponsesRiskTestContext()
	info := summaryInfo()
	_, err := PrepareSummaryCompactionPayload(c, info, []byte(`{"input":`+summaryCompactionInput+`}`))
	require.NoError(t, err)
	require.False(t, info.IsStream)
	ResetSummaryCompaction(c, info)
	require.False(t, c.GetBool(summaryCompactionContextKey))
	require.True(t, info.IsStream)
	info.ChannelSetting.ResponsesCompactionSummary = false
	require.False(t, UsesSummaryCompaction(info, []byte(summaryCompactionInput)))
	require.True(t, info.IsStream)
}

func TestSummaryCompactionHTTPTransportAndPortableContinuation(t *testing.T) {
	service.InitHttpClient()
	for _, clientStream := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "sse"}[clientStream], func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				// Recorded channel 404 compatibility boundary: its Responses
				// endpoint rejects even truncation="disabled" as an unknown field.
				if gjson.GetBytes(body, "truncation").Exists() {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","code":"InvalidParameter","message":"json: unknown field truncation"}}`)
					return
				}
				require.Equal(t, "/v1/responses", r.URL.Path)
				require.False(t, gjson.GetBytes(body, "stream").Bool())
				require.NotContains(t, string(body), "compaction_trigger")
				require.NotContains(t, string(body), relaycommon.PortableCompactionPrefix)
				require.Contains(t, string(body), "Project Cedar")
				require.Contains(t, string(body), "summary text only")
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, summaryCompactionResult)
			}))
			defer server.Close()
			c, w := newResponsesRiskTestContext()
			c.Request.Header.Set("Content-Type", "application/json")
			info := summaryInfo()
			info.ClientWantsStream = clientStream
			info.DisablePing = true
			info.ChannelBaseUrl = server.URL
			info.RequestURLPath = "/v1/responses"
			input, _ := common.Marshal([]map[string]string{{"type": "compaction", "encrypted_content": relaycommon.EncodePortableCompaction("Project Cedar; test pending")}, {"type": "compaction_trigger"}})
			body, _ := common.Marshal(map[string]any{"model": "MiniMax-M3", "stream": clientStream, "input": gjson.ParseBytes(input).Value()})
			body, err := PrepareSummaryCompactionPayload(c, info, body)
			require.NoError(t, err)
			adaptor := &Adaptor{}
			adaptor.Init(info)
			resp, err := adaptor.DoRequest(c, info, strings.NewReader(string(body)))
			require.NoError(t, err)
			usage, apiErr := adaptor.DoResponse(c, resp.(*http.Response), info)
			require.Nil(t, apiErr)
			require.Equal(t, 53, usage.(*dto.Usage).TotalTokens)
			require.Equal(t, 1, calls)
			require.Contains(t, w.Body.String(), `"type":"compaction"`)
			other := map[string]interface{}{}
			service.AppendResponsesStreamEvidence(c, other)
			require.Equal(t, map[string]any{"mode": "summary", "output_items": 1}, other["responses_compaction"])
		})
	}
}
