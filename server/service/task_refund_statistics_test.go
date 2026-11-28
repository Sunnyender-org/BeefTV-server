package service

import (
	"context"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"strconv"
	"testing"
)

func TestTaskRefundCorrectsExistingStatisticsOnce(t *testing.T) {
	for _, final := range []int{1292365, 0} {
		t.Run(strconv.Itoa(final), func(t *testing.T) {
			truncate(t)
			const reserved = 2966862
			seedUser(t, 701, 10000000-reserved)
			seedToken(t, 701, 701, "stats-fixture", 10000000-reserved)
			seedChannel(t, 701)
			require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", 701).Update("used_quota", reserved).Error)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 701).Update("used_quota", reserved).Error)
			task := makeTask(701, 701, reserved, 701, BillingSourceWallet, 0)
			task.Status = model.TaskStatusInProgress
			task.PrivateData.FundingRequestID = "stats-fixture"
			require.NoError(t, task.Insert())
			before := task.Status
			task.Status = model.TaskStatusSuccess
			if final == 0 {
				task.Status = model.TaskStatusFailure
			}
			won, err := FinalizeTaskBilling(context.Background(), task, before, final, "fixture")
			require.NoError(t, err)
			require.True(t, won)
			var user model.User
			var channel model.Channel
			require.NoError(t, model.DB.First(&user, 701).Error)
			require.NoError(t, model.DB.First(&channel, 701).Error)
			require.Equal(t, final, user.UsedQuota)
			require.EqualValues(t, final, channel.UsedQuota)
			require.Equal(t, 10000000-final, user.Quota)
			won, err = FinalizeTaskBilling(context.Background(), task, before, final, "retry")
			require.NoError(t, err)
			require.False(t, won)
			require.NoError(t, model.DB.First(&user, 701).Error)
			require.Equal(t, final, user.UsedQuota)
		})
	}
}
