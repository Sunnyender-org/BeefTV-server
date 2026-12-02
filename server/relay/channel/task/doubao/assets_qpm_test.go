package doubao

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
)

func withFastArkQPMTimings(t *testing.T, spacing, fallbackMaxWait, portraitMaxWait time.Duration) {
	t.Helper()
	oldRetry := arkAssetRetryInterval
	oldPoll := arkAssetPollInterval
	oldSpacing := arkAssetQPMMinSpacing
	oldWindow := arkAssetQPMThrottleWindow
	oldFallbackWait := arkAssetQPMMaxWaitFallback
	oldPortraitWait := arkAssetQPMMaxWaitPortrait
	arkAssetRetryInterval = time.Millisecond
	arkAssetPollInterval = time.Millisecond
	arkAssetQPMMinSpacing = spacing
	arkAssetQPMThrottleWindow = time.Minute
	arkAssetQPMMaxWaitFallback = fallbackMaxWait
	arkAssetQPMMaxWaitPortrait = portraitMaxWait
	t.Cleanup(func() {
		resetArkAssetRegistryForTest()
		arkAssetRetryInterval = oldRetry
		arkAssetPollInterval = oldPoll
		arkAssetQPMMinSpacing = oldSpacing
		arkAssetQPMThrottleWindow = oldWindow
		arkAssetQPMMaxWaitFallback = oldFallbackWait
		arkAssetQPMMaxWaitPortrait = oldPortraitWait
	})
}

func TestDoubaoArkNonPortraitFallsBackToDirectURLOnQPM(t *testing.T) {
	resetArkAssetRegistryForTest()
	withFastArkQPMTimings(t, time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)

	var createCalls atomic.Int32
	var capturedTaskBody string
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-qpm-fb","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
		case "CreateAsset":
			createCalls.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`))
		default:
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			capturedTaskBody = string(raw)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cgt-direct-fallback-1"}`))
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	info.OriginModelName = "seedance-2.0-fast"
	info.UpstreamModelName = "dreamina-seedance-2-0-fast-260128"

	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/scene-1.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/scene-2.png"}}]}`
	resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
	if err != nil {
		t.Fatalf("expected direct URL fallback to succeed on non-portrait QPM exhaustion, got err=%v", err)
	}
	defer resp.Body.Close()

	mu.Lock()
	bodyStr := capturedTaskBody
	mu.Unlock()
	if !strings.Contains(bodyStr, "https://cos.example.com/scene-1.png") || !strings.Contains(bodyStr, "https://cos.example.com/scene-2.png") {
		t.Fatalf("expected direct HTTPS URLs in fallback submission, got %s", bodyStr)
	}
	if strings.Contains(bodyStr, "asset://") {
		t.Fatalf("fallback submission must not contain partial asset:// URLs, got %s", bodyStr)
	}
	if got := createCalls.Load(); got < 1+defaultArkAssetRateLimitRetries {
		t.Fatalf("expected at least %d CreateAsset attempts before fallback, got %d calls", 1+defaultArkAssetRateLimitRetries, got)
	}
}

func TestDoubaoArkNonPortraitWaitsThroughFourQPMRetriesForAsset(t *testing.T) {
	if defaultArkAssetRateLimitRetries != 4 {
		t.Fatalf("expected defaultArkAssetRateLimitRetries == 4, got %d", defaultArkAssetRateLimitRetries)
	}
	if defaultArkAssetQPMMaxWaitFallback != 25*time.Second {
		t.Fatalf("expected defaultArkAssetQPMMaxWaitFallback == 25s, got %v", defaultArkAssetQPMMaxWaitFallback)
	}
	if defaultArkAssetQPMMaxWaitPortrait != 35*time.Second {
		t.Fatalf("expected defaultArkAssetQPMMaxWaitPortrait == 35s (> fallback for portrait headroom), got %v", defaultArkAssetQPMMaxWaitPortrait)
	}

	resetArkAssetRegistryForTest()
	withFastArkQPMTimings(t, time.Millisecond, 200*time.Millisecond, 200*time.Millisecond)

	var createCalls atomic.Int32
	var capturedTaskBody string
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-qpm-wait","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
		case "CreateAsset":
			n := createCalls.Add(1)
			if n <= 4 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Id":"asset-nonportrait-waited-ok"}}`))
		case "GetAsset":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Id":"asset-nonportrait-waited-ok","Status":"Active"}}`))
		default:
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			capturedTaskBody = string(raw)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cgt-nonportrait-waited-ok"}`))
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	info.OriginModelName = "seedance-2.0-fast"
	info.UpstreamModelName = "dreamina-seedance-2-0-fast-260128"

	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/person-scene.png"}}]}`
	resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
	if err != nil {
		t.Fatalf("expected non-portrait model to wait through 4 QPM retries and acquire asset://, got err=%v", err)
	}
	defer resp.Body.Close()

	if got := createCalls.Load(); got != 5 {
		t.Fatalf("expected 5 CreateAsset calls (initial + 4 retries), got %d", got)
	}
	mu.Lock()
	bodyStr := capturedTaskBody
	mu.Unlock()
	if !strings.Contains(bodyStr, "asset://asset-nonportrait-waited-ok") {
		t.Fatalf("expected asset:// URL after waiting through QPM retries, got %s", bodyStr)
	}
}

