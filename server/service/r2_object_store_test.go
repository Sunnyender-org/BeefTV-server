package service

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stretchr/testify/require"
)

type fakeS3 struct {
	metadata  map[string]map[string]string
	mu        sync.Mutex
	objects   map[string]memoryStoredObject
	puts      int
	putErr    error
	getErr    error
	copyErr   error
	deleteErr error
}

type fakeS3Presigner struct {
	url           string
	key           string
	expires       time.Duration
	contentType   string
	contentLength int64
}

func (f *fakeS3Presigner) PresignPutObject(ctx context.Context, params *s3.PutObjectInput, options ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	settings := s3.PresignOptions{}
	for _, option := range options {
		option(&settings)
	}
	f.expires = settings.Expires
	f.contentType = ""
	f.contentLength = 0
	signed := http.Header{}
	if params != nil && params.Key != nil {
		f.key = *params.Key
	}
	if params != nil && params.ContentType != nil {
		f.contentType = *params.ContentType
		signed.Set("Content-Type", *params.ContentType)
	}
	if params != nil && params.ContentLength != nil {
		f.contentLength = *params.ContentLength
		signed.Set("Content-Length", strconv.FormatInt(*params.ContentLength, 10))
	}
	url := f.url
	if url == "" {
		url = "https://bucket.example.invalid/upload"
	}
	return &v4.PresignedHTTPRequest{URL: url, Method: http.MethodPut, SignedHeader: signed}, nil
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: map[string]memoryStoredObject{}, metadata: map[string]map[string]string{}}
}

