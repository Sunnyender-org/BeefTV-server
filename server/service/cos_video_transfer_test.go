package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func configureCOSControlTest(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	ring, err := NewDeliveryKeyringForTest([]byte(strings.Repeat("K", 32)), nil)
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	previous := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring, imageDelivery.deliveryBaseURL = ring, server.URL
	t.Cleanup(func() { imageDelivery = previous })
}

func TestCOSControlVerifiesIndependentObjectAndReusesCompletedUpload(t *testing.T) {
	store := primaryCOSFixture(t)
	fake := store.api.(*fakeS3)
	key := common.COSPrimaryVideoPrefix + strings.Repeat("a", 32)
	calls := 0
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "/internal/cos-video-transfer", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Less(t, len(body), 4096)
		mac := hmac.New(sha256.New, []byte(strings.Repeat("K", 32)))
		mac.Write([]byte("cos-video-transfer-v1\n"))
		mac.Write(body)
		require.Equal(t, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), r.Header.Get("X-Transfer-Signature"))
		var job struct {
			SourceURL string `json:"source_url"`
			TargetURL string `json:"target_url"`
		}
		require.NoError(t, common.Unmarshal(body, &job))
		require.Equal(t, "https://source.example/video.mp4", job.SourceURL)
		u, err := url.Parse(job.TargetURL)
		require.NoError(t, err)
		require.Equal(t, "/"+key, u.Path)
		require.Equal(t, "900", u.Query().Get("X-Amz-Expires"))
		require.Contains(t, u.Query().Get("X-Amz-SignedHeaders"), "x-cos-forbid-overwrite")
		if calls > 1 {
			fake.mu.Lock()
			fake.objects[key] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
			fake.metadata[key] = map[string]string{"expected-bytes": "14"}
			fake.mu.Unlock()
		}
		_, _ = io.WriteString(w, `{"size":14}`)
	})
	job := &model.VideoDelivery{ObjectKey: key, SourceURL: "https://source.example/video.mp4"}
	_, err := store.TransferVideo(context.Background(), job)
	require.Error(t, err, "a receipt without a real COS object cannot publish")
	size, err := store.TransferVideo(context.Background(), job)
	require.NoError(t, err)
	require.EqualValues(t, 14, size)
	_, err = store.TransferVideo(context.Background(), job)
	require.NoError(t, err)
	require.Equal(t, 2, calls, "retries must reuse a completed object without fetching the original again")
}

func TestCOSRemoteFailureDoesNotDownloadOnAPIOrQueryProvider(t *testing.T) {
	setupVideoContentDB(t)
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))
	primaryCOSFixture(t)
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		_, _ = io.WriteString(w, `{"error":"cos_put_failed"}`)
	})
	task := seedVideoContentTask(t, constant.ChannelTypeVertexAi, "https://provider.example")
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		t.Fatal("failed off-origin transfer must not query or download through API server")
		return nil
	}
	before := *task
	_, err := transferVideoJob(context.Background(), &model.VideoDelivery{TaskID: task.ID, ObjectKey: common.COSPrimaryVideoPrefix + strings.Repeat("a", 32), SourceURL: "https://source.example/video.mp4", Deadline: time.Now().Unix() + 60})
	require.Error(t, err)
	require.Contains(t, err.Error(), "cos_put_failed")
	require.NoError(t, model.DB.First(task, task.ID).Error)
	require.Equal(t, before.Quota, task.Quota)
	require.Equal(t, before.PrivateData, task.PrivateData)
}

func TestCOSControlRejectsMismatchedReceiptAndSanitizesErrors(t *testing.T) {
	store := primaryCOSFixture(t)
	key := common.COSPrimaryVideoPrefix + strings.Repeat("b", 32)
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		_, _ = io.WriteString(w, `{"error":"https://secret.example/?provider_key=secret"}`)
	})
	_, err := store.TransferVideo(context.Background(), &model.VideoDelivery{ObjectKey: key, SourceURL: "https://source.example/video"})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret")
	require.Contains(t, err.Error(), "worker_http_502")
}

