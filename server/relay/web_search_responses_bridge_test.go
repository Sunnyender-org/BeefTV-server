package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestStandaloneSearchBridgeEligibility(t *testing.T) {
	for _, status := range []int{404, 405, 501} {
		require.True(t, standaloneSearchUnsupported(status, []byte(`{}`)))
	}
	require.True(t, standaloneSearchUnsupported(503, []byte(`{"error":{"code":"model_not_found","message":"分组 Codex-Pro 下模型 gpt-5.6-sol 无可用渠道（distributor）"}}`)))
	require.True(t, standaloneSearchUnsupported(400, []byte(`{"error":{"message":"channel does not support /v1/alpha/search"}}`)))
	for _, status := range []int{200, 401, 403, 429, 500, 502, 503} {
		require.False(t, standaloneSearchUnsupported(status, []byte(`{"error":{"message":"busy"}}`)))
	}
}

func TestSearchBridgePreservesSearchControlsAndLimitsCost(t *testing.T) {
	raw := []byte(`{"model":"mapped","commands":{"search_query":[{"q":"Go website"}]},"settings":{"external_web_access":false,"filters":{"allowed_domains":["go.dev"]}},"max_output_tokens":0}`)
	var request dto.OpenAIWebSearchRequest
	require.NoError(t, common.Unmarshal(raw, &request))
	body, err := buildSearchBridgeRequest(raw, &request)
	require.NoError(t, err)
	require.Equal(t, "mapped", gjson.GetBytes(body, "model").String())
	require.True(t, gjson.GetBytes(body, "tools.0.external_web_access").Exists())
	require.False(t, gjson.GetBytes(body, "tools.0.external_web_access").Bool())
	require.Equal(t, "go.dev", gjson.GetBytes(body, "tools.0.filters.allowed_domains.0").String())
	require.True(t, gjson.GetBytes(body, "max_output_tokens").Exists())
	require.Zero(t, gjson.GetBytes(body, "max_output_tokens").Int())
	require.False(t, gjson.GetBytes(body, "max_tool_calls").Exists(), "some compatible backends reject max_tool_calls")
	require.True(t, gjson.GetBytes(body, "stream").Bool())
	require.False(t, gjson.GetBytes(body, "store").Bool())
}

func TestSearchBridgeAcceptsCodexRecentVisibleMessagesInOrder(t *testing.T) {
	context := `[{"type":"message","role":"user","content":[{"type":"input_text","text":"previous user CEDAR"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"previous assistant MAPLE","annotations":null}],"encrypted_content":null},{"type":"message","role":"user","content":[{"type":"input_text","text":"current user BIRCH"}]}]`
	raw := []byte(`{"model":"test","commands":{"search_query":[{"q":"Go"}]},"input":` + context + `,"settings":{"allowed_callers":["direct"],"external_web_access":false},"max_output_tokens":512}`)
	var request dto.OpenAIWebSearchRequest
	require.NoError(t, common.Unmarshal(raw, &request))
	body, err := buildSearchBridgeRequest(raw, &request)
	require.NoError(t, err)
	require.Contains(t, gjson.GetBytes(body, "input").String(), context, "all visible text and message order must survive")
	require.False(t, gjson.GetBytes(body, "tools.0.external_web_access").Bool())
	require.Equal(t, int64(512), gjson.GetBytes(body, "max_output_tokens").Int())
}

func TestSearchBridgeRejectsEntireOpaqueOrNonTextHistory(t *testing.T) {
	for _, input := range []string{
		`[{"type":"compaction","encrypted_content":"opaque"}]`,
		`[{"type":"message","role":"assistant","encrypted_content":"opaque","content":[{"type":"output_text","text":"visible"}]}]`,
		`[{"type":"message","role":"user","content":[{"type":"input_text","text":"visible"},{"type":"input_image","image_url":"https://example.com/image.png"}]}]`,
		`[{"type":"message","role":"system","content":[{"type":"input_text","text":"system"}]}]`,
		`[{"type":"message","role":"user","content":[{"type":"input_text","text":42}]}]`,
		`[{"type":"function_call","name":"shell","arguments":"{}"}]`,
		`{"type":"message"}`,
		`"` + strings.Repeat("a", 32<<10+1) + `"`,
		`[{"type":"message","role":"user","content":[{"type":"input_text","text":"` + strings.Repeat("a", 32<<10) + `"}]}]`,
	} {
		_, err := buildSearchBridgeRequest([]byte(`{"commands":{"search_query":[{"q":"Go"}]},"input":`+input+`}`), &dto.OpenAIWebSearchRequest{Model: "test"})
		require.Error(t, err)
	}
}

