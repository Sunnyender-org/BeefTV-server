package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	operation_setting "github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPresentationWorkerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Artifact{}, &model.User{}, &model.PresentationJobIdempotency{}, &model.Log{}))
	restoreStore := SetArtifactObjectStoreForTest(NewLocalObjectStore(t.TempDir()))
	t.Cleanup(func() {
		restoreStore()
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

type blockingPresentationObjectStore struct {
	delegate ObjectStore
	entered  chan struct{}
	release  chan struct{}
	once     sync.Once
}

func (s *blockingPresentationObjectStore) Put(ctx context.Context, key string, r io.Reader, contentType string) (StoredObject, error) {
	s.once.Do(func() { close(s.entered) })
	select {
	case <-ctx.Done():
		return StoredObject{}, ctx.Err()
	case <-s.release:
		return s.delegate.Put(ctx, key, r, contentType)
	}
}

func (s *blockingPresentationObjectStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	return s.delegate.Get(ctx, key)
}

func (s *blockingPresentationObjectStore) Delete(ctx context.Context, key string) error {
	return s.delegate.Delete(ctx, key)
}

func (s *blockingPresentationObjectStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.delegate.SignedURL(ctx, key, ttl)
}

func TestBuildPresentationPPTXCreatesZipPackage(t *testing.T) {
	pptx, err := BuildPresentationPPTX(PresentationJobInput{
		Topic:      "Online Experience",
		Audience:   "API customers",
		Language:   "en",
		SlideCount: 4,
	})
	require.NoError(t, err)
	require.True(t, bytes.HasPrefix(pptx, []byte("PK")))

	reader, err := zip.NewReader(bytes.NewReader(pptx), int64(len(pptx)))
	require.NoError(t, err)
	names := make(map[string]bool, len(reader.File))
	for _, file := range reader.File {
		names[file.Name] = true
	}
	require.True(t, names["[Content_Types].xml"])
	require.True(t, names["ppt/presentation.xml"])
	require.True(t, names["ppt/slides/slide4.xml"])
}

func TestRunPresentationJobCreatesPPTXArtifact(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	input := PresentationJobInput{
		UserID:     7,
		SessionID:  "chat_demo",
		MessageID:  "msg_demo",
		Topic:      "Online Experience",
		Audience:   "API customers",
		Language:   "en",
		SlideCount: 3,
	}
	payload, err := common.Marshal(input)
	require.NoError(t, err)
	task := &model.Task{
		CreatedAt:  common.GetTimestamp(),
		UpdatedAt:  common.GetTimestamp(),
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     input.UserID,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusQueued,
		SubmitTime: common.GetTimestamp(),
		Progress:   "0%",
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
				PreConsumed:     true,
			},
		},
		Data: payload,
	}
	require.NoError(t, task.Insert())

	require.NoError(t, RunPresentationJob(context.Background(), task.TaskID))
	reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)
	require.Equal(t, "100%", reloaded.Progress)

	artifact, err := model.GetFirstReadyArtifactByTaskID(input.UserID, task.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.ArtifactTypePPTX, artifact.Type)
	require.Equal(t, PresentationPPTXMimeType, artifact.MimeType)
	require.Equal(t, input.SessionID, artifact.SessionPublicID)
	require.Equal(t, input.MessageID, artifact.MessagePublicID)

	object, _, err := GetArtifactObjectStore().Get(context.Background(), artifact.StorageKey)
	require.NoError(t, err)
	defer object.Close()
	buf := new(bytes.Buffer)
	_, err = buf.ReadFrom(object)
	require.NoError(t, err)
	require.True(t, bytes.HasPrefix(buf.Bytes(), []byte("PK")))

	var user model.User
	require.NoError(t, model.DB.Select("quota", "used_quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 80000, user.Quota)
	require.Equal(t, 20000, user.UsedQuota)
}

func TestOnlineExperiencePresentationWorkerPublishesFixedArtifactInPlace(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", AffCode: "ppt7", Quota: 100000}).Error)
	quota := CalculatePresentationQuota(3)
	result, err := SubmitPresentationJobIdempotent(context.Background(), PresentationJobSubmitCommand{
		UserID:         7,
		IdempotencyKey: "ppt-fixed-worker-key-0001",
		Input: PresentationJobInput{
			UserID:         7,
			Topic:          "Fixed artifact deck",
			SlideCount:     3,
			TimeoutSeconds: PresentationDefaultTimeoutSecs,
		},
		Quota: quota,
	})
	require.NoError(t, err)
	require.Equal(t, model.ArtifactStatusUploading, result.Artifact.Status)
	fixedArtifactID := result.Artifact.PublicID

	require.NoError(t, RunPresentationJob(context.Background(), result.Task.TaskID))
	reloaded, exists, err := model.GetByOnlyTaskId(result.Task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)
	var artifact model.Artifact
	require.NoError(t, model.DB.Where("user_id = ? AND task_id = ?", 7, result.Task.TaskID).First(&artifact).Error)
	require.Equal(t, fixedArtifactID, artifact.PublicID)
	require.Equal(t, model.ArtifactStatusReady, artifact.Status)
	require.NotEmpty(t, artifact.StorageKey)
	require.Greater(t, artifact.SizeBytes, int64(0))
	var artifacts int64
	require.NoError(t, model.DB.Model(&model.Artifact{}).Where("task_id = ?", result.Task.TaskID).Count(&artifacts).Error)
	require.EqualValues(t, 1, artifacts)
}

func TestOnlineExperiencePresentationWorkerFailureFinalizesFixedArtifact(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", AffCode: "ppt7", Quota: 100000}).Error)
	quota := CalculatePresentationQuota(3)
	result, err := SubmitPresentationJobIdempotent(context.Background(), PresentationJobSubmitCommand{
		UserID:         7,
		IdempotencyKey: "ppt-fixed-failure-key-0001",
		Input: PresentationJobInput{
			UserID:         7,
			Topic:          " ",
			SlideCount:     3,
			TimeoutSeconds: PresentationDefaultTimeoutSecs,
		},
		Quota: quota,
	})
	require.NoError(t, err)

	require.Error(t, RunPresentationJob(context.Background(), result.Task.TaskID))
	reloaded, exists, err := model.GetByOnlyTaskId(result.Task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	var artifact model.Artifact
	require.NoError(t, model.DB.Where("public_id = ?", result.Artifact.PublicID).First(&artifact).Error)
	require.Equal(t, model.ArtifactStatusFailed, artifact.Status)
	require.Empty(t, artifact.StorageKey)
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 100000, user.Quota)
}

func TestOnlineExperiencePresentationTimeoutFinalizesFixedArtifactAndRefundsOnce(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", AffCode: "ppt7", Quota: 100000}).Error)
	quota := CalculatePresentationQuota(3)
	result, err := SubmitPresentationJobIdempotent(context.Background(), PresentationJobSubmitCommand{
		UserID:         7,
		IdempotencyKey: "ppt-fixed-timeout-key-0001",
		Input: PresentationJobInput{
			UserID:         7,
			Topic:          "Timed out fixed deck",
			SlideCount:     3,
			TimeoutSeconds: PresentationDefaultTimeoutSecs,
		},
		Quota: quota,
	})
	require.NoError(t, err)
	stale := common.GetTimestamp() - PresentationDefaultTimeoutSecs - 5
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", result.Task.ID).Updates(map[string]interface{}{
		"created_at":  stale,
		"updated_at":  stale,
		"submit_time": stale,
	}).Error)

	sweepTimedOutTasks(context.Background())
	reloaded, exists, err := model.GetByOnlyTaskId(result.Task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	var data presentationTaskData
	require.NoError(t, common.Unmarshal(reloaded.Data, &data))
	require.Equal(t, "worker_timeout", data.ErrorCode)
	var artifact model.Artifact
	require.NoError(t, model.DB.Where("public_id = ?", result.Artifact.PublicID).First(&artifact).Error)
	require.Equal(t, model.ArtifactStatusFailed, artifact.Status)
	require.Empty(t, artifact.StorageKey)
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 100000, user.Quota)

	sweepTimedOutTasks(context.Background())
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 100000, user.Quota)
}

