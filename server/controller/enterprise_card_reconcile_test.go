package controller

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func resetEnterpriseCardReconcileState(t *testing.T) {
	t.Helper()
	enterpriseCardScanCursor.Store(0)
	enterpriseCardLastQueryTimestamp.Range(func(key, _ any) bool {
		enterpriseCardLastQueryTimestamp.Delete(key)
		return true
	})
	t.Cleanup(func() {
		enterpriseCardScanCursor.Store(0)
		enterpriseCardLastQueryTimestamp.Range(func(key, _ any) bool {
			enterpriseCardLastQueryTimestamp.Delete(key)
			return true
		})
	})
}

func TestEnterpriseCardReconciliationSettlesPaidAndExpiresSessions(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	resetEnterpriseCardReconcileState(t)
	require.NoError(t, model.DB.AutoMigrate(&model.AffiliateFirstTopupReward{}))

	prevBonus := *operation_setting.GetTopupBonusSetting()
	curBonus := operation_setting.GetTopupBonusSetting()
	curBonus.Enabled = true
	curBonus.Tiers = operation_setting.DefaultTopupBonusTiers()
	t.Cleanup(func() {
		*operation_setting.GetTopupBonusSetting() = prevBonus
	})

	// Order 1: paid 20 USD, older than 90s -> must settle + apply bonus even when checkout switch is paused.
	w1 := postEnterpriseCard(t, user.Id, "beeftv.cn", "/api/payments/enterprise/checkout", `{"amount_usd":20}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 200, w1.Code, w1.Body.String())
	var paidOrder model.TopUp
	require.NoError(t, model.DB.Order("id DESC").First(&paidOrder).Error)
	var paidPayment model.PaymentTransaction
	require.NoError(t, model.DB.Where("top_up_id = ?", paidOrder.Id).First(&paidPayment).Error)

	// Order 2: expired session, older than 90s -> must transition to expired.
	w2 := postEnterpriseCard(t, user.Id, "beeftv.cn", "/api/payments/enterprise/checkout", `{"amount_usd":10}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 200, w2.Code, w2.Body.String())
	var expiredOrder model.TopUp
	require.NoError(t, model.DB.Order("id DESC").First(&expiredOrder).Error)
	var expiredPayment model.PaymentTransaction
	require.NoError(t, model.DB.Where("top_up_id = ?", expiredOrder.Id).First(&expiredPayment).Error)

	// Order 3: too fresh (< 90s) -> must NOT be queried.
	w3 := postEnterpriseCard(t, user.Id, "beeftv.cn", "/api/payments/enterprise/checkout", `{"amount_usd":5}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 200, w3.Code, w3.Body.String())
	var freshOrder model.TopUp
	require.NoError(t, model.DB.Order("id DESC").First(&freshOrder).Error)

	// Order 4: older than 48h -> must NOT be queried.
	w4 := postEnterpriseCard(t, user.Id, "beeftv.cn", "/api/payments/enterprise/checkout", `{"amount_usd":5}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 200, w4.Code, w4.Body.String())
	var staleOrder model.TopUp
	require.NoError(t, model.DB.Order("id DESC").First(&staleOrder).Error)

	now := time.Now()
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("id = ?", paidOrder.Id).Update("create_time", now.Add(-5*time.Minute).Unix()).Error)
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("id = ?", expiredOrder.Id).Update("create_time", now.Add(-5*time.Minute).Unix()).Error)
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("id = ?", freshOrder.Id).Update("create_time", now.Add(-30*time.Second).Unix()).Error)
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("id = ?", staleOrder.Id).Update("create_time", now.Add(-50*time.Hour).Unix()).Error)

	// Pausing new checkouts must NOT stop reconciling in-flight paid orders.
	oldGlobalAnywayEnabled := setting.GlobalAnywayEnabled
	t.Cleanup(func() { setting.GlobalAnywayEnabled = oldGlobalAnywayEnabled })
	setting.EnterpriseAnywayEnabled.Store(false)
	setting.GlobalAnywayEnabled = false

	getAnywayCheckoutSession = func(_ context.Context, id string, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		switch id {
		case paidPayment.ProviderCheckoutID:
			session := service.AnywayCheckoutSession{
				ID: id, Status: "COMPLETE", OrderID: "ORD_BG_PAID",
				Amount: paidPayment.PaymentAmountMinor, Currency: "USD", Provider: "STRIPE",
				MerchantReference: paidOrder.TradeNo,
			}
			session.Product.ProductID = paidPayment.ProviderProductID
			return session, nil
		case expiredPayment.ProviderCheckoutID:
			session := service.AnywayCheckoutSession{
				ID: id, Status: "EXPIRED",
				Amount: expiredPayment.PaymentAmountMinor, Currency: "USD", Provider: "STRIPE",
				MerchantReference: expiredOrder.TradeNo,
			}
			session.Product.ProductID = expiredPayment.ProviderProductID
			return session, nil
		default:
			t.Fatalf("unexpected checkout session query: %s", id)
			return service.AnywayCheckoutSession{}, nil
		}
	}
	getAnywayOrder = func(orderID string, _ setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		require.Equal(t, "ORD_BG_PAID", orderID)
		return service.AnywayOrder{
			OrderID: "ORD_BG_PAID", Status: "PAID", MerchantReference: paidOrder.TradeNo,
			AmountCents: 2000, Currency: "USD", ProductID: "PRD_FIXTURE",
			CheckoutSessionID: paidPayment.ProviderCheckoutID,
		}, nil
	}

	summary := RunEnterpriseCardReconciliationOnce(context.Background(), now)
	require.Equal(t, 2, summary.Queried)
	require.Equal(t, 1, summary.Completed)
	require.Equal(t, 1, summary.Expired)
	require.Equal(t, 0, summary.Errors)

	require.Equal(t, common.TopUpStatusSuccess, model.GetTopUpById(paidOrder.Id).Status)
	require.Equal(t, common.TopUpStatusExpired, model.GetTopUpById(expiredOrder.Id).Status)
	require.Equal(t, common.TopUpStatusPending, model.GetTopUpById(freshOrder.Id).Status)
	require.Equal(t, common.TopUpStatusPending, model.GetTopUpById(staleOrder.Id).Status)

	// 20 USD * 6.7814 * 500,000 = 67,814,000 + 10 CNY bonus (5,000,000) = 72,814,000.
	quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 72_814_000, quota)

	// Second tick 30s later (freshOrder is 60s old, still < 90s) should skip everything already settled/expired.
	summary2 := RunEnterpriseCardReconciliationOnce(context.Background(), now.Add(30*time.Second))
	require.Equal(t, 0, summary2.Queried)
	require.Equal(t, 0, summary2.Completed)
}

