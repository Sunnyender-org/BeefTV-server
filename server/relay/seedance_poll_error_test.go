package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestWhatsTokenPollErrorPreservesUnknownTaskAndRefundsRejectionOnce(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		failed     bool
	}{
		{"text_rejected", `{"error":{"code":"InputTextSensitiveContentDetected","message":"text rejected by provider"}}`, true},
		{"content_risk_50412", `{"error":{"code":"50412","message":"The request failed because the input image may contain sensitive information."}}`, true},
		{"media_download_failed_plain", `[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error:  Message=tos: read body err:context deadline exceeded, RequestID=39be7de0337aa63169dc78cc-ac14203b-1ustK7-GO-cb-tos-front-7, EC=`, true},
		{"unsupported_media_plain", `[Unsupported media format.] get image info: tos: request error:  Message=Input image file may be corrupted, RequestID=75fa9ae0337aa63169dcbb14-ac141937-1ustsA-GO-orn-tos-front-3, EC=0022-00000005`, true},
		{"media_timeout_redacts_url", `素材处理超时(180s): https://images.beefapi.com/o/AQZlQz3CNg_bgKA7XsQPzAjKAAAAAGrTjXAB.k1.9H6hBf4NP4IJvDwIUGpRJMbI9s70hjyac1hx-WFtsnA/video.mp4`, true},
		{"media_timeout_fullwidth_glued", `素材处理超时(180s)：https://images.beefapi.com/o/AQZlQz3CNg_bgKA7XsQPzAjKAAAAAGrTjXAB.k1.9H6hBf4NP4IJvDwIUGpRJMbI9s70hjyac1hx-WFtsnA/video.mp4`, true},
		{"media_timeout_escaped_json", `{"error":{"code":"400","message":"素材处理超时(180s): https:\\/\\/images.beefapi.com\\/o\\/AQZlQz3CNg_bgKA7XsQPzAjKAAAAAGrTjXAB.k1.9H6hBf4NP4IJvDwIUGpRJMbI9s70hjyac1hx-WFtsnA\\/video.mp4"}}`, true},
		{"balance_unavailable", `余额不足`, false},
		{"group_permission_error", `{"error":{"type":"permission_error","message":"Seedance requires an OpenAI or composite group"}}`, false},
		{"invalid_create_path_error", `{"error":{"type":"invalid_request_error","code":"","message":"Invalid URL (POST /api/v3/contents/generations/tasks)"}}`, false},
		{"documented_invalid_key", `{"error":{"type":"invalid_request_error","code":"invalid_api_key","message":"Invalid API Key"}}`, false},
		{"quota_error_quoting_rejection", `{"error":{"type":"insufficient_quota","code":"insufficient_quota","message":"The request failed because the input image may contain sensitive information."}}`, false},
		{"rate_limited", `{"error":{"code":"TooManyRequests","message":"retry later"}}`, false},
		{"rate_limited_quoting_rejection", `{"error":{"code":"TooManyRequests","message":"retry later; upstream said [Unsupported media format.]"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupVideoBatchDispatchDB(t)
			require.NoError(t, db.AutoMigrate(&model.UserWallet{}))
			// Enforce PostgreSQL json column semantics inside the write transaction so
			// any non-JSON task.Data aborts the status/refund commit.
			for _, op := range []string{"INSERT", "UPDATE"} {
				require.NoError(t, db.Exec(`CREATE TRIGGER tasks_data_json_`+op+` BEFORE `+op+` ON tasks
WHEN NEW.data IS NOT NULL AND length(trim(NEW.data)) > 0 AND json_valid(NEW.data) = 0
BEGIN
	SELECT RAISE(ABORT, 'invalid input syntax for type json');
END;`).Error)
			}
			oldCache := common.MemoryCacheEnabled
			oldAdaptor := service.GetTaskAdaptorFunc
			common.MemoryCacheEnabled = false
			service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor { return GetTaskAdaptor(platform) }
			t.Cleanup(func() {
				common.MemoryCacheEnabled = oldCache
				service.GetTaskAdaptorFunc = oldAdaptor
				service.ResetProxyClientCache()
			})
			var gets, creates atomic.Int32
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					creates.Add(1)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				gets.Add(1)
				require.Equal(t, "/api/v3/contents/generations/tasks/cgt-existing", r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer proxy.Close()
			settings, err := common.Marshal(map[string]string{"proxy": proxy.URL})
			require.NoError(t, err)
			s, base := string(settings), "http://www.whatstoken.ai"
			ch := &model.Channel{Id: 703, Type: 54, Name: "test-whats-token", Status: 1, Key: "synthetic-key", BaseURL: &base, Setting: &s}
			require.NoError(t, db.Create(ch).Error)
			require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 2).Updates(map[string]any{"site_scope": model.WalletMarketEnterprise, "remain_quota": 7000, "used_quota": 3000}).Error)
			wallet := &model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 7000}
			require.NoError(t, db.Create(wallet).Error)
			require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketGlobal, Quota: 9000}).Error)
			task := &model.Task{TaskID: "task-original", Platform: "54", UserId: 1, ChannelId: ch.Id, Quota: 3000,
				Status: model.TaskStatusInProgress, Progress: "50%", Properties: model.Properties{OriginModelName: "seedance-2.0-mini"},
				PrivateData: model.TaskPrivateData{UpstreamTaskID: "cgt-existing", Key: "synthetic-key", TokenId: 2,
					WalletMarket: model.WalletMarketEnterprise, BillingSource: service.BillingSourceWallet, WalletPreConsumed: 3000}}
			require.NoError(t, db.Create(task).Error)
			// Replay a publisher's old snapshot to exercise the real billing CAS.
			stale := *task
			for _, snapshot := range []*model.Task{task, &stale} {
				require.NoError(t, service.UpdateVideoTasks(context.Background(), task.Platform,
					map[int][]string{ch.Id: {"cgt-existing"}}, map[string]*model.Task{"cgt-existing": snapshot}))
			}
			var persisted model.Task
			require.NoError(t, db.First(&persisted, task.ID).Error)
			// Re-poll the persisted row (now failed & refunded for terminal cases) to
			// verify a settled failure never credits the wallet or writes a second log.
			require.NoError(t, service.UpdateVideoTasks(context.Background(), persisted.Platform,
				map[int][]string{ch.Id: {"cgt-existing"}}, map[string]*model.Task{"cgt-existing": &persisted}))
			require.NoError(t, db.First(&persisted, task.ID).Error)
			require.Equal(t, task.TaskID, persisted.TaskID)
			require.Equal(t, "cgt-existing", persisted.PrivateData.UpstreamTaskID)
			require.NoError(t, db.First(wallet, wallet.Id).Error)
			var refunds int64
			require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&refunds).Error)
			if tc.failed {
				require.EqualValues(t, model.TaskStatusFailure, persisted.Status)
				require.Equal(t, model.TaskBillingRefunded, persisted.PrivateData.BillingState)
				require.Zero(t, persisted.Quota)
				require.Equal(t, 10000, wallet.Quota)
				require.EqualValues(t, 1, refunds)
				var dataObj map[string]any
				require.NoError(t, common.Unmarshal(persisted.Data, &dataObj), "persisted task.Data must be valid JSON for PostgreSQL json columns")
				_, err := common.Marshal(persisted)
				require.NoError(t, err)
				converter, ok := GetTaskAdaptor(task.Platform).(channel.OpenAIVideoConverter)
				require.True(t, ok)
				videoBytes, err := converter.ConvertToOpenAIVideo(&persisted)
				require.NoError(t, err)
				var videoObj map[string]any
				require.NoError(t, common.Unmarshal(videoBytes, &videoObj))
				require.Equal(t, "failed", videoObj["status"])
				errObj, _ := videoObj["error"].(map[string]any)
				require.NotEmpty(t, errObj["message"])
				require.NotEmpty(t, errObj["code"])
				require.NotContains(t, persisted.FailReason, "images.beefapi.com")
				require.NotContains(t, persisted.FailReason, "://")
				require.NotContains(t, persisted.FailReason, "/o/")
				require.NotContains(t, string(persisted.Data), "images.beefapi.com")
				require.NotContains(t, string(persisted.Data), "/o/")
				require.NotContains(t, string(videoBytes), "images.beefapi.com")
				require.NotContains(t, string(videoBytes), "/o/")
			} else {
				require.EqualValues(t, model.TaskStatusInProgress, persisted.Status)
				require.Equal(t, "50%", persisted.Progress)
				require.Empty(t, persisted.PrivateData.BillingState)
				require.Equal(t, 3000, persisted.Quota)
				require.Equal(t, 7000, wallet.Quota)
				require.Zero(t, refunds)
			}
			domestic, err := model.GetUserQuotaForMarket(1, model.WalletMarketDomestic, true)
			require.NoError(t, err)
			require.Equal(t, 5000, domestic)
			global, err := model.GetUserQuotaForMarket(1, model.WalletMarketGlobal, true)
			require.NoError(t, err)
			require.Equal(t, 9000, global)
			require.EqualValues(t, 3, gets.Load())
			require.Zero(t, creates.Load(), "polling must never create a replacement generation")
		})
	}
}
