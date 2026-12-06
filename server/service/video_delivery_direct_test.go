package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestVideoDeliveryPreferenceAndNormalization(t *testing.T) {
	newCtx := func(headers ...string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		for _, h := range headers {
			c.Request.Header.Add(DirectVideoDeliveryHeader, h)
		}
		return c
	}

	pref, err := VideoDeliveryPreference(newCtx())
	require.NoError(t, err)
	require.Empty(t, pref)
	require.False(t, DirectVideoDeliveryRequested(newCtx()))

	for _, raw := range []string{"direct", "DIRECT", " Direct "} {
		c := newCtx(raw)
		pref, err = VideoDeliveryPreference(c)
		require.NoError(t, err)
		require.Equal(t, VideoDeliveryPreferenceDirect, pref)
		require.True(t, DirectVideoDeliveryRequested(c))
	}

	for _, raw := range []string{"managed", "MANAGED", " managed "} {
		c := newCtx(raw)
		pref, err = VideoDeliveryPreference(c)
		require.NoError(t, err)
		require.Equal(t, VideoDeliveryPreferenceManaged, pref)
		require.False(t, DirectVideoDeliveryRequested(c))
	}

	for _, bad := range [][]string{{"origin"}, {""}, {"direct", "direct"}, {"direct", "managed"}} {
		c := newCtx(bad...)
		_, err = VideoDeliveryPreference(c)
		require.Error(t, err)
		require.False(t, DirectVideoDeliveryRequested(c))
	}

	norm, err := NormalizeVideoDeliveryOption(" DIRECT ")
	require.NoError(t, err)
	require.Equal(t, VideoDeliveryPreferenceDirect, norm)
	norm, err = NormalizeVideoDeliveryOption("managed")
	require.NoError(t, err)
	require.Equal(t, VideoDeliveryPreferenceManaged, norm)
	_, err = NormalizeVideoDeliveryOption("cos")
	require.Error(t, err)
}

func TestIsDirectVideoDeliveryModelNameAndRoute(t *testing.T) {
	for _, approved := range []string{
		"seedance-2.0-fast",
		"seedance-2.0-mini",
		"SEEDANCE-2.0-FAST",
		"dreamina-seedance-2-0-fast-260128",
		"doubao-seedance-2-0-fast-260128",
		"dreamina-seedance-2-0-mini-260615",
		"doubao-seedance-2-0-mini-260615",
	} {
		require.True(t, IsDirectVideoDeliveryModelName(approved), approved)
	}
	for _, denied := range []string{
		"",
		"seedance-2.0",
		"seedance-2.5",
		"seedance-2.0-pro",
		"seedance-1.5-pro",
		"doubao-seedance-2-0-260128",
		"veo-3.1",
		"kling-v2",
	} {
		require.False(t, IsDirectVideoDeliveryModelName(denied), denied)
	}

	makeInfo := func(chType int, baseURL, origin, upstream string) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{
			OriginModelName: origin,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       chType,
				ChannelBaseUrl:    baseURL,
				UpstreamModelName: upstream,
			},
		}
	}

	require.True(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeDoubaoVideo, "https://ark.ap-southeast.bytepluses.com/api/v3", "seedance-2.0-fast", "dreamina-seedance-2-0-fast-260128")))
	require.True(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeDoubaoVideo, "https://ark.ap-southeast.bytepluses.com/api/v3", "seedance-2.0-mini", "dreamina-seedance-2-0-mini-260615")))
	require.True(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeDoubaoVideo, "https://ark.cn-beijing.volces.com/api/v3", "seedance-2.0-fast", "doubao-seedance-2-0-fast-260128")))
	require.True(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeDoubaoVideo, "https://ark.ap-southeast.bytepluses.com/api/v3", "seedance-2.0-fast", "ep-20260401123456-abcde")))
	require.True(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeDoubaoVideo, "", "seedance-2.0-mini", "")))

	// Non-official base URLs, non-Doubao channel types, unapproved models, and mismatched upstream families are excluded.
	require.False(t, IsDirectVideoDeliveryRoute(nil))
	require.False(t, IsDirectVideoDeliveryRoute(&relaycommon.RelayInfo{}))
	require.False(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeDoubaoVideo, "https://proxy.example/v1", "seedance-2.0-mini", "seedance-2.0-mini")))
	require.False(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeTencent, "https://vod.tencentcloudapi.com", "seedance-2.0-fast", "seedance-2.0-fast")))
	require.False(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeDoubaoVideo, "https://ark.ap-southeast.bytepluses.com/api/v3", "seedance-2.0", "dreamina-seedance-2-0-260128")))
	require.False(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeDoubaoVideo, "https://ark.ap-southeast.bytepluses.com/api/v3", "seedance-2.5", "dreamina-seedance-2-5-260628")))
	require.False(t, IsDirectVideoDeliveryRoute(makeInfo(constant.ChannelTypeDoubaoVideo, "https://ark.ap-southeast.bytepluses.com/api/v3", "seedance-2.0-fast", "dreamina-seedance-2-0-260128")))
}

