package relay

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTapSyncImageResponseCopiesWithoutChangingTheResponse(t *testing.T) {
	payload := []byte(`{"data":[{"b64_json":"AAAA"}]}`)
	body, capture := tapSyncImageResponse(io.NopCloser(bytes.NewReader(payload)))
	read, err := io.ReadAll(body)
	require.NoError(t, err)
	require.Equal(t, payload, read)
	require.Equal(t, payload, capture.Bytes())
	require.NoError(t, body.Close())
}

func TestTapSyncImageResponseDropsOversizedCopies(t *testing.T) {
	huge := bytes.Repeat([]byte("x"), int(syncImageCaptureMaxBytes)+1)
	body, capture := tapSyncImageResponse(io.NopCloser(bytes.NewReader(huge)))
	read, err := io.ReadAll(body)
	require.NoError(t, err)
	require.Len(t, read, len(huge), "the caller still receives every byte")
	require.Nil(t, capture.Bytes(), "an incomplete copy is never parsed")
}

func TestSyncImageCaptureKeepsNothingFromAnEmptyBody(t *testing.T) {
	body, capture := tapSyncImageResponse(io.NopCloser(bytes.NewReader(nil)))
	_, err := io.ReadAll(body)
	require.NoError(t, err)
	require.Nil(t, capture.Bytes())
}
