package volcengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func seedreamDeliveryTest(t *testing.T, enabled bool) (*gin.Context, *httptest.ResponseRecorder, *relaycommon.RelayInfo) {
	t.Helper()
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")
	if enabled {
		t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	}
	t.Cleanup(service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeCOSRedirect})))
	previousBase, previousStabilize := system_setting.ServerAddress, seedreamStabilizeURL
	system_setting.ServerAddress = "https://api.example"
	seedreamStabilizeURL = func(context.Context, string) (string, bool, error) {
		t.Fatal("unexpected media transfer")
		return "", true, errors.New("unexpected transfer")
	}
	t.Cleanup(func() { system_setting.ServerAddress, seedreamStabilizeURL = previousBase, previousStabilize })
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Minute)
	t.Cleanup(cancel)
	c.Request = c.Request.WithContext(ctx)
	info := &relaycommon.RelayInfo{PriceData: types.PriceData{ImagePricing: &types.ImagePricing{
		Model: "seedream-4-5-251128", OutputCount: 3, OutputPrice: .04,
	}}}
	return c, w, info
}

func seedreamResponse(body, mime string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{mime}}}
}

func TestSeedreamCOSDeliveryPreservesLayersUsageAndFailedOriginalURL(t *testing.T) {
	c, w, info := seedreamDeliveryTest(t, true)
	info.PriceData.ImagePricing = &types.ImagePricing{Model: "dola-seedream-5-0-pro-260628", Quality: "layers", OutputCount: 17,
		OutputPrice: .045, OutputTierPrices: map[string]float64{"1K": .0225, "2K": .045}}
	body := `{"created":123,"data":[{"url":"https://provider.example/base","size":"2048x2048","z_index":0,"bounding_box":[0,0,1,1],"name":"base","description":"retained","unknown":{"x":true}},{"url":"https://provider.example/layer","size":"1000x500","z_index":1,"name":"layer"}],"usage":{"generated_images":2,"output_tokens":20000,"total_tokens":20000},"unknown_top":"kept"}`
	var (
		mu        sync.Mutex
		calls     []string
		deadlines []time.Time
		allHaveDL = true
	)
	seedreamStabilizeURL = func(ctx context.Context, raw string) (string, bool, error) {
		deadline, ok := ctx.Deadline()
		mu.Lock()
		if !ok {
			allHaveDL = false
		} else {
			deadlines = append(deadlines, deadline)
		}
		calls = append(calls, raw)
		mu.Unlock()
		if strings.HasSuffix(raw, "/layer") {
			return "", true, errors.New("validator unavailable")
		}
		return "signed+token/", true, nil
	}
	usage, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
	require.Nil(t, failure)
	require.True(t, allHaveDL)
	parentDeadline, _ := c.Request.Context().Deadline()
	for _, deadline := range deadlines {
		require.True(t, deadline.Before(parentDeadline), "sync CF transfer caps long parent deadlines below edge proxy cutoffs")
		require.LessOrEqual(t, time.Until(deadline), 29*time.Second)
	}
	require.Equal(t, 20000, usage.TotalTokens)
	require.InDelta(t, .0675, info.PriceData.ModelPrice*info.PriceData.OtherRatios["n"], 1e-12)
	require.ElementsMatch(t, []string{"https://provider.example/base", "https://provider.example/layer"}, calls)
	expected := strings.Replace(body, "https://provider.example/base", "https://api.example/v1/images/proxy?t=signed%2Btoken%2F", 1)
	require.JSONEq(t, expected, w.Body.String())
	require.Equal(t, "signed+token/", c.GetString(service.SyncImageAuditResultContextKey))
}

