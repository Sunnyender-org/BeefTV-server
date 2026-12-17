package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestKlingV4VideoCapabilitiesAndPricingProjection(t *testing.T) {
	require.True(t, model.IsBeefTVCatalogChannel(constant.ChannelTypeKlingV4, "https://api-beijing.klingai.com"))

	v4 := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
	v4.ID = ratio_setting.KlingV4Model
	v4.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 1.0, Input: 0.6},
			"1080p": {Output: 1.5, Input: 0.9, HDR: 0.3},
			"4k":    {Output: 3.5, Input: 2.1, HDR: 0.5},
		},
	}
	require.True(t, ratio_setting.VideoSpecAllowsChannel(v4, constant.ChannelTypeKlingV4))
	require.False(t, ratio_setting.VideoSpecAllowsChannel(v4, constant.ChannelTypeKling))

	cost, err := v4.Pricing.CostSecondsWithHDR("4k", 5, 0, 0, true)
	require.NoError(t, err)
	require.InDelta(t, 20.0, cost, 1e-9)

	entry := &dto.OpenAIModels{Id: ratio_setting.KlingV4Model}
	projectVideoModelCapabilities(entry, v4)
	require.NotNil(t, entry.VideoCapabilities)
	require.NotNil(t, entry.VideoPricing)
	require.Equal(t, "kling_v4_seconds", entry.VideoPricing["mode"])
	require.Equal(t, true, entry.VideoCapabilities["middleFrame"])
	opRefs := entry.VideoCapabilities["operationReferences"].(map[string]any)
	require.Equal(t, 10, opRefs["image_to_video"].(map[string]any)["maxImages"])
	controls := entry.VideoCapabilities["controls"].(map[string]any)
	require.Equal(t, []string{"sdr", "hdr"}, controls["dynamicRange"])
	require.Equal(t, []string{"native", "original"}, controls["audio"])
	require.Equal(t, 7, controls["maxElements"])
	require.Equal(t, 3, controls["maxVoices"])

	// When no HDR rates are configured, dynamicRange must NOT be advertised
	v4NoHDR := v4
	v4NoHDR.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 1.0, Input: 0.6},
			"1080p": {Output: 1.5, Input: 0.9},
			"4k":    {Output: 3.5, Input: 2.1},
		},
	}
	noHDREntry := &dto.OpenAIModels{Id: ratio_setting.KlingV4Model}
	projectVideoModelCapabilities(noHDREntry, v4NoHDR)
	_, hasNoHDR := noHDREntry.VideoCapabilities["controls"].(map[string]any)["dynamicRange"]
	require.False(t, hasNoHDR)

	// Partial HDR (1080p configured, 4k missing) must NOT over-advertise dynamicRange
	v4PartialHDR := v4
	v4PartialHDR.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 1.0, Input: 0.6},
			"1080p": {Output: 1.5, Input: 0.9, HDR: 0.3},
			"4k":    {Output: 3.5, Input: 2.1},
		},
	}
	partialHDREntry := &dto.OpenAIModels{Id: ratio_setting.KlingV4Model}
	projectVideoModelCapabilities(partialHDREntry, v4PartialHDR)
	_, hasPartialHDR := partialHDREntry.VideoCapabilities["controls"].(map[string]any)["dynamicRange"]
	require.False(t, hasPartialHDR)

	// VideoOnlyTaskRoute recognizes kling-4.0 and kling-4.0-flash
	route, ok := common.VideoOnlyTaskRoute(constant.KlingV4VideoModel)
	require.True(t, ok)
	require.Equal(t, "/v1/videos", route)
	route, ok = common.VideoOnlyTaskRoute(constant.KlingV4FlashVideoModel)
	require.True(t, ok)
	require.Equal(t, "/v1/videos", route)

	// Enterprise CNY pricebook accepts kling_v4_seconds + HDR on 1080p/4k and rejects invalid HDR
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-4.0": {"video_pricing": {"mode": "kling_v4_seconds", "rates": {"720p": {"output": 1.0, "reference_video": 0.6}, "1080p": {"output": 1.5, "reference_video": 0.9, "hdr": 0.3}, "4k": {"output": 3.5, "reference_video": 2.1, "hdr": 0.5}}}},
		"kling-4.0-flash": {"video_pricing": {"mode": "kling_v4_seconds", "rates": {"720p": {"output": 0.6, "reference_video": 0.4}}}}
	}`))
	require.Error(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-4.0-flash": {"video_pricing": {"mode": "kling_v4_seconds", "rates": {"720p": {"output": 0.6, "reference_video": 0.4, "hdr": 0.2}}}}
	}`))
	require.Error(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-4.0": {"video_pricing": {"mode": "kling_v4_seconds", "rates": {"720p": {"output": 1.0, "reference_video": 0.6, "hdr": 0.2}}}}
	}`))

	flash := ratio_setting.KlingV4FlashTemplate()
	flash.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p": {Output: 0.6, Input: 0.4},
		},
	}
	flashEntry := &dto.OpenAIModels{Id: constant.KlingV4FlashVideoModel}
	projectVideoModelCapabilities(flashEntry, flash)
	require.NotNil(t, flashEntry.VideoCapabilities)
	require.Equal(t, false, flashEntry.VideoCapabilities["middleFrame"])
	flashControls := flashEntry.VideoCapabilities["controls"].(map[string]any)
	_, hasDR := flashControls["dynamicRange"]
	require.False(t, hasDR)
}

func TestKlingImage40QuoteEstimateSupports2K4K8KAndZeroFreeRefs(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook)) })

	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-image-4.0/standard/2K": {"fixed_cny": 0.40},
		"kling-image-4.0/standard/4K": {"fixed_cny": 0.60},
		"kling-image-4.0/standard/8K": {"fixed_cny": 1.00},
		"kling-image-4.0/reference": {"fixed_cny": 0.02}
	}`))

	table := ratio_setting.ImagePrices(constant.KlingImage40Model, ratio_setting.EnterpriseCNYPricebookID)
	require.NotNil(t, table)
	quoteTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName:       constant.KlingImage40Model,
		Mode:            "per_request",
		ImagePriceTable: table,
	})
	require.True(t, ok)

	// 8K + 2 reference images = 1.00 + 0.04 = ¥1.04
	item := quotePricingTarget(quoteTable, PricingEstimateTarget{
		Kind:            "image",
		Model:           constant.KlingImage40Model,
		Size:            "8K",
		Count:           1,
		ReferenceImages: 2,
	})
	require.NotNil(t, item.Amount)
	require.InDelta(t, 1.04, *item.Amount, 1e-9)

	// 4K + 1 reference image = 0.60 + 0.02 = ¥0.62
	item4K := quotePricingTarget(quoteTable, PricingEstimateTarget{
		Kind:            "image",
		Model:           constant.KlingImage40Model,
		Size:            "4K",
		Count:           1,
		ReferenceImages: 1,
	})
	require.NotNil(t, item4K.Amount)
	require.InDelta(t, 0.62, *item4K.Amount, 1e-9)
}

