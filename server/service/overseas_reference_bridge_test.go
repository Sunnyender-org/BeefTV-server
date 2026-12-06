package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestIsOverseasUpstreamEndpoint(t *testing.T) {
	overseas := []string{
		"https://ark.ap-southeast.bytepluses.com/api/v3/images/generations",
		"https://ark.ap-southeast-1.byteplusapi.com/api/v3/images/generations",
		"https://api.openai.com/v1/images/edits",
		"https://queue.fal.run/fal-ai/minimax_h3",
		"https://generativelanguage.googleapis.com/v1beta/models/imagen",
		"https://dashscope-intl.aliyuncs.com/api/v1/services/aigc/image-generation",
		"https://dashscope-us.aliyuncs.com/compatible-mode/v1/chat/completions",
		"https://ws-kfxlf6jgtbu5url7.ap-northeast-1.maas.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis",
		"https://ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1/chat/completions",
		"https://ws-demo.cn-hongkong.maas.aliyuncs.com/compatible-mode/v1/chat/completions",
		"https://cn-hongkong.dashscope.aliyuncs.com/compatible-mode/v1/chat/completions",
		"https://bucket.oss-accelerate-overseas.aliyuncs.com/video.mp4",
		"https://ap-southeast-1.maas.qwencloudapi.com/compatible-mode/v1/chat/completions",
		"https://cn-hongkong.maas.qwencloudapi.com/compatible-mode/v1/chat/completions",
		"https://cn-beijing.ap-southeast-1.maas.qwencloudapi.com/compatible-mode/v1/chat/completions",
		"https://maas.qwencloudapi.com/compatible-mode/v1/chat/completions",
		"https://vod.intl.tencentcloudapi.com/",
	}
	for _, raw := range overseas {
		require.True(t, IsOverseasUpstreamEndpoint(raw), "expected overseas: %s", raw)
	}

	nonOverseas := []string{
		"https://ark.cn-beijing.volces.com/api/v3/images/generations",
		"https://vod.tencentcloudapi.com/",
		"https://mps.tencentcloudapi.com/",
		"https://dashscope.aliyuncs.com/api/v1/services/aigc/image-generation",
		"https://ws-demo.cn-beijing.maas.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis",
		"https://ap-demo.cn-beijing.maas.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis",
		"https://cn-beijing.maas.qwencloudapi.com/compatible-mode/v1/chat/completions",
		"https://ws-demo.cn-shanghai.maas.qwencloudapi.com/compatible-mode/v1/chat/completions",
		"https://dashscope-ba67.oss-accelerate.aliyuncs.com/result/video.mp4",
		"https://me-studio.oss-cn-shanghai.aliyuncs.com/video.mp4",
		"https://backup-oss-cn-hongkong.oss-cn-beijing.aliyuncs.com/video.mp4",
		"https://open.volcengineapi.com/",
		"https://api.minimaxi.com/v1/image_generation",
		"http://image-account-sidecar:8080/providers/leonardo",
		"http://127.0.0.1:8080/v1/images/edits",
		"http://localhost:3000/v1/images/edits",
		"https://mock.example.invalid/v1/images/edits",
		"",
		"://broken",
	}
	for _, raw := range nonOverseas {
		require.False(t, IsOverseasUpstreamEndpoint(raw), "expected non-overseas: %s", raw)
	}
}

