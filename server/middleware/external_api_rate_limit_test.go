package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setExternalAPILimitsForTest(t *testing.T, paused bool, maxConcurrent, imageIPM, requestRPM int) {
	t.Helper()
	prev := operation_setting.GetTokenSettingSnapshot()
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
			"external_api_disabled":                fmt.Sprintf("%t", prev.ExternalAPIDisabled),
			"external_api_max_concurrent_per_user": fmt.Sprintf("%d", prev.ExternalAPIMaxConcurrentPerUser),
			"external_api_image_ipm_per_user":      fmt.Sprintf("%d", prev.ExternalAPIImageIPMPerUser),
			"external_api_request_rpm_per_user":    fmt.Sprintf("%d", prev.ExternalAPIRequestRPMPerUser),
		}))
		operation_setting.RefreshTokenSettingSnapshot()
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
		"external_api_disabled":                fmt.Sprintf("%t", paused),
		"external_api_max_concurrent_per_user": fmt.Sprintf("%d", maxConcurrent),
		"external_api_image_ipm_per_user":      fmt.Sprintf("%d", imageIPM),
		"external_api_request_rpm_per_user":    fmt.Sprintf("%d", requestRPM),
	}))
	operation_setting.RefreshTokenSettingSnapshot()
}

func useIsolatedExternalAPIStores(t *testing.T, clock *time.Time) (*memoryRelayIngressStore, *memoryExternalAPIRateStore) {
	t.Helper()
	concStore := newMemoryRelayIngressStore()
	concStore.now = func() time.Time { return *clock }
	rateStore := newMemoryExternalAPIRateStore()
	rateStore.now = func() time.Time { return *clock }

	prevConcFn := currentRelayUserConcurrencyStoreFn
	prevRateFn := currentExternalAPIRateStoreFn
	prevLookup := lookupUserRelayConcurrencyOverride
	prevCfg := common.GetRelayIngressLimitConfig()

	currentRelayUserConcurrencyStoreFn = func() relayConcurrencyLeaseStore { return concStore }
	currentExternalAPIRateStoreFn = func() externalAPIRateStore { return rateStore }
	lookupUserRelayConcurrencyOverride = func(int) (int, error) { return 0, nil }
	cfg := prevCfg
	cfg.UserConcurrencyEnabled = true
	cfg.DefaultMaxConcurrentPerUser = 50
	common.SetRelayIngressLimitConfig(cfg)

	t.Cleanup(func() {
		currentRelayUserConcurrencyStoreFn = prevConcFn
		currentExternalAPIRateStoreFn = prevRateFn
		lookupUserRelayConcurrencyOverride = prevLookup
		common.SetRelayIngressLimitConfig(prevCfg)
	})
	return concStore, rateStore
}

func TestExternalAPIConcurrencyCapIsolatesDesktopAndPlayground(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Unix(1_700_000_000, 0)
	useIsolatedExternalAPIStores(t, &now)
	setExternalAPILimitsForTest(t, false, 2, 0, 10)

	started := make(chan struct{}, 4)
	release := make(chan struct{})

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 42)
		switch c.GetHeader("X-Caller") {
		case "external":
			c.Set("token_id", 1001)
		case "desktop":
			c.Set("token_id", 1002)
			common.SetContextKey(c, constant.ContextKeyTokenDesktopManaged, true)
		case "playground":
			// token_id == 0
		}
		c.Next()
	}, RelayUserConcurrencyLimit())

	r.POST("/v1/chat/completions", func(c *gin.Context) {
		if c.GetHeader("X-Hold") == "1" {
			started <- struct{}{}
			<-release
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.GET("/v1/videos/:id", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"id": c.Param("id")})
	})
	r.POST("/jimeng/", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"action": c.Query("Action")})
	})

	// Hold 2 external API requests concurrently (hits extLimit = 2).
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Caller", "external")
			req.Header.Set("X-Hold", "1")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
		}()
	}
	<-started
	<-started

	// 3rd external request is rejected with 429 external-api-concurrency (and does NOT burn RPM).
	req3 := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Caller", "external")
	rec3 := httptest.NewRecorder()
	r.ServeHTTP(rec3, req3)
	require.Equal(t, http.StatusTooManyRequests, rec3.Code, rec3.Body.String())
	require.Equal(t, "external-api-concurrency", rec3.Header().Get("X-BeefAPI-Limit-Scope"))

	// Desktop key, playground, GET polling, and Jimeng GetResult poll all remain unaffected!
	for _, tc := range []struct {
		method string
		path   string
		caller string
	}{
		{http.MethodPost, "/v1/chat/completions", "desktop"},
		{http.MethodPost, "/v1/chat/completions", "playground"},
		{http.MethodGet, "/v1/videos/task_1", "external"},
		{http.MethodPost, "/jimeng/?Action=CVSync2AsyncGetResult", "external"},
	} {
		req := httptest.NewRequest(tc.method, "https://beeftv.cn"+tc.path, strings.NewReader(`{"model":"gpt-4o"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Caller", tc.caller)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "expected 200 for %s %s (%s): %s", tc.method, tc.path, tc.caller, rec.Body.String())
	}

	close(release)
	wg.Wait()

	// After slots release, external key succeeds again.
	reqAfter := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`))
	reqAfter.Header.Set("Content-Type", "application/json")
	reqAfter.Header.Set("X-Caller", "external")
	recAfter := httptest.NewRecorder()
	r.ServeHTTP(recAfter, reqAfter)
	require.Equal(t, http.StatusOK, recAfter.Code)
}

func TestExternalAPIConcurrencyHandoffHoldsSlotUntilWorkerReleases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Unix(1_700_000_000, 0)
	useIsolatedExternalAPIStores(t, &now)
	setExternalAPILimitsForTest(t, false, 1, 0, 0)

	var workerRelease func()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 77)
		c.Set("token_id", 2001)
		c.Next()
	}, RelayUserConcurrencyLimit())
	r.POST("/v1/media/tasks", func(c *gin.Context) {
		if workerRelease == nil {
			workerRelease = handoffRelayUserConcurrencyLease(c)
		}
		c.JSON(http.StatusAccepted, gin.H{"ok": true})
	})

	req1 := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/tasks", strings.NewReader(`{}`))
	rec1 := httptest.NewRecorder()
	r.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusAccepted, rec1.Code)
	require.NotNil(t, workerRelease)

	// While detached worker still runs, 2nd external request hits concurrency cap 1.
	req2 := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/tasks", strings.NewReader(`{}`))
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusTooManyRequests, rec2.Code)
	require.Equal(t, "external-api-concurrency", rec2.Header().Get("X-BeefAPI-Limit-Scope"))

	// Once detached worker finishes and calls release, external request succeeds.
	workerRelease()
	req3 := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/tasks", strings.NewReader(`{}`))
	rec3 := httptest.NewRecorder()
	r.ServeHTTP(rec3, req3)
	require.Equal(t, http.StatusAccepted, rec3.Code)
}

