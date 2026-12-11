package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupBeefTVDesktopTopUpTest(t *testing.T) (*model.User, *model.Token) {
	t.Helper()
	user := setupEnterpriseCardTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.DesktopAuthDevice{}, &model.Log{}))
	withControllerTopupPaymentSetting(t)
	withZpay(t, "on")

	oldPayAddress, oldEpayID, oldEpayKey := operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey
	oldMinTopUp, oldPrice, oldPayMethods := operation_setting.MinTopUp, operation_setting.Price, operation_setting.PayMethods
	oldQueryClient := epayOrderQueryHTTPClient
	t.Cleanup(func() {
		operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = oldPayAddress, oldEpayID, oldEpayKey
		operation_setting.MinTopUp, operation_setting.Price, operation_setting.PayMethods = oldMinTopUp, oldPrice, oldPayMethods
		epayOrderQueryHTTPClient = oldQueryClient
	})
	operation_setting.PayAddress = "https://epay.example.test/"
	operation_setting.EpayId = "1001"
	operation_setting.EpayKey = "epay-secret-key-fixture"
	operation_setting.MinTopUp = 20
	operation_setting.Price = 1
	operation_setting.PayMethods = []map[string]string{
		{"name": "支付宝", "type": "alipay"},
		{"name": "自定义", "type": "custom1"},
	}

	token := &model.Token{
		Id:             101,
		UserId:         user.Id,
		Key:            "beeftv-desktop-topup-key",
		Name:           "BeefTV - MacBook",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, model.DB.Create(token).Error)
	require.NoError(t, model.DB.Create(&model.DesktopAuthDevice{
		TokenId:        token.Id,
		UserId:         user.Id,
		DeviceCodeHash: "beeftv-desktop-topup-hash",
		UserCode:       "TVTP-1234",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         service.SiteMarketEnterprise,
		EntryHost:      "beeftv.app",
		Status:         model.DesktopAuthStatusConsumed,
		ExpiresTime:    common.GetTimestamp() + 600,
	}).Error)
	return user, token
}

func callBeefTVDesktopHandler(t *testing.T, method, host, path, body string, userID, tokenID int, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	var reader *bytes.Buffer
	if body != "" {
		reader = bytes.NewBufferString(body)
	} else {
		reader = bytes.NewBuffer(nil)
	}
	ctx.Request = httptest.NewRequest(method, "https://"+host+path, reader)
	ctx.Request.Host = host
	if body != "" {
		ctx.Request.Header.Set("Content-Type", "application/json")
	}
	ctx.Set("id", userID)
	ctx.Set("token_id", tokenID)
	handler(ctx)
	return recorder
}

func callEnterpriseLaunchHandler(t *testing.T, host, rawURL string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, rawURL, nil)
	ctx.Request.Host = host
	LaunchEnterpriseTopUp(ctx)
	return recorder
}

