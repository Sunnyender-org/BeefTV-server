package model

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Phase 2C: real-engine concurrency verification.
//
// SQLite serialises every statement on the single test connection and its driver
// drops SELECT ... FOR UPDATE, so a race that matters in production can look
// clean there. These tests run only against an explicitly provided real
// engine — a throwaway instance, never production — and are skipped otherwise,
// so the ordinary `go test` run is unaffected.
//
// Isolation contract: the caller must point the DSN at a disposable database
// whose name carries the phase-2 marker. Anything else is refused, so a
// misconfigured environment cannot run this file against a real dataset.
// The opt-in and DSN policy live in phase2_dsn_guard.go and are evaluated before
// any connection is opened. MySQL has no caller here, so no MySQL coverage is
// claimed.
func phase2OpenEngine(t *testing.T) (*gorm.DB, string) {
	return phase2OpenEngineWithReset(t, true)
}

// phase2SelectedEngine resolves which real engine the run targets. Both DSNs may
// be present; the explicit selector wins, otherwise PostgreSQL.
func phase2SelectedEngine(t *testing.T) (string, string) {
	t.Helper()
	switch strings.ToLower(strings.TrimSpace(os.Getenv(phase2EngineEnv))) {
	case "mysql":
		dsn := strings.TrimSpace(os.Getenv(phase2DSNMySQL))
		if dsn == "" {
			t.Skipf("%s=mysql but %s is not set", phase2EngineEnv, phase2DSNMySQL)
		}
		return "mysql", dsn
	case "postgres", "":
		dsn := strings.TrimSpace(os.Getenv(phase2DSNPostgres))
		if dsn == "" {
			t.Skipf("%s not set; real-engine phase-2 verification is opt-in", phase2DSNPostgres)
		}
		return "postgres", dsn
	default:
		t.Fatalf("%s must be postgres or mysql", phase2EngineEnv)
		return "", ""
	}
}

// phase2OpenEngineWithReset opens the isolated engine. reset=false is used by the
// multi-process workers, which must not wipe the fixture the parent set up.
func phase2OpenEngineWithReset(t *testing.T, reset bool) (*gorm.DB, string) {
	t.Helper()

	if strings.TrimSpace(os.Getenv(phase2OptInEnv)) != "1" {
		t.Skipf("%s must be exactly 1; real-engine phase-2 verification is opt-in", phase2OptInEnv)
	}
	engine, dsn := phase2SelectedEngine(t)

	// Pure validation. A reject here cannot have touched a server.
	target, err := parsePhase2DSN(engine, dsn)
	require.NoError(t, err, "DSN rejected by the phase-2 isolation policy")
	t.Logf("isolated target: %s", target.SafeSummary())

	var dialector gorm.Dialector
	switch engine {
	case "mysql":
		dialector = mysql.Open(dsn)
	default:
		dialector = postgres.Open(dsn)
	}
	db, err := gorm.Open(dialector, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	// The point of this file is genuine overlap, so the pool must allow it.
	sqlDB.SetMaxOpenConns(12)

	previousDB, previousLogDB := DB, LOG_DB
	previousSQLite, previousMySQL, previousPostgreSQL := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	previousRedis := common.RedisEnabled
	DB, LOG_DB = db, db
	common.UsingSQLite = false
	common.UsingMySQL = engine == "mysql"
	common.UsingPostgreSQL = engine == "postgres"
	common.RedisEnabled = false

	require.NoError(t, db.AutoMigrate(
		&User{}, &UserWallet{}, &Token{}, &Log{}, &Channel{}, &TopUp{},
		&AffiliateTransfer{}, &AffiliateWallet{}, &AffiliateRateOverride{},
		&PaymentEvent{}, &AnalyticsUserAttribution{}, &AnalyticsEvent{},
		// Identity uniqueness: the claim table and its activation gate are part of
		// what these tests exercise, so they must exist on the isolated engine.
		&UserIdentityClaim{}, &UserIdentityBackfillState{},
	))
	// Run the same claim-key migration a boot runs. The isolated instance is a
	// long-lived container, so a table created by an earlier build's AutoMigrate can
	// still carry the old collation-dependent unique index; this is exactly the
	// upgrade path an environment that ran an intermediate build would take, and the
	// tests below assert its result rather than assuming a fresh table.
	require.NoError(t, ensureUserIdentityClaimKey())

	// Start from a clean slate inside the isolated database.
	if reset {
		for _, table := range []string{"affiliate_transfers", "top_ups", "users", "user_identity_claims", "user_identity_backfill_state"} {
			require.NoError(t, db.Exec("DELETE FROM "+table).Error)
		}
	}

	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = previousSQLite, previousMySQL, previousPostgreSQL
		common.RedisEnabled = previousRedis
		_ = sqlDB.Close()
	})
	return db, target.engine
}