func TestEnterpriseCardReconciliationThrottlesPendingOrders(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	resetEnterpriseCardReconcileState(t)

	w := postEnterpriseCard(t, user.Id, "beeftv.cn", "/api/payments/enterprise/checkout", `{"amount_usd":10}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 200, w.Code, w.Body.String())
	var order model.TopUp
	require.NoError(t, model.DB.Order("id DESC").First(&order).Error)
	now := time.Now()
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("id = ?", order.Id).Update("create_time", now.Add(-5*time.Minute).Unix()).Error)

	queries := 0
	origGet := getAnywayCheckoutSession
	getAnywayCheckoutSession = func(ctx context.Context, id string, cfg setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		queries++
		return origGet(ctx, id, cfg)
	}

	s1 := RunEnterpriseCardReconciliationOnce(context.Background(), now)
	require.Equal(t, 1, s1.Queried)
	require.Equal(t, 1, s1.Pending)
	require.Equal(t, 1, queries)

	// 60s later is within the 2m cooldown for a 5m-old order.
	s2 := RunEnterpriseCardReconciliationOnce(context.Background(), now.Add(time.Minute))
	require.Equal(t, 0, s2.Queried)
	require.Equal(t, 1, queries)

	// 2m later should query again.
	s3 := RunEnterpriseCardReconciliationOnce(context.Background(), now.Add(2*time.Minute))
	require.Equal(t, 1, s3.Queried)
	require.Equal(t, 2, queries)
}
