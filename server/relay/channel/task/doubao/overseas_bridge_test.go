package doubao

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newDirectOverseasDoubaoContext(t *testing.T, baseURL string) (*gin.Context, *relaycommon.RelayInfo, *TaskAdaptor) {
	t.Helper()
	service.InitHttpClient()
	oldOverseas := doubaoIsOverseasEndpoint
	doubaoIsOverseasEndpoint = func(string) bool { return true }
	t.Cleanup(func() { doubaoIsOverseasEndpoint = oldOverseas })

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	info := &relaycommon.RelayInfo{
		OriginModelName: "seedance-2.0-fast",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl:    baseURL,
			ApiKey:            "ark-bearer-only-key",
			UpstreamModelName: "dreamina-seedance-2-0-fast-260128",
			IsModelMapped:     true,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task_direct_1",
		},
	}
	adaptor := &TaskAdaptor{}
	adaptor.Init(info)
	return c, info, adaptor
}

func TestDirectOverseasTaskBridgesCOSOnPreGenerationDownloadTimeoutAndRetriesOnce(t *testing.T) {
	oldBridge := arkAssetOverseasBridgeURL
	oldLookup := arkAssetLookupCachedOverseasURL
	var bridgeCalls int
	arkAssetLookupCachedOverseasURL = func(_ context.Context, _ string) (string, bool) { return "", false }
	arkAssetOverseasBridgeURL = func(_ context.Context, sourceURL string) (string, error) {
		bridgeCalls++
		if strings.Contains(sourceURL, ".cos.ap-guangzhou.myqcloud.com/") {
			return "https://images.beefapi.com/o/direct-r2-token/ref.jpg", nil
		}
		return "", nil
	}
	t.Cleanup(func() {
		arkAssetOverseasBridgeURL = oldBridge
		arkAssetLookupCachedOverseasURL = oldLookup
	})

	var seenURLs []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &payload))
		items := payload["content"].([]any)
		u := items[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
		seenURLs = append(seenURLs, u)
		if strings.Contains(u, ".cos.ap-guangzhou.myqcloud.com/") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=tos: read body err:context deadline exceeded"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"cgt-direct-bridged-ok"}`)
	}))
	defer server.Close()

	c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/a1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "cgt-direct-bridged-ok")
	require.Equal(t, 1, bridgeCalls)
	require.Equal(t, []string{
		"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/a1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1",
		"https://images.beefapi.com/o/direct-r2-token/ref.jpg",
	}, seenURLs)
}

