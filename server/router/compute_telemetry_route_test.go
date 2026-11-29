package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestComputeH3RoutesRequireUserAndAdminAuthAcrossEnterpriseBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withRouterStatusCenterDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"cluster": map[string]any{
				"name":              "MiniMax H3",
				"model":             "MiniMax-H3",
				"gpu_model":         "RTX PRO 5000 72GB",
				"gpu_count":         2,
				"healthy_gpu_count": 2,
				"topology":          "hybrid",
				"status":            "idle",
			},
			"queue": map[string]any{"depth": 0, "max_depth": 20, "active_jobs": 0, "eta_seconds": 0},
			"gpus": []map[string]any{
				{"index": 0, "slot_label": "GPU 01", "healthy": true, "running": false},
				{"index": 1, "slot_label": "GPU 02", "healthy": true, "running": false},
			},
			"updated_at": 1795823400,
			"admin": map[string]any{
				"today":            map[string]any{"date": "2026-11-28", "jobs": 4, "succeeded": 4, "seconds": 20, "est_revenue_cny": 1.6, "est_cost_cny": 100.0},
				"yesterday":        map[string]any{"date": "2026-11-27", "jobs": 2, "succeeded": 2, "seconds": 10, "est_revenue_cny": 0.8, "est_cost_cny": 100.0},
				"host_ram_used_gb": 64.0,
				"rejected_429":     1,
			},
		})
	}))
	defer upstream.Close()

	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("BEEFTV_H3_TELEMETRY_URL", upstream.URL)
	t.Setenv("BEEFTV_H3_TELEMETRY_TOKEN", "")

	regularToken := "regular-access-token-101"
	adminToken := "admin-access-token-102"
	commonUser := &model.User{
		Id:          101,
		Username:    "compute-regular-user",
		DisplayName: "Regular",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AffCode:     "CMP101",
		AccessToken: &regularToken,
	}
	adminUser := &model.User{
		Id:          102,
		Username:    "compute-admin-user",
		DisplayName: "Admin",
		Role:        common.RoleAdminUser,
		Status:      common.UserStatusEnabled,
		AffCode:     "CMP102",
		AccessToken: &adminToken,
	}
	require.NoError(t, model.DB.Create(commonUser).Error)
	require.NoError(t, model.DB.Create(adminUser).Error)

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("compute-h3-route-test"))))
	engine.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	SetApiRouter(engine)

	seen := map[string]bool{}
	for _, route := range engine.Routes() {
		seen[route.Method+" "+route.Path] = true
	}
	require.True(t, seen["GET /api/compute/h3"])
	require.True(t, seen["GET /api/compute/h3/internal"])

	for _, host := range []string{"beeftv.cn", "beeftv.app"} {
		// 1. Anonymous callers are admitted by EnterpriseLocalBoundary and rejected with 401 by UserAuth/AdminAuth (never 503).
		for _, path := range []string{"/api/compute/h3", "/api/compute/h3/internal"} {
			req := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, http.StatusUnauthorized, rec.Code, "%s %s must reject anonymous callers with 401", host, path)
			require.NotContains(t, rec.Body.String(), "est_revenue_cny")
			require.NotContains(t, rec.Body.String(), "host_ram_used_gb")
		}

		// 2. Authenticated regular user gets 200 on /api/compute/h3 without admin fields, and 403 on /api/compute/h3/internal.
		userReq := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/compute/h3", nil)
		userReq.Header.Set("Authorization", "Bearer "+regularToken)
		userReq.Header.Set("New-Api-User", "101")
		userRec := httptest.NewRecorder()
		engine.ServeHTTP(userRec, userReq)
		require.Equal(t, http.StatusOK, userRec.Code, userRec.Body.String())
		require.NotContains(t, userRec.Body.String(), "est_revenue_cny")
		require.NotContains(t, userRec.Body.String(), "host_ram_used_gb")

		forbiddenReq := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/compute/h3/internal", nil)
		forbiddenReq.Header.Set("Authorization", "Bearer "+regularToken)
		forbiddenReq.Header.Set("New-Api-User", "101")
		forbiddenRec := httptest.NewRecorder()
		engine.ServeHTTP(forbiddenRec, forbiddenReq)
		var forbiddenBody struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(forbiddenRec.Body.Bytes(), &forbiddenBody))
		require.False(t, forbiddenBody.Success, "regular user must be denied by AdminAuth: %s", forbiddenRec.Body.String())
		require.NotContains(t, forbiddenRec.Body.String(), "est_revenue_cny")
		require.NotContains(t, forbiddenRec.Body.String(), "host_ram_used_gb")
		require.NotContains(t, forbiddenRec.Body.String(), "MiniMax H3")

		// 3. Authenticated admin gets 200 on /api/compute/h3/internal with admin fields.
		adminReq := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/compute/h3/internal", nil)
		adminReq.Header.Set("Authorization", "Bearer "+adminToken)
		adminReq.Header.Set("New-Api-User", "102")
		adminRec := httptest.NewRecorder()
		engine.ServeHTTP(adminRec, adminReq)
		require.Equal(t, http.StatusOK, adminRec.Code, adminRec.Body.String())
		require.Contains(t, adminRec.Body.String(), "est_revenue_cny")
		require.Contains(t, adminRec.Body.String(), "host_ram_used_gb")
	}
}
