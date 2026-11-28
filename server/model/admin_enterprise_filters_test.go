package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestAdminEnterpriseOrderAndLogFiltersStayInMarket(t *testing.T) {
	truncateTables(t)
	for i, market := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		product := ""
		if market == WalletMarketGlobal {
			product = "global_credit"
		}
		if market == WalletMarketEnterprise {
			product = TopUpProductTypeEnterpriseCredit
		}
		require.NoError(t, DB.Create(&TopUp{UserId: 8300, TradeNo: "enterprise-filter-" + market, ProductType: product, Amount: 10, Money: 10, Status: common.TopUpStatusSuccess}).Error)
		require.NoError(t, LOG_DB.Create(&Log{UserId: 8300, Type: LogTypeConsume, Market: market, Quota: (i + 1) * 100, CreatedAt: time.Now().Unix(), ModelName: "admin-test"}).Error)
	}
	for _, market := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		var n int64
		require.NoError(t, scopeUserTopUpMarket(DB.Model(&TopUp{}), market).Count(&n).Error)
		require.EqualValues(t, 1, n)
		orders, count, err := GetAllTopUps(&common.PageInfo{Page: 1, PageSize: 10}, market)
		require.NoError(t, err)
		require.EqualValues(t, 1, count)
		require.Len(t, orders, 1)
		found, count, err := SearchAllTopUps("enterprise-filter", &common.PageInfo{Page: 1, PageSize: 10}, market)
		require.NoError(t, err)
		require.EqualValues(t, 1, count)
		require.Len(t, found, 1)

		logs, total, err := GetAllLogs(LogTypeConsume, 0, 0, "admin-test", "", "", 0, 10, 0, "", "", false, market)
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		require.Len(t, logs, 1)
		require.Equal(t, market, logs[0].Market)
		stat, err := SumUsedQuota(LogTypeConsume, 0, 0, "admin-test", "", "", 0, "", market)
		require.NoError(t, err)
		require.Equal(t, logs[0].Quota, stat.Quota)
	}
	stat, err := SumUsedQuota(LogTypeConsume, 0, 0, "admin-test", "", "", 0, "")
	require.NoError(t, err)
	require.Equal(t, 600, stat.Quota)
	require.Equal(t, 200, stat.UsdQuota)
	require.Equal(t, 300, stat.EnterpriseQuota)
}

