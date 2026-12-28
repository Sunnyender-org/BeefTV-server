package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func setupAccountActivityTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared&_busy_timeout=5000"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.Log{}, &model.TopUp{}, &model.BizCreditLot{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	prevDB, prevLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() {
		model.DB, model.LOG_DB = prevDB, prevLogDB
	})
	return db
}

func TestGetBeefTVAccountActivityTabsSecurityAndMath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupAccountActivityTestDB(t)
	t.Setenv("BEEFTV_BIZ_EDITION", "true")
	t.Setenv("BEEFTV_BIZ_CREDITS_PER_CNY", "100")
	prevQPU := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prevQPU })

	if err := db.Create(&model.User{
		Id: 101, Username: "u101", DisplayName: "测试用户", Email: "u101@example.com", Password: "pw", Status: common.UserStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := db.Create(&model.UserWallet{UserID: 101, Market: model.WalletMarketEnterprise, Quota: 2360000}).Error; err != nil {
		t.Fatalf("create wallet: %v", err)
	}
	if err := db.Create(&model.Token{
		Id: 501, UserId: 101, Key: "desktopconnkey", Name: "BeefTV", Status: common.TokenStatusEnabled,
		ExpiredTime: -1, UnlimitedQuota: true, Group: service.EnterpriseUserGroup, SiteScope: model.WalletMarketEnterprise,
	}).Error; err != nil {
		t.Fatalf("create desktop token: %v", err)
	}
	if err := db.Create(&model.DesktopAuthDevice{
		TokenId: 501, UserId: 101, DeviceCodeHash: "hash-501", UserCode: "ACTV-CODE",
		ClientId: model.DesktopAuthBeefTVClientID, Market: service.SiteMarketEnterprise,
		Status: model.DesktopAuthStatusConsumed, ExpiresTime: common.GetTimestamp() + 60,
	}).Error; err != nil {
		t.Fatalf("create desktop provenance: %v", err)
	}
	// Non-desktop generic API key must be rejected.
	if err := db.Create(&model.Token{
		Id: 502, UserId: 101, Key: "genericrelaykey", Name: "Relay", Status: common.TokenStatusEnabled,
		ExpiredTime: -1, UnlimitedQuota: true, Group: service.EnterpriseUserGroup, SiteScope: model.WalletMarketEnterprise,
	}).Error; err != nil {
		t.Fatalf("create generic token: %v", err)
	}

	if err := db.Create(&model.Log{
		Id: 1, UserId: 101, CreatedAt: 1735300000, Type: model.LogTypeConsume, ModelName: "minimax-h3-beeftv",
		Quota: 125000, Market: model.WalletMarketEnterprise, Content: "SECRET_UPSTREAM_HOST=10.0.0.1",
	}).Error; err != nil {
		t.Fatalf("create log: %v", err)
	}
	if err := db.Create(&model.Log{
		Id: 2, UserId: 101, CreatedAt: 1735300010, Type: model.LogTypeError, ModelName: "minimax-h3-beeftv",
		Quota: 0, Market: model.WalletMarketEnterprise, Content: "RAW_SECRET_ERROR", Other: `{"user_message":"内容未通过审核"}`,
	}).Error; err != nil {
		t.Fatalf("create error log: %v", err)
	}
	if err := db.Create(&model.Log{
		Id: 3, UserId: 999, CreatedAt: 1735300001, Type: model.LogTypeConsume, ModelName: "other-user-model",
		Quota: 50000, Market: model.WalletMarketEnterprise,
	}).Error; err != nil {
		t.Fatalf("create other log: %v", err)
	}
	if err := db.Create(&model.TopUp{
		Id: 10, UserId: 101, Amount: 100, Money: 100, BonusQuota: 5000000, TradeNo: "WXT-101", PaymentMethod: "wxpay",
		Status: "success", ProductType: model.TopUpProductTypeEnterpriseCredit, CreateTime: 1735290000, CompleteTime: 1735290030,
	}).Error; err != nil {
		t.Fatalf("create cny topup: %v", err)
	}
	// International card order stores Amount in quota units (36_000_000 = ¥72.00 = 7200 credits) and Money in USD ($10.00).
	if err := db.Create(&model.TopUp{
		Id: 11, UserId: 101, Amount: 36000000, Money: 10.00, TradeNo: "CRD-101", PaymentMethod: "anyway",
		Status: "success", ProductType: model.TopUpProductTypeEnterpriseCredit, ProductKey: model.EnterpriseCardCreditProductID,
		CreateTime: 1735291000, CompleteTime: 1735291030,
	}).Error; err != nil {
		t.Fatalf("create card topup: %v", err)
	}
	if err := db.Create(&model.BizCreditLot{
		Id: 5, UserID: 101, SourceType: model.BizCreditLotSourceMigration, SourceRef: "mig:101",
		TotalQuota: 2500000, RemainingQuota: 2360000, ExpiresAt: 1893456000, Status: model.BizCreditLotStatusActive, CreatedAt: 1735280000,
	}).Error; err != nil {
		t.Fatalf("create lot: %v", err)
	}

	router := gin.New()
	router.GET("/v1/beeftv/account/activity", func(c *gin.Context) {
		tokenID := 501
		if c.GetHeader("X-Test-Token") == "generic" {
			tokenID = 502
		}
		market := model.WalletMarketEnterprise
		if c.GetHeader("X-Test-Market") == "global" {
			market = service.SiteMarketGlobal
		}
		c.Set("id", 101)
		c.Set("token_id", tokenID)
		c.Set(middleware.SiteContextKey, service.SiteContext{Market: market})
		GetBeefTVAccountActivity(c)
	})

	// Reject generic API key.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/beeftv/account/activity?tab=usage", nil)
	req.Header.Set("X-Test-Token", "generic")
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("generic key expected 403, got %d: %s", rec.Code, rec.Body.String())
	}

	// Reject non-enterprise market.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v1/beeftv/account/activity?tab=usage", nil)
	req.Header.Set("X-Test-Market", "global")
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("global market expected 403, got %d: %s", rec.Code, rec.Body.String())
	}

	// Usage tab hides raw upstream content and isolates user_id=101.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/account/activity?tab=usage&page=9223372036854775807&page_size=50", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("overflow page expected clamped 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"page":1000`) {
		t.Fatalf("expected page clamped to 1000, got %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/account/activity?tab=usage&page=1&page_size=20", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("usage expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, secret := range []string{"SECRET_UPSTREAM_HOST", "RAW_SECRET_ERROR", "other-user-model"} {
		if strings.Contains(body, secret) {
			t.Fatalf("usage leaked forbidden content %q: %s", secret, body)
		}
	}
	if !strings.Contains(body, `"kind":"error"`) || !strings.Contains(body, "内容未通过审核") {
		t.Fatalf("expected redacted error message in usage: %s", body)
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected Cache-Control no-store")
	}

	// Topups tab: verifies both CNY+bonus and anyway USD card order (no 500,000x inflation).
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/account/activity?tab=topups", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("topups expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var topupResp struct {
		Data struct {
			Items []beefTVActivityTopUpItem `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &topupResp); err != nil {
		t.Fatalf("unmarshal topups: %v", err)
	}
	if len(topupResp.Data.Items) != 2 {
		t.Fatalf("expected 2 topups, got %+v", topupResp.Data.Items)
	}
	for _, it := range topupResp.Data.Items {
		if it.TradeNo == "WXT-101" && (it.Credits != 11000 || it.CreditCNY != "110.00") {
			t.Fatalf("unexpected CNY+bonus topup: %+v", it)
		}
		if it.TradeNo == "CRD-101" && (it.PaymentCurrency != "USD" || it.PaymentAmount != "10.00" || it.CreditCNY != "72.00" || it.Credits != 7200) {
			t.Fatalf("unexpected card topup: %+v", it)
		}
	}

	// Lots tab.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/account/activity?tab=lots", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("lots expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var lotResp struct {
		Data struct {
			Items []beefTVActivityLotItem `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &lotResp); err != nil {
		t.Fatalf("unmarshal lots: %v", err)
	}
	if len(lotResp.Data.Items) != 1 || lotResp.Data.Items[0].RemainingCredits != 472 {
		t.Fatalf("unexpected lots payload: %+v", lotResp)
	}

	// Usage tab accepts camelCase pageSize alias when page_size is absent.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/account/activity?tab=usage&page=1&pageSize=5", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"page_size":5`) {
		t.Fatalf("expected pageSize=5 accepted, got %d: %s", rec.Code, rec.Body.String())
	}

	// Invalid tab returns 400 with structured error object.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/account/activity?tab=bad", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"invalid_tab"`) {
		t.Fatalf("invalid tab expected 400 invalid_tab, got %d: %s", rec.Code, rec.Body.String())
	}
}
