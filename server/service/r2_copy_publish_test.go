package service

import (
	"context"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestR2CopyIfAbsentSendsSignedDestinationPrecondition(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "*", r.Header.Get("cf-copy-destination-if-none-match"))
		require.Contains(t, r.Header.Get("Authorization"), "cf-copy-destination-if-none-match")
		require.NotEmpty(t, r.Header.Get("X-Amz-Copy-Source"))
		if calls > 1 {
			w.WriteHeader(412)
			_, _ = w.Write([]byte(`<Error><Code>PreconditionFailed</Code></Error>`))
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(`<CopyObjectResult><ETag>"test"</ETag><LastModified>2026-10-01T00:00:00Z</LastModified></CopyObjectResult>`))
	}))
	defer server.Close()
	client := s3.New(s3.Options{BaseEndpoint: aws.String(server.URL), Region: "auto", UsePathStyle: true, Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})
	store := &R2ObjectStore{api: client, bucket: "test"}
	srcID, err := newObjectID()
	require.NoError(t, err)
	dstID, err := newObjectID()
	require.NoError(t, err)
	src, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, srcID)
	require.NoError(t, err)
	dst, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, dstID)
	require.NoError(t, err)
	created, err := store.CopyIfAbsent(context.Background(), src, dst, "video/mp4")
	require.NoError(t, err)
	require.True(t, created)
	created, err = store.CopyIfAbsent(context.Background(), src, dst, "video/mp4")
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, 2, calls)
}

func TestR2ConstrainedPutUsesActualSigV4Signer(t *testing.T) {
	client := s3.New(s3.Options{BaseEndpoint: aws.String("https://r2.example.invalid"), Region: "auto", UsePathStyle: true, Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})
	store := &R2ObjectStore{api: client, presigner: s3.NewPresignClient(client), bucket: "test"}
	id, err := newObjectID()
	require.NoError(t, err)
	key, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, id)
	require.NoError(t, err)
	signed, err := store.PresignConstrainedPut(context.Background(), key, time.Minute, "video/mp4", 200<<20)
	require.NoError(t, err)
	u, err := url.Parse(signed.URL)
	require.NoError(t, err)
	require.Contains(t, u.Query().Get("X-Amz-SignedHeaders"), "content-length")
	require.Contains(t, u.Query().Get("X-Amz-SignedHeaders"), "content-type")
	require.Equal(t, "209715200", signed.RequiredHeaders["Content-Length"])
	require.Equal(t, "video/mp4", signed.RequiredHeaders["Content-Type"])
}