func TestIsUpstreamReferenceDownloadTimeout(t *testing.T) {
	prodTimeout := types.NewOpenAIError(
		errors.New("The parameter `image` specified in the request are not valid: Timeout while downloading url=https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Algorithm=AWS4-HMAC-SHA256 Request id: 021794932021673"),
		types.ErrorCode("InvalidParameter"),
		http.StatusBadRequest,
	)
	require.True(t, IsUpstreamReferenceDownloadTimeout(prodTimeout))

	deadlineErr := types.NewOpenAIError(
		errors.New("Failed to download media: context deadline exceeded"),
		types.ErrorCode("InvalidParameter.DownloadFailed"),
		http.StatusBadRequest,
	)
	require.True(t, IsUpstreamReferenceDownloadTimeout(deadlineErr))

	// Deterministic 404/format errors and 5xx errors must not trigger R2 bridge retries.
	notFound := types.NewOpenAIError(
		errors.New("Failed to download image: HTTP 404 Not Found"),
		types.ErrorCode("InvalidParameter"),
		http.StatusBadRequest,
	)
	require.False(t, IsUpstreamReferenceDownloadTimeout(notFound))

	dimErr := types.NewOpenAIError(
		errors.New("Aspect ratio must be between 0.4 and 2.5"),
		types.ErrorCode("InvalidParameter"),
		http.StatusBadRequest,
	)
	require.False(t, IsUpstreamReferenceDownloadTimeout(dimErr))

	upstream502 := types.NewOpenAIError(
		errors.New("Timeout while downloading url=https://example.com/a.png"),
		types.ErrorCode("InternalError"),
		http.StatusBadGateway,
	)
	require.False(t, IsUpstreamReferenceDownloadTimeout(upstream502))

	// Timeout mentioning an unrelated/external URL must NOT trigger retry even when slots carry COS refs.
	cosRef := "https://private.cos.example.invalid/transient/image/v1/cos-object/11111111111111111111111111111111?signature=test"
	slots := []relaycommon.ReferenceMediaSlot{{Kind: "image", Ordinal: 1, URLs: []string{cosRef}}}
	unrelatedTimeout := types.NewOpenAIError(
		errors.New("Timeout while downloading url=https://other-cdn.example.org/unrelated-output.png"),
		types.ErrorCode("InvalidParameter"),
		http.StatusBadRequest,
	)
	require.False(t, ShouldBridgeOverseasReferenceTimeout(unrelatedTimeout, slots))

	// Output delivery download failure must NOT trigger retry.
	outputFail := types.NewOpenAIError(
		errors.New("image result download failed: context deadline exceeded"),
		types.ErrorCode("InvalidParameter"),
		http.StatusBadRequest,
	)
	require.False(t, ShouldBridgeOverseasReferenceTimeout(outputFail, slots))
}

func TestBridgeOverseasReferenceJSONAndWarmCacheZeroIO(t *testing.T) {
	cosStore, _, _ := setupCOSObjectFixture(t)
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x71), nil)
	require.NoError(t, err)
	r2API := newFakeS3()
	r2Store := NewR2ObjectStoreWithClients(r2API, &fakeS3Presigner{}, ObjectStorageSettings{
		Bucket:          "r2-edge-bridge-json",
		DeliveryBaseURL: "https://images.example.invalid",
		Keyring:         keyring,
	})
	t.Cleanup(SetManagedVideoObjectStoreForTest(r2Store))

	ctx := context.Background()
	var imgBuf bytes.Buffer
	require.NoError(t, png.Encode(&imgBuf, image.NewRGBA(image.Rect(0, 0, 32, 32))))

	putCOSRef := func(seed byte) string {
		objID := bytes.Repeat([]byte{seed}, 16)
		cosKey, keyErr := BuildCOSObjectKey(ObjectKindTransientImage, objID)
		require.NoError(t, keyErr)
		_, putErr := cosStore.Put(ctx, cosKey, bytes.NewReader(imgBuf.Bytes()), "image/png")
		require.NoError(t, putErr)
		signed, signErr := cosStore.SignedURL(ctx, cosKey, videoReferenceReadTTL)
		require.NoError(t, signErr)
		return signed
	}

	cosURL1 := putCOSRef(0x11)
	cosURL2 := putCOSRef(0x22)
	externalURL := "https://cdn.customer.example/keep-as-is.png"

	// Cold cache does not rewrite before first timeout.
	rawJSON := []byte(`{"model":"dola-seedream-5-5-261028","prompt":"edit","image":["` + cosURL1 + `","` + externalURL + `","` + cosURL2 + `"],"watermark":false}`)
	warmBefore, warmReps := RewriteCachedOverseasReferenceJSON(ctx, rawJSON)
	require.Empty(t, warmReps)
	require.Equal(t, rawJSON, warmBefore)

	// Bridge on timeout rewrites both COS URLs and leaves externalURL + watermark intact.
	bridgedJSON, reps, err := BridgeOverseasReferenceJSON(ctx, rawJSON)
	require.NoError(t, err)
	require.Len(t, reps, 2)
	require.Equal(t, 2, r2API.puts)
	require.True(t, strings.HasPrefix(gjson.GetBytes(bridgedJSON, "image.0").String(), "https://images.example.invalid/o/"))
	require.Equal(t, externalURL, gjson.GetBytes(bridgedJSON, "image.1").String())
	require.True(t, strings.HasPrefix(gjson.GetBytes(bridgedJSON, "image.2").String(), "https://images.example.invalid/o/"))
	require.False(t, gjson.GetBytes(bridgedJSON, "watermark").Bool())

	// Subsequent request with single string `image` hits warm cache with zero additional S3 Put calls.
	nextReq := []byte(`{"model":"dola-seedream-5-5-261028","prompt":"next frame","image":"` + cosURL1 + `"}`)
	warmAfter, warmAfterReps := RewriteCachedOverseasReferenceJSON(ctx, nextReq)
	require.Len(t, warmAfterReps, 1)
	require.Equal(t, 2, r2API.puts)
	require.True(t, strings.HasPrefix(gjson.GetBytes(warmAfter, "image").String(), "https://images.example.invalid/o/"))

	// Concurrent cold bridges of the same COS object coalesce via singleflight into one R2 Put.
	cosURL3 := putCOSRef(0x33)
	var wg sync.WaitGroup
	results := make([]string, 8)
	errs := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = BridgeOverseasReferenceMediaURL(ctx, cosURL3)
		}(i)
	}
	wg.Wait()
	require.Equal(t, 3, r2API.puts, "8 concurrent bridges of cosURL3 must perform exactly 1 new R2 Put")
	for i, u := range results {
		require.NoError(t, errs[i])
		require.True(t, strings.HasPrefix(u, "https://images.example.invalid/o/"))
	}

	// Untrusted S3/COS bucket host with spoofed path and signature is rejected.
	_, err = BridgeOverseasReferenceMediaURL(ctx, "https://other-bucket-999.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/11111111111111111111111111111111?X-Amz-Signature=spoof")
	require.Error(t, err)
}