func TestExternalAPIImageIPMAndRPMSlidingWindow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Start at t = 55s inside a 60s window so boundary sliding is tested too.
	now := time.Unix(1_700_000_035, 0) // 1700000035 % 60 == 55
	useIsolatedExternalAPIStores(t, &now)
	setExternalAPILimitsForTest(t, false, 0, 5, 6)

	var seenBodies []string
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 88)
		if c.GetHeader("X-Caller") == "desktop" {
			c.Set("token_id", 3002)
			common.SetContextKey(c, constant.ContextKeyTokenDesktopManaged, true)
		} else {
			c.Set("token_id", 3001)
		}
		if c.Request.URL.Path == "/v1/media/tasks" {
			c.Set(service.MediaTaskTypeContextKey, "image")
			c.Set(service.MediaTaskRefContextKey, "mtask_ipm_1")
			c.Set(service.MediaTaskRequestContextKey, []byte(`{"model":"gpt-image-1","n":2}`))
		}
		c.Next()
	}, RelayUserConcurrencyLimit())

	okHandler := func(c *gin.Context) {
		raw, _ := io.ReadAll(c.Request.Body)
		seenBodies = append(seenBodies, string(raw))
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
	r.POST("/v1/images/generations", okHandler)
	r.POST("/v1/images/edits", okHandler)
	r.POST("/v1/media/tasks", okHandler)
	r.POST("/v1/chat/completions", okHandler)
	r.POST("/v1beta/models/*path", okHandler)

	// 1. /v1/images/generations n=3 -> IPM 3/5, RPM 1/6; body stays readable downstream!
	req1 := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"cat","n":3}`))
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	r.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Contains(t, seenBodies[len(seenBodies)-1], `"prompt":"cat"`)

	// 2. /v1/media/tasks image n=2 -> IPM 5/5, RPM 2/6.
	req2 := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/tasks", strings.NewReader(`{"media_type":"image"}`))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code)

	// 3. Any further image call (images, Gemini nano-banana-3, chat nano-banana-3, multipart edit) hits IPM 429 without burning RPM!
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/v1/images/generations", `{"model":"gpt-image-1","prompt":"dog","n":1}`},
		{"/v1beta/models/nano-banana-3:generateContent", `{"contents":[{"parts":[{"text":"hi"}]}]}`},
		{"/v1/chat/completions", `{"model":"nano-banana-3","messages":[{"role":"user","content":"draw"}]}`},
	} {
		req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusTooManyRequests, rec.Code, "expected IPM 429 for %s", tc.path)
		require.Equal(t, "external-api-ipm", rec.Header().Get("X-BeefAPI-Limit-Scope"))
		require.NotEmpty(t, rec.Header().Get("Retry-After"))
	}

	// Desktop key is completely exempt from IPM & RPM.
	deskReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","n":4}`))
	deskReq.Header.Set("Content-Type", "application/json")
	deskReq.Header.Set("X-Caller", "desktop")
	deskRec := httptest.NewRecorder()
	r.ServeHTTP(deskRec, deskReq)
	require.Equal(t, http.StatusOK, deskRec.Code)

	// 4. Non-image chat calls still have 4 RPM slots remaining (proving rejected IPM calls did NOT burn RPM!).
	for i := 0; i < 4; i++ {
		chatReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[]}`))
		chatReq.Header.Set("Content-Type", "application/json")
		chatRec := httptest.NewRecorder()
		r.ServeHTTP(chatRec, chatReq)
		require.Equal(t, http.StatusOK, chatRec.Code, "chat call %d should succeed", i+1)
	}
	// 7th total request (RPM 6/6 exhausted) -> 429 external-api-rpm.
	rpmBlockedReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[]}`))
	rpmBlockedReq.Header.Set("Content-Type", "application/json")
	rpmBlockedRec := httptest.NewRecorder()
	r.ServeHTTP(rpmBlockedRec, rpmBlockedReq)
	require.Equal(t, http.StatusTooManyRequests, rpmBlockedRec.Code)
	require.Equal(t, "external-api-rpm", rpmBlockedRec.Header().Get("X-BeefAPI-Limit-Scope"))

	// 5. Cross minute boundary by only 8s (t = 63s, elapsed = 3s into next minute):
	// prev RPM = 6 -> 6 * 57/60 + 1 = 6.7 > 6 -> still blocked (prevents boundary double-burst).
	now = now.Add(8 * time.Second)
	boundaryReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`))
	boundaryReq.Header.Set("Content-Type", "application/json")
	boundaryRec := httptest.NewRecorder()
	r.ServeHTTP(boundaryRec, boundaryReq)
	require.Equal(t, http.StatusTooManyRequests, boundaryRec.Code)

	// 6. Advance +10s more (elapsed = 13s into next minute):
	// prev IPM = 5 -> 5 * 47/60 + 1 = 4.91 <= 5; prev RPM = 6 -> 6 * 47/60 + 1 = 5.7 <= 6 -> allowed!
	// Also test multipart /v1/images/edits with n=1 preserves multipart body!
	now = now.Add(10 * time.Second)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	require.NoError(t, mw.WriteField("model", "gpt-image-1"))
	require.NoError(t, mw.WriteField("n", "1"))
	require.NoError(t, mw.Close())
	mpReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/edits", bytes.NewReader(mpBuf.Bytes()))
	mpReq.Header.Set("Content-Type", mw.FormDataContentType())
	mpRec := httptest.NewRecorder()
	r.ServeHTTP(mpRec, mpReq)
	require.Equal(t, http.StatusOK, mpRec.Code, mpRec.Body.String())
	require.Contains(t, seenBodies[len(seenBodies)-1], `name="model"`)
}

func TestExternalAPIGlobalPausePrecedesRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Unix(1_700_000_000, 0)
	useIsolatedExternalAPIStores(t, &now)
	setExternalAPILimitsForTest(t, true, 1, 1, 1)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 99)
		c.Set("token_id", 4001)
		c.Next()
	}, RelayUserConcurrencyLimit(), BlockExternalAPIWhenGloballyDisabled())
	r.POST("/v1/tools/search", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/tools/search", strings.NewReader(`{"query":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code, "global pause must return 403 rather than 429")
}

func TestRedisExternalAPIRateScriptParityAndClockSkew(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	// Production path (now == nil) uses Redis TIME cleanly without Lua errors.
	prodStore := &redisExternalAPIRateStore{client: rdb}
	res, err := prodStore.CheckAndConsume(context.Background(), "prod-user", 1, 5, 10)
	require.NoError(t, err)
	require.Equal(t, externalAPIRateAllowed, res.Blocked)
	require.Greater(t, mr.TTL(externalAPIRateRedisKeyPrefix+"prod-user"), time.Duration(0))

	// Deterministic parity + clock-skew test between Redis Lua and Memory store.
	now := time.Unix(1_700_000_035, 0) // elapsed = 55s inside 60s window
	redisStore := &redisExternalAPIRateStore{client: rdb, now: func() time.Time { return now }}
	memStore := newMemoryExternalAPIRateStore()
	memStore.now = func() time.Time { return now }

	checkBoth := func(imgCost, ipmLimit, rpmLimit int) (externalAPIRateResult, externalAPIRateResult) {
		rRes, rErr := redisStore.CheckAndConsume(context.Background(), "parity-u1", imgCost, ipmLimit, rpmLimit)
		require.NoError(t, rErr)
		mRes, mErr := memStore.CheckAndConsume(context.Background(), "parity-u1", imgCost, ipmLimit, rpmLimit)
		require.NoError(t, mErr)
		require.Equal(t, mRes, rRes, "Redis Lua and Memory store diverged")
		return rRes, mRes
	}

	// Consume 4/5 IPM, 1/5 RPM.
	rRes, _ := checkBoth(4, 5, 5)
	require.Equal(t, externalAPIRateAllowed, rRes.Blocked)

	// Next image cost=2 exceeds IPM=5 -> blocked IPM without consuming RPM!
	rRes, _ = checkBoth(2, 5, 5)
	require.Equal(t, externalAPIRateBlockedIPM, rRes.Blocked)
	require.False(t, rRes.Oversized)
	// Post-rotation Retry-After must exceed remaining 5s (rem=5s + decay into next window).
	require.Greater(t, rRes.RetryAfterMs, int64(5000))

	// Oversized single request cost=6 > ipmLimit=5 marks Oversized=true.
	rRes, _ = checkBoth(6, 5, 5)
	require.Equal(t, externalAPIRateBlockedIPM, rRes.Blocked)
	require.True(t, rRes.Oversized)

	// Clock skew backward across minute boundary must NOT wipe active counters!
	now = now.Add(-60 * time.Second)
	rRes, _ = checkBoth(2, 5, 5)
	require.Equal(t, externalAPIRateBlockedIPM, rRes.Blocked, "clock regression must not wipe active IPM counter")

	// Restore clock and verify 4 remaining non-image RPM calls still succeed (rejected IPM never mutated RPM).
	now = time.Unix(1_700_000_035, 0)
	for i := 0; i < 4; i++ {
		rRes, _ = checkBoth(0, 5, 5)
		require.Equal(t, externalAPIRateAllowed, rRes.Blocked)
	}
	rRes, _ = checkBoth(0, 5, 5)
	require.Equal(t, externalAPIRateBlockedRPM, rRes.Blocked)

	// Advance into next window past decay threshold (rem=5s + 13s = 18s -> elapsed=13s, 5*47/60 + 1 = 4.91 <= 5).
	now = now.Add(18 * time.Second)
	rRes, _ = checkBoth(1, 5, 5)
	require.Equal(t, externalAPIRateAllowed, rRes.Blocked)
}

