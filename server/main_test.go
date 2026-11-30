package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

func TestRotatingSessionSecretInvalidatesExistingCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldSecret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	newSecret := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	issueRouter := gin.New()
	issueRouter.Use(sessions.Sessions("session", cookie.NewStore([]byte(oldSecret))))
	issueRouter.GET("/issue", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("id", 42)
		if err := session.Save(); err != nil {
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		c.Status(http.StatusNoContent)
	})
	issueRecorder := httptest.NewRecorder()
	issueRouter.ServeHTTP(issueRecorder, httptest.NewRequest(http.MethodGet, "/issue", nil))
	if issueRecorder.Code != http.StatusNoContent {
		t.Fatalf("issue session status = %d, want %d", issueRecorder.Code, http.StatusNoContent)
	}
	cookies := issueRecorder.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("issued cookies = %d, want 1", len(cookies))
	}

	acceptsCookie := func(secret string) bool {
		accepted := false
		router := gin.New()
		router.Use(sessions.Sessions("session", cookie.NewStore([]byte(secret))))
		router.GET("/check", func(c *gin.Context) {
			accepted = sessions.Default(c).Get("id") == 42
			c.Status(http.StatusNoContent)
		})
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/check", nil)
		request.AddCookie(cookies[0])
		router.ServeHTTP(recorder, request)
		return accepted
	}

	if !acceptsCookie(oldSecret) {
		t.Fatal("cookie must verify with the key that issued it")
	}
	if acceptsCookie(newSecret) {
		t.Fatal("cookie issued by the retired key must not verify after rotation")
	}
}

func TestSessionCookieSecure(t *testing.T) {
	oldServerAddress := system_setting.ServerAddress
	t.Cleanup(func() {
		system_setting.ServerAddress = oldServerAddress
	})

	tests := []struct {
		name          string
		env           string
		serverAddress string
		want          bool
	}{
		{name: "https server address enables secure cookies", serverAddress: "https://api.example.com", want: true},
		{name: "http server address keeps local cookies usable", serverAddress: "http://localhost:3000", want: false},
		{name: "env true overrides http server address", env: "true", serverAddress: "http://localhost:3000", want: true},
		{name: "env false overrides https server address", env: "false", serverAddress: "https://api.example.com", want: false},
		{name: "invalid env falls back to server address", env: "maybe", serverAddress: "https://api.example.com", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SESSION_COOKIE_SECURE", tt.env)
			system_setting.ServerAddress = tt.serverAddress
			if got := sessionCookieSecure(); got != tt.want {
				t.Fatalf("sessionCookieSecure() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPprofListenAddr(t *testing.T) {
	t.Setenv("PPROF_ADDR", "")
	if got := pprofListenAddr(); got != "127.0.0.1:8005" {
		t.Fatalf("pprofListenAddr() = %q, want loopback default", got)
	}

	t.Setenv("PPROF_ADDR", "127.0.0.1:19090")
	if got := pprofListenAddr(); got != "127.0.0.1:19090" {
		t.Fatalf("pprofListenAddr() = %q, want env override", got)
	}
}

func TestHTTPServerSecurityDefaults(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})

	appServer := newAppHTTPServer("3011", handler)
	if appServer.Addr != ":3011" {
		t.Fatalf("app server addr = %q, want :3011", appServer.Addr)
	}
	if appServer.ReadHeaderTimeout < 10*time.Second {
		t.Fatalf("app server ReadHeaderTimeout = %s, want at least 10s", appServer.ReadHeaderTimeout)
	}
	if appServer.IdleTimeout == 0 {
		t.Fatal("app server IdleTimeout must be set")
	}

	pprofServer := newPprofServer("127.0.0.1:19090")
	if pprofServer.Addr != "127.0.0.1:19090" {
		t.Fatalf("pprof server addr = %q, want loopback addr", pprofServer.Addr)
	}
	if pprofServer.ReadHeaderTimeout == 0 || pprofServer.IdleTimeout == 0 {
		t.Fatal("pprof server must set request timeouts")
	}
}

func TestSessionStoreUses30DayHttpOnlyStrictCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldServerAddress := system_setting.ServerAddress
	t.Cleanup(func() {
		system_setting.ServerAddress = oldServerAddress
	})
	t.Setenv("SESSION_COOKIE_SECURE", "true")

	router := gin.New()
	router.Use(sessions.Sessions("session", newSessionStore([]byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"))))
	router.GET("/issue", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set("id", 7)
		if err := s.Save(); err != nil {
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		c.Status(http.StatusNoContent)
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/issue", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %d, want 1", len(cookies))
	}
	got := cookies[0]
	if got.MaxAge != 2592000 {
		t.Fatalf("cookie MaxAge = %d, want 2592000", got.MaxAge)
	}
	if !got.HttpOnly || !got.Secure || got.Path != "/" {
		t.Fatalf("cookie flags = HttpOnly:%v Secure:%v Path:%q, want true/true/\"/\"", got.HttpOnly, got.Secure, got.Path)
	}
	if got.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie SameSite = %v, want %v (Strict)", got.SameSite, http.SameSiteStrictMode)
	}
}

func TestResolveAppListenAddr(t *testing.T) {
	for _, tc := range []struct {
		name       string
		listenHost string
		port       string
		dedicated  bool
		want       string
		wantErr    bool
	}{
		{"dedicated empty defaults to loopback", "", "18300", true, "127.0.0.1:18300", false},
		{"multi-site empty binds all interfaces", "", "3000", false, ":3000", false},
		{"explicit ipv4", "0.0.0.0", "18300", true, "0.0.0.0:18300", false},
		{"explicit bare ipv6 loopback", "::1", "18300", true, "[::1]:18300", false},
		{"explicit bracketed ipv6 loopback", "[::1]", "18300", true, "[::1]:18300", false},
		{"explicit bare ipv6 wildcard", "::", "18300", true, "[::]:18300", false},
		{"explicit hostname", "localhost", "18300", true, "localhost:18300", false},
		{"rejects accidental host:port", "127.0.0.1:3000", "18300", true, "", true},
		{"rejects empty port", "127.0.0.1", "", true, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveAppListenAddr(tc.listenHost, tc.port, tc.dedicated)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q:%q, got %q", tc.listenHost, tc.port, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAppDrainTimeoutDefaultAndOverride(t *testing.T) {
	t.Setenv("APP_DRAIN_SECONDS", "")
	if got := appDrainTimeout(); got != 600*time.Second {
		t.Fatalf("default appDrainTimeout() = %s, want 600s", got)
	}

	t.Setenv("APP_DRAIN_SECONDS", "90")
	if got := appDrainTimeout(); got != 90*time.Second {
		t.Fatalf("override appDrainTimeout() = %s, want 90s", got)
	}

	t.Setenv("APP_DRAIN_SECONDS", "invalid")
	if got := appDrainTimeout(); got != 600*time.Second {
		t.Fatalf("invalid env appDrainTimeout() = %s, want 600s fallback", got)
	}
}
