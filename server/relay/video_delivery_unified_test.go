package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestEveryRegisteredVideoAdaptorUsesSharedDeliveryProjection(t *testing.T) {
	for _, provider := range []struct {
		name        string
		channelType int
	}{
		{"openai", constant.ChannelTypeOpenAI}, {"sora", constant.ChannelTypeSora},
		{"doubao", constant.ChannelTypeDoubaoVideo}, {"volcengine", constant.ChannelTypeVolcEngine},
		{"ali", constant.ChannelTypeAli}, {"kling", constant.ChannelTypeKling},
		{"jimeng", constant.ChannelTypeJimeng}, {"vidu", constant.ChannelTypeVidu},
		{"hailuo", constant.ChannelTypeMiniMax}, {"fal", constant.ChannelTypeFal},
		{"tokenhub", constant.ChannelTypeTencent}, {"gemini", constant.ChannelTypeGemini},
		{"vertex", constant.ChannelTypeVertexAi},
	} {
		t.Run(provider.name, func(t *testing.T) {
			task := &model.Task{TaskID: "same-original-task", Platform: constant.TaskPlatform(strconv.Itoa(provider.channelType)), Status: model.TaskStatusSuccess, Data: []byte(`{}`),
				Properties: model.Properties{OriginModelName: "any-video-model"}, PrivateData: model.TaskPrivateData{BillingState: model.TaskBillingSettled, VideoDeliveryState: "pending"}}
			adaptor := GetTaskAdaptor(task.Platform)
			require.NotNil(t, adaptor)
			converter, ok := adaptor.(channel.OpenAIVideoConverter)
			require.True(t, ok)
			body, err := converter.ConvertToOpenAIVideo(task)
			require.NoError(t, err)
			body, err = service.ApplyVideoDeliveryResponse(body, task, "https://enterprise.beefapi.com/v1")
			require.NoError(t, err)
			var response dto.OpenAIVideo
			require.NoError(t, common.Unmarshal(body, &response))
			require.Equal(t, "same-original-task", response.ID)
			require.Equal(t, dto.VideoStatusInProgress, response.Status)
			require.Equal(t, "https://enterprise.beefapi.com/v1/videos/same-original-task/content", response.Metadata["url"])
			task.PrivateData.ResultObjectKey, task.PrivateData.VideoDeliveryState = "same-object", "ready"
			body, err = service.ApplyVideoDeliveryResponse(body, task, "https://enterprise.beefapi.com/v1")
			require.NoError(t, err)
			require.NoError(t, common.Unmarshal(body, &response))
			require.Equal(t, dto.VideoStatusCompleted, response.Status)
		})
	}
}

func TestVideoTaskDTOHidesLegacyCredentialBearingResultAndReason(t *testing.T) {
	task := &model.Task{TaskID: "same-original-task", Platform: constant.TaskPlatform("24"), Status: model.TaskStatusSuccess,
		FailReason: "https://provider.example/video?key=private%2Bserver-key", PrivateData: model.TaskPrivateData{Key: "private+server-key"}, Quota: 9007199254740991}
	response := TaskModel2Dto(task)
	require.Empty(t, response.FailReason)
	require.NotContains(t, response.ResultURL, "server-key")
	require.Contains(t, response.ResultURL, "/v1/videos/same-original-task/content")
	require.Equal(t, task.Quota, response.Quota)
	require.NotEmpty(t, task.FailReason, "private provider evidence remains available for recovery")
}

type fakeDirectVideoSubmitAdaptor struct {
	channel.TaskAdaptor
	doRespErr *dto.TaskError
}

