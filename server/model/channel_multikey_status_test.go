package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOnlineExperienceExactLastKeyDisableRemovesMemoryCacheSelection(t *testing.T) {
	previousDB := DB
	previousMemoryCacheEnabled := common.MemoryCacheEnabled
	channelSyncLock.Lock()
	previousChannels := channelsIDM
	previousPools := group2model2channels
	previousAbilities := group2modelAbilities
	channelSyncLock.Unlock()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	DB = db
	common.MemoryCacheEnabled = true
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
	channel := &Channel{
		Id: 9911, Type: constant.ChannelTypeOpenAI, Name: "cached multi-key", Key: "disabled-key\nlast-key",
		Status: common.ChannelStatusEnabled, Models: "gpt-image-2", Group: "member",
		ChannelInfo: ChannelInfo{
			IsMultiKey:         true,
			MultiKeySize:       2,
			MultiKeyStatusList: map[int]int{0: common.ChannelStatusAutoDisabled},
		},
	}
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&Ability{Group: "member", Model: "gpt-image-2", ChannelId: channel.Id, Enabled: true}).Error)
	InitChannelCache()
	t.Cleanup(func() {
		DB = previousDB
		common.MemoryCacheEnabled = previousMemoryCacheEnabled
		channelSyncLock.Lock()
		channelsIDM = previousChannels
		group2model2channels = previousPools
		group2modelAbilities = previousAbilities
		channelSyncLock.Unlock()
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	selected, err := GetRandomSatisfiedChannel("member", "gpt-image-2", 0, nil)
	require.NoError(t, err)
	require.Equal(t, channel.Id, selected.Id)
	require.True(t, UpdateChannelStatusByKeyIndex(channel.Id, 1, common.ChannelStatusAutoDisabled, "last key failed"))
	selected, err = GetRandomSatisfiedChannel("member", "gpt-image-2", 0, nil)
	require.NoError(t, err)
	require.Nil(t, selected)
	cached, err := CacheGetChannel(channel.Id)
	require.NoError(t, err)
	require.Equal(t, common.ChannelStatusAutoDisabled, cached.Status)
	require.Equal(t, common.ChannelStatusAutoDisabled, cached.ChannelInfo.MultiKeyStatusList[0])
	require.Equal(t, common.ChannelStatusAutoDisabled, cached.ChannelInfo.MultiKeyStatusList[1])
}
