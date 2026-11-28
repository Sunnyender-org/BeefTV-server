package common

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestDefaultTrustedProxyCIDRsIncludeCloudflare(t *testing.T) {
	cidrs := DefaultTrustedProxyCIDRs()
	expected := []string{
		"162.158.0.0/15",
		"172.64.0.0/13",
		"2400:cb00::/32",
	}
	for _, want := range expected {
		found := false
		for _, cidr := range cidrs {
			if cidr == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected default trusted proxies to include %s", want)
		}
	}
}

func TestClientIPUsesForwardedForChainWhenRemoteProxyTrusted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.TrustedPlatform = ""
	engine.RemoteIPHeaders = []string{"X-Forwarded-For", "X-Real-IP"}
	if err := engine.SetTrustedProxies(DefaultTrustedProxyCIDRs()); err != nil {
		t.Fatalf("SetTrustedProxies failed: %v", err)
	}

	engine.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, c.ClientIP())
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "162.158.179.217:443"
	req.Header.Set("CF-Connecting-IP", "203.0.113.8")
	req.Header.Set("X-Forwarded-For", "203.0.113.8, 162.158.179.217")
	req.Header.Set("X-Real-IP", "162.158.179.217")

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	if got := w.Body.String(); got != "203.0.113.8" {
		t.Fatalf("ClientIP() = %s, want 203.0.113.8", got)
	}
}

func TestClientIPUsesForwardedForBehindLocalProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.TrustedPlatform = ""
	engine.RemoteIPHeaders = []string{"X-Forwarded-For", "X-Real-IP"}
	if err := engine.SetTrustedProxies(DefaultTrustedProxyCIDRs()); err != nil {
		t.Fatalf("SetTrustedProxies failed: %v", err)
	}

	engine.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, c.ClientIP())
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:443"
	req.Header.Set("CF-Connecting-IP", "203.0.113.8")
	req.Header.Set("X-Forwarded-For", "203.0.113.8, 162.158.179.217")
	req.Header.Set("X-Real-IP", "162.158.179.217")

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	if got := w.Body.String(); got != "203.0.113.8" {
		t.Fatalf("ClientIP() = %s, want 203.0.113.8", got)
	}
}

func TestClientIPIgnoresDirectOriginCloudflareHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.TrustedPlatform = ""
	engine.RemoteIPHeaders = []string{"X-Forwarded-For", "X-Real-IP"}
	if err := engine.SetTrustedProxies(DefaultTrustedProxyCIDRs()); err != nil {
		t.Fatalf("SetTrustedProxies failed: %v", err)
	}

	engine.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, c.ClientIP())
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:443"
	req.Header.Set("CF-Connecting-IP", "203.0.113.8")
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.66")

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	if got := w.Body.String(); got != "198.51.100.66" {
		t.Fatalf("ClientIP() = %s, want 198.51.100.66", got)
	}
}

func TestNormalizeRegisterIPKey(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty", raw: "", want: ""},
		{name: "ipv4", raw: "203.0.113.8", want: "203.0.113.8"},
		{name: "ipv6 full", raw: "2602:ffe4:c03:92ef:cf30:a028:5889:b469", want: "2602:ffe4:c03:92ef::/64"},
		{name: "ipv4 mapped ipv6", raw: "::ffff:203.0.113.8", want: "203.0.113.8"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeRegisterIPKey(tc.raw); got != tc.want {
				t.Fatalf("NormalizeRegisterIPKey(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}
