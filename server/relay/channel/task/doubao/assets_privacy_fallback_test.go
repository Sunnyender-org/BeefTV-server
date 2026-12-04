package doubao

import (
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
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newPrivacyFallbackTestContext(t *testing.T, baseURL, mode string) (*gin.Context, *relaycommon.RelayInfo, *TaskAdaptor) {
	t.Helper()
	c, info, adaptor := newArkAssetTestContext(t, baseURL)
	info.OriginModelName = "seedance-2.0-fast"
	info.UpstreamModelName = "dreamina-seedance-2-0-fast-260128"
	info.ChannelSetting.SeedanceArkAssetMode = mode
	adaptor.Init(info)
	return c, info, adaptor
}

func TestPrivacyFallbackDirectHTTPSSucceedsWithZeroCreateAssetCalls(t *testing.T) {
	var createAssetCalls atomic.Int32
	var submitBodies []string
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			submitBodies = append(submitBodies, string(raw))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"cgt-direct-200"}`)
			return
		}
		createAssetCalls.Add(1)
		t.Errorf("unexpected control-plane call Action=%s", r.URL.Query().Get("Action"))
	}))
	defer server.Close()

	c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/landscape.png"}}]}`

	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	taskID, taskData, taskErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, taskErr)
	require.Equal(t, "cgt-direct-200", taskID)
	require.Contains(t, string(taskData), "cgt-direct-200")
	require.Equal(t, int32(0), createAssetCalls.Load())
	mu.Lock()
	require.Len(t, submitBodies, 1)
	require.Contains(t, submitBodies[0], "https://cos.example.com/landscape.png")
	require.NotContains(t, submitBodies[0], "asset://")
	mu.Unlock()
}

func TestPrivacyFallbackRegistersAssetAndResubmitsOnceForAllPrivacyCodes(t *testing.T) {
	privacyCodes := []string{
		"InputSensitiveContentDetected.PrivacyInformation",
		"InputImageSensitiveContentDetected.PrivacyInformation",
		"InputVideoSensitiveContentDetected.PrivacyInformation",
	}

	for _, code := range privacyCodes {
		t.Run(code, func(t *testing.T) {
			var mu sync.Mutex
			var actions []string
			var submitURLs []string
			var sawSkipStrategy bool

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v3/contents/generations/tasks" {
					var payload map[string]any
					require.NoError(t, common.DecodeJson(r.Body, &payload))
					items := payload["content"].([]any)
					mediaItem := items[0].(map[string]any)
					var refURL string
					if img, ok := mediaItem["image_url"].(map[string]any); ok {
						refURL = img["url"].(string)
					} else if vid, ok := mediaItem["video_url"].(map[string]any); ok {
						refURL = vid["url"].(string)
					}
					mu.Lock()
					actions = append(actions, "CreateVideoTask")
					submitURLs = append(submitURLs, refURL)
					mu.Unlock()
					if !strings.HasPrefix(refURL, "asset://") {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, `{"error":{"code":"`+code+`","message":"The request failed because the input may contain a real person.","type":"BadRequest"}}`)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"id":"cgt-asset-fallback-ok"}`)
					return
				}

				action := r.URL.Query().Get("Action")
				var body map[string]any
				require.NoError(t, common.DecodeJson(r.Body, &body))
				mu.Lock()
				actions = append(actions, action)
				mu.Unlock()
				switch action {
				case "ListAssetGroups":
					_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-pf","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
				case "CreateAsset":
					mod, _ := body["Moderation"].(map[string]any)
					if mod != nil && mod["Strategy"] == "Skip" {
						mu.Lock()
						sawSkipStrategy = true
						mu.Unlock()
					}
					_, _ = io.WriteString(w, `{"Result":{"Id":"asset-pf-1"}}`)
				case "GetAsset":
					_, _ = io.WriteString(w, `{"Result":{"Id":"asset-pf-1","Status":"Active"}}`)
				default:
					t.Fatalf("unexpected control action %s", action)
				}
			}))
			defer server.Close()

			c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
			wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/person.png"}}]}`
			if strings.Contains(code, "Video") {
				wire = `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://cos.example.com/person.mp4"}}]}`
			}

			resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode)

			taskID, _, taskErr := adaptor.DoResponse(c, resp, info)
			require.Nil(t, taskErr)
			require.Equal(t, "cgt-asset-fallback-ok", taskID)

			mu.Lock()
			require.True(t, sawSkipStrategy, "CreateAsset must request Moderation.Strategy=Skip")
			require.Equal(t, []string{"CreateVideoTask", "ListAssetGroups", "CreateAsset", "GetAsset", "CreateVideoTask"}, actions)
			require.Len(t, submitURLs, 2)
			require.True(t, strings.HasPrefix(submitURLs[0], "https://cos.example.com/person."))
			require.Equal(t, "asset://asset-pf-1", submitURLs[1])
			mu.Unlock()
		})
	}
}

