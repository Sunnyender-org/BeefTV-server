package tencent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVODAcceptedImageSurvivesTransientQueriesWithoutRecreate(t *testing.T) {
	service.InitHttpClient()
	creates, queries := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-TC-Action") {
		case "CreateAigcImageTask":
			creates++
			io.WriteString(w, `{"Response":{"TaskId":"original-task"}}`)
		case "DescribeTaskDetail":
			queries++
			if queries == 1 {
				w.WriteHeader(502)
				io.WriteString(w, "temporary")
				return
			}
			if queries == 2 {
				io.WriteString(w, `{"Response":{"Error":{"Code":"InternalError"}}}`)
				return
			}
			io.WriteString(w, `{"Response":{"AigcImageTask":{"Status":"FINISH","ErrCode":0,"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.png"}]}}}}`)
		default:
			t.Error("unexpected billable action")
		}
	}))
	defer server.Close()
	info := vodTestInfo(server.URL)
	a := &VODImageAdaptor{}
	a.Init(info)
	require.Equal(t, 8*time.Minute, a.pollTimeout)
	a.pollInterval = time.Millisecond
	a.pollTimeout = time.Second
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "synthetic image"})
	require.NoError(t, err)
	body, err := common.Marshal(converted)
	require.NoError(t, err)
	response, err := a.DoRequest(c, info, strings.NewReader(string(body)))
	require.NoError(t, err)
	normalized, definitive, apiErr := a.NormalizeRecoveryResult(c, response.(*http.Response), info)
	require.Nil(t, apiErr)
	require.False(t, definitive)
	normalized.Body.Close()
	require.Equal(t, 1, creates)
	require.Equal(t, 3, queries)
	config, err := a.ImageRecoveryConfig(info)
	require.NoError(t, err)
	task := &model.Task{PrivateData: model.TaskPrivateData{UpstreamTaskID: "original-task", ImageRecovery: &config}}
	recovered, failure, err := QueryVODImageTask(context.Background(), task, &model.Channel{Key: info.ApiKey})
	require.NoError(t, err)
	require.Nil(t, failure)
	require.Contains(t, string(recovered), "result.png")
	require.Equal(t, 1, creates, "restart recovery must query only")
	require.Equal(t, 4, queries)
	rotated := strings.Replace(info.ApiKey, "test-secret", "rotated-secret", 1)
	_, failure, err = QueryVODImageTask(context.Background(), task, &model.Channel{Key: rotated})
	require.NoError(t, err)
	require.Nil(t, failure)
	require.Equal(t, 1, creates, "credential rotation must not recreate the generation")

}

func TestVODRecoveryQueryFailureIsNotGenerationFailure(t *testing.T) {
	service.InitHttpClient()
	for _, payload := range []string{`{"Response":{"Error":{"Code":"AuthFailure"}}}`, `{"Response":{"AigcImageTask":{"Status":"NEW_STATUS","ErrCode":70000}}}`, `not json`} {
		t.Run(payload, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
				io.WriteString(w, payload)
			}))
			defer server.Close()
			key := "vod|123|original-account|test-secret"
			task := &model.Task{PrivateData: model.TaskPrivateData{UpstreamTaskID: "original-task", ImageRecovery: &model.ImageRecovery{BaseURL: server.URL, CredentialFingerprint: imageCredentialFingerprint(key), SubAppID: 123, OutputCount: 1}}}
			body, failure, err := QueryVODImageTask(context.Background(), task, &model.Channel{Key: key})
			require.Error(t, err)
			require.Nil(t, failure)
			require.Empty(t, body)
		})
	}
}

func TestVODRecoveryCOSKeepsOriginalURLForBase64Client(t *testing.T) {
	service.InitHttpClient()
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	restore := service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeCOSRedirect}))
	t.Cleanup(restore)
	queries := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
		queries++
		io.WriteString(w, `{"Response":{"AigcImageTask":{"Status":"FINISH","ErrCode":0,"Output":{"FileInfos":[{"FileUrl":"https://provider.invalid/original.png"}]}}}}`)
	}))
	defer server.Close()
	key := "vod|123|original-account|test-secret"
	task := &model.Task{PrivateData: model.TaskPrivateData{UpstreamTaskID: "original-task", ImageRecovery: &model.ImageRecovery{
		BaseURL: server.URL, CredentialFingerprint: imageCredentialFingerprint(key), SubAppID: 123, OutputCount: 1, ResultFormat: "b64_json",
	}}}
	body, failure, err := QueryVODImageTask(context.Background(), task, &model.Channel{Key: key})
	require.NoError(t, err)
	require.Nil(t, failure)
	require.Equal(t, 1, queries)
	require.Contains(t, string(body), `"url":"https://provider.invalid/original.png"`)
	require.NotContains(t, string(body), "b64_json", "internal recovery must pass the original URL to CF, without an API media download")
	require.Equal(t, "b64_json", task.PrivateData.ImageRecovery.ResultFormat, "client response contract remains unchanged")
}

