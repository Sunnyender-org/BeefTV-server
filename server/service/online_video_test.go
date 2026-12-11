package service

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPrepareOnlineExperienceVideoQuoteUsesCatalogCost(t *testing.T) {
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID = "online-ws-video"
	spec.SourceGroup = "member"
	spec.Pricing = ratio_setting.VideoPricing{
		Mode:                "combined_seconds",
		MinReferenceSeconds: 4,
		Rates:               map[string]ratio_setting.VideoRate{"720p": {Output: 0.02, Input: 0.01}, "1080p": {Output: 0.04, Input: 0.02}},
	}
	seconds := 4
	resolution := "720p"
	result, err := PrepareOnlineExperienceVideoQuote(dto.OnlineExperienceTaskSubmitRequest{
		Operation:  constant.TaskActionText2Video,
		Model:      spec.ID,
		Seconds:    &seconds,
		Resolution: &resolution,
	}, spec)
	require.NoError(t, err)
	require.Equal(t, int64(common.QuotaFromFloat(0.08*common.QuotaPerUnit)), result.EstimatedQuota)
	require.False(t, result.Approximate)
	require.Equal(t, "720p", result.Breakdown.Resolution)
	require.Equal(t, 4, result.Breakdown.Seconds)
	require.Zero(t, result.Breakdown.ReferenceImageCount)
}

func TestPrepareOnlineExperienceVideoQuoteEstimatesTokenModeFromOfficialSeconds(t *testing.T) {
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID = "online-ws-token-video"
	spec.Pricing = ratio_setting.VideoPricing{
		Mode:           "tokens",
		ReferenceImage: 0,
		Rates:          map[string]ratio_setting.VideoRate{"720p": {Output: 46, Input: 28}, "1080p": {Output: 51, Input: 31}},
	}
	seconds := 4
	resolution := "720p"
	result, err := PrepareOnlineExperienceVideoQuote(dto.OnlineExperienceTaskSubmitRequest{
		Operation:  constant.TaskActionText2Video,
		Model:      spec.ID,
		Seconds:    &seconds,
		Resolution: &resolution,
	}, spec)
	require.NoError(t, err)
	require.True(t, result.Approximate)
	perSecond := model.OfficialVideoSecondCNY(46, "720p")
	require.NotNil(t, perSecond)
	require.Equal(t, int64(common.QuotaFromFloat(*perSecond*4*common.QuotaPerUnit)), result.EstimatedQuota)
	require.Equal(t, 4, result.Breakdown.Seconds)
	require.Equal(t, "720p", result.Breakdown.Resolution)
}

func TestPrepareOnlineExperienceVideoQuoteRejectsUnsupportedParamsAndTokenMode(t *testing.T) {
	spec := ratio_setting.VideoTemplate("seedance")
	spec.Pricing = ratio_setting.VideoPricing{
		Mode:                "combined_seconds",
		MinReferenceSeconds: 4,
		Rates:               map[string]ratio_setting.VideoRate{"720p": {Output: 0.02, Input: 0.01}, "1080p": {Output: 0.04, Input: 0.02}},
	}
	seconds := 4
	badResolution := "480p"
	_, err := PrepareOnlineExperienceVideoQuote(dto.OnlineExperienceTaskSubmitRequest{
		Operation:  constant.TaskActionText2Video,
		Seconds:    &seconds,
		Resolution: &badResolution,
	}, spec)
	require.ErrorIs(t, err, ErrOnlineExperienceVideoParamsUnsupported)

	spec.Pricing.Mode = "tokens"
	spec.Pricing.ReferenceImage = 0
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{}
	resolution := "720p"
	_, err = PrepareOnlineExperienceVideoQuote(dto.OnlineExperienceTaskSubmitRequest{
		Operation:  constant.TaskActionText2Video,
		Seconds:    &seconds,
		Resolution: &resolution,
	}, spec)
	require.ErrorIs(t, err, ErrOnlineExperienceVideoEstimateUnavailable)

	spec.Resolutions = append(spec.Resolutions, "2k", "8k")
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"720p": {Output: 46, Input: 28}, "2k": {Output: 21, Input: 13}, "8k": {Output: 80, Input: 40}}
	res2k := "2k"
	quote2k, err := PrepareOnlineExperienceVideoQuote(dto.OnlineExperienceTaskSubmitRequest{
		Operation:  constant.TaskActionText2Video,
		Seconds:    &seconds,
		Resolution: &res2k,
	}, spec)
	require.NoError(t, err)
	perSecond2k := model.OfficialVideoSecondCNY(21, "2k")
	require.NotNil(t, perSecond2k)
	require.Equal(t, int64(common.QuotaFromFloat(*perSecond2k*4*common.QuotaPerUnit)), quote2k.EstimatedQuota)

	unknown := "8k"
	_, err = PrepareOnlineExperienceVideoQuote(dto.OnlineExperienceTaskSubmitRequest{
		Operation:  constant.TaskActionText2Video,
		Seconds:    &seconds,
		Resolution: &unknown,
	}, spec)
	require.ErrorIs(t, err, ErrOnlineExperienceVideoEstimateUnavailable)
}

