package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func atomicPresentationFixture(t *testing.T, fixed bool) (*gorm.DB, *model.Task, *model.Artifact) {
	t.Helper()
	db := setupPresentationWorkerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.Channel{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "presentation-atomic", Quota: 7000}).Error)
	token := &model.Token{Id: 1, UserId: 1, Key: "presentation-atomic-token", RemainQuota: 7000, UsedQuota: 3000, SiteScope: model.WalletMarketDomestic}
	require.NoError(t, db.Create(token).Error)
	task := &model.Task{TaskID: "presentation-atomic-task", UserId: 1, Platform: constant.TaskPlatformPresentation,
		Status: model.TaskStatusInProgress, Progress: "70%", Quota: 3000,
		PrivateData: model.TaskPrivateData{BillingSource: BillingSourceWallet, WalletMarket: model.WalletMarketDomestic, TokenId: 1,
			BillingContext: &model.TaskBillingContext{PreConsumed: true}}}
	artifact := &model.Artifact{PublicID: "art_atomic_presentation", UserId: 1, TaskID: task.TaskID,
		Type: model.ArtifactTypePPTX, MimeType: PresentationPPTXMimeType, Filename: "test.pptx", Status: model.ArtifactStatusUploading}
	data := presentationTaskData{PresentationJobInput: PresentationJobInput{UserID: 1, Topic: "Atomic deck"}}
	if fixed {
		data.ArtifactID = artifact.PublicID
	}
	task.SetData(data)
	require.NoError(t, task.Insert())
	if fixed {
		require.NoError(t, db.Create(artifact).Error)
		require.NoError(t, db.Create(&model.PresentationJobIdempotency{UserId: 1, TaskID: task.TaskID,
			ArtifactPublicID: artifact.PublicID, IdempotencyKeyHash: strings.Repeat("a", 64), RequestHash: strings.Repeat("b", 64),
			DispatchState: model.PresentationJobDispatchPending}).Error)
	}
	return db, task, artifact
}

func injectPresentationWriteFailure(t *testing.T, db *gorm.DB, schema string) func() {
	t.Helper()
	const name = "test:presentation-atomic-write-failure"
	fail := func(tx *gorm.DB) {
		if tx.Statement.Schema == nil || tx.Statement.Schema.Name != schema {
			return
		}
		if schema == "User" {
			// Do not confuse the storage-cap no-op lock with a money write.
			fields, ok := tx.Statement.Dest.(map[string]interface{})
			if !ok {
				return
			}
			expr, ok := fields["quota"].(clause.Expr)
			if !ok || len(expr.Vars) == 0 {
				return
			}
		}
		tx.AddError(fmt.Errorf("injected %s write failure", schema))
	}
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(name, fail))
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register(name, fail))
	return func() {
		require.NoError(t, db.Callback().Update().Remove(name))
		require.NoError(t, db.Callback().Create().Remove(name))
	}
}

func assertPresentationMoney(t *testing.T, db *gorm.DB, quota int) {
	t.Helper()
	var user model.User
	var token model.Token
	require.NoError(t, db.First(&user, 1).Error)
	require.NoError(t, db.First(&token, 1).Error)
	require.Equal(t, quota, user.Quota)
	require.Equal(t, quota, token.RemainQuota)
}

func assertPresentationRolledBack(t *testing.T, db *gorm.DB, task *model.Task, fixed bool) {
	t.Helper()
	var current model.Task
	require.NoError(t, db.First(&current, task.ID).Error)
	require.EqualValues(t, model.TaskStatusInProgress, current.Status)
	require.EqualValues(t, model.TaskStatusInProgress, task.Status, "working object must stay retryable")
	require.Empty(t, current.PrivateData.BillingState)
	assertPresentationMoney(t, db, 7000)
	var logs int64
	require.NoError(t, db.Model(&model.Log{}).Count(&logs).Error)
	require.Zero(t, logs, "outer rollback must not publish a consume/refund")
	if fixed {
		var artifact model.Artifact
		var claim model.PresentationJobIdempotency
		require.NoError(t, db.Where("task_id = ?", task.TaskID).First(&artifact).Error)
		require.NoError(t, db.Where("task_id = ?", task.TaskID).First(&claim).Error)
		require.Equal(t, model.ArtifactStatusUploading, artifact.Status)
		require.Equal(t, model.PresentationJobDispatchPending, claim.DispatchState)
	} else {
		var count int64
		require.NoError(t, db.Model(&model.Artifact{}).Count(&count).Error)
		require.Zero(t, count)
	}
}

