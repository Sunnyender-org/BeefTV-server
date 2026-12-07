package openai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHandleFinalResponseClaudeFallsBackToTerminationOnInvalidLastChunk(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		StartTime:   time.Now(),
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{
			LastMessagesType: relaycommon.LastMessageTypeText,
			Index:            0,
		},
	}
	usage := &dto.Usage{
		PromptTokens:     9,
		CompletionTokens: 5,
	}

	HandleFinalResponse(c, info, "{not-json", "resp_1", time.Now().Unix(), "gpt-5.4", "", usage, false)

	body := recorder.Body.String()
	require.Contains(t, body, "event: content_block_stop")
	require.Contains(t, body, "event: message_delta")
	require.Contains(t, body, "event: message_stop")
	require.Contains(t, body, "\"stop_reason\":\"end_turn\"")
	require.True(t, info.ClaudeConvertInfo.Done)
}

func TestHandleFinalResponseClaudeDoesNotDuplicateTerminationWhenAlreadyDone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		StartTime:   time.Now(),
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{
			Done: true,
		},
	}

	HandleFinalResponse(c, info, "", "resp_1", time.Now().Unix(), "gpt-5.4", "", &dto.Usage{}, false)

	body := recorder.Body.String()
	require.NotContains(t, body, "event: message_stop")
	require.NotContains(t, body, "event: content_block_stop")
	require.False(t, strings.Contains(body, "message_delta"))
}

func TestOaiStreamHandlerReturnsErrorOnEmptyUpstreamStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		StartTime:   time.Now(),
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-5.5",
		},
	}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(""))}

	usage, err := OaiStreamHandler(c, info, resp)

	require.Nil(t, usage)
	require.NotNil(t, err)
	require.Equal(t, types.ErrorCodeEmptyResponse, err.GetErrorCode())
	require.Equal(t, http.StatusBadGateway, err.StatusCode)
	require.Contains(t, err.Error(), "end_reason=eof")
}

func TestOaiStreamHandlerReturnsErrorOnDoneOnlyUpstreamStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		StartTime:   time.Now(),
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-5.5",
		},
	}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n"))}

	usage, err := OaiStreamHandler(c, info, resp)

	require.Nil(t, usage)
	require.NotNil(t, err)
	require.Equal(t, types.ErrorCodeEmptyResponse, err.GetErrorCode())
	require.Equal(t, http.StatusBadGateway, err.StatusCode)
	require.Contains(t, err.Error(), "end_reason=done")
}

type failingMidStreamReader struct {
	chunks []string
	index  int
	err    error
}

func (r *failingMidStreamReader) Read(p []byte) (int, error) {
	if r.index < len(r.chunks) {
		n := copy(p, r.chunks[r.index])
		r.index++
		return n, nil
	}
	return 0, r.err
}

type cancelAfterChunksReader struct {
	chunks []string
	index  int
	cancel context.CancelFunc
}

func (r *cancelAfterChunksReader) Read(p []byte) (int, error) {
	if r.index < len(r.chunks) {
		n := copy(p, r.chunks[r.index])
		r.index++
		return n, nil
	}
	r.cancel()
	return 0, context.Canceled
}

func TestOaiStreamHandlerDoesNotForgeDoneOnMidStreamReadError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		StartTime:   time.Now(),
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "deepseek-v4.1-flash",
		},
	}
	chunk1 := "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1782198076,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello \"},\"finish_reason\":null}]}\n\n"
	chunk2 := "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1782198076,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"world\"},\"finish_reason\":null}]}\n\n"
	resp := &http.Response{
		Body: io.NopCloser(&failingMidStreamReader{
			chunks: []string{chunk1, chunk2},
			err:    errors.New("unexpected EOF from upstream"),
		}),
	}

	usage, err := OaiStreamHandler(c, info, resp)

	require.Nil(t, usage)
	require.NotNil(t, err)
	require.Equal(t, types.ErrorCodeReadResponseBodyFailed, err.GetErrorCode())
	require.Equal(t, http.StatusBadGateway, err.StatusCode)
	require.Contains(t, recorder.Body.String(), "hello ")
	require.NotContains(t, recorder.Body.String(), "data: [DONE]")
}

func TestOaiStreamHandlerClientDisconnectBeforeFirstChunkReturns499(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	ctx, cancel := context.WithCancel(context.Background())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil).WithContext(ctx)

	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		StartTime:   time.Now(),
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "deepseek-v4.1-flash",
		},
	}
	resp := &http.Response{
		Body: io.NopCloser(&cancelAfterChunksReader{chunks: nil, cancel: cancel}),
	}

	usage, err := OaiStreamHandler(c, info, resp)

	require.Nil(t, usage)
	require.NotNil(t, err)
	require.Equal(t, service.RelayErrorCodeClientDisconnected, err.GetErrorCode())
	require.Equal(t, 499, err.StatusCode)
	require.True(t, types.IsSkipRetryError(err))
}

