package openai

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	gptimage "github.com/QuantumNous/new-api/relay/channel/gpt_image"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const riskWarningForResponsesTest = "【BeefAPI 风控提醒】你的请求触发了平台内容安全策略，类别：暴力内容。"

const tinyResponsesPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func newResponsesRiskTestContext() (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set("risk_visible_warning", riskWarningForResponsesTest)
	return c, recorder
}

func newResponsesRelayInfo(stream bool) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayMode:         relayconstant.RelayModeResponses,
		RelayFormat:       types.RelayFormatOpenAIResponses,
		IsStream:          stream,
		ClientWantsStream: stream,
		StartTime:         time.Now(),
		OriginModelName:   "gpt-5.5",
		ChannelMeta:       &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5.5"},
	}
}

func TestRecordResponsesBuiltInToolCallsChargesOnlyActualWebSearchCalls(t *testing.T) {
	for _, toolType := range []string{
		dto.BuildInToolWebSearch,
		dto.BuildInToolWebSearchPreview,
	} {
		t.Run(toolType, func(t *testing.T) {
			info := newResponsesRelayInfo(false)
			info.ResponsesUsageInfo = &relaycommon.ResponsesUsageInfo{
				BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
					toolType: {ToolName: toolType},
				},
			}

			missing := recordResponsesBuiltInToolCalls(info, []map[string]any{
				{"type": dto.BuildInToolImageGeneration},
				{"type": toolType},
			})

			require.Empty(t, missing)
			webSearchTool, ok := info.ResponsesUsageInfo.WebSearchToolInfo()
			require.True(t, ok)
			require.Zero(t, webSearchTool.CallCount, "declaring a search tool must not be billed")

			recordResponsesOutputBuiltInToolCalls(info, []dto.ResponsesOutput{
				{Type: dto.BuildInCallWebSearchCall},
			})
			require.Equal(t, 1, webSearchTool.CallCount)
		})
	}

	t.Run("actual call without request declaration", func(t *testing.T) {
		info := newResponsesRelayInfo(false)
		info.ResponsesUsageInfo = &relaycommon.ResponsesUsageInfo{
			BuiltInTools: make(map[string]*relaycommon.BuildInToolInfo),
		}

		recordResponsesOutputBuiltInToolCalls(info, []dto.ResponsesOutput{
			{Type: dto.BuildInCallWebSearchCall},
		})

		webSearchTool, ok := info.ResponsesUsageInfo.WebSearchToolInfo()
		require.True(t, ok)
		require.Equal(t, dto.BuildInToolWebSearch, webSearchTool.ToolName)
		require.Equal(t, "medium", webSearchTool.SearchContextSize)
		require.Equal(t, 1, webSearchTool.CallCount)
	})
}

func newCodexImageResponsesRelayInfo(stream bool) *relaycommon.RelayInfo {
	info := newResponsesRelayInfo(stream)
	info.OriginModelName = "gpt-image-2"
	info.ChannelMeta.UpstreamModelName = "gpt-image-2"
	info.RequestHeaders = map[string]string{"Originator": "codex_cli_rs"}
	info.Request = &dto.OpenAIResponsesRequest{
		Model:          "gpt-image-2",
		ClientMetadata: []byte(`{"type":"codex_cli_rs","version":"0.144.1"}`),
	}
	return info
}

func useResponsesImageTestServerAddress(t *testing.T) {
	t.Helper()
	previous := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.test"
	t.Cleanup(func() {
		system_setting.ServerAddress = previous
	})
}

func imageProxyTokenFromMarkdown(t *testing.T, body string) string {
	t.Helper()
	const marker = "/v1/images/proxy?t="
	start := strings.Index(body, marker)
	require.NotEqual(t, -1, start, "response should contain an image proxy URL")
	tail := body[start+len(marker):]
	end := strings.IndexAny(tail, ")\\\"")
	if end >= 0 {
		tail = tail[:end]
	}
	require.NotEmpty(t, tail)
	return tail
}

func responsesNonStreamBody(text string) string {
	return `{"id":"resp_1","object":"response","created_at":1782234008,"status":"completed","model":"gpt-5.5","output":[{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + text + `","annotations":[]}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`
}

func responsesStreamBody(text string) string {
	return strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_1","object":"response","created_at":1782234008,"status":"in_progress","model":"gpt-5.5","output":[]}}`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_1","type":"message","status":"in_progress","role":"assistant","content":[]}}`,
		`data: {"type":"response.content_part.added","item_id":"msg_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`,
		`data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"` + text + `"}`,
		`data: {"type":"response.output_text.done","item_id":"msg_1","output_index":0,"content_index":0,"text":"` + text + `"}`,
		`data: {"type":"response.content_part.done","item_id":"msg_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":"` + text + `"}}`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + text + `","annotations":[]}]}}`,
		`data: {"type":"response.completed","response":{"id":"resp_1","object":"response","created_at":1782234008,"status":"completed","model":"gpt-5.5","output":[{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + text + `","annotations":[]}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
	}, "\n\n")
}