func TestIsDirectUpstreamVideoURLAndDirectUpstreamVideoURL(t *testing.T) {
	t.Cleanup(SetCOSVideoStoreForTest(&COSVideoStore{bucket: "beeftv-private-1250000000"}))
	prevObj := cosObjectStore
	cosObjectStore = &COSObjectStore{R2ObjectStore: &R2ObjectStore{bucket: "beeftv-ref-1250000000"}}
	t.Cleanup(func() { cosObjectStore = prevObj })

	validURL := "https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/video-abc.mp4?X-Tos-Expires=86400"
	require.True(t, IsDirectUpstreamVideoURL(validURL))

	for _, bad := range []string{
		"",
		"http://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/video.mp4",
		"https://127.0.0.1/video.mp4",
		"https://169.254.169.254/latest/meta-data",
		"https://internal.local/video.mp4",
		"https://user:pass@ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/video.mp4",
		"https://beeftv.cn/v1/videos/task_1/content",
		"https://alias.example/v1/videos/task_1/content",
		"https://alias.example/v1/images/proxy?t=v2.abc",
		"https://beeftv-private-1250000000.cos.ap-guangzhou.myqcloud.com/transient/video/v1/abc",
		"https://beeftv-ref-1250000000.cos.ap-guangzhou.myqcloud.com/transient/video/v1/abc",
	} {
		require.False(t, IsDirectUpstreamVideoURL(bad), bad)
	}

	task := &model.Task{
		TaskID:   "task_direct_1",
		Platform: model.DoubaoVideoTaskPlatform(),
		Status:   model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			DirectVideoDelivery: true,
			ResultURL:           validURL,
		},
	}
	require.Equal(t, validURL, DirectUpstreamVideoURL(task))

	notSuccess := *task
	notSuccess.Status = model.TaskStatusInProgress
	require.Empty(t, DirectUpstreamVideoURL(&notSuccess))

	notDirect := *task
	notDirect.PrivateData.DirectVideoDelivery = false
	require.Empty(t, DirectUpstreamVideoURL(&notDirect))

	deleted := *task
	deleted.Properties.Deleted = true
	require.Empty(t, DirectUpstreamVideoURL(&deleted))

	external := *task
	external.PrivateData.ExternalVideoOutput = true
	require.Empty(t, DirectUpstreamVideoURL(&external))

	withKey := *task
	withKey.PrivateData.Key = "sk-upstream-secret"
	withKey.PrivateData.ResultURL = "https://cdn.example/video.mp4?key=sk-upstream-secret"
	require.Empty(t, DirectUpstreamVideoURL(&withKey))
}