func TestDoubaoArkPartialSuccessFallsBackWithoutMixingAssetAndHTTPS(t *testing.T) {
	resetArkAssetRegistryForTest()
	withFastArkQPMTimings(t, time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)

	var capturedTaskBody string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-partial","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
		case "CreateAsset":
			var reqBody map[string]any
			_ = common.DecodeJson(r.Body, &reqBody)
			if strings.Contains(strings.ToLower(reqBody["URL"].(string)), "img-1.png") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Id":"asset-partial-1"}}`))
				return
			}
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`))
		case "GetAsset":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Id":"asset-partial-1","Status":"Active"}}`))
		default:
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			capturedTaskBody = string(raw)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cgt-partial-direct"}`))
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	info.OriginModelName = "seedance-2.0-fast"
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/img-1.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/img-2.png"}}]}`
	resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
	if err != nil {
		t.Fatalf("expected direct URL fallback on partial slot QPM failure, got %v", err)
	}
	defer resp.Body.Close()

	mu.Lock()
	bodyStr := capturedTaskBody
	mu.Unlock()
	if strings.Contains(bodyStr, "asset://") {
		t.Fatalf("partial-success fallback must not mix asset:// with https://, got %s", bodyStr)
	}
	if !strings.Contains(bodyStr, "https://cos.example.com/img-1.png") || !strings.Contains(bodyStr, "https://cos.example.com/img-2.png") {
		t.Fatalf("expected both original HTTPS URLs in fallback body, got %s", bodyStr)
	}
}

