package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPresentationControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = true, false, false
	if common.RedisEnabled {
		common.RedisEnabled = false
	}
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.Task{},
		&model.ChatSession{},
		&model.Artifact{},
		&model.User{},
		&model.Log{},
		&model.PresentationJobIdempotency{},
		&model.OnlineTaskOperation{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	restoreStore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir()))
	t.Cleanup(func() {
		restoreStore()
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestOnlineExperiencePresentationIdempotentReplayAndConcurrencyOnlyChargeAndStartOnce(t *testing.T) {
	setupPresentationControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)

	prevAcquire := acquirePresentationJobSlot
	prevRelease := releasePresentationJobSlot
	prevStart := startPresentationJob
	acquirePresentationJobSlot = func() bool { return true }
	releasePresentationJobSlot = func() {}
	var starts atomic.Int32
	startPresentationJob = func(string) { starts.Add(1) }
	t.Cleanup(func() {
		acquirePresentationJobSlot = prevAcquire
		releasePresentationJobSlot = prevRelease
		startPresentationJob = prevStart
	})

	const idempotencyKey = "ppt-idempotency-key-0001"
	const callers = 12
	taskIDs := make(chan string, callers)
	artifactIDs := make(chan string, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{
				"topic":       "Online Experience",
				"slide_count": 5,
			}, 1)
			ctx.Request.Header.Set("Idempotency-Key", idempotencyKey)
			CreatePresentationJob(ctx)
			if recorder.Code != http.StatusOK {
				errs <- fmt.Errorf("unexpected status %d: %s", recorder.Code, recorder.Body.String())
				return
			}
			response := decodeChatAPIResponse(t, recorder.Body.Bytes())
			if !response.Success {
				errs <- fmt.Errorf("unexpected response: %s", recorder.Body.String())
				return
			}
			taskID, _ := response.Data["task_id"].(string)
			taskIDs <- taskID
			artifactID, _ := response.Data["artifact_id"].(string)
			artifactIDs <- artifactID
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	close(taskIDs)
	close(artifactIDs)
	uniqueTaskIDs := map[string]bool{}
	for taskID := range taskIDs {
		uniqueTaskIDs[taskID] = true
	}
	require.Len(t, uniqueTaskIDs, 1)
	uniqueArtifactIDs := map[string]bool{}
	for artifactID := range artifactIDs {
		uniqueArtifactIDs[artifactID] = true
	}
	require.Len(t, uniqueArtifactIDs, 1)
	for artifactID := range uniqueArtifactIDs {
		require.True(t, strings.HasPrefix(artifactID, "art_"))
		var artifact model.Artifact
		require.NoError(t, model.DB.Where("public_id = ?", artifactID).First(&artifact).Error)
		require.Equal(t, model.ArtifactStatusUploading, artifact.Status)
	}
	require.EqualValues(t, 1, starts.Load())

	var taskCount int64
	require.NoError(t, model.DB.Model(&model.Task{}).Count(&taskCount).Error)
	require.EqualValues(t, 1, taskCount)
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 1).First(&user).Error)
	require.Equal(t, 100000-service.CalculatePresentationQuota(5), user.Quota)
}

func TestOnlineExperiencePresentationIdempotencyConflictIsStable(t *testing.T) {
	setupPresentationControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)

	prevAcquire := acquirePresentationJobSlot
	prevRelease := releasePresentationJobSlot
	prevStart := startPresentationJob
	acquirePresentationJobSlot = func() bool { return true }
	releasePresentationJobSlot = func() {}
	startPresentationJob = func(string) {}
	t.Cleanup(func() {
		acquirePresentationJobSlot = prevAcquire
		releasePresentationJobSlot = prevRelease
		startPresentationJob = prevStart
	})

	const idempotencyKey = "ppt-idempotency-key-0002"
	request := func(topic string) *httptest.ResponseRecorder {
		ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{
			"topic":       topic,
			"slide_count": 5,
		}, 1)
		ctx.Request.Header.Set("Idempotency-Key", idempotencyKey)
		CreatePresentationJob(ctx)
		return recorder
	}
	require.Equal(t, http.StatusOK, request("First request").Code)
	for i := 0; i < 2; i++ {
		recorder := request("Different request")
		require.Equal(t, http.StatusConflict, recorder.Code)
		require.Contains(t, recorder.Body.String(), "IDEMPOTENCY_CONFLICT")
	}

	var taskCount int64
	require.NoError(t, model.DB.Model(&model.Task{}).Count(&taskCount).Error)
	require.EqualValues(t, 1, taskCount)
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 1).First(&user).Error)
	require.Equal(t, 100000-service.CalculatePresentationQuota(5), user.Quota)
}

