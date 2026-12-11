package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestEnterpriseTaskListDoesNotExposeSupplierWithAdminOwnedAPIKey(t *testing.T) {
	setupArtifactControllerTestDB(t)
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	task := &model.Task{TaskID: "task_mapped_private", UserId: 1, Platform: constant.TaskPlatform("23"), Status: model.TaskStatusInProgress,
		Properties:  model.Properties{OriginModelName: "seedance-2.0", UpstreamModelName: "vod/wand-vega-video/1.0-pro"},
		PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketEnterprise},
		Data:        []byte(`{"ModelName":"wand-vega-video","ModelVersion":"1.0-pro"}`)}
	for _, fillUser := range []bool{false, true} {
		c, _ := newAuthenticatedContext(t, http.MethodGet, "https://enterprise.beefapi.com/api/task/self", nil, 1)
		c.Set("role", common.RoleRootUser)
		c.Set("token_id", 7)
		rows, err := tasksToDto(c, []*model.Task{task}, fillUser)
		require.NoError(t, err)
		body, err := common.Marshal(rows)
		require.NoError(t, err)
		require.NotContains(t, string(body), "wand-vega")
		require.Contains(t, string(body), "seedance-2.0")
	}
}

func TestBeefTVTaskFailureDisplayPreservesStoredAndAdminEvidence(t *testing.T) {
	setupArtifactControllerTestDB(t)
	raw := "获取渠道信息失败，请联系管理员，渠道ID：445"
	task := &model.Task{TaskID: "task_failure_brand", UserId: 1, ChannelId: 445, Platform: constant.TaskPlatformSuno, Status: model.TaskStatusFailure, FailReason: raw}
	for _, tc := range []struct {
		brand string
		admin bool
	}{{"beeftv", false}, {"", false}, {"beeftv", true}} {
		c, _ := newAuthenticatedContext(t, http.MethodGet, "https://beeftv.app/api/task/self", nil, 1)
		c.Set("site_brand", tc.brand)
		if tc.admin {
			c.Set("role", common.RoleRootUser)
			c.Set("token_id", 0)
		} else {
			c.Set("role", common.RoleCommonUser)
		}
		rows, err := tasksToDto(c, []*model.Task{task}, tc.admin)
		require.NoError(t, err)
		if tc.brand == "beeftv" && !tc.admin {
			require.Equal(t, "暂时无法确认任务的执行状态，请联系支持核对。", rows[0].FailReason)
		} else {
			require.Equal(t, raw, rows[0].FailReason)
		}
		require.Equal(t, raw, task.FailReason)
	}
}

func TestEnterpriseTaskListHidesSupplierPlatformsAndKeepsAdminRawPlatform(t *testing.T) {
	setupArtifactControllerTestDB(t)
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })

	tasks := []*model.Task{
		{
			TaskID:      "task_media_pub",
			UserId:      1,
			Platform:    constant.TaskPlatform("mps_subtitle_erase"),
			Action:      "subtitle_erase",
			Status:      model.TaskStatusSuccess,
			Properties:  model.Properties{OriginModelName: "video-subtitle-erase"},
			PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketEnterprise},
		},
		{
			TaskID:      "task_upscale_pub",
			UserId:      1,
			Platform:    constant.TaskPlatformFalUpscale,
			Action:      "upscale_video",
			Status:      model.TaskStatusSuccess,
			Properties:  model.Properties{OriginModelName: "topaz-video"},
			PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketEnterprise},
		},
	}

	cCustomer, _ := newAuthenticatedContext(t, http.MethodGet, "https://beeftv.app/api/task/self", nil, 1)
	cCustomer.Set("role", common.RoleCommonUser)
	customerRows, err := tasksToDto(cCustomer, tasks, false)
	require.NoError(t, err)
	body, err := common.Marshal(customerRows)
	require.NoError(t, err)
	require.NotContains(t, string(body), "mps")
	require.NotContains(t, string(body), "fal")
	require.Equal(t, "media_processing", customerRows[0].Platform)
	require.Equal(t, "media_upscale", customerRows[1].Platform)

	cAdmin, _ := newAuthenticatedContext(t, http.MethodGet, "https://enterprise.beefapi.com/api/task/", nil, 1)
	cAdmin.Set("role", common.RoleRootUser)
	cAdmin.Set("token_id", 0)
	adminRows, err := tasksToDto(cAdmin, tasks, true)
	require.NoError(t, err)
	require.Equal(t, "mps_subtitle_erase", adminRows[0].Platform)
	require.Equal(t, string(constant.TaskPlatformFalUpscale), adminRows[1].Platform)
}

func TestTaskLogIncludesOwnedTokenNameWithoutExposingSecret(t *testing.T) {
	db := setupArtifactControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}))
	require.NoError(t, db.Create(&model.Token{Id: 801, UserId: 1, Name: "ai", Key: "secret-key-should-never-appear-1"}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 802, UserId: 2, Name: "other-user-key", Key: "secret-key-should-never-appear-2"}).Error)

	tasks := []*model.Task{
		{
			TaskID:      "task_with_owned_token",
			UserId:      1,
			Platform:    constant.TaskPlatform("66"),
			Status:      model.TaskStatusSuccess,
			Properties:  model.Properties{OriginModelName: "minimax-h3-beeftv"},
			PrivateData: model.TaskPrivateData{TokenId: 801, WalletMarket: model.WalletMarketEnterprise},
		},
		{
			TaskID:      "task_with_mismatched_token",
			UserId:      1,
			Platform:    constant.TaskPlatform("66"),
			Status:      model.TaskStatusSuccess,
			Properties:  model.Properties{OriginModelName: "minimax-h3-beeftv"},
			PrivateData: model.TaskPrivateData{TokenId: 802, WalletMarket: model.WalletMarketEnterprise},
		},
	}

	cCustomer, _ := newAuthenticatedContext(t, http.MethodGet, "https://beeftv.cn/api/task/self", nil, 1)
	cCustomer.Set("role", common.RoleCommonUser)
	rows, err := tasksToDto(cCustomer, tasks, false)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "ai", rows[0].TokenName)
	require.Empty(t, rows[1].TokenName)

	body, err := common.Marshal(rows)
	require.NoError(t, err)
	require.NotContains(t, string(body), "secret-key-should-never-appear")
}
