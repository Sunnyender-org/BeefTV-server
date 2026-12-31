package middleware

import (
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestEnterpriseLocalBoundaryRejectsUnintegratedFundsPaths(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	for _, tc := range []struct {
		method, path, host string
		status             int
	}{
		{"POST", "/api/user/topup", "enterprise.localhost", 503},
		{"POST", "/api/token/1/test", "enterprise.localhost", 503},
		{"POST", "/api/token/batch", "enterprise.localhost", 503},
		{"GET", "/api/token/1/key", "enterprise.localhost", 503},
		{"POST", "/api/token/1/key", "enterprise.localhost", 200},
		{"DELETE", "/api/token/1", "enterprise.localhost", 200},
		{"POST", "/api/subscription/self/refresh", "enterprise.localhost", 503},
		{"POST", "/v1/chat/completions", "enterprise.localhost", 503},
		{"GET", "/api/user/session", "enterprise.localhost", 200},
		{"POST", "/api/user/session", "enterprise.localhost", 503},
		{"GET", "/api/user/self", "enterprise.localhost", 200},
		{"GET", "/api/log/self/stat", "enterprise.localhost", 200},
		{"GET", "/api/status-center", "enterprise.localhost", 200},
		{"POST", "/api/status-center", "enterprise.localhost", 503},
		{"GET", "/api/enterprise/workspace", "enterprise.localhost", 200},
		{"GET", "/api/task", "enterprise.localhost", 200},
		{"GET", "/api/task/self", "enterprise.localhost", 200},
		{"GET", "/api/task/self/stat", "enterprise.localhost", 200},
		{"POST", "/api/task/self/stat", "enterprise.localhost", 503},
		{"GET", "/api/compute/h3", "enterprise.localhost", 200},
		{"GET", "/api/compute/h3/internal", "enterprise.localhost", 200},
		{"POST", "/api/compute/h3", "enterprise.localhost", 503},
		{"POST", "/api/compute/h3/internal", "enterprise.localhost", 503},
		{"GET", "/console/task", "enterprise.localhost", 200},
		{"GET", "/console/membership", "enterprise.localhost", 200},
		{"GET", "/membership", "enterprise.localhost", 200},
		{"POST", "/console/membership", "enterprise.localhost", 503},
		{"GET", "/console/cloud-space", "enterprise.localhost", 200},
		{"GET", "/cloud-space", "enterprise.localhost", 200},
		{"GET", "/console/team", "enterprise.localhost", 200},
		{"GET", "/team", "enterprise.localhost", 200},
		{"POST", "/console/team", "enterprise.localhost", 503},
		{"GET", "/api/beeftv/membership", "enterprise.localhost", 200},
		{"POST", "/api/beeftv/membership/subscribe", "enterprise.localhost", 200},
		{"GET", "/api/beeftv/teams", "enterprise.localhost", 200},
		{"POST", "/api/beeftv/teams", "enterprise.localhost", 200},
		{"DELETE", "/api/beeftv/teams", "enterprise.localhost", 503},
		{"POST", "/api/beeftv/teams/invites/accept", "enterprise.localhost", 200},
		{"GET", "/api/beeftv/teams/team_abc", "enterprise.localhost", 200},
		{"PUT", "/api/beeftv/teams/team_abc", "enterprise.localhost", 200},
		{"DELETE", "/api/beeftv/teams/team_abc", "enterprise.localhost", 503},
		{"POST", "/api/beeftv/teams/team_abc/wallet/transfer", "enterprise.localhost", 200},
		{"POST", "/api/beeftv/teams/team_abc/seats", "enterprise.localhost", 200},
		{"GET", "/api/beeftv/teams/team_abc/ledger", "enterprise.localhost", 200},
		{"GET", "/api/beeftv/teams/team_abc/usage-logs", "enterprise.localhost", 200},
		{"POST", "/api/beeftv/teams/team_abc/usage-logs", "enterprise.localhost", 503},
		{"GET", "/api/beeftv/teams/team_abc/invites", "enterprise.localhost", 200},
		{"POST", "/api/beeftv/teams/team_abc/invites", "enterprise.localhost", 200},
		{"DELETE", "/api/beeftv/teams/team_abc/invites/12", "enterprise.localhost", 200},
		{"PUT", "/api/beeftv/teams/team_abc/members/9", "enterprise.localhost", 200},
		{"DELETE", "/api/beeftv/teams/team_abc/members/9", "enterprise.localhost", 200},
		{"GET", "/api/beeftv/admin/membership/plans", "enterprise.localhost", 503},
		{"GET", "/console/compute", "enterprise.localhost", 200},
		{"GET", "/compute", "enterprise.localhost", 200},
		{"POST", "/console/compute", "enterprise.localhost", 503},
		{"GET", "/console/admin/data", "enterprise.localhost", 200},
		{"GET", "/console/admin/showcase", "enterprise.localhost", 200},
		{"POST", "/console/admin/showcase", "enterprise.localhost", 503},
		{"GET", "/api/beeftv/showcase", "enterprise.localhost", 200},
		{"POST", "/api/beeftv/showcase", "enterprise.localhost", 503},
		{"GET", "/console/admin/log", "enterprise.localhost", 200},
		{"HEAD", "/console/admin/log", "enterprise.localhost", 200},
		{"POST", "/console/admin/log", "enterprise.localhost", 503},
		{"GET", "/console/admin/task", "enterprise.localhost", 200},
		{"GET", "/console/admin/topup", "enterprise.localhost", 200},
		{"POST", "/console/admin/topup", "enterprise.localhost", 503},
		{"POST", "/api/task", "enterprise.localhost", 503},
		{"GET", "/api/task/video_health", "enterprise.localhost", 503},
		{"POST", "/api/token/", "enterprise.localhost", 200},
		{"POST", "/api/user/topup", "beefapi.com", 200},
		{"POST", "/api/user/topup", "global.beefapi.com", 200},
	} {
		r := gin.New()
		r.Use(SiteContext(), EnterpriseLocalBoundary())
		r.Any(tc.path, func(c *gin.Context) { c.Status(200) })
		req := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code, tc.path)
	}
}

