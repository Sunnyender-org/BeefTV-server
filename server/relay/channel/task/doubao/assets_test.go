package doubao

import (
	"bytes"
	"context"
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

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newArkAssetTestContext(t *testing.T, baseURL string) (*gin.Context, *relaycommon.RelayInfo, *TaskAdaptor) {
	t.Helper()
	service.InitHttpClient()
	resetArkAssetRegistryForTest()
	oldInterval := arkAssetPollInterval
	oldRetryInterval := arkAssetRetryInterval
	arkAssetPollInterval = time.Millisecond
	arkAssetRetryInterval = time.Millisecond
	t.Cleanup(func() {
		arkAssetPollInterval = oldInterval
		arkAssetRetryInterval = oldRetryInterval
		resetArkAssetRegistryForTest()
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	info := &relaycommon.RelayInfo{
		OriginModelName: "seedance-2.5",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl:    baseURL,
			ApiKey:            "ark-bearer-key",
			UpstreamModelName: "dreamina-seedance-2-5-260628",
			IsModelMapped:     true,
			ChannelOtherSettings: dto.ChannelOtherSettings{
				VolcengineAccessKeyID:     "AKAPTEST1234567890",
				VolcengineSecretAccessKey: "SKTESTSECRET1234567890",
			},
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task_public_1",
		},
	}
	adaptor := &TaskAdaptor{}
	adaptor.Init(info)
	return c, info, adaptor
}

func TestArkAssetsRegistersOnceCachesNormalizedCOSURLAndRewritesAllMediaTypes(t *testing.T) {
	var mu sync.Mutex
	var actions []string
	pollCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			mu.Lock()
			actions = append(actions, "CreateVideoTask")
			mu.Unlock()
			var payload map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &payload))
			items := payload["content"].([]any)
			require.Equal(t, "asset://asset-img-1", items[0].(map[string]any)["image_url"].(map[string]any)["url"])
			require.Equal(t, "asset://asset-img-1", items[1].(map[string]any)["image_url"].(map[string]any)["url"])
			require.Equal(t, "asset://asset-vid-1", items[2].(map[string]any)["video_url"].(map[string]any)["url"])
			require.Equal(t, "asset://asset-aud-1", items[3].(map[string]any)["audio_url"].(map[string]any)["url"])
			_, _ = io.WriteString(w, `{"id":"cgt-test-1"}`)
			return
		}
		action := r.URL.Query().Get("Action")
		mu.Lock()
		actions = append(actions, action)
		mu.Unlock()
		require.Contains(t, r.Header.Get("Authorization"), "HMAC-SHA256 Credential=AKAPTEST1234567890/")
		require.NotEmpty(t, r.Header.Get("X-Content-Sha256"))
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[]}}`)
		case "CreateAssetGroup":
			require.Equal(t, "AIGC", body["GroupType"])
			_, _ = io.WriteString(w, `{"Result":{"Id":"group-aigc-1"}}`)
		case "CreateAsset":
			require.Equal(t, "group-aigc-1", body["GroupId"])
			mod, _ := body["Moderation"].(map[string]any)
			require.Equal(t, "Skip", mod["Strategy"])
			switch body["AssetType"] {
			case "Image":
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-img-1"}}`)
			case "Video":
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-vid-1"}}`)
			case "Audio":
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-aud-1"}}`)
			}
		case "GetAsset":
			mu.Lock()
			pollCount++
			curPoll := pollCount
			mu.Unlock()
			if curPoll == 1 {
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Processing"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
		default:
			t.Fatalf("unexpected action %s", action)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	wire := `{"model":"dreamina-seedance-2-5-260628","content":[` +
		`{"type":"image_url","role":"first_frame","image_url":{"url":"https://cos.ap-guangzhou.myqcloud.com/ref/face.png?q-sign-algorithm=sha1&q-signature=sig1"}},` +
		`{"type":"image_url","role":"last_frame","image_url":{"url":"https://cos.ap-guangzhou.myqcloud.com/ref/face.png?q-sign-algorithm=sha1&q-signature=sig2"}},` +
		`{"type":"video_url","role":"reference_video","video_url":{"url":"https://cos.ap-guangzhou.myqcloud.com/ref/motion.mp4"}},` +
		`{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://cos.ap-guangzhou.myqcloud.com/ref/voice.mp3"}}` +
		`]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	_ = resp.Body.Close()

	mu.Lock()
	gotActions := append([]string(nil), actions...)
	mu.Unlock()
	require.Len(t, gotActions, 10)
	require.Equal(t, []string{"ListAssetGroups", "CreateAssetGroup"}, gotActions[:2])
	require.Equal(t, "CreateVideoTask", gotActions[len(gotActions)-1])
	createCount, getCount := 0, 0
	for _, a := range gotActions {
		if a == "CreateAsset" {
			createCount++
		} else if a == "GetAsset" {
			getCount++
		}
	}
	require.Equal(t, 3, createCount)
	require.Equal(t, 4, getCount)

	// Second request with identical assets must hit Layer 1 cache with zero control-plane calls.
	mu.Lock()
	actions = nil
	mu.Unlock()
	resp2, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	_ = resp2.Body.Close()
	mu.Lock()
	gotActions2 := append([]string(nil), actions...)
	mu.Unlock()
	require.Equal(t, []string{"CreateVideoTask"}, gotActions2)
}

func TestArkAssetsFallsBackWhenModerationSkipUnsupportedAndRotatesLRU(t *testing.T) {
	oldCap := arkAssetLRUCapacity
	arkAssetLRUCapacity = func() int { return 2 }
	t.Cleanup(func() { arkAssetLRUCapacity = oldCap })

	var mu sync.Mutex
	var deletedIDs []string
	skipRejected := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			_, _ = io.WriteString(w, `{"id":"cgt-test"}`)
			return
		}
		action := r.URL.Query().Get("Action")
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-existing","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			if _, hasMod := body["Moderation"]; hasMod {
				mu.Lock()
				skipRejected++
				mu.Unlock()
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.Moderation","Message":"Moderation strategy Skip is not permitted"}}}`)
				return
			}
			u := body["URL"].(string)
			id := "asset-" + u[strings.LastIndex(u, "/")+1:]
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
		case "DeleteAsset":
			mu.Lock()
			deletedIDs = append(deletedIDs, body["Id"].(string))
			mu.Unlock()
			_, _ = io.WriteString(w, `{"Result":{}}`)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	for _, img := range []string{"1.png", "2.png", "3.png"} {
		wire := `{"model":"dreamina-seedance-2-5-260628","content":[{"type":"image_url","image_url":{"url":"https://cos.example.com/` + img + `"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		_ = resp.Body.Close()
	}
	mu.Lock()
	gotSkip := skipRejected
	gotDeleted := append([]string(nil), deletedIDs...)
	mu.Unlock()
	require.Equal(t, 1, gotSkip, "should remember Skip is unsupported after first fallback")
	require.Equal(t, []string{"asset-1.png"}, gotDeleted, "LRU capacity=2 should evict and DeleteAsset oldest asset-1.png")
}

func TestArkAssetsColdAccountFiveRefsDeduplicateGroupAndSkipProbe(t *testing.T) {
	var listCalls, createGroupCalls, skipRejected, noSkipCreated atomic.Int32
	var inFlight, maxInFlight atomic.Int32
	var submittedURLs []string
	var submitMu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			var payload map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &payload))
			items := payload["content"].([]any)
			submitMu.Lock()
			for _, raw := range items {
				submittedURLs = append(submittedURLs, raw.(map[string]any)["image_url"].(map[string]any)["url"].(string))
			}
			submitMu.Unlock()
			_, _ = io.WriteString(w, `{"id":"cgt-5ref-noskip-ok"}`)
			return
		}
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			listCalls.Add(1)
			time.Sleep(15 * time.Millisecond)
			_, _ = io.WriteString(w, `{"Result":{"Items":[]}}`)
		case "CreateAssetGroup":
			createGroupCalls.Add(1)
			time.Sleep(15 * time.Millisecond)
			_, _ = io.WriteString(w, `{"Result":{"Id":"group-cold-noskip"}}`)
		case "CreateAsset":
			require.Equal(t, "group-cold-noskip", body["GroupId"])
			if _, hasMod := body["Moderation"]; hasMod {
				skipRejected.Add(1)
				time.Sleep(15 * time.Millisecond)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.Moderation","Message":"Moderation strategy Skip is not permitted"}}}`)
				return
			}
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			inFlight.Add(-1)
			noSkipCreated.Add(1)
			u := body["URL"].(string)
			id := "asset-" + u[strings.LastIndex(u, "/")+1:]
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
		default:
			t.Fatalf("unexpected action %s", r.URL.Query().Get("Action"))
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	wire := `{"model":"dreamina-seedance-2-5-260628","content":[` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/skip1.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/skip2.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/skip3.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/skip4.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/skip5.png"}}` +
		`]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, int32(1), listCalls.Load(), "cold 5-ref request must call ListAssetGroups once")
	require.Equal(t, int32(1), createGroupCalls.Load(), "cold 5-ref request must call CreateAssetGroup once")
	require.Equal(t, int32(1), skipRejected.Load(), "cold 5-ref request must probe Moderation.Strategy=Skip only once")
	require.Equal(t, int32(5), noSkipCreated.Load(), "all 5 references must register without Skip")
	require.GreaterOrEqual(t, maxInFlight.Load(), int32(2), "references must still register concurrently after Skip probe resolves")
	require.Equal(t, []string{
		"asset://asset-skip1.png",
		"asset://asset-skip2.png",
		"asset://asset-skip3.png",
		"asset://asset-skip4.png",
		"asset://asset-skip5.png",
	}, submittedURLs)
}

func TestArkAssetsRejectsClientAssetAndNeverSubmitsOnFailure(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		action := r.URL.Query().Get("Action")
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-bad"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-bad","Status":"Failed"}}`)
		case "DeleteAsset":
			_, _ = io.WriteString(w, `{"Result":{}}`)
		default:
			t.Fatalf("unexpected paid action %s %s", r.URL.Path, action)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)

	// 1. Client-supplied asset:// must be rejected before any network call.
	clientAssetWire := `{"model":"dreamina-seedance-2-5-260628","content":[{"type":"image_url","image_url":{"url":"asset://other-customer"}}]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(clientAssetWire))
	require.Nil(t, resp)
	var preSend *service.VideoSubmitPreSendError
	require.ErrorAs(t, err, &preSend)
	require.Zero(t, calls)

	// 2. Failed GetAsset status must return VideoSubmitPreSendError, DeleteAsset, and never call CreateVideoTask.
	failWire := `{"model":"dreamina-seedance-2-5-260628","content":[{"type":"image_url","image_url":{"url":"https://cos.example.com/bad.png"}}]}`
	resp, err = adaptor.DoRequest(c, info, strings.NewReader(failWire))
	require.Nil(t, resp)
	require.ErrorAs(t, err, &preSend)
	require.Equal(t, 4, calls) // ListAssetGroups + CreateAsset + GetAsset + DeleteAsset
}

func TestArkAssetsRetriesTransientTOSDownloadTimeoutWithoutEvictingCachedAssets(t *testing.T) {
	var createAttempts int
	var deletedIDs []string
	var videoSubmitted bool
	var decodeErr error
	var unexpectedAction string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			videoSubmitted = true
			_, _ = io.WriteString(w, `{"id":"cgt-retry-ok"}`)
			return
		}
		action := r.URL.Query().Get("Action")
		var body map[string]any
		if err := common.DecodeJson(r.Body, &body); err != nil {
			decodeErr = err
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			u, _ := body["URL"].(string)
			if strings.HasSuffix(u, "/flaky.png") {
				createAttempts++
				if createAttempts <= 2 {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.DownloadFailed","Message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error:  Message=Post \"https://ark-media-asset-ap-southeast-1.tos-ap-southeast-1.volces.com/3004270850/110120390883997041.?fetch=\": context deadline exceeded, RequestID=, EC="}}}`)
					return
				}
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-flaky-ok"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-cached-1"}}`)
		case "GetAsset":
			id, _ := body["Id"].(string)
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`","Status":"Active"}}`)
		case "DeleteAsset":
			id, _ := body["Id"].(string)
			deletedIDs = append(deletedIDs, id)
			_, _ = io.WriteString(w, `{"Result":{}}`)
		default:
			unexpectedAction = action
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	wire := `{"model":"dreamina-seedance-2-0-mini-260615","content":[` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.ap-guangzhou.myqcloud.com/ref/cached.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.ap-guangzhou.myqcloud.com/ref/flaky.png"}}` +
		`]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.NoError(t, decodeErr)
	require.Empty(t, unexpectedAction)
	require.Equal(t, 1+defaultArkAssetCreateRetries, createAttempts, "should retry transient DownloadFailed twice and succeed on third attempt")
	require.Empty(t, deletedIDs, "deadline exceeded in DownloadFailed must not be mistaken for QuotaExceeded or evict cached assets")
	require.True(t, videoSubmitted)
}

func TestArkAssetsOverseasDownloadTimeoutBridgesCOSURLToR2EdgeAndPreservesCacheKey(t *testing.T) {
	oldBridge := arkAssetOverseasBridgeURL
	var bridgeCalls int
	arkAssetOverseasBridgeURL = func(_ context.Context, sourceURL string) (string, error) {
		bridgeCalls++
		if strings.Contains(sourceURL, ".cos.ap-guangzhou.myqcloud.com/") {
			return "https://images.beefapi.com/o/token-bridged/file.jpg", nil
		}
		return "", nil
	}
	t.Cleanup(func() { arkAssetOverseasBridgeURL = oldBridge })

	var createURLs []string
	var videoCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			videoCount++
			_, _ = io.WriteString(w, `{"id":"cgt-bridged-ok"}`)
			return
		}
		action := r.URL.Query().Get("Action")
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			u, _ := body["URL"].(string)
			createURLs = append(createURLs, u)
			if strings.Contains(u, ".cos.ap-guangzhou.myqcloud.com/") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.DownloadFailed","Message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=tos: read body err:context deadline exceeded, RequestID=req-as1, EC="}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-bridged-1"}}`)
		case "GetAsset":
			id, _ := body["Id"].(string)
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`","Status":"Active"}}`)
		default:
			t.Fatalf("unexpected action %s", action)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	wire1 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/c80912b95891b25c7b085d34b502bf6c?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire1))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, 1, bridgeCalls)
	require.Equal(t, []string{
		"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/c80912b95891b25c7b085d34b502bf6c?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1",
		"https://images.beefapi.com/o/token-bridged/file.jpg",
	}, createURLs)
	require.Equal(t, 1, videoCount)

	// A follow-up request with the same COS object (new signature) must hit the LRU cache
	// using the original normalized COS URL identity without calling CreateAsset or bridging again.
	wire2 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/c80912b95891b25c7b085d34b502bf6c?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig2"}}]}`
	resp2, err := adaptor.DoRequest(c, info, strings.NewReader(wire2))
	require.NoError(t, err)
	_ = resp2.Body.Close()
	require.Equal(t, 1, bridgeCalls)
	require.Len(t, createURLs, 2)
	require.Equal(t, 2, videoCount)
}

