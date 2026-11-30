package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupSyncImageTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prev := model.DB
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Artifact{}, &model.ImageSubmission{}))
	restore := SetArtifactObjectStoreForTest(NewLocalObjectStore(t.TempDir()))
	t.Cleanup(func() {
		restore()
		model.DB = prev
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func testSyncImagePNG(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	require.NoError(t, png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	return buffer.Bytes()
}

func syncImageRelayInfo() *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		UserId:          7,
		UsingGroup:      "default",
		OriginModelName: "gpt-image-2.5-flare",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:         3,
			UpstreamModelName: "gpt-image-2.5",
		},
	}
}

func TestRecordSyncImageTaskKeepsAuditCopyAndMirrorsQuota(t *testing.T) {
	db := setupSyncImageTestDB(t)
	imageBytes := testSyncImagePNG(t)
	body, err := common.Marshal(map[string]any{
		"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(imageBytes)}},
	})
	require.NoError(t, err)

	RecordSyncImageTask(syncImageRelayInfo(), SyncImageTaskResult{
		Action:       constant.GptImageActionGenerate,
		UpstreamBody: body,
		Quota:        12345,
	})

	var task model.Task
	require.NoError(t, db.Where("platform = ?", string(constant.TaskPlatformSyncImage)).First(&task).Error)
	require.Equal(t, model.TaskStatusSuccess, string(task.Status))
	require.Equal(t, "100%", task.Progress)
	require.Equal(t, 12345, task.Quota, "the row mirrors the quota the consume log recorded")
	require.Equal(t, "gpt-image-2.5-flare", task.Properties.OriginModelName)
	require.Equal(t, 7, task.UserId)
	require.Empty(t, task.PrivateData.Key, "a terminal row never persists the channel credential")

	var artifacts []model.Artifact
	require.NoError(t, db.Where("task_id = ?", task.TaskID).Find(&artifacts).Error)
	require.Len(t, artifacts, 1)
	artifact := artifacts[0]
	require.Equal(t, model.ArtifactStatusReady, artifact.Status)
	require.Equal(t, model.ArtifactTypeImage, artifact.Type)
	require.Equal(t, "image/png", artifact.MimeType)
	require.Equal(t, model.ArtifactStorageLaneTransientImage, artifact.StorageLane)
	require.Equal(t, int64(len(imageBytes)), artifact.SizeBytes)
	require.True(t, strings.HasSuffix(artifact.Filename, ".png"))

	reader, _, err := GetArtifactObjectStore().Get(context.Background(), artifact.StorageKey)
	require.NoError(t, err)
	defer reader.Close()
	stored, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, imageBytes, stored)
}

func TestRecordSyncImageTaskRecordsFailureWithoutAuditCopy(t *testing.T) {
	db := setupSyncImageTestDB(t)

	RecordSyncImageTask(syncImageRelayInfo(), SyncImageTaskResult{
		Action: constant.GptImageActionEdit,
		Err:    types.NewErrorWithStatusCode(errors.New("upstream rejected the reference image"), types.ErrorCodeBadResponse, 400),
		Quota:  0,
	})

	var task model.Task
	require.NoError(t, db.Where("platform = ?", string(constant.TaskPlatformSyncImage)).First(&task).Error)
	require.Equal(t, model.TaskStatusFailure, string(task.Status))
	require.Equal(t, "edit", task.Action)
	require.Zero(t, task.Quota)
	require.Contains(t, task.FailReason, "upstream rejected the reference image")

	var artifacts int64
	require.NoError(t, db.Model(&model.Artifact{}).Count(&artifacts).Error)
	require.Zero(t, artifacts)

	// Reference-image timeout errors strip internal COS signed URLs, attribute the
	// exact 1-based @图片N slot, and persist FailureErrorCode on the task row.
	cosA := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa?X-Amz-Signature=siga"
	cosB := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sigb"
	refInfo := syncImageRelayInfo()
	refInfo.WalletMarket = "enterprise"
	refInfo.Request = &dto.ImageRequest{
		Image: []byte(`["` + cosA + `","` + cosB + `"]`),
	}
	RecordSyncImageTask(refInfo, SyncImageTaskResult{
		Action: constant.GptImageActionEdit,
		Err: types.NewOpenAIError(
			errors.New("The parameter `image` specified in the request are not valid: Timeout while downloading url="+cosB+" Request id: 021794932021673"),
			types.ErrorCode("InvalidParameter"),
			http.StatusBadRequest,
		),
	})
	var refTask model.Task
	require.NoError(t, db.Where("platform = ?", string(constant.TaskPlatformSyncImage)).Order("id desc").First(&refTask).Error)
	require.Equal(t, "第 2 张参考图（@图片2）上游拉取超时，本次未扣费，请直接重试", refTask.FailReason)
	require.Equal(t, "media_download_timeout", refTask.PrivateData.FailureErrorCode)
	require.NotContains(t, refTask.FailReason, "example-objects-prod")
}

