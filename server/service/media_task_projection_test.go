package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func managedProjectionFixture(t *testing.T, protocol string) (*generatedDeliveryFixture, *model.Task, model.ImageSubmission, MediaTaskCaller) {
	t.Helper()
	f, task, row := imageTransferFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.DesktopAuthDevice{}))
	caller := MediaTaskCaller{UserID: task.UserId, TokenID: task.PrivateData.TokenId, Market: task.PrivateData.WalletMarket}
	require.NoError(t, model.DB.Delete(&row).Error)
	row.ID = ImageSubmissionIdentity(caller, "persisted-attempt")
	row.MediaProtocol = protocol
	row.TaskID = task.TaskID
	require.NoError(t, model.DB.Create(&row).Error)
	old := system_setting.ServerAddress
	system_setting.ServerAddress = "https://api.example.invalid"
	t.Cleanup(func() { system_setting.ServerAddress = old })
	return f, task, row, caller
}
func putProjectionReceipt(t *testing.T, f *generatedDeliveryFixture, row model.ImageSubmission, body []byte) {
	t.Helper()
	_, err := f.api.receipts.PutObject(context.Background(), &s3.PutObjectInput{Bucket: aws.String("owned-12345678"), Key: aws.String(row.StorageKey), Body: bytes.NewReader(body), ContentType: aws.String(imageReceiptStorageType)})
	require.NoError(t, err)
}
func writeMediaWireFixture(t *testing.T, name string, value any) {
	t.Helper()
	dir := os.Getenv("BEEFAPI_MEDIA_WIRE_FIXTURES")
	if dir == "" {
		return
	}
	require.NoError(t, os.MkdirAll(dir, 0700))
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	// All keys, IDs and domains in this fixture are deliberately non-production.
	require.NoError(t, os.WriteFile(filepath.Join(dir, name+".json"), append(encoded, '\n'), 0600))
}
func TestManagedMediaProjectionOwnedLayersUsageAndReadOnly(t *testing.T) {
	f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
	token, handled, err := StabilizeOpenAIImageURL(WithImageTransferRequest(context.Background(), row.RequestID), "https://provider.example.invalid/generated.png")
	require.NoError(t, err)
	require.True(t, handled)
	source := "https://api.example.invalid/v1/images/proxy?t=" + url.QueryEscape(token)
	body := []byte(fmt.Sprintf(`{"created":123,"usage":{"total_tokens":42,"output_tokens":40},"layers":[{"index":0,"name":"background"},{"index":1,"name":"subject"}],"data":[{"url":%q,"layer_index":0,"bounds":{"x":0,"y":0}},{"url":%q,"layer_index":1,"name":"subject","custom_zero":0}]}`, source, source))
	putProjectionReceipt(t, f, row, body)
	task.Status = model.TaskStatusSuccess
	task.PrivateData.BillingState = model.TaskBillingSettled
	require.NoError(t, task.Update())
	transfers := f.transfers.Load()
	for i := 0; i < 3; i++ {
		got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "completed", got.Status)
		require.Len(t, got.Outputs, 2)
		require.Equal(t, "0", string(got.Outputs[0].Metadata["layer_index"]))
		require.Equal(t, "0", string(got.Outputs[1].Metadata["custom_zero"]))
		require.Equal(t, `{"total_tokens":42,"output_tokens":40}`, string(got.Usage))
		require.NotEmpty(t, got.Metadata["layers"])
		require.Nil(t, got.ResultReceipt)
		require.Equal(t, model.TaskBillingSettled, got.BillingState)
		require.Zero(t, got.ReconcileDeadline, "image tasks do not invent a video refund deadline")
		writeMediaWireFixture(t, "task-completed-layers-usage", got)
	}
	require.Equal(t, transfers, f.transfers.Load(), "GET cannot trigger storage retries")
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	for _, other := range []MediaTaskCaller{{UserID: caller.UserID + 1, TokenID: caller.TokenID, Market: caller.Market}, {UserID: caller.UserID, TokenID: caller.TokenID + 1, Market: caller.Market}, {UserID: caller.UserID, TokenID: caller.TokenID, Market: model.WalletMarketGlobal}} {
		_, err := ResolveManagedImageTask(context.Background(), other, "persisted-attempt")
		require.ErrorIs(t, err, ErrMediaTaskNotFound)
	}
	// A valid old token cannot mark a deleted object ready.
	claims, err := DecodeProxyV2Token(getImageDelivery().keyring, token)
	require.NoError(t, err)
	key, err := BuildCOSObjectKey(claims.Kind, claims.ObjectID)
	require.NoError(t, err)
	require.NoError(t, cosObjectStore.Delete(context.Background(), key))
	got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "in_progress", got.Status)
	require.Empty(t, got.Outputs)
	require.Nil(t, got.ResultReceipt, "new tasks never fall back to legacy receipts")
}
func TestManagedMediaProjectionLegacyLargeReceiptHeadOnlyAndExpiry(t *testing.T) {
	f, _, row, caller := managedProjectionFixture(t, "")
	body := []byte(`{"data":[{"b64_json":"` + strings.Repeat("A", int(MaxDirectImageResponseBytes)) + `"}],"usage":{"images":1}}`)
	putProjectionReceipt(t, f, row, body)
	gets := f.api.receiptGets.Load()
	got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "completed", got.Status)
	require.Empty(t, got.Outputs)
	require.NotNil(t, got.ResultReceipt)
	require.Equal(t, "openai-image-response", got.ResultReceipt.Format)
	require.LessOrEqual(t, got.ResultReceipt.ExpiresAt, row.CreatedAt+86400)
	require.LessOrEqual(t, got.ResultReceipt.ExpiresAt, time.Now().Add(5*time.Minute).Unix())
	require.Equal(t, gets, f.api.receiptGets.Load(), "large legacy receipt must not be downloaded by API")
	require.Contains(t, got.ResultReceipt.URL, "owned-12345678.cos.ap-guangzhou.myqcloud.com")
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	writeMediaWireFixture(t, "task-legacy-result-receipt", got)
	// This fallback can never be selected for a newly negotiated task.
	require.NoError(t, model.DB.Model(&row).Update("media_protocol", ManagedMediaProtocolV1).Error)
	managed, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "in_progress", managed.Status)
	require.Nil(t, managed.ResultReceipt)
	require.Equal(t, gets, f.api.receiptGets.Load())
	require.NoError(t, model.DB.Model(&row).Update("media_protocol", "").Error)

	// Status persisted before upload is not evidence that the receipt exists.
	_, err = f.api.receipts.DeleteObject(context.Background(), &s3.DeleteObjectInput{Bucket: aws.String("owned-12345678"), Key: aws.String(row.StorageKey)})
	require.NoError(t, err)
	missing, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "in_progress", missing.Status)
	require.Nil(t, missing.ResultReceipt)
	require.NoError(t, model.DB.Model(&row).Update("created_at", time.Now().Add(-25*time.Hour).Unix()).Error)
	expired, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "unknown", expired.Status)
	require.Equal(t, "media_result_expired", expired.Error.Code)
}
func TestManagedSyncImageFailureKeepsReceiptTemplateFlag(t *testing.T) {
	f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
	require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"response_code": 502, "response_type": "application/json"}).Error)
	task.Status = model.TaskStatusFailure
	for _, tc := range []struct {
		failReason, receipt, userMessage string
	}{
		// Localized gateway messages are authoritative user_message values so
		// desktop clients render them directly instead of guessing from raw text.
		{"上游服务暂时异常，请稍后重试", `{"error":{"message":"上游服务暂时异常，请稍后重试","type":"new_api_error","code":"upstream_unavailable"}}`, "上游服务暂时异常，请稍后重试"},
		{"图片尺寸不符合要求，请使用 1:1 或 16:9 比例", `{"error":{"message":"图片尺寸不符合要求，请使用 1:1 或 16:9 比例","code":"invalid_parameter"}}`, "图片尺寸不符合要求，请使用 1:1 或 16:9 比例"},
	} {
		task.FailReason = tc.failReason
		require.NoError(t, task.Update())
		putProjectionReceipt(t, f, row, []byte(tc.receipt))
		got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "failed", got.Status)
		require.Equal(t, tc.failReason, got.Error.Message)
		require.Equal(t, tc.userMessage, got.Error.UserMessage, tc.receipt)
	}
}