func TestPrivacyFallbackWarmLRUHitSkipsCreateAssetAnd400RoundTrip(t *testing.T) {
	var createAssetCalls atomic.Int32
	var submitURLs []string
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			var payload map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &payload))
			items := payload["content"].([]any)
			u := items[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
			mu.Lock()
			submitURLs = append(submitURLs, u)
			mu.Unlock()
			if !strings.HasPrefix(u, "asset://") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"real person detected"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"cgt-warm-ok"}`)
			return
		}
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-warm","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			createAssetCalls.Add(1)
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-warm-1"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-warm-1","Status":"Active"}}`)
		}
	}))
	defer server.Close()

	c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
	wire1 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/actor.png?q-signature=sig1"}}]}`
	resp1, err := adaptor.DoRequest(c, info, strings.NewReader(wire1))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp1.StatusCode)
	_ = resp1.Body.Close()
	require.Equal(t, int32(1), createAssetCalls.Load())

	// Second request with a re-signed URL for the same image hits warm LRU with
	// zero CreateAsset RPCs and zero 400 round-trips.
	mu.Lock()
	submitURLs = nil
	mu.Unlock()
	wire2 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/actor.png?q-signature=sig2"}}]}`
	resp2, err := adaptor.DoRequest(c, info, strings.NewReader(wire2))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	_ = resp2.Body.Close()

	require.Equal(t, int32(1), createAssetCalls.Load(), "second request must not call CreateAsset")
	mu.Lock()
	require.Equal(t, []string{"asset://asset-warm-1"}, submitURLs)
	mu.Unlock()
}

func TestPrivacyFallbackEvictsStaleCachedAssetAndRecovers(t *testing.T) {
	t.Run("stale asset evicted and direct HTTPS retry succeeds", func(t *testing.T) {
		var createAssetCalls atomic.Int32
		var submitURLs []string
		var mu sync.Mutex

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				var payload map[string]any
				require.NoError(t, common.DecodeJson(r.Body, &payload))
				u := payload["content"].([]any)[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
				mu.Lock()
				submitURLs = append(submitURLs, u)
				mu.Unlock()
				if u == "asset://asset-stale-1" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"The parameter content[0].image_url.url is not valid: asset asset-stale-1 not found"}}`)
					return
				}
				_, _ = io.WriteString(w, `{"id":"cgt-stale-direct-ok"}`)
				return
			}
			createAssetCalls.Add(1)
		}))
		defer server.Close()

		c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		require.True(t, ok)
		scopeKey := cfg.accountScopeKey()
		imgURL := "https://cos.example.com/stale-direct.png"
		identityKey := arkAssetIdentityKey("Image", imgURL)
		globalArkAssetRegistry.putAsset(scopeKey, identityKey, "asset-stale-1", 10, arkAssetNow())

		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + imgURL + `"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		_ = resp.Body.Close()
		require.Contains(t, string(body), "cgt-stale-direct-ok")

		require.Equal(t, int32(0), createAssetCalls.Load())
		_, stillCached := globalArkAssetRegistry.getAsset(scopeKey, identityKey, arkAssetNow())
		require.False(t, stillCached, "stale cached asset must be evicted from LRU")
		mu.Lock()
		require.Equal(t, []string{"asset://asset-stale-1", imgURL}, submitURLs)
		mu.Unlock()
	})

	t.Run("stale asset evicted then raw HTTPS privacy rejection re-registers fresh asset", func(t *testing.T) {
		var createAssetCalls atomic.Int32
		var submitURLs []string
		var mu sync.Mutex

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				var payload map[string]any
				require.NoError(t, common.DecodeJson(r.Body, &payload))
				u := payload["content"].([]any)[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
				mu.Lock()
				submitURLs = append(submitURLs, u)
				mu.Unlock()
				switch u {
				case "asset://asset-expired-old":
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"code":"ResourceNotFound.Asset","message":"asset does not exist or has expired"}}`)
					return
				case "asset://asset-fresh-new":
					_, _ = io.WriteString(w, `{"id":"cgt-reregistered-ok"}`)
					return
				default:
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"real person detected"}}`)
					return
				}
			}
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-re","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "CreateAsset":
				createAssetCalls.Add(1)
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-fresh-new"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-fresh-new","Status":"Active"}}`)
			}
		}))
		defer server.Close()

		c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		require.True(t, ok)
		scopeKey := cfg.accountScopeKey()
		imgURL := "https://cos.example.com/stale-person.png"
		identityKey := arkAssetIdentityKey("Image", imgURL)
		globalArkAssetRegistry.putAsset(scopeKey, identityKey, "asset-expired-old", 10, arkAssetNow())

		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + imgURL + `"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		_ = resp.Body.Close()
		require.Contains(t, string(body), "cgt-reregistered-ok")

		require.Equal(t, int32(1), createAssetCalls.Load())
		freshID, ok := globalArkAssetRegistry.getAsset(scopeKey, identityKey, arkAssetNow())
		require.True(t, ok)
		require.Equal(t, "asset-fresh-new", freshID)
		mu.Lock()
		require.Equal(t, []string{"asset://asset-expired-old", imgURL, "asset://asset-fresh-new"}, submitURLs)
		mu.Unlock()
	})
}

