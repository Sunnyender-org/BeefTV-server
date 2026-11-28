package common

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

// RedisHSetFieldsIfExists is the non-quota user-cache refresh path. It has to
// do three things a sequence of RedisHSetField calls cannot: write every field
// together, refuse to touch an entry that is absent or has lost its TTL, and
// keep the TTL.
//
// NOTE on scope: this exercises the primitive's contract. The mid-flight expiry
// that motivated it (TTL read observes a live key, the key expires before the
// write, the write recreates it half-populated) is a TOCTOU window inside a
// single Redis round trip and cannot be reproduced deterministically against
// miniredis; the script removes the window by construction rather than by a
// reproducible failing case. What IS asserted here is the observable contract
// that the old call sequence did not provide.
func withTestRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	mr, err := miniredis.Run()
	require.NoError(t, err)

	previous := RDB
	RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = RDB.Close()
		RDB = previous
		mr.Close()
	})
	return mr
}

func TestRedisHSetFieldsIfExistsLeavesAnAbsentKeyAlone(t *testing.T) {
	mr := withTestRedis(t)

	written, err := RedisHSetFieldsIfExists("user:9001", map[string]string{
		"Username": "ghost",
		"Status":   "1",
	})
	require.NoError(t, err)
	require.False(t, written)
	require.False(t, mr.Exists("user:9001"), "an absent entry must not be created")
}

func TestRedisHSetFieldsIfExistsRequiresAPositiveTTL(t *testing.T) {
	mr := withTestRedis(t)
	mr.HSet("user:9002", "Username", "existing")

	written, err := RedisHSetFieldsIfExists("user:9002", map[string]string{"Group": "vip"})
	require.NoError(t, err)
	require.False(t, written, "a hash without an expiry is left alone, as before")
	require.Equal(t, "", mr.HGet("user:9002", "Group"))
}

func TestRedisHSetFieldsIfExistsWritesEveryFieldAtOnce(t *testing.T) {
	mr := withTestRedis(t)
	mr.HSet("user:9003", "Quota", "800")
	mr.SetTTL("user:9003", 30*time.Second)

	written, err := RedisHSetFieldsIfExists("user:9003", map[string]string{
		"Group":    "vip",
		"Email":    "a@example.com",
		"Status":   "2",
		"Username": "renamed",
		"Setting":  `{"language":"zh"}`,
		"Role":     "10",
	})
	require.NoError(t, err)
	require.True(t, written)

	for field, want := range map[string]string{
		"Group":    "vip",
		"Email":    "a@example.com",
		"Status":   "2",
		"Username": "renamed",
		"Setting":  `{"language":"zh"}`,
		"Role":     "10",
		"Quota":    "800", // untouched: the balance is not part of this refresh
	} {
		require.Equal(t, want, mr.HGet("user:9003", field), "field %s", field)
	}

	ttl := mr.TTL("user:9003")
	require.Greater(t, ttl, time.Duration(0), "the refresh must keep an expiry")
	require.Equal(t, 30*time.Second, ttl,
		"the refresh must preserve the existing deadline exactly")
}

func TestRedisHSetFieldsIfExistsAfterRealExpiryDoesNotRecreate(t *testing.T) {
	mr := withTestRedis(t)
	mr.HSet("user:9004", "Username", "warm")
	mr.SetTTL("user:9004", 10*time.Second)
	require.True(t, mr.Exists("user:9004"))

	mr.FastForward(11 * time.Second)
	require.False(t, mr.Exists("user:9004"), "precondition: really expired on this server")

	written, err := RedisHSetFieldsIfExists("user:9004", map[string]string{"Username": "after"})
	require.NoError(t, err)
	require.False(t, written)
	require.False(t, mr.Exists("user:9004"),
		"an expired entry must be left for the database-backed refill, not recreated partially")
}

func TestRedisHSetFieldsIfExistsIgnoresAnEmptyFieldSet(t *testing.T) {
	mr := withTestRedis(t)
	mr.HSet("user:9005", "Username", "x")
	mr.SetTTL("user:9005", time.Minute)

	written, err := RedisHSetFieldsIfExists("user:9005", nil)
	require.NoError(t, err)
	require.False(t, written)
	require.Equal(t, "x", mr.HGet("user:9005", "Username"))
}

// TestRedisHSetFieldsIfExistsPreservesTheExactExpiry is the case that fails the
// previous implementation.
//
// HSET alters the value without replacing the key, so the stored expiry (an
// absolute millisecond deadline) is untouched. Re-issuing EXPIRE with the value
// TTL reports — whole seconds, rounded down — *updates* the deadline and shaves
// the fractional part off every refresh. With 3.5s remaining, the old
// TTL-then-EXPIRE path leaves 3.0s.
func TestRedisHSetFieldsIfExistsPreservesTheExactExpiry(t *testing.T) {
	mr := withTestRedis(t)
	mr.HSet("user:9100", "Setting", "before")
	mr.SetTTL("user:9100", 5*time.Second)
	mr.FastForward(1500 * time.Millisecond)
	require.Equal(t, 3500*time.Millisecond, mr.TTL("user:9100"))

	written, err := RedisHSetFieldsIfExists("user:9100", map[string]string{"Setting": "after"})
	require.NoError(t, err)
	require.True(t, written)

	require.Equal(t, "after", mr.HGet("user:9100", "Setting"))
	require.Equal(t, 3500*time.Millisecond, mr.TTL("user:9100"),
		"the refresh must not move the expiry; re-issuing EXPIRE would leave 3s here")
}