func legacyResponsesImageTextStreamBody(imageBase64 string) string {
	dataURL := "data:image/png;base64," + imageBase64
	return strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_image_text","object":"response","created_at":1782234008,"status":"in_progress","model":"gpt-image-2","output":[]}}`,
		`data: {"type":"response.output_item.added","output_index":0,"sequence_number":1,"item":{"id":"msg_image_text","type":"message","status":"in_progress","role":"assistant","content":[]}}`,
		`data: {"type":"response.content_part.added","item_id":"msg_image_text","output_index":0,"content_index":0,"sequence_number":2,"part":{"type":"output_text","text":""}}`,
		`data: {"type":"response.output_text.delta","item_id":"msg_image_text","output_index":0,"content_index":0,"sequence_number":3,"delta":"` + dataURL + `"}`,
		`data: {"type":"response.output_text.done","item_id":"msg_image_text","output_index":0,"content_index":0,"sequence_number":4,"text":"` + dataURL + `"}`,
		`data: {"type":"response.content_part.done","item_id":"msg_image_text","output_index":0,"content_index":0,"sequence_number":5,"part":{"type":"output_text","text":"` + dataURL + `"}}`,
		`data: {"type":"response.output_item.done","output_index":0,"sequence_number":6,"item":{"id":"msg_image_text","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + dataURL + `","annotations":[]}]}}`,
		`data: {"type":"response.completed","sequence_number":7,"response":{"id":"resp_image_text","object":"response","created_at":1782234008,"status":"completed","model":"gpt-image-2","output":[{"id":"msg_image_text","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + dataURL + `","annotations":[]}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
	}, "\n\n")
}

func TestOaiResponsesHandlerPrependsVisibleRiskWarning(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	info := newResponsesRelayInfo(false)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(responsesNonStreamBody("正常回答")))}

	usage, err := OaiResponsesHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	body := recorder.Body.String()
	require.Contains(t, body, "BeefAPI 风控提醒")
	require.Contains(t, body, "暴力内容")
	require.Contains(t, body, "正常回答")
	require.Less(t, strings.Index(body, "BeefAPI 风控提醒"), strings.Index(body, "正常回答"))
}

func TestOaiResponsesStreamHandlerPrependsVisibleRiskWarning(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	info := newResponsesRelayInfo(true)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(responsesStreamBody("正常回答")))}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	body := recorder.Body.String()
	require.Contains(t, body, "event: response.output_text.delta")
	require.Contains(t, body, "BeefAPI 风控提醒")
	require.Contains(t, body, "暴力内容")
	require.Contains(t, body, "正常回答")
	require.Less(t, strings.Index(body, "BeefAPI 风控提醒"), strings.Index(body, "正常回答"))
}

func TestOaiResponsesStreamHandlerRecordsStreamEvidence(t *testing.T) {
	c, _ := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(responsesStreamBody("OK")))}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.Equal(t, 8, evidence.DataFrames)
	require.Equal(t, 1, evidence.ContentDeltaFrames)
	require.Equal(t, 2, evidence.ContentChars)
	require.True(t, evidence.HasContentPartAdded)
	require.True(t, evidence.HasContentPartDone)
	require.True(t, evidence.HasCompleted)
	require.True(t, evidence.UsageSeen)
	require.Equal(t, service.ResponsesStreamTerminalCompleted, evidence.TerminalStatus)
}

func TestOaiResponsesHandlersPreserveCacheWriteTokens(t *testing.T) {
	const usageJSON = `"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":30,"cache_write_tokens":40}}`

	t.Run("non-stream", func(t *testing.T) {
		c, _ := newResponsesRiskTestContext()
		c.Set("risk_visible_warning", "")
		info := newResponsesRelayInfo(false)
		body := `{"id":"resp_cache","object":"response","status":"completed","model":"gpt-5.6-sol","output":[],` + usageJSON + `}`
		resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

		usage, err := OaiResponsesHandler(c, info, resp)

		require.Nil(t, err)
		require.NotNil(t, usage)
		require.Equal(t, 30, usage.PromptTokensDetails.CachedTokens)
		require.Equal(t, 40, usage.PromptTokensDetails.CachedCreationTokens)
	})

	t.Run("stream", func(t *testing.T) {
		c, _ := newResponsesRiskTestContext()
		c.Set("risk_visible_warning", "")
		info := newResponsesRelayInfo(true)
		body := `data: {"type":"response.completed","response":{"id":"resp_cache","object":"response","status":"completed","model":"gpt-5.6-sol","output":[],` + usageJSON + `}}` + "\n\ndata: [DONE]\n\n"
		resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

		usage, err := OaiResponsesStreamHandler(c, info, resp)

		require.Nil(t, err)
		require.NotNil(t, usage)
		require.Equal(t, 30, usage.PromptTokensDetails.CachedTokens)
		require.Equal(t, 40, usage.PromptTokensDetails.CachedCreationTokens)
	})

	t.Run("compact", func(t *testing.T) {
		c, _ := newResponsesRiskTestContext()
		body := `{"id":"resp_cache","object":"response.compaction","output":[],` + usageJSON + `}`
		resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

		usage, err := OaiResponsesCompactionHandler(c, resp)

		require.Nil(t, err)
		require.NotNil(t, usage)
		require.Equal(t, 30, usage.PromptTokensDetails.CachedTokens)
		require.Equal(t, 40, usage.PromptTokensDetails.CachedCreationTokens)
	})
}

