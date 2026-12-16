package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestResolveOwnedPrevisPreviousTaskCrossUserIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")

	prevDB := model.DB
	db, err := gorm.Open(sqlite.Open("file:previs_prev_isolation?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.VideoSubmission{}))
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })

	ownerTask := &model.Task{
		TaskID:     "task_previs_owner_1",
		UserId:     101,
		ChannelId:  9,
		Platform:   constant.TaskPlatform("tencent"),
		Status:     model.TaskStatusSuccess,
		Properties: model.Properties{OriginModelName: ratio_setting.WandVegaPrevisProModel},
		PrivateData: model.TaskPrivateData{
			TokenId:        501,
			WalletMarket:   model.WalletMarketEnterprise,
			UpstreamTaskID: "th-upstream-prev-1",
		},
	}
	require.NoError(t, db.Create(ownerTask).Error)

	makeCtx := func(userID, tokenID int) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
		c.Set("id", userID)
		common.SetContextKey(c, constant.ContextKeyTokenId, tokenID)
		c.Set("token_site_scope", model.WalletMarketEnterprise)
		return c
	}

	// Owner resolves their own completed Previs task.
	got, err := ResolveOwnedPrevisPreviousTask(makeCtx(101, 501), "task_previs_owner_1")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "th-upstream-prev-1", got.PrivateData.UpstreamTaskID)

	// Different user MUST NOT resolve user 101's task.
	otherUserGot, err := ResolveOwnedPrevisPreviousTask(makeCtx(202, 602), "task_previs_owner_1")
	require.NoError(t, err)
	require.Nil(t, otherUserGot)

	// TokenHub native channel gate rejects vod| channels and non-enterprise calls.
	entCtx := makeCtx(101, 501)
	vodCh := &model.Channel{Type: constant.ChannelTypeTencent, Key: "vod|ak|sk"}
	thCh := &model.Channel{Type: constant.ChannelTypeTencent, Key: "sk-tokenhub-key"}
	handled, allowed := tokenHubNativeAllowsRequest(entCtx, ratio_setting.Hy3DModel, vodCh)
	require.True(t, handled)
	require.False(t, allowed)
	handled, allowed = tokenHubNativeAllowsRequest(entCtx, ratio_setting.WandVegaPrevisProModel, vodCh)
	require.True(t, handled)
	require.False(t, allowed)
	handled, allowed = tokenHubNativeAllowsRequest(entCtx, ratio_setting.Hy3DModel, thCh)
	require.True(t, handled)
	require.True(t, allowed)

	// Task.GetResultURL returns /v1/3d/tasks/{id}/content for TokenHub 3D and never leaks upstream URL.
	t3d := &model.Task{
		TaskID:   "task_3d_url_1",
		Platform: constant.TaskPlatformTokenHub3D,
		Status:   model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
			BillingState: model.TaskBillingSettled,
			ResultURL:    "https://secret-upstream.cos.example.invalid/raw.glb?sign=leak",
		},
	}
	require.Equal(t, constant.EnterpriseOrigin+"/v1/3d/tasks/task_3d_url_1/content", t3d.GetResultURL())
}