func TestBusinessEnterpriseScopeExcludesDomesticSubscriptionsAndWallets(t *testing.T) {
	truncateTables(t)
	now := time.Now()
	start := now.Add(-time.Hour).Unix()
	end := now.Add(time.Hour).Unix()
	u := User{Id: 8301, Username: "enterprise-business", Password: "x", AffCode: "enterprise-business", Quota: -900}
	require.NoError(t, DB.Create(&u).Error)
	require.NoError(t, DB.Create(&UserWallet{UserID: u.Id, Market: WalletMarketEnterprise, Quota: -300}).Error)
	require.NoError(t, DB.Create(&UserWallet{UserID: u.Id, Market: WalletMarketGlobal, Quota: -200}).Error)
	for _, item := range []struct {
		product string
		money   float64
	}{{"", 10}, {TopUpProductTypeEnterpriseCredit, 20}} {
		require.NoError(t, DB.Create(&TopUp{UserId: u.Id, TradeNo: "biz-" + item.product, ProductType: item.product, Money: item.money, Amount: int64(item.money), PaymentMethod: "wxpay", Status: common.TopUpStatusSuccess, CompleteTime: now.Unix()}).Error)
	}
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: u.Id, TradeNo: "biz-enterprise-sub", Money: 40, PaymentMethod: "alipay", Status: common.TopUpStatusSuccess, CompleteTime: now.Unix()}).Error)
	scope, ok := NormalizeBusinessMarketScope("enterprise")
	require.True(t, ok)
	require.Equal(t, WalletMarketEnterprise, scope)
	e, err := businessTopUpsBetween(start, end, scope)
	require.NoError(t, err)
	require.Equal(t, 20.0, e.MoneyCNY)
	require.EqualValues(t, 1, e.Count)
	d, err := businessTopUpsBetween(start, end, WalletMarketDomestic)
	require.NoError(t, err)
	require.Equal(t, 10.0, d.MoneyCNY)
	all, err := businessTopUpsBetween(start, end, BusinessMarketConsolidated)
	require.NoError(t, err)
	require.Equal(t, d.MoneyCNY+e.MoneyCNY, all.MoneyCNY)
	sub, err := businessSubscriptionsBetween(start, end, scope)
	require.NoError(t, err)
	require.Zero(t, sub.Count)
	debts, err := businessNegativeWalletBreakdown(scope, map[int]struct{}{})
	require.NoError(t, err)
	require.Len(t, debts, 1)
	require.Equal(t, WalletMarketEnterprise, debts[0].Market)
	for _, f := range []func(int64, int64, float64, ...string) ([]BusinessBreakdownItem, error){businessPaymentBreakdown, businessProductBreakdown} {
		rows, err := f(start, end, 7, scope)
		require.NoError(t, err)
		var sum float64
		for _, r := range rows {
			sum += r.AmountCNY
		}
		require.Equal(t, 20.0, sum)
	}
	require.NoError(t, LOG_DB.Create(&Log{UserId: u.Id, Username: u.Username, Type: LogTypeConsume, Market: WalletMarketEnterprise, Quota: 300, CreatedAt: now.Unix(), Other: common.MapToJsonStr(map[string]any{"billing_source": "wallet"})}).Error)
	date := now.Format("2006-01-02")
	rangeValue := BusinessDateRange{StartDate: date, EndDate: date, StartTimestamp: start, EndTimestamp: end, Timezone: "UTC"}
	enterpriseSummary, err := BuildBusinessSummary(rangeValue, time.Local, WalletMarketEnterprise)
	require.NoError(t, err)
	domesticSummary, err := BuildBusinessSummary(rangeValue, time.Local, WalletMarketDomestic)
	require.NoError(t, err)
	consolidatedSummary, err := BuildBusinessSummary(rangeValue, time.Local, BusinessMarketConsolidated)
	require.NoError(t, err)
	require.Equal(t, 20.0, enterpriseSummary.Totals.RevenueCNYEquivalent)
	require.Zero(t, enterpriseSummary.Totals.SubscriptionOrders)
	require.Nil(t, enterpriseSummary.Totals.ConsumedUSDEquivalent)
	for _, point := range enterpriseSummary.Series {
		require.Nil(t, point.ConsumedUSDEquivalent)
	}
	require.Nil(t, consolidatedSummary.Totals.ConsumedUSDEquivalent)
	require.NotNil(t, domesticSummary.Totals.ConsumedUSDEquivalent)
	require.EqualValues(t, 300, enterpriseSummary.Totals.NegativeWalletQuotaEnterprise)
	require.Zero(t, enterpriseSummary.Totals.NegativeWalletQuotaDomestic)
	require.Equal(t, domesticSummary.Totals.RevenueCNYEquivalent+enterpriseSummary.Totals.RevenueCNYEquivalent, consolidatedSummary.Totals.RevenueCNYEquivalent)

}

func TestEnterpriseChannelCounterNeverMutatesLegacyCounters(t *testing.T) {
	db := setupChannelUsedQuotaTestDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}))
	c := Channel{Key: "test", UsedQuota: 100, UsedQuotaGlobal: 200}
	require.NoError(t, db.Create(&c).Error)
	UpdateChannelUsedQuota(c.Id, WalletMarketEnterprise, 50)
	require.NoError(t, db.First(&c, c.Id).Error)
	require.EqualValues(t, 100, c.UsedQuota)
	require.EqualValues(t, 200, c.UsedQuotaGlobal)
	require.EqualValues(t, 50, c.UsedQuotaEnterprise)
}