func TestPresentationFailureAndTimeoutRollbackAllWritesAndRetry(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		for _, schema := range []string{"User", "Token", "Task", "Artifact", "PresentationJobIdempotency"} {
			t.Run(fmt.Sprintf("timeout=%t/%s", timeout, schema), func(t *testing.T) {
				db, task, _ := atomicPresentationFixture(t, true)
				run := func() error {
					if timeout {
						won, err := failTimedOutPresentationTask(context.Background(), task, "timed out", common.GetTimestamp())
						if err != nil {
							require.False(t, won)
						}
						return err
					}
					return failPresentationTaskWithRefund(context.Background(), task, "generation_failed", "provider failure", true)
				}
				remove := injectPresentationWriteFailure(t, db, schema)
				err := run()
				remove()
				require.ErrorContains(t, err, "injected")
				assertPresentationRolledBack(t, db, task, true)
				err = run()
				if timeout {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "generation_failed")
				}
				require.EqualValues(t, model.TaskStatusFailure, task.Status)
				require.Equal(t, model.TaskBillingRefunded, task.PrivateData.BillingState)
				assertPresentationMoney(t, db, 10000)
				_ = run()
				assertPresentationMoney(t, db, 10000)
				var logs int64
				require.NoError(t, db.Model(&model.Log{}).Count(&logs).Error)
				require.EqualValues(t, 1, logs)
				var artifact model.Artifact
				var claim model.PresentationJobIdempotency
				require.NoError(t, db.Where("task_id = ?", task.TaskID).First(&artifact).Error)
				require.NoError(t, db.Where("task_id = ?", task.TaskID).First(&claim).Error)
				require.Equal(t, model.ArtifactStatusFailed, artifact.Status)
				require.Equal(t, model.PresentationJobDispatchCancelled, claim.DispatchState)
			})
		}
	}
}

func TestPresentationFixedAndDynamicSuccessFundingIsAtomic(t *testing.T) {
	for _, fixed := range []bool{false, true} {
		for _, schema := range []string{"User", "Token", "Task", "Artifact"} {
			t.Run(fmt.Sprintf("fixed=%t/%s", fixed, schema), func(t *testing.T) {
				db, task, artifact := atomicPresentationFixture(t, fixed)
				// Exercise a non-zero settle delta as well as artifact writes.
				task.Quota = 4500
				run := func() error {
					if fixed {
						return finishFixedPresentationTask(context.Background(), task, artifact.PublicID, StoredObject{Key: "test/output.pptx", SizeBytes: 16}, "test.pptx", "{}", task.Data)
					}
					artifact.Status = model.ArtifactStatusReady
					artifact.StorageKey = "test/output.pptx"
					artifact.SizeBytes = 16
					return finishDynamicPresentationTask(context.Background(), task, artifact, task.Data)
				}
				remove := injectPresentationWriteFailure(t, db, schema)
				err := run()
				remove()
				require.ErrorContains(t, err, "injected")
				assertPresentationRolledBack(t, db, task, fixed)
				require.NoError(t, run())
				require.EqualValues(t, model.TaskStatusSuccess, task.Status)
				require.Equal(t, model.TaskBillingSettled, task.PrivateData.BillingState)
				assertPresentationMoney(t, db, 5500)
				require.ErrorIs(t, run(), errPresentationTaskStatusRace)
				assertPresentationMoney(t, db, 5500)
				var artifacts int64
				require.NoError(t, db.Model(&model.Artifact{}).Where("task_id = ? AND status = ?", task.TaskID, model.ArtifactStatusReady).Count(&artifacts).Error)
				require.EqualValues(t, 1, artifacts)
			})
		}
	}
}

func TestPresentationNoRefundAndUnreservedTasksNeverTouchMoney(t *testing.T) {
	for _, preconsumed := range []bool{false, true} {
		t.Run(fmt.Sprint(preconsumed), func(t *testing.T) {
			db, task, _ := atomicPresentationFixture(t, true)
			task.PrivateData.BillingContext.PreConsumed = preconsumed
			require.NoError(t, task.Update())
			err := failPresentationTaskWithRefund(context.Background(), task, "invalid_task", "invalid", !preconsumed)
			require.Error(t, err)
			require.False(t, errors.Is(err, gorm.ErrRecordNotFound))
			require.EqualValues(t, model.TaskStatusFailure, task.Status)
			assertPresentationMoney(t, db, 7000)
			require.Empty(t, task.PrivateData.BillingState)
			var logs int64
			require.NoError(t, db.Model(&model.Log{}).Count(&logs).Error)
			require.Zero(t, logs)
		})
	}
}

func TestPresentationSuccessRequiresStoredPreconsume(t *testing.T) {
	for _, fixed := range []bool{false, true} {
		t.Run(fmt.Sprint(fixed), func(t *testing.T) {
			db, task, artifact := atomicPresentationFixture(t, fixed)
			task.PrivateData.BillingContext.PreConsumed = false
			require.NoError(t, task.Update())
			task.PrivateData.BillingContext.PreConsumed = true // stale worker cannot supply authority
			var err error
			if fixed {
				err = finishFixedPresentationTask(context.Background(), task, artifact.PublicID, StoredObject{Key: "test/output.pptx", SizeBytes: 16}, "test.pptx", "{}", task.Data)
			} else {
				artifact.Status = model.ArtifactStatusReady
				err = finishDynamicPresentationTask(context.Background(), task, artifact, task.Data)
			}
			require.ErrorContains(t, err, "not preconsumed")
			assertPresentationRolledBack(t, db, task, fixed)
			var user model.User
			require.NoError(t, db.First(&user, 1).Error)
			require.Zero(t, user.UsedQuota)
			require.Zero(t, user.RequestCount)
		})
	}
}
