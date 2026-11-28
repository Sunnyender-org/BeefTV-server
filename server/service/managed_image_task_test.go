package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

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
	var count int64
	require.NoError(t, db.Model(&model.Task{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.False(t, db.Migrator().HasTable(&model.BillingReservation{}), "the task fence does not create billing records")
}
func TestManagedDispatchedRequestCannotFailOverAfterAnySupplierResponse(t *testing.T) {
	for _, status := range []int{0, 400, 401, 429, 500, 504} {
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