func TestDoubaoArkDataURLHostedBeforeQPMDirectFallback(t *testing.T) {
	resetArkAssetRegistryForTest()
	withFastArkQPMTimings(t, time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)

	oldHost := arkAssetHostReferenceImage
	arkAssetHostReferenceImage = func(_ context.Context, _ string) (string, error) {
		return "https://cos.example.com/hosted-from-data.png", nil
	}
	t.Cleanup(func() { arkAssetHostReferenceImage = oldHost })

	var capturedTaskBody string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-data","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
		case "CreateAsset":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`))
		default:
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			capturedTaskBody = string(raw)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cgt-data-hosted-direct"}`))
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	info.OriginModelName = "seedance-2.0-fast"
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}`
	resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
	if err != nil {
		t.Fatalf("expected hosted data URL to fall back to COS HTTPS on QPM, got %v", err)
	}
	defer resp.Body.Close()

	mu.Lock()
	bodyStr := capturedTaskBody
	mu.Unlock()
	if strings.Contains(bodyStr, "data:image/") {
		t.Fatalf("fallback submission must replace inline data: URL with COS HTTPS URL, got %s", bodyStr)
	}
	if !strings.Contains(bodyStr, "https://cos.example.com/hosted-from-data.png") {
		t.Fatalf("expected hosted COS URL in fallback body, got %s", bodyStr)
	}
}

func TestDoubaoArkPortraitAndFaceFallbackNeverFallBackToDirectURL(t *testing.T) {
	t.Run("portrait retries 4 times and succeeds with asset", func(t *testing.T) {
		resetArkAssetRegistryForTest()
		withFastArkQPMTimings(t, time.Millisecond, 50*time.Millisecond, 200*time.Millisecond)

		var createCalls atomic.Int32
		var capturedTaskBody string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-portrait-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
			case "CreateAsset":
				n := createCalls.Add(1)
				if n <= 4 {
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Id":"asset-portrait-ok"}}`))
			case "GetAsset":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Id":"asset-portrait-ok","Status":"Active"}}`))
			default:
				raw, _ := io.ReadAll(r.Body)
				capturedTaskBody = string(raw)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"cgt-portrait-ok"}`))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		info.OriginModelName = "seedance-2.0-portrait"
		info.UpstreamModelName = "dreamina-seedance-2-0-260128"

		wire := `{"model":"dreamina-seedance-2-0-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/face.png"}}]}`
		resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
		if err != nil {
			t.Fatalf("expected portrait model to survive 4 QPM retries and succeed, got %v", err)
		}
		defer resp.Body.Close()

		if createCalls.Load() != 5 {
			t.Fatalf("expected 5 CreateAsset calls (initial + 4 portrait retries), got %d", createCalls.Load())
		}
		if !strings.Contains(capturedTaskBody, "asset://asset-portrait-ok") {
			t.Fatalf("expected asset:// URL in portrait submission, got %s", capturedTaskBody)
		}
	})

	t.Run("portrait never falls back to direct URL when QPM stays exhausted", func(t *testing.T) {
		resetArkAssetRegistryForTest()
		withFastArkQPMTimings(t, time.Millisecond, 50*time.Millisecond, 200*time.Millisecond)

		var taskSubmitCalls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-portrait-2","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
			case "CreateAsset":
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`))
			default:
				taskSubmitCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"should-not-happen"}`))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		info.OriginModelName = "seedance-2.5-portrait"
		info.UpstreamModelName = "dreamina-seedance-2-5-260401"

		wire := `{"model":"dreamina-seedance-2-5-260401","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/face-2.png"}}]}`
		_, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
		if err == nil {
			t.Fatalf("expected portrait model to fail when QPM stays exhausted")
		}
		var preSendErr *service.VideoSubmitPreSendError
		if !errors.As(err, &preSendErr) {
			t.Fatalf("expected VideoSubmitPreSendError, got %T (%v)", err, err)
		}
		if preSendErr.Error() != relaycommon.CrowdedTaskPublicMessage {
			t.Fatalf("expected CrowdedTaskPublicMessage, got %q", preSendErr.Error())
		}
		if taskSubmitCalls.Load() != 0 {
			t.Fatalf("portrait model must never fall back to direct task submission, got %d submits", taskSubmitCalls.Load())
		}
	})

	t.Run("non-portrait face-fallback task also requires Ark asset and never falls back to direct URL", func(t *testing.T) {
		resetArkAssetRegistryForTest()
		withFastArkQPMTimings(t, time.Millisecond, 50*time.Millisecond, 200*time.Millisecond)

		var taskSubmitCalls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-facefb","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
			case "CreateAsset":
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`))
			default:
				taskSubmitCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"should-not-happen"}`))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		info.OriginModelName = "seedance-2.0"
		info.UpstreamModelName = "dreamina-seedance-2-0-260128"
		service.SetReservedVideoTask(c, &model.Task{
			PrivateData: model.TaskPrivateData{
				VideoFallbackHistory: []model.VideoFaceFallback{
					{
						ErrorCode: "InputImageSensitiveContentDetected.PrivacyInformation",
					},
				},
			},
		})

		wire := `{"model":"dreamina-seedance-2-0-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/face-fallback.png"}}]}`
		_, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
		if err == nil {
			t.Fatalf("expected face-fallback task to refuse direct URL fallback on QPM")
		}
		if taskSubmitCalls.Load() != 0 {
			t.Fatalf("face-fallback task must never submit raw URLs, got %d submits", taskSubmitCalls.Load())
		}
	})
}

func TestDoubaoArkQPMPacingSerializesMultiRefAndFailsFastOnSaturation(t *testing.T) {
	t.Run("throttled multi-ref request runs sequentially with max 1 in-flight CreateAsset", func(t *testing.T) {
		resetArkAssetRegistryForTest()
		withFastArkQPMTimings(t, 5*time.Millisecond, 500*time.Millisecond, 500*time.Millisecond)

		var inFlight, maxInFlight, createCount atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-seq","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
			case "CreateAsset":
				cur := inFlight.Add(1)
				for {
					prev := maxInFlight.Load()
					if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
				n := createCount.Add(1)
				inFlight.Add(-1)
				w.Header().Set("Content-Type", "application/json")
				payload, _ := common.Marshal(map[string]any{"Result": map[string]any{"Id": "asset-seq-" + string(rune('0'+n))}})
				_, _ = w.Write(payload)
			case "GetAsset":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Status":"Active"}}`))
			default:
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"cgt-seq"}`))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		if !ok {
			t.Fatalf("expected ark asset config")
		}
		globalArkAssetRegistry.noteRateLimited(cfg.accountScopeKey(), arkAssetNow())

		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/s1.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/s2.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/s3.png"}}]}`
		resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
		if err != nil {
			t.Fatalf("expected sequential throttled request to succeed, got %v", err)
		}
		defer resp.Body.Close()

		if maxInFlight.Load() != 1 {
			t.Fatalf("expected max in-flight CreateAsset == 1 while rate-limited, got %d", maxInFlight.Load())
		}
	})

	t.Run("queue wait exceeding maxWait fails fast without advancing nextCreateAt", func(t *testing.T) {
		resetArkAssetRegistryForTest()
		withFastArkQPMTimings(t, 40*time.Millisecond, 50*time.Millisecond, 200*time.Millisecond)

		var createCalls atomic.Int32
		var directSubmits atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-pace","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
			case "CreateAsset":
				createCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Id":"asset-paced-ok"}}`))
			case "GetAsset":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Id":"asset-paced-ok","Status":"Active"}}`))
			default:
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(string(raw), "https://cos.example.com/") {
					directSubmits.Add(1)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"cgt-paced"}`))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		info.OriginModelName = "seedance-2.0-fast"
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		if !ok {
			t.Fatalf("expected ark asset config")
		}
		scopeKey := cfg.accountScopeKey()
		now := arkAssetNow()
		globalArkAssetRegistry.noteRateLimited(scopeKey, now)
		globalArkAssetRegistry.mu.Lock()
		globalArkAssetRegistry.accounts[scopeKey].nextCreateAt = now.Add(100 * time.Millisecond)
		globalArkAssetRegistry.mu.Unlock()

		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/burst-img.png"}}]}`
		resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
		if err != nil {
			t.Fatalf("expected queue-saturated non-portrait request to fall back immediately, got %v", err)
		}
		defer resp.Body.Close()

		if createCalls.Load() != 0 {
			t.Fatalf("expected 0 CreateAsset calls when queue wait exceeds maxWait, got %d", createCalls.Load())
		}
		if directSubmits.Load() != 1 {
			t.Fatalf("expected 1 direct fallback submission, got %d", directSubmits.Load())
		}
		globalArkAssetRegistry.mu.Lock()
		nextAfter := globalArkAssetRegistry.accounts[scopeKey].nextCreateAt
		globalArkAssetRegistry.mu.Unlock()
		if !nextAfter.Equal(now.Add(100 * time.Millisecond)) {
			t.Fatalf("expected saturated reject not to advance nextCreateAt, got delta=%v", nextAfter.Sub(now))
		}
	})
}

