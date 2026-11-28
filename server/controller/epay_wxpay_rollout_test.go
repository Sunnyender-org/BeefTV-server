package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func withControllerEpayWxpayRollout(t *testing.T, rollout operation_setting.EpayWxpayRolloutSetting) {
	t.Helper()
	previous := operation_setting.GetEpayWxpayRolloutSettingSnapshot()
	registered := config.GlobalConfig.Get(operation_setting.EpayWxpayRolloutConfigName)
	apply := func(next operation_setting.EpayWxpayRolloutSetting) {
		values, err := config.ConfigToMap(&next)
		require.NoError(t, err)
		require.NoError(t, config.UpdateConfigFromMap(registered, values))
		operation_setting.RefreshEpayWxpayRolloutSettingSnapshot()
	}
	apply(rollout)
	t.Cleanup(func() {
		apply(previous)
	})
}

func withControllerEpayPayMethods(t *testing.T, methods []map[string]string) {
	t.Helper()
	previous := operation_setting.PayMethods
	operation_setting.PayMethods = methods
	t.Cleanup(func() {
		operation_setting.PayMethods = previous
	})
}

func signedEpayNotifyURL(fields map[string]string, mutate func(map[string]string)) string {
	params := epay.GenerateParams(fields, operation_setting.EpayKey)
	if mutate != nil {
		mutate(params)
	}
	query := url.Values{}
	for key, value := range params {
		query.Set(key, value)
	}
	return "/api/user/epay/notify?" + query.Encode()
}

func performEpayNotify(requestURL string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, requestURL, nil)
	EpayNotify(ctx)
	return recorder
}

func performSubscriptionEpayNotify(requestURL string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, requestURL, nil)
	SubscriptionEpayNotify(ctx)
	return recorder
}

func performSubscriptionEpayReturn(requestURL string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, requestURL, nil)
	SubscriptionEpayReturn(ctx)
	return recorder
}

func epayCallbackFields(paymentMethod, merchantTradeNo, providerTradeNo, money string) map[string]string {
	return map[string]string{
		"pid":          operation_setting.EpayId,
		"type":         paymentMethod,
		"trade_no":     providerTradeNo,
		"out_trade_no": merchantTradeNo,
		"money":        money,
		"trade_status": epay.StatusTradeSuccess,
		"buyer":        "redacted-test-buyer",
	}
}

