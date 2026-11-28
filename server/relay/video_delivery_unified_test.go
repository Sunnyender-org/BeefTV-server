package relay

import (
	"context"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/service"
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
			body, err = service.ApplyVideoDeliveryResponse(context.Background(), body, task, true, "https://enterprise.beefapi.com/v1")
			require.NoError(t, err)
			var response dto.OpenAIVideo
			require.NoError(t, common.Unmarshal(body, &response))
			require.Equal(t, "same-original-task", response.ID)
			require.Equal(t, dto.VideoStatusInProgress, response.Status)
			require.Equal(t, "https://enterprise.beefapi.com/v1/videos/same-original-task/content", response.Metadata["url"])
			task.PrivateData.ResultObjectKey, task.PrivateData.VideoDeliveryState = "same-object", "ready"
			body, err = service.ApplyVideoDeliveryResponse(context.Background(), body, task, true, "https://enterprise.beefapi.com/v1")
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
