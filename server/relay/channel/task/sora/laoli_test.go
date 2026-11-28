package sora

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/laoli"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLaoliReceiptAndPollNeverExposeProviderIdentity(t *testing.T) {
	a := &TaskAdaptor{laoliProvider: true, laoli: &laoliPrepared{}, polledLaoli: true, polledTaskID: "provider-id"}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	info := &relaycommon.RelayInfo{OriginModelName: "seedance-2.0", TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"}}
	id, data, err := a.DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":"provider-id","task_id":"provider-id","model":"sd-native-full-2.0","status":"queued","url":"https://provider.test/secret"}`))}, info)
	require.Nil(t, err)
	require.Equal(t, "provider-id", id)
	require.Contains(t, string(data), "provider-id")
	require.NotContains(t, w.Body.String(), "provider-id")
	require.NotContains(t, w.Body.String(), "provider.test")
	require.Contains(t, w.Body.String(), "seedance-2.0")
	for _, status := range []string{"queued", "in_progress", "completed", "failed"} {
		result, err := a.ParseTaskResult([]byte(`{"id":"provider-id","status":"` + status + `"}`))
		require.NoError(t, err)
		require.NotEmpty(t, result.Status)
	}
	_, parseErr := a.ParseTaskResult([]byte(`{"id":"other","status":"completed"}`))
	require.Error(t, parseErr)
	task := &model.Task{TaskID: "task_public", Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: "seedance-2.0", VideoProvider: "laoli"}, Data: data}
	public, parseErr := a.ConvertToOpenAIVideo(task)
	require.NoError(t, parseErr)
	require.Contains(t, string(public), "task_public")
	require.NotContains(t, string(public), "provider-id")
}
func TestLaoliPriceAndCredentialSnapshot(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: "seedance-2.0", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeSora, ApiKey: "original-key", ChannelBaseUrl: "https://supplier.test", ChannelSetting: dto.ChannelSettings{LaoliVideo: &dto.LaoliVideoSettings{Prices: map[string]map[string]float64{"seedance-2.0": {"720p": .99}}}}}, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"}}
	a := &TaskAdaptor{apiKey: "original-key", laoli: &laoliPrepared{plan: &laoli.Plan{PublicModel: "seedance-2.0", Cost: 3.96, Request: laoli.Request{Seconds: 4, Resolution: "720p"}}}}
	a.Init(info)
	ratios := a.estimateLaoli(c, info)
	require.Equal(t, 3.96, ratios["billable_units"])
	require.Equal(t, common.QuotaFromFloat(common.QuotaPerUnit), info.PriceData.Quota)
	require.True(t, info.PriceData.UsePrice)
	require.False(t, info.PriceData.FreeModel)
	require.Equal(t, 1.0, info.PriceData.GroupRatioInfo.GroupRatio)
	task := model.InitTask(constant.TaskPlatform("55"), info)
	require.Equal(t, "original-key", task.PrivateData.Key)
	require.Equal(t, "https://supplier.test", task.PrivateData.VideoProviderBaseURL)
	require.Equal(t, "laoli", task.Properties.VideoProvider)
	req := httptest.NewRequest("POST", "https://supplier.test/v1/videos", nil)
	require.NoError(t, a.BuildRequestHeader(c, req, info))
	require.Equal(t, "beefapi-task_public", req.Header.Get("Idempotency-Key"))
	require.Equal(t, "Bearer original-key", req.Header.Get("Authorization"))
	require.Equal(t, "laoli_video_channel", c.GetString("pricebook_id"))
	require.NotEmpty(t, c.GetString("pricing_version"))
}

func TestLaoliNumericSecondsAndIdentityMismatch(t *testing.T) {
	a := &TaskAdaptor{laoliProvider: true, polledLaoli: true, polledTaskID: "provider-id"}
	for _, seconds := range []string{`4`, `"4"`} {
		result, err := a.ParseTaskResult([]byte(`{"id":"provider-id","status":"completed","seconds":` + seconds + `}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, result.Status)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		info := &relaycommon.RelayInfo{OriginModelName: "seedance-2.0", TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"}}
		id, _, taskErr := a.DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":"provider-id","status":"queued","seconds":` + seconds + `}`))}, info)
		require.Nil(t, taskErr)
		require.Equal(t, "provider-id", id)
		_, _, taskErr = a.DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":"provider-id","task_id":"wrong","status":"queued"}`))}, info)
		require.NotNil(t, taskErr)
	}
}

func TestLaoliTaskActionClassification(t *testing.T) {
	require.Equal(t, constant.TaskActionText2Video, laoliTaskAction(laoli.Request{}))
	require.Equal(t, constant.TaskActionReferenceGenerate, laoliTaskAction(laoli.Request{
		References: []laoli.Reference{{Type: "image", Role: "reference"}},
	}))
}
