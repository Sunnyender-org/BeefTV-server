package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Loopback providers and real funding exercise both journal failure boundaries.
func TestFaceFallbackTransientSelectionErrorRetainsHold(t *testing.T) {
	for _, path := range []string{"sync", "async", "batch", "balance-sync", "balance-batch"} {
		for _, fault := range []string{"routing-query", "queue-write"} {
			t.Run(path+"/"+fault, func(t *testing.T) {
				status := http.StatusBadRequest
				if path == "async" {
					status = 0
				}
				code := "InputImageSensitiveContentDetected.PrivacyInformation"
				if strings.HasPrefix(path, "balance-") {
					code, status = model.SeedanceInsufficientBalanceCode, http.StatusPaymentRequired
				}
				task, source, target := setupFaceDispatch(t, code, status, 0)
				ctx := context.Background()
				originalID, originalQuote := task.TaskID, *task.PrivateData.BillingContext
				batchID := ""
				if strings.HasSuffix(path, "batch") {
					var plan model.VideoSubmitPlan
					require.NoError(t, model.DB.First(&plan, "task_id = ?", task.ID).Error)
					batch := model.VideoBatch{ID: model.GenerateVideoBatchID(), UserID: task.UserId, TokenID: 2, Market: "domestic", SubmissionID: plan.SubmissionID, RequestedCount: 1, ChannelID: 701, Platform: "54", RoutingGroup: "seedance", ModelName: "seedance-2.5", Payload: plan.Payload}
					require.NoError(t, model.DB.Create(&batch).Error)
					require.NoError(t, model.DB.Create(&model.VideoBatchItem{BatchID: batch.ID, TaskID: task.ID, PublicTaskID: task.TaskID}).Error)
					require.NoError(t, model.DB.Delete(&plan).Error)
					batchID = batch.ID
				}
				injected := false
				const hook = "face-test:transient-routing"
				callback := func(tx *gorm.DB) {
					isFault := fault == "routing-query" && tx.Statement.Table == "channels" && strings.Contains(fmt.Sprint(tx.Statement.Clauses["WHERE"].Expression), "seedance_routes")
					plan, isPlan := tx.Statement.Dest.(*model.VideoSubmitPlan)
					isFault = isFault || (fault == "queue-write" && isPlan && plan.Attempt == 1 && tx.Statement.Table == "video_submit_plans")
					if !injected && isFault {
						injected = true
						tx.AddError(errors.New("injected transient routing failure"))
					}
				}
				if fault == "routing-query" {
					require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(hook, callback))
					t.Cleanup(func() { model.DB.Callback().Query().Remove(hook) })
				} else {
					// Save updates an existing single plan or creates the first batch fallback.
					require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(hook, callback))
					require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(hook, callback))
					t.Cleanup(func() { model.DB.Callback().Update().Remove(hook); model.DB.Callback().Create().Remove(hook) })
				}
				if strings.HasSuffix(path, "batch") {
					DispatchVideoBatch(ctx, batchID)
				} else {
					DispatchReservedVideoSubmit(ctx, task.ID)
				}
				if path == "async" {
					pollFaceTask(t, loadFaceTask(t, task.ID))
				}
				fresh := loadFaceTask(t, task.ID)
				require.True(t, injected)
				require.Equal(t, code, fresh.PrivateData.VideoFaceRejection)
				require.NotEqual(t, model.TaskStatusFailure, fresh.Status)
				assertFaceBalances(t, 4900)
				require.Len(t, source.calls(), 1)
				require.Empty(t, target.calls())
				// Even an old receipt must survive both recovery sweeps while routing waits.
				previousMaster := common.IsMasterNode
				common.IsMasterNode = true
				t.Cleanup(func() { common.IsMasterNode = previousMaster })
				t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
				require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", task.ID).Update("submit_time", time.Now().Add(-2*time.Hour).Unix()).Error)
				require.NoError(t, service.ResolveUnconfirmedVideoSubmissions(ctx))
				require.Zero(t, model.VideoTaskReconcileDeadline(loadFaceTask(t, task.ID)))
				// A new health/recovery invocation needs no source response or HTTP request.
				require.NoError(t, service.RecoverVideoSubmissions(ctx))
				fresh = loadFaceTask(t, task.ID)
				require.Equal(t, 1, fresh.PrivateData.VideoSubmitAttempt)
				require.Empty(t, fresh.PrivateData.VideoFaceRejection)
				require.Equal(t, originalID, fresh.TaskID)
				require.Equal(t, originalQuote, *fresh.PrivateData.BillingContext)
				DispatchReservedVideoSubmit(ctx, task.ID)
				DispatchReservedVideoSubmit(ctx, task.ID)
				require.Len(t, source.calls(), 1, "never repost the definitively rejected source")
				require.Len(t, target.calls(), 1)
				pollFaceTask(t, loadFaceTask(t, task.ID))
				require.EqualValues(t, model.TaskStatusSuccess, loadFaceTask(t, task.ID).Status)
				assertFaceBalances(t, 4900)
			})
		}
	}
}

func TestRecoveredFaceRejectionWithoutTargetRefundsOnce(t *testing.T) {
	task, source, target := setupFaceDispatch(t, "InputImageSensitiveContentDetected.PrivacyInformation", 400, 0)
	ctx := context.Background()
	// Record what a process left after receiving a definite rejection, before routing.
	won, _, pending, err := model.ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	require.True(t, won)
	pending.PrivateData.VideoDispatchStarted = true
	require.NoError(t, model.MarkVideoTaskDispatched(ctx, pending))
	owned, err := model.RecordVideoFaceRejection(ctx, pending, "InputImageSensitiveContentDetected.PrivacyInformation")
	require.NoError(t, err)
	require.True(t, owned)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 702).Update("status", 2).Error)
	require.NoError(t, service.RecoverVideoSubmissions(ctx))
	require.NoError(t, service.RecoverVideoSubmissions(ctx))
	require.EqualValues(t, model.TaskStatusFailure, loadFaceTask(t, task.ID).Status)
	assertFaceBalances(t, 5000)
	require.Empty(t, source.calls())
	require.Empty(t, target.calls())
	var refunds int64
	require.NoError(t, model.DB.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&refunds).Error)
	require.EqualValues(t, 1, refunds)
}
