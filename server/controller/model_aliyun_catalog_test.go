package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAliyunWan3PrimeAndQwen38OmniFlashCatalogAndPricing(t *testing.T) {
	previousEnterpriseBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousEnterpriseGroups := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupMPSControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}))
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Cleanup(func() {
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error)
		model.RefreshPricing()
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousEnterpriseBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(previousEnterpriseGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))

	wanFixed := 0.25
	wanPrimeFixed := 0.36
	cacheRead := 0.10
	cacheWrite := 0.0
	rawBook, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		ratio_setting.Wan3VideoModel: {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &wanFixed},
		},
		ratio_setting.Wan3VideoPrimeModel: {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &wanPrimeFixed},
		},
		"qwen3.8-omni-flash": {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{
				InputCNY:      0.80,
				OutputCNY:     2.70,
				CacheReadCNY:  &cacheRead,
				CacheWriteCNY: &cacheWrite,
			},
		},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(rawBook)))

	priority := int64(10)
	require.NoError(t, db.Create(&model.Channel{
		Id: 540, Type: constant.ChannelTypeAli, Status: common.ChannelStatusEnabled,
		Group:   ratio_setting.EnterpriseBillingGroup,
		BaseURL: func() *string { s := "https://ws-demo.cn-beijing.maas.aliyuncs.com"; return &s }(),
		Models:  "wan3.0-video,wan3.0-video-prime,qwen3.8-omni-flash",
	}).Error)
	for _, m := range []string{"wan3.0-video", "wan3.0-video-prime", "qwen3.8-omni-flash"} {
		require.NoError(t, db.Create(&model.Ability{
			ChannelId: 540, Group: ratio_setting.EnterpriseBillingGroup, Model: m, Enabled: true, Priority: &priority, Weight: 1,
		}).Error)
	}
	model.RefreshPricing()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(middleware.SiteContext())
	router.GET("/v1/models", func(c *gin.Context) { ListModels(c, constant.ChannelTypeOpenAI) })
	router.GET("/v1/models/:model", func(c *gin.Context) { RetrieveModel(c, constant.ChannelTypeOpenAI) })

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var listBody struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listBody))
	byID := map[string]map[string]any{}
	for _, item := range listBody.Data {
		if id, _ := item["id"].(string); id != "" {
			byID[id] = item
		}
	}

	wan := byID["wan3.0-video"]
	require.NotNil(t, wan, rec.Body.String())
	wanCaps, ok := wan["video_capabilities"].(map[string]any)
	require.True(t, ok)
	require.Nil(t, wanCaps["lastFrameOnly"])

	prime := byID["wan3.0-video-prime"]
	require.NotNil(t, prime, rec.Body.String())
	require.Equal(t, "Wan 3.0 Prime", prime["display_name"])
	require.Equal(t, []any{"openai-video"}, prime["supported_endpoint_types"])
	caps, ok := prime["video_capabilities"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, caps["ratios"], "21:9")
	require.Nil(t, caps["lastFrameOnly"])
	primePricing, ok := prime["pricing"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "video", primePricing["display_kind"])
	perSec, ok := primePricing["per_second_cny"].(map[string]any)
	require.True(t, ok, "pricing=%v", primePricing)
	require.InDelta(t, 0.36, perSec["480p"], 1e-9)
	require.InDelta(t, 0.72, perSec["720p"], 1e-9)
	require.InDelta(t, 1.44, perSec["1080p"], 1e-9)
	videoOfficial, ok := primePricing["video_official"].([]any)
	require.True(t, ok, "pricing=%v", primePricing)
	require.Len(t, videoOfficial, 3)
	for _, entry := range videoOfficial {
		row := entry.(map[string]any)
		require.InDelta(t, 0.8, row["output_ratio"], 1e-9)
	}
	require.Contains(t, primePricing["pricing_note"], "降级")

	omni := byID["qwen3.8-omni-flash"]
	require.NotNil(t, omni, rec.Body.String())
	require.Equal(t, float64(1000000), omni["context_window"])
	require.Equal(t, []any{"text", "image", "audio", "video"}, omni["input_modalities"])
	omniPricing, ok := omni["pricing"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "text", omniPricing["display_kind"])
	require.Equal(t, float64(0.8), omniPricing["input_cny"])
	require.Equal(t, float64(2.7), omniPricing["output_cny"])

	retrieveRec := httptest.NewRecorder()
	router.ServeHTTP(retrieveRec, httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models/qwen3.8-omni-flash", nil))
	require.Equal(t, http.StatusOK, retrieveRec.Code, retrieveRec.Body.String())
	var single map[string]any
	require.NoError(t, json.Unmarshal(retrieveRec.Body.Bytes(), &single))
	require.Equal(t, float64(1000000), single["context_window"])
	require.Equal(t, []any{"text", "image", "audio", "video"}, single["input_modalities"])

	// Global USD public row expands 1x/2x/4x tiers for wan3.0-video-prime too.
	usdPrime := buildGlobalUSDPublicPriceRow("wan3.0-video-prime", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: 0.0544})
	require.Equal(t, "second", usdPrime.Unit)
	require.InDelta(t, 0.0544, usdPrime.PerSecondUSD["480p"], 1e-9)
	require.InDelta(t, 0.1088, usdPrime.PerSecondUSD["720p"], 1e-9)
	require.InDelta(t, 0.2176, usdPrime.PerSecondUSD["1080p"], 1e-9)
	require.InDelta(t, 0.8, usdPrime.OfficialPriceRatios["Per second"], 1e-9)
	require.Contains(t, usdPrime.PricingNote, "degraded tasks")
}

