package service

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec G501 -- mirrors COS Content-MD5 transport integrity in the fixture.
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

// Receipts have a separate backing store. The API cannot accidentally pass a
// media GET/PUT by using the receipt-read allowance.
var errGeneratedDeliveryHead = errors.New("temporary post-PUT HEAD failure")

type generatedDeliveryAPI struct {
	*fakeS3
	receipts                    *fakeS3
	mediaGets, mediaPuts, heads atomic.Int32
	copies                      atomic.Int32
	receiptGets                 atomic.Int32
	failNextExistingHead        atomic.Bool
	omitNextExistingETag        atomic.Bool
	omitAllETags                atomic.Bool
	allowMediaRead              bool
}

func (f *generatedDeliveryAPI) GetObject(ctx context.Context, in *s3.GetObjectInput, opts ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	if kind, _, _ := ParseObjectKey(aws.ToString(in.Key)); kind == ObjectKindImageReceipt {
		f.receiptGets.Add(1)
		return f.receipts.GetObject(ctx, in, opts...)
	}
	f.mediaGets.Add(1)
	if !f.allowMediaRead {
		return nil, errors.New("API media GET forbidden")
	}
	return f.fakeS3.GetObject(ctx, in, opts...)
}

func (f *generatedDeliveryAPI) PutObject(ctx context.Context, in *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	if kind, _, _ := ParseObjectKey(aws.ToString(in.Key)); kind == ObjectKindImageReceipt {
		return f.receipts.PutObject(ctx, in, opts...)
	}
	f.mediaPuts.Add(1)
	return nil, errors.New("API media PUT forbidden")
}

func (f *generatedDeliveryAPI) HeadObject(ctx context.Context, in *s3.HeadObjectInput, opts ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	f.heads.Add(1)
	if kind, _, _ := ParseObjectKey(aws.ToString(in.Key)); kind == ObjectKindImageReceipt {
		return f.receipts.HeadObject(ctx, in, opts...)
	}
	out, err := f.fakeS3.HeadObject(ctx, in, opts...)
	if err == nil && f.failNextExistingHead.Swap(false) {
		return nil, errGeneratedDeliveryHead
	}
	if err == nil && out != nil && (f.omitAllETags.Load() || f.omitNextExistingETag.Swap(false)) {
		cloned := *out
		cloned.ETag = nil
		return &cloned, nil
	}
	return out, err
}

func (f *generatedDeliveryAPI) CopyObject(ctx context.Context, in *s3.CopyObjectInput, opts ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	f.copies.Add(1)
	return f.fakeS3.CopyObject(ctx, in, opts...)
}

type generatedDeliveryFixture struct {
	api                         *generatedDeliveryAPI
	transfers, validatorReads   atomic.Int32
	inlineUploads               atomic.Int32
	validatorFails, lostReceipt atomic.Bool
	failNextURLTransfer         atomic.Bool
	receiptSizeDelta            atomic.Int64
	lastURLSource               atomic.Value
	validatedKey, validatedSHA  atomic.Value
	png                         []byte
	urlObjects                  map[string]memoryStoredObject
}