func TestOnlineArtifactStoragePresentationFinalizeKeepsOvershoot(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	baseDir := t.TempDir()
	restoreStore := SetArtifactObjectStoreForTest(NewLocalObjectStore(baseDir))
	t.Cleanup(restoreStore)
	prevLimit := operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 1
	t.Cleanup(func() {
		operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = prevLimit
	})
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	input := PresentationJobInput{
		UserID:     7,
		Topic:      "Online Experience",
		SlideCount: 3,
	}
	payload, err := common.Marshal(input)
	require.NoError(t, err)
	task := &model.Task{
		CreatedAt:  common.GetTimestamp(),
		UpdatedAt:  common.GetTimestamp(),
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     input.UserID,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusQueued,
		SubmitTime: common.GetTimestamp(),
		Progress:   "0%",
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
				PreConsumed:     true,
			},
		},
		Data: payload,
	}
	require.NoError(t, task.Insert())

	require.NoError(t, RunPresentationJob(context.Background(), task.TaskID))
	reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)
	require.Equal(t, 1, countPresentationRegularFiles(t, baseDir))
	artifact, err := model.GetFirstReadyArtifactByTaskID(7, task.TaskID)
	require.NoError(t, err)
	require.Greater(t, artifact.SizeBytes, int64(1))
	_, err = CreateArtifactWithStorageLimit(&model.Artifact{
		PublicID:   "art_blocked_after_pptx",
		UserId:     7,
		Type:       model.ArtifactTypeText,
		Filename:   "notes.txt",
		StorageKey: "7/art_blocked_after_pptx/notes.txt",
		SizeBytes:  1,
		Status:     model.ArtifactStatusReady,
	})
	require.ErrorIs(t, err, ErrArtifactStorageCapExceeded)
}

