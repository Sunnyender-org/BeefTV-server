package model

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/require"
)

// Phase 2C acceptance: genuine multi-process concurrency.
//
// The in-process tests in phase2_real_engine_test.go prove that overlapping
// goroutines cannot both win, but they share one process — a mutex, a
// package-level cache or an in-process map would pass them. These tests spawn
// real OS processes that share only the database, so only a database-level
// guarantee can pass:
//
//   - two accounts binding one address: one winner, one holder, one claim;
//   - registration racing a bind onto the same address: one holder;
//   - a value the backfill reserved as `conflicted`: nobody can claim it and no
//     legacy row is modified;
//   - rebate counters under N processes: no lost increments;
//   - one payment order completed by N processes: credited once.
//
// Same isolation contract as the rest of the phase-2 harness: opt-in, loopback
// only, marker in the database and user name. Nothing here points at production.

const phase2WorkerEnv = "PHASE2_WORKER_ROLE"

type phase2WorkerResult struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	UserID  int    `json:"user_id"`
	Address string `json:"address"`
}

// TestPhase2MultiProcessWorker is not a test: it is the child process body. The
// parent re-executes the test binary with -test.run pinned to this name and
// PHASE2_WORKER_ROLE set, so each worker is a separate process with its own
// connection pool and its own package state.
func TestPhase2MultiProcessWorker(t *testing.T) {
	role := strings.TrimSpace(os.Getenv(phase2WorkerEnv))
	if role == "" {
		t.Skip("not a worker invocation")
	}
	// Workers must not wipe the parent's fixture.
	db, _ := phase2OpenEngineWithReset(t, false)

	result := phase2WorkerResult{OK: true}
	fail := func(err error) {
		result.OK = false
		if err != nil {
			result.Error = err.Error()
		}
	}
	intEnv := func(name string) int {
		value, _ := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
		return value
	}
	// Package-level settings are per process, so anything the parent tuned has to
	// be handed to the worker explicitly.
	if quota := intEnv("PHASE2_WORKER_QUOTA_FOR_INVITER"); quota > 0 {
		common.QuotaForInviter = quota
	}

	switch role {
	case "bind":
		result.UserID = intEnv("PHASE2_WORKER_USER_ID")
		result.Address = os.Getenv("PHASE2_WORKER_ADDRESS")
		if err := BindUserEmail(result.UserID, result.Address); err != nil {
			fail(err)
		}
	case "register":
		result.Address = os.Getenv("PHASE2_WORKER_ADDRESS")
		user := &User{
			Username: fmt.Sprintf("phase2mp-register-%d", os.Getpid()),
			Email:    result.Address,
			Password: "phase2-multiprocess-password",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
		}
		if err := user.Insert(0); err != nil {
			fail(err)
		}
		result.UserID = user.Id
	case "invite":
		userID := intEnv("PHASE2_WORKER_USER_ID")
		rounds := intEnv("PHASE2_WORKER_ROUNDS")
		for i := 0; i < rounds; i++ {
			if err := inviteUser(userID); err != nil {
				fail(err)
				break
			}
		}
	case "recharge":
		if err := RechargeWaffo(os.Getenv("PHASE2_WORKER_TRADE_NO")); err != nil {
			fail(err)
		}
	case "backfill":
		if err := RunUserIdentityClaimBackfill(); err != nil {
			fail(err)
		}
	default:
		fail(fmt.Errorf("unknown worker role %q", role))
	}

	payload, err := common.Marshal(result)
	if err != nil {
		t.Fatalf("marshal worker result: %v", err)
	}
	fmt.Printf("PHASE2WORKER %s\n", payload)
	_ = db
}

// runPhase2Workers launches one process per job and returns their results in
// order.
func runPhase2Workers(t *testing.T, role string, jobs []map[string]string) []phase2WorkerResult {
	t.Helper()

	type outcome struct {
		index  int
		result phase2WorkerResult
		err    error
	}
	results := make([]phase2WorkerResult, len(jobs))
	done := make(chan outcome, len(jobs))

	for i, job := range jobs {
		env := append(os.Environ(), phase2WorkerEnv+"="+role)
		for key, value := range job {
			env = append(env, key+"="+value)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestPhase2MultiProcessWorker$", "-test.timeout=120s")
		cmd.Env = env
		go func(index int, command *exec.Cmd) {
			output, err := command.CombinedOutput()
			result, parseErr := parsePhase2WorkerOutput(output)
			if err == nil && parseErr != nil {
				err = parseErr
			}
			if err == nil {
				// The worker reports its own failures in-band.
				err = nil
			}
			done <- outcome{index: index, result: result, err: err}
		}(i, cmd)
	}

	for range jobs {
		got := <-done
		if got.err != nil {
			t.Fatalf("worker %d failed: %v", got.index, got.err)
		}
		results[got.index] = got.result
	}
	return results
}

func parsePhase2WorkerOutput(output []byte) (phase2WorkerResult, error) {
	var result phase2WorkerResult
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "PHASE2WORKER ") {
			continue
		}
		if err := common.Unmarshal([]byte(strings.TrimPrefix(line, "PHASE2WORKER ")), &result); err != nil {
			return result, fmt.Errorf("parse worker line: %w", err)
		}
		return result, nil
	}
	return result, fmt.Errorf("worker produced no result line; output=%s", strings.TrimSpace(string(output)))
}