func TestDirectOverseasTaskUsesWarmR2CacheAndNeverBridgesExternalOrNonTimeoutErrors(t *testing.T) {
	t.Run("warm R2 cache rewrites COS URL before first send", func(t *testing.T) {
		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		var bridgeCalls int
		arkAssetLookupCachedOverseasURL = func(_ context.Context, sourceURL string) (string, bool) {
			if strings.Contains(sourceURL, ".cos.ap-guangzhou.myqcloud.com/") {
				return "https://images.beefapi.com/o/direct-warm-token/ref.jpg", true
			}
			return "", false
		}
		arkAssetOverseasBridgeURL = func(_ context.Context, _ string) (string, error) {
			bridgeCalls++
			return "", nil
		}
		t.Cleanup(func() {
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		var seenURLs []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var payload map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &payload))
			items := payload["content"].([]any)
			seenURLs = append(seenURLs, items[0].(map[string]any)["image_url"].(map[string]any)["url"].(string))
			_, _ = io.WriteString(w, `{"id":"cgt-direct-warm"}`)
		}))
		defer server.Close()

		c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/b1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, 0, bridgeCalls)
		require.Equal(t, []string{"https://images.beefapi.com/o/direct-warm-token/ref.jpg"}, seenURLs)
	})

	t.Run("external URL timeout or non-timeout 400 is returned untouched without retry", func(t *testing.T) {
		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		arkAssetLookupCachedOverseasURL = func(_ context.Context, _ string) (string, bool) { return "", false }
		arkAssetOverseasBridgeURL = service.BridgeOverseasReferenceMediaURL
		t.Cleanup(func() {
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		var calls int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=tos: read body err:context deadline exceeded"}}`)
		}))
		defer server.Close()

		c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://third-party.example.com/user-image.png"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Contains(t, string(body), "context deadline exceeded")
		require.Equal(t, 1, calls, "external third-party URLs must never be bridged or retried")
	})

	t.Run("non-timeout 400 on COS URL is returned untouched without bridging or retry", func(t *testing.T) {
		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		var bridgeCalls int
		arkAssetLookupCachedOverseasURL = func(_ context.Context, _ string) (string, bool) { return "", false }
		arkAssetOverseasBridgeURL = func(_ context.Context, _ string) (string, error) {
			bridgeCalls++
			return "https://images.beefapi.com/o/should-not-happen/ref.jpg", nil
		}
		t.Cleanup(func() {
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		var calls int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"The request failed because the input media cannot be processed: [Height must be between 300px and 6000px.]"}}`)
		}))
		defer server.Close()

		c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/c1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Contains(t, string(body), "Height must be between 300px and 6000px")
		require.Equal(t, 0, bridgeCalls)
		require.Equal(t, 1, calls)
	})

	for _, statusCode := range []int{http.StatusRequestTimeout, http.StatusFailedDependency} {
		statusCode := statusCode
		t.Run(http.StatusText(statusCode)+" never bridges or retries create", func(t *testing.T) {
			oldLookup := arkAssetLookupCachedOverseasURL
			oldBridge := arkAssetOverseasBridgeURL
			var bridgeCalls int
			arkAssetLookupCachedOverseasURL = func(_ context.Context, _ string) (string, bool) { return "", false }
			arkAssetOverseasBridgeURL = func(_ context.Context, _ string) (string, error) {
				bridgeCalls++
				return "https://images.beefapi.com/o/must-not-retry/ref.jpg", nil
			}
			t.Cleanup(func() {
				arkAssetLookupCachedOverseasURL = oldLookup
				arkAssetOverseasBridgeURL = oldBridge
			})

			var calls int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(statusCode)
				_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=tos: read body err:context deadline exceeded"}}`)
			}))
			defer server.Close()

			c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
			wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/d1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
			resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, statusCode, resp.StatusCode)
			require.Equal(t, 0, bridgeCalls)
			require.Equal(t, 1, calls, "ambiguous status %d must never issue a second create request", statusCode)
		})
	}

	t.Run("oversized non-bridged 400 body is restored without truncation", func(t *testing.T) {
		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		arkAssetLookupCachedOverseasURL = func(_ context.Context, _ string) (string, bool) { return "", false }
		arkAssetOverseasBridgeURL = func(_ context.Context, _ string) (string, error) { return "", nil }
		t.Cleanup(func() {
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		tailMarker := "TAIL_MARKER_AFTER_1MIB"
		largeBody := `{"error":{"code":"InvalidParameter","message":"` + strings.Repeat("x", doubaoOverseasInspectBodyLimit+128) + tailMarker + `"}}`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, largeBody)
		}))
		defer server.Close()

		c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/e1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		gotBody, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Len(t, gotBody, len(largeBody))
		require.True(t, strings.HasSuffix(string(gotBody), tailMarker+`"}}`))
	})

	t.Run("cached r2 bridge 502 evicts cache and falls back to original COS URL", func(t *testing.T) {
		cosURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/f1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"
		r2URL := "https://media.beeftv.app/o/AQHtg8EdF4vIAaGkKzCyFlbhAAAAAGsO7wAB.k1.deadbeef/file.png"
		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		arkAssetLookupCachedOverseasURL = func(_ context.Context, raw string) (string, bool) {
			if raw == cosURL {
				return r2URL, true
			}
			return "", false
		}
		arkAssetOverseasBridgeURL = func(_ context.Context, _ string) (string, error) {
			t.Fatal("cached 502 fallback should retry original COS URL, not re-bridge")
			return "", nil
		}
		t.Cleanup(func() {
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		var seenURLs []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, readErr := io.ReadAll(r.Body)
			require.NoError(t, readErr)
			u := gjson.GetBytes(raw, "content.0.image_url.url").String()
			seenURLs = append(seenURLs, u)
			if len(seenURLs) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter.DownloadFailed","message":"[Failed to download media from the provided URL. Please check if the link is accessible.] url=`+r2URL+` status code: 502"}}`)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"id":"cgt-recovered-cos"}`)
		}))
		defer server.Close()

		c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + cosURL + `"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, []string{r2URL, cosURL}, seenURLs)
	})

	t.Run("mixed image(COS) + proactively bridged video(R2) keeps video on R2 and bridges remaining image on URL-less timeout", func(t *testing.T) {
		cosImgURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/11111111111111111111111111111111?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"
		cosVidURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/22222222222222222222222222222222?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig2"
		r2ImgURL := "https://media.beeftv.app/o/img-r2/file.png"
		r2VidURL := "https://media.beeftv.app/o/vid-r2/video.mp4"

		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		arkAssetLookupCachedOverseasURL = func(_ context.Context, _ string) (string, bool) { return "", false }
		arkAssetOverseasBridgeURL = func(_ context.Context, raw string) (string, error) {
			switch raw {
			case cosVidURL:
				return r2VidURL, nil
			case cosImgURL:
				return r2ImgURL, nil
			default:
				return "", nil
			}
		}
		var invalidated []string
		t.Cleanup(service.SetOverseasReferenceCacheHooksForTest(nil, func(raw string) {
			invalidated = append(invalidated, raw)
		}))
		t.Cleanup(func() {
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		type pair struct{ img, vid string }
		var seen []pair
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, readErr := io.ReadAll(r.Body)
			require.NoError(t, readErr)
			img := gjson.GetBytes(raw, "content.0.image_url.url").String()
			vid := gjson.GetBytes(raw, "content.1.video_url.url").String()
			seen = append(seen, pair{img: img, vid: vid})
			if img == cosImgURL {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=tos: read body err:context deadline exceeded"}}`)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"id":"cgt-mixed-all-r2-ok"}`)
		}))
		defer server.Close()

		c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + cosImgURL + `"}},{"type":"video_url","role":"reference_video","video_url":{"url":"` + cosVidURL + `"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, []pair{
			{img: cosImgURL, vid: r2VidURL},
			{img: r2ImgURL, vid: r2VidURL},
		}, seen)
		require.Empty(t, invalidated, "healthy proactively bridged video cache must not be evicted when cold COS image times out")
	})

	t.Run("mixed external image + proactively bridged video(R2) preserves R2 video on URL-less timeout", func(t *testing.T) {
		extImgURL := "https://cdn.example.com/external-ref.png"
		cosVidURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/33333333333333333333333333333333?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig3"
		r2VidURL := "https://media.beeftv.app/o/vid-r2-ext/video.mp4"

		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		arkAssetLookupCachedOverseasURL = func(_ context.Context, _ string) (string, bool) { return "", false }
		arkAssetOverseasBridgeURL = func(_ context.Context, raw string) (string, error) {
			if raw == cosVidURL {
				return r2VidURL, nil
			}
			return "", nil
		}
		var invalidated []string
		t.Cleanup(service.SetOverseasReferenceCacheHooksForTest(nil, func(raw string) {
			invalidated = append(invalidated, raw)
		}))
		t.Cleanup(func() {
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		type pair struct{ img, vid string }
		var seen []pair
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, readErr := io.ReadAll(r.Body)
			require.NoError(t, readErr)
			seen = append(seen, pair{
				img: gjson.GetBytes(raw, "content.0.image_url.url").String(),
				vid: gjson.GetBytes(raw, "content.1.video_url.url").String(),
			})
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"[Failed to download media from the provided URL. Please check if the link is accessible.] context deadline exceeded"}}`)
		}))
		defer server.Close()

		c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + extImgURL + `"}},{"type":"video_url","role":"reference_video","video_url":{"url":"` + cosVidURL + `"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		require.Equal(t, []pair{{img: extImgURL, vid: r2VidURL}}, seen, "must not revert healthy R2 video back to COS when an external unbridged ref exists")
		require.Empty(t, invalidated)
	})

	t.Run("mixed cold COS image (bridge fails) + proactively bridged video(R2) preserves R2 video on URL-less timeout", func(t *testing.T) {
		cosImgURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/44444444444444444444444444444444?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig4"
		cosVidURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/55555555555555555555555555555555?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig5"
		r2VidURL := "https://media.beeftv.app/o/vid-r2-coldfail/video.mp4"

		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		arkAssetLookupCachedOverseasURL = func(_ context.Context, _ string) (string, bool) { return "", false }
		arkAssetOverseasBridgeURL = func(_ context.Context, raw string) (string, error) {
			if raw == cosVidURL {
				return r2VidURL, nil
			}
			return "", errors.New("temporary bridge failure")
		}
		var invalidated []string
		t.Cleanup(service.SetOverseasReferenceCacheHooksForTest(nil, func(raw string) {
			invalidated = append(invalidated, raw)
		}))
		t.Cleanup(func() {
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		type pair struct{ img, vid string }
		var seen []pair
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, readErr := io.ReadAll(r.Body)
			require.NoError(t, readErr)
			seen = append(seen, pair{
				img: gjson.GetBytes(raw, "content.0.image_url.url").String(),
				vid: gjson.GetBytes(raw, "content.1.video_url.url").String(),
			})
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"[Failed to download media from the provided URL. Please check if the link is accessible.] context deadline exceeded"}}`)
		}))
		defer server.Close()

		c, info, adaptor := newDirectOverseasDoubaoContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + cosImgURL + `"}},{"type":"video_url","role":"reference_video","video_url":{"url":"` + cosVidURL + `"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		require.Equal(t, []pair{{img: cosImgURL, vid: r2VidURL}}, seen, "must not revert healthy R2 video back to COS when bridging the remaining cold COS image fails")
		require.Empty(t, invalidated)
	})
}