func TestCOSControlMismatchIsDeletedAndCannotBePublishedOnRetry(t *testing.T) {
	for _, scenario := range []string{"wrong-marker", "legacy-conflict-mismatch"} {
		t.Run(scenario, func(t *testing.T) {
			store := primaryCOSFixture(t)
			fake := store.api.(*fakeS3)
			key := common.COSPrimaryVideoPrefix + strings.Repeat("c", 32)
			fake.objects[key] = memoryStoredObject{Body: []byte("short"), ContentType: "video/mp4"}
			if scenario == "wrong-marker" {
				fake.metadata[key] = map[string]string{"expected-bytes": "14"}
			}
			configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(409)
				_, _ = io.WriteString(w, `{"size":14,"error":"cos_object_exists"}`)
			})
			_, err := store.TransferVideo(context.Background(), &model.VideoDelivery{ObjectKey: key, SourceURL: "https://source.example/video"})
			require.Error(t, err)
			_, err = store.Head(context.Background(), key)
			require.ErrorIs(t, err, errCOSVideoObjectMissing)
		})
	}
}

func TestManagedVideoRestartWithCloudFailureNeverFallsBackToHostMedia(t *testing.T) {
	setupVideoContentDB(t)
	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x21), nil)
	require.NoError(t, err)
	store := NewR2ObjectStoreWithClients(newFakeS3(), &fakeS3Presigner{}, ObjectStorageSettings{Bucket: "owned", Keyring: ring, DeliveryBaseURL: "https://delivery.example.invalid"})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	task := seedVideoContentTask(t, constant.ChannelTypeDoubaoVideo, "https://ark.example")
	task.PrivateData.MediaProtocol = ManagedMediaProtocolV1
	task.PrivateData.ResultURL = "https://media.example/original.mp4"
	require.NoError(t, task.Update())
	old := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		t.Fatal("cloud outage must not query inline/authenticated content on API")
		return nil
	}
	t.Cleanup(func() { GetTaskAdaptorFunc = old })
	_, err = transferVideoJob(context.Background(), &model.VideoDelivery{TaskID: task.ID, ObjectKey: "transient/video/v1/" + strings.Repeat("b", 32), SourceURL: task.PrivateData.ResultURL, Deadline: time.Now().Add(time.Minute).Unix()})
	require.Error(t, err)
}