func TestBridgeOverseasReferenceViaWorkerControlWithoutS3Client(t *testing.T) {
	cosStore, _, _ := setupCOSObjectFixture(t)
	keyBytes := testKeyMaterial(0x88)
	keyring, err := NewDeliveryKeyringForTest(keyBytes, nil)
	require.NoError(t, err)
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))

	ctx := context.Background()
	var imgBuf bytes.Buffer
	require.NoError(t, png.Encode(&imgBuf, image.NewRGBA(image.Rect(0, 0, 16, 16))))

	putCOSRef := func(seed byte) string {
		objID := bytes.Repeat([]byte{seed}, 16)
		cosKey, keyErr := BuildCOSObjectKey(ObjectKindTransientImage, objID)
		require.NoError(t, keyErr)
		_, putErr := cosStore.Put(ctx, cosKey, bytes.NewReader(imgBuf.Bytes()), "image/png")
		require.NoError(t, putErr)
		signed, signErr := cosStore.SignedURL(ctx, cosKey, videoReferenceReadTTL)
		require.NoError(t, signErr)
		return signed
	}

	var calls atomic.Int32
	var failWith503 atomic.Bool
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/internal/r2-reference-bridge", r.URL.Path)
		raw, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		mac := hmac.New(sha256.New, keyBytes)
		mac.Write([]byte("r2-reference-bridge-v1\n"))
		mac.Write(raw)
		require.Equal(t, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), r.Header.Get("X-Transfer-Signature"))

		require.Equal(t, int64(30<<20), gjson.GetBytes(raw, "max_bytes").Int(), "image bridge max_bytes must match Worker 30 MiB cap")
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if failWith503.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":"storage_unavailable"}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, fmt.Sprintf(`{"size":%d,"content_type":"image/png","transfer_ms":12}`, imgBuf.Len()))
	}))
	defer worker.Close()

	t.Cleanup(SetImageDeliveryForTest(NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:            ImageDeliveryModeCOSRedirect,
		Keyring:         keyring,
		DeliveryBaseURL: worker.URL,
	})))

	// 1. When Worker returns 503 storage_unavailable, bridge fails and does NOT poison cache.
	failWith503.Store(true)
	cosFailURL := putCOSRef(0x44)
	_, err = BridgeOverseasReferenceMediaURL(ctx, cosFailURL)
	require.Error(t, err)
	_, hitAfter503 := LookupCachedOverseasReferenceMediaURL(ctx, cosFailURL)
	require.False(t, hitAfter503)

	// 2. When Worker returns 200, bridge succeeds with zero S3 client, caches, and signs /o/<token>/file.png.
	failWith503.Store(false)
	cosOKURL := putCOSRef(0x55)
	bridgedURL, err := BridgeOverseasReferenceMediaURL(ctx, cosOKURL)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(bridgedURL, worker.URL+"/o/"))
	require.True(t, strings.HasSuffix(bridgedURL, "/file.png"))
	require.Equal(t, int32(2), calls.Load())

	// Warm cache lookup succeeds without hitting worker again.
	cachedURL, hit := LookupCachedOverseasReferenceMediaURL(ctx, cosOKURL)
	require.True(t, hit)
	require.True(t, strings.HasPrefix(cachedURL, worker.URL+"/o/"))
	require.Equal(t, int32(2), calls.Load())

	// 3. Bridged 502 error triggers invalidation and clears cache; unrelated URL does not.
	reps := []OverseasReferenceReplacement{{OriginalURL: cosOKURL, BridgedURL: bridgedURL}}
	unrelatedErr := types.NewOpenAIError(
		errors.New("The parameter `image` specified in the request are not valid: Error while downloading: https://other.example/x.png, status code: 502"),
		types.ErrorCode("InvalidParameter"),
		http.StatusBadRequest,
	)
	require.False(t, ShouldInvalidateOverseasBridgeFailure(unrelatedErr, reps))

	bridged502Err := types.NewOpenAIError(
		errors.New("The parameter `image` specified in the request are not valid: Error while downloading: "+bridgedURL+", status code: 502"),
		types.ErrorCode("InvalidParameter"),
		http.StatusBadRequest,
	)
	require.True(t, ShouldInvalidateOverseasBridgeFailure(bridged502Err, reps))
	InvalidateOverseasReferenceReplacements(reps)
	_, hitAfterEvict := LookupCachedOverseasReferenceMediaURL(ctx, cosOKURL)
	require.False(t, hitAfterEvict)
}

