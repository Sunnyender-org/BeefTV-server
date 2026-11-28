package model

import (
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedTestUser inserts a User row with the given quota for the strict/capped
// guard tests. Each test must use a unique id to avoid leaking state across
// table-driven cases (the package-level TestMain shares a single DB).
func seedTestUser(t *testing.T, id int, quota int) *User {
	t.Helper()
	u := &User{
		Id:       id,
		Username: "guard-test-user",
		Status:   1,
		Quota:    quota,
	}
	require.NoError(t, DB.Create(u).Error)
	t.Cleanup(func() { DB.Exec("DELETE FROM users WHERE id = ?", id) })
	return u
}

func currentQuota(t *testing.T, id int) int {
	t.Helper()
	var u User
	require.NoError(t, DB.Select("quota").Where("id = ?", id).First(&u).Error)
	return u.Quota
}

func TestDecreaseUserQuotaStrict_Sufficient(t *testing.T) {
	seedTestUser(t, 8001, 500)
	require.NoError(t, DecreaseUserQuotaStrict(8001, 200))
	assert.Equal(t, 300, currentQuota(t, 8001))
}

func TestDecreaseUserQuotaStrict_ExactlyZero(t *testing.T) {
	seedTestUser(t, 8002, 500)
	require.NoError(t, DecreaseUserQuotaStrict(8002, 500))
	assert.Equal(t, 0, currentQuota(t, 8002))
}

func TestDecreaseUserQuotaStrict_Insufficient(t *testing.T) {
	seedTestUser(t, 8003, 100)
	err := DecreaseUserQuotaStrict(8003, 200)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInsufficientWalletQuota))
	assert.Equal(t, 100, currentQuota(t, 8003), "quota must not be debited on a rejected strict decrement")
}

func TestDecreaseUserQuotaStrict_FromNegative(t *testing.T) {
	// Pre-existing negative balance from legacy data (or admin manual
	// subtract). Strict deduction should refuse — caller will surface a
	// 402 instead of driving the balance more negative.
	seedTestUser(t, 8004, -100)
	err := DecreaseUserQuotaStrict(8004, 50)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInsufficientWalletQuota))
	assert.Equal(t, -100, currentQuota(t, 8004))
}

func TestDecreaseUserQuotaStrict_NegativeArg(t *testing.T) {
	seedTestUser(t, 8005, 500)
	err := DecreaseUserQuotaStrict(8005, -10)
	require.Error(t, err)
	assert.Equal(t, 500, currentQuota(t, 8005))
}

func TestDecreaseUserQuotaStrict_Zero(t *testing.T) {
	seedTestUser(t, 8006, 500)
	require.NoError(t, DecreaseUserQuotaStrict(8006, 0))
	assert.Equal(t, 500, currentQuota(t, 8006))
}

func TestDecreaseUserQuotaCapped_FullDeduction(t *testing.T) {
	seedTestUser(t, 8101, 1000)
	applied, shortfall, err := DecreaseUserQuotaCapped(8101, 300)
	require.NoError(t, err)
	assert.Equal(t, 300, applied)
	assert.Equal(t, 0, shortfall)
	assert.Equal(t, 700, currentQuota(t, 8101))
}

func TestDecreaseUserQuotaCapped_PartialDeduction(t *testing.T) {
	// Wallet has $0.20 ($100k quota units), settle wants $0.30 ($150k).
	// Capped takes the $0.20 and reports $0.10 shortfall — caller logs
	// it as platform-absorbed loss.
	seedTestUser(t, 8102, 100000)
	applied, shortfall, err := DecreaseUserQuotaCapped(8102, 150000)
	require.NoError(t, err)
	assert.Equal(t, 100000, applied)
	assert.Equal(t, 50000, shortfall)
	assert.Equal(t, 0, currentQuota(t, 8102))
}

func TestDecreaseUserQuotaCapped_ZeroBalance(t *testing.T) {
	seedTestUser(t, 8103, 0)
	applied, shortfall, err := DecreaseUserQuotaCapped(8103, 500)
	require.NoError(t, err)
	assert.Equal(t, 0, applied)
	assert.Equal(t, 500, shortfall)
	assert.Equal(t, 0, currentQuota(t, 8103))
}

func TestDecreaseUserQuotaCapped_NegativeBalance(t *testing.T) {
	// Pre-existing negative shouldn't be debited further by Capped.
	// Settle delta becomes entirely "absorbed by platform" via shortfall.
	seedTestUser(t, 8104, -200)
	applied, shortfall, err := DecreaseUserQuotaCapped(8104, 500)
	require.NoError(t, err)
	assert.Equal(t, 0, applied)
	assert.Equal(t, 500, shortfall)
	assert.Equal(t, -200, currentQuota(t, 8104), "Capped must never push a negative balance further down")
}

func TestDecreaseUserQuotaCapped_NegativeArg(t *testing.T) {
	seedTestUser(t, 8105, 500)
	applied, shortfall, err := DecreaseUserQuotaCapped(8105, -50)
	require.Error(t, err)
	assert.Equal(t, 0, applied)
	assert.Equal(t, 0, shortfall)
	assert.Equal(t, 500, currentQuota(t, 8105))
}

// Concurrent strict deductions must never let two goroutines race past
// a balance that only covers one of them. Without the atomic conditional
// UPDATE both could see the same snapshot and decrement, leaving the
// final balance negative — the exact prod bug this fix targets.
func TestDecreaseUserQuotaStrict_ConcurrentRaceGuard(t *testing.T) {
	seedTestUser(t, 8201, 500)

	const N = 20
	const each = 100
	// Total demand: N * each = 2000, balance = 500 → at most 5 should succeed.
	var wg sync.WaitGroup
	var ok, refused int64
	var mu sync.Mutex
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := DecreaseUserQuotaStrict(8201, each)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				ok++
			} else if errors.Is(err, ErrInsufficientWalletQuota) {
				refused++
			}
		}()
	}
	wg.Wait()

	final := currentQuota(t, 8201)
	assert.GreaterOrEqual(t, final, 0, "balance must never go negative even under race")
	assert.LessOrEqual(t, final, 500)
	assert.Equal(t, int64(N), ok+refused, "every goroutine must end as either ok or refused")
	// At most 5 succeed (5 * 100 = 500), at least 5 succeed assuming
	// best-case serialization. SQLite with one connection serializes
	// strictly, so we should see exactly 5 succeed; assert <=5 to keep
	// the test resilient if the driver changes.
	assert.LessOrEqual(t, ok, int64(5))
	// Conservation: balance = 500 - ok * each
	assert.Equal(t, 500-int(ok)*each, final)
}