func TestDoubaoArkMultiRefPrepCancelNeverProducesEmptyAssetURL(t *testing.T) {
	resetArkAssetRegistryForTest()
	withFastArkQPMTimings(t, time.Millisecond, 200*time.Millisecond, 200*time.Millisecond)

	var taskSubmits atomic.Int32
	reqCtx, cancelReq := context.WithCancel(context.Background())
	defer cancelReq()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-cancel","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
		case "CreateAsset":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Id":"asset-slot-0"}}`))
		case "GetAsset":
			// Cancel request context right as slot 0 becomes active so slot 1 sees cancelled batchCtx.
			cancelReq()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Id":"asset-slot-0","Status":"Active"}}`))
		default:
			taskSubmits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"should-not-submit-empty-asset"}`))
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	c.Request = c.Request.WithContext(reqCtx)
	cfg, ok := adaptor.resolveArkAssetConfig(info)
	if !ok {
		t.Fatalf("expected ark asset config")
	}
	// Force sequential workers=1 so slot 0 succeeds before slot 1 observes batchCtx.Err() != nil.
	globalArkAssetRegistry.noteRateLimited(cfg.accountScopeKey(), arkAssetNow())

	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/c1.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/c2.png"}}]}`
	resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatalf("expected error when request context cancelled mid-batch, must never emit empty asset://")
	}
	if taskSubmits.Load() != 0 {
		t.Fatalf("expected 0 video task submits after mid-batch cancellation, got %d", taskSubmits.Load())
	}
}

