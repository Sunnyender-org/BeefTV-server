package relay

import (
	"context"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

// Exercise the real persisted send plan, funding journal, native adapter and
// query worker. Every server below is local and every credential is synthetic.
func TestManagedAudioDeferredDispatchAndRestartNeverCreatesTwice(t *testing.T) {
	for _, scenario := range []string{"tokenhub", "tokenhub-tokens", "seed-audio", "vod", "unknown", "rejected", "rejected-502"} {
		t.Run(scenario, func(t *testing.T) {
			db := setupVideoBatchDispatchDB(t)
			require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.VideoPoll{}, &model.VideoDelivery{}))
			t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
			t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
			t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
			require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 5000}).Error)
			require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 2).Update("site_scope", model.WalletMarketEnterprise).Error)
			var creates, polls atomic.Int32
			payload := `{"model":"minimax-music-v3.0","prompt":"piano","output_format":"url"}`
			upstream := "minimax-music-v3.0"
			key := "synthetic-audio-key"
			if scenario == "tokenhub-tokens" {
				upstream = "minimax-speech-2.8-hd"
				payload = `{"model":"minimax-speech-2.8-hd","text":"hello","voice_setting":{"voice_id":"speaker"},"output_format":"url"}`
			}
			if scenario == "seed-audio" {
				upstream = "custom-model-sa-1.0"
				payload = `{"model":"custom-model-sa-1.0","text_prompt":"hello","references":[{"speaker":"zh_female_cancan_uranus_bigtts"}],"audio_config":{"format":"mp3","speech_rate":1},"output_format":"url"}`
			}
			if scenario == "vod" {
				upstream = "vod/MiniMaxMusic/2.6"
				key = "vod|123|fixture-id|fixture-secret"
				payload = `{"SubAppId":123,"ModelName":"MiniMaxMusic","ModelVersion":"2.6","SceneType":"music","Prompt":"piano"}`
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				if r.Header.Get("X-TC-Action") == "DescribeTaskDetail" {
					polls.Add(1)
					require.Contains(t, string(body), "original-audio-provider")
					io.WriteString(w, `{"Response":{"AigcAudioTask":{"TaskId":"original-audio-provider","Status":"FINISH","Output":{"AudioInfos":[{"FileUrl":"https://media.example/original.mp3"}]}}}}`)
					return
				}
				creates.Add(1)
				require.JSONEq(t, payload, string(body))
				switch scenario {
				case "vod":
					require.Equal(t, "CreateAigcAudioTask", r.Header.Get("X-TC-Action"))
					io.WriteString(w, `{"Response":{"TaskId":"original-audio-provider"}}`)
				case "unknown":
					io.WriteString(w, `{"data":{"status":1}}`)
				case "tokenhub-tokens":
					io.WriteString(w, `{"data":{"status":2,"audio":"https://media.example/original.mp3"},"extra_info":{"usage_characters":10},"usage":{"total_tokens":99999}}`)
				case "seed-audio":
					require.Equal(t, "/v1/wand/tts/sync_tts", r.URL.Path)
					io.WriteString(w, `{"id":"th_sa","object":"tts.sa","status":"completed","output":{"data":"https://media.example/original.mp3","response_format":"mp3"},"usage":{"chars":5,"total_tokens":10}}`)
				case "rejected":
					io.WriteString(w, `{"base_resp":{"status_code":1000,"status_msg":"rejected"}}`)
				case "rejected-502":
					w.WriteHeader(http.StatusBadGateway)
					io.WriteString(w, `{"error":{"code":"502001","message":"synthesis failed: speech synthesize service return error: Synthesize error: Synthesize failed: tts failed: you don't have access to this voice_id","message_zh":"后端语音服务返回业务错误","type":"CodeUpstreamError","source":"upstream","upstream_status":"502"}}`)
				default:
					io.WriteString(w, `{"data":{"status":2,"audio":"https://media.example/original.mp3"},"usage":{"total_tokens":10}}`)
				}
			}))
			defer server.Close()
			require.NoError(t, db.Create(&model.Channel{Id: 445, Type: constant.ChannelTypeTencent, Name: "audio fixture", Key: key, BaseURL: &server.URL, Status: 1, Models: "opaque-audio", Group: "enterprise-source"}).Error)
			claim := &model.VideoSubmission{ID: "audio-attempt", RequestHash: "same-envelope", UserID: 1, TokenID: 2, Market: model.WalletMarketEnterprise, PublicTaskID: "task-original-audio"}
			owned, err := model.ClaimVideoSubmission(context.Background(), claim)
			require.NoError(t, err)
			require.True(t, owned)
			require.NoError(t, model.AdmitVideoBatchSubmission(context.Background(), claim, 445, 1, 0, 0))
			task := &model.Task{TaskID: claim.PublicTaskID, UserId: 1, ChannelId: 445, Platform: constant.TaskPlatformManagedAudio, Action: "audio_generate", Quota: 1000, SubmitTime: time.Now().Unix(), Properties: model.Properties{OriginModelName: "opaque-audio", UpstreamModelName: upstream}, PrivateData: model.TaskPrivateData{MediaProtocol: service.ManagedMediaProtocolV1, TokenId: 2, WalletMarket: model.WalletMarketEnterprise, BillingContext: &model.TaskBillingContext{PricebookID: "fixture", BillingCurrency: "CNY", ModelPrice: 1, GroupRatio: 1, PerCallBilling: true, OriginModelName: "opaque-audio"}}}
			if scenario == "tokenhub-tokens" || scenario == "seed-audio" {
				task.PrivateData.BillingContext.PerCallBilling = false
				task.PrivateData.BillingContext.ModelRatio = 2.5
				task.PrivateData.BillingContext.GroupRatio = 1.2
			}
			plan := &model.VideoSubmitPlan{SubmissionID: claim.ID, UserID: 1, TokenID: 2, Market: claim.Market, ChannelID: 445, Platform: string(constant.TaskPlatformManagedAudio), RoutingGroup: "enterprise-source", ModelName: "opaque-audio", UpstreamModelName: upstream, ContentType: "application/json", RequestMethod: "POST", RequestPath: "/v1/audio/speech", Payload: []byte(payload)}
			require.NoError(t, model.ReserveVideoTaskWithPlan(context.Background(), claim.ID, task, "wallet_only", "", plan))
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			file := filepath.Join(t.TempDir(), "audio-restart.db")
			require.NoError(t, db.Exec("VACUUM INTO ?", file).Error)
			reopened, err := gorm.Open(sqlite.Open(file), &gorm.Config{})
			require.NoError(t, err)
			model.DB, model.LOG_DB = reopened, reopened
			db = reopened
			connection, err := reopened.DB()
			require.NoError(t, err)
			t.Cleanup(func() { connection.Close() })
			for range 2 {
				DispatchReservedVideoSubmit(context.Background(), task.ID)
			}
			require.EqualValues(t, 1, creates.Load())
			var after model.Task
			require.NoError(t, db.First(&after, task.ID).Error)
			require.Equal(t, service.ManagedMediaProtocolV1, after.PrivateData.MediaProtocol)
			switch scenario {
			case "unknown":
				require.Equal(t, model.TaskStatusReconciling, after.Status)
				require.Empty(t, after.PrivateData.UpstreamTaskID)
			case "rejected", "rejected-502":
				require.Equal(t, model.TaskStatus(model.TaskStatusFailure), after.Status)
				require.Equal(t, model.TaskBillingRefunded, after.PrivateData.BillingState)
				if scenario == "rejected-502" {
					require.Equal(t, "所选音色不存在或不可用，本次未扣费，请切换其他预设音色或使用全能参考模式", after.FailReason)
					require.Contains(t, after.PrivateData.VideoSubmissionDiagnostic, "you don't have access to this voice_id")
					require.Equal(t, http.StatusBadGateway, after.PrivateData.VideoSubmissionHTTPStatus)
				}
			default:
				require.NotEmpty(t, after.GetUpstreamTaskID())
				saved := service.GetTaskAdaptorFunc
				service.GetTaskAdaptorFunc = func(p constant.TaskPlatform) service.TaskPollingAdaptor { return GetTaskAdaptor(p) }
				defer func() { service.GetTaskAdaptorFunc = saved }()
				for range 2 {
					require.NoError(t, service.UpdateVideoTasks(context.Background(), after.Platform, map[int][]string{445: {after.GetUpstreamTaskID()}}, map[string]*model.Task{after.GetUpstreamTaskID(): &after}))
				}
				require.NoError(t, db.First(&after, task.ID).Error)
				require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), after.Status)
				require.Equal(t, model.TaskBillingSettled, after.PrivateData.BillingState)
				var outbox model.VideoDelivery
				require.NoError(t, db.First(&outbox, "task_id = ?", task.ID).Error)
				require.Equal(t, "https://media.example/original.mp3", outbox.SourceURL)
				require.True(t, strings.HasPrefix(outbox.ObjectKey, "transient/video/v1/cos/"))
			}
			wallet, err := model.GetUserWalletForMarket(1, model.WalletMarketEnterprise)
			require.NoError(t, err)
			want := 4000
			if scenario == "rejected" || scenario == "rejected-502" {
				want = 5000
			}
			if scenario == "tokenhub-tokens" || scenario == "seed-audio" {
				want = 4970
				require.Equal(t, 30, after.Quota)
			}
			require.Equal(t, want, wallet.Quota)
			require.EqualValues(t, 1, creates.Load())
			if scenario == "tokenhub" || scenario == "seed-audio" || scenario == "rejected" || scenario == "rejected-502" {
				require.Zero(t, polls.Load())
			}
		})
	}
}

