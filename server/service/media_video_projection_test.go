package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func videoProjectionFixture(t *testing.T) (MediaTaskCaller, *model.VideoSubmission, *model.Task) {
	t.Helper()
	setupVideoContentDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoSubmission{}, &model.VideoBatch{}, &model.DesktopAuthDevice{}))
	caller := MediaTaskCaller{UserID: 1, TokenID: 2, Market: model.WalletMarketDomestic}
	row := &model.VideoSubmission{ID: VideoSubmissionIdentity(caller, "video/attempt"), UserID: 1, TokenID: 2, Market: caller.Market, PublicTaskID: "task_original", State: "accepted", RequestedCount: 1, ReservedQuota: 123, CreatedAt: time.Now().Unix()}
	task := &model.Task{TaskID: row.PublicTaskID, UserId: 1, Platform: model.DoubaoVideoTaskPlatform(), Status: model.TaskStatusSuccess, Quota: 100, PrivateData: model.TaskPrivateData{TokenId: 2, WalletMarket: caller.Market, VideoSubmissionID: row.ID, BillingState: model.TaskBillingSettled}, Data: []byte(`{"video_url":"data:video/mp4;base64,bXVzdC1ub3QtcmVhZA=="}`)}
	require.NoError(t, model.DB.Create(task).Error)
	row.TaskID = task.ID
	require.NoError(t, model.DB.Create(row).Error)
	return caller, row, task
}

func TestManagedVideoProjectionUsesOwnedMetadataOnlyAndOriginalSettlement(t *testing.T) {
	caller, row, task := videoProjectionFixture(t)
	api := newFakeS3()
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{}, ObjectStorageSettings{Bucket: "owned", Keyring: keyring, DeliveryBaseURL: "https://bucket.example.invalid"})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	key, _, err := PrepareManagedVideoUpload(context.Background())
	require.NoError(t, err)
	_, err = store.Put(context.Background(), key, bytes.NewReader([]byte("video bytes")), "video/mp4")
	require.NoError(t, err)
	task.PrivateData.ResultObjectKey = key
	require.NoError(t, task.Update())
	api.getErr = errors.New("media body reads are forbidden")
	puts := api.puts
	queries := 0
	hook := "managed-video-metadata-only"
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "tasks" {
			queries++
			require.Contains(t, tx.Statement.Omits, "data")
			if loaded, ok := tx.Statement.Dest.(*model.Task); ok {
				require.Empty(t, loaded.Data)
			}
		}
	}))
	t.Cleanup(func() { model.DB.Callback().Query().Remove(hook) })
	for range 3 {
		out, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
		require.NoError(t, err)
		require.Equal(t, "completed", out.Status)
		require.Len(t, out.Outputs, 1)
		require.Equal(t, "video", out.Outputs[0].Kind)
		require.Contains(t, out.Outputs[0].URL, "https://bucket.example.invalid/o/")
		require.Equal(t, 123, *out.ReservedQuota)
		require.Equal(t, 100, *out.ChargedQuota)
		require.Equal(t, -23, *out.AdjustmentQuota)
	}
	require.Equal(t, 3, queries)
	require.Equal(t, puts, api.puts)
	var retained model.VideoSubmission
	require.NoError(t, model.DB.First(&retained, "id = ?", row.ID).Error)
	require.Equal(t, row.ReservedQuota, retained.ReservedQuota)
	for _, other := range []MediaTaskCaller{{UserID: 2, TokenID: 2, Market: caller.Market}, {UserID: 1, TokenID: 3, Market: caller.Market}, {UserID: 1, TokenID: 2, Market: model.WalletMarketGlobal}} {
		_, err := ResolveManagedVideoTask(context.Background(), other, "video/attempt")
		require.ErrorIs(t, err, ErrMediaTaskNotFound)
	}
}

func TestManagedVideoProjectionPendingUnknownHiddenAndBatch(t *testing.T) {
	caller, row, task := videoProjectionFixture(t)
	out, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "in_progress", out.Status)
	require.Equal(t, "media_delivery_pending", out.Error.Code)
	require.Equal(t, model.TaskBillingSettled, out.BillingState)
	task.Status = model.TaskStatusReconciling
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "unknown", out.Status)
	task.Properties.Deleted = true
	require.NoError(t, task.Update())
	_, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.ErrorIs(t, err, ErrMediaTaskNotFound)
	task.Properties.Deleted = false
	task.Platform = constant.TaskPlatformFalUpscale
	require.NoError(t, task.Update())
	_, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.ErrorIs(t, err, ErrMediaTaskNotFound)
	// A legacy batch can have RequestedCount=1 yet still own multiple items.
	require.NoError(t, model.DB.Create(&model.VideoBatch{ID: "batch-original", SubmissionID: row.ID}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "media_batch_query_required", out.Error.Code)
	require.Empty(t, out.Outputs)
}

func TestManagedVideoProjectionHonorsModelRestrictionsAndLegacyLink(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	task.Properties.OriginModelName = "discovered-video-model"
	task.PrivateData.VideoSubmissionID = "" // Historical rows retain task/token/market identity.
	require.NoError(t, task.Update())
	caller.ModelLimited = true
	_, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.ErrorIs(t, err, ErrMediaTaskNotFound)
	caller.AllowedModels = map[string]bool{"discovered-video-model": true}
	_, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	task.PrivateData.VideoSubmissionID = "another-attempt"
	require.NoError(t, task.Update())
	_, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.ErrorIs(t, err, ErrMediaTaskNotFound)
}

func TestManagedVideoSigningDoesNotExtendCOSLeaseOrReadBytes(t *testing.T) {
	store, api, signer := setupCOSObjectFixture(t)
	ctx := context.Background()
	key, err := BuildCOSObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0x29}, 16))
	require.NoError(t, err)
	_, err = store.Put(ctx, key, bytes.NewBufferString("video content"), "video/mp4")
	require.NoError(t, err)
	api.getErr = errors.New("content reads are forbidden")
	until := time.Now().Add(time.Minute).Unix()
	require.NoError(t, model.DB.Model(&model.COSObjectLease{}).Where("object_key = ?", key).Update("expires_at", until).Error)
	for range 2 {
		url, err := managedVideoTaskURL(ctx, key)
		require.NoError(t, err)
		require.Contains(t, url, "https://private.cos.example.invalid/")
		require.Greater(t, signer.getTTL, time.Duration(0))
		require.LessOrEqual(t, signer.getTTL, time.Minute)
	}
	var lease model.COSObjectLease
	require.NoError(t, model.DB.First(&lease, "object_key = ?", key).Error)
	require.Equal(t, until, lease.ExpiresAt)
	require.NoError(t, model.DB.Model(&lease).Update("state", "deleting").Error)
	_, err = managedVideoTaskURL(ctx, key)
	require.Error(t, err)
	require.NoError(t, model.DB.Model(&lease).Updates(map[string]any{"state": "active", "expires_at": time.Now().Add(-time.Minute).Unix()}).Error)
	_, err = managedVideoTaskURL(ctx, key)
	require.Error(t, err)
}

