package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIPreOutputPostHeaderKeepsRawSafetyExclusions(t *testing.T) {
	for _, field := range []string{"\"background\":true", "\"conversation\":\"opaque\"", "\"web_search_options\":{}"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader("{"+field+"}"))
		info := &relaycommon.RelayInfo{Request: &dto.OpenAIResponsesRequest{}, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-6-astra"}}
		body := &preludeCountingBody{Reader: strings.NewReader(": untouched\n\n")}
		resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: body}
		wire, err := http.NewRequest("POST", "https://example.com/v1/responses", strings.NewReader("{}"))
		require.NoError(t, err)
		resp.Request = wire
		require.Nil(t, probeOpenAIPreOutput(c, info, resp))
		require.Zero(t, body.n)
		require.False(t, info.OpenAIPreOutputProbe)
	}
}

type preludeErrorBody struct{ err error }

func TestOpenAIPreOutputSilentUnaryBodyIsBounded(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-6-astra"}}
	resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: reader}
	started := time.Now()
	err := probeOpenAIPreOutputWithTimeout(nil, info, resp, 20*time.Millisecond)
	require.NotNil(t, err)
	require.Equal(t, types.ErrorCodeEmptyResponse, err.GetErrorCode())
	require.False(t, types.IsSkipRetryError(err))
	require.Less(t, time.Since(started), time.Second)
}

func (b preludeErrorBody) Read([]byte) (int, error) { return 0, b.err }
func (b preludeErrorBody) Close() error             { return nil }

func TestOpenAIPreOutputClientCancelDoesNotRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	info := &relaycommon.RelayInfo{OpenAIPreOutputProbe: true}
	info.EnableUpstreamOutputTracking()
	resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: preludeErrorBody{context.Canceled}, Request: httptest.NewRequest("POST", "/v1/responses", nil).WithContext(ctx)}
	err := probeOpenAIPreOutput(nil, info, resp)
	require.NotNil(t, err)
	require.Equal(t, 499, err.StatusCode)
	require.True(t, types.IsSkipRetryError(err))
}

func TestOpenAIPreOutputUnaryUnexpectedSSE(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-6-astra"}}
	body := ": ping\n\ndata: {\"type\":\"response.created\"}\n\n"
	resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
	err := probeOpenAIPreOutput(nil, info, resp)
	require.NotNil(t, err)
	require.Equal(t, types.ErrorCodeEmptyResponse, err.GetErrorCode())
	require.False(t, types.IsSkipRetryError(err))
	require.False(t, info.ClientWantsStream)
}

func TestOpenAIPreOutputTimerCannotMakeBufferedOutputRetryable(t *testing.T) {
	for _, event := range []string{
		"{\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}",
		"{\"type\":\"response.output_item.added\",\"item\":{\"type\":\"function_call\"}}",
		"{\"type\":\"future.event\"}",
	} {
		info := &relaycommon.RelayInfo{OpenAIPreOutputProbe: true}
		info.EnableUpstreamOutputTracking()
		info.CancelUpstreamIfPreSemantic(func() {})
		body := "data: " + event + "\n\n"
		resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
		err := probeOpenAIPreOutput(nil, info, resp)
		require.NotNil(t, err)
		require.True(t, types.IsSkipRetryError(err))
		got, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		require.Equal(t, body, string(got))
	}
}

type preludeCountingBody struct {
	io.Reader
	n int
}

func (b *preludeCountingBody) Read(p []byte) (int, error) {
	n, e := b.Reader.Read(p)
	b.n += n
	return n, e
}
func (b *preludeCountingBody) Close() error { return nil }

func TestOpenAIPreOutputCapsUnterminatedLineAndReplays(t *testing.T) {
	data := strings.Repeat("x", codexEarlyStreamProbeLimit*3)
	body := &preludeCountingBody{Reader: strings.NewReader(data)}
	resp := &http.Response{StatusCode: 200, Body: body}
	require.Nil(t, probeEarlyStreamFailure(resp, true))
	require.LessOrEqual(t, body.n, codexEarlyStreamProbeLimit)
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, data, string(got))
}

func TestOpenAIPreOutputTerminalOutputIsNotRetryable(t *testing.T) {
	for _, output := range []string{"function_call", "web_search_call", "message"} {
		body := "data: {\"type\":\"response.failed\",\"response\":{\"output\":[{\"type\":\"" + output + "\"}],\"error\":{\"code\":\"server_error\"}}}\n\n"
		resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
		require.Nil(t, probeEarlyStreamFailure(resp, true))
		got, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, body, string(got))
	}
}

func TestOpenAIPreOutputFailureAndReplay(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		failure    bool
	}{
		{"empty", "", true},
		{"comments", ": keepalive\n\n", true},
		{"lifecycle EOF", "data: {\"type\":\"response.created\"}\n\n", true},
		{"capacity", "data: {\"type\":\"response.created\"}\n\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"server_is_overloaded\",\"message\":\"busy\"}}}\n\n", true},
		{"server error", "data: {\"type\":\"error\",\"error\":{\"code\":\"server_error\",\"message\":\"busy\"}}\n\n", true},
		{"text", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\ndata: {\"type\":\"response.failed\"}\n\n", false},
		{"tool", "data: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"function_call\"}}\n\n", false},
		{"unknown", "data: {\"type\":\"future.event\"}\n\n", false},
		{"unframed last semantic", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}", false},
		{"chat role only", "data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"},\"finish_reason\":null}]}\n\n", true},
		{"chat tool", "data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"delta\":{\"tool_calls\":[{}]},\"finish_reason\":null}]}\n\n", false},
		{"billable failed", "data: {\"type\":\"response.failed\",\"response\":{\"usage\":{\"output_tokens\":5},\"error\":{\"code\":\"server_error\"}}}\n\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{OpenAIPreOutputProbe: true}
			info.EnableUpstreamOutputTracking()
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tc.body))}
			err := probeOpenAIPreOutput(nil, info, resp)
			if tc.failure {
				require.NotNil(t, err)
				require.False(t, types.IsSkipRetryError(err))
				require.False(t, info.HasUpstreamSemanticOutput())
			} else {
				require.Nil(t, err)
				got, readErr := io.ReadAll(resp.Body)
				require.NoError(t, readErr)
				require.Equal(t, tc.body, string(got), "all buffered bytes must replay exactly")
				require.True(t, info.HasUpstreamSemanticOutput())
			}
			require.False(t, info.OpenAIPreOutputProbe)
		})
	}
}
