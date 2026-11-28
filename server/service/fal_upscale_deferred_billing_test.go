package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestFalUpscaleDeliveryBeforeInvoiceThenLeasedSettlementOnce(t *testing.T) {
	for _, spec := range ratio_setting.FalUpscaleModels() {
		for _, nano := range []int64{0, 500_000} {
			t.Run(fmt.Sprintf("%s/%d", spec.ID, nano), func(t *testing.T) {
				t.Setenv("VIDEO_POLL_SCHEDULER_ENABLED", "false")
				require.False(t, VideoPollingEnabled())
				task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
				setupPollSchedulerTest(t)
				require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}, &model.VideoDelivery{}))
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", task.ChannelId).Updates(map[string]any{"type": constant.ChannelTypeFal, "key": "rotated-channel-key"}).Error)
				task.Platform, task.Action = constant.TaskPlatformFalUpscale, "upscale_"+spec.MediaType
				task.Properties.OriginModelName = spec.ID
				task.PrivateData.UpstreamTaskID, task.PrivateData.Key = "original-upscale", "pinned-inference-key"
				task.PrivateData.OriginalReservedQuota = int64(task.Quota)
				task.PrivateData.BillingContext = &model.TaskBillingContext{BillingCurrency: "CNY", OriginModelName: spec.ID, VideoSecondBilling: map[string]any{"billing_mode": "fal_invoice", "usd_cny": 7.0, "markup": 2.0}}
				require.NoError(t, task.Update())
				beforeWallet, beforeToken, beforeLogs := atomicWalletQuota(t, task, model.WalletMarketEnterprise), getTokenRemainQuota(t, task.PrivateData.TokenId), countLogs(t)
				stale := *task
				task.Status, task.Progress, task.FinishTime = model.TaskStatusSuccess, "100%", time.Now().Unix()
				task.PrivateData.ResultURL = "https://v3.fal.media/completed-result"
				task.Data = []byte(`{"status":"COMPLETED"}`)
				result := &rc.TaskInfo{TaskID: "original-upscale", Status: model.TaskStatusSuccess, Url: task.PrivateData.ResultURL}
				won, err := FinalizePolledTaskBilling(context.Background(), nil, task, model.TaskStatusInProgress, result)
				require.NoError(t, err)
				require.True(t, won)
				delivered := readTask(t, task.ID)
				require.True(t, delivered.FalUpscaleInvoicePending())
				require.Equal(t, "completed", FalUpscaleReceipt(context.Background(), delivered)["generation_status"])
				require.Equal(t, "pending", FalUpscaleReceipt(context.Background(), delivered)["billing_status"])
				require.Empty(t, FalUpscaleReceipt(context.Background(), delivered)["result_url"])
				require.Equal(t, model.TaskUsagePending, model.TaskUsageDisplayOf(delivered).State)
				require.Equal(t, 3000, delivered.Quota)
				require.Equal(t, beforeWallet, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
				require.Equal(t, beforeToken, getTokenRemainQuota(t, task.PrivateData.TokenId))
				require.Equal(t, beforeLogs, countLogs(t))
				stale.Status, stale.PrivateData.ResultURL = model.TaskStatusSuccess, task.PrivateData.ResultURL
				won, err = FinalizePolledTaskBilling(context.Background(), nil, &stale, model.TaskStatusInProgress, result)
				require.NoError(t, err)
				require.False(t, won)

				InitHttpClient()
				client := GetHttpClient()
				oldTransport := client.Transport
				t.Cleanup(func() { client.Transport = oldTransport })
				t.Setenv("FAL_BILLING_KEY_DIR", t.TempDir())
				env := fmt.Sprintf("FAL_BILLING_KEY_%d", task.ChannelId)
				t.Setenv(env, "")
				allowed, calls := false, 0
				client.Transport = falInvoiceFixtureTransport(func(req *http.Request) (*http.Response, error) {
					calls++
					require.Equal(t, http.MethodGet, req.Method)
					require.Equal(t, "api.fal.ai", req.URL.Host)
					require.Equal(t, "/v1/models/billing-events", req.URL.Path)
					require.Equal(t, "original-upscale", req.URL.Query().Get("request_id"))
					key := "pinned-inference-key"
					if allowed && spec.MediaType == "video" {
						key = "dedicated-billing-key"
					}
					require.Equal(t, "Key "+key, req.Header.Get("Authorization"))
					code, payload := http.StatusForbidden, "{}"
					if allowed {
						code, payload = 200, fmt.Sprintf(`{"billing_events":[{"request_id":"original-upscale","cost_estimate_nano_usd":%d}],"has_more":false}`, nano)
					}
					return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}, nil
				})
				// Reload and claim persisted scheduling, as a new process would.
				poll := func() model.VideoPoll {
					require.NoError(t, model.DB.Model(&model.VideoPoll{}).Where("task_id = ?", task.ID).Update("next_poll_at", 0).Error)
					require.NoError(t, model.DB.Model(&model.VideoPollChannel{}).Where("channel_id = ?", task.ChannelId).Update("next_start_at", 0).Error)
					channels, err := model.DueImagePollChannels(context.Background(), time.Now().UnixMilli(), nil, 8, 4)
					require.NoError(t, err)
					require.Contains(t, channels, task.ChannelId)
					job, err := model.ClaimVideoPoll(context.Background(), task.ChannelId, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond, true)
					require.NoError(t, err)
					require.NotNil(t, job)
					executeVideoPoll(context.Background(), videoPollConfig{Interval: time.Second, Timeout: time.Second, ImagesOnly: true}, *job)
					var saved model.VideoPoll
					require.NoError(t, model.DB.First(&saved, "task_id = ?", task.ID).Error)
					return saved
				}
				pending := poll()
				require.True(t, pending.Active)
				require.Equal(t, "query_error", pending.LastErrorCode)
				require.True(t, readTask(t, task.ID).FalUpscaleInvoicePending())
				require.Equal(t, beforeWallet, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
				allowed = true
				if spec.MediaType == "video" {
					t.Setenv(env, "dedicated-billing-key")
				}
				require.False(t, poll().Active)
				settled := readTask(t, task.ID)
				actual := common.QuotaFromFloat(float64(nano) / 1e9 * 7 * 2 * common.QuotaPerUnit)
				require.Equal(t, actual, settled.Quota)
				require.Equal(t, model.TaskBillingSettled, settled.PrivateData.BillingState)
				require.Equal(t, "completed", FalUpscaleReceipt(context.Background(), settled)["generation_status"])
				require.Equal(t, delivered.PrivateData.ResultURL, settled.PrivateData.ResultURL)
				require.Equal(t, beforeWallet+3000-actual, atomicWalletQuota(t, settled, model.WalletMarketEnterprise))
				require.Equal(t, beforeToken+3000-actual, getTokenRemainQuota(t, task.PrivateData.TokenId))
				logs := countLogs(t)
				require.NoError(t, reconcileFalUpscaleInvoice(context.Background(), settled))
				require.Equal(t, 2, calls)
				// A worker started from a stale pre-settlement SUCCESS loses the billing CAS.
				require.NoError(t, reconcileFalUpscaleInvoice(context.Background(), delivered))
				require.Equal(t, logs, countLogs(t))
				require.Equal(t, actual, readTask(t, task.ID).Quota)
				require.Equal(t, beforeWallet+3000-actual, atomicWalletQuota(t, settled, model.WalletMarketEnterprise))
			})
		}
	}
}

func TestFalUpscaleMissingPricingSnapshotNeverSettlesAtReservation(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
	setupPollSchedulerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}, &model.VideoDelivery{}))
	task.Platform = constant.TaskPlatformFalUpscale
	task.PrivateData.UpstreamTaskID = "original-upscale"
	task.PrivateData.BillingContext = nil
	require.NoError(t, task.Update())
	task.Status = model.TaskStatusSuccess
	task.PrivateData.ResultURL = "https://v3.fal.media/original.png"
	wallet := atomicWalletQuota(t, task, model.WalletMarketEnterprise)
	won, err := FinalizePolledTaskBilling(context.Background(), nil, task, model.TaskStatusInProgress, &rc.TaskInfo{TaskID: "original-upscale", Status: model.TaskStatusSuccess})
	require.NoError(t, err)
	require.True(t, won)
	require.True(t, readTask(t, task.ID).FalUpscaleInvoicePending())
	require.ErrorContains(t, reconcileFalUpscaleInvoice(context.Background(), task), "snapshot is missing")
	require.Equal(t, wallet, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
	require.Equal(t, 3000, readTask(t, task.ID).Quota)
}
