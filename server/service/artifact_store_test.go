package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLocalObjectStoreRejectsPathTraversalKeys(t *testing.T) {
	store := NewLocalObjectStore(t.TempDir())
	for _, key := range []string{
		"../secret.txt",
		"1/../../secret.txt",
		"/tmp/secret.txt",
		"",
		".",
	} {
		t.Run(key, func(t *testing.T) {
			_, err := store.fullPath(key)
			require.Error(t, err)
		})
	}
}

func TestLocalObjectStoreConfinesValidKeysToBaseDir(t *testing.T) {
	store := NewLocalObjectStore(t.TempDir())
	path, err := store.fullPath("1/artifact/file.txt")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(path, store.BaseDir))

	stored, err := store.Put(context.Background(), "1/artifact/file.txt", strings.NewReader("ok"), "text/plain")
	require.NoError(t, err)
	require.Equal(t, "1/artifact/file.txt", stored.Key)

	reader, meta, err := store.Get(context.Background(), stored.Key)
	require.NoError(t, err)
	defer reader.Close()
	require.EqualValues(t, 2, meta.SizeBytes)
}