func TestGetTopUpInfoScopesWxpayToCanaryTopupOnly(t *testing.T) {
	setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, []map[string]string{{
		"name":  "支付宝",
		"color": "blue",
		"type":  "alipay",
	}})
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{
		TopupMode:        operation_setting.EpayWxpayRolloutModeCanary,
		SubscriptionMode: operation_setting.EpayWxpayRolloutModeOff,
		AllowlistUserIDs: []int{1, 2},
	})

	assertMethods := func(userID int, expectedTopup, expectedSubscription []string) {
		t.Helper()
		ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/topup/info", nil, userID)
		GetTopUpInfo(ctx)

		var response struct {
			Success bool `json:"success"`
			Data    struct {
				PayMethods             []map[string]string `json:"pay_methods"`
				SubscriptionPayMethods []map[string]string `json:"subscription_pay_methods"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		require.True(t, response.Success)
		require.Equal(t, expectedTopup, paymentMethodTypes(response.Data.PayMethods))
		require.Equal(t, expectedSubscription, paymentMethodTypes(response.Data.SubscriptionPayMethods))
	}

	assertMethods(1, []string{"alipay", "wxpay"}, []string{"alipay"})
	assertMethods(2, []string{"alipay", "wxpay"}, []string{"alipay"})
	assertMethods(3, []string{"alipay"}, []string{"alipay"})
}

func TestRequestEpayScopesWxpayToCanaryUsers(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, []map[string]string{{"name": "支付宝", "type": "alipay"}})
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{
		TopupMode:        operation_setting.EpayWxpayRolloutModeCanary,
		SubscriptionMode: operation_setting.EpayWxpayRolloutModeOff,
		AllowlistUserIDs: []int{1, 2},
	})
	require.NoError(t, db.Create(&model.User{
		Id:       3,
		Username: "non-canary-user",
		AffCode:  "noncanary3",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)

	allowedCtx, allowedRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{
		"amount":         10,
		"payment_method": "wxpay",
	}, 1)
	RequestEpay(allowedCtx)

	var allowedResponse struct {
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(allowedRecorder.Body.Bytes(), &allowedResponse))
	require.Equal(t, "success", allowedResponse.Message)
	require.Equal(t, "wxpay", allowedResponse.Data["type"])

	var created model.TopUp
	require.NoError(t, db.First(&created).Error)
	require.Equal(t, "wxpay", created.PaymentMethod)
	require.Equal(t, common.TopUpStatusPending, created.Status)
	returnURL, err := url.Parse(allowedResponse.Data["return_url"])
	require.NoError(t, err)
	require.Equal(t, "/console/topup", returnURL.Path)
	require.Equal(t, "true", returnURL.Query().Get("show_history"))
	require.Equal(t, "1", returnURL.Query().Get("payment_return"))
	require.Equal(t, created.TradeNo, returnURL.Query().Get("order_id"))

	deniedCtx, deniedRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{
		"amount":         10,
		"payment_method": "wxpay",
	}, 3)
	RequestEpay(deniedCtx)

	var deniedResponse struct {
		Message string `json:"message"`
		Data    string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(deniedRecorder.Body.Bytes(), &deniedResponse))
	require.Equal(t, "error", deniedResponse.Message)
	require.Equal(t, "支付方式不存在", deniedResponse.Data)

	var orderCount int64
	require.NoError(t, db.Model(&model.TopUp{}).Count(&orderCount).Error)
	require.EqualValues(t, 1, orderCount)
}

func TestEpayNotifyCompletesPendingWxpayOrderAfterEntryGateCloses(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, []map[string]string{{"name": "支付宝", "type": "alipay"}})
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{
		TopupMode:        operation_setting.EpayWxpayRolloutModeOff,
		SubscriptionMode: operation_setting.EpayWxpayRolloutModeOff,
		AllowlistUserIDs: []int{1, 2},
	})

	suffix := common.GetRandomString(8)
	merchantTradeNo := "USR1NO-WXPAY-LATE-" + suffix
	providerTradeNo := "IKUN-WXPAY-TRADE-" + suffix
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       merchantTradeNo,
		PaymentMethod: operation_setting.EpayPaymentMethodWxpay,
		CreateTime:    common.GetTimestamp(),
		Status:        common.TopUpStatusPending,
	}).Error)

	requestURL := signedEpayNotifyURL(epayCallbackFields(
		operation_setting.EpayPaymentMethodWxpay,
		merchantTradeNo,
		providerTradeNo,
		"73.00",
	), nil)

	firstRecorder := performEpayNotify(requestURL)
	require.Equal(t, "success", firstRecorder.Body.String())

	var completed model.TopUp
	require.NoError(t, db.First(&completed, "trade_no = ?", merchantTradeNo).Error)
	require.Equal(t, common.TopUpStatusSuccess, completed.Status)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	expectedQuota := int(10 * common.QuotaPerUnit)
	require.Equal(t, expectedQuota, user.Quota)

	secondRecorder := performEpayNotify(requestURL)
	require.Equal(t, "success", secondRecorder.Body.String())
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, expectedQuota, user.Quota)
}

func TestEpayNotifyRejectsMismatchedSignedOrderFields(t *testing.T) {
	tests := []struct {
		name           string
		callbackMethod string
		callbackMoney  string
	}{
		{name: "one cent too high", callbackMethod: operation_setting.EpayPaymentMethodWxpay, callbackMoney: "73.01"},
		{name: "fractional cent", callbackMethod: operation_setting.EpayPaymentMethodWxpay, callbackMoney: "73.009"},
		{name: "wrong payment method", callbackMethod: "alipay", callbackMoney: "73.00"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := setupTopupSupplyPackControllerTestDB(t)
			withControllerTopupPaymentSetting(t)
			withControllerEpayPayMethods(t, []map[string]string{{"name": "支付宝", "type": "alipay"}})

			suffix := common.GetRandomString(8)
			merchantTradeNo := "USR1NO-WXPAY-MISMATCH-" + suffix
			require.NoError(t, db.Create(&model.TopUp{
				UserId:        1,
				Amount:        10,
				Money:         73,
				TradeNo:       merchantTradeNo,
				PaymentMethod: operation_setting.EpayPaymentMethodWxpay,
				CreateTime:    common.GetTimestamp(),
				Status:        common.TopUpStatusPending,
			}).Error)

			requestURL := signedEpayNotifyURL(epayCallbackFields(
				tt.callbackMethod,
				merchantTradeNo,
				"IKUN-WXPAY-MISMATCH-"+suffix,
				tt.callbackMoney,
			), nil)
			recorder := performEpayNotify(requestURL)

			require.Equal(t, "fail", recorder.Body.String())
			var order model.TopUp
			require.NoError(t, db.First(&order, "trade_no = ?", merchantTradeNo).Error)
			require.Equal(t, common.TopUpStatusPending, order.Status)
			var user model.User
			require.NoError(t, db.First(&user, 1).Error)
			require.Zero(t, user.Quota)
		})
	}
}

func TestEpayNotifyRejectsInvalidSignature(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)

	suffix := common.GetRandomString(8)
	merchantTradeNo := "USR1NO-WXPAY-BADSIGN-" + suffix
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       merchantTradeNo,
		PaymentMethod: operation_setting.EpayPaymentMethodWxpay,
		CreateTime:    common.GetTimestamp(),
		Status:        common.TopUpStatusPending,
	}).Error)

	requestURL := signedEpayNotifyURL(epayCallbackFields(
		operation_setting.EpayPaymentMethodWxpay,
		merchantTradeNo,
		"IKUN-WXPAY-BADSIGN-"+suffix,
		"73.00",
	), func(params map[string]string) {
		params["sign"] = "invalid-signature"
	})
	recorder := performEpayNotify(requestURL)

	require.Equal(t, "fail", recorder.Body.String())
	var order model.TopUp
	require.NoError(t, db.First(&order, "trade_no = ?", merchantTradeNo).Error)
	require.Equal(t, common.TopUpStatusPending, order.Status)
}

func TestEpayNotifyConcurrentDuplicatesCreditOnce(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)

	suffix := common.GetRandomString(8)
	merchantTradeNo := "USR1NO-WXPAY-CONCURRENT-" + suffix
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       merchantTradeNo,
		PaymentMethod: operation_setting.EpayPaymentMethodWxpay,
		CreateTime:    common.GetTimestamp(),
		Status:        common.TopUpStatusPending,
	}).Error)
	requestURL := signedEpayNotifyURL(epayCallbackFields(
		operation_setting.EpayPaymentMethodWxpay,
		merchantTradeNo,
		"IKUN-WXPAY-CONCURRENT-"+suffix,
		"73.00",
	), nil)

	const duplicateCount = 2
	start := make(chan struct{})
	results := make(chan string, duplicateCount)
	var wg sync.WaitGroup
	for i := 0; i < duplicateCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- performEpayNotify(requestURL).Body.String()
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	for body := range results {
		require.Equal(t, "success", body)
	}

	var order model.TopUp
	require.NoError(t, db.First(&order, "trade_no = ?", merchantTradeNo).Error)
	require.Equal(t, common.TopUpStatusSuccess, order.Status)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, int(10*common.QuotaPerUnit), user.Quota)
}

func TestEpayAlipayCreateAndNotifyUnaffectedByWxpayCanary(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, []map[string]string{{"name": "支付宝", "type": "alipay"}})
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{
		TopupMode:        operation_setting.EpayWxpayRolloutModeCanary,
		SubscriptionMode: operation_setting.EpayWxpayRolloutModeOff,
		AllowlistUserIDs: []int{1, 2},
	})
	require.NoError(t, db.Create(&model.User{
		Id:       3,
		Username: "alipay-non-canary-user",
		AffCode:  "alipaynoncanary3",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{
		"amount":         10,
		"payment_method": "alipay",
	}, 3)
	RequestEpay(ctx)
	var response struct {
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "success", response.Message)
	require.Equal(t, "alipay", response.Data["type"])

	var order model.TopUp
	require.NoError(t, db.First(&order, "user_id = ?", 3).Error)
	requestURL := signedEpayNotifyURL(epayCallbackFields(
		"alipay",
		order.TradeNo,
		"IKUN-ALIPAY-REGRESSION-"+common.GetRandomString(8),
		strconv.FormatFloat(order.Money, 'f', 2, 64),
	), nil)
	require.Equal(t, "success", performEpayNotify(requestURL).Body.String())

	require.NoError(t, db.First(&order, "trade_no = ?", order.TradeNo).Error)
	require.Equal(t, common.TopUpStatusSuccess, order.Status)
	var user model.User
	require.NoError(t, db.First(&user, 3).Error)
	require.Equal(t, int(10*common.QuotaPerUnit), user.Quota)
}

func TestSubscriptionRequestEpayKeepsWxpayOffDuringTopupCanary(t *testing.T) {
	withControllerEpayPayMethods(t, []map[string]string{{"name": "支付宝", "type": "alipay"}})
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{
		TopupMode:        operation_setting.EpayWxpayRolloutModeCanary,
		SubscriptionMode: operation_setting.EpayWxpayRolloutModeOff,
		AllowlistUserIDs: []int{1, 2},
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/subscription/epay/pay", map[string]any{
		"plan_id":        1,
		"payment_method": "wxpay",
		"billing_cycle":  "monthly",
	}, 1)
	SubscriptionRequestEpay(ctx)

	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)
	require.Equal(t, "支付方式不存在", response.Message)
}

func TestSubscriptionRequestEpayScopesWxpayToSubscriptionCanaryUsers(t *testing.T) {
	setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, []map[string]string{{"name": "支付宝", "type": "alipay"}})
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{
		TopupMode:        operation_setting.EpayWxpayRolloutModeOn,
		SubscriptionMode: operation_setting.EpayWxpayRolloutModeCanary,
		AllowlistUserIDs: []int{1, 2},
	})

	assertSubscriptionMethods := func(userID int, expected []string) {
		t.Helper()
		ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/topup/info", nil, userID)
		GetTopUpInfo(ctx)
		var response struct {
			Success bool `json:"success"`
			Data    struct {
				SubscriptionPayMethods []map[string]string `json:"subscription_pay_methods"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		require.True(t, response.Success)
		require.Equal(t, expected, paymentMethodTypes(response.Data.SubscriptionPayMethods))
	}

	assertSubscriptionMethods(1, []string{"alipay", "wxpay"})
	assertSubscriptionMethods(3, []string{"alipay"})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/subscription/epay/pay", map[string]any{
		"plan_id":        1,
		"payment_method": "wxpay",
		"billing_cycle":  model.SubscriptionBillingCycleMonthly,
	}, 3)
	SubscriptionRequestEpay(ctx)
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)
	require.Equal(t, "支付方式不存在", response.Message)
}

