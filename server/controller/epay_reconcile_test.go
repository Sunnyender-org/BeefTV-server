package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestQueryEpayOrderDoesNotExposeMerchantKeyOnTransportFailure(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	provider.Close()
	withEpayReconcileSettings(t, provider.URL)

	_, err := queryEpayOrder(context.Background(), "USR1NO-TRANSPORT-FAILURE")
	require.Error(t, err)
	require.NotContains(t, strings.ToLower(err.Error()), "key=")
	require.NotContains(t, err.Error(), "test-secret")
}

func TestQueryEpayOrderAcceptsMixedStringAndNumberFields(t *testing.T) {
	tradeNo := "USR1NO-MIXED-QUERY-FIELDS"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		payload, err := common.Marshal(map[string]any{
			"code":         "1",
			"pid":          10001,
			"trade_no":     987654321,
			"out_trade_no": tradeNo,
			"type":         "alipay",
			"money":        73.0,
			"status":       "1",
		})
		require.NoError(t, err)
		_, _ = w.Write(payload)
	}))
	defer provider.Close()
	withEpayReconcileSettings(t, provider.URL)
	operation_setting.EpayId = "10001"

	result, err := queryEpayOrder(context.Background(), tradeNo)
	require.NoError(t, err)
	require.Equal(t, 1, result.Code)
	require.Equal(t, "10001", result.PartnerID)
	require.Equal(t, "987654321", result.TradeNo)
	require.Equal(t, tradeNo, result.ServiceTrade)
	require.Equal(t, "alipay", result.Type)
	require.Equal(t, "73", result.Money)
	require.Equal(t, 1, result.Status)
}

