package service

import (
	"context"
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
