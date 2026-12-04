package common

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProviderAssetRegistryDeleteAndDeleteIfAssetID(t *testing.T) {
	now := time.Now()
	reg := NewProviderAssetRegistry(time.Hour)

	reg.Put("scope-a", ProviderAssetEntry{
		IdentityKey: "Image\x00https://example.com/1.png",
		AssetID:     "asset-1",
	}, 10, now)
	reg.Put("scope-a", ProviderAssetEntry{
		IdentityKey: "Image\x00https://example.com/2.png",
		AssetID:     "asset-2",
	}, 10, now)

	// Delete removes the targeted identity without disturbing siblings.
	reg.Delete("scope-a", "Image\x00https://example.com/1.png")
	_, ok := reg.Get("scope-a", "Image\x00https://example.com/1.png", now)
	require.False(t, ok)
	entry2, ok := reg.Get("scope-a", "Image\x00https://example.com/2.png", now)
	require.True(t, ok)
	require.Equal(t, "asset-2", entry2.AssetID)

	// Deleting a missing scope or identity is a safe no-op.
	reg.Delete("scope-missing", "Image\x00https://example.com/1.png")
	reg.Delete("scope-a", "Image\x00https://example.com/missing.png")

	// DeleteIfAssetID refuses to evict when a newer asset has replaced the key.
	require.False(t, reg.DeleteIfAssetID("scope-a", "Image\x00https://example.com/2.png", "asset-stale"))
	entry2, ok = reg.Get("scope-a", "Image\x00https://example.com/2.png", now)
	require.True(t, ok)
	require.Equal(t, "asset-2", entry2.AssetID)

	// DeleteIfAssetID evicts on exact AssetID match and cleans up the empty scope.
	require.True(t, reg.DeleteIfAssetID("scope-a", "Image\x00https://example.com/2.png", "asset-2"))
	_, ok = reg.Get("scope-a", "Image\x00https://example.com/2.png", now)
	require.False(t, ok)
	require.False(t, reg.ContainsAssetID("scope-a", "asset-2"))
}

func TestProviderAssetRegistryConcurrentAccess(t *testing.T) {
	reg := NewProviderAssetRegistry(time.Hour)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			now := time.Now()
			for i := 0; i < 50; i++ {
				key := fmt.Sprintf("Image\x00https://example.com/%d.png", i%7)
				id := fmt.Sprintf("asset-%d-%d", worker, i)
				reg.Put("scope-race", ProviderAssetEntry{IdentityKey: key, AssetID: id}, 5, now)
				_, _ = reg.Get("scope-race", key, now)
				if i%3 == 0 {
					_ = reg.DeleteIfAssetID("scope-race", key, id)
				} else if i%5 == 0 {
					reg.Delete("scope-race", key)
				}
			}
		}(g)
	}
	wg.Wait()
}