func TestSeedream55COSDeliveryPreservesTextRecognitionAndBackground(t *testing.T) {
	c, w, info := seedreamDeliveryTest(t, true)
	info.PriceData.ImagePricing = &types.ImagePricing{
		Model: "dola-seedream-5-5-261028", Quality: "layers", OutputCount: 30,
		OutputPrice: .035, OutputTierPrices: map[string]float64{"1K": .02, "2K": .035},
		ReferenceCount: 2, ReferencePrice: .008,
	}
	body := `{"created":456,"data":[{"url":"https://provider.example/text-layer","size":"1612x1613","output_format":"png","background":"transparent","z_index":1,"bounding_box":[0.1,0.2,0.5,0.4],"name":"headline","description":"text layer","text_recognition":{"content":"Seedream 5.5","color":"#FFFFFF","font_size":48}},{"url":"https://provider.example/bg-layer","size":"2048x2048","output_format":"png","background":"opaque","z_index":0,"bounding_box":[0,0,1,1],"name":"bg"}],"usage":{"generated_images":2,"output_tokens":32768,"total_tokens":32768}}`
	seedreamStabilizeURL = func(_ context.Context, raw string) (string, bool, error) {
		if strings.HasSuffix(raw, "/text-layer") {
			return "tok-text", true, nil
		}
		return "tok-bg", true, nil
	}
	usage, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
	require.Nil(t, failure)
	require.Equal(t, 32768, usage.TotalTokens)
	// Output settlement: 1612*1613 = 2,600,156 (<=2,601,123 -> $0.02) + 2048*2048 = 4,194,304 (>$2,601,123 -> $0.035) = $0.055 (average $0.0275 * n=2); ReferenceCount=2 * $0.008 stays on ImagePricing for once-per-request quota settlement.
	require.InDelta(t, .055, info.PriceData.ModelPrice*info.PriceData.OtherRatios["n"], 1e-12)
	require.Equal(t, 2, info.PriceData.ImagePricing.ReferenceCount)
	require.InDelta(t, .008, info.PriceData.ImagePricing.ReferencePrice, 1e-12)
	got := w.Body.String()
	require.Equal(t, "https://api.example/v1/images/proxy?t=tok-text", gjson.Get(got, "data.0.url").String())
	require.Equal(t, "https://api.example/v1/images/proxy?t=tok-bg", gjson.Get(got, "data.1.url").String())
	require.Equal(t, "transparent", gjson.Get(got, "data.0.background").String())
	require.Equal(t, "png", gjson.Get(got, "data.0.output_format").String())
	require.Equal(t, "Seedream 5.5", gjson.Get(got, "data.0.text_recognition.content").String())
	require.Equal(t, int64(48), gjson.Get(got, "data.0.text_recognition.font_size").Int())
}

