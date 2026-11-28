package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestAdminRefundKeysAreScopedToTheirOrder(t *testing.T) {
	resetAffiliateMarketTables(t)
	require.NoError(t, DB.AutoMigrate(&AffiliateAdminRefundFact{}))
	inviter, invitee := createAffiliatePair(t, "refund-key-scope")
	for i := 0; i < 2; i++ {
		order := &TopUp{
			UserId: invitee.Id, Amount: 20, Money: 20,
			TradeNo:       fmt.Sprintf("refund-key-scope-%d", i),
			PaymentMethod: "wxpay", ProductType: TopUpProductTypeEnterpriseCredit,
			Status: common.TopUpStatusPending,
		}
		require.NoError(t, order.Insert())
		require.NoError(t, ManualCompleteTopUp(order.TradeNo))
		result, err := RecordAdminAffiliateRefundFact(inviter.Id, order.TradeNo, 10, "Refund confirmed", "same-reference-per-order-0916")
		require.NoError(t, err)
		require.False(t, result.Replayed)
		var freeze AffiliateOrderFreeze
		require.NoError(t, DB.Where("top_up_id = ?", order.Id).First(&freeze).Error)
		require.EqualValues(t, 500_000, freeze.ReversedQuota, "another order using its own same request key must still reverse commission")
	}
	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, balance.AffQuota)
}

func TestEnterpriseAffiliateUSDEquivalentUsesSummaryFX(t *testing.T) {
	resetAffiliateMarketTables(t)
	previous := common.QuotaPerUnit
	common.QuotaPerUnit = 100
	t.Cleanup(func() { common.QuotaPerUnit = previous })
	require.NoError(t, DB.Create(&AffiliateWithdrawal{
		UserId: 1, AdminId: 1, Market: WalletMarketEnterprise,
		Amount: 700, Status: AffiliateWithdrawalStatusCompleted,
	}).Error)
	summary, err := businessAffiliateSummary(7)
	require.NoError(t, err)
	enterprise := summary.Markets[WalletMarketEnterprise]
	require.Equal(t, "CNY", enterprise.Currency)
	require.EqualValues(t, 700, enterprise.WithdrawnQuota)
	require.InDelta(t, 1, enterprise.WithdrawnUSDEquivalent, 0.000001)
	require.Zero(t, summary.WithdrawnQuota, "legacy domestic projection stays domestic")
}

func TestAdminRefundRejectsAmountsThatOverflowMinorUnits(t *testing.T) {
	_, err := currencyMinorFromAmount(1e18)
	require.Error(t, err)
}