func TestOnlineExperiencePresentationReplayDispatchesCommittedPendingJobAfterProcessCrash(t *testing.T) {
	setupPresentationControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
	const idempotencyKey = "ppt-post-commit-crash-key-0001"
	input := service.PresentationJobInput{
		UserID:         1,
		Topic:          "Crash recovered deck",
		SlideCount:     5,
		TimeoutSeconds: service.PresentationDefaultTimeoutSecs,
	}
	quota := service.CalculatePresentationQuota(input.SlideCount)
	committed, err := service.SubmitPresentationJobIdempotent(context.Background(), service.PresentationJobSubmitCommand{
		UserID:         1,
		IdempotencyKey: idempotencyKey,
		Input:          input,
		Quota:          quota,
	})
	require.NoError(t, err)
	pending, err := service.PresentationJobDispatchPending(1, committed.Task.TaskID)
	require.NoError(t, err)
	require.True(t, pending)
	getCtx, getRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/tasks/"+committed.Task.TaskID, nil, 1)
	getCtx.Params = gin.Params{{Key: "task_id", Value: committed.Task.TaskID}}
	GetOnlineTask(getCtx)
	getResponse := decodeChatAPIResponse(t, getRecorder.Body.Bytes())
	require.True(t, getResponse.Success)
	require.Equal(t, committed.Artifact.PublicID, getResponse.Data["artifact_id"])

	prevAcquire := acquirePresentationJobSlot
	prevRelease := releasePresentationJobSlot
	prevStart := startPresentationJob
	acquirePresentationJobSlot = func() bool { return true }
	releasePresentationJobSlot = func() {}
	var starts atomic.Int32
	startPresentationJob = func(string) { starts.Add(1) }
	t.Cleanup(func() {
		acquirePresentationJobSlot = prevAcquire
		releasePresentationJobSlot = prevRelease
		startPresentationJob = prevStart
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{
		"topic":       input.Topic,
		"slide_count": input.SlideCount,
	}, 1)
	ctx.Request.Header.Set("Idempotency-Key", idempotencyKey)
	CreatePresentationJob(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, response.Success)
	require.Equal(t, committed.Task.TaskID, response.Data["task_id"])
	require.Equal(t, committed.Artifact.PublicID, response.Data["artifact_id"])
	require.EqualValues(t, 1, starts.Load())
	pending, err = service.PresentationJobDispatchPending(1, committed.Task.TaskID)
	require.NoError(t, err)
	require.False(t, pending)
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 1).First(&user).Error)
	require.Equal(t, 100000-quota, user.Quota)
}

func TestOnlineExperiencePresentationValidatesPresentIdempotencyKeyButKeepsHeaderlessCompatibility(t *testing.T) {
	setupPresentationControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)

	prevAcquire := acquirePresentationJobSlot
	prevRelease := releasePresentationJobSlot
	prevStart := startPresentationJob
	acquirePresentationJobSlot = func() bool { return true }
	releasePresentationJobSlot = func() {}
	startPresentationJob = func(string) {}
	t.Cleanup(func() {
		acquirePresentationJobSlot = prevAcquire
		releasePresentationJobSlot = prevRelease
		startPresentationJob = prevStart
	})

	for _, key := range []string{strings.Repeat("a", 15), strings.Repeat("b", 129)} {
		ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{"topic": "Deck"}, 1)
		ctx.Request.Header.Set("Idempotency-Key", key)
		CreatePresentationJob(ctx)
		require.Equal(t, http.StatusBadRequest, recorder.Code)
		require.Contains(t, recorder.Body.String(), "IDEMPOTENCY_KEY_INVALID")
	}

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{"topic": "Legacy deck"}, 1)
	CreatePresentationJob(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.True(t, decodeChatAPIResponse(t, recorder.Body.Bytes()).Success)
}

