package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestKeyUsageAuthAndValidation(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.UsageBillingReceipt{}, &model.Task{}))
	token := seedToken(t, db, 1, "expired", "keyusage-test")
	require.NoError(t, db.Model(token).Updates(map[string]interface{}{"site_scope": "global", "status": common.TokenStatusDisabled, "expired_time": 1, "remain_quota": 0}).Error)
	// Use a simple key without the relay's optional channel suffix separator.
	require.NoError(t, db.Model(token).Update("key", "keyusagetest").Error)
	require.NoError(t, db.Create(&model.Log{UserId: 1, TokenId: token.Id, Market: "global", Type: model.LogTypeConsume, Quota: 500000, CreatedAt: 100}).Error)
	r := gin.New()
	r.Use(middleware.SiteContext())
	r.GET("/v1/usage", middleware.KeyUsageTokenAuth(), GetKeyUsage)
	r.GET("/v1/usage/requests", middleware.KeyUsageTokenAuth(), GetKeyUsageRequests)
	for _, tc := range []struct {
		path, key, host string
		status          int
	}{
		{"/v1/usage?start_time=1&end_time=200", "sk-keyusagetest", "global.localhost", 200},
		{"/v1/usage/requests?start_time=1&end_time=200", "sk-keyusagetest", "global.localhost", 200},
		{"/v1/usage", "", "global.localhost", 401},
		{"/v1/usage", "sk-missing", "global.localhost", 401},
		{"/v1/usage?start_time=abc", "sk-keyusagetest", "global.localhost", 400},
		{"/v1/usage?start_time=200&end_time=1", "sk-keyusagetest", "global.localhost", 400},
		{"/v1/usage?start_time=1&end_time=3000000", "sk-keyusagetest", "global.localhost", 400},
		{"/v1/usage/requests?limit=101", "sk-keyusagetest", "global.localhost", 400},
		{"/v1/usage/requests?before=-1", "sk-keyusagetest", "global.localhost", 400},
		{"/v1/usage", "sk-keyusagetest", "localhost", 403},
	} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.Host = tc.host
		if tc.key != "" {
			req.Header.Set("Authorization", "Bearer "+tc.key)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		if tc.status == 200 {
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.NotContains(t, w.Body.String(), "keyusagetest")
		}
	}
}

func TestSelfKeyUsageCannotSelectAnotherOwnersKey(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 2, "other", "otherkey")
	require.NoError(t, db.Model(token).Update("site_scope", "global").Error)
	r := gin.New()
	r.Use(middleware.SiteContext(), func(c *gin.Context) { c.Set("id", 1) })
	r.GET("/self", GetSelfKeyUsage)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/self?token_id=1", nil)
	req.Host = "global.localhost"
	r.ServeHTTP(w, req)
	require.Equal(t, 404, w.Code)
}

func TestKeyUsageHonorsIPRestrictions(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.UsageBillingReceipt{}, &model.Task{}))
	token := seedToken(t, db, 1, "ip-restricted", "iprestrictedkey")
	require.NoError(t, db.Model(token).Updates(map[string]interface{}{"site_scope": "global", "allow_ips": "192.0.2.0/24", "status": common.TokenStatusDisabled, "expired_time": 1}).Error)
	r := gin.New()
	r.Use(middleware.SiteContext())
	r.GET("/v1/usage", middleware.KeyUsageTokenAuth(), GetKeyUsage)
	r.GET("/v1/usage/requests", middleware.KeyUsageTokenAuth(), GetKeyUsageRequests)
	r.GET("/legacy", middleware.TokenAuthReadOnly(), func(c *gin.Context) { c.Status(200) })
	for _, path := range []string{"/v1/usage", "/v1/usage/requests", "/legacy"} {
		for _, ip := range []string{"192.0.2.10", "198.51.100.10"} {
			req := httptest.NewRequest("GET", path, nil)
			req.Host = "global.localhost"
			req.RemoteAddr = ip + ":1234"
			req.Header.Set("Authorization", "Bearer sk-iprestrictedkey")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			expected := 200
			if ip == "198.51.100.10" {
				expected = 403
			}
			require.Equal(t, expected, w.Code, w.Body.String())
		}
	}
}

func TestEnterpriseSelfKeyUsageCurrencyAndScope(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.UsageBillingReceipt{}, &model.Task{}))
	token := seedToken(t, db, 1, "enterprise", "enterprise-usage-test")
	require.NoError(t, db.Model(token).Update("site_scope", model.WalletMarketEnterprise).Error)
	r := gin.New()
	r.Use(middleware.SiteContext(), func(c *gin.Context) { c.Set("id", 1) })
	r.GET("/api/usage/self", GetSelfKeyUsage)
	for _, tc := range []struct {
		host   string
		status int
	}{{"enterprise.localhost", 200}, {"global.localhost", 404}, {"beefapi.com", 404}} {
		req := httptest.NewRequest("GET", "/api/usage/self?token_id=1", nil)
		req.Host = tc.host
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		if tc.status == 200 {
			var result model.KeyUsageSummary
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
			require.Equal(t, "CNY", result.Currency)
		}
	}
}

func TestEnterpriseAccountUsageIncludesOwnedKeysOnly(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.UsageBillingReceipt{}, &model.Task{}))
	for _, row := range []model.Log{
		{UserId: 1, TokenId: 1, Market: model.WalletMarketEnterprise, CreatedAt: 1000, Type: model.LogTypeConsume, Quota: 50},
		{UserId: 1, TokenId: 2, Market: model.WalletMarketEnterprise, CreatedAt: 1000, Type: model.LogTypeConsume, Quota: 70},
		{UserId: 2, TokenId: 3, Market: model.WalletMarketEnterprise, CreatedAt: 1000, Type: model.LogTypeConsume, Quota: 900},
		{UserId: 1, TokenId: 4, Market: model.WalletMarketGlobal, CreatedAt: 1000, Type: model.LogTypeConsume, Quota: 900},
		{UserId: 2, TokenId: 5, Market: model.WalletMarketGlobal, CreatedAt: 1000, Type: model.LogTypeConsume, Quota: 1200},
	} {
		require.NoError(t, db.Create(&row).Error)
	}
	r := gin.New()
	r.Use(middleware.SiteContext(), func(c *gin.Context) { c.Set("id", 1) })
	r.GET("/api/usage/self", GetSelfKeyUsage)
	req := httptest.NewRequest("GET", "/api/usage/self?scope=account&start_time=500&end_time=2000", nil)
	req.Host = "enterprise.localhost"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, 200, w.Code, w.Body.String())
	var summary model.KeyUsageSummary
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &summary))
	require.Equal(t, "CNY", summary.Currency)
	require.Equal(t, 2, summary.Records)
	require.Equal(t, "0.000240", summary.SettledAmount)
	for _, host := range []string{"global.localhost", "beeftv.ai"} {
		req.Host = host
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, 200, w.Code, w.Body.String())
		var globalSummary model.KeyUsageSummary
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &globalSummary))
		require.Equal(t, "USD", globalSummary.Currency)
		require.Equal(t, 1, globalSummary.Records)
	}
	// Domestic host still requires an explicit token_id (400).
	req.Host = "beefapi.com"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, 400, w.Code)
	// Disallowed host is rejected by SiteContext middleware (421).
	req.Host = "other.localhost"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, 421, w.Code)
}