func TestEnterpriseProductionBoundaryRequiresExplicitEnablement(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	for _, tc := range []struct {
		host, enabled, relay, method, path string
		status                             int
	}{
		{"enterprise.beefapi.com", "false", "true", "GET", "/", 503},
		{"enterprise.beefapi.com", "false", "true", "GET", "/api/status", 503},
		{"enterprise.beefapi.com", "false", "true", "POST", "/v1/chat/completions", 503},
		{"beeftv.app", "false", "true", "GET", "/api/status", 503},
		{"www.beeftv.app", "false", "true", "GET", "/api/status", 503},
		{"beeftv.cn", "false", "true", "GET", "/", 503},
		{"beeftv.cn", "false", "true", "GET", "/api/status", 503},
		{"beeftv.cn", "false", "true", "POST", "/v1/chat/completions", 503},
		{"www.beeftv.cn", "false", "true", "GET", "/api/status", 503},
		{"enterprise.beefapi.com", "true", "false", "POST", "/api/user/pay", 200},
		{"enterprise.beefapi.com", "true", "false", "GET", "/api/status-center", 200},
		{"enterprise.beefapi.com", "true", "false", "POST", "/v1/chat/completions", 503},
		{"enterprise.beefapi.com", "true", "true", "POST", "/v1/chat/completions", 200},
		{"enterprise.beefapi.com", "true", "true", "POST", "/api/token/1/test", 503},
		{"enterprise.beefapi.com", "true", "true", "POST", "/api/subscription/epay/pay", 503},
		{"beeftv.cn", "true", "false", "POST", "/api/user/pay", 200},
		{"beeftv.cn", "true", "false", "GET", "/api/status-center", 404},
		{"beeftv.cn", "true", "false", "GET", "/api/compute/h3", 200},
		{"beeftv.cn", "true", "false", "GET", "/api/compute/h3/internal", 200},
		{"beeftv.cn", "true", "false", "GET", "/console/compute", 200},
		{"beeftv.cn", "true", "true", "POST", "/v1/chat/completions", 200},
	} {
		t.Run(tc.host+"/"+tc.enabled+"/"+tc.relay+tc.path, func(t *testing.T) {
			t.Setenv("ENTERPRISE_ENABLED", tc.enabled)
			t.Setenv("ENTERPRISE_RELAY_ENABLED", tc.relay)
			r := gin.New()
			r.Use(SiteContext(), EnterpriseLocalBoundary())
			r.Any(tc.path, func(c *gin.Context) { c.Status(200) })
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://"+tc.host+tc.path, nil))
			require.Equal(t, tc.status, w.Code)
		})
	}
}

