package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSandAIMagi2ProjectsBeefTVCatalogCapabilitiesAndOfficialPrice(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates["1080p"] = ratio_setting.VideoRate{Output: 0.5}

	require.True(t, model.IsBeefTVCatalogChannel(constant.ChannelTypeSandAI, "https://api.sandai.cn"))
	require.Equal(t, 0.5, model.DefaultOfficialDisplayPrices()[ratio_setting.SandAIMagi2Model].PerSecond["1080p"])

	entry := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilities(&entry, spec)

	require.Equal(t, "MAGI-2", entry.DisplayName)
	require.NotEmpty(t, entry.VideoCapabilitiesVersion)
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, entry.SupportedEndpointTypes)

	cap := entry.VideoCapabilities
	require.Equal(t, "1080p", cap["defaultResolution"])
	require.Equal(t, []string{"1080p"}, cap["resolutions"])
	require.Equal(t, "16:9", cap["defaultRatio"])
	require.Equal(t, []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}, cap["ratios"])
	require.Equal(t, map[string]any{"selection": "range", "min": 4, "max": 30, "step": 1, "default": 5}, cap["duration"])
	require.Equal(t, map[string]any{"supported": true, "default": true}, cap["generateAudio"])
	// Empty group stays conservative (false) until verified against live domestic Sand AI route.
	require.Equal(t, map[string]any{"supported": false, "default": false}, cap["watermark"])
	require.Equal(t, true, cap["referenceOrder"])
	require.Equal(t, []string{"text_to_video", "image_to_video", "reference_to_video", "audio_to_video"}, cap["operations"])
	require.Equal(t, "text_to_video", cap["defaultOperation"])
	require.Equal(t, map[string]any{"seed": true}, cap["controls"])
	require.Equal(t, map[string]any{
		"image_to_video":     map[string]any{"maxImages": 2, "maxVideos": 0, "maxAudios": 0},
		"reference_to_video": map[string]any{"maxImages": 10, "maxVideos": 5, "maxAudios": 5},
		"audio_to_video":     map[string]any{"maxImages": 0, "maxVideos": 0, "maxAudios": 5},
	}, cap["operationReferences"])

	refs, ok := cap["references"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, 16, refs["minImageWidth"])
	require.Equal(t, 10000, refs["maxImageWidth"])
	require.Equal(t, 16_000_000, refs["maxImagePixels"])
	require.Equal(t, 30_000_000, refs["maxImageBytes"])
	require.Equal(t, 200_000_000, refs["maxVideoBytes"])
	require.Equal(t, 15_000_000, refs["maxAudioBytes"])

	require.Equal(t, "CNY", entry.VideoPricing["currency"])
	require.Equal(t, "seconds", entry.VideoPricing["mode"])
	require.Equal(t, []string{"1080p：¥0.5 / 秒"}, entry.VideoPricing["display_lines"])

	// Enterprise pricebook resolution + unpriced classification
	prevCatalog := ratio_setting.VideoCatalogJSON()
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook))
	})
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))
	require.Equal(t, "video", enterpriseUnpricedBilling(spec.ID, model.Pricing{}))
}

func TestSandAIShouldNotRetryAmbiguousCreateWithoutGuard(t *testing.T) {
	c500, _ := gin.CreateTestContext(httptest.NewRecorder())
	c500.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	c500.Set("channel_type", constant.ChannelTypeSandAI)
	require.False(t, shouldRetryTaskRelay(c500, 69, &dto.TaskError{StatusCode: http.StatusInternalServerError, Code: "do_request_failed"}, 2))

	c429 := gin.CreateTestContextOnly(httptest.NewRecorder(), gin.New())
	c429.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	c429.Set("channel_type", constant.ChannelTypeSandAI)
	c429.Set("video_submission_rejected", true)
	require.True(t, shouldRetryTaskRelay(c429, 69, &dto.TaskError{StatusCode: http.StatusTooManyRequests, Code: "fail_to_fetch_task"}, 2))

	// Domestic Sand AI group advertises watermark supported when model.DB is nil or configured.
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	prevDB := model.DB
	model.DB = nil
	t.Cleanup(func() { model.DB = prevDB })
	require.False(t, magi2WatermarkSupported(spec, ""))
	require.True(t, magi2WatermarkSupported(spec, "企业"))
}

