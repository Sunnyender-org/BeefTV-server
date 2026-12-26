package controller

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func setupMPSControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))

	previousDB := model.DB
	previousMemoryCache := common.MemoryCacheEnabled
	model.DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.MemoryCacheEnabled = previousMemoryCache
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestMPSSubtitleEraseAndUpscaleCapabilitiesDiscovery(t *testing.T) {
	db := setupMPSControllerTestDB(t)
	oldGroups, oldBook := ratio_setting.GroupRatio2JSONString(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"企业":1}`))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"video-subtitle-erase":{"fixed_cny":1.5,"input_cny":0,"output_cny":0},
		"tencent-video-enhance-real":{"fixed_cny":1.399,"input_cny":0,"output_cny":0},
		"tencent-video-restore":{"fixed_cny":2.599,"input_cny":0,"output_cny":0},
		"tencent-video-enhance-anime":{"fixed_cny":1.399,"input_cny":0,"output_cny":0},
		"tencent-video-enhance-seedance2":{"fixed_cny":1.399,"input_cny":0,"output_cny":0}
	}`))
	srcGroup, ok := ratio_setting.EnterprisePricedModelSourceGroup(ratio_setting.MPSSubtitleErase)
	require.True(t, ok)

	mpsModels := strings.Join([]string{
		ratio_setting.MPSSubtitleErase,
		ratio_setting.MPSEnhanceReal,
		ratio_setting.MPSVideoRestore,
		ratio_setting.MPSEnhanceAnime,
		ratio_setting.MPSEnhanceSeedance,
	}, ",")
	require.NoError(t, db.Create(&model.Channel{
		Id:     71,
		Type:   constant.ChannelTypeTencent,
		Status: common.ChannelStatusEnabled,
		Models: mpsModels,
		Group:  srcGroup,
		Key:    "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
	}).Error)
	for _, m := range strings.Split(mpsModels, ",") {
		require.NoError(t, db.Create(&model.Ability{
			ChannelId: 71,
			Model:     m,
			Group:     srcGroup,
			Enabled:   true,
		}).Error)
	}

	// 0. Without domestic transfer configured, MPS capabilities advertise the 200 MiB non-domestic cap.
	wNoDom := httptest.NewRecorder()
	cNoDom, _ := gin.CreateTestContext(wNoDom)
	cNoDom.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-subtitle-erase/capabilities", nil)
	cNoDom.Set("token_site_scope", model.WalletMarketEnterprise)
	MPSSubtitleEraseCapabilities(cNoDom)
	require.Equal(t, http.StatusOK, wNoDom.Code)
	require.Equal(t, service.SeedanceReferenceVideoMaxBytes, gjson.Get(wNoDom.Body.String(), "max_video_bytes").Int())

	// Enable domestic COS-to-COS transfer (production Guangzhou path) so MPS advertises 1 GiB.
	ring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x42}, 32), nil)
	require.NoError(t, err)
	t.Cleanup(service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Keyring:             ring,
		DomesticTransferURL: "https://validator.example.invalid",
	})))

	// 1. Subtitle erase capabilities on enterprise host
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-subtitle-erase/capabilities", nil)
	c.Set("token_site_scope", model.WalletMarketEnterprise)
	MPSSubtitleEraseCapabilities(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, gjson.Get(w.Body.String(), "enabled").Bool())
	require.Equal(t, ratio_setting.MPSSubtitleErase, gjson.Get(w.Body.String(), "model").String())
	require.Equal(t, service.MediaToolVideoMaxBytes, gjson.Get(w.Body.String(), "max_video_bytes").Int())
	require.Equal(t, service.MPSVideoBillingMode, gjson.Get(w.Body.String(), "billing_mode").String())
	require.InDelta(t, 1.50, gjson.Get(w.Body.String(), "rates_cny_per_minute.720p").Float(), 1e-6)
	require.InDelta(t, 3.00, gjson.Get(w.Body.String(), "rates_cny_per_minute.1080p").Float(), 1e-6)
	require.InDelta(t, 6.00, gjson.Get(w.Body.String(), "rates_cny_per_minute.4k").Float(), 1e-6)

	// 1b. Unified smart-erase capabilities on enterprise host when video-subtitle-erase is ready
	wSmartReady := httptest.NewRecorder()
	cSmartReady, _ := gin.CreateTestContext(wSmartReady)
	cSmartReady.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-smart-erase/capabilities", nil)
	cSmartReady.Set("token_site_scope", model.WalletMarketEnterprise)
	MPSSmartEraseCapabilities(cSmartReady)
	require.Equal(t, http.StatusOK, wSmartReady.Code)
	require.True(t, gjson.Get(wSmartReady.Body.String(), "enabled").Bool())
	require.Equal(t, ratio_setting.MPSSubtitleErase, gjson.Get(wSmartReady.Body.String(), "default_model").String())
	require.Equal(t, service.MediaToolVideoMaxBytes, gjson.Get(wSmartReady.Body.String(), "max_video_bytes").Int())
	require.Equal(t, "advanced", gjson.Get(wSmartReady.Body.String(), "watermark_models.0").String())

	// 2. Upscale capabilities dynamically discovers MPS video enhance models (600s max)
	wUp := httptest.NewRecorder()
	cUp, _ := gin.CreateTestContext(wUp)
	cUp.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/media-upscale/capabilities", nil)
	cUp.Set("token_site_scope", model.WalletMarketEnterprise)
	FalUpscaleCapabilities(cUp)
	require.Equal(t, http.StatusOK, wUp.Code)
	require.Equal(t, "mps_video_seconds", gjson.Get(wUp.Body.String(), "billing").String())
	require.Equal(t, int64(600), gjson.Get(wUp.Body.String(), "max_video_seconds").Int())
	require.Equal(t, service.MediaToolVideoMaxBytes, gjson.Get(wUp.Body.String(), "max_video_bytes").Int())
	require.Contains(t, wUp.Body.String(), ratio_setting.MPSEnhanceReal)
	require.Contains(t, wUp.Body.String(), ratio_setting.MPSEnhanceAnime)
	require.NotContains(t, wUp.Body.String(), ratio_setting.MPSVideoRestore)
	require.NotContains(t, wUp.Body.String(), ratio_setting.MPSEnhanceSeedance)
	labelsByID := map[string]string{}
	for _, item := range gjson.Get(wUp.Body.String(), "supported_models").Array() {
		id := item.Get("id").String()
		labelsByID[id] = item.Get("label").String()
		require.Equal(t, int64(600), item.Get("max_video_seconds").Int(), "model=%s", id)
	}
	require.Equal(t, "长视频 · 实拍清晰", labelsByID[ratio_setting.MPSEnhanceReal])
	require.Equal(t, "长视频 · 动漫 / AI 清晰", labelsByID[ratio_setting.MPSEnhanceAnime])

	// 3. GET /v1/models advertises media_capabilities for both subtitle_erase and MPS upscale
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("MANAGED_UPSCALE_TASKS_ENABLED", "true")
	oldSelfUse := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() { operation_setting.SelfUseModeEnabled = oldSelfUse })
	r := gin.New()
	r.GET("/v1/models", ListPublicModels)
	wModels := httptest.NewRecorder()
	reqModels := httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/models", nil)
	r.ServeHTTP(wModels, reqModels)
	require.Equal(t, http.StatusOK, wModels.Code)
	require.Contains(t, wModels.Body.String(), `"subtitle_erase"`)
	require.Contains(t, wModels.Body.String(), ratio_setting.MPSEnhanceReal)

	// 4. Enterprise price catalog renders MPS models as media_processing rows with per-second CNY prices
	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: ratio_setting.MPSSubtitleErase},
		{ModelName: ratio_setting.MPSEnhanceReal},
	})
	require.Len(t, rows, 2)
	require.Equal(t, "media_processing", rows[0].DisplayKind)
	require.InDelta(t, 1.50/60.0, rows[0].PerSecond["720p"], 1e-6)
	require.Equal(t, "media_processing", rows[1].DisplayKind)
	require.InDelta(t, 1.399/60.0, rows[1].PerSecond["720p"], 1e-6)
}

