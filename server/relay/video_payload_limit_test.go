package relay

import (
	"bytes"
	"context"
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

func TestVideoPayloadUsesIngressLimitWithoutTruncation(t *testing.T) {
	old := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 16
	t.Cleanup(func() { constant.MaxRequestBodyMB = old })
	for _, size := range []int{8<<20 + 1, 16 << 20, 16<<20 + 1} {
		body := bytes.Repeat([]byte("x"), size)
		got, err := readVideoSubmitPayload(nil, bytes.NewReader(body), nil)
		if size > 16<<20 {
			require.Nil(t, got)
			require.NotNil(t, err)
			require.Equal(t, "video_request_body_too_large", err.Code)
			require.Equal(t, http.StatusRequestEntityTooLarge, err.StatusCode)
		} else {
			require.Nil(t, err)
			require.Equal(t, body, got)
		}
	}
	constant.MaxRequestBodyMB = 512
	require.EqualValues(t, 64<<20, videoSubmitPayloadLimit(nil, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeDoubaoVideo}}))
}

// Exercises the actual reservation boundary, not just the byte-reader helper.
func TestDeferredVideoPayloadCheckedBeforeFundingAndLargePayloadPersisted(t *testing.T) {
	t.Cleanup(service.SetVideoCallbackSigningKeyForTest("payload-test-signing-key"))
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://callback.example.test")
	for _, limit := range []int{1, 16} {
		t.Run(string(rune('a'+limit)), func(t *testing.T) {
			db := setupVideoBatchDispatchDB(t)
			require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
			oldLimit, oldCatalog := constant.MaxRequestBodyMB, ratio_setting.VideoCatalogJSON()
			constant.MaxRequestBodyMB = limit
			t.Cleanup(func() {
				constant.MaxRequestBodyMB = oldLimit
				require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
			})
			spec := ratio_setting.VideoTemplate("seedance")
			spec.ID, spec.Label, spec.SourceGroup = "seedance-2.5", "Seedance 2.5", "seedance"
			spec.Resolutions = []string{"720p"}
			spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1, Input: 1}}}
			catalog, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
			require.NoError(t, err)
			require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalog)))
			const balance = 100000000
			require.NoError(t, db.Model(&model.User{}).Where("id = 1").Update("quota", balance).Error)
			require.NoError(t, db.Model(&model.Token{}).Where("id = 2").Update("remain_quota", balance).Error)
			upstream := newFakeVideoUpstream(t)
			ch := &model.Channel{Id: 343, Type: constant.ChannelTypeDoubaoVideo, Key: "synthetic-key", BaseURL: &upstream.server.URL, Models: spec.ID, Group: "seedance", Status: 1}
			require.NoError(t, db.Create(ch).Error)
			row := &model.VideoSubmission{ID: "large-payload", RequestHash: "large-payload", UserID: 1, TokenID: 2, Market: "domestic", PublicTaskID: "task_large_payload"}
			won, err := model.ClaimVideoSubmission(context.Background(), row)
			require.NoError(t, err)
			require.True(t, won)
			image := "data:image/png;base64," + strings.Repeat("A", 9<<20)
			body, err := common.Marshal(map[string]any{"model": spec.ID, "prompt": "cube", "duration": 4, "resolution": "720p", "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": image}}}})
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			// Exercise the outbound serialization guard independently of ingress,
			// which normally rejects an oversized raw body even earlier.
			c.Set("normalized_video_request", body)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "seedance")
			c.Set(service.VideoSubmissionContextKey, row)
			c.Set(service.VideoSubmitDeferKey, true)
			require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, spec.ID))
			info := &relaycommon.RelayInfo{UserId: 1, TokenId: 2, UsingGroup: "seedance", WalletMarket: "domestic", OriginModelName: spec.ID, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: row.PublicTaskID}}
			result, taskErr := RelayTaskSubmit(c, info)
			var user model.User
			require.NoError(t, db.First(&user, 1).Error)
			if limit == 1 {
				require.NotNil(t, taskErr)
				require.Equal(t, "video_request_body_too_large", taskErr.Code)
				require.Equal(t, balance, user.Quota)
				require.Nil(t, service.ReservedVideoTask(c))
			} else {
				require.Nil(t, taskErr)
				require.True(t, result.Deferred)
				require.Less(t, user.Quota, balance)
				var plan model.VideoSubmitPlan
				require.NoError(t, db.First(&plan, result.ReservedTaskID).Error)
				require.Greater(t, len(plan.Payload), 8<<20)
				require.Contains(t, string(plan.Payload), image)
				var frozen map[string]any
				require.NoError(t, common.Unmarshal(plan.Payload, &frozen))
				require.Equal(t, service.VideoCallbackURL(row.PublicTaskID), frozen["callback_url"])
				require.Equal(t, row.PublicTaskID, service.ReservedVideoTask(c).TaskID)
				require.Empty(t, upstream.calls(), "receipt persistence must precede the provider call")
				DispatchReservedVideoSubmit(context.Background(), result.ReservedTaskID)
				require.Len(t, upstream.calls(), 1)
				require.Equal(t, string(plan.Payload), upstream.calls()[0], "large payload reaches the provider intact")
				DispatchReservedVideoSubmit(context.Background(), result.ReservedTaskID)
				require.Len(t, upstream.calls(), 1, "recovery must not submit twice")
			}
			if limit == 1 {
				require.Empty(t, upstream.calls())
			}
		})
	}
}