func TestSeedreamCOSDeliveryLeavesBase64AndGatedResponsesUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		enabled    bool
	}{
		{"disabled", `{"data":[{"url":"https://provider.example/a"}],"usage":{"generated_images":1}}`, false},
		{"base64", `{"data":[{"b64_json":"original-base64","size":"1x1"}],"usage":{"generated_images":1}}`, true},
		{"non-https", `{"data":[{"url":"data:image/png;base64,original"}],"usage":{"generated_images":1}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, info := seedreamDeliveryTest(t, tc.enabled)
			_, failure := seedreamImageResponse(c, seedreamResponse(tc.body, "application/json"), info)
			require.Nil(t, failure)
			require.Equal(t, tc.body, w.Body.String())
			require.Equal(t, 1.0, info.PriceData.OtherRatios["n"])
		})
	}
}

func TestSeedreamCOSDeliveryRequiresCOSModeAndSafePublicBase(t *testing.T) {
	for _, base := range []string{"http://api.example", "https://user@api.example", "https://api.example?secret=x", "https://api.example#fragment", ""} {
		t.Run(base, func(t *testing.T) {
			c, w, info := seedreamDeliveryTest(t, true)
			system_setting.ServerAddress = base
			body := `{"data":[{"url":"https://provider.example/a"}],"usage":{"generated_images":1}}`
			_, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
			require.Nil(t, failure)
			require.Equal(t, body, w.Body.String())
		})
	}
	t.Run("legacy mode", func(t *testing.T) {
		c, w, info := seedreamDeliveryTest(t, true)
		t.Cleanup(service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeLegacy})))
		body := `{"data":[{"url":"https://provider.example/a"}],"usage":{"generated_images":1}}`
		_, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
		require.Nil(t, failure)
		require.Equal(t, body, w.Body.String())
	})
}

func TestSeedreamCOSDeliveryDoesNotTransferUnsettleableResults(t *testing.T) {
	c, _, info := seedreamDeliveryTest(t, true)
	_, failure := seedreamImageResponse(c, seedreamResponse(`{"data":[{"url":"https://provider.example/a"}],"usage":{"generated_images":2}}`, "application/json"), info)
	require.NotNil(t, failure)
	require.True(t, types.IsSkipRetryError(failure))
}

func TestSeedreamCOSStreamBuffersWholeEventAndRetainsUnknownFields(t *testing.T) {
	c, w, info := seedreamDeliveryTest(t, true)
	first := ": provider comment\nevent: image_generation.partial_succeeded\nid: original-id\nretry: 3000\ndata: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\n" +
		"data: \"url\":\"https://provider.example/a\",\"size\":\"2048x2048\",\"z_index\":2,\"bounding_box\":[0,0,1,1],\"unknown\":{\"keep\":true}}\n\n"
	failed := "event: image_generation.partial_failed\ndata: {\"type\":\"image_generation.partial_failed\",\"image_index\":1,\"error\":{\"code\":\"moderated\"}}\n\n"
	completed := "event: image_generation.completed\ndata: {\"type\":\"image_generation.completed\",\"usage\":{\"generated_images\":1,\"output_tokens\":16384,\"total_tokens\":16384},\"unknown_summary\":7}\n\n"
	seedreamStabilizeURL = func(ctx context.Context, raw string) (string, bool, error) {
		require.Empty(t, w.Body.String(), "no provider data may escape before the complete event is rewritten")
		require.Equal(t, "https://provider.example/a", raw)
		deadline, bounded := ctx.Deadline()
		require.True(t, bounded)
		parentDeadline, _ := c.Request.Context().Deadline()
		require.True(t, deadline.Before(parentDeadline), "sync stream CF transfer caps long parent deadlines")
		require.LessOrEqual(t, time.Until(deadline), 29*time.Second)
		return "cos-token", true, nil
	}
	usage, failure := seedreamImageResponse(c, seedreamResponse(first+failed+completed, "text/event-stream"), info)
	require.Nil(t, failure)
	require.Equal(t, 16384, usage.TotalTokens)
	require.Equal(t, 1.0, info.PriceData.OtherRatios["n"])
	require.Contains(t, w.Body.String(), ": provider comment\nevent: image_generation.partial_succeeded\nid: original-id\nretry: 3000\n")
	require.Contains(t, w.Body.String(), failed+completed)
	require.NotContains(t, w.Body.String(), "https://provider.example/a")
	var jsonLines []string
	for _, line := range strings.Split(strings.Split(w.Body.String(), "\n\n")[0], "\n") {
		if strings.HasPrefix(line, "data:") {
			jsonLines = append(jsonLines, strings.TrimPrefix(line, "data: "))
		}
	}
	payload := strings.Join(jsonLines, "\n")
	require.True(t, gjson.Valid(payload))
	require.Equal(t, "https://api.example/v1/images/proxy?t=cos-token", gjson.Get(payload, "url").String())
	require.Equal(t, int64(2), gjson.Get(payload, "z_index").Int())
	require.True(t, gjson.Get(payload, "unknown.keep").Bool())
	require.Equal(t, "cos-token", c.GetString(service.SyncImageAuditResultContextKey))
}

func TestSeedreamCOSStreamFallbackRetainsOriginalEventAndPartialBilling(t *testing.T) {
	for _, transferFailure := range []bool{false, true} {
		t.Run(map[bool]string{false: "unhandled", true: "failed"}[transferFailure], func(t *testing.T) {
			c, w, info := seedreamDeliveryTest(t, true)
			seedreamStabilizeURL = func(context.Context, string) (string, bool, error) {
				if transferFailure {
					return "", true, errors.New("CF busy")
				}
				return "", false, nil
			}
			body := "id: keep-id\ndata: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://provider.example/a\",\"size\":\"2048x2048\"}\n\n"
			usage, failure := seedreamImageResponse(c, seedreamResponse(body, "text/event-stream"), info)
			require.Nil(t, failure)
			require.NotNil(t, usage)
			require.True(t, strings.HasPrefix(w.Body.String(), body))
			require.Contains(t, w.Body.String(), "seedream_stream_incomplete")
			require.Equal(t, 1.0, info.PriceData.OtherRatios["n"])
			require.True(t, c.GetBool(service.ImageNoRetryKey))
			require.Empty(t, c.GetString(service.SyncImageAuditResultContextKey))
		})
	}
}

func TestSeedreamCOSStreamDuplicateAndMalformedLaterEventsCannotChangeEarlierCharge(t *testing.T) {
	for _, tail := range []string{
		`{"type":"image_generation.partial_succeeded","image_index":0,"url":"https://provider.example/duplicate"}`,
		`{"type":"image_generation.partial_succeeded","image_index":1}`,
		`{"invalid`,
	} {
		t.Run(tail, func(t *testing.T) {
			c, w, info := seedreamDeliveryTest(t, true)
			calls := 0
			seedreamStabilizeURL = func(context.Context, string) (string, bool, error) { calls++; return "first-token", true, nil }
			first := "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://provider.example/a\"}\n\n"
			_, failure := seedreamImageResponse(c, seedreamResponse(first+"data: "+tail+"\n\n", "text/event-stream"), info)
			require.Nil(t, failure)
			require.Equal(t, 1, calls)
			require.Equal(t, 1.0, info.PriceData.OtherRatios["n"])
			require.Contains(t, w.Body.String(), "proxy?t=first-token")
			require.Contains(t, w.Body.String(), "seedream_stream_incomplete")
		})
	}
}

type seedreamDisconnectedWriter struct {
	header http.Header
	writes int
}

func (w *seedreamDisconnectedWriter) Header() http.Header { return w.header }
func (w *seedreamDisconnectedWriter) WriteHeader(int)     {}
func (w *seedreamDisconnectedWriter) Write([]byte) (int, error) {
	w.writes++
	return 0, io.ErrClosedPipe
}
func (w *seedreamDisconnectedWriter) Flush() {}

func TestSeedreamCOSStreamContinuesUsageDrainAfterDisconnect(t *testing.T) {
	c, _, info := seedreamDeliveryTest(t, true)
	disconnected := &seedreamDisconnectedWriter{header: make(http.Header)}
	c, _ = gin.CreateTestContext(disconnected)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil).WithContext(ctx)
	calls := 0
	seedreamStabilizeURL = func(ctx context.Context, raw string) (string, bool, error) { calls++; return "", true, ctx.Err() }
	body := "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://provider.example/a\"}\n\n" +
		"data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":1,\"url\":\"https://provider.example/b\"}\n\n" +
		"data: {\"type\":\"image_generation.completed\",\"usage\":{\"generated_images\":2,\"output_tokens\":99,\"total_tokens\":123}}\n\n"
	usage, failure := seedreamImageResponse(c, seedreamResponse(body, "text/event-stream"), info)
	require.Nil(t, failure)
	require.Equal(t, 2, calls)
	require.Greater(t, disconnected.writes, 0)
	require.Equal(t, 2.0, info.PriceData.OtherRatios["n"])
	require.Equal(t, 123, usage.TotalTokens)
	require.False(t, c.GetBool("seedream_stream_incomplete"))
}