func TestBridgeOverseasReferenceMediaURLRetriesOnceOnTransientWorkerError(t *testing.T) {
	cosStore, _, _ := setupCOSObjectFixture(t)
	keyBytes := testKeyMaterial(0x6c)
	keyring, err := NewDeliveryKeyringForTest(keyBytes, nil)
	require.NoError(t, err)
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))

	prevBackoff := overseasReferenceBridgeRetryBackoff
	overseasReferenceBridgeRetryBackoff = time.Millisecond
	t.Cleanup(func() {
		overseasReferenceBridgeRetryBackoff = prevBackoff
		overseasBridgeCache = overseasReferenceBridgeCache{}
	})

	ctx := context.Background()
	var imgBuf bytes.Buffer
	require.NoError(t, png.Encode(&imgBuf, image.NewNRGBA(image.Rect(0, 0, 2, 2))))
	putCOSRef := func(seed byte) string {
		objID := bytes.Repeat([]byte{seed}, 16)
		cosKey, keyErr := BuildCOSObjectKey(ObjectKindTransientImage, objID)
		require.NoError(t, keyErr)
		_, putErr := cosStore.Put(ctx, cosKey, bytes.NewReader(imgBuf.Bytes()), "image/png")
		require.NoError(t, putErr)
		signed, signErr := cosStore.SignedURL(ctx, cosKey, videoReferenceReadTTL)
		require.NoError(t, signErr)
		return signed
	}

	var mode atomic.Int32 // 1 = transient 502 once then 200; 2 = permanent 400
	var calls atomic.Int32
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch mode.Load() {
		case 1:
			if n == 1 {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":"transfer_failed"}`)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, fmt.Sprintf(`{"size":%d,"content_type":"image/png","transfer_ms":10}`, imgBuf.Len()))
		case 2:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_transfer"}`)
		}
	}))
	defer worker.Close()

	t.Cleanup(SetImageDeliveryForTest(NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:            ImageDeliveryModeCOSRedirect,
		Keyring:         keyring,
		DeliveryBaseURL: worker.URL,
	})))

	// 1. Transient 502 transfer_failed (emitted by r2-reference-bridge.js on COS fetch timeout/failure) retries once and succeeds.
	mode.Store(1)
	cosRetryURL := putCOSRef(0x71)
	bridgedURL, err := BridgeOverseasReferenceMediaURL(ctx, cosRetryURL)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(bridgedURL, worker.URL+"/o/"))
	require.Equal(t, int32(2), calls.Load())

	// 2. Permanent 400 invalid_transfer must NOT retry.
	mode.Store(2)
	calls.Store(0)
	cosBadURL := putCOSRef(0x72)
	_, err = BridgeOverseasReferenceMediaURL(ctx, cosBadURL)
	require.Error(t, err)
	require.Equal(t, int32(1), calls.Load())
}

type failingCOSGetPresigner struct{ r2S3PresignAPI }

func (failingCOSGetPresigner) PresignGetObject(context.Context, *s3.GetObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	return nil, errors.New("simulated accelerate GET presign error")
}

