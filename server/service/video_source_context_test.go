package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

type cancelVideoSourceOnClose struct {
	io.Reader
	cancel context.CancelFunc
}

func (b *cancelVideoSourceOnClose) Close() error { b.cancel(); return nil }

type cancelledVideoSourceUpload struct {
	*fakeS3
	source context.Context
	t      *testing.T
}

func (s *cancelledVideoSourceUpload) PutObject(ctx context.Context, input *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	require.ErrorIs(s.t, s.source.Err(), context.Canceled, "the source must already be closed before upload")
	require.NoError(s.t, ctx.Err(), "source cancellation cannot cancel the upload's parent context")
	return s.fakeS3.PutObject(ctx, input, opts...)
}

func TestVideoContentUploadSurvivesClosedSourceContext(t *testing.T) {
	parent, stop := context.WithTimeout(context.Background(), 12*time.Minute)
	defer stop()
	source, cancel := context.WithCancel(parent)
	defer cancel()
	payload := "complete-private-original"
	api := &cancelledVideoSourceUpload{fakeS3: newFakeS3(), source: source, t: t}
	store := NewR2ObjectStoreWithAPI(api, ObjectStorageSettings{Bucket: "test"})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	key := "transient/video/v1/" + strings.Repeat("d", 32)
	response := &http.Response{StatusCode: 200, ContentLength: int64(len(payload)), Header: http.Header{"Content-Type": {"video/mp4"}},
		Body: &cancelVideoSourceOnClose{Reader: strings.NewReader(payload), cancel: cancel}}
	size, err := storeVideoTaskContent(parent, key, response)
	require.NoError(t, err)
	require.EqualValues(t, len(payload), size)
	reader, _, err := store.Get(parent, key)
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	require.NoError(t, reader.Close())
	require.NoError(t, err)
	require.Equal(t, payload, string(got))
}
