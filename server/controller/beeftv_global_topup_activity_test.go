package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupGlobalTopUpActivityTest(t *testing.T) (*gin.Engine, *model.User, *model.Token, *model.Token) {
	t.Helper()
	t.Setenv("BEEFTV_DEDICATED_SERVER", "true")
	prevCfg := setting.GetGlobalAnywayConfiguration()
	prevGetOrder := getAnywayOrder
	prevQuotaPerUnit := common.QuotaPerUnit

	common.QuotaPerUnit = 500000

	t.Cleanup(func() {
		setting.ApplyGlobalAnywayConfiguration(prevCfg)
		getAnywayOrder = prevGetOrder
		common.QuotaPerUnit = prevQuotaPerUnit
	})

	user := setupEnterpriseCardTest(t)
	setting.ApplyGlobalAnywayConfiguration(setting.GlobalAnywayConfiguration{
		Enabled:        true,
		CardEnabled:    true,
		FlexibleAmount: true,
		MerchantAPIKey: "aw_test_global_topup",
		ProductID:      "PRD_GLOBAL_TOPUP",
		PaymentLinkID:  "PL_GLOBAL_CARD_LINK",
		PaymentLink:    "https://app.anyway.sh/pay/PL_GLOBAL_CARD_LINK",
	})
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.DesktopAuthDevice{}, &model.Log{}))
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketGlobal, 42*500000))
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 88*500000))

	globalToken := &model.Token{
		UserId:         user.Id,
		Name:           "global-web-token",
		Key:            "glbwebtoken1234567890",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		SiteScope:      model.WalletMarketGlobal,
	}
	require.NoError(t, model.DB.Create(globalToken).Error)
	require.NoError(t, model.DB.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "hash-global-device",
		UserCode:       "GLB123",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         service.SiteMarketGlobal,
		UserId:         user.Id,
		TokenId:        globalToken.Id,
		Status:         model.DesktopAuthStatusConsumed,
		EntryHost:      "api.beeftv.ai",
		ExpiresTime:    common.GetTimestamp() + 600,
	}).Error)

	cnToken := &model.Token{
		UserId:         user.Id,
		Name:           "cn-web-token",
		Key:            "cnwebtoken1234567890",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, model.DB.Create(cnToken).Error)
	require.NoError(t, model.DB.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "hash-cn-device",
		UserCode:       "CN1234",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         service.SiteMarketEnterprise,
		UserId:         user.Id,
		TokenId:        cnToken.Id,
		Status:         model.DesktopAuthStatusConsumed,
		EntryHost:      "beeftv.cn",
		ExpiresTime:    common.GetTimestamp() + 600,
	}).Error)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.SiteContextKey, service.ResolveSiteContext(c.Request.Host))
		if c.Request.Host == "api.beeftv.ai" {
			c.Set("id", user.Id)
			c.Set("token_id", globalToken.Id)
		} else {
			c.Set("id", user.Id)
			c.Set("token_id", cnToken.Id)
		}
		c.Next()
	})
	r.GET("/v1/beeftv/connection", GetBeefTVConnection)
	r.GET("/v1/beeftv/topup/info", GetBeefTVTopUpInfo)
	r.POST("/v1/beeftv/topup/checkout", CreateBeefTVTopUpCheckout)
	r.GET("/v1/beeftv/topup/status", GetBeefTVTopUpStatus)
	r.POST("/v1/beeftv/topup/reconcile", ReconcileBeefTVTopUp)
	r.GET("/v1/beeftv/account/activity", GetBeefTVAccountActivity)
	return r, user, globalToken, cnToken
}