func TestCOSVideoTransferDualRouteAndFallback(t *testing.T) {
	store := primaryCOSFixture(t)
	fake := store.api.(*fakeS3)
	ring, err := NewDeliveryKeyringForTest([]byte(strings.Repeat("K", 32)), nil)
	require.NoError(t, err)

	var domesticCalls, overseasCalls int
	var failDomestic, failOverseas, invalidDomestic bool
	writeCOSObject := func(key string) {
		fake.mu.Lock()
		fake.objects[key] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
		fake.metadata[key] = map[string]string{"expected-bytes": "14"}
		fake.mu.Unlock()
	}
	domesticServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		domesticCalls++
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		var job struct {
			ObjectKey string `json:"object_key"`
		}
		require.NoError(t, common.Unmarshal(body, &job))
		if invalidDomestic {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"error":"source_invalid"}`)
			return
		}
		if failDomestic {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"source_fetch_failed"}`)
			return
		}
		writeCOSObject(job.ObjectKey)
		_, _ = io.WriteString(w, `{"size":14}`)
	}))
	t.Cleanup(domesticServer.Close)

	overseasServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		overseasCalls++
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		var job struct {
			ObjectKey string `json:"object_key"`
		}
		require.NoError(t, common.Unmarshal(body, &job))
		if failOverseas {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"source_fetch_failed"}`)
			return
		}
		writeCOSObject(job.ObjectKey)
		_, _ = io.WriteString(w, `{"size":14}`)
	}))
	t.Cleanup(overseasServer.Close)

	previous := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = ring
	imageDelivery.deliveryBaseURL = overseasServer.URL
	imageDelivery.domesticTransferURL = domesticServer.URL
	t.Cleanup(func() { imageDelivery = previous })

	// 1. Domestic Tencent VOD source routes to domestic SCF first.
	key1 := common.COSPrimaryVideoPrefix + strings.Repeat("1", 32)
	size, err := store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: key1,
		SourceURL: "https://1250000003.vod2.myqcloud.com/vod-result/video.mp4",
	})
	require.NoError(t, err)
	require.EqualValues(t, 14, size)
	require.Equal(t, 1, domesticCalls)
	require.Equal(t, 0, overseasCalls)

	// 2. Overseas BytePlus Johor source routes to overseas CF Worker first.
	key2 := common.COSPrimaryVideoPrefix + strings.Repeat("2", 32)
	size, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: key2,
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result/video.mp4",
	})
	require.NoError(t, err)
	require.EqualValues(t, 14, size)
	require.Equal(t, 1, domesticCalls)
	require.Equal(t, 1, overseasCalls)

	// 3. Domestic source falls back to overseas CF Worker on transient failure.
	failDomestic = true
	key3 := common.COSPrimaryVideoPrefix + strings.Repeat("3", 32)
	size, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: key3,
		SourceURL: "https://bucket.tos-cn-beijing.volces.com/result/video.mp4",
	})
	require.NoError(t, err)
	require.EqualValues(t, 14, size)
	require.Equal(t, 2, domesticCalls)
	require.Equal(t, 2, overseasCalls)
	failDomestic = false

	// 4. Overseas source falls back to domestic SCF on transient failure.
	failOverseas = true
	key4 := common.COSPrimaryVideoPrefix + strings.Repeat("4", 32)
	size, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: key4,
		SourceURL: "https://v3.fal.media/files/output.mp4",
	})
	require.NoError(t, err)
	require.EqualValues(t, 14, size)
	require.Equal(t, 3, domesticCalls)
	require.Equal(t, 3, overseasCalls)
	failOverseas = false

	// 5. Deterministic source_invalid does NOT fall back to secondary worker.
	invalidDomestic = true
	key5 := common.COSPrimaryVideoPrefix + strings.Repeat("5", 32)
	_, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: key5,
		SourceURL: "https://1250000003.vod2.myqcloud.com/vod-result/bad.mp4",
	})
	require.ErrorContains(t, err, "source_invalid")
	require.Equal(t, 4, domesticCalls)
	require.Equal(t, 3, overseasCalls)
	invalidDomestic = false

	// 6. Tencent COS accelerate (e.g. speech-1250000005.cos.accelerate.myqcloud.com) and
	// Volcengine VOD cn-north-1 (e.g. *.vod.cn-north-1.volcvideo.com) route to domestic first.
	for i, src := range []string{
		"https://speech-1250000005.cos.accelerate.myqcloud.com/speech/sample.mp3",
		"https://example-bucket-prod-assets-1250000004.cos.accelerate.myqcloud.com/assets/video.mp4",
		"https://2129163741-amk-2123777871-default-963137.vod.cn-north-1.volcvideo.com/v.mp4",
		"https://dashscope-a717.oss-accelerate.aliyuncs.com/result/video.mp4",
		"https://bucket.oss-cn-shanghai.aliyuncs.com/video.mp4",
		"https://me-studio.oss-cn-shanghai.aliyuncs.com/video.mp4",
		"https://backup-oss-cn-hongkong.oss-cn-beijing.aliyuncs.com/video.mp4",
		"https://cn-beijing.maas.qwencloudapi.com/result/video.mp4",
		"https://video.example-cdn.cn/videos/result.mp4",
		"https://p2-fdl.klingai.com/ksc2/out.png",
		"https://v4-fdl.kechuangai.com/ksc2/out.mp4",
	} {
		require.True(t, isDomesticMediaSourceURL(src), src)
		prevDomestic, prevOverseas := domesticCalls, overseasCalls
		key := common.COSPrimaryVideoPrefix + fmt.Sprintf("%032d", 60+i)
		size, err := store.TransferVideo(context.Background(), &model.VideoDelivery{
			ObjectKey: key,
			SourceURL: src,
		})
		require.NoError(t, err, src)
		require.EqualValues(t, 14, size)
		require.Equal(t, prevDomestic+1, domesticCalls)
		require.Equal(t, prevOverseas, overseasCalls)
	}
	for _, overseasSrc := range []string{
		"https://bucket-1250000000.cos.ap-singapore.myqcloud.com/video.mp4",
		"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/video.mp4",
		"https://bucket.oss-ap-southeast-1.aliyuncs.com/video.mp4",
		"https://bucket.oss-cn-hongkong.aliyuncs.com/video.mp4",
		"https://bucket.oss-accelerate-overseas.aliyuncs.com/video.mp4",
		"https://dashscope-us.aliyuncs.com/result/video.mp4",
		"https://cn-hongkong.dashscope.aliyuncs.com/result/video.mp4",
		"https://ap-southeast-1.maas.qwencloudapi.com/result/video.mp4",
		"https://maas.qwencloudapi.com/result/video.mp4",
		"https://v3b.fal.media/files/output.mp4",
	} {
		require.False(t, isDomesticMediaSourceURL(overseasSrc), overseasSrc)
	}
}

func TestCOSVideoTransferOverseasFastRetriesPrimaryBeforeFallback(t *testing.T) {
	store := primaryCOSFixture(t)
	fake := store.api.(*fakeS3)
	ring, err := NewDeliveryKeyringForTest([]byte(strings.Repeat("K", 32)), nil)
	require.NoError(t, err)

	origBackoff := cosVideoPrimaryRetryBackoff
	cosVideoPrimaryRetryBackoff = 5 * time.Millisecond
	t.Cleanup(func() { cosVideoPrimaryRetryBackoff = origBackoff })

	writeCOSObject := func(key string) {
		fake.mu.Lock()
		fake.objects[key] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
		fake.metadata[key] = map[string]string{"expected-bytes": "14"}
		fake.mu.Unlock()
	}

	var overseasCalls, domesticCalls int
	var overseasMode string
	overseasServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		overseasCalls++
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		var job struct {
			ObjectKey string `json:"object_key"`
		}
		require.NoError(t, common.Unmarshal(body, &job))
		switch overseasMode {
		case "fail-once-522":
			if overseasCalls == 1 {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":"cos_put_failed","storage_status":522}`)
				return
			}
		case "always-522":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"cos_put_failed","storage_status":522}`)
			return
		case "deterministic-403":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"cos_put_failed","storage_status":403}`)
			return
		}
		writeCOSObject(job.ObjectKey)
		_, _ = io.WriteString(w, `{"size":14}`)
	}))
	t.Cleanup(overseasServer.Close)

	domesticServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		domesticCalls++
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		var job struct {
			ObjectKey string `json:"object_key"`
		}
		require.NoError(t, common.Unmarshal(body, &job))
		writeCOSObject(job.ObjectKey)
		_, _ = io.WriteString(w, `{"size":14}`)
	}))
	t.Cleanup(domesticServer.Close)

	previous := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = ring
	imageDelivery.deliveryBaseURL = overseasServer.URL
	imageDelivery.domesticTransferURL = domesticServer.URL
	t.Cleanup(func() { imageDelivery = previous })

	// 1. Transient COS 522 retries overseas Worker once and avoids cross-border domestic fallback.
	overseasMode = "fail-once-522"
	size, err := store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: common.COSPrimaryVideoPrefix + strings.Repeat("a", 32),
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result/video.mp4",
	})
	require.NoError(t, err)
	require.EqualValues(t, 14, size)
	require.Equal(t, 2, overseasCalls)
	require.Equal(t, 0, domesticCalls)

	// 2. Persistent COS 522 tries overseas twice then falls back to domestic.
	overseasCalls, domesticCalls = 0, 0
	overseasMode = "always-522"
	size, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: common.COSPrimaryVideoPrefix + strings.Repeat("b", 32),
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result/video.mp4",
	})
	require.NoError(t, err)
	require.EqualValues(t, 14, size)
	require.Equal(t, 2, overseasCalls)
	require.Equal(t, 1, domesticCalls)

	// 3. Deterministic 403 from COS does not fast-retry overseas primary before falling back.
	overseasCalls, domesticCalls = 0, 0
	overseasMode = "deterministic-403"
	size, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: common.COSPrimaryVideoPrefix + strings.Repeat("c", 32),
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result/video.mp4",
	})
	require.NoError(t, err)
	require.EqualValues(t, 14, size)
	require.Equal(t, 1, overseasCalls)
	require.Equal(t, 1, domesticCalls)

	// 4. Validator source_read_timeout error code is preserved through sendMediaTransferWithProxy and eligible for fallback.
	timeoutServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":"source_read_timeout"}`)
	}))
	t.Cleanup(timeoutServer.Close)
	_, timeoutErr := transferVideoControlWithProxy(context.Background(), timeoutServer.URL, ring, "/internal/cos-image-transfer", "cos-image-transfer-v1", map[string]any{"source_url": "https://example.com/a.png"}, false)
	require.Error(t, timeoutErr)
	var controlErr *videoTransferError
	require.ErrorAs(t, timeoutErr, &controlErr)
	require.Equal(t, "source_read_timeout", controlErr.Code)
	require.True(t, shouldFallbackCOSTransfer(timeoutErr))

	// 5. refreshTransferControlExpiry extends near-expiry control timestamps without mutating the original payload.
	nearExp := time.Now().Unix() + 10
	origPayload := map[string]any{"object_key": "k", "expires_at": nearExp}
	refreshed := refreshTransferControlExpiry(origPayload)
	require.Equal(t, nearExp, origPayload["expires_at"], "original payload map must not be mutated")
	require.GreaterOrEqual(t, refreshed["expires_at"].(int64), time.Now().Unix()+85)
}