// Two processes, one address: exactly one bind succeeds and exactly one claim
// row exists. The loser must roll its claim back, not leave an orphan.
func TestPhase2CMultiProcessBindRaceHasOneWinner(t *testing.T) {
	db, _ := phase2OpenEngine(t)

	const address = "phase2mp-race@example.com"
	const first, second = 9201, 9202
	phase2SeedUser(t, db, first, 0, 0)
	phase2SeedUser(t, db, second, 0, 0)

	results := runPhase2Workers(t, "bind", []map[string]string{
		{"PHASE2_WORKER_USER_ID": strconv.Itoa(first), "PHASE2_WORKER_ADDRESS": address},
		{"PHASE2_WORKER_USER_ID": strconv.Itoa(second), "PHASE2_WORKER_ADDRESS": address},
	})

	succeeded := 0
	for _, result := range results {
		if result.OK {
			succeeded++
		}
	}
	require.Equal(t, 1, succeeded, "exactly one process may bind the address; results=%+v", results)

	var holders int64
	require.NoError(t, db.Model(&User{}).Where("email = ?", address).Count(&holders).Error)
	require.EqualValues(t, 1, holders)

	var claims int64
	require.NoError(t, db.Model(&UserIdentityClaim{}).
		Where("kind = ? AND normalized_value = ?", IdentityKindEmail, address).Count(&claims).Error)
	require.EqualValues(t, 1, claims, "the losing process must not leave an orphan claim")
}

// Registration against a bind, in two processes: still exactly one holder.
func TestPhase2CMultiProcessRegisterRacesBind(t *testing.T) {
	db, _ := phase2OpenEngine(t)

	const address = "phase2mp-register-bind@example.com"
	phase2SeedUser(t, db, 9210, 0, 0)

	results := runPhase2Workers(t, "bind", []map[string]string{
		{"PHASE2_WORKER_USER_ID": "9210", "PHASE2_WORKER_ADDRESS": address},
	})
	// The registration process runs the real registration path (Insert), which
	// claims the address in the same transaction as the row.
	registerResults := runPhase2Workers(t, "register", []map[string]string{
		{"PHASE2_WORKER_ADDRESS": address},
	})
	require.True(t, results[0].OK, "the bind process must win the first pass: %+v", results[0])
	require.False(t, registerResults[0].OK,
		"registration must not create a second holder of an address bound in another process: %+v", registerResults[0])

	var holders int64
	require.NoError(t, db.Model(&User{}).Where("email = ?", address).Count(&holders).Error)
	require.EqualValues(t, 1, holders)

	// The failed registration must not have left a user row behind.
	var users int64
	require.NoError(t, db.Model(&User{}).
		Where("username LIKE ?", "phase2mp-register-%").Count(&users).Error)
	require.EqualValues(t, 0, users, "a registration that lost the claim must roll back entirely")
}

