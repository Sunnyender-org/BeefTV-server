package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBizCreditTestDB(t *testing.T) {
	t.Helper()
	prevDB := DB
	prevLogDB := LOG_DB
	prevQuota := common.QuotaPerUnit
	prevPG := common.UsingPostgreSQL
	prevRedis := common.RedisEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&User{},
		&UserWallet{},
		&Log{},
		&TopUp{},
		&BizCreditLot{},
		&BizCreditLotEvent{},
		&BizPartner{},
		&BizPartnerIdentity{},
		&BizPartnerMigration{},
		&BizPartnerNonce{},
	))
	DB = db
	LOG_DB = db
	common.QuotaPerUnit = 500000
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	t.Setenv("BEEFTV_BIZ_EDITION", "true")
	t.Setenv("BEEFTV_BIZ_CREDITS_PER_CNY", "100")
	t.Cleanup(func() {
		DB = prevDB
		LOG_DB = prevLogDB
		common.QuotaPerUnit = prevQuota
		common.UsingPostgreSQL = prevPG
		common.RedisEnabled = prevRedis
	})
}

func TestNextMonthEndShanghai(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	cases := []struct {
		in   time.Time
		want string
	}{
		{time.Date(2026, 12, 26, 10, 0, 0, 0, loc), "2027-01-31 23:59:59"},
		{time.Date(2026, 1, 31, 15, 30, 0, 0, loc), "2026-02-28 23:59:59"},
		{time.Date(2028, 1, 15, 0, 0, 0, 0, loc), "2028-02-29 23:59:59"},
		{time.Date(2026, 3, 1, 0, 0, 0, 0, loc), "2026-04-30 23:59:59"},
	}
	for _, tc := range cases {
		got := time.Unix(common.NextMonthEndShanghai(tc.in), 0).In(loc).Format("2006-01-02 15:04:05")
		require.Equal(t, tc.want, got)
	}
}

func TestBizCreditLotsFIFOExpiryAndRefund(t *testing.T) {
	setupBizCreditTestDB(t)

	user := User{Username: "biz_u1", Password: "hashedpassword", Group: "enterprise", Status: common.UserStatusEnabled, AffCode: "BIZ10001"}
	require.NoError(t, DB.Create(&user).Error)

	// Grant two lots: 100 credits (500,000 quota) expiring sooner, 200 credits expiring later.
	now := time.Now()
	earlyExpiry := now.Add(2 * 24 * time.Hour).Unix()
	laterExpiry := now.Add(40 * 24 * time.Hour).Unix()

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		if err := IncreaseUserQuotaWithBizLotTx(tx, user.Id, WalletMarketEnterprise, 500000, "acme", BizCreditLotSourceTopUp, "ord-early"); err != nil {
			return err
		}
		if err := IncreaseUserQuotaWithBizLotTx(tx, user.Id, WalletMarketEnterprise, 1000000, "acme", BizCreditLotSourceTopUp, "ord-later"); err != nil {
			return err
		}
		return nil
	}))
	require.NoError(t, DB.Model(&BizCreditLot{}).Where("source_ref = ?", "ord-early").Update("expires_at", earlyExpiry).Error)
	require.NoError(t, DB.Model(&BizCreditLot{}).Where("source_ref = ?", "ord-later").Update("expires_at", laterExpiry).Error)

	// Summary reports 300 credits total and 100 expiring soon (within 3 days).
	summary, err := GetBizCreditSummaryForUser(user.Id, now)
	require.NoError(t, err)
	require.Equal(t, int64(300), summary.CreditsBalance)
	require.Equal(t, int64(100), summary.NextExpiringCredits)
	require.Equal(t, earlyExpiry, summary.NextExpiringAt)
	require.True(t, summary.ExpiringSoon)

	// Consume 60 credits (300,000 quota) -> must come from early lot first.
	require.NoError(t, DecreaseUserQuotaStrictForMarket(user.Id, WalletMarketEnterprise, 300000))
	var earlyLot, laterLot BizCreditLot
	require.NoError(t, DB.Where("source_ref = ?", "ord-early").First(&earlyLot).Error)
	require.NoError(t, DB.Where("source_ref = ?", "ord-later").First(&laterLot).Error)
	require.Equal(t, int64(200000), earlyLot.RemainingQuota)
	require.Equal(t, int64(1000000), laterLot.RemainingQuota)

	// Refund 20 credits (100,000 quota) from failed generation -> restores into non-expired lot.
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketEnterprise, 100000))
	summary, err = GetBizCreditSummaryForUser(user.Id, now)
	require.NoError(t, err)
	require.Equal(t, int64(260), summary.CreditsBalance)

	// Force early lot past expiration -> lazy expiry on strict deduction blocks overspend and sweeps remaining early quota.
	require.NoError(t, DB.Model(&BizCreditLot{}).Where("source_ref = ?", "ord-early").Update("expires_at", now.Add(-time.Hour).Unix()).Error)
	err = DecreaseUserQuotaStrictForMarket(user.Id, WalletMarketEnterprise, 1050000) // > 200 remaining credits
	require.ErrorIs(t, err, ErrInsufficientWalletQuota)

	// Sweeper expires the overdue lot and updates wallet to 1,000,000 quota (200 credits).
	usersAffected, expiredQuota, err := ExpireAllDueBizCreditLots(now)
	require.NoError(t, err)
	require.Equal(t, 1, usersAffected)
	require.Equal(t, int64(300000), expiredQuota)

	wallet, err := GetUserWalletForMarket(user.Id, WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 1000000, wallet.Quota)

	// If a task refund arrives when all prior lots are expired, a 24h grace lot preserves it.
	require.NoError(t, DB.Model(&BizCreditLot{}).Where("source_ref = ?", "ord-later").Update("expires_at", now.Add(-time.Hour).Unix()).Error)
	_, _, err = ExpireAllDueBizCreditLots(now)
	require.NoError(t, err)
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketEnterprise, 50000))
	summary, err = GetBizCreditSummaryForUser(user.Id, now)
	require.NoError(t, err)
	require.Equal(t, int64(10), summary.CreditsBalance)
	require.True(t, summary.ExpiringSoon)
}
