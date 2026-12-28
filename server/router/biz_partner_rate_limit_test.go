package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func TestBizPartnerRateLimitsIsolatedFromGlobalAndDAC(t *testing.T) {
	setupDesktopAuthRouterTestDB(t)

	prevGlobalNum := common.GlobalApiRateLimitNum
	prevGlobalDur := common.GlobalApiRateLimitDuration
	common.GlobalApiRateLimitEnable = true
	common.GlobalApiRateLimitNum = 1
	common.GlobalApiRateLimitDuration = 60
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 2
	common.CriticalRateLimitDuration = 20 * 60
	t.Cleanup(func() {
		common.GlobalApiRateLimitNum = prevGlobalNum
		common.GlobalApiRateLimitDuration = prevGlobalDur
	})

	t.Setenv("BEEFTV_BIZ_EDITION", "true")
	t.Setenv("BEEFTV_BIZ_EXCHANGE_RATE_LIMIT_NUM", "2")
	t.Setenv("BEEFTV_BIZ_S2S_RATE_LIMIT_NUM", "2")
	t.Setenv("BEEFTV_BIZ_S2S_TRUSTED_RATE_LIMIT_NUM", "3")
	// Include overly broad CIDRs (0.0.0.0/1 and IPv4-mapped ::ffff:10.0.0.0/97) alongside valid single IP.
	t.Setenv("BEEFTV_BIZ_S2S_RATE_LIMIT_ALLOWLIST_IPS", "0.0.0.0/1,::ffff:10.0.0.0/97,198.51.100.250")

	router := gin.New()
	router.Use(middleware.RequestId())
	SetApiRouter(router)

	// /api/beeftv/partner/exchange must ignore GlobalApiRateLimitNum=1 and DAC=2, emit JSON 429 + X-Request-Id.
	const exchIP = "198.51.100.200:1234"
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "https://biz.beeftv.cn/api/beeftv/partner/exchange", nil)
		req.Host = "biz.beeftv.cn"
		req.RemoteAddr = exchIP
		router.ServeHTTP(rec, req)
		if i < 2 && rec.Code == http.StatusTooManyRequests {
			t.Fatalf("exchange call %d hit 429 prematurely (global limiter leaked?)", i+1)
		}
		if i == 2 {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("exchange call 3 expected 429, got %d: %s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("X-RateLimit-Policy"); got != "biz-partner-exchange" {
				t.Fatalf("expected X-RateLimit-Policy biz-partner-exchange, got %q", got)
			}
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("expected Retry-After header on exchange 429")
			}
			if rec.Header().Get("X-Request-Id") == "" {
				t.Fatalf("expected X-Request-Id header on exchange 429")
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("exchange 429 body is not valid JSON: %q err=%v", rec.Body.String(), err)
			}
			if body["error"] != "rate_limit_exceeded" || body["error_description"] == "" {
				t.Fatalf("unexpected exchange 429 JSON: %+v", body)
			}
		}
	}

	// Exhausting exchange must NOT consume desktop-auth-code bucket on the same IP.
	dacRec := httptest.NewRecorder()
	router.ServeHTTP(dacRec, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/code", `{
		"client_id":"beeftv-enterprise-v1",
		"client_version":"test",
		"hostname":"Ender-Mac",
		"scope":"inference"
	}`, exchIP))
	if dacRec.Code == http.StatusTooManyRequests {
		t.Fatalf("desktop-auth-code was blocked by biz-partner-exchange bucket")
	}

	// Pre-auth S2S limiter keys strictly by canonical IP: rotating X-BeefTV-Partner MUST NOT bypass it.
	headers := []string{"spoof-1", "spoof-2", "spoof-3"}
	for i, partnerHdr := range headers {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://biz.beeftv.cn/api/beeftv/partner/reconciliation", nil)
		req.Host = "biz.beeftv.cn"
		req.RemoteAddr = exchIP
		req.Header.Set("X-BeefTV-Partner", partnerHdr)
		router.ServeHTTP(rec, req)
		if i < 2 && rec.Code == http.StatusTooManyRequests {
			t.Fatalf("s2s call %d hit 429 prematurely", i+1)
		}
		if i == 2 {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("s2s header rotation call 3 bypassed IP limit: got %d", rec.Code)
			}
			if got := rec.Header().Get("X-RateLimit-Policy"); got != "biz-partner-s2s" {
				t.Fatalf("expected X-RateLimit-Policy biz-partner-s2s, got %q", got)
			}
			if rec.Header().Get("X-Request-Id") == "" {
				t.Fatalf("expected X-Request-Id header on s2s 429")
			}
		}
	}

	// A different IP sending the same partner header is NOT blocked by exchIP's unauthenticated flood.
	otherIPRec := httptest.NewRecorder()
	otherIPReq := httptest.NewRequest(http.MethodGet, "https://biz.beeftv.cn/api/beeftv/partner/orders", nil)
	otherIPReq.Host = "biz.beeftv.cn"
	otherIPReq.RemoteAddr = "198.51.100.201:1234"
	otherIPReq.Header.Set("X-BeefTV-Partner", "spoof-1")
	router.ServeHTTP(otherIPRec, otherIPReq)
	if otherIPRec.Code == http.StatusTooManyRequests {
		t.Fatalf("unauthenticated spoof-1 flood from exchIP must not lock out another IP")
	}

	// Broad CIDR 0.0.0.0/1 must NOT allowlist 10.0.0.5 (stays on untrusted limit=2).
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://biz.beeftv.cn/api/beeftv/partner/reconciliation", nil)
		req.Host = "biz.beeftv.cn"
		req.RemoteAddr = "10.0.0.5:9000"
		router.ServeHTTP(rec, req)
		if i == 2 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("broad CIDR erroneously allowlisted 10.0.0.5, got %d", rec.Code)
		}
	}

	// Explicitly allowlisted IP uses finite trusted budget (3 here), ignoring GlobalApiRateLimitNum=1.
	for i := 0; i < 4; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://biz.beeftv.cn/api/beeftv/partner/reconciliation", nil)
		req.Host = "biz.beeftv.cn"
		req.RemoteAddr = "198.51.100.250:5555"
		router.ServeHTTP(rec, req)
		if i < 3 && rec.Code == http.StatusTooManyRequests {
			t.Fatalf("allowlisted S2S IP call %d hit 429 before finite trusted cap 3", i+1)
		}
		if i == 3 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("allowlisted S2S IP call 4 expected 429 at finite trusted cap 3, got %d", rec.Code)
		}
	}
}
