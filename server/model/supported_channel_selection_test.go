package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestChannelSelectionSkipsRemovedChannelTypes(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:supported_channel_selection?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	oldDB := DB
	oldMemCache := common.MemoryCacheEnabled
	oldSQLite := common.UsingSQLite
	oldPG := common.UsingPostgreSQL
	DB = db
	common.UsingSQLite = true
	common.UsingPostgreSQL = false
	t.Cleanup(func() {
		DB = oldDB
		common.MemoryCacheEnabled = oldMemCache
		common.UsingSQLite = oldSQLite
		common.UsingPostgreSQL = oldPG
		if sqlDB, closeErr := db.DB(); closeErr == nil {
			_ = sqlDB.Close()
		}
	})

	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))

	highPriority := int64(100)
	lowPriority := int64(10)
	removed := &Channel{
		Name:     "stale-removed-codex",
		Type:     constant.ChannelTypeCodex,
		Status:   common.ChannelStatusEnabled,
		Group:    "enterprise",
		Models:   "gpt-test",
		Priority: &highPriority,
	}
	healthy := &Channel{
		Name:     "healthy-openai",
		Type:     constant.ChannelTypeOpenAI,
		Status:   common.ChannelStatusEnabled,
		Group:    "enterprise",
		Models:   "gpt-test",
		Priority: &lowPriority,
	}
	require.NoError(t, db.Create(removed).Error)
	require.NoError(t, db.Create(healthy).Error)
	// Insert stale ability rows directly (as if migrated from an older database).
	require.NoError(t, db.Create(&Ability{Group: "enterprise", Model: "gpt-test", ChannelId: removed.Id, Enabled: true, Priority: &highPriority, Weight: 100}).Error)
	require.NoError(t, db.Create(&Ability{Group: "enterprise", Model: "gpt-test", ChannelId: healthy.Id, Enabled: true, Priority: &lowPriority, Weight: 10}).Error)

	// 1. In-memory cache path must skip the higher-priority removed channel.
	common.MemoryCacheEnabled = true
	InitChannelCache()
	selected, err := GetRandomSatisfiedChannel("enterprise", "gpt-test", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, selected)
	require.Equal(t, healthy.Id, selected.Id)

	// 2. DB-direct path must also skip the higher-priority removed channel.
	common.MemoryCacheEnabled = false
	selectedDB, err := GetChannel("enterprise", "gpt-test", 0)
	require.NoError(t, err)
	require.NotNil(t, selectedDB)
	require.Equal(t, healthy.Id, selectedDB.Id)
}