func TestRunPresentationJobLinksPPTXParentArtifact(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	parent, err := model.CreateArtifact(&model.Artifact{
		PublicID:   "art_parent_pptx",
		UserId:     7,
		Type:       model.ArtifactTypePPTX,
		MimeType:   PresentationPPTXMimeType,
		Filename:   "parent.pptx",
		StorageKey: "7/art_parent_pptx/parent.pptx",
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)
	input := PresentationJobInput{
		UserID:            7,
		Topic:             "Revise Online Experience",
		SlideCount:        2,
		SourceArtifactIDs: []string{parent.PublicID},
	}
	payload, err := common.Marshal(input)
	require.NoError(t, err)
	task := &model.Task{
		CreatedAt:  common.GetTimestamp(),
		UpdatedAt:  common.GetTimestamp(),
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     input.UserID,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusQueued,
		SubmitTime: common.GetTimestamp(),
		Progress:   "0%",
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
				PreConsumed:     true,
			},
		},
		Data: payload,
	}
	require.NoError(t, task.Insert())

	require.NoError(t, RunPresentationJob(context.Background(), task.TaskID))
	artifact, err := model.GetFirstReadyArtifactByTaskID(input.UserID, task.TaskID)
	require.NoError(t, err)
	require.Equal(t, parent.PublicID, artifact.ParentPublicID)
}

func countPresentationRegularFiles(t *testing.T, root string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(root, func(_ string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			count++
		}
		return nil
	})
	require.NoError(t, err)
	return count
}