func TestSyncImageAuditCopyStaysOutOfWorkspaceQuota(t *testing.T) {
	db := setupSyncImageTestDB(t)
	imageBytes := testSyncImagePNG(t)
	body, err := common.Marshal(map[string]any{
		"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(imageBytes)}},
	})
	require.NoError(t, err)
	RecordSyncImageTask(syncImageRelayInfo(), SyncImageTaskResult{
		Action:       constant.GptImageActionGenerate,
		UpstreamBody: body,
		Quota:        100,
	})

	var audit model.Artifact
	require.NoError(t, db.Where("storage_lane = ?", model.ArtifactStorageLaneTransientImage).First(&audit).Error)
	require.Positive(t, audit.SizeBytes)

	used, reserved, err := model.ArtifactStorageUsageWithDB(db, 7)
	require.NoError(t, err)
	require.Zero(t, used+reserved, "audit copies never consume the user's workspace cap")

	// The workspace lane still counts, so the exemption is lane-scoped rather
	// than a blanket skip.
	require.NoError(t, db.Create(&model.Artifact{
		PublicID:   "art_workspace",
		UserId:     7,
		Type:       model.ArtifactTypeImage,
		Status:     model.ArtifactStatusReady,
		StorageKey: "7/art_workspace/result.png",
		SizeBytes:  4096,
	}).Error)
	used, reserved, err = model.ArtifactStorageUsageWithDB(db, 7)
	require.NoError(t, err)
	require.EqualValues(t, 4096, used+reserved)

	_, total, err := model.ListArtifacts(7, 0, 50, "")
	require.NoError(t, err)
	require.EqualValues(t, 1, total, "the workspace list shows the user's works, not audit copies")
}

func TestCleanupExpiresSyncImageAuditCopiesOnly(t *testing.T) {
	db := setupSyncImageTestDB(t)
	stale := common.GetTimestamp() - int64((SyncImageArtifactRetention + 24*time.Hour).Seconds())
	storageKey := "7/art_stale/result.png"
	_, err := GetArtifactObjectStore().Put(context.Background(), storageKey, bytes.NewReader([]byte("audit-bytes")), "image/png")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.Artifact{
		PublicID:    "art_stale",
		UserId:      7,
		TaskID:      "task_stale",
		Type:        model.ArtifactTypeImage,
		Status:      model.ArtifactStatusReady,
		StorageKey:  storageKey,
		SizeBytes:   11,
		StorageLane: model.ArtifactStorageLaneTransientImage,
		CreatedAt:   stale,
		UpdatedAt:   stale,
	}).Error)
	require.NoError(t, db.Create(&model.Artifact{
		PublicID:   "art_workspace_old",
		UserId:     7,
		Type:       model.ArtifactTypeImage,
		Status:     model.ArtifactStatusReady,
		StorageKey: "7/art_workspace_old/result.png",
		SizeBytes:  11,
		CreatedAt:  stale,
		UpdatedAt:  stale,
	}).Error)

	result, err := CleanupArtifactLifecycle(context.Background(), time.Now())
	require.NoError(t, err)
	require.Equal(t, 1, result.ExpiredAuditImages)

	var audit model.Artifact
	require.NoError(t, db.Where("public_id = ?", "art_stale").First(&audit).Error)
	require.Equal(t, model.ArtifactStatusDeleted, audit.Status)
	require.Empty(t, audit.StorageKey)

	var workspace model.Artifact
	require.NoError(t, db.Where("public_id = ?", "art_workspace_old").First(&workspace).Error)
	require.Equal(t, model.ArtifactStatusReady, workspace.Status, "workspace works keep their own lifecycle")
}

