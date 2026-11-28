package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func withSupplyPackSetting(t *testing.T, setting operation_setting.SupplyPackSetting) {
	t.Helper()
	prev := *operation_setting.GetSupplyPackSetting()
	*operation_setting.GetSupplyPackSetting() = setting.Normalized()
	t.Cleanup(func() {
		*operation_setting.GetSupplyPackSetting() = prev
	})
}

func withNewUserPackSetting(t *testing.T, setting operation_setting.SupplyPackSetting) {
	t.Helper()
	prev := *operation_setting.GetNewUserPackSetting()
	*operation_setting.GetNewUserPackSetting() = setting.Normalized()
	t.Cleanup(func() {
		*operation_setting.GetNewUserPackSetting() = prev
	})
}

func TestApplyTopupBonus_SupplyPackSkipped(t *testing.T) {
	truncateTables(t)
	withTopupBonus(t, true, defaultTestTiers)
	common.QuotaPerUnit = float64(dollar)

	user := &User{Username: "supply-bonus-skip", Password: "x", Quota: 0}
	require.NoError(t, DB.Create(user).Error)
	topUp := &TopUp{
		UserId:           user.Id,
		Amount:           200,
		Money:            100,
		TradeNo:          "supply-bonus-skip-trade",
		Status:           common.TopUpStatusSuccess,
		ProductType:      TopUpProductTypeSupplyPack,
		ProductKey:       "dragon-boat",
		ProductName:      "端午补给包",
		ProductPayAmount: 100,
	}
	require.NoError(t, DB.Create(topUp).Error)

	bonus := ApplyTopupBonus(user.Id, 200*dollar, "$100.00", topUp.TradeNo)
	require.EqualValues(t, 0, bonus)

	var fresh User
	require.NoError(t, DB.First(&fresh, user.Id).Error)
	require.Equal(t, 0, fresh.Quota)
}

func TestRecordSupplyPackSuccessNoticeUsesNewUserPackLabel(t *testing.T) {
	truncateTables(t)
	withNewUserPackSetting(t, operation_setting.SupplyPackSetting{
		Enabled:     true,
		Key:         "new-user-notice",
		Name:        "新人福利包",
		PayAmount:   25,
		GrantAmount: 50,
		LimitPeriod: operation_setting.SupplyPackLimitOnce,
	})

	user := &User{Username: "new-user-pack-notice", Password: "x", Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(user).Error)

	var got ActivityRewardNotification
	prevHook := ActivityRewardNotifyHook
	ActivityRewardNotifyHook = func(notification ActivityRewardNotification) {
		got = notification
	}
	t.Cleanup(func() {
		ActivityRewardNotifyHook = prevHook
	})

	RecordSupplyPackSuccessNotice(&TopUp{
		UserId:      user.Id,
		ProductType: TopUpProductTypeSupplyPack,
		ProductKey:  "new-user-notice",
		ProductName: "新人福利包",
	}, int(50*dollar))

	var log Log
	require.NoError(t, LOG_DB.Where("user_id = ? AND type = ?", user.Id, LogTypeSystem).First(&log).Error)
	require.Contains(t, log.Content, "新人福利包已到账")
	require.Contains(t, log.Content, "获得")
	require.Equal(t, user.Id, got.UserId)
	require.Equal(t, "新人福利包已到账", got.Title)
	require.Contains(t, got.Content, "新人福利包已到账")
}

func TestManualCompleteTopUpAlreadySuccessSkipsLogsAndNotice(t *testing.T) {
	truncateTables(t)
	user := &User{Username: "manual-complete-idempotent", Password: "x", Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId:        user.Id,
		Amount:        25,
		Money:         25,
		TradeNo:       "manual-complete-already-success",
		PaymentMethod: "alipay",
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  common.GetTimestamp(),
	}).Error)

	var got ActivityRewardNotification
	prevHook := ActivityRewardNotifyHook
	ActivityRewardNotifyHook = func(notification ActivityRewardNotification) {
		got = notification
	}
	t.Cleanup(func() {
		ActivityRewardNotifyHook = prevHook
	})

	require.NoError(t, ManualCompleteTopUp("manual-complete-already-success"))
	require.Zero(t, got.UserId)

	var logCount int64
	require.NoError(t, LOG_DB.Model(&Log{}).Count(&logCount).Error)
	require.EqualValues(t, 0, logCount)
}

