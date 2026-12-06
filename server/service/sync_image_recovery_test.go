package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDurableImageCompletedReadFailureKeepsOriginalTask(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	WriteDurableImagePending(c, &model.Task{TaskID: "original-image", Status: model.TaskStatusSuccess})
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Contains(t, w.Body.String(), `"code":"image_result_unavailable"`)
	require.NotContains(t, w.Body.String(), "image_submission_pending")
	require.Equal(t, "false", w.Header().Get("x-should-retry"))
	require.Equal(t, "original-image", w.Header().Get("X-Image-Job-Id"))
	require.Equal(t, "/v1/images/jobs/original-image", w.Header().Get("Location"))
}

type closeFailImageStore struct{ ObjectStore }

type closeFailImageReader struct{ io.ReadCloser }

func (r closeFailImageReader) Close() error {
	if err := r.ReadCloser.Close(); err != nil {
		return err
	}
	return errors.New("synthetic result readback close failure")
}

func (s closeFailImageStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	reader, metadata, err := s.ObjectStore.Get(ctx, key)
	if err != nil {
		return nil, metadata, err
	}
	return closeFailImageReader{reader}, metadata, nil
}

func TestDurableImageReadbackCloseFailurePreservesReservation(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	t.Cleanup(SetArtifactObjectStoreForTest(closeFailImageStore{GetArtifactObjectStore()}))
	body, err := common.Marshal(dto.ImageResponse{Data: []dto.ImageData{{B64Json: base64.StdEncoding.EncodeToString(testSyncImagePNG(t))}}})
	require.NoError(t, err)
	require.ErrorContains(t, CompleteSyncImage(context.Background(), task, body), "readback mismatch")
	current := readTask(t, task.ID)
	require.EqualValues(t, model.TaskStatusInProgress, current.Status)
	require.Empty(t, current.PrivateData.ResultObjectKey)
	require.Empty(t, current.PrivateData.BillingState)
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
}

func TestDurableImagePreservesSubscriptionSplitAndPool(t *testing.T) {
	for _, pooled := range []bool{false, true} {
		for _, failed := range []bool{false, true} {
			t.Run(fmt.Sprintf("pool=%t/failure=%t", pooled, failed), func(t *testing.T) {
				task := seedRecoverableImage(t, model.WalletMarketDomestic)
				require.NoError(t, model.EnsureSQLiteSubscriptionTables())
				require.NoError(t, model.DB.AutoMigrate(&model.BillingReservation{}, &model.BillingReservationAllocation{}))
				t.Cleanup(func() {
					for _, row := range []any{&model.BillingReservationAllocation{}, &model.BillingReservation{}, &model.UserSubscription{}, &model.SubscriptionPlan{}} {
						require.NoError(t, model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(row).Error)
					}
				})
				require.NoError(t, model.DB.Delete(task).Error)
				require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", task.UserId).Update("quota", 10000).Error)
				require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", task.PrivateData.TokenId).Updates(map[string]any{"remain_quota": 10000, "used_quota": 0, "status": common.TokenStatusEnabled, "expired_time": -1}).Error)
				planID := mcCreateDailyPlan(t, 2000)
				subID := mcCreateActiveSub(t, task.UserId, planID, 2000, 0, time.Now().Unix()+3600)
				task.ID, task.TaskID = 0, model.GenerateTaskID()
				task.Quota = 6000
				task.PrivateData.ImageRecovery.OutputCount = 2
				task.PrivateData.UpstreamTaskID = ""
				_, err := model.ReserveImageTask(context.Background(), task, "", "subscription_first", "expires_first", time.Now().UnixMilli(), model.ImageFundingPolicy{Pooled: pooled, Composite: !pooled})
				require.NoError(t, err)
				require.Equal(t, "composite", task.PrivateData.BillingSource)
				require.EqualValues(t, 2000, mcSub(t, subID).AmountUsed)
				require.Equal(t, 6000, getUserQuota(t, task.UserId))
				require.Equal(t, 4000, getTokenRemainQuota(t, task.PrivateData.TokenId))
				if failed {
					failure := types.NewError(errors.New("synthetic authoritative failure"), types.ErrorCodeBadResponse)
					require.NoError(t, FailSyncImage(context.Background(), task, failure))
					require.NoError(t, FailSyncImage(context.Background(), task, failure))
					require.Zero(t, mcSub(t, subID).AmountUsed)
					require.Equal(t, 10000, getUserQuota(t, task.UserId))
					require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
				} else {
					body, err := common.Marshal(dto.ImageResponse{Data: []dto.ImageData{{B64Json: base64.StdEncoding.EncodeToString(testSyncImagePNG(t))}}})
					require.NoError(t, err)
					require.NoError(t, CompleteSyncImage(context.Background(), task, body))
					require.NoError(t, CompleteSyncImage(context.Background(), task, body))
					require.EqualValues(t, 2000, mcSub(t, subID).AmountUsed)
					require.Equal(t, 9000, getUserQuota(t, task.UserId))
					require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
				}
			})
		}
	}
}