func TestBeefTVConnectionIncludesEnterpriseWalletBalanceAndHeaders(t *testing.T) {
	user, token := setupBeefTVDesktopTopUpTest(t)
	// Domestic quota must never leak into BeefTV enterprise connection balance.
	require.NoError(t, model.DB.Model(user).Update("quota", 999_000_000).Error)
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 64_250_000))

	recorder := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/connection", "", user.Id, token.Id, GetBeefTVConnection)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")

	var payload struct {
		Market       string `json:"market"`
		BalanceCNY   string `json:"balance_cny"`
		Currency     string `json:"currency"`
		Quota        int64  `json:"quota"`
		QuotaPerUnit int64  `json:"quota_per_unit"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.Equal(t, service.SiteMarketEnterprise, payload.Market)
	require.Equal(t, "CNY", payload.Currency)
	require.Equal(t, int64(64_250_000), payload.Quota)
	require.Equal(t, int64(common.QuotaPerUnit), payload.QuotaPerUnit)
	require.Equal(t, "128.50", payload.BalanceCNY)

	// Token delivery response for retryable BeefTV profile also carries enterprise wallet fields.
	var device model.DesktopAuthDevice
	require.NoError(t, model.DB.Where("token_id = ?", token.Id).First(&device).Error)
	tokenRec := httptest.NewRecorder()
	tokenCtx, _ := gin.CreateTestContext(tokenRec)
	tokenCtx.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.app/api/oauth/device/token", nil)
	tokenCtx.Request.Host = "beeftv.app"
	profile, ok := resolveDesktopAuthClientProfile(model.DesktopAuthBeefTVClientID)
	require.True(t, ok)
	writeDesktopAuthTokenResponse(tokenCtx, profile, "https://beeftv.app", &device)
	require.Equal(t, http.StatusOK, tokenRec.Code)
	var tokenResp struct {
		BalanceCNY   string `json:"balance_cny"`
		Quota        int64  `json:"quota"`
		QuotaPerUnit int64  `json:"quota_per_unit"`
	}
	require.NoError(t, common.Unmarshal(tokenRec.Body.Bytes(), &tokenResp))
	require.Equal(t, "128.50", tokenResp.BalanceCNY)
	require.Equal(t, int64(64_250_000), tokenResp.Quota)
	require.Equal(t, int64(common.QuotaPerUnit), tokenResp.QuotaPerUnit)
}

func TestBeefTVDesktopTopUpRejectsNonDesktopTokenDomesticHostAndForeignOrder(t *testing.T) {
	user, token := setupBeefTVDesktopTopUpTest(t)
	genericToken := &model.Token{
		Id:             102,
		UserId:         user.Id,
		Key:            "manual-enterprise-key",
		Name:           "Manual Key",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, model.DB.Create(genericToken).Error)

	for _, tc := range []struct {
		method  string
		path    string
		body    string
		handler gin.HandlerFunc
	}{
		{http.MethodGet, "/v1/beeftv/topup/info", "", GetBeefTVTopUpInfo},
		{http.MethodGet, "/v1/beeftv/topup/status?trade_no=USR1NO123", "", GetBeefTVTopUpStatus},
		{http.MethodPost, "/v1/beeftv/topup/checkout", `{"payment_method":"wxpay","amount":50}`, CreateBeefTVTopUpCheckout},
		{http.MethodPost, "/v1/beeftv/topup/reconcile", `{"trade_no":"USR1NO123"}`, ReconcileBeefTVTopUp},
	} {
		recWrongToken := callBeefTVDesktopHandler(t, tc.method, "beeftv.app", tc.path, tc.body, user.Id, genericToken.Id, tc.handler)
		require.Equal(t, http.StatusForbidden, recWrongToken.Code, tc.path)
		require.Contains(t, recWrongToken.Body.String(), "desktop_token_required")

		recWrongHost := callBeefTVDesktopHandler(t, tc.method, "beefapi.com", tc.path, tc.body, user.Id, token.Id, tc.handler)
		require.Equal(t, http.StatusForbidden, recWrongHost.Code, tc.path)
	}

	// Create an order owned by user 1, then verify a second authenticated BeefTV user gets 404 on resume & reconcile.
	checkoutRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"alipay","amount":50}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusOK, checkoutRec.Code)
	var created struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(checkoutRec.Body.Bytes(), &created))
	require.NotEmpty(t, created.Data.TradeNo)

	otherUser := &model.User{
		Username: "otherbeeftv",
		Password: "password12345",
		AffCode:  "OTHR",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		Group:    "default",
	}
	require.NoError(t, model.DB.Create(otherUser).Error)
	otherToken := &model.Token{
		Id:             103,
		UserId:         otherUser.Id,
		Key:            "other-beeftv-desktop-key",
		Name:           "BeefTV - Other",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, model.DB.Create(otherToken).Error)
	require.NoError(t, model.DB.Create(&model.DesktopAuthDevice{
		TokenId:        otherToken.Id,
		UserId:         otherUser.Id,
		DeviceCodeHash: "other-beeftv-desktop-hash",
		UserCode:       "OTHR-1234",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         service.SiteMarketEnterprise,
		EntryHost:      "beeftv.app",
		Status:         model.DesktopAuthStatusConsumed,
		ExpiresTime:    common.GetTimestamp() + 600,
	}).Error)

	foreignReconcile := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, created.Data.TradeNo), otherUser.Id, otherToken.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusNotFound, foreignReconcile.Code)

	foreignStatus := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/topup/status?trade_no="+url.QueryEscape(created.Data.TradeNo), "", otherUser.Id, otherToken.Id, GetBeefTVTopUpStatus)
	require.Equal(t, http.StatusNotFound, foreignStatus.Code)

	foreignResume := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", fmt.Sprintf(`{"payment_method":"alipay","trade_no":%q}`, created.Data.TradeNo), otherUser.Id, otherToken.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusNotFound, foreignResume.Code)
}

func TestBeefTVTopUpInfoFiltersMethodsAndExposesNeutralCardMetadata(t *testing.T) {
	user, token := setupBeefTVDesktopTopUpTest(t)
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 25_000_000))

	recorder := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/topup/info", "", user.Id, token.Id, GetBeefTVTopUpInfo)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Currency          string              `json:"currency"`
			EnableOnlineTopUp bool                `json:"enable_online_topup"`
			EnableCardTopUp   bool                `json:"enable_card_topup"`
			MinTopUp          int                 `json:"min_topup"`
			BalanceCNY        string              `json:"balance_cny"`
			PayMethods        []map[string]string `json:"pay_methods"`
			Card              struct {
				MinAmount  int    `json:"min_amount"`
				MaxAmount  int    `json:"max_amount"`
				USDCNYRate string `json:"usd_cny_rate"`
			} `json:"card"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Equal(t, "CNY", resp.Data.Currency)
	require.True(t, resp.Data.EnableOnlineTopUp)
	require.True(t, resp.Data.EnableCardTopUp)
	require.Equal(t, 20, resp.Data.MinTopUp)
	require.Equal(t, "50.00", resp.Data.BalanceCNY)
	// "custom1" from operation_setting.PayMethods must be filtered out; only alipay + wxpay remain.
	require.Len(t, resp.Data.PayMethods, 2)
	for _, m := range resp.Data.PayMethods {
		require.Contains(t, []string{"wxpay", "alipay"}, m["type"])
	}
	require.Equal(t, "6.7814", resp.Data.Card.USDCNYRate)

	// When Epay is unconfigured and ZPAY only allows wxpay, alipay must not be advertised or accepted.
	operation_setting.PayAddress = ""
	operation_setting.EpayId = ""
	operation_setting.EpayKey = ""
	zpayOnlyRec := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/topup/info", "", user.Id, token.Id, GetBeefTVTopUpInfo)
	require.Equal(t, http.StatusOK, zpayOnlyRec.Code)
	var zpayOnlyResp struct {
		Data struct {
			EnableOnlineTopUp bool                `json:"enable_online_topup"`
			PayMethods        []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(zpayOnlyRec.Body.Bytes(), &zpayOnlyResp))
	require.True(t, zpayOnlyResp.Data.EnableOnlineTopUp)
	require.Len(t, zpayOnlyResp.Data.PayMethods, 1)
	require.Equal(t, "wxpay", zpayOnlyResp.Data.PayMethods[0]["type"])

	alipayRejected := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"alipay","amount":50}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusBadRequest, alipayRejected.Code)
}