func (f *fakeS3) PutObject(ctx context.Context, params *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.putErr != nil {
		return nil, f.putErr
	}
	if params == nil || params.Key == nil || params.Body == nil {
		return nil, errors.New("missing object")
	}
	if params.ServerSideEncryption != "" {
		return nil, errors.New("R2 does not support the S3 server-side-encryption request header")
	}
	body, err := io.ReadAll(params.Body)
	if err != nil {
		return nil, err
	}
	if params.ContentLength != nil && *params.ContentLength != int64(len(body)) {
		return nil, errors.New("content-length does not match body")
	}
	contentType := ""
	if params.ContentType != nil {
		contentType = *params.ContentType
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts++
	f.objects[*params.Key] = memoryStoredObject{Body: body, ContentType: contentType}
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeS3) GetObject(ctx context.Context, params *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.getErr != nil {
		return nil, f.getErr
	}
	f.mu.Lock()
	obj, ok := f.objects[*params.Key]
	f.mu.Unlock()
	if !ok {
		return nil, &types.NoSuchKey{}
	}
	length := int64(len(obj.Body))
	body := obj.Body
	out := &s3.GetObjectOutput{ContentType: &obj.ContentType, ContentLength: &length}
	// A ranged read must answer with the requested slice and the total size, which
	// is what the duration probe relies on.
	if params.Range != nil {
		start, end, ok := parseFakeRange(*params.Range, length)
		if !ok {
			return nil, errors.New("InvalidRange")
		}
		body = obj.Body[start : end+1]
		got := int64(len(body))
		total := fmt.Sprintf("bytes %d-%d/%d", start, end, length)
		out.Body = io.NopCloser(bytes.NewReader(body))
		out.ContentLength = &got
		out.ContentRange = &total
		return out, nil
	}
	out.Body = io.NopCloser(bytes.NewReader(body))
	return out, nil
}

func parseFakeRange(header string, size int64) (int64, int64, bool) {
	var start, end int64
	if _, err := fmt.Sscanf(header, "bytes=%d-%d", &start, &end); err != nil {
		return 0, 0, false
	}
	if start < 0 || end < start || start >= size {
		return 0, 0, false
	}
	if end >= size {
		end = size - 1
	}
	return start, end, true
}

func (f *fakeS3) DeleteObject(ctx context.Context, params *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	deleteErr := f.deleteErr
	if deleteErr == nil {
		delete(f.objects, *params.Key)
	}
	f.mu.Unlock()
	if deleteErr != nil {
		return nil, deleteErr
	}
	return &s3.DeleteObjectOutput{}, nil
}

func (f *fakeS3) CopyObject(ctx context.Context, params *s3.CopyObjectInput, opts ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.copyErr != nil {
		return nil, f.copyErr
	}
	if params == nil || params.Key == nil || params.CopySource == nil {
		return nil, errors.New("missing object")
	}
	options := s3.Options{}
	for _, option := range opts {
		option(&options)
	}
	stack := middleware.NewStack("copy", smithyhttp.NewStackRequest)
	for _, option := range options.APIOptions {
		if err := option(stack); err != nil {
			return nil, err
		}
	}
	request := smithyhttp.NewStackRequest().(*smithyhttp.Request)
	_, _, err := stack.Build.HandleMiddleware(ctx, request, middleware.HandlerFunc(func(_ context.Context, _ interface{}) (interface{}, middleware.Metadata, error) {
		return nil, middleware.Metadata{}, nil
	}))
	if err != nil {
		return nil, err
	}
	absentOnly := request.Header.Get("cf-copy-destination-if-none-match") == "*" || request.Header.Get("x-cos-forbid-overwrite") == "true"
	src := *params.CopySource
	if slash := strings.IndexByte(src, '/'); slash >= 0 {
		src = src[slash+1:]
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.objects[*params.Key]; absentOnly && exists {
		return nil, &smithy.GenericAPIError{Code: "PreconditionFailed", Message: "destination already exists"}
	}
	obj, ok := f.objects[src]
	if !ok {
		return nil, &types.NoSuchKey{}
	}
	copied := memoryStoredObject{Body: append([]byte(nil), obj.Body...), ContentType: obj.ContentType, SHA256: obj.SHA256}
	if params.ContentType != nil && *params.ContentType != "" {
		copied.ContentType = *params.ContentType
	}
	if f.objects == nil {
		f.objects = map[string]memoryStoredObject{}
	}
	f.objects[*params.Key] = copied
	return &s3.CopyObjectOutput{}, nil
}

func (f *fakeS3) HeadObject(ctx context.Context, params *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	obj, ok := f.objects[*params.Key]
	f.mu.Unlock()
	if !ok {
		return nil, &types.NoSuchKey{}
	}
	length := int64(len(obj.Body))
	etag := fmt.Sprintf("\"%x\"", md5.Sum(obj.Body))
	return &s3.HeadObjectOutput{ContentType: &obj.ContentType, ContentLength: &length, Metadata: f.metadata[*params.Key], ETag: &etag}, nil
}

func TestR2ObjectStorePresignsAndHeadsManagedVideo(t *testing.T) {
	api := newFakeS3()
	presigner := &fakeS3Presigner{url: "https://bucket.example.invalid/video?signature=secret"}
	store := NewR2ObjectStoreWithClients(api, presigner, ObjectStorageSettings{Bucket: "example-objects"})
	key, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0x42}, 16))
	require.NoError(t, err)

	uploadURL, err := store.PresignPut(context.Background(), key, 15*time.Minute)
	require.NoError(t, err)
	require.Equal(t, presigner.url, uploadURL)
	require.Equal(t, key, presigner.key)
	require.Equal(t, 15*time.Minute, presigner.expires)

	_, err = store.Put(context.Background(), key, bytes.NewReader([]byte("mp4-bytes")), "video/mp4")
	require.NoError(t, err)
	meta, err := store.Head(context.Background(), key)
	require.NoError(t, err)
	require.Equal(t, "video/mp4", meta.ContentType)
	require.Equal(t, int64(9), meta.SizeBytes)
}

func TestR2ObjectStoreCopyReplacesDestinationAndContentType(t *testing.T) {
	api := newFakeS3()
	store := NewR2ObjectStoreWithClients(api, nil, ObjectStorageSettings{Bucket: "example-objects"})
	src, err := BuildOpaqueObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{0x21}, 16))
	require.NoError(t, err)
	dst, err := BuildOpaqueObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{0x22}, 16))
	require.NoError(t, err)
	_, err = store.Put(context.Background(), src, bytes.NewReader([]byte("png-bytes")), "application/octet-stream")
	require.NoError(t, err)
	require.NoError(t, store.Copy(context.Background(), src, dst, "image/png"))
	reader, meta, err := store.Get(context.Background(), dst)
	require.NoError(t, err)
	defer reader.Close()
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, []byte("png-bytes"), got)
	require.Equal(t, "image/png", meta.ContentType)
}

