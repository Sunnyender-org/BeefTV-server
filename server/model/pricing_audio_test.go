package model

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAudioPricingCatalogDefaultsAndAdminOverride(t *testing.T) {
	oldDB, oldPricing, oldVendors, oldTime := DB, pricingMap, vendorsList, lastGetPricingTime
	oldEndpoints, oldExplicit, oldSupported := modelSupportEndpointTypes, modelExplicitEndpointOverrides, supportedEndpointMap
	oldGroups, oldQuota := modelEnableGroups, modelQuotaTypeMap
	t.Cleanup(func() {
		DB, pricingMap, vendorsList, lastGetPricingTime = oldDB, oldPricing, oldVendors, oldTime
		modelSupportEndpointTypes, modelExplicitEndpointOverrides, supportedEndpointMap = oldEndpoints, oldExplicit, oldSupported
		modelEnableGroups, modelQuotaTypeMap = oldGroups, oldQuota
	})
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "catalog.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	DB = db
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &Model{}, &Vendor{}))
	channel := Channel{Type: constant.ChannelTypeTencent}
	require.NoError(t, db.Create(&channel).Error)
	for _, name := range []string{"hy-asr-3.0-preview", "minimax-speech-2.8-hd", "custom-transcriber"} {
		require.NoError(t, db.Create(&Ability{Group: "default", Model: name, ChannelId: channel.Id, Enabled: true}).Error)
	}
	refresh := func() {
		lastGetPricingTime = time.Time{}
		GetPricing()
	}
	refresh()
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeAudioTranscriptions}, GetModelSupportEndpointTypes("hy-asr-3.0-preview"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeAudioSpeech}, GetModelSupportEndpointTypes("minimax-speech-2.8-hd"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, GetModelSupportEndpointTypes("custom-transcriber"))
	// An administrator can publish a compatible new model without adding a name rule.
	require.NoError(t, db.Create(&Model{ModelName: "custom-transcriber", Status: 1, Endpoints: `{"audio.transcriptions":{"path":"/v1/audio/transcriptions","method":"POST"}}`}).Error)
	// Explicit metadata replaces, rather than merges with, the provider defaults.
	require.NoError(t, db.Create(&Model{ModelName: "hy-asr-3.0-preview", Status: 1, Endpoints: `{"custom-asr":{"path":"/v1/custom-asr","method":"POST"}}`}).Error)
	refresh()
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeAudioTranscriptions}, GetModelSupportEndpointTypes("custom-transcriber"))
	require.Equal(t, []constant.EndpointType{"custom-asr"}, GetModelSupportEndpointTypes("hy-asr-3.0-preview"))
	require.Equal(t, "/v1/audio/transcriptions", GetSupportedEndpointMap()["audio.transcriptions"].Path)
	for _, row := range GetPricing() {
		if row.ModelName == "custom-transcriber" {
			require.Equal(t, []constant.EndpointType{constant.EndpointTypeAudioTranscriptions}, row.SupportedEndpointTypes)
			return
		}
	}
	t.Fatal("configured model missing from pricing catalog")
}
