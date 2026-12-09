package service

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func TestReferenceMultipartSDKSignsLengthAndPartIdentity(t *testing.T) {
	client := s3.NewFromConfig(aws.Config{Region: "ap-guangzhou", Credentials: credentials.NewStaticCredentialsProvider("fixture-id", "fixture-secret", "")}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos.ap-guangzhou.myqcloud.com")
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	store := NewR2ObjectStoreWithClients(client, s3.NewPresignClient(client), ObjectStorageSettings{Bucket: "fixture-12345678"})
	signed, err := store.SignMultipartPart(context.Background(), "cos-object/transient-video/fixture", "owned-upload-id", 2, 8<<20, time.Minute)
	require.NoError(t, err)
	u, err := url.Parse(signed.URL)
	require.NoError(t, err)
	require.Equal(t, "owned-upload-id", u.Query().Get("uploadId"))
	require.Equal(t, "2", u.Query().Get("partNumber"))
	require.Contains(t, u.Query().Get("X-Amz-SignedHeaders"), "content-length")
	require.Equal(t, "60", u.Query().Get("X-Amz-Expires"))
	require.Equal(t, "8388608", signed.RequiredHeaders["Content-Length"])
}

func TestVideoReferenceMultipartCOSTicketAndRetention(t *testing.T) {
	store, api, signer := setupCOSObjectFixture(t)
	_, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	fixture := &referenceMultipartFixture{fakeS3: api, parts: map[int32][]byte{}}
	store.api = fixture
	store.presigner = &referenceMultipartSigner{}
	data, req := multipartImageRequest(t)
	session, err := CreateVideoReferenceUpload(context.Background(), 7, 9, req)
	require.NoError(t, err)
	legacy, _ := videoReferenceObjectStore()
	ticket, err := decodeVideoReferenceTicket(videoReferenceKeyring(legacy), session.Ticket)
	require.NoError(t, err)
	require.True(t, ticket.COS)
	mediaStorageBackend = ObjectStorageBackendR2
	fixture.parts[1] = data[:videoReferencePartBytes]
	resumed, err := ResumeVideoReferenceUpload(context.Background(), 7, 9, session.Ticket, false)
	require.NoError(t, err)
	require.True(t, resumed.Multipart.Parts[0].Received)
	fixture.parts[2] = data[videoReferencePartBytes : 2*videoReferencePartBytes]
	fixture.parts[3] = data[2*videoReferencePartBytes:]
	completed, err := CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, req.SHA256, completed.SHA256)
	require.True(t, strings.HasPrefix(completed.URL, "https://beeftv.cn"+PrivateMediaReferencePathPrefix))
	require.Empty(t, signer.getKey, "complete must return opaque private reference without leaking a COS download URL")
	resolved, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 7, completed.URL)
	require.NoError(t, err)
	require.True(t, matched)
	require.NotEmpty(t, resolved)
	require.Contains(t, signer.getKey, "cos-object/")
	_, err = CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, 1, fixture.completed)
}

func TestMultipartPartsSupports128PartOneGiBUploadWithoutTruncation(t *testing.T) {
	store, api, _ := setupCOSObjectFixture(t)
	fixture := &referenceMultipartFixture{fakeS3: api, parts: map[int32][]byte{}}
	for n := int32(1); n <= 128; n++ {
		fixture.parts[n] = []byte("x")
	}
	store.api = fixture
	parts, err := store.MultipartParts(context.Background(), "cos-object/transient-video/fixture", "upload-1gib")
	require.NoError(t, err)
	require.Len(t, parts, 128)
}