func TestDurableImageReadPreservesMetadataAndUsesManagedBytes(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	png := testSyncImagePNG(t)
	body, err := common.Marshal(map[string]any{"data": []dto.ImageData{{B64Json: base64.StdEncoding.EncodeToString(png)}}, "task_id": "original-provider-task", "request_id": "original-provider-request"})
	require.NoError(t, err)
	require.NoError(t, CompleteSyncImage(context.Background(), task, body))
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x31), nil)
	require.NoError(t, err)
	store := NewInMemoryObjectStore()
	t.Cleanup(SetImageDeliveryForTest(NewImageDeliveryForTest(ImageDeliveryTestConfig{Mode: ImageDeliveryModeR2Redirect, Store: store, Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid"})))
	oldBase := system_setting.ServerAddress
	system_setting.ServerAddress = "https://api.example.invalid"
	t.Cleanup(func() { system_setting.ServerAddress = oldBase })
	result, err := ReadDurableImageResult(context.Background(), task, "url")
	require.NoError(t, err)
	require.Contains(t, string(result), "https://api.example.invalid/v1/images/proxy?t=")
	require.Contains(t, string(result), `"task_id":"original-provider-task"`)
	require.Equal(t, 1, store.PutCalls)
	inline, err := ReadDurableImageResult(context.Background(), task, "b64_json")
	require.NoError(t, err)
	require.Contains(t, string(inline), base64.StdEncoding.EncodeToString(png))
	require.Contains(t, string(inline), `"request_id":"original-provider-request"`)
	require.NotContains(t, string(inline), `"url"`)
}

func seedRecoverableImage(t *testing.T, market string) *model.Task {
	task := seedAtomicBillingTask(t, market)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoPoll{}, &model.VideoPollChannel{}, &model.Artifact{}, &model.ImageSubmission{}))
	for _, row := range []any{&model.VideoPoll{}, &model.VideoPollChannel{}, &model.ImageSubmission{}} {
		require.NoError(t, model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(row).Error)
	}
	restore := SetArtifactObjectStoreForTest(NewLocalObjectStore(t.TempDir()))
	t.Cleanup(restore)
	task.Platform = constant.TaskPlatformSyncImage
	task.PrivateData.UpstreamTaskID = "original-provider-task"
	price := NewOnlineExperienceTaskPricingSnapshot(types.PriceData{UsePrice: true, ModelPrice: 3000 / common.QuotaPerUnit, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}, OtherRatios: map[string]float64{"n": 1}})
	encoded, err := common.Marshal(price)
	require.NoError(t, err)
	task.PrivateData.ImageRecovery = &model.ImageRecovery{OutputCount: 1, Pricing: string(encoded), RequestID: "original-request"}
	require.NoError(t, task.Update())
	return task
}

func TestDurableImageRecoveryQueryFailureThenLateSuccessSettlesOnce(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketGlobal)
	old := ResumeSyncImage
	t.Cleanup(func() { ResumeSyncImage = old })
	calls := 0
	png := testSyncImagePNG(t)
	body, err := common.Marshal(dto.ImageResponse{Created: time.Now().Unix(), Data: []dto.ImageData{{B64Json: base64.StdEncoding.EncodeToString(png)}}})
	require.NoError(t, err)
	ResumeSyncImage = func(context.Context, *model.Task, *model.Channel) ([]byte, *types.NewAPIError, error) {
		calls++
		if calls == 1 {
			return nil, nil, errors.New("query interrupted")
		}
		return body, nil, nil
	}
	require.Error(t, PollSyncImage(context.Background(), task, &model.Channel{}))
	require.EqualValues(t, model.TaskStatusInProgress, readTask(t, task.ID).Status)
	require.Equal(t, 7000, atomicWalletQuota(t, task, model.WalletMarketGlobal))
	// A new Task copy represents another worker after process restart.
	restarted := readTask(t, task.ID)
	require.NoError(t, PollSyncImage(context.Background(), restarted, &model.Channel{}))
	require.NoError(t, PollSyncImage(context.Background(), restarted, &model.Channel{}))
	require.EqualValues(t, model.TaskStatusSuccess, readTask(t, task.ID).Status)
	require.Equal(t, model.TaskBillingSettled, readTask(t, task.ID).PrivateData.BillingState)
	require.Equal(t, 7000, atomicWalletQuota(t, task, model.WalletMarketGlobal))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
	result, err := ReadDurableImageResult(context.Background(), restarted, "b64_json")
	require.NoError(t, err)
	require.Contains(t, string(result), base64.StdEncoding.EncodeToString(png))
}