func TestPrivacyFallbackReturnsOriginal400WhenCreateAssetFails(t *testing.T) {
	cases := []struct {
		name           string
		createStatus   int
		createRespBody string
	}{
		{
			name:           "QuotaWriteQPMExceeded",
			createStatus:   http.StatusTooManyRequests,
			createRespBody: `{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later"}}}`,
		},
		{
			name:           "ControlPlane500",
			createStatus:   http.StatusInternalServerError,
			createRespBody: `internal server error`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withFastArkQPMTimings(t, time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)
			origBody := `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input may contain a real person.","param":"content[0]","type":"BadRequest"}}`
			var submitCount atomic.Int32
			var createCalls atomic.Int32

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v3/contents/generations/tasks" {
					submitCount.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, origBody)
					return
				}
				switch r.URL.Query().Get("Action") {
				case "ListAssetGroups":
					_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-fail","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
				case "CreateAsset":
					createCalls.Add(1)
					w.WriteHeader(tc.createStatus)
					_, _ = io.WriteString(w, tc.createRespBody)
				}
			}))
			defer server.Close()

			c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
			wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/person-qpm.png"}}]}`

			resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
			require.NoError(t, err, "must return original 400 response, not a 500 pre-send error")
			require.NotNil(t, resp)
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			gotBody, readErr := io.ReadAll(resp.Body)
			require.NoError(t, readErr)
			_ = resp.Body.Close()

			require.Equal(t, origBody, string(gotBody), "original 400 PrivacyInformation JSON body must remain intact")
			require.Equal(t, int32(1), submitCount.Load(), "must not resubmit when CreateAsset failed")
			require.GreaterOrEqual(t, createCalls.Load(), int32(1))
		})
	}
}

func TestPrivacyFallbackDoesNotCallCreateAssetOnNonPrivacyErrors(t *testing.T) {
	cases := []struct {
		name       string
		statusCode int
		respBody   string
	}{
		{
			name:       "400 InvalidParameter",
			statusCode: http.StatusBadRequest,
			respBody:   `{"error":{"code":"InvalidParameter","message":"duration must be between 4 and 12","type":"BadRequest"}}`,
		},
		{
			name:       "429 TooManyRequests",
			statusCode: http.StatusTooManyRequests,
			respBody:   `{"error":{"code":"RateLimitExceeded","message":"too many requests"}}`,
		},
		{
			name:       "500 InternalServerError",
			statusCode: http.StatusInternalServerError,
			respBody:   `{"error":{"code":"InternalError","message":"upstream busy"}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var createCalls atomic.Int32
			var submitCount atomic.Int32

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v3/contents/generations/tasks" {
					submitCount.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.statusCode)
					_, _ = io.WriteString(w, tc.respBody)
					return
				}
				createCalls.Add(1)
			}))
			defer server.Close()

			c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
			wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/normal.png"}}]}`

			resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
			require.NoError(t, err)
			require.Equal(t, tc.statusCode, resp.StatusCode)
			body, readErr := io.ReadAll(resp.Body)
			require.NoError(t, readErr)
			_ = resp.Body.Close()

			require.Equal(t, tc.respBody, string(body))
			require.Equal(t, int32(1), submitCount.Load())
			require.Equal(t, int32(0), createCalls.Load())
		})
	}
}