func TestApplyVideoDeliveryResponseDirectDelivery(t *testing.T) {
	const directURL = "https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/direct-fast.mp4?X-Tos-Expires=86400"

	// 1. Settled direct task projects official URL with metadata.delivery="direct".
	task := videoDeliveryTestTask(t, directURL)
	task.PrivateData.DirectVideoDelivery = true
	task.PrivateData.VideoDeliveryState = ""
	task.PrivateData.ResultURL = directURL
	body, err := ApplyVideoDeliveryResponse([]byte(`{"status":"completed","metadata":{"delivery_status":"pending"}}`), task, "https://beeftv.cn/v1")
	require.NoError(t, err)
	var out dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusCompleted, out.Status)
	require.Equal(t, directURL, gjson.GetBytes(body, "video_url").String())
	require.Equal(t, directURL, out.Metadata["url"])
	require.Equal(t, VideoDeliveryPreferenceDirect, out.Metadata["delivery"])
	require.NotContains(t, out.Metadata, "delivery_status")

	// 2. Unsettled billing stays in_progress and strips any URL (including last_frame_url).
	unsettled := *task
	unsettled.PrivateData.BillingState = "pending"
	body, err = ApplyVideoDeliveryResponse([]byte(`{"status":"completed","video_url":"`+directURL+`","metadata":{"url":"`+directURL+`","last_frame_url":"https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/last.png"}}`), &unsettled, "https://beeftv.cn/v1")
	require.NoError(t, err)
	require.NotContains(t, string(body), directURL)
	require.NotContains(t, string(body), "last_frame_url")
	out = dto.OpenAIVideo{}
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusInProgress, out.Status)
	require.Equal(t, "fetching_result", out.Metadata["stage"])

	// 3. Invalid/unsafe direct URL fails terminally instead of hanging and strips last_frame_url.
	invalid := *task
	invalid.PrivateData.ResultURL = "https://127.0.0.1/private.mp4"
	invalid.Data = []byte(`{"content":{"video_url":"https://127.0.0.1/private.mp4"}}`)
	body, err = ApplyVideoDeliveryResponse([]byte(`{"status":"completed","video_url":"https://127.0.0.1/private.mp4","metadata":{"last_frame_url":"https://127.0.0.1/last.png"}}`), &invalid, "https://beeftv.cn/v1")
	require.NoError(t, err)
	require.NotContains(t, string(body), "last_frame_url")
	out = dto.OpenAIVideo{}
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusFailed, out.Status)
	require.NotNil(t, out.Error)
	require.Equal(t, "video_delivery_failed", out.Error.Code)
	require.Empty(t, gjson.GetBytes(body, "video_url").String())

	// 4. Anti-spoofing: managed task stays on managed /content even with official TOS URL,
	// withholding URLs while pending and exposing /content once ready.
	managed := videoDeliveryTestTask(t, directURL)
	managed.PrivateData.ResultURL = directURL
	managed.PrivateData.DirectVideoDelivery = false
	body, err = ApplyVideoDeliveryResponse([]byte(`{"status":"completed"}`), managed, "https://beeftv.cn/v1")
	require.NoError(t, err)
	require.NotContains(t, string(body), directURL)
	out = dto.OpenAIVideo{}
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusInProgress, out.Status)
	require.Empty(t, out.Metadata["url"])
	require.False(t, gjson.GetBytes(body, "video_url").Exists())
	managed.PrivateData.ResultObjectKey = "transient/video/v1/cos/1234567890abcdef1234567890abcdef"
	managed.PrivateData.VideoDeliveryState = "ready"
	body, err = ApplyVideoDeliveryResponse(body, managed, "https://beeftv.cn/v1")
	require.NoError(t, err)
	require.NotContains(t, string(body), directURL)
	out = dto.OpenAIVideo{}
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusCompleted, out.Status)
	require.Equal(t, "https://beeftv.cn/v1/videos/original-paid-task/content", out.Metadata["url"])
}

