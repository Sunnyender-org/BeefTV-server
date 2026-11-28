package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func seedUpscaleDeliveryTask(t *testing.T, media string) *model.Task {
	t.Helper()
	task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
	setupPollSchedulerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}, &model.VideoDelivery{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	task.Platform, task.Action = constant.TaskPlatformFalUpscale, "upscale_"+media
	task.Properties.OriginModelName = ratio_setting.TopazStandard
	if media == "video" {
		task.Properties.OriginModelName = ratio_setting.TopazProteus
	}
	task.PrivateData.UpstreamTaskID = "original-upscale"
	task.PrivateData.BillingContext = &model.TaskBillingContext{BillingCurrency: "CNY", OriginModelName: task.Properties.OriginModelName, VideoSecondBilling: map[string]any{"billing_mode": "fal_invoice", "usd_cny": 7.0, "markup": 2.0}}
	require.NoError(t, task.Update())
	return task
}

func TestFalUpscaleSuccessQueuesDeliveryBeforeInvoice(t *testing.T) {
	for _, media := range []string{"image", "video"} {
		t.Run(media, func(t *testing.T) {
			t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
			task := seedUpscaleDeliveryTask(t, media)
			before := task.Status
			task.Status, task.FinishTime = model.TaskStatusSuccess, time.Now().Unix()
			task.PrivateData.ResultURL = "https://v3.fal.media/result"
			wallet := atomicWalletQuota(t, task, model.WalletMarketEnterprise)
			won, err := FinalizePolledTaskBilling(context.Background(), nil, task, before, &rc.TaskInfo{TaskID: task.GetUpstreamTaskID(), Status: model.TaskStatusSuccess, Url: task.PrivateData.ResultURL})
			require.NoError(t, err)
			require.True(t, won)
			require.True(t, readTask(t, task.ID).FalUpscaleInvoicePending())
			require.Equal(t, wallet, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
			var count int64
			if media == "image" {
				require.NoError(t, model.DB.Model(&model.ImageTransfer{}).Where("task_id = ? AND request_id = ?", task.ID, "fal-upscale:"+task.TaskID).Count(&count).Error)
			} else {
				require.NoError(t, model.DB.Model(&model.VideoDelivery{}).Where("task_id = ?", task.ID).Count(&count).Error)
			}
			require.EqualValues(t, 1, count, "successful generation must durably enqueue storage before its invoice arrives")
		})
	}
}

func TestFalUpscaleImageCloudDeliveryAndReadOnlyProjection(t *testing.T) {
	for _, invoiceFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(invoiceFirst), func(t *testing.T) {
			task := seedUpscaleDeliveryTask(t, "image")
			f := newGeneratedDeliveryFixture(t)
			from := task.Status
			task.Status, task.FinishTime = model.TaskStatusSuccess, time.Now().Unix()
			task.PrivateData.ResultURL = "https://provider.example.invalid/upscale.png"
			amount := int64(500_000)
			result := &rc.TaskInfo{TaskID: task.GetUpstreamTaskID(), Status: model.TaskStatusSuccess}
			if invoiceFirst {
				result.SupplierInvoiceNanoUSD = &amount
			}
			won, err := FinalizePolledTaskBilling(context.Background(), nil, task, from, result)
			require.NoError(t, err)
			require.True(t, won)
			var row model.ImageTransfer
			require.NoError(t, model.DB.First(&row, "request_id = ?", "fal-upscale:"+task.TaskID).Error)
			wallet := atomicWalletQuota(t, task, model.WalletMarketEnterprise)
			require.NoError(t, model.DB.AutoMigrate(&model.VideoSubmission{}))
			caller := MediaTaskCaller{UserID: task.UserId, TokenID: task.PrivateData.TokenId, Market: model.WalletMarketEnterprise}
			ref := fmt.Sprintf("generic-upscale-%v", invoiceFirst)
			claim := &model.VideoSubmission{ID: VideoSubmissionIdentity(caller, ref), PublicTaskID: task.TaskID, TaskID: task.ID, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market, State: "accepted", RequestedCount: 1, ReservedQuota: task.Quota}
			require.NoError(t, model.DB.Create(claim).Error)
			t.Cleanup(func() { model.DB.Delete(claim) })
			receipt := FalUpscaleReceipt(context.Background(), task)
			require.Equal(t, "in_progress", receipt["status"])
			require.Equal(t, "completed", receipt["generation_status"])
			require.Empty(t, receipt["result_url"])
			owned, err := model.ClaimImageTransfer(model.DB, time.Now().Unix(), row.ID)
			require.NoError(t, err)
			require.NotNil(t, owned)
			f.lostReceipt.Store(true)
			_, err = executeImageTransfer(context.Background(), owned)
			require.NoError(t, err)
			require.NoError(t, model.DB.First(&row, "id = ?", row.ID).Error)
			require.Equal(t, "ready", row.State)
			require.Equal(t, wallet, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
			var lease model.COSObjectLease
			require.NoError(t, model.DB.First(&lease, "object_key = ?", row.ObjectKey).Error)
			for i := 0; i < 3; i++ {
				// Closing new admission does not block the original metadata-only
				// GET, including a delivered result whose invoice is still pending.
				t.Setenv("MANAGED_UPSCALE_TASKS_ENABLED", "false")
				projection, err := ResolveManagedTask(context.Background(), caller, ref, "upscale")
				require.NoError(t, err)
				require.Equal(t, "completed", projection.Status)
				require.Len(t, projection.Outputs, 1)
				require.Equal(t, "image", projection.Outputs[0].Kind)
				require.Equal(t, task.PrivateData.BillingState, projection.BillingState)
				if !invoiceFirst {
					require.Equal(t, "pending", projection.UsageState)
				}
				receipt = FalUpscaleReceipt(context.Background(), task)
				require.Equal(t, "completed", receipt["status"])
				require.Equal(t, "ready", receipt["delivery_status"])
				require.Contains(t, receipt["result_url"], "https://owned-12345678.cos.ap-guangzhou.myqcloud.com/")
				require.NotContains(t, receipt["result_url"], "/v1/media-upscale/")
				if !invoiceFirst {
					require.Equal(t, "pending", receipt["billing_status"])
				}
			}
			var after model.COSObjectLease
			require.NoError(t, model.DB.First(&after, "object_key = ?", row.ObjectKey).Error)
			require.Equal(t, lease, after, "GET must not extend object retention")
			require.EqualValues(t, 1, f.transfers.Load())
			require.Zero(t, f.api.mediaGets.Load())
			require.Zero(t, f.api.mediaPuts.Load())
			result.SupplierInvoiceNanoUSD = &amount
			_, err = FinalizePolledTaskBilling(context.Background(), nil, task, model.TaskStatusSuccess, result)
			require.NoError(t, err)
			require.Equal(t, "completed", FalUpscaleReceipt(context.Background(), task)["status"])
			require.NoError(t, RecoverFalUpscaleDelivery(context.Background(), task))
			var same model.ImageTransfer
			require.NoError(t, model.DB.First(&same, "id = ?", row.ID).Error)
			require.Equal(t, row, same, "explicit recovery must retain existing ready identity and expiry")
		})
	}
}