func TestDurableImageFailureRefundsOriginalMarketOnce(t *testing.T) {
	for _, market := range []string{model.WalletMarketDomestic, model.WalletMarketGlobal, model.WalletMarketEnterprise} {
		t.Run(market, func(t *testing.T) {
			task := seedRecoverableImage(t, market)
			failure := types.NewErrorWithStatusCode(errors.New("图片未通过内容审核。"), types.ErrorCodeBadResponse, 422)
			require.NoError(t, FailSyncImage(context.Background(), task, failure))
			require.NoError(t, FailSyncImage(context.Background(), task, failure))
			require.Equal(t, 10000, atomicWalletQuota(t, task, market))
			require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
			require.Equal(t, model.TaskBillingRefunded, readTask(t, task.ID).PrivateData.BillingState)
		})
	}
}

func TestDurableImageMissingIdentityAndStorageFailurePreserveReservation(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	task.PrivateData.UpstreamTaskID = ""
	require.ErrorContains(t, PollSyncImage(context.Background(), task, &model.Channel{}), "reconciliation")
	badBody := []byte(`{"data":[{"b64_json":"not-an-image"}]}`)
	require.Error(t, CompleteSyncImage(context.Background(), task, badBody))
	require.EqualValues(t, model.TaskStatusInProgress, readTask(t, task.ID).Status)
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Empty(t, readTask(t, task.ID).PrivateData.BillingState)
}

func TestDurableImageReservationIsAtomicWithReplayClaimAndPoll(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.Delete(task).Error)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", task.UserId).Update("quota", 10000).Error)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", task.PrivateData.TokenId).Updates(map[string]any{"remain_quota": 10000, "used_quota": 0, "status": common.TokenStatusEnabled, "expired_time": -1}).Error)
	claim := model.ImageSubmission{ID: "durable-reservation-claim", OwnerNonce: "owner", RequestHash: "synthetic"}
	require.NoError(t, model.DB.Create(&claim).Error)
	task.ID = 0
	task.TaskID = model.GenerateTaskID()
	task.PrivateData.UpstreamTaskID = ""
	callback := "test:image-poll-create-failure"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "video_polls" {
			tx.AddError(errors.New("injected scheduling failure"))
		}
	}))
	_, err := model.ReserveImageTask(context.Background(), task, claim.ID, "wallet_only", "", time.Now().Add(time.Minute).UnixMilli())
	require.ErrorContains(t, err, "injected")
	require.NoError(t, model.DB.Callback().Create().Remove(callback))
	require.Equal(t, 10000, getUserQuota(t, task.UserId))
	require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
	require.NoError(t, model.DB.First(&claim, "id = ?", claim.ID).Error)
	require.Empty(t, claim.TaskID)
	task.ID = 0
	poll, err := model.ReserveImageTask(context.Background(), task, claim.ID, "wallet_only", "", time.Now().Add(time.Minute).UnixMilli())
	require.NoError(t, err)
	require.Equal(t, task.ID, poll.TaskID)
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
	duplicate := *task
	duplicate.ID = 0
	duplicate.TaskID = model.GenerateTaskID()
	_, err = model.ReserveImageTask(context.Background(), &duplicate, claim.ID, "wallet_only", "", time.Now().Add(time.Minute).UnixMilli())
	require.Error(t, err)
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
	require.NoError(t, model.DB.First(&claim, "id = ?", claim.ID).Error)
	require.Equal(t, task.TaskID, claim.TaskID)
}

func TestDurableImageMissingAcceptanceKeepsPollAndReservation(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	require.NoError(t, model.DB.Where("1=1").Delete(&model.VideoPoll{}).Error)
	require.NoError(t, model.DB.Where("1=1").Delete(&model.VideoPollChannel{}).Error)
	task.PrivateData.UpstreamTaskID = ""
	task.Status = model.TaskStatusSubmitting
	require.NoError(t, task.Update())
	require.NoError(t, model.DB.Create(&model.VideoPoll{TaskID: task.ID, ChannelID: task.ChannelId, Active: true}).Error)
	old := ResumeSyncImage
	t.Cleanup(func() { ResumeSyncImage = old })
	calls := 0
	ResumeSyncImage = func(context.Context, *model.Task, *model.Channel) ([]byte, *types.NewAPIError, error) {
		calls++
		return nil, nil, errors.New("must not query without accepted identity")
	}
	job, err := model.ClaimVideoPoll(context.Background(), task.ChannelId, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, job)
	executeVideoPoll(context.Background(), videoPollConfig{Interval: time.Second, Timeout: time.Second}, *job)
	require.Equal(t, 0, calls)
	require.EqualValues(t, model.TaskStatusSubmitting, readTask(t, task.ID).Status)
	require.Empty(t, readTask(t, task.ID).PrivateData.BillingState)
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
	var scheduled model.VideoPoll
	require.NoError(t, model.DB.First(&scheduled, "task_id = ?", task.ID).Error)
	require.True(t, scheduled.Active)
	require.Greater(t, scheduled.NextPollAt, time.Now().UnixMilli())
	require.Zero(t, scheduled.LeaseUntil)
}

