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

	prime := byID["wan3.0-video-prime"]
	require.NotNil(t, prime, rec.Body.String())
	require.Equal(t, "Wan 3.0 Prime", prime["display_name"])
	require.Equal(t, []any{"openai-video"}, prime["supported_endpoint_types"])
	caps, ok := prime["video_capabilities"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, caps["ratios"], "21:9")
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