func newGeneratedDeliveryFixture(t *testing.T) *generatedDeliveryFixture {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.COSObjectLease{}))
	f := &generatedDeliveryFixture{api: &generatedDeliveryAPI{fakeS3: newFakeS3(), receipts: newFakeS3()}, png: tinyPNG(t)}
	client := s3.NewFromConfig(aws.Config{Region: "ap-guangzhou", Credentials: credentials.NewStaticCredentialsProvider("test-id", "test-key", "")}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos.ap-guangzhou.myqcloud.com")
	})
	store := newCOSObjectStore(f.api, s3.NewPresignClient(client), "owned-12345678")
	oldCOS, oldMedia, oldBackend := cosObjectStore, mediaStorageBackend, objectStorageBackend
	cosObjectStore, mediaStorageBackend, objectStorageBackend = store, mediaStorageBackendCOS, ObjectStorageBackendLocal
	t.Cleanup(func() { cosObjectStore, mediaStorageBackend, objectStorageBackend = oldCOS, oldMedia, oldBackend })
	router := &HybridObjectStore{local: NewLocalObjectStore(t.TempDir()), cos: store}
	t.Cleanup(SetArtifactObjectStoreForTest(router))
	keys, _ := validatorTestKeys(t)
	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.transfers.Add(1)
		require.Equal(t, http.MethodPost, r.Method)
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		metadata, domain, data := raw, "cos-image-transfer-v1", f.png
		inline := r.URL.Path == "/internal/cos-image-upload"
		if inline {
			f.inlineUploads.Add(1)
			metadata, err = base64.RawURLEncoding.DecodeString(r.Header.Get("X-Transfer-Metadata"))
			require.NoError(t, err)
			domain, data = "cos-image-upload-v1", raw
		} else {
			require.Equal(t, "/internal/cos-image-transfer", r.URL.Path)
			require.Less(t, len(raw), 4096, "control request contains no media body")
		}
		require.Equal(t, base64.RawURLEncoding.EncodeToString(referenceValidationMAC(testKeyMaterial(0x55), domain, metadata)), r.Header.Get("X-Transfer-Signature"))
		var job struct {
			Key    string `json:"object_key"`
			Source string `json:"source_url"`
			Target string `json:"target_url"`
			Size   int64  `json:"size"`
			Mime   string `json:"content_type"`
			MD5    string `json:"content_md5"`
		}
		require.NoError(t, common.Unmarshal(metadata, &job))
		target, err := url.Parse(job.Target)
		require.NoError(t, err)
		require.Equal(t, validatorTestHost, target.Host)
		require.Equal(t, "/"+job.Key, target.Path)
		require.Contains(t, target.Query().Get("X-Amz-SignedHeaders"), "x-cos-forbid-overwrite")
		if inline {
			digest := md5.Sum(data) // #nosec G401 -- COS transport checksum, not authentication.
			require.Equal(t, base64.StdEncoding.EncodeToString(digest[:]), job.MD5)
			require.EqualValues(t, len(data), job.Size)
			require.EqualValues(t, len(data), r.ContentLength)
			require.Contains(t, []string{"image/png", "image/jpeg", "image/webp", "image/gif", "image/svg+xml"}, job.Mime)
			require.Equal(t, job.Mime, r.Header.Get("Content-Type"))
			require.Contains(t, target.Query().Get("X-Amz-SignedHeaders"), "content-md5")
			kind, id, parseErr := ParseObjectKey(job.Key)
			require.NoError(t, parseErr)
			require.Contains(t, []ObjectKind{ObjectKindTransientImage, ObjectKindTransientImageJob}, kind)
			canonical, keyErr := BuildCOSObjectKey(kind, id)
			require.NoError(t, keyErr)
			require.Equal(t, canonical, job.Key)
		} else {
			require.True(t, strings.HasPrefix(job.Source, "https://provider.example.invalid/") || strings.HasPrefix(job.Source, "https://1250000003.vod2.myqcloud.com/"))
			f.lastURLSource.Store(job.Source)
			if f.failNextURLTransfer.Swap(false) {
				w.WriteHeader(http.StatusUnprocessableEntity)
				io.WriteString(w, `{"error":"source_invalid"}`)
				return
			}
		}
		storedMime := "image/png"
		if inline && job.Mime != "" {
			storedMime = job.Mime
		} else if !inline && f.urlObjects != nil {
			if override, ok := f.urlObjects[job.Source]; ok {
				data = override.Body
				storedMime = override.ContentType
			}
		}
		f.api.mu.Lock()
		_, existed := f.api.objects[job.Key]
		f.api.objects[job.Key] = memoryStoredObject{Body: append([]byte(nil), data...), ContentType: storedMime}
		f.api.mu.Unlock()
		require.False(t, existed, "a confirmed object must not be transferred again")
		if f.lostReceipt.Load() {
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"error":"cos_stream_failed"}`)
			return
		}
		fmt.Fprintf(w, `{"size":%d}`, int64(len(data))+f.receiptSizeDelta.Load())
	}))
	t.Cleanup(worker.Close)
	t.Cleanup(SetImageDeliveryForTest(NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode: ImageDeliveryModeCOSRedirect, Store: router, Keyring: ring, DeliveryBaseURL: worker.URL,
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			t.Error("API must not download provider images on the remote path")
			return nil, "", errors.New("API download forbidden")
		},
	})))
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	generatedImageTestTransport(t, func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Host == validatorTestHost {
			f.validatorReads.Add(1)
			out, readErr := f.api.fakeS3.GetObject(r.Context(), &s3.GetObjectInput{Key: aws.String(strings.TrimPrefix(r.URL.Path, "/"))})
			require.NoError(t, readErr)
			defer out.Body.Close()
			f.api.mu.Lock()
			stored := f.api.objects[strings.TrimPrefix(r.URL.Path, "/")]
			digest := sha256.Sum256(stored.Body)
			f.api.mu.Unlock()
			etag := fmt.Sprintf("\"%x\"", digest)
			if match := r.Header.Get("If-Match"); match != "" {
				require.Equal(t, etag, match)
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", fmt.Sprint(*out.ContentLength))
			_, err := io.Copy(w, out.Body)
			require.NoError(t, err)
		} else {
			require.Equal(t, "validator.example.invalid", r.URL.Host)
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var job referenceValidationRequest
			require.NoError(t, common.Unmarshal(raw, &job))
			f.validatedKey.Store(job.Key)
			f.validatedSHA.Store(job.SHA256)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if f.validatorFails.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
			} else {
				handler.ServeHTTP(w, r)
			}
		}
		return w.Result(), nil
	})
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid/validate")
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	oldAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://api.example.invalid"
	t.Cleanup(func() { system_setting.ServerAddress = oldAddress })
	return f
}

func generatedDeliveryResponse(t *testing.T, count int) []byte {
	t.Helper()
	data := make([]dto.ImageData, count)
	for i := range data {
		data[i] = dto.ImageData{Url: fmt.Sprintf("https://provider.example.invalid/%d.png", i), RevisedPrompt: "preserved prompt"}
	}
	body, err := common.Marshal(map[string]any{"data": data, "task_id": "original-provider-task", "usage": map[string]any{"images": count}})
	require.NoError(t, err)
	return body
}

func TestGeneratedImageDeliveryMultiImageURLRecoveryUsesOnlyReceiptAndHEAD(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	task.PrivateData.ImageRecovery.OutputCount = 2
	require.NoError(t, task.Update())
	f := newGeneratedDeliveryFixture(t)
	require.NoError(t, CompleteSyncImage(context.Background(), task, generatedDeliveryResponse(t, 2)))
	require.Equal(t, model.TaskBillingSettled, task.PrivateData.BillingState)
	require.EqualValues(t, 2, f.transfers.Load())
	require.EqualValues(t, 4, f.validatorReads.Load())
	f.api.receipts.mu.Lock()
	receipt := append([]byte(nil), f.api.receipts.objects[task.PrivateData.ResultObjectKey].Body...)
	f.api.receipts.mu.Unlock()
	require.Less(t, len(receipt), 4096)
	var saved durableImageResult
	require.NoError(t, common.Unmarshal(receipt, &saved))
	require.Empty(t, saved.Images)
	require.Len(t, saved.Objects, 2)
	require.NotEqual(t, saved.Objects[0].Key, saved.Objects[1].Key)
	require.NotContains(t, string(saved.Response), "provider.example.invalid")
	require.NotContains(t, string(saved.Response), "b64_json")
	quota, tokenQuota, heads := getUserQuota(t, task.UserId), getTokenRemainQuota(t, task.PrivateData.TokenId), f.api.heads.Load()
	for range 2 {
		result, err := ReadDurableImageResult(context.Background(), task, "url")
		require.NoError(t, err)
		var response dto.ImageResponse
		require.NoError(t, common.Unmarshal(result, &response))
		require.Len(t, response.Data, 2)
		for _, item := range response.Data {
			require.Contains(t, item.Url, "https://api.example.invalid/v1/images/proxy?t=")
			require.Empty(t, item.B64Json)
			require.Equal(t, "preserved prompt", item.RevisedPrompt)
		}
		require.Contains(t, string(result), `"task_id":"original-provider-task"`)
		require.Contains(t, string(result), `"usage":{"images":2}`)
	}
	require.EqualValues(t, 4, f.api.heads.Load()-heads)
	require.EqualValues(t, 2, f.transfers.Load())
	require.EqualValues(t, 4, f.validatorReads.Load())
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	require.Equal(t, quota, getUserQuota(t, task.UserId))
	require.Equal(t, tokenQuota, getTokenRemainQuota(t, task.PrivateData.TokenId))
}

func TestGeneratedImageDeliveryRecoversObjectAfterLostReceipts(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	f := newGeneratedDeliveryFixture(t)
	f.lostReceipt.Store(true)
	f.api.receipts.putErr = errors.New("durable receipt write interrupted")
	body := generatedDeliveryResponse(t, 1)
	require.Error(t, CompleteSyncImage(context.Background(), task, body))
	current := readTask(t, task.ID)
	require.Equal(t, model.TaskStatusInProgress, string(current.Status))
	require.Empty(t, current.PrivateData.BillingState)
	require.Empty(t, current.PrivateData.ResultObjectKey)
	require.EqualValues(t, 1, f.transfers.Load())
	require.EqualValues(t, 2, f.validatorReads.Load(), "committed PUT is inspected despite a lost Worker receipt")
	f.api.receipts.putErr = nil
	require.NoError(t, CompleteSyncImage(context.Background(), current, body))
	require.Equal(t, model.TaskBillingSettled, current.PrivateData.BillingState)
	require.EqualValues(t, 1, f.transfers.Load(), "retry finds the original immutable object")
	require.EqualValues(t, 4, f.validatorReads.Load())
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
}

func TestGeneratedImageDeliveryValidatorFailureCannotSettle(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	f := newGeneratedDeliveryFixture(t)
	f.validatorFails.Store(true)
	require.Error(t, CompleteSyncImage(context.Background(), task, generatedDeliveryResponse(t, 1)))
	current := readTask(t, task.ID)
	require.Equal(t, model.TaskStatusInProgress, string(current.Status))
	require.Empty(t, current.PrivateData.BillingState)
	require.Empty(t, current.PrivateData.ResultObjectKey)
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
	require.Empty(t, f.api.receipts.objects)
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
}

func TestGeneratedImageDeliveryInvalidObjectRetriesOriginalURLWithoutOverwrite(t *testing.T) {
	for _, repaired := range []bool{false, true} {
		t.Run(fmt.Sprint("provider_repaired_", repaired), func(t *testing.T) {
			task := seedRecoverableImage(t, model.WalletMarketDomestic)
			f := newGeneratedDeliveryFixture(t)
			valid := append([]byte(nil), f.png...)
			f.png = append([]byte(nil), f.png[:len(f.png)/2]...)
			invalid := append([]byte(nil), f.png...)
			body := generatedDeliveryResponse(t, 1)
			key, err := generatedImageKey(fmt.Sprintf("task:%s:output:%d", task.TaskID, 0))
			require.NoError(t, err)
			require.Error(t, CompleteSyncImage(context.Background(), task, body))
			task = readTask(t, task.ID)
			require.EqualValues(t, model.TaskStatusInProgress, task.Status)
			require.Empty(t, task.PrivateData.BillingState)
			require.Empty(t, task.PrivateData.ResultObjectKey)
			require.EqualValues(t, 1, f.transfers.Load())
			if repaired {
				f.png = valid
			}
			err = CompleteSyncImage(context.Background(), task, body)
			if repaired {
				require.NoError(t, err)
				require.Equal(t, model.TaskBillingSettled, task.PrivateData.BillingState)
				result, err := ReadDurableImageResult(context.Background(), task, "url")
				require.NoError(t, err)
				require.Contains(t, string(result), "/v1/images/proxy?t=")
			} else {
				require.Error(t, err)
				task = readTask(t, task.ID)
				require.EqualValues(t, model.TaskStatusInProgress, task.Status)
				require.Empty(t, task.PrivateData.BillingState)
				require.Empty(t, f.api.receipts.objects)
			}
			require.EqualValues(t, 2, f.transfers.Load(), "one fresh-key repair of the original URL, never recursive transfer retries")
			require.EqualValues(t, 6, f.validatorReads.Load(), "existing invalid bytes and the repair are both fully checked")
			f.api.mu.Lock()
			stored, present := f.api.objects[key]
			f.api.mu.Unlock()
			require.True(t, present, "the old immutable object is retained for lease cleanup, never deleted under another reader")
			require.Equal(t, invalid, stored.Body)
			require.Equal(t, 7000, getUserQuota(t, task.UserId))
			require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
			require.Zero(t, f.api.mediaGets.Load())
			require.Zero(t, f.api.mediaPuts.Load())
		})
	}
}

func TestGeneratedImageDeliveryRecoversAfterPostPutHEADFailureWithoutAnotherTransfer(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	f := newGeneratedDeliveryFixture(t)
	f.api.failNextExistingHead.Store(true)
	body := generatedDeliveryResponse(t, 1)
	require.ErrorIs(t, CompleteSyncImage(context.Background(), task, body), errGeneratedDeliveryHead)
	task = readTask(t, task.ID)
	require.EqualValues(t, model.TaskStatusInProgress, task.Status)
	require.Empty(t, task.PrivateData.BillingState)
	require.Empty(t, task.PrivateData.ResultObjectKey)
	require.False(t, f.api.failNextExistingHead.Load())
	require.EqualValues(t, 1, f.transfers.Load())
	require.Zero(t, f.validatorReads.Load(), "failed HEAD does not supply metadata for validation")
	require.Empty(t, f.api.receipts.objects)
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))

	// The provider create operation is not retried. A fresh task copy resumes
	// the same stored object, validates it, and settles the original reservation.
	require.NoError(t, CompleteSyncImage(context.Background(), task, body))
	require.EqualValues(t, model.TaskStatusSuccess, task.Status)
	require.Equal(t, model.TaskBillingSettled, task.PrivateData.BillingState)
	require.NotEmpty(t, task.PrivateData.ResultObjectKey)
	require.EqualValues(t, 1, f.transfers.Load())
	require.EqualValues(t, 2, f.validatorReads.Load())
	result, err := ReadDurableImageResult(context.Background(), task, "url")
	require.NoError(t, err)
	require.Contains(t, string(result), "/v1/images/proxy?t=")
	quota, tokenQuota := getUserQuota(t, task.UserId), getTokenRemainQuota(t, task.PrivateData.TokenId)
	require.Equal(t, 7000, quota)
	require.Equal(t, 7000, tokenQuota)
	require.NoError(t, CompleteSyncImage(context.Background(), task, body))
	require.EqualValues(t, 1, f.transfers.Load())
	require.EqualValues(t, 4, f.validatorReads.Load())
	require.EqualValues(t, 1, f.api.copies.Load(), "a losing terminal CAS must not duplicate the audit artifact")
	require.Equal(t, quota, getUserQuota(t, task.UserId))
	require.Equal(t, tokenQuota, getTokenRemainQuota(t, task.PrivateData.TokenId))
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
}

func TestGeneratedImageDeliveryAuditCopyFailurePreservesOriginalWithoutArtifact(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	f := newGeneratedDeliveryFixture(t)
	f.api.copyErr = errors.New("synthetic audit copy unavailable")
	require.NoError(t, CompleteSyncImage(context.Background(), task, generatedDeliveryResponse(t, 1)))
	require.EqualValues(t, model.TaskStatusSuccess, task.Status)
	require.Equal(t, model.TaskBillingSettled, task.PrivateData.BillingState)
	require.EqualValues(t, 1, f.api.copies.Load())
	key, err := generatedImageKey(fmt.Sprintf("task:%s:output:%d", task.TaskID, 0))
	require.NoError(t, err)
	f.api.mu.Lock()
	stored, present := f.api.objects[key]
	objectCount := len(f.api.objects)
	f.api.mu.Unlock()
	require.True(t, present, "audit failure must not delete the verified delivery object")
	require.Equal(t, f.png, stored.Body)
	require.Equal(t, 1, objectCount, "the failed copy creates no second object")
	var artifacts int64
	require.NoError(t, model.DB.Model(&model.Artifact{}).Where("task_id = ?", task.TaskID).Count(&artifacts).Error)
	require.Zero(t, artifacts)
	result, err := ReadDurableImageResult(context.Background(), task, "url")
	require.NoError(t, err)
	require.Contains(t, string(result), "/v1/images/proxy?t=")
	require.EqualValues(t, 1, f.transfers.Load())
	require.EqualValues(t, 2, f.validatorReads.Load())
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
}

func TestGeneratedImageDeliveryExplicitBase64ReadsOnceWithoutUpload(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	f := newGeneratedDeliveryFixture(t)
	require.NoError(t, CompleteSyncImage(context.Background(), task, generatedDeliveryResponse(t, 1)))
	f.api.allowMediaRead = true
	result, err := ReadDurableImageResult(context.Background(), task, "b64_json")
	require.NoError(t, err)
	var response dto.ImageResponse
	require.NoError(t, common.Unmarshal(result, &response))
	require.Len(t, response.Data, 1)
	require.Equal(t, base64.StdEncoding.EncodeToString(f.png), response.Data[0].B64Json)
	require.Empty(t, response.Data[0].Url)
	require.EqualValues(t, 1, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	require.EqualValues(t, 1, f.transfers.Load())
	require.EqualValues(t, 2, f.validatorReads.Load())
}

func TestGeneratedImageDeliveryLocalArtifactBackendCopiesIndependentCOSAudit(t *testing.T) {
	db := setupSyncImageTestDB(t)
	f := newGeneratedDeliveryFixture(t)
	object, err := storeGeneratedImageURL(context.Background(), "https://provider.example.invalid/audit.png", "audit-original")
	require.NoError(t, err)
	publicURL, err := object.publicURL()
	require.NoError(t, err)
	body, err := common.Marshal(dto.ImageResponse{Data: []dto.ImageData{{Url: publicURL}}})
	require.NoError(t, err)
	RecordSyncImageTask(syncImageRelayInfo(), SyncImageTaskResult{UpstreamBody: body, Quota: 123})
	var audit model.Artifact
	require.NoError(t, db.Where("storage_lane = ?", model.ArtifactStorageLaneTransientImage).First(&audit).Error)
	require.Equal(t, ObjectStorageBackendLocal, objectStorageBackend)
	require.NotEqual(t, object.Key, audit.StorageKey)
	require.True(t, strings.HasPrefix(audit.StorageKey, "artifact/image/v1/cos-object/"))
	require.EqualValues(t, 1, f.api.copies.Load())
	require.EqualValues(t, 1, f.transfers.Load())
	require.EqualValues(t, 2, f.validatorReads.Load())
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	f.api.mu.Lock()
	require.True(t, bytes.Equal(f.api.objects[object.Key].Body, f.api.objects[audit.StorageKey].Body))
	f.api.mu.Unlock()
	require.NoError(t, GetArtifactObjectStore().Delete(context.Background(), audit.StorageKey))
	_, err = cosObjectStore.Head(context.Background(), object.Key)
	require.NoError(t, err, "audit deletion must preserve the original delivery object")
}

func TestGeneratedImageDeliveryCacheTransientPreservesKindAndNamespaceThroughCF(t *testing.T) {
	for _, namespace := range []string{deliveryNamespaceGPTImage, deliveryNamespaceChatGPTWeb} {
		for _, kind := range []ObjectKind{ObjectKindTransientImage, ObjectKindTransientImageJob} {
			t.Run(fmt.Sprintf("%s/kind=%d", namespace, kind), func(t *testing.T) {
				setupSyncImageTestDB(t)
				f := newGeneratedDeliveryFixture(t)
				token, handled, err := CacheTransientImage(namespace, kind, f.png, "image/png", func([]byte, string) (string, error) {
					t.Error("CF upload must not fall back to the legacy cache")
					return "", errors.New("legacy cache forbidden")
				})
				require.NoError(t, err)
				require.True(t, handled)
				claims, err := DecodeProxyV2Token(getImageDelivery().keyring, token)
				require.NoError(t, err)
				require.Equal(t, namespace, claims.Namespace, "GPT/ChatGPT callers must retain their own lookup namespace")
				require.Equal(t, kind, claims.Kind, "asynchronous image jobs must retain their longer-lived object kind")
				require.True(t, claims.COS)
				key, err := BuildCOSObjectKey(claims.Kind, claims.ObjectID)
				require.NoError(t, err)
				f.api.mu.Lock()
				stored, present := f.api.objects[key]
				objectCount := len(f.api.objects)
				f.api.mu.Unlock()
				require.True(t, present)
				require.Equal(t, 1, objectCount)
				require.Equal(t, f.png, stored.Body)
				require.Equal(t, "image/png", stored.ContentType)
				sum := sha256.Sum256(f.png)
				require.Equal(t, sum[:8], claims.DigestPrefix)
				require.Equal(t, key, f.validatedKey.Load(), "remote validation must inspect the exact published key")
				require.Equal(t, fmt.Sprintf("%x", sum), f.validatedSHA.Load(), "inline upload and remote validation must bind identical bytes")
				require.EqualValues(t, 1, f.transfers.Load())
				require.EqualValues(t, 1, f.inlineUploads.Load(), "bytes use the existing HMAC/MD5 upload bridge")
				require.EqualValues(t, 2, f.validatorReads.Load())
				require.Zero(t, f.api.mediaGets.Load())
				require.Zero(t, f.api.mediaPuts.Load())
			})
		}
	}
}

func TestGeneratedImageDeliveryAuditContinuesAfterFirstURLTransferFailure(t *testing.T) {
	setupSyncImageTestDB(t)
	f := newGeneratedDeliveryFixture(t)
	f.failNextURLTransfer.Store(true)
	payload := decodeSyncImagePayload(context.Background(), generatedDeliveryResponse(t, 2))
	require.NotNil(t, payload, "a failed first image must not hide a later valid audit image")
	require.Empty(t, payload.body, "the API must not download the fallback image")
	require.NotEmpty(t, payload.managedKey)
	require.Equal(t, "image/png", payload.contentType)
	require.Equal(t, "https://provider.example.invalid/1.png", f.lastURLSource.Load())
	require.False(t, f.failNextURLTransfer.Load())
	require.EqualValues(t, 2, f.transfers.Load())
	require.Zero(t, f.inlineUploads.Load())
	require.EqualValues(t, 2, f.validatorReads.Load(), "only the successfully transferred object is validated")
	require.Equal(t, payload.managedKey, f.validatedKey.Load())
	f.api.mu.Lock()
	stored, present := f.api.objects[payload.managedKey]
	objectCount := len(f.api.objects)
	f.api.mu.Unlock()
	require.True(t, present)
	require.Equal(t, f.png, stored.Body)
	require.Equal(t, 1, objectCount)
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
}

func TestGeneratedImageDeliveryDualRouteDomesticAndFallback(t *testing.T) {
	setupSyncImageTestDB(t)
	f := newGeneratedDeliveryFixture(t)
	var domesticCalls atomic.Int32
	var failDomestic atomic.Bool
	domesticWorker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		domesticCalls.Add(1)
		require.Equal(t, "/internal/cos-image-transfer", r.URL.Path)
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var job struct {
			Key    string `json:"object_key"`
			Source string `json:"source_url"`
		}
		require.NoError(t, common.Unmarshal(raw, &job))
		if failDomestic.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"source_fetch_failed"}`)
			return
		}
		f.api.mu.Lock()
		f.api.objects[job.Key] = memoryStoredObject{Body: append([]byte(nil), f.png...), ContentType: "image/png"}
		f.api.mu.Unlock()
		fmt.Fprintf(w, `{"size":%d}`, len(f.png))
	}))
	t.Cleanup(domesticWorker.Close)
	getImageDelivery().domesticTransferURL = domesticWorker.URL

	// 1. Domestic Tencent VOD image source goes to domestic SCF worker first.
	obj, err := storeGeneratedImageURL(context.Background(), "https://1250000003.vod2.myqcloud.com/image/0.png", "domestic-img-1")
	require.NoError(t, err)
	require.EqualValues(t, len(f.png), obj.SizeBytes)
	require.EqualValues(t, 1, domesticCalls.Load())
	require.EqualValues(t, 0, f.transfers.Load(), "overseas CF worker must not be called when domestic SCF succeeds")

	// 2. When domestic SCF worker fails with 502 source_fetch_failed, domestic source falls back to overseas CF worker.
	failDomestic.Store(true)
	obj2, err := storeGeneratedImageURL(context.Background(), "https://1250000003.vod2.myqcloud.com/image/1.png", "domestic-img-fallback")
	require.NoError(t, err)
	require.EqualValues(t, len(f.png), obj2.SizeBytes)
	require.EqualValues(t, 2, domesticCalls.Load())
	require.EqualValues(t, 1, f.transfers.Load())

	// 3. Overseas source prefers overseas CF worker first without calling domestic SCF worker.
	obj3, err := storeGeneratedImageURL(context.Background(), "https://provider.example.invalid/overseas.png", "overseas-img-1")
	require.NoError(t, err)
	require.EqualValues(t, len(f.png), obj3.SizeBytes)
	require.EqualValues(t, 2, domesticCalls.Load())
	require.EqualValues(t, 2, f.transfers.Load())
}