func TestSubscriptionRequestEpayAllowsWxpayWhenSubscriptionIsOn(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, []map[string]string{{"name": "支付宝", "type": "alipay"}})
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{
		TopupMode:        operation_setting.EpayWxpayRolloutModeOn,
		SubscriptionMode: operation_setting.EpayWxpayRolloutModeOn,
		AllowlistUserIDs: []int{1, 2},
	})
	discountSetting := operation_setting.GetSubscriptionNewUserDiscountSetting()
	previousDiscountSetting := *discountSetting
	discountSetting.Enabled = false
	t.Cleanup(func() {
		*discountSetting = previousDiscountSetting
	})

	require.NoError(t, model.EnsureSQLiteSubscriptionTables())
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}))
	plan := &model.SubscriptionPlan{
		Id:               1,
		Title:            "微信会员回归套餐",
		PriceAmount:      29.9,
		Currency:         "CNY",
		DurationUnit:     model.SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      1000,
		QuotaResetPeriod: model.SubscriptionResetNever,
	}
	require.NoError(t, db.Create(plan).Error)
	model.InvalidateSubscriptionPlanCache(plan.Id)
	t.Cleanup(func() {
		model.InvalidateSubscriptionPlanCache(plan.Id)
	})

	infoCtx, infoRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/topup/info", nil, 1)
	GetTopUpInfo(infoCtx)
	var infoResponse struct {
		Success bool `json:"success"`
		Data    struct {
			SubscriptionPayMethods []map[string]string `json:"subscription_pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(infoRecorder.Body.Bytes(), &infoResponse))
	require.True(t, infoResponse.Success)
	require.Equal(t, []string{"alipay", "wxpay"}, paymentMethodTypes(infoResponse.Data.SubscriptionPayMethods))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/subscription/epay/pay", map[string]any{
		"plan_id":        plan.Id,
		"payment_method": "wxpay",
		"billing_cycle":  model.SubscriptionBillingCycleMonthly,
	}, 1)
	SubscriptionRequestEpay(ctx)

	var response struct {
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
		URL     string            `json:"url"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "success", response.Message)
	require.Equal(t, "wxpay", response.Data["type"])
	require.Equal(t, "29.90", response.Data["money"])
	require.NotEmpty(t, response.URL)

	var order model.SubscriptionOrder
	require.NoError(t, db.First(&order).Error)
	require.Equal(t, 1, order.UserId)
	require.Equal(t, plan.Id, order.PlanId)
	require.True(t, strings.HasPrefix(order.TradeNo, "SUBUSR1NO"))
	require.Equal(t, "wxpay", order.PaymentMethod)
	require.InDelta(t, 29.9, order.Money, 0.000001)
	require.Equal(t, common.TopUpStatusPending, order.Status)
	require.Equal(t, model.SubscriptionBillingCycleMonthly, order.BillingCycle)
	require.Equal(t, 1, order.DurationMultiplier)
	require.Equal(t, "/api/subscription/epay/notify", mustURLPath(t, response.Data["notify_url"]))
	require.Equal(t, "/api/subscription/epay/return", mustURLPath(t, response.Data["return_url"]))
}

