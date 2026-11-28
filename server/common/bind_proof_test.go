package common

import (
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

// Shared bind-proof store.
//
// The interesting properties are the ones the in-memory registration map never
// had: single-use under concurrency, expiry, an attempt bound, and — because the
// store is Redis — a proof minted by one replica being redeemable by another.
//
// The Lua compare-and-delete is exercised against real Redis semantics
// (miniredis), not a stub, so a broken script fails here.

func enableBindProofRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	mr, err := miniredis.Run()
	require.NoError(t, err)

	prevRDB := RDB
	prevEnabled := RedisEnabled
	RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	RedisEnabled = true

	t.Cleanup(func() {
		if RDB != nil {
			_ = RDB.Close()
		}
		RDB = prevRDB
		RedisEnabled = prevEnabled
		mr.Close()
	})
	return mr
}

func TestBindProofIsSingleUseUnderConcurrency(t *testing.T) {
	enableBindProofRedis(t)
	const token = "flow-token-single-use"
	require.NoError(t, StoreBindFlowProof(token, "123456"))

	var wg sync.WaitGroup
	results := make([]BindProofStatus, 8)
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			results[index] = ConsumeBindFlowProof(token, "123456")
		}(i)
	}
	close(start)
	wg.Wait()

	ok := 0
	for _, status := range results {
		if status == BindProofStatusOK {
			ok++
		}
	}
	require.Equal(t, 1, ok, "the compare-and-delete must let exactly one caller redeem the proof; results=%v", results)

	// A second use is refused, and the proof is gone.
	require.Equal(t, BindProofStatusExpired, ConsumeBindFlowProof(token, "123456"))
}

func TestBindProofAttemptsAreBounded(t *testing.T) {
	enableBindProofRedis(t)
	const token = "flow-token-attempts"
	require.NoError(t, StoreBindFlowProof(token, "654321"))

	for i := 0; i < BindProofMaxAttempts-1; i++ {
		require.Equal(t, BindProofStatusInvalid, ConsumeBindFlowProof(token, "wrong"),
			"attempt %d must be answered as invalid", i+1)
	}
	require.Equal(t, BindProofStatusLocked, ConsumeBindFlowProof(token, "wrong"),
		"the proof must lock after the attempt budget is spent")

	// The correct code is dead too: brute force cannot succeed after locking.
	require.NotEqual(t, BindProofStatusOK, ConsumeBindFlowProof(token, "654321"))
}

func TestBindProofExpires(t *testing.T) {
	mr := enableBindProofRedis(t)
	const token = "flow-token-expiry"
	require.NoError(t, StoreBindFlowProof(token, "abcdef"))

	mr.FastForward(time.Duration(BindProofValidMinutes+1) * time.Minute)

	require.Equal(t, BindProofStatusExpired, ConsumeBindFlowProof(token, "abcdef"))
}

func TestBindProofIsScopedToTheAccountAndAddress(t *testing.T) {
	enableBindProofRedis(t)

	const address = "scoped@example.com"
	require.NoError(t, StoreLegacyBindProof(42, address, "111111"))

	// Another account's scope does not validate, and does not burn the owner's
	// proof.
	require.Equal(t, BindProofStatusExpired, ConsumeLegacyBindProof(43, address, "111111"))
	// A different address is a different scope with no live proof: absent, which
	// the handler answers as "expired" (never as success).
	require.Equal(t, BindProofStatusExpired, ConsumeLegacyBindProof(42, "other@example.com", "111111"))
	require.Equal(t, BindProofStatusOK, ConsumeLegacyBindProof(42, address, "111111"))

	// Case and surrounding whitespace do not create a second scope.
	require.NoError(t, StoreLegacyBindProof(42, "  Mixed@Example.com ", "222222"))
	require.Equal(t, BindProofStatusOK, ConsumeLegacyBindProof(42, "mixed@example.com", "222222"))
}

func TestBindProofResendIsThrottled(t *testing.T) {
	mr := enableBindProofRedis(t)
	scope := BindLegacyProofScope(7, "throttle@example.com")

	require.True(t, BindProofResendAllowed(scope), "the first send is allowed")
	require.False(t, BindProofResendAllowed(scope), "an immediate re-send is throttled")

	mr.FastForward(time.Duration(BindProofResendIntervalSeconds+1) * time.Second)
	require.True(t, BindProofResendAllowed(scope), "the throttle window must expire")
}

