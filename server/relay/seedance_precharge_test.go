package relay

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Replays the reported order's specifications and pre-submit wallet balance in
// a disposable database. No historical ledger or real provider is touched.
func TestSeedanceIncidentReservationRejectsBeforeUpstream(t *testing.T) {
	for _, tc := range []struct {
		name       string
		balance, n int
	}{
		{"original-single-order", 23258670, 1},
		{"batch-can-afford-one-but-not-two", 80000000, 2},
	} {
		t.Run(tc.name, func(t *testing.T) { seedanceIncidentReservationReplay(t, tc.balance, tc.n) })
	}
}
func seedanceIncidentReservationReplay(t *testing.T, balance, n int) {
	t.Setenv("VIDEO_BATCH_ENABLED", "true")
	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = "seedance-2.5"
	s.Label = "Seedance 2.5"
	s.Payload = "seedance"
	s.SourceGroup = "seedance"
	s.Resolutions = []string{"1080p"}
	s.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: 30}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"1080p": {Output: 78, Input: 46}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", balance).Error)
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 2).Update("remain_quota", 100000000).Error)
	upstream := newFakeVideoUpstream(t)
	ch := &model.Channel{Id: 343, Type: constant.ChannelTypeDoubaoVideo, Key: "synthetic-key", BaseURL: &upstream.server.URL, Models: s.ID, Group: "seedance", Status: 1}
	require.NoError(t, db.Create(ch).Error)
	row := &model.VideoSubmission{ID: "incident-replay", RequestHash: "incident-replay", UserID: 1, TokenID: 2, Market: "domestic", PublicTaskID: "task_incident_replay"}
	won, err := model.ClaimVideoSubmission(context.Background(), row)
	require.NoError(t, err)
	require.True(t, won)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(`{"model":"seedance-2.5","prompt":"replay","duration":30,"resolution":"1080p","ratio":"16:9","n":%d}`, n)))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "seedance")
	c.Set(service.VideoSubmissionContextKey, row)
	c.Set(string(constant.ContextKeyVideoBatchEntry), true)
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, s.ID))
	info := &relaycommon.RelayInfo{UserId: 1, TokenId: 2, UsingGroup: "seedance", WalletMarket: "domestic", OriginModelName: s.ID, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: row.PublicTaskID}}
	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	require.Equal(t, 59788053, info.PriceData.Quota)
	require.Equal(t, "video_reservation_failed", taskErr.Code)
	require.Equal(t, http.StatusPaymentRequired, taskErr.StatusCode, "%+v", taskErr)
	details := taskErr.Data.(*service.VideoReservationDetails)
	require.Equal(t, "wallet_quota_insufficient", details.Reason)
	require.Equal(t, 59788053*n, details.RequiredQuota)
	require.Equal(t, balance, *details.AvailableQuota)
	require.Empty(t, upstream.calls())
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, balance, user.Quota)
	var taskCount int64
	require.NoError(t, db.Model(&model.Task{}).Count(&taskCount).Error)
	require.Zero(t, taskCount)
	var token model.Token
	require.NoError(t, db.First(&token, 2).Error)
	require.Equal(t, 100000000, token.RemainQuota)
}
