package relay

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHostInlineVideoSubmitPayloadMediaAcrossProtocols(t *testing.T) {
	oldReady, oldImg, oldMedia := videoInlineStorageReady, videoInlineImageHoster, videoInlineMediaHoster
	t.Cleanup(func() {
		videoInlineStorageReady = oldReady
		videoInlineImageHoster = oldImg
		videoInlineMediaHoster = oldMedia
	})

	imgCalls := 0
	mediaCalls := 0
	videoInlineStorageReady = func() bool { return true }
	videoInlineImageHoster = func(ctx context.Context, value string) (string, error) {
		imgCalls++
		_, payload, _ := strings.Cut(value, ",")
		return "https://cos.example.test/img/" + strings.TrimRight(payload, "=") + ".png", nil
	}
	videoInlineMediaHoster = func(ctx context.Context, value, kind string) (string, error) {
		mediaCalls++
		_, payload, _ := strings.Cut(value, ",")
		return "https://cos.example.test/" + kind + "/" + strings.TrimRight(payload, "="), nil
	}

	t.Run("BytePlus/Doubao JSON deduplicates images and skips text prompt", func(t *testing.T) {
		imgCalls, mediaCalls = 0, 0
		in := []byte(`{"model":"dreamina-seedance-2-0-fast","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AAA="}},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAA="}},{"type":"video_url","video_url":{"url":"data:video/mp4;base64,BBB="}},{"type":"audio_url","audio_url":{"url":"data:audio/mpeg;base64,CCC="}},{"type":"text","text":"data:image/png;base64,KEEP_PROMPT_LITERAL"}]}`)
		out, err := hostInlineVideoSubmitPayloadMedia(context.Background(), in)
		require.NoError(t, err)
		require.Equal(t, 1, imgCalls, "identical inline image must be uploaded once")
		require.Equal(t, 2, mediaCalls, "video and audio must each be uploaded")
		s := string(out)
		require.Contains(t, s, `"url":"https://cos.example.test/img/AAA.png"`)
		require.Contains(t, s, `"url":"https://cos.example.test/video/BBB"`)
		require.Contains(t, s, `"url":"https://cos.example.test/audio/CCC"`)
		require.Contains(t, s, `"text":"data:image/png;base64,KEEP_PROMPT_LITERAL"`)
		require.NotContains(t, s, `"url":"data:`)
	})

	t.Run("Tencent VOD JSON hosts FileInfos and preserves SubAppId int64", func(t *testing.T) {
		imgCalls, mediaCalls = 0, 0
		in := []byte(`{"SubAppId":1900001234,"ModelName":"Seedance","FileInfos":[{"Type":"Url","Category":"Image","Url":"data:image/jpeg;base64,DDD="}],"Prompt":"scene"}`)
		out, err := hostInlineVideoSubmitPayloadMedia(context.Background(), in)
		require.NoError(t, err)
		require.Equal(t, 1, imgCalls)
		s := string(out)
		require.Contains(t, s, `"SubAppId":1900001234`)
		require.NotContains(t, s, `1.900001234e+09`)
		require.Contains(t, s, `"Url":"https://cos.example.test/img/DDD.png"`)
	})

	t.Run("fal/generic JSON arrays and flat keys are hosted uniformly", func(t *testing.T) {
		imgCalls, mediaCalls = 0, 0
		in := []byte(`{"firstFrameUrl":"data:image/png;base64,EEE=","reference_image_urls":["https://already.cos.test/1.png","data:image/webp;base64,FFF="]}`)
		out, err := hostInlineVideoSubmitPayloadMedia(context.Background(), in)
		require.NoError(t, err)
		require.Equal(t, 2, imgCalls)
		s := string(out)
		require.Contains(t, s, `"firstFrameUrl":"https://cos.example.test/img/EEE.png"`)
		require.Contains(t, s, `"https://already.cos.test/1.png"`)
		require.Contains(t, s, `"https://cos.example.test/img/FFF.png"`)
	})

	t.Run("already-URL JSON and multipart payloads pass through untouched", func(t *testing.T) {
		imgCalls, mediaCalls = 0, 0
		urlJSON := []byte(`{"content":[{"type":"image_url","image_url":{"url":"https://cos.example.test/x.png"}}]}`)
		out, err := hostInlineVideoSubmitPayloadMedia(context.Background(), urlJSON)
		require.NoError(t, err)
		require.Equal(t, urlJSON, out)
		require.Zero(t, imgCalls)

		multipart := []byte("--boundary\r\nContent-Disposition: form-data; name=\"input_reference\"; filename=\"a.png\"\r\n\r\ndata:image/png;base64,RAW\r\n--boundary--\r\n")
		out2, err := hostInlineVideoSubmitPayloadMedia(context.Background(), multipart)
		require.NoError(t, err)
		require.Equal(t, multipart, out2)
		require.Zero(t, imgCalls)
	})

	t.Run("disabled storage leaves payload untouched", func(t *testing.T) {
		videoInlineStorageReady = func() bool { return false }
		defer func() { videoInlineStorageReady = func() bool { return true } }()
		in := []byte(`{"image_url":"data:image/png;base64,GGG="}`)
		out, err := hostInlineVideoSubmitPayloadMedia(context.Background(), in)
		require.NoError(t, err)
		require.Equal(t, in, out)
	})

	t.Run("error classification separates COS 503 from bad base64 400", func(t *testing.T) {
		storageErr := &service.ReferenceStorageError{Stage: "put"}
		taskErr503 := inlineMediaHostTaskError(storageErr)
		require.Equal(t, http.StatusServiceUnavailable, taskErr503.StatusCode)
		require.Equal(t, "reference_media_storage_unavailable", taskErr503.Code)

		taskErr400 := inlineMediaHostTaskError(errors.New("invalid base64"))
		require.Equal(t, http.StatusBadRequest, taskErr400.StatusCode)
		require.Equal(t, "invalid_reference_media", taskErr400.Code)
	})

	t.Run("hoster error propagates cleanly", func(t *testing.T) {
		videoInlineImageHoster = func(ctx context.Context, value string) (string, error) {
			return "", errors.New("bad png")
		}
		_, err := hostInlineVideoSubmitPayloadMedia(context.Background(), []byte(`{"url":"data:image/png;base64,BAD"}`))
		require.Error(t, err)
		require.True(t, strings.Contains(err.Error(), "bad png"))
	})
}

