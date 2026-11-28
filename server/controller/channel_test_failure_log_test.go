package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestUnsupportedChannelFailureLogWithIPRecording(t *testing.T) {
	db := setupChannelBillingTestDB(t)
	previousLogDB, previousRedis := model.LOG_DB, common.RedisEnabled
	model.LOG_DB, common.RedisEnabled = db, false
	t.Cleanup(func() {
		model.LOG_DB, common.RedisEnabled = previousLogDB, previousRedis
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "root", Setting: `{"record_ip_log":true}`}).Error)
	channel := &model.Channel{Id: 343, Type: constant.ChannelTypeDoubaoVideo, Models: "seedance-2.0-mini", Status: common.ChannelStatusEnabled}
	result := testChannel(channel, "", "", false)
	require.ErrorContains(t, result.localErr, "channel test is not supported")
	require.Nil(t, result.context)
	// Exercise the exact production failure path, without calling an upstream.
	recordChannelTestFailureLog(result.context, channel, "", getChannelTestFailureReason(result), 0)
	var log model.Log
	require.NoError(t, db.First(&log).Error)
	require.Equal(t, model.LogTypeError, log.Type)
	require.Equal(t, 343, log.ChannelId)
	require.Equal(t, "seedance-2.0-mini", log.ModelName)
	require.Equal(t, result.localErr.Error(), log.Content)
	require.Empty(t, log.Ip)
}