func TestRunPresentationJobFailureRefundsPreConsumedQuotaOnce(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	input := PresentationJobInput{
		UserID:     7,
		Topic:      " ",
		SlideCount: 3,
	}
	payload, err := common.Marshal(input)
	require.NoError(t, err)
	task := &model.Task{
		CreatedAt:  common.GetTimestamp(),
		UpdatedAt:  common.GetTimestamp(),
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     input.UserID,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusQueued,
		SubmitTime: common.GetTimestamp(),
		Progress:   "0%",
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
				PreConsumed:     true,
			},
		},
		Data: payload,
	}
	require.NoError(t, task.Insert())

	require.Error(t, RunPresentationJob(context.Background(), task.TaskID))
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 100000, user.Quota)

	require.Error(t, RunPresentationJob(context.Background(), task.TaskID))
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 100000, user.Quota)

	var logs int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&logs).Error)
	require.EqualValues(t, 1, logs)
}

func TestSweepTimedOutPresentationTaskRefundsPreConsumedQuota(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	oldTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() {
		constant.TaskTimeoutMinutes = oldTimeout
	})
	task := &model.Task{
		CreatedAt:  common.GetTimestamp() - 120,
		UpdatedAt:  common.GetTimestamp() - 120,
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     7,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusInProgress,
		SubmitTime: common.GetTimestamp() - 120,
		Progress:   "20%",
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
				PreConsumed:     true,
			},
		},
	}
	require.NoError(t, task.Insert())

	sweepTimedOutTasks(context.Background())
	reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	var data presentationTaskData
	require.NoError(t, common.Unmarshal(reloaded.Data, &data))
	require.Equal(t, "worker_timeout", data.ErrorCode)
	require.Equal(t, "PPT 生成超时，已自动处理计费。", data.ErrorMessage)

	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 100000, user.Quota)

	sweepTimedOutTasks(context.Background())
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 100000, user.Quota)
}

func TestSweepTimedOutPresentationTaskUsesFiveMinuteDefault(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	oldTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1440
	t.Cleanup(func() {
		constant.TaskTimeoutMinutes = oldTimeout
	})
	now := common.GetTimestamp()
	input := PresentationJobInput{
		UserID:         7,
		Topic:          "Online Experience",
		TimeoutSeconds: PresentationDefaultTimeoutSecs,
	}
	payload, err := common.Marshal(input)
	require.NoError(t, err)
	task := &model.Task{
		CreatedAt:  now - PresentationDefaultTimeoutSecs - 5,
		UpdatedAt:  now - PresentationDefaultTimeoutSecs - 5,
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     7,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusQueued,
		SubmitTime: now - PresentationDefaultTimeoutSecs - 5,
		Progress:   "0%",
		Data:       payload,
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
				PreConsumed:     true,
			},
		},
	}
	require.NoError(t, task.Insert())

	sweepTimedOutTasks(context.Background())
	reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	var data presentationTaskData
	require.NoError(t, common.Unmarshal(reloaded.Data, &data))
	require.Equal(t, "worker_timeout", data.ErrorCode)

	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 100000, user.Quota)
}

func TestSweepTimedOutPresentationTaskHonorsCustomTimeoutOverGlobal(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	oldTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() {
		constant.TaskTimeoutMinutes = oldTimeout
	})
	now := common.GetTimestamp()
	input := PresentationJobInput{
		UserID:         7,
		Topic:          "Online Experience",
		TimeoutSeconds: 600,
	}
	payload, err := common.Marshal(input)
	require.NoError(t, err)
	task := &model.Task{
		CreatedAt:  now - 120,
		UpdatedAt:  now - 120,
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     7,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusQueued,
		SubmitTime: now - 120,
		Progress:   "0%",
		Data:       payload,
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
				PreConsumed:     true,
			},
		},
	}
	require.NoError(t, task.Insert())

	sweepTimedOutTasks(context.Background())
	reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusQueued, reloaded.Status)

	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 80000, user.Quota)
}