func phase2SeedUser(t *testing.T, db *gorm.DB, id int, quota, affQuota int) {
	t.Helper()
	user := &User{
		Id:       id,
		Username: fmt.Sprintf("phase2-user-%d", id),
		AffCode:  fmt.Sprintf("phase2-code-%d", id),
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Quota:    quota,
		AffQuota: affQuota,
	}
	require.NoError(t, db.Create(user).Error)
}

// The affiliate transfer must debit the affiliate balance exactly once even when
// several callers race, and must credit the wallet exactly once.
func TestPhase2CRealEngineAffiliateTransferIsSingleWinner(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)
	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 1000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })

	const userId = 8801
	phase2SeedUser(t, db, userId, 0, 5000)

	const workers = 8
	var wg sync.WaitGroup
	wg.Add(workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		go func(index int) {
			defer wg.Done()
			u := &User{Id: userId}
			_, err := u.TransferAffQuotaToQuota(5000)
			errs[index] = err
		}(i)
	}
	wg.Wait()

	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
		}
	}
	require.Equal(t, 1, succeeded, "exactly one concurrent transfer may win")

	var refreshed User
	require.NoError(t, db.First(&refreshed, userId).Error)
	require.Zero(t, refreshed.AffQuota, "affiliate balance must not go negative")
	require.Equal(t, 5000, refreshed.Quota, "wallet credited exactly once")

	// Exactly one transfer ledger row for the one successful move.
	var ledger int64
	require.NoError(t, db.Model(&AffiliateTransfer{}).Where("user_id = ?", userId).Count(&ledger).Error)
	require.EqualValues(t, 1, ledger, "one successful move must leave exactly one ledger row")

	// A rejected move must leave the balance and the ledger untouched.
	rejecter := &User{Id: userId}
	_, err := rejecter.TransferAffQuotaToQuota(5000)
	require.Error(t, err, "the second move must be rejected")
	require.NoError(t, db.First(&refreshed, userId).Error)
	require.Zero(t, refreshed.AffQuota)
	require.Equal(t, 5000, refreshed.Quota, "a rejected move must not credit again")
	var ledgerAfter int64
	require.NoError(t, db.Model(&AffiliateTransfer{}).Where("user_id = ?", userId).Count(&ledgerAfter).Error)
	require.EqualValues(t, 1, ledgerAfter, "a rejected move must not add a ledger row")
}

