package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestInitChannelCacheHandlesChannelGroupWithoutAbilities(t *testing.T) {
	origDB := DB
	origCache := common.MemoryCacheEnabled
	channelSyncLock.RLock()
	origChannelsIDM := channelsIDM
	origGroup2Model2Channels := group2model2channels
	origGroup2ModelAbilities := group2modelAbilities
	channelSyncLock.RUnlock()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		channelSyncLock.Lock()
		channelsIDM = origChannelsIDM
		group2model2channels = origGroup2Model2Channels
		group2modelAbilities = origGroup2ModelAbilities
		channelSyncLock.Unlock()
		DB = origDB
		common.MemoryCacheEnabled = origCache
		_ = sqlDB.Close()
	})

	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))

	ch := &Channel{
		Id:     405,
		Type:   constant.ChannelTypeOpenAI,
		Status: common.ChannelStatusEnabled,
		Name:   "Multi-group enterprise channel",
		Group:  "企业,test,deepseek",
		Models: "deepseek-v4.1-flash",
	}
	require.NoError(t, db.Create(ch).Error)
	require.NoError(t, db.Create(&Ability{
		Group:     "企业",
		Model:     "deepseek-v4.1-flash",
		ChannelId: ch.Id,
		Enabled:   true,
	}).Error)

	DB = db
	common.MemoryCacheEnabled = true

	require.NotPanics(t, func() {
		InitChannelCache()
	})

	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()
	require.Equal(t, []int{405}, group2model2channels["企业"]["deepseek-v4.1-flash"])
	_, hasTest := group2model2channels["test"]
	_, hasDeepseek := group2model2channels["deepseek"]
	require.False(t, hasTest, "groups without ability rows must not be added to cache routing pools")
	require.False(t, hasDeepseek, "groups without ability rows must not be added to cache routing pools")
	require.True(t, IsChannelEnabledForGroupModel("企业", "deepseek-v4.1-flash", 405))
	require.False(t, IsChannelEnabledForGroupModel("test", "deepseek-v4.1-flash", 405))
}