func TestExternalAPIImageClassificationMultiOutputAndAlternateRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	classify := func(path, contentType, body string) (bool, int) {
		req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn"+path, strings.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req
		isImg, units, err := classifyExternalAPIImageRequest(c, true)
		require.NoError(t, err)
		return isImg, units
	}

	// B1 + DSH #3: Seedream sequential, layers, Kling series, MJ v8.2 default=4, and n=128 clamp.
	isImg, units := classify("/v1/images/generations", "application/json", `{"model":"`+constant.MidjourneyV82Model+`","prompt":"castle"}`)
	require.True(t, isImg)
	require.Equal(t, 4, units)

	isImg, units = classify("/v1/images/generations", "application/json", `{"model":"gpt-image-1","prompt":"castle"}`)
	require.True(t, isImg)
	require.Equal(t, 1, units)

	isImg, units = classify("/v1/images/generations", "application/json", `{"model":"doubao-seedream-4-5","sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":12}}`)
	require.True(t, isImg)
	require.Equal(t, 12, units)

	isImg, units = classify("/v1/images/generations", "application/json", `{"model":"doubao-seedream-4-5","sequential_image_generation":"auto","images":["a","b"]}`)
	require.True(t, isImg)
	require.Equal(t, 13, units)

	isImg, units = classify("/v1/images/generations", "application/json", `{"model":"dola-seedream-5-5-261028","layer_decomposition":true}`)
	require.True(t, isImg)
	require.Equal(t, 30, units)

	isImg, units = classify("/v1/images/generations", "application/json", `{"model":"kling-image-4.0","result_type":"series","series_amount":"6"}`)
	require.True(t, isImg)
	require.Equal(t, 6, units)

	isImg, units = classify("/v1/images/generations", "application/json", `{"model":"kling-image-4.0","result_type":"series","series_amount":"auto"}`)
	require.True(t, isImg)
	require.Equal(t, 4, units)

	isImg, units = classify("/v1/images/generations", "application/json", `{"model":"gpt-image-1","n":128}`)
	require.True(t, isImg)
	require.Equal(t, 128, units)

	// application/x-www-form-urlencoded n=6 after >64 KiB prompt (no silent truncation).
	largeForm := "model=gpt-image-1&prompt=" + strings.Repeat("x", 100*1024) + "&n=6"
	isImg, units = classify("/v1/images/generations", "application/x-www-form-urlencoded", largeForm)
	require.True(t, isImg)
	require.Equal(t, 6, units)

	// Multipart duplicate n=128 then n=1 uses first occurrence (128), matching downstream multipart.Form.Get.
	var dupBuf bytes.Buffer
	dupWriter := multipart.NewWriter(&dupBuf)
	require.NoError(t, dupWriter.WriteField("model", "gpt-image-1"))
	require.NoError(t, dupWriter.WriteField("n", "   128   "))
	require.NoError(t, dupWriter.WriteField("n", "1"))
	require.NoError(t, dupWriter.Close())
	isImg, units = classify("/v1/images/edits", dupWriter.FormDataContentType(), dupBuf.String())
	require.True(t, isImg)
	require.Equal(t, 128, units)

	// B2 + DSH #1: Midjourney default + /:mode/mj/... + action-aware grid units + insight-face + non-image modes.
	for _, tc := range []struct {
		path  string
		body  string
		isImg bool
		units int
	}{
		{"/mj/submit/imagine", `{"prompt":"cat"}`, true, 4},
		{"/fast/mj/submit/imagine", `{"prompt":"cat"}`, true, 4},
		{"/relax/mj/submit/blend", `{}`, true, 4},
		{"/turbo/mj/submit/edits", `{}`, true, 4},
		{"/mj/submit/change", `{"action":"UPSCALE","index":1,"taskId":"t1"}`, true, 1},
		{"/mj/submit/change", `{"action":"VARIATION","index":1,"taskId":"t1"}`, true, 4},
		{"/mj/submit/change", `{"action":"REROLL","taskId":"t1"}`, true, 4},
		{"/fast/mj/submit/action", `{"customId":"MJ::JOB::upsample::1::abc"}`, true, 1},
		{"/fast/mj/submit/action", `{"customId":"MJ::JOB::variation::1::abc"}`, true, 4},
		{"/mj/submit/simple-change", `{"content":"123456 u1"}`, true, 1},
		{"/mj/submit/simple-change", `{"content":"123456 v1"}`, true, 4},
		{"/mj/insight-face/swap", `{}`, true, 1},
		{"/fast/mj/insight-face/swap", `{}`, true, 1},
		{"/mj/submit/describe", `{}`, false, 0},
		{"/fast/mj/submit/video", `{}`, false, 0},
	} {
		gotImg, gotUnits := classify(tc.path, "application/json", tc.body)
		require.Equal(t, tc.isImg, gotImg, "path=%s body=%s", tc.path, tc.body)
		require.Equal(t, tc.units, gotUnits, "path=%s body=%s", tc.path, tc.body)
	}

	// B2: Codex /responses alias + Responses image_generation tool.
	isImg, units = classify("/responses", "application/json", `{"model":"gpt-5","tools":[{"type":"image_generation"}]}`)
	require.True(t, isImg)
	require.Equal(t, 1, units)

	isImg, units = classify("/responses", "application/json", `{"model":"gpt-5","input":"hello"}`)
	require.False(t, isImg)
	require.Zero(t, units)

	// B2: Gemini SupportedImagineModels + response_modalities + snake_case candidate_count.
	isImg, units = classify("/v1beta/models/gemini-2.0-flash-exp:generateContent", "application/json", `{"generation_config":{"candidate_count":2}}`)
	require.True(t, isImg)
	require.Equal(t, 2, units)

	isImg, units = classify("/v1beta/models/custom-flash:generateContent", "application/json", `{"generation_config":{"response_modalities":["TEXT","IMAGE"],"candidate_count":3}}`)
	require.True(t, isImg)
	require.Equal(t, 3, units)
}

