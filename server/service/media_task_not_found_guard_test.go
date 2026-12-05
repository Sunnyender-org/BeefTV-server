package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMediaTaskNotFoundGuardCachesMissesRateLimitsAndInvalidates(t *testing.T) {
	ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(ResetMediaTaskNotFoundGuardForTest)

	now := time.Date(2026, 12, 5, 19, 30, 0, 0, time.UTC)
	defaultMediaTaskNotFoundGuard.now = func() time.Time { return now }

	caller := MediaTaskCaller{UserID: 101, TokenID: 202, Market: "enterprise"}
	ref := "ec8a8b0f-71a8-5bac-858f-60166df3166a"

	// 1. First lookup misses guard and must hit DB.
	cached, limited, retryAfter, gen := CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.False(t, cached)
	require.False(t, limited)
	require.Equal(t, 0, retryAfter)

	RecordMediaTaskNotFound(caller, ref, "image", gen)

	// 2. Different media_type for the same ref does NOT get a false cached 404.
	videoCached, videoLimited, _, _ := CheckMediaTaskNotFoundGuard(caller, ref, "video")
	require.False(t, videoCached)
	require.False(t, videoLimited)

	// 3. Subsequent 5 polls inside 30s TTL hit negative cache without touching DB.
	for i := 0; i < 5; i++ {
		now = now.Add(2500 * time.Millisecond)
		cached, limited, retryAfter, _ = CheckMediaTaskNotFoundGuard(caller, ref, "image")
		require.True(t, cached, "poll %d should hit negative cache", i+2)
		require.False(t, limited)
		require.Equal(t, 0, retryAfter)
	}

	// 4. 7th poll within 60s window hits gentle 429 rate limit regardless of media_type cycling.
	now = now.Add(2500 * time.Millisecond)
	cached, limited, retryAfter, _ = CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.False(t, cached)
	require.True(t, limited)
	require.Equal(t, 60, retryAfter)

	videoCached, videoLimited, videoRetryAfter, _ := CheckMediaTaskNotFoundGuard(caller, ref, "video")
	require.False(t, videoCached)
	require.True(t, videoLimited, "cycling media_type must share per-(caller, ref) 404 rate budget")
	require.Equal(t, 60, videoRetryAfter)

	// 5. Different ref for same caller is unaffected.
	otherCached, otherLimited, _, _ := CheckMediaTaskNotFoundGuard(caller, "other-task-ref", "image")
	require.False(t, otherCached)
	require.False(t, otherLimited)

	// 6. After 60s window expires, one fresh DB lookup is allowed again.
	now = now.Add(60 * time.Second)
	cached, limited, retryAfter, gen = CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.False(t, cached)
	require.False(t, limited)
	require.Equal(t, 0, retryAfter)

	// 7. Claim invalidation clears both negative cache and rate limit immediately.
	RecordMediaTaskNotFound(caller, ref, "image", gen)
	InvalidateMediaTaskNotFoundOnClaim(caller, ref)
	cached, limited, _, _ = CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.False(t, cached)
	require.False(t, limited)
}

func TestMediaTaskNotFoundGuardSkipsStaleRecordAfterConcurrentClaim(t *testing.T) {
	ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(ResetMediaTaskNotFoundGuardForTest)

	now := time.Date(2026, 12, 5, 19, 30, 0, 0, time.UTC)
	defaultMediaTaskNotFoundGuard.now = func() time.Time { return now }

	caller := MediaTaskCaller{UserID: 109, TokenID: 209, Market: "enterprise"}
	ref := "8f5c79e0-96b4-5722-a3a9-5b450f491001"

	// Goroutine A checks guard before DB query and observes pre-claim generation.
	cached, limited, _, preClaimGen := CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.False(t, cached)
	require.False(t, limited)

	// Goroutine B claims submission and invalidates guard while A's DB miss is still in flight.
	InvalidateMediaTaskNotFoundOnClaim(caller, ref)

	// Goroutine A finishes DB miss and tries to record negative cache with stale generation.
	RecordMediaTaskNotFound(caller, ref, "image", preClaimGen)

	// Next poll MUST NOT hit a fake cached 404.
	cached, limited, _, _ = CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.False(t, cached, "stale pre-claim 404 must not poison negative cache after claim")
	require.False(t, limited)
}

func TestMediaTaskNotFoundGuardRequeriesAfterCacheTTLBeforeRateLimit(t *testing.T) {
	ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(ResetMediaTaskNotFoundGuardForTest)

	now := time.Date(2026, 12, 5, 19, 30, 0, 0, time.UTC)
	defaultMediaTaskNotFoundGuard.now = func() time.Time { return now }

	caller := MediaTaskCaller{UserID: 301, TokenID: 402, Market: "enterprise"}
	ref := "3b5d1b9e-e8d9-5632-b4e0-ec6391815e22"

	_, _, _, gen := CheckMediaTaskNotFoundGuard(caller, ref, "image")
	RecordMediaTaskNotFound(caller, ref, "image", gen)

	// Inside 30s TTL: cached miss.
	now = now.Add(15 * time.Second)
	cached, limited, _, _ := CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.True(t, cached)
	require.False(t, limited)

	// Past 30s TTL but still inside 60s window with misses < 6: allow fresh DB check.
	now = now.Add(20 * time.Second)
	cached, limited, _, _ = CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.False(t, cached)
	require.False(t, limited)
}