func TestOaiResponsesStreamHandlerNormalizesLegacyImageDataURLMessage(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	info.OriginModelName = "gpt-image-2"
	info.ChannelMeta.UpstreamModelName = "gpt-image-2"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(legacyResponsesImageTextStreamBody(tinyResponsesPNG))),
	}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 5, usage.TotalTokens)
	body := recorder.Body.String()
	require.NotContains(t, body, "data:image/")
	require.NotContains(t, body, "response.output_text.delta")
	require.NotContains(t, body, `"type":"message"`)
	require.Contains(t, body, "event: response.output_item.added")
	require.Contains(t, body, "event: response.output_item.done")
	require.Contains(t, body, "event: response.completed")
	require.Contains(t, body, `"type":"image_generation_call"`)
	require.Contains(t, body, `"result":"`+tinyResponsesPNG+`"`)
	require.Contains(t, body, `"output_format":"png"`)
	_, billedAsImageTool := c.Get("image_generation_call")
	require.False(t, billedAsImageTool, "direct gpt-image model normalization must not change billing semantics")
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.Equal(t, service.ResponsesStreamTerminalCompleted, evidence.TerminalStatus)
	require.True(t, evidence.TerminalForwarded)
}

func TestOaiResponsesStreamHandlerMakesLegacyDirectImageVisibleToCodex(t *testing.T) {
	useResponsesImageTestServerAddress(t)
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newCodexImageResponsesRelayInfo(true)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(legacyResponsesImageTextStreamBody(tinyResponsesPNG))),
	}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	body := recorder.Body.String()
	require.Contains(t, body, "event: response.output_text.delta")
	require.Contains(t, body, `"type":"message"`)
	require.Contains(t, body, "![Generated image](https://beefapi.test/v1/images/proxy?t=")
	require.NotContains(t, body, "data:image/")
	require.NotContains(t, body, tinyResponsesPNG)
	require.NotContains(t, body, `"type":"image_generation_call"`)

	token := imageProxyTokenFromMarkdown(t, body)
	raw, contentType, lookupErr := gptimage.LookupImage(token)
	require.NoError(t, lookupErr)
	require.Equal(t, "image/png", contentType)
	want, decodeErr := base64.StdEncoding.DecodeString(tinyResponsesPNG)
	require.NoError(t, decodeErr)
	require.Equal(t, want, raw)
	_, billedAsImageTool := c.Get("image_generation_call")
	require.False(t, billedAsImageTool, "legacy direct model output must keep direct-model billing")
}

func TestOaiResponsesHandlerNormalizesLegacyImageDataURLMessage(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(false)
	info.OriginModelName = "gpt-image-2"
	info.ChannelMeta.UpstreamModelName = "gpt-image-2"
	dataURL := "data:image/png;base64," + tinyResponsesPNG
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"id":"resp_image_text","object":"response","created_at":1782234008,"status":"completed","model":"gpt-image-2","output":[{"id":"msg_image_text","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + dataURL + `","annotations":[]}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`)),
	}

	usage, err := OaiResponsesHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 5, usage.TotalTokens)
	body := recorder.Body.String()
	require.NotContains(t, body, "data:image/")
	require.NotContains(t, body, `"type":"message"`)
	require.Contains(t, body, `"type":"image_generation_call"`)
	require.Contains(t, body, `"result":"`+tinyResponsesPNG+`"`)
	require.Contains(t, body, `"output_format":"png"`)
	_, billedAsImageTool := c.Get("image_generation_call")
	require.False(t, billedAsImageTool, "direct gpt-image model normalization must not change billing semantics")
}

func TestOaiResponsesHandlerMakesLegacyDirectImageVisibleToCodex(t *testing.T) {
	useResponsesImageTestServerAddress(t)
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newCodexImageResponsesRelayInfo(false)
	dataURL := "data:image/png;base64," + tinyResponsesPNG
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"id":"resp_image_text","object":"response","status":"completed","model":"gpt-image-2","output":[{"id":"msg_image_text","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + dataURL + `"}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`)),
	}

	_, err := OaiResponsesHandler(c, info, resp)

	require.Nil(t, err)
	body := recorder.Body.String()
	require.Contains(t, body, `"type":"message"`)
	require.Contains(t, body, "![Generated image](https://beefapi.test/v1/images/proxy?t=")
	require.NotContains(t, body, "data:image/")
	require.NotContains(t, body, tinyResponsesPNG)
	require.NotContains(t, body, `"type":"image_generation_call"`)
}

