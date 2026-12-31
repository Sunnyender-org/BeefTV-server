package service

import (
	"context"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWhatsTokenExplicitUnavailableBoundary(t *testing.T) {
	body := []byte(`{"error":{"code":"model_temporarily_unavailable","message":"无可用线路：当前售价档位 standard 暂无可用线路"}}`)
	require.True(t, VideoProviderExplicitlyUnavailable("https://www.whatstoken.ai", 503, body))
	for _, tc := range []struct {
		url    string
		status int
		body   []byte
	}{
		{"https://other.example", 503, body}, {"https://whatstoken.ai.evil.example", 503, body}, {"https://whatstoken.ai", 504, body},
		{"https://whatstoken.ai", 503, []byte(`{"error":{"code":"internal_error","message":"无可用线路"}}`)},
		{"https://whatstoken.ai", 503, []byte(`{"id":"accepted","error":{"code":"model_temporarily_unavailable","message":"无可用线路"}}`)},
		{"https://whatstoken.ai", 503, []byte(`<html>503</html>`)},
	} {
		require.False(t, VideoProviderExplicitlyUnavailable(tc.url, tc.status, tc.body))
	}
}
func TestManagedAudioExplicitRejectionBoundary(t *testing.T) {
	body := []byte(`{"error":{"code":"502001","message":"synthesis failed: tts failed: you don't have access to this voice_id","message_zh":"后端语音服务返回业务错误","type":"CodeUpstreamError","source":"upstream","upstream_status":"502"}}`)
	require.True(t, ManagedAudioExplicitlyRejected(502, body))
	require.True(t, ManagedAudioExplicitlyRejected(502, []byte(`{"error":{"code":"502001","message_zh":"后端语音服务返回业务错误","type":"CodeUpstreamError"}}`)))
	require.True(t, ManagedAudioExplicitlyRejected(502, []byte(`{"base_resp":{"status_code":1000,"status_msg":"rejected"}}`)))
	for _, tc := range []struct {
		status int
		body   []byte
	}{
		{504, body},
		{503, body},
		{502, []byte(`{}`)},
		{502, []byte(`<html>502 Bad Gateway</html>`)},
		{502, []byte(`{"error":{"code":"502000","message":"gateway timeout","type":"GatewayError"}}`)},
		{502, []byte(`{"error":{"code":"502001","message":"missing type"}}`)},
		{502, []byte(`{"data":{"status":1}}`)},
		{502, []byte(`{"data":{"status":2,"audio":"https://media.example/audio.mp3"},"error":{"code":"502001","type":"CodeUpstreamError","message":"partial"}}`)},
		{502, []byte(`{"data":{"status":2,"audio":"https://media.example/audio.mp3"},"base_resp":{"status_code":1000}}`)},
		{502, []byte(`{"Response":{"Error":{"Code":"InternalError","Message":"vod 502 stays unknown"}}}`)},
	} {
		require.False(t, ManagedAudioExplicitlyRejected(tc.status, tc.body), string(tc.body))
	}
}
func TestUnknownSubmissionRetainsDiagnosticWithoutRefund(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	task := deadlineTask(t, db, "task_unknown_diagnostic", time.Now().Unix(), "")
	task.PrivateData.VideoSubmissionDiagnostic = "upstream uncertain"
	task.PrivateData.VideoSubmissionHTTPStatus = 503
	require.NoError(t, model.PersistVideoSubmissionUnknown(context.Background(), &task))
	var got model.Task
	require.NoError(t, db.First(&got, task.ID).Error)
	require.Equal(t, model.TaskStatusReconciling, got.Status)
	require.Equal(t, 1000, got.Quota)
	require.Equal(t, "upstream uncertain", got.PrivateData.VideoSubmissionDiagnostic)
	require.Equal(t, 503, got.PrivateData.VideoSubmissionHTTPStatus)
}
func TestExplicitSubmissionRejectionRefundsOnlyOnce(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	task := deadlineTask(t, db, "task_explicit_rejection", time.Now().Unix(), "")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(VideoSubmissionSentKey, true)
	c.Set("video_submission_rejected", true)
	c.Set(VideoProviderDiagnosticKey, `{"error":{"code":"model_temporarily_unavailable","message":"无可用线路"}}`)
	c.Set(VideoProviderStatusKey, 503)
	SetReservedVideoTask(c, &task)
	FinishFailedVideoSubmit(c, "unavailable")
	FinishFailedVideoSubmit(c, "unavailable")
	var got model.Task
	require.NoError(t, db.First(&got, task.ID).Error)
	require.EqualValues(t, model.TaskStatusFailure, got.Status)
	require.Zero(t, got.Quota)
	require.Contains(t, got.FailReason, "model_temporarily_unavailable")
	require.Contains(t, got.PrivateData.VideoSubmissionDiagnostic, "model_temporarily_unavailable")
	require.Equal(t, 503, got.PrivateData.VideoSubmissionHTTPStatus)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 3000, user.Quota)
}