func TestTopUpAffiliateBaseQuotaUsesPayAmountForSupplyPack(t *testing.T) {
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = float64(dollar)
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	topUp := &TopUp{
		Amount:           50,
		ProductType:      TopUpProductTypeSupplyPack,
		ProductPayAmount: 25,
	}

	require.EqualValues(t, 25*dollar, TopUpAffiliateBaseQuota(topUp, int(50*dollar)))
	require.EqualValues(t, 50*dollar, TopUpAffiliateBaseQuota(&TopUp{
		Amount:      50,
		ProductType: TopUpProductTypeSupplyPack,
	}, int(50*dollar)))
	require.EqualValues(t, 50*dollar, TopUpAffiliateBaseQuota(&TopUp{Amount: 50}, int(50*dollar)))
}

func TestSupplyPackAffiliateRewardUsesPayAmountBase(t *testing.T) {
	truncateTables(t)
	previousRate := common.QuotaForInviterRate
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaForInviterRate = 0.10
	common.QuotaPerUnit = float64(dollar)
	t.Cleanup(func() {
		common.QuotaForInviterRate = previousRate
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	inviter := &User{Username: "supply-aff-inviter", Password: "x", Status: 1, AffCode: "supply-aff-a"}
	require.NoError(t, DB.Create(inviter).Error)
	invitee := &User{Username: "supply-aff-invitee", Password: "x", Status: 1, AffCode: "supply-aff-b", InviterId: inviter.Id}
	require.NoError(t, DB.Create(invitee).Error)

	topUp := &TopUp{
		Amount:           50,
		ProductType:      TopUpProductTypeSupplyPack,
		ProductPayAmount: 25,
	}
	RewardInviterForTopup(invitee.Id, TopUpAffiliateBaseQuota(topUp, int(50*dollar)))

	var fresh User
	require.NoError(t, DB.First(&fresh, inviter.Id).Error)
	require.Equal(t, 1_250_000, fresh.AffQuota)
	require.Equal(t, 1_250_000, fresh.AffHistoryQuota)
}

func TestSupplyPackAffiliateRewardRespectsZeroRate(t *testing.T) {
	truncateTables(t)
	previousRate := common.QuotaForInviterRate
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaForInviterRate = 0
	common.QuotaPerUnit = float64(dollar)
	t.Cleanup(func() {
		common.QuotaForInviterRate = previousRate
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	inviter := &User{Username: "supply-aff-zero-inviter", Password: "x", Status: 1, AffCode: "supply-aff-zero-a"}
	require.NoError(t, DB.Create(inviter).Error)
	invitee := &User{Username: "supply-aff-zero-invitee", Password: "x", Status: 1, AffCode: "supply-aff-zero-b", InviterId: inviter.Id}
	require.NoError(t, DB.Create(invitee).Error)

	topUp := &TopUp{
		Amount:           50,
		ProductType:      TopUpProductTypeSupplyPack,
		ProductPayAmount: 25,
	}
	RewardInviterForTopup(invitee.Id, TopUpAffiliateBaseQuota(topUp, int(50*dollar)))

	var fresh User
	require.NoError(t, DB.First(&fresh, inviter.Id).Error)
	require.Equal(t, 0, fresh.AffQuota)
	require.Equal(t, 0, fresh.AffHistoryQuota)
}

func TestSupplyPackCountsUseProductKeyAndWindow(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	user := &User{Username: "supply-count", Password: "x"}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId:       user.Id,
		Amount:       50,
		Money:        25,
		TradeNo:      "supply-count-success-new",
		Status:       common.TopUpStatusSuccess,
		CompleteTime: now,
		ProductType:  TopUpProductTypeSupplyPack,
		ProductKey:   "dragon-boat",
	}).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId:       user.Id,
		Amount:       50,
		Money:        25,
		TradeNo:      "supply-count-success-old",
		Status:       common.TopUpStatusSuccess,
		CompleteTime: now - 10_000,
		ProductType:  TopUpProductTypeSupplyPack,
		ProductKey:   "dragon-boat",
	}).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId:       user.Id,
		Amount:       50,
		Money:        25,
		TradeNo:      "supply-count-other-key",
		Status:       common.TopUpStatusSuccess,
		CompleteTime: now,
		ProductType:  TopUpProductTypeSupplyPack,
		ProductKey:   "member-pack",
	}).Error)

	count, err := CountSuccessfulSupplyPackTopUps(user.Id, "dragon-boat", now-100)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	count, err = CountSuccessfulSupplyPackTopUps(user.Id, "member-pack", now-100)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
}