func TestCOSOverseasPutAccelerateRoutingAndPresign(t *testing.T) {
	store := primaryCOSFixture(t)
	fake := store.api.(*fakeS3)
	cfg := aws.Config{
		Region:      "ap-guangzhou",
		Credentials: credentials.NewStaticCredentialsProvider("test-id", "test-key", ""),
	}
	store.acceleratePutPresigner = newCOSAcceleratePutPresigner(cfg)

	origBackoff := cosVideoPrimaryRetryBackoff
	cosVideoPrimaryRetryBackoff = 5 * time.Millisecond
	t.Cleanup(func() { cosVideoPrimaryRetryBackoff = origBackoff })

	ring, err := NewDeliveryKeyringForTest([]byte(strings.Repeat("K", 32)), nil)
	require.NoError(t, err)

	writeCOSObject := func(key string) {
		fake.mu.Lock()
		fake.objects[key] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
		fake.metadata[key] = map[string]string{"expected-bytes": "14"}
		fake.mu.Unlock()
	}

	var overseasHosts, domesticHosts []string
	var failOverseas522, failDomestic bool
	overseasServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		var job struct {
			ObjectKey string `json:"object_key"`
			TargetURL string `json:"target_url"`
		}
		require.NoError(t, common.Unmarshal(body, &job))
		u, parseErr := url.Parse(job.TargetURL)
		require.NoError(t, parseErr)
		require.Equal(t, "/"+job.ObjectKey, u.Path)
		require.Equal(t, "AWS4-HMAC-SHA256", u.Query().Get("X-Amz-Algorithm"))
		require.Contains(t, u.Query().Get("X-Amz-Credential"), "/ap-guangzhou/s3/aws4_request")
		require.Contains(t, u.Query().Get("X-Amz-SignedHeaders"), "x-cos-forbid-overwrite")
		overseasHosts = append(overseasHosts, u.Host)
		if failOverseas522 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"cos_put_failed","storage_status":522}`)
			return
		}
		writeCOSObject(job.ObjectKey)
		_, _ = io.WriteString(w, `{"size":14}`)
	}))
	t.Cleanup(overseasServer.Close)

	domesticServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		var job struct {
			ObjectKey string `json:"object_key"`
			TargetURL string `json:"target_url"`
		}
		require.NoError(t, common.Unmarshal(body, &job))
		u, parseErr := url.Parse(job.TargetURL)
		require.NoError(t, parseErr)
		domesticHosts = append(domesticHosts, u.Host)
		if failDomestic {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"source_fetch_failed"}`)
			return
		}
		writeCOSObject(job.ObjectKey)
		_, _ = io.WriteString(w, `{"size":14}`)
	}))
	t.Cleanup(domesticServer.Close)

	previous := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = ring
	imageDelivery.deliveryBaseURL = overseasServer.URL
	imageDelivery.domesticTransferURL = domesticServer.URL
	t.Cleanup(func() { imageDelivery = previous })

	stdHost := store.bucket + ".cos.ap-guangzhou.myqcloud.com"
	accelHost := store.bucket + ".cos.accelerate.myqcloud.com"

	// 1. Default (unset/false): overseas Worker stays on standard regional host.
	t.Setenv("COS_OVERSEAS_PUT_ACCELERATE", "false")
	keyDefault := common.COSPrimaryVideoPrefix + strings.Repeat("d", 32)
	_, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: keyDefault,
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result/video.mp4",
	})
	require.NoError(t, err)
	require.Equal(t, []string{stdHost}, overseasHosts)
	require.Empty(t, domesticHosts)

	// 2. Enabled: overseas Worker uses accelerate host; fast retry stays accelerate; fallback to domestic uses standard host.
	t.Setenv("COS_OVERSEAS_PUT_ACCELERATE", "true")
	overseasHosts, domesticHosts = nil, nil
	failOverseas522 = true
	keyFallback := common.COSPrimaryVideoPrefix + strings.Repeat("e", 32)
	_, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: keyFallback,
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result/video.mp4",
	})
	require.NoError(t, err)
	require.Equal(t, []string{accelHost, accelHost}, overseasHosts)
	require.Equal(t, []string{stdHost}, domesticHosts, "domestic fallback must always use standard regional COS host")
	failOverseas522 = false

	// 3. Enabled + domestic source: primary domestic uses standard host; fallback to overseas uses accelerate host.
	overseasHosts, domesticHosts = nil, nil
	failDomestic = true
	keyDomFallback := common.COSPrimaryVideoPrefix + strings.Repeat("f", 32)
	_, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: keyDomFallback,
		SourceURL: "https://bucket.tos-cn-beijing.volces.com/result/video.mp4",
	})
	require.NoError(t, err)
	require.Equal(t, []string{stdHost}, domesticHosts)
	require.Equal(t, []string{accelHost}, overseasHosts)
	failDomestic = false

	// 4. SignedURL (client downloads) always remains on standard regional COS host even when accelerate is enabled.
	signedDownload, err := store.SignedURL(context.Background(), keyFallback, managedVideoReadTTL)
	require.NoError(t, err)
	downloadURL, err := url.Parse(signedDownload)
	require.NoError(t, err)
	require.Equal(t, stdHost, downloadURL.Host)

	// 5. Invalid boolean value fails closed at startup init.
	t.Setenv("COS_OVERSEAS_PUT_ACCELERATE", "definitely-not-a-bool")
	require.ErrorContains(t, initCOSVideoStore(context.Background()), "COS_OVERSEAS_PUT_ACCELERATE")
	require.ErrorContains(t, initCOSObjectStore(context.Background()), "COS_OVERSEAS_PUT_ACCELERATE")
}