func TestBridgeOverseasReferenceMediaURLAccelerateFallbackOnlyOnRetry(t *testing.T) {
	cosStore, _, _ := setupCOSObjectFixture(t)
	accelCfg := aws.Config{
		Region:      "ap-guangzhou",
		Credentials: credentials.NewStaticCredentialsProvider("ak", "sk", ""),
	}
	cosStore.accelerateGetPresigner = newCOSAcceleratePutPresigner(accelCfg)

	keyBytes := testKeyMaterial(0x7d)
	keyring, err := NewDeliveryKeyringForTest(keyBytes, nil)
	require.NoError(t, err)
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))

	prevBackoff := overseasReferenceBridgeRetryBackoff
	overseasReferenceBridgeRetryBackoff = time.Millisecond
	t.Cleanup(func() {
		overseasReferenceBridgeRetryBackoff = prevBackoff
		overseasBridgeCache = overseasReferenceBridgeCache{}
	})

	ctx := context.Background()
	var imgBuf bytes.Buffer
	require.NoError(t, png.Encode(&imgBuf, image.NewNRGBA(image.Rect(0, 0, 2, 2))))
	putCOSRef := func(seed byte) string {
		objID := bytes.Repeat([]byte{seed}, 16)
		cosKey, keyErr := BuildCOSObjectKey(ObjectKindTransientVideo, objID)
		require.NoError(t, keyErr)
		_, putErr := cosStore.Put(ctx, cosKey, bytes.NewReader(imgBuf.Bytes()), "video/mp4")
		require.NoError(t, putErr)
		signed, signErr := cosStore.SignedURL(ctx, cosKey, videoReferenceReadTTL)
		require.NoError(t, signErr)
		return signed
	}

	var mu sync.Mutex
	var seenSources []string
	var failFirst atomic.Bool
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		src := gjson.GetBytes(raw, "source_url").String()
		mu.Lock()
		seenSources = append(seenSources, src)
		n := len(seenSources)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if failFirst.Load() && n == 1 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"transfer_failed"}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, fmt.Sprintf(`{"size":%d,"content_type":"video/mp4","transfer_ms":10}`, imgBuf.Len()))
	}))
	defer worker.Close()

	t.Cleanup(SetImageDeliveryForTest(NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:            ImageDeliveryModeCOSRedirect,
		Keyring:         keyring,
		DeliveryBaseURL: worker.URL,
	})))

	accelHost := cosStore.bucket + ".cos.accelerate.myqcloud.com"

	// 1. Accelerate enabled: attempt 1 stays regional (0 accelerate cost), attempt 2 after 502 uses accelerate.
	t.Setenv("COS_OVERSEAS_PUT_ACCELERATE", "true")
	failFirst.Store(true)
	seenSources = nil
	bridgedURL, err := BridgeOverseasReferenceMediaURL(ctx, putCOSRef(0x81))
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(bridgedURL, "/video.mp4"))
	require.Len(t, seenSources, 2)
	require.NotContains(t, seenSources[0], accelHost)
	require.Contains(t, seenSources[1], accelHost)
	require.Contains(t, seenSources[1], "X-Amz-Signature=")
	require.Contains(t, seenSources[1], "X-Amz-Expires=180")

	// 2. Accelerate enabled + first attempt succeeds: never uses accelerate.
	failFirst.Store(false)
	seenSources = nil
	_, err = BridgeOverseasReferenceMediaURL(ctx, putCOSRef(0x82))
	require.NoError(t, err)
	require.Len(t, seenSources, 1)
	require.NotContains(t, seenSources[0], accelHost)

	// 3. Accelerate disabled: retry stays regional.
	t.Setenv("COS_OVERSEAS_PUT_ACCELERATE", "false")
	failFirst.Store(true)
	seenSources = nil
	_, err = BridgeOverseasReferenceMediaURL(ctx, putCOSRef(0x83))
	require.NoError(t, err)
	require.Len(t, seenSources, 2)
	require.NotContains(t, seenSources[0], accelHost)
	require.NotContains(t, seenSources[1], accelHost)

	// 4. Accelerate presign error degrades gracefully to regional retry.
	t.Setenv("COS_OVERSEAS_PUT_ACCELERATE", "true")
	cosStore.accelerateGetPresigner = failingCOSGetPresigner{}
	failFirst.Store(true)
	seenSources = nil
	_, err = BridgeOverseasReferenceMediaURL(ctx, putCOSRef(0x84))
	require.NoError(t, err)
	require.Len(t, seenSources, 2)
	require.NotContains(t, seenSources[0], accelHost)
	require.NotContains(t, seenSources[1], accelHost)
}
