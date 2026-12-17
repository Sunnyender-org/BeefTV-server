package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupVODKlingRoutingDB(t *testing.T, channels ...model.Channel) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))

	oldDB := model.DB
	oldCache := common.MemoryCacheEnabled
	oldCatalog := ratio_setting.VideoCatalogJSON()
	model.DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = oldDB
		common.MemoryCacheEnabled = oldCache
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
	})

	v4 := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
	v4.ID = constant.KlingV4VideoModel
	v4.Resolutions = []string{"1080p", "720p", "2k", "4k"}
	v4.Seconds = &ratio_setting.VideoSeconds{Min: 3, Max: 30, Default: 5, Auto: true}
	v4.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 1.0, Input: 0.6},
			"1080p": {Output: 1.5, Input: 0.9, HDR: 0.3},
			"2k":    {Output: 1.8},
			"4k":    {Output: 3.0, Input: 2.1, HDR: 0.5},
		},
	}
	flash := ratio_setting.KlingV4FlashTemplate()
	flash.ID = constant.KlingV4FlashVideoModel
	flash.Resolutions = []string{"720p", "1080p", "2k", "4k"}
	flash.Seconds = &ratio_setting.VideoSeconds{Min: 3, Max: 30, Default: 5, Auto: true}
	flash.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 0.6, Input: 0.4},
			"1080p": {Output: 0.9},
			"2k":    {Output: 1.08},
			"4k":    {Output: 1.296},
		},
	}
	v45 := ratio_setting.KlingV45PreviewTemplate()
	v45.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.30},
			"1080p": {Output: 1.20},
		},
	}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{
		v4.ID:    v4,
		flash.ID: flash,
		v45.ID:   v45,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	for i := range channels {
		ch := channels[i]
		require.NoError(t, db.Create(&ch).Error)
		prio := int64(0)
		if ch.Priority != nil {
			prio = *ch.Priority
		}
		for _, m := range strings.Split(ch.Models, ",") {
			m = strings.TrimSpace(m)
			if m == "" {
				continue
			}
			for _, g := range strings.Split(ch.Group, ",") {
				g = strings.TrimSpace(g)
				if g == "" {
					continue
				}
				pCopy := prio
				require.NoError(t, db.Create(&model.Ability{
					Group:     g,
					Model:     m,
					ChannelId: ch.Id,
					Enabled:   ch.Status == common.ChannelStatusEnabled,
					Priority:  &pCopy,
					Weight:    1,
				}).Error)
			}
		}
	}
}

func vodKlingTestGinCtx(body string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c
}