func TestSearchBridgeSupportsURLFollowupAndRejectsOpaqueOrUnsupportedCommands(t *testing.T) {
	for _, command := range []string{`{"open":[{"ref_id":"https://go.dev/","lineno":0}]}`, `{"find":[{"ref_id":"https://go.dev/","pattern":"Go"}]}`} {
		raw := []byte(`{"commands":` + command + `}`)
		body, err := buildSearchBridgeRequest(raw, &dto.OpenAIWebSearchRequest{Model: "test"})
		require.NoError(t, err)
		require.Contains(t, gjson.GetBytes(body, "input").String(), command)
	}
	for _, raw := range []string{
		`{"commands":{"open":[{"ref_id":"turn0search0"}]}}`,
		`{"commands":{"open":[{"ref_id":"file:///etc/passwd"}]}}`,
		`{"commands":{"click":[{"ref_id":"https://go.dev","id":2}]}}`,
		`{"commands":{"search_query":[{"q":"Go"},{"q":"Rust"}]}}`,
		`{"commands":{"search_query":[{"q":"Go"}],"open":[{"ref_id":"https://go.dev"}]}}`,
		`{"commands":{"screenshot":[{"ref_id":"https://go.dev/x.pdf","pageno":0}]}}`,
		`{"commands":{"search_query":[{"q":"Go"}]},"input":[{"type":"compaction","encrypted_content":"opaque"}]}`,
		`{"commands":{"search_query":[{"q":"Go"}]},"settings":{"external_web_access":"indexed"}}`,
	} {
		_, err := buildSearchBridgeRequest([]byte(raw), &dto.OpenAIWebSearchRequest{Model: "test"})
		require.Error(t, err, raw)
	}
}

func TestSearchBridgeSingleQueryDomainAndRecencyAreNotDropped(t *testing.T) {
	raw := []byte(`{"commands":{"search_query":[{"q":"Go","domains":["go.dev"],"recency":7}]}}`)
	body, err := buildSearchBridgeRequest(raw, &dto.OpenAIWebSearchRequest{Model: "test"})
	require.NoError(t, err)
	require.Equal(t, "go.dev", gjson.GetBytes(body, "tools.0.filters.allowed_domains.0").String())
	require.Contains(t, gjson.GetBytes(body, "input").String(), "after:")
	_, err = buildSearchBridgeRequest([]byte(`{"commands":{"search_query":[{"q":"Go","domains":["go.dev"]}]},"settings":{"filters":{"allowed_domains":["example.com"]}}}`), &dto.OpenAIWebSearchRequest{Model: "test"})
	require.Error(t, err, "conflicting filters must not silently widen access")
}

func completedSearchFixture() string {
	return `{"status":"completed","output":[{"type":"web_search_call","status":"completed","action":{"type":"search","sources":[{"url":"https://go.dev/","title":"Go"}]}},{"type":"message","content":[{"type":"output_text","text":"Go website. citeturn0search0","annotations":[{"type":"url_citation","url":"https://go.dev/","title":"Go"}]}]}],"usage":{"input_tokens":12,"output_tokens":4,"total_tokens":16,"input_tokens_details":{"cached_tokens":8}}}`
}

func TestSearchBridgeCompletedResponseUsesStableURLsAndRealUsage(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/event-stream"} {
		raw := completedSearchFixture()
		if contentType == "text/event-stream" {
			raw = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + raw + "}\n\ndata: [DONE]\n\n"
		}
		result, usage, err := parseSearchBridgeResponse([]byte(raw), contentType)
		require.NoError(t, err)
		require.Contains(t, result["output"], "https://go.dev/")
		require.NotContains(t, result["output"], "turn0search0")
		require.NotContains(t, result, "encrypted_output")
		require.Equal(t, 12, usage.PromptTokens)
		require.Equal(t, 4, usage.CompletionTokens)
		require.Equal(t, 8, usage.PromptTokensDetails.CachedTokens)
		results := result["results"].([]map[string]string)
		require.Len(t, results, 1)
		require.Equal(t, results[0]["url"], results[0]["ref_id"])
	}
}