type failingPutPresigner struct{}

func (failingPutPresigner) PresignPutObject(context.Context, *s3.PutObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	return nil, errors.New("simulated accelerate presign failure")
}

func TestCOSOverseasPutAccelerateDegradesToRegionalOnSameWorker(t *testing.T) {
	store := primaryCOSFixture(t)
	fake := store.api.(*fakeS3)
	cfg := aws.Config{
		Region:      "ap-guangzhou",
		Credentials: credentials.NewStaticCredentialsProvider("test-id", "test-key", ""),
	}
	store.acceleratePutPresigner = newCOSAcceleratePutPresigner(cfg)

	origBackoff := cosVideoPrimaryRetryBackoff
	cosVideoPrimaryRetryBackoff = 5 * time.Millisecond
	t.Cleanup(func() { cosVideoPrimaryRetryBackoff = origBackoff })

	ring, err := NewDeliveryKeyringForTest([]byte(strings.Repeat("K", 32)), nil)
	require.NoError(t, err)

	writeCOSObject := func(key string) {
		fake.mu.Lock()
		fake.objects[key] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
		fake.metadata[key] = map[string]string{"expected-bytes": "14"}
		fake.mu.Unlock()
	}

	stdHost := store.bucket + ".cos.ap-guangzhou.myqcloud.com"
	accelHost := store.bucket + ".cos.accelerate.myqcloud.com"

	var hosts []string
	var rejectMode string
	var regionalFailOnce522 bool
	overseasServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		var job struct {
			ObjectKey string `json:"object_key"`
			TargetURL string `json:"target_url"`
		}
		require.NoError(t, common.Unmarshal(body, &job))
		u, parseErr := url.Parse(job.TargetURL)
		require.NoError(t, parseErr)
		hosts = append(hosts, u.Host)
		if u.Host == accelHost {
			switch rejectMode {
			case "old-worker-400":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_transfer"}`)
				return
			case "bucket-accel-403":
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":"cos_put_failed","storage_status":403}`)
				return
			}
		}
		if regionalFailOnce522 {
			regionalFailOnce522 = false
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"cos_put_failed","storage_status":522}`)
			return
		}
		writeCOSObject(job.ObjectKey)
		_, _ = io.WriteString(w, `{"size":14}`)
	}))
	t.Cleanup(overseasServer.Close)

	previous := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = ring
	imageDelivery.deliveryBaseURL = overseasServer.URL
	imageDelivery.domesticTransferURL = "" // Overseas-only topology.
	t.Cleanup(func() { imageDelivery = previous })

	t.Setenv("COS_OVERSEAS_PUT_ACCELERATE", "true")

	// 1. Old CF Worker returning 400 invalid_transfer degrades to regional on the same overseas Worker even with no domestic endpoint.
	rejectMode = "old-worker-400"
	hosts = nil
	_, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: common.COSPrimaryVideoPrefix + strings.Repeat("1", 32),
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/v1.mp4",
	})
	require.NoError(t, err)
	require.Equal(t, []string{accelHost, stdHost}, hosts)

	// 2. Bucket without Global Acceleration enabled (COS 403) degrades to regional on the same overseas Worker.
	rejectMode = "bucket-accel-403"
	hosts = nil
	_, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: common.COSPrimaryVideoPrefix + strings.Repeat("2", 32),
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/v2.mp4",
	})
	require.NoError(t, err)
	require.Equal(t, []string{accelHost, stdHost}, hosts)

	// 3. When regional retry hits a transient 522, fast video retry stays on regional instead of re-sending rejected accelerate.
	domesticServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("regional fast retry should succeed on overseas Worker without invoking domestic fallback")
	}))
	t.Cleanup(domesticServer.Close)
	imageDelivery.domesticTransferURL = domesticServer.URL
	hosts = nil
	regionalFailOnce522 = true
	_, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: common.COSPrimaryVideoPrefix + strings.Repeat("3", 32),
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/v3.mp4",
	})
	require.NoError(t, err)
	require.Equal(t, []string{accelHost, stdHost, stdHost}, hosts)

	// 4. Accelerate presign error is non-fatal and continues with standard regional PUT.
	store.acceleratePutPresigner = failingPutPresigner{}
	hosts = nil
	rejectMode = ""
	_, err = store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: common.COSPrimaryVideoPrefix + strings.Repeat("4", 32),
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/v4.mp4",
	})
	require.NoError(t, err)
	require.Equal(t, []string{stdHost}, hosts)
}