func TestOaiResponsesStreamHandlerNormalizesSplitLegacyImageDataURL(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	info.OriginModelName = "gpt-image-2"
	info.ChannelMeta.UpstreamModelName = "gpt-image-2"
	dataURL := "data:image/png;base64," + tinyResponsesPNG
	body := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_split","object":"response","status":"in_progress","model":"gpt-image-2","output":[]}}`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_split","type":"message","status":"in_progress","role":"assistant","content":[]}}`,
		`data: {"type":"response.output_text.delta","item_id":"msg_split","output_index":0,"content_index":0,"delta":"data:image/png;base64,"}`,
		`data: {"type":"response.output_text.delta","item_id":"msg_split","output_index":0,"content_index":0,"delta":"` + tinyResponsesPNG + `"}`,
		`data: {"type":"response.completed","response":{"id":"resp_split","object":"response","status":"completed","model":"gpt-image-2","output":[{"id":"msg_split","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + dataURL + `"}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}

	_, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotContains(t, recorder.Body.String(), "data:image/")
	require.Contains(t, recorder.Body.String(), `"result":"`+tinyResponsesPNG+`"`)
}

func TestOaiResponsesStreamHandlerFailsClosedForInvalidLegacyImageDataURL(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	info.OriginModelName = "gpt-image-2"
	info.ChannelMeta.UpstreamModelName = "gpt-image-2"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(legacyResponsesImageTextStreamBody("not-valid-base64"))),
	}

	_, err := OaiResponsesStreamHandler(c, info, resp)

	require.NotNil(t, err)
	require.Contains(t, err.Error(), "invalid base64")
	require.Empty(t, recorder.Body.String(), "invalid image data must not reach the Markdown renderer")
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.False(t, evidence.TerminalForwarded)
}

func TestOaiResponsesStreamHandlerPreservesNonImageTextFromDirectImageModel(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	info.OriginModelName = "gpt-image-2"
	info.ChannelMeta.UpstreamModelName = "gpt-image-2"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(responsesStreamBody("The image request was declined."))),
	}

	_, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.Contains(t, recorder.Body.String(), "response.output_text.delta")
	require.Contains(t, recorder.Body.String(), "The image request was declined.")
	require.NotContains(t, recorder.Body.String(), "image_generation_call")
}

func TestOaiResponsesStreamToNonStreamHandlerNormalizesLegacyImageDataURLMessage(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	info.ClientWantsStream = false
	info.OriginModelName = "gpt-image-2"
	info.ChannelMeta.UpstreamModelName = "gpt-image-2"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(legacyResponsesImageTextStreamBody(tinyResponsesPNG))),
	}

	usage, err := OaiResponsesStreamToNonStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.Equal(t, 5, usage.TotalTokens)
	body := recorder.Body.String()
	require.NotContains(t, body, "data:image/")
	require.NotContains(t, body, `"type":"message"`)
	require.Contains(t, body, `"type":"image_generation_call"`)
	require.Contains(t, body, `"result":"`+tinyResponsesPNG+`"`)
	_, billedAsImageTool := c.Get("image_generation_call")
	require.False(t, billedAsImageTool, "direct gpt-image model normalization must not change billing semantics")
}

