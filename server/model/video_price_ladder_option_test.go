package model

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestUpdateVideoPriceLadderOptionPersistsAndAppliesAtomically(t *testing.T) {
	setupOptionTestDB(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	previousOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousOptionMap })
	previous := ratio_setting.VideoPriceLadder2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoPriceLadderByJSONString(previous)) })

	raw := `{"grok-imagine-video-1.5":{"480p_cny":0.6,"720p_cny":1.05,"1080p_cny":1.875,"reference_image_cny":0.08}}`
	require.NoError(t, UpdateOption(ratio_setting.VideoPriceLadderOptionKey, raw))

	var stored Option
	require.NoError(t, DB.Where("key = ?", ratio_setting.VideoPriceLadderOptionKey).First(&stored).Error)
	require.Equal(t, raw, stored.Value)
	price, ok := ratio_setting.ResolveVideoPriceLadder("grok-imagine-video-1.5")
	require.True(t, ok)
	require.InDelta(t, 1.875, price.Price1080pCNY, 1e-9)

	invalid := `{"grok-imagine-video-1.5":{"480p_cny":1,"720p_cny":0.8,"1080p_cny":2,"reference_image_cny":0}}`
	require.Error(t, UpdateOption(ratio_setting.VideoPriceLadderOptionKey, invalid))
	require.NoError(t, DB.Where("key = ?", ratio_setting.VideoPriceLadderOptionKey).First(&stored).Error)
	require.Equal(t, raw, stored.Value)
}

func TestUpdateVideoPriceLadderOptionUsesDatabaseCAS(t *testing.T) {
	setupOptionTestDB(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	previousOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousOptionMap })
	previous := ratio_setting.VideoPriceLadder2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoPriceLadderByJSONString(previous)) })

	currentVersion := ratio_setting.VideoPriceLadderVersion()
	first := `{"grok-imagine-video-1.5":{"480p_cny":0.6,"720p_cny":1.05,"1080p_cny":1.875,"reference_image_cny":0.08}}`
	require.NoError(t, UpdateVideoPriceLadderOption(currentVersion, first))
	firstVersion := ratio_setting.VideoPriceLadderVersion()
	require.NotEqual(t, currentVersion, firstVersion)

	second := `{"grok-imagine-video-1.5":{"480p_cny":0.7,"720p_cny":1.1,"1080p_cny":2,"reference_image_cny":0.09}}`
	err := UpdateVideoPriceLadderOption(currentVersion, second)
	require.True(t, errors.Is(err, ErrOptionVersionConflict))

	require.NoError(t, UpdateVideoPriceLadderOption(firstVersion, second))
	price, ok := ratio_setting.ResolveVideoPriceLadder("grok-imagine-video-1.5")
	require.True(t, ok)
	require.InDelta(t, 0.7, price.Price480pCNY, 1e-9)
}
