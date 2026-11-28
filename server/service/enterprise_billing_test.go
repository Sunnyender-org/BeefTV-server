package service

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestEnterpriseNeverBorrowsDomesticWalletOrSubscription(t *testing.T) {
	mcSetup(t)
	mcSetFlag(t, true)
	mcSetPoolMode(t, "on", nil)
	uid := mcCreateUser(t, 10000)
	plan := mcCreateDailyPlan(t, 10000)
	sub := mcCreateActiveSub(t, uid, plan, 10000, 0, time.Now().Unix()+3600)
	info := mcRelayInfo(uid, "enterprise-no-borrow")
	info.WalletMarket = model.WalletMarketEnterprise
	require.NotNil(t, PreConsumeBilling(mcCtx(), 100, info))
	require.Equal(t, 10000, mcUserQuota(t, uid))
	require.EqualValues(t, 0, mcSub(t, sub).AmountUsed)
	require.NoError(t, model.IncreaseUserQuotaForMarket(uid, model.WalletMarketEnterprise, 500))
	require.Nil(t, PreConsumeBilling(mcCtx(), 100, info))
	require.NoError(t, info.Billing.Settle(60))
	require.NoError(t, info.Billing.Settle(60))
	q, err := model.GetUserQuotaForMarket(uid, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 440, q)
	require.Equal(t, 10000, mcUserQuota(t, uid))
	require.EqualValues(t, 0, mcSub(t, sub).AmountUsed)
}

func TestEnterpriseQuotaErrorUsesCNY(t *testing.T) {
	require.Equal(t, "¥0.000000", formatWalletQuota(model.WalletMarketEnterprise, 0))
	require.Equal(t, "¥10.000000", formatWalletQuota(model.WalletMarketEnterprise, 5000000))
	require.Equal(t, "$10.000000", formatWalletQuota(model.WalletMarketGlobal, 5000000))
}
