package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestParseRealtimeWorkspaceHost(t *testing.T) {
	host, err := parseRealtimeWorkspaceHost("https://LLM-6DYJY1RP17W0XCT9.cn-beijing.maas.aliyuncs.com/")
	require.NoError(t, err)
	require.Equal(t, "llm-6dyjy1rp17w0xct9.cn-beijing.maas.aliyuncs.com", host)

	for _, bad := range []string{
		"evil.example.com",
		"https://user:pass@llm-demo.cn-beijing.maas.aliyuncs.com",
		"llm-demo.cn-beijing.maas.aliyuncs.com?redirect=https://evil.com",
		"llm-demo.cn-beijing.maas.aliyuncs.com#frag",
		"http://llm-demo.cn-beijing.maas.aliyuncs.com",
	} {
		_, err := parseRealtimeWorkspaceHost(bad)
		require.Error(t, err, "expected error for host=%q", bad)
	}
}

func TestRealtimeVoiceStatusAndTokenAllowlist(t *testing.T) {
	var seenAuth, seenQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      "st-test-ephemeral-token",
			"expires_at": time.Now().Add(180 * time.Second).Unix(),
		})
	}))
	defer upstream.Close()

	cfg := realtimeVoiceConfig{
		apiKey:        "sk-minter-secret",
		workspaceHost: strings.TrimPrefix(upstream.URL, "http://"),
		scheme:        "http",
		model:         "qwen3.8-omni-flash-realtime",
		allowlist:     parseRealtimeAllowlistUserIDs("1, 2"),
		ttlSeconds:    120,
	}

	gin.SetMode(gin.TestMode)
	callMint := func(uid int) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/realtime/voice/token", nil)
		writeRealtimeVoiceToken(c, upstream.Client(), cfg, uid)
		return rec
	}

	rec := callMint(3)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Empty(t, seenAuth)

	rec = callMint(2)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "Bearer sk-minter-secret", seenAuth)
	require.Equal(t, "expire_in_seconds=120", seenQuery)
	require.Contains(t, rec.Body.String(), `"token":"st-test-ephemeral-token"`)
	require.NotContains(t, rec.Body.String(), "sk-minter-secret")

	// Empty allowlist with valid credentials must fail closed.
	emptyCfg := cfg
	emptyCfg.allowlist = map[int]struct{}{}
	rec = httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/realtime/voice/token", nil)
	writeRealtimeVoiceToken(c, upstream.Client(), emptyCfg, 1)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestRealtimeVoiceRejectsRedirectAndNonEphemeralToken(t *testing.T) {
	leaked := false
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked = true
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer trap.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, trap.URL, http.StatusFound)
	}))
	defer redirector.Close()

	cfg := realtimeVoiceConfig{
		apiKey:        "sk-minter-secret",
		workspaceHost: strings.TrimPrefix(redirector.URL, "http://"),
		scheme:        "http",
		model:         "qwen3.8-omni-flash-realtime",
		allowlist:     map[int]struct{}{1: {}},
		ttlSeconds:    180,
	}
	_, err := mintBailianRealtimeToken(t.Context(), newRealtimeVoiceHTTPClient(), cfg)
	require.Error(t, err)
	require.False(t, leaked, "permanent key must never follow redirects")

	nonEphemeral := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "sk-oops-permanent"})
	}))
	defer nonEphemeral.Close()
	cfg.workspaceHost = strings.TrimPrefix(nonEphemeral.URL, "http://")
	_, err = mintBailianRealtimeToken(t.Context(), newRealtimeVoiceHTTPClient(), cfg)
	require.Error(t, err)
}

func TestRealtimeVoiceStatusFailClosedAndTTLClamp(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(keyFile, []byte("sk-file-secret\n"), 0o600))

	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("REALTIME_VOICE_API_KEY", "")
	t.Setenv("REALTIME_VOICE_API_KEY_FILE", keyFile)
	t.Setenv("REALTIME_VOICE_WORKSPACE_HOST", "llm-demo.cn-beijing.maas.aliyuncs.com")
	t.Setenv("REALTIME_VOICE_ALLOWLIST_USER_IDS", "")
	t.Setenv("REALTIME_VOICE_TOKEN_TTL_SECONDS", "999")

	cfg, err := loadRealtimeVoiceConfig()
	require.NoError(t, err)
	require.Equal(t, maxRealtimeVoiceTTLSeconds, cfg.ttlSeconds)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.SiteContext())
	r.Use(func(c *gin.Context) { c.Set("id", 1); c.Next() })
	r.GET("/api/beeftv/realtime/voice/status", GetRealtimeVoiceStatus)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/beeftv/realtime/voice/status", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"enabled":false`)
	require.Contains(t, rec.Body.String(), `"allowed":false`)

	t.Setenv("REALTIME_VOICE_ALLOWLIST_USER_IDS", "1")
	t.Setenv("REALTIME_VOICE_TOKEN_TTL_SECONDS", "10")
	cfg, err = loadRealtimeVoiceConfig()
	require.NoError(t, err)
	require.Equal(t, minRealtimeVoiceTTLSeconds, cfg.ttlSeconds)

	// Non-allowlisted user must not see model or ttl_seconds.
	r2 := gin.New()
	r2.Use(middleware.SiteContext())
	r2.Use(func(c *gin.Context) { c.Set("id", 99); c.Next() })
	r2.GET("/api/beeftv/realtime/voice/status", GetRealtimeVoiceStatus)
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/beeftv/realtime/voice/status", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"allowed":false`)
	require.NotContains(t, rec.Body.String(), "model")
	require.NotContains(t, rec.Body.String(), "ttl_seconds")
	require.Equal(t, common.UserStatusEnabled, 1)
}

func TestDesktopRealtimeVoiceRejectsRawAPIKey(t *testing.T) {
	db := setupMPSControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.WebAuthCode{}))
	t.Setenv("ENTERPRISE_ENABLED", "true")

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.SiteContext())
	r.Use(func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("token_id", 999)
		c.Next()
	})
	r.POST("/v1/beeftv/realtime/voice/token", CreateDesktopRealtimeVoiceToken)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/beeftv/realtime/voice/token", nil))
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), "desktop_token_required")
}