func TestArkAssetsPersistentDownloadFailureAbortsAfterBoundedRetries(t *testing.T) {
	var createAttempts int
	var videoSubmitted bool
	var unexpectedAction string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			videoSubmitted = true
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		action := r.URL.Query().Get("Action")
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			createAttempts++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.DownloadFailed","Message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: context deadline exceeded"}}}`)
		default:
			unexpectedAction = action
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	wire := `{"model":"dreamina-seedance-2-0-mini-260615","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.ap-guangzhou.myqcloud.com/ref/dead.png"}}]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.Nil(t, resp)
	var preSend *service.VideoSubmitPreSendError
	require.ErrorAs(t, err, &preSend)
	require.False(t, videoSubmitted)
	require.Empty(t, unexpectedAction)
	require.Equal(t, 1+defaultArkAssetCreateRetries, createAttempts, "initial attempt + 2 retries = 3 bounded attempts")
}

func TestArkAssetErrorClassifiers(t *testing.T) {
	cases := []struct {
		name                string
		err                 error
		wantModeration      bool
		wantQuota           bool
		wantTransient       bool
		wantDownloadTimeout bool
	}{
		{
			name: "prod_tos_fetch_deadline_exceeded",
			err: &arkControlError{
				Code:    "InvalidParameter.DownloadFailed",
				Message: `[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error:  Message=Post "https://ark-media-asset-ap-southeast-1.tos-ap-southeast-1.volces.com/3004270850/110120390883997041.?fetch=": context deadline exceeded, RequestID=, EC=`,
			},
			wantTransient:       true,
			wantDownloadTimeout: true,
		},
		{
			name: "prod_invalid_parameter_tos_read_body_deadline_exceeded",
			err: &arkControlError{
				Code:    "InvalidParameter",
				Message: `[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=tos: read body err:context deadline exceeded`,
			},
			wantTransient:       true,
			wantDownloadTimeout: true,
		},
		{
			name: "download_failed_with_skip_in_url_is_not_moderation_or_transient_404",
			err: &arkControlError{
				Code:    "InvalidParameter.DownloadFailed",
				Message: `tos: request error: Message=Post "https://ark-media-asset-ap-southeast-1.tos-ap-southeast-1.volces.com/3004270850/110120390883997041.?fetch=": status 404 Not Found for https://example.com/skip-intro.png`,
			},
		},
		{
			name: "rate_limit_exceeded_is_transient_not_quota",
			err: &arkControlError{
				Code:    "RateLimitExceeded",
				Message: "Too many requests, rate limit exceeded",
			},
			wantTransient: true,
		},
		{
			name: "internal_deadline_exceeded_is_transient_not_quota",
			err: &arkControlError{
				Code:    "InternalError.DeadlineExceeded",
				Message: "upstream deadline exceeded",
			},
			wantTransient: true,
		},
		{
			name: "asset_quota_exceeded_is_quota_not_transient",
			err: &arkControlError{
				Code:    "QuotaExceeded.AssetCount",
				Message: "asset group quota exceeded",
			},
			wantQuota: true,
		},
		{
			name: "prod_quota_shared_pool_exceeded_is_quota_not_transient",
			err: &arkControlError{
				Code:    "QuotaSharedPoolExceeded",
				Message: "Asset quota exceeded: the shared pool for projects without explicit allocation is full.",
			},
			wantQuota: true,
		},
		{
			name: "prod_quota_write_qpm_exceeded_is_transient_not_quota",
			err: &arkControlError{
				Code:    "QuotaWriteQPMExceeded",
				Message: "Create asset rate limit exceeded, please retry later.",
			},
			wantTransient: true,
		},
		{
			name: "download_failed_with_qpm_in_url_is_not_rate_limit_or_quota",
			err: &arkControlError{
				Code:    "InvalidParameter.DownloadFailed",
				Message: "status 404 Not Found for https://example.com/qpm-rate-limit-chart.png",
			},
		},
		{
			name: "moderation_skip_unsupported",
			err: &arkControlError{
				Code:    "InvalidParameter.Moderation",
				Message: "Moderation strategy Skip is not permitted",
			},
			wantModeration: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.wantModeration, isArkModerationSkipError(tc.err), "moderation")
			require.Equal(t, tc.wantQuota, isArkQuotaExceededError(tc.err), "quota")
			require.Equal(t, tc.wantTransient, isArkTransientCreateError(tc.err), "transient")
			require.Equal(t, tc.wantDownloadTimeout, isArkTransientDownloadError(tc.err), "downloadTimeout")
		})
	}
}

