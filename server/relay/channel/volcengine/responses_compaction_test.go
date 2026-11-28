package volcengine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Ark rejects `unknown type: compaction_trigger`, so the compaction turn must
// reach it as one unary summarization request instead of Codex's v2 wire shape.
func TestArkResponsesCompactionConvertsTriggerToUnarySummaryRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.IsStream = true
	info.ClientWantsStream = true

	stream := true
	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:      "deepseek-v4-pro",
		Stream:     &stream,
		Input:      []byte(`[{"type":"message","role":"user","content":[{"type":"input_text","text":"history"}]},{"type":"compaction_trigger"}]`),
		Tools:      []byte(`[{"type":"function","name":"shell_command","parameters":{"type":"object","properties":{}}}]`),
		ToolChoice: []byte(`"auto"`),
	})
	require.NoError(t, err)

	request, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)
	body, err := common.Marshal(request)
	require.NoError(t, err)

	require.NotContains(t, string(body), "compaction_trigger")
	items := gjson.GetBytes(body, "input").Array()
	require.Len(t, items, 1, "the trigger is dropped and the instruction joins the last user message")
	require.Contains(t, items[0].Get("content.1.text").String(), "included inline in this request")
	require.False(t, gjson.GetBytes(body, "tools").Exists())
	require.False(t, gjson.GetBytes(body, "tool_choice").Exists())
	require.True(t, gjson.GetBytes(body, "stream").Exists())
	require.False(t, gjson.GetBytes(body, "stream").Bool())

	require.False(t, info.IsStream, "compaction upstream must be collected before emitting the downstream compaction SSE")
	require.True(t, claude.IsResponsesRemoteCompactionV2(c))
	require.False(t, info.HasUpstreamSemanticOutput(), "an unvalidated unary summary must not become billable")
}

func TestArkResponsesCompactionAppendsInstructionWhenHistoryLacksUserMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model: "deepseek-v4-pro",
		Input: []byte(`[{"type":"function_call_output","call_id":"call_1","output":"ok"},{"type":"compaction_trigger"}]`),
	})
	require.NoError(t, err)
	request := converted.(dto.OpenAIResponsesRequest)
	body, err := common.Marshal(request)
	require.NoError(t, err)
	require.Equal(t, "message", gjson.GetBytes(body, "input.1.type").String())
	require.Equal(t, "user", gjson.GetBytes(body, "input.1.role").String())
	require.Contains(t, gjson.GetBytes(body, "input.1.content.0.text").String(), "included inline in this request")
}

func TestArkResponsesCompactionStreamEmitsExactlyOneCompactionItem(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.IsStream = true
	info.ClientWantsStream = true

	stream := true
	_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:  "deepseek-v4-pro",
		Stream: &stream,
		Input:  []byte(`[{"type":"message","role":"user","content":"history"},{"type":"compaction_trigger"}]`),
	})
	require.NoError(t, err)

	stopCalls := 0
	storeArkResponsesCompactionKeepAlive(c, func() { stopCalls++ })

	body := `{"id":"resp_ark","model":"deepseek-v4-pro-260425","status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"kept the auth fix"}]}],"usage":{"input_tokens":12,"output_tokens":3,"total_tokens":15}}`
	usage, apiErr := (&Adaptor{}).DoResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}, info)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	usageDTO, ok := usage.(*dto.Usage)
	require.True(t, ok)
	require.Equal(t, 12, usageDTO.PromptTokens)
	require.Equal(t, 3, usageDTO.CompletionTokens)
	require.Equal(t, 15, usageDTO.TotalTokens)
	require.True(t, info.HasUpstreamSemanticOutput())
	require.Equal(t, 1, stopCalls, "the compaction keep-alive must stop once the summary is served")

	frames := parseArkCompactionSSEFrames(t, rec.Body.String())
	require.Equal(t, []string{
		"response.created",
		"response.output_item.added",
		"response.output_item.done",
		"response.completed",
	}, frames.types)

	require.Len(t, frames.doneCompactionItems, 1)
	require.Equal(t, "kept the auth fix", frames.doneCompactionItems[0].Get("encrypted_content").String())

	require.Len(t, frames.completedItems, 1)
	require.Equal(t, "compaction", frames.completedItems[0].Get("type").String())
	require.Equal(t, "kept the auth fix", frames.completedItems[0].Get("encrypted_content").String())
	require.Equal(t, 15, int(gjson.Get(frames.completedPayload, "response.usage.total_tokens").Int()))
}

func TestArkResponsesCompactionRejectsResponseWithoutSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.ClientWantsStream = true

	stream := true
	_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:  "deepseek-v4-pro",
		Stream: &stream,
		Input:  []byte(`[{"type":"message","role":"user","content":"history"},{"type":"compaction_trigger"}]`),
	})
	require.NoError(t, err)

	body := `{"id":"resp_ark","model":"deepseek-v4-pro-260425","status":"incomplete","output":[],"usage":{"input_tokens":9,"output_tokens":0,"total_tokens":9}}`
	_, apiErr := (&Adaptor{}).DoResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}, info)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "no summary text")
	require.False(t, info.HasUpstreamSemanticOutput())
}