func TestVideoBatchReceiptDirectDelivery(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	const directURL = "https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/batch-direct.mp4?X-Tos-Expires=86400"

	okTask := model.Task{
		TaskID: "task_batch_direct_ok", Platform: model.DoubaoVideoTaskPlatform(), UserId: 1, Status: model.TaskStatusSuccess,
		Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: model.TaskPrivateData{
			TokenId:             7,
			BillingState:        model.TaskBillingSettled,
			DirectVideoDelivery: true,
			ResultURL:           directURL,
		},
	}
	unsettledTask := model.Task{
		TaskID: "task_batch_direct_unsettled", Platform: model.DoubaoVideoTaskPlatform(), UserId: 1, Status: model.TaskStatusSuccess,
		Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: model.TaskPrivateData{
			TokenId:             7,
			BillingState:        "pending",
			DirectVideoDelivery: true,
			ResultURL:           directURL,
		},
	}
	badTask := model.Task{
		TaskID: "task_batch_direct_bad", Platform: model.DoubaoVideoTaskPlatform(), UserId: 1, Status: model.TaskStatusSuccess,
		Properties: model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{
			TokenId:             7,
			BillingState:        model.TaskBillingSettled,
			DirectVideoDelivery: true,
			ResultURL:           "https://127.0.0.1/bad.mp4",
		},
	}
	require.NoError(t, db.Create(&okTask).Error)
	require.NoError(t, db.Create(&unsettledTask).Error)
	require.NoError(t, db.Create(&badTask).Error)

	batch := model.VideoBatch{ID: "batch_direct", SubmissionID: "sub_direct", UserID: 1, Market: "domestic", RequestedCount: 3, CreatedAt: time.Now().Unix()}
	items := []model.VideoBatchItem{
		{ItemIndex: 0, TaskID: okTask.ID, PublicTaskID: okTask.TaskID},
		{ItemIndex: 1, TaskID: unsettledTask.ID, PublicTaskID: unsettledTask.TaskID},
		{ItemIndex: 2, TaskID: badTask.ID, PublicTaskID: badTask.TaskID},
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.CreateVideoBatchWithDB(tx, &batch, items)
	}))

	receipt, err := VideoBatchReceiptFor(ctx, &batch, items)
	require.NoError(t, err)
	require.Len(t, receipt.Items, 3)

	require.Equal(t, "completed", receipt.Items[0].Status)
	require.NotNil(t, receipt.Items[0].VideoURL)
	require.Equal(t, directURL, *receipt.Items[0].VideoURL)
	require.Equal(t, "saving", receipt.Items[1].Status)
	require.Nil(t, receipt.Items[1].VideoURL)
	require.Equal(t, "delivery_failed", receipt.Items[2].Status)
	require.Nil(t, receipt.Items[2].VideoURL)
	require.NotNil(t, receipt.Items[2].Error)
	require.Equal(t, "video_delivery_failed", receipt.Items[2].Error.Code)
	require.Equal(t, 1, receipt.CompletedCount)
	require.Equal(t, 0, receipt.FailedCount)
}

func TestShouldUseDirectVideoDeliveryChannelModeAndOverrides(t *testing.T) {
	newCtx := func(header string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)
		if header != "" {
			c.Request.Header.Set(DirectVideoDeliveryHeader, header)
		}
		return c
	}

	directVOD := &relaycommon.RelayInfo{
		OriginModelName: "wan-3.0",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeTencent,
			ChannelSetting: dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect},
		},
	}
	cosVOD := &relaycommon.RelayInfo{
		OriginModelName: "wan-3.0",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeTencent,
			ChannelSetting: dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeCOS},
		},
	}

	// Channel configured "direct" enables direct delivery for video & managed audio.
	vodPlatform := constant.TaskPlatform("23")
	require.True(t, ShouldUseDirectVideoDelivery(newCtx(""), directVOD, vodPlatform))
	require.True(t, ShouldUseDirectVideoDelivery(newCtx(""), directVOD, constant.TaskPlatformManagedAudio))
	require.True(t, ShouldUseDirectVideoDelivery(newCtx("direct"), directVOD, vodPlatform))

	// Explicit caller "managed" always overrides channel "direct".
	require.False(t, ShouldUseDirectVideoDelivery(newCtx("managed"), directVOD, vodPlatform))
	require.False(t, ShouldUseDirectVideoDelivery(newCtx("managed"), directVOD, constant.TaskPlatformManagedAudio))

	// Excluded COS-owned / multi-artifact platforms stay managed even on a "direct" channel.
	require.False(t, ShouldUseDirectVideoDelivery(newCtx(""), directVOD, constant.TaskPlatformMPSUpscale))
	require.False(t, ShouldUseDirectVideoDelivery(newCtx(""), directVOD, constant.TaskPlatformMPSSubtitleErase))
	require.False(t, ShouldUseDirectVideoDelivery(newCtx(""), directVOD, constant.TaskPlatformArkSeedAudio))
	require.False(t, ShouldUseDirectVideoDelivery(newCtx(""), directVOD, constant.TaskPlatformFalUpscale))

	// COS-mode channels stay managed unless caller opts in on an approved official Ark route.
	require.False(t, ShouldUseDirectVideoDelivery(newCtx(""), cosVOD, vodPlatform))
	require.False(t, ShouldUseDirectVideoDelivery(newCtx("direct"), cosVOD, vodPlatform))
}