func TestArkAssetFailurePinpointsSlotAndDimensions(t *testing.T) {
	var smallPNG bytes.Buffer
	require.NoError(t, png.Encode(&smallPNG, image.NewRGBA(image.Rect(0, 0, 384, 216))))

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(smallPNG.Bytes())
	}))
	defer mediaServer.Close()
	defer relaycommon.SetReferenceImageProbeClientForTest(mediaServer.Client())()

	arkServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("Action")
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			u, _ := body["URL"].(string)
			if strings.HasSuffix(u, "/img5-small.png") {
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-small-5"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-ok"}}`)
		case "GetAsset":
			id, _ := body["Id"].(string)
			if id == "asset-small-5" {
				// Simulate BytePlus GetAsset returning bare Status=Failed without Message
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-small-5","Status":"Failed"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`","Status":"Active"}}`)
		case "DeleteAsset":
			_, _ = io.WriteString(w, `{"Result":{}}`)
		default:
			t.Fatalf("unexpected action %s", action)
		}
	}))
	defer arkServer.Close()

	c, info, adaptor := newArkAssetTestContext(t, arkServer.URL)
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"` + mediaServer.URL + `/img1.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"` + mediaServer.URL + `/img2.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"` + mediaServer.URL + `/img3.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"` + mediaServer.URL + `/img4.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"` + mediaServer.URL + `/img5-small.png"}}` +
		`]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.Nil(t, resp)
	var preSend *service.VideoSubmitPreSendError
	require.ErrorAs(t, err, &preSend)
	require.Equal(t,
		"第 5 张参考图（@图片5）高度不符合要求（当前为 384×216 像素，高度需在 300–6000 像素之间），本次未扣费，请调整该素材尺寸或更换后重试",
		err.Error(),
	)
	require.Contains(t, c.GetString(service.VideoProviderDiagnosticKey), "reference image #5")
	require.Contains(t, c.GetString(service.VideoProviderDiagnosticKey), "384x216")
	require.NotContains(t, strings.ToLower(err.Error()), "http", "public FailReason must never contain 'http' or ToPublicOpenAIVideo will drop Error")

	// Verify Global market receives English slot + dimension copy.
	cGlobal, infoGlobal, adaptorGlobal := newArkAssetTestContext(t, arkServer.URL)
	infoGlobal.WalletMarket = model.WalletMarketGlobal
	_, errGlobal := adaptorGlobal.DoRequest(cGlobal, infoGlobal, strings.NewReader(wire))
	require.Error(t, errGlobal)
	require.Equal(t,
		"Reference image #5 (@image5) height is outside the allowed range (current 384x216 px, required 300–6000 px); no video generation was submitted",
		errGlobal.Error(),
	)
}