func TestPrivacyFallbackPortraitModelRegistersAssetUpFront(t *testing.T) {
	var submitURLs []string
	var createAssetCalls atomic.Int32
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			var payload map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &payload))
			u := payload["content"].([]any)[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
			mu.Lock()
			submitURLs = append(submitURLs, u)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"id":"cgt-portrait-upfront"}`)
			return
		}
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-portrait","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			createAssetCalls.Add(1)
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-portrait-1"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-portrait-1","Status":"Active"}}`)
		}
	}))
	defer server.Close()

	c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
	info.OriginModelName = "seedance-2.0-portrait"
	wire := `{"model":"dreamina-seedance-2-0-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/portrait.png"}}]}`

	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	require.Equal(t, int32(1), createAssetCalls.Load())
	mu.Lock()
	require.Equal(t, []string{"asset://asset-portrait-1"}, submitURLs, "portrait model must skip direct HTTPS and submit asset:// up front")
	mu.Unlock()
}

func TestPrivacyFallbackCrossChannelFaceFallbackTaskRegistersAssetUpFront(t *testing.T) {
	var submitURLs []string
	var createAssetCalls atomic.Int32
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			var payload map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &payload))
			u := payload["content"].([]any)[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
			mu.Lock()
			submitURLs = append(submitURLs, u)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"id":"cgt-face-fb-upfront"}`)
			return
		}
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-fb","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			createAssetCalls.Add(1)
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-fb-1"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-fb-1","Status":"Active"}}`)
		}
	}))
	defer server.Close()

	c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
	service.SetReservedVideoTask(c, &model.Task{
		PrivateData: model.TaskPrivateData{
			VideoFallbackHistory: []model.VideoFaceFallback{
				{ErrorCode: "InputImageSensitiveContentDetected.PrivacyInformation"},
			},
		},
	})
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/routed-face.png"}}]}`

	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	require.Equal(t, int32(1), createAssetCalls.Load())
	mu.Lock()
	require.Equal(t, []string{"asset://asset-fb-1"}, submitURLs)
	mu.Unlock()
}

func TestPrivacyFallbackStopsAfterSingleAssetRetryOnPersistentPrivacy400(t *testing.T) {
	var submitURLs []string
	var createAssetCalls atomic.Int32
	var mu sync.Mutex
	retry400Body := `{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"still rejected with asset"}}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			var payload map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &payload))
			u := payload["content"].([]any)[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
			mu.Lock()
			submitURLs = append(submitURLs, u)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			if strings.HasPrefix(u, "asset://") {
				_, _ = io.WriteString(w, retry400Body)
			} else {
				_, _ = io.WriteString(w, `{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"direct rejected"}}`)
			}
			return
		}
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-once","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			createAssetCalls.Add(1)
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-still-400"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-still-400","Status":"Active"}}`)
		}
	}))
	defer server.Close()

	c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/blocked.png"}}]}`

	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	body, readErr := io.ReadAll(resp.Body)
	require.NoError(t, readErr)
	_ = resp.Body.Close()

	require.Equal(t, retry400Body, string(body))
	require.Equal(t, int32(1), createAssetCalls.Load())
	mu.Lock()
	require.Equal(t, []string{"https://cos.example.com/blocked.png", "asset://asset-still-400"}, submitURLs, "must stop after exactly 1 asset:// retry (2 submits total)")
	mu.Unlock()
}