func TestEnterpriseInvitationBoundaryAdmitsOnlySelfService(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	for _, host := range []string{"enterprise.localhost", "enterprise.beefapi.com"} {
		for _, tc := range []struct {
			method, path string
			status       int
		}{
			{"GET", "/console/invitation", 200},
			{"HEAD", "/console/invitation", 200},
			{"POST", "/console/invitation", 503},
			{"GET", "/api/user/aff", 200},
			{"GET", "/api/user/aff/summary", 200},
			{"GET", "/api/user/aff/invitees", 200},
			{"GET", "/api/user/aff/rewards", 200},
			{"GET", "/api/user/aff/transfers", 200},
			{"GET", "/api/user/aff/withdrawals", 200},
			{"POST", "/api/user/aff_transfer", 200},
			{"GET", "/api/user/aff_transfer", 503},
			{"POST", "/api/user/aff/summary", 503},
			{"GET", "/api/user/aff/other", 503},
			{"PUT", "/api/user/1/aff_rate", 503},
			{"POST", "/api/user/1/aff_withdraw", 503},
			{"POST", "/api/user/1/aff_credits", 503},
		} {
			r := gin.New()
			r.Use(SiteContext(), EnterpriseLocalBoundary())
			r.Any(tc.path, func(c *gin.Context) { c.Status(200) })
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, "http://"+host+tc.path, nil))
			require.Equal(t, tc.status, w.Code, host+" "+tc.method+" "+tc.path)
		}
	}
}

func TestEnterpriseLegacyRoutesCannotEscapeRelayGate(t *testing.T) {
	t.Setenv("ENTERPRISE_ENABLED", "true")
	for _, relay := range []string{"false", "true"} {
		t.Setenv("ENTERPRISE_RELAY_ENABLED", relay)
		for _, path := range []string{"/dashboard/billing/subscription", "/dashboard/billing/usage", "/v1/dashboard/billing/subscription", "/suno/submit/music", "/kling/v1/videos/text2video", "/jimeng", "/fast/mj/submit/imagine", "/v1/beefex/session", "/unrecognized-endpoint"} {
			for _, method := range []string{"GET", "POST"} {
				r := gin.New()
				r.Use(SiteContext(), EnterpriseLocalBoundary())
				r.Any(path, func(c *gin.Context) { c.Status(200) })
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(method, "https://enterprise.beefapi.com"+path, nil))
				require.Equal(t, 503, w.Code, relay+" "+method+" "+path)
			}
		}
		for _, path := range []string{"/responses", "/backend-api/codex/responses", "/v1/responses"} {
			for _, method := range []string{"POST", "GET"} {
				r := gin.New()
				r.Use(SiteContext(), EnterpriseLocalBoundary())
				r.Any(path, func(c *gin.Context) { c.Status(200) })
				req := httptest.NewRequest(method, "https://enterprise.beefapi.com"+path, nil)
				if method == "GET" {
					req.Header.Set("Upgrade", "websocket")
				}
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				want := 503
				if relay == "true" && method == "POST" {
					want = 200
				}
				require.Equal(t, want, w.Code, relay+method+path)
			}
		}
	}
}

func TestEnterpriseGeminiListAndGenerationUseSameGate(t *testing.T) {
	t.Setenv("ENTERPRISE_ENABLED", "true")
	for _, enabled := range []string{"false", "true"} {
		t.Setenv("ENTERPRISE_RELAY_ENABLED", enabled)
		for _, tc := range []struct{ method, path string }{
			{"GET", "/v1beta/models"}, {"HEAD", "/v1beta/models"}, {"OPTIONS", "/v1beta/models"}, {"GET", "/v1beta/openai/models"}, {"POST", "/v1beta/models/gemini-test:generateContent"}, {"POST", "/v1/models/gemini-test:generateContent"},
		} {
			r := gin.New()
			r.Use(SiteContext(), EnterpriseLocalBoundary())
			r.Any(tc.path, func(c *gin.Context) { c.Status(200) })
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://enterprise.beefapi.com"+tc.path, nil))
			want := 503
			if enabled == "true" {
				want = 200
			}
			require.Equal(t, want, w.Code, enabled+tc.method+tc.path)
		}
	}
}

