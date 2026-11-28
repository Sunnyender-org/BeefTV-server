package service

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func cosReferenceBridgeFixture(t *testing.T) (*COSObjectStore, *fakeS3) {
	t.Helper()
	store, api, _ := setupCOSObjectFixture(t)
	client := s3.NewFromConfig(aws.Config{Region: "ap-guangzhou", Credentials: credentials.NewStaticCredentialsProvider("test-id", "test-key", "")}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos.ap-guangzhou.myqcloud.com")
	})
	signer := s3.NewPresignClient(client)
	store.getPresigner, store.presigner = signer, signer
	api.putErr = errors.New("API direct PUT is forbidden")
	return store, api
}

func TestVideoReferenceCOSBridgePreservesDedupAndReadLifetime(t *testing.T) {
	_, api := cosReferenceBridgeFixture(t)
	data := tinyPNG(t)
	calls := 0
	objectKey := ""
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "/internal/cos-image-upload", r.URL.Path)
		metadata, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Transfer-Metadata"))
		require.NoError(t, err)
		mac := hmac.New(sha256.New, []byte("KKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKK"))
		mac.Write([]byte("cos-image-upload-v1\n"))
		mac.Write(metadata)
		require.Equal(t, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), r.Header.Get("X-Transfer-Signature"))
		var job struct {
			Key    string `json:"object_key"`
			Target string `json:"target_url"`
			Size   int    `json:"size"`
			MD5    string `json:"content_md5"`
		}
		require.NoError(t, common.Unmarshal(metadata, &job))
		require.Contains(t, job.Key, "transient/image/v1/cos-object/")
		objectKey = job.Key
		target, err := url.Parse(job.Target)
		require.NoError(t, err)
		require.Equal(t, "/"+job.Key, target.Path)
		require.Equal(t, "private-12345678.cos.ap-guangzhou.myqcloud.com", target.Host)
		require.Contains(t, target.Query().Get("X-Amz-SignedHeaders"), "content-md5")
		require.Contains(t, target.Query().Get("X-Amz-SignedHeaders"), "x-cos-forbid-overwrite")
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, data, body)
		require.Equal(t, len(data), job.Size)
		digest := md5.Sum(body)
		require.Equal(t, base64.StdEncoding.EncodeToString(digest[:]), job.MD5)
		api.mu.Lock()
		api.objects[job.Key] = memoryStoredObject{Body: body, ContentType: "image/png"}
		api.mu.Unlock()
		fmt.Fprintf(w, `{"size":%d}`, len(body))
	})
	input := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
	for range 2 {
		value, err := HostVideoReferenceImage(context.Background(), input)
		require.NoError(t, err)
		parsed, err := url.Parse(value)
		require.NoError(t, err)
		require.Equal(t, "/"+objectKey, parsed.Path)
		require.Equal(t, fmt.Sprint(int(videoReferenceReadTTL/time.Second)), parsed.Query().Get("X-Amz-Expires"))
	}
	require.Equal(t, 1, calls)
	require.Zero(t, api.puts)
	var leases []model.COSObjectLease
	require.NoError(t, model.DB.Find(&leases).Error)
	require.Len(t, leases, 1)
	require.Equal(t, objectKey, leases[0].ObjectKey)
	require.Greater(t, leases[0].ExpiresAt, time.Now().Add(7*24*time.Hour).Unix())
	require.NoError(t, CleanupCOSObjects(context.Background(), time.Now().Add(8*24*time.Hour)))
	require.Empty(t, api.objects)
	var remaining int64
	require.NoError(t, model.DB.Model(&model.COSObjectLease{}).Count(&remaining).Error)
	require.Zero(t, remaining)
}

func TestVideoReferenceCOSBridgeRecoversReceiptAndNeverFallsBackToDirectPut(t *testing.T) {
	for _, scenario := range []string{"lost_receipt", "bad_digest", "worker_unconfigured"} {
		t.Run(scenario, func(t *testing.T) {
			_, api := cosReferenceBridgeFixture(t)
			data := tinyPNG(t)
			calls := 0
			configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				metadata, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Transfer-Metadata"))
				require.NoError(t, err)
				var job struct {
					Key string `json:"object_key"`
				}
				require.NoError(t, common.Unmarshal(metadata, &job))
				if scenario == "lost_receipt" {
					api.mu.Lock()
					api.objects[job.Key] = memoryStoredObject{Body: data, ContentType: "image/png"}
					api.mu.Unlock()
				}
				w.WriteHeader(502)
				io.WriteString(w, `{"error":"cos_put_failed","storage_status":400,"storage_code":"BadDigest","storage_request_id":"NjAxZDExZDdfOTAyNDUzMTVfMTM1YV8xZGMyM2Q="}`)
			})
			if scenario == "worker_unconfigured" {
				imageDelivery.deliveryBaseURL = ""
			}
			value, err := HostVideoReferenceImage(context.Background(), "data:image/png;base64,"+base64.StdEncoding.EncodeToString(data))
			if scenario == "lost_receipt" {
				require.NoError(t, err)
				require.NotEmpty(t, value)
			} else {
				require.Error(t, err)
				require.Empty(t, value)
				var failure *ReferenceStorageError
				require.ErrorAs(t, err, &failure)
				require.Equal(t, "put", failure.Stage)
				if scenario == "bad_digest" {
					require.Equal(t, "BadDigest", failure.Code)
					require.Equal(t, 400, failure.Status)
					require.Equal(t, "NjAxZDExZDdfOTAyNDUzMTVfMTM1YV8xZGMyM2Q=", failure.RequestID)
				}
			}
			wantCalls := 1
			if scenario == "worker_unconfigured" {
				wantCalls = 0
			}
			// The upload receipt is reconciled before any repeat; BadDigest is permanent.
			require.Equal(t, wantCalls, calls)
			require.Zero(t, api.puts)
		})
	}
}