func TestMPSSubtitleEraseAndUpscaleEstimateQuotesExactListPrice(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. 6-second 720p subtitle erase -> 6/60 * 1.50 = ¥0.15
	wErase := httptest.NewRecorder()
	cErase, _ := gin.CreateTestContext(wErase)
	cErase.Request = httptest.NewRequest(http.MethodPost, "https://enterprise.beefapi.com/v1/video-subtitle-erase/estimate",
		strings.NewReader(`{"model":"video-subtitle-erase","erase_method":"custom","subtitle_model":"standard","region":{"x":0,"y":0.78,"width":1,"height":0.18},"width":1280,"height":720,"duration_seconds":6}`))
	cErase.Request.Header.Set("Content-Type", "application/json")
	cErase.Set("token_site_scope", model.WalletMarketEnterprise)
	common.SetContextKey(cErase, constant.ContextKeyOriginalModel, ratio_setting.MPSSubtitleErase)
	common.SetContextKey(cErase, constant.ContextKeyChannelType, constant.ChannelTypeTencent)
	common.SetContextKey(cErase, constant.ContextKeyChannelKey, "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456")
	EstimateMPSSubtitleErase(cErase)
	require.Equal(t, http.StatusOK, wErase.Code, wErase.Body.String())
	require.False(t, gjson.Get(wErase.Body.String(), "generation_submitted").Bool())
	require.Equal(t, "CNY", gjson.Get(wErase.Body.String(), "currency").String())
	require.Equal(t, "720p", gjson.Get(wErase.Body.String(), "resolution_tier").String())
	require.InDelta(t, 0.15, gjson.Get(wErase.Body.String(), "reservation").Float(), 1e-6)

	// 2. 6-second 720p -> 2x (1440p / 2K tier) real video enhance -> 6/60 * 5.62 = ¥0.562
	wUp := httptest.NewRecorder()
	cUp, _ := gin.CreateTestContext(wUp)
	cUp.Request = httptest.NewRequest(http.MethodPost, "https://enterprise.beefapi.com/v1/media-upscale/estimate",
		strings.NewReader(`{"model":"tencent-video-enhance-real","upscale_factor":2,"H264_output":true,"width":1280,"height":720,"duration_seconds":6,"frame_rate":25}`))
	cUp.Request.Header.Set("Content-Type", "application/json")
	cUp.Set("token_site_scope", model.WalletMarketEnterprise)
	common.SetContextKey(cUp, constant.ContextKeyOriginalModel, ratio_setting.MPSEnhanceReal)
	common.SetContextKey(cUp, constant.ContextKeyChannelType, constant.ChannelTypeTencent)
	common.SetContextKey(cUp, constant.ContextKeyChannelKey, "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456")
	EstimateFalUpscale(cUp)
	require.Equal(t, http.StatusOK, wUp.Code, wUp.Body.String())
	require.False(t, gjson.Get(wUp.Body.String(), "generation_submitted").Bool())
	require.Equal(t, service.MPSVideoBillingMode, gjson.Get(wUp.Body.String(), "billing_mode").String())
	require.InDelta(t, 0.562, gjson.Get(wUp.Body.String(), "reservation").Float(), 1e-6)
}

