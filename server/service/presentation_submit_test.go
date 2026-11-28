package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPresentationSubmitTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Task{}, &model.Artifact{}, &model.PresentationJobIdempotency{}, &model.Log{}))
	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestOnlineExperiencePresentationSubmitRollsBackQuotaAndClaimOnTaskInsertCrash(t *testing.T) {
	db := setupPresentationSubmitTestDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "demo", AffCode: "ppt1", Quota: 100000}).Error)

	const callbackName = "test:presentation_task_insert_crash"
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "Task" {
			tx.AddError(errors.New("simulated process crash during task insert"))
		}
	}))
	command := PresentationJobSubmitCommand{
		UserID:         1,
		IdempotencyKey: "ppt-crash-replay-key-0001",
		Input: PresentationJobInput{
			UserID:         1,
			Topic:          "Crash safe deck",
			SlideCount:     5,
			TimeoutSeconds: PresentationDefaultTimeoutSecs,
		},
		Quota: CalculatePresentationQuota(5),
	}
	_, err := SubmitPresentationJobIdempotent(context.Background(), command)
	require.ErrorContains(t, err, "simulated process crash")
	require.NoError(t, db.Callback().Create().Remove(callbackName))

	var user model.User
	require.NoError(t, db.Select("quota").Where("id = ?", 1).First(&user).Error)
	require.Equal(t, 100000, user.Quota)
	var taskCount, claimCount, artifactCount int64
	require.NoError(t, db.Model(&model.Task{}).Count(&taskCount).Error)
	require.NoError(t, db.Model(&model.PresentationJobIdempotency{}).Count(&claimCount).Error)
	require.NoError(t, db.Model(&model.Artifact{}).Count(&artifactCount).Error)
	require.Zero(t, taskCount)
	require.Zero(t, claimCount)
	require.Zero(t, artifactCount)

	result, err := SubmitPresentationJobIdempotent(context.Background(), command)
	require.NoError(t, err)
	require.NotNil(t, result.Task)
	require.NotNil(t, result.Artifact)
	require.Equal(t, model.ArtifactStatusUploading, result.Artifact.Status)
	require.False(t, result.Replayed)
	require.NoError(t, db.Select("quota").Where("id = ?", 1).First(&user).Error)
	require.Equal(t, 100000-command.Quota, user.Quota)
}

func TestOnlineExperiencePresentationIdempotencyIsOwnerScoped(t *testing.T) {
	db := setupPresentationSubmitTestDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "one", AffCode: "ppt1", Quota: 100000}).Error)
	require.NoError(t, db.Create(&model.User{Id: 2, Username: "two", AffCode: "ppt2", Quota: 100000}).Error)
	const key = "ppt-owner-scoped-key-0001"
	for _, userID := range []int{1, 2} {
		result, err := SubmitPresentationJobIdempotent(context.Background(), PresentationJobSubmitCommand{
			UserID:         userID,
			IdempotencyKey: key,
			Input: PresentationJobInput{
				UserID:         userID,
				Topic:          "Owner deck",
				SlideCount:     5,
				TimeoutSeconds: PresentationDefaultTimeoutSecs,
			},
			Quota: CalculatePresentationQuota(5),
		})
		require.NoError(t, err)
		require.Equal(t, userID, result.Task.UserId)
	}
	var taskCount, claimCount int64
	require.NoError(t, db.Model(&model.Task{}).Count(&taskCount).Error)
	require.NoError(t, db.Model(&model.PresentationJobIdempotency{}).Count(&claimCount).Error)
	require.EqualValues(t, 2, taskCount)
	require.EqualValues(t, 2, claimCount)
}

func TestPresentationDispatchWaitsForConcurrentSQLiteSubmission(t *testing.T) {
	db := setupPresentationSubmitTestDB(t)
	previousSQLite := common.UsingSQLite
	common.UsingSQLite = true
	t.Cleanup(func() { common.UsingSQLite = previousSQLite })
	require.NoError(t, db.Create(&model.PresentationJobIdempotency{
		UserId: 1, IdempotencyKeyHash: "accepted", TaskID: "task-accepted", ArtifactPublicID: "art-accepted",
		DispatchState: model.PresentationJobDispatchPending,
	}).Error)

	// Hold the same protected transaction used by submission, with a real
	// SQLite write lock on the claim table, while an accepted task dispatches.
	sqliteArtifactStorageLimitMu.Lock()
	locked := true
	defer func() {
		if locked {
			sqliteArtifactStorageLimitMu.Unlock()
		}
	}()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var existing []model.PresentationJobIdempotency
	require.NoError(t, tx.Where("idempotency_key_hash = ?", "concurrent").Find(&existing).Error)
	type outcome struct {
		claimed bool
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		claimed, err := ClaimPresentationJobDispatch(context.Background(), 1, "task-accepted")
		done <- outcome{claimed, err}
	}()
	select {
	case result := <-done:
		t.Fatalf("dispatch completed before submission released its write lock: %+v", result)
	case <-time.After(100 * time.Millisecond):
	}
	require.NoError(t, tx.Create(&model.PresentationJobIdempotency{
		UserId: 1, IdempotencyKeyHash: "concurrent", TaskID: "task-concurrent", ArtifactPublicID: "art-concurrent",
		DispatchState: model.PresentationJobDispatchPending,
	}).Error)
	require.NoError(t, tx.Commit().Error)
	sqliteArtifactStorageLimitMu.Unlock()
	locked = false
	select {
	case result := <-done:
		require.NoError(t, result.err)
		require.True(t, result.claimed)
	case <-time.After(2 * time.Second):
		t.Fatal("dispatch did not resume after submission committed")
	}
	claimed, err := ClaimPresentationJobDispatch(context.Background(), 1, "task-accepted")
	require.NoError(t, err)
	require.False(t, claimed, "dispatch still has exactly one winner")
}
