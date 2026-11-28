package relay

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWandRelayFreezesMeasuredInputBeforeDeferredReservation(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
	oldCatalog, oldBook := ratio_setting.VideoCatalogJSON(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.SourceGroup = "seedance-2.5", "Seedance 2.5", "企业"
	spec.Resolutions = []string{"1080p"}
	spec.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: 4}
	spec.Images = ratio_setting.VideoReferenceLimits{Max: 9, MaxBytes: 30 << 20}
	spec.Videos = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 200 << 20, MaxTotalSeconds: 15}
	spec.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 << 20, MaxTotalSeconds: 15}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"1080p": {Output: 51, Input: 31}}}
	encoded, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(encoded)))
	require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: "enterprise", Quota: 10000000}).Error)
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 2).Updates(map[string]any{"remain_quota": 10000000, "site_scope": "enterprise"}).Error)
	mapping := common.MapToJsonStr(map[string]interface{}{spec.ID: rc.WandVideoMapping(spec.ID)})
	ch := &model.Channel{Id: 486, Type: constant.ChannelTypeTencent, Key: "vod|123|synthetic-id|synthetic-secret", Models: spec.ID, Group: "企业", Status: 1, ModelMapping: &mapping}
	require.NoError(t, db.Create(ch).Error)
	row := &model.VideoSubmission{ID: "wand-snapshot-e2e", RequestHash: "wand-snapshot-e2e", UserID: 1, TokenID: 2, Market: "enterprise", PublicTaskID: "task_wand_snapshot"}
	won, err := model.ClaimVideoSubmission(context.Background(), row)
	require.NoError(t, err)
	require.True(t, won)
	data, err := os.ReadFile("../service/testdata/wand-reference-2s.mp4")
	require.NoError(t, err)
	audio, err := os.ReadFile("../service/testdata/wand-reference-2s.wav")
	require.NoError(t, err)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(`{"model":"seedance-2.5","prompt":"Video 1 motion","seconds":"6","resolution":"1080p","ratio":"16:9","image_urls":["https://example.invalid/face.jpg"],"video_urls":["data:video/mp4;base64,`+base64.StdEncoding.EncodeToString(data)+`"],"audio_urls":["data:audio/wav;base64,`+base64.StdEncoding.EncodeToString(audio)+`"]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "企业")
	c.Set("token_site_scope", "enterprise")
	c.Set(service.VideoSubmissionContextKey, row)
	c.Set(service.VideoSubmitDeferKey, true)
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, spec.ID))
	info := &rc.RelayInfo{UserId: 1, TokenId: 2, UsingGroup: "企业", WalletMarket: "enterprise", OriginModelName: spec.ID, TaskRelayInfo: &rc.TaskRelayInfo{PublicTaskID: row.PublicTaskID}}
	result, taskErr := RelayTaskSubmit(c, info)
	require.Nil(t, taskErr, "%+v", taskErr)
	require.NotNil(t, result)
	var task model.Task
	require.NoError(t, db.Where("task_id = ?", row.PublicTaskID).First(&task).Error)
	billing := task.PrivateData.BillingContext.WandVideoBilling
	require.NotNil(t, billing)
	require.Equal(t, 1, billing.InputVideoCount)
	require.InDelta(t, 2, billing.InputVideoSeconds, .001)
	require.Equal(t, "1.5-pro", billing.Version)
	require.Equal(t, 6360689, task.Quota, "6s output plus measured 2s reference must fit a CNY20 wallet")
	wallet, err := model.GetUserWalletForMarket(1, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 10000000-task.Quota, wallet.Quota)
	var token model.Token
	require.NoError(t, db.First(&token, 2).Error)
	require.Equal(t, wallet.Quota, token.RemainQuota)
	var plan model.VideoSubmitPlan
	require.NoError(t, db.Where("task_id = ?", task.ID).First(&plan).Error)
	relayCtx, cancel := newVideoSubmitRelayContext(context.Background(), &plan, row, ch, &task, ch.Key, 0, true)
	defer cancel()
	restored, ok := relayCtx.Get("wand_video_billing")
	require.True(t, ok)
	require.Equal(t, billing, restored)
}

func TestWandBillingSnapshotSurvivesBatchAcceptance(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	batch, items, tasks := acceptedVideoBatch(t, upstream, 2, 100)
	for i := range tasks {
		tasks[i].PrivateData.BillingContext.WandVideoBilling = &rc.WandVideoBilling{Version: "1.5-pro", InputVideoCount: 1, InputVideoSeconds: 2}
		require.NoError(t, db.Save(&tasks[i]).Error)
	}
	// The batch sender rebuilds its own Gin context without the Pro validation
	// context. Acceptance must preserve the reservation's measured facts.
	DispatchVideoBatch(context.Background(), batch.ID)
	require.Len(t, upstream.calls(), 2)
	for _, item := range items {
		var stored model.Task
		require.NoError(t, db.First(&stored, item.TaskID).Error)
		require.NotEmpty(t, stored.PrivateData.UpstreamTaskID)
		billing := stored.PrivateData.BillingContext.WandVideoBilling
		require.NotNil(t, billing)
		require.Equal(t, "1.5-pro", billing.Version)
		require.Equal(t, 1, billing.InputVideoCount)
		require.Equal(t, 2.0, billing.InputVideoSeconds)
	}
}