func TestSupplyPackSalesStatsUseProductKeyWindowAndSuccessOnly(t *testing.T) {
	truncateTables(t)
	userA := &User{Username: "supply-stat-a", Email: "a@example.com", Password: "x", AffCode: "supply-stat-a"}
	userB := &User{Username: "supply-stat-b", Email: "b@example.com", Password: "x", AffCode: "supply-stat-b"}
	require.NoError(t, DB.Create(userA).Error)
	require.NoError(t, DB.Create(userB).Error)

	rows := []*TopUp{
		{
			UserId:           userA.Id,
			Amount:           50,
			Money:            25,
			TradeNo:          "supply-stat-success-cny",
			PaymentMethod:    "alipay",
			CompleteTime:     100,
			Status:           common.TopUpStatusSuccess,
			ProductType:      TopUpProductTypeSupplyPack,
			ProductKey:       "dragon-boat",
			ProductName:      "端午补给包",
			ProductPayAmount: 25,
		},
		{
			UserId:           userB.Id,
			Amount:           50,
			Money:            20,
			TradeNo:          "supply-stat-success-usd",
			PaymentMethod:    "stripe",
			CompleteTime:     120,
			Status:           common.TopUpStatusSuccess,
			ProductType:      TopUpProductTypeSupplyPack,
			ProductKey:       "dragon-boat",
			ProductName:      "端午补给包",
			ProductPayAmount: 25,
		},
		{
			UserId:           userA.Id,
			Amount:           50,
			Money:            25,
			TradeNo:          "supply-stat-pending",
			PaymentMethod:    "alipay",
			CompleteTime:     125,
			Status:           common.TopUpStatusPending,
			ProductType:      TopUpProductTypeSupplyPack,
			ProductKey:       "dragon-boat",
			ProductPayAmount: 25,
		},
		{
			UserId:           userA.Id,
			Amount:           50,
			Money:            25,
			TradeNo:          "supply-stat-old",
			PaymentMethod:    "alipay",
			CompleteTime:     10,
			Status:           common.TopUpStatusSuccess,
			ProductType:      TopUpProductTypeSupplyPack,
			ProductKey:       "dragon-boat",
			ProductPayAmount: 25,
		},
		{
			UserId:           userA.Id,
			Amount:           70,
			Money:            35,
			TradeNo:          "supply-stat-other-key",
			PaymentMethod:    "alipay",
			CompleteTime:     110,
			Status:           common.TopUpStatusSuccess,
			ProductType:      TopUpProductTypeSupplyPack,
			ProductKey:       "other-pack",
			ProductPayAmount: 35,
		},
	}
	for _, row := range rows {
		require.NoError(t, DB.Create(row).Error)
	}

	summary, err := GetSupplyPackSalesSummary("dragon-boat", 90, 130)
	require.NoError(t, err)
	require.EqualValues(t, 2, summary.SoldCount)
	require.EqualValues(t, 2, summary.BuyerCount)
	require.EqualValues(t, 50, summary.TotalPayAmount)
	require.EqualValues(t, 100, summary.TotalGrantAmount)
	require.InDelta(t, 45, summary.TotalMoney, 0.000001)
	require.InDelta(t, 25, summary.MoneyCNY, 0.000001)
	require.InDelta(t, 20, summary.MoneyUSD, 0.000001)

	methods := map[string]int64{}
	for _, method := range summary.PaymentMethods {
		methods[method.PaymentMethod] = method.Count
	}
	require.EqualValues(t, 1, methods["alipay"])
	require.EqualValues(t, 1, methods["stripe"])

	records, total, err := ListSupplyPackSalesRecords("dragon-boat", 90, 130, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, records, 2)
	require.Equal(t, "supply-stat-success-usd", records[0].TradeNo)
	require.Equal(t, "supply-stat-b", records[0].Username)
	require.Equal(t, "b@example.com", records[0].UserEmail)
	require.EqualValues(t, 25, records[0].ProductPayAmount)
	require.EqualValues(t, 50, records[0].Amount)
}