func TestBeefTVEpayCheckoutLaunchExpiryIdempotencyAndUniformRejection(t *testing.T) {
	user, token := setupBeefTVDesktopTopUpTest(t)

	checkoutRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"alipay","amount":100}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusOK, checkoutRec.Code, checkoutRec.Body.String())

	var checkoutResp struct {
		Success bool `json:"success"`
		Data    struct {
			CheckoutURL   string `json:"checkout_url"`
			TradeNo       string `json:"trade_no"`
			PaymentMethod string `json:"payment_method"`
			Amount        struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
			} `json:"amount"`
			Credit struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
				Quota    int64  `json:"quota"`
			} `json:"credit"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(checkoutRec.Body.Bytes(), &checkoutResp))
	require.True(t, checkoutResp.Success)
	require.Equal(t, "alipay", checkoutResp.Data.PaymentMethod)
	require.Equal(t, "100.00", checkoutResp.Data.Amount.Value)
	require.Equal(t, "100.00", checkoutResp.Data.Credit.Value)
	require.True(t, strings.HasPrefix(checkoutResp.Data.CheckoutURL, "https://beeftv.app/api/payments/enterprise/topup-launch?"))

	parsedLaunch, err := url.Parse(checkoutResp.Data.CheckoutURL)
	require.NoError(t, err)

	// Expired and far-future exp values must be rejected with 400.
	now := time.Now().Unix()
	for _, badExp := range []int64{now - 10, now + enterpriseTopUpLaunchMaxSkew + 60} {
		q := parsedLaunch.Query()
		q.Set("exp", strconv.FormatInt(badExp, 10))
		rec := callEnterpriseLaunchHandler(t, "beeftv.app", "https://beeftv.app"+parsedLaunch.Path+"?"+q.Encode())
		require.Equal(t, http.StatusBadRequest, rec.Code)
	}

	// Tampered signature and unknown trade_no must return identical 403 responses (no order-existence oracle).
	badSigQuery := parsedLaunch.Query()
	badSigQuery.Set("sig", strings.Repeat("0", 64))
	badSigRec := callEnterpriseLaunchHandler(t, "beeftv.app", "https://beeftv.app"+parsedLaunch.Path+"?"+badSigQuery.Encode())
	require.Equal(t, http.StatusForbidden, badSigRec.Code)

	missingOrderQuery := parsedLaunch.Query()
	missingOrderQuery.Set("trade_no", "USR999999NOMISSING")
	missingOrderQuery.Set("sig", strings.Repeat("0", 64))
	missingOrderRec := callEnterpriseLaunchHandler(t, "beeftv.app", "https://beeftv.app"+parsedLaunch.Path+"?"+missingOrderQuery.Encode())
	require.Equal(t, http.StatusForbidden, missingOrderRec.Code)
	require.Equal(t, badSigRec.Body.String(), missingOrderRec.Body.String())

	// Valid launch renders auto-submitting POST form to configured Epay gateway.
	launchRec := callEnterpriseLaunchHandler(t, "beeftv.app", checkoutResp.Data.CheckoutURL)
	require.Equal(t, http.StatusOK, launchRec.Code, launchRec.Body.String())
	require.Contains(t, launchRec.Header().Get("Content-Type"), "text/html")
	require.Equal(t, "private, no-store", launchRec.Header().Get("Cache-Control"))
	require.Equal(t, "no-referrer", launchRec.Header().Get("Referrer-Policy"))
	require.Contains(t, launchRec.Body.String(), `<form id="epay-form" method="POST" action="https://epay.example.test/submit.php">`)
	require.Contains(t, launchRec.Body.String(), fmt.Sprintf(`value="%s"`, checkoutResp.Data.TradeNo))
	require.Contains(t, launchRec.Body.String(), `value="BeefTV 创作额度充值"`)

	// Mock Epay order query as paid and reconcile via desktop token.
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"code":1,"status":1,"pid":"1001","out_trade_no":%q,"trade_no":"EPAY-999","type":"alipay","money":"100.00"}`, checkoutResp.Data.TradeNo)
	}))
	defer gateway.Close()
	operation_setting.PayAddress = gateway.URL + "/"
	epayOrderQueryHTTPClient = gateway.Client()

	reconcileRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, reconcileRec.Code, reconcileRec.Body.String())

	var reconcileResp struct {
		Success bool `json:"success"`
		Data    struct {
			Status     string `json:"status"`
			Credited   bool   `json:"credited"`
			Settled    bool   `json:"settled"`
			BalanceCNY string `json:"balance_cny"`
			Quota      int64  `json:"quota"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(reconcileRec.Body.Bytes(), &reconcileResp))
	require.True(t, reconcileResp.Success)
	require.Equal(t, common.TopUpStatusSuccess, reconcileResp.Data.Status)
	require.True(t, reconcileResp.Data.Credited)
	require.True(t, reconcileResp.Data.Settled)
	require.Equal(t, "100.00", reconcileResp.Data.BalanceCNY)
	require.Equal(t, int64(50_000_000), reconcileResp.Data.Quota)

	// Duplicate reconcile must be idempotent: credited=false, settled=true, wallet unchanged.
	dupRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, dupRec.Code)
	var dupResp struct {
		Data struct {
			Status     string `json:"status"`
			Credited   bool   `json:"credited"`
			Settled    bool   `json:"settled"`
			BalanceCNY string `json:"balance_cny"`
			Quota      int64  `json:"quota"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(dupRec.Body.Bytes(), &dupResp))
	require.Equal(t, common.TopUpStatusSuccess, dupResp.Data.Status)
	require.False(t, dupResp.Data.Credited)
	require.True(t, dupResp.Data.Settled)
	require.Equal(t, "100.00", dupResp.Data.BalanceCNY)
	require.Equal(t, int64(50_000_000), dupResp.Data.Quota)

	// Re-opening launch link after order succeeded redirects cleanly to order history on the order's site origin.
	postPaidLaunchRec := callEnterpriseLaunchHandler(t, "beeftv.app", checkoutResp.Data.CheckoutURL)
	require.Equal(t, http.StatusSeeOther, postPaidLaunchRec.Code)
	require.True(t, strings.HasPrefix(postPaidLaunchRec.Header().Get("Location"), "https://beeftv.app/console/topup?order_id="))
}