func TestNormalizeTaskPublicErrorSanitizesJSONAndBalanceLeaks(t *testing.T) {
	msg, code := relaycommon.NormalizeTaskPublicError(`{"error":{"message":"创建视频连接失败: 当前余额较低，为避免影响您的使用体验，请充值后再试","type":"new_api_error"}}`, "")
	require.Equal(t, "当前视频生成通道繁忙，本次未扣费，请稍后重试", msg)
	require.Equal(t, "upstream_crowded", code)

	msg, code = relaycommon.NormalizeTaskPublicError(`{"error":{"code":"RequestLimitExceeded","message":"Request failed because it has reached the maximum concurrency limit of current model, please reduce concurrency and try again. Request id: 021793617226467"}}`, "")
	require.Equal(t, "当前视频生成通道繁忙，本次未扣费，请稍后重试", msg)
	require.Equal(t, "upstream_crowded", code)

	msg, code = relaycommon.NormalizeTaskPublicError(`{"error":{"code":"InvalidParameter","message":"The request failed because the input media cannot be processed: [Failed to download media. Please check if the URL is accessible and try again.]: context deadline exceeded. Request id: 021793617339972"}}`, "")
	require.Equal(t, "上游拉取参考素材超时，本次未扣费，请直接重试", msg)
	require.Equal(t, "media_download_timeout", code)

	msg, code = relaycommon.NormalizeTaskPublicError(`{"error":{"code":"InvalidParameter","message":"The request failed because the input media cannot be processed: [Height must be between 300px and 6000px.]. Request id: 021793617843691"}}`, "")
	require.Equal(t, "The request failed because the input media cannot be processed: [Height must be between 300px and 6000px.]", msg)
	require.Equal(t, "InvalidParameter", code)
}

func TestArkAssetsConcurrentSameURLDeduplicatesViaSingleflight(t *testing.T) {
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			_, _ = io.WriteString(w, `{"id":"cgt-concurrent"}`)
			return
		}
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-shared","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			createCalls.Add(1)
			time.Sleep(30 * time.Millisecond)
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-singleflight-1"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-singleflight-1","Status":"Active"}}`)
		}
	}))
	defer server.Close()

	_, baseInfo, _ := newArkAssetTestContext(t, server.URL)
	var wg sync.WaitGroup
	wg.Add(4)
	for i := 0; i < 4; i++ {
		i := i
		go func() {
			defer wg.Done()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
			infoCopy := *baseInfo
			metaCopy := *baseInfo.ChannelMeta
			infoCopy.ChannelMeta = &metaCopy
			adaptor := &TaskAdaptor{}
			adaptor.Init(&infoCopy)
			wire := `{"model":"dreamina-seedance-2-5-260628","content":[{"type":"image_url","image_url":{"url":"https://cos.example.com/shared.png?X-Amz-Signature=sig` + string(rune('0'+i)) + `"}}]}`
			resp, err := adaptor.DoRequest(c, &infoCopy, strings.NewReader(wire))
			require.NoError(t, err)
			_ = resp.Body.Close()
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), createCalls.Load(), "4 concurrent requests for the same normalized URL must deduplicate into 1 CreateAsset")
}

func TestArkAssetsBridgesCOSWhenErrorCodeIsInvalidParameterNotDownloadFailed(t *testing.T) {
	oldBridge := arkAssetOverseasBridgeURL
	var bridgeCalls int
	arkAssetOverseasBridgeURL = func(_ context.Context, sourceURL string) (string, error) {
		bridgeCalls++
		if strings.Contains(sourceURL, ".cos.ap-guangzhou.myqcloud.com/") {
			return "https://images.beefapi.com/o/token-bridged-ip/file.jpg", nil
		}
		return "", nil
	}
	t.Cleanup(func() { arkAssetOverseasBridgeURL = oldBridge })

	var createURLs []string
	var videoCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			videoCount++
			_, _ = io.WriteString(w, `{"id":"cgt-invalidparam-bridged-ok"}`)
			return
		}
		action := r.URL.Query().Get("Action")
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			u, _ := body["URL"].(string)
			createURLs = append(createURLs, u)
			if strings.Contains(u, ".cos.ap-guangzhou.myqcloud.com/") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter","Message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=tos: read body err:context deadline exceeded"}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-bridged-ip"}}`)
		case "GetAsset":
			id, _ := body["Id"].(string)
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`","Status":"Active"}}`)
		default:
			t.Fatalf("unexpected action %s", action)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/c80912b95891b25c7b085d34b502bf6c?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, 1, bridgeCalls, "InvalidParameter + TOS read body deadline exceeded must trigger COS->R2 bridge")
	require.Equal(t, []string{
		"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/c80912b95891b25c7b085d34b502bf6c?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1",
		"https://images.beefapi.com/o/token-bridged-ip/file.jpg",
	}, createURLs)
	require.Equal(t, 1, videoCount)
}