type failingDeleteObjectStore struct {
	ObjectStore
	failKeys map[string]bool
	attempts map[string]int
}

func (s *failingDeleteObjectStore) Delete(ctx context.Context, key string) error {
	s.attempts[key]++
	if s.failKeys[key] {
		return errors.New("simulated COS delete error")
	}
	return s.ObjectStore.Delete(ctx, key)
}

func TestCleanupSyncImageArtifactsUsesSevenDayRetentionAndDrainsAllBatches(t *testing.T) {
	require.Equal(t, 7*24*time.Hour, SyncImageArtifactRetention)

	db := setupSyncImageTestDB(t)
	prevBatch := syncImageCleanupBatchSize
	syncImageCleanupBatchSize = 2
	t.Cleanup(func() {
		syncImageCleanupBatchSize = prevBatch
	})

	store := &failingDeleteObjectStore{
		ObjectStore: GetArtifactObjectStore(),
		failKeys:    map[string]bool{"7/art_exp_2/result.png": true},
		attempts:    map[string]int{},
	}
	restoreStore := SetArtifactObjectStoreForTest(store)
	t.Cleanup(restoreStore)

	now := time.Now()
	expiredAt := now.Add(-8 * 24 * time.Hour).Unix()
	freshAt := now.Add(-6 * 24 * time.Hour).Unix()

	// 5 expired sync-image audit copies (batch size 2 => 3 batches), with #1/#2/#3 sharing
	// created_at (so batch 1 -> batch 2 crosses the (created_at, id) tie-breaker boundary)
	// and #2 failing delete in batch 1 so keyset pagination and non-looping error handling are both exercised.
	for i := 1; i <= 5; i++ {
		publicID := "art_exp_" + string(rune('0'+i))
		key := "7/" + publicID + "/result.png"
		_, err := store.Put(context.Background(), key, bytes.NewReader([]byte("img")), "image/png")
		require.NoError(t, err)
		createdAt := expiredAt + int64(i)
		if i <= 3 {
			createdAt = expiredAt + 1 // same timestamp across batch 1 -> batch 2 boundary
		}
		require.NoError(t, db.Create(&model.Artifact{
			PublicID:    publicID,
			UserId:      7,
			TaskID:      "task_" + publicID,
			Type:        model.ArtifactTypeImage,
			Status:      model.ArtifactStatusReady,
			StorageKey:  key,
			SizeBytes:   3,
			StorageLane: model.ArtifactStorageLaneTransientImage,
			CreatedAt:   createdAt,
			UpdatedAt:   createdAt,
		}).Error)
	}

	// 6-day-old sync-image copy must stay under 7-day retention.
	freshKey := "7/art_fresh_6d/result.png"
	_, err := store.Put(context.Background(), freshKey, bytes.NewReader([]byte("img")), "image/png")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.Artifact{
		PublicID:    "art_fresh_6d",
		UserId:      7,
		TaskID:      "task_fresh_6d",
		Type:        model.ArtifactTypeImage,
		Status:      model.ArtifactStatusReady,
		StorageKey:  freshKey,
		SizeBytes:   3,
		StorageLane: model.ArtifactStorageLaneTransientImage,
		CreatedAt:   freshAt,
		UpdatedAt:   freshAt,
	}).Error)

	// Run 1: drains all 4 healthy expired items across 3 batches, attempts failing key once (no spin).
	result, err := CleanupArtifactLifecycle(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, 4, result.ExpiredAuditImages)
	require.Equal(t, 1, store.attempts["7/art_exp_2/result.png"], "failed delete must be attempted once per pass without looping")

	for _, id := range []string{"art_exp_1", "art_exp_3", "art_exp_4", "art_exp_5"} {
		var row model.Artifact
		require.NoError(t, db.Where("public_id = ?", id).First(&row).Error)
		require.Equal(t, model.ArtifactStatusDeleted, row.Status)
		require.Empty(t, row.StorageKey)
	}

	// Failing row remains soft-deleted with storage_key preserved for retry on next run.
	var failedRow model.Artifact
	require.NoError(t, db.Where("public_id = ?", "art_exp_2").First(&failedRow).Error)
	require.Equal(t, model.ArtifactStatusDeleted, failedRow.Status)
	require.Equal(t, "7/art_exp_2/result.png", failedRow.StorageKey)

	// 6-day-old sync image must still be ready and intact.
	var freshRow model.Artifact
	require.NoError(t, db.Where("public_id = ?", "art_fresh_6d").First(&freshRow).Error)
	require.Equal(t, model.ArtifactStatusReady, freshRow.Status)
	require.Equal(t, freshKey, freshRow.StorageKey)

	// Run 2: once object store recovers, failed row is retried and cleared cleanly.
	delete(store.failKeys, "7/art_exp_2/result.png")
	result2, err := CleanupArtifactLifecycle(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, 1, result2.ExpiredAuditImages)
	require.NoError(t, db.Where("public_id = ?", "art_exp_2").First(&failedRow).Error)
	require.Empty(t, failedRow.StorageKey)

	// Cancelled context stops cleanly without spinning.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = cleanupSyncImageArtifacts(canceledCtx, now.Add(-SyncImageArtifactRetention).Unix())
	require.ErrorIs(t, err, context.Canceled)
}