func TestDefaultAndAlwaysModePreserveUpFrontCreateAssetBehavior(t *testing.T) {
	for _, mode := range []string{"", dto.SeedanceArkAssetModeAlways} {
		label := mode
		if label == "" {
			label = "empty_default"
		}
		t.Run(label, func(t *testing.T) {
			var submitURLs []string
			var createAssetCalls atomic.Int32
			var mu sync.Mutex

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v3/contents/generations/tasks" {
					var payload map[string]any
					require.NoError(t, common.DecodeJson(r.Body, &payload))
					u := payload["content"].([]any)[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
					mu.Lock()
					submitURLs = append(submitURLs, u)
					mu.Unlock()
					_, _ = io.WriteString(w, `{"id":"cgt-always-ok"}`)
					return
				}
				switch r.URL.Query().Get("Action") {
				case "ListAssetGroups":
					_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-always","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
				case "CreateAsset":
					createAssetCalls.Add(1)
					_, _ = io.WriteString(w, `{"Result":{"Id":"asset-always-1"}}`)
				case "GetAsset":
					_, _ = io.WriteString(w, `{"Result":{"Id":"asset-always-1","Status":"Active"}}`)
				}
			}))
			defer server.Close()

			c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, mode)
			wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/always.png"}}]}`

			resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			_ = resp.Body.Close()

			require.Equal(t, int32(1), createAssetCalls.Load())
			mu.Lock()
			require.Equal(t, []string{"asset://asset-always-1"}, submitURLs)
			mu.Unlock()
		})
	}
}