func TestEnterpriseVideoReferenceUploadsUseRelayGate(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	for _, enabled := range []string{"false", "true"} {
		t.Setenv("ENTERPRISE_RELAY_ENABLED", enabled)
		for _, path := range []string{"/v1/video-references/uploads", "/v1/video-references/uploads/complete", "/v1/video-references/uploads/resume", "/v1/video-references/uploads/abort", "/v1/video-references/uploads/delete", "/v1/video-references/other", "/v1/media/uploads/from-sync-blob"} {
			for _, method := range []string{"POST", "OPTIONS", "GET", "PUT", "DELETE"} {
				r := gin.New()
				r.Use(SiteContext(), EnterpriseLocalBoundary())
				r.Any(path, func(c *gin.Context) { c.Status(200) })
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(method, "https://enterprise.beefapi.com"+path, nil))
				want := 503
				if enabled == "true" && (method == "POST" || method == "OPTIONS") && (path == "/v1/video-references/uploads" || path == "/v1/video-references/uploads/complete" || path == "/v1/video-references/uploads/resume" || path == "/v1/video-references/uploads/abort" || path == "/v1/media/uploads/from-sync-blob") {
					want = 200
				}
				require.Equal(t, want, w.Code, enabled+method+path)
			}
		}
	}
}

func TestEnterpriseBrandIconBoundary(t *testing.T) {
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	for _, host := range []string{"enterprise.localhost", "enterprise.beefapi.com"} {
		for _, method := range []string{"GET", "HEAD", "POST"} {
			r := gin.New()
			r.Use(SiteContext(), EnterpriseLocalBoundary())
			r.Any("/global-icon.svg", func(c *gin.Context) { c.Status(200) })
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(method, "http://"+host+"/global-icon.svg?v=3", nil))
			expected := 200
			if method == "POST" {
				expected = 503
			}
			require.Equal(t, expected, w.Code, host+" "+method)
		}
	}
}

func TestEnterpriseDesktopAuthAndConnectionRoutesAreAdmitted(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	for _, host := range []string{"enterprise.localhost", "enterprise.beefapi.com"} {
		for _, tc := range []struct {
			method, path string
			status       int
		}{
			{"POST", "/api/oauth/device/code", 200},
			{"POST", "/api/oauth/device/token", 200},
			{"POST", "/api/oauth/device/complete", 200},
			{"POST", "/api/oauth/device/cancel", 200},
			{"GET", "/api/oauth/device/session", 200},
			{"POST", "/api/oauth/device/session", 200},
			{"POST", "/api/oauth/device/session/deny", 200},
			{"GET", "/api/oauth/web/methods", 200},
			{"POST", "/api/oauth/web/direct-login", 200},
			{"POST", "/api/oauth/web/authorize", 200},
			{"POST", "/api/oauth/web/token", 200},
			{"POST", "/api/oauth/web/revoke", 200},
			{"GET", "/api/oauth/web/authorize", 503},
			{"GET", "/api/oauth/web/token", 503},
			{"GET", "/v1/beeftv/connection", 200},
			{"DELETE", "/v1/beeftv/connection", 200},
			{"GET", "/v1/beeftv/topup/info", 200},
			{"GET", "/v1/beeftv/topup/status", 200},
			{"POST", "/v1/beeftv/topup/status", 503},
			{"POST", "/v1/beeftv/topup/checkout", 200},
			{"POST", "/v1/beeftv/topup/reconcile", 200},
			{"GET", "/v1/beeftv/membership", 200},
			{"POST", "/v1/beeftv/membership", 503},
			{"GET", "/v1/beeftv/membership/orders/status", 200},
			{"POST", "/v1/beeftv/membership/orders/status", 503},
			{"POST", "/v1/beeftv/membership/orders/checkout", 200},
			{"POST", "/v1/beeftv/membership/orders/reconcile", 200},
			{"GET", "/api/payments/enterprise/topup-launch", 200},
			{"POST", "/api/payments/enterprise/topup-launch", 503},
			{"GET", "/api/payments/enterprise/topup-launch/status", 200},
			{"POST", "/api/payments/enterprise/topup-launch/status", 503},
			{"GET", "/desktop-auth", 200},
			{"HEAD", "/desktop-auth", 200},
			{"POST", "/desktop-auth", 503},
			{"PUT", "/api/oauth/device/token", 503},
			{"POST", "/v1/beeftv/connection", 503},
		} {
			r := gin.New()
			r.Use(SiteContext(), EnterpriseLocalBoundary())
			r.Any(tc.path, func(c *gin.Context) { c.Status(200) })
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, "http://"+host+tc.path, nil))
			require.Equal(t, tc.status, w.Code, host+" "+tc.method+" "+tc.path)
		}
	}
}

