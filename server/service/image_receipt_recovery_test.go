package service

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const receiptMultiJSON = "{\n  \"created\": 123, \"data\": [{\"b64_json\":\"Zmlyc3Q=\",\"extra\":true},{\"url\":\"https://example.invalid/second\"}], \"usage\":{\"output_tokens\":9}, \"unknown\":[1,2]\n}\n"

type receiptFaultAPI struct {
	*fakeS3
	putFailure   error
	loseACK      bool
	headFailure  error
	beforePut    func()
	attempts     int
	forbid       bool
	checksum     string
	headContexts []error
}

func (f *receiptFaultAPI) PutObject(ctx context.Context, in *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	f.attempts++
	options := s3.Options{}
	for _, opt := range opts {
		opt(&options)
	}
	stack := middleware.NewStack("put", smithyhttp.NewStackRequest)
	for _, opt := range options.APIOptions {
		if err := opt(stack); err != nil {
			return nil, err
		}
	}
	request := smithyhttp.NewStackRequest().(*smithyhttp.Request)
	_, _, err := stack.Build.HandleMiddleware(ctx, request, middleware.HandlerFunc(func(context.Context, interface{}) (interface{}, middleware.Metadata, error) {
		return nil, middleware.Metadata{}, nil
	}))
	if err != nil {
		return nil, err
	}
	f.forbid = request.Header.Get("x-cos-forbid-overwrite") == "true" || aws.ToString(in.IfNoneMatch) == "*"
	f.checksum = aws.ToString(in.ContentMD5)
	if f.beforePut != nil {
		f.beforePut()
	}
	if f.putFailure != nil {
		return nil, f.putFailure
	}
	body, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	sum := md5.Sum(body)
	if f.checksum != base64.StdEncoding.EncodeToString(sum[:]) {
		return nil, &smithy.GenericAPIError{Code: "BadDigest"}
	}
	f.mu.Lock()
	_, exists := f.objects[aws.ToString(in.Key)]
	f.mu.Unlock()
	if exists && f.forbid {
		return nil, &smithy.GenericAPIError{Code: "PreconditionFailed"}
	}
	input := *in
	input.Body = bytes.NewReader(body)
	out, err := f.fakeS3.PutObject(ctx, &input)
	if err == nil && f.loseACK {
		return nil, context.DeadlineExceeded
	}
	return out, err
}
func (f *receiptFaultAPI) HeadObject(ctx context.Context, in *s3.HeadObjectInput, opts ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	f.headContexts = append(f.headContexts, ctx.Err())
	if f.headFailure != nil {
		return nil, f.headFailure
	}
	return f.fakeS3.HeadObject(ctx, in, opts...)
}

func receiptRecoveryFixture(t *testing.T) (*COSObjectStore, *receiptFaultAPI) {
	t.Helper()
	store, api, _ := setupCOSObjectFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageSubmission{}))
	t.Cleanup(SetImageReceiptSpoolRootForTest(filepath.Join(t.TempDir(), "pending")))
	fault := &receiptFaultAPI{fakeS3: api}
	store.api = fault
	t.Cleanup(SetArtifactObjectStoreForTest(store))
	return store, fault
}
func newReceiptSpool(t *testing.T, body string) *ImageReceiptSpool {
	t.Helper()
	id := common.GetUUID() + common.GetUUID()
	key, err := BuildCOSObjectKey(ObjectKindImageReceipt, bytes.Repeat([]byte{1}, 16))
	require.NoError(t, err)
	// Unique receipt key per submission, just as the guard binds the first 16 ID bytes.
	key = key[:len(key)-32] + id[:32]
	row := &model.ImageSubmission{ID: id, RequestHash: strings.Repeat("ab", 32), RequestID: "synthetic", StorageKey: key}
	owned, err := model.ClaimImageSubmission(context.Background(), row)
	require.NoError(t, err)
	require.True(t, owned)
	spool, err := PrepareImageReceipt(row)
	require.NoError(t, err)
	_, err = io.WriteString(spool.File(), body)
	require.NoError(t, err)
	require.NoError(t, spool.Seal(200, "application/json", "{\"n\":2}"))
	t.Cleanup(spool.Close)
	return spool
}

func TestImageReceiptFailedPutRetainedThenExactRecovery(t *testing.T) {
	store, api := receiptRecoveryFixture(t)
	spool := newReceiptSpool(t, receiptMultiJSON)
	api.putFailure = errors.New("synthetic network failure")
	require.Error(t, spool.Publish())
	spool.Close()
	data, err := os.ReadFile(filepath.Join(spool.dir, "body"))
	require.NoError(t, err)
	require.Equal(t, receiptMultiJSON, string(data))
	api.putFailure = nil
	require.NoError(t, RecoverImageReceipts(context.Background(), time.Now()))
	reader, _, err := store.Get(context.Background(), spool.manifest.Submission.StorageKey)
	require.NoError(t, err)
	defer reader.Close()
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, receiptMultiJSON, string(got))
	require.True(t, api.forbid)
	require.NotEmpty(t, api.checksum)
	require.Equal(t, 2, api.attempts)
	_, err = os.Stat(spool.dir)
	require.True(t, errors.Is(err, os.ErrNotExist))
}