func TestSeedreamCOSStreamBase64IsUnchanged(t *testing.T) {
	c, w, info := seedreamDeliveryTest(t, true)
	body := "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"b64_json\":\"base64-kept\",\"unknown\":true}\n\n" +
		"data: {\"type\":\"image_generation.completed\",\"usage\":{\"generated_images\":1}}\n\n"
	_, failure := seedreamImageResponse(c, seedreamResponse(body, "text/event-stream"), info)
	require.Nil(t, failure)
	require.Equal(t, body, w.Body.String())
	require.Empty(t, c.GetString(service.SyncImageAuditResultContextKey))
}

func TestSeedreamDirectResponseAndStreamNeverPublishBase64(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			c, w, info := seedreamDeliveryTest(t, false)
			c.Request.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
			body := `{"data":[{"b64_json":"hidden-inline","size":"1024x1024"}],"usage":{"generated_images":1}}`
			mime := "application/json"
			if stream {
				body = "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"b64_json\":\"hidden-inline\"}\n\n"
				mime = "text/event-stream"
			}
			usage, err := seedreamImageResponse(c, seedreamResponse(body, mime), info)
			require.Nil(t, usage)
			require.NotNil(t, err)
			require.NotContains(t, w.Body.String(), "hidden-inline")
			require.Empty(t, info.PriceData.OtherRatios)
		})
	}
}

