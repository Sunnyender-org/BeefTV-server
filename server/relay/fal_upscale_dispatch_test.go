package relay

import (
	"context"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise the real deferred sender after discarding the request-time adapter.
// Admission/permission/source checks precede this frozen plan and are tested
// separately; all credentials and upstream responses here are synthetic.
func TestFalUpscaleDeferredDispatchUsesFrozenBodyAndNeverResendsUnknown(t *testing.T) {
	for _, spec := range ratio_setting.FalUpscaleModels() {
		for _, ambiguous := range []bool{false, true} {
			name := spec.ID + "/accepted"
			if ambiguous {
				name = spec.ID + "/unknown"
			}
			t.Run(name, func(t *testing.T) {
				db := setupVideoBatchDispatchDB(t)
				require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.VideoPoll{}))
				require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 5000}).Error)
				require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 2).Update("site_scope", model.WalletMarketEnterprise).Error)
				payload := `{"model":"` + spec.ProviderModel + `","` + spec.MediaType + `_url":"https://media.example/original","upscale_factor":2}`
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					require.Equal(t, "/"+spec.Endpoint, r.URL.Path)
					require.Equal(t, "Key inference-fixture", r.Header.Get("Authorization"))
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					require.JSONEq(t, payload, string(body))
					w.WriteHeader(202)
					if ambiguous {
						io.WriteString(w, `{"status":"IN_QUEUE"}`)
					} else {
						io.WriteString(w, `{"request_id":"original-upstream","status":"IN_QUEUE"}`)
					}
				}))
				defer server.Close()
				require.NoError(t, db.Create(&model.Channel{Id: 445, Type: constant.ChannelTypeFal, Name: "fal fixture", Key: "inference-fixture", BaseURL: &server.URL, Status: 1, Models: spec.ID, Group: "enterprise-source"}).Error)
				submission := &model.VideoSubmission{ID: "upscale-op", RequestHash: "same-body", UserID: 1, TokenID: 2, Market: model.WalletMarketEnterprise, PublicTaskID: "task-upscale"}
				won, err := model.ClaimVideoSubmission(context.Background(), submission)
				require.NoError(t, err)
				require.True(t, won)
				require.NoError(t, model.AdmitVideoBatchSubmission(context.Background(), submission, 445, 1, 0, 0))
				task := &model.Task{TaskID: submission.PublicTaskID, UserId: 1, ChannelId: 445, Platform: constant.TaskPlatformFalUpscale, Action: "upscale_" + spec.MediaType, Quota: 1000, SubmitTime: time.Now().Unix(), Properties: model.Properties{OriginModelName: spec.ID, UpstreamModelName: spec.ID}, PrivateData: model.TaskPrivateData{TokenId: 2, WalletMarket: model.WalletMarketEnterprise, BillingContext: &model.TaskBillingContext{PricebookID: "fal_upscale_invoice", BillingCurrency: "CNY", ModelPrice: 1, GroupRatio: 1, PerCallBilling: true, OriginModelName: spec.ID, OtherRatios: map[string]float64{"billable_units": .002}, VideoSecondBilling: map[string]any{"billing_mode": "fal_invoice", "usd_cny": 7.0, "markup": 1.5}}}}
				plan := &model.VideoSubmitPlan{SubmissionID: submission.ID, UserID: 1, TokenID: 2, Market: model.WalletMarketEnterprise, ChannelID: 445, Platform: string(constant.TaskPlatformFalUpscale), RoutingGroup: "enterprise-source", ModelName: spec.ID, UpstreamModelName: spec.ID, ContentType: "application/json", RequestMethod: "POST", RequestPath: "/v1/media-upscale/tasks", Payload: []byte(payload)}
				require.NoError(t, model.ReserveVideoTaskWithPlan(context.Background(), submission.ID, task, "wallet_only", "", plan))
				for i := 0; i < 3; i++ {
					DispatchReservedVideoSubmit(context.Background(), task.ID)
				}
				require.EqualValues(t, 1, calls.Load())
				var after model.Task
				require.NoError(t, db.First(&after, task.ID).Error)
				if ambiguous {
					require.Equal(t, model.TaskStatusReconciling, after.Status)
					require.Empty(t, after.PrivateData.UpstreamTaskID)
				} else {
					require.Equal(t, "original-upstream", after.PrivateData.UpstreamTaskID)
					require.NotEqual(t, model.TaskStatusFailure, after.Status)
				}
				require.Equal(t, 1000, after.Quota)
				wallet, err := model.GetUserWalletForMarket(1, model.WalletMarketEnterprise)
				require.NoError(t, err)
				require.Equal(t, 4000, wallet.Quota)
				replay := &model.VideoSubmission{ID: submission.ID, RequestHash: "same-body"}
				won, err = model.ClaimVideoSubmission(context.Background(), replay)
				require.NoError(t, err)
				require.False(t, won)
				require.Equal(t, task.TaskID, replay.PublicTaskID)
				require.NotContains(t, string(after.Data), "inference-fixture")
				var stored model.VideoSubmitPlan
				require.NoError(t, db.First(&stored, task.ID).Error)
				require.Equal(t, strings.TrimSpace(payload), string(stored.Payload))
				require.Positive(t, stored.DispatchedAt)
				var domestic model.User
				require.NoError(t, db.First(&domestic, 1).Error)
				require.Equal(t, 5000, domestic.Quota)
			})
		}
	}
}