func TestSubscriptionEpayNotifyCompletesPendingWxpayOrderAfterEntryGateCloses(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, []map[string]string{{"name": "支付宝", "type": "alipay"}})
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{
		TopupMode:        operation_setting.EpayWxpayRolloutModeOn,
		SubscriptionMode: operation_setting.EpayWxpayRolloutModeOff,
		AllowlistUserIDs: []int{1, 2},
	})

	require.NoError(t, model.EnsureSQLiteSubscriptionTables())
	require.NoError(t, db.AutoMigrate(
		&model.UserSubscription{},
		&model.SubscriptionRenewalCycle{},
		&model.Log{},
		&model.AnalyticsEvent{},
		&model.AnalyticsUserAttribution{},
	))
	previousActivatedHook := model.SubscriptionActivatedHook
	model.SubscriptionActivatedHook = nil
	t.Cleanup(func() {
		model.SubscriptionActivatedHook = previousActivatedHook
	})

	plan := &model.SubscriptionPlan{
		Id:               1,
		Title:            "微信会员回调回归套餐",
		PriceAmount:      29.9,
		Currency:         "CNY",
		DurationUnit:     model.SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      1000,
		QuotaResetPeriod: model.SubscriptionResetNever,
	}
	require.NoError(t, db.Create(plan).Error)
	model.InvalidateSubscriptionPlanCache(plan.Id)
	t.Cleanup(func() {
		model.InvalidateSubscriptionPlanCache(plan.Id)
	})

	suffix := common.GetRandomString(8)
	merchantTradeNo := "SUBUSR1NO-WXPAY-LATE-" + suffix
	providerTradeNo := "IKUN-SUB-WXPAY-TRADE-" + suffix
	require.NoError(t, db.Create(&model.SubscriptionOrder{
		UserId:             1,
		PlanId:             plan.Id,
		Money:              29.9,
		TradeNo:            merchantTradeNo,
		PaymentMethod:      operation_setting.EpayPaymentMethodWxpay,
		CreateTime:         common.GetTimestamp(),
		Status:             common.TopUpStatusPending,
		AppliedDiscount:    1,
		BillingCycle:       model.SubscriptionBillingCycleMonthly,
		DurationMultiplier: 1,
	}).Error)

	requestURL := signedEpayNotifyURL(epayCallbackFields(
		operation_setting.EpayPaymentMethodWxpay,
		merchantTradeNo,
		providerTradeNo,
		"29.90",
	), nil)
	require.Equal(t, "success", performSubscriptionEpayNotify(requestURL).Body.String())

	var completed model.SubscriptionOrder
	require.NoError(t, db.First(&completed, "trade_no = ?", merchantTradeNo).Error)
	require.Equal(t, common.TopUpStatusSuccess, completed.Status)
	require.NotZero(t, completed.CompleteTime)

	var subscriptionCount int64
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("order_trade_no = ?", merchantTradeNo).Count(&subscriptionCount).Error)
	require.EqualValues(t, 1, subscriptionCount)
	var mirroredTopupCount int64
	require.NoError(t, db.Model(&model.TopUp{}).Where("trade_no = ? AND status = ?", merchantTradeNo, common.TopUpStatusSuccess).Count(&mirroredTopupCount).Error)
	require.EqualValues(t, 1, mirroredTopupCount)

	require.Equal(t, "success", performSubscriptionEpayNotify(requestURL).Body.String())
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("order_trade_no = ?", merchantTradeNo).Count(&subscriptionCount).Error)
	require.EqualValues(t, 1, subscriptionCount)
	require.NoError(t, db.Model(&model.TopUp{}).Where("trade_no = ?", merchantTradeNo).Count(&mirroredTopupCount).Error)
	require.EqualValues(t, 1, mirroredTopupCount)
}