func TestCreatePresentationJobCreatesQueuedTask(t *testing.T) {
	setupPresentationControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
	session, err := model.CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)
	source, err := model.CreateArtifact(&model.Artifact{
		PublicID:        "art_source",
		UserId:          1,
		SessionPublicID: session.PublicID,
		Type:            model.ArtifactTypeText,
		MimeType:        "text/plain",
		Filename:        "source.txt",
		StorageKey:      "1/art_source/source.txt",
		Status:          model.ArtifactStatusReady,
	})
	require.NoError(t, err)
	prevAcquire := acquirePresentationJobSlot
	prevRelease := releasePresentationJobSlot
	prevStart := startPresentationJob
	startedTaskID := ""
	acquirePresentationJobSlot = func() bool { return true }
	releasePresentationJobSlot = func() {}
	startPresentationJob = func(taskID string) {
		startedTaskID = taskID
	}
	t.Cleanup(func() {
		acquirePresentationJobSlot = prevAcquire
		releasePresentationJobSlot = prevRelease
		startPresentationJob = prevStart
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{
		"session_id":          session.PublicID,
		"message_id":          "msg_demo",
		"topic":               "Online Experience",
		"audience":            "API customers",
		"language":            "en",
		"slide_count":         5,
		"source_artifact_ids": []string{source.PublicID},
	}, 1)
	CreatePresentationJob(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	created := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, created.Success)
	taskID, _ := created.Data["task_id"].(string)
	require.True(t, strings.HasPrefix(taskID, "task_"))
	require.Equal(t, taskID, startedTaskID)
	artifactID, _ := created.Data["artifact_id"].(string)
	require.True(t, strings.HasPrefix(artifactID, "art_"))

	task, exists, err := model.GetByTaskId(1, taskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, constant.TaskPlatformPresentation, task.Platform)
	require.Equal(t, constant.PresentationActionCreate, task.Action)
	require.Equal(t, service.CalculatePresentationQuota(5), task.Quota)
	require.EqualValues(t, model.TaskStatusQueued, task.Status)
	var input service.PresentationJobInput
	require.NoError(t, task.GetData(&input))
	require.EqualValues(t, service.PresentationDefaultTimeoutSecs, input.TimeoutSeconds)

	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 1).First(&user).Error)
	require.Equal(t, 100000-service.CalculatePresentationQuota(5), user.Quota)
}

func TestPresentationJobTimeoutSecondsHonorsTaskData(t *testing.T) {
	setupPresentationControllerTestDB(t)
	payload, err := common.Marshal(service.PresentationJobInput{
		UserID:         1,
		Topic:          "Long deck",
		TimeoutSeconds: 600,
	})
	require.NoError(t, err)
	task := &model.Task{
		TaskID:   "task_custom_timeout",
		UserId:   1,
		Platform: constant.TaskPlatformPresentation,
		Status:   model.TaskStatusQueued,
		Data:     payload,
	}
	require.NoError(t, model.DB.Create(task).Error)

	require.EqualValues(t, 600, presentationJobTimeoutSeconds(task.TaskID))
	require.EqualValues(t, service.PresentationDefaultTimeoutSecs, presentationJobTimeoutSeconds("task_missing"))
}