func TestEnterpriseNestedDocsAreReadOnlyWebRoutes(t *testing.T) {
	for _, path := range []string{"/console/docs/quickstart", "/console/docs/reference-create-video", "/console/concurrency", "/concurrency"} {
		if !enterpriseWebRoute("GET", path) || !enterpriseWebRoute("HEAD", path) {
			t.Errorf("read-only web route rejected: %s", path)
		}
		if enterpriseWebRoute("POST", path) || enterpriseWebRoute("DELETE", path) {
			t.Errorf("read-only web route write allowed: %s", path)
		}
	}
	if enterpriseWebRoute("GET", "/console/docs-other/keys") {
		t.Error("overbroad console prefix")
	}
}

func TestEnterpriseVideoBatchPollingUsesRelayGate(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	for _, enabled := range []string{"false", "true"} {
		t.Setenv("ENTERPRISE_RELAY_ENABLED", enabled)
		for _, method := range []string{"GET", "HEAD", "OPTIONS", "POST", "DELETE"} {
			r := gin.New()
			r.Use(SiteContext(), EnterpriseLocalBoundary())
			r.Any("/v1/video/batches/:batch_id", func(c *gin.Context) { c.Status(200) })
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(method, "https://beeftv.app/v1/video/batches/batch_123", nil))
			want := 503
			if enabled == "true" && (method == "GET" || method == "HEAD" || method == "OPTIONS") {
				want = 200
			}
			require.Equal(t, want, w.Code, enabled+" "+method)
		}
	}
}

func TestBeefTVAdminDeploymentsAPIRouteAdmitted(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	for _, tc := range []struct {
		host   string
		path   string
		status int
	}{
		{"beeftv.cn", "/api/deployments/", 200},
		{"beeftv.cn", "/api/deployments/settings", 200},
		{"beeftv.app", "/api/deployments/", 200},
		{"enterprise.beefapi.com", "/api/deployments/", 503},
	} {
		r := gin.New()
		r.Use(SiteContext(), EnterpriseLocalBoundary())
		r.Any(tc.path, func(c *gin.Context) { c.Status(200) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "https://"+tc.host+tc.path, nil))
		require.Equal(t, tc.status, w.Code, tc.host+" "+tc.path)
	}
}