type blockingDeleteObjectStore struct {
	ObjectStore
	blockKeys map[string]bool
}

func (s *blockingDeleteObjectStore) Delete(ctx context.Context, key string) error {
	if s.blockKeys[key] {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.ObjectStore.Delete(ctx, key)
}

func TestCleanupArtifactLifecycleRunsImageReceiptsWhenSyncImageCleanupTimesOut(t *testing.T) {
	db := setupSyncImageTestDB(t)
	prevTimeout := syncImageCleanupTimeout
	syncImageCleanupTimeout = 25 * time.Millisecond
	t.Cleanup(func() {
		syncImageCleanupTimeout = prevTimeout
	})

	store := &blockingDeleteObjectStore{
		ObjectStore: GetArtifactObjectStore(),
		blockKeys:   map[string]bool{"7/art_timeout_2/result.png": true},
	}
	restoreStore := SetArtifactObjectStoreForTest(store)
	t.Cleanup(restoreStore)

	now := time.Now()
	expiredAuditAt := now.Add(-8 * 24 * time.Hour).Unix()
	for i := 1; i <= 2; i++ {
		publicID := "art_timeout_" + string(rune('0'+i))
		key := "7/" + publicID + "/result.png"
		_, err := store.Put(context.Background(), key, bytes.NewReader([]byte("img")), "image/png")
		require.NoError(t, err)
		require.NoError(t, db.Create(&model.Artifact{
			PublicID:    publicID,
			UserId:      7,
			TaskID:      "task_" + publicID,
			Type:        model.ArtifactTypeImage,
			Status:      model.ArtifactStatusReady,
			StorageKey:  key,
			SizeBytes:   3,
			StorageLane: model.ArtifactStorageLaneTransientImage,
			CreatedAt:   expiredAuditAt + int64(i),
			UpdatedAt:   expiredAuditAt + int64(i),
		}).Error)
	}

	receiptKey := "receipt/expired_sub"
	_, err := store.Put(context.Background(), receiptKey, bytes.NewReader([]byte("receipt")), "application/json")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.ImageSubmission{
		ID:          "sub_expired",
		OwnerNonce:  "nonce-1",
		RequestHash: "hash-1",
		CreatedAt:   now.Add(-25 * time.Hour).Unix(),
		StorageKey:  receiptKey,
	}).Error)

	result, err := CleanupArtifactLifecycle(context.Background(), now)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, 1, result.ExpiredAuditImages, "partial sync-image cleanup progress must be preserved on timeout")

	var doneAudit model.Artifact
	require.NoError(t, db.Where("public_id = ?", "art_timeout_1").First(&doneAudit).Error)
	require.Equal(t, model.ArtifactStatusDeleted, doneAudit.Status)
	require.Empty(t, doneAudit.StorageKey)

	var pendingAudit model.Artifact
	require.NoError(t, db.Where("public_id = ?", "art_timeout_2").First(&pendingAudit).Error)
	require.Equal(t, model.ArtifactStatusDeleted, pendingAudit.Status)
	require.Equal(t, "7/art_timeout_2/result.png", pendingAudit.StorageKey)

	// CleanupImageReceipts must still run with its own live context even after sync-image cleanup times out.
	var sub model.ImageSubmission
	require.NoError(t, db.Where("id = ?", "sub_expired").First(&sub).Error)
	require.Empty(t, sub.StorageKey)
	_, _, getErr := store.Get(context.Background(), receiptKey)
	require.Error(t, getErr)
}

