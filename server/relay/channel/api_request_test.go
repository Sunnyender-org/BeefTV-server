package channel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appconstant "github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestUpstreamRequestContextCancelsBeforeSemanticOutput(t *testing.T) {
	requestContext, cancelClient := context.WithCancel(context.Background())
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestContext)
	info := &relaycommon.RelayInfo{}
	info.EnableUpstreamDrainAfterClientDisconnect()

	upstreamContext, release := upstreamRequestContext(c, info)
	defer release()
	cancelClient()

	select {
	case <-upstreamContext.Done():
	case <-time.After(time.Second):
		t.Fatal("pre-semantic client cancellation did not cancel upstream")
	}
}

func TestUpstreamRequestContextDrainsAfterSemanticOutput(t *testing.T) {
	requestContext, cancelClient := context.WithCancel(context.Background())
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestContext)
	info := &relaycommon.RelayInfo{}
	info.EnableUpstreamDrainAfterClientDisconnect()
	info.MarkUpstreamSemanticOutput()

	upstreamContext, release := upstreamRequestContext(c, info)
	cancelClient()
	select {
	case <-upstreamContext.Done():
		t.Fatal("post-semantic client cancellation must not cancel upstream")
	case <-time.After(25 * time.Millisecond):
	}

	release()
	select {
	case <-upstreamContext.Done():
	case <-time.After(time.Second):
		t.Fatal("response body release did not cancel detached upstream context")
	}
}

func TestAttachUpstreamResponseLifecycleReleasesDetachedContextOnBodyClose(t *testing.T) {
	requestContext, cancelClient := context.WithCancel(context.Background())
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestContext)
	info := &relaycommon.RelayInfo{}
	info.EnableUpstreamDrainAfterClientDisconnect()
	info.MarkUpstreamSemanticOutput()

	upstreamContext, release := UpstreamRequestContext(c, info)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader("ok"))}
	AttachUpstreamResponseLifecycle(resp, info, release)
	cancelClient()
	select {
	case <-upstreamContext.Done():
		t.Fatal("detached custom request canceled before response body closed")
	case <-time.After(25 * time.Millisecond):
	}
	require.NoError(t, resp.Body.Close())
	select {
	case <-upstreamContext.Done():
	case <-time.After(time.Second):
		t.Fatal("custom response body close did not release detached context")
	}
}

func TestUpstreamRequestContextCanDrainUnaryBeforeSemanticOutput(t *testing.T) {
	requestContext, cancelClient := context.WithCancel(context.Background())
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestContext)
	info := &relaycommon.RelayInfo{}
	info.EnableUpstreamDrainImmediately()

	upstreamContext, release := UpstreamRequestContext(c, info)
	defer release()
	cancelClient()
	select {
	case <-upstreamContext.Done():
		t.Fatal("paid unary operation canceled before semantic validation")
	case <-time.After(25 * time.Millisecond):
	}
	require.False(t, info.HasUpstreamSemanticOutput(), "early drain must not make transport failures billable")
	info.MarkUpstreamSemanticOutput()
	require.True(t, info.HasUpstreamSemanticOutput())
}

func TestUpstreamRequestContextCancellationWinsPreSemanticRace(t *testing.T) {
	requestContext, cancelClient := context.WithCancel(context.Background())
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestContext)
	info := &relaycommon.RelayInfo{}
	info.EnableUpstreamDrainAfterClientDisconnect()

	upstreamContext, release := upstreamRequestContext(c, info)
	defer release()
	cancelClient()

	select {
	case <-upstreamContext.Done():
	case <-time.After(time.Second):
		t.Fatal("pre-semantic cancellation did not win lifecycle transition")
	}
	require.False(t, info.TryMarkUpstreamSemanticOutput())
	require.False(t, info.HasUpstreamSemanticOutput())
}

func TestDoRequestForcedUpstreamStreamKeepsNonStreamingClientHeadersJSONReady(t *testing.T) {
	service.InitHttpClient()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"invalid request"}}`)
	}))
	defer upstream.Close()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`))
	req, err := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader(`{}`))
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{
		IsStream:          true,
		ClientWantsStream: false,
		ChannelMeta:       &relaycommon.ChannelMeta{ChannelType: appconstant.ChannelTypeOpenAI},
	}

	resp, err := doRequest(ctx, req, info)
	require.NoError(t, err)
	require.NotNil(t, resp)
	defer resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.NotContains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
	require.Empty(t, recorder.Header().Get("Transfer-Encoding"))
	_, eventStreamHeadersSet := ctx.Get("event_stream_headers_set")
	require.False(t, eventStreamHeadersSet)

	ctx.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "invalid request"}})
	require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
	require.JSONEq(t, `{"error":{"message":"invalid request"}}`, recorder.Body.String())
}