func TestBeefTVAdminPerformanceAPIRouteAdmitted(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")
	for _, tc := range []struct {
		host   string
		method string
		path   string
		status int
	}{
		{"beeftv.cn", "GET", "/api/performance/stats", 200},
		{"beeftv.cn", "GET", "/api/performance/logs", 200},
		{"beeftv.cn", "DELETE", "/api/performance/logs", 200},
		{"beeftv.cn", "POST", "/api/performance/gc", 200},
		{"beeftv.cn", "DELETE", "/api/performance/disk_cache", 200},
		{"beeftv.cn", "POST", "/api/performance/reset_stats", 200},
		{"beeftv.app", "GET", "/api/performance/stats", 200},
		{"beeftv.cn", "GET", "/api/performance-other", 503},
		{"enterprise.beefapi.com", "GET", "/api/performance/stats", 503},
	} {
		r := gin.New()
		r.Use(SiteContext(), EnterpriseLocalBoundary())
		r.Any(tc.path, func(c *gin.Context) { c.Status(200) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://"+tc.host+tc.path, nil))
		require.Equal(t, tc.status, w.Code, tc.host+" "+tc.method+" "+tc.path)
	}
}
func TestBeefTVAdminMembershipRoutesAdmitted(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	for _, tc := range []struct {
		host   string
		method string
		path   string
		status int
	}{
		{"beeftv.cn", "GET", "/api/beeftv/admin/membership/plans", 200},
		{"beeftv.cn", "PUT", "/api/beeftv/admin/membership/plans/pro", 200},
		{"beeftv.cn", "POST", "/api/beeftv/admin/membership/grant", 200},
		{"beeftv.cn", "GET", "/api/beeftv/admin/teams", 200},
		{"beeftv.cn", "GET", "/api/beeftv/admin/teams/team_abc", 200},
		{"beeftv.cn", "PUT", "/api/beeftv/admin/teams/team_abc", 200},
		{"beeftv.cn", "GET", "/api/beeftv/admin/users/12/overview", 200},
		{"beeftv.cn", "PUT", "/api/beeftv/admin/users/12/cloud-sync-override", 200},
		{"beeftv.cn", "GET", "/api/beeftv/admin/cloud-sync/overview", 200},
		{"beeftv.cn", "PUT", "/api/beeftv/admin/cloud-sync/config", 200},
		{"beeftv.cn", "POST", "/api/beeftv/admin/cloud-sync/gc", 200},
		{"beeftv.cn", "POST", "/api/beeftv/cloud-sync/trash/purge", 200},
		{"beeftv.cn", "GET", "/api/beeftv/cloud-sync/trash/purge", 503},
		{"beeftv.cn", "POST", "/api/beeftv/admin/teams/team_abc/members", 200},
		{"beeftv.cn", "PUT", "/api/beeftv/admin/teams/team_abc/members/12", 200},
		{"beeftv.cn", "DELETE", "/api/beeftv/admin/teams/team_abc/members/12", 200},
		{"beeftv.app", "GET", "/api/beeftv/admin/membership/plans", 200},
		{"beeftv.app", "GET", "/api/beeftv/admin/teams", 200},
		{"enterprise.beefapi.com", "GET", "/api/beeftv/admin/membership/plans", 503},
		{"beeftv.cn", "GET", "/api/beeftv/membership/orders", 200},
		{"beeftv.cn", "POST", "/api/beeftv/membership/orders/checkout", 200},
		{"beeftv.cn", "POST", "/api/beeftv/membership/orders/reconcile", 200},
		{"beeftv.cn", "GET", "/api/beeftv/showcase", 200},
		{"beeftv.cn", "GET", "/api/beeftv/admin/showcase", 200},
		{"enterprise.beefapi.com", "GET", "/api/beeftv/admin/teams", 503},
		{"enterprise.beefapi.com", "POST", "/api/beeftv/admin/teams/team_abc/members", 503},
	} {
		r := gin.New()
		r.Use(SiteContext(), EnterpriseLocalBoundary())
		r.Any(tc.path, func(c *gin.Context) { c.Status(200) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://"+tc.host+tc.path, nil))
		require.Equal(t, tc.status, w.Code, tc.host+" "+tc.method+" "+tc.path)
	}
}
func TestEnterpriseLocalBoundarySetsAPIXRobotsTag(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	r := gin.New()
	r.Use(SiteContext(), EnterpriseLocalBoundary())
	r.GET("/api/status", func(c *gin.Context) { c.Status(200) })
	r.GET("/api/enterprise/catalog", func(c *gin.Context) { c.Status(200) })
	r.GET("/pricing", func(c *gin.Context) { c.Status(200) })
	r.GET("/user-agreement", func(c *gin.Context) { c.Status(200) })

	for _, path := range []string{"/api/status", "/api/enterprise/catalog"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "https://beeftv.app"+path, nil))
		require.Equal(t, 200, w.Code, path)
		require.Equal(t, "noindex, nofollow", w.Header().Get("X-Robots-Tag"), path)
	}
	for _, path := range []string{"/pricing", "/user-agreement"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "https://beeftv.app"+path, nil))
		require.Equal(t, 200, w.Code, path)
		require.Empty(t, w.Header().Get("X-Robots-Tag"), path)
	}
}

func TestEnterpriseLocalBoundaryAllowsBeefTVRealtimeVoiceRoutes(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	r := gin.New()
	r.Use(SiteContext(), EnterpriseLocalBoundary())
	r.GET("/api/beeftv/realtime/voice/status", func(c *gin.Context) { c.Status(200) })
	r.POST("/api/beeftv/realtime/voice/token", func(c *gin.Context) { c.Status(200) })
	r.GET("/v1/beeftv/realtime/voice/status", func(c *gin.Context) { c.Status(200) })
	r.POST("/v1/beeftv/realtime/voice/token", func(c *gin.Context) { c.Status(200) })

	for _, tc := range []struct {
		host   string
		method string
		path   string
		status int
	}{
		{"beeftv.cn", "GET", "/api/beeftv/realtime/voice/status", 200},
		{"beeftv.cn", "POST", "/api/beeftv/realtime/voice/token", 200},
		{"beeftv.cn", "GET", "/v1/beeftv/realtime/voice/status", 200},
		{"beeftv.cn", "POST", "/v1/beeftv/realtime/voice/token", 200},
		{"beeftv.cn", "POST", "/api/beeftv/realtime/voice/status", 503},
		{"beeftv.cn", "GET", "/api/beeftv/realtime/voice/token", 503},
		{"beeftv.cn", "DELETE", "/v1/beeftv/realtime/voice/token", 503},
		{"beeftv.app", "GET", "/v1/beeftv/realtime/voice/status", 200},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://"+tc.host+tc.path, nil))
		require.Equal(t, tc.status, w.Code, tc.host+" "+tc.method+" "+tc.path)
	}
}