func TestImageReceiptLostACKAndMetadataFailure(t *testing.T) {
	_, api := receiptRecoveryFixture(t)
	spool := newReceiptSpool(t, receiptMultiJSON)
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("receipt:fail", func(tx *gorm.DB) { tx.AddError(errors.New("synthetic db failure")) }))
	require.ErrorContains(t, spool.Publish(), "metadata")
	require.Zero(t, api.attempts)
	require.NoError(t, model.DB.Callback().Update().Remove("receipt:fail"))
	api.loseACK = true
	require.NoError(t, spool.Publish())
	require.Equal(t, 1, api.attempts)
	for _, err := range api.headContexts {
		require.NoError(t, err)
	}
	// Same original bytes already committed: recovery must not PUT again.
	require.NoError(t, spool.Publish())
	require.Equal(t, 1, api.attempts)
}

// Exercise the Windows legacy lifecycle on every platform; Windows itself uses
// this temporary-file path instead of the Unix private-directory preflight.
func TestImageReceiptLegacySpoolPreservesDeliveryAndRemovesTemp(t *testing.T) {
	store, api := receiptRecoveryFixture(t)
	persistent := newReceiptSpool(t, receiptMultiJSON)
	file, err := os.CreateTemp(t.TempDir(), "legacy-response-*")
	require.NoError(t, err)
	spool := &ImageReceiptSpool{file: file, legacy: true, manifest: imageReceiptManifest{Version: 1, Submission: persistent.manifest.Submission}}
	t.Cleanup(spool.Close)
	_, err = io.WriteString(file, receiptMultiJSON)
	require.NoError(t, err)
	require.NoError(t, spool.Seal(200, "application/json", "{\"n\":2}"))
	require.NoError(t, spool.Publish())
	reader, _, err := store.Get(context.Background(), spool.manifest.Submission.StorageKey)
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, receiptMultiJSON, string(got))
	require.Equal(t, 1, api.attempts)
	spool.Close()
	_, err = os.Stat(file.Name())
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestImageReceiptRejectsOwnerCorruptionAndConflictingObject(t *testing.T) {
	for _, mode := range []string{"owner", "body", "shared", "head_unknown"} {
		t.Run(mode, func(t *testing.T) {
			_, api := receiptRecoveryFixture(t)
			spool := newReceiptSpool(t, receiptMultiJSON)
			switch mode {
			case "owner":
				require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Where("id = ?", spool.manifest.Submission.ID).Update("owner_nonce", common.GetUUID()).Error)
			case "body":
				require.NoError(t, os.WriteFile(filepath.Join(spool.dir, "body"), []byte("corrupt"), 0600))
			case "shared":
				api.objects[spool.manifest.Submission.StorageKey] = memoryStoredObject{Body: bytes.Repeat([]byte("x"), len(receiptMultiJSON)), ContentType: imageReceiptStorageType}
			case "head_unknown":
				api.headFailure = errors.New("unknown transport https://signed.invalid/?SECRET")
			}
			require.Error(t, spool.Publish())
			require.Zero(t, api.attempts)
			_, err := os.Stat(filepath.Join(spool.dir, "manifest.json"))
			require.NoError(t, err)
		})
	}
}

func TestImageReceiptCleanupDuringPutNeverRevivesIdentity(t *testing.T) {
	_, api := receiptRecoveryFixture(t)
	spool := newReceiptSpool(t, receiptMultiJSON)
	entered, release := make(chan struct{}), make(chan struct{})
	api.beforePut = func() { close(entered); <-release }
	done := make(chan error, 1)
	go func() { done <- spool.Publish() }()
	<-entered
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Where("id = ?", spool.manifest.Submission.ID).Update("created_at", time.Now().Add(-25*time.Hour).Unix()).Error)
	require.NoError(t, CleanupImageReceipts(context.Background(), time.Now()))
	close(release)
	require.ErrorIs(t, <-done, errImageReceiptExpired)
	spool.Close()
	var row model.ImageSubmission
	require.NoError(t, model.DB.First(&row, "id = ?", spool.manifest.Submission.ID).Error)
	require.Empty(t, row.StorageKey)
	var lease model.COSObjectLease
	require.NoError(t, model.DB.First(&lease, "object_key = ?", spool.manifest.Submission.StorageKey).Error)
	_, err := api.HeadObject(context.Background(), &s3.HeadObjectInput{Key: aws.String(spool.manifest.Submission.StorageKey)})
	require.True(t, isObjectNotFound(err))
	require.Equal(t, 1, api.attempts)
}

