package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUpdateOptionMapVideoCatalogResilientLoadPath(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	prevMapVal, hadMapVal := common.OptionMap[ratio_setting.VideoCatalogOptionKey]
	common.OptionMapRWMutex.Unlock()
	prevCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog))
		common.OptionMapRWMutex.Lock()
		if hadMapVal {
			common.OptionMap[ratio_setting.VideoCatalogOptionKey] = prevMapVal
		} else {
			delete(common.OptionMap, ratio_setting.VideoCatalogOptionKey)
		}
		common.OptionMapRWMutex.Unlock()
	})

	mixed := `{
		"minimax-h3-beeftv": {
			"id": "minimax-h3-beeftv",
			"label": "MiniMax H3 BeefTV",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 9, "min": 0, "maxBytes": 31457280},
			"seconds": {"min": 5, "max": 10, "fallback": 5},
			"resolutions": ["768p", "480p"],
			"ratios": ["16:9"],
			"audio": true,
			"pricing": {
				"mode": "seconds",
				"rates": {"768p": {"output": 0.15}, "480p": {"output": 0.10}},
				"free_reference_images": 9
			}
		},
		"future-unsupported-h3": {
			"id": "future-unsupported-h3",
			"label": "Future H3",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 2, "min": 0, "maxBytes": 10485760},
			"seconds": {"min": 5, "max": 10, "fallback": 5},
			"resolutions": ["768p"],
			"ratios": ["16:9"],
			"audio": true,
			"pricing": {"mode": "seconds", "rates": {"768p": {"output": 0.25}}}
		}
	}`

	// Admin write validation must stay strict.
	require.Error(t, validateOptionValue(ratio_setting.VideoCatalogOptionKey, mixed))

	// Bootstrap/load path via updateOptionMap must load valid models instead of skipping the entire catalog.
	require.NoError(t, updateOptionMap(ratio_setting.VideoCatalogOptionKey, mixed))
	spec, ok := ratio_setting.ConfiguredVideoModel(ratio_setting.FalH3BeefTVModel)
	require.True(t, ok)
	require.Equal(t, "MiniMax H3 BeefTV", spec.Label)
	_, unknownPresent := ratio_setting.ConfiguredVideoModel("future-unsupported-h3")
	require.False(t, unknownPresent)
}

func TestGetStoredVideoCatalogResilientAndAllInvalid(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Option{}))
	prevDB := DB
	DB = db
	t.Cleanup(func() { DB = prevDB })

	mixed := `{"minimax-h3-beeftv":{"id":"minimax-h3-beeftv","label":"MiniMax H3 BeefTV","family":"minimax","payload":"fal-h3","source_group":"企业","images":{"max":9,"min":0,"maxBytes":31457280},"seconds":{"min":5,"max":10,"fallback":5},"resolutions":["768p","480p"],"ratios":["16:9"],"audio":true,"pricing":{"mode":"seconds","rates":{"768p":{"output":0.15},"480p":{"output":0.10}},"free_reference_images":9}},"future-unknown":{"id":"future-unknown","label":"Future","payload":"fal-h3","source_group":"企业"}}`
	require.NoError(t, db.Create(&Option{Key: ratio_setting.VideoCatalogOptionKey, Value: mixed}).Error)

	rows, version, err := GetStoredVideoCatalog()
	require.NoError(t, err)
	require.NotEmpty(t, version)
	require.Contains(t, rows, ratio_setting.FalH3BeefTVModel)
	require.NotContains(t, rows, "future-unknown")

	onlyInvalid := `{"future-unknown":{"id":"future-unknown","label":"Future","payload":"fal-h3","source_group":"企业"}}`
	require.NoError(t, db.Model(&Option{}).Where("key = ?", ratio_setting.VideoCatalogOptionKey).Update("value", onlyInvalid).Error)
	_, _, err = GetStoredVideoCatalog()
	require.Error(t, err)
}
