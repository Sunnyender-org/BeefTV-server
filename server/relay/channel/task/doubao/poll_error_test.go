package doubao

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWhatsTokenErrorOnlyTextRejectionIsTerminal(t *testing.T) {
	a := &TaskAdaptor{baseURL: "https://www.whatstoken.ai"}
	result, err := a.ParseTaskResult([]byte(`{"error":{"code":"InputTextSensitiveContentDetected","message":"Input text did not pass moderation","type":"BadRequest"}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, result.Status)
	require.Equal(t, "100%", result.Progress)
	require.Equal(t, "InputTextSensitiveContentDetected", result.ErrorCode)
	require.Equal(t, "Input text did not pass moderation", result.Reason)
	require.Empty(t, result.TaskID) // Query ownership supplies the existing task ID.

	plainMediaErr := `[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error:  Message=tos: read body err:context deadline exceeded, RequestID=39be7de0337aa63169dc78cc-ac14203b-1ustK7-GO-cb-tos-front-7, EC=`
	result, err = a.ParseTaskResult([]byte(plainMediaErr))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, result.Status)
	require.Equal(t, "100%", result.Progress)
	require.Equal(t, "media_download_failed", result.ErrorCode)
	require.Equal(t, plainMediaErr, result.Reason)
	require.Empty(t, result.TaskID)

	jsonMediaErr := `{"error":{"code":"400","message":"素材转换失败: [Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error:  Message=tos: read body err:context deadline exceeded","type":"api_error"}}`
	result, err = a.ParseTaskResult([]byte(jsonMediaErr))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, result.Status)
	require.Equal(t, "100%", result.Progress)
	require.Equal(t, "400", result.ErrorCode)
	require.Contains(t, result.Reason, "[Failed to download media from the provided URL.")

	unsupportedErr := `[Unsupported media format.] get image info: tos: request error:  Message=Input image file may be corrupted, RequestID=75fa9ae0337aa63169dcbb14-ac141937-1ustsA-GO-orn-tos-front-3, EC=0022-00000005`
	result, err = a.ParseTaskResult([]byte(unsupportedErr))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, result.Status)
	require.Equal(t, "unsupported_media_format", result.ErrorCode)
	require.Equal(t, unsupportedErr, result.Reason)

	timeoutErr := `素材处理超时(180s): https://images.beefapi.com/o/AQZlQz3CNg_bgKA7XsQPzAjKAAAAAGrTjXAB.k1.9H6hBf4NP4IJvDwIUGpRJMbI9s70hjyac1hx-WFtsnA/video.mp4`
	result, err = a.ParseTaskResult([]byte(timeoutErr))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, result.Status)
	require.Equal(t, "media_process_timeout", result.ErrorCode)
	require.Equal(t, "素材处理超时(180s)", result.Reason)
	require.NotContains(t, result.Reason, "images.beefapi.com")
}

func TestWhatsTokenErrorOnlyQueriesRetainSpecificDiagnosis(t *testing.T) {
	for _, tc := range []struct{ body, kind, reason string }{
		{`{"error":{"type":"permission_error","message":"Seedance requires an OpenAI or composite group"}}`, "permission_error", "OpenAI 或 composite"},
		{`{"error":{"code":"","type":"invalid_request_error","message":"Invalid URL (POST /api/v3/contents/generations/tasks)"}}`, "invalid_request_error", "创建接口路径无效"},
		{`{"error":{"code":"invalid_api_key","type":"invalid_request_error","message":"invalid key"}}`, "authentication_error", "鉴权失败"},
		{`{"error":{"code":"insufficient_quota","type":"insufficient_quota","message":"The request failed because the input image may contain sensitive information."}}`, "insufficient_quota", "额度不足"},
	} {
		result, err := (&TaskAdaptor{baseURL: "https://www.whatstoken.ai"}).ParseTaskResult([]byte(tc.body))
		require.Nil(t, result)
		var queryError *relaycommon.WhatsTokenPollQueryError
		require.ErrorAs(t, err, &queryError)
		require.Equal(t, tc.kind, queryError.Type)
		require.Contains(t, queryError.Reason, tc.reason)
		for _, host := range []string{"https://ark.cn-beijing.volces.com", "https://whatstoken.ai.evil.invalid"} {
			_, err = (&TaskAdaptor{baseURL: host}).ParseTaskResult([]byte(tc.body))
			require.Error(t, err)
			_, typed := err.(*relaycommon.WhatsTokenPollQueryError)
			require.False(t, typed)
		}
	}
	result, err := (&TaskAdaptor{baseURL: "https://www.whatstoken.ai"}).ParseTaskResult([]byte(`{"status":"running","error":{"type":"permission_error","message":"stale error"}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusInProgress, result.Status)
}

func TestSeedanceUnknownQueryResponsesNeverInventProgressOrFailure(t *testing.T) {
	for _, base := range []string{"https://www.whatstoken.ai", "https://ark.cn-beijing.volces.com"} {
		for _, body := range []string{
			`余额不足`,
			`{}`,
			`{"status":"unknown"}`,
			`{"error":{"code":"InsufficientBalance","message":"余额不足"}}`,
			`{"error":{"code":"TooManyRequests","message":"try later"}}`,
			`{"error":{"code":"InternalError","message":"server error"}}`,
			`{"error":{"code":"InvalidParameter","message":"task not found"}}`,
		} {
			t.Run(base+"/"+body, func(t *testing.T) {
				result, err := (&TaskAdaptor{baseURL: base}).ParseTaskResult([]byte(body))
				require.Error(t, err)
				require.Nil(t, result)
			})
		}
	}
	for _, base := range []string{"https://ark.cn-beijing.volces.com", "https://whatstoken.ai.evil.invalid"} {
		for _, body := range []string{
			`{"error":{"code":"InputTextSensitiveContentDetected","message":"rejected"}}`,
			`[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error:  Message=tos: read body err:context deadline exceeded`,
		} {
			result, err := (&TaskAdaptor{baseURL: base}).ParseTaskResult([]byte(body))
			require.Error(t, err, "error-only compatibility is limited to verified supplier hosts")
			require.Nil(t, result)
		}
	}
}

func TestBytePlusGenericRealPersonPollAndConvertNeverLeaksRawJSON(t *testing.T) {
	a := &TaskAdaptor{baseURL: "https://ark.ap-southeast.bytepluses.com"}
	const (
		rawErr   = `{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input may contain a real person. Request id: 021796367830185f6ba3ba09f8d739ff3017972d8947b2eab4f3a","param":"content[2]","type":"BadRequest"}}`
		pollBody = `{"id":"cgt-byteplus-1","model":"dreamina-seedance-2-5-260628","status":"failed","error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input may contain a real person. Request id: 021796367830185f6ba3ba09f8d739ff3017972d8947b2eab4f3a"}}`
		wantZH   = "参考素材疑似包含真人形象，该模型拒绝生成。请检查并更换参考素材后重新生成。"
	)

	result, err := a.ParseTaskResult([]byte(pollBody))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, result.Status)
	require.Equal(t, "InputSensitiveContentDetected.PrivacyInformation", result.ErrorCode)
	require.Equal(t, wantZH, result.Reason)
	require.NotContains(t, result.Reason, "021796367830")

	converted, err := a.ConvertToOpenAIVideo(&model.Task{
		TaskID:     "task_bp_face",
		Status:     model.TaskStatusFailure,
		FailReason: rawErr,
	})
	require.NoError(t, err)
	require.Contains(t, string(converted), wantZH)
	require.Contains(t, string(converted), `"code":"InputSensitiveContentDetected.PrivacyInformation"`)
	require.NotContains(t, string(converted), "021796367830")
	require.NotContains(t, string(converted), "content[2]")

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	i18n.PinLang(c, i18n.LangZhCN)
	_, _, taskErr := a.DoResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(rawErr)),
	}, &relaycommon.RelayInfo{OriginModelName: "seedance-2.5", TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_bp_face"}})
	require.NotNil(t, taskErr)
	require.Equal(t, "InputSensitiveContentDetected.PrivacyInformation", taskErr.Code)
	require.Equal(t, wantZH, taskErr.Message)
	require.NotContains(t, taskErr.Message, "021796367830")
	require.NotContains(t, taskErr.Message, "{")
	require.Equal(t, rawErr, c.GetString(service.VideoProviderDiagnosticKey))
	require.True(t, c.GetBool("video_submission_rejected"))
}
