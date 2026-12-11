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

	// User-scoped subscription summary isolates by user_id and fails closed on empty slice.
	user1Stat, err := SumSuccessfulSubscriptionOrdersForUsersBetween([]int{1}, 90, 120)
	require.NoError(t, err)
	require.EqualValues(t, 1, user1Stat.Count)
	require.InDelta(t, 25, user1Stat.MoneyCNY, 0.000001)
	require.InDelta(t, 0, user1Stat.MoneyUSD, 0.000001)
	require.Len(t, user1Stat.Plans, 1)
	require.Equal(t, "端午会员", user1Stat.Plans[0].PlanTitle)

	emptySubStat, err := SumSuccessfulSubscriptionOrdersForUsersBetween(nil, 90, 120)
	require.NoError(t, err)
	require.Zero(t, emptySubStat.Count)
	require.Zero(t, emptySubStat.MoneyCNY)
	require.Zero(t, emptySubStat.MoneyUSD)
}

func TestSumTopUpsForUsersBetweenIsolatesUsersAndFailsClosed(t *testing.T) {
	truncateTables(t)
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = float64(dollar)
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	alice := &User{Username: "alice-pay", Password: "x", AffCode: "ALICEPAY1"}
	bob := &User{Username: "bob-pay", Password: "x", AffCode: "BOBPAY1"}
	require.NoError(t, DB.Create(alice).Error)
	require.NoError(t, DB.Create(bob).Error)

	rows := []*TopUp{
		{
			UserId:        alice.Id,
			Amount:        100,
			Money:         100,
			TradeNo:       "u-alice-ent-cny",
			PaymentMethod: "wxpay",
			ProductType:   TopUpProductTypeEnterpriseCredit,
			CompleteTime:  200,
			Status:        common.TopUpStatusSuccess,
		},
		{
			UserId:        alice.Id,
			Amount:        50 * dollar,
			Money:         10,
			TradeNo:       "u-alice-ent-usd",
			PaymentMethod: "anyway",
			ProductType:   TopUpProductTypeEnterpriseCredit,
			ProductKey:    EnterpriseCardCreditProductID,
			CompleteTime:  210,
			Status:        common.TopUpStatusSuccess,
		},
		{
			UserId:        alice.Id,
			Amount:        50,
			Money:         50,
			TradeNo:       "u-alice-dom-cny",
			PaymentMethod: "alipay",
			CompleteTime:  220,
			Status:        common.TopUpStatusSuccess,
		},
		{
			UserId:        bob.Id,
			Amount:        500,
			Money:         500,
			TradeNo:       "u-bob-ent-cny",
			PaymentMethod: "alipay",
			ProductType:   TopUpProductTypeEnterpriseCredit,
			CompleteTime:  205,
			Status:        common.TopUpStatusSuccess,
		},
	}
	for _, row := range rows {
		require.NoError(t, DB.Create(row).Error)
	}

	ids, err := FindUserIDsByUsername("  alice-pay  ")
	require.NoError(t, err)
	require.Equal(t, []int{alice.Id}, ids)

	missingIDs, err := FindUserIDsByUsername("nobody")
	require.NoError(t, err)
	require.Empty(t, missingIDs)

	aliceAll, err := SumTopUpsForUsersBetween(ids, 190, 250)
	require.NoError(t, err)
	require.EqualValues(t, 3, aliceAll.Count)
	require.InDelta(t, 150, aliceAll.MoneyCNY, 0.000001)
	require.InDelta(t, 10, aliceAll.MoneyUSD, 0.000001)

	aliceEnt, err := SumTopUpsForUsersBetween(ids, 190, 250, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 2, aliceEnt.Count)
	require.InDelta(t, 100, aliceEnt.MoneyCNY, 0.000001)
	require.InDelta(t, 10, aliceEnt.MoneyUSD, 0.000001)

	aliceDom, err := SumTopUpsForUsersBetween(ids, 190, 250, WalletMarketDomestic)
	require.NoError(t, err)
	require.EqualValues(t, 1, aliceDom.Count)
	require.InDelta(t, 50, aliceDom.MoneyCNY, 0.000001)
	require.InDelta(t, 0, aliceDom.MoneyUSD, 0.000001)

	emptyStat, err := SumTopUpsForUsersBetween(nil, 190, 250)
	require.NoError(t, err)
	require.Zero(t, emptyStat.Count)
	require.Zero(t, emptyStat.MoneyCNY)
	require.Zero(t, emptyStat.MoneyUSD)
}