// A proof minted while one client is the "active replica" must be redeemable
// after the process-local state is gone: only the shared store carries it. This
// is what makes the flow work behind a load balancer.
func TestBindProofSurvivesAReplicaSwap(t *testing.T) {
	enableBindProofRedis(t)
	const token = "flow-token-replica-swap"
	require.NoError(t, StoreBindFlowProof(token, "909090"))

	// Simulate the code being redeemed on another replica: nothing in this
	// process's memory is consulted, so a second, independent client on the same
	// store sees it.
	other := redis.NewClient(&redis.Options{Addr: RDB.Options().Addr})
	defer other.Close()
	value, err := other.Get(t.Context(), bindProofCodeKey(proofKindBindFlow, bindFlowScope(token))).Result()
	require.NoError(t, err, "the proof must live in the shared store, not in process memory")
	require.Equal(t, "909090", value)

	require.Equal(t, BindProofStatusOK, ConsumeBindFlowProof(token, "909090"))

	// The delete went to the shared store as well.
	exists, err := other.Exists(t.Context(), bindProofCodeKey(proofKindBindFlow, bindFlowScope(token))).Result()
	require.NoError(t, err)
	require.Zero(t, exists)
}

// The replacement proof is a second, independent one-time code: redeeming the
// new-address code must not redeem it, and it must be bound to the flow token.
func TestBindFlowReplacementProofIsSeparateAndSingleUse(t *testing.T) {
	enableBindProofRedis(t)
	const token = "flow-token-replacement"
	require.NoError(t, StoreBindFlowProof(token, "111111"))
	require.NoError(t, StoreBindFlowOldProof(token, "222222"))

	require.Equal(t, BindProofStatusInvalid, ConsumeBindFlowOldProof(token, "111111"),
		"the new-address code is not a replacement proof")
	require.Equal(t, BindProofStatusOK, ConsumeBindFlowOldProof(token, "222222"))
	require.Equal(t, BindProofStatusExpired, ConsumeBindFlowOldProof(token, "222222"),
		"the replacement proof is single-use")

	// The new-address code is untouched by any of that.
	require.Equal(t, BindProofStatusOK, ConsumeBindFlowProof(token, "111111"))

	// Another flow's token cannot redeem it.
	require.NoError(t, StoreBindFlowOldProof(token, "333333"))
	require.Equal(t, BindProofStatusExpired, ConsumeBindFlowOldProof("other-token", "333333"))

	// Dropping the flow drops both proofs.
	DeleteBindFlowProof(token)
	require.Equal(t, BindProofStatusExpired, ConsumeBindFlowOldProof(token, "333333"))
	require.Equal(t, BindProofStatusExpired, ConsumeBindFlowProof(token, "444444"))
}

func TestBindFlowMetaCarriesTheAddressBeingReplaced(t *testing.T) {
	enableBindProofRedis(t)

	require.NoError(t, StoreBindFlowMeta("meta-old", 5, "New@Example.com", " Old@Example.com "))
	meta, ok := LoadBindFlowMeta("meta-old")
	require.True(t, ok)
	require.Equal(t, "new@example.com", meta.Email)
	require.Equal(t, "old@example.com", meta.CurrentEmail)
	require.True(t, meta.OldEmailRequired(), "a different current address requires a replacement proof")

	// The first bind has nothing to replace.
	require.NoError(t, StoreBindFlowMeta("meta-first", 6, "first@example.com", ""))
	first, ok := LoadBindFlowMeta("meta-first")
	require.True(t, ok)
	require.False(t, first.OldEmailRequired())

	// Re-confirming the address the account already holds replaces nothing.
	require.NoError(t, StoreBindFlowMeta("meta-same", 7, "same@example.com", "Same@example.com"))
	same, ok := LoadBindFlowMeta("meta-same")
	require.True(t, ok)
	require.False(t, same.OldEmailRequired())
}

