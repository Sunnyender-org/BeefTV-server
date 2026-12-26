package common

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMemoryStorageCloseReleasesPayload(t *testing.T) {
	payload := []byte("beeftv-memory-storage-payload")
	s := newMemoryStorage(payload)
	got, err := s.Bytes()
	require.NoError(t, err)
	require.Equal(t, payload, got)

	require.NoError(t, s.Close())
	require.Nil(t, s.data)
	require.Nil(t, s.reader)

	_, err = s.Bytes()
	require.ErrorIs(t, err, ErrStorageClosed)
	buf := make([]byte, 8)
	_, err = s.Read(buf)
	require.ErrorIs(t, err, ErrStorageClosed)
	_, err = s.Seek(0, io.SeekStart)
	require.ErrorIs(t, err, ErrStorageClosed)

	// Double-close is a safe no-op.
	require.NoError(t, s.Close())
}
