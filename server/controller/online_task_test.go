package controller

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	gptimage "github.com/QuantumNous/new-api/relay/channel/gpt_image"
	"github.com/QuantumNous/new-api/service"
	operation_setting "github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOnlineTaskArtifactFailureRefundsActualGlobalChargeOnce(t *testing.T) {
	db := setupOnlineTaskControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.Token{}, &model.Channel{}))
	require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketGlobal, Quota: 7000}).Error)
	token := &model.Token{UserId: 1, Key: "artifact-refund-test", SiteScope: model.WalletMarketGlobal, RemainQuota: 7000, UsedQuota: 3000}
	require.NoError(t, db.Create(token).Error)
	task := &model.Task{TaskID: "artifact-refund-actual", UserId: 1, Platform: constant.TaskPlatformGptImage, Status: model.TaskStatusInProgress, Quota: 3000,
		PrivateData: model.TaskPrivateData{BillingSource: service.BillingSourceWallet, WalletMarket: model.WalletMarketGlobal, TokenId: token.Id,
			BillingContext: &model.TaskBillingContext{PreConsumed: true}}}
	require.NoError(t, task.Insert())
	require.NoError(t, service.SettleAsync(task, 4500))
	stale := *task
	require.NoError(t, markOnlineTaskArtifactFailure(context.Background(), task, "storage_failed", "failed to save artifact"))
	require.NoError(t, markOnlineTaskArtifactFailure(context.Background(), task, "storage_failed", "duplicate"))
	require.NoError(t, markOnlineTaskArtifactFailure(context.Background(), &stale, "storage_failed", "stale retry"))
	quota, err := model.GetUserQuotaForMarket(1, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10000, quota)
	require.NoError(t, db.First(token, token.Id).Error)
	require.Equal(t, 10000, token.RemainQuota)
	require.Equal(t, model.TaskBillingRefunded, task.PrivateData.BillingState)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 100000, user.Quota)
}

func setupOnlineTaskControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	if common.RedisEnabled {
		common.RedisEnabled = false
	}
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Task{}, &model.Artifact{}, &model.Log{}, &model.OnlineTaskOperation{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
	restoreStore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir()))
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

func TestGetOnlineTaskCreatesImageArtifactForCompletedGptImageTask(t *testing.T) {
	setupOnlineTaskControllerTestDB(t)
	token, err := gptimage.CacheImage([]byte("png-bytes"), "image/png")
	require.NoError(t, err)
	task := &model.Task{
		TaskID:   "task_image_edit_demo",
		UserId:   1,
		Platform: constant.TaskPlatformGptImage,
		Action:   "image_edit",
		Status:   model.TaskStatusSuccess,
		Progress: "100%",
	}
	task.SetData(imageJobData{
		ProxyToken:       token,
		Model:            "gpt-image-2",
		SourceArtifactID: "art_source",
		SessionID:        "chat_demo",
	})
	require.NoError(t, model.DB.Create(task).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/tasks/"+task.TaskID, nil, 1)
	ctx.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	GetOnlineTask(ctx)
	response := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, response.Success)
	artifactID, _ := response.Data["artifact_id"].(string)
	require.True(t, strings.HasPrefix(artifactID, "art_"))

	artifact, err := model.GetArtifactByPublicID(1, artifactID)
	require.NoError(t, err)
	require.Equal(t, task.TaskID, artifact.TaskID)
	require.Equal(t, model.ArtifactTypeImage, artifact.Type)
	require.Equal(t, "art_source", artifact.ParentPublicID)
}

func TestGetOnlineTaskKeepsAcceptedGenerationWhenStorageOvershoots(t *testing.T) {
	setupOnlineTaskControllerTestDB(t)
	baseDir := t.TempDir()
	restoreStore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(baseDir))
	t.Cleanup(restoreStore)
	prevLimit := operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 1
	t.Cleanup(func() {
		operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = prevLimit
	})
	token, err := gptimage.CacheImage([]byte("png-bytes"), "image/png")
	require.NoError(t, err)
	task := &model.Task{
		TaskID:   "task_image_edit_overshoot_demo",
		UserId:   1,
		Platform: constant.TaskPlatformGptImage,
		Action:   "image_edit",
		Status:   model.TaskStatusSuccess,
		Progress: "100%",
	}
	task.SetData(imageJobData{
		ProxyToken:       token,
		Model:            "gpt-image-2",
		SourceArtifactID: "art_source",
		SessionID:        "chat_demo",
	})
	require.NoError(t, model.DB.Create(task).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/tasks/"+task.TaskID, nil, 1)
	ctx.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	GetOnlineTask(ctx)
	response := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, response.Success)
	require.Equal(t, "success", response.Data["status"])
	artifactID, _ := response.Data["artifact_id"].(string)
	require.True(t, strings.HasPrefix(artifactID, "art_"))
	require.Greater(t, countRegularFiles(t, baseDir), 0)

	artifact, err := model.GetArtifactByPublicID(1, artifactID)
	require.NoError(t, err)
	require.Equal(t, model.ArtifactStatusReady, artifact.Status)
	require.Greater(t, artifact.SizeBytes, int64(1))

	reloaded, exists, err := model.GetByOnlyTaskId(task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)
}