func TestReconcileEpayTopUpConfirmsPaidOrderExactlyOnce(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)

	tradeNo := "USR1NO-RECONCILE-PAID"
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       tradeNo,
		PaymentMethod: operation_setting.EpayPaymentMethodWxpay,
		CreateTime:    common.GetTimestamp() - 120,
		Status:        common.TopUpStatusPending,
	}).Error)

	var queryCount atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queryCount.Add(1)
		require.Equal(t, "/api.php", r.URL.Path)
		require.Equal(t, "order", r.URL.Query().Get("act"))
		require.Equal(t, "test-merchant", r.URL.Query().Get("pid"))
		require.Equal(t, "test-secret", r.URL.Query().Get("key"))
		require.Equal(t, tradeNo, r.URL.Query().Get("out_trade_no"))

		payload, err := common.Marshal(map[string]any{
			"code":         1,
			"pid":          "test-merchant",
			"trade_no":     "IKUN-RECONCILE-PAID",
			"out_trade_no": tradeNo,
			"type":         operation_setting.EpayPaymentMethodWxpay,
			"money":        "73.00",
			"status":       1,
		})
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	defer provider.Close()

	previousPayAddress := operation_setting.PayAddress
	previousEpayID := operation_setting.EpayId
	previousEpayKey := operation_setting.EpayKey
	operation_setting.PayAddress = provider.URL
	operation_setting.EpayId = "test-merchant"
	operation_setting.EpayKey = "test-secret"
	t.Cleanup(func() {
		operation_setting.PayAddress = previousPayAddress
		operation_setting.EpayId = previousEpayID
		operation_setting.EpayKey = previousEpayKey
	})

	assertReconcile := func() {
		t.Helper()
		ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/topup/reconcile", map[string]any{
			"trade_no": tradeNo,
		}, 1)
		ReconcileEpayTopUp(ctx)

		var response struct {
			Success bool `json:"success"`
			Data    struct {
				Status string `json:"status"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		require.True(t, response.Success)
		require.Equal(t, common.TopUpStatusSuccess, response.Data.Status)
	}

	assertReconcile()
	assertReconcile()

	var order model.TopUp
	require.NoError(t, db.First(&order, "trade_no = ?", tradeNo).Error)
	require.Equal(t, common.TopUpStatusSuccess, order.Status)

	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, int(10*common.QuotaPerUnit), user.Quota)
	require.EqualValues(t, 1, queryCount.Load())
}

func TestReconcileEpayTopUpKeepsUnpaidOrderPending(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	tradeNo := "USR1NO-RECONCILE-PENDING"
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       tradeNo,
		PaymentMethod: "alipay",
		CreateTime:    common.GetTimestamp() - 120,
		Status:        common.TopUpStatusPending,
	}).Error)

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		payload, err := common.Marshal(map[string]any{
			"code":         1,
			"pid":          "test-merchant",
			"out_trade_no": tradeNo,
			"type":         "alipay",
			"money":        "73.00",
			"status":       0,
		})
		require.NoError(t, err)
		_, _ = w.Write(payload)
	}))
	defer provider.Close()
	withEpayReconcileSettings(t, provider.URL)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/topup/reconcile", map[string]any{
		"trade_no": tradeNo,
	}, 1)
	ReconcileEpayTopUp(ctx)

	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Equal(t, common.TopUpStatusPending, response.Data.Status)

	var order model.TopUp
	require.NoError(t, db.First(&order, "trade_no = ?", tradeNo).Error)
	require.Equal(t, common.TopUpStatusPending, order.Status)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Zero(t, user.Quota)
}

func TestReconcileEpayTopUpRejectsProviderMismatch(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	tradeNo := "USR1NO-RECONCILE-MISMATCH"
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       tradeNo,
		PaymentMethod: "alipay",
		CreateTime:    common.GetTimestamp() - 120,
		Status:        common.TopUpStatusPending,
	}).Error)

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		payload, err := common.Marshal(map[string]any{
			"code":         1,
			"pid":          "test-merchant",
			"trade_no":     "IKUN-RECONCILE-MISMATCH",
			"out_trade_no": tradeNo,
			"type":         "alipay",
			"money":        "72.99",
			"status":       1,
		})
		require.NoError(t, err)
		_, _ = w.Write(payload)
	}))
	defer provider.Close()
	withEpayReconcileSettings(t, provider.URL)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/topup/reconcile", map[string]any{
		"trade_no": tradeNo,
	}, 1)
	ReconcileEpayTopUp(ctx)

	var response struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)

	var order model.TopUp
	require.NoError(t, db.First(&order, "trade_no = ?", tradeNo).Error)
	require.Equal(t, common.TopUpStatusPending, order.Status)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Zero(t, user.Quota)
}

func TestReconcileEpayTopUpDoesNotExposeAnotherUsersOrder(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       2,
		Username: "other-user",
		AffCode:  "other-user-aff",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	tradeNo := "USR1NO-RECONCILE-OWNER"
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       tradeNo,
		PaymentMethod: "alipay",
		CreateTime:    common.GetTimestamp() - 120,
		Status:        common.TopUpStatusPending,
	}).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/topup/reconcile", map[string]any{
		"trade_no": tradeNo,
	}, 2)
	ReconcileEpayTopUp(ctx)

	var response struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)

	var order model.TopUp
	require.NoError(t, db.First(&order, "trade_no = ?", tradeNo).Error)
	require.Equal(t, common.TopUpStatusPending, order.Status)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Zero(t, user.Quota)
}

func withEpayReconcileSettings(t *testing.T, payAddress string) {
	t.Helper()
	previousPayAddress := operation_setting.PayAddress
	previousEpayID := operation_setting.EpayId
	previousEpayKey := operation_setting.EpayKey
	operation_setting.PayAddress = payAddress
	operation_setting.EpayId = "test-merchant"
	operation_setting.EpayKey = "test-secret"
	t.Cleanup(func() {
		operation_setting.PayAddress = previousPayAddress
		operation_setting.EpayId = previousEpayID
		operation_setting.EpayKey = previousEpayKey
	})
}

func TestRunEpayReconciliationOnceCompletesMissedCallback(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	now := time.Unix(common.GetTimestamp(), 0)
	tradeNo := "USR1NO-RECONCILE-WORKER"
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       tradeNo,
		PaymentMethod: "alipay",
		CreateTime:    now.Add(-2 * time.Minute).Unix(),
		Status:        common.TopUpStatusPending,
	}).Error)

	var queryCount atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		queryCount.Add(1)
		payload, err := common.Marshal(map[string]any{
			"code":         1,
			"pid":          "test-merchant",
			"trade_no":     "IKUN-RECONCILE-WORKER",
			"out_trade_no": tradeNo,
			"type":         "alipay",
			"money":        "73.00",
			"status":       1,
		})
		require.NoError(t, err)
		_, _ = w.Write(payload)
	}))
	defer provider.Close()
	withEpayReconcileSettings(t, provider.URL)

	summary := RunEpayReconciliationOnce(context.Background(), now)
	require.Equal(t, 1, summary.TopUpsCompleted)
	require.Zero(t, summary.Errors)

	var order model.TopUp
	require.NoError(t, db.First(&order, "trade_no = ?", tradeNo).Error)
	require.Equal(t, common.TopUpStatusSuccess, order.Status)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, int(10*common.QuotaPerUnit), user.Quota)
	require.EqualValues(t, 1, queryCount.Load())
}

func TestRunEpayReconciliationOnceDoesNotStarveOldestOrderBehindBatchLimit(t *testing.T) {
	resetEpayReconcileRuntimeForTest(t)
	db := setupTopupSupplyPackControllerTestDB(t)
	now := time.Unix(common.GetTimestamp(), 0)
	targetTradeNo := "USR1NO-RECONCILE-OLDEST-PAID"
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       targetTradeNo,
		PaymentMethod: "alipay",
		CreateTime:    now.Add(-3 * time.Minute).Unix(),
		Status:        common.TopUpStatusPending,
	}).Error)
	for index := 0; index < epayReconcileBatchSize; index++ {
		require.NoError(t, db.Create(&model.TopUp{
			UserId:        1,
			Amount:        10,
			Money:         73,
			TradeNo:       fmt.Sprintf("USR1NO-RECONCILE-NEWER-%02d", index),
			PaymentMethod: "alipay",
			CreateTime:    now.Add(-2 * time.Minute).Unix(),
			Status:        common.TopUpStatusPending,
		}).Error)
	}

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tradeNo := r.URL.Query().Get("out_trade_no")
		status := 0
		providerTradeNo := ""
		if tradeNo == targetTradeNo {
			status = 1
			providerTradeNo = "IKUN-RECONCILE-OLDEST-PAID"
		}
		payload, err := common.Marshal(map[string]any{
			"code":         1,
			"pid":          "test-merchant",
			"trade_no":     providerTradeNo,
			"out_trade_no": tradeNo,
			"type":         "alipay",
			"money":        "73.00",
			"status":       status,
		})
		require.NoError(t, err)
		_, _ = w.Write(payload)
	}))
	defer provider.Close()
	withEpayReconcileSettings(t, provider.URL)

	summary := RunEpayReconciliationOnce(context.Background(), now)
	require.Equal(t, 1, summary.TopUpsCompleted)

	var target model.TopUp
	require.NoError(t, db.First(&target, "trade_no = ?", targetTradeNo).Error)
	require.Equal(t, common.TopUpStatusSuccess, target.Status)
}

func TestEpayNotifyUserReconcileAndWorkerCreditConcurrentOrderOnce(t *testing.T) {
	resetEpayReconcileRuntimeForTest(t)
	db := setupTopupSupplyPackControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AnalyticsEvent{},
		&model.AnalyticsUserAttribution{},
	))
	now := time.Unix(common.GetTimestamp(), 0)
	tradeNo := "USR1NO-RECONCILE-THREE-WAY"
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         73,
		TradeNo:       tradeNo,
		PaymentMethod: "alipay",
		CreateTime:    now.Add(-2 * time.Minute).Unix(),
		Status:        common.TopUpStatusPending,
	}).Error)

	queriesReady := make(chan struct{})
	releaseQueries := make(chan struct{})
	var readyOnce sync.Once
	var queryCount atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if queryCount.Add(1) == 2 {
			readyOnce.Do(func() { close(queriesReady) })
		}
		<-releaseQueries
		payload, err := common.Marshal(map[string]any{
			"code":         1,
			"pid":          "test-merchant",
			"trade_no":     "IKUN-RECONCILE-THREE-WAY",
			"out_trade_no": tradeNo,
			"type":         "alipay",
			"money":        "73.00",
			"status":       1,
		})
		require.NoError(t, err)
		_, _ = w.Write(payload)
	}))
	defer provider.Close()
	withEpayReconcileSettings(t, provider.URL)

	userResult := make(chan *httptest.ResponseRecorder, 1)
	workerResult := make(chan EpayReconciliationSummary, 1)
	go func() {
		ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/topup/reconcile", map[string]any{
			"trade_no": tradeNo,
		}, 1)
		ReconcileEpayTopUp(ctx)
		userResult <- recorder
	}()
	go func() {
		workerResult <- RunEpayReconciliationOnce(context.Background(), now)
	}()

	select {
	case <-queriesReady:
	case <-time.After(3 * time.Second):
		close(releaseQueries)
		t.Fatal("user and worker reconciliation did not reach the provider")
	}

	notifyDone := make(chan *httptest.ResponseRecorder, 1)
	requestURL := signedEpayNotifyURL(epayCallbackFields(
		"alipay",
		tradeNo,
		"IKUN-RECONCILE-THREE-WAY",
		"73.00",
	), nil)
	go func() {
		notifyDone <- performEpayNotify(requestURL)
	}()

	var notifyRecorder *httptest.ResponseRecorder
	select {
	case notifyRecorder = <-notifyDone:
	case <-time.After(3 * time.Second):
		close(releaseQueries)
		t.Fatal("notify path did not complete")
	}
	require.Equal(t, "success", notifyRecorder.Body.String())
	close(releaseQueries)

	select {
	case recorder := <-userResult:
		var response struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		require.True(t, response.Success)
	case <-time.After(3 * time.Second):
		t.Fatal("user reconciliation did not complete")
	}
	select {
	case summary := <-workerResult:
		require.Zero(t, summary.Errors)
	case <-time.After(3 * time.Second):
		t.Fatal("worker reconciliation did not complete")
	}

	var order model.TopUp
	require.NoError(t, db.First(&order, "trade_no = ?", tradeNo).Error)
	require.Equal(t, common.TopUpStatusSuccess, order.Status)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, int(10*common.QuotaPerUnit), user.Quota)
	var analyticsEvents int64
	require.NoError(t, db.Model(&model.AnalyticsEvent{}).
		Where("event_id = ?", "topup:"+tradeNo).
		Count(&analyticsEvents).Error)
	require.EqualValues(t, 1, analyticsEvents)
	require.EqualValues(t, 2, queryCount.Load())
}

func resetEpayReconcileRuntimeForTest(t *testing.T) {
	t.Helper()
	epayTopUpScanCursor.Store(0)
	epaySubscriptionScanCursor.Store(0)
	epayReconcileLastQueryTimestamp.Range(func(key, _ any) bool {
		epayReconcileLastQueryTimestamp.Delete(key)
		return true
	})
	t.Cleanup(func() {
		epayTopUpScanCursor.Store(0)
		epaySubscriptionScanCursor.Store(0)
		epayReconcileLastQueryTimestamp.Range(func(key, _ any) bool {
			epayReconcileLastQueryTimestamp.Delete(key)
			return true
		})
	})
}

func TestRunEpayReconciliationOnceCompletesPendingSubscription(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionRenewalCycle{},
		&model.SubscriptionRenewalAction{},
	))

	plan := model.SubscriptionPlan{
		Title:              "自动查单月卡",
		PriceAmount:        20,
		Currency:           "CNY",
		DurationUnit:       "month",
		DurationValue:      1,
		Enabled:            true,
		TotalAmount:        int64(100 * common.QuotaPerUnit),
		QuotaResetPeriod:   "month",
		RenewalDiscount:    1,
		QuarterlyDiscount:  0.9,
		MaxTotalPurchases:  10,
		CurrentSalesCount:  1,
		MaxPurchasePerUser: 1,
	}
	require.NoError(t, db.Create(&plan).Error)

	now := time.Unix(common.GetTimestamp(), 0)
	tradeNo := "SUBUSR1NO-RECONCILE-WORKER"
	require.NoError(t, db.Create(&model.SubscriptionOrder{
		UserId:             1,
		PlanId:             plan.Id,
		Money:              20,
		TradeNo:            tradeNo,
		PaymentMethod:      "alipay",
		CreateTime:         now.Add(-2 * time.Minute).Unix(),
		Status:             common.TopUpStatusPending,
		AppliedDiscount:    1,
		BillingCycle:       model.SubscriptionBillingCycleMonthly,
		DurationMultiplier: 1,
	}).Error)

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		payload, err := common.Marshal(map[string]any{
			"code":         1,
			"pid":          "test-merchant",
			"trade_no":     "IKUN-SUB-RECONCILE-WORKER",
			"out_trade_no": tradeNo,
			"type":         "alipay",
			"money":        "20.00",
			"status":       1,
		})
		require.NoError(t, err)
		_, _ = w.Write(payload)
	}))
	defer provider.Close()
	withEpayReconcileSettings(t, provider.URL)

	summary := RunEpayReconciliationOnce(context.Background(), now)
	require.Equal(t, 1, summary.SubscriptionsCompleted)
	require.Zero(t, summary.Errors)

	var order model.SubscriptionOrder
	require.NoError(t, db.First(&order, "trade_no = ?", tradeNo).Error)
	require.Equal(t, common.TopUpStatusSuccess, order.Status)
	var subscription model.UserSubscription
	require.NoError(t, db.First(&subscription, "order_trade_no = ?", tradeNo).Error)
	require.Equal(t, "active", subscription.Status)
}

func TestEnterpriseEpayCompletionAwardsAffiliateInsideTransaction(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.AffiliateWallet{}, &model.AffiliateOrderFreeze{}, &model.AffiliateAward{}, &model.AffiliateLedger{}))
	prevUnit := common.QuotaPerUnit
	prevRate := common.QuotaForInviterRateEnterprise
	common.QuotaPerUnit = 500_000
	common.QuotaForInviterRateEnterprise = 0.10
	t.Cleanup(func() {
		common.QuotaPerUnit = prevUnit
		common.QuotaForInviterRateEnterprise = prevRate
	})
	inviter := &model.User{Username: "epay-inviter", AffCode: "EINV", Status: common.UserStatusEnabled}
	invitee := &model.User{Username: "epay-invitee", AffCode: "EINE", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(inviter).Error)
	invitee.InviterId = inviter.Id
	require.NoError(t, db.Create(invitee).Error)
	order := &model.TopUp{
		UserId: invitee.Id, Amount: 20, Money: 20, TradeNo: "ENT-AFF-AWARD",
		PaymentMethod: "alipay", Status: common.TopUpStatusPending,
		ProductType: model.TopUpProductTypeEnterpriseCredit, CreateTime: common.GetTimestamp(),
	}
	require.NoError(t, order.Insert())

	var calls int
	model.AffiliateAwardWriteHook = func() error {
		calls++
		if calls == 1 {
			return fmt.Errorf("injected epay award failure")
		}
		return nil
	}
	t.Cleanup(func() { model.AffiliateAwardWriteHook = nil })

	_, won, err := completeEpayTopUp(order.TradeNo, "alipay", "20.00", invitee.Id)
	require.Error(t, err)
	require.False(t, won)
	var pending model.TopUp
	require.NoError(t, db.First(&pending, order.Id).Error)
	require.Equal(t, common.TopUpStatusPending, pending.Status)

	_, won, err = completeEpayTopUp(order.TradeNo, "alipay", "20.00", invitee.Id)
	require.NoError(t, err)
	require.True(t, won)
	balance, err := model.GetAffiliateBalance(inviter.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, balance.AffQuota)
	quota, err := model.GetUserQuotaForMarket(invitee.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, int(20*common.QuotaPerUnit), quota)
}

func TestEnterpriseEpayCompletionCreditsOnlyEnterpriseAndIsIdempotent(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))
	const trade = "ENTERPRISE-EPAY-TEST"
	require.NoError(t, db.Create(&model.TopUp{UserId: 1, Amount: 10, Money: 10, TradeNo: trade, PaymentMethod: "alipay", Status: common.TopUpStatusPending, ProductType: model.TopUpProductTypeEnterpriseCredit}).Error)
	before, err := model.GetUserQuotaForMarket(1, model.WalletMarketDomestic, true)
	require.NoError(t, err)
	_, won, err := completeEpayTopUp(trade, "alipay", "9.00", 1)
	require.Error(t, err)
	require.False(t, won)
	_, won, err = completeEpayTopUp(trade, "alipay", "10.00", 1)
	require.NoError(t, err)
	require.True(t, won)
	_, won, err = completeEpayTopUp(trade, "alipay", "10.00", 1)
	require.NoError(t, err)
	require.False(t, won)
	quota, err := model.GetUserQuotaForMarket(1, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, int(10*common.QuotaPerUnit), quota)
	domestic, err := model.GetUserQuotaForMarket(1, model.WalletMarketDomestic, true)
	require.NoError(t, err)
	require.Equal(t, before, domestic)
	global, err := model.GetUserQuotaForMarket(1, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, global)
}

func TestEnterprisePaymentIgnoresDomesticAmountDiscount(t *testing.T) {
	oldDiscount, oldPrice := operation_setting.GetPaymentSetting().AmountDiscount, operation_setting.Price
	t.Cleanup(func() {
		operation_setting.GetPaymentSetting().AmountDiscount = oldDiscount
		operation_setting.Price = oldPrice
	})
	operation_setting.GetPaymentSetting().AmountDiscount = map[int]float64{50: 0.8}
	operation_setting.Price = 1
	require.Equal(t, 50.0, enterprisePayMoney(50))
}

func TestEpayCompletionDispatchesReceiptOnceForOrderMarket(t *testing.T) {
	for _, product := range []string{"", model.TopUpProductTypeEnterpriseCredit} {
		t.Run("product="+product, func(t *testing.T) {
			db := setupTopupSupplyPackControllerTestDB(t)
			withControllerTopupPaymentSetting(t)
			withZpay(t, "off")
			trade := newZpayTradeNo(false)
			order := model.TopUp{UserId: 1, Amount: 10, Money: 10, TradeNo: trade, PaymentMethod: "wxpay", Status: common.TopUpStatusPending, ProductType: product}
			require.NoError(t, db.Create(&order).Error)
			previous := sendTopUpReceiptForOrder
			t.Cleanup(func() { sendTopUpReceiptForOrder = previous })
			calls := 0
			sendTopUpReceiptForOrder = func(userID int, money float64, amount int64, orderID string) {
				calls++
				require.Equal(t, order.UserId, userID)
				require.Equal(t, order.Money, money)
				require.Equal(t, order.Amount, amount)
				require.Equal(t, trade, orderID)
				var saved model.TopUp
				require.NoError(t, db.First(&saved, order.Id).Error)
				require.Equal(t, common.TopUpStatusSuccess, saved.Status)
				quota, err := model.GetUserQuotaForMarket(userID, order.WalletMarket(), true)
				require.NoError(t, err)
				require.Equal(t, int(10*common.QuotaPerUnit), quota)
			}
			_, transitioned, err := completeEpayTopUp(trade, "wxpay", "9.00", 1)
			require.Error(t, err)
			require.False(t, transitioned)
			require.Zero(t, calls)
			for i := 0; i < 2; i++ {
				require.Equal(t, "success", performEpayNotify(zpayCallback(t, trade, "10.00", "newsecret")).Body.String())
			}
			_, transitioned, err = completeEpayTopUp(trade, "wxpay", "10.00", 1)
			require.NoError(t, err)
			require.False(t, transitioned)
			require.Equal(t, 1, calls)
		})
	}
}