// The committed move must invalidate the user cache, so the next read rebuilds
// from the database instead of serving the pre-move balance. The engine run has
// Redis disabled, so this drives the real invalidation call against miniredis.
func TestPhase2CRealEngineTransferInvalidatesTheUserCache(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 1000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })

	const userId = 8805
	phase2SeedUser(t, db, userId, 0, 5000)

	// A live Redis entry with the pre-move balance.
	mr := enableTestRedis(t)
	require.NoError(t, populateUserCache(User{Id: userId, Username: "phase2-cache", Quota: 0, Status: common.UserStatusEnabled, Group: "default"}))
	cacheKey := getUserCacheKey(userId)
	require.True(t, mr.Exists(cacheKey), "precondition: a cache entry exists")
	// Pin the primitive itself against the same key and the same client the
	// move path uses, so a later failure cannot be blamed on a key mismatch or
	// on a second Redis client.
	require.NoError(t, populateUserCache(User{Id: userId, Username: "phase2-cache", Quota: 0, Status: common.UserStatusEnabled, Group: "default"}))
	require.NoError(t, InvalidateUserCache(userId))
	require.False(t, mr.Exists(cacheKey), "the invalidation primitive must delete the live user hash")

	require.NoError(t, populateUserCache(User{Id: userId, Username: "phase2-cache", Quota: 0, Status: common.UserStatusEnabled, Group: "default"}))
	require.True(t, mr.Exists(cacheKey))

	mover := &User{Id: userId}
	_, err := mover.TransferAffQuotaToQuota(5000)
	require.NoError(t, err)

	// The stale-balance contract, not merely "the key is gone".
	//
	// The move's own reward-notice path reads the account back through
	// GetUserCache, so after the invalidation a miss legitimately repopulates the
	// hash from the post-commit row (populateUserCache is only correct for that
	// authoritative refill). Asserting absence would therefore fail on correct
	// code. What must never happen is the *pre-move* balance surviving: if the
	// move did not invalidate, the reward path's read would hit the existing
	// entry and the stale 0 would still be served here.
	if mr.Exists(cacheKey) {
		cached := mr.HGet(cacheKey, "Quota")
		require.Equal(t, "5000", cached,
			"a live cache entry must carry the committed balance, never the pre-move one")
	}
	readBack, err := GetUserCache(userId)
	require.NoError(t, err)
	require.Equal(t, 5000, readBack.Quota,
		"a cached read after the committed move must not serve the pre-move balance")

	// The runtime state the invalidation depends on, asserted rather than
	// assumed: the client miniredis is backing is the package-global one and
	// Redis reads as enabled inside this test.
	require.True(t, common.RedisEnabled, "the invalidation path is a no-op without Redis")
	require.NotNil(t, common.RDB)

	// Why a live entry can legitimately exist after the invalidation, measured
	// instead of inferred: the move's own reward-notice path reads the account
	// back through GetUserCache (RecordLog -> GetUsernameById -> GetUserCache), so
	// a miss refills the hash asynchronously from the post-commit row. Drive that
	// exact chain and watch the same key come back carrying the committed value.
	require.NoError(t, InvalidateUserCache(userId))
	require.False(t, mr.Exists(cacheKey), "precondition: the key is gone before the refill")

	RecordLog(userId, LogTypeSystem, "phase2-cache-refill-probe")
	require.Eventually(t, func() bool { return mr.Exists(cacheKey) }, 3*time.Second, 20*time.Millisecond,
		"the read-through path must repopulate the hash from the database")
	refilled := mr.HGet(cacheKey, "Quota")
	require.Equal(t, "5000", refilled,
		"the refill must carry the committed balance: populateUserCache is only correct for an authoritative read")
}

func TestPhase2CRealEngineInviteCountersAtomic(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)
	previous := common.QuotaForInviter
	common.QuotaForInviter = 100
	t.Cleanup(func() { common.QuotaForInviter = previous })

	const userId = 8802
	phase2SeedUser(t, db, userId, 4242, 0)

	const workers = 12
	const perWorker = 5
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				_ = inviteUser(userId)
			}
		}()
	}
	wg.Wait()

	total := workers * perWorker
	var refreshed User
	require.NoError(t, db.First(&refreshed, userId).Error)
	require.Equal(t, total, refreshed.AffCount)
	require.Equal(t, total*100, refreshed.AffQuota)
	require.Equal(t, 4242, refreshed.Quota, "invite path must not touch the wallet")
}

// Two accounts racing for the same address must produce exactly one binding.
//
// The earlier version released both goroutines without a barrier and ran one
// round, so a pass could just mean the scheduler serialised them (only one
// record-not-found SELECT was observed). This uses a start barrier and several
// rounds, and asserts exactly one success each round -- not "at most one".
func TestPhase2CRealEngineBindEmailRace(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const rounds = 6
	for round := 0; round < rounds; round++ {
		base := 8900 + round*10
		phase2SeedUser(t, db, base, 0, 0)
		phase2SeedUser(t, db, base+1, 0, 0)

		address := fmt.Sprintf("phase2-race-%d@example.com", round)
		targets := []int{base, base + 1}

		var ready sync.WaitGroup
		start := make(chan struct{})
		// done is the completion barrier. The earlier revision only waited on
		// `ready`, then waited on an empty WaitGroup, so it read `errs` before
		// either goroutine had written and counted holders before either UPDATE
		// landed -- which is why it could observe 0 holders with "no errors".
		done := make(chan struct{}, len(targets))
		ready.Add(len(targets))
		errs := make([]error, len(targets))
		for i := range targets {
			go func(index int) {
				defer func() { done <- struct{}{} }()
				ready.Done()
				<-start // barrier: both goroutines are inside before either inserts
				errs[index] = BindUserEmail(targets[index], address)
			}(i)
		}
		ready.Wait()
		close(start)
		for range targets {
			<-done // the writes are committed before anything is asserted
		}

		succeeded := 0
		for _, err := range errs {
			if err == nil {
				succeeded++
			}
		}
		var holders int64
		require.NoError(t, db.Model(&User{}).Where("email = ?", address).Count(&holders).Error)
		require.EqualValues(t, 1, holders, "round %d: exactly one account may hold the address; errors=%v", round, errs)
		require.Equal(t, 1, succeeded, "round %d: exactly one bind may report success", round)
	}
}