func TestPrivacyFallbackRejectsClientSuppliedAssetURLPreSend(t *testing.T) {
	var httpCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpCalls.Add(1)
	}))
	defer server.Close()

	c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"asset://foreign-customer-asset"}}]}`

	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.Nil(t, resp)
	require.Error(t, err)
	var preSend *service.VideoSubmitPreSendError
	require.ErrorAs(t, err, &preSend)
	require.Contains(t, err.Error(), "@图片1")
	require.Contains(t, c.GetString(service.VideoProviderDiagnosticKey), "client asset:// reference is not allowed")
	require.Equal(t, int32(0), httpCalls.Load())
}

func TestPrivacyFallbackMixedWarmCacheAndUncachedPrivacyRefRegistersOnlyMissingRef(t *testing.T) {
	var createURLs []string
	var submitPayloads [][]string
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			var payload map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &payload))
			items := payload["content"].([]any)
			urls := []string{
				items[0].(map[string]any)["image_url"].(map[string]any)["url"].(string),
				items[1].(map[string]any)["image_url"].(map[string]any)["url"].(string),
			}
			mu.Lock()
			submitPayloads = append(submitPayloads, urls)
			mu.Unlock()
			if !strings.HasPrefix(urls[1], "asset://") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"second image contains a real person"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"cgt-mixed-ok"}`)
			return
		}
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-mix","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			mu.Lock()
			createURLs = append(createURLs, body["URL"].(string))
			mu.Unlock()
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-img-2"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-img-2","Status":"Active"}}`)
		}
	}))
	defer server.Close()

	c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
	cfg, ok := adaptor.resolveArkAssetConfig(info)
	require.True(t, ok)
	img1 := "https://cos.example.com/cached-1.png"
	img2 := "https://cos.example.com/new-person-2.png"
	globalArkAssetRegistry.putAsset(cfg.accountScopeKey(), arkAssetIdentityKey("Image", img1), "asset-img-1", 10, arkAssetNow())

	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"` + img1 + `"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"` + img2 + `"}}` +
		`]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	mu.Lock()
	require.Equal(t, []string{img2}, createURLs, "must only register the uncached second image")
	require.Equal(t, [][]string{
		{"asset://asset-img-1", img2},
		{"asset://asset-img-1", "asset://asset-img-2"},
	}, submitPayloads)
	mu.Unlock()
}

func TestIsStaleArkAssetRejectionPrecision(t *testing.T) {
	used := []arkCachedRef{{identityKey: "Image\x00https://cos.example.com/a.png", assetID: "asset-abc123"}}

	require.True(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InvalidParameter","message":"asset asset-abc123 not found"}}`), used))
	require.True(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"ResourceNotFound.Asset","message":"asset does not exist"}}`), used))
	require.True(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InvalidParameter","message":"invalid asset://asset-abc123"}}`), used))
	require.True(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InvalidAsset","message":"bad id"}}`), used))
	require.True(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InvalidParameter","message":"asset_id is invalid"}}`), used))
	require.True(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InvalidParameter","message":"asset-abc123 has expired"}}`), used))

	// Never treat privacy / moderation, non-asset 404, or BytePlus's standard
	// "not valid" parameter prefix as a stale cached asset.
	require.False(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"input asset contains real person"}}`), used))
	require.False(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InvalidParameter","message":"duration must be between 4 and 12"}}`), used))
	require.False(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InvalidParameter","message":"The asset image width must be at least 300px"}}`), used))
	require.False(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: The asset image width must be at least 300px"}}`), used))
	require.False(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"ResourceNotFound.FoundationModel","message":"model does not exist"}}`), used))
	require.False(t, isStaleArkAssetRejection([]byte(`{"error":{"code":"InvalidParameter","message":"asset asset-abc123 not found"}}`), nil))
}

func TestPrivacyFallbackEvictsStaleCachedAssetOnHTTP404AndIgnoresNonAsset404(t *testing.T) {
	t.Run("404 ResourceNotFound.Asset evicts stale entry and recovers", func(t *testing.T) {
		var createAssetCalls atomic.Int32
		var submitURLs []string
		var mu sync.Mutex

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				var payload map[string]any
				require.NoError(t, common.DecodeJson(r.Body, &payload))
				u := payload["content"].([]any)[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
				mu.Lock()
				submitURLs = append(submitURLs, u)
				mu.Unlock()
				if u == "asset://asset-404-stale" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, `{"error":{"code":"ResourceNotFound.Asset","message":"The specified asset asset-404-stale does not exist."}}`)
					return
				}
				_, _ = io.WriteString(w, `{"id":"cgt-404-recovered-ok"}`)
				return
			}
			createAssetCalls.Add(1)
		}))
		defer server.Close()

		c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		require.True(t, ok)
		scopeKey := cfg.accountScopeKey()
		imgURL := "https://cos.example.com/stale-404.png"
		identityKey := arkAssetIdentityKey("Image", imgURL)
		globalArkAssetRegistry.putAsset(scopeKey, identityKey, "asset-404-stale", 10, arkAssetNow())

		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + imgURL + `"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		_ = resp.Body.Close()
		require.Contains(t, string(body), "cgt-404-recovered-ok")

		require.Equal(t, int32(0), createAssetCalls.Load())
		_, stillCached := globalArkAssetRegistry.getAsset(scopeKey, identityKey, arkAssetNow())
		require.False(t, stillCached)
		mu.Lock()
		require.Equal(t, []string{"asset://asset-404-stale", imgURL}, submitURLs)
		mu.Unlock()
	})

	t.Run("non-asset 404 ResourceNotFound.FoundationModel never evicts cache or enters privacy fallback", func(t *testing.T) {
		var createAssetCalls atomic.Int32
		var submitCount atomic.Int32
		resp404 := `{"error":{"code":"ResourceNotFound.FoundationModel","message":"model endpoint does not exist"}}`

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				submitCount.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, resp404)
				return
			}
			createAssetCalls.Add(1)
		}))
		defer server.Close()

		c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		require.True(t, ok)
		scopeKey := cfg.accountScopeKey()
		imgURL := "https://cos.example.com/healthy-cached.png"
		identityKey := arkAssetIdentityKey("Image", imgURL)
		globalArkAssetRegistry.putAsset(scopeKey, identityKey, "asset-healthy-1", 10, arkAssetNow())

		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + imgURL + `"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		require.Equal(t, http.StatusNotFound, resp.StatusCode)
		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		_ = resp.Body.Close()

		require.Equal(t, resp404, string(body))
		require.Equal(t, int32(1), submitCount.Load())
		require.Equal(t, int32(0), createAssetCalls.Load())
		gotID, stillCached := globalArkAssetRegistry.getAsset(scopeKey, identityKey, arkAssetNow())
		require.True(t, stillCached, "healthy cached asset must not be evicted on unrelated 404")
		require.Equal(t, "asset-healthy-1", gotID)
	})
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func TestPrivacyFallbackPreSendReadErrorAnd400BodyReadFailureFlags(t *testing.T) {
	t.Run("requestBody read error wraps as VideoSubmitPreSendError", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("upstream must not be called when requestBody fails to read")
		}))
		defer server.Close()

		c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
		service.SetReservedVideoTask(c, &model.Task{TaskID: "task_presend_1"})
		resp, err := adaptor.DoRequest(c, info, errReader{err: errors.New("boom read")})
		require.Nil(t, resp)
		var preSend *service.VideoSubmitPreSendError
		require.ErrorAs(t, err, &preSend)
		require.Contains(t, err.Error(), "boom read")
	})

	t.Run("confirmed 400 body read failure marks video_submission_rejected and status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			require.True(t, ok)
			conn, buf, err := hj.Hijack()
			require.NoError(t, err)
			_, _ = buf.WriteString("HTTP/1.1 400 Bad Request\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{\"error\":")
			_ = buf.Flush()
			_ = conn.Close()
		}))
		defer server.Close()

		c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/truncated-400.png"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.Nil(t, resp)
		require.Error(t, err)
		require.True(t, c.GetBool("video_submission_rejected"))
		require.Equal(t, http.StatusBadRequest, c.GetInt(service.VideoProviderStatusKey))
	})
}

func TestPrivacyFallbackOverseasR2BridgeLinkageAndLarge400Passthrough(t *testing.T) {
	t.Run("COS timeout bridges to R2 then PrivacyInformation falls back to CreateAsset", func(t *testing.T) {
		oldOverseas := doubaoIsOverseasEndpoint
		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		doubaoIsOverseasEndpoint = func(string) bool { return true }
		var cachedR2 atomic.Value
		cachedR2.Store("")
		arkAssetLookupCachedOverseasURL = func(_ context.Context, sourceURL string) (string, bool) {
			if v, _ := cachedR2.Load().(string); v != "" && strings.Contains(sourceURL, ".cos.ap-guangzhou.myqcloud.com/") {
				return v, true
			}
			return "", false
		}
		var bridgeCalls atomic.Int32
		arkAssetOverseasBridgeURL = func(_ context.Context, sourceURL string) (string, error) {
			bridgeCalls.Add(1)
			if strings.Contains(sourceURL, ".cos.ap-guangzhou.myqcloud.com/") {
				bridged := "https://images.beefapi.com/o/r2-linkage-token/face.jpg"
				cachedR2.Store(bridged)
				return bridged, nil
			}
			return "", nil
		}
		t.Cleanup(func() {
			doubaoIsOverseasEndpoint = oldOverseas
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		var mu sync.Mutex
		var submitURLs []string
		var createAssetURLs []string

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				var payload map[string]any
				require.NoError(t, common.DecodeJson(r.Body, &payload))
				u := payload["content"].([]any)[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
				mu.Lock()
				submitURLs = append(submitURLs, u)
				mu.Unlock()
				switch {
				case strings.Contains(u, ".cos.ap-guangzhou.myqcloud.com/"):
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=tos: read body err:context deadline exceeded"}}`)
				case strings.HasPrefix(u, "https://images.beefapi.com/o/r2-linkage-token/"):
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input may contain a real person."}}`)
				case u == "asset://asset-r2-linkage-1":
					_, _ = io.WriteString(w, `{"id":"cgt-r2-privacy-linkage-ok"}`)
				default:
					t.Errorf("unexpected submit URL: %s", u)
				}
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"grp-link","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "CreateAsset":
				mu.Lock()
				createAssetURLs = append(createAssetURLs, body["URL"].(string))
				mu.Unlock()
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-r2-linkage-1"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-r2-linkage-1","Status":"Active"}}`)
			}
		}))
		defer server.Close()

		c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
		cosURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/a1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + cosURL + `"}}]}`

		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		_ = resp.Body.Close()

		require.Contains(t, string(body), "cgt-r2-privacy-linkage-ok")
		require.Equal(t, int32(1), bridgeCalls.Load())
		mu.Lock()
		require.Equal(t, []string{
			cosURL,
			"https://images.beefapi.com/o/r2-linkage-token/face.jpg",
			"asset://asset-r2-linkage-1",
		}, submitURLs)
		require.Equal(t, []string{"https://images.beefapi.com/o/r2-linkage-token/face.jpg"}, createAssetURLs)
		mu.Unlock()
	})

	t.Run("400 response body larger than 64 KiB passes through without truncation", func(t *testing.T) {
		padding := strings.Repeat("x", doubaoPrivacyFallbackPeekLimit+4096)
		largeBody := `{"error":{"code":"InvalidParameter","message":"` + padding + `"}}`

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, largeBody)
		}))
		defer server.Close()

		c, info, adaptor := newPrivacyFallbackTestContext(t, server.URL, dto.SeedanceArkAssetModePrivacyFallback)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/large-400.png"}}]}`

		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		gotBody, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		_ = resp.Body.Close()

		require.Len(t, gotBody, len(largeBody))
		require.Equal(t, largeBody, string(gotBody))
	})
}
