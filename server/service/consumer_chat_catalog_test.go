package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupConsumerCatalogDB(t *testing.T) *gorm.DB {
	t.Helper()
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	previous := model.DB
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Ability{}))
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
		model.DB = previous
	})
	return db
}

func TestBuildConsumerChatCatalogOrdersAutoGroupsThenName(t *testing.T) {
	db := setupConsumerCatalogDB(t)
	previousUsable := setting.UserUsableGroups2JSONString()
	previousAuto := setting.AutoGroups2JsonString()
	previousRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		_ = setting.UpdateUserUsableGroupsByJSONString(previousUsable)
		_ = setting.UpdateAutoGroupsByJsonString(previousAuto)
		_ = ratio_setting.UpdateGroupRatioByJSONString(previousRatios)
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"claude max":"Max","claude-vip":"VIP","gpt-pro":"Pro"}`))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["claude-vip","claude max"]`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"claude max":1,"claude-vip":1,"gpt-pro":1,"bflabs":1}`))
	require.NoError(t, db.Create(&model.Ability{Group: "claude max", Model: "claude-opus-4-6", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "claude-vip", Model: "claude-opus-4-6", ChannelId: 2, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "gpt-pro", Model: "gpt-5.5", ChannelId: 3, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "bflabs", Model: "claude-opus-4-6", ChannelId: 4, Enabled: true}).Error)

	catalog := BuildConsumerChatCatalog("bflabs", SiteMarketDomestic)
	require.Equal(t, []string{"claude-opus-4-6", "gpt-5.5"}, catalog.Models)
	require.NotContains(t, catalog.Groups, "bflabs")
	require.Equal(t, []ConsumerChatRoute{
		{Model: "claude-opus-4-6", Group: "claude-vip"},
		{Model: "claude-opus-4-6", Group: "claude max"},
		{Model: "gpt-5.5", Group: "gpt-pro"},
	}, catalog.Routes)
}

func TestBuildConsumerChatCatalogPinsGlobalModels(t *testing.T) {
	db := setupConsumerCatalogDB(t)
	previousUsable := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() {
		_ = setting.UpdateUserUsableGroupsByJSONString(previousUsable)
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"gpt-pro":"Pro"}`))
	require.NoError(t, db.Create(&model.Ability{Group: "gpt-pro", Model: "gpt-5.5", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: GlobalUserGroup, Model: "gpt-5.5", ChannelId: 2, Enabled: true}).Error)

	catalog := BuildConsumerChatCatalog("gpt-pro", SiteMarketGlobal)
	require.Equal(t, []string{"gpt-5.5"}, catalog.Models)
	require.Equal(t, []ConsumerChatRoute{{Model: "gpt-5.5", Group: GlobalUserGroup}}, catalog.Routes)
	require.Len(t, catalog.Groups, 1)
	_, ok := catalog.Groups[GlobalUserGroup]
	require.True(t, ok)
}
