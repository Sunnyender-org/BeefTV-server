package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRelayUserConcurrencyMountedBeforeDistributeAcrossGenerationRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")

	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevCfg := common.GetRelayIngressLimitConfig()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.UserWallet{}, &model.VideoSubmission{}, &model.ImageSubmission{}, &model.Channel{}, &model.Ability{}))

	model.DB = db
	common.RedisEnabled = false
	cfg := prevCfg
	cfg.UserConcurrencyEnabled = true
	cfg.DefaultMaxConcurrentPerUser = 1
	common.SetRelayIngressLimitConfig(cfg)

	t.Cleanup(func() {
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.SetRelayIngressLimitConfig(prevCfg)
		_ = sqlDB.Close()
	})

	user := &model.User{
		Id:       501,
		Username: "router_conc_user",
		AffCode:  "rc501",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    1000000,
	}
	require.NoError(t, db.Create(user).Error)

	tokenKey := "routerconcurrencytokenkey1234567890abcdef12345678"
	token := &model.Token{
		Id:             601,
		UserId:         user.Id,
		Key:            tokenKey,
		Status:         common.TokenStatusEnabled,
		Name:           "router-conc-key",
		UnlimitedQuota: true,
		ExpiredTime:    -1,
		Group:          "default",
	}
	require.NoError(t, db.Create(token).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	SetVideoRouter(engine)

	// Mount a test-only slot holder using the exact same middleware so we can hold
	// User 501's 1/1 slot and verify real route wiring + middleware ordering.
	holdStarted := make(chan struct{})
	releaseHold := make(chan struct{})
	holdDone := make(chan int, 1)
	engine.POST("/_test/hold-user-slot", func(c *gin.Context) {
		c.Set("id", user.Id)
		c.Next()
	}, middleware.RelayUserConcurrencyLimit(), func(c *gin.Context) {
		close(holdStarted)
		<-releaseHold
		c.Status(http.StatusOK)
	})

	go func() {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/_test/hold-user-slot", nil))
		holdDone <- rec.Code
	}()
	select {
	case <-holdStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("slot holder did not start")
	}
	defer func() {
		close(releaseHold)
		select {
		case <-holdDone:
		case <-time.After(2 * time.Second):
		}
	}()

	authHeader := "Bearer sk-" + tokenKey

	gatedRoutes := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "v1 chat", method: http.MethodPost, path: "/v1/chat/completions", body: `{"model":"gpt-4o","messages":[]}`},
		{name: "v1 chat spoofed action", method: http.MethodPost, path: "/v1/chat/completions?Action=CVSync2AsyncGetResult", body: `{"model":"gpt-4o","messages":[]}`},
		{name: "v1 images", method: http.MethodPost, path: "/v1/images/generations", body: `{"model":"seedream","prompt":"cat"}`},
		{name: "v1 media tasks", method: http.MethodPost, path: "/v1/media/tasks", body: `{"task_ref":"idem-v1-media-tasks","media_type":"image","model":"seedream","operation":"generate","input":{"prompt":"cat"}}`},
		{name: "codex responses", method: http.MethodPost, path: "/responses", body: `{"model":"gpt-5","input":"hi"}`},
		{name: "gemini v1beta", method: http.MethodPost, path: "/v1beta/models/gemini-2.5-flash:generateContent", body: `{}`},
		{name: "suno submit", method: http.MethodPost, path: "/suno/submit/music", body: `{"prompt":"song"}`},
		{name: "mj submit imagine", method: http.MethodPost, path: "/mj/submit/imagine", body: `{"prompt":"cat"}`},
		{name: "v1 videos", method: http.MethodPost, path: "/v1/videos", body: `{"model":"veo","prompt":"cat"}`},
		{name: "v1 video generations", method: http.MethodPost, path: "/v1/video/generations", body: `{"model":"veo","prompt":"cat"}`},
		{name: "v1 media upscale", method: http.MethodPost, path: "/v1/media-upscale/tasks", body: `{"model":"fal-upscale","video_url":"https://example.com/a.mp4"}`},
		{name: "v1 subtitle erase", method: http.MethodPost, path: "/v1/video-subtitle-erase/tasks", body: `{"video_url":"https://example.com/a.mp4"}`},
		{name: "v1 smart erase", method: http.MethodPost, path: "/v1/video-smart-erase/tasks", body: `{"video_url":"https://example.com/a.mp4"}`},
		{name: "kling text2video", method: http.MethodPost, path: "/kling/v1/videos/text2video", body: `{"model_name":"kling-v2","prompt":"cat"}`},
		{name: "jimeng submit", method: http.MethodPost, path: "/jimeng/?Action=CVSync2AsyncSubmitTask&Version=2022-08-31", body: `{"req_key":"jimeng","prompt":"cat"}`},
	}

	for _, tc := range gatedRoutes {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", authHeader)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "idem-"+strings.ReplaceAll(tc.name, " ", "-"))
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equalf(t, http.StatusTooManyRequests, rec.Code, "route %s (%s %s) body=%s", tc.name, tc.method, tc.path, rec.Body.String())
		require.Equalf(t, "relay-user", rec.Header().Get("X-BeefAPI-Limit-Scope"), "route %s must be gated by relay-user before Distribute", tc.name)
	}

	ungatedReadRoutes := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "suno fetch", method: http.MethodPost, path: "/suno/fetch", body: `{"ids":["1"]}`},
		{name: "mj list-by-condition", method: http.MethodPost, path: "/mj/task/list-by-condition", body: `{"ids":["1"]}`},
		{name: "jimeng get result", method: http.MethodPost, path: "/jimeng/?Action=CVSync2AsyncGetResult&Version=2022-08-31", body: `{"req_key":"jimeng","task_id":"t1"}`},
		{name: "video get task", method: http.MethodGet, path: "/v1/videos/task_123", body: ""},
	}

	for _, tc := range ungatedReadRoutes {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", authHeader)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.NotEqualf(t, "relay-user", rec.Header().Get("X-BeefAPI-Limit-Scope"), "read-only route %s (%s %s) must bypass user concurrency limit", tc.name, tc.method, tc.path)
	}
}