func TestDoRequestStreamingClientStillGetsEventStreamHeaders(t *testing.T) {
	service.InitHttpClient()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`))
	req, err := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader(`{}`))
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{
		IsStream:          true,
		ClientWantsStream: true,
		DisablePing:       true,
		ChannelMeta:       &relaycommon.ChannelMeta{ChannelType: appconstant.ChannelTypeOpenAI},
	}

	resp, err := doRequest(ctx, req, info)
	require.NoError(t, err)
	require.NotNil(t, resp)
	defer resp.Body.Close()
	require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
	_, eventStreamHeadersSet := ctx.Get("event_stream_headers_set")
	require.True(t, eventStreamHeadersSet)
}

func TestStartDownstreamStreamingKeepAliveSupportsUnaryUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`))
	info := &relaycommon.RelayInfo{
		IsStream:          false,
		ClientWantsStream: true,
		DisablePing:       true,
	}

	stop := StartDownstreamStreamingKeepAlive(ctx, info)
	if stop != nil {
		defer stop()
	}
	require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
	_, eventStreamHeadersSet := ctx.Get("event_stream_headers_set")
	require.True(t, eventStreamHeadersSet)
}

func TestProcessHeaderOverride_ChannelTestSkipsPassthroughRules(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"*": "",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Empty(t, headers)
}

func TestProcessHeaderOverride_ChannelTestSkipsClientHeaderPlaceholder(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Upstream-Trace": "{client_header:X-Trace-Id}",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	_, ok := headers["x-upstream-trace"]
	require.False(t, ok)
}

func TestProcessHeaderOverride_NonTestKeepsClientHeaderPlaceholder(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Upstream-Trace": "{client_header:X-Trace-Id}",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "trace-123", headers["x-upstream-trace"])
}

func TestProcessHeaderOverride_RequestIDPlaceholder(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-Oneapi-Request-Id", "client-controlled-value")
	ctx.Set("X-Oneapi-Request-Id", "req-image-sidecar-123")

	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"Idempotency-Key": "{request_id}",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "req-image-sidecar-123", headers["idempotency-key"])
}

func TestProcessHeaderOverride_RuntimeOverrideIsFinalHeaderMap(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		IsChannelTest:             false,
		UseRuntimeHeadersOverride: true,
		RuntimeHeadersOverride: map[string]any{
			"x-static":  "runtime-value",
			"x-runtime": "runtime-only",
		},
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Static": "legacy-value",
				"X-Legacy": "legacy-only",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "runtime-value", headers["x-static"])
	require.Equal(t, "runtime-only", headers["x-runtime"])
	_, exists := headers["x-legacy"]
	require.False(t, exists)
}

func TestProcessHeaderOverride_PassthroughSkipsAcceptEncoding(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")
	ctx.Request.Header.Set("Accept-Encoding", "gzip")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"*": "",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "trace-123", headers["x-trace-id"])

	_, hasAcceptEncoding := headers["accept-encoding"]
	require.False(t, hasAcceptEncoding)
}

func TestProcessHeaderOverride_PassHeadersTemplateSetsRuntimeHeaders(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx.Request.Header.Set("Originator", "Codex CLI")
	ctx.Request.Header.Set("Session_id", "sess-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		RequestHeaders: map[string]string{
			"Originator": "Codex CLI",
			"Session_id": "sess-123",
		},
		ChannelMeta: &relaycommon.ChannelMeta{
			ParamOverride: map[string]any{
				"operations": []any{
					map[string]any{
						"mode":  "pass_headers",
						"value": []any{"Originator", "Session_id", "X-Codex-Beta-Features"},
					},
				},
			},
			HeadersOverride: map[string]any{
				"X-Static": "legacy-value",
			},
		},
	}

	_, err := relaycommon.ApplyParamOverrideWithRelayInfo([]byte(`{"model":"gpt-4.1"}`), info)
	require.NoError(t, err)
	require.True(t, info.UseRuntimeHeadersOverride)
	require.Equal(t, "Codex CLI", info.RuntimeHeadersOverride["originator"])
	require.Equal(t, "sess-123", info.RuntimeHeadersOverride["session_id"])
	_, exists := info.RuntimeHeadersOverride["x-codex-beta-features"]
	require.False(t, exists)
	require.Equal(t, "legacy-value", info.RuntimeHeadersOverride["x-static"])

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "Codex CLI", headers["originator"])
	require.Equal(t, "sess-123", headers["session_id"])
	_, exists = headers["x-codex-beta-features"]
	require.False(t, exists)

	upstreamReq := httptest.NewRequest(http.MethodPost, "https://example.com/v1/responses", nil)
	applyHeaderOverrideToRequest(upstreamReq, headers)
	require.Equal(t, "Codex CLI", upstreamReq.Header.Get("Originator"))
	require.Equal(t, "sess-123", upstreamReq.Header.Get("Session_id"))
	require.Empty(t, upstreamReq.Header.Get("X-Codex-Beta-Features"))
}