func TestGetOnlineTaskReturnsUserScopedArtifact(t *testing.T) {
	setupOnlineTaskControllerTestDB(t)
	task := &model.Task{
		TaskID:    "task_online_demo",
		UserId:    1,
		Platform:  constant.TaskPlatform("presentation"),
		Action:    "presentation",
		Status:    model.TaskStatusSuccess,
		Progress:  "100%",
		UpdatedAt: 123,
	}
	require.NoError(t, model.DB.Create(task).Error)
	artifact, err := model.CreateArtifact(&model.Artifact{
		UserId:     1,
		TaskID:     task.TaskID,
		Type:       model.ArtifactTypePPTX,
		MimeType:   "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		Filename:   "demo.pptx",
		StorageKey: "1/art_demo/demo.pptx",
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/tasks/"+task.TaskID, nil, 1)
	ctx.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	GetOnlineTask(ctx)
	response := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, response.Success)
	require.Equal(t, "success", response.Data["status"])
	require.Equal(t, "presentation", response.Data["type"])
	require.Equal(t, artifact.PublicID, response.Data["artifact_id"])

	otherCtx, otherRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/tasks/"+task.TaskID, nil, 2)
	otherCtx.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	GetOnlineTask(otherCtx)
	other := decodeChatAPIResponse(t, otherRecorder.Body.Bytes())
	require.False(t, other.Success)
}

func TestTaskErrorFieldsSanitizesInternalFailureReason(t *testing.T) {
	code, message := taskErrorFields(&model.Task{
		Status:     model.TaskStatusFailure,
		FailReason: "storage failed: sk-secret internal stack trace",
	})
	require.Equal(t, "upstream_failed", code)
	require.Equal(t, "任务处理失败，请稍后重试。", message)
}

func TestTaskErrorFieldsAllowsPresentationActionableMessages(t *testing.T) {
	payload, err := common.Marshal(map[string]any{
		"error_code":    "artifact_too_large",
		"error_message": "您生成的演示文稿内容过于丰富，当前版本暂不支持超过 50MB 的文件。请尝试精简内容，或联系团队获取支持。",
	})
	require.NoError(t, err)
	code, message := taskErrorFields(&model.Task{
		Status: model.TaskStatusFailure,
		Data:   payload,
	})
	require.Equal(t, "artifact_too_large", code)
	require.Contains(t, message, "50MB")
}

func TestOnlineTaskRefundAllowedRequiresExplicitPreconsumeContext(t *testing.T) {
	require.False(t, onlineTaskRefundAllowed(&model.Task{}))
	require.False(t, onlineTaskRefundAllowed(&model.Task{
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{},
		},
	}))
	require.True(t, onlineTaskRefundAllowed(&model.Task{
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{PreConsumed: true},
		},
	}))
}

func TestOnlineExperiencePresentationCancelIsExplicitlyUnsupportedWithoutBillingMutation(t *testing.T) {
	setupOnlineTaskControllerTestDB(t)
	const quota = 20000
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", 1).Update("quota", 100000-quota).Error)
	input := service.PresentationJobInput{UserID: 1, Topic: "Background deck", SlideCount: 5}
	payload, err := common.Marshal(input)
	require.NoError(t, err)
	task := &model.Task{
		TaskID:   "task_presentation_cancel_unsupported",
		UserId:   1,
		Platform: constant.TaskPlatformPresentation,
		Action:   constant.PresentationActionCreate,
		Status:   model.TaskStatusQueued,
		Progress: "0%",
		Quota:    quota,
		PrivateData: model.TaskPrivateData{
			BillingSource: service.BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: service.PresentationBillingModelName,
				PerCallBilling:  true,
				PreConsumed:     true,
			},
		},
		Data: payload,
	}
	require.NoError(t, model.DB.Create(task).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/online/tasks/"+task.TaskID+"/cancel", nil, 1)
	ctx.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	CancelOnlineExperienceTask(ctx)
	require.Equal(t, http.StatusConflict, recorder.Code)
	var response struct {
		Success bool `json:"success"`
		Error   struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)
	require.Equal(t, "PRESENTATION_CANCEL_UNSUPPORTED", response.Error.Code)

	reloaded, exists, err := model.GetByTaskId(1, task.TaskID)
	require.NoError(t, err)
	require.True(t, exists)
	require.EqualValues(t, model.TaskStatusQueued, reloaded.Status)
	var owner model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", 1).First(&owner).Error)
	require.Equal(t, 100000-quota, owner.Quota)
}