func TestImageReceiptCapacityAndFairRecovery(t *testing.T) {
	_, api := receiptRecoveryFixture(t)
	var spools []*ImageReceiptSpool
	for i := 0; i < imageReceiptSpoolSlots; i++ {
		spool := newReceiptSpool(t, fmt.Sprintf("{\"image\":%d}", i))
		spools = append(spools, spool)
		spool.Close()
	}
	_, err := PrepareImageReceipt(&spools[0].manifest.Submission)
	require.Error(t, err)
	// Four corrupt oldest entries must not permanently starve valid later work.
	for _, spool := range spools[:4] {
		require.NoError(t, os.WriteFile(filepath.Join(spool.dir, "body"), []byte("bad"), 0600))
	}
	require.NoError(t, RecoverImageReceipts(context.Background(), time.Now()))
	require.Zero(t, api.attempts)
	require.NoError(t, RecoverImageReceipts(context.Background(), time.Now()))
	require.Equal(t, 4, api.attempts)
}

func TestImageReceiptPersistentRootPreflight(t *testing.T) {
	root := t.TempDir()
	t.Cleanup(SetImageReceiptSpoolRootForTest(root))
	require.NoError(t, os.Chmod(root, 0755))
	require.Error(t, withImageReceiptSpoolLock(func(string) error { return nil }))
	require.NoError(t, os.Chmod(root, 0700))
	require.NoError(t, withImageReceiptSpoolLock(func(string) error { return nil }))
}

func TestImageReceiptSDKSignsChecksumAndForbidOverwrite(t *testing.T) {
	store, _ := receiptRecoveryFixture(t)
	var mu sync.Mutex
	var stored []byte
	var headers http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodHead:
			if stored == nil {
				w.Header().Set("X-Amz-Error-Code", "NotFound")
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Type", imageReceiptStorageType)
			w.Header().Set("Content-Length", fmt.Sprint(len(stored)))
			w.Header().Set("ETag", fmt.Sprintf("\"%x\"", md5.Sum(stored)))
		case http.MethodPut:
			headers = r.Header.Clone()
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(400)
				return
			}
			checksum := md5.Sum(body)
			if r.Header.Get("Content-MD5") != base64.StdEncoding.EncodeToString(checksum[:]) {
				w.WriteHeader(400)
				return
			}
			if stored != nil {
				w.WriteHeader(409)
				return
			}
			stored = body
			w.Header().Set("ETag", fmt.Sprintf("\"%x\"", checksum))
		default:
			w.WriteHeader(405)
		}
	}))
	defer server.Close()
	client := s3.NewFromConfig(aws.Config{Region: "ap-guangzhou", Credentials: credentials.NewStaticCredentialsProvider("owned-test-id", strings.Repeat("t", 32), ""), HTTPClient: server.Client()}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(server.URL)
		o.UsePathStyle = true
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	})
	store.api = client
	spool := newReceiptSpool(t, receiptMultiJSON)
	require.NoError(t, spool.Publish())
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, receiptMultiJSON, string(stored))
	require.Equal(t, "true", headers.Get("x-cos-forbid-overwrite"))
	require.Contains(t, headers.Get("Authorization"), "content-md5")
	require.Contains(t, headers.Get("Authorization"), "x-cos-forbid-overwrite")
	require.Empty(t, headers.Get("cf-copy-destination-if-none-match"))
}

func TestImageReceiptExpiredAndIncompleteStagingNeverPublishes(t *testing.T) {
	_, api := receiptRecoveryFixture(t)
	spool := newReceiptSpool(t, receiptMultiJSON)
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Where("id = ?", spool.manifest.Submission.ID).Update("created_at", time.Now().Add(-25*time.Hour).Unix()).Error)
	require.ErrorIs(t, spool.Publish(), errImageReceiptExpired)
	spool.Close()
	require.Zero(t, api.attempts)
	_, err := os.Stat(spool.dir)
	require.True(t, errors.Is(err, os.ErrNotExist))
	row := spool.manifest.Submission
	row.ID = common.GetUUID() + common.GetUUID()
	row.OwnerNonce = common.GetUUID()
	partial, err := PrepareImageReceipt(&row)
	require.NoError(t, err)
	_, err = io.WriteString(partial.File(), "incomplete")
	require.NoError(t, err)
	partial.DiscardIncomplete()
	partial.Close()
	_, err = os.Stat(partial.dir)
	require.True(t, errors.Is(err, os.ErrNotExist))
	// A sealed complete response is never discarded by the incomplete-body path.
	complete := newReceiptSpool(t, receiptMultiJSON)
	complete.DiscardIncomplete()
	complete.Close()
	_, err = os.Stat(complete.dir)
	require.NoError(t, err)
}