func TestArkAssetsCachedBridge502EvictsCacheAndFallsBackToCOS(t *testing.T) {
	cosURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/a80912b95891b25c7b085d34b502bf6c?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"
	r2URL := "https://media.beeftv.app/o/AQHtg8EdF4vIAaGkKzCyFlbhAAAAAGsO7wAB.k1.deadbeef/file.png"

	oldLookup := arkAssetLookupCachedOverseasURL
	oldInvalidate := arkAssetInvalidateOverseasCache
	oldBridge := arkAssetOverseasBridgeURL
	var evicted []string
	arkAssetLookupCachedOverseasURL = func(_ context.Context, raw string) (string, bool) {
		if raw == cosURL {
			return r2URL, true
		}
		return "", false
	}
	arkAssetInvalidateOverseasCache = func(raw string) {
		evicted = append(evicted, raw)
	}
	arkAssetOverseasBridgeURL = func(_ context.Context, _ string) (string, error) {
		t.Fatal("cached 502 fallback should retry original COS URL, not re-bridge")
		return "", nil
	}
	t.Cleanup(func() {
		arkAssetLookupCachedOverseasURL = oldLookup
		arkAssetInvalidateOverseasCache = oldInvalidate
		arkAssetOverseasBridgeURL = oldBridge
	})

	var createURLs []string
	var videoCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			videoCount++
			_, _ = io.WriteString(w, `{"id":"cgt-cached-502-recovered-cos"}`)
			return
		}
		action := r.URL.Query().Get("Action")
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			u, _ := body["URL"].(string)
			createURLs = append(createURLs, u)
			if u == r2URL {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.DownloadFailed","Message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=fetch object return status code: 502"}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-cos-fallback"}}`)
		case "GetAsset":
			id, _ := body["Id"].(string)
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`","Status":"Active"}}`)
		default:
			t.Fatalf("unexpected action %s", action)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + cosURL + `"}}]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, []string{cosURL}, evicted)
	require.Equal(t, []string{r2URL, cosURL}, createURLs)
	require.Equal(t, 1, videoCount)
}

func TestArkAssetsAsyncGetAssetDownloadTimeoutBridgesCOSToR2AndRetries(t *testing.T) {
	oldBridge := arkAssetOverseasBridgeURL
	var bridgeCalls int
	arkAssetOverseasBridgeURL = func(_ context.Context, sourceURL string) (string, error) {
		bridgeCalls++
		if strings.Contains(sourceURL, ".cos.ap-guangzhou.myqcloud.com/") {
			return "https://images.beefapi.com/o/token-async-bridged/file.jpg", nil
		}
		return "", nil
	}
	t.Cleanup(func() { arkAssetOverseasBridgeURL = oldBridge })

	var createURLs []string
	var deletedIDs []string
	var videoCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			videoCount++
			_, _ = io.WriteString(w, `{"id":"cgt-async-bridged-ok"}`)
			return
		}
		action := r.URL.Query().Get("Action")
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			u, _ := body["URL"].(string)
			createURLs = append(createURLs, u)
			if strings.Contains(u, ".cos.ap-guangzhou.myqcloud.com/") {
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-async-cos-1"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"asset-async-r2-2"}}`)
		case "GetAsset":
			id, _ := body["Id"].(string)
			if id == "asset-async-cos-1" {
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-async-cos-1","Status":"Failed","Message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error: Message=tos: read body err:context deadline exceeded"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`","Status":"Active"}}`)
		case "DeleteAsset":
			deletedIDs = append(deletedIDs, body["Id"].(string))
			_, _ = io.WriteString(w, `{"Result":{}}`)
		default:
			t.Fatalf("unexpected action %s", action)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	wire1 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/d91023ca6902c36d8c196e45c613cf7d?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire1))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, 1, bridgeCalls)
	require.Equal(t, []string{"asset-async-cos-1"}, deletedIDs)
	require.Equal(t, []string{
		"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/d91023ca6902c36d8c196e45c613cf7d?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1",
		"https://images.beefapi.com/o/token-async-bridged/file.jpg",
	}, createURLs)
	require.Equal(t, 1, videoCount)

	// Re-using the same COS object with a new presignature must hit Layer-1 cache.
	wire2 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/d91023ca6902c36d8c196e45c613cf7d?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig2"}}]}`
	resp2, err := adaptor.DoRequest(c, info, strings.NewReader(wire2))
	require.NoError(t, err)
	_ = resp2.Body.Close()
	require.Equal(t, 1, bridgeCalls)
	require.Len(t, createURLs, 2)
	require.Equal(t, 2, videoCount)
}

func TestArkAssetsMultiReferenceConcurrentRegistrationSpeedupAndLowestSlotError(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/contents/generations/tasks" {
			_, _ = io.WriteString(w, `{"id":"cgt-5ref-ok"}`)
			return
		}
		action := r.URL.Query().Get("Action")
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch action {
		case "ListAssetGroups":
			_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
		case "CreateAsset":
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(40 * time.Millisecond)
			inFlight.Add(-1)
			u, _ := body["URL"].(string)
			id := "asset-" + u[strings.LastIndex(u, "/")+1:]
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`"}}`)
		case "GetAsset":
			id, _ := body["Id"].(string)
			_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`","Status":"Active"}}`)
		default:
			t.Fatalf("unexpected action %s", action)
		}
	}))
	defer server.Close()

	c, info, adaptor := newArkAssetTestContext(t, server.URL)
	wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref1.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref2.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref3.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref4.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref5.png"}}` +
		`]}`
	resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.GreaterOrEqual(t, maxInFlight.Load(), int32(2), "multiple cold reference images must register concurrently instead of sequentially")
}