func TestSubscriptionEpayNotifyRejectsMismatchedSignedOrderFields(t *testing.T) {
	tests := []struct {
		name           string
		callbackMethod string
		callbackMoney  string
	}{
		{name: "one cent too high", callbackMethod: operation_setting.EpayPaymentMethodWxpay, callbackMoney: "29.91"},
		{name: "wrong payment method", callbackMethod: "alipay", callbackMoney: "29.90"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := setupTopupSupplyPackControllerTestDB(t)
			withControllerTopupPaymentSetting(t)

			suffix := common.GetRandomString(8)
			merchantTradeNo := "SUBUSR1NO-WXPAY-MISMATCH-" + suffix
			require.NoError(t, db.Create(&model.SubscriptionOrder{
				UserId:             1,
				PlanId:             1,
				Money:              29.9,
				TradeNo:            merchantTradeNo,
				PaymentMethod:      operation_setting.EpayPaymentMethodWxpay,
				CreateTime:         common.GetTimestamp(),
				Status:             common.TopUpStatusPending,
				AppliedDiscount:    1,
				BillingCycle:       model.SubscriptionBillingCycleMonthly,
				DurationMultiplier: 1,
			}).Error)

			requestURL := signedEpayNotifyURL(epayCallbackFields(
				tt.callbackMethod,
				merchantTradeNo,
				"IKUN-SUB-WXPAY-MISMATCH-"+suffix,
				tt.callbackMoney,
			), nil)
			require.Equal(t, "fail", performSubscriptionEpayNotify(requestURL).Body.String())

			var order model.SubscriptionOrder
			require.NoError(t, db.First(&order, "trade_no = ?", merchantTradeNo).Error)
			require.Equal(t, common.TopUpStatusPending, order.Status)
		})
	}
}