func TestArkResponsesCompactionNonStreamWritesCompactionResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.ClientWantsStream = false

	stream := false
	_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:  "deepseek-v4-pro",
		Stream: &stream,
		Input:  []byte(`[{"type":"message","role":"user","content":"history"},{"type":"compaction_trigger"}]`),
	})
	require.NoError(t, err)

	body := `{"id":"resp_ark","model":"deepseek-v4-pro-260425","status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"kept the auth fix"}]}],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}`
	_, apiErr := (&Adaptor{}).DoResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}, info)
	require.Nil(t, apiErr)

	payload := rec.Body.String()
	require.Equal(t, "response.compaction", gjson.Get(payload, "object").String())
	require.Equal(t, "compaction", gjson.Get(payload, "output.0.type").String())
	require.Equal(t, "kept the auth fix", gjson.Get(payload, "output.0.encrypted_content").String())
	require.Equal(t, 7, int(gjson.Get(payload, "usage.total_tokens").Int()))
}

// A compaction item the gateway handed back is replayed on every later turn.
// Ark has no such input type, so it must become a user message.
func TestOrdinaryArkConvertsReplayedCompactionItem(t *testing.T) {
	converted, _, err := convertOrdinaryArkResponsesRequest(dto.OpenAIResponsesRequest{
		Model: "deepseek-v4-pro",
		Input: []byte(`[{"type":"compaction","encrypted_content":"kept the auth fix"},{"type":"message","role":"user","content":"continue"}]`),
	})
	require.NoError(t, err)
	require.NotContains(t, string(converted.Input), `"type":"compaction"`)
	require.Equal(t, "message", gjson.GetBytes(converted.Input, "0.type").String())
	require.Equal(t, "user", gjson.GetBytes(converted.Input, "0.role").String())
	require.Equal(t, "Conversation summary:\nkept the auth fix", gjson.GetBytes(converted.Input, "0.content.0.text").String())
	require.Equal(t, "continue", gjson.GetBytes(converted.Input, "1.content").String())
}

func TestOrdinaryArkDropsReplayedCompactionTrigger(t *testing.T) {
	converted, _, err := convertOrdinaryArkResponsesRequest(dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`[{"type":"message","role":"user","content":"continue"},{"type":"compaction_trigger"}]`),
	})
	require.NoError(t, err)
	body := string(converted.Input)
	require.NotContains(t, body, "compaction_trigger")
	require.Equal(t, "continue", gjson.Get(body, "0.content").String())
}

func TestCodingPlanArkConvertsReplayedCompactionItem(t *testing.T) {
	input, err := normalizeVolcengineResponsesInput([]byte(`[{"type":"compaction_summary","summary":[{"type":"summary_text","text":"kept the auth fix"}]},{"type":"compaction_trigger"}]`))
	require.NoError(t, err)
	body := string(input)
	require.NotContains(t, body, "compaction_summary")
	require.NotContains(t, body, "compaction_trigger")
	require.Equal(t, "Conversation summary:\nkept the auth fix", gjson.Get(body, "0.content.0.text").String())
}

func TestArkCompactionTextFromJSONShapes(t *testing.T) {
	for name, tc := range map[string]struct {
		raw  string
		want string
	}{
		"string":            {raw: `"kept the auth fix"`, want: "kept the auth fix"},
		"summary parts":     {raw: `[{"type":"summary_text","text":"a"},{"type":"summary_text","text":"b"}]`, want: "a\nb"},
		"object with text":  {raw: `{"type":"summary_text","text":"c"}`, want: "c"},
		"null":              {raw: `null`, want: ""},
		"empty array":       {raw: `[]`, want: ""},
		"unsupported shape": {raw: `12`, want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, arkCompactionTextFromJSON([]byte(tc.raw)))
		})
	}
}

type arkCompactionSSEFrames struct {
	types               []string
	doneCompactionItems []gjson.Result
	completedItems      []gjson.Result
	completedPayload    string
}

func parseArkCompactionSSEFrames(t *testing.T, body string) arkCompactionSSEFrames {
	t.Helper()
	var frames arkCompactionSSEFrames
	for _, block := range strings.Split(body, "\n\n") {
		payload := ""
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, "data:") {
				payload = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
		if payload == "" || payload == "[DONE]" {
			continue
		}
		eventType := gjson.Get(payload, "type").String()
		frames.types = append(frames.types, eventType)
		switch eventType {
		case "response.output_item.done":
			if item := gjson.Get(payload, "item"); item.Get("type").String() == "compaction" {
				frames.doneCompactionItems = append(frames.doneCompactionItems, item)
			}
		case "response.completed":
			frames.completedPayload = payload
			for _, item := range gjson.Get(payload, "response.output").Array() {
				frames.completedItems = append(frames.completedItems, item)
			}
		}
	}
	return frames
}

func newVolcTestRelayInfo(relayMode int, relayFormat types.RelayFormat) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RequestId:       "req-233",
		RelayMode:       relayMode,
		RelayFormat:     relayFormat,
		OriginModelName: "glm-5.2",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:         233,
			ChannelType:       45,
			ChannelBaseUrl:    "https://ark.cn-beijing.volces.com",
			ApiKey:            "ark-secret",
			UpstreamModelName: "glm-5-2-260617",
		},
	}
}