func TestBindFlowMetaIsServerSideAndScoped(t *testing.T) {
	enableBindProofRedis(t)

	require.NoError(t, StoreBindFlowMeta("meta-token", 11, " Meta@Example.com ", ""))
	meta, ok := LoadBindFlowMeta("meta-token")
	require.True(t, ok)
	require.Equal(t, 11, meta.UserId)
	require.Equal(t, "meta@example.com", meta.Email)

	_, ok = LoadBindFlowMeta("unknown-token")
	require.False(t, ok)

	DeleteBindFlowMeta("meta-token")
	_, ok = LoadBindFlowMeta("meta-token")
	require.False(t, ok)
}

// Without Redis the store still behaves correctly, but only inside one process.
func TestBindProofInMemoryFallback(t *testing.T) {
	prevEnabled := RedisEnabled
	prevRDB := RDB
	RedisEnabled = false
	RDB = nil
	t.Cleanup(func() {
		RedisEnabled = prevEnabled
		RDB = prevRDB
	})

	const token = "memory-token"
	require.NoError(t, StoreBindFlowProof(token, "135790"))
	require.Equal(t, BindProofStatusInvalid, ConsumeBindFlowProof(token, "000000"))
	require.Equal(t, BindProofStatusOK, ConsumeBindFlowProof(token, "135790"))
	require.Equal(t, BindProofStatusExpired, ConsumeBindFlowProof(token, "135790"))
}

// One email must carry exactly one exchangeable proof.
//
// The flow scope and the compatibility scope are separate one-time records. A flow
// therefore must not also mint a compatibility-scoped code for the same
// account+address: that code is never emailed, and storing it would overwrite the
// compatibility code the user may still be holding from the compatibility mint, so
// the code in their inbox would stop working. A single secret must also not be
// valid in both scopes at once, or one mailbox code could be redeemed twice.
func TestBindProofFlowAndCompatibilityScopesAreIndependent(t *testing.T) {
	enableBindProofRedis(t)

	const address = "one-proof@example.com"
	const token = "one-proof-token"

	// The user holds a compatibility code (mailed by the compatibility mint).
	require.NoError(t, StoreLegacyBindProof(77, address, "compat-code"))
	// A flow is started for the same account+address; its code lives in the flow
	// scope only.
	require.NoError(t, StoreBindFlowProof(token, "flow-code"))

	// Each code is valid only in its own scope.
	require.Equal(t, BindProofStatusInvalid, ConsumeBindFlowProof(token, "compat-code"))
	require.Equal(t, BindProofStatusInvalid, ConsumeLegacyBindProof(77, address, "flow-code"))

	// Redeeming the flow code leaves the compatibility code intact.
	require.Equal(t, BindProofStatusOK, ConsumeBindFlowProof(token, "flow-code"))
	require.Equal(t, BindProofStatusOK, ConsumeLegacyBindProof(77, address, "compat-code"))
}

// Negative control for the above: the two-scope mint that `start` used to perform
// (a flow code that was emailed plus a *second*, different code stored only in the
// compatibility scope) makes the compatibility code the user actually received
// unusable. If this control could not reproduce that, the boundary above would not
// be proving anything.
func TestBindProofTwoScopeMintWouldInvalidateTheDeliveredCode(t *testing.T) {
	enableBindProofRedis(t)

	const address = "two-scope@example.com"
	const userID = 88
	// The code the user received from the compatibility mint.
	require.NoError(t, StoreLegacyBindProof(userID, address, "delivered-code"))

	// The old `start` behaviour: the flow code was emailed, and a different,
	// never-emailed code was stored over the compatibility one.
	require.NoError(t, StoreBindFlowProof("two-scope-token", "emailed-flow-code"))
	require.NoError(t, StoreLegacyBindProof(userID, address, "never-emailed-code"))

	// The code in the user's inbox no longer works for the compatibility path.
	require.Equal(t, BindProofStatusInvalid, ConsumeLegacyBindProof(userID, address, "delivered-code"),
		"the control must reproduce the delivered code being overwritten")
	require.Equal(t, BindProofStatusOK, ConsumeLegacyBindProof(userID, address, "never-emailed-code"))
}