func TestVODKlingChannelAllowsRequestRoutingGate(t *testing.T) {
	prioHigh := int64(90)
	prioLow := int64(10)
	vodMapping := `{"kling-4.0":"vod/Kling/4.0","kling-4.0-flash":"vod/Kling/4.0-flash","kling-4.5-preview":"vod/Kling/4.5-preview"}`
	wrongTierMapping := `{"kling-4.0":"vod/Kling/4.0-flash","kling-4.0-flash":"vod/Kling/4.0","kling-4.5-preview":"vod/Kling/4.0"}`
	klingBase := "https://api-beijing.klingai.com"

	vodCh := model.Channel{
		Id:           701,
		Type:         constant.ChannelTypeTencent,
		Status:       common.ChannelStatusEnabled,
		Key:          "vod|1500044236|id|secret",
		Group:        "企业",
		Models:       "kling-4.0,kling-4.0-flash,kling-4.5-preview",
		ModelMapping: &vodMapping,
		Priority:     &prioHigh,
	}
	directCh := model.Channel{
		Id:       702,
		Type:     constant.ChannelTypeKlingV4,
		Status:   common.ChannelStatusEnabled,
		Key:      "ak|sk",
		Group:    "企业",
		BaseURL:  &klingBase,
		Models:   "kling-4.0,kling-4.0-flash,kling-4.5-preview",
		Priority: &prioLow,
	}

	t.Run("unmapped VOD, TokenHub key, and cross-tier mapping are rejected", func(t *testing.T) {
		setupVODKlingRoutingDB(t, vodCh, directCh)
		c := vodKlingTestGinCtx(`{"model":"kling-4.0","prompt":"海风轻拂"}`)

		unmapped := vodCh
		unmapped.ModelMapping = nil
		require.False(t, VideoChannelAllowsRequest(c, "企业", constant.KlingV4VideoModel, &unmapped))

		tokenHub := vodCh
		tokenHub.Key = "sk-tokenhub-not-vod"
		require.False(t, VideoChannelAllowsRequest(c, "企业", constant.KlingV4VideoModel, &tokenHub))

		wrongTier := vodCh
		wrongTier.ModelMapping = &wrongTierMapping
		require.False(t, VideoChannelAllowsRequest(c, "企业", constant.KlingV4VideoModel, &wrongTier))
		require.False(t, VideoChannelAllowsRequest(c, "企业", constant.KlingV45PreviewVideoModel, &wrongTier))
		wrong45For40 := `{"kling-4.0":"vod/Kling/4.5-preview"}`
		wrong45 := vodCh
		wrong45.ModelMapping = &wrong45For40
		require.False(t, VideoChannelAllowsRequest(c, "企业", constant.KlingV4VideoModel, &wrong45))
		require.False(t, VideoChannelAllowsRequest(c, "企业", constant.KlingV4FlashVideoModel, &wrongTier))
	})

	t.Run("mixed pool routes Direct-only to Direct and VOD-only to VOD", func(t *testing.T) {
		setupVODKlingRoutingDB(t, vodCh, directCh)
		for _, tc := range []struct {
			name        string
			model       string
			body        string
			allowVOD    bool
			allowDirect bool
		}{
			{
				name:        "common 4.0 T2V allowed on both",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"海风","resolution":"1080p","duration":5}`,
				allowVOD:    true,
				allowDirect: true,
			},
			{
				name:        "4.0 HDR routes to Direct",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"海风","resolution":"4k","dynamic_range":"hdr","duration":5}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.0 elements routes to Direct",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"@e1 奔跑","elements":[{"element_id":"1001","id":"e1"}]}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.0 voices routes to Direct",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"@v1 说话","voices":[{"voice_id":"v1","id":"v1"}]}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.0 reference_to_video routes to Direct",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","operation":"reference_to_video","prompt":"海风","content":[{"type":"image_url","role":"reference","image_url":{"url":"https://cdn.example.com/a.png"}}]}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.0 watermark true routes to Direct",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"海风","watermark":true}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.0 generate_audio false does not force VOD (both routes reject mute audio in adaptor)",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"海风","generate_audio":false}`,
				allowVOD:    true,
				allowDirect: true,
			},
			{
				name:        "4.0 2K resolution routes to VOD",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"海风","resolution":"2k"}`,
				allowVOD:    true,
				allowDirect: false,
			},
			{
				name:        "4.0 smart duration -1 routes to VOD",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"海风","duration":-1}`,
				allowVOD:    true,
				allowDirect: false,
			},
			{
				name:        "4.0 duration 2s does not force VOD (both routes reject <3s in adaptor)",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"海风","duration":2}`,
				allowVOD:    true,
				allowDirect: true,
			},
			{
				name:        "4.0 empty prompt with first_frame routes to VOD",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","image":"https://cdn.example.com/a.png","duration":5}`,
				allowVOD:    true,
				allowDirect: false,
			},
			{
				name:        "4.0 empty prompt with input_image routes to VOD",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","input_image":"https://cdn.example.com/a.png","duration":5}`,
				allowVOD:    true,
				allowDirect: false,
			},
			{
				name:        "4.0 empty prompt with input_reference routes to VOD",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","input_reference":"https://cdn.example.com/a.png","duration":5}`,
				allowVOD:    true,
				allowDirect: false,
			},
			{
				name:        "4.0 T2V aspect_ratio adaptive routes to VOD",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"海风","aspect_ratio":"adaptive","duration":5}`,
				allowVOD:    true,
				allowDirect: false,
			},
			{
				name:        "4.0 audio original routes to Direct",
				model:       constant.KlingV4VideoModel,
				body:        `{"model":"kling-4.0","prompt":"海风","audio":"original","duration":5}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.0-flash last_frame routes to VOD",
				model:       constant.KlingV4FlashVideoModel,
				body:        `{"model":"kling-4.0-flash","prompt":"转场","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://cdn.example.com/a.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://cdn.example.com/b.png"}}]}`,
				allowVOD:    true,
				allowDirect: false,
			},
			{
				name:        "4.0-flash 1080p routes to VOD",
				model:       constant.KlingV4FlashVideoModel,
				body:        `{"model":"kling-4.0-flash","prompt":"海风","resolution":"1080p","duration":5}`,
				allowVOD:    true,
				allowDirect: false,
			},
			{
				name:        "4.0-flash 25s routes to VOD",
				model:       constant.KlingV4FlashVideoModel,
				body:        `{"model":"kling-4.0-flash","prompt":"海风","resolution":"720p","duration":25}`,
				allowVOD:    true,
				allowDirect: false,
			},
			{
				name:        "4.5-preview standard T2V 480p allows VOD and Direct",
				model:       constant.KlingV45PreviewVideoModel,
				body:        `{"model":"kling-4.5-preview","prompt":"海风","resolution":"480p","duration":10}`,
				allowVOD:    true,
				allowDirect: true,
			},
			{
				name:        "4.5-preview draft_to_final allows VOD and Direct",
				model:       constant.KlingV45PreviewVideoModel,
				body:        `{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_123","resolution":"1080p"}`,
				allowVOD:    true,
				allowDirect: true,
			},
			{
				name:        "4.5-preview duration=-1 routes to Direct",
				model:       constant.KlingV45PreviewVideoModel,
				body:        `{"model":"kling-4.5-preview","prompt":"海风","resolution":"1080p","duration":-1}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.5-preview watermark=true routes to Direct",
				model:       constant.KlingV45PreviewVideoModel,
				body:        `{"model":"kling-4.5-preview","prompt":"海风","resolution":"1080p","duration":5,"watermark":true}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.5-preview prompt_mode=precision routes to Direct",
				model:       constant.KlingV45PreviewVideoModel,
				body:        `{"model":"kling-4.5-preview","prompt":"海风","resolution":"1080p","duration":5,"prompt_mode":"precision"}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.5-preview T2V aspect_ratio=adaptive routes to Direct",
				model:       constant.KlingV45PreviewVideoModel,
				body:        `{"model":"kling-4.5-preview","prompt":"海风","aspect_ratio":"adaptive","duration":5}`,
				allowVOD:    false,
				allowDirect: true,
			},
			{
				name:        "4.5-preview T2V 16:9 allows VOD and Direct",
				model:       constant.KlingV45PreviewVideoModel,
				body:        `{"model":"kling-4.5-preview","prompt":"海风","aspect_ratio":"16:9","duration":5}`,
				allowVOD:    true,
				allowDirect: true,
			},
			{
				name:        "4.5-preview I2V aspect_ratio=adaptive allows VOD and Direct",
				model:       constant.KlingV45PreviewVideoModel,
				body:        `{"model":"kling-4.5-preview","prompt":"海风","image":"https://cdn.example.com/a.png","aspect_ratio":"adaptive","duration":5}`,
				allowVOD:    true,
				allowDirect: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := vodKlingTestGinCtx(tc.body)
				require.Equal(t, tc.allowVOD, VideoChannelAllowsRequest(c, "企业", tc.model, &vodCh))
				require.Equal(t, tc.allowDirect, VideoChannelAllowsRequest(c, "企业", tc.model, &directCh))
			})
		}
	})

	t.Run("VOD-only pool allows Direct-only request to enter adaptor for actionable 400", func(t *testing.T) {
		setupVODKlingRoutingDB(t, vodCh)
		c := vodKlingTestGinCtx(`{"model":"kling-4.0","prompt":"海风","resolution":"4k","dynamic_range":"hdr"}`)
		require.True(t, VideoChannelAllowsRequest(c, "企业", constant.KlingV4VideoModel, &vodCh))
	})
}

func TestVODKlingV4FinalQuotaSettlement(t *testing.T) {
	// 1. VOD kling-4.0 3s @ 720p = ¥3.0
	task40 := &model.Task{
		TaskID:     "task_vod_kling40_3s",
		Properties: model.Properties{OriginModelName: constant.KlingV4VideoModel, UpstreamModelName: common.VODKling40UpstreamModel},
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				OriginModelName: constant.KlingV4VideoModel,
				GroupRatio:      1,
				PreConsumed:     true,
				VideoSecondBilling: map[string]any{
					"billing_mode":     "kling_v4_seconds",
					"resolution":       "720p",
					"dynamic_range":    "sdr",
					"output_seconds":   3.0,
					"output_price_cny": 1.0,
				},
			},
		},
	}
	out3 := 3.0
	q, receipt, err := klingV4FinalQuota(task40, &rc.TaskInfo{BillableOutputSeconds: &out3})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(3.0*common.QuotaPerUnit), q)
	require.InDelta(t, 3.0, receipt["settled_amount_cny"], 1e-9)

	// 2. VOD kling-4.0 smart duration (-1 reserved 30s @ 1080p) settles at actual 7s = ¥10.5
	taskSmart := &model.Task{
		TaskID:     "task_vod_kling40_smart",
		Properties: model.Properties{OriginModelName: constant.KlingV4VideoModel, UpstreamModelName: common.VODKling40UpstreamModel},
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				OriginModelName: constant.KlingV4VideoModel,
				GroupRatio:      1,
				PreConsumed:     true,
				VideoSecondBilling: map[string]any{
					"billing_mode":     "kling_v4_seconds",
					"resolution":       "1080p",
					"dynamic_range":    "sdr",
					"output_seconds":   30.0,
					"output_price_cny": 1.5,
					"smart_duration":   true,
				},
			},
		},
	}
	out7 := 7.0
	q, receipt, err = klingV4FinalQuota(taskSmart, &rc.TaskInfo{BillableOutputSeconds: &out7})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(10.5*common.QuotaPerUnit), q)
	require.InDelta(t, 10.5, receipt["settled_amount_cny"], 1e-9)
	require.InDelta(t, 7.0, receipt["output_seconds"], 1e-9)

	// 2b. Smart duration (-1) with missing actual output duration MUST fail closed (never silently charge 30s reserve).
	_, _, err = klingV4FinalQuota(taskSmart, &rc.TaskInfo{})
	require.ErrorContains(t, err, "smart-duration")
	_, _, err = klingV4FinalQuota(taskSmart, nil)
	require.ErrorContains(t, err, "smart-duration")

	// 2c. Explicit duration task caps provider-reported duration against frozen requested duration.
	out10 := 10.0
	_, _, err = klingV4FinalQuota(task40, &rc.TaskInfo{BillableOutputSeconds: &out10})
	require.ErrorContains(t, err, "invalid Kling 4.0 output duration")

	// 3. VOD kling-4.0-flash allows up to 30s, whereas Direct kling-4.0-flash caps at 20s
	taskVODFlash := &model.Task{
		TaskID:     "task_vod_kling40_flash_30s",
		Properties: model.Properties{OriginModelName: constant.KlingV4FlashVideoModel, UpstreamModelName: common.VODKling40FlashUpstreamModel},
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				OriginModelName: constant.KlingV4FlashVideoModel,
				GroupRatio:      1,
				PreConsumed:     true,
				VideoSecondBilling: map[string]any{
					"billing_mode":     "kling_v4_seconds",
					"resolution":       "720p",
					"dynamic_range":    "sdr",
					"output_seconds":   30.0,
					"output_price_cny": 0.6,
				},
			},
		},
	}
	out30 := 30.0
	q, receipt, err = klingV4FinalQuota(taskVODFlash, &rc.TaskInfo{BillableOutputSeconds: &out30})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(18.0*common.QuotaPerUnit), q)
	require.InDelta(t, 18.0, receipt["settled_amount_cny"], 1e-9)

	taskDirectFlash := *taskVODFlash
	taskDirectFlash.Properties.UpstreamModelName = constant.KlingV4FlashVideoModel
	out25 := 25.0
	_, _, err = klingV4FinalQuota(&taskDirectFlash, &rc.TaskInfo{BillableOutputSeconds: &out25})
	require.ErrorContains(t, err, "invalid Kling 4.0 output duration")

	// 4. VOD kling-4.5-preview fixed 40s @ 1080p = ¥48.0, and draft_to_final smart-duration fallback
	taskVOD45Fixed := &model.Task{
		TaskID:     "task_vod_kling45_40s",
		Properties: model.Properties{OriginModelName: constant.KlingV45PreviewVideoModel, UpstreamModelName: common.VODKling45PreviewUpstreamModel},
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				OriginModelName: constant.KlingV45PreviewVideoModel,
				GroupRatio:      1,
				PreConsumed:     true,
				VideoSecondBilling: map[string]any{
					"billing_mode":     "kling_v4_seconds",
					"resolution":       "1080p",
					"dynamic_range":    "sdr",
					"output_seconds":   40.0,
					"output_price_cny": 1.2,
				},
			},
		},
	}
	out40 := 40.0
	q, receipt, err = klingV4FinalQuota(taskVOD45Fixed, &rc.TaskInfo{BillableOutputSeconds: &out40})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(48.0*common.QuotaPerUnit), q)
	require.InDelta(t, 48.0, receipt["settled_amount_cny"], 1e-9)

	taskVOD45DraftFinal := &model.Task{
		TaskID:     "task_vod_kling45_draft_final",
		Properties: model.Properties{OriginModelName: constant.KlingV45PreviewVideoModel, UpstreamModelName: common.VODKling45PreviewUpstreamModel},
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				OriginModelName: constant.KlingV45PreviewVideoModel,
				GroupRatio:      1,
				PreConsumed:     true,
				VideoSecondBilling: map[string]any{
					"billing_mode":     "kling_v4_seconds",
					"resolution":       "1080p",
					"dynamic_range":    "sdr",
					"output_seconds":   45.0,
					"output_price_cny": 1.2,
					"smart_duration":   true,
				},
			},
		},
	}
	out38 := 38.0
	q, receipt, err = klingV4FinalQuota(taskVOD45DraftFinal, &rc.TaskInfo{BillableOutputSeconds: &out38})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(45.6*common.QuotaPerUnit), q)
	require.InDelta(t, 45.6, receipt["settled_amount_cny"], 1e-9)
}

func TestTencentBillingAndMarginVODKlingClassification(t *testing.T) {
	for _, tc := range []struct {
		code string
		want string
	}{
		{"kling40", constant.KlingV4VideoModel},
		{"kling4.0", constant.KlingV4VideoModel},
		{"kling40flash", constant.KlingV4FlashVideoModel},
		{"kling4.0-flash", constant.KlingV4FlashVideoModel},
		{"kling45preview", constant.KlingV45PreviewVideoModel},
		{"kling4.5-preview", constant.KlingV45PreviewVideoModel},
		{"kling45", constant.KlingV45PreviewVideoModel},
		{"kling4.5", constant.KlingV45PreviewVideoModel},
	} {
		modelKey, upstreamCode, _ := ClassifyTencentBillRow("p_vod", "1500044236_aigc_video_"+tc.code+"_1080p_daily", "", "AIGC视频生成")
		require.Equal(t, tc.want, modelKey, tc.code)
		require.Equal(t, tc.code, upstreamCode, tc.code)
	}

	// Future VOD Kling Image bills (aigc_image) must NOT misclassify as video kling-4.0 / kling-4.0-flash / kling-4.5-preview.
	imgKey, _, _ := ClassifyTencentBillRow("p_vod", "1500044236_aigc_image_kling40_2k_daily", "", "AIGC图片生成")
	require.Equal(t, constant.KlingImage40Model, imgKey)
	imgFlashKey, _, _ := ClassifyTencentBillRow("p_vod", "1500044236_aigc_image_kling40flash_2k_daily", "", "AIGC图片生成")
	require.Equal(t, "vod:image:kling40flash", imgFlashKey)
	img45Key, _, _ := ClassifyTencentBillRow("p_vod", "1500044236_aigc_image_kling45preview_2k_daily", "", "AIGC图片生成")
	require.Equal(t, "vod:image:kling45preview", img45Key)

	k40, _, line40, lineName40 := CanonicalTencentModelKey(constant.KlingV4VideoModel)
	require.Equal(t, constant.KlingV4VideoModel, k40)
	require.Equal(t, "p_vod", line40)
	require.Equal(t, "点播VOD", lineName40)

	k40f, _, line40f, lineName40f := CanonicalTencentModelKey(constant.KlingV4FlashVideoModel)
	require.Equal(t, constant.KlingV4FlashVideoModel, k40f)
	require.Equal(t, "p_vod", line40f)
	require.Equal(t, "点播VOD", lineName40f)

	k45, _, line45, lineName45 := CanonicalTencentModelKey(constant.KlingV45PreviewVideoModel)
	require.Equal(t, constant.KlingV45PreviewVideoModel, k45)
	require.Equal(t, "p_vod", line45)
	require.Equal(t, "点播VOD", lineName45)
}