func TestExternalAPIOversizedBodyReturns413WithoutBurningQuota(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Unix(1_700_000_000, 0)
	useIsolatedExternalAPIStores(t, &now)
	setExternalAPILimitsForTest(t, false, 0, 1, 1)

	prevLimit := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 1
	t.Cleanup(func() { constant.MaxRequestBodyMB = prevLimit })

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 101)
		c.Set("token_id", 5001)
		c.Next()
	}, RelayUserConcurrencyLimit())
	r.POST("/v1/images/generations", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	// 1.1 MB payload exceeds 1 MB limit -> HTTP 413 without consuming IPM/RPM!
	oversized := `{"model":"gpt-image-1","prompt":"` + strings.Repeat("a", 1200*1024) + `"}`
	req1 := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(oversized))
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	r.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec1.Code, rec1.Body.String())

	// Subsequent normal request succeeds because the 413 did NOT burn the 1 IPM / 1 RPM quota.
	req2 := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"ok"}`))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())
}

func TestExternalAPIFundedIdempotentReplayAndCrossSurfaceVideoConcurrency(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Unix(1_700_000_000, 0)
	useIsolatedExternalAPIStores(t, &now)
	setExternalAPILimitsForTest(t, false, 3, 1, 1)

	prevDB := model.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.Task{}, &model.DesktopAuthDevice{}))
	t.Cleanup(func() {
		model.DB = prevDB
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	// Seed desktop token device (token 6002) and 5 active desktop video tasks for user 202.
	require.NoError(t, db.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "hash-202", UserCode: "AAAA-2020", ClientId: model.DesktopAuthBeefTVClientID,
		UserId: 202, TokenId: 6002, Status: model.DesktopAuthStatusConsumed, ExpiresTime: time.Now().Add(time.Hour).Unix(),
	}).Error)
	for i := 0; i < 5; i++ {
		require.NoError(t, db.Create(&model.Task{
			TaskID: fmt.Sprintf("task_desk_%d", i), UserId: 202, ChannelId: 1, Status: model.TaskStatusInProgress,
			SiteMarket:  model.WalletMarketEnterprise,
			PrivateData: model.TaskPrivateData{TokenId: 6002, WalletMarket: model.WalletMarketEnterprise},
		}).Error)
	}
	// Seed 2 active external video tasks (manual token 6001) for user 202.
	for i := 0; i < 2; i++ {
		require.NoError(t, db.Create(&model.Task{
			TaskID: fmt.Sprintf("task_ext_%d", i), UserId: 202, ChannelId: 1, Status: model.TaskStatusInProgress,
			SiteMarket:  model.WalletMarketEnterprise,
			PrivateData: model.TaskPrivateData{TokenId: 6001, WalletMarket: model.WalletMarketEnterprise},
		}).Error)
	}
	// Seed an existing ImageSubmission for funded idempotent replay check (B5).
	caller := service.MediaTaskCaller{UserID: 202, TokenID: 6001, Market: model.WalletMarketEnterprise}
	sum := sha256.Sum256([]byte(service.ImageSubmissionScope(caller, "idem-existing-202")))
	require.NoError(t, db.Create(&model.ImageSubmission{
		ID: hex.EncodeToString(sum[:]), RequestHash: "hash", RequestID: "req-1", StorageKey: "k1", ResponseCode: 200,
	}).Error)

	// Desktop videos (5) do NOT block external concurrency! External sees only 2 active external videos.
	require.Equal(t, 2, model.CountUserExternalInflightVideos(context.Background(), 202))

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 202)
		c.Set("token_id", 6001)
		c.Set("token_site_scope", model.WalletMarketEnterprise)
		c.Next()
	}, RelayUserConcurrencyLimit())
	r.POST("/v1/images/generations", func(c *gin.Context) {
		if c.GetHeader("X-Hold") == "1" {
			started <- struct{}{}
			<-release
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	// Hold 1 external sync image request (2 active external videos + 1 sync image == cap 3).
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","n":1}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Hold", "1")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}()
	<-started

	// 2nd concurrent external image hits unified cap 3 (2 videos + 1 image) -> 429 external-api-concurrency.
	reqOver := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","n":1}`))
	reqOver.Header.Set("Content-Type", "application/json")
	recOver := httptest.NewRecorder()
	r.ServeHTTP(recOver, reqOver)
	require.Equal(t, http.StatusTooManyRequests, recOver.Code)
	require.Equal(t, "external-api-concurrency", recOver.Header().Get("X-BeefAPI-Limit-Scope"))

	// B5: Funded idempotent replay with existing Idempotency-Key STILL succeeds even while concurrency/IPM/RPM are full!
	reqReplay := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","n":1}`))
	reqReplay.Header.Set("Content-Type", "application/json")
	reqReplay.Header.Set("Idempotency-Key", "idem-existing-202")
	recReplay := httptest.NewRecorder()
	r.ServeHTTP(recReplay, reqReplay)
	require.Equal(t, http.StatusOK, recReplay.Code, recReplay.Body.String())

	// Also verify AdmitVideoRequest rejects a new video (2 active videos + 1 held image + 1 new = 4 > 3) with ErrExternalVideoConcurrency.
	sub := &model.VideoSubmission{ID: "sub-202", UserID: 202, TokenID: 6001, Market: model.WalletMarketEnterprise, State: "submitting"}
	require.NoError(t, db.Create(sub).Error)
	vidCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	vidCtx.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
	vidCtx.Set("id", 202)
	vidCtx.Set("token_id", 6001)
	vidCtx.Set(service.VideoSubmissionContextKey, sub)
	// 1 other active image lease (video submits do not hold an ext sync/image lease) -> 2+1+1 = 4 > 3.
	prevCountFn := service.ExternalAPIActiveConcurrencyCountFn
	service.ExternalAPIActiveConcurrencyCountFn = func(context.Context, int) int { return 1 }
	t.Cleanup(func() { service.ExternalAPIActiveConcurrencyCountFn = prevCountFn })
	admitErr := service.AdmitVideoRequest(vidCtx, 1, 1)
	require.ErrorIs(t, admitErr, model.ErrExternalVideoConcurrency)

	close(release)
	wg.Wait()

	// Verify 5 consecutive video submits succeed at extLimit=5 (zero double-counting) and the 6th is rejected.
	setExternalAPILimitsForTest(t, false, 5, 0, 0)
	service.ExternalAPIActiveConcurrencyCountFn = func(context.Context, int) int { return 0 }
	for i := 0; i < 3; i++ {
		s := &model.VideoSubmission{ID: fmt.Sprintf("sub-202-v-%d", i), UserID: 202, TokenID: 6001, Market: model.WalletMarketEnterprise, State: "submitting"}
		require.NoError(t, db.Create(s).Error)
		vidCtx.Set(service.VideoSubmissionContextKey, s)
		require.NoError(t, service.AdmitVideoRequest(vidCtx, 1, 1), "video #%d (total %d/5) should admit without double-counting", i+1, i+3)
	}
	subOver := &model.VideoSubmission{ID: "sub-202-v-over", UserID: 202, TokenID: 6001, Market: model.WalletMarketEnterprise, State: "submitting"}
	require.NoError(t, db.Create(subOver).Error)
	vidCtx.Set(service.VideoSubmissionContextKey, subOver)
	require.ErrorIs(t, service.AdmitVideoRequest(vidCtx, 1, 1), model.ErrExternalVideoConcurrency)
}

func TestExternalAPIPerUserConcurrencyOverrideAboveBelowAndZeroGlobal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clock := time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC)
	useIsolatedExternalAPIStores(t, &clock)

	prevCfg := common.GetRelayIngressLimitConfig()
	common.SetRelayIngressLimitConfig(common.RelayIngressLimitConfig{
		UserConcurrencyEnabled:      true,
		DefaultMaxConcurrentPerUser: 50,
	})
	t.Cleanup(func() { common.SetRelayIngressLimitConfig(prevCfg) })

	prevDB := model.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.Task{}, &model.DesktopAuthDevice{}))
	t.Cleanup(func() {
		model.DB = prevDB
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	// Case 1: Global = 1, VIP user 301 has ExternalAPIMaxConcurrent = 3 -> allows 3 sync requests, rejects 4th with limit=3.
	setExternalAPILimitsForTest(t, false, 1, 0, 0)
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 301)
		c.Set("token_id", 7001)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{
			ExternalAPIMaxConcurrent: 3,
		})
		c.Next()
	}, RelayUserConcurrencyLimit())
	r.POST("/v1/images/generations", func(c *gin.Context) {
		if c.GetHeader("X-Hold") == "1" {
			started <- struct{}{}
			<-release
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","n":1}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Hold", "1")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
		}()
	}
	for i := 0; i < 3; i++ {
		<-started
	}

	req4 := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","n":1}`))
	req4.Header.Set("Content-Type", "application/json")
	rec4 := httptest.NewRecorder()
	r.ServeHTTP(rec4, req4)
	require.Equal(t, http.StatusTooManyRequests, rec4.Code)
	require.Equal(t, "external-api-concurrency", rec4.Header().Get("X-BeefAPI-Limit-Scope"))
	// The per-user cap (3) is enforced but its number is not disclosed to the caller.
	require.Contains(t, rec4.Body.String(), "并发上限")
	require.NotContains(t, rec4.Body.String(), "3 个并发")

	close(release)
	wg.Wait()

	// Case 2: Global = 0 (unlimited), throttled user 302 has ExternalAPIMaxConcurrent = 1 -> AdmitVideoRequest allows 1st, rejects 2nd.
	setExternalAPILimitsForTest(t, false, 0, 0, 0)
	prevCountFn := service.ExternalAPIActiveConcurrencyCountFn
	service.ExternalAPIActiveConcurrencyCountFn = func(context.Context, int) int { return 0 }
	t.Cleanup(func() { service.ExternalAPIActiveConcurrencyCountFn = prevCountFn })

	vidCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	vidCtx.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
	vidCtx.Set("id", 302)
	vidCtx.Set("token_id", 7002)
	common.SetContextKey(vidCtx, constant.ContextKeyUserSetting, dto.UserSetting{
		ExternalAPIMaxConcurrent: 1,
	})

	sub1 := &model.VideoSubmission{ID: "sub-302-1", UserID: 302, TokenID: 7002, Market: model.WalletMarketEnterprise, State: "submitting"}
	require.NoError(t, db.Create(sub1).Error)
	vidCtx.Set(service.VideoSubmissionContextKey, sub1)
	require.NoError(t, service.AdmitVideoRequest(vidCtx, 1, 1))

	sub2 := &model.VideoSubmission{ID: "sub-302-2", UserID: 302, TokenID: 7002, Market: model.WalletMarketEnterprise, State: "submitting"}
	require.NoError(t, db.Create(sub2).Error)
	vidCtx.Set(service.VideoSubmissionContextKey, sub2)
	require.ErrorIs(t, service.AdmitVideoRequest(vidCtx, 1, 1), model.ErrExternalVideoConcurrency)

	// Case 3: Desktop-managed token for the SAME user 302 is STILL exempt from ExternalAPIMaxConcurrent=1!
	desktopCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	desktopCtx.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
	desktopCtx.Set("id", 302)
	desktopCtx.Set("token_id", 7003)
	common.SetContextKey(desktopCtx, constant.ContextKeyTokenDesktopManaged, true)
	common.SetContextKey(desktopCtx, constant.ContextKeyUserSetting, dto.UserSetting{
		ExternalAPIMaxConcurrent: 1,
	})
	subDesk := &model.VideoSubmission{ID: "sub-302-desk", UserID: 302, TokenID: 7003, Market: model.WalletMarketEnterprise, State: "submitting"}
	require.NoError(t, db.Create(subDesk).Error)
	desktopCtx.Set(service.VideoSubmissionContextKey, subDesk)
	require.NoError(t, service.AdmitVideoRequest(desktopCtx, 1, 1))

	// Case 4: Deferred dispatch fallback (no ContextKeyUserSetting on gin.Context) loads override from DB.
	setExternalAPILimitsForTest(t, false, 5, 0, 0)
	dbUser := &model.User{
		Id:       303,
		Username: "deferred_vip",
		AffCode:  "def303",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "企业",
	}
	dbUser.SetSetting(dto.UserSetting{ExternalAPIMaxConcurrent: 1})
	require.NoError(t, db.Create(dbUser).Error)

	deferredCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	deferredCtx.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
	deferredCtx.Set("id", 303)
	deferredCtx.Set("token_id", 7004)
	require.Equal(t, 1, service.EffectiveExternalAPIMaxConcurrent(deferredCtx, 303))

	subDef1 := &model.VideoSubmission{ID: "sub-303-1", UserID: 303, TokenID: 7004, Market: model.WalletMarketEnterprise, State: "submitting"}
	require.NoError(t, db.Create(subDef1).Error)
	deferredCtx.Set(service.VideoSubmissionContextKey, subDef1)
	require.NoError(t, service.AdmitVideoRequest(deferredCtx, 1, 1))

	subDef2 := &model.VideoSubmission{ID: "sub-303-2", UserID: 303, TokenID: 7004, Market: model.WalletMarketEnterprise, State: "submitting"}
	require.NoError(t, db.Create(subDef2).Error)
	deferredCtx.Set(service.VideoSubmissionContextKey, subDef2)
	require.ErrorIs(t, service.AdmitVideoRequest(deferredCtx, 1, 1), model.ErrExternalVideoConcurrency)
}