func TestSubscriptionEpayReturnRedirectsToMembershipWithPaymentFeedback(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)

	previousServerAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.example"
	t.Cleanup(func() {
		system_setting.ServerAddress = previousServerAddress
	})

	successTradeNo := "SUBUSR1NO-WXPAY-RETURN-SUCCESS-" + common.GetRandomString(8)
	require.NoError(t, db.Create(&model.SubscriptionOrder{
		UserId:             1,
		PlanId:             1,
		Money:              29.9,
		TradeNo:            successTradeNo,
		PaymentMethod:      operation_setting.EpayPaymentMethodWxpay,
		CreateTime:         common.GetTimestamp(),
		CompleteTime:       common.GetTimestamp(),
		Status:             common.TopUpStatusSuccess,
		AppliedDiscount:    1,
		BillingCycle:       model.SubscriptionBillingCycleMonthly,
		DurationMultiplier: 1,
	}).Error)

	successReturnURL := strings.Replace(
		signedEpayNotifyURL(epayCallbackFields(
			operation_setting.EpayPaymentMethodWxpay,
			successTradeNo,
			"IKUN-SUB-WXPAY-RETURN-"+common.GetRandomString(8),
			"29.90",
		), nil),
		"/api/user/epay/notify?",
		"/api/subscription/epay/return?",
		1,
	)
	successRecorder := performSubscriptionEpayReturn(successReturnURL)
	require.Equal(t, http.StatusFound, successRecorder.Code)
	successLocation, err := url.Parse(successRecorder.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "https://beefapi.example/console/membership", successLocation.Scheme+"://"+successLocation.Host+successLocation.Path)
	require.Equal(t, subscriptionPaymentReturnStatusSuccess, successLocation.Query().Get("pay"))
	require.Equal(t, successTradeNo, successLocation.Query().Get("order_id"))

	pendingTradeNo := "SUBUSR1NO-WXPAY-RETURN-PENDING-" + common.GetRandomString(8)
	require.NoError(t, db.Create(&model.SubscriptionOrder{
		UserId:             1,
		PlanId:             1,
		Money:              29.9,
		TradeNo:            pendingTradeNo,
		PaymentMethod:      operation_setting.EpayPaymentMethodWxpay,
		CreateTime:         common.GetTimestamp(),
		Status:             common.TopUpStatusPending,
		AppliedDiscount:    1,
		BillingCycle:       model.SubscriptionBillingCycleMonthly,
		DurationMultiplier: 1,
	}).Error)

	pendingReturnURL := strings.Replace(
		signedEpayNotifyURL(epayCallbackFields(
			operation_setting.EpayPaymentMethodWxpay,
			pendingTradeNo,
			"IKUN-SUB-WXPAY-RETURN-"+common.GetRandomString(8),
			"29.90",
		), nil),
		"/api/user/epay/notify?",
		"/api/subscription/epay/return?",
		1,
	)
	pendingRecorder := performSubscriptionEpayReturn(pendingReturnURL)
	require.Equal(t, http.StatusFound, pendingRecorder.Code)
	pendingLocation, err := url.Parse(pendingRecorder.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "/console/membership", pendingLocation.Path)
	require.Equal(t, subscriptionPaymentReturnStatusPending, pendingLocation.Query().Get("pay"))
	require.Equal(t, pendingTradeNo, pendingLocation.Query().Get("order_id"))

	failRecorder := performSubscriptionEpayReturn("/api/subscription/epay/return?trade_status=TRADE_SUCCESS")
	require.Equal(t, http.StatusFound, failRecorder.Code)
	require.Equal(t, "https://beefapi.example/console/membership?pay=fail", failRecorder.Header().Get("Location"))
}