func TestCreatePresentationJobHeaderlessRollsBackTaskArtifactClaimAndWallet(t *testing.T) {
	for _, failureTable := range []string{"Task", "Artifact"} {
		t.Run(failureTable, func(t *testing.T) {
			db := setupPresentationControllerTestDB(t)
			require.NoError(t, db.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
			prevAcquire, prevRelease, prevStart := acquirePresentationJobSlot, releasePresentationJobSlot, startPresentationJob
			var released, started atomic.Int32
			acquirePresentationJobSlot = func() bool { return true }
			releasePresentationJobSlot = func() { released.Add(1) }
			startPresentationJob = func(string) { started.Add(1) }
			t.Cleanup(func() {
				acquirePresentationJobSlot, releasePresentationJobSlot, startPresentationJob = prevAcquire, prevRelease, prevStart
			})
			const callbackName = "test:presentation_headerless_insert_failure"
			callback := db.Callback().Create().Before("gorm:create")
			if failureTable == "Artifact" {
				// Fail after the reservation row is inserted, before the outer commit.
				callback = db.Callback().Create().After("gorm:create")
			}
			require.NoError(t, callback.Register(callbackName, func(tx *gorm.DB) {
				if tx.Statement.Schema != nil && tx.Statement.Schema.Name == failureTable {
					if failureTable == "Artifact" {
						require.EqualValues(t, 1, tx.RowsAffected)
					}
					tx.AddError(gorm.ErrInvalidDB)
				}
			}))
			t.Cleanup(func() { _ = db.Callback().Create().Remove(callbackName) })
			ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{"topic": "Atomic deck", "slide_count": 5}, 1)
			CreatePresentationJob(ctx)
			require.Equal(t, http.StatusInternalServerError, recorder.Code, recorder.Body.String())
			require.Contains(t, recorder.Body.String(), "PRESENTATION_SUBMIT_FAILED")
			require.EqualValues(t, 1, released.Load())
			require.Zero(t, started.Load())
			for _, row := range []any{&model.Task{}, &model.Artifact{}, &model.PresentationJobIdempotency{}} {
				var count int64
				require.NoError(t, db.Model(row).Count(&count).Error)
				require.Zero(t, count)
			}
			var user model.User
			require.NoError(t, db.First(&user, 1).Error)
			require.Equal(t, 100000, user.Quota)
			used, reserved, err := model.ArtifactStorageUsage(1)
			require.NoError(t, err)
			require.Zero(t, used)
			require.Zero(t, reserved)
		})
	}
}

func TestCreatePresentationJobRejectsInsufficientQuota(t *testing.T) {
	setupPresentationControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 10}).Error)
	prevAcquire := acquirePresentationJobSlot
	prevRelease := releasePresentationJobSlot
	prevStart := startPresentationJob
	acquired := false
	released := false
	acquirePresentationJobSlot = func() bool {
		acquired = true
		return true
	}
	releasePresentationJobSlot = func() {
		released = true
	}
	startPresentationJob = func(taskID string) {
		t.Fatalf("startPresentationJob should not be called when quota is insufficient: %s", taskID)
	}
	t.Cleanup(func() {
		acquirePresentationJobSlot = prevAcquire
		releasePresentationJobSlot = prevRelease
		startPresentationJob = prevStart
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{
		"topic":       "Online Experience",
		"slide_count": 5,
	}, 1)
	CreatePresentationJob(ctx)
	require.Equal(t, http.StatusForbidden, recorder.Code)
	require.Contains(t, recorder.Body.String(), "insufficient_quota")
	require.True(t, acquired)
	require.True(t, released)

	var total int64
	require.NoError(t, model.DB.Model(&model.Task{}).Count(&total).Error)
	require.EqualValues(t, 0, total)
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 1).First(&user).Error)
	require.Equal(t, 10, user.Quota)
}

