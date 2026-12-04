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

func TestTencentModelCatalogUsesCNYDefaultTier(t *testing.T) {
	previous := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{
		"tencent-og-image2.5-flare/medium/1K":{"fixed_cny":0.2},
		"tencent-og-image2.5-sunburst/low/1K":{"fixed_cny":0.1}
	}`))

	require.True(t, modelHasConfiguredPriceForGroup("tencent-og-image2.5-flare", ratio_setting.WorkBuddyCNYPricebookGroup, false))
	require.False(t, modelHasConfiguredPriceForGroup("tencent-og-image2.5-sunburst", ratio_setting.WorkBuddyCNYPricebookGroup, false), "a non-default tier alone must not publish the model")
	require.False(t, modelHasConfiguredPriceForGroup("tencent-og-image2", ratio_setting.WorkBuddyCNYPricebookGroup, false), "acceptance-only image2 must remain hidden without an approved CNY price")
	require.False(t, modelHasConfiguredPriceForGroup("tencent-og-image2.5-flare", "unbound-domestic", false), "CNY prices must not authorize other groups")
	require.False(t, modelHasConfiguredPriceForGroup("tencent-og-image2.5-flare", ratio_setting.GlobalUSDPricebookGroup, false), "CNY prices must not authorize the USD catalog")
}

func TestEnterpriseCatalogExposesMiniMaxM4MetadataAndOfficialListPricing(t *testing.T) {
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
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
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(previousSources))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))

	cacheRead := 0.3
	cacheWrite := 0.0
	rawBook, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"minimax-m4": {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{
				InputCNY:      5,
				OutputCNY:     20,
				CacheReadCNY:  &cacheRead,
				CacheWriteCNY: &cacheWrite,
			},
		},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(rawBook)))

	require.NoError(t, db.Create(&model.Channel{
		Id: 405, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled,
		Group: ratio_setting.EnterpriseBillingGroup, Models: "minimax-m4",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		ChannelId: 405, Group: ratio_setting.EnterpriseBillingGroup, Model: "minimax-m4", Enabled: true,
	}).Error)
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
	var found map[string]any
	for _, item := range listBody.Data {
		if item["id"] == "minimax-m4" {
			found = item
			break
		}
	}
	require.NotNil(t, found, rec.Body.String())
	require.Equal(t, float64(1024000), found["context_window"])
	require.Equal(t, []any{"text", "image", "video"}, found["input_modalities"])
	require.Equal(t, []any{"openai"}, found["supported_endpoint_types"])
	pricing, ok := found["pricing"].(map[string]any)
	require.True(t, ok, "expected inline enterprise pricing")
	require.Equal(t, "text", pricing["display_kind"])
	require.Equal(t, float64(5), pricing["input_cny"])
	require.Equal(t, float64(20), pricing["output_cny"])
	require.Equal(t, float64(0.3), pricing["cache_read_cny"])
	require.Equal(t, float64(0), pricing["cache_write_cny"])
	ratios, ok := pricing["official_price_ratios"].(map[string]any)
	require.True(t, ok, "expected official price comparison")
	require.Equal(t, float64(1), ratios["输入"])
	require.Equal(t, float64(1), ratios["输出"])

	retrieveRec := httptest.NewRecorder()
	router.ServeHTTP(retrieveRec, httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models/minimax-m4", nil))
	require.Equal(t, http.StatusOK, retrieveRec.Code, retrieveRec.Body.String())
	var single map[string]any
	require.NoError(t, json.Unmarshal(retrieveRec.Body.Bytes(), &single))
	require.Equal(t, float64(1024000), single["context_window"])
	require.Equal(t, []any{"text", "image", "video"}, single["input_modalities"])
}
