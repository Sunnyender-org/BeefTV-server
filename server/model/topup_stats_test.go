package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestSumAllTopUpsBetweenSplitsPaymentMoneyFromGrantedQuota(t *testing.T) {
	truncateTables(t)
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = float64(dollar)
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	user := &User{Username: "topup-stat", Password: "x"}
	require.NoError(t, DB.Create(user).Error)
	rows := []*TopUp{
		{
			UserId:        user.Id,
			Amount:        50,
			Money:         25,
			TradeNo:       "topup-stat-cny",
			PaymentMethod: "alipay",
			CompleteTime:  100,
			Status:        common.TopUpStatusSuccess,
		},
		{
			UserId:        user.Id,
			Amount:        100,
			Money:         12.5,
			TradeNo:       "topup-stat-usd",
			PaymentMethod: "stripe",
			CompleteTime:  110,
			Status:        common.TopUpStatusSuccess,
		},
		{
			UserId:        user.Id,
			Amount:        20,
			Money:         77,
			TradeNo:       "topup-stat-creem",
			PaymentMethod: "creem",
			CompleteTime:  115,
			Status:        common.TopUpStatusSuccess,
		},
		{
			UserId:        user.Id,
			Amount:        2,
			Money:         2.5,
			TradeNo:       "topup-stat-paypal",
			PaymentMethod: "paypal",
			CompleteTime:  115,
			Status:        common.TopUpStatusSuccess,
		},
		{
			UserId:        user.Id,
			Amount:        10 * dollar,
			Money:         10,
			TradeNo:       "topup-stat-anyway",
			PaymentMethod: "anyway",
			ProductType:   "global_credit",
			CompleteTime:  115,
			Status:        common.TopUpStatusSuccess,
		},
		{
			UserId:       user.Id,
			Amount:       10,
			Money:        5,
			TradeNo:      "topup-stat-legacy-cny",
			CompleteTime: 116,
			Status:       common.TopUpStatusSuccess,
		},
		{
			UserId:        user.Id,
			Amount:        999,
			Money:         999,
			TradeNo:       "topup-stat-pending",
			PaymentMethod: "alipay",
			CompleteTime:  120,
			Status:        common.TopUpStatusPending,
		},
		{
			UserId:        user.Id,
			Amount:        999,
			Money:         999,
			TradeNo:       "topup-stat-outside",
			PaymentMethod: "alipay",
			CompleteTime:  10,
			Status:        common.TopUpStatusSuccess,
		},
	}
	for _, row := range rows {
		require.NoError(t, DB.Create(row).Error)
	}

	stat, err := SumAllTopUpsBetween(90, 120)
	require.NoError(t, err)
	require.EqualValues(t, 6, stat.Count)
	require.EqualValues(t, 192*dollar, stat.TotalQuota)
	require.InDelta(t, 30, stat.MoneyCNY, 0.000001)
	require.InDelta(t, 25, stat.MoneyUSD, 0.000001)
}

func TestSumSuccessfulSubscriptionOrdersBetweenIncludesPlanCounts(t *testing.T) {
	truncateTables(t)
	planA := &SubscriptionPlan{
		Title:         "端午会员",
		PriceAmount:   25,
		Currency:      "CNY",
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		Enabled:       true,
		TotalAmount:   1000,
	}
	planB := &SubscriptionPlan{
		Title:         "高级会员",
		PriceAmount:   50,
		Currency:      "CNY",
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		Enabled:       true,
		TotalAmount:   2000,
	}
	require.NoError(t, DB.Create(planA).Error)
	require.NoError(t, DB.Create(planB).Error)

	rows := []*SubscriptionOrder{
		{
			UserId:        1,
			PlanId:        planA.Id,
			Money:         25,
			TradeNo:       "sub-stat-a-1",
			PaymentMethod: "alipay",
			Status:        common.TopUpStatusSuccess,
			CompleteTime:  100,
		},
		{
			UserId:        2,
			PlanId:        planA.Id,
			Money:         25,
			TradeNo:       "sub-stat-a-2",
			PaymentMethod: "alipay",
			Status:        common.TopUpStatusSuccess,
			CompleteTime:  110,
		},
		{
			UserId:        3,
			PlanId:        planB.Id,
			Money:         10,
			TradeNo:       "sub-stat-b-usd",
			PaymentMethod: "infini",
			Status:        common.TopUpStatusSuccess,
			CompleteTime:  115,
		},
		{
			UserId:        4,
			PlanId:        planB.Id,
			Money:         999,
			TradeNo:       "sub-stat-pending",
			PaymentMethod: "alipay",
			Status:        common.TopUpStatusPending,
			CompleteTime:  116,
		},
		{
			UserId:        5,
			PlanId:        planB.Id,
			Money:         999,
			TradeNo:       "sub-stat-outside",
			PaymentMethod: "alipay",
			Status:        common.TopUpStatusSuccess,
			CompleteTime:  10,
		},
	}
	for _, row := range rows {
		require.NoError(t, DB.Create(row).Error)
	}

	stat, err := SumSuccessfulSubscriptionOrdersBetween(90, 120)
	require.NoError(t, err)
	require.EqualValues(t, 3, stat.Count)
	require.InDelta(t, 50, stat.MoneyCNY, 0.000001)
	require.InDelta(t, 10, stat.MoneyUSD, 0.000001)

	planCounts := map[string]int64{}
	for _, plan := range stat.Plans {
		planCounts[plan.PlanTitle] = plan.Count
	}
	require.EqualValues(t, 2, planCounts["端午会员"])
	require.EqualValues(t, 1, planCounts["高级会员"])
}