func TestManagedVideoClaimWithoutTaskIsUnconfirmedExceptRejection(t *testing.T) {
	caller, row, task := videoProjectionFixture(t)
	require.NoError(t, model.DB.Delete(task).Error)
	for _, state := range []string{"submitting", "accepted", "unknown", "rejected"} {
		require.NoError(t, model.DB.Model(row).Update("state", state).Error)
		out, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
		require.NoError(t, err)
		if state == "rejected" {
			require.Equal(t, "failed", out.Status)
			require.Equal(t, "The original media request was rejected before a task was created.", out.Error.Message)
			require.Empty(t, out.Error.UserMessage)
			require.Empty(t, out.Error.Reason)
		} else {
			require.Equal(t, "unknown", out.Status)
			require.Equal(t, "media_result_unknown", out.Error.Code)
		}
		require.Empty(t, out.Outputs)
	}
}

func TestManagedVideoProjectionSurfacesSanitizedFailureAndRejectionMessages(t *testing.T) {
	caller, row, task := videoProjectionFixture(t)
	task.Status = model.TaskStatusFailure
	task.FailReason = "OutputVideoSensitiveContentDetected: The output video may contain sensitive information: https://internal.example.invalid/video.mp4"
	require.NoError(t, task.Update())

	out, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", out.Status)
	require.NotNil(t, out.Error)
	require.Equal(t, "media_generation_failed", out.Error.Code)
	require.Equal(t, "upstream", out.Error.Category)
	require.Equal(t, "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。", out.Error.Message)
	require.Equal(t, out.Error.Message, out.Error.UserMessage)
	require.Empty(t, out.Error.Reason)

	// Untranslated English parameter errors still strip internal URLs cleanly.
	task.FailReason = "InvalidVideoDuration: The video duration must be between 2 and 12 seconds: https://internal.example.invalid/video.mp4"
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "InvalidVideoDuration: The video duration must be between 2 and 12 seconds", out.Error.Message)
	require.Equal(t, out.Error.Message, out.Error.UserMessage)

	// A JSON reason keeps its original code, translates policy copy for Chinese
	// callers, and keeps gateway templates out of user_message.
	task.FailReason = `{"error":{"code":"InputVideoSensitiveContentDetected","message":"The input video may contain sensitive information (request id: 20260101000000123456789000000000FIXTURE03)"}}`
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "InputVideoSensitiveContentDetected", out.Error.Reason)
	require.Equal(t, "参考视频未通过内容安全审核。请检查并更换参考视频后重新生成。", out.Error.UserMessage)

	task.FailReason = `{"error":{"code":"OutputImageCopyrightRestricted","message":"The output image may be related to copyright restrictions. Request id: 02177618162364000000000000000000000ffffac157dc3be0e19"}}`
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "OutputImageCopyrightRestricted", out.Error.Reason)
	require.Equal(t, "生成图片未通过上游版权审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。", out.Error.UserMessage)
	require.NotContains(t, out.Error.Message, "02177618162364")

	// Polling saves plain localized text in FailReason and preserves the upstream code in PrivateData.FailureErrorCode.
	task.FailReason = "生成视频未通过上游版权审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。"
	task.PrivateData.FailureErrorCode = "OutputVideoSensitiveContentDetected.PolicyViolation"
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "OutputVideoSensitiveContentDetected.PolicyViolation", out.Error.Reason)
	require.Equal(t, task.FailReason, out.Error.UserMessage)
	require.Equal(t, task.FailReason, out.Error.Message)
	task.PrivateData.FailureErrorCode = ""
	task.FailReason = `{"error":{"code":"upstream_unavailable","message":"上游服务暂时异常，请稍后重试 (request id: 20260101000000123456789000000000FIXTURE04)"}}`
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "upstream_unavailable", out.Error.Reason)
	require.Equal(t, "上游服务暂时异常，请稍后重试", out.Error.Message)
	require.Equal(t, "上游服务暂时异常，请稍后重试", out.Error.UserMessage)
	// Polling may save the already rewritten copy as plain text; it has no code.
	task.FailReason = "当前视频生成通道繁忙，本次未扣费，请稍后重试"
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Empty(t, out.Error.Reason)
	require.Equal(t, "rate_limit", out.Error.Category)
	require.Equal(t, task.FailReason, out.Error.Message)
	require.Equal(t, task.FailReason, out.Error.UserMessage)
	// A supplier rate-limit code normalizes cleanly to localized crowded copy
	// with rate_limit category while preserving the original reason code.
	task.FailReason = `{"Response":{"Error":{"Code":"RequestLimitExceeded","Message":"request limit exceeded"}}}`
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "rate_limit", out.Error.Category)
	require.Equal(t, "RequestLimitExceeded", out.Error.Reason)
	require.Equal(t, "当前视频生成通道繁忙，本次未扣费，请稍后重试", out.Error.Message)
	require.Equal(t, "当前视频生成通道繁忙，本次未扣费，请稍后重试", out.Error.UserMessage)

	task.PrivateData.Key = "sk-secret-upstream-key"
	task.FailReason = "upstream failed with key sk-secret-upstream-key"
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "The original media task failed. Check its billing state before starting another attempt.", out.Error.Message)
	require.Empty(t, out.Error.UserMessage, "the generic fallback has no user_message")

	require.NoError(t, model.DB.Delete(task).Error)
	require.NoError(t, model.DB.Model(row).Updates(map[string]any{
		"state":         "rejected",
		"response_code": 400,
		"response_body": `{"error":{"code":"invalid_parameter","message":"The parameter resolution specified in the request is not valid: https://internal.example.invalid/v1/videos"}}`,
	}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", out.Status)
	require.NotNil(t, out.Error)
	require.Equal(t, "media_submission_rejected", out.Error.Code)
	require.Equal(t, "input", out.Error.Category)
	require.Equal(t, "The parameter resolution specified in the request is not valid", out.Error.Message)

	// Local task rejections are stored with common.MessageWithRequestId's suffix
	// (body shape as recorded in production on 2026-11-10).
	require.NoError(t, model.DB.Model(row).Updates(map[string]any{
		"state":         "rejected",
		"response_code": 400,
		"response_body": `{"code":"invalid_audio_parameters","message":"文字太长了，单次最多约 600 个汉字，请删减或分成几段生成 (request id: 202611100917552369763518268d9d6pWAyOgCb)","data":null}`,
	}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "文字太长了，单次最多约 600 个汉字，请删减或分成几段生成", out.Error.Message)

	require.NoError(t, model.DB.Model(row).Updates(map[string]any{
		"state":         "rejected",
		"response_code": 400,
		"response_body": `{"error":{"code":"invalid_parameter","message":"Post \"https://api.example.com/v1\": dial tcp 10.0.0.1:443: connect: connection refused sk-live-secret"}}`,
	}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "The original media request was rejected before a task was created.", out.Error.Message)

	// Our own balance copy says 请充值; it must not become the busy-supplier mask.
	// A zh caller only gets user_message in Chinese; English stays in message.
	require.NoError(t, model.DB.Model(row).Update("request_id", "req_fixture_video_1").Error)
	zhCaller := caller
	zhCaller.Lang = "zh-CN"
	walletCopy := i18n.Translate("zh-CN", i18n.MsgBillingWalletInsufficientEstimate, map[string]any{"Balance": formatWalletQuota(caller.Market, 250000), "Required": formatWalletQuota(caller.Market, 1500000)})
	require.Contains(t, walletCopy, "账户余额不足")
	for _, tc := range []struct {
		status                                       int
		body, category, message, userMessage, reason string
		fixture                                      string
	}{
		{403, `{"code":"insufficient_user_quota","message":"账户余额不足，请充值后重试。当前剩余额度: ¥0.500000, 本次预计需要: ¥3.000000 (request id: 20260101000000123456789000000000FIXTURE02)","data":null}`, MediaErrorCategoryQuotaUser, "账户余额不足，请充值后重试。当前剩余额度: ¥0.500000, 本次预计需要: ¥3.000000", "账户余额不足，请充值后重试。当前剩余额度: ¥0.500000, 本次预计需要: ¥3.000000", "insufficient_user_quota", ""},
		{402, `{"code":"video_reservation_failed","message":"insufficient balance for this video request","data":{"reason":"wallet_quota_insufficient","funding_source":"wallet","required_quota":1500000,"available_quota":250000}}`, MediaErrorCategoryQuotaUser, walletCopy, walletCopy, "wallet_quota_insufficient", "video-rejected-quota-user"},
		{402, `{"code":"video_reservation_failed","message":"insufficient balance for this video request","data":{"reason":"token_quota_insufficient","funding_source":"token","required_quota":1500000}}`, MediaErrorCategoryQuotaUser, "insufficient balance for this video request", "", "token_quota_insufficient", ""},
		{403, `{"code":"access_denied","message":"该令牌无权使用此模型","data":null}`, "authorization", "该令牌无权使用此模型", "该令牌无权使用此模型", "access_denied", "video-rejected-authorization"},
		{503, `{"code":"insufficient_user_quota","message":"cannot reserve original image task","data":null}`, "upstream", "cannot reserve original image task", "", "insufficient_user_quota", ""},
		// Normalized gateway errors surface authoritative localized user_message,
		// and supplier capacity rejections upgrade category to rate_limit.
		{400, `{"code":"upstream_rejected","message":"当前余额较低，任务过多，请充值","data":null}`, "rate_limit", "当前视频生成通道繁忙，本次未扣费，请稍后重试", "当前视频生成通道繁忙，本次未扣费，请稍后重试", "upstream_rejected", ""},
		{400, `{"code":"invalid_parameter","message":"当前余额较低，任务过多，请充值","data":null}`, "rate_limit", "当前视频生成通道繁忙，本次未扣费，请稍后重试", "当前视频生成通道繁忙，本次未扣费，请稍后重试", "invalid_parameter", ""},
		{503, `{"code":"upstream_unavailable","message":"上游服务暂时异常，请稍后重试","data":null}`, "upstream", "上游服务暂时异常，请稍后重试", "上游服务暂时异常，请稍后重试", "upstream_unavailable", ""},
	} {
		require.NoError(t, model.DB.Model(row).Updates(map[string]any{"state": "rejected", "response_code": tc.status, "response_body": tc.body}).Error)
		out, err = ResolveManagedVideoTask(context.Background(), zhCaller, "video/attempt")
		require.NoError(t, err)
		require.Equal(t, "media_submission_rejected", out.Error.Code)
		require.Equal(t, tc.category, out.Error.Category, tc.body)
		require.Equal(t, tc.message, out.Error.Message, tc.body)
		require.Equal(t, tc.reason, out.Error.Reason, tc.body)
		require.Equal(t, "req_fixture_video_1", out.Error.RequestID)
		require.Equal(t, tc.userMessage, out.Error.UserMessage, tc.body)
		if tc.fixture != "" {
			writeMediaWireFixture(t, tc.fixture, out)
		}
	}
	// An en caller never gets a Chinese user_message; message keeps the reason.
	require.NoError(t, model.DB.Model(row).Updates(map[string]any{"response_code": 403, "response_body": `{"code":"access_denied","message":"该令牌无权使用此模型","data":null}`}).Error)
	enCaller := caller
	enCaller.Lang = "en"
	out, err = ResolveManagedVideoTask(context.Background(), enCaller, "video/attempt")
	require.NoError(t, err)
	require.Empty(t, out.Error.UserMessage)
	require.Equal(t, "该令牌无权使用此模型", out.Error.Message)
	// A caller without a resolved language keeps today's passthrough.
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "该令牌无权使用此模型", out.Error.UserMessage)
	require.NoError(t, model.DB.Model(row).Updates(map[string]any{"response_code": 503, "response_body": `{"code":"insufficient_user_quota","message":"cannot reserve original image task","data":null}`}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "cannot reserve original image task", out.Error.UserMessage)
	out, err = ResolveManagedVideoTask(context.Background(), enCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "cannot reserve original image task", out.Error.UserMessage)

	oversized := strings.Repeat("参数超限", 80)
	require.NoError(t, model.DB.Model(row).Updates(map[string]any{
		"state":         "rejected",
		"response_code": 400,
		"response_body": `{"error":{"code":"invalid_parameter","message":"` + oversized + ` sk-live-secret 10.0.0.1"}}`,
	}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.NotContains(t, out.Error.Message, "sk-live-secret")
	require.NotContains(t, out.Error.Message, "10.0.0.1")
	require.LessOrEqual(t, len([]rune(out.Error.Message)), 241)

	syncTask := &model.Task{
		Platform:   constant.TaskPlatformSyncImage,
		Status:     model.TaskStatusFailure,
		FailReason: `Post "https://api.openai.com/v1/images/generations": dial tcp 10.0.0.12:443: connect: connection refused`,
	}
	require.Empty(t, publicProjectedTaskFailReason(syncTask))

	for _, rawMethodErr := range []string{
		`Put "https://beeftv-prod-1250000000.cos.ap-guangzhou.myqcloud.com/mps-transient/v1/abc-in.mp4": context deadline exceeded`,
		`Head "https://beeftv-prod-1250000000.cos.ap-guangzhou.myqcloud.com/mps-transient/v1/abc-in.mp4": EOF`,
		`Delete "https://beeftv-prod-1250000000.cos.ap-guangzhou.myqcloud.com/mps-transient/v1/abc-in.mp4": context canceled`,
	} {
		syncTask.FailReason = rawMethodErr
		require.Empty(t, publicProjectedTaskFailReason(syncTask), rawMethodErr)
	}

	mpsTimeoutTask := &model.Task{
		TaskID:     "task_mps_stage_timeout",
		UserId:     caller.UserID,
		Platform:   constant.TaskPlatformMPSSubtitleErase,
		Status:     model.TaskStatusFailure,
		FailReason: "视频素材同步到上游超时，本次未扣费，请直接重试",
		PrivateData: model.TaskPrivateData{
			TokenId:           caller.TokenID,
			WalletMarket:      caller.Market,
			VideoSubmissionID: row.ID,
			BillingState:      model.TaskBillingRefunded,
		},
	}
	require.NoError(t, model.DB.Create(mpsTimeoutTask).Error)
	require.NoError(t, model.DB.Model(row).Updates(map[string]any{"state": "accepted", "public_task_id": mpsTimeoutTask.TaskID, "task_id": mpsTimeoutTask.ID}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), zhCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", out.Status)
	require.Equal(t, model.TaskBillingRefunded, out.BillingState)
	require.Equal(t, "视频素材同步到上游超时，本次未扣费，请直接重试", out.Error.Message)
	require.Equal(t, "视频素材同步到上游超时，本次未扣费，请直接重试", out.Error.UserMessage)

	syncTask.FailReason = "Your prompt was blocked by the content safety policy. key=sk-secret-key"
	require.Equal(t, "Your prompt was blocked by the content safety policy.", publicProjectedTaskFailReason(syncTask))
}

func TestFinishRejectedVideoTaskPreservesErrorCodeForProjection(t *testing.T) {
	require.Empty(t, extractTaskJSONErrorCode(`{"code":400,"message":"reference images are not supported by this model"}`))
	require.Empty(t, extractTaskJSONErrorCode(`{"code":0,"message":"ok"}`))
	require.Equal(t, "50400", extractTaskJSONErrorCode(`{"error":{"code":50400,"message":"provider error"}}`))
	require.Equal(t, "40001", extractTaskJSONErrorCode(`{"Response":{"Error":{"Code":40001,"Message":"vod error"}}}`))
	require.Equal(t, "OutputVideoSensitiveContentDetected.PolicyViolation", extractTaskJSONErrorCode(`{"error":{"code":"OutputVideoSensitiveContentDetected.PolicyViolation"}}`))
	require.Equal(t, "RequestLimitExceeded", extractTaskJSONErrorCode(`{"Response":{"Error":{"Code":"RequestLimitExceeded"}}}`))

	db := setupVideoDeadlineTestDB(t)
	caller := MediaTaskCaller{UserID: 1, TokenID: 2, Market: model.WalletMarketDomestic, Lang: "zh-CN"}
	subID := VideoSubmissionIdentity(caller, "video/rejected-policy")
	task := deadlineTask(t, db, "task_rejected_policy_code", time.Now().Unix(), "")
	task.PrivateData.TokenId = caller.TokenID
	task.PrivateData.VideoSubmissionID = subID
	task.PrivateData.VideoSubmissionDiagnostic = `{"error":{"code":"InputImageSensitiveContentDetected.PolicyViolation","message":"The input image may contain copyright or portrait restrictions"}}`
	require.NoError(t, db.Save(&task).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: subID, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		PublicTaskID: task.TaskID, TaskID: task.ID, State: "accepted", RequestedCount: 1, ReservedQuota: 1000, CreatedAt: time.Now().Unix(),
	}).Error)

	localizedCopy := "参考图片未通过上游版权审核。请检查并更换参考图片后重新生成。"
	require.NoError(t, finishRejectedVideoTask(context.Background(), &task, localizedCopy))

	out, err := ResolveManagedVideoTask(context.Background(), caller, "video/rejected-policy")
	require.NoError(t, err)
	require.Equal(t, "failed", out.Status)
	require.NotNil(t, out.Error)
	require.Equal(t, "InputImageSensitiveContentDetected.PolicyViolation", out.Error.Reason)
	require.Equal(t, localizedCopy, out.Error.UserMessage)
	require.Equal(t, localizedCopy, out.Error.Message)
}

func TestUpdateVideoSingleTaskPreservesFailureErrorCodeAcrossParsedNewAPIAndReplay(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	var ch model.Channel
	require.NoError(t, db.First(&ch, 343).Error)
	baseURL := "https://example.invalid"
	ch.BaseURL = &baseURL

	task := deadlineTask(t, db, "task_parsed_newapi_fail_code", time.Now().Unix(), "newapi-fail-upstream-1")
	task.Status = model.TaskStatusInProgress
	task.Progress = "50%"
	require.NoError(t, db.Save(&task).Error)

	envelopeBytes, err := common.Marshal(dto.TaskResponse[dto.TaskDto]{
		Code: "success",
		Data: dto.TaskDto{
			Market:           model.WalletMarketEnterprise,
			TaskID:           "newapi-fail-upstream-1",
			Status:           string(model.TaskStatusFailure),
			Progress:         "100%",
			FailReason:       "生成视频未通过上游版权审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。",
			FailureErrorCode: "OutputVideoSensitiveContentDetected.PolicyViolation",
			Data:             nil,
		},
	})
	require.NoError(t, err)

	adaptor := &schedulerTestAdaptor{
		fetch: func(context.Context, string) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(envelopeBytes)))}, nil
		},
	}
	require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, &ch, "newapi-fail-upstream-1", map[string]*model.Task{"newapi-fail-upstream-1": &task}))

	var persisted model.Task
	require.NoError(t, db.First(&persisted, task.ID).Error)
	require.EqualValues(t, model.TaskStatusFailure, persisted.Status)
	require.Equal(t, "OutputVideoSensitiveContentDetected.PolicyViolation", persisted.PrivateData.FailureErrorCode)

	// Older NewAPI upstream nodes that omit failure_error_code and strip Data on
	// enterprise video tasks still recover the canonical code from FailReason.
	legacyTask := deadlineTask(t, db, "task_parsed_newapi_legacy_enterprise", time.Now().Unix(), "newapi-legacy-upstream-1")
	legacyTask.Status = model.TaskStatusInProgress
	legacyTask.Progress = "50%"
	require.NoError(t, db.Save(&legacyTask).Error)

	legacyEnvelopeBytes, err := common.Marshal(dto.TaskResponse[dto.TaskDto]{
		Code: "success",
		Data: dto.TaskDto{
			Market:     model.WalletMarketEnterprise,
			TaskID:     "newapi-legacy-upstream-1",
			Status:     string(model.TaskStatusFailure),
			Progress:   "100%",
			FailReason: "参考图片未通过上游版权审核。请检查并更换参考图片后重新生成。",
			Data:       nil,
		},
	})
	require.NoError(t, err)

	legacyAdaptor := &schedulerTestAdaptor{
		fetch: func(context.Context, string) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(legacyEnvelopeBytes)))}, nil
		},
	}
	require.NoError(t, updateVideoSingleTask(context.Background(), legacyAdaptor, &ch, "newapi-legacy-upstream-1", map[string]*model.Task{"newapi-legacy-upstream-1": &legacyTask}))

	var persistedLegacy model.Task
	require.NoError(t, db.First(&persistedLegacy, legacyTask.ID).Error)
	require.Equal(t, "InputImageSensitiveContentDetected.PolicyViolation", persistedLegacy.PrivateData.FailureErrorCode)

	// A code-less terminal update on a task that already recorded FailureErrorCode
	// must not erase the saved error code.
	codelessTask := deadlineTask(t, db, "task_codeless_replay_keep_code", time.Now().Unix(), "codeless-upstream-2")
	codelessTask.Status = model.TaskStatusInProgress
	codelessTask.Progress = "50%"
	codelessTask.PrivateData.FailureErrorCode = "InputImageSensitiveContentDetected.PolicyViolation"
	require.NoError(t, db.Save(&codelessTask).Error)

	codelessAdaptor := &schedulerTestAdaptor{
		fetch: func(context.Context, string) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"status":"failed"}`))}, nil
		},
		parse: func([]byte) (*relaycommon.TaskInfo, error) {
			return &relaycommon.TaskInfo{
				TaskID:    "codeless-upstream-2",
				Status:    model.TaskStatusFailure,
				Reason:    "参考图片未通过上游版权审核。请检查并更换参考图片后重新生成。",
				ErrorCode: "",
			}, nil
		},
	}
	require.NoError(t, updateVideoSingleTask(context.Background(), codelessAdaptor, &ch, "codeless-upstream-2", map[string]*model.Task{"codeless-upstream-2": &codelessTask}))

	var persistedCodeless model.Task
	require.NoError(t, db.First(&persistedCodeless, codelessTask.ID).Error)
	require.Equal(t, "InputImageSensitiveContentDetected.PolicyViolation", persistedCodeless.PrivateData.FailureErrorCode)
}

func TestTaskErrorCodeSanitizationPrecedenceAndClaimConsistency(t *testing.T) {
	unsafeCodes := []string{
		"https://internal.example.invalid/v1/videos",
		"10.0.0.1",
		"10.0.0.1:443",
		"02177618162364000000000000000000000ffffac157dc3be0e19",
		"20260101000000123456789000000000FIXTURE03",
		"req_abc123",
		"sk-live-secret",
		strings.Repeat("a", 129),
		"err with spaces",
		"0",
		"400",
		"503",
		"failed",
		"video_generation_failed",
	}
	for _, unsafe := range unsafeCodes {
		require.Empty(t, sanitizePublicTaskErrorCode(unsafe), "unsafe code leaked: %q", unsafe)
		task := &model.Task{
			Status:      model.TaskStatusFailure,
			FailReason:  `{"error":{"code":"` + unsafe + `","message":"Upstream error"}}`,
			PrivateData: model.TaskPrivateData{FailureErrorCode: unsafe},
		}
		require.Empty(t, PublicTaskFailureErrorCode(task), "PublicTaskFailureErrorCode leaked %q", unsafe)
		_, code, _ := publicProjectedTaskFailCause(task)
		require.Empty(t, code, "publicProjectedTaskFailCause leaked %q", unsafe)
	}

	caller, row, task := videoProjectionFixture(t)
	task.Status = model.TaskStatusFailure
	task.PrivateData.Key = "deadline-key"
	task.PrivateData.FailureErrorCode = "deadline-key"
	task.FailReason = `{"error":{"code":"deadline-key","message":"provider failure"}}`
	require.Empty(t, PublicTaskFailureErrorCode(task))
	_, code, _ := publicProjectedTaskFailCause(task)
	require.Empty(t, code)

	// Authoritative PrivateData.FailureErrorCode takes precedence over legacy JSON FailReason.
	task.PrivateData.Key = ""
	task.FailReason = `{"error":{"code":"OutputMediaCopyrightRestricted","message":"Generated output triggered copyright restrictions. Please adjust the prompt or reference assets and try again"}}`
	task.PrivateData.FailureErrorCode = "OutputVideoSensitiveContentDetected.PolicyViolation"
	require.NoError(t, task.Update())
	require.Equal(t, "OutputVideoSensitiveContentDetected.PolicyViolation", PublicTaskFailureErrorCode(task))

	out, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "OutputVideoSensitiveContentDetected.PolicyViolation", out.Error.Reason)

	// Claim-level rejection drops HTTP status numbers (e.g. 400) and retains numeric provider codes (e.g. 50400).
	require.NoError(t, model.DB.Delete(task).Error)
	require.NoError(t, model.DB.Model(row).Updates(map[string]any{
		"state":         "rejected",
		"response_code": 400,
		"response_body": `{"code":400,"message":"bad input"}`,
	}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Empty(t, out.Error.Reason)
	require.Equal(t, "bad input", out.Error.Message)

	require.NoError(t, model.DB.Model(row).Updates(map[string]any{
		"state":         "rejected",
		"response_code": 400,
		"response_body": `{"error":{"code":50400,"message":"provider rejected"}}`,
	}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "50400", out.Error.Reason)
	require.Equal(t, "provider rejected", out.Error.Message)

	require.NoError(t, model.DB.Model(row).Updates(map[string]any{
		"state":         "rejected",
		"response_code": 400,
		"response_body": `{"code":"400","message":"bad string status"}`,
	}).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Empty(t, out.Error.Reason)
	require.Equal(t, "bad string status", out.Error.Message)
}

func TestTruncatedDiagnosticFaceRecoveryAndEnterpriseResolverParity(t *testing.T) {
	// 1. Truncated >8KB rejection diagnostic preserves error.code both via gjson prefix
	// parsing and via FinishFailedVideoSubmit capture before truncation.
	truncatedJSON := `{"error":{"code":"InputImageSensitiveContentDetected.PolicyViolation","message":"` + strings.Repeat("x", 9000)
	require.Equal(t, "InputImageSensitiveContentDetected.PolicyViolation", extractTaskJSONErrorCode(truncatedJSON[:8192]))

	db := setupVideoDeadlineTestDB(t)
	caller := MediaTaskCaller{UserID: 1, TokenID: 2, Market: model.WalletMarketDomestic, Lang: "zh-CN"}
	subID := VideoSubmissionIdentity(caller, "video/truncated-diag")
	truncTask := deadlineTask(t, db, "task_truncated_diag_code", time.Now().Unix(), "")
	truncTask.PrivateData.TokenId = caller.TokenID
	truncTask.PrivateData.VideoSubmissionID = subID
	require.NoError(t, db.Save(&truncTask).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: subID, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		PublicTaskID: truncTask.TaskID, TaskID: truncTask.ID, State: "accepted", RequestedCount: 1, ReservedQuota: 1000, CreatedAt: time.Now().Unix(),
	}).Error)

	hugeWithTrailingCode := `{"payload":"` + strings.Repeat("y", 9000) + `","error":{"code":"OutputVideoSensitiveContentDetected.PolicyViolation"}}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(VideoSubmissionSentKey, true)
	c.Set("video_submission_rejected", true)
	c.Set(VideoProviderDiagnosticKey, hugeWithTrailingCode)
	c.Set(VideoProviderStatusKey, 400)
	SetReservedVideoTask(c, &truncTask)
	FinishFailedVideoSubmit(c, "生成视频未通过上游版权审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。")

	var gotTrunc model.Task
	require.NoError(t, db.First(&gotTrunc, truncTask.ID).Error)
	require.Equal(t, "OutputVideoSensitiveContentDetected.PolicyViolation", gotTrunc.PrivateData.FailureErrorCode)

	// 2. Poll-detected face/privacy rejection finalized without diagnostic persists FailureErrorCode
	// and localizes both recovered rows and legacy rows whose FailReason holds a bare policy code.
	faceSubID := VideoSubmissionIdentity(caller, "video/face-recovery-empty-diag")
	faceTask := deadlineTask(t, db, "task_face_recovery_empty_diag", time.Now().Unix(), "up-face-1")
	faceTask.PrivateData.TokenId = caller.TokenID
	faceTask.PrivateData.VideoSubmissionID = faceSubID
	faceTask.PrivateData.VideoSubmissionDiagnostic = ""
	require.NoError(t, db.Save(&faceTask).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: faceSubID, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		PublicTaskID: faceTask.TaskID, TaskID: faceTask.ID, State: "accepted", RequestedCount: 1, ReservedQuota: 1000, CreatedAt: time.Now().Unix(),
	}).Error)

	require.NoError(t, finishRejectedVideoTask(context.Background(), &faceTask, "InputImageSensitiveContentDetected.PrivacyInformation"))
	out, err := ResolveManagedVideoTask(context.Background(), caller, "video/face-recovery-empty-diag")
	require.NoError(t, err)
	require.Equal(t, "InputImageSensitiveContentDetected.PrivacyInformation", out.Error.Reason)
	require.Equal(t, "参考图片疑似包含真人形象，该模型拒绝生成。请检查并更换参考图片后重新生成。", out.Error.UserMessage)

	// Legacy bare-code row without FailureErrorCode also localizes cleanly.
	faceTask.PrivateData.FailureErrorCode = ""
	require.NoError(t, db.Save(&faceTask).Error)
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/face-recovery-empty-diag")
	require.NoError(t, err)
	require.Equal(t, "参考图片疑似包含真人形象，该模型拒绝生成。请检查并更换参考图片后重新生成。", out.Error.UserMessage)

	// 3. Enterprise supplier-token redaction parity across public DTO, managed projection, and operator view.
	entCaller := MediaTaskCaller{UserID: 1, TokenID: 2, Market: model.WalletMarketEnterprise, Lang: "zh-CN"}
	entSubID := VideoSubmissionIdentity(entCaller, "video/ent-provider-token-code")
	entTask := model.Task{
		TaskID:     "task_ent_provider_code",
		UserId:     entCaller.UserID,
		Platform:   model.DoubaoVideoTaskPlatform(),
		Status:     model.TaskStatusFailure,
		FailReason: "上游服务暂时异常，请稍后重试",
		Properties: model.Properties{VideoProvider: "tencent-vod"},
		PrivateData: model.TaskPrivateData{
			TokenId:           entCaller.TokenID,
			WalletMarket:      model.WalletMarketEnterprise,
			VideoSubmissionID: entSubID,
			BillingState:      model.TaskBillingRefunded,
			FailureErrorCode:  "tencent-vod_internal_err",
		},
	}
	require.NoError(t, db.Create(&entTask).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: entSubID, UserID: entCaller.UserID, TokenID: entCaller.TokenID, Market: entCaller.Market,
		PublicTaskID: entTask.TaskID, TaskID: entTask.ID, State: "accepted", RequestedCount: 1, CreatedAt: time.Now().Unix(),
	}).Error)

	require.Empty(t, PublicTaskFailureErrorCode(&entTask))
	require.Equal(t, "tencent-vod_internal_err", ResolvedTaskFailureCode(&entTask, true))
	entOut, err := ResolveManagedVideoTask(context.Background(), entCaller, "video/ent-provider-token-code")
	require.NoError(t, err)
	require.Empty(t, entOut.Error.Reason)
}

func TestManagedVideoTaskUsageProjection(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	api := newFakeS3()
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x3a), nil)
	require.NoError(t, err)
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{}, ObjectStorageSettings{
		Bucket: "owned", Keyring: keyring, DeliveryBaseURL: "https://bucket.example.invalid",
	})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	objKey, _, err := PrepareManagedVideoUpload(context.Background())
	require.NoError(t, err)
	_, err = store.Put(context.Background(), objKey, bytes.NewReader([]byte("video bytes")), "video/mp4")
	require.NoError(t, err)

	// 1. Settled video_tokens task (Seedance): exposes billing_mode, total_tokens, completion_tokens, resolution, output_seconds; omits internal prices.
	task.Quota = 108900
	task.PrivateData.ResultObjectKey = objKey
	task.PrivateData.BillingState = model.TaskBillingSettled
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		BillingCurrency: "CNY",
		VideoSecondBilling: map[string]any{
			"billing_mode":          "video_tokens",
			"total_tokens":          108900,
			"resolution":            "720p",
			"output_seconds":        5.0,
			"currency":              "CNY",
			"price_per_million_cny": 2.0,
		},
	}
	require.NoError(t, task.Update())

	out, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "completed", out.Status)
	require.NotEmpty(t, out.Usage)
	var usageMap map[string]any
	require.NoError(t, common.Unmarshal(out.Usage, &usageMap))
	require.Equal(t, "video_tokens", usageMap["billing_mode"])
	require.EqualValues(t, 108900, usageMap["total_tokens"])
	require.EqualValues(t, 108900, usageMap["completion_tokens"])
	require.Equal(t, "720p", usageMap["resolution"])
	require.EqualValues(t, 5, usageMap["output_seconds"])
	require.NotContains(t, usageMap, "price_per_million_cny")
	require.NotContains(t, usageMap, "settled_amount_cny")

	// 2. Settled video_seconds task without total_seconds (MAGI-2 shape): computes total_seconds cleanly.
	task.Quota = 6300000
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		BillingCurrency: "CNY",
		VideoSecondBilling: map[string]any{
			"billing_mode":   "video_seconds",
			"resolution":     "1080p",
			"output_seconds": 21.0,
			"currency":       "CNY",
			"per_second_cny": 0.6,
		},
	}
	require.NoError(t, task.Update())

	outSec, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.NotEmpty(t, outSec.Usage)
	usageMap = nil
	require.NoError(t, common.Unmarshal(outSec.Usage, &usageMap))
	require.Equal(t, "video_seconds", usageMap["billing_mode"])
	require.Equal(t, "1080p", usageMap["resolution"])
	require.EqualValues(t, 21, usageMap["output_seconds"])
	require.EqualValues(t, 21, usageMap["total_seconds"])
	require.NotContains(t, usageMap, "per_second_cny")

	// 3. Pending delivery (ResultObjectKey empty -> in_progress) omits usage until delivery finishes.
	task.PrivateData.ResultObjectKey = ""
	require.NoError(t, task.Update())
	outDelivering, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "in_progress", outDelivering.Status)
	require.Empty(t, outDelivering.Usage)

	// 4. Input-inclusive video_tokens (WAND) omits misleading completion_tokens while exposing total_tokens.
	task.PrivateData.ResultObjectKey = objKey
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		BillingCurrency: "CNY",
		VideoSecondBilling: map[string]any{
			"billing_mode":        "video_tokens",
			"total_tokens":        217800,
			"resolution":          "720p",
			"output_seconds":      5.0,
			"input_video_seconds": 5.0,
		},
	}
	require.NoError(t, task.Update())
	outWand, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	usageMap = nil
	require.NoError(t, common.Unmarshal(outWand.Usage, &usageMap))
	require.EqualValues(t, 217800, usageMap["total_tokens"])
	require.NotContains(t, usageMap, "completion_tokens")

	// 5. Internal fal_invoice fails closed; mps_video_seconds exposes safe video_seconds without internal keys.
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		BillingCurrency: "CNY",
		VideoSecondBilling: map[string]any{
			"billing_mode": "fal_invoice",
			"usd_cny":      7.1,
			"markup":       1.5,
		},
	}
	require.NoError(t, task.Update())
	outFal, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Empty(t, outFal.Usage)

	task.PrivateData.BillingContext = &model.TaskBillingContext{
		BillingCurrency: "CNY",
		VideoSecondBilling: map[string]any{
			"billing_mode":        "mps_video_seconds",
			"rate_cny_per_minute": 3.0,
			"markup":              1.5,
			"output_seconds":      12.0,
			"resolution":          "1080p",
		},
	}
	require.NoError(t, task.Update())
	outMPS, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	usageMap = nil
	require.NoError(t, common.Unmarshal(outMPS.Usage, &usageMap))
	require.Equal(t, "video_seconds", usageMap["billing_mode"])
	require.EqualValues(t, 12, usageMap["total_seconds"])
	require.NotContains(t, usageMap, "rate_cny_per_minute")
	require.NotContains(t, usageMap, "markup")

	// 6. Settled managed audio task exposes audio_tokens from Task.Data (including Omit("data") DB reload).
	audioTask := &model.Task{
		TaskID:   "task_audio_usage_1",
		UserId:   caller.UserID,
		Platform: constant.TaskPlatformManagedAudio,
		Status:   model.TaskStatusSuccess,
		Quota:    50000,
		Data:     []byte(`{"task_id":"local:task_audio_usage_1","status":"SUCCESS","total_tokens":420}`),
		PrivateData: model.TaskPrivateData{
			TokenId:         caller.TokenID,
			WalletMarket:    caller.Market,
			ResultObjectKey: objKey,
			BillingState:    model.TaskBillingSettled,
		},
	}
	require.NoError(t, model.DB.Create(audioTask).Error)
	audioWithoutData := *audioTask
	audioWithoutData.Data = nil
	audioUsage := projectManagedMediaTaskUsage(context.Background(), &audioWithoutData)
	require.NotEmpty(t, audioUsage)
	usageMap = nil
	require.NoError(t, common.Unmarshal(audioUsage, &usageMap))
	require.Equal(t, "audio_tokens", usageMap["billing_mode"])
	require.EqualValues(t, 420, usageMap["total_tokens"])

	// 7. Pending, shortfall, and failed/refunded tasks fail closed (empty usage).
	task.PrivateData.BillingShortfallQuota = 100
	require.NoError(t, task.Update())
	outShortfall, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Empty(t, outShortfall.Usage)

	task.PrivateData.BillingShortfallQuota = 0
	task.Status = model.TaskStatusFailure
	task.PrivateData.BillingState = model.TaskBillingRefunded
	require.NoError(t, task.Update())
	outFailed, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Empty(t, outFailed.Usage)
}

func TestManagedVideoProjectionDirectDeliveryAndAntiSpoofing(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	const directURL = "https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/direct-video.mp4?X-Tos-Expires=86400"

	// 1. Settled direct video task returns official URL with metadata.delivery="direct" and usage, with zero COS store configured.
	task.PrivateData.DirectVideoDelivery = true
	task.PrivateData.ResultURL = directURL
	task.PrivateData.ResultObjectKey = ""
	task.PrivateData.VideoDeliveryState = ""
	task.PrivateData.BillingState = model.TaskBillingSettled
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		BillingCurrency: "CNY",
		VideoSecondBilling: map[string]any{
			"billing_mode":   "video_tokens",
			"total_tokens":   108900,
			"resolution":     "720p",
			"output_seconds": 5.0,
		},
	}
	require.NoError(t, task.Update())

	out, err := ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "completed", out.Status)
	require.Nil(t, out.Error)
	require.Len(t, out.Outputs, 1)
	require.Equal(t, "video", out.Outputs[0].Kind)
	require.Equal(t, directURL, out.Outputs[0].URL)
	require.Equal(t, `"direct"`, string(out.Metadata["delivery"]))
	require.NotEmpty(t, out.Usage)

	// 2. Anti-spoofing: without DirectVideoDelivery=true, the exact same official URL stays in_progress (never leaked).
	task.PrivateData.DirectVideoDelivery = false
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "in_progress", out.Status)
	require.NotNil(t, out.Error)
	require.Equal(t, "media_delivery_pending", out.Error.Code)
	require.Empty(t, out.Outputs)

	// 3. Unsettled billing keeps direct video in_progress even with valid URL.
	task.PrivateData.DirectVideoDelivery = true
	task.PrivateData.BillingState = "pending"
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "in_progress", out.Status)
	require.Empty(t, out.Outputs)

	// 4. Invalid/unsafe direct URL fails terminally with media_delivery_failed (never loops in pending).
	task.PrivateData.BillingState = model.TaskBillingSettled
	task.PrivateData.ResultURL = "https://127.0.0.1/private.mp4"
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", out.Status)
	require.NotNil(t, out.Error)
	require.Equal(t, "media_delivery_failed", out.Error.Code)
	require.Empty(t, out.Outputs)

	// 5. Direct-flagged task that already has a managed ResultObjectKey serves managed COS without metadata.delivery.
	api := newFakeS3()
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x2c), nil)
	require.NoError(t, err)
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{}, ObjectStorageSettings{Bucket: "owned", Keyring: keyring, DeliveryBaseURL: "https://bucket.example.invalid"})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	key, _, err := PrepareManagedVideoUpload(context.Background())
	require.NoError(t, err)
	_, err = store.Put(context.Background(), key, bytes.NewReader([]byte("video bytes")), "video/mp4")
	require.NoError(t, err)
	task.PrivateData.ResultURL = directURL
	task.PrivateData.ResultObjectKey = key
	require.NoError(t, task.Update())
	out, err = ResolveManagedVideoTask(context.Background(), caller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "completed", out.Status)
	require.Len(t, out.Outputs, 1)
	require.Contains(t, out.Outputs[0].URL, "https://bucket.example.invalid/o/")
	require.NotContains(t, out.Metadata, "delivery")
}

func TestManagedVideoProjectionLocalizesWan3SlotAndHistoricalErrors(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	task.Status = model.TaskStatusFailure
	task.PrivateData.BillingState = model.TaskBillingRefunded
	task.PrivateData.FailureErrorCode = "InvalidParameter"
	task.PrivateData.ReferenceMediaKinds = []string{"image", "audio"}
	task.FailReason = "task failed, code: InvalidParameter , message: Duration should be at most 15s, got 16.747s (media[2], url: )"
	require.NoError(t, task.Update())

	zhCaller := caller
	zhCaller.Lang = "zh-CN"
	outZH, err := ResolveManagedVideoTask(context.Background(), zhCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", outZH.Status)
	require.NotNil(t, outZH.Error)
	require.Equal(t, "InvalidParameter", outZH.Error.Reason)
	require.Equal(t, "第 1 段参考音频（@音频1）时长超出上限（当前约 16.7 秒，上限 15 秒），本次未扣费，请裁剪到 15 秒以内后重试", outZH.Error.UserMessage)
	require.Equal(t, outZH.Error.UserMessage, outZH.Error.Message)

	enCaller := caller
	enCaller.Lang = "en"
	outEN, err := ResolveManagedVideoTask(context.Background(), enCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", outEN.Status)
	require.NotNil(t, outEN.Error)
	require.Equal(t, "Reference audio #1 (@audio1) duration exceeds the limit (current 16.7s, max 15s); no charge was incurred, please trim to at most 15s and retry", outEN.Error.UserMessage)
	require.Equal(t, outEN.Error.UserMessage, outEN.Error.Message)

	// Historical task without ReferenceMediaKinds never guesses a wrong @图片2/@音频2.
	task.PrivateData.ReferenceMediaKinds = nil
	require.NoError(t, task.Update())
	outHist, err := ResolveManagedVideoTask(context.Background(), zhCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "第 2 个参考素材（视频或音频）时长超出上限（当前约 16.7 秒，上限 15 秒），本次未扣费，请裁剪到 15 秒以内后重试", outHist.Error.UserMessage)
	require.NotContains(t, outHist.Error.UserMessage, "@图片")
	require.NotContains(t, outHist.Error.UserMessage, "@音频")

	// Lifecycle reconciliation refund projects actionable Chinese copy for zh callers.
	task.PrivateData.FailureErrorCode = ""
	task.FailReason = VideoReconcileRefundReason
	require.NoError(t, task.Update())
	outReconcile, err := ResolveManagedVideoTask(context.Background(), zhCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "模型服务未在规定时间内确认接收任务，预扣费用已自动退回，请直接重试", outReconcile.Error.UserMessage)

	// HappyWan 0-based media[4] maps to @图片5 with actionable zh/en pixel guidance.
	task.PrivateData.FailureErrorCode = "InvalidParameter"
	task.PrivateData.ReferenceMediaKinds = []string{"image", "image", "image", "image", "image", "image", "image", "video"}
	task.FailReason = "task failed, code: InvalidParameter , message: media[4]: Media dimensions are outside the supported range"
	require.NoError(t, task.Update())
	outHWZH, err := ResolveManagedVideoTask(context.Background(), zhCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", outHWZH.Status)
	require.NotNil(t, outHWZH.Error)
	require.Equal(t, "第 5 张参考图（@图片5）尺寸超出模型支持范围（单边像素需在 240–8000 之间，且长宽比不超过 8:1），本次未扣费，请调整该图片分辨率或裁切比例后重试", outHWZH.Error.UserMessage)
	require.Equal(t, outHWZH.Error.UserMessage, outHWZH.Error.Message)

	outHWEN, err := ResolveManagedVideoTask(context.Background(), enCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "Reference image #5 (@image5) pixel dimensions are out of range (each side must be 240–8000 px with aspect ratio <= 8:1); no charge was incurred, please resize or crop the image and retry", outHWEN.Error.UserMessage)
	require.Equal(t, outHWEN.Error.UserMessage, outHWEN.Error.Message)

	// Self-hosted MiniMax-H3 SGLang HTTP 400 surfaces specific actionable copy (not generic).
	task.Platform = constant.TaskPlatform("66") // ChannelTypeFal
	task.PrivateData.FailureErrorCode = "video_generation_failed"
	task.PrivateData.ReferenceMediaKinds = nil
	task.FailReason = `Upstream HTTP error (HTTP 400): {"detail":"reference image ratio must be within the inclusive range 1:4 to 4:1, got 400x2000"}`
	require.NoError(t, task.Update())
	outH3ZH, err := ResolveManagedVideoTask(context.Background(), zhCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "failed", outH3ZH.Status)
	require.NotNil(t, outH3ZH.Error)
	require.Equal(t, "参考图比例过长或过扁（当前 400×2000 像素，约 1:5，需在 1:4 到 4:1 之间），本次未扣费，请裁剪图片比例后重试", outH3ZH.Error.UserMessage)
	require.Equal(t, outH3ZH.Error.UserMessage, outH3ZH.Error.Message)
	outH3EN, err := ResolveManagedVideoTask(context.Background(), enCaller, "video/attempt")
	require.NoError(t, err)
	require.Equal(t, "Reference image aspect ratio is out of range (current 400×2000 px, about 1:5; must be between 1:4 and 4:1). You were not charged. Please crop the image and retry", outH3EN.Error.UserMessage)
	require.Equal(t, outH3EN.Error.UserMessage, outH3EN.Error.Message)
	_, _, generic := publicProjectedTaskFailCauseForLang(task, true)
	require.False(t, generic, "H3 aspect ratio 400 must be projected as a specific user-actionable cause")
}

func TestManagedAudioProjectionDirectDelivery(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	const audioURL = "https://store.vod-qcloud.com/generated/audio-1.mp3?sign=abc"
	task.Platform = constant.TaskPlatformManagedAudio
	task.PrivateData.DirectVideoDelivery = true
	task.PrivateData.ResultURL = audioURL
	task.PrivateData.ResultObjectKey = ""
	require.NoError(t, task.Update())

	out, err := ResolveManagedTask(context.Background(), caller, "video/attempt", "audio")
	require.NoError(t, err)
	require.Equal(t, "completed", out.Status)
	require.Nil(t, out.Error)
	require.Len(t, out.Outputs, 1)
	require.Equal(t, "audio", out.Outputs[0].Kind)
	require.Equal(t, audioURL, out.Outputs[0].URL)
	require.Equal(t, `"direct"`, string(out.Metadata["delivery"]))
}

func TestManagedTaskProjectionExposesProgress(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	task.Platform = constant.TaskPlatformMPSUpscale
	task.Status = model.TaskStatusInProgress
	task.Progress = "45%"
	require.NoError(t, task.Update())

	out, err := ResolveManagedTask(context.Background(), caller, "video/attempt", "upscale")
	require.NoError(t, err)
	require.Equal(t, "in_progress", out.Status)
	require.Equal(t, `45`, string(out.Metadata["progress"]))

	task.Status = model.TaskStatusSuccess
	task.Progress = "100%"
	task.PrivateData.ResultObjectKey = ""
	task.PrivateData.VideoDeliveryState = "pending"
	require.NoError(t, task.Update())

	pending, err := ResolveManagedTask(context.Background(), caller, "video/attempt", "upscale")
	require.NoError(t, err)
	require.Equal(t, "in_progress", pending.Status)
	require.Equal(t, `99`, string(pending.Metadata["progress"]))

	// Completed direct video delivery reports 100 (never stale 99).
	task.Platform = constant.TaskPlatformManagedAudio
	task.Progress = "85%"
	task.PrivateData.DirectVideoDelivery = true
	task.PrivateData.ResultURL = "https://store.vod-qcloud.com/generated/audio-prog.mp3?sign=abc"
	task.PrivateData.VideoDeliveryState = ""
	require.NoError(t, task.Update())
	completed, err := ResolveManagedTask(context.Background(), caller, "video/attempt", "audio")
	require.NoError(t, err)
	require.Equal(t, "completed", completed.Status)
	require.Equal(t, `100`, string(completed.Metadata["progress"]))

	// Invalid direct URL flips status to failed and must NOT leak progress metadata.
	task.PrivateData.ResultURL = "http://invalid-direct-url"
	require.NoError(t, task.Update())
	failed, err := ResolveManagedTask(context.Background(), caller, "video/attempt", "audio")
	require.NoError(t, err)
	require.Equal(t, "failed", failed.Status)
	_, hasFailedProgress := failed.Metadata["progress"]
	require.False(t, hasFailedProgress)
}