func TestManagedMediaProjectionPendingUnknownFailureAndLocalLegacy(t *testing.T) {
	f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
	require.NoError(t, model.DB.Model(&row).Update("response_code", 0).Error)
	for _, tc := range []struct {
		state      model.TaskStatus
		want, name string
	}{{model.TaskStatusSubmitting, "queued", "task-queued"}, {model.TaskStatusInProgress, "in_progress", "task-in-progress"}, {model.TaskStatusReconciling, "unknown", "task-unknown"}, {model.TaskStatusFailure, "failed", "task-failed"}} {
		task.Status = tc.state
		if tc.state == model.TaskStatusFailure {
			task.PrivateData.BillingState = model.TaskBillingRefunded
			task.Quota = 0
		}
		require.NoError(t, task.Update())
		got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, tc.want, got.Status)
		require.NotNil(t, got.Outputs)
		if tc.state == model.TaskStatusFailure {
			require.Equal(t, "The original media task failed.", got.Error.Message)
			require.Empty(t, got.Error.UserMessage)
			require.Empty(t, got.Error.Reason)
			require.Equal(t, row.RequestID, got.Error.RequestID)
		}
		raw, err := common.Marshal(got)
		require.NoError(t, err)
		require.Equal(t, "[]", gjson.GetBytes(raw, "outputs").Raw)
		writeMediaWireFixture(t, tc.name, got)
	}
	task.FailReason = "Content policy blocked the prompt."
	require.NoError(t, task.Update())
	specific, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", specific.Status)
	require.Equal(t, "Content policy blocked the prompt", specific.Error.Message)
	require.Equal(t, specific.Error.Message, specific.Error.UserMessage)
	require.Empty(t, specific.Error.Reason)
	require.Equal(t, row.RequestID, specific.Error.RequestID)
	writeMediaWireFixture(t, "image-failed-task-reason", specific)
	// Historical local-only bytes stay retained without proxying their body.
	local := NewLocalObjectStore(t.TempDir())
	t.Cleanup(SetArtifactObjectStoreForTest(local))
	localKey, err := BuildOpaqueObjectKey(ObjectKindImageReceipt, bytes.Repeat([]byte{0x17}, 16))
	require.NoError(t, err)
	_, err = local.Put(context.Background(), localKey, strings.NewReader(`{"data":[{"b64_json":"AAAA"}]}`), imageReceiptStorageType)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"storage_key": localKey, "response_code": 200, "media_protocol": ""}).Error)
	got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "in_progress", got.Status)
	require.Equal(t, "legacy_result_delivery_unavailable", got.Error.Code)
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
}