func TestDurableImageTerminalLogRetriesWithoutRebilling(t *testing.T) {
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	originalLogDB := model.LOG_DB
	t.Cleanup(func() { model.LOG_DB = originalLogDB })
	png := testSyncImagePNG(t)
	body, err := common.Marshal(dto.ImageResponse{Data: []dto.ImageData{{B64Json: base64.StdEncoding.EncodeToString(png)}}})
	require.NoError(t, err)
	model.LOG_DB = nil
	require.NoError(t, CompleteSyncImage(context.Background(), task, body))
	require.EqualValues(t, model.TaskStatusSuccess, task.Status)
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Error(t, PublishSyncImageBillingLog(context.Background(), task))
	model.LOG_DB = originalLogDB
	require.NoError(t, PublishSyncImageBillingLog(context.Background(), task))
	require.NoError(t, PublishSyncImageBillingLog(context.Background(), task))
	require.EqualValues(t, 1, countLogs(t))
	for attempt := 0; attempt < 2; attempt++ {
		logs, total, err := model.GetUserLogs(task.UserId, model.LogTypeConsume, 0, 0, "", "", 0, 100, "", "", true, task.PrivateData.WalletMarket)
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		require.Len(t, logs, 1)
		require.Equal(t, 3000, logs[0].Quota)
	}

	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
}

func TestDurableImageChannelDirectModeSkipsCOSTransferAndProjectsDirect(t *testing.T) {
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	task.PrivateData.DirectImageDelivery = true
	task.PrivateData.ImageRecovery.MediaProtocol = constant.ManagedMediaProtocolV1
	task.PrivateData.ImageRecovery.ResultFormat = "url"
	require.NoError(t, task.Update())

	const vodURL = "https://store.vod-qcloud.com/vod-og/direct-output.png?sign=ok"
	body, err := common.Marshal(map[string]any{
		"data":       []map[string]string{{"url": vodURL}},
		"task_id":    "vod-direct-task",
		"request_id": "vod-direct-req",
	})
	require.NoError(t, err)
	// No COS transfer store or HTTP server is configured: completing without error proves COS image transfer was skipped.
	require.NoError(t, CompleteSyncImage(context.Background(), task, body))

	persisted := readTask(t, task.ID)
	require.EqualValues(t, model.TaskStatusSuccess, persisted.Status)
	require.Equal(t, model.TaskBillingSettled, persisted.PrivateData.BillingState)
	require.Equal(t, 7000, getUserQuota(t, task.UserId))

	got, err := ReadDurableImageResult(context.Background(), persisted, "url")
	require.NoError(t, err)
	require.Contains(t, string(got), vodURL)
	require.Contains(t, string(got), `"task_id":"vod-direct-task"`)

	// ManagedMediaProtocolV1 forces url format even if caller passed b64_json; non-managed rejects b64_json on a direct-only receipt.
	nonManaged := *persisted
	nonManagedRecovery := *persisted.PrivateData.ImageRecovery
	nonManagedRecovery.MediaProtocol = ""
	nonManaged.PrivateData.ImageRecovery = &nonManagedRecovery
	_, err = ReadDurableImageResult(context.Background(), &nonManaged, "b64_json")
	require.Error(t, err)

	// Managed /v1/media/tasks projection also resolves the durable direct VOD receipt cleanly.
	caller := MediaTaskCaller{UserID: persisted.UserId, TokenID: persisted.PrivateData.TokenId, Market: persisted.PrivateData.WalletMarket}
	sub := model.ImageSubmission{
		ID:            ImageSubmissionIdentity(caller, "vod-direct-ref"),
		OwnerNonce:    "owner",
		RequestHash:   "hash",
		RequestID:     persisted.PrivateData.ImageRecovery.RequestID,
		TaskID:        persisted.TaskID,
		MediaProtocol: ManagedMediaProtocolV1,
		CreatedAt:     time.Now().Unix(),
		ResponseCode:  200,
		ResponseType:  "application/json",
	}
	require.NoError(t, model.DB.Create(&sub).Error)

	projected, err := ResolveManagedImageTask(context.Background(), caller, "vod-direct-ref")
	require.NoError(t, err)
	require.Equal(t, "completed", projected.Status)
	require.Nil(t, projected.Error)
	require.Len(t, projected.Outputs, 1)
	require.Equal(t, "image", projected.Outputs[0].Kind)
	require.Equal(t, vodURL, projected.Outputs[0].URL)
	require.Equal(t, `"direct"`, string(projected.Metadata["delivery"]))
}
