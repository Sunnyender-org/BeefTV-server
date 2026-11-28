package model

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// openDryRunDialects returns MySQL/PostgreSQL handles that render SQL without a
// reachable server. Funding row locks can only be verified this way locally:
// the SQLite test database drops FOR UPDATE entirely, and no MySQL/PostgreSQL
// instance is part of this verification, so the cross-database claim is scoped
// to rendered SQL, not to a live multi-replica run.
func openDryRunDialects(t *testing.T) map[string]*gorm.DB {
	t.Helper()
	handles := map[string]*gorm.DB{}

	my, err := gorm.Open(
		mysql.New(mysql.Config{DSN: "user:pass@tcp(127.0.0.1:3306)/beefapi", SkipInitializeWithVersion: true}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true},
	)
	require.NoError(t, err)
	handles["mysql"] = my

	pg, err := gorm.Open(
		postgres.Open("host=127.0.0.1 user=beefapi password=beefapi dbname=beefapi port=5432 sslmode=disable"),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true},
	)
	require.NoError(t, err)
	handles["postgres"] = pg
	return handles
}

// TestLegacyQueryOptionRendersNoRowLock documents the root cause: the pattern
// the funding transactions used before this change never emitted FOR UPDATE.
func TestLegacyQueryOptionRendersNoRowLock(t *testing.T) {
	for dialect, db := range openDryRunDialects(t) {
		t.Run(dialect, func(t *testing.T) {
			statement := db.Session(&gorm.Session{DryRun: true}).
				Set("gorm:query_option", "FOR UPDATE").
				Where("trade_no = ?", "WAFFO-1").
				First(&TopUp{}).Statement
			require.NotContains(t, strings.ToUpper(statement.SQL.String()), "FOR UPDATE",
				"gorm:query_option is a GORM v1 setting and is inert under GORM v2")
		})
	}
}

// TestFundingRowLockRendersForUpdatePerDialect pins the replacement helper to
// the behaviour the funding paths rely on.
func TestFundingRowLockRendersForUpdatePerDialect(t *testing.T) {
	for dialect, db := range openDryRunDialects(t) {
		t.Run(dialect, func(t *testing.T) {
			statement := forUpdateTx(db.Session(&gorm.Session{DryRun: true})).
				Where("trade_no = ?", "WAFFO-1").
				First(&TopUp{}).Statement
			sql := statement.SQL.String()
			require.Contains(t, strings.ToUpper(sql), "FOR UPDATE")
			// The CAS predicate must survive the lock: the lock serialises
			// writers, the predicate keeps the state check honest on the
			// databases (and on SQLite) where the lock is absent.
			require.Contains(t, sql, "trade_no")
		})
	}

	t.Run("sqlite drops the clause and keeps the predicate", func(t *testing.T) {
		statement := forUpdateTx(DB.Session(&gorm.Session{DryRun: true})).
			Where("trade_no = ?", "WAFFO-1").
			First(&TopUp{}).Statement
		sql := strings.ToUpper(statement.SQL.String())
		require.NotContains(t, sql, "FOR UPDATE", "SQLite has no row-level locking")
		require.Contains(t, statement.SQL.String(), "trade_no")
	})
}

func TestForUpdateTxToleratesNilTransaction(t *testing.T) {
	require.Nil(t, forUpdateTx(nil))
}

// TestNoLegacyQueryOptionRowLocksRemain is the executable repo rule: the inert
// GORM v1 pattern must not come back into the model layer.
func TestNoLegacyQueryOptionRowLocksRemain(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)

	var offenders []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(".", name))
		require.NoError(t, err)
		if strings.Contains(string(content), `.Set("gorm:query_option"`) {
			offenders = append(offenders, name)
		}
	}
	require.Empty(t, offenders,
		"funding reads must use forUpdateTx/clause.Locking; gorm:query_option is inert: %v", offenders)
}

// TestWaffoTopUpCompletionCreditsExactlyOnce drives the real funding path on
// SQLite: the transaction's pending-status check plus the atomic quota UPDATE
// must keep a repeated completion from crediting twice, and a second call must
// be a no-op.
func TestWaffoTopUpCompletionCreditsExactlyOnce(t *testing.T) {
	truncateTables(t)

	user := &User{Id: 9201, Username: "funding-lock-user", AffCode: "funding-lock-user", Quota: 0, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(user).Error)

	const tradeNo = "WAFFO-LOCK-CAS-1"
	order := &TopUp{
		UserId:        user.Id,
		TradeNo:       tradeNo,
		PaymentMethod: "waffo",
		Amount:        3,
		Money:         3,
		Status:        common.TopUpStatusPending,
		CreateTime:    common.GetTimestamp(),
	}
	require.NoError(t, DB.Create(order).Error)

	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })

	previousBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() { common.BatchUpdateEnabled = previousBatch })

	require.NoError(t, RechargeWaffo(tradeNo))
	require.NoError(t, RechargeWaffo(tradeNo), "a repeated completion must stay idempotent")

	var refreshed User
	require.NoError(t, DB.First(&refreshed, user.Id).Error)
	require.Equal(t, 3*500000, refreshed.Quota, "the order must credit exactly once")

	var completed TopUp
	require.NoError(t, DB.Where("trade_no = ?", tradeNo).First(&completed).Error)
	require.Equal(t, common.TopUpStatusSuccess, completed.Status)
}

// TestWaffoTopUpCompletionUnderConcurrencyCreditsAtMostOnce runs the same
// completion concurrently. On SQLite the row lock is unavailable, so this
// asserts the CAS/status guard alone is enough for the local database, and it
// tolerates SQLITE_BUSY surfacing from concurrent writers.
func TestWaffoTopUpCompletionUnderConcurrencyCreditsAtMostOnce(t *testing.T) {
	truncateTables(t)

	user := &User{Id: 9202, Username: "funding-lock-concurrent", AffCode: "funding-lock-concurrent", Quota: 0, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(user).Error)

	const tradeNo = "WAFFO-LOCK-CAS-2"
	order := &TopUp{
		UserId:        user.Id,
		TradeNo:       tradeNo,
		PaymentMethod: "waffo",
		Amount:        2,
		Money:         2,
		Status:        common.TopUpStatusPending,
		CreateTime:    common.GetTimestamp(),
	}
	require.NoError(t, DB.Create(order).Error)

	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })
	previousBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() { common.BatchUpdateEnabled = previousBatch })

	workers := 4
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			_ = RechargeWaffo(tradeNo)
		}()
	}
	wg.Wait()

	var refreshed User
	require.NoError(t, DB.First(&refreshed, user.Id).Error)
	require.Equal(t, 2*500000, refreshed.Quota,
		"concurrent completions of one order must credit exactly once")

	var succeeded int64
	require.NoError(t, DB.Model(&TopUp{}).Where("trade_no = ? AND status = ?", tradeNo, common.TopUpStatusSuccess).Count(&succeeded).Error)
	require.EqualValues(t, 1, succeeded)
}
