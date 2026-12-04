package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVideoDepthSmallDeferredDispatchFailureRefundAndPriceGuard(t *testing.T) {
	spec, ok := ratio_setting.VideoDepthForModel(ratio_setting.VideoDepthSmallBeefTV)
	require.True(t, ok)

	// 1. Price helper guards reject official fal hosts, non-fal channels, and non-CNY groups.
	t.Run("price helper guards", func(t *testing.T) {
		makeInfo := func(chType int, baseURL, market, group string) *relaycommon.RelayInfo {
			info := &relaycommon.RelayInfo{
				OriginModelName: spec.ID,
				WalletMarket:    market,
				UsingGroup:      group,
			}
			info.ChannelMeta = &relaycommon.ChannelMeta{
				ChannelType:    chType,
				ChannelBaseUrl: baseURL,
			}
			return info
		}
		for _, tc := range []struct {
			name   string
			info   *relaycommon.RelayInfo
			wantOK bool
		}{
			{
				name:   "valid self-hosted enterprise channel",
				info:   makeInfo(constant.ChannelTypeFal, "https://h3.internal.example", model.WalletMarketEnterprise, ratio_setting.EnterpriseBillingGroup),
				wantOK: true,
			},
			{
				name:   "rejects official fal.run",
				info:   makeInfo(constant.ChannelTypeFal, "https://queue.fal.run", model.WalletMarketEnterprise, ratio_setting.EnterpriseBillingGroup),
				wantOK: false,
			},
			{
				name:   "rejects non-CNY billing group",
				info:   makeInfo(constant.ChannelTypeFal, "https://h3.internal.example", model.WalletMarketDomestic, "global"),
				wantOK: false,
			},
			{
				name:   "rejects non-fal channel type",
				info:   makeInfo(constant.ChannelTypeOpenAI, "https://h3.internal.example", model.WalletMarketEnterprise, ratio_setting.EnterpriseBillingGroup),
				wantOK: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				pd, err := helper.ModelPriceHelperPerCall(c, tc.info)
				if tc.wantOK {
					require.NoError(t, err)
					require.True(t, pd.UsePrice)
				} else {
					require.Error(t, err)
				}
			})
		}
	})

	// 2. Deferred dispatch sends frozen payload to /depth-anything/video-depth-anything-small
	//    and refunds the full enterprise wallet reservation on definitive upstream rejection.
	for _, reject := range []bool{false, true} {
		name := "deferred/accepted"
		if reject {
			name = "deferred/rejected_refunds_full_reservation"
		}
		t.Run(name, func(t *testing.T) {
			db := setupVideoBatchDispatchDB(t)
			require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.VideoPoll{}))
			const initialWallet = 50000
			const reserveQuota = 20000 // ¥0.04 (2.0s × ¥0.02/s)
			require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: initialWallet}).Error)
			require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 2).Updates(map[string]any{
				"site_scope":   model.WalletMarketEnterprise,
				"remain_quota": initialWallet,
			}).Error)
			payload := `{"model":"` + spec.ID + `","video_url":"https://media.example/in.mp4","duration_seconds":2}`

			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				require.Equal(t, "/"+spec.Endpoint, r.URL.Path)
				require.Equal(t, "Key h3-secret", r.Header.Get("Authorization"))
				raw, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.JSONEq(t, payload, string(raw))
				w.Header().Set("Content-Type", "application/json")
				if reject {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":"invalid video stream"}`)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{"request_id":"vd_deferred_ok","status":"IN_QUEUE"}`)
			}))
			defer server.Close()

			require.NoError(t, db.Create(&model.Channel{
				Id:      533,
				Type:    constant.ChannelTypeFal,
				Name:    "h3-depth-fixture",
				Key:     "h3-secret",
				BaseURL: &server.URL,
				Status:  1,
				Models:  spec.ID,
				Group:   ratio_setting.EnterpriseBillingGroup,
			}).Error)

			submission := &model.VideoSubmission{
				ID:           "depth-deferred-op",
				RequestHash:  "depth-hash",
				UserID:       1,
				TokenID:      2,
				Market:       model.WalletMarketEnterprise,
				PublicTaskID: "task-depth-deferred",
			}
			won, err := model.ClaimVideoSubmission(context.Background(), submission)
			require.NoError(t, err)
			require.True(t, won)
			require.NoError(t, model.AdmitVideoBatchSubmission(context.Background(), submission, 533, 1, 0, 0))

			falPlatform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeFal))
			task := &model.Task{
				TaskID:     submission.PublicTaskID,
				UserId:     1,
				ChannelId:  533,
				Platform:   falPlatform,
				Action:     "depth_capture",
				Quota:      reserveQuota,
				SubmitTime: time.Now().Unix(),
				Properties: model.Properties{
					OriginModelName:   spec.ID,
					UpstreamModelName: spec.ID,
				},
				PrivateData: model.TaskPrivateData{
					TokenId:      2,
					WalletMarket: model.WalletMarketEnterprise,
					BillingContext: &model.TaskBillingContext{
						PricebookID:     "selfhosted_video_depth_cny",
						BillingCurrency: "CNY",
						ModelPrice:      1,
						GroupRatio:      1,
						PerCallBilling:  true,
						OriginModelName: spec.ID,
						OtherRatios:     map[string]float64{"billable_units": 0.04},
						VideoSecondBilling: map[string]any{
							"billing_mode":     service.SelfHostedUpscaleBillingMode,
							"media_type":       "video",
							"output_seconds":   2.0,
							"per_second_cny":   0.02,
							"output_price_cny": 0.04,
							"currency":         "CNY",
						},
					},
				},
			}
			plan := &model.VideoSubmitPlan{
				SubmissionID:      submission.ID,
				UserID:            1,
				TokenID:           2,
				Market:            model.WalletMarketEnterprise,
				ChannelID:         533,
				Platform:          string(falPlatform),
				RoutingGroup:      ratio_setting.EnterpriseBillingGroup,
				ModelName:         spec.ID,
				UpstreamModelName: spec.ID,
				ContentType:       "application/json",
				RequestMethod:     "POST",
				RequestPath:       "/v1/videos",
				Payload:           []byte(payload),
			}
			require.NoError(t, model.ReserveVideoTaskWithPlan(context.Background(), submission.ID, task, "wallet_only", "", plan))

			for i := 0; i < 2; i++ {
				DispatchReservedVideoSubmit(context.Background(), task.ID)
			}
			require.EqualValues(t, 1, calls.Load())

			var after model.Task
			require.NoError(t, db.First(&after, task.ID).Error)
			wallet, err := model.GetUserWalletForMarket(1, model.WalletMarketEnterprise)
			require.NoError(t, err)
			if reject {
				require.Equal(t, model.TaskStatus(model.TaskStatusFailure), after.Status)
				require.Equal(t, 0, after.Quota)
				require.Equal(t, initialWallet, wallet.Quota)
			} else {
				require.Equal(t, "vd_deferred_ok", after.PrivateData.UpstreamTaskID)
				require.NotEqual(t, model.TaskStatus(model.TaskStatusFailure), after.Status)
				require.Equal(t, reserveQuota, after.Quota)
				require.Equal(t, initialWallet-reserveQuota, wallet.Quota)
			}
		})
	}
}