func TestSearchBridgeRejectsFalseSuccessAndInterruptedStreams(t *testing.T) {
	for _, raw := range []string{
		`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"I searched"}]}]}`,
		strings.ReplaceAll(completedSearchFixture(), `"status":"completed"`, `"status":"incomplete"`),
		strings.ReplaceAll(completedSearchFixture(), `"web_search_call"`, `"function_call"`),
		strings.ReplaceAll(completedSearchFixture(), `https://go.dev/`, `file:///secret`),
	} {
		_, _, err := parseSearchBridgeResponse([]byte(raw), "application/json")
		require.Error(t, err)
	}
	for _, event := range []string{"response.failed", "response.incomplete", "error"} {
		_, _, err := parseSearchBridgeResponse([]byte(`data: {"type":"`+event+`"}`), "text/event-stream")
		require.Error(t, err)
	}
	_, _, err := parseSearchBridgeResponse([]byte("data: [DONE]\n"), "text/event-stream")
	require.Error(t, err)
}

func TestSearchBridgeReturnsVerifiedSourcesWithoutInventingFindings(t *testing.T) {
	raw := `{"status":"completed","output":[{"type":"web_search_call","status":"completed","action":{"sources":[{"url":"https://go.dev/","title":"Go"}]}}],"usage":{"input_tokens":12,"output_tokens":0,"total_tokens":12}}`
	result, usage, err := parseSearchBridgeResponse([]byte(raw), "application/json")
	require.NoError(t, err)
	require.Equal(t, "Sources (use the full URL as ref_id for open/find):\nGo https://go.dev/", result["output"])
	require.Zero(t, usage.CompletionTokens)
}

func TestSearchBridgeOpenAndFindUseObservedActionURLs(t *testing.T) {
	for _, output := range []string{
		`[{"type":"web_search_call","status":"completed","action":{"type":"open_page","url":"https://go.dev/"}},{"type":"message","content":[{"type":"output_text","text":"Go is supported by Google."}]}]`,
		`[{"type":"web_search_call","status":"completed","action":{"type":"open_page","url":"https://go.dev/"}},{"type":"web_search_call","status":"completed","action":{"type":"find_in_page","url":"https://go.dev/","pattern":"Google"}},{"type":"message","content":[{"type":"output_text","text":"Google appears on the page."}]}]`,
	} {
		result, _, err := parseSearchBridgeResponse([]byte(`{"status":"completed","output":`+output+`,"usage":{"input_tokens":12,"output_tokens":4,"total_tokens":16}}`), "application/json")
		require.NoError(t, err)
		require.Contains(t, result["output"], "https://go.dev/")
		require.Len(t, result["results"], 1)
	}
}

func TestSearchBridgeRefusalKeepsNativeErrorAndDoesNotWrite(t *testing.T) {
	r := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(r)
	nativeBody := `{"error":{"message":"Invalid URL (POST /v1/alpha/search)"}}`
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}
	native := &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(nativeBody))}
	handled, usage, apiErr := trySearchResponsesBridge(c, info, &dto.OpenAIWebSearchRequest{Model: "test"}, []byte(`{"commands":{"open":[{"ref_id":"turn0search0"}]}}`), native)
	require.False(t, handled)
	require.Nil(t, usage)
	require.Nil(t, apiErr)
	body, err := io.ReadAll(native.Body)
	require.NoError(t, err)
	require.Equal(t, nativeBody, string(body))
	require.Equal(t, 404, native.StatusCode)
	require.False(t, c.Writer.Written())
}

func TestSearchBridgeHTTPRoundTripOnceAndPreservesAlphaPricing(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "/v1/responses", r.URL.Path)
		require.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, "gpt-test", gjson.GetBytes(body, "model").String())
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":"+completedSearchFixture()+"}\n\ndata: [DONE]\n")
	}))
	defer upstream.Close()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/alpha/search", bytes.NewBufferString(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: upstream.URL, ApiKey: "test-key", ApiType: constant.APITypeOpenAI,
	}, RelayMode: relayconstant.RelayModeWebSearch, RequestURLPath: "/v1/alpha/search"}
	info.PriceData.ModelRatio = 0
	info.PriceData.QuotaToPreConsume = 5
	native := &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"Invalid URL"}}`))}
	handled, usage, apiErr := trySearchResponsesBridge(c, info, &dto.OpenAIWebSearchRequest{Model: "gpt-test"}, []byte(`{"commands":{"search_query":[{"q":"Go"}]}}`), native)
	require.True(t, handled)
	require.Nil(t, apiErr)
	require.Equal(t, 1, calls)
	require.Equal(t, 16, usage.TotalTokens)
	require.Equal(t, relayconstant.RelayModeWebSearch, info.RelayMode)
	require.Equal(t, "/v1/alpha/search", info.RequestURLPath)
	require.Zero(t, info.PriceData.ModelRatio)
	require.Equal(t, 5, info.PriceData.QuotaToPreConsume)
	require.Equal(t, 200, recorder.Code)
	require.Contains(t, recorder.Body.String(), "https://go.dev/")
}