func TestPresignConstrainedPutRejectsOversizeDeclaration(t *testing.T) {
	presigner := &fakeS3Presigner{url: "https://bucket.example.invalid/put"}
	store := NewR2ObjectStoreWithClients(newFakeS3(), presigner, ObjectStorageSettings{Bucket: "example-objects"})
	key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{0x33}, 16))
	require.NoError(t, err)
	_, err = store.PresignConstrainedPut(context.Background(), key, time.Minute, "image/png", VideoReferenceImageMaxBytes+1)
	require.ErrorContains(t, err, "size limit")
}

func TestR2ObjectStorePutGetDeleteAndSignedURL(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	api := newFakeS3()
	store := NewR2ObjectStoreWithAPI(api, ObjectStorageSettings{
		Bucket:          "example-objects",
		DeliveryBaseURL: "https://images.example.invalid",
		Keyring:         keyring,
		WorkerTokenTTL:  time.Minute,
	})
	objectID := bytes.Repeat([]byte{0x55}, 16)
	key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, objectID)
	require.NoError(t, err)

	stored, err := store.Put(context.Background(), key, bytes.NewReader([]byte("png-bytes")), "image/png")
	require.NoError(t, err)
	require.Equal(t, int64(9), stored.SizeBytes)
	require.Len(t, stored.SHA256Hex, 64)

	reader, meta, err := store.Get(context.Background(), key)
	require.NoError(t, err)
	defer reader.Close()
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, []byte("png-bytes"), got)
	require.Equal(t, "image/png", meta.ContentType)

	url, err := store.SignedURL(context.Background(), key, time.Minute)
	require.NoError(t, err)
	require.Contains(t, url, "https://images.example.invalid/o/")
	require.NotContains(t, url, key)

	require.NoError(t, store.Delete(context.Background(), key))
	require.NoError(t, store.Delete(context.Background(), key))
}

func TestR2ObjectStoreRejectsLocalKeysAndHonorsCancel(t *testing.T) {
	store := NewR2ObjectStoreWithAPI(newFakeS3(), ObjectStorageSettings{Bucket: "example-objects"})
	_, err := store.Put(context.Background(), "1/art_x/file.png", bytes.NewReader([]byte("x")), "image/png")
	require.Error(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	objectID := bytes.Repeat([]byte{0x66}, 16)
	key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, objectID)
	require.NoError(t, err)
	_, err = store.Put(ctx, key, bytes.NewReader([]byte("x")), "image/png")
	require.ErrorIs(t, err, context.Canceled)
}

func TestObjectPutMaxBytesAllowsGeneratedFilesAboveUploadCap(t *testing.T) {
	imageID := bytes.Repeat([]byte{0x10}, 16)
	fileID := bytes.Repeat([]byte{0x11}, 16)
	imageKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, imageID)
	require.NoError(t, err)
	fileKey, err := BuildOpaqueObjectKey(ObjectKindArtifactFile, fileID)
	require.NoError(t, err)
	require.EqualValues(t, VideoReferenceImageMaxBytes, objectPutMaxBytes(imageKey))
	require.EqualValues(t, artifactFileObjectCeiling(), objectPutMaxBytes(fileKey))
	require.EqualValues(t, MaxArtifactUploadFileSize, objectPutMaxBytes("1/art_old/deck.pptx"))
	videoKey, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0x12}, 16))
	require.NoError(t, err)
	require.EqualValues(t, MaxManagedVideoBytes, objectPutMaxBytes(videoKey))
}

