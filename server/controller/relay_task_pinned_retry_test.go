package controller

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRelayTaskRetryPreservesPinnedOriginCredential(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "false")
	db := setupArtifactControllerTestDB(t)
	oldLog, oldBatch, oldRedis, oldCache, oldRetry := model.LOG_DB, common.BatchUpdateEnabled, common.RedisEnabled, common.MemoryCacheEnabled, common.RetryTimes
	model.LOG_DB = db
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.RetryTimes = 1
	t.Cleanup(func() {
		model.LOG_DB = oldLog
		common.BatchUpdateEnabled = oldBatch
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldCache
		common.RetryTimes = oldRetry
	})

	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.Token{}, &model.Channel{}, &model.UserWallet{}, &model.Task{}, &model.VideoPoll{}))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 20000000).Error)
	require.NoError(t, db.Create(&model.Token{Id: 1, UserId: 1, Key: "synthetic-remix-token", SiteScope: model.WalletMarketDomestic, RemainQuota: 20000000, Status: 1}).Error)
	service.InitHttpClient()

	for _, tc := range []struct {
		name               string
		afterFirstFailure  string
		wantAttempts       int
		wantHTTPStatus     int
		wantResponseSubstr string
		wantConsumed       bool
	}{
		{
			name:           "retry after transient 500 stays on original pinned key and charges once",
			wantAttempts:   2,
			wantHTTPStatus: http.StatusOK,
			wantConsumed:   true,
		},
		{
			name:               "retry fails closed and refunds when original pinned key is disabled after first failure",
			afterFirstFailure:  "disable_key",
			wantAttempts:       1,
			wantHTTPStatus:     http.StatusBadRequest,
			wantResponseSubstr: "channel_no_available_key",
			wantConsumed:       false,
		},
		{
			name:               "retry fails closed and refunds when locked channel is deleted after first failure",
			afterFirstFailure:  "delete_channel",
			wantAttempts:       1,
			wantHTTPStatus:     http.StatusBadRequest,
			wantResponseSubstr: "channel_not_found",
			wantConsumed:       false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var authHeaders []string
			var chID int

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				attempt := len(authHeaders) + 1
				authHeaders = append(authHeaders, r.Header.Get("Authorization"))
				channelID := chID
				mu.Unlock()

				w.Header().Set("Content-Type", "application/json")
				if attempt == 1 {
					switch tc.afterFirstFailure {
					case "disable_key":
						var ch model.Channel
						if err := db.First(&ch, "id = ?", channelID).Error; err == nil {
							ch.ChannelInfo.MultiKeyStatusList[1] = common.ChannelStatusManuallyDisabled
							_ = db.Save(&ch).Error
						}
					case "delete_channel":
						_ = db.Delete(&model.Channel{}, "id = ?", channelID).Error
					}
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = io.WriteString(w, `{"error":{"message":"transient upstream failure","type":"server_error"}}`)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{"id":"upstream-remix-ok","status":"queued"}`)
			}))
			t.Cleanup(upstream.Close)

			otherCh := model.Channel{
				Type:    constant.ChannelTypeSora,
				Name:    "other-sora",
				Key:     "other-sora-key",
				BaseURL: &upstream.URL,
				Models:  "sora-2",
				Group:   "default",
				Status:  common.ChannelStatusEnabled,
			}
			originCh := model.Channel{
				Type:    constant.ChannelTypeSora,
				Name:    "origin-sora-multikey",
				Key:     "key-acct-a\nkey-acct-b",
				BaseURL: &upstream.URL,
				Models:  "sora-2",
				Group:   "default",
				Status:  common.ChannelStatusEnabled,
				ChannelInfo: model.ChannelInfo{
					IsMultiKey: true,
					MultiKeyStatusList: map[int]int{
						0: common.ChannelStatusEnabled,
						1: common.ChannelStatusEnabled,
					},
				},
			}
			require.NoError(t, db.Create(&otherCh).Error)
			require.NoError(t, db.Create(&originCh).Error)
			mu.Lock()
			chID = originCh.Id
			mu.Unlock()

			originTask := model.InitTask(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSora)), &relaycommon.RelayInfo{
				UserId:          1,
				OriginModelName: "sora-2",
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelId:   originCh.Id,
					ChannelType: constant.ChannelTypeSora,
					ApiKey:      "key-acct-b",
				},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_retry_origin_" + strconv.Itoa(originCh.Id)},
			})
			originTask.Status = model.TaskStatusSuccess
			originTask.PrivateData.UpstreamTaskID = "upstream-origin-1"
			require.Empty(t, originTask.PrivateData.Key)
			require.NoError(t, db.Create(originTask).Error)

			var beforeUser model.User
			require.NoError(t, db.First(&beforeUser, "id = ?", 1).Error)
			var beforeToken model.Token
			require.NoError(t, db.First(&beforeToken, "id = ?", 1).Error)
			var beforeConsumeLogs int64
			require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&beforeConsumeLogs).Error)

			router := gin.New()
			router.POST("/v1/videos/:video_id/remix", func(c *gin.Context) {
				c.Set("id", 1)
				c.Set("token_id", 1)
				c.Set("token_key", "synthetic-remix-token")
				c.Set("token_site_scope", model.WalletMarketDomestic)
				c.Set(common.RequestIdKey, common.GetUUID())
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "sora-2")
				require.Nil(t, middleware.SetupContextForSelectedChannel(c, &otherCh, "sora-2"))
				RelayTask(c)
			})

			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/videos/"+originTask.TaskID+"/remix", bytes.NewBufferString(`{"prompt":"make it brighter"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			require.Equal(t, tc.wantHTTPStatus, rec.Code, rec.Body.String())
			if tc.wantResponseSubstr != "" {
				require.Contains(t, rec.Body.String(), tc.wantResponseSubstr)
			}
			mu.Lock()
			gotHeaders := append([]string(nil), authHeaders...)
			mu.Unlock()
			require.Len(t, gotHeaders, tc.wantAttempts)
			for _, h := range gotHeaders {
				require.Equal(t, "Bearer key-acct-b", h, "retry must stay on original pinned key and never rotate to key-acct-a")
			}

			if tc.wantConsumed {
				var afterUser model.User
				require.NoError(t, db.First(&afterUser, "id = ?", 1).Error)
				var afterToken model.Token
				require.NoError(t, db.First(&afterToken, "id = ?", 1).Error)
				var afterConsumeLogs int64
				require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&afterConsumeLogs).Error)
				require.Equal(t, beforeConsumeLogs+1, afterConsumeLogs, "retry success should record exactly one consume log")
				require.Less(t, afterUser.Quota, beforeUser.Quota, "retry success should deduct user quota once")
				require.Equal(t, beforeUser.Quota-afterUser.Quota, beforeToken.RemainQuota-afterToken.RemainQuota)
			} else {
				// BillingSession.Refund runs asynchronously via gopool; wait for full restoration before cleanup.
				require.Eventually(t, func() bool {
					var afterUser model.User
					var afterToken model.Token
					if err := db.First(&afterUser, "id = ?", 1).Error; err != nil {
						return false
					}
					if err := db.First(&afterToken, "id = ?", 1).Error; err != nil {
						return false
					}
					return afterUser.Quota == beforeUser.Quota && afterToken.RemainQuota == beforeToken.RemainQuota
				}, 2*time.Second, 5*time.Millisecond, "fail-closed retry must refund both user and token quota")
				var afterConsumeLogs int64
				require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&afterConsumeLogs).Error)
				require.Equal(t, beforeConsumeLogs, afterConsumeLogs, "fail-closed retry must not record consume log")
			}
		})
	}
}