func TestManagedMediaClaimQuerySurvivesSQLiteCloseAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "managed-restart.db")
	open := func() *gorm.DB {
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		require.NoError(t, err)
		return db
	}
	previous := model.DB
	db := open()
	model.DB = db
	t.Cleanup(func() { sql, _ := model.DB.DB(); _ = sql.Close(); model.DB = previous })
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}))
	caller := MediaTaskCaller{UserID: 71, TokenID: 72, Market: model.WalletMarketDomestic}
	row := model.ImageSubmission{ID: ImageSubmissionIdentity(caller, "lost-response"), CreatedAt: time.Now().Unix(), RequestID: "original-paid-request", MediaProtocol: ManagedMediaProtocolV1}
	require.NoError(t, db.Create(&row).Error)
	before, err := ResolveManagedImageTask(context.Background(), caller, "lost-response")
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sql.Close())
	model.DB = open()
	after, err := ResolveManagedImageTask(context.Background(), caller, "lost-response")
	require.NoError(t, err)
	require.Equal(t, before, after)
	var count int64
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestManagedImageFailureProjectsSavedReasonAndCallerQuota(t *testing.T) {
	setupSyncImageTestDB(t)
	local := NewLocalObjectStore(t.TempDir())
	t.Cleanup(SetArtifactObjectStoreForTest(local))
	caller := MediaTaskCaller{UserID: 91, TokenID: 92, Market: model.WalletMarketEnterprise}
	key, err := BuildOpaqueObjectKey(ObjectKindImageReceipt, bytes.Repeat([]byte{0x52}, 16))
	require.NoError(t, err)
	row := model.ImageSubmission{ID: ImageSubmissionIdentity(caller, "rejected-attempt"), RequestID: "req_fixture_image_1", StorageKey: key, CreatedAt: time.Now().Unix(), ResponseType: "application/json; charset=utf-8", MediaProtocol: ManagedMediaProtocolV1}
	require.NoError(t, model.DB.Create(&row).Error)
	project := func(status int, body string) dto.MediaTaskProjection {
		t.Helper()
		require.NoError(t, local.Delete(context.Background(), key))
		if body != "" {
			_, err := local.Put(context.Background(), key, strings.NewReader(body), imageReceiptStorageType)
			require.NoError(t, err)
		}
		require.NoError(t, model.DB.Model(&row).Update("response_code", status).Error)
		got, err := ResolveManagedImageTask(context.Background(), caller, "rejected-attempt")
		require.NoError(t, err)
		require.Equal(t, "failed", got.Status)
		require.Empty(t, got.Outputs)
		require.Equal(t, "media_generation_failed", got.Error.Code)
		return got
	}

	// Wallet pre-consume rejection shaped like production on 2026-11-11.
	quota := project(403, `{"error":{"message":"账户余额不足，请充值后重试。当前剩余额度: ¥0.500000, 本次预计需要: ¥0.600000 (request id: 20260101000000123456789000000000FIXTURE01)","type":"new_api_error","param":"","code":"insufficient_user_quota"}}`)
	require.Equal(t, MediaErrorCategoryQuotaUser, quota.Error.Category)
	require.Equal(t, "insufficient_user_quota", quota.Error.Reason)
	require.Equal(t, "req_fixture_image_1", quota.Error.RequestID)
	require.Equal(t, "账户余额不足，请充值后重试。当前剩余额度: ¥0.500000, 本次预计需要: ¥0.600000", quota.Error.Message)
	require.Equal(t, quota.Error.Message, quota.Error.UserMessage)
	writeMediaWireFixture(t, "image-failed-quota-user", quota)
	negative := project(402, `{"error":{"message":"账户余额为负","type":"new_api_error","code":"insufficient_user_quota"}}`)
	require.Equal(t, MediaErrorCategoryQuotaUser, negative.Error.Category)
	require.Equal(t, "insufficient_user_quota", negative.Error.Reason)

	// Internal token-quota DB failures (both historical 403 receipts and new 500
	// receipts) must project as generic upstream failures without leaking raw DB
	// errors or misclassifying as authorization/quota_user.
	for _, status := range []int{403, 500} {
		tokenWrite := project(status, `{"error":{"message":"database is locked","type":"new_api_error","code":"pre_consume_token_quota_failed"}}`)
		require.Equal(t, "upstream", tokenWrite.Error.Category)
		require.Equal(t, "upstream_error", tokenWrite.Error.Reason)
		require.NotContains(t, tokenWrite.Error.Message, "database is locked")
		require.Empty(t, tokenWrite.Error.UserMessage)
	}
	denied := project(403, `{"error":{"message":"该令牌无权使用此模型","type":"new_api_error","code":"access_denied"}}`)
	require.Equal(t, "authorization", denied.Error.Category)
	require.Equal(t, "access_denied", denied.Error.Reason)
	require.Equal(t, "该令牌无权使用此模型", denied.Error.Message)
	require.Equal(t, denied.Error.Message, denied.Error.UserMessage)
	reserved := project(503, `{"error":{"message":"cannot reserve original image task","type":"new_api_error","code":"insufficient_user_quota"}}`)
	require.Equal(t, "upstream", reserved.Error.Category)
	template := project(502, `{"error":{"message":"上游服务暂时异常，请稍后重试","type":"new_api_error","code":"upstream_unavailable"}}`)
	require.Equal(t, "上游服务暂时异常，请稍后重试", template.Error.Message)
	require.Equal(t, "上游服务暂时异常，请稍后重试", template.Error.UserMessage)
	rateLimited := project(429, `{"error":{"message":"模型服务暂时繁忙，本次请求未能完成，请稍后重试。","type":"new_api_error","code":"upstream_crowded"}}`)
	require.Equal(t, "rate_limit", rateLimited.Error.Category)
	require.Equal(t, "upstream_crowded", rateLimited.Error.Reason)
	require.Equal(t, "模型服务暂时繁忙，本次请求未能完成，请稍后重试。", rateLimited.Error.UserMessage)
	input := project(400, `{"error":{"message":"size is not supported: https://internal.example.invalid/v1/images","code":"invalid_request"}}`)
	require.Equal(t, "input", input.Error.Category)
	require.Equal(t, "invalid_request", input.Error.Reason)
	require.Equal(t, "size is not supported", input.Error.Message)
	writeMediaWireFixture(t, "image-failed-input-reason", input)
	zhCaller := caller
	zhCaller.Lang = "zh-CN"
	zhInput, err := ResolveManagedImageTask(context.Background(), zhCaller, "rejected-attempt")
	require.NoError(t, err)
	require.Equal(t, "size is not supported", zhInput.Error.Message)
	require.Empty(t, zhInput.Error.UserMessage, "a zh caller keeps its own copy for an English reason")
	localized := project(400, `{"error":{"message":"图片尺寸不符合要求，请使用 1:1 或 16:9 比例","code":"invalid_parameter"}}`)
	require.Equal(t, "input", localized.Error.Category)
	require.Equal(t, "invalid_parameter", localized.Error.Reason)
	require.Equal(t, "图片尺寸不符合要求，请使用 1:1 或 16:9 比例", localized.Error.UserMessage)
	writeMediaWireFixture(t, "image-failed-input-localized", localized)

	missing := project(403, "")
	require.Equal(t, "authorization", missing.Error.Category)
	require.Empty(t, missing.Error.Reason)
	require.Empty(t, missing.Error.UserMessage)
	require.Equal(t, "req_fixture_image_1", missing.Error.RequestID)
	require.Equal(t, "The original media request did not return a completed result.", missing.Error.Message)
	writeMediaWireFixture(t, "image-failed-generic", missing)
	require.NoError(t, model.DB.Model(&row).Update("response_type", "text/plain").Error)
	plain := project(403, `{"error":{"message":"账户余额不足","code":"insufficient_user_quota"}}`)
	require.Equal(t, "authorization", plain.Error.Category)
	require.Empty(t, plain.Error.UserMessage)
	require.Equal(t, "The original media request did not return a completed result.", plain.Error.Message)
}

