package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestEnterpriseWalletDoesNotAliasDomesticOrGlobal(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "password", Quota: 700}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketGlobal, 500))
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketEnterprise, 300))
	require.NoError(t, DecreaseUserQuotaStrictForMarket(user.Id, WalletMarketEnterprise, 125))
	for market, want := range map[string]int{WalletMarketDomestic: 700, WalletMarketGlobal: 500, WalletMarketEnterprise: 175} {
		got, err := GetUserQuotaForMarket(user.Id, market, true)
		require.NoError(t, err)
		require.Equal(t, want, got, market)
	}
	require.ErrorIs(t, DecreaseUserQuotaStrictForMarket(user.Id, WalletMarketEnterprise, 176), ErrInsufficientWalletQuota)
	token := Token{SiteScope: WalletMarketEnterprise}
	require.Equal(t, WalletMarketEnterprise, token.EffectiveSiteScope())
}

func TestEnterpriseTopUpQueriesAreMutuallyExclusive(t *testing.T) {
	truncateTables(t)
	for _, product := range []string{"", "global_credit", "enterprise_credit"} {
		require.NoError(t, DB.Create(&TopUp{UserId: 1, TradeNo: common.GetUUID(), ProductType: product, Status: "success"}).Error)
	}
	for market, product := range map[string]string{WalletMarketDomestic: "", WalletMarketGlobal: "global_credit", WalletMarketEnterprise: "enterprise_credit"} {
		var rows []TopUp
		require.NoError(t, scopeUserTopUpMarket(DB.Model(&TopUp{}), market).Find(&rows).Error)
		require.Len(t, rows, 1)
		require.Equal(t, product, rows[0].ProductType)
	}
}

func TestEnterpriseQuotaDataQueriesAreMutuallyExclusive(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&QuotaData{}))
	const uid = 908179
	require.NoError(t, DB.Where("user_id = ?", uid).Delete(&QuotaData{}).Error)
	t.Cleanup(func() { DB.Where("user_id = ?", uid).Delete(&QuotaData{}) })
	for _, market := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		require.NoError(t, DB.Create(&QuotaData{UserID: uid, Market: market, Quota: 100, CreatedAt: 100}).Error)
	}
	for _, market := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		rows, err := GetQuotaDataByUserId(uid, 1, 200, market)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, market, rows[0].Market)
	}
}

func TestEnterpriseTaskReadScope(t *testing.T) {
	for _, stored := range []string{"", WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		task := &Task{PrivateData: TaskPrivateData{WalletMarket: stored}}
		for _, market := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
			require.Equal(t, (stored == WalletMarketEnterprise) == (market == WalletMarketEnterprise), TaskMatchesEnterpriseBoundary(task, market))
		}
	}
}

func TestEnterpriseAdminWalletAndKeyCountsAreSeparate(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&AnalyticsUserAttribution{}))
	user := &User{Username: common.GetUUID(), Password: "password", Quota: 777}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketEnterprise, 333))
	for _, scope := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		require.NoError(t, DB.Create(&Token{UserId: user.Id, Key: common.GetUUID(), SiteScope: scope}).Error)
	}
	views, err := BuildAdminUserViews([]*User{user})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Equal(t, 333, views[0].EnterpriseWallet.Quota)
	require.Equal(t, 777, views[0].DomesticWallet.Quota)
	require.Zero(t, views[0].GlobalWallet.Quota)
	require.EqualValues(t, 1, views[0].EnterpriseKeyCount)
	require.EqualValues(t, 1, views[0].DomesticKeyCount)
	require.EqualValues(t, 1, views[0].GlobalKeyCount)
	var matched []*User
	require.NoError(t, scopeAdminUsersByMarket(DB.Model(&User{}), WalletMarketEnterprise).Find(&matched).Error)
	require.Len(t, matched, 1)
}

func TestEnterpriseTaskListAndCountUsePersistedScope(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&Task{}))
	const uid = 919170
	require.NoError(t, DB.Where("user_id = ?", uid).Delete(&Task{}).Error)
	t.Cleanup(func() { DB.Where("user_id = ?", uid).Delete(&Task{}) })
	for _, market := range []string{WalletMarketDomestic, WalletMarketEnterprise} {
		require.NoError(t, DB.Create(&Task{TaskID: common.GetUUID(), UserId: uid, PrivateData: TaskPrivateData{WalletMarket: market}}).Error)
	}
	for _, market := range []string{WalletMarketDomestic, WalletMarketEnterprise} {
		params := SyncTaskQueryParams{SiteMarket: market}
		rows := TaskGetAllUserTask(uid, 0, 10, params)
		require.Len(t, rows, 1)
		require.Equal(t, market, rows[0].PrivateData.WalletMarket)
		require.EqualValues(t, 1, TaskCountAllUserTask(uid, params))
	}
}

func TestEnterpriseManagedVideoResultStaysOnEnterpriseHost(t *testing.T) {
	task := Task{TaskID: "enterprise-video", PrivateData: TaskPrivateData{WalletMarket: WalletMarketEnterprise, VideoDeliveryState: "pending"}}
	require.Equal(t, "https://enterprise.beefapi.com/v1/videos/enterprise-video/content", task.GetResultURL())
}
