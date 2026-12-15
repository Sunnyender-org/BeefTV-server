package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTokenHubMagiRoutingDB(t *testing.T, channels ...model.Channel) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))

	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })

	for i := range channels {
		ch := channels[i]
		require.NoError(t, db.Create(&ch).Error)
		prio := int64(0)
		if ch.Priority != nil {
			prio = *ch.Priority
		}
		ab := model.Ability{
			Group:     "企业",
			Model:     ratio_setting.SandAIMagi2Model,
			ChannelId: ch.Id,
			Enabled:   ch.Status == common.ChannelStatusEnabled,
			Priority:  &prio,
			Weight:    10,
		}
		require.NoError(t, db.Create(&ab).Error)
	}
}

func tokenHubMagiTestGinCtx(body string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c
}

func TestTokenHubMagi2RoutingCapabilityGate(t *testing.T) {
	prevCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"1080p": {Output: 0.5}}
	rawCat, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(rawCat)))

	mapping := `{"magi-2":"custom-model-magi-v2"}`
	prio90 := int64(90)
	prio10 := int64(10)
	tokenHubCh := &model.Channel{
		Id:           405,
		Type:         constant.ChannelTypeTencent,
		Status:       common.ChannelStatusEnabled,
		Key:          "sk-tokenhub-test",
		Group:        "企业",
		Models:       "magi-2",
		ModelMapping: &mapping,
		Priority:     &prio90,
	}
	vodCh := &model.Channel{
		Id:           406,
		Type:         constant.ChannelTypeTencent,
		Status:       common.ChannelStatusEnabled,
		Key:          "vod|123|id|secret",
		Group:        "企业",
		Models:       "magi-2",
		ModelMapping: &mapping,
	}
	sandBase := "https://api.sandai.cn"
	sandCh := &model.Channel{
		Id:       540,
		Type:     constant.ChannelTypeSandAI,
		Status:   common.ChannelStatusEnabled,
		Key:      "sk-sandai-test",
		Group:    "企业",
		BaseURL:  &sandBase,
		Models:   "magi-2",
		Priority: &prio10,
	}

	t.Run("unmapped or non-vod/MAGI/2.0 VOD channel is rejected for MAGI-2", func(t *testing.T) {
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, *sandCh)
		c := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风轻拂"}`)
		require.False(t, VideoChannelAllowsRequest(c, "企业", "magi-2", vodCh))
		unmappedVOD := *vodCh
		unmappedVOD.ModelMapping = nil
		require.False(t, VideoChannelAllowsRequest(c, "企业", "magi-2", &unmappedVOD))
	})

	t.Run("TokenHub skips reference_video when Sand AI is active", func(t *testing.T) {
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, *sandCh)
		cRefVid := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"保持运镜","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://93.184.216.34/ref.mp4"}}]}`)
		require.False(t, VideoChannelAllowsRequest(cRefVid, "企业", "magi-2", tokenHubCh))
		require.True(t, VideoChannelAllowsRequest(cRefVid, "企业", "magi-2", sandCh))
	})

	t.Run("explicit vod/MAGI/2.0 channel serves text & reference_video and delegates Sand AI-only params", func(t *testing.T) {
		vodMagiMapping := `{"magi-2":"vod/MAGI/2.0"}`
		vodMagiCh := &model.Channel{
			Id:           542,
			Type:         constant.ChannelTypeTencent,
			Status:       common.ChannelStatusEnabled,
			Key:          "vod|1234567890|id|secret",
			Group:        "企业",
			Models:       "magi-2",
			ModelMapping: &vodMagiMapping,
			Priority:     &prio90,
		}
		setupTokenHubMagiRoutingDB(t, *vodMagiCh, *sandCh)
		for _, tc := range []struct {
			name    string
			body    string
			allowed bool
		}{
			{
				name:    "text to video allowed on VOD MAGI-2",
				body:    `{"model":"magi-2","prompt":"海风轻拂"}`,
				allowed: true,
			},
			{
				name:    "reference video HTTPS allowed on VOD MAGI-2",
				body:    `{"model":"magi-2","prompt":"保持运镜","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://93.184.216.34/ref.mp4"}}]}`,
				allowed: true,
			},
			{
				name:    "reference image and audio HTTPS allowed on VOD MAGI-2",
				body:    `{"model":"magi-2","prompt":"参考人物与声音","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://93.184.216.34/a.mp3"}}]}`,
				allowed: true,
			},
			{
				name:    "first_frame routes off VOD MAGI-2 to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: false,
			},
			{
				name:    "watermark true routes off VOD MAGI-2 to domestic Sand AI",
				body:    `{"model":"magi-2","prompt":"海风","watermark":true}`,
				allowed: false,
			},
			{
				name:    "empty prompt routes off VOD MAGI-2 to Sand AI",
				body:    `{"model":"magi-2","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: false,
			},
			{
				name:    "inline data URI routes off VOD MAGI-2 to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}`,
				allowed: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := tokenHubMagiTestGinCtx(tc.body)
				require.Equal(t, tc.allowed, VideoChannelAllowsRequest(c, "企业", "magi-2", vodMagiCh))
				require.True(t, VideoChannelAllowsRequest(c, "企业", "magi-2", sandCh))
			})
		}
	})

	t.Run("VideoMaxConcurrent spills over to active fallback channel and enforces VideoChannelInflightLimit", func(t *testing.T) {
		vodMagiMapping := `{"magi-2":"vod/MAGI/2.0"}`
		settingJSON := `{"video_max_concurrent":1}`
		vodMagiCh := &model.Channel{
			Id:           543,
			Type:         constant.ChannelTypeTencent,
			Status:       common.ChannelStatusEnabled,
			Key:          "vod|1234567890|id|secret",
			Group:        "企业",
			Models:       "magi-2",
			ModelMapping: &vodMagiMapping,
			Setting:      &settingJSON,
			Priority:     &prio90,
		}
		setupTokenHubMagiRoutingDB(t, *vodMagiCh, *sandCh)
		require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.VideoSubmission{}))

		// VideoChannelInflightLimit picks up channel VideoMaxConcurrent when env override is absent.
		t.Setenv("VIDEO_INFLIGHT_PER_CHANNEL", "0")
		t.Setenv("VIDEO_INFLIGHT_CHANNEL_LIMITS", "{}")
		limit, err := VideoChannelInflightLimit(543)
		require.NoError(t, err)
		require.Equal(t, 1, limit)

		// Env override still takes precedence over channel setting (both relaxing and tightening).
		t.Setenv("VIDEO_INFLIGHT_CHANNEL_LIMITS", `{"543":3}`)
		limit, err = VideoChannelInflightLimit(543)
		require.NoError(t, err)
		require.Equal(t, 3, limit)

		// Relaxed override (3) allows batch n=2 on VOD MAGI-2 when marked as batch entry.
		cBatchRelaxed := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","n":2}`)
		cBatchRelaxed.Set(string(constant.ContextKeyVideoBatchEntry), true)
		require.True(t, VideoChannelAllowsRequest(cBatchRelaxed, "企业", "magi-2", vodMagiCh))

		// Tightened override (1) overrides higher channel setting (5) in pre-selection too.
		t.Setenv("VIDEO_INFLIGHT_CHANNEL_LIMITS", `{}`)
		// With 0 inflight and cap=1, single video (n=1) fits on VOD MAGI-2; batch n=2 spills to Sand AI
		// only when ContextKeyVideoBatchEntry is set (non-batch endpoints ignore n).
		c1 := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风"}`)
		require.True(t, VideoChannelAllowsRequest(c1, "企业", "magi-2", vodMagiCh))
		cNonBatch := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","n":2}`)
		require.True(t, VideoChannelAllowsRequest(cNonBatch, "企业", "magi-2", vodMagiCh))
		cBatch := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","n":2}`)
		cBatch.Set(string(constant.ContextKeyVideoBatchEntry), true)
		require.False(t, VideoChannelAllowsRequest(cBatch, "企业", "magi-2", vodMagiCh))
		require.True(t, VideoChannelAllowsRequest(cBatch, "企业", "magi-2", sandCh))

		// Insert 1 active task on VOD MAGI-2 -> next request spills over to Sand AI.
		require.NoError(t, model.DB.Create(&model.Task{
			TaskID:    "task_vod_busy_1",
			UserId:    1,
			ChannelId: 543,
			Platform:  constant.TaskPlatform("23"),
			Status:    model.TaskStatusInProgress,
		}).Error)
		c2 := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风"}`)
		require.False(t, VideoChannelAllowsRequest(c2, "企业", "magi-2", vodMagiCh))
		require.True(t, VideoChannelAllowsRequest(c2, "企业", "magi-2", sandCh))

		// Tightening env override from setting=5 down to 1 also triggers spillover.
		settingFive := `{"video_max_concurrent":5}`
		vodCap5 := *vodMagiCh
		vodCap5.Setting = &settingFive
		t.Setenv("VIDEO_INFLIGHT_CHANNEL_LIMITS", `{"543":1}`)
		cTight := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风"}`)
		require.False(t, VideoChannelAllowsRequest(cTight, "企业", "magi-2", &vodCap5))
		t.Setenv("VIDEO_INFLIGHT_CHANNEL_LIMITS", `{}`)

		// Pinned specific_channel_id bypasses pre-selection spillover so it reaches admission (429, not 404).
		cPinned := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风"}`)
		cPinned.Set("specific_channel_id", 543)
		require.True(t, VideoChannelAllowsRequest(cPinned, "企业", "magi-2", vodMagiCh))

		// Unmapped TokenHub channel (broken/no mapping) must NOT count as a valid alternative.
		unmappedTH := *tokenHubCh
		unmappedTH.Id = 544
		unmappedTH.ModelMapping = nil
		setupTokenHubMagiRoutingDB(t, *vodMagiCh, unmappedTH)
		require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.VideoSubmission{}))
		require.NoError(t, model.DB.Create(&model.Task{
			TaskID:    "task_vod_busy_only_broken_alt",
			UserId:    1,
			ChannelId: 543,
			Platform:  constant.TaskPlatform("23"),
			Status:    model.TaskStatusInProgress,
		}).Error)
		cBrokenAlt := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风"}`)
		require.True(t, VideoChannelAllowsRequest(cBrokenAlt, "企业", "magi-2", vodMagiCh))

		// 3-channel trap: VOD saturated + TokenHub (cannot handle reference_video) + Sand AI saturated ->
		// VOD stays allowed (429 Retry-After) instead of rejecting all three into 503.
		sandCap1 := *sandCh
		sandSetting1 := `{"video_max_concurrent":1}`
		sandCap1.Setting = &sandSetting1
		setupTokenHubMagiRoutingDB(t, *vodMagiCh, *tokenHubCh, sandCap1)
		require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.VideoSubmission{}))
		require.NoError(t, model.DB.Create(&model.Task{
			TaskID:    "task_vod_busy_trap",
			UserId:    1,
			ChannelId: 543,
			Platform:  constant.TaskPlatform("23"),
			Status:    model.TaskStatusInProgress,
		}).Error)
		require.NoError(t, model.DB.Create(&model.Task{
			TaskID:    "task_sand_busy_trap",
			UserId:    1,
			ChannelId: 540,
			Platform:  constant.TaskPlatform("59"),
			Status:    model.TaskStatusInProgress,
		}).Error)
		cTrap := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"保持运镜","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://93.184.216.34/ref.mp4"}}]}`)
		require.True(t, VideoChannelAllowsRequest(cTrap, "企业", "magi-2", vodMagiCh))

		// Negative video_max_concurrent is rejected by channel setting validation.
		negSetting := `{"video_max_concurrent":-1}`
		badCh := *vodMagiCh
		badCh.Setting = &negSetting
		require.Error(t, badCh.ValidateSettings())

		// When Sand AI is disabled (no alternative channel), VOD returns true so
		// AdmitVideoRequest can return 429 Retry-After instead of 503.
		setupTokenHubMagiRoutingDB(t, *vodMagiCh, *sandCh)
		require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.VideoSubmission{}))
		require.NoError(t, model.DB.Create(&model.Task{
			TaskID:    "task_vod_busy_lone",
			UserId:    1,
			ChannelId: 543,
			Platform:  constant.TaskPlatform("23"),
			Status:    model.TaskStatusInProgress,
		}).Error)
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 540).Update("status", common.ChannelStatusManuallyDisabled).Error)
		c3 := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风"}`)
		require.True(t, VideoChannelAllowsRequest(c3, "企业", "magi-2", vodMagiCh))
	})

	t.Run("mixed TokenHub + Sand AI routes Sand AI-only requests off TokenHub", func(t *testing.T) {
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, *sandCh)
		for _, tc := range []struct {
			name    string
			body    string
			allowed bool
		}{
			{
				name:    "text to video allowed on TokenHub",
				body:    `{"model":"magi-2","prompt":"海风轻拂"}`,
				allowed: true,
			},
			{
				name:    "reference image HTTPS with prompt allowed on TokenHub",
				body:    `{"model":"magi-2","prompt":"海风轻拂","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: true,
			},
			{
				name:    "watermark false allowed on TokenHub",
				body:    `{"model":"magi-2","prompt":"海风轻拂","watermark":false}`,
				allowed: true,
			},
			{
				name:    "watermark true routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","watermark":true}`,
				allowed: false,
			},
			{
				name:    "first_frame routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: false,
			},
			{
				name:    "unroled single image defaults to keyframe and routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","content":[{"type":"image_url","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: false,
			},
			{
				name:    "direct image_url routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","image_url":"https://93.184.216.34/a.png"}`,
				allowed: false,
			},
			{
				name:    "empty prompt routes to Sand AI",
				body:    `{"model":"magi-2","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: false,
			},
			{
				name:    "inline base64 data URI routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}`,
				allowed: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := tokenHubMagiTestGinCtx(tc.body)
				require.Equal(t, tc.allowed, VideoChannelAllowsRequest(c, "企业", "magi-2", tokenHubCh))
				require.True(t, VideoChannelAllowsRequest(c, "企业", "magi-2", sandCh))
			})
		}
	})

	t.Run("TokenHub-only group allows entry so adaptor returns actionable 400", func(t *testing.T) {
		setupTokenHubMagiRoutingDB(t, *tokenHubCh)
		for _, body := range []string{
			`{"model":"magi-2","prompt":"海风","watermark":true}`,
			`{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
			`{"model":"magi-2","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
		} {
			c := tokenHubMagiTestGinCtx(body)
			require.True(t, VideoChannelAllowsRequest(c, "企业", "magi-2", tokenHubCh))
		}
	})

	t.Run("disabled or cooling Sand AI channel does not trigger fallback skip", func(t *testing.T) {
		disabledSand := *sandCh
		disabledSand.Status = common.ChannelStatusManuallyDisabled
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, disabledSand)
		c := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`)
		require.True(t, VideoChannelAllowsRequest(c, "企业", "magi-2", tokenHubCh))

		coolingSand := *sandCh
		coolingSand.CooldownUntil = common.GetTimestamp() + 300
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, coolingSand)
		cCool := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","watermark":true}`)
		require.True(t, VideoChannelAllowsRequest(cCool, "企业", "magi-2", tokenHubCh))
	})

	t.Run("overseas Sand AI accepts first_frame fallback but not watermark fallback", func(t *testing.T) {
		overseasBase := "https://api.sand.ai"
		overseasSand := *sandCh
		overseasSand.BaseURL = &overseasBase
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, overseasSand)

		cFrame := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`)
		require.False(t, VideoChannelAllowsRequest(cFrame, "企业", "magi-2", tokenHubCh))

		cWM := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","watermark":true}`)
		require.True(t, VideoChannelAllowsRequest(cWM, "企业", "magi-2", tokenHubCh))
	})
}

func TestTokenHubTencentMaasDomesticSourceAndNumericProviderError(t *testing.T) {
	require.True(t, isDomesticMediaSourceURL("https://files.tokenhub.tencentmaas.com/magi/out.mp4?sig=1"))

	env1 := relaycommon.UnwrapUpstreamEnvelope(`{"code":1300,"message":"Trigger the platform strategy","request_id":"req_1"}`)
	require.Equal(t, "1300", env1.Code)
	require.Equal(t, "Trigger the platform strategy", env1.PrimaryMessage)

	env2 := relaycommon.UnwrapUpstreamEnvelope(`{"error":{"code":1201,"message":"Invalid parameters"}}`)
	require.Equal(t, "1201", env2.Code)
	require.Equal(t, "Invalid parameters", env2.PrimaryMessage)
}