func TestOaiResponsesHandlerDoesNotNormalizeDataURLForTextModel(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(false)
	dataURL := "data:image/png;base64," + tinyResponsesPNG
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"id":"resp_text_data_url","object":"response","status":"completed","model":"gpt-5.5","output":[{"id":"msg_text_data_url","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + dataURL + `"}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`)),
	}

	_, err := OaiResponsesHandler(c, info, resp)

	require.Nil(t, err)
	require.Contains(t, recorder.Body.String(), "data:image/png;base64,")
	require.Contains(t, recorder.Body.String(), `"type":"message"`)
	require.NotContains(t, recorder.Body.String(), "image_generation_call")
}

func TestOaiResponsesStreamHandlerPreservesCanonicalImageGenerationCall(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	info.OriginModelName = "gpt-image-2"
	info.ChannelMeta.UpstreamModelName = "gpt-image-2"
	body := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_canonical_image","object":"response","status":"in_progress","model":"gpt-image-2","output":[]}}`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"ig_canonical","type":"image_generation_call","status":"in_progress"}}`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"ig_canonical","type":"image_generation_call","status":"completed","result":"` + tinyResponsesPNG + `","output_format":"png"}}`,
		`data: {"type":"response.completed","response":{"id":"resp_canonical_image","object":"response","status":"completed","model":"gpt-image-2","output":[{"id":"ig_canonical","type":"image_generation_call","status":"completed","result":"` + tinyResponsesPNG + `","output_format":"png"}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}

	_, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.Contains(t, recorder.Body.String(), `"type":"image_generation_call"`)
	require.Contains(t, recorder.Body.String(), `"result":"`+tinyResponsesPNG+`"`)
	require.NotContains(t, recorder.Body.String(), "data:image/")
	billedAsImageTool, ok := c.Get("image_generation_call")
	require.True(t, ok)
	require.Equal(t, true, billedAsImageTool)
}

func TestOaiResponsesStreamHandlerMakesCanonicalDirectImageVisibleToCodex(t *testing.T) {
	useResponsesImageTestServerAddress(t)
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newCodexImageResponsesRelayInfo(true)
	body := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_canonical_image","object":"response","status":"in_progress","model":"gpt-image-2","output":[]}}`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"ig_canonical","type":"image_generation_call","status":"in_progress"}}`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"ig_canonical","type":"image_generation_call","status":"completed","result":"` + tinyResponsesPNG + `","output_format":"png","quality":"medium","size":"1024x1024"}}`,
		`data: {"type":"response.completed","response":{"id":"resp_canonical_image","object":"response","status":"completed","model":"gpt-image-2","output":[{"id":"ig_canonical","type":"image_generation_call","status":"completed","result":"` + tinyResponsesPNG + `","output_format":"png","quality":"medium","size":"1024x1024"}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}

	_, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	responseBody := recorder.Body.String()
	require.Contains(t, responseBody, `"type":"message"`)
	require.Contains(t, responseBody, "![Generated image](https://beefapi.test/v1/images/proxy?t=")
	require.NotContains(t, responseBody, tinyResponsesPNG)
	require.NotContains(t, responseBody, `"type":"image_generation_call"`)
	billedAsImageTool, ok := c.Get("image_generation_call")
	require.True(t, ok)
	require.Equal(t, true, billedAsImageTool)
	require.Equal(t, "medium", c.GetString("image_generation_call_quality"))
	require.Equal(t, "1024x1024", c.GetString("image_generation_call_size"))
}

func TestOaiResponsesStreamHandlerRejectsLifecycleIncompleteStream(t *testing.T) {
	c, _ := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	body := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_partial","status":"in_progress","output":[]}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.NotNil(t, usage)
	require.NotNil(t, err)
	require.Equal(t, types.ErrorCodeBadResponseBody, err.GetErrorCode())
	require.True(t, types.IsSkipRetryError(err))
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.Equal(t, service.ResponsesStreamTerminalLifecycleIncomplete, evidence.TerminalStatus)
}

func TestOaiResponsesStreamHandlerUsesSSEEventNameWhenJSONTypeMissing(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	body := strings.Join([]string{
		`event: response.completed`,
		`data: {"response":{"id":"resp_event_only","status":"completed","output":[],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		``,
		`data: [DONE]`,
	}, "\n")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.Equal(t, 5, usage.TotalTokens)
	require.Contains(t, recorder.Body.String(), `"type":"response.completed"`)
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.True(t, evidence.TerminalForwarded)
	require.Equal(t, service.ResponsesStreamTerminalCompleted, evidence.TerminalStatus)
}

