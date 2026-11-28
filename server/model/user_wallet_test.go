package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestUserWalletSeparatesDomesticAndGlobalBalances(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "password", Quota: 700}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketGlobal, 500))
	domestic, err := GetUserQuotaForMarket(user.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	global, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 700, domestic)
	require.Equal(t, 500, global)
	require.NoError(t, DecreaseUserQuotaStrictForMarket(user.Id, WalletMarketGlobal, 125))
	domestic, err = GetUserQuotaForMarket(user.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	global, err = GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 700, domestic)
	require.Equal(t, 375, global)
}

func TestGlobalWalletCannotSpendDomesticBalance(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "password", Quota: 1_000_000}
	require.NoError(t, DB.Create(user).Error)
	err := DecreaseUserQuotaStrictForMarket(user.Id, WalletMarketGlobal, 1)
	require.ErrorIs(t, err, ErrInsufficientWalletQuota)
	domestic, readErr := GetUserQuotaForMarket(user.Id, WalletMarketDomestic, true)
	require.NoError(t, readErr)
	require.Equal(t, 1_000_000, domestic)
}

func TestSettlementDebitCanDriveEachMarketNegativeAndCreditsRecoverIndependently(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "password", Quota: 100}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketGlobal, 40))

	require.NoError(t, DecreaseUserQuotaForMarket(user.Id, WalletMarketDomestic, 150))
	require.NoError(t, DecreaseUserQuotaForMarket(user.Id, WalletMarketGlobal, 90))

	domestic, err := GetUserQuotaForMarket(user.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	global, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, -50, domestic)
	require.Equal(t, -50, global)

	// Every positive credit source uses the same quota += amount primitive, so
	// gifts, check-ins, affiliate transfers, and paid top-ups all recover debt.
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketDomestic, 20))
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketGlobal, 70))
	domestic, err = GetUserQuotaForMarket(user.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	global, err = GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, -30, domestic)
	require.Equal(t, 20, global)
}

func TestGlobalWalletUsageReceiptDeltaDoesNotTouchDomesticStats(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "password", UsedQuota: 70, RequestCount: 7}
	require.NoError(t, DB.Create(user).Error)

	UpdateUserUsedQuotaAndRequestCountDeltaForMarket(user.Id, WalletMarketGlobal, 120, 1)
	UpdateUserUsedQuotaAndRequestCountDeltaForMarket(user.Id, WalletMarketGlobal, -20, 0)

	domestic, err := GetUserWalletForMarket(user.Id, WalletMarketDomestic)
	require.NoError(t, err)
	global, err := GetUserWalletForMarket(user.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, 70, domestic.UsedQuota)
	require.Equal(t, 7, domestic.RequestCount)
	require.Equal(t, 100, global.UsedQuota)
	require.Equal(t, 1, global.RequestCount)
}

func TestUserLogsAreFilteredByMarket(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.Create(&Log{UserId: 42, Type: LogTypeConsume, Market: WalletMarketDomestic, ModelName: "domestic-model"}).Error)
	require.NoError(t, DB.Create(&Log{UserId: 42, Type: LogTypeConsume, Market: WalletMarketGlobal, ModelName: "global-model"}).Error)
	domestic, domesticTotal, err := GetUserLogs(42, LogTypeUnknown, 0, 0, "", "", 0, 20, "", "", false, WalletMarketDomestic)
	require.NoError(t, err)
	global, globalTotal, err := GetUserLogs(42, LogTypeUnknown, 0, 0, "", "", 0, 20, "", "", false, WalletMarketGlobal)
	require.NoError(t, err)
	require.EqualValues(t, 1, domesticTotal)
	require.EqualValues(t, 1, globalTotal)
	require.Equal(t, "domestic-model", domestic[0].ModelName)
	require.Equal(t, "global-model", global[0].ModelName)
}