type mediaHeadOnlyAPI struct {
	*fakeS3
	gets int
}

func (a *mediaHeadOnlyAPI) GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	a.gets++
	return nil, errors.New("receipt body GET is forbidden")
}
func TestManagedMediaLegacyR2ReceiptUsesActualHybridReadOwner(t *testing.T) {
	setupSyncImageTestDB(t)
	caller := MediaTaskCaller{UserID: 81, TokenID: 82, Market: model.WalletMarketDomestic}
	key, err := BuildOpaqueObjectKey(ObjectKindImageReceipt, bytes.Repeat([]byte{0x44}, 16))
	require.NoError(t, err)
	row := model.ImageSubmission{ID: ImageSubmissionIdentity(caller, "old-r2-key"), RequestID: "original", StorageKey: key, CreatedAt: time.Now().Unix(), ResponseCode: 200, ResponseType: "application/json"}
	require.NoError(t, model.DB.Create(&row).Error)
	ring, err := NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x33}, 32), nil)
	require.NoError(t, err)
	api := &mediaHeadOnlyAPI{fakeS3: newFakeS3()}
	r2 := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{}, ObjectStorageSettings{Bucket: "fixture-bucket", Keyring: ring, DeliveryBaseURL: "https://images.example.invalid"})
	_, err = api.PutObject(context.Background(), &s3.PutObjectInput{Bucket: aws.String("fixture-bucket"), Key: aws.String(key), Body: strings.NewReader(strings.Repeat("A", int(MaxDirectImageResponseBytes)+1))})
	require.NoError(t, err)
	local := NewLocalObjectStore(t.TempDir())
	t.Cleanup(SetArtifactObjectStoreForTest(&HybridObjectStore{local: local, r2: r2, receiptWrites: local}))
	got, err := ResolveManagedImageTask(context.Background(), caller, "old-r2-key")
	require.NoError(t, err)
	require.Equal(t, "completed", got.Status)
	require.NotNil(t, got.ResultReceipt)
	require.Contains(t, got.ResultReceipt.URL, "https://images.example.invalid/o/")
	require.Zero(t, api.gets)
	// No marker means local is current primary, but the original receipt is on R2.
	// A fresh unmarked local receipt cannot be signed as if it lived in R2.
	require.NoError(t, r2.Delete(context.Background(), key))
	_, err = local.Put(context.Background(), key, strings.NewReader(strings.Repeat("A", int(MaxDirectImageResponseBytes)+1)), imageReceiptStorageType)
	require.NoError(t, err)
	got, err = ResolveManagedImageTask(context.Background(), caller, "old-r2-key")
	require.NoError(t, err)
	require.Equal(t, "in_progress", got.Status)
	require.Nil(t, got.ResultReceipt)
	require.Equal(t, "legacy_result_delivery_unavailable", got.Error.Code)
	require.Zero(t, api.gets)
}