func TestOaiResponsesStreamHandlerSettlesDeliveredIncompleteResponse(t *testing.T) {
	c, _ := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	body := strings.Join([]string{
		`data: {"type":"response.incomplete","response":{"id":"resp_incomplete","status":"incomplete","output":[],"usage":{"input_tokens":7,"output_tokens":11,"total_tokens":18}}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.Equal(t, 7, usage.PromptTokens)
	require.Equal(t, 11, usage.CompletionTokens)
	require.Equal(t, 18, usage.TotalTokens)
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.Equal(t, service.ResponsesStreamTerminalIncomplete, evidence.TerminalStatus)
}

func TestOaiResponsesStreamHandlerSettlesOtherDeliveredTerminalEvents(t *testing.T) {
	testCases := []struct {
		name           string
		eventType      string
		responseStatus string
		terminalStatus string
	}{
		{name: "done compatibility event", eventType: "response.done", responseStatus: "completed", terminalStatus: service.ResponsesStreamTerminalCompleted},
		{name: "cancelled terminal", eventType: "response.cancelled", responseStatus: "cancelled", terminalStatus: service.ResponsesStreamTerminalCancelled},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newResponsesRiskTestContext()
			c.Set("risk_visible_warning", "")
			info := newResponsesRelayInfo(true)
			body := `data: {"type":"` + tc.eventType + `","response":{"id":"resp_terminal","status":"` + tc.responseStatus + `","output":[],"usage":{"input_tokens":4,"output_tokens":6,"total_tokens":10}}}` + "\n\ndata: [DONE]"
			resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}

			usage, err := OaiResponsesStreamHandler(c, info, resp)

			require.Nil(t, err)
			require.Equal(t, 10, usage.TotalTokens)
			evidence, ok := service.GetResponsesStreamEvidence(c)
			require.True(t, ok)
			require.Equal(t, tc.eventType, evidence.TerminalEvent)
			require.Equal(t, tc.terminalStatus, evidence.TerminalStatus)
		})
	}
}

func TestOaiResponsesStreamHandlerRejectsOutputItemDoneWithoutTerminalEvent(t *testing.T) {
	c, _ := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	body := strings.Join([]string{
		`data: {"type":"response.output_item.done","item":{"id":"msg_legacy","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"OK"}]}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.NotNil(t, err)
	require.True(t, types.IsSkipRetryError(err))
	require.NotNil(t, usage)
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.False(t, evidence.TerminalForwarded)
	require.Equal(t, service.ResponsesStreamTerminalLifecycleIncomplete, evidence.TerminalStatus)
}

func TestOaiResponsesStreamToNonStreamHandlerReturnsJSON(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(responsesStreamBody("OK"))),
	}

	usage, err := OaiResponsesStreamToNonStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 2, usage.PromptTokens)
	require.Equal(t, 3, usage.CompletionTokens)
	require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
	body := recorder.Body.String()
	require.NotContains(t, body, "event:")
	var response dto.OpenAIResponsesResponse
	require.NoError(t, common.Unmarshal([]byte(body), &response))
	require.Equal(t, "resp_1", response.ID)
	require.Len(t, response.Output, 1)
	require.Equal(t, "OK", response.Output[0].Content[0].Text)
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.Equal(t, service.ResponsesStreamTerminalCompleted, evidence.TerminalStatus)
}

func TestOaiResponsesStreamToNonStreamHandlerPreservesImageGenerationResult(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	info.ClientWantsStream = false
	body := strings.Join([]string{
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"image_generation_call","id":"ig_1","status":"completed","result":"AA==","output_format":"png","quality":"medium","size":"1024x1024"}}`,
		`data: {"type":"response.completed","response":{"id":"resp_image","status":"completed","output":[],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}

	usage, err := OaiResponsesStreamToNonStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.Equal(t, 5, usage.TotalTokens)
	var response dto.OpenAIResponsesResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Output, 1)
	require.Equal(t, "AA==", response.Output[0].Result)
	require.Equal(t, "png", response.Output[0].OutputFormat)
	require.NotContains(t, recorder.Body.String(), `"content":null`)
	require.NotContains(t, recorder.Body.String(), `"role":""`)
}

func TestOaiResponsesStreamToNonStreamHandlerUsesEventNameAndReturnsBeforeDone(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	reader, writer := io.Pipe()
	defer writer.Close()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       reader,
	}

	resultCh := make(chan *types.NewAPIError, 1)
	go func() {
		_, err := OaiResponsesStreamToNonStreamHandler(c, info, resp)
		resultCh <- err
	}()

	_, writeErr := writer.Write([]byte(strings.Join([]string{
		`event: response.completed`,
		`data: {"response":{"id":"resp_event_name","object":"response","created_at":1782234008,"status":"completed","model":"gpt-5.5","output":[{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"OK","annotations":[]}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		``,
		``,
	}, "\n")))
	require.NoError(t, writeErr)

	select {
	case err := <-resultCh:
		require.Nil(t, err)
	case <-time.After(time.Second):
		require.Fail(t, "handler should return after response.completed without waiting for [DONE] or EOF")
	}
	require.NotContains(t, recorder.Body.String(), "event:")
	require.Contains(t, recorder.Body.String(), "resp_event_name")
}

func TestOaiResponsesStreamToNonStreamHandlerBuildsJSONOnDoneOnly(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	info.ClientWantsStream = false
	info.RequestId = "req_done_only"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(strings.Join([]string{
			`data: {"type":"response.output_text.delta","delta":"OK"}`,
			`data: [DONE]`,
		}, "\n\n"))),
	}

	usage, err := OaiResponsesStreamToNonStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	require.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
	body := recorder.Body.String()
	require.NotContains(t, body, "event:")
	var response dto.OpenAIResponsesResponse
	require.NoError(t, common.Unmarshal([]byte(body), &response))
	require.Equal(t, "resp_req_done_only", response.ID)
	require.Equal(t, "response", response.Object)
	require.Equal(t, "gpt-5.5", response.Model)
	require.Len(t, response.Output, 1)
	require.Equal(t, "OK", response.Output[0].Content[0].Text)
	require.NotNil(t, response.Usage)
}

func TestOaiResponsesStreamHandlerRecordsUpstreamErrorEvidence(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	body := strings.Join([]string{
		`data: {"type":"response.failed","response":{"id":"resp_1","object":"response","created_at":1782234008,"status":"failed","model":"gpt-5.5","error":{"message":"upstream failed before completion","type":"server_error","code":"server_error"}}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.NotNil(t, usage)
	require.NotNil(t, err)
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.Equal(t, 1, evidence.DataFrames)
	require.Equal(t, service.ResponsesStreamTerminalUpstreamError, evidence.TerminalStatus)
	require.Equal(t, "response.failed", evidence.UpstreamErrorEvent)
	require.Equal(t, http.StatusOK, evidence.UpstreamStatusCode)
	require.Equal(t, string(types.ErrorTypeOpenAIError), evidence.UpstreamErrorType)
	require.Equal(t, "server_error", evidence.UpstreamErrorCode)
	require.Empty(t, recorder.Body.String())
}

func TestSendResponsesStreamErrorUsesResponseFailed(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	apiErr := types.WithOpenAIError(types.OpenAIError{
		Message: "web search is not activated",
		Type:    "upstream_error",
		Code:    "ToolNotOpen",
	}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())

	require.NoError(t, sendResponsesStreamError(c, apiErr))
	payload := ""
	for _, line := range strings.Split(recorder.Body.String(), "\n") {
		if strings.HasPrefix(line, "data:") {
			payload = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			break
		}
	}
	require.NotEmpty(t, payload)
	require.Equal(t, "response.failed", gjson.Get(payload, "type").String())
	require.NotEmpty(t, gjson.Get(payload, "response.id").String())
	require.Greater(t, gjson.Get(payload, "response.created_at").Int(), int64(0))
	require.True(t, gjson.Get(payload, "response.model").Exists())
	require.Equal(t, "failed", gjson.Get(payload, "response.status").String())
	require.Equal(t, "ToolNotOpen", gjson.Get(payload, "response.error.code").String())
	require.Equal(t, "web search is not activated", gjson.Get(payload, "response.error.message").String())
}

func TestOaiResponsesStreamHandlerRecordsDownstreamWriteErrorEvidence(t *testing.T) {
	c, _ := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	c.Writer = panicFlushResponseWriter{ResponseWriter: c.Writer}
	info := newResponsesRelayInfo(true)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(responsesStreamBody("OK")))}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.NotNil(t, err)
	require.True(t, types.IsSkipRetryError(err))
	require.NotNil(t, usage)
	evidence, ok := service.GetResponsesStreamEvidence(c)
	require.True(t, ok)
	require.True(t, evidence.DownstreamWriteErrored)
	require.Equal(t, service.ResponsesStreamTerminalDownstreamWriteError, evidence.TerminalStatus)
}

func TestOaiResponsesStreamHandlerReturnsEncryptedContextMismatch(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	body := strings.Join([]string{
		`data: {"type":"error","error":{"message":"The encrypted content abc could not be verified. Reason: Encrypted content could not be decrypted or parsed.","type":"invalid_request_error","code":"invalid_request_error"}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.NotNil(t, usage)
	require.NotNil(t, err)
	require.Equal(t, types.ErrorCodeResponsesEncryptedContextMismatch, err.GetErrorCode())
	require.Contains(t, err.Error(), "保留原会话")
	require.Empty(t, recorder.Body.String())
}

func TestOaiResponsesStreamHandlerReturnsEncryptedContextMismatchFromResponseError(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	body := strings.Join([]string{
		`data: {"type":"response.error","error":{"message":"invalid_encrypted_content: The encrypted content abc could not be decrypted or parsed.","type":"invalid_request_error","code":"invalid_encrypted_content"}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	usage, err := OaiResponsesStreamHandler(c, info, resp)

	require.NotNil(t, usage)
	require.NotNil(t, err)
	require.Equal(t, types.ErrorCodeResponsesEncryptedContextMismatch, err.GetErrorCode())
	require.Contains(t, err.Error(), "保留原会话")
	require.Empty(t, recorder.Body.String())
}

func TestOaiResponsesStreamHandlerRecognizesSessionGroupFailures(t *testing.T) {
	for _, frame := range []string{
		`{"type":"error","error":{"code":"SESSION_GROUP_UNKNOWN","message":"provider session unavailable"}}`,
		`{"type":"response.failed","response":{"status":"failed","error":{"code":"SESSION_GROUP_AMBIGUOUS","message":"provider session unavailable"}}}`,
	} {
		c, recorder := newResponsesRiskTestContext()
		c.Set("risk_visible_warning", "")
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: " + frame + "\n\n"))}
		_, apiErr := OaiResponsesStreamHandler(c, newResponsesRelayInfo(true), resp)
		require.NotNil(t, apiErr)
		require.Equal(t, types.ErrorCodeResponsesEncryptedContextMismatch, apiErr.GetErrorCode())
		require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		require.Empty(t, recorder.Body.String(), "recovery must remain possible before any downstream bytes")
	}
}

func TestOaiResponsesToChatHandlerPrependsVisibleRiskWarning(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		StartTime:       time.Now(),
		OriginModelName: "gpt-5.5",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5.5"},
	}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(responsesNonStreamBody("正常回答")))}

	usage, err := OaiResponsesToChatHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	body := recorder.Body.String()
	require.Contains(t, body, "BeefAPI 风控提醒")
	require.Contains(t, body, "正常回答")
	require.Less(t, strings.Index(body, "BeefAPI 风控提醒"), strings.Index(body, "正常回答"))
}

type panicFlushResponseWriter struct {
	gin.ResponseWriter
}

func (w panicFlushResponseWriter) Flush() {
	panic("flush failed")
}

func TestOaiResponsesToChatStreamHandlerPrependsVisibleRiskWarning(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		IsStream:        true,
		StartTime:       time.Now(),
		OriginModelName: "gpt-5.5",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5.5"},
	}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(responsesStreamBody("正常回答")))}

	usage, err := OaiResponsesToChatStreamHandler(c, info, resp)

	require.Nil(t, err)
	require.NotNil(t, usage)
	body := recorder.Body.String()
	require.Contains(t, body, "BeefAPI 风控提醒")
	require.Contains(t, body, "正常回答")
	require.Less(t, strings.Index(body, "BeefAPI 风控提醒"), strings.Index(body, "正常回答"))
}