func TestAliyunHappyWanCatalogPricingAndEstimate(t *testing.T) {
	previousEnterpriseBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousEnterpriseGroups := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupMPSControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}))
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Cleanup(func() {
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error)
		model.RefreshPricing()
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousEnterpriseBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(previousEnterpriseGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))

	hwFixed := 0.30
	hwPrimeFixed := 0.45
	rawBook, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		ratio_setting.HappyWanVideoModel: {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &hwFixed},
		},
		ratio_setting.HappyWanVideoPrimeModel: {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &hwPrimeFixed},
		},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(rawBook)))

	priority := int64(10)
	require.NoError(t, db.Create(&model.Channel{
		Id: 541, Type: constant.ChannelTypeAli, Status: common.ChannelStatusEnabled,
		Group:   ratio_setting.EnterpriseBillingGroup,
		BaseURL: func() *string { s := "https://ws-demo.cn-beijing.maas.aliyuncs.com"; return &s }(),
		Models:  "happywan,happywan-prime",
	}).Error)
	for _, m := range []string{"happywan", "happywan-prime"} {
		require.NoError(t, db.Create(&model.Ability{
			ChannelId: 541, Group: ratio_setting.EnterpriseBillingGroup, Model: m, Enabled: true, Priority: &priority, Weight: 1,
		}).Error)
	}
	model.RefreshPricing()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(middleware.SiteContext())
	router.GET("/v1/models", func(c *gin.Context) { ListModels(c, constant.ChannelTypeOpenAI) })

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var listBody struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listBody))
	byID := map[string]map[string]any{}
	for _, item := range listBody.Data {
		if id, _ := item["id"].(string); id != "" {
			byID[id] = item
		}
	}

	hw := byID["happywan"]
	require.NotNil(t, hw)
	require.Equal(t, "HappyWan", hw["display_name"])
	require.Equal(t, []any{"openai-video"}, hw["supported_endpoint_types"])
	hwCaps := hw["video_capabilities"].(map[string]any)
	hwRefs := hwCaps["references"].(map[string]any)
	require.Equal(t, float64(50), hwRefs["maxImages"])
	require.Equal(t, float64(10), hwRefs["maxVideos"])
	require.Equal(t, float64(10), hwRefs["maxAudios"])
	require.Equal(t, float64(45), hwRefs["maxVideoTotalDurationSeconds"])
	require.Contains(t, hwCaps["ratios"], "21:9")
	require.Contains(t, hwCaps["operations"], "extend")
	require.Equal(t, true, hwCaps["lastFrameOnly"])
	hwVP := hw["video_pricing"].(map[string]any)
	require.Equal(t, "combined_seconds", hwVP["mode"])
	require.NotEmpty(t, hwVP["display_lines"])
	hwOpRefs := hwCaps["operationReferences"].(map[string]any)
	hwExtendRefs := hwOpRefs["extend"].(map[string]any)
	require.Equal(t, float64(0), hwExtendRefs["maxImages"])
	require.Equal(t, float64(10), hwExtendRefs["maxVideos"])
	require.Equal(t, float64(0), hwExtendRefs["maxAudios"])
	hwPricing := hw["pricing"].(map[string]any)
	require.Equal(t, "video", hwPricing["display_kind"])
	hwPerSec := hwPricing["per_second_cny"].(map[string]any)
	require.InDelta(t, 0.30, hwPerSec["480p"], 1e-9)
	require.InDelta(t, 0.60, hwPerSec["720p"], 1e-9)
	require.InDelta(t, 1.20, hwPerSec["1080p"], 1e-9)
	require.Nil(t, hwPricing["video_input_per_second_cny"])

	prime := byID["happywan-prime"]
	require.NotNil(t, prime)
	require.Equal(t, "HappyWan Prime", prime["display_name"])
	primeCaps := prime["video_capabilities"].(map[string]any)
	require.Equal(t, true, primeCaps["lastFrameOnly"])
	require.Equal(t, []any{"480p", "720p", "1080p", "4k"}, primeCaps["resolutions"])
	require.Equal(t, []any{"480p", "720p", "1080p"}, hwCaps["resolutions"])
	require.Nil(t, hwCaps["controls"])
	primeControls := primeCaps["controls"].(map[string]any)
	require.Equal(t, []any{"sdr", "hdr"}, primeControls["dynamicRange"])
	require.Equal(t, []any{"4k"}, primeControls["dynamicRangeResolutions"])
	require.Equal(t, []any{"UHD", "DCI"}, primeControls["fourKRatios"])
	primePricing := prime["pricing"].(map[string]any)
	primePerSec := primePricing["per_second_cny"].(map[string]any)
	require.InDelta(t, 0.45, primePerSec["480p"], 1e-9)
	require.InDelta(t, 0.90, primePerSec["720p"], 1e-9)
	require.InDelta(t, 1.80, primePerSec["1080p"], 1e-9)
	require.InDelta(t, 0.45*ratio_setting.HappyWanPrime4KResolutionRatio, primePerSec["4k"], 1e-9)
	primeInPerSec := primePricing["video_input_per_second_cny"].(map[string]any)
	require.InDelta(t, 0.27, primeInPerSec["480p"], 1e-9)
	require.InDelta(t, 0.54, primeInPerSec["720p"], 1e-9)
	require.InDelta(t, 1.08, primeInPerSec["1080p"], 1e-9)
	require.InDelta(t, 0.45*ratio_setting.HappyWanPrime4KResolutionRatio*0.6, primeInPerSec["4k"], 1e-9)
	primeHDRPerSec := primePricing["hdr_per_second_cny"].(map[string]any)
	require.InDelta(t, 0.45*ratio_setting.HappyWanPrime4KHDRSurchargeRatio, primeHDRPerSec["4k"], 1e-9)
	for _, entry := range primePricing["video_official"].([]any) {
		row := entry.(map[string]any)
		if row["resolution"] == "4k" {
			require.InDelta(t, (0.45*ratio_setting.HappyWanPrime4KResolutionRatio)/3.30, row["output_ratio"], 1e-6)
		} else {
			require.InDelta(t, 1.0, row["output_ratio"], 1e-9)
		}
	}
	primeVP := prime["video_pricing"].(map[string]any)
	require.Equal(t, "seconds", primeVP["mode"])
	require.Contains(t, primeVP["display_lines"], "720p：输出 ¥0.9 / 秒，参考视频输入 ¥0.54 / 秒")
	require.True(t, func() bool {
		for _, line := range primeVP["display_lines"].([]any) {
			if s, ok := line.(string); ok && len(s) > 0 && s[:2] == "4k" {
				return true
			}
		}
		return false
	}(), "expected 4k display line in %v", primeVP["display_lines"])

	// Pricebook metadata categorizes both models under video with 1/2/4/(7.375) multipliers.
	meta := enterprisePricebookMeta(ratio_setting.EnterpriseCNYPricebookCopy())
	require.Equal(t, "video", meta["happywan"].Category)
	require.Equal(t, "second", meta["happywan"].Unit)
	require.Equal(t, "video", meta["happywan-prime"].Category)
	require.InDelta(t, 0.45, meta["happywan-prime"].OfficialPerSecond["480p"], 1e-9)
	require.InDelta(t, 3.30, meta["happywan-prime"].OfficialPerSecond["4k"], 1e-9)

	// Pricing estimate distinguishes split reference-video rate and 4K SDR/HDR on happywan-prime.
	rows := enterprisePriceRows(model.GetPricing())
	var primeRow enterpriseModelPrice
	for _, row := range rows {
		if row.ModelName == ratio_setting.HappyWanVideoPrimeModel {
			primeRow = row
			break
		}
	}
	table, ok := pricingTableFromEnterpriseRow(primeRow)
	require.True(t, ok)
	quotedPlain := quotePricingVideo(table, PricingEstimateTarget{
		Model:      ratio_setting.HappyWanVideoPrimeModel,
		Kind:       "video",
		Resolution: "720p",
		Seconds:    5,
	}, 1)
	require.False(t, quotedPlain.Variable)
	require.NotNil(t, quotedPlain.Amount)
	require.InDelta(t, 4.5, *quotedPlain.Amount, 1e-9)

	quotedWithRef := quotePricingVideo(table, PricingEstimateTarget{
		Model:           ratio_setting.HappyWanVideoPrimeModel,
		Kind:            "video",
		Resolution:      "720p",
		Seconds:         5,
		ReferenceVideos: 1,
	}, 1)
	require.True(t, quotedWithRef.Variable)
	require.Nil(t, quotedWithRef.Amount)
	require.Contains(t, quotedWithRef.Basis, "¥0.9/秒")
	require.Contains(t, quotedWithRef.Basis, "¥0.54/秒")

	// Production base 0.40 -> 4K SDR ¥2.95/s, 4K HDR ¥3.40/s, ref ¥1.77/s.
	prodPrimeFixed := 0.40
	prodRow := enterpriseModelPrice{ModelName: ratio_setting.HappyWanVideoPrimeModel, Mode: "per_request"}
	applyWan3PerSecondRow(&prodRow, prodPrimeFixed, true)
	prodTable, ok := pricingTableFromEnterpriseRow(prodRow)
	require.True(t, ok)
	q4kSDR := quotePricingVideo(prodTable, PricingEstimateTarget{
		Model: ratio_setting.HappyWanVideoPrimeModel, Kind: "video", Resolution: "4k", Seconds: 2,
	}, 1)
	require.NotNil(t, q4kSDR.Amount)
	require.InDelta(t, 5.90, *q4kSDR.Amount, 1e-9)

	q4kHDR := quotePricingVideo(prodTable, PricingEstimateTarget{
		Model: ratio_setting.HappyWanVideoPrimeModel, Kind: "video", Resolution: "4k", DynamicRange: "hdr", Seconds: 2,
	}, 1)
	require.NotNil(t, q4kHDR.Amount)
	require.InDelta(t, 6.80, *q4kHDR.Amount, 1e-9)
	require.Contains(t, q4kHDR.Basis, "4k HDR")

	q4kHDRRef := quotePricingVideo(prodTable, PricingEstimateTarget{
		Model: ratio_setting.HappyWanVideoPrimeModel, Kind: "video", Resolution: "4k", DynamicRange: "hdr", Seconds: 5, ReferenceVideos: 1,
	}, 1)
	require.True(t, q4kHDRRef.Variable)
	require.Contains(t, q4kHDRRef.Basis, "4k HDR")
	require.Contains(t, q4kHDRRef.Basis, "¥3.4/秒")
	require.Contains(t, q4kHDRRef.Basis, "¥1.77/秒")

	q720HDR := quotePricingVideo(prodTable, PricingEstimateTarget{
		Model: ratio_setting.HappyWanVideoPrimeModel, Kind: "video", Resolution: "720p", DynamicRange: "hdr", Seconds: 5,
	}, 1)
	require.Nil(t, q720HDR.Amount)
	require.Contains(t, q720HDR.Text, "不支持 HDR")
}