func TestBeefTVGlobalConnectionTopUpAndActivityIsolation(t *testing.T) {
	r, user, _, _ := setupGlobalTopUpActivityTest(t)

	doReq := func(host, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Connection returns USD global wallet on api.beeftv.ai and CNY enterprise wallet on beeftv.cn.
	glbConn := doReq("api.beeftv.ai", http.MethodGet, "/v1/beeftv/connection", "")
	require.Equal(t, http.StatusOK, glbConn.Code)
	var glbConnResp map[string]any
	require.NoError(t, json.Unmarshal(glbConn.Body.Bytes(), &glbConnResp))
	require.Equal(t, "global", glbConnResp["market"])
	require.Equal(t, "USD", glbConnResp["currency"])
	require.Equal(t, "42.00", glbConnResp["balance_usd"])
	require.Nil(t, glbConnResp["balance_cny"])

	cnConn := doReq("beeftv.cn", http.MethodGet, "/v1/beeftv/connection", "")
	require.Equal(t, http.StatusOK, cnConn.Code)
	var cnConnResp map[string]any
	require.NoError(t, json.Unmarshal(cnConn.Body.Bytes(), &cnConnResp))
	require.Equal(t, "enterprise", cnConnResp["market"])
	require.Equal(t, "CNY", cnConnResp["currency"])
	require.Equal(t, "88.00", cnConnResp["balance_cny"])
	require.Nil(t, cnConnResp["balance_usd"])

	// 2. Top-up info returns USD presets [10, 29, 79, 249] and card-only checkout on global.
	glbInfo := doReq("api.beeftv.ai", http.MethodGet, "/v1/beeftv/topup/info", "")
	require.Equal(t, http.StatusOK, glbInfo.Code)
	var infoResp struct {
		Success bool `json:"success"`
		Data    struct {
			Currency          string `json:"currency"`
			EnableOnlineTopUp bool   `json:"enable_online_topup"`
			EnableCardTopUp   bool   `json:"enable_card_topup"`
			AmountOptions     []int  `json:"amount_options"`
			BalanceUSD        string `json:"balance_usd"`
			Card              struct {
				PaymentCurrency string `json:"payment_currency"`
				CreditCurrency  string `json:"credit_currency"`
			} `json:"card"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(glbInfo.Body.Bytes(), &infoResp))
	require.True(t, infoResp.Success)
	require.Equal(t, "USD", infoResp.Data.Currency)
	require.False(t, infoResp.Data.EnableOnlineTopUp)
	require.True(t, infoResp.Data.EnableCardTopUp)
	require.Equal(t, []int{10, 29, 79, 249}, infoResp.Data.AmountOptions)
	require.Equal(t, "42.00", infoResp.Data.BalanceUSD)
	require.Equal(t, "USD", infoResp.Data.Card.PaymentCurrency)
	require.Equal(t, "USD", infoResp.Data.Card.CreditCurrency)

	// Rejects non-card payment methods on global with English message.
	badMethod := doReq("api.beeftv.ai", http.MethodPost, "/v1/beeftv/topup/checkout", `{"payment_method":"wxpay","amount":50}`)
	require.Equal(t, http.StatusBadRequest, badMethod.Code)
	require.Contains(t, badMethod.Body.String(), "Please choose card payment.")

	// 3. Creates a global Anyway payment-link order and supports resuming by trade_no.
	checkout := doReq("api.beeftv.ai", http.MethodPost, "/v1/beeftv/topup/checkout", `{"payment_method":"card","amount_usd":"29.00"}`)
	require.Equal(t, http.StatusOK, checkout.Code, checkout.Body.String())
	var checkoutResp struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo     string `json:"trade_no"`
			CheckoutURL string `json:"checkout_url"`
			Amount      struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
			} `json:"amount"`
			Credit struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
			} `json:"credit"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(checkout.Body.Bytes(), &checkoutResp))
	require.True(t, checkoutResp.Success)
	require.NotEmpty(t, checkoutResp.Data.TradeNo)
	require.Contains(t, checkoutResp.Data.CheckoutURL, "https://app.anyway.sh/pay/PL_GLOBAL_CARD_LINK")
	require.Equal(t, "USD", checkoutResp.Data.Amount.Currency)
	require.Equal(t, "29.00", checkoutResp.Data.Amount.Value)
	require.Equal(t, "USD", checkoutResp.Data.Credit.Currency)
	require.Equal(t, "29.00", checkoutResp.Data.Credit.Value)

	resumedNoAmt := doReq("api.beeftv.ai", http.MethodPost, "/v1/beeftv/topup/checkout", `{"payment_method":"card","trade_no":"`+checkoutResp.Data.TradeNo+`"}`)
	require.Equal(t, http.StatusBadRequest, resumedNoAmt.Code, resumedNoAmt.Body.String())

	resumed := doReq("api.beeftv.ai", http.MethodPost, "/v1/beeftv/topup/checkout", `{"payment_method":"card","trade_no":"`+checkoutResp.Data.TradeNo+`","amount_usd":"29.00"}`)
	require.Equal(t, http.StatusOK, resumed.Code, resumed.Body.String())
	require.Contains(t, resumed.Body.String(), checkoutResp.Data.TradeNo)

	// 4. Cross-market status/reconcile isolation: domestic site cannot read global order and vice versa.
	cnStatusOnGlobal := doReq("beeftv.cn", http.MethodGet, "/v1/beeftv/topup/status?trade_no="+checkoutResp.Data.TradeNo, "")
	require.Equal(t, http.StatusNotFound, cnStatusOnGlobal.Code)

	glbStatus := doReq("api.beeftv.ai", http.MethodGet, "/v1/beeftv/topup/status?trade_no="+checkoutResp.Data.TradeNo, "")
	require.Equal(t, http.StatusOK, glbStatus.Code)
	require.Contains(t, glbStatus.Body.String(), `"status":"pending"`)
	require.Contains(t, glbStatus.Body.String(), `"balance_usd":"42.00"`)

	glbReconcile := doReq("api.beeftv.ai", http.MethodPost, "/v1/beeftv/topup/reconcile", `{"trade_no":"`+checkoutResp.Data.TradeNo+`"}`)
	require.Equal(t, http.StatusOK, glbReconcile.Code)
	require.Contains(t, glbReconcile.Body.String(), "Waiting for payment confirmation")

	// Seed an enterprise order and verify global cannot read it.
	entOrder := &model.TopUp{
		UserId:        user.Id,
		Amount:        100,
		Money:         100,
		TradeNo:       "ent_order_isolation_1",
		PaymentMethod: "wxpay",
		Status:        common.TopUpStatusPending,
		CreateTime:    common.GetTimestamp(),
	}
	require.NoError(t, model.DB.Create(entOrder).Error)
	glbOnEnt := doReq("api.beeftv.ai", http.MethodGet, "/v1/beeftv/topup/status?trade_no=ent_order_isolation_1", "")
	require.Equal(t, http.StatusNotFound, glbOnEnt.Code)

	// 5. Activity returns global USD usage with English summary and global-only top-ups.
	require.NoError(t, model.DB.Create(&model.Log{
		UserId:    user.Id,
		Type:      model.LogTypeConsume,
		ModelName: "seedance-2.5",
		Quota:     2 * 500000,
		Market:    model.WalletMarketGlobal,
		CreatedAt: common.GetTimestamp(),
	}).Error)
	require.NoError(t, model.DB.Create(&model.Log{
		UserId:    user.Id,
		Type:      model.LogTypeConsume,
		ModelName: "seedance-2.5",
		Quota:     9 * 500000,
		Market:    model.WalletMarketEnterprise,
		CreatedAt: common.GetTimestamp(),
	}).Error)

	glbUsage := doReq("api.beeftv.ai", http.MethodGet, "/v1/beeftv/account/activity?tab=usage", "")
	require.Equal(t, http.StatusOK, glbUsage.Code)
	require.Contains(t, glbUsage.Body.String(), `"currency":"USD"`)
	require.Contains(t, glbUsage.Body.String(), `"summary":"Model usage"`)
	require.Contains(t, glbUsage.Body.String(), `"amount_usd":"2.00"`)
	require.NotContains(t, glbUsage.Body.String(), `"amount_usd":"9.00"`)

	glbTopUps := doReq("api.beeftv.ai", http.MethodGet, "/v1/beeftv/account/activity?tab=topups", "")
	require.Equal(t, http.StatusOK, glbTopUps.Code)
	require.Contains(t, glbTopUps.Body.String(), checkoutResp.Data.TradeNo)
	require.NotContains(t, glbTopUps.Body.String(), "ent_order_isolation_1")
}