func TestExternalAPIPerUserRateOverridesWinOverGlobal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Unix(1_700_000_000, 0)
	useIsolatedExternalAPIStores(t, &now)
	setExternalAPILimitsForTest(t, false, 0, 2, 2)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		switch c.GetHeader("X-User") {
		case "vip":
			c.Set("id", 501)
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{
				ExternalAPIImageIPM:   4,
				ExternalAPIRequestRPM: 5,
			})
		default:
			c.Set("id", 502)
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{})
		}
		c.Set("token_id", 6001)
		c.Next()
	}, RelayUserConcurrencyLimit())
	r.POST("/v1/chat/completions", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	r.POST("/v1/images/generations", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })

	call := func(path, user, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Plain user follows the global RPM of 2.
	require.Equal(t, http.StatusOK, call("/v1/chat/completions", "plain", `{"model":"gpt-4o"}`).Code)
	require.Equal(t, http.StatusOK, call("/v1/chat/completions", "plain", `{"model":"gpt-4o"}`).Code)
	blocked := call("/v1/chat/completions", "plain", `{"model":"gpt-4o"}`)
	require.Equal(t, http.StatusTooManyRequests, blocked.Code)
	require.Equal(t, "external-api-rpm", blocked.Header().Get("X-BeefAPI-Limit-Scope"))

	// VIP user overrides global IPM=2 with 4 (4 single-image calls pass, 5th hits IPM before RPM=5).
	for i := 0; i < 4; i++ {
		require.Equal(t, http.StatusOK, call("/v1/images/generations", "vip", `{"model":"gpt-image-1","prompt":"cat","n":1}`).Code, "vip image %d", i+1)
	}
	vipBlockedIPM := call("/v1/images/generations", "vip", `{"model":"gpt-image-1","prompt":"cat","n":1}`)
	require.Equal(t, http.StatusTooManyRequests, vipBlockedIPM.Code)
	require.Equal(t, "external-api-ipm", vipBlockedIPM.Header().Get("X-BeefAPI-Limit-Scope"))

	// VIP user still has 1 RPM left (5th request overall) for non-image chat, then hits RPM=5 on 6th.
	require.Equal(t, http.StatusOK, call("/v1/chat/completions", "vip", `{"model":"gpt-4o"}`).Code)
	vipBlockedRPM := call("/v1/chat/completions", "vip", `{"model":"gpt-4o"}`)
	require.Equal(t, http.StatusTooManyRequests, vipBlockedRPM.Code)
	require.Equal(t, "external-api-rpm", vipBlockedRPM.Header().Get("X-BeefAPI-Limit-Scope"))

	// When global IPM=0, per-user IPM override still applies independently.
	now = now.Add(3 * time.Minute)
	setExternalAPILimitsForTest(t, false, 0, 0, 0)
	for i := 0; i < 4; i++ {
		require.Equal(t, http.StatusOK, call("/v1/images/generations", "vip", `{"model":"gpt-image-1","prompt":"cat","n":1}`).Code)
	}
	vipBlockedGlobalZero := call("/v1/images/generations", "vip", `{"model":"gpt-image-1","prompt":"cat","n":1}`)
	require.Equal(t, http.StatusTooManyRequests, vipBlockedGlobalZero.Code)
	require.Equal(t, "external-api-ipm", vipBlockedGlobalZero.Header().Get("X-BeefAPI-Limit-Scope"))
}