func TestSeedreamDirectDeliverySkipsCOSAndPreservesBytePlusURLsAndLayers(t *testing.T) {
	c, w, info := seedreamDeliveryTest(t, true)
	c.Request.Header.Set(service.DirectImageDeliveryHeader, "direct")
	info.PriceData.ImagePricing = &types.ImagePricing{
		Model: "dola-seedream-5-5-261028", Quality: "layers", OutputCount: 30,
		OutputPrice: .035, OutputTierPrices: map[string]float64{"1K": .02, "2K": .035},
		ReferenceCount: 1, ReferencePrice: .008,
	}
	body := `{"created":789,"data":[{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/bg.png?X-Tos-Expires=86400","size":"1024x1024","output_format":"png","background":"opaque","z_index":0,"bounding_box":{"absolute":[0,0,1024,1024],"normalized":[0,0,1000,1000]},"name":"bg"},{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/fg.png?X-Tos-Expires=86400","size":"1024x1024","output_format":"png","background":"transparent","z_index":1,"name":"fg","text_recognition":{"content":"hello"}}],"usage":{"input_images":1,"generated_images":2,"output_tokens":16384,"total_tokens":16384}}`
	resp := seedreamResponse(body, "application/json")
	resp.Header.Set(service.DirectImageDeliveryHeader, "spoofed")
	// seedreamStabilizeURL defaults to t.Fatal in seedreamDeliveryTest, proving zero COS transfers occur.
	usage, failure := seedreamImageResponse(c, resp, info)
	require.Nil(t, failure)
	require.Equal(t, 16384, usage.TotalTokens)
	require.True(t, info.DirectImageDelivery)
	require.Equal(t, service.ImageDeliveryPreferenceDirect, w.Header().Get(service.DirectImageDeliveryHeader))
	require.Empty(t, c.GetString(service.SyncImageAuditResultContextKey))
	require.JSONEq(t, body, w.Body.String())
	require.InDelta(t, .04, info.PriceData.ModelPrice*info.PriceData.OtherRatios["n"], 1e-12)
}

func TestSeedreamManagedMediaDirectDeliverySkipsCOSAndPreservesBytePlusURLsAndLayers(t *testing.T) {
	c, w, info := seedreamDeliveryTest(t, true)
	c.Request.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	c.Set(service.MediaTaskRefContextKey, "seedream-async-direct-layer-01")
	c.Request.Header.Set(service.DirectImageDeliveryHeader, "direct")
	info.PriceData.ImagePricing = &types.ImagePricing{
		Model: "dola-seedream-5-5-261028", Quality: "layers", OutputCount: 30,
		OutputPrice: .035, OutputTierPrices: map[string]float64{"1K": .02, "2K": .035},
		ReferenceCount: 1, ReferencePrice: .008,
	}
	body := `{"created":789,"data":[{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/bg.png?X-Tos-Expires=86400","size":"1024x1024","output_format":"png","background":"opaque","z_index":0},{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/fg.png?X-Tos-Expires=86400","size":"1024x1024","output_format":"png","background":"transparent","z_index":1}],"usage":{"input_images":1,"generated_images":2,"output_tokens":16384,"total_tokens":16384}}`
	resp := seedreamResponse(body, "application/json")
	usage, failure := seedreamImageResponse(c, resp, info)
	require.Nil(t, failure)
	require.Equal(t, 16384, usage.TotalTokens)
	require.True(t, info.DirectImageDelivery)
	require.Equal(t, service.ImageDeliveryPreferenceDirect, w.Header().Get(service.DirectImageDeliveryHeader))
	require.JSONEq(t, body, w.Body.String())
}

