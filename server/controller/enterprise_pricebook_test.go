package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func setupPricebookBindingsTestDB(t *testing.T) {
	t.Helper()
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	if err := ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"workbuddy":1.25,"global":1}`); err != nil {
		t.Fatal(err)
	}
	if err := setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","workbuddy":"WorkBuddy","global":"Global"}`); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.Option{}); err != nil {
		t.Fatal(err)
	}
	previousDB, previousLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		_ = ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`)
		_ = setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`)
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
}

func TestEnterprisePricebookSaveUsesVersionAndRejectsInvalidOrEmpty(t *testing.T) {
	setupPricebookBindingsTestDB(t)
	book := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(book)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook("{}"))
	_, version, err := model.GetEnterpriseCNYPricebookOption()
	require.NoError(t, err)
	prices := map[string]any{"claude-sonnet-4-6": map[string]any{"input_cny": 30, "output_cny": 150, "cache_read_cny": 3, "cache_write_cny": 37.5}}
	save := func(prices any, version string) (int, map[string]any) {
		raw, err := common.Marshal(map[string]any{"prices": prices, "expected_version": version})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/option/enterprise_pricebook", strings.NewReader(string(raw)))
		SaveEnterprisePricebook(c)
		var data map[string]any
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &data))
		return w.Code, data
	}
	status, result := save(prices, version)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, true, result["success"])
	actual, nextVersion, err := model.GetEnterpriseCNYPricebookOption()
	require.NoError(t, err)
	require.Equal(t, 30.0, actual["claude-sonnet-4-6"].InputCNY)
	require.NotEqual(t, version, nextVersion)
	status, _ = save(prices, version)
	require.Equal(t, http.StatusConflict, status)
	_, result = save(map[string]any{}, nextVersion)
	require.Equal(t, false, result["success"])
	_, result = save(map[string]any{"bad": map[string]any{"fixed_cny": -1}}, nextVersion)
	require.Equal(t, false, result["success"])
	_, unchanged, err := model.GetEnterpriseCNYPricebookOption()
	require.NoError(t, err)
	require.Equal(t, nextVersion, unchanged)
	rows := enterprisePriceRows([]model.Pricing{{ModelName: "claude-sonnet-4-6", ModelRatio: 999, CompletionRatio: 999}})
	require.Len(t, rows, 1)
	require.Equal(t, 30.0, *rows[0].Input)
	require.Equal(t, 150.0, *rows[0].Output)
}

func TestEnterpriseUnpricedModelsUsesCanonicalImageTier(t *testing.T) {
	setupPricebookBindingsTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
	for _, name := range []string{"dola-seedream-5-0-flash-260915", "tencent-og-image2", "unpriced-text"} {
		require.NoError(t, model.DB.Create(&model.Ability{Group: ratio_setting.EnterpriseBillingGroup, Model: name, ChannelId: 1, Enabled: true}).Error)
	}
	prices, err := ratio_setting.ParseEnterpriseCNYPricebook(`{"dola-seedream-5-0-flash-260915/standard/2K":{"fixed_cny":0.03661956},"tencent-og-image2/medium/1K":{"fixed_cny":0.35}}`)
	require.NoError(t, err)
	rows := enterpriseUnpricedModels(prices)
	require.Len(t, rows, 1)
	require.Equal(t, "unpriced-text", rows[0]["model_name"])

	delete(prices, "dola-seedream-5-0-flash-260915/standard/2K")
	rows = enterpriseUnpricedModels(prices)
	require.Len(t, rows, 2)
	require.Equal(t, "dola-seedream-5-0-flash-260915", rows[0]["model_name"])
	require.Equal(t, "dola-seedream-5-0-flash-260915/standard/2K", rows[0]["price_key"])
	require.Equal(t, "fixed", rows[0]["billing"])
}

func TestEnterpriseUnpricedModelsRecognizesBillableImageOutputTiers(t *testing.T) {
	setupPricebookBindingsTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
	for _, name := range []string{"tencent-og-image2.5-flare", "gpt-image-2", "gpt-image-2.5", "tencent-og-image2"} {
		require.NoError(t, model.DB.Create(&model.Ability{Group: ratio_setting.EnterpriseBillingGroup, Model: name, ChannelId: 1, Enabled: true}).Error)
	}
	prices, err := ratio_setting.ParseEnterpriseCNYPricebook(`{"tencent-og-image2.5-flare/high/2K":{"fixed_cny":1.2},"gpt-image-2/low/1K":{"fixed_cny":0.35},"gpt-image-2.5/medium/1K":{"fixed_cny":0.4},"tencent-og-image2/reference":{"fixed_cny":0.15},"tencent-og-image2/invalid/1K":{"fixed_cny":0.35}}`)
	require.NoError(t, err)
	rows := enterpriseUnpricedModels(prices)
	require.Len(t, rows, 1)
	require.Equal(t, "tencent-og-image2", rows[0]["model_name"])
	require.Equal(t, "tencent-og-image2/medium/1K", rows[0]["price_key"])
	require.Equal(t, "fixed", rows[0]["billing"])
}

func TestEnterprisePricebookExcludesAndRejectsCodeOwnedVideoDepthModel(t *testing.T) {
	setupPricebookBindingsTestDB(t)
	book := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(book)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook("{}"))
	require.NoError(t, model.DB.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
	require.NoError(t, model.DB.Create(&model.Ability{
		Group:     ratio_setting.EnterpriseBillingGroup,
		Model:     ratio_setting.VideoDepthSmallBeefTV,
		ChannelId: 1,
		Enabled:   true,
	}).Error)

	unpriced := enterpriseUnpricedModels(map[string]ratio_setting.EnterpriseCNYModelPrice{})
	require.Empty(t, unpriced)

	_, version, err := model.GetEnterpriseCNYPricebookOption()
	require.NoError(t, err)
	raw, err := common.Marshal(map[string]any{
		"prices": map[string]any{
			ratio_setting.VideoDepthSmallBeefTV: map[string]any{"fixed_cny": 0.05},
		},
		"expected_version": version,
	})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/enterprise_pricebook", strings.NewReader(string(raw)))
	SaveEnterprisePricebook(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
}