func TestManagedSyncImageProjectionReconcileDeadlineAndPendingHandoffWrapper(t *testing.T) {
	f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
	caller.Lang = "zh-CN"
	oldMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = oldMaster })
	t.Setenv("VIDEO_POLL_SCHEDULER_ENABLED", "true")
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")

	// Simulate the 409 image_submission_pending receipt persisted during fast 202 handoff.
	require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"response_code": 409, "response_type": "application/json"}).Error)
	putProjectionReceipt(t, f, row, []byte(`{"error":{"code":"image_submission_pending","message":"图片仍在处理，请查询原任务；不要重复生成。","task_id":"`+task.TaskID+`"}}`))

	task.Platform = "sync_image"
	task.Status = model.TaskStatusInProgress
	task.PrivateData.ImageRecovery.MediaProtocol = ManagedMediaProtocolV1
	require.NoError(t, task.Update())

	inFlight, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "in_progress", inFlight.Status)
	require.Nil(t, inFlight.Error, "normal in_progress durable image task must not surface media_delivery_pending")

	// Unconfirmed sync_image submission projects reconcile_deadline like video.
	task.Status = model.TaskStatusReconciling
	task.PrivateData.UpstreamTaskID = ""
	task.PrivateData.MediaDispatchStarted = true
	task.PrivateData.MediaDispatchStartedAt = time.Now().Unix()
	require.NoError(t, task.Update())

	reconciling, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "unknown", reconciling.Status)
	require.NotNil(t, reconciling.Error)
	require.Equal(t, "media_result_unknown", reconciling.Error.Code)
	require.Greater(t, reconciling.ReconcileDeadline, time.Now().Unix())

	// Background PollSyncImage failure must project task.FailReason cleanly without reading 409 pending wrapper.
	task.Status = model.TaskStatusFailure
	task.PrivateData.BillingState = model.TaskBillingRefunded
	task.Quota = 0
	task.FailReason = "图片服务当前繁忙。请稍后再试。 (upstream_task_id: 1250000000-AigcImageTask-fixture) (upstream_request_id: req-vod-fixture)"
	require.NoError(t, task.Update())

	failed, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", failed.Status)
	require.Equal(t, model.TaskBillingRefunded, failed.BillingState)
	require.NotNil(t, failed.Error)
	require.Equal(t, "upstream", failed.Error.Category)
	require.Empty(t, failed.Error.Reason)
	require.Equal(t, "图片服务当前繁忙。请稍后再试。", failed.Error.Message)
	require.Equal(t, "图片服务当前繁忙。请稍后再试。", failed.Error.UserMessage)

	// Background CompleteSyncImage publishes COS object locator and projects completed URL.
	task.Status = model.TaskStatusInProgress
	task.PrivateData.BillingState = ""
	task.PrivateData.OriginalReservedQuota = 1000
	task.PrivateData.UpstreamTaskID = "vod-task-complete"
	require.NoError(t, task.Update())
	require.NoError(t, CompleteSyncImage(context.Background(), task, []byte(`{"created":1700000000,"data":[{"url":"https://provider.example.invalid/vod-out.png"}],"usage":{"prompt_tokens":1,"total_tokens":1}}`)))

	completed, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
	require.NoError(t, err)
	require.Equal(t, "completed", completed.Status)
	require.Nil(t, completed.Error)
	require.Equal(t, model.TaskBillingSettled, completed.BillingState)
	require.Len(t, completed.Outputs, 1)
	require.Contains(t, completed.Outputs[0].URL, "/v1/images/proxy?t=v2.")
}

