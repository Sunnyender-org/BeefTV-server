package router

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestOnlineVideoReplayCannotCrossWalletMarkets(t *testing.T) {
	f := setupOnlineVideoRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	body, err := common.Marshal(map[string]any{"operation": "text2video", "model": onlineVideoRouteModel, "group": onlineVideoRouteMemberGroup, "prompt": "test", "seconds": 4, "resolution": "720p"})
	require.NoError(t, err)
	accepted := requireOnlineTaskAccepted(t, f.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-market-replay", body))
	var task model.Task
	require.NoError(t, f.db.Where("task_id = ?", accepted.TaskID).First(&task).Error)
	task.PrivateData.WalletMarket = model.WalletMarketGlobal
	require.NoError(t, f.db.Save(&task).Error)
	hits := f.hits
	retry := f.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-market-replay", body)
	require.Equal(t, http.StatusConflict, retry.Code, retry.Body.String())
	require.Equal(t, hits, f.hits)
	recovery := f.request(http.MethodPost, "/api/online/tasks/recover", onlineVideoRouteUserID, "video-market-replay", body)
	require.Equal(t, http.StatusNotFound, recovery.Code, recovery.Body.String())
	require.Equal(t, hits, f.hits)
	var req dto.OnlineExperienceTaskSubmitRequest
	require.NoError(t, common.Unmarshal(body, &req))
	replay, err := service.ReplayOnlineExperienceTask(onlineVideoRouteUserID, "video-market-replay", req)
	require.NoError(t, err)
	require.Equal(t, accepted.TaskID, replay.Task.TaskID)
}