func TestExternalAPILimitMessagesDoNotRevealConfiguredNumbers(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	decodeError := func(t *testing.T, rec *httptest.ResponseRecorder) (string, string) {
		t.Helper()
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body.Error.Code, body.Error.Message
	}

	for _, host := range []string{"beeftv.cn", "global.beefapi.com"} {
		t.Run(host, func(t *testing.T) {
			now := time.Unix(1_700_100_000, 0)
			useIsolatedExternalAPIStores(t, &now)
			// Configure distinctive non-trivial ceilings (17 / 37 / 91) and drive the real middleware to 429.
			setExternalAPILimitsForTest(t, false, 17, 37, 91)

			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set("id", 701)
				c.Set("token_id", 8001)
				c.Next()
			}, RelayUserConcurrencyLimit())
			r.POST("/v1/images/generations", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
			r.POST("/v1/chat/completions", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })

			// 1. Oversized IPM (n=38 > cap=37): x-should-retry=false, no cap number, no bogus "60s retry".
			overReq := httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"cat","n":38}`))
			overReq.Header.Set("Content-Type", "application/json")
			overRec := httptest.NewRecorder()
			r.ServeHTTP(overRec, overReq)
			require.Equal(t, http.StatusTooManyRequests, overRec.Code)
			require.Equal(t, "false", overRec.Header().Get("x-should-retry"))
			code, msg := decodeError(t, overRec)
			require.Equal(t, "external_api_ipm_limit_reached", code)
			require.NotContains(t, msg, "37")
			require.NotContains(t, msg, "60")
			require.NotContains(t, msg, "额度")

			// 2. Normal IPM hit (4 * 9 = 36 ok, next n=2 exceeds 37).
			for i := 0; i < 4; i++ {
				req := httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"cat","n":9}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code)
			}
			ipmReq := httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"cat","n":2}`))
			ipmReq.Header.Set("Content-Type", "application/json")
			ipmRec := httptest.NewRecorder()
			r.ServeHTTP(ipmRec, ipmReq)
			require.Equal(t, http.StatusTooManyRequests, ipmRec.Code)
			code, msg = decodeError(t, ipmRec)
			require.Equal(t, "external_api_ipm_limit_reached", code)
			require.NotContains(t, msg, "37")
			require.NotContains(t, msg, "额度")
			if host == "global.beefapi.com" {
				require.Contains(t, msg, "image rate limit")
			} else {
				require.Contains(t, msg, "生图频率已达上限")
			}

			// 3. RPM hit after 91 total calls (already 4 image calls used; next 87 chat calls pass, 92nd hits 91).
			for i := 0; i < 87; i++ {
				req := httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code)
			}
			rpmReq := httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`))
			rpmReq.Header.Set("Content-Type", "application/json")
			rpmRec := httptest.NewRecorder()
			r.ServeHTTP(rpmRec, rpmReq)
			require.Equal(t, http.StatusTooManyRequests, rpmRec.Code)
			code, msg = decodeError(t, rpmRec)
			require.Equal(t, "external_api_rpm_limit_reached", code)
			require.NotContains(t, msg, "91")
			require.NotContains(t, msg, "额度")
			if host == "global.beefapi.com" {
				require.Contains(t, msg, "request rate limit")
			} else {
				require.Contains(t, msg, "调用频率已达上限")
			}

			// 4. Concurrency and account-concurrency OpenAI routes emit stable error.code, site language, and zero digits.
			runAbort := func(abort func(*gin.Context)) (string, string) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/chat/completions", nil)
				abort(c)
				require.Equal(t, http.StatusTooManyRequests, rec.Code)
				return decodeError(t, rec)
			}

			code, msg = runAbort(abortExternalAPIConcurrencyLimited)
			require.Equal(t, "external_api_concurrency_limit_reached", code)
			require.NotRegexp(t, `\d`, msg)
			if host == "global.beefapi.com" {
				require.Contains(t, msg, "concurrency")
			} else {
				require.Contains(t, msg, "并发")
			}

			code, msg = runAbort(abortRelayUserConcurrencyLimited)
			require.Equal(t, "user_concurrency_limit_reached", code)
			require.NotRegexp(t, `\d`, msg)
			if host == "global.beefapi.com" {
				require.Contains(t, msg, "Account concurrency limit")
			} else {
				require.Contains(t, msg, "并发上限")
			}

			// 5. IP ingress rate & concurrency limits emit stable code, site language, and zero digits.
			prevIngressCfg := common.GetRelayIngressLimitConfig()
			prevIngressStore := fallbackRelayIngressStore
			t.Cleanup(func() {
				common.SetRelayIngressLimitConfig(prevIngressCfg)
				fallbackRelayIngressStore = prevIngressStore
			})
			fallbackRelayIngressStore = newMemoryRelayIngressStore()
			common.SetRelayIngressLimitConfig(common.RelayIngressLimitConfig{
				Enabled:            true,
				RatePerSecond:      1,
				Burst:              1,
				MaxConcurrentPerIP: 23,
			})
			ingressRouter := gin.New()
			ingressRouter.Use(RelayIngressLimit())
			ingressRouter.POST("/v1/chat/completions", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })

			firstIP := httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/chat/completions", nil)
			firstIP.RemoteAddr = "198.51.100.10:1234"
			firstRec := httptest.NewRecorder()
			ingressRouter.ServeHTTP(firstRec, firstIP)
			require.Equal(t, http.StatusOK, firstRec.Code)

			secondIP := httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/chat/completions", nil)
			secondIP.RemoteAddr = "198.51.100.10:1234"
			secondRec := httptest.NewRecorder()
			ingressRouter.ServeHTTP(secondRec, secondIP)
			require.Equal(t, http.StatusTooManyRequests, secondRec.Code)
			code, msg = decodeError(t, secondRec)
			require.Equal(t, "ip_rate_limit_reached", code)
			require.NotRegexp(t, `\d`, msg)
			if host == "global.beefapi.com" {
				require.Contains(t, msg, "Request rate limit reached for this IP")
			} else {
				require.Contains(t, msg, "请求速率已达到上限")
			}

			// 6. ModelRequestRateLimit i18n copy does not reveal Max/Minutes.
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/chat/completions", nil)
			if host == "global.beefapi.com" {
				c.Request.Header.Set("Accept-Language", "en")
			} else {
				c.Request.Header.Set("Accept-Language", "zh-CN")
			}
			require.NotRegexp(t, `\d`, i18n.T(c, i18n.MsgRateLimitReached))
			require.NotRegexp(t, `\d`, i18n.T(c, i18n.MsgRateLimitTotalReached))
		})
	}
}

func TestExternalAPIModelConcurrencyAndRPMIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clock := time.Unix(1_700_000_000, 0)
	useIsolatedExternalAPIStores(t, &clock)

	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevCfg := common.GetRelayIngressLimitConfig()
	prevModels := operation_setting.GetExternalAPIModelLimits()
	prevCountFn := service.ExternalAPIActiveConcurrencyCountFn
	prevModelCountFn := service.ExternalAPIModelActiveConcurrencyCountFn

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.Task{}, &model.DesktopAuthDevice{}))
	model.DB = db
	common.RedisEnabled = false
	cfg := prevCfg
	cfg.UserConcurrencyEnabled = false
	common.SetRelayIngressLimitConfig(cfg)
	service.ExternalAPIActiveConcurrencyCountFn = countActiveExternalAPIConcurrencyLeases
	service.ExternalAPIModelActiveConcurrencyCountFn = countActiveExternalAPIConcurrencyLeasesForModel

	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.SetRelayIngressLimitConfig(prevCfg)
		operation_setting.GetTokenSetting().ExternalAPIModelLimits = prevModels
		operation_setting.RefreshTokenSettingSnapshot()
		service.ExternalAPIActiveConcurrencyCountFn = prevCountFn
		service.ExternalAPIModelActiveConcurrencyCountFn = prevModelCountFn
	})

	// Global defaults: 2 concurrent, 2 IPM, 2 RPM; model override: video-depth = 4 concurrent / 5 RPM.
	setExternalAPILimitsForTest(t, false, 2, 2, 2)
	operation_setting.GetTokenSetting().ExternalAPIModelLimits = map[string]operation_setting.ExternalAPIModelLimit{
		"video-depth-anything-small-beeftv": {MaxConcurrent: 4, RequestRPM: 5},
		"seedance-2.5":                      {MaxConcurrent: 1},
	}
	operation_setting.RefreshTokenSettingSnapshot()

	// 1. 4-tier precedence resolution (including -compact fallback).
	baseCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	baseCtx.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
	baseCtx.Set("id", 501)
	baseCtx.Set("token_id", 9001)
	common.SetContextKey(baseCtx, constant.ContextKeyUserSetting, dto.UserSetting{
		ExternalAPIMaxConcurrent: 3,
		ExternalAPIRequestRPM:    4,
		ExternalAPIModelLimits: map[string]operation_setting.ExternalAPIModelLimit{
			"video-depth-anything-small-beeftv": {MaxConcurrent: 6, RequestRPM: 8},
		},
	})
	// user×model wins over global model.
	res := service.ResolveExternalAPIMaxConcurrent(baseCtx, 501, "video-depth-anything-small-beeftv")
	require.Equal(t, 6, res.Limit)
	require.True(t, res.Isolated)
	require.Equal(t, "video-depth-anything-small-beeftv", res.ScopeModel)

	rpmRes := service.ResolveExternalAPIRequestRPM(baseCtx, 501, "Video-Depth-Anything-Small-BeefTV")
	require.Equal(t, 8, rpmRes.Limit)
	require.True(t, rpmRes.Isolated)

	// global model wins over user generic (even with -openai-compact suffix).
	res = service.ResolveExternalAPIMaxConcurrent(baseCtx, 501, "seedance-2.5-openai-compact")
	require.Equal(t, 1, res.Limit)
	require.True(t, res.Isolated)
	require.Equal(t, "seedance-2.5", res.ScopeModel)

	// user generic wins over global default for unconfigured models.
	res = service.ResolveExternalAPIMaxConcurrent(baseCtx, 501, "deepseek-v4.1-flash")
	require.Equal(t, 3, res.Limit)
	require.False(t, res.Isolated)

	// 2. Async video isolated bucket: user 502 has global=2, video-depth=4.
	// Submit 4 video-depth tasks -> all admitted; 5th rejected; 2 generic video tasks still admitted!
	admit := func(userID, tokenID int, modelName, subID string, desktop bool) error {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
		c.Set("id", userID)
		c.Set("token_id", tokenID)
		c.Set("original_model", modelName)
		if desktop {
			common.SetContextKey(c, constant.ContextKeyTokenDesktopManaged, true)
		}
		sub := &model.VideoSubmission{
			ID:      subID,
			UserID:  userID,
			TokenID: tokenID,
			Market:  model.WalletMarketEnterprise,
			State:   "submitting",
		}
		require.NoError(t, db.Create(sub).Error)
		c.Set(service.VideoSubmissionContextKey, sub)
		return service.AdmitVideoRequest(c, 1, 1)
	}

	for i := 0; i < 4; i++ {
		require.NoError(t, admit(502, 9002, "video-depth-anything-small-beeftv", fmt.Sprintf("vd-%d", i), false))
	}
	require.ErrorIs(t, admit(502, 9002, "video-depth-anything-small-beeftv", "vd-overflow", false), model.ErrExternalVideoConcurrency)

	// Generic models are NOT consumed by isolated video-depth tasks.
	require.NoError(t, admit(502, 9002, "kling-4.5-preview", "gen-0", false))
	require.NoError(t, admit(502, 9002, "kling-4.5-preview", "gen-1", false))
	require.ErrorIs(t, admit(502, 9002, "kling-4.5-preview", "gen-overflow", false), model.ErrExternalVideoConcurrency)

	// Desktop-managed token for the SAME user 502 stays exempt on video-depth and generic models.
	require.NoError(t, admit(502, 9003, "video-depth-anything-small-beeftv", "vd-desk", true))
	require.NoError(t, admit(502, 9003, "kling-4.5-preview", "gen-desk", true))

	// 3. Isolated RPM check via middleware: global RPM=2, video-depth RPM=5.
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 503)
		c.Set("token_id", 9004)
		c.Next()
	}, RelayUserConcurrencyLimit())
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	r.POST("/v1/images/generations", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	postModel := func(path, body string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn"+path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec.Code
	}

	// 5 calls to video-depth pass (above global RPM=2), 6th hits 429 RPM.
	for i := 0; i < 5; i++ {
		require.Equal(t, http.StatusOK, postModel("/v1/chat/completions", `{"model":"video-depth-anything-small-beeftv"}`))
	}
	require.Equal(t, http.StatusTooManyRequests, postModel("/v1/chat/completions", `{"model":"video-depth-anything-small-beeftv"}`))

	// Generic model still has its full 2 RPM untouched.
	require.Equal(t, http.StatusOK, postModel("/v1/chat/completions", `{"model":"deepseek-v4.1-flash"}`))
	require.Equal(t, http.StatusOK, postModel("/v1/chat/completions", `{"model":"deepseek-v4.1-flash"}`))
	require.Equal(t, http.StatusTooManyRequests, postModel("/v1/chat/completions", `{"model":"deepseek-v4.1-flash"}`))

	// 4. Atomic split-key check: image request exceeding isolated model RPM does NOT burn global IPM.
	operation_setting.GetTokenSetting().ExternalAPIModelLimits = map[string]operation_setting.ExternalAPIModelLimit{
		"gpt-image-1": {RequestRPM: 1},
	}
	operation_setting.RefreshTokenSettingSnapshot()
	clock = clock.Add(2 * time.Minute)
	// First gpt-image-1 (n=1): consumes 1 IPM (of 2) and 1 isolated RPM (of 1).
	require.Equal(t, http.StatusOK, postModel("/v1/images/generations", `{"model":"gpt-image-1","n":1}`))
	// Second gpt-image-1 (n=1): blocked by isolated RPM=1; MUST NOT burn remaining 1 IPM!
	require.Equal(t, http.StatusTooManyRequests, postModel("/v1/images/generations", `{"model":"gpt-image-1","n":1}`))
	// Another image model (n=1) should still consume the remaining 1 IPM successfully.
	require.Equal(t, http.StatusOK, postModel("/v1/images/generations", `{"model":"seedream-5.0","n":1}`))
	// Now global IPM (2/2) is exhausted.
	require.Equal(t, http.StatusTooManyRequests, postModel("/v1/images/generations", `{"model":"seedream-5.0","n":1}`))
}

func TestExternalAPIRateStoreSplitRedisParity(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	baseTime := time.Unix(1_700_000_000, 0)
	now := baseTime
	redisStore := &redisExternalAPIRateStore{
		client: rdb,
		now:    func() time.Time { return now },
	}
	memStore := newMemoryExternalAPIRateStore()
	memStore.now = func() time.Time { return now }

	ctx := context.Background()
	ipmKey := "777"
	rpmKey := "777:m:gpt-image-1"

	checkBoth := func(imgCost, ipmLim, rpmLim int) externalAPIRateResult {
		t.Helper()
		rRes, rErr := redisStore.CheckAndConsumeSplit(ctx, ipmKey, rpmKey, imgCost, ipmLim, rpmLim)
		require.NoError(t, rErr)
		mRes, mErr := memStore.CheckAndConsumeSplit(ctx, ipmKey, rpmKey, imgCost, ipmLim, rpmLim)
		require.NoError(t, mErr)
		require.Equal(t, mRes, rRes, "redis and memory split-key stores diverged at %v", now)
		return rRes
	}

	// 1. Consume 1 IPM (of 2) and 1 isolated RPM (of 1).
	require.Equal(t, externalAPIRateAllowed, checkBoth(1, 2, 1).Blocked)
	// 2. Verify TTL was applied to both split keys.
	require.True(t, mr.TTL(externalAPIRateRedisKeyPrefix+ipmKey) > 0)
	require.True(t, mr.TTL(externalAPIRateRedisKeyPrefix+rpmKey) > 0)

	// 3. RPM rejection must NOT burn the remaining 1 IPM slot.
	require.Equal(t, externalAPIRateBlockedRPM, checkBoth(1, 2, 1).Blocked)
	// Advance clock backwards slightly (skew) -> clamping keeps counters intact.
	now = baseTime.Add(-15 * time.Second)
	require.Equal(t, externalAPIRateBlockedRPM, checkBoth(1, 2, 1).Blocked)
	// A different model using only the shared IPM key still gets its remaining 1 IPM slot.
	rOther, err := redisStore.CheckAndConsumeSplit(ctx, ipmKey, "777:m:seedream-5.0", 1, 2, 5)
	require.NoError(t, err)
	mOther, err := memStore.CheckAndConsumeSplit(ctx, ipmKey, "777:m:seedream-5.0", 1, 2, 5)
	require.NoError(t, err)
	require.Equal(t, mOther, rOther)
	require.Equal(t, externalAPIRateAllowed, rOther.Blocked)

	// 4. Advance past the sliding window: IPM (2/2) blocks before RPM is mutated.
	now = baseTime.Add(125 * time.Second)
	require.Equal(t, externalAPIRateBlockedIPM, checkBoth(3, 2, 10).Blocked)
	// RPM key still untouched in the new window (can accept 1 call with imgCost=0).
	require.Equal(t, externalAPIRateAllowed, checkBoth(0, 2, 1).Blocked)
}

func TestExternalAPIRemixModelAttribution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clock := time.Unix(1_700_001_000, 0)
	useIsolatedExternalAPIStores(t, &clock)

	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevCfg := common.GetRelayIngressLimitConfig()
	prevModels := operation_setting.GetExternalAPIModelLimits()
	prevCountFn := service.ExternalAPIActiveConcurrencyCountFn
	prevModelCountFn := service.ExternalAPIModelActiveConcurrencyCountFn

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.Task{}, &model.DesktopAuthDevice{}, &model.WebAuthCode{}))
	model.DB = db
	common.RedisEnabled = false
	cfg := prevCfg
	cfg.UserConcurrencyEnabled = false
	common.SetRelayIngressLimitConfig(cfg)
	service.ExternalAPIActiveConcurrencyCountFn = countActiveExternalAPIConcurrencyLeases
	service.ExternalAPIModelActiveConcurrencyCountFn = countActiveExternalAPIConcurrencyLeasesForModel

	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.SetRelayIngressLimitConfig(prevCfg)
		operation_setting.GetTokenSetting().ExternalAPIModelLimits = prevModels
		operation_setting.RefreshTokenSettingSnapshot()
		service.ExternalAPIActiveConcurrencyCountFn = prevCountFn
		service.ExternalAPIModelActiveConcurrencyCountFn = prevModelCountFn
	})

	// Global defaults: 2 concurrent, 5 RPM; video-depth override: 1 concurrent, 1 RPM.
	setExternalAPILimitsForTest(t, false, 2, 0, 5)
	operation_setting.GetTokenSetting().ExternalAPIModelLimits = map[string]operation_setting.ExternalAPIModelLimit{
		"video-depth-anything-small-beeftv": {MaxConcurrent: 1, RequestRPM: 1},
	}
	operation_setting.RefreshTokenSettingSnapshot()

	origin := &model.Task{
		TaskID: "task_remix_origin_1",
		UserId: 601,
		Status: model.TaskStatusSuccess,
		Properties: model.Properties{
			OriginModelName: "video-depth-anything-small-beeftv",
		},
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
			TokenId:      9101,
		},
	}
	require.NoError(t, db.Create(origin).Error)

	// 1. Middleware resolves remix model from origin task (no model field in body) and enforces RPM=1.
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 601)
		c.Set("token_id", 9101)
		c.Next()
	}, RelayUserConcurrencyLimit())
	r.POST("/v1/videos/:video_id/remix", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	postRemix := func() int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos/task_remix_origin_1/remix", bytes.NewBufferString(`{"prompt":"remix me"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusOK, postRemix())
	require.Equal(t, http.StatusTooManyRequests, postRemix())

	// 2. AdmitVideoRequestForModel enforces isolated model concurrency=1 and persists model_name on VideoSubmission.
	admitRemix := func(subID string) error {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos/task_remix_origin_1/remix", nil)
		c.Set("id", 601)
		c.Set("token_id", 9101)
		sub := &model.VideoSubmission{
			ID:      subID,
			UserID:  601,
			TokenID: 9101,
			Market:  model.WalletMarketEnterprise,
			State:   "submitting",
		}
		require.NoError(t, db.Create(sub).Error)
		c.Set(service.VideoSubmissionContextKey, sub)
		return service.AdmitVideoRequestForModel(c, 1, 1, "video-depth-anything-small-beeftv")
	}
	require.NoError(t, admitRemix("remix-sub-1"))
	var saved model.VideoSubmission
	require.NoError(t, db.First(&saved, "id = ?", "remix-sub-1").Error)
	require.Equal(t, "video-depth-anything-small-beeftv", saved.ModelName)
	require.ErrorIs(t, admitRemix("remix-sub-2"), model.ErrExternalVideoConcurrency)
}