func TestResponsesStreamFallbackPreservesAsyncAndNamespace(t *testing.T) {
	for _, async := range []bool{true, false} {
		acc := newResponsesStreamOutputAccumulator()
		acc.Process(dto.ResponsesStreamResponse{Type: dto.ResponsesOutputTypeItemAdded, Item: &dto.ResponsesOutput{Type: "function_call", ID: "fc_async", CallId: "call_async", Name: "lookup", Namespace: "functions", Async: &async}})
		// The done item may omit metadata already sent in the added event.
		acc.Process(dto.ResponsesStreamResponse{Type: dto.ResponsesOutputTypeItemDone, Item: &dto.ResponsesOutput{Type: "function_call", ID: "fc_async", CallId: "call_async", Arguments: `{"query":"test"}`}})
		response := &dto.OpenAIResponsesResponse{Output: []dto.ResponsesOutput{}}
		supplementResponsesOutputFromStream(response, acc)
		require.Len(t, response.Output, 1)
		require.Equal(t, "call_async", response.Output[0].CallId)
		require.Equal(t, "functions", response.Output[0].Namespace)
		require.NotNil(t, response.Output[0].Async)
		require.Equal(t, async, *response.Output[0].Async)
		require.JSONEq(t, `{"query":"test"}`, response.Output[0].Arguments)
	}
}

