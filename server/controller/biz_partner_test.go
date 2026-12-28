package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBizPartnerControllerTest(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevQuota := common.QuotaPerUnit
	prevPG := common.UsingPostgreSQL
	prevRedis := common.RedisEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserWallet{},
		&model.Token{},
		&model.DesktopAuthDevice{},
		&model.Log{},
		&model.TopUp{},
		&model.BizCreditLot{},
		&model.BizCreditLotEvent{},
		&model.BizPartner{},
		&model.BizPartnerIdentity{},
		&model.BizPartnerMigration{},
		&model.BizPartnerNonce{},
	))
	model.DB = db
	model.LOG_DB = db
	common.QuotaPerUnit = 500000
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("BEEFTV_BIZ_EDITION", "true")
	t.Setenv("BEEFTV_BIZ_CREDITS_PER_CNY", "100")
	t.Setenv("BEEFTV_DEDICATED_SERVER", "true")
	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.QuotaPerUnit = prevQuota
		common.UsingPostgreSQL = prevPG
		common.RedisEnabled = prevRedis
	})

	r := gin.New()
	r.Use(middleware.RequestId())
	r.Use(middleware.SiteContext())
	r.Use(middleware.EnterpriseLocalBoundary())
	r.POST("/api/beeftv/partner/exchange", ExchangeBizPartnerTicket)
	r.GET("/api/beeftv/partner/reconciliation", GetBizPartnerReconciliation)
	r.GET("/api/beeftv/partner/orders", ListBizPartnerOrders)
	return r
}

