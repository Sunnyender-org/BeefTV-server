package model

import (
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// An external transaction holds the order until both independent connections
// are waiting in PostgreSQL. Without SELECT FOR UPDATE, both read pending and
// wait on their UPDATE instead, then both credit the buyer after release.
func TestManualCompleteTopUpFirstCompletionConcurrentPostgreSQL(t *testing.T) {
	dsn := os.Getenv("AFFILIATE_MANUAL_TOPUP_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set AFFILIATE_MANUAL_TOPUP_POSTGRES_DSN for the dedicated PostgreSQL test database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = sqlDB.Close() })
	var databaseName string
	require.NoError(t, db.Raw("SELECT current_database()").Scan(&databaseName).Error)
	require.Equal(t, "affiliate_manual_concurrency_test", databaseName,
		"refuse to modify anything except the dedicated test database")
	previousDB, previousLogDB := DB, LOG_DB
	previousSQLite, previousMySQL, previousPostgreSQL := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	DB, LOG_DB = db, db
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = false, false, true
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = previousSQLite, previousMySQL, previousPostgreSQL
	})
	previousUnit, previousRate := common.QuotaPerUnit, common.QuotaForInviterRateEnterprise
	common.QuotaPerUnit, common.QuotaForInviterRateEnterprise = 500_000, 0.1
	t.Cleanup(func() { common.QuotaPerUnit, common.QuotaForInviterRateEnterprise = previousUnit, previousRate })
	tables := []interface{}{&User{}, &UserWallet{}, &TopUp{}, &Log{}, &AffiliateWallet{},
		&AffiliateRateOverride{}, &AffiliateOrderFreeze{}, &AffiliateAward{}, &AffiliateLedger{}}
	require.NoError(t, db.AutoMigrate(tables...))
	for _, table := range tables {
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Unscoped().Delete(table).Error)
	}
	inviter, invitee := createAffiliatePair(t, "pg-manual-first")
	order := &TopUp{UserId: invitee.Id, Amount: 20, Money: 20, TradeNo: "pg-manual-first",
		PaymentMethod: "alipay", ProductType: TopUpProductTypeEnterpriseCredit, Status: common.TopUpStatusPending}
	require.NoError(t, order.Insert())

	blocker := db.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	var locked TopUp
	require.NoError(t, blocker.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, order.Id).Error)
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { results <- ManualCompleteTopUp(order.TradeNo) }()
	}
	ready := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int64
		err = db.Raw("SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0").Scan(&waiting).Error
		if err != nil || waiting >= 2 {
			ready = err == nil
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Always release the blocker before assertions so a failed readiness check
	// cannot leave workers waiting on a lock while globals are restored.
	require.NoError(t, blocker.Commit().Error)
	for i := 0; i < 2; i++ {
		select {
		case workerErr := <-results:
			require.NoError(t, workerErr)
		case <-time.After(15 * time.Second):
			t.Fatal("manual completion worker did not finish")
		}
	}
	require.NoError(t, err)
	require.True(t, ready, "both connections must contend before releasing the order")
	var wallet UserWallet
	require.NoError(t, db.Where("user_id = ? AND market = ?", invitee.Id, WalletMarketEnterprise).First(&wallet).Error)
	require.EqualValues(t, 20*common.QuotaPerUnit, wallet.Quota, "buyer must receive exactly one credit")
	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 2*common.QuotaPerUnit, balance.AffQuota, "inviter must receive exactly one award")
	var awards int64
	require.NoError(t, db.Model(&AffiliateAward{}).Where("top_up_id = ?", order.Id).Count(&awards).Error)
	require.EqualValues(t, 1, awards)
	var completed TopUp
	require.NoError(t, db.First(&completed, order.Id).Error)
	require.Equal(t, common.TopUpStatusSuccess, completed.Status)
}