func TestDoubaoArkRefCountedFlightCancellation(t *testing.T) {
	t.Run("cancelling only waiter cancels flightCtx immediately", func(t *testing.T) {
		resetArkAssetRegistryForTest()
		flightCancelled := make(chan struct{})
		started := make(chan struct{})

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := globalArkAssetRegistry.doFlight(ctx, "k-solo", func(flightCtx context.Context) (string, error) {
				close(started)
				<-flightCtx.Done()
				close(flightCancelled)
				return "", flightCtx.Err()
			})
			errCh <- err
		}()

		<-started
		cancel()
		select {
		case <-flightCancelled:
		case <-time.After(time.Second):
			t.Fatalf("expected flightCtx to cancel once last waiter exited")
		}
		if err := <-errCh; err == nil {
			t.Fatalf("expected caller error after cancellation")
		}
	})

	t.Run("cancelling one of two shared waiters keeps flight alive for remaining waiter", func(t *testing.T) {
		resetArkAssetRegistryForTest()
		release := make(chan struct{})
		started := make(chan struct{})

		ctx1, cancel1 := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(2)

		var err1, err2 error
		var id2 string
		go func() {
			defer wg.Done()
			_, err1 = globalArkAssetRegistry.doFlight(ctx1, "k-shared", func(flightCtx context.Context) (string, error) {
				close(started)
				select {
				case <-release:
					return "asset-shared-ok", nil
				case <-flightCtx.Done():
					return "", flightCtx.Err()
				}
			})
		}()

		<-started
		go func() {
			defer wg.Done()
			id2, err2 = globalArkAssetRegistry.doFlight(context.Background(), "k-shared", func(flightCtx context.Context) (string, error) {
				t.Errorf("second waiter should share in-flight registration")
				return "", errors.New("unexpected second flight")
			})
		}()

		// Wait until waiter 2 has joined before cancelling waiter 1.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			globalArkAssetRegistry.mu.Lock()
			f := globalArkAssetRegistry.flights["k-shared"]
			w := 0
			if f != nil {
				w = f.waiters
			}
			globalArkAssetRegistry.mu.Unlock()
			if w == 2 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		cancel1()
		time.Sleep(15 * time.Millisecond)
		close(release)
		wg.Wait()

		if err1 == nil {
			t.Fatalf("expected cancelled waiter 1 to receive error")
		}
		if err2 != nil || id2 != "asset-shared-ok" {
			t.Fatalf("expected remaining waiter 2 to succeed with asset-shared-ok, got id=%q err=%v", id2, err2)
		}
	})
}