func TestSubscriptionEpayReturnRejectsBadSignatureAndKeepsUnknownOrderPending(t *testing.T) {
	setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)

	previousServerAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.example"
	t.Cleanup(func() {
		system_setting.ServerAddress = previousServerAddress
	})

	tradeNo := "SUBUSR1NO-WXPAY-RETURN-MISSING-" + common.GetRandomString(8)
	fields := epayCallbackFields(
		operation_setting.EpayPaymentMethodWxpay,
		tradeNo,
		"IKUN-SUB-WXPAY-RETURN-"+common.GetRandomString(8),
		"29.90",
	)
	validReturnURL := strings.Replace(
		signedEpayNotifyURL(fields, nil),
		"/api/user/epay/notify?",
		"/api/subscription/epay/return?",
		1,
	)
	pendingRecorder := performSubscriptionEpayReturn(validReturnURL)
	pendingLocation, err := url.Parse(pendingRecorder.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, subscriptionPaymentReturnStatusPending, pendingLocation.Query().Get("pay"))
	require.Equal(t, tradeNo, pendingLocation.Query().Get("order_id"))

	invalidReturnURL := strings.Replace(
		signedEpayNotifyURL(fields, func(params map[string]string) {
			params["money"] = "30.90"
		}),
		"/api/user/epay/notify?",
		"/api/subscription/epay/return?",
		1,
	)
	failRecorder := performSubscriptionEpayReturn(invalidReturnURL)
	failLocation, err := url.Parse(failRecorder.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, subscriptionPaymentReturnStatusFail, failLocation.Query().Get("pay"))
	require.Empty(t, failLocation.Query().Get("order_id"))
}