func TestSeedreamDirectDeliveryFallsBackForManagedBase64AndUnsafeURL(t *testing.T) {
	t.Run("explicit managed still transfers to COS", func(t *testing.T) {
		c, w, info := seedreamDeliveryTest(t, true)
		c.Request.Header.Set(service.DirectImageDeliveryHeader, "managed")
		calls := 0
		seedreamStabilizeURL = func(context.Context, string) (string, bool, error) {
			calls++
			return "managed-tok", true, nil
		}
		body := `{"data":[{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/a.png","size":"2048x2048"}],"usage":{"generated_images":1}}`
		_, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
		require.Nil(t, failure)
		require.Equal(t, 1, calls)
		require.False(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceManaged, w.Header().Get(service.DirectImageDeliveryHeader))
		require.Equal(t, "https://api.example/v1/images/proxy?t=managed-tok", gjson.Get(w.Body.String(), "data.0.url").String())
	})

	t.Run("direct header with b64_json marks managed", func(t *testing.T) {
		c, w, info := seedreamDeliveryTest(t, true)
		c.Request.Header.Set(service.DirectImageDeliveryHeader, "direct")
		body := `{"data":[{"b64_json":"aGVsbG8=","size":"1024x1024"}],"usage":{"generated_images":1}}`
		_, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
		require.Nil(t, failure)
		require.False(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceManaged, w.Header().Get(service.DirectImageDeliveryHeader))
		require.Equal(t, body, w.Body.String())
	})

	t.Run("direct header with unsafe URL falls back to managed", func(t *testing.T) {
		c, w, info := seedreamDeliveryTest(t, true)
		c.Request.Header.Set(service.DirectImageDeliveryHeader, "direct")
		body := `{"data":[{"url":"http://127.0.0.1/internal.png","size":"1024x1024"}],"usage":{"generated_images":1}}`
		_, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
		require.Nil(t, failure)
		require.False(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceManaged, w.Header().Get(service.DirectImageDeliveryHeader))
	})
}

