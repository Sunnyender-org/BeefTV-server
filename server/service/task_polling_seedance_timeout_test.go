package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestSweepTimedOutTasksSkipsType54AfterQueuedDelete404(t *testing.T) {
	truncate(t)
	InitHttpClient()
	var gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if gets.Add(1) == 1 {
				_, _ = io.WriteString(w, `{"status":"queued"}`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"not found"}}`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)

	const userID, tokenID, channelID = 81, 81, 81
	const initQuota, preConsumed = 10000, 4000
	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-sweep-54", 6000)
	seedSeedanceChannel(t, channelID, server.URL, "upstream-key")
	useFakeSeedanceUpstream(t, nativeSeedanceUpstream{})
	seedance := insertSeedanceTask(t, userID, tokenID, channelID, "task_sweep_54", "seedance-2.0-mini", model.TaskStatusQueued, preConsumed)
	_, err := DeleteOwnedSeedanceVideo(context.Background(), userID, tokenID, seedance.TaskID, nil, false)
	require.NotNil(t, err)
	require.Equal(t, http.StatusConflict, err.Status)
	require.Equal(t, initQuota, getUserQuota(t, userID))

	control := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	control.TaskID = "task_sweep_other"
	control.Platform = constant.TaskPlatformSuno
	control.Status = model.TaskStatusInProgress
	control.Progress = "20%"
	require.NoError(t, model.DB.Create(control).Error)

	oldCutoff := time.Now().Unix() - 120
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id IN ?", []int64{seedance.ID, control.ID}).Update("submit_time", oldCutoff).Error)

	prevTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = prevTimeout })

	sweepTimedOutTasks(context.Background())

	require.Equal(t, initQuota+preConsumed, getUserQuota(t, userID), "only the non-Seedance control task refunds")
	reloaded54, _, _ := model.GetByTaskId(userID, seedance.TaskID)
	require.EqualValues(t, model.TaskStatusQueued, reloaded54.Status)
	require.False(t, reloaded54.ResultHidden())
	reloadedOther, _, _ := model.GetByTaskId(userID, control.TaskID)
	require.EqualValues(t, model.TaskStatusFailure, reloadedOther.Status)
	require.Equal(t, "100%", reloadedOther.Progress)
}
