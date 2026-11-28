package model

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestVideoFundingAndLargePlanCommitOrRollbackTogether(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "storage-failure"
		}
		t.Run(name, func(t *testing.T) {
			videoFundingDB(t)
			row, task := videoReservation(t, name, WalletMarketDomestic, 1000, 3000)
			payload := append([]byte(`{"prompt":"`), bytes.Repeat([]byte("a"), 9<<20)...)
			payload = append(payload, []byte(`"}`)...)
			plan := &VideoSubmitPlan{SubmissionID: row.ID, UserID: 1, TokenID: task.PrivateData.TokenId, ChannelID: task.ChannelId, Payload: payload}
			if fail {
				require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("test:reject-video-plan", func(tx *gorm.DB) {
					if tx.Statement.Table == "video_submit_plans" {
						tx.AddError(errors.New("synthetic storage failure"))
					}
				}))
			}
			err := ReserveVideoTaskWithPlan(context.Background(), row.ID, task, "wallet_only", "", plan)
			var user User
			var token Token
			require.NoError(t, DB.First(&user, 1).Error)
			require.NoError(t, DB.First(&token, task.PrivateData.TokenId).Error)
			var fresh VideoSubmission
			require.NoError(t, DB.First(&fresh, "id = ?", row.ID).Error)
			if fail {
				require.ErrorContains(t, err, "synthetic storage failure")
				require.Equal(t, 5000, user.Quota)
				require.Equal(t, 3000, token.RemainQuota)
				require.Zero(t, user.UsedQuota)
				require.Zero(t, fresh.TaskID)
				var count int64
				require.NoError(t, DB.Model(&Task{}).Where("task_id = ?", task.TaskID).Count(&count).Error)
				require.Zero(t, count)
			} else {
				require.NoError(t, err)
				require.Equal(t, 4000, user.Quota)
				require.Equal(t, 2000, token.RemainQuota)
				require.Equal(t, task.ID, fresh.TaskID)
				var stored VideoSubmitPlan
				require.NoError(t, DB.First(&stored, task.ID).Error)
				require.Equal(t, payload, stored.Payload)
			}
		})
	}
}
