package service

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"strings"
	"sync"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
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