func TestBizPartnerExchangeMigrationAndReconciliation(t *testing.T) {
	r := setupBizPartnerControllerTest(t)

	const secret = "test-acme-hmac-secret-32chars!!!"
	_, err := model.UpsertBizPartner("acme", "Acme Partner", secret, "", true)
	require.NoError(t, err)

	inserted, skipped, err := model.ImportBizPartnerMigrations("acme", []model.BizPartnerMigrationInput{
		{UID: "acme_u_888", AmountCNY: "15.50"},
	})
	require.NoError(t, err)
	require.Equal(t, 1, inserted)
	require.Equal(t, 0, skipped)

	// Re-importing same UID is idempotent.
	inserted, skipped, err = model.ImportBizPartnerMigrations("acme", []model.BizPartnerMigrationInput{
		{UID: "acme_u_888", AmountCNY: "15.50"},
	})
	require.NoError(t, err)
	require.Equal(t, 0, inserted)
	require.Equal(t, 1, skipped)

	now := time.Now().Unix()
	nonce1 := "nonce_first_login_1234567890"
	sig1 := ComputeBizPartnerTicketSignature(secret, "acme", "acme_u_888", now, nonce1)
	body1, _ := json.Marshal(map[string]any{
		"partner":  "acme",
		"uid":      "acme_u_888",
		"ts":       now,
		"nonce":    nonce1,
		"sig":      sig1,
		"hostname": "WIN-ACME-01",
	})
	req1 := httptest.NewRequest(http.MethodPost, "https://biz.beeftv.cn/api/beeftv/partner/exchange", bytes.NewReader(body1))
	req1.Host = "biz.beeftv.cn"
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusOK, w1.Code, w1.Body.String())

	var resp1 map[string]any
	require.NoError(t, json.Unmarshal(w1.Body.Bytes(), &resp1))
	require.Equal(t, "https://biz.beeftv.cn/v1", resp1["base_url"])
	require.Equal(t, "credits", resp1["billing_unit"])
	require.Equal(t, float64(100), resp1["credits_per_cny"])
	require.Equal(t, float64(1550), resp1["credits_balance"])
	require.Equal(t, float64(1550), resp1["migrated_credits"])
	require.Equal(t, false, resp1["allow_custom_channels"])
	require.Contains(t, resp1["api_key"], "sk-")

	// Replay with same nonce must fail 401 with error_description and X-Request-Id.
	reqReplay := httptest.NewRequest(http.MethodPost, "https://biz.beeftv.cn/api/beeftv/partner/exchange", bytes.NewReader(body1))
	reqReplay.Host = "biz.beeftv.cn"
	reqReplay.Header.Set("Content-Type", "application/json")
	wReplay := httptest.NewRecorder()
	r.ServeHTTP(wReplay, reqReplay)
	require.Equal(t, http.StatusUnauthorized, wReplay.Code)
	require.NotEmpty(t, wReplay.Header().Get("X-Request-Id"))
	var replayErr map[string]any
	require.NoError(t, json.Unmarshal(wReplay.Body.Bytes(), &replayErr))
	require.Equal(t, "ticket_replayed", replayErr["error"])
	require.NotEmpty(t, replayErr["error_description"])

	// Reconciliation without uid still includes external_uid: "".
	apiAllNonce := "partner_reconcile_all_0001"
	apiAllSig := ComputeBizPartnerAPISignature(secret, http.MethodGet, "/api/beeftv/partner/reconciliation", "", now, apiAllNonce)
	recAllReq := httptest.NewRequest(http.MethodGet, "https://biz.beeftv.cn/api/beeftv/partner/reconciliation", nil)
	recAllReq.Host = "biz.beeftv.cn"
	recAllReq.Header.Set("X-BeefTV-Partner", "acme")
	recAllReq.Header.Set("X-BeefTV-Timestamp", strconv.FormatInt(now, 10))
	recAllReq.Header.Set("X-BeefTV-Nonce", apiAllNonce)
	recAllReq.Header.Set("X-BeefTV-Signature", apiAllSig)
	wRecAll := httptest.NewRecorder()
	r.ServeHTTP(wRecAll, recAllReq)
	require.Equal(t, http.StatusOK, wRecAll.Code, wRecAll.Body.String())
	require.Contains(t, wRecAll.Body.String(), `"external_uid":""`)

	// Orders accepts camelCase pageSize as fallback for empty page_size, and prefers snake_case when set.
	ordCamelNonce := "partner_orders_camel_0001"
	ordCamelSig := ComputeBizPartnerAPISignature(secret, http.MethodGet, "/api/beeftv/partner/orders", "page=1&page_size=&pageSize=7", now, ordCamelNonce)
	ordCamelReq := httptest.NewRequest(http.MethodGet, "https://biz.beeftv.cn/api/beeftv/partner/orders?page=1&page_size=&pageSize=7", nil)
	ordCamelReq.Host = "biz.beeftv.cn"
	ordCamelReq.Header.Set("X-BeefTV-Partner", "acme")
	ordCamelReq.Header.Set("X-BeefTV-Timestamp", strconv.FormatInt(now, 10))
	ordCamelReq.Header.Set("X-BeefTV-Nonce", ordCamelNonce)
	ordCamelReq.Header.Set("X-BeefTV-Signature", ordCamelSig)
	wOrdCamel := httptest.NewRecorder()
	r.ServeHTTP(wOrdCamel, ordCamelReq)
	require.Equal(t, http.StatusOK, wOrdCamel.Code, wOrdCamel.Body.String())
	var ordCamelResp struct {
		Data struct {
			PageSize int `json:"page_size"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wOrdCamel.Body.Bytes(), &ordCamelResp))
	require.Equal(t, 7, ordCamelResp.Data.PageSize)
	require.NotEmpty(t, wOrdCamel.Header().Get("X-Request-Id"))

	// Invalid time range returns structured error + error_description.
	badMonthNonce := "partner_orders_bad_month_1"
	badMonthSig := ComputeBizPartnerAPISignature(secret, http.MethodGet, "/api/beeftv/partner/orders", "month=bad", now, badMonthNonce)
	badMonthReq := httptest.NewRequest(http.MethodGet, "https://biz.beeftv.cn/api/beeftv/partner/orders?month=bad", nil)
	badMonthReq.Host = "biz.beeftv.cn"
	badMonthReq.Header.Set("X-BeefTV-Partner", "acme")
	badMonthReq.Header.Set("X-BeefTV-Timestamp", strconv.FormatInt(now, 10))
	badMonthReq.Header.Set("X-BeefTV-Nonce", badMonthNonce)
	badMonthReq.Header.Set("X-BeefTV-Signature", badMonthSig)
	wBadMonth := httptest.NewRecorder()
	r.ServeHTTP(wBadMonth, badMonthReq)
	require.Equal(t, http.StatusBadRequest, wBadMonth.Code)
	var badMonthErr map[string]any
	require.NoError(t, json.Unmarshal(wBadMonth.Body.Bytes(), &badMonthErr))
	require.Equal(t, "invalid_request", badMonthErr["error"])
	require.NotEmpty(t, badMonthErr["error_description"])

	// Control characters in UID must be rejected with 400.
	badBody, _ := json.Marshal(map[string]any{
		"partner": "acme",
		"uid":     "bad\nuid",
		"ts":      now,
		"nonce":   "nonce_ctrl_char_1234567890",
		"sig":     ComputeBizPartnerTicketSignature(secret, "acme", "bad\nuid", now, "nonce_ctrl_char_1234567890"),
	})
	reqBad := httptest.NewRequest(http.MethodPost, "https://biz.beeftv.cn/api/beeftv/partner/exchange", bytes.NewReader(badBody))
	reqBad.Host = "biz.beeftv.cn"
	reqBad.Header.Set("Content-Type", "application/json")
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	// Second login with fresh nonce maps to same user and does NOT double-credit migration.
	nonce2 := "nonce_second_login_987654321"
	sig2 := ComputeBizPartnerTicketSignature(secret, "acme", "acme_u_888", now, nonce2)
	body2, _ := json.Marshal(map[string]any{
		"partner": "acme",
		"uid":     "acme_u_888",
		"ts":      now,
		"nonce":   nonce2,
		"sig":     sig2,
	})
	req2 := httptest.NewRequest(http.MethodPost, "https://biz.beeftv.cn/api/beeftv/partner/exchange", bytes.NewReader(body2))
	req2.Host = "biz.beeftv.cn"
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusOK, w2.Code)
	var resp2 map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &resp2))
	require.Equal(t, float64(0), resp2["migrated_credits"])
	require.Equal(t, float64(1550), resp2["credits_balance"])

	// Simulate consumption of 550 credits (2,750,000 quota) and query HMAC-signed reconciliation.
	account := resp1["account"].(map[string]any)
	userID := int(account["id"].(float64))
	require.NoError(t, model.DecreaseUserQuotaStrictForMarket(userID, model.WalletMarketEnterprise, 2750000))

	apiNonce := "partner_reconcile_nonce_0001"
	apiSig := ComputeBizPartnerAPISignature(secret, http.MethodGet, "/api/beeftv/partner/reconciliation", "uid=acme_u_888", now, apiNonce)
	recReq := httptest.NewRequest(http.MethodGet, "https://biz.beeftv.cn/api/beeftv/partner/reconciliation?uid=acme_u_888", nil)
	recReq.Host = "biz.beeftv.cn"
	recReq.Header.Set("X-BeefTV-Partner", "acme")
	recReq.Header.Set("X-BeefTV-Timestamp", strconv.FormatInt(now, 10))
	recReq.Header.Set("X-BeefTV-Nonce", apiNonce)
	recReq.Header.Set("X-BeefTV-Signature", apiSig)
	wRec := httptest.NewRecorder()
	r.ServeHTTP(wRec, recReq)
	require.Equal(t, http.StatusOK, wRec.Code, wRec.Body.String())

	var recResp struct {
		Success bool                                  `json:"success"`
		Data    model.BizPartnerReconciliationSummary `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wRec.Body.Bytes(), &recResp))
	require.True(t, recResp.Success)
	require.Equal(t, int64(1), recResp.Data.UserCount)
	require.Equal(t, int64(1550), recResp.Data.TotalMigrationCredits)
	require.Equal(t, int64(550), recResp.Data.TotalConsumedCredits)
	require.Equal(t, int64(1000), recResp.Data.CurrentRemainingCredits)

	// Orders pagination normalizes invalid page/page_size in response.
	ordNonce := "partner_orders_nonce_0001"
	ordSig := ComputeBizPartnerAPISignature(secret, http.MethodGet, "/api/beeftv/partner/orders", "page=0&page_size=999", now, ordNonce)
	ordReq := httptest.NewRequest(http.MethodGet, "https://biz.beeftv.cn/api/beeftv/partner/orders?page=0&page_size=999", nil)
	ordReq.Host = "biz.beeftv.cn"
	ordReq.Header.Set("X-BeefTV-Partner", "acme")
	ordReq.Header.Set("X-BeefTV-Timestamp", strconv.FormatInt(now, 10))
	ordReq.Header.Set("X-BeefTV-Nonce", ordNonce)
	ordReq.Header.Set("X-BeefTV-Signature", ordSig)
	wOrd := httptest.NewRecorder()
	r.ServeHTTP(wOrd, ordReq)
	require.Equal(t, http.StatusOK, wOrd.Code, wOrd.Body.String())
	var ordResp struct {
		Success bool `json:"success"`
		Data    struct {
			Page     int `json:"page"`
			PageSize int `json:"page_size"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wOrd.Body.Bytes(), &ordResp))
	require.Equal(t, 1, ordResp.Data.Page)
	require.Equal(t, 20, ordResp.Data.PageSize)

	// Long Unicode UID must provision cleanly without UTF-8 corruption or DB length overflow.
	longUID := "用户_" + strings.Repeat("a", 120)
	longNonce := "nonce_long_unicode_12345678"
	longBody, _ := json.Marshal(map[string]any{
		"partner": "acme",
		"uid":     longUID,
		"ts":      now,
		"nonce":   longNonce,
		"sig":     ComputeBizPartnerTicketSignature(secret, "acme", longUID, now, longNonce),
	})
	reqLong := httptest.NewRequest(http.MethodPost, "https://biz.beeftv.cn/api/beeftv/partner/exchange", bytes.NewReader(longBody))
	reqLong.Host = "biz.beeftv.cn"
	reqLong.Header.Set("Content-Type", "application/json")
	wLong := httptest.NewRecorder()
	r.ServeHTTP(wLong, reqLong)
	require.Equal(t, http.StatusOK, wLong.Code, wLong.Body.String())

	// Webhook SSRF validator must reject loopback/private/CGNAT/HTTP URLs.
	_, err = service.ValidateBizPartnerWebhookURL("http://127.0.0.1:8080/hook")
	require.Error(t, err)
	_, err = service.ValidateBizPartnerWebhookURL("https://169.254.169.254/latest")
	require.Error(t, err)
	_, err = service.ValidateBizPartnerWebhookURL("https://100.64.0.1/hook")
	require.Error(t, err)
}

func TestBizPartnerExchangeDisabledOnNormalSite(t *testing.T) {
	r := setupBizPartnerControllerTest(t)
	t.Setenv("BEEFTV_BIZ_EDITION", "false")

	req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/partner/exchange", bytes.NewReader([]byte(`{}`)))
	req.Host = "beeftv.cn"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestApplyBizCreditsPricingEstimate(t *testing.T) {
	amt := 0.28
	reserve := 1.5
	resp := PricingEstimateResponse{
		Items: []PricingEstimateItem{
			{
				Amount: &amt,
				Approx: false,
				Label:  "预计 ¥0.28",
				Basis:  "2K ¥0.28/张 × 1 张",
				Text:   "预计 ¥0.28（2K ¥0.28/张 × 1 张）",
			},
			{
				Reserve: &reserve,
				Label:   "先扣 ¥1.5",
				Basis:   "先扣 ¥1.5，账单核对后按实际结算",
				Text:    "先扣 ¥1.5，账单核对后按实际结算",
			},
		},
		Summary: PricingEstimateSummary{
			Amount:  0.28,
			Priced:  1,
			Unknown: 1,
			Text:    "预计费用：已知部分¥0.28，另有 1 项暂无价格",
		},
	}
	applyBizCreditsPricingEstimate(&resp, 100)
	require.Equal(t, common.BizBillingUnitCredits, resp.DisplayUnit)
	require.Equal(t, 100, resp.CreditsPerCNY)
	require.Equal(t, "预计 28 积分", resp.Items[0].Label)
	require.Equal(t, "2K 28 积分/张 × 1 张", resp.Items[0].Basis)
	require.Equal(t, "预计 28 积分（2K 28 积分/张 × 1 张）", resp.Items[0].Text)
	require.Equal(t, "先扣 150 积分", resp.Items[1].Label)
	require.Equal(t, "先扣 150 积分，账单核对后按实际结算", resp.Items[1].Text)
	require.Equal(t, "预计费用：已知部分28 积分，另有 1 项暂无价格", resp.Summary.Text)
}

func TestBizPartnerDisplayNameFullAndSelfHeal(t *testing.T) {
	r := setupBizPartnerControllerTest(t)

	const secret = "test-pccooler-hmac-secret-32!!!!"
	_, err := model.UpsertBizPartner("pccooler", "PCCOOLER", secret, "", true)
	require.NoError(t, err)

	exchange := func(uid, nonce string) map[string]any {
		now := time.Now().Unix()
		sig := ComputeBizPartnerTicketSignature(secret, "pccooler", uid, now, nonce)
		body, _ := json.Marshal(map[string]any{
			"partner": "pccooler",
			"uid":     uid,
			"ts":      now,
			"nonce":   nonce,
			"sig":     sig,
		})
		req := httptest.NewRequest(http.MethodPost, "https://biz.beeftv.cn/api/beeftv/partner/exchange", bytes.NewReader(body))
		req.Host = "biz.beeftv.cn"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		return resp
	}

	// New partner user > 20 runes keeps full display_name (up to 64 runes).
	resp1 := exchange("cps_demo_video_01", "nonce_full_display_name_001")
	acc1, ok := resp1["account"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "pccooler:cps_demo_video_01", acc1["display_name"])

	// Simulate legacy 20-rune truncated row in DB, then confirm self-heal on next login.
	resp2 := exchange("cps_demo_001", "nonce_legacy_display_name_001")
	acc2 := resp2["account"].(map[string]any)
	uid := int(acc2["id"].(float64))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", uid).Update("display_name", "pccooler:cps_demo_00").Error)

	resp3 := exchange("cps_demo_001", "nonce_legacy_display_name_002")
	acc3 := resp3["account"].(map[string]any)
	require.Equal(t, "pccooler:cps_demo_001", acc3["display_name"])

	var refreshed model.User
	require.NoError(t, model.DB.Where("id = ?", uid).First(&refreshed).Error)
	require.Equal(t, "pccooler:cps_demo_001", refreshed.DisplayName)

	// Admin/self validation accepts the 64-rune partner display_name unchanged.
	var user64 model.User
	user64.Username = "p_valtest"
	user64.Password = "password123"
	user64.DisplayName = "pccooler:cps_demo_video_01"
	require.NoError(t, common.Validate.Struct(&user64))
	user64.DisplayName = strings.Repeat("a", model.UserDisplayNameMaxLength)
	require.NoError(t, common.Validate.Struct(&user64))
}
