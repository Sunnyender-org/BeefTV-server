package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestApplyEnterpriseModelDisplayName(t *testing.T) {
	cases := []struct {
		id       string
		initial  string
		expected string
	}{
		{id: "dola-seedream-5-5-261028", expected: "Seedream 5.5"},
		{id: "qwen-image-3.5", expected: "Qwen Image 3.5"},
		{id: "dola-seedream-5-0-pro-260628", expected: "Seedream 5.0 Pro"},
		{id: "dola-seedream-5-0-flash-260915", expected: "Seedream 5.0 Flash"},
		{id: "seedream-5-0-260128", expected: "Seedream 5.0 Lite"},
		{id: "seedance-2.0", expected: "Seedance 2.0"},
		{id: "seedance-2.5", expected: "Seedance 2.5"},
		{id: "video-subtitle-erase", expected: "视频去字幕（标准无痕）"},
		{id: "tencent-video-enhance-seedance2", expected: "AI 生成视频增强"},
		{id: "beeftv-web-search", expected: "联网搜索"},
		{id: "beeftv-web-fetch", expected: "网页读取"},
		{id: "gpt-image-2.5", expected: ""},
		{id: "deepseek-v4.1-flash", expected: ""},
		{id: "minimax-h3", initial: "MiniMax H3", expected: "MiniMax H3"},
		{id: "dola-seedream-5-5-261028", initial: "Custom Label", expected: "Custom Label"},
	}

	for _, tc := range cases {
		entry := dto.OpenAIModels{Id: tc.id, DisplayName: tc.initial}
		applyEnterpriseModelDisplayName(&entry)
		require.Equal(t, tc.expected, entry.DisplayName, "id=%s", tc.id)
		require.Equal(t, tc.id, entry.Id, "must never rewrite canonical model id")
	}
}

func TestEnterpriseModelsListAndRetrieveExposeDisplayName(t *testing.T) {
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

	seedream55 := 0.0237349
	seedreamLite := 0.0712047
	gptImage := 0.4
	webSearch := 0.2
	rawBook, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"dola-seedream-5-5-261028/standard/2K": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &seedream55}},
		"seedream-5-0-260128/standard/2K":      {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &seedreamLite}},
		"gpt-image-2.5":                        {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &gptImage}},
		"beeftv-web-search":                    {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &webSearch}},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(rawBook)))

	baseURL := "https://ark.ap-southeast.bytepluses.com"
	require.NoError(t, db.Create(&model.Channel{
		Id: 211, Type: constant.ChannelTypeVolcEngine, BaseURL: &baseURL, Status: common.ChannelStatusEnabled,
		Group: ratio_setting.EnterpriseBillingGroup, Models: "dola-seedream-5-5-261028,seedream-5-0-260128,gpt-image-2.5,beeftv-web-search",
	}).Error)
	for _, m := range []string{"dola-seedream-5-5-261028", "seedream-5-0-260128", "gpt-image-2.5", "beeftv-web-search"} {
		require.NoError(t, db.Create(&model.Ability{
			ChannelId: 211, Group: ratio_setting.EnterpriseBillingGroup, Model: m, Enabled: true,
		}).Error)
	}
	model.RefreshPricing()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(middleware.SiteContext())
	router.GET("/v1/models", func(c *gin.Context) {
		ListModels(c, constant.ChannelTypeOpenAI)
	})
	router.GET("/v1/models/:model", func(c *gin.Context) {
		RetrieveModel(c, constant.ChannelTypeOpenAI)
	})

	req := httptest.NewRequest(http.MethodGet, "https://beeftv.app/v1/models", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var listBody struct {
		Success bool             `json:"success"`
		Data    []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listBody))
	require.True(t, listBody.Success, rec.Body.String())
	byID := map[string]map[string]any{}
	for _, item := range listBody.Data {
		id, _ := item["id"].(string)
		byID[id] = item
	}
	require.Contains(t, byID, "dola-seedream-5-5-261028", rec.Body.String())
	require.Contains(t, byID, "seedream-5-0-260128", rec.Body.String())
	require.Contains(t, byID, "gpt-image-2.5", rec.Body.String())
	require.Contains(t, byID, "beeftv-web-search", rec.Body.String())
	require.Equal(t, "Seedream 5.5", byID["dola-seedream-5-5-261028"]["display_name"])
	require.Equal(t, "Seedream 5.0 Lite", byID["seedream-5-0-260128"]["display_name"])
	require.Equal(t, "联网搜索", byID["beeftv-web-search"]["display_name"])
	_, hasPlainDisplayName := byID["gpt-image-2.5"]["display_name"]
	require.False(t, hasPlainDisplayName, "plain models whose id matches display name omit display_name")

	retrieveReq := httptest.NewRequest(http.MethodGet, "https://beeftv.app/v1/models/seedream-5-0-260128", nil)
	retrieveRec := httptest.NewRecorder()
	router.ServeHTTP(retrieveRec, retrieveReq)
	require.Equal(t, http.StatusOK, retrieveRec.Code, retrieveRec.Body.String())

	var single map[string]any
	require.NoError(t, json.Unmarshal(retrieveRec.Body.Bytes(), &single))
	require.Equal(t, "seedream-5-0-260128", single["id"])
	require.Equal(t, "Seedream 5.0 Lite", single["display_name"])
}
