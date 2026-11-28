package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestRechargePayPalValidatesAndIsIdempotent(t *testing.T) {
	truncateTables(t)
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })
	user := &User{Username: "paypal-user", Quota: 100}
	require.NoError(t, DB.Create(user).Error)
	order := &TopUp{
		UserId: user.Id, Amount: 2, Money: 2.50, TradeNo: "paypal-ref",
		PaymentMethod: "paypal", Status: common.TopUpStatusPending,
	}
	require.NoError(t, DB.Create(order).Error)

	require.Error(t, RechargePayPal(order.TradeNo, "2.49", "USD"))
	require.Error(t, RechargePayPal(order.TradeNo, "2.50", "CNY"))
	require.NoError(t, RechargePayPal(order.TradeNo, "2.50", "USD"))
	var afterFirst User
	require.NoError(t, DB.First(&afterFirst, user.Id).Error)
	require.Equal(t, 100+int(common.QuotaPerUnit)*2, afterFirst.Quota)

	require.NoError(t, RechargePayPal(order.TradeNo, "2.50", "USD"))
	var afterSecond User
	require.NoError(t, DB.First(&afterSecond, user.Id).Error)
	require.Equal(t, afterFirst.Quota, afterSecond.Quota)
}

func TestRechargePayPalRejectsCrossChannelOrder(t *testing.T) {
	truncateTables(t)
	user := &User{Username: "paypal-cross-channel", Quota: 100}
	require.NoError(t, DB.Create(user).Error)
	order := &TopUp{
		UserId: user.Id, Amount: 2, Money: 2.50, TradeNo: "stripe-ref",
		PaymentMethod: "stripe", Status: common.TopUpStatusPending,
	}
	require.NoError(t, DB.Create(order).Error)
	require.Error(t, RechargePayPal(order.TradeNo, "2.50", "USD"))
}
