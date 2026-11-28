package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupUsedataControllerTestDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/usedata-controller.db"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.QuotaData{}))
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
	})

	rows := []model.QuotaData{
		{UserID: 1, Username: "dom_user", ModelName: "gpt-5.5", CreatedAt: 3600 * 10, Count: 2, Quota: 100, Market: model.WalletMarketDomestic},
		{UserID: 2, Username: "glb_user", ModelName: "claude-opus-5", CreatedAt: 3600 * 10, Count: 3, Quota: 200, Market: model.WalletMarketGlobal},
		{UserID: 3, Username: "ent_user", ModelName: "seedance-2.5", CreatedAt: 3600 * 10, Count: 4, Quota: 300, Market: model.WalletMarketEnterprise},
	}
	require.NoError(t, db.Create(&rows).Error)
}

func TestAdminQuotaDataEnforcesMarketIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupUsedataControllerTestDB(t)

	doReq := func(target string, dedicated bool, siteMarket string) *httptest.ResponseRecorder {
		if dedicated {
			t.Setenv("BEEFTV_DEDICATED_SERVER", "true")
		} else {
			t.Setenv("BEEFTV_DEDICATED_SERVER", "")
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, target, nil)
		if siteMarket != "" {
			c.Set(middleware.SiteContextKey, service.SiteContext{Market: siteMarket})
		}
		if len(target) >= len("/api/data/users") && target[:len("/api/data/users")] == "/api/data/users" {
			GetQuotaDatesByUser(c)
		} else {
			GetAllQuotaDates(c)
		}
		return w
	}

	// 1. Dedicated BeefTV server always returns enterprise only even if ?market=domestic is passed
	w := doReq("/api/data/?start_timestamp=0&end_timestamp=72000&market=domestic", true, "")
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Success bool              `json:"success"`
		Data    []model.QuotaData `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Len(t, resp.Data, 1)
	require.Equal(t, "seedance-2.5", resp.Data[0].ModelName)

	// 2. Proxied enterprise site context (e.g. beeftv.app -> shared backend) also enforces enterprise
	w = doReq("/api/data/users?start_timestamp=0&end_timestamp=72000", false, model.WalletMarketEnterprise)
	require.Equal(t, http.StatusOK, w.Code)
	resp.Data = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Len(t, resp.Data, 1)
	require.Equal(t, "ent_user", resp.Data[0].Username)

	// 3. Multi-market server with ?market=all returns all markets
	w = doReq("/api/data/?start_timestamp=0&end_timestamp=72000&market=all", false, model.WalletMarketDomestic)
	require.Equal(t, http.StatusOK, w.Code)
	resp.Data = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Len(t, resp.Data, 3)

	// 4. Multi-market server rejects invalid market with 400
	w = doReq("/api/data/?start_timestamp=0&end_timestamp=72000&market=bogus", false, model.WalletMarketDomestic)
	require.Equal(t, http.StatusBadRequest, w.Code)
}