func TestDecodeSyncImagePayloadAcceptsProviderShapesAndRefusesJunk(t *testing.T) {
	imageBytes := testSyncImagePNG(t)
	encoded := base64.StdEncoding.EncodeToString(imageBytes)

	fromB64JSON, err := common.Marshal(map[string]any{
		"data": []map[string]string{{"b64_json": encoded}},
	})
	require.NoError(t, err)
	payload := decodeSyncImagePayload(context.Background(), fromB64JSON)
	require.NotNil(t, payload)
	require.Equal(t, imageBytes, payload.body)
	require.Equal(t, "image/png", payload.contentType)

	fromDataURI, err := common.Marshal(map[string]any{
		"data": []map[string]string{{"b64_json": "data:image/png;base64," + encoded}},
	})
	require.NoError(t, err)
	require.NotNil(t, decodeSyncImagePayload(context.Background(), fromDataURI))

	require.Nil(t, decodeSyncImagePayload(context.Background(), []byte("not json")))
	notAnImage, err := common.Marshal(map[string]any{
		"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("just text"))}},
	})
	require.NoError(t, err)
	require.Nil(t, decodeSyncImagePayload(context.Background(), notAnImage), "the audit copy must be a real image")
	require.Nil(t, validatedSyncImagePayload(bytes.Repeat([]byte{'x'}, int(MaxArtifactUploadFileSize)+1)))
}

// Rows written before the lane column existed come back with a NULL lane after
// migration. They belong to the workspace and must keep counting against the
// cap, or the exemption would silently hand every old user unlimited storage.
func TestArtifactLaneKeepsLegacyNullRowsInsideTheCap(t *testing.T) {
	db := setupSyncImageTestDB(t)
	now := common.GetTimestamp()
	require.NoError(t, db.Exec(
		"INSERT INTO artifacts (public_id, user_id, type, status, storage_key, size_bytes, created_at, updated_at, storage_lane) VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)",
		"art_legacy", 7, model.ArtifactTypeImage, model.ArtifactStatusReady, "7/art_legacy/result.png", 2048, now, now,
	).Error)

	used, reserved, err := model.ArtifactStorageUsageWithDB(db, 7)
	require.NoError(t, err)
	require.EqualValues(t, 2048, used+reserved)
}