func TestSelfHostedManagedAudioNon200FailsFastAndRefunds(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusCode int
		body       string
	}{
		{name: "plain-text-502", statusCode: http.StatusBadGateway, body: "<html>502 Bad Gateway</html>"},
		{name: "gateway-504", statusCode: http.StatusGatewayTimeout, body: "upstream gateway timeout"},
		{name: "upstream-401", statusCode: http.StatusUnauthorized, body: `{"error":{"message":"invalid upstream key"}}`},
		{name: "upstream-403", statusCode: http.StatusForbidden, body: `{"error":{"message":"forbidden upstream"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupVideoBatchDispatchDB(t)
			require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.VideoPoll{}, &model.VideoDelivery{}))
			require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 5000}).Error)
			require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 2).Update("site_scope", model.WalletMarketEnterprise).Error)

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.statusCode)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			require.NoError(t, db.Create(&model.Channel{
				Id:      446,
				Type:    constant.ChannelTypeOpenAI,
				Name:    "qwen3-self-hosted",
				Key:     "synthetic-key",
				BaseURL: &server.URL,
				Status:  1,
				Models:  service.SelfHostedQwen3TTSModel,
				Group:   "enterprise-source",
			}).Error)

			claim := &model.VideoSubmission{
				ID:           "qwen-attempt-" + tc.name,
				RequestHash:  "qwen-hash-" + tc.name,
				UserID:       1,
				TokenID:      2,
				Market:       model.WalletMarketEnterprise,
				PublicTaskID: "task-qwen-" + tc.name,
			}
			owned, err := model.ClaimVideoSubmission(context.Background(), claim)
			require.NoError(t, err)
			require.True(t, owned)
			require.NoError(t, model.AdmitVideoBatchSubmission(context.Background(), claim, 446, 1, 0, 0))

			payload := `{"model":"qwen3-tts-beeftv","input":"你好","voice":"vivian","response_format":"mp3"}`
			task := &model.Task{
				TaskID:     claim.PublicTaskID,
				UserId:     1,
				ChannelId:  446,
				Platform:   constant.TaskPlatformManagedAudio,
				Action:     "audio_generate",
				Quota:      1000,
				SubmitTime: time.Now().Unix(),
				Properties: model.Properties{
					OriginModelName:   service.SelfHostedQwen3TTSModel,
					UpstreamModelName: service.SelfHostedQwen3TTSModel,
				},
				PrivateData: model.TaskPrivateData{
					MediaProtocol: service.ManagedMediaProtocolV1,
					TokenId:       2,
					WalletMarket:  model.WalletMarketEnterprise,
					BillingContext: &model.TaskBillingContext{
						PricebookID:     "fixture",
						BillingCurrency: "CNY",
						ModelRatio:      1,
						GroupRatio:      1,
						OriginModelName: service.SelfHostedQwen3TTSModel,
					},
				},
			}
			plan := &model.VideoSubmitPlan{
				SubmissionID:      claim.ID,
				UserID:            1,
				TokenID:           2,
				Market:            claim.Market,
				ChannelID:         446,
				Platform:          string(constant.TaskPlatformManagedAudio),
				RoutingGroup:      "enterprise-source",
				ModelName:         service.SelfHostedQwen3TTSModel,
				UpstreamModelName: service.SelfHostedQwen3TTSModel,
				ContentType:       "application/json",
				RequestMethod:     "POST",
				RequestPath:       "/v1/audio/speech",
				Payload:           []byte(payload),
			}
			require.NoError(t, model.ReserveVideoTaskWithPlan(context.Background(), claim.ID, task, "wallet_only", "", plan))

			DispatchReservedVideoSubmit(context.Background(), task.ID)

			var after model.Task
			require.NoError(t, db.First(&after, task.ID).Error)
			require.Equal(t, model.TaskStatus(model.TaskStatusFailure), after.Status)
			require.Equal(t, model.TaskBillingRefunded, after.PrivateData.BillingState)
			require.Contains(t, after.PrivateData.VideoSubmissionDiagnostic, tc.body)

			wallet, err := model.GetUserWalletForMarket(1, model.WalletMarketEnterprise)
			require.NoError(t, err)
			require.Equal(t, 5000, wallet.Quota)
		})
	}
}