func TestResponsesCompactionFailureSurvivesPresentationAndFinalizer(t *testing.T) {
	for _, prefix := range []string{"", "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_started\"}}\n\n"} {
		for _, code := range []string{"compaction_input_too_large", "context_length_exceeded"} {
			c, recorder := newResponsesRiskTestContext()
			c.Set("risk_visible_warning", "")
			body := prefix + `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"` + code + `","type":"invalid_request_error","message":"estimated input is 2984358 tokens; progressive compaction limit is 2500000"}}}` + "\n\n"
			_, apiErr := OaiResponsesStreamHandler(c, newResponsesRelayInfo(true), &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.NotNil(t, apiErr)
			require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			require.Equal(t, types.ErrorCode("context_length_exceeded"), apiErr.GetErrorCode())
			require.True(t, types.IsSkipRetryError(apiErr))
			// Run the same presentation and stream finalizer as Relay().
			service.PresentRelayErrorForUser(c, apiErr)
			require.True(t, helper.WriteStreamError(c, types.RelayFormatOpenAIResponses, apiErr))
			out := recorder.Body.String()
			require.Equal(t, 1, strings.Count(out, "event: response.failed"))
			require.Contains(t, out, `"code":"context_length_exceeded"`)
			require.NotContains(t, out, "2984358")
			require.NotContains(t, out, "2500000")
			require.NotContains(t, out, "event: error")
			require.NotContains(t, out, "response.completed")
			evidence, _ := service.GetResponsesStreamEvidence(c)
			require.Equal(t, 200, evidence.UpstreamStatusCode)
		}
	}
}

func TestResponsesInvalidPromptSurvivesFirstFrameFinalizer(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	body := `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"invalid_prompt","type":"invalid_request_error","message":"ToolNotOpen: web search is not activated"}}}` + "\n\n"
	_, apiErr := OaiResponsesStreamHandler(c, newResponsesRelayInfo(true), &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	service.PresentRelayErrorForUser(c, apiErr)
	require.True(t, helper.WriteStreamError(c, types.RelayFormatOpenAIResponses, apiErr))
	require.Contains(t, recorder.Body.String(), `"code":"invalid_prompt"`)
	require.Contains(t, recorder.Body.String(), "ToolNotOpen: web search is not activated")
	require.NotContains(t, recorder.Body.String(), `"code":"upstream_error"`)
}

func TestSendResponsesStreamErrorPreservesMidstreamProtocolCode(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	apiErr := types.WithOpenAIError(types.OpenAIError{Code: "insufficient_quota", Type: "insufficient_quota", Message: "internal quota diagnostic: secret-fixture"}, http.StatusOK)
	require.NoError(t, sendResponsesStreamError(c, apiErr))
	require.Contains(t, recorder.Body.String(), `"code":"insufficient_quota"`)
	require.NotContains(t, recorder.Body.String(), "secret-fixture")
	require.NotContains(t, recorder.Body.String(), `"code":"upstream_error"`)
}
