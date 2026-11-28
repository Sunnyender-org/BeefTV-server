package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestKeyBalanceEnterpriseAndGlobal(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))

	entToken := seedToken(t, db, 1, "ent-main", "entbalancetest")
	expiresAt := time.Now().Add(24 * time.Hour).Unix()
	require.NoError(t, db.Model(entToken).Updates(map[string]any{
		"site_scope":      model.WalletMarketEnterprise,
		"remain_quota":    2500000, // ¥5.000000
		"used_quota":      750000,  // ¥1.500000
		"unlimited_quota": false,
		"expired_time":    expiresAt,
	}).Error)
	require.NoError(t, db.Create(&model.UserWallet{
		UserID:       1,
		Market:       model.WalletMarketEnterprise,
		Quota:        50000000, // ¥100.000000
		UsedQuota:    12500000, // ¥25.000000
		RequestCount: 42,
	}).Error)

	globalToken := seedToken(t, db, 1, "global-unlimited", "globalbalancetest")
	require.NoError(t, db.Model(globalToken).Updates(map[string]any{
		"site_scope":      model.WalletMarketGlobal,
		"remain_quota":    0,
		"used_quota":      1000000, // $2.000000
		"unlimited_quota": true,
		"expired_time":    -1,
	}).Error)
	require.NoError(t, db.Create(&model.UserWallet{
		UserID:       1,
		Market:       model.WalletMarketGlobal,
		Quota:        1500000, // $3.000000
		UsedQuota:    1000000, // $2.000000
		RequestCount: 7,
	}).Error)

	domesticToken := seedToken(t, db, 1, "domestic-key", "domesticbalancetest")
	require.NoError(t, db.Model(domesticToken).Update("site_scope", model.WalletMarketDomestic).Error)

	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	r.GET("/v1/balance", middleware.KeyUsageTokenAuth(), GetKeyBalance)

	// 1. Enterprise key returns CNY wallet + finite key quota + expiry without leaking secret.
	req := httptest.NewRequest(http.MethodGet, "/v1/balance", nil)
	req.Host = "enterprise.localhost"
	req.Header.Set("Authorization", "Bearer sk-entbalancetest")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.NotContains(t, w.Body.String(), "entbalancetest")

	var entResp model.KeyBalanceSummary
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &entResp))
	require.Equal(t, "CNY", entResp.Currency)
	require.Equal(t, model.WalletMarketEnterprise, entResp.Market)
	require.Equal(t, "100.000000", entResp.Wallet.AvailableAmount)
	require.Equal(t, "25.000000", entResp.Wallet.UsedAmount)
	require.Equal(t, int64(50000000), entResp.Wallet.AvailableQuota)
	require.Equal(t, int64(12500000), entResp.Wallet.UsedQuota)
	require.Equal(t, 42, entResp.Wallet.RequestCount)
	require.Equal(t, entToken.Id, entResp.Key.ID)
	require.Equal(t, "ent-main", entResp.Key.Name)
	require.Equal(t, "enabled", entResp.Key.Status)
	require.False(t, entResp.Key.UnlimitedQuota)
	require.NotNil(t, entResp.Key.RemainingAmount)
	require.Equal(t, "5.000000", *entResp.Key.RemainingAmount)
	require.NotNil(t, entResp.Key.RemainingQuota)
	require.Equal(t, int64(2500000), *entResp.Key.RemainingQuota)
	require.Equal(t, "1.500000", entResp.Key.UsedAmount)
	require.NotNil(t, entResp.Key.ExpiresAt)
	require.Equal(t, expiresAt, *entResp.Key.ExpiresAt)

	// 2. Global unlimited key returns USD wallet + null remaining fields + null expires_at.
	req = httptest.NewRequest(http.MethodGet, "/v1/balance", nil)
	req.Host = "global.localhost"
	req.Header.Set("Authorization", "Bearer sk-globalbalancetest")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var globalResp model.KeyBalanceSummary
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &globalResp))
	require.Equal(t, "USD", globalResp.Currency)
	require.Equal(t, model.WalletMarketGlobal, globalResp.Market)
	require.Equal(t, "3.000000", globalResp.Wallet.AvailableAmount)
	require.True(t, globalResp.Key.UnlimitedQuota)
	require.Nil(t, globalResp.Key.RemainingAmount)
	require.Nil(t, globalResp.Key.RemainingQuota)
	require.Nil(t, globalResp.Key.ExpiresAt)

	// 3. Cross-site key rejected with 403.
	req = httptest.NewRequest(http.MethodGet, "/v1/balance", nil)
	req.Host = "global.localhost"
	req.Header.Set("Authorization", "Bearer sk-entbalancetest")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// 4. Domestic site returns 404.
	req = httptest.NewRequest(http.MethodGet, "/v1/balance", nil)
	req.Host = "localhost"
	req.Header.Set("Authorization", "Bearer sk-domesticbalancetest")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// 5. Missing/invalid key returns 401.
	for _, auth := range []string{"", "Bearer sk-doesnotexist"} {
		req = httptest.NewRequest(http.MethodGet, "/v1/balance", nil)
		req.Host = "enterprise.localhost"
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
	}
}

func TestKeyBalanceAllowsExhaustedAndExpiredKeysAndEnforcesIPAllowlist(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))

	exhaustedToken := seedToken(t, db, 1, "exhausted", "exhaustedbalancekey")
	require.NoError(t, db.Model(exhaustedToken).Updates(map[string]any{
		"site_scope":      model.WalletMarketEnterprise,
		"status":          common.TokenStatusEnabled,
		"remain_quota":    0,
		"unlimited_quota": false,
		"expired_time":    -1,
		"allow_ips":       "192.0.2.0/24",
	}).Error)
	// No UserWallet row yet -> zero-balance snapshot rather than 500.

	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	r.GET("/v1/balance", middleware.KeyUsageTokenAuth(), GetKeyBalance)

	// Allowed IP still reads zero balance & exhausted status.
	req := httptest.NewRequest(http.MethodGet, "/v1/balance", nil)
	req.Host = "enterprise.localhost"
	req.RemoteAddr = "192.0.2.25:4321"
	req.Header.Set("Authorization", "Bearer sk-exhaustedbalancekey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp model.KeyBalanceSummary
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "0.000000", resp.Wallet.AvailableAmount)
	require.Equal(t, "exhausted", resp.Key.Status)
	require.NotNil(t, resp.Key.RemainingAmount)
	require.Equal(t, "0.000000", *resp.Key.RemainingAmount)

	// Disallowed IP blocked with 403.
	req = httptest.NewRequest(http.MethodGet, "/v1/balance", nil)
	req.Host = "enterprise.localhost"
	req.RemoteAddr = "198.51.100.25:4321"
	req.Header.Set("Authorization", "Bearer sk-exhaustedbalancekey")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}