func TestVideoReferenceCOSBridgeUploadsVideoMediaAndSnapshotsNeverCallDirectPut(t *testing.T) {
	_, api := cosReferenceBridgeFixture(t)
	mp4Data := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	calls := 0
	var seenKeys []string
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "/internal/cos-image-upload", r.URL.Path)
		require.Equal(t, "video/mp4", r.Header.Get("Content-Type"))
		metadata, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Transfer-Metadata"))
		require.NoError(t, err)
		var job struct {
			Key         string `json:"object_key"`
			Target      string `json:"target_url"`
			Size        int    `json:"size"`
			ContentType string `json:"content_type"`
			MD5         string `json:"content_md5"`
		}
		require.NoError(t, common.Unmarshal(metadata, &job))
		require.Contains(t, job.Key, "transient/video/v1/cos-object/")
		require.Equal(t, "video/mp4", job.ContentType)
		seenKeys = append(seenKeys, job.Key)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, mp4Data, body)
		api.mu.Lock()
		api.objects[job.Key] = memoryStoredObject{Body: body, ContentType: job.ContentType}
		api.mu.Unlock()
		fmt.Fprintf(w, `{"size":%d}`, len(body))
	})

	input := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(mp4Data)
	for range 2 {
		value, err := HostVideoReferenceMedia(context.Background(), input, "video")
		require.NoError(t, err)
		parsed, err := url.Parse(value)
		require.NoError(t, err)
		require.Equal(t, "/"+seenKeys[0], parsed.Path)
	}
	require.Equal(t, 1, calls, "identical inline video must deduplicate via COS HEAD")

	snapKey, snapURL, err := SnapshotReferenceVideo(context.Background(), mp4Data)
	require.NoError(t, err)
	require.Contains(t, snapKey, "transient/video/v1/cos-object/")
	require.Contains(t, snapURL, snapKey)
	require.Equal(t, 2, calls)
	require.Zero(t, api.puts)
}

func TestVideoReferenceCOSBridgeFallsBackToR2VideoTransferWhenWorkerRejectsVideoUpload(t *testing.T) {
	_, cosAPI := cosReferenceBridgeFixture(t)
	r2API := newFakeS3()
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	r2Store := NewR2ObjectStoreWithClients(r2API, &fakeS3Presigner{url: "https://r2.example.invalid/upload"}, ObjectStorageSettings{
		Bucket:          "r2-bucket",
		DeliveryBaseURL: "https://images.example.invalid",
		Keyring:         keyring,
	})
	t.Cleanup(SetManagedVideoObjectStoreForTest(r2Store))

	mp4Data := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	var paths []string
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/internal/cos-image-upload":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_transfer"}`)
		case "/internal/cos-video-transfer":
			var job struct {
				ObjectKey string `json:"object_key"`
				SourceURL string `json:"source_url"`
				TargetURL string `json:"target_url"`
				MaxBytes  int64  `json:"max_bytes"`
			}
			require.NoError(t, common.DecodeJson(r.Body, &job))
			require.Contains(t, job.ObjectKey, "transient/video/v1/cos-object/")
			require.Contains(t, job.SourceURL, "https://images.example.invalid/o/")
			cosAPI.mu.Lock()
			cosAPI.objects[job.ObjectKey] = memoryStoredObject{Body: mp4Data, ContentType: "video/mp4"}
			cosAPI.mu.Unlock()
			fmt.Fprintf(w, `{"size":%d}`, len(mp4Data))
		default:
			t.Fatalf("unexpected control path %s", r.URL.Path)
		}
	})

	input := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(mp4Data)
	value, err := HostVideoReferenceMedia(context.Background(), input, "video")
	require.NoError(t, err)
	require.Contains(t, value, "transient/video/v1/cos-object/")
	require.Equal(t, []string{"/internal/cos-image-upload", "/internal/cos-video-transfer"}, paths)
	require.Zero(t, cosAPI.puts)
	require.Empty(t, r2API.objects, "temporary R2 staging object must be cleaned up after COS transfer")
}