func TestExternalAPIWebManagedTokenExemption(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clock := time.Unix(1_700_002_000, 0)
	useIsolatedExternalAPIStores(t, &clock)

	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevModels := operation_setting.GetExternalAPIModelLimits()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.Task{}, &model.DesktopAuthDevice{}, &model.WebAuthCode{}))
	model.DB = db
	common.RedisEnabled = false

	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		operation_setting.GetTokenSetting().ExternalAPIModelLimits = prevModels
		operation_setting.RefreshTokenSettingSnapshot()
	})

	setExternalAPILimitsForTest(t, false, 1, 0, 0)
	operation_setting.GetTokenSetting().ExternalAPIModelLimits = map[string]operation_setting.ExternalAPIModelLimit{
		"video-depth-anything-small-beeftv": {MaxConcurrent: 1},
	}
	operation_setting.RefreshTokenSettingSnapshot()

	// Seed a minted beeftv-web session token (used_time > 0).
	webTokID := 9200
	manualTokID := 9201
	require.NoError(t, db.Create(&model.WebAuthCode{
		CodeHash:            model.HashWebAuthCode("web-code-9200"),
		ClientID:            model.WebAuthBeefTVClientID,
		UserID:              602,
		RedirectURI:         "direct-login",
		CodeChallenge:       "direct-login",
		CodeChallengeMethod: model.WebAuthCodeChallengeS256,
		TokenID:             webTokID,
		CreatedTime:         100,
		ExpiresTime:         200,
		UsedTime:            150,
	}).Error)

	// Seed an active task AND an unlinked submission on the web-managed token for both isolated and generic models.
	require.NoError(t, db.Create(&model.Task{
		TaskID: "task_web_depth",
		UserId: 602,
		Status: model.TaskStatusInProgress,
		Action: constant.TaskActionGenerate,
		Properties: model.Properties{
			OriginModelName: "video-depth-anything-small-beeftv",
		},
		PrivateData: model.TaskPrivateData{TokenId: webTokID},
	}).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID:             "sub_web_generic",
		UserID:         602,
		TokenID:        webTokID,
		ChannelID:      1,
		ModelName:      "kling-4.5-preview",
		State:          "submitting",
		RequestedCount: 2,
	}).Error)

	// External counts MUST completely ignore beeftv-web managed tasks & unlinked submissions.
	require.Zero(t, model.CountUserExternalInflightVideosForModel(context.Background(), 602, "video-depth-anything-small-beeftv"))
	require.Zero(t, model.CountUserExternalInflightVideosExcludingModels(context.Background(), 602, map[string]struct{}{
		"video-depth-anything-small-beeftv": {},
	}))

	// Manual external API key still gets its full capacity on both isolated and generic buckets.
	admitManual := func(modelName, subID string) error {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
		c.Set("id", 602)
		c.Set("token_id", manualTokID)
		sub := &model.VideoSubmission{
			ID:      subID,
			UserID:  602,
			TokenID: manualTokID,
			Market:  model.WalletMarketEnterprise,
			State:   "submitting",
		}
		require.NoError(t, db.Create(sub).Error)
		c.Set(service.VideoSubmissionContextKey, sub)
		return service.AdmitVideoRequestForModel(c, 1, 1, modelName)
	}
	require.NoError(t, admitManual("video-depth-anything-small-beeftv", "manual-depth-1"))
	require.ErrorIs(t, admitManual("video-depth-anything-small-beeftv", "manual-depth-2"), model.ErrExternalVideoConcurrency)
	require.NoError(t, admitManual("kling-4.5-preview", "manual-gen-1"))
	require.ErrorIs(t, admitManual("kling-4.5-preview", "manual-gen-2"), model.ErrExternalVideoConcurrency)
}