func TestBeefTVCardCheckoutSameOriginLaunchAndReconcileFlow(t *testing.T) {
	user, token := setupBeefTVDesktopTopUpTest(t)

	checkoutRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"card","amount_usd":"10.00"}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusOK, checkoutRec.Code, checkoutRec.Body.String())

	var checkoutResp struct {
		Success bool `json:"success"`
		Data    struct {
			CheckoutURL   string `json:"checkout_url"`
			TradeNo       string `json:"trade_no"`
			PaymentMethod string `json:"payment_method"`
			Amount        struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
			} `json:"amount"`
			Credit struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
			} `json:"credit"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(checkoutRec.Body.Bytes(), &checkoutResp))
	require.True(t, checkoutResp.Success)
	require.Equal(t, "card", checkoutResp.Data.PaymentMethod)
	require.Equal(t, "10.00", checkoutResp.Data.Amount.Value)
	require.Equal(t, "67.814", checkoutResp.Data.Credit.Value)
	require.True(t, strings.HasPrefix(checkoutResp.Data.CheckoutURL, "https://beeftv.app/api/payments/enterprise/topup-launch?"))

	// Launch endpoint verifies card HMAC and redirects (303) to external card checkout session URL.
	oldGetSession := getAnywayCheckoutSession
	oldGetOrder := getAnywayOrder
	t.Cleanup(func() {
		getAnywayCheckoutSession = oldGetSession
		getAnywayOrder = oldGetOrder
	})
	getAnywayCheckoutSession = func(_ context.Context, id string, cfg setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		session := service.AnywayCheckoutSession{
			ID:                id,
			Status:            "CREATED",
			URL:               "https://app.anyway.sh/checkout/" + id,
			Amount:            1000,
			Currency:          "USD",
			Provider:          "STRIPE",
			MerchantReference: checkoutResp.Data.TradeNo,
		}
		session.Product.ProductID = cfg.ProductID
		return session, nil
	}

	cardLaunchRec := callEnterpriseLaunchHandler(t, "beeftv.app", checkoutResp.Data.CheckoutURL)
	require.Equal(t, http.StatusSeeOther, cardLaunchRec.Code)
	require.Equal(t, "private, no-store", cardLaunchRec.Header().Get("Cache-Control"))
	require.Equal(t, "no-referrer", cardLaunchRec.Header().Get("Referrer-Policy"))
	require.True(t, strings.HasPrefix(cardLaunchRec.Header().Get("Location"), "https://app.anyway.sh/checkout/CS"))

	// Simulate paid Anyway session + verified order and reconcile via desktop token.
	getAnywayCheckoutSession = func(_ context.Context, id string, cfg setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		session := service.AnywayCheckoutSession{
			ID:                id,
			Status:            "COMPLETED",
			OrderID:           "ORD_" + checkoutResp.Data.TradeNo,
			Amount:            1000,
			Currency:          "USD",
			Provider:          "STRIPE",
			MerchantReference: checkoutResp.Data.TradeNo,
		}
		session.Product.ProductID = cfg.ProductID
		return session, nil
	}
	getAnywayOrder = func(orderID string, cfg setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID:           orderID,
			Status:            "PAID",
			AmountCents:       1000,
			Currency:          "USD",
			ProductID:         cfg.ProductID,
			MerchantReference: checkoutResp.Data.TradeNo,
			CheckoutSessionID: "CS" + checkoutResp.Data.TradeNo,
		}, nil
	}

	reconcileRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, reconcileRec.Code, reconcileRec.Body.String())

	var reconcileResp struct {
		Success bool `json:"success"`
		Data    struct {
			Status     string `json:"status"`
			Credited   bool   `json:"credited"`
			Settled    bool   `json:"settled"`
			BalanceCNY string `json:"balance_cny"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(reconcileRec.Body.Bytes(), &reconcileResp))
	require.True(t, reconcileResp.Success)
	require.Equal(t, common.TopUpStatusSuccess, reconcileResp.Data.Status)
	require.True(t, reconcileResp.Data.Credited)
	require.True(t, reconcileResp.Data.Settled)
	require.Equal(t, "67.81", reconcileResp.Data.BalanceCNY)

	dupCardRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, dupCardRec.Code)
	var dupCardResp struct {
		Data struct {
			Credited   bool   `json:"credited"`
			Settled    bool   `json:"settled"`
			BalanceCNY string `json:"balance_cny"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(dupCardRec.Body.Bytes(), &dupCardResp))
	require.False(t, dupCardResp.Data.Credited)
	require.True(t, dupCardResp.Data.Settled)
	require.Equal(t, "67.81", dupCardResp.Data.BalanceCNY)
}

func setupBeefTVDesktopWeChatNativeFixture(t *testing.T, mode string, serverHandler func(fix *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request)) (*model.User, *model.Token, *weChatNativeTestFixture) {
	t.Helper()
	user, token := setupBeefTVDesktopTopUpTest(t)

	merchantPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	wxPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	cfg := operation_setting.WeChatPayNativeConfig{
		MchID:            "1600000001",
		AppID:            "wx1234567890abcdef",
		MerchantSerialNo: "MCHSERIAL0123456789",
		PrivateKey:       merchantPriv,
		APIV3Key:         []byte("0123456789abcdef0123456789abcdef"),
		PublicKey:        &wxPriv.PublicKey,
		PublicKeyID:      "PUB_KEY_ID_01160000000120261202000001",
		NotifyURL:        "https://beeftv.cn/api/payments/wechat/notify",
		Mode:             mode,
		AllowlistUserIDs: []int{user.Id},
		MinTopUp:         0,
	}
	restoreCfg := operation_setting.SetWeChatPayNativeConfigForTest(cfg)
	oldClientFactory := newWeChatPayNativeClient
	oldReceiptSender := sendTopUpReceiptForOrder

	fix := &weChatNativeTestFixture{
		user:         user,
		merchantPriv: merchantPriv,
		wxPriv:       wxPriv,
		cfg:          cfg,
	}

	var srv *httptest.Server
	if serverHandler != nil {
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serverHandler(fix, w, r)
		}))
		newWeChatPayNativeClient = func(c operation_setting.WeChatPayNativeConfig) (*service.WeChatPayNativeClient, error) {
			return service.NewWeChatPayNativeClientWithBaseURL(c, srv.URL)
		}
	}
	sendTopUpReceiptForOrder = func(int, float64, int64, string) {
		fix.receiptCalls.Add(1)
	}

	t.Cleanup(func() {
		if srv != nil {
			srv.Close()
		}
		restoreCfg()
		newWeChatPayNativeClient = oldClientFactory
		sendTopUpReceiptForOrder = oldReceiptSender
	})
	return user, token, fix
}

func callEnterpriseLaunchStatusHandler(t *testing.T, host, rawURL string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, rawURL, nil)
	ctx.Request.Host = host
	GetEnterpriseTopUpLaunchStatus(ctx)
	return recorder
}

func TestBeefTVWeChatNativeInfoReplacesZpayAndSupportsRollback(t *testing.T) {
	user, token, fix := setupBeefTVDesktopWeChatNativeFixture(t, operation_setting.WeChatPayNativeModeOn, nil)

	// With ZPay wxpay + Epay alipay also configured, self-built WeChat Native replaces wxpay in-place
	// under plain "微信支付" with inline_qr="true" and zero "自建" strings.
	rec := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/topup/info", "", user.Id, token.Id, GetBeefTVTopUpInfo)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "自建")
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			EnableOnlineTopUp bool                `json:"enable_online_topup"`
			PayMethods        []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.True(t, resp.Data.EnableOnlineTopUp)
	require.Len(t, resp.Data.PayMethods, 2)
	var wxpayFound int
	for _, m := range resp.Data.PayMethods {
		if m["type"] == "wxpay" {
			wxpayFound++
			require.Equal(t, "微信支付", m["name"])
			require.Equal(t, "true", m["inline_qr"])
			require.Equal(t, "20", m["min_topup"])
		}
	}
	require.Equal(t, 1, wxpayFound)

	// Even when ZPay & Epay are completely disabled, WeChat Native alone enables online topup.
	withZpay(t, "off")
	operation_setting.PayAddress = ""
	operation_setting.EpayId = ""
	operation_setting.EpayKey = ""
	nativeOnlyRec := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/topup/info", "", user.Id, token.Id, GetBeefTVTopUpInfo)
	require.Equal(t, http.StatusOK, nativeOnlyRec.Code)
	var nativeOnlyResp struct {
		Data struct {
			EnableOnlineTopUp bool                `json:"enable_online_topup"`
			PayMethods        []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(nativeOnlyRec.Body.Bytes(), &nativeOnlyResp))
	require.True(t, nativeOnlyResp.Data.EnableOnlineTopUp)
	require.Len(t, nativeOnlyResp.Data.PayMethods, 1)
	require.Equal(t, "wxpay", nativeOnlyResp.Data.PayMethods[0]["type"])
	require.Equal(t, "true", nativeOnlyResp.Data.PayMethods[0]["inline_qr"])

	// Instant rollback: mode=off reverts back to ZPay wxpay without inline_qr.
	withZpay(t, "on")
	rollbackCfg := fix.cfg
	rollbackCfg.Mode = operation_setting.WeChatPayNativeModeOff
	restoreRollback := operation_setting.SetWeChatPayNativeConfigForTest(rollbackCfg)
	defer restoreRollback()

	rollbackRec := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/topup/info", "", user.Id, token.Id, GetBeefTVTopUpInfo)
	require.Equal(t, http.StatusOK, rollbackRec.Code)
	var rollbackResp struct {
		Data struct {
			PayMethods []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rollbackRec.Body.Bytes(), &rollbackResp))
	require.Len(t, rollbackResp.Data.PayMethods, 1)
	require.Equal(t, "wxpay", rollbackResp.Data.PayMethods[0]["type"])
	require.Empty(t, rollbackResp.Data.PayMethods[0]["inline_qr"])
}

func TestBeefTVWeChatNativeCheckoutLaunchPollAndReconcileLifecycle(t *testing.T) {
	var createCalls atomic.Int32
	var queryState atomic.Value
	queryState.Store("NOTPAY")

	user, token, fix := setupBeefTVDesktopWeChatNativeFixture(t, operation_setting.WeChatPayNativeModeOn, func(f *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/native":
			callNum := createCalls.Add(1)
			if callNum > 1 {
				// Simulate real WeChat Pay API v3 duplicate out_trade_no rejection.
				f.writeSignedWeChatResponse(t, w, http.StatusForbidden, []byte(`{"code":"OUT_TRADE_NO_USED","message":"商户订单号重复"}`))
				return
			}
			var body map[string]any
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			assert.Equal(t, "BeefTV 创作额度充值", body["description"])
			outTradeNo, _ := body["out_trade_no"].(string)
			assert.True(t, operation_setting.IsWeChatNativeTradeNo(outTradeNo))
			respBytes, _ := json.Marshal(map[string]string{
				"code_url": "weixin://wxpay/bizpayurl?pr=desktoptest" + outTradeNo[len(outTradeNo)-6:],
			})
			f.writeSignedWeChatResponse(t, w, http.StatusOK, respBytes)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"):
			tradeNo := strings.TrimPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/")
			state, _ := queryState.Load().(string)
			tx := map[string]any{
				"appid":        f.cfg.AppID,
				"mchid":        f.cfg.MchID,
				"out_trade_no": tradeNo,
				"trade_state":  state,
			}
			if state == "SUCCESS" {
				tx["transaction_id"] = "4200002499202612031234567890"
				tx["amount"] = map[string]any{"total": 10000, "payer_total": 10000, "currency": "CNY", "payer_currency": "CNY"}
			}
			respBytes, _ := json.Marshal(tx)
			f.writeSignedWeChatResponse(t, w, http.StatusOK, respBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// 1. Checkout creates WXT order, persists code_url + expires_at, returns signed launch URL + inline qr_code_url.
	checkoutRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"wxpay","amount":100}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusOK, checkoutRec.Code, checkoutRec.Body.String())
	var checkoutResp struct {
		Success bool `json:"success"`
		Data    struct {
			CheckoutURL   string `json:"checkout_url"`
			TradeNo       string `json:"trade_no"`
			PaymentMethod string `json:"payment_method"`
			QRCodeURL     string `json:"qr_code_url"`
			QRExpiresAt   string `json:"qr_expires_at"`
			Amount        struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
			} `json:"amount"`
			Credit struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
				Quota    int64  `json:"quota"`
			} `json:"credit"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(checkoutRec.Body.Bytes(), &checkoutResp))
	require.True(t, checkoutResp.Success)
	require.True(t, operation_setting.IsWeChatNativeTradeNo(checkoutResp.Data.TradeNo))
	require.Equal(t, "wxpay", checkoutResp.Data.PaymentMethod)
	require.True(t, strings.HasPrefix(checkoutResp.Data.CheckoutURL, "https://beeftv.app/api/payments/enterprise/topup-launch?"))
	require.True(t, strings.HasPrefix(checkoutResp.Data.QRCodeURL, "weixin://wxpay/"))
	parsedExpiry, parseExpErr := time.Parse(time.RFC3339, checkoutResp.Data.QRExpiresAt)
	require.NoError(t, parseExpErr)
	require.Equal(t, "100.00", checkoutResp.Data.Amount.Value)
	require.Equal(t, "100.00", checkoutResp.Data.Credit.Value)
	require.Equal(t, int32(1), createCalls.Load())

	// Persisted DB record stores PaymentMethodWeChatNative + PaymentCodeURL + PaymentCodeExpiresAt.
	var stored model.TopUp
	require.NoError(t, model.DB.Where("trade_no = ?", checkoutResp.Data.TradeNo).First(&stored).Error)
	require.Equal(t, PaymentMethodWeChatNative, stored.PaymentMethod)
	require.Equal(t, common.TopUpStatusPending, stored.Status)
	require.Equal(t, checkoutResp.Data.QRCodeURL, stored.PaymentCodeURL)
	require.Equal(t, parsedExpiry.Unix(), stored.PaymentCodeExpiresAt)

	// Launch URL exp aligns with the 3-minute anti-laundering QR order expiry.
	parsedLaunch, err := url.Parse(checkoutResp.Data.CheckoutURL)
	require.NoError(t, err)
	launchExp, err := strconv.ParseInt(parsedLaunch.Query().Get("exp"), 10, 64)
	require.NoError(t, err)
	require.Equal(t, stored.PaymentCodeExpiresAt, launchExp)
	nowSec := time.Now().Unix()
	require.GreaterOrEqual(t, launchExp, nowSec+120)
	require.LessOrEqual(t, launchExp, nowSec+200)

	// 2. Standalone browser launch renders SVG QR directly from persisted DB code_url (zero extra upstream calls).
	launchRec := callEnterpriseLaunchHandler(t, "beeftv.app", checkoutResp.Data.CheckoutURL)
	require.Equal(t, http.StatusOK, launchRec.Code, launchRec.Body.String())
	require.Equal(t, int32(1), createCalls.Load())
	require.Contains(t, launchRec.Header().Get("Content-Type"), "text/html")
	require.Equal(t, "private, no-store", launchRec.Header().Get("Cache-Control"))
	require.Equal(t, "no-referrer", launchRec.Header().Get("Referrer-Policy"))
	require.Equal(t, enterpriseWeChatLaunchCSP, launchRec.Header().Get("Content-Security-Policy"))
	bodyHTML := launchRec.Body.String()
	require.Contains(t, bodyHTML, "<svg ")
	require.Contains(t, bodyHTML, "<path fill=\"#111111\"")
	require.Contains(t, bodyHTML, "¥100.00")
	require.Contains(t, bodyHTML, checkoutResp.Data.TradeNo)
	require.Contains(t, bodyHTML, "/api/payments/enterprise/topup-launch/status?")
	require.Contains(t, bodyHTML, "inFlight")
	require.Contains(t, bodyHTML, "Retry-After")
	require.NotContains(t, bodyHTML, string(fix.cfg.APIV3Key))
	require.NotContains(t, bodyHTML, fix.cfg.MchID)

	// 3. Domain separation: launch sig CANNOT be used on /status, and status sig CANNOT be used on /topup-launch.
	replayedLaunchOnStatus := callEnterpriseLaunchStatusHandler(t, "beeftv.app", "https://beeftv.app"+enterpriseTopUpLaunchStatusPath+"?"+parsedLaunch.RawQuery)
	require.Equal(t, http.StatusForbidden, replayedLaunchOnStatus.Code)

	statusPath, err := buildEnterpriseWeChatLaunchStatusPath(&stored, time.Now().Unix())
	require.NoError(t, err)
	parsedStatus, err := url.Parse("https://beeftv.app" + statusPath)
	require.NoError(t, err)
	statusURL := parsedStatus.String()

	replayedStatusOnLaunch := callEnterpriseLaunchHandler(t, "beeftv.app", "https://beeftv.app"+enterpriseTopUpLaunchPath+"?"+parsedStatus.RawQuery)
	require.Equal(t, http.StatusForbidden, replayedStatusOnLaunch.Code)

	// Valid status signature returns read-only status JSON with zero PII and aligned 30m exp.
	statusExp, err := strconv.ParseInt(parsedStatus.Query().Get("exp"), 10, 64)
	require.NoError(t, err)
	require.Equal(t, stored.PaymentCodeExpiresAt, statusExp)

	statusRec := callEnterpriseLaunchStatusHandler(t, "beeftv.app", statusURL)
	require.Equal(t, http.StatusOK, statusRec.Code, statusRec.Body.String())
	require.Equal(t, "private, no-store", statusRec.Header().Get("Cache-Control"))
	var launchStatusResp struct {
		Success bool `json:"success"`
		Data    struct {
			Status  string `json:"status"`
			Settled bool   `json:"settled"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(statusRec.Body.Bytes(), &launchStatusResp))
	require.True(t, launchStatusResp.Success)
	require.Equal(t, common.TopUpStatusPending, launchStatusResp.Data.Status)
	require.False(t, launchStatusResp.Data.Settled)
	require.NotContains(t, statusRec.Body.String(), user.Username)
	require.NotContains(t, statusRec.Body.String(), "weixin://")

	badSigQ := parsedStatus.Query()
	badSigQ.Set("sig", strings.Repeat("0", 64))
	badSigStatusRec := callEnterpriseLaunchStatusHandler(t, "beeftv.app", "https://beeftv.app"+enterpriseTopUpLaunchStatusPath+"?"+badSigQ.Encode())
	require.Equal(t, http.StatusForbidden, badSigStatusRec.Code)

	unknownOrderQ := parsedStatus.Query()
	unknownOrderQ.Set("trade_no", "WXT1234567890ABCDEF")
	unknownOrderQ.Set("sig", strings.Repeat("0", 64))
	unknownStatusRec := callEnterpriseLaunchStatusHandler(t, "beeftv.app", "https://beeftv.app"+enterpriseTopUpLaunchStatusPath+"?"+unknownOrderQ.Encode())
	require.Equal(t, http.StatusForbidden, unknownStatusRec.Code)
	require.Equal(t, badSigStatusRec.Body.String(), unknownStatusRec.Body.String())

	domesticStatusRec := callEnterpriseLaunchStatusHandler(t, "beefapi.com", statusURL)
	require.Equal(t, http.StatusNotFound, domesticStatusRec.Code)

	// 4. Desktop read-only status endpoint returns order status + wallet balance without upstream calls.
	desktopStatusRec := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/topup/status?trade_no="+url.QueryEscape(checkoutResp.Data.TradeNo), "", user.Id, token.Id, GetBeefTVTopUpStatus)
	require.Equal(t, http.StatusOK, desktopStatusRec.Code, desktopStatusRec.Body.String())
	var desktopStatusResp struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo    string `json:"trade_no"`
			Status     string `json:"status"`
			Settled    bool   `json:"settled"`
			BalanceCNY string `json:"balance_cny"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(desktopStatusRec.Body.Bytes(), &desktopStatusResp))
	require.True(t, desktopStatusResp.Success)
	require.Equal(t, checkoutResp.Data.TradeNo, desktopStatusResp.Data.TradeNo)
	require.Equal(t, common.TopUpStatusPending, desktopStatusResp.Data.Status)
	require.False(t, desktopStatusResp.Data.Settled)
	require.Equal(t, "0.00", desktopStatusResp.Data.BalanceCNY)

	// 5. Resume returns same order with persisted qr_code_url (still 1 total CreateNativeOrder call); wrong method rejected.
	wrongMethodResume := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", fmt.Sprintf(`{"payment_method":"alipay","trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusBadRequest, wrongMethodResume.Code)

	resumeRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", fmt.Sprintf(`{"payment_method":"wxpay","trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusOK, resumeRec.Code, resumeRec.Body.String())
	require.Equal(t, int32(1), createCalls.Load())
	require.Contains(t, resumeRec.Body.String(), checkoutResp.Data.QRCodeURL)

	// 6. Reconcile handles NOTPAY -> PAYERROR -> SUCCESS (even after mode=off rollback!).
	resetDesktopTopUpReconcilePendingCacheForTest()
	t.Cleanup(resetDesktopTopUpReconcilePendingCacheForTest)
	notPayRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, notPayRec.Code)
	require.Contains(t, notPayRec.Body.String(), `"status":"pending"`)

	queryState.Store("PAYERROR")
	resetDesktopTopUpReconcilePendingCacheForTest()
	payErrRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, payErrRec.Code)
	require.Contains(t, payErrRec.Body.String(), `"status":"pending"`)
	require.Contains(t, payErrRec.Body.String(), `"trade_state":"PAYERROR"`)

	// Turn rollout off before settlement to verify in-flight drain still credits cleanly.
	offCfg := fix.cfg
	offCfg.Mode = operation_setting.WeChatPayNativeModeOff
	restoreOff := operation_setting.SetWeChatPayNativeConfigForTest(offCfg)
	defer restoreOff()

	queryState.Store("SUCCESS")
	resetDesktopTopUpReconcilePendingCacheForTest()
	paidRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, paidRec.Code, paidRec.Body.String())
	var paidResp struct {
		Success bool `json:"success"`
		Data    struct {
			Status     string `json:"status"`
			Credited   bool   `json:"credited"`
			Settled    bool   `json:"settled"`
			BalanceCNY string `json:"balance_cny"`
			Quota      int64  `json:"quota"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(paidRec.Body.Bytes(), &paidResp))
	require.True(t, paidResp.Success)
	require.Equal(t, common.TopUpStatusSuccess, paidResp.Data.Status)
	require.True(t, paidResp.Data.Credited)
	require.True(t, paidResp.Data.Settled)
	require.Equal(t, "100.00", paidResp.Data.BalanceCNY)
	require.Equal(t, int64(50_000_000), paidResp.Data.Quota)

	// Duplicate reconcile is idempotent.
	dupRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, checkoutResp.Data.TradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, dupRec.Code)
	var dupResp struct {
		Data struct {
			Credited   bool   `json:"credited"`
			Settled    bool   `json:"settled"`
			BalanceCNY string `json:"balance_cny"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(dupRec.Body.Bytes(), &dupResp))
	require.False(t, dupResp.Data.Credited)
	require.True(t, dupResp.Data.Settled)
	require.Equal(t, "100.00", dupResp.Data.BalanceCNY)

	// Post-settlement: both status endpoints and launch page reflect paid state without upstream calls.
	postStatusRec := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/topup/status?trade_no="+url.QueryEscape(checkoutResp.Data.TradeNo), "", user.Id, token.Id, GetBeefTVTopUpStatus)
	require.Equal(t, http.StatusOK, postStatusRec.Code)
	require.Contains(t, postStatusRec.Body.String(), `"settled":true`)
	require.Contains(t, postStatusRec.Body.String(), `"balance_cny":"100.00"`)

	postLaunchStatusRec := callEnterpriseLaunchStatusHandler(t, "beeftv.app", statusURL)
	require.Equal(t, http.StatusOK, postLaunchStatusRec.Code)
	require.Contains(t, postLaunchStatusRec.Body.String(), `"settled":true`)

	postLaunchPageRec := callEnterpriseLaunchHandler(t, "beeftv.app", checkoutResp.Data.CheckoutURL)
	require.Equal(t, http.StatusOK, postLaunchPageRec.Code)
	require.Contains(t, postLaunchPageRec.Body.String(), "支付成功，余额已到账")
	require.Equal(t, int32(1), createCalls.Load())
}