func countRegularFiles(t *testing.T, root string) int {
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

func TestOnlineVideoUnknownResponseDoesNotRecommendResubmitting(t *testing.T) {
	response := onlineExperienceTaskResponse(&service.OnlineExperienceTaskSnapshot{
		Task:      &model.Task{TaskID: "unknown", Status: model.TaskStatusReconciling},
		Operation: &model.OnlineTaskOperation{Operation: constant.TaskActionText2Video, ErrorCode: "video_submission_unknown", ErrorMessage: "unsafe internal text"},
		Artifact:  &model.Artifact{Status: model.ArtifactStatusUploading},
	})
	// Not "unknown": the customer is told this is under review, and (below)
	// when the reservation comes back.
	require.Equal(t, "reconciling", response.Status)
	require.Equal(t, "video_submission_unknown", response.ErrorCode)
	require.Equal(t, "视频提交结果正在核对，请勿重复提交。", response.ErrorMessage)
	require.NotContains(t, response.ErrorMessage, "unsafe")
	require.Zero(t, response.ReconcileDeadline, "no deadline is promised when the deployment does not expire submissions")

	// The deadline is only shown where the sweep can enforce it.
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "1800")
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	timed := onlineExperienceTaskResponse(&service.OnlineExperienceTaskSnapshot{
		Task:      &model.Task{TaskID: "unknown", Status: model.TaskStatusReconciling, SubmitTime: 1000},
		Operation: &model.OnlineTaskOperation{Operation: constant.TaskActionText2Video, ErrorCode: "video_submission_unknown"},
		Artifact:  &model.Artifact{Status: model.ArtifactStatusUploading},
	})
	require.Equal(t, "reconciling", timed.Status)
	require.Equal(t, int64(2800), timed.ReconcileDeadline)

	// Once the deadline closes the task, the card must stop asking the customer
	// to wait — even if the refund's projection onto the operation row never
	// landed, which is why the copy is derived from the task's own state.
	refunded := onlineExperienceTaskResponse(&service.OnlineExperienceTaskSnapshot{
		Task:      &model.Task{TaskID: "refunded", Status: model.TaskStatusFailure, FailReason: "deadline expired"},
		Operation: &model.OnlineTaskOperation{Operation: constant.TaskActionText2Video, ErrorCode: "video_submission_unknown", ErrorMessage: "unsafe internal text"},
		Artifact:  &model.Artifact{Status: model.ArtifactStatusUploading},
	})
	require.Equal(t, "failure", refunded.Status)
	require.Equal(t, "video_reconcile_refunded", refunded.ErrorCode)
	require.Equal(t, "供应商未在核对期限内确认受理，已全额退款。", refunded.ErrorMessage)
	require.Zero(t, refunded.ReconcileDeadline)
}

func TestArchivePendingIsNotReportedAsGenerationFailure(t *testing.T) {
	require.Equal(t, "视频已生成，正在保存作品，请稍后查看。", safeOnlineTaskErrorMessage("archive_pending", "internal upload error sk-secret"))
}

func TestOnlineVideoDeadlineUsesCurrentAttempt(t *testing.T) {
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "60")
	snapshot := &service.OnlineExperienceTaskSnapshot{Task: &model.Task{TaskID: "attempt", Status: model.TaskStatusSubmitting, SubmitTime: 1000, PrivateData: model.TaskPrivateData{VideoSubmitAttempt: 1, VideoSubmissionID: "sub", VideoDispatchStarted: true, VideoDispatchStartedAt: 9000}}, Operation: &model.OnlineTaskOperation{Operation: constant.TaskActionText2Video}, Artifact: &model.Artifact{Status: model.ArtifactStatusUploading}}
	require.Equal(t, int64(9060), onlineExperienceTaskResponse(snapshot).ReconcileDeadline)
	snapshot.Task.PrivateData.VideoFaceRejection = "InputImageSensitiveContentDetected.PrivacyInformation"
	require.Zero(t, onlineExperienceTaskResponse(snapshot).ReconcileDeadline)
	snapshot.Task.PrivateData.VideoFaceRejection = ""
	snapshot.Task.PrivateData.UpstreamTaskID = "cgt-live"
	require.Zero(t, onlineExperienceTaskResponse(snapshot).ReconcileDeadline)
}

func TestBeefTVOnlineTaskFailureCopyLeavesOperationUnchanged(t *testing.T) {
	raw := "当前没有可用的生图渠道，请稍后重试。"
	snapshot := &service.OnlineExperienceTaskSnapshot{
		Task:      &model.Task{Status: model.TaskStatusFailure, ChannelId: 445},
		Operation: &model.OnlineTaskOperation{ErrorCode: "channel_unavailable", ErrorMessage: raw},
		Artifact:  &model.Artifact{},
	}
	for _, brand := range []string{"beeftv", ""} {
		c, _ := newAuthenticatedContext(t, http.MethodGet, "https://beeftv.app/api/online/task", nil, 1)
		c.Set("site_brand", brand)
		response := onlineExperienceTaskResponseForSite(c, snapshot)
		require.Equal(t, "channel_unavailable", response.ErrorCode)
		if brand == "beeftv" {
			require.Equal(t, "图片服务暂时无法使用，请稍后重试。", response.ErrorMessage)
		} else {
			require.Equal(t, raw, response.ErrorMessage)
		}
		require.Equal(t, raw, snapshot.Operation.ErrorMessage)
	}
}