func TestKlingV4ShouldRetryGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Ambiguous 500 without video_submission_rejected must NOT retry
	c500, _ := gin.CreateTestContext(httptest.NewRecorder())
	c500.Set("channel_type", constant.ChannelTypeKlingV4)
	require.False(t, shouldRetryTaskRelay(c500, 1, &dto.TaskError{StatusCode: http.StatusInternalServerError, Error: errors.New("boom")}, 2))

	// Explicit 429 concurrency rejection WITH video_submission_rejected MUST retry
	c429, _ := gin.CreateTestContext(httptest.NewRecorder())
	c429.Set("channel_type", constant.ChannelTypeKlingV4)
	c429.Set("video_submission_rejected", true)
	require.True(t, shouldRetryTaskRelay(c429, 1, &dto.TaskError{StatusCode: http.StatusTooManyRequests, Error: errors.New("code 1303")}, 2))

	// Tencent VOD Kling 4.0 shares the same non-idempotent guard:
	cVOD500, _ := gin.CreateTestContext(httptest.NewRecorder())
	cVOD500.Set("channel_type", constant.ChannelTypeTencent)
	cVOD500.Set(string(constant.ContextKeyChannelKey), "vod|1500044236|id|sec")
	cVOD500.Set(string(constant.ContextKeyUsingGroup), "企业")
	cVOD500.Set(string(constant.ContextKeyOriginalModel), constant.KlingV4VideoModel)
	cVOD500.Set("task_upstream_model", common.VODKling40UpstreamModel)
	require.False(t, shouldRetryTaskRelay(cVOD500, 1, &dto.TaskError{StatusCode: http.StatusInternalServerError, Error: errors.New("boom")}, 2))

	cVOD429, _ := gin.CreateTestContext(httptest.NewRecorder())
	cVOD429.Set("channel_type", constant.ChannelTypeTencent)
	cVOD429.Set(string(constant.ContextKeyChannelKey), "vod|1500044236|id|sec")
	cVOD429.Set(string(constant.ContextKeyUsingGroup), "企业")
	cVOD429.Set(string(constant.ContextKeyOriginalModel), constant.KlingV4VideoModel)
	cVOD429.Set("task_upstream_model", common.VODKling40UpstreamModel)
	cVOD429.Set("video_submission_rejected", true)
	require.True(t, shouldRetryTaskRelay(cVOD429, 1, &dto.TaskError{StatusCode: http.StatusTooManyRequests, Error: errors.New("RequestLimitExceeded")}, 2))
}