func TestEnterpriseLocalBoundaryAllowsBeefTVSandboxRoute(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	r := gin.New()
	r.Use(SiteContext(), EnterpriseLocalBoundary())
	r.Any("/v1/beeftv/sandbox/skill-script/run", func(c *gin.Context) { c.Status(200) })

	for _, tc := range []struct {
		host   string
		method string
		status int
	}{
		{"beeftv.cn", "POST", 200},
		{"beeftv.cn", "OPTIONS", 200},
		{"beeftv.app", "POST", 200},
		{"beeftv.cn", "GET", 503},
		{"beeftv.cn", "DELETE", 503},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://"+tc.host+"/v1/beeftv/sandbox/skill-script/run", nil))
		require.Equal(t, tc.status, w.Code, tc.host+" "+tc.method)
	}
}

func TestEnterpriseLocalBoundaryAllowsBeefTVMediaInspectRoute(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	r := gin.New()
	r.Use(SiteContext(), EnterpriseLocalBoundary())
	r.Any("/v1/beeftv/media/inspect", func(c *gin.Context) { c.Status(200) })

	for _, tc := range []struct {
		host   string
		method string
		status int
	}{
		{"beeftv.cn", "POST", 200},
		{"beeftv.cn", "OPTIONS", 200},
		{"beeftv.app", "POST", 200},
		{"beeftv.ai", "POST", 200},
		{"beeftv.cn", "GET", 503},
		{"beeftv.cn", "DELETE", 503},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://"+tc.host+"/v1/beeftv/media/inspect", nil))
		require.Equal(t, tc.status, w.Code, tc.host+" "+tc.method)
	}
}

func TestEnterpriseLocalBoundaryAllowsAdminReconcileAnywayRoute(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	r := gin.New()
	r.Use(SiteContext(), EnterpriseLocalBoundary())
	r.Any("/api/user/topup/reconcile-anyway", func(c *gin.Context) { c.Status(200) })

	for _, tc := range []struct {
		host   string
		method string
		status int
	}{
		{"beeftv.cn", "POST", 200},
		{"beeftv.app", "POST", 200},
		{"beeftv.cn", "GET", 503},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://"+tc.host+"/api/user/topup/reconcile-anyway", nil))
		require.Equal(t, tc.status, w.Code, tc.host+" "+tc.method)
	}
}

func TestEnterpriseLocalBoundaryReturns404ForBareV1AndHealthProbes(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	r := gin.New()
	r.Use(SiteContext(), EnterpriseLocalBoundary())
	r.Any("/v1", func(c *gin.Context) { c.Status(200) })
	r.Any("/v1/*rest", func(c *gin.Context) { c.Status(200) })

	for _, tc := range []struct {
		enabled, relay, method, path string
		status                       int
	}{
		{"true", "true", "GET", "/v1", 404},
		{"true", "true", "GET", "/v1/", 404},
		{"true", "true", "HEAD", "/v1", 404},
		{"true", "true", "GET", "/v1/health", 404},
		{"true", "true", "GET", "/v1/healthz", 404},
		{"true", "true", "POST", "/v1", 503},
		{"true", "true", "POST", "/v1/health", 503},
		{"true", "false", "GET", "/v1", 503},
		{"false", "true", "GET", "/v1", 503},
	} {
		t.Setenv("ENTERPRISE_ENABLED", tc.enabled)
		t.Setenv("ENTERPRISE_RELAY_ENABLED", tc.relay)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://beeftv.cn"+tc.path, nil))
		require.Equal(t, tc.status, w.Code, tc.enabled+"/"+tc.relay+" "+tc.method+" "+tc.path)
		if tc.status == 404 && tc.method == "GET" {
			require.Contains(t, w.Body.String(), `"code":"not_found"`)
			require.Contains(t, w.Body.String(), "/v1/models")
		}
	}
}