func TestR2ObjectStoreRejectsOversizedImageButAcceptsGeneratedFileOverUploadCap(t *testing.T) {
	store := NewR2ObjectStoreWithAPI(newFakeS3(), ObjectStorageSettings{Bucket: "example-objects"})
	imageKey, err := BuildOpaqueObjectKey(ObjectKindArtifactImage, bytes.Repeat([]byte{0x12}, 16))
	require.NoError(t, err)
	fileKey, err := BuildOpaqueObjectKey(ObjectKindArtifactFile, bytes.Repeat([]byte{0x13}, 16))
	require.NoError(t, err)

	overUpload := bytes.Repeat([]byte("a"), int(MaxArtifactUploadFileSize)+1)
	_, err = store.Put(context.Background(), imageKey, bytes.NewReader(overUpload), "image/png")
	require.ErrorContains(t, err, "size limit")

	stored, err := store.Put(context.Background(), fileKey, bytes.NewReader(overUpload), PresentationPPTXMimeType)
	require.NoError(t, err)
	require.EqualValues(t, len(overUpload), stored.SizeBytes)
}

func TestHybridObjectStoreRoutesLegacyAndOpaqueKeys(t *testing.T) {
	local := NewLocalObjectStore(t.TempDir())
	r2 := NewInMemoryObjectStore()
	hybrid := NewHybridObjectStore(local, r2)

	localKey := "1/art_old/notes.txt"
	_, err := hybrid.Put(context.Background(), localKey, strings.NewReader("legacy-bytes"), "text/plain")
	require.NoError(t, err)
	reader, _, err := hybrid.Get(context.Background(), localKey)
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, []byte("legacy-bytes"), got)
	require.Equal(t, 0, r2.PutCalls)
	_, _, err = r2.Get(context.Background(), localKey)
	require.Error(t, err)

	objectID := bytes.Repeat([]byte{0x14}, 16)
	opaqueKey, err := BuildOpaqueObjectKey(ObjectKindArtifactImage, objectID)
	require.NoError(t, err)
	_, err = hybrid.Put(context.Background(), opaqueKey, bytes.NewReader([]byte("r2-bytes")), "image/png")
	require.NoError(t, err)
	require.Equal(t, 1, r2.PutCalls)
	_, _, err = local.Get(context.Background(), opaqueKey)
	require.Error(t, err)
	reader, _, err = hybrid.Get(context.Background(), opaqueKey)
	require.NoError(t, err)
	got, err = io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, []byte("r2-bytes"), got)

	require.NoError(t, hybrid.Delete(context.Background(), localKey))
	_, _, err = hybrid.Get(context.Background(), localKey)
	require.Error(t, err)
}

func TestR2BackendPutFailureDoesNotWriteLocal(t *testing.T) {
	dir := t.TempDir()
	local := NewLocalObjectStore(dir)
	failing := NewInMemoryObjectStore()
	failing.PutErr = errors.New("r2 unavailable")
	restoreStore := SetArtifactObjectStoreForTest(failing)
	restoreBackend := SetObjectStorageBackendForTest(ObjectStorageBackendR2)
	t.Cleanup(func() {
		restoreStore()
		restoreBackend()
	})

	key, err := BuildArtifactStorageKey(7, "art_no_local", "result.png")
	require.NoError(t, err)
	_, err = GetArtifactObjectStore().Put(context.Background(), key, bytes.NewReader([]byte("image")), "image/png")
	require.Error(t, err)
	_, _, err = local.Get(context.Background(), key)
	require.Error(t, err)
}

func TestR2ObjectStoreReadsABoundedRange(t *testing.T) {
	api := newFakeS3()
	const key = "artifact/source/v1/0123456789abcdef0123456789abcdef"
	payload := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	_, err := api.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket:      aws.String("bucket"),
		Key:         aws.String(key),
		Body:        bytes.NewReader(payload),
		ContentType: aws.String("video/mp4"),
	})
	require.NoError(t, err)
	store := NewR2ObjectStoreWithClients(api, nil, ObjectStorageSettings{Bucket: "bucket"})

	data, meta, err := store.GetRange(context.Background(), key, 4, 6)
	require.NoError(t, err)
	require.Equal(t, "456789", string(data))
	require.EqualValues(t, len(payload), meta.SizeBytes, "the total size must come from Content-Range")

	_, _, err = store.GetRange(context.Background(), key, -1, 4)
	require.Error(t, err)
	_, _, err = store.GetRange(context.Background(), key, 0, 0)
	require.Error(t, err)
	_, _, err = store.GetRange(context.Background(), "not-a-key", 0, 4)
	require.Error(t, err)
}

