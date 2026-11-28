package controller

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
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
