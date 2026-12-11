package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestManagedImageDispatchFenceSurvivesTaskReloadAndDoesNotCreateLedger(t *testing.T) {
	db := setupSyncImageTestDB(t)
	caller := MediaTaskCaller{UserID: 7, TokenID: 8, Market: model.WalletMarketDomestic}
	row := model.ImageSubmission{ID: ImageSubmissionIdentity(caller, "stable-ref"), MediaProtocol: ManagedMediaProtocolV1, CreatedAt: time.Now().Unix(), RequestID: "original"}
	require.NoError(t, db.Create(&row).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	c.Set(MediaTaskRefContextKey, "stable-ref")
	c.Set("image_submission_id", row.ID)
	info := syncImageRelayInfo()
	info.TokenId = caller.TokenID
	info.WalletMarket = caller.Market
	info.RequestId = row.RequestID
	info.FinalPreConsumedQuota = 123
	require.NoError(t, PrepareManagedImageTask(c, info))
	require.NoError(t, MarkManagedImageDispatched(c))
	require.NoError(t, db.First(&row, "id = ?", row.ID).Error)
	require.NotEmpty(t, row.TaskID)
	var task model.Task
	require.NoError(t, db.First(&task, "task_id = ?", row.TaskID).Error)
	require.True(t, task.PrivateData.MediaDispatchStarted)
	require.Empty(t, task.PrivateData.Key)
	// Another process reloads exactly the same task; the persisted fence rejects create.
	restarted, _ := gin.CreateTestContext(httptest.NewRecorder())
	restarted.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	restarted.Set(managedImageTaskContextKey, &task)
	restarted.Set("image_submission_id", row.ID)
	require.Error(t, MarkManagedImageDispatched(restarted))
	require.False(t, restarted.GetBool(ManagedMediaDispatchedContextKey))
	c.Set(ImageResultUnknownKey, true)
	result := SyncImageTaskResult{Err: types.NewErrorWithStatusCode(errors.New("header timeout"), types.ErrorCodeDoRequestFailed, 504)}
	require.True(t, RecordManagedImageAudit(c, info, result))
	require.NoError(t, db.First(&task, task.ID).Error)
	require.EqualValues(t, model.TaskStatusReconciling, task.Status)
	projection, err := ResolveManagedImageTask(context.Background(), caller, "stable-ref")
	require.NoError(t, err)
	require.Equal(t, "unknown", projection.Status)
	require.Equal(t, "media_result_unknown", projection.Error.Code)
	byTaskID, err := ResolveManagedImageTask(context.Background(), caller, row.TaskID)
	require.NoError(t, err)
	require.Equal(t, row.TaskID, byTaskID.TaskID)
	require.Equal(t, projection.Status, byTaskID.Status)
	require.Equal(t, projection.Error.Code, byTaskID.Error.Code)
	var count int64
	require.NoError(t, db.Model(&model.Task{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.False(t, db.Migrator().HasTable(&model.BillingReservation{}), "the task fence does not create billing records")
}
func TestManagedDispatchedRequestCannotFailOverAfterAnySupplierResponse(t *testing.T) {
	for _, status := range []int{0, 400, 401, 402, 403, 429, 500, 504} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
		c.Set(ManagedMediaDispatchedContextKey, true)
		err := types.NewErrorWithStatusCode(errors.New("supplier rejected"), types.ErrorCodeBadResponse, status)
		ApplyImageRetryPolicy(c, err, status)
		require.True(t, c.GetBool(ImageNoRetryKey))
		require.True(t, types.IsSkipRetryError(err))
	}
}

func TestManagedImageAuditMirrorsRefundedUnknownAndSettledQuota(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		unknown, failed, refunded, settled bool
		actual, charged, adjustment        int
		billing                            string
	}{
		{"unknown refunded", true, true, true, false, 123, 0, -123, model.TaskBillingRefunded},
		{"known failure refunded", false, true, true, false, 0, 0, -123, model.TaskBillingRefunded},
		{"success settled", false, false, false, true, 100, 100, -23, model.TaskBillingSettled},
		{"success settled shortfall", false, false, false, true, 100, 80, -43, model.TaskBillingSettled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupSyncImageTestDB(t)
			task := model.InitTask("sync_image", syncImageRelayInfo())
			task.Status = model.TaskStatusSubmitting
			task.Quota = 123
			task.PrivateData.OriginalReservedQuota = 123
			require.NoError(t, db.Create(task).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(managedImageTaskContextKey, task)
			c.Set(ImageResultUnknownKey, tc.unknown)
			info := syncImageRelayInfo()
			info.FinalPreConsumedQuota = 123
			info.DirectImageDelivery = true
			info.Billing = &failureBillingSettler{isRefunded: tc.refunded, isSettled: tc.settled}
			if tc.name == "success settled shortfall" {
				info.BillingShortfallQuota = 20
			}
			result := SyncImageTaskResult{Quota: tc.actual}
			if tc.failed {
				result.Err = types.NewErrorWithStatusCode(errors.New("unconfirmed supplier result"), types.ErrorCodeDoRequestFailed, 504)
			}
			require.True(t, RecordManagedImageAudit(c, info, result))
			var saved model.Task
			require.NoError(t, db.First(&saved, task.ID).Error)
			require.Equal(t, tc.billing, saved.PrivateData.BillingState)
			require.Equal(t, !tc.failed, saved.PrivateData.DirectImageDelivery)
			usage := model.TaskUsageDisplayOf(&saved)
			require.Equal(t, 123, usage.ReservedQuota)
			require.Equal(t, tc.charged, usage.ChargedQuota)
			require.Equal(t, tc.adjustment, usage.AdjustmentQuota)
			if tc.refunded {
				require.Zero(t, saved.Quota)
			}
		})
	}
}

func TestPrepareManagedImageTaskPersistsDirectDeliveryAtomicallyAgainstAuditFailure(t *testing.T) {
	db := setupSyncImageTestDB(t)
	store := NewLocalObjectStore(t.TempDir())
	t.Cleanup(SetArtifactObjectStoreForTest(store))

	caller := MediaTaskCaller{UserID: 7, TokenID: 8, Market: model.WalletMarketDomestic}
	row := model.ImageSubmission{
		ID:            ImageSubmissionIdentity(caller, "direct-atomic-ref"),
		MediaProtocol: ManagedMediaProtocolV1,
		CreatedAt:     time.Now().Unix(),
		RequestID:     "req-direct-atomic",
		StorageKey:    "transient/image-receipt/v1/direct-atomic",
	}
	require.NoError(t, db.Create(&row).Error)

	// Seedream on VolcEngine with direct header persists DirectImageDelivery atomically in PrepareManagedImageTask.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	c.Request.Header.Set(MediaProtocolHeader, ManagedMediaProtocolV1)
	c.Request.Header.Set(DirectImageDeliveryHeader, ImageDeliveryPreferenceDirect)
	c.Set(MediaTaskRefContextKey, "direct-atomic-ref")
	c.Set("image_submission_id", row.ID)
	info := syncImageRelayInfo()
	info.ApiType = constant.APITypeVolcEngine
	info.OriginModelName = "dola-seedream-5-5-261028"
	info.UpstreamModelName = "dola-seedream-5-5-261028"
	info.TokenId = caller.TokenID
	info.WalletMarket = caller.Market
	info.RequestId = row.RequestID
	require.NoError(t, PrepareManagedImageTask(c, info))
	require.NoError(t, MarkManagedImageDispatched(c))

	// Simulate RecordManagedImageAudit failing to update Task (task remains submitting)
	// while spool.Publish succeeds with the validated direct BytePlus receipt.
	const directURL = "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/survives-audit-err.png?X-Tos-Expires=86400"
	receipt := []byte(fmt.Sprintf(`{"created":1796200010,"data":[{"url":%q,"size":"2048x2048"}]}`, directURL))
	_, err := store.Put(context.Background(), row.StorageKey, bytes.NewReader(receipt), "application/octet-stream")
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.ImageSubmission{}).Where("id = ?", row.ID).Updates(map[string]any{
		"response_code": 200,
		"response_type": "application/json",
	}).Error)

	got, err := ResolveManagedImageTask(context.Background(), caller, "direct-atomic-ref")
	require.NoError(t, err)
	require.Equal(t, "completed", got.Status)
	require.Nil(t, got.Error)
	require.Len(t, got.Outputs, 1)
	require.Equal(t, directURL, got.Outputs[0].URL)
	require.Equal(t, `"direct"`, string(got.Metadata["delivery"]))

	// Non-Seedream model with direct header must NOT persist DirectImageDelivery=true.
	nonRow := model.ImageSubmission{
		ID:            ImageSubmissionIdentity(caller, "non-seedream-direct-ref"),
		MediaProtocol: ManagedMediaProtocolV1,
		CreatedAt:     time.Now().Unix(),
		RequestID:     "req-non-seedream",
		StorageKey:    "transient/image-receipt/v1/non-seedream",
	}
	require.NoError(t, db.Create(&nonRow).Error)
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	c2.Request.Header.Set(MediaProtocolHeader, ManagedMediaProtocolV1)
	c2.Request.Header.Set(DirectImageDeliveryHeader, ImageDeliveryPreferenceDirect)
	c2.Set(MediaTaskRefContextKey, "non-seedream-direct-ref")
	c2.Set("image_submission_id", nonRow.ID)
	nonInfo := syncImageRelayInfo()
	nonInfo.ApiType = constant.APITypeOpenAI
	nonInfo.OriginModelName = "gpt-image-2.6"
	nonInfo.UpstreamModelName = "gpt-image-2.6"
	nonInfo.TokenId = caller.TokenID
	nonInfo.WalletMarket = caller.Market
	require.NoError(t, PrepareManagedImageTask(c2, nonInfo))
	require.NoError(t, db.First(&nonRow, "id = ?", nonRow.ID).Error)
	var nonTask model.Task
	require.NoError(t, db.First(&nonTask, "task_id = ?", nonRow.TaskID).Error)
	require.False(t, nonTask.PrivateData.DirectImageDelivery)

	// Seedream mapped to an opaque Ark ep-* endpoint must still persist DirectImageDelivery=true.
	epRow := model.ImageSubmission{
		ID:            ImageSubmissionIdentity(caller, "seedream-ep-direct-ref"),
		MediaProtocol: ManagedMediaProtocolV1,
		CreatedAt:     time.Now().Unix(),
		RequestID:     "req-seedream-ep",
		StorageKey:    "transient/image-receipt/v1/seedream-ep",
	}
	require.NoError(t, db.Create(&epRow).Error)
	c3, _ := gin.CreateTestContext(httptest.NewRecorder())
	c3.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	c3.Request.Header.Set(MediaProtocolHeader, ManagedMediaProtocolV1)
	c3.Request.Header.Set(DirectImageDeliveryHeader, ImageDeliveryPreferenceDirect)
	c3.Set(MediaTaskRefContextKey, "seedream-ep-direct-ref")
	c3.Set("image_submission_id", epRow.ID)
	epInfo := syncImageRelayInfo()
	epInfo.ApiType = constant.APITypeVolcEngine
	epInfo.OriginModelName = "dola-seedream-5-0-pro-260628"
	epInfo.UpstreamModelName = "ep-20261210-pro"
	epInfo.TokenId = caller.TokenID
	epInfo.WalletMarket = caller.Market
	require.NoError(t, PrepareManagedImageTask(c3, epInfo))
	require.NoError(t, db.First(&epRow, "id = ?", epRow.ID).Error)
	var epTask model.Task
	require.NoError(t, db.First(&epTask, "task_id = ?", epRow.TaskID).Error)
	require.True(t, epTask.PrivateData.DirectImageDelivery)
}