func TestStoreGeneratedGIFOrSVGBytesVerifiesExistingDigest(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	task.PrivateData.ImageRecovery.OutputFormat = "svg"
	require.NoError(t, task.Update())
	f := newGeneratedDeliveryFixture(t)
	svgA := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><rect width="8" height="8" fill="#111"/></svg>`)
	svgB := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><rect width="8" height="8" fill="#222"/></svg>`)
	require.Equal(t, len(svgA), len(svgB))

	first, err := storeGeneratedGIFOrSVGBytes(context.Background(), svgA, "image/svg+xml", "gifsvg-digest-check:0", ObjectKindTransientImage)
	require.NoError(t, err)
	require.EqualValues(t, 1, f.inlineUploads.Load())

	// Idempotent replay of identical bytes reuses existing object without re-uploading.
	same, err := storeGeneratedGIFOrSVGBytes(context.Background(), svgA, "image/svg+xml", "gifsvg-digest-check:0", ObjectKindTransientImage)
	require.NoError(t, err)
	require.Equal(t, first, same)
	require.EqualValues(t, 1, f.inlineUploads.Load())

	// Same identity with different same-size bytes falls back to a fresh immutable COS key and verifies the new digest.
	repaired, err := storeGeneratedGIFOrSVGBytes(context.Background(), svgB, "image/svg+xml", "gifsvg-digest-check:0", ObjectKindTransientImage)
	require.NoError(t, err)
	require.NotEqual(t, first.Key, repaired.Key)
	require.NotEqual(t, first.SHA256Hex, repaired.SHA256Hex)
	require.EqualValues(t, 2, f.inlineUploads.Load())

	// Existing object with absent ETag also falls back to a fresh key and succeeds when post-PUT Head returns a valid ETag.
	f.api.omitNextExistingETag.Store(true)
	absentFallback, err := storeGeneratedGIFOrSVGBytes(context.Background(), svgA, "image/svg+xml", "gifsvg-digest-check:0", ObjectKindTransientImage)
	require.NoError(t, err)
	require.NotEqual(t, first.Key, absentFallback.Key)
	require.Equal(t, first.SHA256Hex, absentFallback.SHA256Hex)
	require.EqualValues(t, 3, f.inlineUploads.Load())

	// Persistent post-PUT ETag omission/mismatch during PollSyncImage must terminate the task and refund reserved quota.
	f.api.omitAllETags.Store(true)
	oldResume := ResumeSyncImage
	ResumeSyncImage = func(ctx context.Context, _ *model.Task, _ *model.Channel) ([]byte, *types.NewAPIError, error) {
		body, marshalErr := common.Marshal(dto.ImageResponse{Data: []dto.ImageData{{B64Json: base64.StdEncoding.EncodeToString(svgB)}}})
		require.NoError(t, marshalErr)
		return body, nil, nil
	}
	t.Cleanup(func() { ResumeSyncImage = oldResume })
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.NoError(t, PollSyncImage(context.Background(), task, &model.Channel{Id: task.ChannelId}))
	settled := readTask(t, task.ID)
	require.Equal(t, model.TaskStatusFailure, string(settled.Status))
	require.Equal(t, model.TaskBillingRefunded, settled.PrivateData.BillingState)
	require.Equal(t, 10000, getUserQuota(t, task.UserId))
	require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
}