func TestDoubaoArkNonRateLimitErrorNeverFallsBackToDirectURL(t *testing.T) {
	cases := []struct {
		name        string
		wire        string
		createCode  string
		createMsg   string
		wantContain string
	}{
		{
			name:        "client asset:// rejected without fallback",
			wire:        `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"asset://external-id"}}]}`,
			wantContain: "@图片1",
		},
		{
			name:        "moderation failure rejected without fallback",
			wire:        `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/bad-face.png"}}]}`,
			createCode:  "ContentModerationFailed",
			createMsg:   "Input image contains sensitive portrait content",
			wantContain: "@图片1",
		},
		{
			name:        "download failure rejected without fallback",
			wire:        `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/missing.png"}}]}`,
			createCode:  "DownloadFailed",
			createMsg:   "Failed to download media: HTTP 404 Not Found",
			wantContain: "@图片1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetArkAssetRegistryForTest()
			withFastArkQPMTimings(t, time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)

			var taskSubmits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Query().Get("Action") {
				case "ListAssetGroups":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-nofb","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
				case "CreateAsset":
					w.WriteHeader(http.StatusBadRequest)
					payload, _ := common.Marshal(map[string]any{
						"ResponseMetadata": map[string]any{
							"Error": map[string]any{
								"Code":    tc.createCode,
								"Message": tc.createMsg,
							},
						},
					})
					_, _ = w.Write(payload)
				default:
					taskSubmits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"id":"should-not-submit"}`))
				}
			}))
			defer server.Close()

			c, info, adaptor := newArkAssetTestContext(t, server.URL)
			info.OriginModelName = "seedance-2.0-fast"
			_, err := adaptor.DoRequest(c, info, bytes.NewBufferString(tc.wire))
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantContain) {
				t.Fatalf("expected error containing %q, got %q", tc.wantContain, err.Error())
			}
			if taskSubmits.Load() != 0 {
				t.Fatalf("expected 0 direct fallback submits for %s, got %d", tc.name, taskSubmits.Load())
			}
		})
	}
}

func TestDoubaoArkPersistentQuotaExceededFallsBackToDirectURLForNonPortrait(t *testing.T) {
	resetArkAssetRegistryForTest()
	withFastArkQPMTimings(t, time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)
	oldCool := arkAssetRemoteReclaimCooldown
	arkAssetRemoteReclaimCooldown = time.Minute
	t.Cleanup(func() { arkAssetRemoteReclaimCooldown = oldCool })

	var directSubmits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-full","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
		case "ListAssets":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"asset-manual","GroupId":"grp-full","Name":"manual-user-asset","Status":"Active"}]}}`))
		case "CreateAsset":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaSharedPoolExceeded","Message":"You have exceeded the shared pool for projects."}}}`))
		default:
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), "https://cos.example.com/mini-ref.png") {
				directSubmits.Add(1)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cgt-mini-direct"}`))
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	info.OriginModelName = "seedance-2.0-mini"
	wire := `{"model":"dreamina-seedance-2-0-mini-260615","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/mini-ref.png"}}]}`
	resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
	if err != nil {
		t.Fatalf("expected non-portrait model to fall back when quota remains exhausted after reclaim, got %v", err)
	}
	defer resp.Body.Close()

	if directSubmits.Load() != 1 {
		t.Fatalf("expected 1 direct fallback submit, got %d", directSubmits.Load())
	}
}