func TestPresentationHeartbeatKeepsInProgressTaskFresh(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	task := &model.Task{
		CreatedAt:  common.GetTimestamp() - 120,
		UpdatedAt:  common.GetTimestamp() - PresentationHeartbeatTimeoutSecs - 10,
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     7,
		Action:     constant.PresentationActionCreate,
		Status:     model.TaskStatusInProgress,
		SubmitTime: common.GetTimestamp() - 120,
		Progress:   "20%",
	}
	require.NoError(t, task.Insert())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runPresentationHeartbeat(ctx, task.TaskID, 5*time.Millisecond)

	require.Eventually(t, func() bool {
		reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
		require.NoError(t, err)
		require.True(t, exists)
		return reloaded.UpdatedAt > task.UpdatedAt
	}, 300*time.Millisecond, 10*time.Millisecond)

	reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	timedOut, _ := presentationTaskTimedOut(reloaded, common.GetTimestamp())
	require.False(t, timedOut)
}

func TestRunPresentationJobRejectsUnpreconsumedQuotaWithoutRefund(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	input := PresentationJobInput{
		UserID:     7,
		Topic:      "Online Experience",
		SlideCount: 3,
	}
	payload, err := common.Marshal(input)
	require.NoError(t, err)
	task := &model.Task{
		CreatedAt:  common.GetTimestamp(),
		UpdatedAt:  common.GetTimestamp(),
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     input.UserID,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusQueued,
		SubmitTime: common.GetTimestamp(),
		Progress:   "0%",
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
			},
		},
		Data: payload,
	}
	require.NoError(t, task.Insert())

	require.Error(t, RunPresentationJob(context.Background(), task.TaskID))
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 80000, user.Quota)
	reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	require.Equal(t, "PPT 任务计费状态异常", reloaded.FailReason)
}

func TestPresentationOutputLimitAndSafeMessages(t *testing.T) {
	require.False(t, presentationPPTXOutputTooLarge(MaxPresentationPPTXOutputBytes))
	require.True(t, presentationPPTXOutputTooLarge(MaxPresentationPPTXOutputBytes+1))
	require.Equal(
		t,
		"您生成的演示文稿内容过于丰富，当前版本暂不支持超过 50MB 的文件。请尝试精简内容，或联系团队获取支持。",
		safePresentationFailReason("artifact_too_large", ""),
	)
	require.Equal(
		t,
		"文件保存失败，请稍后重试。如果问题持续，请联系支持团队。",
		safePresentationFailReason("artifact_storage_failed", "disk path /data/artifacts failed"),
	)
}

func TestSweepTimedOutPresentationTaskWithoutPreconsumeDoesNotRefund(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	oldTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() {
		constant.TaskTimeoutMinutes = oldTimeout
	})
	task := &model.Task{
		CreatedAt:  common.GetTimestamp() - 120,
		UpdatedAt:  common.GetTimestamp() - 120,
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     7,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusInProgress,
		SubmitTime: common.GetTimestamp() - 120,
		Progress:   "20%",
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
			},
		},
	}
	require.NoError(t, task.Insert())

	sweepTimedOutTasks(context.Background())
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 7).First(&user).Error)
	require.Equal(t, 80000, user.Quota)
}

func TestSweepTimedOutPresentationTaskHandlesNullData(t *testing.T) {
	setupPresentationWorkerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "demo", Quota: 80000}).Error)
	oldTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() {
		constant.TaskTimeoutMinutes = oldTimeout
	})
	task := &model.Task{
		CreatedAt:  common.GetTimestamp() - 120,
		UpdatedAt:  common.GetTimestamp() - 120,
		TaskID:     model.GenerateTaskID(),
		Platform:   constant.TaskPlatformPresentation,
		UserId:     7,
		Action:     constant.PresentationActionCreate,
		Quota:      20000,
		Status:     model.TaskStatusInProgress,
		SubmitTime: common.GetTimestamp() - 120,
		Progress:   "20%",
		Data:       json.RawMessage("null"),
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: PresentationBillingModelName,
				PreConsumed:     true,
			},
		},
	}
	require.NoError(t, task.Insert())

	sweepTimedOutTasks(context.Background())
	reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	var data presentationTaskData
	require.NoError(t, common.Unmarshal(reloaded.Data, &data))
	require.Equal(t, "worker_timeout", data.ErrorCode)
}