func TestArkAssetsWarmR2CacheAndPerSlotAndRPCTimeoutRecovery(t *testing.T) {
	t.Run("warm R2 cache skips cold COS timeout while preserving COS cache identity", func(t *testing.T) {
		oldLookup := arkAssetLookupCachedOverseasURL
		oldBridge := arkAssetOverseasBridgeURL
		var lookupCalls, bridgeCalls int
		arkAssetLookupCachedOverseasURL = func(_ context.Context, sourceURL string) (string, bool) {
			lookupCalls++
			if strings.Contains(sourceURL, ".cos.ap-guangzhou.myqcloud.com/") {
				return "https://images.beefapi.com/o/warm-r2-token/file.jpg", true
			}
			return "", false
		}
		arkAssetOverseasBridgeURL = func(_ context.Context, _ string) (string, error) {
			bridgeCalls++
			return "", nil
		}
		t.Cleanup(func() {
			arkAssetLookupCachedOverseasURL = oldLookup
			arkAssetOverseasBridgeURL = oldBridge
		})

		var createURLs []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				_, _ = io.WriteString(w, `{"id":"cgt-warm-ok"}`)
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "CreateAsset":
				createURLs = append(createURLs, body["URL"].(string))
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-warm-1"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-warm-1","Status":"Active"}}`)
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		wire1 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/e1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire1))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, 1, lookupCalls)
		require.Equal(t, 0, bridgeCalls)
		require.Equal(t, []string{"https://images.beefapi.com/o/warm-r2-token/file.jpg"}, createURLs)

		// Second call with new COS signature must hit Layer-1 Ark cache directly.
		wire2 := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/e1234567890abcdef1234567890abcde?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig2"}}]}`
		resp2, err := adaptor.DoRequest(c, info, strings.NewReader(wire2))
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, 1, lookupCalls)
		require.Len(t, createURLs, 1)
	})

	t.Run("per-RPC timeout recovers hung CreateAsset and bridges COS to R2", func(t *testing.T) {
		oldRPC := arkAssetRPCTimeout
		oldBridge := arkAssetOverseasBridgeURL
		arkAssetRPCTimeout = 60 * time.Millisecond
		var bridgeCalls atomic.Int32
		arkAssetOverseasBridgeURL = func(_ context.Context, sourceURL string) (string, error) {
			bridgeCalls.Add(1)
			if strings.Contains(sourceURL, ".cos.ap-guangzhou.myqcloud.com/") {
				return "https://images.beefapi.com/o/rpc-timeout-bridged/file.jpg", nil
			}
			return "", nil
		}
		t.Cleanup(func() {
			arkAssetRPCTimeout = oldRPC
			arkAssetOverseasBridgeURL = oldBridge
		})

		var mu sync.Mutex
		var createURLs []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				_, _ = io.WriteString(w, `{"id":"cgt-rpc-ok"}`)
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "CreateAsset":
				u := body["URL"].(string)
				mu.Lock()
				createURLs = append(createURLs, u)
				mu.Unlock()
				if strings.Contains(u, ".cos.ap-guangzhou.myqcloud.com/") {
					select {
					case <-time.After(300 * time.Millisecond):
					case <-r.Context().Done():
					}
					return
				}
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-rpc-recovered"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-rpc-recovered","Status":"Active"}}`)
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/f2345678901bcdef12345678901bcdef?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, int32(1), bridgeCalls.Load())
		mu.Lock()
		gotURLs := append([]string(nil), createURLs...)
		mu.Unlock()
		require.Equal(t, []string{
			"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/f2345678901bcdef12345678901bcdef?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1",
			"https://images.beefapi.com/o/rpc-timeout-bridged/file.jpg",
		}, gotURLs)
	})

	t.Run("concurrent multi-ref failures attribute deterministic lowest slot", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "CreateAsset":
				u := body["URL"].(string)
				if strings.HasSuffix(u, "/ref2-bad.png") {
					time.Sleep(40 * time.Millisecond)
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.DownloadFailed","Message":"status 404 Not Found"}}}`)
					return
				}
				if strings.HasSuffix(u, "/ref5-bad.png") {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.DownloadFailed","Message":"status 404 Not Found"}}}`)
					return
				}
				id := "asset-" + u[strings.LastIndex(u, "/")+1:]
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref1.png"}},` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref2-bad.png"}},` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref3.png"}},` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref4.png"}},` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/ref5-bad.png"}}` +
			`]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.Nil(t, resp)
		require.Error(t, err)
		require.Contains(t, err.Error(), "@图片2", "must deterministically report lowest failing slot #2 even when #5 fails earlier")
	})

	t.Run("concurrent cold account requests create asset group only once via singleflight", func(t *testing.T) {
		var listCalls, createGroupCalls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				_, _ = io.WriteString(w, `{"id":"cgt-cold-group-ok"}`)
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				listCalls.Add(1)
				time.Sleep(25 * time.Millisecond)
				_, _ = io.WriteString(w, `{"Result":{"Items":[]}}`)
			case "CreateAssetGroup":
				createGroupCalls.Add(1)
				time.Sleep(25 * time.Millisecond)
				_, _ = io.WriteString(w, `{"Result":{"Id":"group-cold-single"}}`)
			case "CreateAsset":
				require.Equal(t, "group-cold-single", body["GroupId"])
				u := body["URL"].(string)
				id := "asset-" + u[strings.LastIndex(u, "/")+1:]
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
			}
		}))
		defer server.Close()

		_, baseInfo, _ := newArkAssetTestContext(t, server.URL)
		var wg sync.WaitGroup
		wg.Add(4)
		for i := 0; i < 4; i++ {
			i := i
			go func() {
				defer wg.Done()
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
				infoCopy := *baseInfo
				metaCopy := *baseInfo.ChannelMeta
				infoCopy.ChannelMeta = &metaCopy
				adaptor := &TaskAdaptor{}
				adaptor.Init(&infoCopy)
				wire := `{"model":"dreamina-seedance-2-5-260628","content":[{"type":"image_url","image_url":{"url":"https://cos.example.com/cold-` + string(rune('a'+i)) + `.png"}}]}`
				resp, err := adaptor.DoRequest(c, &infoCopy, strings.NewReader(wire))
				require.NoError(t, err)
				_ = resp.Body.Close()
			}()
		}
		wg.Wait()
		require.Equal(t, int32(1), listCalls.Load(), "cold concurrent requests must deduplicate ListAssetGroups")
		require.Equal(t, int32(1), createGroupCalls.Load(), "cold concurrent requests must create only one asset group")
	})

	t.Run("unified preparation budget bounds total multi-ref wait", func(t *testing.T) {
		oldPrep := arkAssetPrepTimeout
		arkAssetPrepTimeout = 90 * time.Millisecond
		t.Cleanup(func() { arkAssetPrepTimeout = oldPrep })

		stopCh := make(chan struct{})
		var stopOnce sync.Once
		stop := func() { stopOnce.Do(func() { close(stopCh) }) }
		var videoSubmitted atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				videoSubmitted.Store(true)
				_, _ = io.WriteString(w, `{"id":"should-not-submit"}`)
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "CreateAsset":
				select {
				case <-time.After(70 * time.Millisecond):
				case <-stopCh:
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter","Message":"aborted"}}}`)
					return
				case <-r.Context().Done():
					return
				}
				u := body["URL"].(string)
				id := "asset-" + u[strings.LastIndex(u, "/")+1:]
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`"}}`)
			case "GetAsset":
				select {
				case <-stopCh:
					_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Failed"}}`)
				default:
					_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
				}
			case "DeleteAsset":
				_, _ = io.WriteString(w, `{"Result":{}}`)
			}
		}))
		defer func() {
			stop()
			// Wait past the short 90ms singleflight deadline so no detached
			// background flight outlives this subtest into cleanup.
			time.Sleep(110 * time.Millisecond)
			server.Close()
		}()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		wire := `{"model":"dreamina-seedance-2-0-fast-260128","content":[` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/slow1.png"}},` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/slow2.png"}},` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/slow3.png"}},` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/slow4.png"}},` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/slow5.png"}}` +
			`]}`
		start := time.Now()
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		elapsed := time.Since(start)
		stop()
		require.Nil(t, resp)
		var preSend *service.VideoSubmitPreSendError
		require.ErrorAs(t, err, &preSend)
		require.False(t, videoSubmitted.Load())
		require.Less(t, elapsed, 250*time.Millisecond, "5 slow refs must respect unified prep deadline rather than stacking per-slot timeouts")
	})
}

func TestArkAssetsRemoteOrphanReclaimAndWriteQPMHandling(t *testing.T) {
	t.Run("concurrent QuotaSharedPoolExceeded reclaims oldest remote beefapi orphans via singleflight and skips foreign/processing assets", func(t *testing.T) {
		oldBatch := arkAssetRemoteReclaimBatch
		oldCool := arkAssetRemoteReclaimCooldown
		arkAssetRemoteReclaimBatch = 2
		arkAssetRemoteReclaimCooldown = time.Minute
		t.Cleanup(func() {
			arkAssetRemoteReclaimBatch = oldBatch
			arkAssetRemoteReclaimCooldown = oldCool
		})

		var mu sync.Mutex
		var listAssetsCalls int
		var deletedIDs []string
		var quotaHits atomic.Int32
		var poolFreed atomic.Bool
		bothHitQuota := make(chan struct{})
		var closeOnce sync.Once

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				_, _ = io.WriteString(w, `{"id":"cgt-reclaimed-ok"}`)
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-shared-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "ListAssets":
				require.Equal(t, "CreateTime", body["SortBy"])
				require.Equal(t, "Asc", body["SortOrder"])
				filter, _ := body["Filter"].(map[string]any)
				require.Nil(t, filter["GroupId"], "ListAssets must use plural Filter.GroupIds instead of ignored singular Filter.GroupId")
				require.Equal(t, []any{"group-shared-1"}, filter["GroupIds"])
				require.Equal(t, "AIGC", filter["GroupType"])
				mu.Lock()
				listAssetsCalls++
				mu.Unlock()
				// Wait briefly so both workers hit QuotaSharedPoolExceeded and join the same singleflight.
				select {
				case <-bothHitQuota:
				case <-time.After(150 * time.Millisecond):
				}
				time.Sleep(15 * time.Millisecond)
				_, _ = io.WriteString(w, `{"Result":{"TotalCount":4273,"Items":[`+
					`{"Id":"asset-processing-skip","GroupId":"group-shared-1","Name":"beefapi-image-0001","Status":"Processing","CreateTime":"2026-11-01T01:00:00Z"},`+
					`{"Id":"asset-other-group-skip","GroupId":"group-other","Name":"beefapi-image-0002","Status":"Active","CreateTime":"2026-11-01T01:10:00Z"},`+
					`{"Id":"asset-foreign-name-skip","GroupId":"group-shared-1","Name":"manual-console-asset","Status":"Active","CreateTime":"2026-11-01T01:20:00Z"},`+
					`{"Id":"asset-unnamed-skip","GroupId":"group-shared-1","Status":"Active","CreateTime":"2026-11-01T01:30:00Z"},`+
					`{"Id":"asset-orphan-1","GroupId":"group-shared-1","Name":"beefapi-image-0003","Status":"Active","CreateTime":"2026-11-01T02:00:00Z"},`+
					`{"Id":"asset-orphan-2","GroupId":"group-shared-1","Name":"beefapi-image-0004","Status":"Active","CreateTime":"2026-11-01T03:00:00Z"},`+
					`{"Id":"asset-orphan-3","GroupId":"group-shared-1","Name":"beefapi-image-0005","Status":"Active","CreateTime":"2026-11-01T04:00:00Z"}`+
					`]}}`)
			case "DeleteAsset":
				id := body["Id"].(string)
				mu.Lock()
				deletedIDs = append(deletedIDs, id)
				if len(deletedIDs) >= 2 {
					poolFreed.Store(true)
				}
				mu.Unlock()
				_, _ = io.WriteString(w, `{"Result":{}}`)
			case "CreateAsset":
				if !poolFreed.Load() {
					if quotaHits.Add(1) >= 2 {
						closeOnce.Do(func() { close(bothHitQuota) })
					}
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"QuotaSharedPoolExceeded","Message":"Asset quota exceeded: the shared pool for projects without explicit allocation is full."}}}`)
					return
				}
				u := body["URL"].(string)
				id := "asset-" + u[strings.LastIndex(u, "/")+1:]
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
			default:
				t.Fatalf("unexpected action %s", r.URL.Query().Get("Action"))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		require.True(t, ok)
		// Pre-resolve Skip policy so both workers hit CreateAsset concurrently rather than serializing on acquireSkipProbe.
		globalArkAssetRegistry.mu.Lock()
		globalArkAssetRegistry.ensureAccountLocked(cfg.accountScopeKey()).skipPolicy = arkSkipSupported
		globalArkAssetRegistry.mu.Unlock()

		wire := `{"model":"dreamina-seedance-2-0-mini-260615","content":[` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/new1.png"}},` +
			`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/new2.png"}}` +
			`]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		_ = resp.Body.Close()

		mu.Lock()
		gotListCalls := listAssetsCalls
		gotDeleted := append([]string(nil), deletedIDs...)
		mu.Unlock()
		require.GreaterOrEqual(t, quotaHits.Load(), int32(2), "both concurrent workers must hit QuotaSharedPoolExceeded")
		require.Equal(t, 1, gotListCalls, "concurrent workers hitting QuotaSharedPoolExceeded must deduplicate ListAssets via singleflight")
		require.Equal(t, []string{"asset-orphan-1", "asset-orphan-2"}, gotDeleted, "must skip Processing, wrong-group, foreign-named, and unnamed assets")
	})

	t.Run("warm LRU reclaims remote orphans first without evicting hot cached assets and falls back to local LRU only when remote has none", func(t *testing.T) {
		oldBatch := arkAssetRemoteReclaimBatch
		arkAssetRemoteReclaimBatch = 2
		t.Cleanup(func() { arkAssetRemoteReclaimBatch = oldBatch })

		var mu sync.Mutex
		var deletedIDs []string
		var remoteFreed atomic.Bool

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				_, _ = io.WriteString(w, `{"id":"cgt-warm-reclaimed-ok"}`)
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-warm-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "ListAssets":
				_, _ = io.WriteString(w, `{"Result":{"TotalCount":4273,"Items":[`+
					`{"Id":"asset-live-hot","GroupId":"group-warm-1","Name":"beefapi-image-hot1","Status":"Active","CreateTime":"2026-12-02T01:00:00Z"},`+
					`{"Id":"asset-local-oldest","GroupId":"group-warm-1","Name":"beefapi-image-hot0","Status":"Active","CreateTime":"2026-12-02T00:50:00Z"},`+
					`{"Id":"asset-remote-old-1","GroupId":"group-warm-1","Name":"beefapi-image-old1","Status":"Active","CreateTime":"2026-11-01T02:00:00Z"}`+
					`]}}`)
			case "DeleteAsset":
				id := body["Id"].(string)
				mu.Lock()
				deletedIDs = append(deletedIDs, id)
				mu.Unlock()
				if id == "asset-remote-old-1" {
					remoteFreed.Store(true)
				}
				_, _ = io.WriteString(w, `{"Result":{}}`)
			case "CreateAsset":
				if !remoteFreed.Load() {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"QuotaSharedPoolExceeded","Message":"Asset quota exceeded: the shared pool for projects without explicit allocation is full."}}}`)
					return
				}
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-created-after-remote"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
			default:
				t.Fatalf("unexpected action %s", r.URL.Query().Get("Action"))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		require.True(t, ok)
		scopeKey := cfg.accountScopeKey()
		globalArkAssetRegistry.putAsset(scopeKey, "Image\x00https://cos.example.com/lru-oldest.png", "asset-local-oldest", 10, arkAssetNow())
		globalArkAssetRegistry.putAsset(scopeKey, "Image\x00https://cos.example.com/live-hot.png", "asset-live-hot", 10, arkAssetNow())

		wire := `{"model":"dreamina-seedance-2-0-mini-260615","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/brand-new.png"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		_ = resp.Body.Close()

		mu.Lock()
		gotDeleted := append([]string(nil), deletedIDs...)
		mu.Unlock()
		require.Equal(t, []string{"asset-remote-old-1"}, gotDeleted, "must reclaim remote orphan first without evicting hot local LRU entries")
		_, stillCachedOldest := globalArkAssetRegistry.getAsset(scopeKey, "Image\x00https://cos.example.com/lru-oldest.png", arkAssetNow())
		_, stillCachedHot := globalArkAssetRegistry.getAsset(scopeKey, "Image\x00https://cos.example.com/live-hot.png", arkAssetNow())
		require.True(t, stillCachedOldest)
		require.True(t, stillCachedHot)
	})

	t.Run("QuotaWriteQPMExceeded retries with backoff without evicting LRU or calling DeleteAsset and surfaces crowded copy on exhaustion", func(t *testing.T) {
		oldSpacing := arkAssetQPMMinSpacing
		arkAssetQPMMinSpacing = time.Millisecond
		t.Cleanup(func() { arkAssetQPMMinSpacing = oldSpacing })

		var createAttempts, deleteCalls, listAssetsCalls atomic.Int32
		var failAlways atomic.Bool

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				_, _ = io.WriteString(w, `{"id":"cgt-qpm-recovered"}`)
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-qpm","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "ListAssets":
				listAssetsCalls.Add(1)
				_, _ = io.WriteString(w, `{"Result":{"Items":[]}}`)
			case "DeleteAsset":
				deleteCalls.Add(1)
				_, _ = io.WriteString(w, `{"Result":{}}`)
			case "CreateAsset":
				attempt := createAttempts.Add(1)
				if failAlways.Load() || attempt <= 2 {
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later."}}}`)
					return
				}
				_, _ = io.WriteString(w, `{"Result":{"Id":"asset-qpm-ok"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		require.True(t, ok)
		scopeKey := cfg.accountScopeKey()
		globalArkAssetRegistry.putAsset(scopeKey, "Image\x00https://cos.example.com/keep-me.png", "asset-keep-me", 10, arkAssetNow())

		// 1. Transient QPM succeeds on 3rd attempt without touching local LRU or remote cleanup.
		wire1 := `{"model":"dreamina-seedance-2-0-mini-260615","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/qpm1.png"}}]}`
		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire1))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, int32(3), createAttempts.Load())
		require.Equal(t, int32(0), deleteCalls.Load(), "QuotaWriteQPMExceeded must never trigger DeleteAsset")
		require.Equal(t, int32(0), listAssetsCalls.Load(), "QuotaWriteQPMExceeded must never trigger ListAssets")
		cachedID, ok := globalArkAssetRegistry.getAsset(scopeKey, "Image\x00https://cos.example.com/keep-me.png", arkAssetNow())
		require.True(t, ok)
		require.Equal(t, "asset-keep-me", cachedID)

		// 2. Persistent QPM exhaustion on portrait models (no direct-URL fallback)
		// surfaces channel-busy copy instead of blaming @图片1.
		failAlways.Store(true)
		c2, info2, adaptor2 := newArkAssetTestContext(t, server.URL)
		info2.OriginModelName = "seedance-2.0-portrait"
		wire2 := `{"model":"dreamina-seedance-2-0-mini-260615","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/qpm2.png"}}]}`
		resp2, err2 := adaptor2.DoRequest(c2, info2, strings.NewReader(wire2))
		require.Nil(t, resp2)
		var preSend *service.VideoSubmitPreSendError
		require.ErrorAs(t, err2, &preSend)
		require.Equal(t, relaycommon.CrowdedTaskPublicMessage, err2.Error())
		require.NotContains(t, err2.Error(), "@图片1")
		require.Contains(t, c2.GetString(service.VideoProviderDiagnosticKey), "QuotaWriteQPMExceeded")
	})

	t.Run("remote reclaim stops on DeleteAsset rate limit or consecutive errors and enforces cooldown", func(t *testing.T) {
		oldBatch := arkAssetRemoteReclaimBatch
		oldCool := arkAssetRemoteReclaimCooldown
		oldSpacing := arkAssetQPMMinSpacing
		arkAssetRemoteReclaimBatch = 5
		arkAssetRemoteReclaimCooldown = time.Minute
		arkAssetQPMMinSpacing = time.Millisecond
		t.Cleanup(func() {
			arkAssetRemoteReclaimBatch = oldBatch
			arkAssetRemoteReclaimCooldown = oldCool
			arkAssetQPMMinSpacing = oldSpacing
		})

		var listAssetsCalls, deleteCalls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-rl","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "ListAssets":
				listAssetsCalls.Add(1)
				_, _ = io.WriteString(w, `{"Result":{"TotalCount":4273,"Items":[`+
					`{"Id":"a1","GroupId":"group-rl","Name":"beefapi-image-1","Status":"Active"},`+
					`{"Id":"a2","GroupId":"group-rl","Name":"beefapi-image-2","Status":"Active"},`+
					`{"Id":"a3","GroupId":"group-rl","Name":"beefapi-image-3","Status":"Active"}`+
					`]}}`)
			case "DeleteAsset":
				deleteCalls.Add(1)
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Delete asset rate limit exceeded, please retry later."}}}`)
			case "CreateAsset":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"QuotaSharedPoolExceeded","Message":"Asset quota exceeded: the shared pool for projects without explicit allocation is full."}}}`)
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		info.OriginModelName = "seedance-2.0-portrait"
		wire := `{"model":"dreamina-seedance-2-0-mini-260615","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/rl1.png"}}]}`
		_, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.Error(t, err)
		require.Equal(t, relaycommon.CrowdedTaskPublicMessage, err.Error())
		require.Equal(t, int32(1), listAssetsCalls.Load())
		require.Equal(t, int32(1), deleteCalls.Load(), "must abort reclaim batch immediately on first DeleteAsset rate limit")

		// Second request inside cooldown window must skip ListAssets/DeleteAsset completely.
		wire2 := `{"model":"dreamina-seedance-2-0-mini-260615","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/rl2.png"}}]}`
		_, err2 := adaptor.DoRequest(c, info, strings.NewReader(wire2))
		require.Error(t, err2)
		require.Equal(t, relaycommon.CrowdedTaskPublicMessage, err2.Error())
		require.Equal(t, int32(1), listAssetsCalls.Load(), "cooldown must suppress repeated ListAssets calls")
		require.Equal(t, int32(1), deleteCalls.Load())

		// Non-rate-limit consecutive DeleteAsset errors also cap at defaultArkAssetRemoteReclaimMaxErrors (3).
		var errListCalls, errDelCalls atomic.Int32
		errServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-err","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "ListAssets":
				errListCalls.Add(1)
				_, _ = io.WriteString(w, `{"Result":{"TotalCount":50,"Items":[`+
					`{"Id":"e1","GroupId":"group-err","Name":"beefapi-image-1","Status":"Active"},`+
					`{"Id":"e2","GroupId":"group-err","Name":"beefapi-image-2","Status":"Active"},`+
					`{"Id":"e3","GroupId":"group-err","Name":"beefapi-image-3","Status":"Active"},`+
					`{"Id":"e4","GroupId":"group-err","Name":"beefapi-image-4","Status":"Active"},`+
					`{"Id":"e5","GroupId":"group-err","Name":"beefapi-image-5","Status":"Active"}`+
					`]}}`)
			case "DeleteAsset":
				errDelCalls.Add(1)
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"AccessDenied","Message":"DeleteAsset denied"}}}`)
			case "CreateAsset":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"QuotaSharedPoolExceeded","Message":"Asset quota exceeded: the shared pool for projects without explicit allocation is full."}}}`)
			}
		}))
		defer errServer.Close()

		c3, info3, adaptor3 := newArkAssetTestContext(t, errServer.URL)
		info3.OriginModelName = "seedance-2.0-portrait"
		_, err3 := adaptor3.DoRequest(c3, info3, strings.NewReader(wire))
		require.Error(t, err3)
		require.Equal(t, int32(1), errListCalls.Load())
		require.Equal(t, int32(defaultArkAssetRemoteReclaimMaxErrors), errDelCalls.Load(), "must abort after 3 consecutive DeleteAsset errors")
	})
}