func TestDeferredVideoSubmitPersistsHostedCOSURLInsteadOfBase64(t *testing.T) {
	oldReady, oldImg := videoInlineStorageReady, videoInlineImageHoster
	t.Cleanup(func() {
		videoInlineStorageReady = oldReady
		videoInlineImageHoster = oldImg
	})
	hostedURL := "https://cos.example.test/transient/image/dedup.png"
	videoInlineStorageReady = func() bool { return true }
	videoInlineImageHoster = func(ctx context.Context, value string) (string, error) {
		return hostedURL, nil
	}

	t.Cleanup(service.SetVideoCallbackSigningKeyForTest("unified-cos-signing-key"))
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://callback.example.test")

	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })

	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.SourceGroup = "seedance-2.5", "Seedance 2.5", "seedance"
	spec.Resolutions = []string{"720p"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1, Input: 1}}}
	catalog, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalog)))

	const balance = 100000000
	require.NoError(t, db.Model(&model.User{}).Where("id = 1").Update("quota", balance).Error)
	require.NoError(t, db.Model(&model.Token{}).Where("id = 2").Update("remain_quota", balance).Error)

	upstream := newFakeVideoUpstream(t)
	ch := &model.Channel{Id: 452, Type: constant.ChannelTypeDoubaoVideo, Key: "synthetic-key", BaseURL: &upstream.server.URL, Models: spec.ID, Group: "seedance", Status: 1}
	require.NoError(t, db.Create(ch).Error)

	row := &model.VideoSubmission{ID: "inline-cos-hosted", RequestHash: "inline-cos-hosted", UserID: 1, TokenID: 2, Market: "domestic", PublicTaskID: "task_inline_cos_hosted"}
	won, err := model.ClaimVideoSubmission(context.Background(), row)
	require.NoError(t, err)
	require.True(t, won)

	bigInline := "data:image/png;base64," + strings.Repeat("A", 256*1024)
	body, err := common.Marshal(map[string]any{
		"model":      spec.ID,
		"prompt":     "cube",
		"duration":   4,
		"resolution": "720p",
		"content":    []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": bigInline}}},
	})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("normalized_video_request", body)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "seedance")
	c.Set(service.VideoSubmissionContextKey, row)
	c.Set(service.VideoSubmitDeferKey, true)
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, spec.ID))

	info := &relaycommon.RelayInfo{UserId: 1, TokenId: 2, UsingGroup: "seedance", WalletMarket: "domestic", OriginModelName: spec.ID, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: row.PublicTaskID}}
	result, taskErr := RelayTaskSubmit(c, info)
	require.Nil(t, taskErr)
	require.True(t, result.Deferred)

	var plan model.VideoSubmitPlan
	require.NoError(t, db.First(&plan, result.ReservedTaskID).Error)
	require.Less(t, len(plan.Payload), 2048, "persisted video_submit_plans.payload must contain COS URL, not inline base64")
	require.Contains(t, string(plan.Payload), hostedURL)
	require.NotContains(t, string(plan.Payload), "data:image/png;base64,")
}