func TestKlingV4CapabilitiesGatedByEnabledChannelRoutes(t *testing.T) {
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
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{v4.ID: v4, flash.ID: flash})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	require.True(t, ratio_setting.VideoSpecAllowsChannel(v4, constant.ChannelTypeTencent))

	addChannel := func(ch model.Channel) {
		require.NoError(t, db.Create(&ch).Error)
		prio := int64(50)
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
				p := prio
				require.NoError(t, db.Create(&model.Ability{
					Group:     g,
					Model:     m,
					ChannelId: ch.Id,
					Enabled:   true,
					Priority:  &p,
					Weight:    1,
				}).Error)
			}
		}
	}

	vodMapping := `{"kling-4.0":"vod/Kling/4.0","kling-4.0-flash":"vod/Kling/4.0-flash"}`
	klingBase := "https://api-beijing.klingai.com"
	addChannel(model.Channel{
		Id: 801, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled,
		Key: "vod|1500044236|id|secret", Group: "vod_only,mixed", Models: "kling-4.0,kling-4.0-flash",
		ModelMapping: &vodMapping,
	})
	addChannel(model.Channel{
		Id: 802, Type: constant.ChannelTypeKlingV4, Status: common.ChannelStatusEnabled,
		Key: "ak|sk", BaseURL: &klingBase, Group: "direct_only,mixed", Models: "kling-4.0,kling-4.0-flash",
	})

	// 1. VOD-only kling-4.0: no HDR/elements/voices/reference_to_video; always outputs native audio (generateAudio.supported=false); exposes 2k, -1/3..30 enum, middleFrame, lastFrameOnly.
	vod40 := &dto.OpenAIModels{Id: constant.KlingV4VideoModel}
	projectVideoModelCapabilitiesForGroup(vod40, v4, "vod_only")
	require.Equal(t, []string{"text_to_video", "image_to_video"}, vod40.VideoCapabilities["operations"])
	require.Equal(t, []string{"1080p", "720p", "2k", "4k"}, vod40.VideoCapabilities["resolutions"])
	require.Equal(t, true, vod40.VideoCapabilities["middleFrame"])
	require.Equal(t, true, vod40.VideoCapabilities["lastFrameOnly"])
	require.Equal(t, map[string]any{"supported": false, "default": true}, vod40.VideoCapabilities["generateAudio"])
	require.Equal(t, map[string]any{"supported": false, "default": false}, vod40.VideoCapabilities["watermark"])
	require.NotContains(t, vod40.VideoCapabilities, "controls")
	durVOD := vod40.VideoCapabilities["duration"].(map[string]any)
	require.Equal(t, "enum", durVOD["selection"])
	durVals := durVOD["values"].([]int)
	require.Len(t, durVals, 29)
	require.Equal(t, -1, durVals[0])
	require.Equal(t, 3, durVals[1])
	require.Equal(t, 30, durVals[len(durVals)-1])

	// 2. VOD-only kling-4.0-flash: no middleFrame, no lastFrameOnly, maxImages=2, watermark supported (LogoAdd), exposes 720p/1080p/2k/4k.
	vodFlash := &dto.OpenAIModels{Id: constant.KlingV4FlashVideoModel}
	projectVideoModelCapabilitiesForGroup(vodFlash, flash, "vod_only")
	require.Equal(t, []string{"text_to_video", "image_to_video"}, vodFlash.VideoCapabilities["operations"])
	require.Equal(t, []string{"720p", "1080p", "2k", "4k"}, vodFlash.VideoCapabilities["resolutions"])
	require.Equal(t, false, vodFlash.VideoCapabilities["middleFrame"])
	require.NotContains(t, vodFlash.VideoCapabilities, "lastFrameOnly")
	require.Equal(t, map[string]any{"supported": true, "default": false}, vodFlash.VideoCapabilities["watermark"])
	require.Equal(t, map[string]any{"supported": false, "default": true}, vodFlash.VideoCapabilities["generateAudio"])
	require.NotContains(t, vodFlash.VideoCapabilities, "controls")
	flashOpRefs := vodFlash.VideoCapabilities["operationReferences"].(map[string]any)
	require.Equal(t, 2, flashOpRefs["image_to_video"].(map[string]any)["maxImages"])

	// 3. Direct-only kling-4.0: advertises HDR + omni controls, excludes 2k and generateAudio=false.
	direct40 := &dto.OpenAIModels{Id: constant.KlingV4VideoModel}
	projectVideoModelCapabilitiesForGroup(direct40, v4, "direct_only")
	require.Equal(t, []string{"text_to_video", "image_to_video", "reference_to_video"}, direct40.VideoCapabilities["operations"])
	require.Equal(t, []string{"1080p", "720p", "4k"}, direct40.VideoCapabilities["resolutions"])
	require.Equal(t, map[string]any{"supported": false, "default": true}, direct40.VideoCapabilities["generateAudio"])
	require.Equal(t, map[string]any{"supported": true, "default": false}, direct40.VideoCapabilities["watermark"])
	directControls := direct40.VideoCapabilities["controls"].(map[string]any)
	require.Equal(t, []string{"sdr", "hdr"}, directControls["dynamicRange"])
	require.Equal(t, 7, directControls["maxElements"])
	require.Equal(t, 3, directControls["maxVoices"])

	// 4. Mixed group keeps Direct capabilities while staying conservative on VOD-only options.
	mixed40 := &dto.OpenAIModels{Id: constant.KlingV4VideoModel}
	projectVideoModelCapabilitiesForGroup(mixed40, v4, "mixed")
	require.Equal(t, []string{"text_to_video", "image_to_video", "reference_to_video"}, mixed40.VideoCapabilities["operations"])
	require.Equal(t, []string{"1080p", "720p", "4k"}, mixed40.VideoCapabilities["resolutions"])
	require.Equal(t, map[string]any{"supported": false, "default": true}, mixed40.VideoCapabilities["generateAudio"])
	require.Equal(t, []string{"sdr", "hdr"}, mixed40.VideoCapabilities["controls"].(map[string]any)["dynamicRange"])

	// 5. Virtual "auto" group stays conservative.
	auto40 := &dto.OpenAIModels{Id: constant.KlingV4VideoModel}
	projectVideoModelCapabilitiesForGroup(auto40, v4, "auto")
	require.Equal(t, []string{"text_to_video", "image_to_video"}, auto40.VideoCapabilities["operations"])
	require.NotContains(t, auto40.VideoCapabilities, "controls")
	require.Equal(t, map[string]any{"supported": false, "default": true}, auto40.VideoCapabilities["generateAudio"])
	require.Equal(t, map[string]any{"supported": false, "default": false}, auto40.VideoCapabilities["watermark"])

	// 6. Disabled Direct channel with stale enabled ability must NOT pollute VOD-only capabilities.
	disabledDirect := model.Channel{
		Id: 803, Type: constant.ChannelTypeKlingV4, Status: common.ChannelStatusManuallyDisabled,
		Key: "ak|sk", BaseURL: &klingBase, Group: "stale_direct", Models: "kling-4.0",
	}
	require.NoError(t, db.Create(&disabledDirect).Error)
	prio50 := int64(50)
	require.NoError(t, db.Create(&model.Ability{
		Group: "stale_direct", Model: constant.KlingV4VideoModel, ChannelId: 803, Enabled: true, Priority: &prio50, Weight: 1,
	}).Error)
	addChannel(model.Channel{
		Id: 804, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled,
		Key: "vod|1500044236|id|secret", Group: "stale_direct", Models: "kling-4.0", ModelMapping: &vodMapping,
	})
	staleDirect40 := &dto.OpenAIModels{Id: constant.KlingV4VideoModel}
	projectVideoModelCapabilitiesForGroup(staleDirect40, v4, "stale_direct")
	require.Equal(t, []string{"text_to_video", "image_to_video"}, staleDirect40.VideoCapabilities["operations"])
	require.Equal(t, []string{"1080p", "720p", "2k", "4k"}, staleDirect40.VideoCapabilities["resolutions"])
	require.Equal(t, true, staleDirect40.VideoCapabilities["lastFrameOnly"])
	require.NotContains(t, staleDirect40.VideoCapabilities, "controls")
	require.Equal(t, map[string]any{"supported": false, "default": true}, staleDirect40.VideoCapabilities["generateAudio"])

	// 7. Group containing only an unmapped Tencent channel stays conservative (does NOT falsely advertise Direct HDR).
	addChannel(model.Channel{
		Id: 805, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled,
		Key: "vod|1500044236|id|secret", Group: "invalid_only", Models: "kling-4.0",
	})
	invalidOnly40 := &dto.OpenAIModels{Id: constant.KlingV4VideoModel}
	projectVideoModelCapabilitiesForGroup(invalidOnly40, v4, "invalid_only")
	require.Equal(t, []string{"text_to_video", "image_to_video"}, invalidOnly40.VideoCapabilities["operations"])
	require.NotContains(t, invalidOnly40.VideoCapabilities, "controls")
	require.Equal(t, map[string]any{"supported": false, "default": true}, invalidOnly40.VideoCapabilities["generateAudio"])
	require.Equal(t, map[string]any{"supported": false, "default": false}, invalidOnly40.VideoCapabilities["watermark"])
}