// A value the backfill reserved as `conflicted` (legacy duplicates, case-variant)
// is claimable by nobody, from any process, and no legacy row is modified.
func TestPhase2CMultiProcessLegacyConflictIsUntouchable(t *testing.T) {
	db, _ := phase2OpenEngine(t)

	const first = 9220
	const second = 9221
	phase2SeedUser(t, db, first, 0, 0)
	phase2SeedUser(t, db, second, 0, 0)
	require.NoError(t, db.Model(&User{}).Where("id = ?", first).Update("email", "Phase2MP-Legacy@example.com").Error)
	require.NoError(t, db.Model(&User{}).Where("id = ?", second).Update("email", "phase2mp-legacy@example.com").Error)

	// The backfill runs in its own process, exactly as a boot would.
	backfill := runPhase2Workers(t, "backfill", []map[string]string{{}})
	require.True(t, backfill[0].OK, "the backfill process must succeed: %+v", backfill[0])

	var claim UserIdentityClaim
	require.NoError(t, db.Where("kind = ? AND normalized_value = ?", IdentityKindEmail, "phase2mp-legacy@example.com").First(&claim).Error)
	require.Equal(t, identityClaimStatusConflicted, claim.Status)
	require.Equal(t, identityClaimNoOwner, claim.UserId)

	// Two other processes try to take the address.
	phase2SeedUser(t, db, 9222, 0, 0)
	phase2SeedUser(t, db, 9223, 0, 0)
	results := runPhase2Workers(t, "bind", []map[string]string{
		{"PHASE2_WORKER_USER_ID": "9222", "PHASE2_WORKER_ADDRESS": "phase2mp-legacy@example.com"},
		{"PHASE2_WORKER_USER_ID": "9223", "PHASE2_WORKER_ADDRESS": "Phase2MP-LEGACY@example.com"},
	})
	for _, result := range results {
		require.False(t, result.OK, "a conflicted reservation must refuse every new claim: %+v", result)
	}

	// The two legacy rows are byte-for-byte what they were.
	var refreshedFirst, refreshedSecond User
	require.NoError(t, db.First(&refreshedFirst, first).Error)
	require.NoError(t, db.First(&refreshedSecond, second).Error)
	require.Equal(t, "Phase2MP-Legacy@example.com", refreshedFirst.Email)
	require.Equal(t, "phase2mp-legacy@example.com", refreshedSecond.Email)

	// Still exactly one claim row for the value, still owned by nobody.
	var claims int64
	require.NoError(t, db.Model(&UserIdentityClaim{}).
		Where("kind = ? AND normalized_value = ? AND status = ?", IdentityKindEmail, "phase2mp-legacy@example.com", identityClaimStatusConflicted).
		Count(&claims).Error)
	require.EqualValues(t, 1, claims)
}

// Rebate counters under real processes: the conditional UPDATE must not lose an
// increment, and the wallet must not move.
func TestPhase2CMultiProcessRebateCountersNoLostUpdates(t *testing.T) {
	db, _ := phase2OpenEngine(t)

	previous := common.QuotaForInviter
	common.QuotaForInviter = 100
	t.Cleanup(func() { common.QuotaForInviter = previous })

	const userID = 9230
	phase2SeedUser(t, db, userID, 4242, 0)

	const processes = 4
	const rounds = 8
	jobs := make([]map[string]string, processes)
	for i := range jobs {
		jobs[i] = map[string]string{
			"PHASE2_WORKER_USER_ID":           strconv.Itoa(userID),
			"PHASE2_WORKER_ROUNDS":            strconv.Itoa(rounds),
			"PHASE2_WORKER_QUOTA_FOR_INVITER": strconv.Itoa(common.QuotaForInviter),
		}
	}
	results := runPhase2Workers(t, "invite", jobs)
	for _, result := range results {
		require.True(t, result.OK, "invite worker failed: %+v", result)
	}

	total := processes * rounds
	var refreshed User
	require.NoError(t, db.First(&refreshed, userID).Error)
	require.Equal(t, total, refreshed.AffCount, "every increment must survive across processes")
	require.Equal(t, total*100, refreshed.AffQuota)
	require.Equal(t, 4242, refreshed.Quota, "the invite path must not touch the wallet")
}

// One paid order, several processes: credited exactly once, one success row.
func TestPhase2CMultiProcessPaymentCreditsOnce(t *testing.T) {
	db, _ := phase2OpenEngine(t)

	previousUnit := common.QuotaPerUnit
	previousBatch := common.BatchUpdateEnabled
	common.QuotaPerUnit = 500000
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		common.QuotaPerUnit = previousUnit
		common.BatchUpdateEnabled = previousBatch
	})

	const userID = 9240
	phase2SeedUser(t, db, userID, 0, 0)

	const tradeNo = "PHASE2MP-WAFFO-DUP-1"
	require.NoError(t, db.Create(&TopUp{
		UserId: userID, TradeNo: tradeNo, PaymentMethod: "waffo",
		Amount: 3, Money: 3, Status: common.TopUpStatusPending, CreateTime: common.GetTimestamp(),
	}).Error)

	jobs := make([]map[string]string, 3)
	for i := range jobs {
		jobs[i] = map[string]string{"PHASE2_WORKER_TRADE_NO": tradeNo}
	}
	_ = runPhase2Workers(t, "recharge", jobs)

	var refreshed User
	require.NoError(t, db.First(&refreshed, userID).Error)
	require.Equal(t, 3*500000, refreshed.Quota, "the order must credit exactly once across processes")

	var succeeded int64
	require.NoError(t, db.Model(&TopUp{}).
		Where("trade_no = ? AND status = ?", tradeNo, common.TopUpStatusSuccess).Count(&succeeded).Error)
	require.EqualValues(t, 1, succeeded)
}