func TestBuildAdminUserViewsHydratesBothWalletsAndMarketFacts(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "password", Quota: 700, UsedQuota: 70, RequestCount: 7}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketGlobal, 500))
	require.NoError(t, DB.Create(&Token{UserId: user.Id, Key: common.GetUUID(), Name: "global", SiteScope: WalletMarketGlobal}).Error)
	require.NoError(t, DB.Create(&AnalyticsUserAttribution{UserID: user.Id, SignupMarket: WalletMarketGlobal, SignupEntryHost: "global.beefapi.com"}).Error)

	views, err := BuildAdminUserViews([]*User{user})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Equal(t, 700, views[0].DomesticWallet.Quota)
	require.Equal(t, 500, views[0].GlobalWallet.Quota)
	require.EqualValues(t, 1, views[0].GlobalKeyCount)
	require.Equal(t, WalletMarketGlobal, views[0].SignupMarket)
	require.Equal(t, "global.beefapi.com", views[0].SignupEntryHost)
	require.ElementsMatch(t, []string{WalletMarketDomestic, WalletMarketGlobal}, views[0].Markets)
}

func TestAdminWalletAdjustmentIsMarketScopedAuditedAndIdempotent(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "password", Quota: 700}
	require.NoError(t, DB.Create(user).Error)

	global, replayed, err := AdjustUserWalletByAdmin(user.Id, WalletMarketGlobal, AdminWalletModeAdd, 500, "support credit", 99, "adjust-global-1")
	require.NoError(t, err)
	require.False(t, replayed)
	require.Equal(t, 500, global.Quota)

	replayedGlobal, replayed, err := AdjustUserWalletByAdmin(user.Id, WalletMarketGlobal, AdminWalletModeAdd, 500, "support credit", 99, "adjust-global-1")
	require.NoError(t, err)
	require.True(t, replayed)
	require.Equal(t, 500, replayedGlobal.Quota)

	domestic, err := GetUserWalletForMarket(user.Id, WalletMarketDomestic)
	require.NoError(t, err)
	require.Equal(t, 700, domestic.Quota)

	var adjustment AdminWalletAdjustment
	require.NoError(t, DB.Where("idempotency_key = ?", "adjust-global-1").First(&adjustment).Error)
	require.Equal(t, WalletMarketGlobal, adjustment.Market)
	require.Equal(t, 0, adjustment.BeforeQuota)
	require.Equal(t, 500, adjustment.AfterQuota)
}

func TestAdminWalletAdjustmentRejectsUnknownMarket(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "password", Quota: 700}
	require.NoError(t, DB.Create(user).Error)

	_, _, err := AdjustUserWalletByAdmin(user.Id, "unknown", AdminWalletModeAdd, 500, "support credit", 99, "adjust-invalid-market")
	require.ErrorContains(t, err, "invalid wallet adjustment market")
	domestic, readErr := GetUserWalletForMarket(user.Id, WalletMarketDomestic)
	require.NoError(t, readErr)
	require.Equal(t, 700, domestic.Quota)
}

func TestManualCompleteTopUpRejectsGlobalCreditWithoutMovingEitherWallet(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "password", Quota: 700}
	require.NoError(t, DB.Create(user).Error)
	topup := &TopUp{UserId: user.Id, Amount: 10, Money: 10, TradeNo: common.GetUUID(), PaymentMethod: "anyway", Status: common.TopUpStatusPending, ProductType: "global_credit"}
	require.NoError(t, DB.Create(topup).Error)

	err := ManualCompleteTopUp(topup.TradeNo)
	require.ErrorContains(t, err, "海外充值订单禁止手动补单")
	domestic, readErr := GetUserWalletForMarket(user.Id, WalletMarketDomestic)
	require.NoError(t, readErr)
	global, readErr := GetUserWalletForMarket(user.Id, WalletMarketGlobal)
	require.NoError(t, readErr)
	require.Equal(t, 700, domestic.Quota)
	require.Zero(t, global.Quota)
	require.NoError(t, DB.First(topup, topup.Id).Error)
	require.Equal(t, common.TopUpStatusPending, topup.Status)
}