func TestGetSubscriptionPaymentOrderStatusRequiresOrderOwnership(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	tradeNo := "SUBUSR1NO-WXPAY-STATUS-" + common.GetRandomString(8)
	completeTime := common.GetTimestamp()
	require.NoError(t, db.Create(&model.SubscriptionOrder{
		UserId:             1,
		PlanId:             1,
		Money:              29.9,
		TradeNo:            tradeNo,
		PaymentMethod:      operation_setting.EpayPaymentMethodWxpay,
		CreateTime:         completeTime - 1,
		CompleteTime:       completeTime,
		Status:             common.TopUpStatusSuccess,
		AppliedDiscount:    1,
		BillingCycle:       model.SubscriptionBillingCycleMonthly,
		DurationMultiplier: 1,
	}).Error)

	ownerCtx, ownerRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/subscription/order/"+tradeNo+"/status", nil, 1)
	ownerCtx.Params = gin.Params{{Key: "trade_no", Value: tradeNo}}
	GetSubscriptionPaymentOrderStatus(ownerCtx)

	var ownerResponse struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo      string `json:"trade_no"`
			Status       string `json:"status"`
			CompleteTime int64  `json:"complete_time"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(ownerRecorder.Body.Bytes(), &ownerResponse))
	require.True(t, ownerResponse.Success)
	require.Equal(t, tradeNo, ownerResponse.Data.TradeNo)
	require.Equal(t, common.TopUpStatusSuccess, ownerResponse.Data.Status)
	require.Equal(t, completeTime, ownerResponse.Data.CompleteTime)
	require.NotContains(t, ownerRecorder.Body.String(), "provider_payload")

	otherCtx, otherRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/subscription/order/"+tradeNo+"/status", nil, 2)
	otherCtx.Params = gin.Params{{Key: "trade_no", Value: tradeNo}}
	GetSubscriptionPaymentOrderStatus(otherCtx)

	var otherResponse struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(otherRecorder.Body.Bytes(), &otherResponse))
	require.False(t, otherResponse.Success)
	require.Equal(t, "订单不存在", otherResponse.Message)
	require.NotContains(t, otherRecorder.Body.String(), tradeNo)
}

func mustURLPath(t *testing.T, rawURL string) string {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	require.NoError(t, err)
	return parsed.Path
}

func paymentMethodTypes(methods []map[string]string) []string {
	result := make([]string, 0, len(methods))
	for _, method := range methods {
		result = append(result, method["type"])
	}
	return result
}

func TestEnterpriseWxpayOrderAndLateCallbackStayInEnterpriseWallet(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, []map[string]string{{"name": "支付宝", "type": "alipay"}})
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{TopupMode: "on", SubscriptionMode: "off"})
	ctx, rec := newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{"amount": 10, "payment_method": "wxpay"}, 1)
	ctx.Request.Host = "enterprise.beefapi.com"
	RequestEpay(ctx)
	var response struct {
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
	require.Equal(t, "success", response.Message)
	require.Equal(t, "wxpay", response.Data["type"])
	require.True(t, strings.HasPrefix(response.Data["return_url"], "https://enterprise.beefapi.com/console/topup"))
	var order model.TopUp
	require.NoError(t, db.First(&order).Error)
	require.Equal(t, model.TopUpProductTypeEnterpriseCredit, order.ProductType)
	domestic, _ := model.GetUserQuotaForMarket(1, model.WalletMarketDomestic, true)
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{TopupMode: "off", SubscriptionMode: "off"})
	callback := signedEpayNotifyURL(epayCallbackFields("wxpay", order.TradeNo, "ENTERPRISE-WXPAY-TEST", response.Data["money"]), nil)
	for i := 0; i < 2; i++ {
		require.Equal(t, "success", performEpayNotify(callback).Body.String())
	}
	quota, err := model.GetUserQuotaForMarket(1, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, int(10*common.QuotaPerUnit), quota)
	after, err := model.GetUserQuotaForMarket(1, model.WalletMarketDomestic, true)
	require.NoError(t, err)
	require.Equal(t, domestic, after)
	global, err := model.GetUserQuotaForMarket(1, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, global)
}