// Negative control: without the unique key the same barrier race can produce two
// holders, which is what proves the test above is sensitive to enforcement
// rather than to scheduling.
func TestPhase2CRealEngineBindRaceNegativeControl(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const address = "phase2-negative@example.com"
	phase2SeedUser(t, db, 8990, 0, 0)
	phase2SeedUser(t, db, 8991, 0, 0)

	// Deliberately unguarded read-then-write, i.e. what the code does if the
	// unique key is missing.
	unguarded := func(id int) error {
		var conflict User
		err := db.Unscoped().Where("email = ? AND id <> ?", address, id).First(&conflict).Error
		if err == nil {
			return fmt.Errorf("taken")
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return db.Model(&User{}).Where("id = ?", id).Update("email", address).Error
	}

	doubleHold := false
	for round := 0; round < 8 && !doubleHold; round++ {
		require.NoError(t, db.Model(&User{}).Where("email = ?", address).Update("email", "").Error)
		start := make(chan struct{})
		var ready sync.WaitGroup
		ready.Add(2)
		var wg sync.WaitGroup
		wg.Add(2)
		for _, id := range []int{8990, 8991} {
			go func(userID int) {
				defer wg.Done()
				ready.Done()
				<-start
				_ = unguarded(userID)
			}(id)
		}
		ready.Wait()
		close(start)
		wg.Wait()

		var holders int64
		require.NoError(t, db.Model(&User{}).Where("email = ?", address).Count(&holders).Error)
		if holders > 1 {
			doubleHold = true
		}
	}
	require.True(t, doubleHold,
		"the control must be able to produce two holders; otherwise the guarded test proves nothing")
}

// A duplicate payment notification for the same order must credit once.
func TestPhase2CRealEngineDuplicateTopUpCreditsOnce(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	previousBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		common.QuotaPerUnit = previousUnit
		common.BatchUpdateEnabled = previousBatch
	})

	const userId = 8821
	phase2SeedUser(t, db, userId, 0, 0)

	const tradeNo = "PHASE2-WAFFO-DUP-1"
	require.NoError(t, db.Create(&TopUp{
		UserId: userId, TradeNo: tradeNo, PaymentMethod: "waffo",
		Amount: 3, Money: 3, Status: common.TopUpStatusPending, CreateTime: common.GetTimestamp(),
	}).Error)

	const workers = 4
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
	require.NoError(t, db.First(&refreshed, userId).Error)
	require.Equal(t, 3*500000, refreshed.Quota, "the order must credit exactly once")

	var succeeded int64
	require.NoError(t, db.Model(&TopUp{}).Where("trade_no = ? AND status = ?", tradeNo, common.TopUpStatusSuccess).Count(&succeeded).Error)
	require.EqualValues(t, 1, succeeded)

	// This calls model.RechargeWaffo directly, so the controller's in-memory
	// LockOrder is not in play: the single credit above is the database
	// transaction (row lock on the order plus the pending-status guard).
	// A further sequential completion must also be a no-op.
	require.NoError(t, RechargeWaffo(tradeNo))
	var after User
	require.NoError(t, db.First(&after, userId).Error)
	require.Equal(t, 3*500000, after.Quota, "a repeated completion must not credit again")
}

// The generic profile write must not restore a concurrently spent balance, on a
// real engine where the read and the write are genuinely separate connections.
func TestPhase2CRealEngineUpdateDoesNotRestoreSpentQuota(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const userId = 8831
	phase2SeedUser(t, db, userId, 1000, 0)

	stale := &User{Id: userId}
	require.NoError(t, db.First(stale, userId).Error)

	require.NoError(t, db.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"quota": 400, "used_quota": 600, "request_count": 7,
	}).Error)

	stale.Username = "phase2-renamed"
	require.NoError(t, stale.Update(false))

	var refreshed User
	require.NoError(t, db.First(&refreshed, userId).Error)
	require.Equal(t, 400, refreshed.Quota)
	require.Equal(t, 600, refreshed.UsedQuota)
	require.Equal(t, 7, refreshed.RequestCount)
	require.Equal(t, "phase2-renamed", refreshed.Username)
}
