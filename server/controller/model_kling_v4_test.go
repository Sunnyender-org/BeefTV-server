package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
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