func TestKlingV4VideoSecondBillingSanitizerPreservesFields(t *testing.T) {
	task := &model.Task{
		Status: model.TaskStatusSuccess,
		Quota:  common.QuotaFromFloat(20.0 * common.QuotaPerUnit),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				VideoSecondBilling: map[string]any{
					"billing_mode":          "kling_v4_seconds",
					"resolution":            "4k",
					"dynamic_range":         "hdr",
					"output_seconds":        5.0,
					"output_price_cny":      3.5,
					"hdr_price_cny":         0.5,
					"settled_amount_cny":    20.0,
					"currency":              "CNY",
					"internal_secret_field": "must_be_stripped",
				},
			},
		},
	}
	sb := model.PublicTaskVideoSecondBilling(task)
	require.NotNil(t, sb)
	require.Equal(t, "kling_v4_seconds", sb["billing_mode"])
	require.Equal(t, "hdr", sb["dynamic_range"])
	require.Equal(t, 0.5, sb["hdr_price_cny"])
	require.NotContains(t, sb, "internal_secret_field")
}

func TestKlingLongImage40QuoteAndPresetSanitization(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook)) })

	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-long-image-4.0/webpage/1K": {"fixed_cny": 3.50},
		"kling-long-image-4.0/webpage/2K": {"fixed_cny": 3.80},
		"kling-long-image-4.0/ecommerce_short/1K": {"fixed_cny": 1.50},
		"kling-long-image-4.0/ecommerce_medium/2K": {"fixed_cny": 3.50},
		"kling-long-image-4.0/reference": {"fixed_cny": 0.02}
	}`))

	table := ratio_setting.ImagePrices(constant.KlingLongImage40Model, ratio_setting.EnterpriseCNYPricebookID)
	require.NotNil(t, table)
	quoteTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName:       constant.KlingLongImage40Model,
		Mode:            "per_request",
		ImagePriceTable: table,
	})
	require.True(t, ok)

	item := quotePricingTarget(quoteTable, PricingEstimateTarget{
		Kind:            "image",
		Model:           constant.KlingLongImage40Model,
		Quality:         "webpage",
		Size:            "2K",
		Count:           1,
		ReferenceImages: 1,
	})
	require.NotNil(t, item.Amount)
	require.InDelta(t, 3.82, *item.Amount, 1e-9)

	// Preset extraction strictly filters out non-kling and deleted entries
	elems, err := extractOfficialKlingPresetElements([]byte(`{
		"code": 0,
		"data": [{
			"task_result": {
				"elements": [
					{"element_id": 10001, "element_name": "Official Hero", "owned_by": "kling", "status": "succeed"},
					{"element_id": "10002", "element_name": "Private Tenant Face", "owned_by": "998877", "status": "succeed"},
					{"element_id": "10003", "element_name": "Deleted Official", "owned_by": "kling", "status": "deleted"}
				]
			}
		}]
	}`))
	require.NoError(t, err)
	require.Len(t, elems, 1)
	require.Equal(t, "10001", elems[0].ElementID)
	require.Equal(t, "Official Hero", elems[0].ElementName)

	voices, err := extractOfficialKlingPresetVoices([]byte(`{
		"code": 0,
		"data": [{
			"task_result": {
				"voices": [
					{"voice_id": "v_official_1", "voice_name": "Warm Narrator", "trial_url": "https://cdn.klingai.com/v1.mp3", "owned_by": "kling"},
					{"voice_id": "v_private_2", "voice_name": "Tenant Clone", "owned_by": "12345"}
				]
			}
		}]
	}`))
	require.NoError(t, err)
	require.Len(t, voices, 1)
	require.Equal(t, "v_official_1", voices[0].VoiceID)

	// Enterprise preset group resolution must NOT bypass pricebook gating via unconditional EnterpriseBillingGroup
	gin.SetMode(gin.TestMode)
	cEnt, _ := gin.CreateTestContext(httptest.NewRecorder())
	cEnt.Request = httptest.NewRequest(http.MethodGet, "/v1/kling/presets/voices", nil)
	cEnt.Set("token_site_scope", model.WalletMarketEnterprise)
	// Enterprise pricebook above does NOT include kling-4.0, so voices preset must return no groups
	groups := resolveKlingPresetGroups(cEnt, []string{constant.KlingV4VideoModel})
	require.Empty(t, groups)
}

func TestKlingV45PreviewCapabilitiesChannelGateAndPricebook(t *testing.T) {
	v45 := ratio_setting.KlingV45PreviewTemplate()
	v45.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.27},
			"1080p": {Output: 1.08},
		},
	}
	require.True(t, ratio_setting.VideoSpecAllowsChannel(v45, constant.ChannelTypeKlingV4))
	require.True(t, ratio_setting.VideoSpecAllowsChannel(v45, constant.ChannelTypeTencent))

	route, ok := common.VideoOnlyTaskRoute(constant.KlingV45PreviewVideoModel)
	require.True(t, ok)
	require.Equal(t, "/v1/videos", route)

	entry := &dto.OpenAIModels{Id: constant.KlingV45PreviewVideoModel}
	projectVideoModelCapabilitiesForGroup(entry, v45, "")
	require.NotNil(t, entry.VideoCapabilities)
	require.Equal(t, []string{"1080p", "480p"}, entry.VideoCapabilities["resolutions"])
	require.Equal(t, []string{"text_to_video", "image_to_video", "draft_to_final"}, entry.VideoCapabilities["operations"])
	require.Equal(t, map[string]any{"supported": true, "default": false}, entry.VideoCapabilities["draft"])
	require.Equal(t, "16:9", entry.VideoCapabilities["defaultRatio"])
	require.Contains(t, entry.VideoCapabilities["ratios"], "adaptive")
	require.Equal(t, false, entry.VideoCapabilities["middleFrame"])
	require.Nil(t, entry.VideoCapabilities["controls"])
	dur := entry.VideoCapabilities["duration"].(map[string]any)
	require.Equal(t, "enum", dur["selection"])
	vals := dur["values"].([]int)
	require.Equal(t, -1, vals[0])
	require.Equal(t, 45, vals[len(vals)-1])

	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-4.5-preview": {"video_pricing": {"mode": "kling_v4_seconds", "rates": {"480p": {"output": 0.27}, "1080p": {"output": 1.08}}}}
	}`))
	require.Error(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-4.5-preview": {"video_pricing": {"mode": "kling_v4_seconds", "rates": {"1080p": {"output": 1.08, "hdr": 0.3}}}}
	}`))

	// Route-aware capability projection for kling-4.5-preview: VOD-only vs Direct-only vs mixed vs auto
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

	catRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{v45.ID: v45})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catRaw)))

	vodBase := "https://vod.tencentcloudapi.com"
	klingBase := "https://api-beijing.klingai.com"
	vodMap := `{"kling-4.5-preview":"vod/Kling/4.5-preview"}`
	prio10 := int64(10)
	channels := []model.Channel{
		{Id: 901, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled, Key: "vod|1500044236|sid|skey", BaseURL: &vodBase, Models: constant.KlingV45PreviewVideoModel, Group: "vod_only", ModelMapping: &vodMap},
		{Id: 902, Type: constant.ChannelTypeKlingV4, Status: common.ChannelStatusEnabled, Key: "kling-key", BaseURL: &klingBase, Models: constant.KlingV45PreviewVideoModel, Group: "direct_only"},
		{Id: 903, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled, Key: "vod|1500044236|sid|skey", BaseURL: &vodBase, Models: constant.KlingV45PreviewVideoModel, Group: "mixed", ModelMapping: &vodMap},
		{Id: 904, Type: constant.ChannelTypeKlingV4, Status: common.ChannelStatusEnabled, Key: "kling-key", BaseURL: &klingBase, Models: constant.KlingV45PreviewVideoModel, Group: "mixed"},
	}
	for i := range channels {
		require.NoError(t, db.Create(&channels[i]).Error)
		for _, grp := range strings.Split(channels[i].Group, ",") {
			require.NoError(t, db.Create(&model.Ability{
				Group:     grp,
				Model:     constant.KlingV45PreviewVideoModel,
				ChannelId: channels[i].Id,
				Enabled:   true,
				Priority:  &prio10,
				Weight:    1,
			}).Error)
		}
	}

	vodOnlyEntry := &dto.OpenAIModels{Id: constant.KlingV45PreviewVideoModel}
	projectVideoModelCapabilitiesForGroup(vodOnlyEntry, v45, "vod_only")
	require.Equal(t, "16:9", vodOnlyEntry.VideoCapabilities["defaultRatio"])
	require.NotContains(t, vodOnlyEntry.VideoCapabilities["ratios"], "adaptive")
	require.Equal(t, map[string]any{"supported": false, "default": false}, vodOnlyEntry.VideoCapabilities["watermark"])
	vodDur := vodOnlyEntry.VideoCapabilities["duration"].(map[string]any)
	require.Equal(t, "range", vodDur["selection"])
	require.Equal(t, 3, vodDur["min"])
	require.Equal(t, 45, vodDur["max"])

	directOnlyEntry := &dto.OpenAIModels{Id: constant.KlingV45PreviewVideoModel}
	projectVideoModelCapabilitiesForGroup(directOnlyEntry, v45, "direct_only")
	require.Equal(t, "16:9", directOnlyEntry.VideoCapabilities["defaultRatio"])
	require.Contains(t, directOnlyEntry.VideoCapabilities["ratios"], "adaptive")
	require.Equal(t, map[string]any{"supported": true, "default": false}, directOnlyEntry.VideoCapabilities["watermark"])
	require.Equal(t, "enum", directOnlyEntry.VideoCapabilities["duration"].(map[string]any)["selection"])

	mixedEntry := &dto.OpenAIModels{Id: constant.KlingV45PreviewVideoModel}
	projectVideoModelCapabilitiesForGroup(mixedEntry, v45, "mixed")
	require.Equal(t, "16:9", mixedEntry.VideoCapabilities["defaultRatio"])
	require.Contains(t, mixedEntry.VideoCapabilities["ratios"], "adaptive")
	require.Equal(t, map[string]any{"supported": true, "default": false}, mixedEntry.VideoCapabilities["watermark"])
	require.Equal(t, "enum", mixedEntry.VideoCapabilities["duration"].(map[string]any)["selection"])

	autoEntry := &dto.OpenAIModels{Id: constant.KlingV45PreviewVideoModel}
	projectVideoModelCapabilitiesForGroup(autoEntry, v45, "auto")
	require.Equal(t, "16:9", autoEntry.VideoCapabilities["defaultRatio"])
	require.NotContains(t, autoEntry.VideoCapabilities["ratios"], "adaptive")
	require.Equal(t, map[string]any{"supported": false, "default": false}, autoEntry.VideoCapabilities["watermark"])
	require.Equal(t, "range", autoEntry.VideoCapabilities["duration"].(map[string]any)["selection"])
}