// A request that retried across channels must leave one row with the last
// attempt's outcome, not one row per attempt.
func TestSyncImageAuditPublishesOneRowPerRequest(t *testing.T) {
	setupSyncImageTestDB(t)
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := syncImageRelayInfo()

	StashSyncImageAudit(c, SyncImageTaskResult{Action: constant.GptImageActionGenerate, Err: types.NewError(errors.New("channel one refused"), types.ErrorCodeBadResponse)})
	imageBytes := testSyncImagePNG(t)
	body, err := common.Marshal(map[string]any{"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(imageBytes)}}})
	require.NoError(t, err)
	StashSyncImageAudit(c, SyncImageTaskResult{Action: constant.GptImageActionGenerate, UpstreamBody: body, Quota: 4242})

	RecordSyncImageAudit(c, info)
	RecordSyncImageAudit(c, info)

	var tasks []model.Task
	require.NoError(t, model.DB.Where("platform = ?", string(constant.TaskPlatformSyncImage)).Find(&tasks).Error)
	require.Len(t, tasks, 1, "one client request publishes one row")
	require.Equal(t, model.TaskStatusSuccess, string(tasks[0].Status))
	require.Equal(t, 4242, tasks[0].Quota)
	require.Empty(t, tasks[0].FailReason)

	var artifacts int64
	require.NoError(t, model.DB.Model(&model.Artifact{}).Count(&artifacts).Error)
	require.EqualValues(t, 1, artifacts)
}

// An interrupted object delete must stay retryable on the lane's own clock
// instead of waiting another full workspace retention window.
func TestTransientImageRetentionRetriesFailedObjectDeletes(t *testing.T) {
	db := setupSyncImageTestDB(t)
	now := common.GetTimestamp()
	require.NoError(t, db.Create(&model.Artifact{
		PublicID:    "art_retry",
		UserId:      7,
		Type:        model.ArtifactTypeImage,
		Status:      model.ArtifactStatusDeleted,
		StorageKey:  "7/art_retry/result.png",
		SizeBytes:   11,
		StorageLane: model.ArtifactStorageLaneTransientImage,
		CreatedAt:   now,
		UpdatedAt:   now,
	}).Error)
	require.NoError(t, db.Create(&model.Artifact{
		PublicID:    "art_fresh",
		UserId:      7,
		Type:        model.ArtifactTypeImage,
		Status:      model.ArtifactStatusReady,
		StorageKey:  "7/art_fresh/result.png",
		SizeBytes:   11,
		StorageLane: model.ArtifactStorageLaneTransientImage,
		CreatedAt:   now,
		UpdatedAt:   now,
	}).Error)

	retryable, err := model.ListTransientImageArtifactsBefore(now-1, 100)
	require.NoError(t, err)
	ids := make([]string, 0, len(retryable))
	for _, artifact := range retryable {
		ids = append(ids, artifact.PublicID)
	}
	require.Contains(t, ids, "art_retry", "a soft-deleted row with a live key is retried now")
	require.NotContains(t, ids, "art_fresh", "an unexpired row waits for its own cutoff")
}

func TestSyncImageUnknownTaskIdentitySurvivesPresentationAndAudit(t *testing.T) {
	db := setupSyncImageTestDB(t)
	c := presentationCtx(t, "beefapi.com")
	SetSyncImageUpstreamIdentity(c, "original-vod-task", "upstream-query-request")
	apiErr := types.NewOpenAIError(errors.New("query failed with internal diagnostic"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	ApplyImageRetryPolicy(c, apiErr, apiErr.StatusCode)
	identity := GetSyncImageUpstreamIdentity(c)
	StashSyncImageAudit(c, SyncImageTaskResult{Action: constant.GptImageActionGenerate, Err: apiErr, UpstreamTaskID: identity.TaskID, UpstreamRequestID: identity.RequestID})
	PresentRelayErrorForUser(c, apiErr)
	require.Contains(t, apiErr.ToOpenAIError().Message, "original-vod-task")
	require.Contains(t, apiErr.ToOpenAIError().Message, "upstream-query-request")
	require.NotContains(t, apiErr.Error(), "internal diagnostic")
	RecordSyncImageAudit(c, syncImageRelayInfo())
	var task model.Task
	require.NoError(t, db.Where("platform = ?", string(constant.TaskPlatformSyncImage)).First(&task).Error)
	require.Equal(t, "original-vod-task", task.PrivateData.UpstreamTaskID)
	require.Contains(t, string(task.Data), "upstream-query-request")
	require.Contains(t, task.FailReason, "original-vod-task")
	require.Zero(t, task.Quota)
	SetSyncImageUpstreamIdentity(c, "https://secret.example/?token=secret", "")
	require.Empty(t, GetSyncImageUpstreamIdentity(c).TaskID)
}

func TestSyncImageAuditRetainsPriorTaskIdentities(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("channel_id", 451)
	c.Set(ImageResultUnknownKey, true)
	c.Set(ImagePollingTimeoutKey, true)
	first := types.NewErrorWithStatusCode(errors.New("timeout"), types.ErrorCodeBadResponseStatusCode, 504)
	StashSyncImageAudit(c, SyncImageTaskResult{UpstreamTaskID: "first-task", UpstreamRequestID: "first-request", Err: first})
	c.Set("channel_id", 455)
	StashSyncImageAudit(c, SyncImageTaskResult{UpstreamTaskID: "second-task", Quota: 1})
	raw, _ := c.Get(syncImageAuditContextKey)
	audit := raw.(*SyncImageTaskResult)
	require.Len(t, audit.Attempts, 2)
	require.Equal(t, "first-task", audit.Attempts[0].UpstreamTaskID)
	require.True(t, audit.Attempts[0].ResultUnknown)
	require.Equal(t, "second-task", audit.Attempts[1].UpstreamTaskID)
	require.False(t, audit.Attempts[1].ResultUnknown)
}

func TestDirectImageAuditNeverDecodesOrFetchesMissingOwnedResult(t *testing.T) {
	db := setupSyncImageTestDB(t)
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")
	info := syncImageRelayInfo()
	info.ImageMediaProtocol = constant.ManagedMediaProtocolV1
	// Even an unexpected legacy capture cannot send inline media through the
	// optional audit. The provider URL must not trigger a gateway download.
	body := []byte(`{"data":[{"url":"https://provider.example/image.png","b64_json":"` + base64.StdEncoding.EncodeToString(testSyncImagePNG(t)) + `"}]}`)
	RecordSyncImageTask(info, SyncImageTaskResult{Action: constant.GptImageActionGenerate, UpstreamBody: body, Quota: 123})
	var tasks, artifacts int64
	require.NoError(t, db.Model(&model.Task{}).Count(&tasks).Error)
	require.NoError(t, db.Model(&model.Artifact{}).Count(&artifacts).Error)
	require.EqualValues(t, 1, tasks)
	require.Zero(t, artifacts)
}

func TestDirectImageDeliveryAuditRecordsTaskWithoutDownloadingOrCopyingMedia(t *testing.T) {
	db := setupSyncImageTestDB(t)
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")
	t.Cleanup(SetImageDeliveryForTest(NewImageDeliveryForTest(ImageDeliveryTestConfig{
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			t.Fatal("direct image delivery audit must not download upstream media")
			return nil, "", errors.New("unexpected download")
		},
	})))
	info := syncImageRelayInfo()
	info.DirectImageDelivery = true
	body := []byte(`{"data":[{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/out.png"}]}`)
	RecordSyncImageTask(info, SyncImageTaskResult{Action: constant.GptImageActionGenerate, UpstreamBody: body, Quota: 456})
	var tasks, artifacts int64
	require.NoError(t, db.Model(&model.Task{}).Count(&tasks).Error)
	require.NoError(t, db.Model(&model.Artifact{}).Count(&artifacts).Error)
	require.EqualValues(t, 1, tasks)
	require.Zero(t, artifacts)
}
