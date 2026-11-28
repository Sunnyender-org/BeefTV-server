package model

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestUpdateWorkBuddyCNYPricebookOptionUsesDatabaseCAS(t *testing.T) {
	setupOptionTestDB(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	previousOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousOptionMap })
	previous := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{}`))

	emptyVersion := ratio_setting.WorkBuddyCNYPricebookVersion()
	first := `{"gpt-test":{"input_cny":6,"output_cny":40,"cache_read_cny":1.2,"cache_write_cny":8}}`
	require.NoError(t, UpdateWorkBuddyCNYPricebookOption(emptyVersion, first))
	firstVersion := ratio_setting.WorkBuddyCNYPricebookVersion()
	require.NotEqual(t, emptyVersion, firstVersion)

	second := `{"gpt-test":{"input_cny":7,"output_cny":42,"cache_read_cny":1.4,"cache_write_cny":9}}`
	err := UpdateWorkBuddyCNYPricebookOption(emptyVersion, second)
	require.True(t, errors.Is(err, ErrOptionVersionConflict))
	var stored Option
	require.NoError(t, DB.Where("key = ?", ratio_setting.WorkBuddyCNYPricebookOptionKey).First(&stored).Error)
	require.Equal(t, first, stored.Value)

	require.NoError(t, UpdateWorkBuddyCNYPricebookOption(firstVersion, second))
	require.NotEqual(t, firstVersion, ratio_setting.WorkBuddyCNYPricebookVersion())
}