func TestExternalAPISunoMidjourneyRealtimeModelResolution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clock := time.Unix(1_700_003_000, 0)
	useIsolatedExternalAPIStores(t, &clock)

	prevModels := operation_setting.GetExternalAPIModelLimits()
	prevCfg := common.GetRelayIngressLimitConfig()
	cfg := prevCfg
	cfg.UserConcurrencyEnabled = false
	common.SetRelayIngressLimitConfig(cfg)
	t.Cleanup(func() {
		common.SetRelayIngressLimitConfig(prevCfg)
		operation_setting.GetTokenSetting().ExternalAPIModelLimits = prevModels
		operation_setting.RefreshTokenSettingSnapshot()
	})

	// Global defaults: 0 (unlimited), per-model RPM=1 on suno/mj/realtime models.
	setExternalAPILimitsForTest(t, false, 0, 0, 0)
	operation_setting.GetTokenSetting().ExternalAPIModelLimits = map[string]operation_setting.ExternalAPIModelLimit{
		"suno_music":              {RequestRPM: 1},
		"mj_imagine":              {RequestRPM: 1},
		"gpt-4o-realtime-preview": {RequestRPM: 1},
	}
	operation_setting.RefreshTokenSettingSnapshot()

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 603)
		c.Set("token_id", 9301)
		c.Next()
	}, RelayUserConcurrencyLimit())
	r.POST("/suno/submit/:action", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/mj/submit/imagine", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/v1/realtime", func(c *gin.Context) { c.Status(http.StatusOK) })

	// 1. Suno action-derived model (body has no model field).
	callSuno := func() int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/suno/submit/music", bytes.NewBufferString(`{"prompt":"rainy jazz"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusOK, callSuno())
	require.Equal(t, http.StatusTooManyRequests, callSuno())

	// 2. Midjourney path-derived model (body has no model field).
	callMJ := func() int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/mj/submit/imagine", bytes.NewBufferString(`{"prompt":"cyberpunk cat"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusOK, callMJ())
	require.Equal(t, http.StatusTooManyRequests, callMJ())

	// 3. Realtime websocket query-derived model.
	callRT := func() int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/realtime?model=gpt-4o-realtime-preview", nil)
		req.Header.Set("Upgrade", "websocket")
		r.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusOK, callRT())
	require.Equal(t, http.StatusTooManyRequests, callRT())
}
