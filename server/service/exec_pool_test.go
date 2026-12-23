package service

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExecPoolWrittenStrictlyInsideAdminInfo(t *testing.T) {
	t.Run("task billing puts exec_pool under admin_info", func(t *testing.T) {
		task := &model.Task{
			PrivateData: model.TaskPrivateData{
				ExecPool: "b70",
			},
		}
		other := map[string]any{}
		appendTaskBillingInfo(task, 100, other)
		_, topLevel := other["exec_pool"]
		require.False(t, topLevel, "exec_pool must not appear at top level of Log.Other")
		adminInfo, ok := other["admin_info"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "b70", adminInfo["exec_pool"])
	})

	t.Run("GenerateTextOtherInfo puts context exec_pool under admin_info", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		common.SetContextKey(c, constant.ContextKeyExecPool, "pro5000")
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{},
		}
		other := GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)
		_, topLevel := other["exec_pool"]
		require.False(t, topLevel)
		adminInfo, ok := other["admin_info"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "pro5000", adminInfo["exec_pool"])
	})

	t.Run("StripSelfHostedInternalJSONFields and PublicVideoTaskData remove exec_pool and worker_node", func(t *testing.T) {
		raw := []byte(`{"status":"COMPLETED","exec_pool":"b70","worker_node":"b70-gpu0","gateway_meta":{"job_id":"j1","exec_pool":"b70","worker_node":"b70-gpu0"}}`)
		cleaned := StripSelfHostedInternalJSONFields(raw)
		require.NotContains(t, string(cleaned), "exec_pool")
		require.NotContains(t, string(cleaned), "worker_node")
		require.NotContains(t, string(cleaned), "b70")
		require.Contains(t, string(cleaned), `"job_id":"j1"`)

		nonEnterprise := &model.Task{Platform: constant.TaskPlatform("fal")}
		pub := PublicVideoTaskData(raw, nonEnterprise)
		require.NotContains(t, string(pub), "exec_pool")
		require.NotContains(t, string(pub), "worker_node")
		require.NotContains(t, string(pub), "b70")

		enterprise := &model.Task{Platform: constant.TaskPlatform("fal"), PrivateData: model.TaskPrivateData{Key: "secret-key"}}
		pubWithKey := PublicVideoTaskData(raw, enterprise)
		require.NotContains(t, string(pubWithKey), "exec_pool")
		require.NotContains(t, string(pubWithKey), "worker_node")
		require.NotContains(t, string(pubWithKey), "b70")
	})
}