func TestSandAIMagi2EnterpriseAndGlobalPricingMetadata(t *testing.T) {
	prevCatalog := ratio_setting.VideoCatalogJSON()
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook))
	})

	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates["1080p"] = ratio_setting.VideoRate{Output: 0.5}
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"magi-2":{"video_pricing":{"mode":"seconds","rates":{"1080p":{"output":0.5}}}}}`))

	rows := enterprisePriceRows([]model.Pricing{{ModelName: ratio_setting.SandAIMagi2Model}})
	var magiRow *enterpriseModelPrice
	for i := range rows {
		if rows[i].ModelName == ratio_setting.SandAIMagi2Model {
			magiRow = &rows[i]
			break
		}
	}
	require.NotNil(t, magiRow)
	require.Equal(t, 0.5, magiRow.PerSecond["1080p"])
	require.Contains(t, magiRow.Note, "参考图/参考视频/参考音频不额外计费")

	usdRow := buildGlobalUSDPublicPriceRow(ratio_setting.SandAIMagi2Model, ratio_setting.GlobalUSDModelPrice{
		Mode:          ratio_setting.GlobalUSDPriceModeRequest,
		PerRequestUSD: 0.08,
	})
	require.Equal(t, publicPriceUnitSecond, usdRow.Unit)
	require.InDelta(t, 1.0, usdRow.OfficialPriceRatios["Per second"], 1e-9)
}

func TestTokenHubMagi2CapabilitiesAndRetryGuard(t *testing.T) {
	t.Run("non-idempotent TokenHub MAGI-2 retry guard covers canonical and mapped aliases", func(t *testing.T) {
		c500, _ := gin.CreateTestContext(httptest.NewRecorder())
		c500.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		c500.Set("channel_type", constant.ChannelTypeTencent)
		common.SetContextKey(c500, constant.ContextKeyOriginalModel, "magi-2")
		require.False(t, shouldRetryTaskRelay(c500, 405, &dto.TaskError{StatusCode: http.StatusInternalServerError, Code: "do_request_failed"}, 2))

		// Renamed public alias mapped to custom-model-magi-v2 must also block ambiguous retry.
		cAlias, _ := gin.CreateTestContext(httptest.NewRecorder())
		cAlias.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		cAlias.Set("channel_type", constant.ChannelTypeTencent)
		common.SetContextKey(cAlias, constant.ContextKeyOriginalModel, "my-magi-alias")
		cAlias.Set("task_upstream_model", "custom-model-magi-v2")
		require.False(t, shouldRetryTaskRelay(cAlias, 405, &dto.TaskError{StatusCode: http.StatusInternalServerError, Code: "do_request_failed"}, 2))

		c429, _ := gin.CreateTestContext(httptest.NewRecorder())
		c429.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		c429.Set("channel_type", constant.ChannelTypeTencent)
		common.SetContextKey(c429, constant.ContextKeyOriginalModel, "magi-2")
		c429.Set("video_submission_rejected", true)
		require.True(t, shouldRetryTaskRelay(c429, 405, &dto.TaskError{StatusCode: http.StatusTooManyRequests, Code: "upstream_crowded"}, 2))

		// VOD MAGI-2 (vod| key + vod/MAGI/2.0) shares the same non-idempotent guard:
		// ambiguous 500 stops without cross-channel retry, explicit 429 may retry.
		cVOD500, _ := gin.CreateTestContext(httptest.NewRecorder())
		cVOD500.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		cVOD500.Set("channel_type", constant.ChannelTypeTencent)
		common.SetContextKey(cVOD500, constant.ContextKeyChannelKey, "vod|1234567890|id|secret")
		common.SetContextKey(cVOD500, constant.ContextKeyOriginalModel, "magi-2")
		cVOD500.Set("task_upstream_model", "vod/MAGI/2.0")
		require.False(t, shouldRetryTaskRelay(cVOD500, 542, &dto.TaskError{StatusCode: http.StatusInternalServerError, Code: "do_request_failed"}, 2))

		cVOD429, _ := gin.CreateTestContext(httptest.NewRecorder())
		cVOD429.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		cVOD429.Set("channel_type", constant.ChannelTypeTencent)
		common.SetContextKey(cVOD429, constant.ContextKeyChannelKey, "vod|1234567890|id|secret")
		common.SetContextKey(cVOD429, constant.ContextKeyOriginalModel, "magi-2")
		cVOD429.Set("task_upstream_model", "vod/MAGI/2.0")
		cVOD429.Set("video_submission_rejected", true)
		require.True(t, shouldRetryTaskRelay(cVOD429, 542, &dto.TaskError{StatusCode: http.StatusTooManyRequests, Code: "upstream_crowded"}, 2))
	})

	t.Run("capability projection matches active distributor fallback across mixed, disabled, Higgsfield, and auto routes", func(t *testing.T) {
		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
		prevDB := model.DB
		model.DB = db
		t.Cleanup(func() { model.DB = prevDB })

		prio90 := int64(90)
		th := model.Channel{Id: 405, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled, Group: "企业", Models: "magi-2", Priority: &prio90}
		require.NoError(t, db.Create(&th).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "magi-2", ChannelId: 405, Enabled: true, Priority: &prio90, Weight: 10}).Error)

		// Adding a Higgsfield channel (not allowed for PayloadSandAIMagi2) must NOT advertise image_to_video.
		hf := model.Channel{Id: 535, Type: constant.ChannelTypeHiggsfield, Status: common.ChannelStatusEnabled, Group: "企业", Models: "magi-2", Priority: &prio90}
		require.NoError(t, db.Create(&hf).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "magi-2", ChannelId: 535, Enabled: true, Priority: &prio90, Weight: 10}).Error)

		spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
		spec.Pricing.Rates["1080p"] = ratio_setting.VideoRate{Output: 0.5}

		entryOnlyTH := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilitiesForGroup(&entryOnlyTH, spec, "企业")
		require.Equal(t, []string{"text_to_video", "reference_to_video", "audio_to_video"}, entryOnlyTH.VideoCapabilities["operations"])
		require.Equal(t, map[string]any{"supported": false, "default": false}, entryOnlyTH.VideoCapabilities["watermark"])

		// auto group stays conservative (no false image_to_video or watermark claims).
		entryAuto := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilitiesForGroup(&entryAuto, spec, "auto")
		require.Equal(t, []string{"text_to_video", "reference_to_video", "audio_to_video"}, entryAuto.VideoCapabilities["operations"])
		require.Equal(t, map[string]any{"supported": false, "default": false}, entryAuto.VideoCapabilities["watermark"])

		// Disabled Sand AI channel must NOT unlock image_to_video or watermark.
		prio10 := int64(10)
		sandBase := "https://api.sandai.cn"
		sa := model.Channel{Id: 540, Type: constant.ChannelTypeSandAI, Status: common.ChannelStatusManuallyDisabled, Group: "企业", BaseURL: &sandBase, Models: "magi-2", Priority: &prio10}
		require.NoError(t, db.Create(&sa).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "magi-2", ChannelId: 540, Enabled: true, Priority: &prio10, Weight: 100}).Error)

		entryDisabledSA := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilitiesForGroup(&entryDisabledSA, spec, "企业")
		require.Equal(t, []string{"text_to_video", "reference_to_video", "audio_to_video"}, entryDisabledSA.VideoCapabilities["operations"])
		require.Equal(t, map[string]any{"supported": false, "default": false}, entryDisabledSA.VideoCapabilities["watermark"])

		// Enable domestic Sand AI (and disable non-catalog Higgsfield) -> TokenHub@90 + SandAI@10 advertises BOTH image_to_video and watermark!
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 535).Update("status", common.ChannelStatusManuallyDisabled).Error)
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 540).Update("status", common.ChannelStatusEnabled).Error)

		entryMixed := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilitiesForGroup(&entryMixed, spec, "企业")
		require.Equal(t, []string{"text_to_video", "image_to_video", "reference_to_video", "audio_to_video"}, entryMixed.VideoCapabilities["operations"])
		require.Equal(t, map[string]any{"supported": true, "default": false}, entryMixed.VideoCapabilities["watermark"])

		// Legacy NULL cooldown_until must still be treated as active (not filtered out by SQL NULL comparison).
		require.NoError(t, db.Exec("UPDATE channels SET cooldown_until = NULL WHERE id = 540").Error)
		entryNullCooldown := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilitiesForGroup(&entryNullCooldown, spec, "企业")
		require.Equal(t, []string{"text_to_video", "image_to_video", "reference_to_video", "audio_to_video"}, entryNullCooldown.VideoCapabilities["operations"])
		require.Equal(t, map[string]any{"supported": true, "default": false}, entryNullCooldown.VideoCapabilities["watermark"])

		// Three-tier priority (TokenHub@90, overseas SandAI@50, domestic SandAI@10):
		// watermark=true would hit overseas@50 first, so watermark MUST report false!
		prio50 := int64(50)
		overseasBase := "https://api.sand.ai"
		saOverseas := model.Channel{Id: 541, Type: constant.ChannelTypeSandAI, Status: common.ChannelStatusEnabled, Group: "企业", BaseURL: &overseasBase, Models: "magi-2", Priority: &prio50}
		require.NoError(t, db.Create(&saOverseas).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "magi-2", ChannelId: 541, Enabled: true, Priority: &prio50, Weight: 100}).Error)
		entryThreeTier := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilitiesForGroup(&entryThreeTier, spec, "企业")
		require.Equal(t, []string{"text_to_video", "image_to_video", "reference_to_video", "audio_to_video"}, entryThreeTier.VideoCapabilities["operations"])
		require.Equal(t, map[string]any{"supported": false, "default": false}, entryThreeTier.VideoCapabilities["watermark"])

		// Only-disabled / only-Higgsfield / no-active-route group must NOT advertise image_to_video.
		require.NoError(t, db.Model(&model.Channel{}).Where("id IN ?", []int{405, 540, 541}).Update("status", common.ChannelStatusManuallyDisabled).Error)
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 535).Update("status", common.ChannelStatusEnabled).Error)
		entryHiggsfieldOnly := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilitiesForGroup(&entryHiggsfieldOnly, spec, "企业")
		require.Equal(t, []string{"text_to_video", "reference_to_video", "audio_to_video"}, entryHiggsfieldOnly.VideoCapabilities["operations"])
		require.Equal(t, map[string]any{"supported": false, "default": false}, entryHiggsfieldOnly.VideoCapabilities["watermark"])

		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 535).Update("status", common.ChannelStatusManuallyDisabled).Error)
		entryNoRoute := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilitiesForGroup(&entryNoRoute, spec, "企业")
		require.Equal(t, []string{"text_to_video", "reference_to_video", "audio_to_video"}, entryNoRoute.VideoCapabilities["operations"])
		require.Equal(t, map[string]any{"supported": false, "default": false}, entryNoRoute.VideoCapabilities["watermark"])
	})
}