func TestMPSSubtitleEraseTaskOwnershipAndManagedContentRedirect(t *testing.T) {
	setupArtifactControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.ImageTransfer{}, &model.VideoDelivery{}))
	store := &upscaleRedirectStore{managedVideoProxyStore: &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}}
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))

	key, err := service.BuildOpaqueObjectKey(service.ObjectKindTransientVideo, bytes.Repeat([]byte{0x55}, 16))
	require.NoError(t, err)
	task := &model.Task{
		TaskID:     "erase-owned-1",
		FinishTime: time.Now().Unix(),
		UserId:     1,
		Platform:   constant.TaskPlatformMPSSubtitleErase,
		Action:     "subtitle_erase",
		Status:     model.TaskStatusSuccess,
		Quota:      75000,
		Properties: model.Properties{OriginModelName: ratio_setting.MPSSubtitleErase},
		PrivateData: model.TaskPrivateData{
			TokenId:            2,
			WalletMarket:       model.WalletMarketEnterprise,
			UpstreamTaskID:     "2600010949-WorkflowTask-secret",
			ResultObjectKey:    key,
			VideoDeliveryState: "ready",
			Key:                "mps|ap-guangzhou|example-media-1250000000|AKIDSECRET|SKSECRET",
			BillingState:       model.TaskBillingSettled,
		},
	}
	require.NoError(t, model.DB.Create(task).Error)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-subtitle-erase/tasks/erase-owned-1", nil)
	c.Set("id", 1)
	common.SetContextKey(c, constant.ContextKeyTokenId, 2)
	c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	GetMPSSubtitleEraseTask(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"status":"completed"`)
	require.NotContains(t, w.Body.String(), "AKIDSECRET")
	require.NotContains(t, w.Body.String(), "example-media-1250000000")
	require.NotContains(t, w.Body.String(), "2600010949-WorkflowTask-secret")

	// Wrong user / wrong token / wrong market -> 404
	for _, tc := range []struct {
		user, token int
		host        string
	}{
		{2, 2, "enterprise.beefapi.com"},
		{1, 3, "enterprise.beefapi.com"},
		{1, 2, "beefapi.com"},
	} {
		wDenied := httptest.NewRecorder()
		cDenied, _ := gin.CreateTestContext(wDenied)
		cDenied.Request = httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/video-subtitle-erase/tasks/erase-owned-1", nil)
		cDenied.Set("id", tc.user)
		common.SetContextKey(cDenied, constant.ContextKeyTokenId, tc.token)
		cDenied.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
		GetMPSSubtitleEraseTask(cDenied)
		require.Equal(t, http.StatusNotFound, wDenied.Code)
	}

	// Content redirects to saved managed object without API streaming
	wContent := httptest.NewRecorder()
	cContent, _ := gin.CreateTestContext(wContent)
	cContent.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-subtitle-erase/tasks/erase-owned-1/content", nil)
	cContent.Set("id", 1)
	common.SetContextKey(cContent, constant.ContextKeyTokenId, 2)
	cContent.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	MPSSubtitleEraseContent(cContent)
	require.Equal(t, http.StatusTemporaryRedirect, wContent.Code)
	require.Equal(t, "https://images.example.invalid/o/video-token", wContent.Header().Get("Location"))
	require.Zero(t, store.gets)

	// Standalone completed MPS task returns absolute result_url (via ServerAddress) and relative content_url without COS host leak.
	oldAddr := system_setting.ServerAddress
	system_setting.ServerAddress = "https://enterprise.beefapi.com/"
	t.Cleanup(func() { system_setting.ServerAddress = oldAddr })

	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	httpClient := service.GetHttpClient()
	oldTransport := httpClient.Transport
	httpClient.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		h := make(http.Header)
		h.Set("Content-Length", "4096")
		return &http.Response{StatusCode: http.StatusOK, ContentLength: 4096, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	t.Cleanup(func() { httpClient.Transport = oldTransport })

	standaloneID := "erase-standalone-1"
	hexID := tencentmps.StagingObjectHex(standaloneID)
	dataBytes, _ := common.Marshal(map[string]any{"output_path": "/mps-transient/v1/" + hexID + ".mp4"})
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:     72,
		Type:   constant.ChannelTypeTencent,
		Status: common.ChannelStatusEnabled,
		Key:    "mps|ap-guangzhou|example-media-1250000000|AKIDSECRET|SKSECRET",
	}).Error)
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID:     standaloneID,
		FinishTime: time.Now().Unix(),
		UserId:     1,
		ChannelId:  72,
		Platform:   constant.TaskPlatformMPSSubtitleErase,
		Action:     "subtitle_erase",
		Status:     model.TaskStatusSuccess,
		Quota:      75000,
		Data:       dataBytes,
		Properties: model.Properties{OriginModelName: ratio_setting.MPSSubtitleErase},
		PrivateData: model.TaskPrivateData{
			TokenId:        2,
			WalletMarket:   model.WalletMarketEnterprise,
			UpstreamTaskID: "2600010949-WorkflowTask-standalone",
			Key:            "mps|ap-guangzhou|example-media-1250000000|AKIDSECRET|SKSECRET",
			BillingState:   model.TaskBillingSettled,
		},
	}).Error)

	wStandalone := httptest.NewRecorder()
	cStandalone, _ := gin.CreateTestContext(wStandalone)
	cStandalone.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-subtitle-erase/tasks/"+standaloneID, nil)
	cStandalone.Set("id", 1)
	common.SetContextKey(cStandalone, constant.ContextKeyTokenId, 2)
	cStandalone.Params = gin.Params{{Key: "task_id", Value: standaloneID}}
	GetMPSSubtitleEraseTask(cStandalone)
	require.Equal(t, http.StatusOK, wStandalone.Code, wStandalone.Body.String())
	require.Equal(t, "completed", gjson.Get(wStandalone.Body.String(), "status").String())
	require.Equal(t, "https://enterprise.beefapi.com/v1/video-subtitle-erase/tasks/"+standaloneID+"/content", gjson.Get(wStandalone.Body.String(), "result_url").String())
	require.Equal(t, "/v1/video-subtitle-erase/tasks/"+standaloneID+"/content", gjson.Get(wStandalone.Body.String(), "content_url").String())
	require.NotContains(t, wStandalone.Body.String(), "example-media-1250000000")
	require.NotContains(t, wStandalone.Body.String(), "AKIDSECRET")

	// Smart erase unified capabilities + OCR/watermark/privacy estimates + subtitles endpoint
	subCap := service.ManagedMPSSubtitleEraseCapability()
	require.NotContains(t, subCap.Options, "erase_type")
	require.NotContains(t, subCap.Options, "watermark_model")
	require.NotContains(t, subCap.Options, "privacy_model")
	require.NotContains(t, subCap.Options, "privacy_targets")

	wSmartCap := httptest.NewRecorder()
	cSmartCap, _ := gin.CreateTestContext(wSmartCap)
	cSmartCap.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-smart-erase/capabilities", nil)
	cSmartCap.Set("token_site_scope", model.WalletMarketEnterprise)
	MPSSmartEraseCapabilities(cSmartCap)
	require.Equal(t, http.StatusOK, wSmartCap.Code)
	require.False(t, gjson.Get(wSmartCap.Body.String(), "enabled").Bool())
	require.Empty(t, gjson.Get(wSmartCap.Body.String(), "default_model").String())
	require.Equal(t, "advanced", gjson.Get(wSmartCap.Body.String(), "watermark_models.0").String())
	require.Contains(t, wSmartCap.Body.String(), `"subtitle"`)
	require.Contains(t, wSmartCap.Body.String(), `"watermark"`)
	require.Contains(t, wSmartCap.Body.String(), `"privacy"`)
	require.Contains(t, wSmartCap.Body.String(), `"mega"`)

	// 6s 720p subtitle erase + translate (+0.80 CNY/min => 2.30 CNY/min => 0.23 CNY)
	wTransEst := httptest.NewRecorder()
	cTransEst, _ := gin.CreateTestContext(wTransEst)
	cTransEst.Request = httptest.NewRequest(http.MethodPost, "https://enterprise.beefapi.com/v1/video-smart-erase/estimate",
		strings.NewReader(`{"model":"video-subtitle-erase","erase_type":"subtitle","translate":true,"translate_dst_lang":"en","subtitle_format":"srt","width":1280,"height":720,"duration_seconds":6}`))
	cTransEst.Request.Header.Set("Content-Type", "application/json")
	cTransEst.Set("token_site_scope", model.WalletMarketEnterprise)
	common.SetContextKey(cTransEst, constant.ContextKeyOriginalModel, ratio_setting.MPSSubtitleErase)
	common.SetContextKey(cTransEst, constant.ContextKeyChannelType, constant.ChannelTypeTencent)
	common.SetContextKey(cTransEst, constant.ContextKeyChannelKey, "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456")
	EstimateMPSSubtitleErase(cTransEst)
	require.Equal(t, http.StatusOK, wTransEst.Code, wTransEst.Body.String())
	require.InDelta(t, 0.23, gjson.Get(wTransEst.Body.String(), "reservation").Float(), 1e-6)

	// Subtitles endpoint serves JSON and raw SRT from persisted task receipt without hitting COS
	subTaskID := "erase-subtitles-1"
	subReceiptBytes, _ := common.Marshal(map[string]any{
		"output_path":             "/mps-transient/v1/" + tencentmps.StagingObjectHex(subTaskID) + ".mp4",
		"subtitle_format":         "srt",
		"origin_subtitle_text":    "1\n00:00:00,000 --> 00:00:02,000\n你好世界\n",
		"translate_subtitle_text": "1\n00:00:00,000 --> 00:00:02,000\nHello World\n",
		"translate_dst_lang":      "en",
	})
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID:     subTaskID,
		FinishTime: time.Now().Unix(),
		UserId:     1,
		ChannelId:  72,
		Platform:   constant.TaskPlatformMPSSubtitleErase,
		Action:     "subtitle_erase",
		Status:     model.TaskStatusSuccess,
		Quota:      115000,
		Data:       subReceiptBytes,
		Properties: model.Properties{OriginModelName: ratio_setting.MPSSubtitleErase},
		PrivateData: model.TaskPrivateData{
			TokenId:            2,
			WalletMarket:       model.WalletMarketEnterprise,
			ResultObjectKey:    key,
			VideoDeliveryState: "ready",
			Key:                "mps|ap-guangzhou|example-media-1250000000|AKIDSECRET|SKSECRET",
			BillingState:       model.TaskBillingSettled,
		},
	}).Error)

	// Task receipt exposes subtitles metadata
	wSubTask := httptest.NewRecorder()
	cSubTask, _ := gin.CreateTestContext(wSubTask)
	cSubTask.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-subtitle-erase/tasks/"+subTaskID, nil)
	cSubTask.Set("id", 1)
	common.SetContextKey(cSubTask, constant.ContextKeyTokenId, 2)
	cSubTask.Params = gin.Params{{Key: "task_id", Value: subTaskID}}
	GetMPSSubtitleEraseTask(cSubTask)
	require.Equal(t, http.StatusOK, wSubTask.Code, wSubTask.Body.String())
	require.Equal(t, "srt", gjson.Get(wSubTask.Body.String(), "subtitles.format").String())
	require.Contains(t, gjson.Get(wSubTask.Body.String(), "subtitles.origin_text").String(), "你好世界")
	require.Contains(t, gjson.Get(wSubTask.Body.String(), "subtitles.translated_text").String(), "Hello World")

	// Direct /subtitles?kind=translated downloads text/plain SRT
	wSubRaw := httptest.NewRecorder()
	cSubRaw, _ := gin.CreateTestContext(wSubRaw)
	cSubRaw.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-subtitle-erase/tasks/"+subTaskID+"/subtitles?kind=translated", nil)
	cSubRaw.Set("id", 1)
	common.SetContextKey(cSubRaw, constant.ContextKeyTokenId, 2)
	cSubRaw.Params = gin.Params{{Key: "task_id", Value: subTaskID}}
	MPSSubtitleEraseSubtitles(cSubRaw)
	require.Equal(t, http.StatusOK, wSubRaw.Code)
	require.Contains(t, wSubRaw.Body.String(), "Hello World")

	// Paid subtitle durability: if poll-time hydration missed and COS GET fails during staging cleanup,
	// CleanupMPSTransferredTaskStaging retains the COS .srt object; once COS recovers, GET /subtitles
	// hydrates, persists into task.Data, and deletes the staged .srt object.
	lateSubID := "erase-subtitles-late-1"
	lateHex := tencentmps.StagingObjectHex(lateSubID)
	lateSrtPath := "/mps-transient/v1/" + lateHex + "_origin.srt"
	lateBytes, _ := common.Marshal(map[string]any{
		"output_path":          "/mps-transient/v1/" + lateHex + ".mp4",
		"subtitle_format":      "srt",
		"origin_subtitle_path": lateSrtPath,
	})
	lateTask := &model.Task{
		TaskID:     lateSubID,
		FinishTime: time.Now().Unix(),
		UserId:     1,
		ChannelId:  72,
		Platform:   constant.TaskPlatformMPSSubtitleErase,
		Action:     "subtitle_erase",
		Status:     model.TaskStatusSuccess,
		Quota:      105000,
		Data:       lateBytes,
		Properties: model.Properties{OriginModelName: ratio_setting.MPSSubtitleErase},
		PrivateData: model.TaskPrivateData{
			TokenId:            2,
			WalletMarket:       model.WalletMarketEnterprise,
			ResultObjectKey:    key,
			VideoDeliveryState: "ready",
			Key:                "mps|ap-guangzhou|example-media-1250000000|AKIDSECRET|SKSECRET",
			BillingState:       model.TaskBillingSettled,
		},
	}
	require.NoError(t, model.DB.Create(lateTask).Error)

	var cosHealthy atomic.Bool
	var delMu sync.Mutex
	var deletedPaths []string
	hasDeleted := func(target string) bool {
		delMu.Lock()
		defer delMu.Unlock()
		for _, p := range deletedPaths {
			if p == target {
				return true
			}
		}
		return false
	}
	httpClient.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodDelete {
			delMu.Lock()
			deletedPaths = append(deletedPaths, req.URL.Path)
			delMu.Unlock()
			return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, ".srt") {
			if !cosHealthy.Load() {
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("cos transient error"))}, nil
			}
			body := "1\n00:00:00,000 --> 00:00:02,000\n延迟恢复字幕\n"
			if strings.Contains(req.URL.Path, "_en.srt") {
				body = "1\n00:00:00,000 --> 00:00:02,000\nDelayed Subtitle\n"
			}
			h := make(http.Header)
			return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
	})

	service.CleanupMPSTransferredTaskStaging(cSubRaw.Request.Context(), lateTask.ID)
	require.False(t, hasDeleted(lateSrtPath), "unpersisted paid subtitle object must not be deleted while COS GET fails")

	cosHealthy.Store(true)
	wLateSub := httptest.NewRecorder()
	cLateSub, _ := gin.CreateTestContext(wLateSub)
	cLateSub.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-smart-erase/tasks/"+lateSubID+"/subtitles?kind=origin", nil)
	cLateSub.Set("id", 1)
	common.SetContextKey(cLateSub, constant.ContextKeyTokenId, 2)
	cLateSub.Params = gin.Params{{Key: "task_id", Value: lateSubID}}
	MPSSubtitleEraseSubtitles(cLateSub)
	require.Equal(t, http.StatusOK, wLateSub.Code, wLateSub.Body.String())
	require.Contains(t, wLateSub.Body.String(), "延迟恢复字幕")
	require.True(t, hasDeleted(lateSrtPath), "hydrated and persisted subtitle object must be cleaned up once VideoDeliveryState is ready")

	var refreshed model.Task
	require.NoError(t, model.DB.First(&refreshed, lateTask.ID).Error)
	require.Contains(t, gjson.GetBytes(refreshed.Data, "origin_subtitle_text").String(), "延迟恢复字幕")
	require.Equal(t, "/mps-transient/v1/"+lateHex+".mp4", gjson.GetBytes(refreshed.Data, "output_path").String())

	// Managed-media-v1 projection also hydrates retained COS subtitle objects into metadata.subtitles after poll-time failure.
	managedSubID := "erase-subtitles-managed-1"
	managedHex := tencentmps.StagingObjectHex(managedSubID)
	managedOriginPath := "/mps-transient/v1/" + managedHex + "_origin.srt"
	managedBytes, _ := common.Marshal(map[string]any{
		"output_path":          "/mps-transient/v1/" + managedHex + ".mp4",
		"subtitle_format":      "srt",
		"origin_subtitle_path": managedOriginPath,
	})
	managedTask := &model.Task{
		TaskID:     managedSubID,
		FinishTime: time.Now().Unix(),
		UserId:     1,
		ChannelId:  72,
		Platform:   constant.TaskPlatformMPSSubtitleErase,
		Action:     "subtitle_erase",
		Status:     model.TaskStatusSuccess,
		Quota:      105000,
		Data:       managedBytes,
		Properties: model.Properties{OriginModelName: ratio_setting.MPSSubtitleErase},
		PrivateData: model.TaskPrivateData{
			TokenId:            2,
			WalletMarket:       model.WalletMarketEnterprise,
			MediaProtocol:      constant.ManagedMediaProtocolV1,
			ResultObjectKey:    key,
			VideoDeliveryState: "ready",
			Key:                "mps|ap-guangzhou|example-media-1250000000|AKIDSECRET|SKSECRET",
			BillingState:       model.TaskBillingSettled,
		},
	}
	require.NoError(t, model.DB.AutoMigrate(&model.VideoSubmission{}, &model.VideoBatch{}))
	require.NoError(t, model.DB.Create(managedTask).Error)
	managedCaller := service.MediaTaskCaller{
		UserID:  1,
		TokenID: 2,
		Market:  model.WalletMarketEnterprise,
	}
	managedRef := "video/managed-sub-1"
	require.NoError(t, model.DB.Create(&model.VideoSubmission{
		ID:             service.VideoSubmissionIdentity(managedCaller, managedRef),
		UserID:         1,
		TokenID:        2,
		Market:         model.WalletMarketEnterprise,
		PublicTaskID:   managedSubID,
		TaskID:         managedTask.ID,
		State:          "accepted",
		RequestedCount: 1,
	}).Error)
	managedOut, err := service.ResolveManagedVideoTask(context.Background(), managedCaller, managedRef)
	require.NoError(t, err)
	require.Equal(t, "completed", managedOut.Status)
	require.Contains(t, string(managedOut.Metadata["subtitles"]), "延迟恢复字幕")
	require.True(t, hasDeleted(managedOriginPath))

	// Concurrent /subtitles requests for origin and translated merge transactionally without clobbering output_path or sibling text.
	concSubID := "erase-subtitles-conc-1"
	concHex := tencentmps.StagingObjectHex(concSubID)
	concOriginPath := "/mps-transient/v1/" + concHex + "_origin.srt"
	concTransPath := "/mps-transient/v1/" + concHex + "_en.srt"
	concBytes, _ := common.Marshal(map[string]any{
		"output_path":             "/mps-transient/v1/" + concHex + ".mp4",
		"subtitle_format":         "srt",
		"origin_subtitle_path":    concOriginPath,
		"translate_subtitle_path": concTransPath,
		"translate_dst_lang":      "en",
	})
	concTask := &model.Task{
		TaskID:     concSubID,
		FinishTime: time.Now().Unix(),
		UserId:     1,
		ChannelId:  72,
		Platform:   constant.TaskPlatformMPSSubtitleErase,
		Action:     "subtitle_erase",
		Status:     model.TaskStatusSuccess,
		Quota:      115000,
		Data:       concBytes,
		Properties: model.Properties{OriginModelName: ratio_setting.MPSSubtitleErase},
		PrivateData: model.TaskPrivateData{
			TokenId:            2,
			WalletMarket:       model.WalletMarketEnterprise,
			ResultObjectKey:    key,
			VideoDeliveryState: "ready",
			Key:                "mps|ap-guangzhou|example-media-1250000000|AKIDSECRET|SKSECRET",
			BillingState:       model.TaskBillingSettled,
		},
	}
	require.NoError(t, model.DB.Create(concTask).Error)
	var wg sync.WaitGroup
	for _, kind := range []string{"origin", "translated"} {
		wg.Add(1)
		go func(k string) {
			defer wg.Done()
			wConc := httptest.NewRecorder()
			cConc, _ := gin.CreateTestContext(wConc)
			cConc.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-smart-erase/tasks/"+concSubID+"/subtitles?kind="+k, nil)
			cConc.Set("id", 1)
			common.SetContextKey(cConc, constant.ContextKeyTokenId, 2)
			cConc.Params = gin.Params{{Key: "task_id", Value: concSubID}}
			MPSSubtitleEraseSubtitles(cConc)
			require.Equal(t, http.StatusOK, wConc.Code)
		}(kind)
	}
	wg.Wait()
	var concRefreshed model.Task
	require.NoError(t, model.DB.First(&concRefreshed, concTask.ID).Error)
	require.Equal(t, "/mps-transient/v1/"+concHex+".mp4", gjson.GetBytes(concRefreshed.Data, "output_path").String())
	require.Contains(t, gjson.GetBytes(concRefreshed.Data, "origin_subtitle_text").String(), "延迟恢复字幕")
	require.Contains(t, gjson.GetBytes(concRefreshed.Data, "translate_subtitle_text").String(), "Delayed Subtitle")

	// Unsaved/deleted row (RowsAffected=0) never deletes COS subtitle object even if COS read succeeds.
	ghostID := "erase-subtitles-ghost-1"
	ghostHex := tencentmps.StagingObjectHex(ghostID)
	ghostOriginPath := "/mps-transient/v1/" + ghostHex + "_origin.srt"
	ghostBytes, _ := common.Marshal(map[string]any{
		"output_path":          "/mps-transient/v1/" + ghostHex + ".mp4",
		"origin_subtitle_path": ghostOriginPath,
	})
	ghostTask := &model.Task{
		ID:        999999,
		TaskID:    ghostID,
		UserId:    1,
		ChannelId: 72,
		Platform:  constant.TaskPlatformMPSSubtitleErase,
		Status:    model.TaskStatusSuccess,
		Data:      ghostBytes,
		PrivateData: model.TaskPrivateData{
			VideoDeliveryState: "ready",
			Key:                "mps|ap-guangzhou|example-media-1250000000|AKIDSECRET|SKSECRET",
		},
	}
	ghostSubs, ghostOK := service.GetMPSTaskSubtitles(context.Background(), ghostTask)
	require.True(t, ghostOK)
	require.Contains(t, ghostSubs.OriginText, "延迟恢复字幕")
	require.False(t, hasDeleted(ghostOriginPath), "must not delete COS subtitle object when DB row update affected 0 rows")
}

func TestMPSPerModelMarkupDisplayParityAndMixedMaxDuration(t *testing.T) {
	db := setupMPSControllerTestDB(t)
	oldGroups, oldBook := ratio_setting.GroupRatio2JSONString(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"企业":1}`))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"video-subtitle-erase":{"fixed_cny":1.5,"input_cny":0,"output_cny":0},
		"video-subtitle-erase-mega":{"fixed_cny":30,"input_cny":0,"output_cny":0},
		"video-watermark-erase":{"fixed_cny":1.5,"input_cny":0,"output_cny":0},
		"video-privacy-protect":{"fixed_cny":1,"input_cny":0,"output_cny":0},
		"tencent-video-enhance-anime":{"fixed_cny":1.399,"input_cny":0,"output_cny":0},
		"tencent-video-enhance-real":{"fixed_cny":1.399,"input_cny":0,"output_cny":0},
		"flashvsr-plus-beeftv":{"video_pricing":{"mode":"seconds","rates":{"1080p":{"output":0.05},"2k":{"output":0.08},"4k":{"output":0.15}}}}
	}`))
	srcGroup, ok := ratio_setting.EnterprisePricedModelSourceGroup(ratio_setting.MPSSubtitleErase)
	require.True(t, ok)

	mpsModels := strings.Join([]string{
		ratio_setting.MPSSubtitleErase,
		ratio_setting.MPSSubtitleEraseMega,
		ratio_setting.MPSWatermarkErase,
		ratio_setting.MPSPrivacyProtect,
		ratio_setting.MPSEnhanceAnime,
		ratio_setting.MPSEnhanceReal,
	}, ",")
	settingJSON := `{"mps_upscale":{"markup":1.5,"model_markups":{"tencent-video-enhance-anime":2.0,"video-subtitle-erase-mega":1.25}}}`
	require.NoError(t, db.Create(&model.Channel{
		Id:      81,
		Type:    constant.ChannelTypeTencent,
		Status:  common.ChannelStatusEnabled,
		Models:  mpsModels,
		Group:   srcGroup,
		Key:     "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
		Setting: &settingJSON,
	}).Error)
	for _, m := range strings.Split(mpsModels, ",") {
		require.NoError(t, db.Create(&model.Ability{
			ChannelId: 81,
			Model:     m,
			Group:     srcGroup,
			Enabled:   true,
		}).Error)
	}
	falSetting := `{"fal_upscale":{"usd_cny":7.2,"reserve_usd":{}}}`
	falGroup, falOK := ratio_setting.EnterprisePricedModelSourceGroup(ratio_setting.FlashVSRPlusBeefTV)
	require.True(t, falOK)
	require.NoError(t, db.Create(&model.Channel{
		Id:      82,
		Type:    constant.ChannelTypeFal,
		Status:  common.ChannelStatusEnabled,
		Models:  ratio_setting.FlashVSRPlusBeefTV,
		Group:   falGroup,
		BaseURL: strPtr("https://flashvsr.example.com"),
		Key:     "sk-selfhosted-test",
		Setting: &falSetting,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		ChannelId: 82,
		Model:     ratio_setting.FlashVSRPlusBeefTV,
		Group:     falGroup,
		Enabled:   true,
	}).Error)

	// 1. Capabilities return MPS=600, FlashVSR+=60, top-level=600
	wUp := httptest.NewRecorder()
	cUp, _ := gin.CreateTestContext(wUp)
	cUp.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/media-upscale/capabilities", nil)
	cUp.Set("token_site_scope", model.WalletMarketEnterprise)
	FalUpscaleCapabilities(cUp)
	require.Equal(t, http.StatusOK, wUp.Code)
	require.Equal(t, int64(600), gjson.Get(wUp.Body.String(), "max_video_seconds").Int())
	seen := map[string]int64{}
	labels := map[string]string{}
	for _, item := range gjson.Get(wUp.Body.String(), "supported_models").Array() {
		id := item.Get("id").String()
		seen[id] = item.Get("max_video_seconds").Int()
		labels[id] = item.Get("label").String()
	}
	require.Equal(t, int64(600), seen[ratio_setting.MPSEnhanceAnime])
	require.Equal(t, int64(600), seen[ratio_setting.MPSEnhanceReal])
	require.Equal(t, int64(60), seen[ratio_setting.FlashVSRPlusBeefTV])
	require.Equal(t, "短视频超分", labels[ratio_setting.FlashVSRPlusBeefTV])
	require.Equal(t, "长视频 · 实拍清晰", labels[ratio_setting.MPSEnhanceReal])
	require.Equal(t, "长视频 · 动漫 / AI 清晰", labels[ratio_setting.MPSEnhanceAnime])

	// 2. Subtitle/smart-erase capabilities reflect base 1.5x and Mega 1.25x
	wSub := httptest.NewRecorder()
	cSub, _ := gin.CreateTestContext(wSub)
	cSub.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-subtitle-erase/capabilities", nil)
	cSub.Set("token_site_scope", model.WalletMarketEnterprise)
	MPSSubtitleEraseCapabilities(cSub)
	require.Equal(t, http.StatusOK, wSub.Code)
	require.InDelta(t, 2.25, gjson.Get(wSub.Body.String(), "rates_cny_per_minute.720p").Float(), 1e-6)
	require.InDelta(t, 4.50, gjson.Get(wSub.Body.String(), "rates_cny_per_minute.1080p").Float(), 1e-6)
	require.InDelta(t, 93.75, gjson.Get(wSub.Body.String(), "smart_erase.rates_cny_per_minute.subtitle_mega.1080p").Float(), 1e-6)
	require.InDelta(t, 0.90, gjson.Get(wSub.Body.String(), "smart_erase.rates_cny_per_minute.addons_cny_per_minute.ocr_extract").Float(), 1e-6)

	// 3. Enterprise price catalog matches exact effective markups
	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: ratio_setting.MPSEnhanceAnime},
		{ModelName: ratio_setting.MPSEnhanceReal},
		{ModelName: ratio_setting.MPSSubtitleErase},
		{ModelName: ratio_setting.MPSSubtitleEraseMega},
		{ModelName: ratio_setting.MPSWatermarkErase},
	})
	byName := map[string]enterpriseModelPrice{}
	for _, r := range rows {
		byName[r.ModelName] = r
	}
	require.InDelta(t, (3.095*2.0)/60.0, byName[ratio_setting.MPSEnhanceAnime].PerSecond["1080p"], 1e-6)
	require.InDelta(t, (3.095*1.5)/60.0, byName[ratio_setting.MPSEnhanceReal].PerSecond["1080p"], 1e-6)
	require.InDelta(t, (3.0*1.5)/60.0, byName[ratio_setting.MPSSubtitleErase].PerSecond["1080p"], 1e-6)
	require.InDelta(t, (75.0*1.25)/60.0, byName[ratio_setting.MPSSubtitleEraseMega].PerSecond["1080p"], 1e-6)
	require.Contains(t, byName[ratio_setting.MPSWatermarkErase].Note, "¥0.20~¥2.01/分钟")

	// 4. EstimateMPSSubtitleErase returns marked-up rate_cny_per_minute matching reservation (without exposing raw markup)
	wEst := httptest.NewRecorder()
	cEst, _ := gin.CreateTestContext(wEst)
	cEst.Request = httptest.NewRequest(http.MethodPost, "https://enterprise.beefapi.com/v1/video-subtitle-erase/estimate",
		strings.NewReader(`{"model":"video-subtitle-erase","erase_method":"auto","subtitle_model":"standard","width":1920,"height":1080,"duration_seconds":6}`))
	cEst.Request.Header.Set("Content-Type", "application/json")
	cEst.Set("token_site_scope", model.WalletMarketEnterprise)
	common.SetContextKey(cEst, constant.ContextKeyOriginalModel, ratio_setting.MPSSubtitleErase)
	common.SetContextKey(cEst, constant.ContextKeyChannelType, constant.ChannelTypeTencent)
	common.SetContextKey(cEst, constant.ContextKeyChannelKey, "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456")
	common.SetContextKey(cEst, constant.ContextKeyChannelSetting, dto.ChannelSettings{
		MPSUpscale: &dto.MPSUpscaleSettings{
			Markup:       1.5,
			ModelMarkups: map[string]float64{ratio_setting.MPSEnhanceAnime: 2.0, ratio_setting.MPSSubtitleEraseMega: 1.25},
		},
	})
	EstimateMPSSubtitleErase(cEst)
	require.Equal(t, http.StatusOK, wEst.Code, wEst.Body.String())
	require.InDelta(t, 4.50, gjson.Get(wEst.Body.String(), "rate_cny_per_minute").Float(), 1e-6)
	require.InDelta(t, 4.50, gjson.Get(wEst.Body.String(), "rate_per_minute_cny").Float(), 1e-6)
	require.InDelta(t, 0.45, gjson.Get(wEst.Body.String(), "reservation").Float(), 1e-6)
	require.False(t, gjson.Get(wEst.Body.String(), "markup").Exists())

	// 5. Alias models fall back to ready video-subtitle-erase channel when dedicated abilities are absent
	require.NoError(t, db.Where("model IN ?", []string{
		ratio_setting.MPSSubtitleEraseMega,
		ratio_setting.MPSWatermarkErase,
		ratio_setting.MPSPrivacyProtect,
	}).Delete(&model.Ability{}).Error)
	wAlias := httptest.NewRecorder()
	cAlias, _ := gin.CreateTestContext(wAlias)
	cAlias.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/video-smart-erase/capabilities", nil)
	cAlias.Set("token_site_scope", model.WalletMarketEnterprise)
	MPSSmartEraseCapabilities(cAlias)
	require.Equal(t, http.StatusOK, wAlias.Code)
	require.InDelta(t, 4.50, gjson.Get(wAlias.Body.String(), "rates_cny_per_minute.subtitle_standard.1080p").Float(), 1e-6)
	require.InDelta(t, 93.75, gjson.Get(wAlias.Body.String(), "rates_cny_per_minute.subtitle_mega.1080p").Float(), 1e-6)
	require.InDelta(t, 3.00, gjson.Get(wAlias.Body.String(), "rates_cny_per_minute.privacy.1080p").Float(), 1e-6)

	// 6. Transient channel cooldown must not drop displayed catalog markup back to 1.0x
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 81).Update("cooldown_until", common.GetTimestamp()+3600).Error)
	require.InDelta(t, 2.0, service.ResolveMPSDisplayMarkup(srcGroup, ratio_setting.MPSEnhanceAnime), 1e-6)
	require.InDelta(t, 1.25, service.ResolveMPSDisplayMarkup(srcGroup, ratio_setting.MPSSubtitleEraseMega), 1e-6)
}

func strPtr(s string) *string { return &s }

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
