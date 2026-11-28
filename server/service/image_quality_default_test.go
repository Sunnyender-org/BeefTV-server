package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestOnlineImage2FreezesDefaultQualityWithoutChangingRequestIdentity(t *testing.T) {
	for _, quality := range []string{"", "auto", "medium", "high"} {
		name := quality
		if name == "" {
			name = "omitted"
		}
		t.Run(name, func(t *testing.T) {
			db, command := setupOnlineImageGlobalWallet(t, 1000, 1000)
			if quality != "" {
				command.Request.Quality = common.GetPointer(quality)
			}
			result, err := SubmitOnlineExperienceTask(command)
			require.NoError(t, err)
			var payload model.OnlineTaskPayload
			require.NoError(t, db.Where("task_id = ?", result.Task.TaskID).First(&payload).Error)
			var frozen dto.OnlineExperienceTaskSubmitRequest
			require.NoError(t, common.UnmarshalJsonStr(payload.PayloadJSON, &frozen))
			want := quality
			if quality == "" || quality == "auto" {
				want = "low"
			}
			require.Equal(t, want, *frozen.Quality)
			replayed, err := ReplayOnlineExperienceTask(command.UserID, command.IdempotencyKey, command.Request)
			require.NoError(t, err)
			require.Equal(t, result.Task.TaskID, replayed.Task.TaskID)
			// Simulate a pre-policy task: replay must retain its saved upstream
			// parameters, rather than rewriting an unknown old generation.
			legacyJSON, err := common.Marshal(command.Request)
			require.NoError(t, err)
			require.NoError(t, db.Model(&model.OnlineTaskPayload{}).Where("task_id = ?", result.Task.TaskID).Update("payload_json", string(legacyJSON)).Error)
			replayed, err = SubmitOnlineExperienceTask(command)
			require.NoError(t, err)
			require.True(t, replayed.Replayed)
			require.NoError(t, db.Where("task_id = ?", result.Task.TaskID).First(&payload).Error)
			require.JSONEq(t, string(legacyJSON), payload.PayloadJSON)
		})
	}
}