func TestArkSeedAudioExplicitRejectionBoundary(t *testing.T) {
	body := []byte(`{"error":{"code":"InternalServiceError","message":"The service encountered an unexpected internal error. Request id: 021798101430005139663acfcb9459f67ee30b34f6b9765d9ec52","param":"","type":"InternalServerError"}}`)
	require.True(t, ArkSeedAudioExplicitlyRejected(500, body))
	for _, tc := range []struct {
		status int
		body   []byte
	}{
		{502, body},
		{503, body},
		{504, body},
		{408, body},
		{500, []byte(`{"error":{"message":"upstream panic"}}`)},
		{500, []byte(`{"error":{"code":"InternalError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"error":{"code":"InternalServiceError","message":"boom","type":"OtherError"}}`)},
		{500, []byte(`{"error":{"code":"InternalServiceError","message":"","type":"InternalServerError"}}`)},
		{500, []byte(`<html>500 Internal Server Error</html>`)},
		{500, []byte(`{"id":"ark-123","error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"content":{"audios":[{"url":"https://media.example/a.mp3"}]},"error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"content":{"video_url":"https://media.example/v.mp4"},"error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"content":{"subtitles":[{"format":"srt","url":"https://media.example/s.srt"}]},"error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"content":{"subtitles_source":[{"format":"srt","url":"https://media.example/src.srt"}]},"error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"output":{"url":"https://media.example/out.mp3"},"error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"data":{"url":"https://media.example/out.mp3"},"error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"usage":{"tokens":10},"error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"usage":{"duration_ms":1200},"error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
		{500, []byte(`{"usage":{"final_duration_ms":1200},"error":{"code":"InternalServiceError","message":"boom","type":"InternalServerError"}}`)},
	} {
		require.False(t, ArkSeedAudioExplicitlyRejected(tc.status, tc.body), "status=%d body=%s", tc.status, string(tc.body))
	}
}

func TestArkSeedAudioInternalServiceErrorRefundsAndSanitizesProjection(t *testing.T) {
	db := setupVideoDeadlineTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))
	require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 2000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 12, UserId: 1, Key: "seed-audio-tok", SiteScope: model.WalletMarketEnterprise, RemainQuota: 5000, Status: 1}).Error)

	diagnostic := `{"error":{"code":"InternalServiceError","message":"The service encountered an unexpected internal error. Request id: 021798101430005139663acfcb9459f67ee30b34f6b9765d9ec52","param":"","type":"InternalServerError"}}`
	caller := MediaTaskCaller{UserID: 1, TokenID: 12, Market: model.WalletMarketEnterprise, Lang: "zh-CN"}
	subID := VideoSubmissionIdentity(caller, "seed-audio-500-ref")
	task := model.Task{
		TaskID: "task_seed_audio_500", Platform: constant.TaskPlatformArkSeedAudio,
		UserId: 1, ChannelId: 343, Quota: 1000, Action: "synthesize",
		Status: model.TaskStatusSubmitting, Progress: "0%", SubmitTime: time.Now().Unix(),
		Properties: model.Properties{OriginModelName: "seed-audio-1.5"},
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise, WalletPreConsumed: 1000,
			OriginalReservedQuota: 1000, TokenId: 12, BillingSource: "wallet",
			VideoDispatchStarted: true, VideoSubmissionID: subID,
		},
	}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: subID, TaskID: task.ID, PublicTaskID: task.TaskID, UserID: 1, TokenID: 12,
		Market: model.WalletMarketEnterprise, ModelName: "seed-audio-1.5",
		State: "accepted", ResponseCode: 200, RequestID: "req-seed-audio-500",
	}).Error)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(VideoSubmissionSentKey, true)
	c.Set("video_submission_rejected", ArkSeedAudioExplicitlyRejected(500, []byte(diagnostic)))
	c.Set(VideoProviderDiagnosticKey, diagnostic)
	c.Set(VideoProviderStatusKey, 500)
	SetReservedVideoTask(c, &task)
	FinishFailedVideoSubmit(c, "status_code=500, "+diagnostic)

	var got model.Task
	require.NoError(t, db.First(&got, task.ID).Error)
	require.EqualValues(t, model.TaskStatusFailure, got.Status)
	require.Zero(t, got.Quota)
	require.Equal(t, model.TaskBillingRefunded, got.PrivateData.BillingState)
	require.Equal(t, "InternalServiceError", got.PrivateData.FailureErrorCode)

	var wallet model.UserWallet
	require.NoError(t, db.Where("user_id = ? AND market = ?", 1, model.WalletMarketEnterprise).First(&wallet).Error)
	require.Equal(t, 3000, wallet.Quota)

	zhReason := got.PublicFailReasonForLang(true)
	require.Equal(t, "上游生成服务内部异常，本次未扣费，请稍后重试", zhReason)
	require.NotContains(t, zhReason, "Request id")
	require.NotContains(t, zhReason, "status_code=500")
	require.NotContains(t, zhReason, "021798101430005139663acfcb9459f67ee30b34f6b9765d9ec52")

	enReason := got.PublicFailReasonForLang(false)
	require.Contains(t, enReason, "no charge was incurred")
	require.NotContains(t, enReason, "Request id")

	proj, err := ResolveManagedTask(context.Background(), caller, "seed-audio-500-ref", "audio")
	require.NoError(t, err)
	require.Equal(t, "failed", proj.Status)
	require.Equal(t, model.TaskBillingRefunded, proj.BillingState)
	require.NotNil(t, proj.Error)
	require.Equal(t, "InternalServiceError", proj.Error.Reason)
	require.Equal(t, "上游生成服务内部异常，本次未扣费，请稍后重试", proj.Error.Message)
	require.Equal(t, "上游生成服务内部异常，本次未扣费，请稍后重试", proj.Error.UserMessage)
	require.NotContains(t, proj.Error.Message, "021798101430005139663acfcb9459f67ee30b34f6b9765d9ec52")
}