func TestGeneratedImageOverseasPutAccelerateAndDomesticFallback(t *testing.T) {
	setupVideoContentDB(t)
	f := newGeneratedDeliveryFixture(t)
	cosObjectStore.acceleratePutPresigner = newCOSAcceleratePutPresigner(aws.Config{
		Region:      "ap-guangzhou",
		Credentials: credentials.NewStaticCredentialsProvider("test-id", "test-key", ""),
	})

	stdHost := cosObjectStore.bucket + ".cos.ap-guangzhou.myqcloud.com"
	accelHost := cosObjectStore.bucket + ".cos.accelerate.myqcloud.com"

	var overseasHosts, domesticHosts []string
	var failOverseas, failDomestic bool
	overseasServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var job struct {
			Key    string `json:"object_key"`
			Target string `json:"target_url"`
		}
		require.NoError(t, common.Unmarshal(raw, &job))
		u, err := url.Parse(job.Target)
		require.NoError(t, err)
		require.Equal(t, "/"+job.Key, u.Path)
		require.Equal(t, "AWS4-HMAC-SHA256", u.Query().Get("X-Amz-Algorithm"))
		require.Contains(t, u.Query().Get("X-Amz-Credential"), "/ap-guangzhou/s3/aws4_request")
		require.Contains(t, u.Query().Get("X-Amz-SignedHeaders"), "x-cos-forbid-overwrite")
		overseasHosts = append(overseasHosts, u.Host)
		if failOverseas {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"cos_stream_failed"}`)
			return
		}
		f.api.mu.Lock()
		f.api.objects[job.Key] = memoryStoredObject{Body: append([]byte(nil), f.png...), ContentType: "image/png"}
		f.api.mu.Unlock()
		fmt.Fprintf(w, `{"size":%d}`, len(f.png))
	}))
	t.Cleanup(overseasServer.Close)

	domesticServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var job struct {
			Key    string `json:"object_key"`
			Target string `json:"target_url"`
		}
		require.NoError(t, common.Unmarshal(raw, &job))
		u, err := url.Parse(job.Target)
		require.NoError(t, err)
		domesticHosts = append(domesticHosts, u.Host)
		if failDomestic {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"source_fetch_failed"}`)
			return
		}
		f.api.mu.Lock()
		f.api.objects[job.Key] = memoryStoredObject{Body: append([]byte(nil), f.png...), ContentType: "image/png"}
		f.api.mu.Unlock()
		fmt.Fprintf(w, `{"size":%d}`, len(f.png))
	}))
	t.Cleanup(domesticServer.Close)

	d := getImageDelivery()
	d.deliveryBaseURL = overseasServer.URL
	d.domesticTransferURL = domesticServer.URL

	// 0. Default disabled: overseas image stays on standard regional host.
	t.Setenv("COS_OVERSEAS_PUT_ACCELERATE", "false")
	_, err := storeGeneratedImageURL(context.Background(), "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result0.png", "accel-img-0")
	require.NoError(t, err)
	require.Equal(t, []string{stdHost}, overseasHosts)
	require.Empty(t, domesticHosts)

	// 1. Accelerate enabled: overseas image goes to overseas Worker with accelerate host.
	overseasHosts, domesticHosts = nil, nil
	t.Setenv("COS_OVERSEAS_PUT_ACCELERATE", "true")
	obj, err := storeGeneratedImageURL(context.Background(), "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result.png", "accel-img-1")
	require.NoError(t, err)
	require.Equal(t, []string{accelHost}, overseasHosts)
	require.Empty(t, domesticHosts)

	// 2. Overseas image fallback to domestic validator always uses standard regional host.
	overseasHosts, domesticHosts = nil, nil
	failOverseas = true
	_, err = storeGeneratedImageURL(context.Background(), "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result2.png", "accel-img-2")
	require.NoError(t, err)
	require.Equal(t, []string{accelHost}, overseasHosts)
	require.Equal(t, []string{stdHost}, domesticHosts)
	failOverseas = false

	// 3. Domestic image primary stays on domestic validator with standard regional host, and fallback to overseas uses accelerate.
	overseasHosts, domesticHosts = nil, nil
	_, err = storeGeneratedImageURL(context.Background(), "https://1250000003.vod2.myqcloud.com/result3.png", "accel-img-3")
	require.NoError(t, err)
	require.Empty(t, overseasHosts)
	require.Equal(t, []string{stdHost}, domesticHosts)

	overseasHosts, domesticHosts = nil, nil
	failDomestic = true
	_, err = storeGeneratedImageURL(context.Background(), "https://1250000003.vod2.myqcloud.com/result4.png", "accel-img-4")
	require.NoError(t, err)
	require.Equal(t, []string{stdHost}, domesticHosts)
	require.Equal(t, []string{accelHost}, overseasHosts)
	failDomestic = false

	// 4. Accelerate presign failure is non-fatal and continues with standard regional PUT.
	cosObjectStore.acceleratePutPresigner = failingPutPresigner{}
	overseasHosts, domesticHosts = nil, nil
	_, err = storeGeneratedImageURL(context.Background(), "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result5.png", "accel-img-5")
	require.NoError(t, err)
	require.Equal(t, []string{stdHost}, overseasHosts)
	require.Empty(t, domesticHosts)

	// 5. Client SignedURL download stays on standard regional host; domestic validator rejects accelerate host.
	signedDownload, err := cosObjectStore.SignedURL(context.Background(), obj.Key, time.Minute)
	require.NoError(t, err)
	downloadURL, err := url.Parse(signedDownload)
	require.NoError(t, err)
	require.Equal(t, stdHost, downloadURL.Host)
	require.False(t, validValidatorTransferTargetHost(accelHost, stdHost, false))
	require.False(t, validValidatorTransferTargetHost(accelHost, stdHost, true))
}