func TestBeefTVWeChatNativeFailureAndExpirySafety(t *testing.T) {
	var upstreamStatus atomic.Int32
	upstreamStatus.Store(http.StatusBadRequest)
	var queryState atomic.Value
	queryState.Store("CLOSED")

	user, token, _ := setupBeefTVDesktopWeChatNativeFixture(t, operation_setting.WeChatPayNativeModeOn, func(f *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/native":
			code := int(upstreamStatus.Load())
			if code == http.StatusOK {
				respBytes, _ := json.Marshal(map[string]string{"code_url": "weixin://wxpay/bizpayurl?pr=expirytest"})
				f.writeSignedWeChatResponse(t, w, http.StatusOK, respBytes)
				return
			}
			f.writeSignedWeChatResponse(t, w, code, []byte(`{"code":"INVALID_REQUEST","message":"simulated error"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"):
			tradeNo := strings.TrimPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/")
			state, _ := queryState.Load().(string)
			respBytes, _ := json.Marshal(map[string]any{
				"appid":        f.cfg.AppID,
				"mchid":        f.cfg.MchID,
				"out_trade_no": tradeNo,
				"trade_state":  state,
			})
			f.writeSignedWeChatResponse(t, w, http.StatusOK, respBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// Definite 4xx rejection marks order failed.
	rec4xx := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"wxpay","amount":50}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusBadGateway, rec4xx.Code)
	var failedOrder model.TopUp
	require.NoError(t, model.DB.Order("id desc").First(&failedOrder).Error)
	require.Equal(t, common.TopUpStatusFailed, failedOrder.Status)

	// Transient 5xx keeps order pending (never prematurely failed).
	upstreamStatus.Store(http.StatusInternalServerError)
	rec5xx := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"wxpay","amount":50}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusBadGateway, rec5xx.Code)
	var pendingOrder model.TopUp
	require.NoError(t, model.DB.Order("id desc").First(&pendingOrder).Error)
	require.Equal(t, common.TopUpStatusPending, pendingOrder.Status)

	// Reconcile CLOSED transitions pending -> expired.
	closedRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, pendingOrder.TradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, closedRec.Code)
	require.Contains(t, closedRec.Body.String(), `"status":"expired"`)

	// Expired QR window (>30m ago) renders expired launch page & rejects resume with 409 without re-calling WeChat.
	upstreamStatus.Store(http.StatusOK)
	okRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"wxpay","amount":50}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusOK, okRec.Code)
	var created struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(okRec.Body.Bytes(), &created))
	oldCreate := time.Now().Add(-35 * time.Minute).Unix()
	oldExpire := time.Now().Add(-5 * time.Minute).Unix()
	require.NoError(t, model.DB.Model(&model.TopUp{}).
		Where("trade_no = ?", created.Data.TradeNo).
		Updates(map[string]any{"create_time": oldCreate, "payment_code_expires_at": oldExpire}).Error)

	var expiredOrder model.TopUp
	require.NoError(t, model.DB.Where("trade_no = ?", created.Data.TradeNo).First(&expiredOrder).Error)

	expiredResumeRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", fmt.Sprintf(`{"payment_method":"wxpay","trade_no":%q}`, created.Data.TradeNo), user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusConflict, expiredResumeRec.Code)

	// Even if someone holds a launch sig with future exp, expired persisted payment_code_expires_at renders expired HTML.
	futureExp := time.Now().Unix() + 60
	sig, err := signEnterpriseWeChatLaunch(&expiredOrder, futureExp)
	require.NoError(t, err)
	expiredLaunchRec := callEnterpriseLaunchHandler(t, "beeftv.app", formatEnterpriseTopUpLaunchURL("https://beeftv.app", expiredOrder.TradeNo, futureExp, sig))
	require.Equal(t, http.StatusOK, expiredLaunchRec.Code)
	require.Contains(t, expiredLaunchRec.Body.String(), "二维码已过期或订单已关闭")

	// Transient DB query failure returns retryable 503 instead of terminal 403/404.
	require.NoError(t, model.DB.Exec("DROP TABLE top_ups").Error)
	statusSig, err := signEnterpriseWeChatLaunchStatus(&expiredOrder, futureExp)
	require.NoError(t, err)
	statusQ := url.Values{"trade_no": {expiredOrder.TradeNo}, "exp": {strconv.FormatInt(futureExp, 10)}, "sig": {statusSig}}
	dbErrLaunchStatus := callEnterpriseLaunchStatusHandler(t, "beeftv.app", "https://beeftv.app"+enterpriseTopUpLaunchStatusPath+"?"+statusQ.Encode())
	require.Equal(t, http.StatusServiceUnavailable, dbErrLaunchStatus.Code)

	dbErrDesktopStatus := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.app", "/v1/beeftv/topup/status?trade_no="+url.QueryEscape(expiredOrder.TradeNo), "", user.Id, token.Id, GetBeefTVTopUpStatus)
	require.Equal(t, http.StatusServiceUnavailable, dbErrDesktopStatus.Code)
}

func TestBeefTVDesktopReconcilePendingCacheSkipsUpstreamAndBypassesOnSettlement(t *testing.T) {
	resetDesktopTopUpReconcilePendingCacheForTest()
	t.Cleanup(resetDesktopTopUpReconcilePendingCacheForTest)

	now := time.Date(2026, 12, 5, 19, 30, 0, 0, time.UTC)
	defaultDesktopTopUpReconcileCache.now = func() time.Time { return now }

	var queryCalls atomic.Int32
	var queryState atomic.Value
	queryState.Store("NOTPAY")

	user, token, _ := setupBeefTVDesktopWeChatNativeFixture(t, operation_setting.WeChatPayNativeModeOn, func(fix *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/native":
			fix.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=cachetest"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"):
			queryCalls.Add(1)
			tradeNo := strings.Split(strings.TrimPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"), "/")[0]
			state, _ := queryState.Load().(string)
			tx := map[string]any{
				"appid":        fix.cfg.AppID,
				"mchid":        fix.cfg.MchID,
				"out_trade_no": tradeNo,
				"trade_type":   "NATIVE",
				"trade_state":  state,
				"amount":       map[string]any{"total": 5000, "payer_total": 5000, "currency": "CNY", "payer_currency": "CNY"},
			}
			if state == "SUCCESS" {
				tx["transaction_id"] = "42000024992026120599998888"
			}
			raw, _ := json.Marshal(tx)
			fix.writeSignedWeChatResponse(t, w, http.StatusOK, raw)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})

	checkoutRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"wxpay","amount":50}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusOK, checkoutRec.Code, checkoutRec.Body.String())
	var checkoutResp struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(checkoutRec.Body.Bytes(), &checkoutResp))
	tradeNo := checkoutResp.Data.TradeNo

	// 1. First reconcile hits upstream once and caches pending outcome for 8s.
	r1 := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, r1.Code, r1.Body.String())
	require.Contains(t, r1.Body.String(), `"status":"pending"`)
	require.Equal(t, int32(1), queryCalls.Load())

	// 2. Second reconcile 4s later serves cached pending result with 0 extra upstream calls.
	now = now.Add(4 * time.Second)
	r2 := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, r2.Code, r2.Body.String())
	require.Contains(t, r2.Body.String(), `"status":"pending"`)
	require.Equal(t, int32(1), queryCalls.Load())

	// 3. After 8s TTL expires, next call queries upstream again and settles paid order.
	now = now.Add(5 * time.Second)
	queryState.Store("SUCCESS")
	r3 := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, r3.Code, r3.Body.String())
	require.Contains(t, r3.Body.String(), `"status":"success"`)
	require.Contains(t, r3.Body.String(), `"credited":true`)
	require.Equal(t, int32(2), queryCalls.Load())

	// 4. Separate pending order settled asynchronously in DB (e.g. webhook) immediately bypasses cache.
	queryState.Store("NOTPAY")
	checkoutRec2 := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"wxpay","amount":50}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusOK, checkoutRec2.Code)
	var checkoutResp2 struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(checkoutRec2.Body.Bytes(), &checkoutResp2))
	tradeNo2 := checkoutResp2.Data.TradeNo

	r4 := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo2), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, r4.Code)
	require.Equal(t, int32(3), queryCalls.Load())

	// Simulate async webhook marking the DB order as success 1s later (still within 8s cache TTL).
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("trade_no = ?", tradeNo2).Update("status", common.TopUpStatusSuccess).Error)
	now = now.Add(1 * time.Second)
	r5 := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo2), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, r5.Code, r5.Body.String())
	require.Contains(t, r5.Body.String(), `"status":"success"`)
	require.Contains(t, r5.Body.String(), `"settled":true`)
	require.Equal(t, int32(3), queryCalls.Load(), "DB-settled order should return immediately without upstream call")
}

func TestBeefTVDesktopReconcileSingleflightAndUpstreamErrorCooldown(t *testing.T) {
	resetDesktopTopUpReconcilePendingCacheForTest()
	t.Cleanup(resetDesktopTopUpReconcilePendingCacheForTest)
	now := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	defaultDesktopTopUpReconcileCache.now = func() time.Time { return now }

	var queryCalls atomic.Int32
	var upstreamMode atomic.Value
	upstreamMode.Store("block-pending")
	queryStarted := make(chan struct{}, 4)
	releaseQuery := make(chan struct{})

	user, token, _ := setupBeefTVDesktopWeChatNativeFixture(t, operation_setting.WeChatPayNativeModeOn, func(fix *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/native":
			fix.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=sfcachetest"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"):
			queryCalls.Add(1)
			mode, _ := upstreamMode.Load().(string)
			if mode == "block-pending" {
				queryStarted <- struct{}{}
				<-releaseQuery
			}
			if mode == "error-502" {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"code":"SYSTEM_ERROR","message":"upstream unavailable"}`))
				return
			}
			tradeNo := strings.Split(strings.TrimPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"), "/")[0]
			raw, _ := json.Marshal(map[string]any{
				"appid":        fix.cfg.AppID,
				"mchid":        fix.cfg.MchID,
				"out_trade_no": tradeNo,
				"trade_type":   "NATIVE",
				"trade_state":  "NOTPAY",
				"amount":       map[string]any{"total": 5000, "payer_total": 5000, "currency": "CNY", "payer_currency": "CNY"},
			})
			fix.writeSignedWeChatResponse(t, w, http.StatusOK, raw)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})

	checkoutRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/checkout", `{"payment_method":"wxpay","amount":50}`, user.Id, token.Id, CreateBeefTVTopUpCheckout)
	require.Equal(t, http.StatusOK, checkoutRec.Code, checkoutRec.Body.String())
	var checkoutResp struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(checkoutRec.Body.Bytes(), &checkoutResp))
	tradeNo := checkoutResp.Data.TradeNo

	// 1. Two concurrent polls for the same pending order coalesce into 1 upstream query.
	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		results[0] = callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	}()
	<-queryStarted
	go func() {
		defer wg.Done()
		results[1] = callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	}()
	time.Sleep(25 * time.Millisecond)
	close(releaseQuery)
	wg.Wait()
	require.Equal(t, int32(1), queryCalls.Load(), "concurrent polls for the same order must coalesce into 1 upstream query")
	for i, rec := range results {
		require.Equal(t, http.StatusOK, rec.Code, "poll %d: %s", i, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"status":"pending"`)
	}

	// 2. Transient upstream error caches an 8s cooldown so 4s retries do not hammer upstream.
	now = now.Add(10 * time.Second)
	upstreamMode.Store("error-502")
	errRec1 := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, int32(2), queryCalls.Load())
	require.Contains(t, errRec1.Body.String(), `"success":false`)

	now = now.Add(4 * time.Second)
	errRec2 := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, int32(2), queryCalls.Load(), "transient error cooldown should suppress repeat upstream call within 8s")
	require.Equal(t, errRec1.Code, errRec2.Code)
	require.Contains(t, errRec2.Body.String(), `"success":false`)

	// 3. Webhook settling the DB order bypasses cached error cooldown immediately.
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("trade_no = ?", tradeNo).Update("status", common.TopUpStatusSuccess).Error)
	settledRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.app", "/v1/beeftv/topup/reconcile", fmt.Sprintf(`{"trade_no":%q}`, tradeNo), user.Id, token.Id, ReconcileBeefTVTopUp)
	require.Equal(t, http.StatusOK, settledRec.Code, settledRec.Body.String())
	require.Contains(t, settledRec.Body.String(), `"status":"success"`)
	require.Contains(t, settledRec.Body.String(), `"settled":true`)
	require.Equal(t, int32(2), queryCalls.Load())
}