func TestManagedSyncImageGIFAndSVGCompleteAndProjectReadOnly(t *testing.T) {
	var gifBuf bytes.Buffer
	pal := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})
	require.NoError(t, gif.EncodeAll(&gifBuf, &gif.GIF{Image: []*image.Paletted{pal}, Delay: []int{10}}))
	gifBytes := gifBuf.Bytes()
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="#e11d48"/></svg>`)

	for _, tc := range []struct {
		format string
		mime   string
		body   []byte
	}{
		{format: "gif", mime: "image/gif", body: gifBytes},
		{format: "svg", mime: "image/svg+xml", body: svgBytes},
	} {
		t.Run(tc.format, func(t *testing.T) {
			f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
			t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
			require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"response_code": 409, "response_type": "application/json"}).Error)
			putProjectionReceipt(t, f, row, []byte(`{"error":{"code":"image_submission_pending","message":"图片仍在处理，请查询原任务；不要重复生成。","task_id":"`+task.TaskID+`"}}`))

			oldDownload := getImageDelivery().downloadURL
			getImageDelivery().downloadURL = func(_ context.Context, rawURL string, _ int64) ([]byte, string, error) {
				require.Equal(t, "https://provider.example.invalid/vod-out."+tc.format, rawURL)
				return tc.body, tc.mime, nil
			}
			t.Cleanup(func() { getImageDelivery().downloadURL = oldDownload })

			task.Platform = "sync_image"
			task.Status = model.TaskStatusInProgress
			task.PrivateData.BillingState = ""
			task.PrivateData.OriginalReservedQuota = 1000
			task.PrivateData.UpstreamTaskID = "vod-task-" + tc.format
			task.PrivateData.ImageRecovery.MediaProtocol = ManagedMediaProtocolV1
			task.PrivateData.ImageRecovery.OutputFormat = tc.format
			require.NoError(t, task.Update())

			require.NoError(t, CompleteSyncImage(context.Background(), task, []byte(fmt.Sprintf(`{"created":1700000000,"data":[{"url":"https://provider.example.invalid/vod-out.%s"}],"usage":{"prompt_tokens":1,"total_tokens":1}}`, tc.format))))
			require.Equal(t, model.TaskBillingSettled, task.PrivateData.BillingState)
			require.EqualValues(t, 1, f.inlineUploads.Load())
			require.Zero(t, f.api.mediaPuts.Load())
			require.Zero(t, f.api.mediaGets.Load())

			uploadsBeforeGet := f.inlineUploads.Load()
			headsBeforeGet := f.api.heads.Load()
			projected, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
			require.NoError(t, err)
			require.Equal(t, "completed", projected.Status)
			require.Nil(t, projected.Error)
			require.Len(t, projected.Outputs, 1)
			require.Contains(t, projected.Outputs[0].URL, "https://api.example.invalid/v1/images/proxy?t=v2.")
			require.Equal(t, uploadsBeforeGet, f.inlineUploads.Load(), "GET must remain strictly read-only")
			require.Zero(t, f.api.mediaPuts.Load())
			require.Zero(t, f.api.mediaGets.Load())
			require.Greater(t, f.api.heads.Load(), headsBeforeGet)

			parsed, err := url.Parse(projected.Outputs[0].URL)
			require.NoError(t, err)
			signedCOS, err := RedirectImageProxyToken(parsed.Query().Get("t"))
			require.NoError(t, err)
			require.Contains(t, signedCOS, "cos.ap-guangzhou.myqcloud.com")

			replayed, err := ReadDurableImageResult(context.Background(), task, "url")
			require.NoError(t, err)
			require.Contains(t, string(replayed), "/v1/images/proxy?t=v2.")
			require.Equal(t, uploadsBeforeGet, f.inlineUploads.Load())
		})
	}
}

func TestDurableSyncImageReservationErrorPooledAndTokenQuota(t *testing.T) {
	require.NoError(t, i18n.Init())
	makeCtx := func() *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)
		c.Request.Header.Set("Accept-Language", "zh-CN")
		i18n.PinLang(c, "zh-CN")
		return c
	}
	info := &relaycommon.RelayInfo{WalletMarket: model.WalletMarketDomestic}

	walletFirstErr := &model.BillingReservationInsufficientError{
		Preference:            "wallet_first",
		Required:              180000,
		WalletAvailable:       50000,
		SubscriptionAvailable: 30000,
		Shortfall:             100000,
	}
	require.ErrorIs(t, walletFirstErr, model.ErrSubscriptionQuotaInsufficient)
	gotPooled := DurableSyncImageReservationError(makeCtx(), info, walletFirstErr)
	require.Equal(t, http.StatusForbidden, gotPooled.StatusCode)
	require.Equal(t, types.ErrorCodeInsufficientUserQuota, gotPooled.GetErrorCode())
	require.NotContains(t, gotPooled.Error(), "preference=wallet_first")
	require.NotContains(t, gotPooled.Error(), "insufficient pooled billing capacity")

	subOnlyErr := &model.BillingReservationInsufficientError{
		Preference:            "subscription_only",
		Required:              180000,
		SubscriptionAvailable: 30000,
		Shortfall:             150000,
	}
	gotSubOnly := DurableSyncImageReservationError(makeCtx(), info, subOnlyErr)
	require.Equal(t, http.StatusForbidden, gotSubOnly.StatusCode)
	require.Equal(t, types.ErrorCodeInsufficientUserQuota, gotSubOnly.GetErrorCode())
	require.NotContains(t, gotSubOnly.Error(), "preference=subscription_only")

	gotToken := DurableSyncImageReservationError(makeCtx(), info, model.ErrTokenQuotaInsufficient)
	require.Equal(t, types.ErrorCodeInsufficientUserQuota, gotToken.GetErrorCode())
	require.NotContains(t, gotToken.Error(), model.ErrTokenQuotaInsufficient.Error())

	gotDB := DurableSyncImageReservationError(makeCtx(), info, errors.New("sqlite busy"))
	require.Equal(t, http.StatusServiceUnavailable, gotDB.StatusCode)
	require.Equal(t, types.ErrorCodeUpdateDataError, gotDB.GetErrorCode())
}

func TestManagedMediaProjectionDirectDeliveryAndAntiSpoofing(t *testing.T) {
	t.Run("server-approved direct delivery returns upstream official URLs without COS transfer", func(t *testing.T) {
		f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
		url1 := "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/bg.png?X-Tos-Expires=86400"
		url2 := "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/fg.png?X-Tos-Expires=86400"
		body := []byte(fmt.Sprintf(`{"created":789,"usage":{"generated_images":2,"total_tokens":16384},"data":[{"url":%q,"size":"1024x1024","z_index":0},{"url":%q,"size":"1024x1024","z_index":1}]}`, url1, url2))
		putProjectionReceipt(t, f, row, body)
		task.Status = model.TaskStatusSuccess
		task.PrivateData.BillingState = model.TaskBillingSettled
		task.PrivateData.DirectImageDelivery = true
		require.NoError(t, task.Update())

		got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "completed", got.Status)
		require.Nil(t, got.Error)
		require.Len(t, got.Outputs, 2)
		require.Equal(t, url1, got.Outputs[0].URL)
		require.Equal(t, url2, got.Outputs[1].URL)
		require.Equal(t, `"1024x1024"`, string(got.Outputs[0].Metadata["size"]))
		require.Equal(t, "1", string(got.Outputs[1].Metadata["z_index"]))
		require.Equal(t, `"direct"`, string(got.Metadata["delivery"]))
		require.Zero(t, f.transfers.Load())
	})

	t.Run("upstream cannot spoof delivery=direct on a managed task", func(t *testing.T) {
		f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
		rawURL := "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/spoof.png"
		body := []byte(fmt.Sprintf(`{"created":789,"delivery":"direct","data":[{"url":%q,"size":"1024x1024"}]}`, rawURL))
		putProjectionReceipt(t, f, row, body)
		task.Status = model.TaskStatusSuccess
		task.PrivateData.DirectImageDelivery = false
		require.NoError(t, task.Update())

		got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "in_progress", got.Status)
		require.Empty(t, got.Outputs)
		require.NotContains(t, got.Metadata, "delivery")
	})

	t.Run("direct delivery fails terminally on immutable unsafe or own-host URLs in receipt", func(t *testing.T) {
		f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
		body := []byte(`{"created":789,"data":[{"url":"https://127.0.0.1/secret.png","size":"1024x1024"}]}`)
		putProjectionReceipt(t, f, row, body)
		task.Status = model.TaskStatusSuccess
		task.PrivateData.DirectImageDelivery = true
		require.NoError(t, task.Update())

		got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "failed", got.Status)
		require.NotNil(t, got.Error)
		require.Equal(t, "media_delivery_failed", got.Error.Code)
		require.Empty(t, got.Outputs)
		require.NotContains(t, got.Metadata, "delivery")
	})

	t.Run("direct-flagged task with managed COS proxy receipt resolves managed without direct metadata", func(t *testing.T) {
		f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
		token, handled, err := StabilizeOpenAIImageURL(WithImageTransferRequest(context.Background(), row.RequestID), "https://provider.example.invalid/generated.png")
		require.NoError(t, err)
		require.True(t, handled)
		proxyURL := "https://api.example.invalid/v1/images/proxy?t=" + url.QueryEscape(token)
		body := []byte(fmt.Sprintf(`{"created":789,"data":[{"url":%q,"size":"1024x1024"}]}`, proxyURL))
		putProjectionReceipt(t, f, row, body)
		task.Status = model.TaskStatusSubmitting
		task.PrivateData.DirectImageDelivery = true
		require.NoError(t, task.Update())

		got, err := ResolveManagedImageTask(context.Background(), caller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "completed", got.Status)
		require.Len(t, got.Outputs, 1)
		require.Contains(t, got.Outputs[0].URL, "/v1/images/proxy?t=")
		require.NotContains(t, got.Metadata, "delivery")
	})
}

func TestManagedSyncImageProjectionProdRateLimitAndPolicyNormalization(t *testing.T) {
	f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
	zhCaller := caller
	zhCaller.Lang = "zh-CN"
	enCaller := caller
	enCaller.Lang = "en-US"

	t.Run("qwen_image_429_rate_limit_emits_localized_user_message", func(t *testing.T) {
		require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"response_code": 429, "response_type": "application/json"}).Error)
		task.Status = model.TaskStatusFailure
		task.PrivateData.FailureErrorCode = "rate_limit_exceeded"
		task.FailReason = "Requests rate limit exceeded, please try again later. For details, see"
		require.NoError(t, task.Update())
		putProjectionReceipt(t, f, row, []byte(`{"error":{"code":"rate_limit_exceeded","message":"Requests rate limit exceeded, please try again later. For details, see"}}`))

		gotZH, err := ResolveManagedImageTask(context.Background(), zhCaller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "failed", gotZH.Status)
		require.Equal(t, "rate_limit", gotZH.Error.Category)
		require.Equal(t, "rate_limit_exceeded", gotZH.Error.Reason)
		require.Equal(t, "当前生成通道繁忙，本次未扣费，请稍后重试", gotZH.Error.Message)
		require.Equal(t, "当前生成通道繁忙，本次未扣费，请稍后重试", gotZH.Error.UserMessage)

		gotEN, err := ResolveManagedImageTask(context.Background(), enCaller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "rate_limit", gotEN.Error.Category)
		require.Equal(t, "The generation channel is currently busy; no charge was incurred, please retry later", gotEN.Error.Message)
		require.Equal(t, gotEN.Error.Message, gotEN.Error.UserMessage)
	})

	t.Run("risk_control_under_invalid_request_upgrades_reason_and_user_message", func(t *testing.T) {
		require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"response_code": 400, "response_type": "application/json"}).Error)
		task.Status = model.TaskStatusFailure
		task.PrivateData.FailureErrorCode = "invalid_request"
		task.FailReason = "Failure to pass the risk control system"
		require.NoError(t, task.Update())
		putProjectionReceipt(t, f, row, []byte(`{"error":{"code":"invalid_request","message":"Failure to pass the risk control system"}}`))

		gotZH, err := ResolveManagedImageTask(context.Background(), zhCaller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "content_moderation_rejected", gotZH.Error.Reason)
		require.Equal(t, "输入内容或生成结果未通过内容安全审核，本次未扣费，请调整提示词或参考素材后重试", gotZH.Error.UserMessage)
	})

	t.Run("supplier_balance_not_enough_upgrades_to_rate_limit_without_leaking_balance", func(t *testing.T) {
		require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"response_code": 400, "response_type": "application/json"}).Error)
		task.Status = model.TaskStatusFailure
		task.PrivateData.FailureErrorCode = "invalid_request"
		task.FailReason = "Account balance not enough"
		require.NoError(t, task.Update())
		putProjectionReceipt(t, f, row, []byte(`{"error":{"code":"invalid_request","message":"Account balance not enough"}}`))

		gotZH, err := ResolveManagedImageTask(context.Background(), zhCaller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "rate_limit", gotZH.Error.Category)
		require.Equal(t, "当前生成通道繁忙，本次未扣费，请稍后重试", gotZH.Error.UserMessage)
		require.NotContains(t, strings.ToLower(gotZH.Error.Message), "balance")
	})

	t.Run("code_only_rate_limit_receipt_normalizes_and_uses_neutral_image_copy", func(t *testing.T) {
		require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"response_code": 400, "response_type": "application/json"}).Error)
		task.Status = model.TaskStatusFailure
		task.PrivateData.FailureErrorCode = ""
		task.FailReason = ""
		require.NoError(t, task.Update())
		putProjectionReceipt(t, f, row, []byte(`{"error":{"code":"rate_limit_exceeded","message":"Please try again later"}}`))

		gotZH, err := ResolveManagedImageTask(context.Background(), zhCaller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "rate_limit", gotZH.Error.Category)
		require.Equal(t, "rate_limit_exceeded", gotZH.Error.Reason)
		require.Equal(t, "当前生成通道繁忙，本次未扣费，请稍后重试", gotZH.Error.UserMessage)
		require.NotContains(t, gotZH.Error.UserMessage, "视频")

		// Non-zh/en callers (e.g. ja) and uppercase EN-US never receive Chinese user_message.
		jaCaller := caller
		jaCaller.Lang = "ja"
		gotJA, err := ResolveManagedImageTask(context.Background(), jaCaller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "The generation channel is currently busy; no charge was incurred, please retry later", gotJA.Error.UserMessage)

		// True message-less code-only receipt also normalizes cleanly.
		putProjectionReceipt(t, f, row, []byte(`{"error":{"code":"rate_limit_exceeded"}}`))
		gotCodeOnly, err := ResolveManagedImageTask(context.Background(), zhCaller, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "rate_limit", gotCodeOnly.Error.Category)
		require.Equal(t, "rate_limit_exceeded", gotCodeOnly.Error.Reason)
		require.Equal(t, "当前生成通道繁忙，本次未扣费，请稍后重试", gotCodeOnly.Error.UserMessage)
	})

	t.Run("explicit_locale_header_overrides_site_default_for_cross_locale_ui", func(t *testing.T) {
		i18n.SetSiteLangResolver(SiteLocaleForHost)
		t.Cleanup(func() { i18n.SetSiteLangResolver(nil) })

		require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"response_code": 429, "response_type": "application/json"}).Error)
		task.Status = model.TaskStatusFailure
		task.PrivateData.FailureErrorCode = "rate_limit_exceeded"
		task.FailReason = "Requests rate limit exceeded, please try again later. For details, see"
		require.NoError(t, task.Update())
		putProjectionReceipt(t, f, row, []byte(`{"error":{"code":"rate_limit_exceeded","message":"Requests rate limit exceeded, please try again later. For details, see"}}`))

		gin.SetMode(gin.TestMode)

		// Without explicit header, Host pinning still wins over Accept-Language.
		wDefault := httptest.NewRecorder()
		cDefault, _ := gin.CreateTestContext(wDefault)
		cDefault.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/media/tasks/persisted-attempt", nil)
		cDefault.Request.Host = "beeftv.cn"
		cDefault.Request.Header.Set("Accept-Language", "en-US,en;q=0.9")
		cDefault.Set("id", caller.UserID)
		cDefault.Set("token_id", caller.TokenID)
		cDefault.Set("token_site_scope", caller.Market)
		require.Equal(t, i18n.LangZhCN, MediaTaskCallerFromContext(cDefault).Lang)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/media/tasks/persisted-attempt", nil)
		c.Request.Host = "beeftv.cn"
		c.Request.Header.Set(i18n.ExplicitLocaleHeader, "en")
		c.Set("id", caller.UserID)
		c.Set("token_id", caller.TokenID)
		c.Set("token_site_scope", caller.Market)
		enOnDomestic := MediaTaskCallerFromContext(c)
		require.Equal(t, i18n.LangEn, enOnDomestic.Lang)
		require.Contains(t, ExternalAPIBlockedMessage(c, false), "restricted to BeefTV")
		require.Contains(t, ExternalAPIConcurrencyLimitMessage(c), "concurrency limit")

		gotEN, err := ResolveManagedImageTask(context.Background(), enOnDomestic, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "The generation channel is currently busy; no charge was incurred, please retry later", gotEN.Error.UserMessage)

		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.ai/v1/media/tasks/persisted-attempt", nil)
		c2.Request.Host = "beeftv.ai"
		c2.Request.Header.Set(i18n.ExplicitLocaleHeader, "zh-CN")
		c2.Set("id", caller.UserID)
		c2.Set("token_id", caller.TokenID)
		c2.Set("token_site_scope", caller.Market)
		zhOnGlobal := MediaTaskCallerFromContext(c2)
		require.Equal(t, i18n.LangZhCN, zhOnGlobal.Lang)
		require.Contains(t, ExternalAPIBlockedMessage(c2, false), "暂不支持外部 API Key")
		require.Contains(t, ExternalAPIConcurrencyLimitMessage(c2), "外部 API Key 已达到并发上限")

		gotZH, err := ResolveManagedImageTask(context.Background(), zhOnGlobal, "persisted-attempt")
		require.NoError(t, err)
		require.Equal(t, "当前生成通道繁忙，本次未扣费，请稍后重试", gotZH.Error.UserMessage)
	})

	t.Run("raw_db_error_under_upstream_error_never_leaks_to_user_message", func(t *testing.T) {
		require.NoError(t, model.DB.Model(&row).Updates(map[string]any{"response_code": 500, "response_type": "application/json"}).Error)
		task.Status = model.TaskStatusFailure
		task.PrivateData.FailureErrorCode = ""
		task.FailReason = ""
		require.NoError(t, task.Update())
		putProjectionReceipt(t, f, row, []byte(`{"error":{"code":"upstream_error","message":"database is locked"}}`))

		gotEN, err := ResolveManagedImageTask(context.Background(), enCaller, "persisted-attempt")
		require.NoError(t, err)
		require.Empty(t, gotEN.Error.UserMessage)
		require.NotContains(t, gotEN.Error.Message, "database is locked")
	})
}