func TestImageReceiptUsesSharedR2AcrossLocalRoots(t *testing.T) {
	api := newFakeS3()
	r2 := NewR2ObjectStoreWithClients(api, nil, ObjectStorageSettings{Bucket: "bucket"})
	localA, localB := NewLocalObjectStore(t.TempDir()), NewLocalObjectStore(t.TempDir())
	a, b := NewHybridObjectStore(localA, r2), NewHybridObjectStore(localB, r2)
	key, err := BuildOpaqueObjectKey(ObjectKindImageReceipt, bytes.Repeat([]byte{0x42}, 16))
	require.NoError(t, err)
	require.Equal(t, MaxImageReceiptBytes, objectPutMaxBytes(key))
	_, err = a.Put(context.Background(), key, strings.NewReader(`{"data":["paid"]}`), "application/json")
	require.NoError(t, err)
	_, _, err = localA.Get(context.Background(), key)
	require.Error(t, err)
	body, _, err := b.Get(context.Background(), key)
	require.NoError(t, err)
	data, err := io.ReadAll(body)
	body.Close()
	require.NoError(t, err)
	require.Equal(t, `{"data":["paid"]}`, string(data))
	require.NoError(t, b.Delete(context.Background(), key))
	_, _, err = a.Get(context.Background(), key)
	require.Error(t, err)
}

type imageReceiptBodyS3 struct {
	*fakeS3
	expected io.Reader
	t        *testing.T
}

func (s *imageReceiptBodyS3) PutObject(ctx context.Context, input *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	require.Same(s.t, s.expected, input.Body, "seekable receipt must reach S3 without a full-body memory copy")
	return s.fakeS3.PutObject(ctx, input, opts...)
}
func TestImageReceiptR2UsesSeekableBodyWithoutBufferCopy(t *testing.T) {
	body := strings.NewReader(`{"data":["image"]}`)
	api := &imageReceiptBodyS3{newFakeS3(), body, t}
	store := NewR2ObjectStoreWithClients(api, nil, ObjectStorageSettings{Bucket: "bucket"})
	key, err := BuildOpaqueObjectKey(ObjectKindImageReceipt, bytes.Repeat([]byte{0x43}, 16))
	require.NoError(t, err)
	object, err := store.Put(context.Background(), key, body, "application/json")
	require.NoError(t, err)
	require.EqualValues(t, 18, object.SizeBytes)
	result, _, err := store.Get(context.Background(), key)
	require.NoError(t, err)
	defer result.Close()
	data, err := io.ReadAll(result)
	require.NoError(t, err)
	require.Equal(t, `{"data":["image"]}`, string(data))
}

func TestR2ObjectStorePutSpoolsNonSeekerTransientVideoToFile(t *testing.T) {
	var bodyIsFile bool
	api := &nonSeekerVideoInspectS3{
		fakeS3: newFakeS3(),
		onPut: func(body io.Reader) {
			_, bodyIsFile = body.(*os.File)
		},
	}
	store := NewR2ObjectStoreWithClients(api, nil, ObjectStorageSettings{Bucket: "bucket"})
	key, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0x44}, 16))
	require.NoError(t, err)
	stored, err := store.Put(context.Background(), key, io.NopCloser(bytes.NewReader([]byte("video"))), "video/mp4")
	require.NoError(t, err)
	require.True(t, bodyIsFile, "non-seekable transient video must spool to a temp file rather than buffering in RAM")
	require.EqualValues(t, 5, stored.SizeBytes)
}

type nonSeekerVideoInspectS3 struct {
	*fakeS3
	onPut func(io.Reader)
}

func (s *nonSeekerVideoInspectS3) PutObject(ctx context.Context, input *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	if s.onPut != nil {
		s.onPut(input.Body)
	}
	return s.fakeS3.PutObject(ctx, input, opts...)
}