func (f *fakeDirectVideoSubmitAdaptor) DoRequest(_ *gin.Context, _ *relaycommon.RelayInfo, _ io.Reader) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"id":"cgt-upstream-1"}`)),
		Header:     make(http.Header),
	}, nil
}

func (f *fakeDirectVideoSubmitAdaptor) DoResponse(c *gin.Context, _ *http.Response, _ *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	if f.doRespErr != nil {
		return "", nil, f.doRespErr
	}
	c.JSON(http.StatusOK, gin.H{"id": "task_direct_submit", "status": "queued"})
	return "cgt-upstream-1", []byte(`{"id":"cgt-upstream-1"}`), nil
}

func (f *fakeDirectVideoSubmitAdaptor) AdjustBillingOnSubmit(_ *relaycommon.RelayInfo, _ []byte) map[string]float64 {
	return nil
}

func TestSendReservedVideoTaskBodyDirectDeliveryResponseHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)

	run := func(reqHeader string, eligible bool, mediaType string, respErr *dto.TaskError) (*TaskSubmitResult, *dto.TaskError, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader([]byte(`{}`)))
		if reqHeader != "" {
			c.Request.Header.Set(service.DirectVideoDeliveryHeader, reqHeader)
		}
		if mediaType != "" {
			c.Set(service.MediaTaskTypeContextKey, mediaType)
		}
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType: constant.ChannelTypeDoubaoVideo,
			},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{
				DirectVideoDelivery: eligible,
			},
		}
		res, taskErr := SendReservedVideoTaskBody(c, info, &fakeDirectVideoSubmitAdaptor{doRespErr: respErr}, model.DoubaoVideoTaskPlatform(), bytes.NewReader([]byte(`{}`)))
		return res, taskErr, rec
	}

	// Eligible direct submit echoes X-Beeftv-Video-Delivery: direct and propagates DirectVideoDelivery=true.
	res, err, rec := run("direct", true, "", nil)
	require.Nil(t, err)
	require.True(t, res.DirectVideoDelivery)
	require.Equal(t, service.VideoDeliveryPreferenceDirect, rec.Header().Get(service.DirectVideoDeliveryHeader))

	// Unsupported model/route falls back safely and echoes X-Beeftv-Video-Delivery: managed.
	res, err, rec = run("direct", false, "", nil)
	require.Nil(t, err)
	require.False(t, res.DirectVideoDelivery)
	require.Equal(t, service.VideoDeliveryPreferenceManaged, rec.Header().Get(service.DirectVideoDeliveryHeader))

	// Omitted header emits no delivery header.
	res, err, rec = run("", false, "", nil)
	require.Nil(t, err)
	require.Empty(t, rec.Header().Get(service.DirectVideoDeliveryHeader))

	// Unified /v1/media/tasks suppresses the compat header on submit.
	res, err, rec = run("direct", true, "video", nil)
	require.Nil(t, err)
	require.True(t, res.DirectVideoDelivery)
	require.Empty(t, rec.Header().Get(service.DirectVideoDeliveryHeader))

	// DoResponse failure before writing deletes any tentative X-Beeftv-Video-Delivery header.
	_, err, rec = run("direct", true, "", &dto.TaskError{Code: "upstream_parse_error", StatusCode: http.StatusBadGateway})
	require.NotNil(t, err)
	require.Empty(t, rec.Header().Get(service.DirectVideoDeliveryHeader))
}

func TestTaskModel2DtoDirectVideoDeliveryGates(t *testing.T) {
	const directURL = "https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/dto-direct.mp4?X-Tos-Expires=86400"
	baseTask := func() *model.Task {
		return &model.Task{
			TaskID:     "task_dto_direct",
			Platform:   model.DoubaoVideoTaskPlatform(),
			Status:     model.TaskStatusSuccess,
			Data:       []byte(`{"content":{"video_url":"` + directURL + `"}}`),
			Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
			PrivateData: model.TaskPrivateData{
				BillingState:        model.TaskBillingSettled,
				DirectVideoDelivery: true,
				ResultURL:           directURL,
			},
		}
	}

	// 1. Settled valid direct task exposes official URL.
	okDTO := TaskModel2Dto(baseTask())
	require.Equal(t, string(model.TaskStatusSuccess), okDTO.Status)
	require.Equal(t, directURL, okDTO.ResultURL)

	// 2. Deleted/hidden direct task never leaks official URL or raw provider Data.
	deleted := baseTask()
	deleted.Properties.Deleted = true
	require.Empty(t, deleted.GetResultURL())
	deletedDTO := TaskModel2Dto(deleted)
	require.Empty(t, deletedDTO.ResultURL)
	require.Empty(t, deletedDTO.Data)

	// 3. Unsettled billing stays IN_PROGRESS and withholds ResultURL & raw Data.
	unsettled := baseTask()
	unsettled.PrivateData.BillingState = "pending"
	require.Empty(t, unsettled.GetResultURL())
	unsettledDTO := TaskModel2Dto(unsettled)
	require.Equal(t, string(model.TaskStatusInProgress), unsettledDTO.Status)
	require.Empty(t, unsettledDTO.ResultURL)
	require.Empty(t, unsettledDTO.Data)

	// 4. Invalid/unsafe direct URL (e.g. loopback) fails terminally and withholds URL & raw Data.
	invalid := baseTask()
	invalid.PrivateData.ResultURL = "https://127.0.0.1/private.mp4"
	invalid.Data = []byte(`{"content":{"video_url":"https://127.0.0.1/private.mp4"}}`)
	invalidDTO := TaskModel2Dto(invalid)
	require.Equal(t, string(model.TaskStatusFailure), invalidDTO.Status)
	require.Empty(t, invalidDTO.ResultURL)
	require.Empty(t, invalidDTO.Data)
	require.NotEmpty(t, invalidDTO.FailReason)
}