func TestVODRecoveryCreateRejectionDefinitiveness(t *testing.T) {
	a := &VODImageAdaptor{}
	for _, code := range []string{
		"InvalidParameter", "InvalidParameterValue", "InvalidRequest", "MissingParameter", "UnknownParameter",
		"InvalidParameterValue.FileId", "InvalidParameterValue.SubAppId", "InvalidParameterValue.SessionContextTooLong", "InvalidParameterValue.SessionIdTooLong",
		"RequestSizeLimitExceeded",
		"ActionOffline", "InvalidAction", "NoSuchProduct", "NoSuchVersion", "UnsupportedOperation", "UnsupportedProtocol", "UnsupportedRegion",
		"IpInBlacklist", "IpNotInWhitelist", "DryRunOperation",
	} {
		t.Run("definitive/"+code, func(t *testing.T) {
			var env vodImageEnvelope
			require.NoError(t, common.UnmarshalJsonStr(`{"Response":{"RequestId":"req-1","Error":{"Code":"`+code+`","Message":"fixture"}}}`, &env))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set("durable_sync_image", true)
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			normalized, definitive, apiErr := a.NormalizeRecoveryResult(c, vodImageResult(env, "", false), nil)
			require.Nil(t, normalized)
			require.NotNil(t, apiErr)
			require.True(t, definitive)
		})
	}
	for _, tc := range []struct {
		name    string
		payload string
		taskID  string
		unknown bool
	}{
		{name: "with_task_id", payload: `{"Response":{"RequestId":"req-1","Error":{"Code":"UnknownParameter","Message":"fixture"}}}`, taskID: "accepted-task"},
		{name: "unknown_flag", payload: `{"Response":{"RequestId":"req-1","Error":{"Code":"UnknownParameter","Message":"fixture"}}}`, unknown: true},
		{name: "with_aigc_task_object", payload: `{"Response":{"RequestId":"req-1","Error":{"Code":"UnknownParameter","Message":"fixture"},"AigcImageTask":{"Status":"PROCESSING"}}}`},
		{name: "InternalError", payload: `{"Response":{"RequestId":"req-1","Error":{"Code":"InternalError","Message":"fixture"}}}`},
		{name: "FailedOperation", payload: `{"Response":{"RequestId":"req-1","Error":{"Code":"FailedOperation","Message":"fixture"}}}`},
		{name: "SessionId_dedup", payload: `{"Response":{"RequestId":"req-1","Error":{"Code":"InvalidParameterValue.SessionId","Message":"fixture"}}}`},
		{name: "ResourceInUse", payload: `{"Response":{"RequestId":"req-1","Error":{"Code":"ResourceInUse","Message":"fixture"}}}`},
		{name: "ResponseSizeLimitExceeded", payload: `{"Response":{"RequestId":"req-1","Error":{"Code":"ResponseSizeLimitExceeded","Message":"fixture"}}}`},
		{name: "FutureUnknownError", payload: `{"Response":{"RequestId":"req-1","Error":{"Code":"FutureUnknownError","Message":"fixture"}}}`},
	} {
		t.Run("non_definitive/"+tc.name, func(t *testing.T) {
			var env vodImageEnvelope
			require.NoError(t, common.UnmarshalJsonStr(tc.payload, &env))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set("durable_sync_image", true)
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			normalized, definitive, apiErr := a.NormalizeRecoveryResult(c, vodImageResult(env, tc.taskID, tc.unknown), nil)
			require.Nil(t, normalized)
			require.NotNil(t, apiErr)
			require.False(t, definitive)
		})
	}
}

func TestVODRecoveryAllowsAutonomousMultiImageBeyondRequestedCount(t *testing.T) {
	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
		io.WriteString(w, `{"Response":{"AigcImageTask":{"Status":"FINISH","ErrCode":0,"Output":{"FileInfos":[`+
			`{"FileUrl":"https://1250000003.vod2.myqcloud.com/0.jpg"},`+
			`{"FileUrl":"https://1250000003.vod2.myqcloud.com/1.png"},`+
			`{"FileUrl":"https://1250000003.vod2.myqcloud.com/2.png"},`+
			`{"FileUrl":"https://1250000003.vod2.myqcloud.com/3.png"},`+
			`{"FileUrl":"https://1250000003.vod2.myqcloud.com/4.png"}`+
			`]}}}}`)
	}))
	defer server.Close()

	key := "vod|123|original-account|test-secret"
	task := &model.Task{PrivateData: model.TaskPrivateData{
		UpstreamTaskID: "gg4-multi-task",
		ImageRecovery: &model.ImageRecovery{
			BaseURL:               server.URL,
			CredentialFingerprint: imageCredentialFingerprint(key),
			SubAppID:              123,
			ModelName:             "GG",
			OutputCount:           1,
		},
	}}
	body, failure, err := QueryVODImageTask(context.Background(), task, &model.Channel{Key: key})
	require.NoError(t, err)
	require.Nil(t, failure)
	var resp dto.ImageResponse
	require.NoError(t, common.Unmarshal(body, &resp))
	require.Len(t, resp.Data, 5)
	require.Equal(t, "https://1250000003.vod2.myqcloud.com/0.jpg", resp.Data[0].Url)
	require.Equal(t, "https://1250000003.vod2.myqcloud.com/4.png", resp.Data[4].Url)
}