func TestCreatePresentationJobRejectsWhenWorkerPoolIsFull(t *testing.T) {
	setupPresentationControllerTestDB(t)
	prevAcquire := acquirePresentationJobSlot
	prevStart := startPresentationJob
	acquirePresentationJobSlot = func() bool { return false }
	startPresentationJob = func(taskID string) {
		t.Fatalf("startPresentationJob should not be called when pool is full: %s", taskID)
	}
	t.Cleanup(func() {
		acquirePresentationJobSlot = prevAcquire
		startPresentationJob = prevStart
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{
		"topic": "Online Experience",
	}, 1)
	CreatePresentationJob(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.False(t, response.Success)

	var total int64
	require.NoError(t, model.DB.Model(&model.Task{}).Count(&total).Error)
	require.EqualValues(t, 0, total)
}

func TestCreatePresentationJobRejectsOtherUserSourceArtifact(t *testing.T) {
	setupPresentationControllerTestDB(t)
	_, err := model.CreateArtifact(&model.Artifact{
		PublicID:   "art_other",
		UserId:     2,
		Type:       model.ArtifactTypeText,
		MimeType:   "text/plain",
		Filename:   "source.txt",
		StorageKey: "2/art_other/source.txt",
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{
		"topic":               "Online Experience",
		"source_artifact_ids": []string{"art_other"},
	}, 1)
	CreatePresentationJob(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.False(t, response.Success)
}

func TestCreatePresentationJobHeaderlessConcurrencyReservesOnlyCommittedJobs(t *testing.T) {
	const callers = 8
	quota := service.CalculatePresentationQuota(5)
	for _, test := range []struct {
		name              string
		balance, accepted int
		failureCode       string
	}{
		{"space_limit", quota * callers, 2, "STORAGE_QUOTA_EXCEEDED"},
		{"wallet_limit", quota, 1, "insufficient_quota"},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := setupPresentationControllerTestDB(t)
			previousLimit := operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes
			operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = operation_setting.DefaultArtifactStorageLimitBytes
			t.Cleanup(func() { operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = previousLimit })
			require.NoError(t, db.Create(&model.User{Id: 1, Username: "headerless-concurrent", Quota: test.balance}).Error)
			prevAcquire, prevRelease, prevStart := acquirePresentationJobSlot, releasePresentationJobSlot, startPresentationJob
			var starts, releases atomic.Int32
			acquirePresentationJobSlot = func() bool { return true }
			releasePresentationJobSlot = func() { releases.Add(1) }
			startPresentationJob = func(string) { starts.Add(1) }
			t.Cleanup(func() {
				acquirePresentationJobSlot, releasePresentationJobSlot, startPresentationJob = prevAcquire, prevRelease, prevStart
			})
			// Omitted keys must stay independent requests, even with identical content.
			responses := make(chan *httptest.ResponseRecorder, callers)
			var wg sync.WaitGroup
			for i := 0; i < callers; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/presentations/jobs", map[string]any{"topic": "Same deck", "slide_count": 5}, 1)
					CreatePresentationJob(ctx)
					responses <- recorder
				}()
			}
			wg.Wait()
			close(responses)
			taskIDs, artifactIDs := map[string]bool{}, map[string]bool{}
			for response := range responses {
				if response.Code == http.StatusOK {
					data := decodeChatAPIResponse(t, response.Body.Bytes())
					require.True(t, data.Success, response.Body.String())
					taskID, _ := data.Data["task_id"].(string)
					artifactID, _ := data.Data["artifact_id"].(string)
					require.NotEmpty(t, taskID)
					require.NotEmpty(t, artifactID)
					require.False(t, taskIDs[taskID])
					require.False(t, artifactIDs[artifactID])
					taskIDs[taskID] = true
					artifactIDs[artifactID] = true
				} else {
					require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
					require.Contains(t, response.Body.String(), test.failureCode)
				}
			}
			require.Len(t, taskIDs, test.accepted)
			require.Len(t, artifactIDs, test.accepted)
			require.EqualValues(t, test.accepted, starts.Load())
			require.EqualValues(t, callers-test.accepted, releases.Load())
			for _, row := range []any{&model.Task{}, &model.Artifact{}, &model.PresentationJobIdempotency{}} {
				var count int64
				require.NoError(t, db.Model(row).Count(&count).Error)
				require.EqualValues(t, test.accepted, count)
			}
			var user model.User
			require.NoError(t, db.First(&user, 1).Error)
			require.Equal(t, test.balance-test.accepted*quota, user.Quota)
			usage, err := service.GetOnlineArtifactStorageUsage(1)
			require.NoError(t, err)
			require.Zero(t, usage.UsedBytes)
			expectedReserved := min(int64(test.accepted)*service.GeneratedArtifactReservationBytes(model.ArtifactTypePPTX), service.ArtifactStorageLimitBytes())
			require.Equal(t, expectedReserved, usage.ReservedBytes)
			var claims []model.PresentationJobIdempotency
			require.NoError(t, db.Find(&claims).Error)
			keys := map[string]bool{}
			for _, claim := range claims {
				require.Len(t, claim.IdempotencyKeyHash, 64)
				require.False(t, keys[claim.IdempotencyKeyHash])
				keys[claim.IdempotencyKeyHash] = true
				require.Equal(t, model.PresentationJobDispatchStarted, claim.DispatchState)
			}
		})
	}
}