func TestSubmitOnlineExperienceVideoTaskDoesNotReserveLedger(t *testing.T) {
	db := setupOnlineExperienceVideoSubmitDB(t)
	user := &model.User{
		Username: "online-video-submit",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		Group:    "member",
		Quota:    5_000_000,
		Setting:  `{"billing_preference":"wallet_only"}`,
	}
	require.NoError(t, db.Create(user).Error)
	group := "member"
	seconds := 4
	resolution := "720p"
	result, err := SubmitOnlineExperienceVideoTask(OnlineExperienceVideoSubmitCommand{
		UserID:         user.Id,
		IdempotencyKey: "video-persist-key-0001",
		Request: dto.OnlineExperienceTaskSubmitRequest{
			Operation:  constant.TaskActionText2Video,
			Model:      "online-ws-video",
			Group:      &group,
			Prompt:     "a silent clip",
			Seconds:    &seconds,
			Resolution: &resolution,
		},
		Platform:  constant.TaskPlatform("1"),
		ChannelID: 9,
	})
	require.NoError(t, err)
	require.False(t, result.Replayed)
	require.Equal(t, model.OnlineTaskDispatchPhaseVideoReady, result.Operation.DispatchPhase)
	require.Equal(t, model.ArtifactTypeVideo, result.Artifact.Type)
	require.Zero(t, result.Ledger.ReservedQuota)
	require.Zero(t, result.Ledger.ActualQuota)
	require.Equal(t, model.OnlineTaskBillingStateSettled, result.Ledger.State)
	var userReloaded model.User
	require.NoError(t, db.Select("quota").First(&userReloaded, user.Id).Error)
	require.Equal(t, 5_000_000, userReloaded.Quota)

	replay, err := SubmitOnlineExperienceVideoTask(OnlineExperienceVideoSubmitCommand{
		UserID:         user.Id,
		IdempotencyKey: "video-persist-key-0001",
		Request: dto.OnlineExperienceTaskSubmitRequest{
			Operation:  constant.TaskActionText2Video,
			Model:      "online-ws-video",
			Group:      &group,
			Prompt:     "a silent clip",
			Seconds:    &seconds,
			Resolution: &resolution,
		},
	})
	require.NoError(t, err)
	require.True(t, replay.Replayed)
	require.Equal(t, result.Task.TaskID, replay.Task.TaskID)

	_, err = SubmitOnlineExperienceVideoTask(OnlineExperienceVideoSubmitCommand{
		UserID:         user.Id,
		IdempotencyKey: "video-persist-key-0001",
		Request: dto.OnlineExperienceTaskSubmitRequest{
			Operation:  constant.TaskActionText2Video,
			Model:      "online-ws-video",
			Group:      &group,
			Prompt:     "a different prompt",
			Seconds:    &seconds,
			Resolution: &resolution,
		},
	})
	require.ErrorIs(t, err, ErrOnlineExperienceIdempotencyConflict)
}

func setupOnlineExperienceVideoSubmitDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB := model.DB
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Task{},
		&model.Artifact{},
		&model.OnlineTaskOperation{},
		&model.OnlineTaskPayload{},
		&model.OnlineTaskBillingLedger{},
		&model.VideoSubmission{},
		&model.VideoSubmitPlan{},
	))
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestOnlineVideoQuoteRejectsUnsentReferenceVideoDuration(t *testing.T) {
	spec := ratio_setting.VideoTemplate("seedance")
	spec.Pricing = ratio_setting.VideoPricing{Mode: "combined_seconds", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 0.02, Input: 0.01}}}
	_, err := PrepareOnlineExperienceVideoQuote(dto.OnlineExperienceTaskSubmitRequest{Operation: constant.TaskActionText2Video, InputSeconds: common.GetPointer(4)}, spec)
	require.ErrorIs(t, err, ErrOnlineExperienceVideoParamsUnsupported)
}

func TestOnlineVideoQuoteUnpricedRateIsNotFree(t *testing.T) {
	spec := ratio_setting.VideoTemplate("seedance")
	spec.Pricing = ratio_setting.VideoPricing{Mode: "combined_seconds", Rates: map[string]ratio_setting.VideoRate{"720p": {}}}
	_, err := PrepareOnlineExperienceVideoQuote(dto.OnlineExperienceTaskSubmitRequest{Operation: constant.TaskActionText2Video}, spec)
	require.ErrorIs(t, err, ErrOnlineExperienceVideoEstimateUnavailable)
}

func TestOnlineVideoArchiveRetryKeepsReservationAndRecovers(t *testing.T) {
	db := setupOnlineExperienceVideoSubmitDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "archive-retry"}).Error)
	restore := SetArtifactObjectStoreForTest(NewLocalObjectStore(t.TempDir()))
	defer restore()
	artifact, err := model.CreateArtifact(&model.Artifact{UserId: 1, TaskID: "archive-task", Type: model.ArtifactTypeVideo, Status: model.ArtifactStatusUploading, SizeBytes: 1000, StorageKey: "1/retry/result"})
	require.NoError(t, err)
	op := &model.OnlineTaskOperation{UserId: 1, TaskID: "archive-task", ArtifactPublicID: artifact.PublicID, Operation: constant.TaskActionText2Video, IdempotencyKeyHash: "archive-retry", RequestHash: "archive-retry"}
	require.NoError(t, db.Create(op).Error)
	task := &model.Task{UserId: 1, TaskID: "archive-task", Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{ResultURL: "data:text/plain;base64,YWJj"}}
	snapshot := &OnlineExperienceTaskSnapshot{Task: task, Artifact: artifact, Operation: op}
	require.Error(t, archiveOnlineExperienceVideoImpl(context.Background(), snapshot))
	fresh, err := model.GetArtifactByPublicID(1, artifact.PublicID)
	require.NoError(t, err)
	require.Equal(t, model.ArtifactStatusUploading, fresh.Status)
	require.EqualValues(t, 1000, fresh.SizeBytes)
	// Recover an old failed placeholder as well as the new reserved state.
	_, err = model.UpdateArtifact(1, artifact.PublicID, map[string]any{"status": model.ArtifactStatusFailed})
	require.NoError(t, err)
	task.PrivateData.ResultURL = "data:video/mp4;base64,YWJj"
	require.NoError(t, archiveOnlineExperienceVideoImpl(context.Background(), snapshot))
	fresh, err = model.GetArtifactByPublicID(1, artifact.PublicID)
	require.NoError(t, err)
	require.Equal(t, model.ArtifactStatusReady, fresh.Status)
	require.EqualValues(t, 3, fresh.SizeBytes)
	require.NoError(t, model.DeleteArtifact(1, artifact.PublicID))
	// A stale archive caller cannot resurrect a user-deleted result.
	require.Error(t, archiveOnlineExperienceVideoImpl(context.Background(), snapshot))
	fresh, err = model.GetArtifactByPublicID(1, artifact.PublicID)
	require.Error(t, err)
}
