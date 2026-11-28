package service

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/require"
)

type referenceMultipartFixture struct {
	*fakeS3
	parts                     map[int32][]byte
	key, mime                 string
	completed, aborted, lists int
	completeErr               error
}

func (f *referenceMultipartFixture) CreateMultipartUpload(_ context.Context, in *s3.CreateMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error) {
	f.key, f.mime = *in.Key, *in.ContentType
	return &s3.CreateMultipartUploadOutput{UploadId: aws.String("native-multipart-id")}, nil
}
func (f *referenceMultipartFixture) ListParts(context.Context, *s3.ListPartsInput, ...func(*s3.Options)) (*s3.ListPartsOutput, error) {
	f.lists++
	result := &s3.ListPartsOutput{}
	for n, data := range f.parts {
		result.Parts = append(result.Parts, types.Part{PartNumber: aws.Int32(n), Size: aws.Int64(int64(len(data))), ETag: aws.String(fmt.Sprint(n))})
	}
	return result, nil
}
func (f *referenceMultipartFixture) CompleteMultipartUpload(ctx context.Context, in *s3.CompleteMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
	var data []byte
	for _, p := range in.MultipartUpload.Parts {
		data = append(data, f.parts[*p.PartNumber]...)
	}
	f.completed++
	_, err := f.PutObject(ctx, &s3.PutObjectInput{Key: in.Key, Body: bytes.NewReader(data), ContentType: aws.String(f.mime)})
	if err == nil {
		err = f.completeErr
	}
	return &s3.CompleteMultipartUploadOutput{}, err
}
func (f *referenceMultipartFixture) AbortMultipartUpload(context.Context, *s3.AbortMultipartUploadInput, ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	f.aborted++
	return &s3.AbortMultipartUploadOutput{}, nil
}

type referenceMultipartSigner struct{ fakeS3Presigner }

func (s *referenceMultipartSigner) PresignUploadPart(_ context.Context, in *s3.UploadPartInput, _ ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	return &v4.PresignedHTTPRequest{URL: fmt.Sprintf("https://storage.example.invalid/part/%d", *in.PartNumber), Method: "PUT"}, nil
}

func newReferenceMultipartFixture(t *testing.T) (*R2ObjectStore, *referenceMultipartFixture) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	fixture := &referenceMultipartFixture{fakeS3: api, parts: map[int32][]byte{}}
	store.api, store.presigner = fixture, &referenceMultipartSigner{}
	return store, fixture
}

func multipartImageRequest(t *testing.T) ([]byte, VideoReferenceUploadRequest) {
	// Valid PNG with harmless trailing bytes exercises a multi-part image without
	// introducing a media encoder or external storage into this regression.
	data := append(tinyPNG(t), make([]byte, 17<<20)...)
	return data, VideoReferenceUploadRequest{Kind: "image", Mime: "image/png", Bytes: int64(len(data)), SHA256: sha256Hex(data), Resumable: true}
}

func TestVideoReferenceMultipartResumeAndCommitReplay(t *testing.T) {
	_, fixture := newReferenceMultipartFixture(t)
	data, req := multipartImageRequest(t)
	session, err := CreateVideoReferenceUpload(context.Background(), 7, 9, req)
	require.NoError(t, err)
	require.Empty(t, session.UploadURL)
	require.Len(t, session.Multipart.Parts, 3)
	fixture.parts[1] = data[:videoReferencePartBytes]
	resumed, err := ResumeVideoReferenceUpload(context.Background(), 7, 9, session.Ticket, false)
	require.NoError(t, err)
	require.Equal(t, session.Ticket, resumed.Ticket)
	require.True(t, resumed.Multipart.Parts[0].Received)
	require.Empty(t, resumed.Multipart.Parts[0].UploadURL)
	require.False(t, resumed.Multipart.Parts[1].Received)
	_, err = CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadMissing)
	fixture.parts[2] = data[videoReferencePartBytes : 2*videoReferencePartBytes]
	fixture.parts[3] = data[2*videoReferencePartBytes:]
	fixture.completeErr = fmt.Errorf("lost native merge acknowledgement")
	first, err := CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, req.SHA256, first.SHA256)
	require.Equal(t, 1, fixture.completed)
	replay, err := CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, first.URL, replay.URL)
	require.Equal(t, 1, fixture.completed, "a lost completion acknowledgement cannot merge twice")
}

func TestVideoReferenceMultipartOwnershipTamperExpiryAndBadParts(t *testing.T) {
	store, fixture := newReferenceMultipartFixture(t)
	_, req := multipartImageRequest(t)
	session, err := CreateVideoReferenceUpload(context.Background(), 7, 9, req)
	require.NoError(t, err)
	for _, owner := range [][2]int{{8, 9}, {7, 10}} {
		_, err := ResumeVideoReferenceUpload(context.Background(), owner[0], owner[1], session.Ticket, false)
		require.ErrorIs(t, err, errVideoReferenceUploadInvalid)
	}
	require.Zero(t, fixture.lists)
	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, "native-multipart-id", ticket.UploadID)
	tampered := session.Ticket[:len(session.Ticket)/2] + "!" + session.Ticket[len(session.Ticket)/2+1:]
	_, err = ResumeVideoReferenceUpload(context.Background(), 7, 9, tampered, false)
	require.ErrorIs(t, err, errVideoReferenceUploadInvalid)
	fixture.parts[1] = []byte("partial chunk")
	_, err = ResumeVideoReferenceUpload(context.Background(), 7, 9, session.Ticket, false)
	require.ErrorIs(t, err, errVideoReferenceUploadMismatch)
	_, err = CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadMismatch)
	require.Zero(t, fixture.completed)
	ticket.Expiry = time.Now().Add(-time.Minute)
	expired, err := encodeVideoReferenceTicket(store.keyring, ticket)
	require.NoError(t, err)
	_, err = ResumeVideoReferenceUpload(context.Background(), 7, 9, expired, false)
	require.ErrorIs(t, err, errVideoReferenceUploadExpired)
	require.Equal(t, 1, fixture.aborted)
	_, err = ResumeVideoReferenceUpload(context.Background(), 7, 9, session.Ticket, true)
	require.NoError(t, err)
	require.Equal(t, 2, fixture.aborted)
}

func TestVideoReferenceMultipartHashMismatchStillFailsBeforePublish(t *testing.T) {
	_, fixture := newReferenceMultipartFixture(t)
	data, req := multipartImageRequest(t)
	session, err := CreateVideoReferenceUpload(context.Background(), 7, 9, req)
	require.NoError(t, err)
	data[len(data)-1] = 1
	for n := int32(1); int64(n-1)*videoReferencePartBytes < int64(len(data)); n++ {
		start := int64(n-1) * videoReferencePartBytes
		end := start + videoReferencePartBytes
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		fixture.parts[n] = data[start:end]
	}
	_, err = CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadMismatch)
}
