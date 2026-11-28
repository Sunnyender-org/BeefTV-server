package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelCooldownReaperTestDB(t *testing.T) {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)

	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.User{}))
	require.NoError(t, db.Create(&model.User{
		Id:       1,
		Username: "root",
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
	}).Error)
}

func TestReapExpiredChannelCooldownsReEnablesOnlyExpiredCooldown(t *testing.T) {
	setupChannelCooldownReaperTestDB(t)
	now := time.Now().Unix()

	channels := []model.Channel{
		{Id: 1, Name: "expired cooldown", Key: "sk-expired", Status: common.ChannelStatusAutoDisabled, CooldownUntil: now - 1, Models: "gpt-5", Group: "default"},
		{Id: 2, Name: "future cooldown", Key: "sk-future", Status: common.ChannelStatusAutoDisabled, CooldownUntil: now + 3600, Models: "gpt-5", Group: "default"},
		{Id: 3, Name: "permanent auto disabled", Key: "sk-permanent", Status: common.ChannelStatusAutoDisabled, CooldownUntil: 0, Models: "gpt-5", Group: "default"},
		{Id: 4, Name: "manual disabled expired", Key: "sk-manual", Status: common.ChannelStatusManuallyDisabled, CooldownUntil: now - 1, Models: "gpt-5", Group: "default"},
	}
	require.NoError(t, model.DB.Create(&channels).Error)
	for _, ch := range channels {
		require.NoError(t, model.DB.Create(&model.Ability{
			Group:     "default",
			Model:     "gpt-5",
			ChannelId: ch.Id,
			Enabled:   false,
		}).Error)
	}

	reapExpiredChannelCooldowns()

	var expired model.Channel
	require.NoError(t, model.DB.Select("status", "cooldown_until").Where("id = ?", 1).First(&expired).Error)
	require.Equal(t, common.ChannelStatusEnabled, expired.Status)
	require.Equal(t, int64(0), expired.CooldownUntil)

	var expiredAbility model.Ability
	require.NoError(t, model.DB.Where("channel_id = ?", 1).First(&expiredAbility).Error)
	require.True(t, expiredAbility.Enabled)

	var future model.Channel
	require.NoError(t, model.DB.Select("status", "cooldown_until").Where("id = ?", 2).First(&future).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, future.Status)
	require.Greater(t, future.CooldownUntil, now)

	var permanent model.Channel
	require.NoError(t, model.DB.Select("status", "cooldown_until").Where("id = ?", 3).First(&permanent).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, permanent.Status)
	require.Equal(t, int64(0), permanent.CooldownUntil)

	var manual model.Channel
	require.NoError(t, model.DB.Select("status", "cooldown_until").Where("id = ?", 4).First(&manual).Error)
	require.Equal(t, common.ChannelStatusManuallyDisabled, manual.Status)
	require.LessOrEqual(t, manual.CooldownUntil, now)
}

func TestOnlineExperienceReapExpiredChannelCooldownsRollsBackChannelWhenAbilityUpdateFails(t *testing.T) {
	setupChannelCooldownReaperTestDB(t)
	now := time.Now().Unix()
	require.NoError(t, model.DB.Create(&model.Channel{
		Id: 5, Name: "atomic cooldown recovery", Key: "sk-atomic",
		Status: common.ChannelStatusAutoDisabled, CooldownUntil: now - 1,
		Models: "gpt-5", Group: "default",
	}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group: "default", Model: "gpt-5", ChannelId: 5, Enabled: false,
	}).Error)

	const callbackName = "test:fail_cooldown_ability_update"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "abilities" {
			tx.AddError(errors.New("injected ability update failure"))
		}
	}))
	reapExpiredChannelCooldowns()
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, 5).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.Status)
	require.Equal(t, now-1, channel.CooldownUntil, "failed ability update must roll back the channel transition")
	var ability model.Ability
	require.NoError(t, model.DB.Where("channel_id = ?", 5).First(&ability).Error)
	require.False(t, ability.Enabled)

	model.DB.Callback().Update().Remove(callbackName)
	reapExpiredChannelCooldowns()
	require.NoError(t, model.DB.First(&channel, 5).Error)
	require.Equal(t, common.ChannelStatusEnabled, channel.Status)
	require.Zero(t, channel.CooldownUntil)
	require.NoError(t, model.DB.Where("channel_id = ?", 5).First(&ability).Error)
	require.True(t, ability.Enabled)
}

func TestCooldownChannelRespectsGlobalAutomaticManagementSwitch(t *testing.T) {
	setupChannelCooldownReaperTestDB(t)
	prev := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = false
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = prev })

	require.NoError(t, model.DB.Create(&model.Channel{
		Id:     10,
		Name:   "openai",
		Key:    "sk-openai",
		Status: common.ChannelStatusEnabled,
		Models: "gpt-5",
		Group:  "default",
	}).Error)

	CooldownChannel(*types.NewChannelError(10, constant.ChannelTypeOpenAI, "openai", false, "", true), "rate limited", time.Now().Add(time.Hour))

	var channel model.Channel
	require.NoError(t, model.DB.Select("status", "cooldown_until").Where("id = ?", 10).First(&channel).Error)
	require.Equal(t, common.ChannelStatusEnabled, channel.Status)
	require.Equal(t, int64(0), channel.CooldownUntil)
}