func TestImagePreSendDialFailureAcrossProviderTransports(t *testing.T) {
	service.InitHttpClient()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	require.NoError(t, listener.Close())
	for _, channelType := range []int{appconstant.ChannelTypeOpenAI, appconstant.ChannelTypeAzure, appconstant.ChannelTypeGemini, appconstant.ChannelTypeChatGPTWeb, appconstant.ChannelTypeGptImage} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{}`))
		req, err := http.NewRequest("POST", "https://"+addr, strings.NewReader(`{}`))
		require.NoError(t, err)
		_, err = doRequest(c, req, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: channelType}})
		var safe *service.OnlineExperienceSafeChannelRetryError
		require.True(t, errors.As(err, &safe), "channel %d: %v", channelType, err)
	}
}

func TestManagedImageRedirectBeforeDialOrTLSFailureMarksUnknownNotSafe(t *testing.T) {
	service.InitHttpClient()
	deadListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	deadAddr := deadListener.Addr().String()
	require.NoError(t, deadListener.Close())

	t.Run("managed media tasks dial failure before headers certifies safe not-unknown", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{}`))
		c.Set(service.ManagedMediaDispatchedContextKey, true)
		req, err := http.NewRequest(http.MethodPost, "https://"+deadAddr, strings.NewReader(`{}`))
		require.NoError(t, err)
		_, err = doRequest(c, req, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: appconstant.ChannelTypeOpenAI}})
		var safe *service.OnlineExperienceSafeChannelRetryError
		require.True(t, errors.As(err, &safe), "expected safe pre-send error, got %v", err)
		require.False(t, c.GetBool(service.ImageHeadersWrittenKey))

		var apiErr *types.NewAPIError
		require.True(t, errors.As(err, &apiErr))
		service.ApplyImageRetryPolicy(c, apiErr, 0)
		require.False(t, c.GetBool(service.ImageResultUnknownKey))
		require.True(t, c.GetBool(service.ImageNoRetryKey))
	})

	t.Run("307 redirect after writing POST headers keeps ImageResultUnknownKey true", func(t *testing.T) {
		fetch := system_setting.GetFetchSetting()
		oldFetch := *fetch
		fetch.EnableSSRFProtection = false
		fetch.AllowPrivateIp = true
		fetch.AllowedPorts = []string{"1-65535"}
		t.Cleanup(func() { *fetch = oldFetch })

		redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://"+deadAddr+"/v1/images/generations", http.StatusTemporaryRedirect)
		}))
		defer redirectSrv.Close()

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{}`))
		c.Set(service.ManagedMediaDispatchedContextKey, true)
		req, err := http.NewRequest(http.MethodPost, redirectSrv.URL+"/v1/images/generations", strings.NewReader(`{}`))
		require.NoError(t, err)
		_, err = doRequest(c, req, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: appconstant.ChannelTypeOpenAI}})
		require.True(t, service.ImageTransportWasNotSent(err), "redirect target should actually attempt dial after 307: %v", err)
		var safe *service.OnlineExperienceSafeChannelRetryError
		require.False(t, errors.As(err, &safe), "redirected request must not be certified as not-sent: %v", err)
		require.True(t, c.GetBool(service.ImageHeadersWrittenKey))

		var apiErr *types.NewAPIError
		require.True(t, errors.As(err, &apiErr))
		service.ApplyImageRetryPolicy(c, apiErr, 0)
		require.True(t, c.GetBool(service.ImageResultUnknownKey))
		require.True(t, c.GetBool(service.ImageNoRetryKey))
		require.True(t, types.IsSkipRetryError(apiErr))
	})
}
