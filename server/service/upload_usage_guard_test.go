package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestUploadUsageGuardAtomicReserveMediaToolAllowanceAndRelease(t *testing.T) {
	prevRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = prevRedis })

	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	prevNow := uploadUsageNow
	uploadUsageNow = func() time.Time { return now }
	t.Cleanup(func() {
		uploadUsageNow = prevNow
		resetUploadUsageGuardForTest()
	})
	resetUploadUsageGuardForTest()

	ctx := context.Background()

	// Fresh user with 0 generations can upload a full 1 GiB media_tool video without deadlocking.
	mediaToolUser := 9001
	allowed, snap := TryReserveReferenceUploadUsage(ctx, mediaToolUser, MediaToolVideoMaxBytes)
	require.True(t, allowed)
	require.Equal(t, int64(500), snap.AllowedFiles)
	require.Equal(t, MediaToolVideoMaxBytes, snap.AllowedBytes)
	require.Equal(t, int64(1), snap.Uploads)

	// Next upload without any generation call must be blocked.
	allowed, snap = TryReserveReferenceUploadUsage(ctx, mediaToolUser, 1<<20)
	require.False(t, allowed)
	require.Equal(t, int64(1), snap.Uploads)
	require.Equal(t, MediaToolVideoMaxBytes, snap.Bytes)
	require.Equal(t, int64(0), snap.Generations)

	// Rolling back a failed create releases both count and bytes.
	ReleaseReferenceUploadUsage(ctx, mediaToolUser, MediaToolVideoMaxBytes)
	allowed, snap = TryReserveReferenceUploadUsage(ctx, mediaToolUser, 500<<20)
	require.True(t, allowed)
	require.Equal(t, int64(1), snap.Uploads)
	require.Equal(t, int64(500<<20), snap.Bytes)

	// One real compute generation adds +50 files and +1 GiB allowance.
	RecordReferenceUploadUsageActivity(ctx, mediaToolUser)
	allowed, snap = TryReserveReferenceUploadUsage(ctx, mediaToolUser, 1<<30)
	require.True(t, allowed)
	require.Equal(t, int64(1), snap.Generations)
	require.Equal(t, int64(550), snap.AllowedFiles)
	require.Equal(t, MediaToolVideoMaxBytes+int64(1<<30), snap.AllowedBytes)

	// Concurrent burst cannot bypass the 1 GiB cap via TOCTOU race.
	burstUser := 9003
	var wg sync.WaitGroup
	var succeeded atomic.Int32
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := TryReserveReferenceUploadUsage(ctx, burstUser, 128<<20); ok {
				succeeded.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(8), succeeded.Load(), "1 GiB / 128 MiB must admit at most 8 concurrent uploads atomically")

	// Separate user hitting the 500-file base ceiling with tiny images is blocked on 501st upload.
	tinyUser := 9002
	for i := 0; i < 500; i++ {
		ok, _ := TryReserveReferenceUploadUsage(ctx, tinyUser, 1024)
		require.True(t, ok)
	}
	allowed, _ = TryReserveReferenceUploadUsage(ctx, tinyUser, 1024)
	require.False(t, allowed)

	// Window expiry resets counters cleanly.
	now = now.Add(24*time.Hour + time.Second)
	allowed, snap = TryReserveReferenceUploadUsage(ctx, tinyUser, 1024)
	require.True(t, allowed)
	require.Equal(t, int64(1), snap.Uploads)
}