func TestCompleteSyncImageStreamsSVGAndGIFViaCOSWithoutAPIDownload(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	task.PrivateData.ImageRecovery.OutputFormat = "svg"
	task.PrivateData.ImageRecovery.OutputCount = 2
	task.PrivateData.DirectImageDelivery = false
	require.NoError(t, task.Update())

	f := newGeneratedDeliveryFixture(t)
	// Simulate an SVG + PNG pair returned from Tencent VOD where COS transfer must stream both without API media download.
	svgURL := "https://1250000003.vod2.myqcloud.com/aigc/layered.svg"
	pngURL := "https://1250000003.vod2.myqcloud.com/aigc/layered.png"
	svgPayload := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><rect width="100" height="100" fill="#123456"/></svg>`)
	f.urlObjects = map[string]memoryStoredObject{
		svgURL: {Body: svgPayload, ContentType: "image/svg+xml"},
		pngURL: {Body: f.png, ContentType: "image/png"},
	}

	body, err := common.Marshal(map[string]any{
		"data": []dto.ImageData{{Url: svgURL}, {Url: pngURL}},
	})
	require.NoError(t, err)
	require.NoError(t, CompleteSyncImage(context.Background(), task, body))
	require.EqualValues(t, 2, f.transfers.Load(), "both SVG and PNG URLs must stream via COS transfer")
	require.Zero(t, f.inlineUploads.Load(), "URL outputs must not use API inline uploads")
	require.Zero(t, f.api.mediaGets.Load(), "API process must never download generated SVG bytes")
	require.Zero(t, f.api.mediaPuts.Load(), "API process must never PUT generated SVG bytes")

	got, err := ReadDurableImageResult(context.Background(), readTask(t, task.ID), "url")
	require.NoError(t, err)
	var resp dto.ImageResponse
	require.NoError(t, common.Unmarshal(got, &resp))
	require.Len(t, resp.Data, 2)
	require.Contains(t, resp.Data[0].Url, "https://api.example.invalid/v1/images/proxy?t=v2.")
	require.Contains(t, resp.Data[1].Url, "https://api.example.invalid/v1/images/proxy?t=v2.")
}