func TestOaiStreamHandlerClientDisconnectAfterOutputStillBillsWithoutForgingDone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	ctx, cancel := context.WithCancel(context.Background())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil).WithContext(ctx)

	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		StartTime:   time.Now(),
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "deepseek-v4.1-flash",
		},
	}
	chunk1 := "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1782198076,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"streamed answer\"},\"finish_reason\":null}]}\n\n"
	chunk2 := "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1782198076,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\" more tokens\"},\"finish_reason\":null}]}\n\n"
	resp := &http.Response{
		Body: io.NopCloser(&cancelAfterChunksReader{chunks: []string{chunk1, chunk2}, cancel: cancel}),
	}

	usage, err := OaiStreamHandler(c, info, resp)

	require.Nil(t, err, "downstream disconnect after output must settle usage instead of refunding")
	require.NotNil(t, usage)
	require.Greater(t, usage.CompletionTokens, 0)
	require.NotContains(t, recorder.Body.String(), "data: [DONE]")
}

func TestSendStreamDataPrependsVisibleRiskWarning(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set("risk_visible_warning", "【BeefAPI 风控提醒】你的请求触发了平台内容安全策略，类别：暴力内容。")

	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		StartTime:   time.Now(),
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-5.5",
		},
	}
	data := `{"id":"chatcmpl-risk","object":"chat.completion.chunk","created":1782198076,"model":"gpt-5.5","choices":[{"index":0,"delta":{"content":"正常回答"},"finish_reason":null}]}`

	require.NoError(t, sendStreamData(c, info, data, false, false))
	require.NoError(t, sendStreamData(c, info, data, false, false))

	body := recorder.Body.String()
	require.Equal(t, 1, strings.Count(body, "BeefAPI 风控提醒"))
	require.Contains(t, body, "暴力内容")
	require.Contains(t, body, "正常回答")
	require.Less(t, strings.Index(body, "BeefAPI 风控提醒"), strings.Index(body, "正常回答"))
}

func TestOpenaiHandlerPrependsVisibleRiskWarningToNonStreamResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set("risk_visible_warning", "【BeefAPI 风控提醒】你的请求触发了平台内容安全策略，类别：骚扰/辱骂/攻击类内容。")

	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		StartTime:   time.Now(),
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-5.5",
		},
	}
	upstreamBody := `{"id":"chatcmpl-risk","object":"chat.completion","created":1782198076,"model":"gpt-5.5","system_fingerprint":"fp-test","choices":[{"index":0,"message":{"role":"assistant","content":"正常回答"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(upstreamBody))}

	usage, err := OpenaiHandler(c, info, resp)

	require.NotNil(t, usage)
	require.Nil(t, err)
	body := recorder.Body.String()
	require.Contains(t, body, "BeefAPI 风控提醒")
	require.Contains(t, body, "骚扰/辱骂/攻击类内容")
	require.Contains(t, body, "正常回答")
	require.Contains(t, body, `"system_fingerprint":"fp-test"`)
	require.Less(t, strings.Index(body, "BeefAPI 风控提醒"), strings.Index(body, "正常回答"))
}

func TestSendStreamDataPrependsVisibleRiskWarningToCompletionStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/completions", nil)
	c.Set("risk_visible_warning", "【BeefAPI 风控提醒】你的请求触发了平台内容安全策略，类别：暴力内容。")

	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeCompletions,
		RelayFormat:     types.RelayFormatOpenAI,
		StartTime:       time.Now(),
		OriginModelName: "gpt-3.5-turbo-instruct",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-3.5-turbo-instruct"},
	}
	data := `{"id":"cmpl-risk","object":"text_completion","created":1782198076,"model":"gpt-3.5-turbo-instruct","choices":[{"text":"正常回答","index":0,"finish_reason":null}]}`

	require.NoError(t, sendStreamData(c, info, data, false, false))
	require.NoError(t, sendStreamData(c, info, data, false, false))

	body := recorder.Body.String()
	require.Equal(t, 1, strings.Count(body, "BeefAPI 风控提醒"))
	require.Contains(t, body, "暴力内容")
	require.Contains(t, body, "正常回答")
	require.Less(t, strings.Index(body, "BeefAPI 风控提醒"), strings.Index(body, "正常回答"))
}

func TestOpenaiHandlerPrependsVisibleRiskWarningToCompletionResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/completions", nil)
	c.Set("risk_visible_warning", "【BeefAPI 风控提醒】你的请求触发了平台内容安全策略，类别：暴力内容。")

	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeCompletions,
		RelayFormat:     types.RelayFormatOpenAI,
		StartTime:       time.Now(),
		OriginModelName: "gpt-3.5-turbo-instruct",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-3.5-turbo-instruct"},
	}
	upstreamBody := `{"id":"cmpl-risk","object":"text_completion","created":1782198076,"model":"gpt-3.5-turbo-instruct","choices":[{"text":"正常回答","index":0,"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(upstreamBody))}

	usage, err := OpenaiHandler(c, info, resp)

	require.NotNil(t, usage)
	require.Nil(t, err)
	body := recorder.Body.String()
	require.Contains(t, body, "BeefAPI 风控提醒")
	require.Contains(t, body, "暴力内容")
	require.Contains(t, body, "正常回答")
	require.Less(t, strings.Index(body, "BeefAPI 风控提醒"), strings.Index(body, "正常回答"))
}
