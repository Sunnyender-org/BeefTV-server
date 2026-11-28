package common

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSyncAssetArchiveCopiesCurrentAssetsAndPreservesOlderReleases(t *testing.T) {
	archiveDir := t.TempDir()
	expiredPath := filepath.Join(archiveDir, "expired-release.js")
	recentPath := filepath.Join(archiveDir, "recent-release.js")
	require.NoError(t, os.WriteFile(expiredPath, []byte("expired"), 0o644))
	require.NoError(t, os.WriteFile(recentPath, []byte("recent"), 0o644))

	now := time.Now()
	require.NoError(t, os.Chtimes(expiredPath, now.Add(-8*24*time.Hour), now.Add(-8*24*time.Hour)))
	require.NoError(t, os.Chtimes(recentPath, now.Add(-6*24*time.Hour), now.Add(-6*24*time.Hour)))

	buildFS := fstest.MapFS{
		"web/dist/assets/current-release.js":         {Data: []byte("current")},
		"web/dist/assets/nested/current-release.css": {Data: []byte("body {}")},
	}
	require.NoError(t, SyncAssetArchive(buildFS, "web/dist/assets", archiveDir))

	current, err := os.ReadFile(filepath.Join(archiveDir, "current-release.js"))
	require.NoError(t, err)
	require.Equal(t, "current", string(current))
	nested, err := os.ReadFile(filepath.Join(archiveDir, "nested", "current-release.css"))
	require.NoError(t, err)
	require.Equal(t, "body {}", string(nested))
	require.FileExists(t, recentPath)
	require.FileExists(t, expiredPath)
}