func TestDoubaoArkReserveCreateSlotBehavior(t *testing.T) {
	resetArkAssetRegistryForTest()
	withFastArkQPMTimings(t, 25*time.Millisecond, 500*time.Millisecond, 500*time.Millisecond)

	scopeKey := "ap-southeast-1\x00test-ak"

	// 1. Healthy (non-throttled) account returns immediately with zero delay.
	startHealthy := time.Now()
	if waited, err := globalArkAssetRegistry.reserveCreateSlot(context.Background(), scopeKey, 500*time.Millisecond); err != nil || waited != 0 {
		t.Fatalf("healthy slot failed: waited=%v err=%v", waited, err)
	}
	if time.Since(startHealthy) >= 15*time.Millisecond {
		t.Fatalf("expected healthy account to incur zero pacing delay")
	}

	// 2. Cancelled context returns immediately without advancing nextCreateAt.
	now := arkAssetNow()
	globalArkAssetRegistry.noteRateLimited(scopeKey, now)
	globalArkAssetRegistry.mu.Lock()
	expectedNext := globalArkAssetRegistry.accounts[scopeKey].nextCreateAt
	globalArkAssetRegistry.mu.Unlock()

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := globalArkAssetRegistry.reserveCreateSlot(cancelledCtx, scopeKey, 500*time.Millisecond); err == nil {
		t.Fatalf("expected cancelled ctx to fail reserveCreateSlot")
	}
	globalArkAssetRegistry.mu.Lock()
	gotNext := globalArkAssetRegistry.accounts[scopeKey].nextCreateAt
	globalArkAssetRegistry.mu.Unlock()
	if !gotNext.Equal(expectedNext) {
		t.Fatalf("cancelled ctx must not advance nextCreateAt")
	}

	// 2b. Queue wait exceeding ctx remaining deadline fails fast with saturation
	// without advancing nextCreateAt.
	globalArkAssetRegistry.mu.Lock()
	deadlineNext := arkAssetNow().Add(80 * time.Millisecond)
	globalArkAssetRegistry.accounts[scopeKey].nextCreateAt = deadlineNext
	globalArkAssetRegistry.mu.Unlock()

	shortCtx, shortCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer shortCancel()
	if _, err := globalArkAssetRegistry.reserveCreateSlot(shortCtx, scopeKey, 500*time.Millisecond); !errors.Is(err, errArkCreateQueueSaturated) {
		t.Fatalf("expected errArkCreateQueueSaturated when wait exceeds ctx deadline, got %v", err)
	}
	globalArkAssetRegistry.mu.Lock()
	afterDeadlineNext := globalArkAssetRegistry.accounts[scopeKey].nextCreateAt
	globalArkAssetRegistry.accounts[scopeKey].nextCreateAt = arkAssetNow().Add(arkAssetQPMMinSpacing)
	globalArkAssetRegistry.mu.Unlock()
	if !afterDeadlineNext.Equal(deadlineNext) {
		t.Fatalf("ctx deadline saturation must not advance nextCreateAt")
	}

	// 3. Throttled calls are spaced by arkAssetQPMMinSpacing.
	start := time.Now()
	if _, err := globalArkAssetRegistry.reserveCreateSlot(context.Background(), scopeKey, 500*time.Millisecond); err != nil {
		t.Fatalf("first slot failed: %v", err)
	}
	if _, err := globalArkAssetRegistry.reserveCreateSlot(context.Background(), scopeKey, 500*time.Millisecond); err != nil {
		t.Fatalf("second slot failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("expected two paced slots after noteRateLimited to take at least ~50ms, took %v", elapsed)
	}

	// 4. Expired throttle window returns to zero delay immediately.
	globalArkAssetRegistry.mu.Lock()
	globalArkAssetRegistry.accounts[scopeKey].rateLimitedUntil = arkAssetNow().Add(-time.Second)
	globalArkAssetRegistry.accounts[scopeKey].nextCreateAt = arkAssetNow().Add(time.Minute)
	globalArkAssetRegistry.mu.Unlock()

	startExpired := time.Now()
	if _, err := globalArkAssetRegistry.reserveCreateSlot(context.Background(), scopeKey, 10*time.Millisecond); err != nil {
		t.Fatalf("expired window should not wait or fail, got %v", err)
	}
	if time.Since(startExpired) >= 15*time.Millisecond {
		t.Fatalf("expected expired throttle window to incur zero delay")
	}
}

func TestDoubaoArkCumulativeQPMWaitAndPrepDeadlineFallback(t *testing.T) {
	t.Run("cumulative queue wait is bounded across retries instead of resetting per attempt", func(t *testing.T) {
		resetArkAssetRegistryForTest()
		withFastArkQPMTimings(t, 10*time.Millisecond, 30*time.Millisecond, 50*time.Millisecond)

		var createCalls atomic.Int32
		var directSubmits atomic.Int32
		var scopeKey string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-cumul","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
			case "CreateAsset":
				createCalls.Add(1)
				// Simulate competing traffic keeping queue wait at ~20ms before the next retry.
				globalArkAssetRegistry.mu.Lock()
				if st := globalArkAssetRegistry.accounts[scopeKey]; st != nil {
					st.nextCreateAt = arkAssetNow().Add(20 * time.Millisecond)
				}
				globalArkAssetRegistry.mu.Unlock()
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`))
			default:
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(string(raw), "https://cos.example.com/cumul-ref.png") {
					directSubmits.Add(1)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"cgt-cumul-direct"}`))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		info.OriginModelName = "seedance-2.0-fast"
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		if !ok {
			t.Fatalf("expected ark asset config")
		}
		scopeKey = cfg.accountScopeKey()
		now := arkAssetNow()
		globalArkAssetRegistry.noteRateLimited(scopeKey, now)
		globalArkAssetRegistry.mu.Lock()
		globalArkAssetRegistry.accounts[scopeKey].nextCreateAt = now.Add(22 * time.Millisecond)
		globalArkAssetRegistry.mu.Unlock()

		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/cumul-ref.png"}}]}`
		resp, err := adaptor.DoRequest(c, info, bytes.NewBufferString(wire))
		if err != nil {
			t.Fatalf("expected cumulative queue budget exhaustion to fall back cleanly to direct URL, got %v", err)
		}
		defer resp.Body.Close()

		if directSubmits.Load() != 1 {
			t.Fatalf("expected 1 direct URL fallback submit, got %d", directSubmits.Load())
		}
		// Attempt 0 consumes ~22ms of the 30ms cumulative budget; attempt 1 sees ~20ms > ~8ms
		// remaining and stops immediately rather than executing all 5 attempts.
		if got := createCalls.Load(); got != 1 {
			t.Fatalf("expected cumulative queue budget to stop after 1 CreateAsset attempt, got %d", got)
		}
	})

	t.Run("prep deadline during QPM retry falls back cleanly for non-portrait and surfaces crowded error for portrait", func(t *testing.T) {
		resetArkAssetRegistryForTest()
		withFastArkQPMTimings(t, time.Millisecond, 200*time.Millisecond, 200*time.Millisecond)
		oldPrep := arkAssetPrepTimeout
		arkAssetPrepTimeout = 30 * time.Millisecond
		t.Cleanup(func() {
			resetArkAssetRegistryForTest()
			arkAssetPrepTimeout = oldPrep
		})

		var directSubmits atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"Result":{"Items":[{"Id":"grp-prep-qpm","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`))
			case "CreateAsset":
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`))
			default:
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(string(raw), "https://cos.example.com/") {
					directSubmits.Add(1)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"cgt-prep-qpm-direct"}`))
			}
		}))
		defer server.Close()

		// Non-portrait: retry backoff (4*15ms = 60ms) exceeds prepCtx (30ms) while
		// client request context stays alive -> must fall back cleanly to direct URL.
		c1, info1, adaptor1 := newArkAssetTestContext(t, server.URL)
		arkAssetRetryInterval = 15 * time.Millisecond
		info1.OriginModelName = "seedance-2.0-fast"
		wire1 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/prep-qpm-1.png"}}]}`
		resp1, err := adaptor1.DoRequest(c1, info1, bytes.NewBufferString(wire1))
		if err != nil {
			t.Fatalf("expected non-portrait QPM prep deadline to fall back cleanly to direct URL, got %v", err)
		}
		_ = resp1.Body.Close()
		if directSubmits.Load() != 1 {
			t.Fatalf("expected 1 direct fallback submit for non-portrait, got %d", directSubmits.Load())
		}

		// Portrait: prep deadline during QPM retry must surface CrowdedTaskPublicMessage
		// and never submit raw URLs.
		c2, info2, adaptor2 := newArkAssetTestContext(t, server.URL)
		arkAssetRetryInterval = 15 * time.Millisecond
		info2.OriginModelName = "seedance-2.0-portrait"
		wire2 := `{"model":"dreamina-seedance-2-0-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/prep-qpm-portrait.png"}}]}`
		_, err = adaptor2.DoRequest(c2, info2, bytes.NewBufferString(wire2))
		if err == nil {
			t.Fatalf("expected portrait QPM prep deadline to fail without direct fallback")
		}
		if err.Error() != relaycommon.CrowdedTaskPublicMessage {
			t.Fatalf("expected CrowdedTaskPublicMessage for portrait QPM prep deadline, got %q", err.Error())
		}
		if directSubmits.Load() != 1 {
			t.Fatalf("portrait must never trigger direct fallback, got %d submits", directSubmits.Load())
		}

		// Client disconnect (reqCtx cancelled) during QPM retry must NEVER fall back.
		c3, info3, adaptor3 := newArkAssetTestContext(t, server.URL)
		arkAssetRetryInterval = 15 * time.Millisecond
		reqCtx, cancelReq := context.WithCancel(context.Background())
		c3.Request = c3.Request.WithContext(reqCtx)
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancelReq()
		}()
		info3.OriginModelName = "seedance-2.0-fast"
		wire3 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/prep-qpm-cancel.png"}}]}`
		_, err = adaptor3.DoRequest(c3, info3, bytes.NewBufferString(wire3))
		if err == nil {
			t.Fatalf("expected cancelled client request to fail without direct fallback")
		}
		if directSubmits.Load() != 1 {
			t.Fatalf("cancelled client request must never submit direct fallback, got %d submits", directSubmits.Load())
		}
	})
}
