package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVideoCatalogSaveDiscoveryPermissionsAndPriceChange(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	old := ratio_setting.VideoCatalogJSON()
	oldCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		common.MemoryCacheEnabled = oldCache
	})
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = "configured-mini"
	s.Label = "Configured Mini"
	s.Resolutions = []string{"720p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 20, Input: 12}}}
	raw, _ := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	v, err := model.GetVideoCatalogStorageVersion()
	require.NoError(t, err)
	require.NoError(t, model.SaveVideoCatalogOption(v, string(raw)))
	ch := model.Channel{Type: constant.ChannelTypeDoubaoVideo, Name: "test", Key: "test", Status: common.ChannelStatusEnabled, Models: s.ID, Group: "workbuddy,seedance"}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, ch.AddAbilities(nil))
	rows, err := availableVideoModels("workbuddy", map[string]bool{s.ID: true}, true)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 20.0, rows[0].Pricing.Rates["720p"].Output)
	rows, err = availableVideoModels("workbuddy", map[string]bool{}, true)
	require.NoError(t, err)
	require.Empty(t, rows)
	rows, err = availableVideoModels("global", nil, false)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.ErrorIs(t, model.SaveVideoCatalogOption(v, string(raw)), model.ErrVideoCatalogChanged)
	v, err = model.GetVideoCatalogStorageVersion()
	require.NoError(t, err)
	s.Pricing.Rates["720p"] = ratio_setting.VideoRate{Output: 30, Input: 18}
	raw, _ = common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, model.SaveVideoCatalogOption(v, string(raw)))
	rows, err = availableVideoModels("workbuddy", nil, false)
	require.NoError(t, err)
	require.Equal(t, 30.0, rows[0].Pricing.Rates["720p"].Output)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", ch.Id).Update("enabled", false).Error)
	rows, err = availableVideoModels("workbuddy", nil, false)
	require.NoError(t, err)
	require.Empty(t, rows)
	policy, err := videoModelsForGroup("workbuddy", nil, false, false)
	require.NoError(t, err)
	require.Len(t, policy, 1, "temporary unavailability must not revoke configured permission")
	require.NoError(t, db.Model(&ch).Update("status", common.ChannelStatusAutoDisabled).Error)
	policy, err = videoModelsForGroup("workbuddy", nil, false, false)
	require.NoError(t, err)
	require.Len(t, policy, 1)
	require.NoError(t, db.Where("channel_id = ?", ch.Id).Delete(&model.Ability{}).Error)
	policy, err = videoModelsForGroup("workbuddy", nil, false, false)
	require.NoError(t, err)
	require.Empty(t, policy, "removing the configured route removes its permission")
}

func TestVideoCatalogGetSeparatesStoredFromSynthesizedMini(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	old := ratio_setting.VideoCatalogJSON()
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
	})
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"seedance-2.0-mini":{"input_cny":23.7349,"output_cny":23.7349,"cache_read_cny":0,"cache_write_cny":0}}`))

	payload := videoCatalogAdminGET(t)
	models, _ := payload["models"].(map[string]any)
	stored, _ := payload["stored_models"].(map[string]any)
	require.NotNil(t, models)
	require.Empty(t, stored)
	_, miniEffective := models[ratio_setting.WhatsTokenSeedanceMiniModel]
	require.True(t, miniEffective)
	_, miniStored := stored[ratio_setting.WhatsTokenSeedanceMiniModel]
	require.False(t, miniStored)

	draft := ratio_setting.VideoTemplate("seedance")
	draft.ID, draft.Label = "seedance-2.0-self-developed", "Seedance 2.0"
	draft.Resolutions = []string{"720p"}
	draft.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 42.72282, Input: 26.244018}}}
	saveBody, err := common.Marshal(map[string]any{
		"models":          map[string]ratio_setting.VideoModelSpec{draft.ID: draft},
		"storage_version": payload["storage_version"],
		"version":         payload["version"],
	})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/video-models", bytes.NewReader(saveBody))
	SaveVideoCatalog(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var saved map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &saved))
	require.Equal(t, true, saved["success"])
	savedData, _ := saved["data"].(map[string]any)
	savedStored, _ := savedData["stored_models"].(map[string]any)
	require.Contains(t, savedStored, draft.ID)
	_, miniAfter := savedStored[ratio_setting.WhatsTokenSeedanceMiniModel]
	require.False(t, miniAfter)
	_, configured := ratio_setting.ConfiguredVideoModel(ratio_setting.WhatsTokenSeedanceMiniModel)
	require.False(t, configured)
}

func videoCatalogAdminGET(t *testing.T) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/option/video-models", nil)
	GetVideoCatalog(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["success"])
	data, _ := body["data"].(map[string]any)
	require.NotNil(t, data)
	return data
}