func TestEnsureSupplyPackCompletionAllowedRejectsDuplicateSuccess(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	withSupplyPackSetting(t, operation_setting.SupplyPackSetting{
		Enabled:                true,
		Key:                    "dragon-boat",
		Name:                   "端午补给包",
		PayAmount:              25,
		GrantAmount:            50,
		LimitPeriod:            operation_setting.SupplyPackLimitOnce,
		StartAt:                now - 3600,
		PendingOrderTTLSeconds: 1800,
	})

	user := &User{Username: "supply-duplicate", Password: "x"}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId:       user.Id,
		Amount:       50,
		Money:        25,
		TradeNo:      "supply-duplicate-success",
		Status:       common.TopUpStatusSuccess,
		CompleteTime: now,
		ProductType:  TopUpProductTypeSupplyPack,
		ProductKey:   "dragon-boat",
	}).Error)

	pending := &TopUp{
		UserId:      user.Id,
		Amount:      50,
		Money:       25,
		TradeNo:     "supply-duplicate-pending",
		Status:      common.TopUpStatusPending,
		ProductType: TopUpProductTypeSupplyPack,
		ProductKey:  "dragon-boat",
	}
	err := EnsureSupplyPackCompletionAllowed(pending)
	require.ErrorIs(t, err, ErrSupplyPackLimitExceeded)
}

func TestCreateTopUpWithSupplyPackLimitRejectsOpenPending(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	withSupplyPackSetting(t, operation_setting.SupplyPackSetting{
		Enabled:                true,
		Key:                    "dragon-boat",
		Name:                   "端午补给包",
		PayAmount:              25,
		GrantAmount:            50,
		LimitPeriod:            operation_setting.SupplyPackLimitOnce,
		StartAt:                now - 3600,
		PendingOrderTTLSeconds: 1800,
	})

	user := &User{Username: "supply-pending", Password: "x"}
	require.NoError(t, DB.Create(user).Error)
	first := &TopUp{
		UserId:      user.Id,
		Amount:      50,
		Money:       25,
		TradeNo:     "supply-pending-first",
		Status:      common.TopUpStatusPending,
		CreateTime:  now,
		ProductType: TopUpProductTypeSupplyPack,
		ProductKey:  "dragon-boat",
	}
	require.NoError(t, CreateTopUpWithSupplyPackLimit(first))

	second := &TopUp{
		UserId:      user.Id,
		Amount:      50,
		Money:       25,
		TradeNo:     "supply-pending-second",
		Status:      common.TopUpStatusPending,
		CreateTime:  now,
		ProductType: TopUpProductTypeSupplyPack,
		ProductKey:  "dragon-boat",
	}
	err := CreateTopUpWithSupplyPackLimit(second)
	require.ErrorIs(t, err, ErrSupplyPackPendingExists)
}

func TestCreateTopUpWithSupplyPackLimitExpiresOldPending(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	withSupplyPackSetting(t, operation_setting.SupplyPackSetting{
		Enabled:                true,
		Key:                    "dragon-boat",
		Name:                   "端午补给包",
		PayAmount:              25,
		GrantAmount:            50,
		LimitPeriod:            operation_setting.SupplyPackLimitOnce,
		StartAt:                now - 3600,
		PendingOrderTTLSeconds: 1800,
	})

	user := &User{Username: "supply-expired-pending", Password: "x"}
	require.NoError(t, DB.Create(user).Error)
	oldPending := &TopUp{
		UserId:      user.Id,
		Amount:      50,
		Money:       25,
		TradeNo:     "supply-expired-old",
		Status:      common.TopUpStatusPending,
		CreateTime:  now - 3600,
		ProductType: TopUpProductTypeSupplyPack,
		ProductKey:  "dragon-boat",
	}
	require.NoError(t, DB.Create(oldPending).Error)

	next := &TopUp{
		UserId:      user.Id,
		Amount:      50,
		Money:       25,
		TradeNo:     "supply-expired-next",
		Status:      common.TopUpStatusPending,
		CreateTime:  now,
		ProductType: TopUpProductTypeSupplyPack,
		ProductKey:  "dragon-boat",
	}
	require.NoError(t, CreateTopUpWithSupplyPackLimit(next))

	var freshOld TopUp
	require.NoError(t, DB.Where("trade_no = ?", oldPending.TradeNo).First(&freshOld).Error)
	require.Equal(t, common.TopUpStatusExpired, freshOld.Status)
}
