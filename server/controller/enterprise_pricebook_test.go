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

func TestGetEnterprisePricebookIncludesAuthoritativeModelMeta(t *testing.T) {
	setupPricebookBindingsTestDB(t)
	book := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(book)) })

	rawBook := `{
		"wan3.0-video": {"fixed_cny": 0.18, "input_cny": 0, "output_cny": 0},
		"wan3.0-video-prime": {"fixed_cny": 0.315, "input_cny": 0, "output_cny": 0},
		"seedance-2.0": {"input_cny": 0, "output_cny": 0, "video_pricing": {"mode": "tokens", "rates": {"480p": {"output": 46, "reference_video": 28}, "720p": {"output": 46, "reference_video": 28}}, "reference_image": 0, "min_reference_seconds": 0}},
		"flashvsr-plus-beeftv": {"input_cny": 0, "output_cny": 0, "video_pricing": {"mode": "seconds", "rates": {"1080p": {"output": 0.05, "reference_video": 0}, "2k": {"output": 0.08, "reference_video": 0}, "4k": {"output": 0.15, "reference_video": 0}}, "reference_image": 0, "min_reference_seconds": 0}},
		"seed-audio-1.5": {"fixed_cny": 1.0, "input_cny": 0, "output_cny": 0},
		"minimax-music-v3.0": {"fixed_cny": 1.0, "input_cny": 0, "output_cny": 0},
		"birefnet-beeftv": {"fixed_cny": 0.02, "input_cny": 0, "output_cny": 0},
		"scene-3d-beeftv": {"fixed_cny": 0.02, "input_cny": 0, "output_cny": 0},
		"hy-image-v3": {"fixed_cny": 0.2, "input_cny": 0, "output_cny": 0},
		"seedvr2-beeftv": {"fixed_cny": 0.08, "input_cny": 0, "output_cny": 0},
		"tencent-video-enhance-real": {"fixed_cny": 1.399, "input_cny": 0, "output_cny": 0},
		"dola-seedream-5-0-flash-260915/standard/2K": {"fixed_cny": 0.15, "input_cny": 0, "output_cny": 0}
	}`
	require.NoError(t, model.DB.Create(&model.Option{Key: ratio_setting.EnterpriseCNYPricebookOptionKey, Value: rawBook}).Error)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(rawBook))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/option/enterprise_pricebook", nil)
	GetEnterprisePricebook(c)
	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			ModelMeta map[string]enterprisePricebookModelMeta `json:"model_meta"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Success)

	wan := resp.Data.ModelMeta["wan3.0-video"]
	require.Equal(t, "video", wan.Category)
	require.Equal(t, "second", wan.Unit)
	require.Equal(t, "480p 基准秒价", wan.FieldLabel)
	require.Equal(t, map[string]float64{"480p": 1, "720p": 2, "1080p": 4}, wan.ResolutionMultipliers)
	require.InDelta(t, 0.30, wan.OfficialPerSecond["480p"], 1e-9)
	require.InDelta(t, 1.20, wan.OfficialPerSecond["1080p"], 1e-9)

	prime := resp.Data.ModelMeta["wan3.0-video-prime"]
	require.Equal(t, "video", prime.Category)
	require.Equal(t, "second", prime.Unit)
	require.InDelta(t, 0.45, prime.OfficialPerSecond["480p"], 1e-9)
	require.InDelta(t, 1.80, prime.OfficialPerSecond["1080p"], 1e-9)
	require.Contains(t, prime.Note, "wan3.0-video")

	seedance := resp.Data.ModelMeta["seedance-2.0"]
	require.Equal(t, "video", seedance.Category)
	require.InDelta(t, 46, seedance.OfficialVideoTokens["480p"].Output, 1e-9)
	require.InDelta(t, 28, seedance.OfficialVideoTokens["480p"].Input, 1e-9)

	flash := resp.Data.ModelMeta["flashvsr-plus-beeftv"]
	require.Equal(t, "video", flash.Category)
	require.False(t, flash.SupportsReferenceVideo)
	require.False(t, flash.SupportsReferenceImage)
	require.Contains(t, flash.Note, "视频超分")

	require.Equal(t, "minute", resp.Data.ModelMeta["seed-audio-1.5"].Unit)
	require.Equal(t, "song", resp.Data.ModelMeta["minimax-music-v3.0"].Unit)
	require.Equal(t, "image", resp.Data.ModelMeta["birefnet-beeftv"].Unit)
	require.Equal(t, "image", resp.Data.ModelMeta["scene-3d-beeftv"].Unit)
	require.Equal(t, "image", resp.Data.ModelMeta["hy-image-v3"].Unit)
	require.Equal(t, "image", resp.Data.ModelMeta["seedvr2-beeftv"].Unit)
	require.Contains(t, resp.Data.ModelMeta["tencent-video-enhance-real"].Note, "MPS")
	_, hasTierSubkey := resp.Data.ModelMeta["dola-seedream-5-0-flash-260915/standard/2K"]
	require.False(t, hasTierSubkey)
}