func TestSeedreamDirectDeliveryStreamSkipsCOSAndRejectsUnsafeURL(t *testing.T) {
	t.Run("direct stream preserves official URL without COS transfer", func(t *testing.T) {
		c, w, info := seedreamDeliveryTest(t, true)
		c.Request.Header.Set(service.DirectImageDeliveryHeader, "direct")
		streamBody := ": comment\nevent: image_generation.partial_succeeded\nid: ev-1\n" +
			"data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/s0.png?X-Tos-Expires=86400\",\"size\":\"2048x2048\",\"z_index\":0}\n\n" +
			"event: image_generation.completed\n" +
			"data: {\"type\":\"image_generation.completed\",\"usage\":{\"generated_images\":1,\"output_tokens\":100,\"total_tokens\":100}}\n\n"
		// seedreamStabilizeURL is t.Fatal by default, proving 0 COS transfer calls.
		usage, failure := seedreamImageResponse(c, seedreamResponse(streamBody, "text/event-stream"), info)
		require.Nil(t, failure)
		require.Equal(t, 100, usage.TotalTokens)
		require.True(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceDirect, w.Header().Get(service.DirectImageDeliveryHeader))
		require.Equal(t, streamBody, w.Body.String())
		require.Empty(t, c.GetString(service.SyncImageAuditResultContextKey))
	})

	t.Run("direct stream blocks unsafe internal URL before flushing", func(t *testing.T) {
		c, w, info := seedreamDeliveryTest(t, true)
		c.Request.Header.Set(service.DirectImageDeliveryHeader, "direct")
		streamBody := "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://127.0.0.1/secret.png\",\"size\":\"2048x2048\"}\n\n"
		usage, failure := seedreamImageResponse(c, seedreamResponse(streamBody, "text/event-stream"), info)
		require.Nil(t, usage)
		require.NotNil(t, failure)
		require.NotContains(t, w.Body.String(), "127.0.0.1")
		require.Empty(t, w.Header().Get(service.DirectImageDeliveryHeader))
	})

	t.Run("direct stream blocks proxy path and unexpected b64_json before flushing", func(t *testing.T) {
		for _, tc := range []struct {
			name, body string
		}{
			{"proxy-path", "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://alias.example/v1/images/proxy/sub?t=v2.tok\",\"size\":\"2048x2048\"}\n\n"},
			{"b64-event", "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"b64_json\":\"aGVsbG8=\",\"size\":\"2048x2048\"}\n\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, w, info := seedreamDeliveryTest(t, true)
				c.Request.Header.Set(service.DirectImageDeliveryHeader, "direct")
				usage, failure := seedreamImageResponse(c, seedreamResponse(tc.body, "text/event-stream"), info)
				require.Nil(t, usage)
				require.NotNil(t, failure)
				require.Empty(t, w.Body.String())
				require.Empty(t, w.Header().Get(service.DirectImageDeliveryHeader))
			})
		}
	})
}

func TestSeedreamChannelDirectDeliveryAndManagedOverride(t *testing.T) {
	const upstreamURL = "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/channel-direct.png?X-Tos-Expires=86400"
	body := `{"created":789,"data":[{"url":"` + upstreamURL + `","size":"2048x2048"}],"usage":{"generated_images":1}}`

	t.Run("channel media_delivery_mode direct skips COS without request header", func(t *testing.T) {
		c, w, info := seedreamDeliveryTest(t, true)
		info.ChannelMeta = &relaycommon.ChannelMeta{
			ChannelSetting: dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect},
		}
		_, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
		require.Nil(t, failure)
		require.True(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceDirect, w.Header().Get(service.DirectImageDeliveryHeader))
		require.Equal(t, upstreamURL, gjson.Get(w.Body.String(), "data.0.url").String())
	})

	t.Run("explicit managed header overrides channel direct mode", func(t *testing.T) {
		c, w, info := seedreamDeliveryTest(t, true)
		c.Request.Header.Set(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
		info.ChannelMeta = &relaycommon.ChannelMeta{
			ChannelSetting: dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect},
		}
		calls := 0
		seedreamStabilizeURL = func(context.Context, string) (string, bool, error) {
			calls++
			return "managed-override", true, nil
		}
		_, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
		require.Nil(t, failure)
		require.Equal(t, 1, calls)
		require.False(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceManaged, w.Header().Get(service.DirectImageDeliveryHeader))
		require.Equal(t, "https://api.example/v1/images/proxy?t=managed-override", gjson.Get(w.Body.String(), "data.0.url").String())
	})

	t.Run("workbuddy stable-image header overrides channel direct back to COS", func(t *testing.T) {
		c, w, info := seedreamDeliveryTest(t, true)
		c.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")
		info.TokenGroup = "workbuddy"
		info.ChannelMeta = &relaycommon.ChannelMeta{
			ChannelSetting: dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect},
		}
		calls := 0
		seedreamStabilizeURL = func(context.Context, string) (string, bool, error) {
			calls++
			return "workbuddy-stable", true, nil
		}
		_, failure := seedreamImageResponse(c, seedreamResponse(body, "application/json"), info)
		require.Nil(t, failure)
		require.Equal(t, 1, calls)
		require.False(t, info.DirectImageDelivery)
		require.Equal(t, "https://api.example/v1/images/proxy?t=workbuddy-stable", gjson.Get(w.Body.String(), "data.0.url").String())
	})
}