func TestFalUpscaleImageExpiredSourceRefreshesOriginalTaskWithoutChangingIdentity(t *testing.T) {
	task := seedUpscaleDeliveryTask(t, "image")
	f := newGeneratedDeliveryFixture(t)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", task.ChannelId).Updates(map[string]any{"type": constant.ChannelTypeFal, "key": "pinned-key"}).Error)
	task.Status, task.FinishTime = model.TaskStatusSuccess, time.Now().Unix()
	task.PrivateData.ResultURL = "https://provider.example.invalid/expired.png"
	require.NoError(t, task.Update())
	require.NoError(t, RecoverFalUpscaleDelivery(context.Background(), task))
	var before model.ImageTransfer
	require.NoError(t, model.DB.First(&before, "request_id = ?", "fal-upscale:"+task.TaskID).Error)
	queried := 0
	old := GetTaskAdaptorFunc
	t.Cleanup(func() { GetTaskAdaptorFunc = old })
	GetTaskAdaptorFunc = func(p constant.TaskPlatform) TaskPollingAdaptor {
		require.Equal(t, constant.TaskPlatformFalUpscale, p)
		return &videoContentAdaptor{result: &rc.TaskInfo{TaskID: task.GetUpstreamTaskID(), Status: model.TaskStatusSuccess, Url: "https://provider.example.invalid/refreshed.png"}, fetch: func(_ context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
			queried++
			require.Equal(t, task.GetUpstreamTaskID(), body["task_id"])
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}}
	}
	owned, err := model.ClaimImageTransfer(model.DB, time.Now().Unix(), before.ID)
	require.NoError(t, err)
	require.NotNil(t, owned)
	f.failNextURLTransfer.Store(true)
	_, err = executeImageTransfer(context.Background(), owned)
	require.NoError(t, err)
	require.Equal(t, 1, queried)
	var after model.ImageTransfer
	require.NoError(t, model.DB.First(&after, "id = ?", before.ID).Error)
	require.Equal(t, before.SourceURL, after.SourceURL)
	require.Equal(t, before.ObjectKey, after.ObjectKey)
	require.Equal(t, before.ExpiresAt, after.ExpiresAt)
	require.Equal(t, "https://provider.example.invalid/refreshed.png", f.lastURLSource.Load())
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	require.True(t, readTask(t, task.ID).FalUpscaleInvoicePending())
}

func TestFalUpscaleImageDeletedOrExpiredCannotPublishOrRenew(t *testing.T) {
	task := seedUpscaleDeliveryTask(t, "image")
	f := newGeneratedDeliveryFixture(t)
	task.Status, task.FinishTime = model.TaskStatusSuccess, time.Now().Unix()
	task.PrivateData.ResultURL = "https://provider.example.invalid/deleted.png"
	require.NoError(t, task.Update())
	require.NoError(t, RecoverFalUpscaleDelivery(context.Background(), task))
	row, err := prepareFalUpscaleImageTransfer(task)
	require.NoError(t, err)
	owned, err := model.ClaimImageTransfer(model.DB, time.Now().Unix(), row.ID)
	require.NoError(t, err)
	task.Properties.Deleted = true
	require.NoError(t, task.Update())
	require.ErrorIs(t, model.CompleteImageTransfer(model.DB, owned, time.Now().Unix(), 42, "image/png", "digest"), model.ErrImageTransferUnavailable)
	_, err = executeImageTransfer(context.Background(), owned)
	require.Error(t, err)
	require.Zero(t, f.transfers.Load())
	require.ErrorIs(t, model.CompleteImageTransfer(model.DB, owned, time.Now().Unix(), 42, "image/png", "digest"), model.ErrImageTransferUnavailable)
	_, err = FalUpscaleResultURL(context.Background(), task)
	require.Error(t, err)
	require.Error(t, RecoverFalUpscaleDelivery(context.Background(), task))
	task.Properties.Deleted = false
	task.FinishTime = time.Now().Add(-ImageReceiptRetention - time.Hour).Unix()
	require.NoError(t, task.Update())
	require.Error(t, RecoverFalUpscaleDelivery(context.Background(), task))
	var stored model.ImageTransfer
	require.NoError(t, model.DB.First(&stored, "id = ?", row.ID).Error)
	require.Equal(t, row.ExpiresAt, stored.ExpiresAt)
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
}
