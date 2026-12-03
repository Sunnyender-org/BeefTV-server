package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func videoDeliveryTestTask(t *testing.T, source string) *model.Task {
	t.Helper()
	data, err := common.Marshal(map[string]any{"content": map[string]any{"video_url": source}})
	require.NoError(t, err)
	return &model.Task{TaskID: "original-paid-task", SiteMarket: "enterprise", Status: model.TaskStatusSuccess,
		Platform: model.DoubaoVideoTaskPlatform(), FinishTime: time.Now().Unix(), Data: data,
		Properties:  model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{VideoDeliveryState: "pending", BillingState: model.TaskBillingSettled}}
}

func TestVideoDeliveryProjectionOverridesEveryProviderConverter(t *testing.T) {
	source := "https://cdn.provider.example/original.mp4"
	for _, platform := range []constant.TaskPlatform{"1", "24", "45", "48", "50", "53", "54", "55", "56", "58", "72", "future-video-provider"} {
		task := videoDeliveryTestTask(t, source)
		task.Platform = platform
		task.PrivateData.ResultURL = source
		original := *task
		// Some adaptors embed a provider URL; others have no URL at all.
		for _, input := range []string{`{"status":"completed","metadata":{"url":"old-url"}}`, `{"status":"completed"}`} {
			body, err := ApplyVideoDeliveryResponse([]byte(input), task, "https://enterprise.beefapi.com/v1")
			require.NoError(t, err)
			require.NotContains(t, string(body), source)
			var out dto.OpenAIVideo
			require.NoError(t, common.Unmarshal(body, &out))
			require.Equal(t, dto.VideoStatusInProgress, out.Status)
			require.Equal(t, "https://enterprise.beefapi.com/v1/videos/original-paid-task/content", out.Metadata["url"])
			require.Equal(t, "pending", out.Metadata["delivery_status"])
		}
		require.Equal(t, original, *task, "status projection must not change generation or billing")
	}
}

func TestProtectedVideoResultIsHiddenUntilOriginalArchiveIsReady(t *testing.T) {
	task := videoDeliveryTestTask(t, "")
	task.PrivateData.Key = "private+server-key"
	task.PrivateData.ResultURL = "https://provider.example/video?key=private%2Bserver-key"
	body, err := ApplyVideoDeliveryResponse([]byte(`{"status":"completed","metadata":{"url":"https://provider.example/video?key=private%2Bserver-key"}}`), task, "https://global.beefapi.com/v1")
	require.NoError(t, err)
	require.NotContains(t, string(body), "server-key")
	var out dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusInProgress, out.Status)
	require.Equal(t, "https://global.beefapi.com/v1/videos/original-paid-task/content", out.Metadata["url"])
	task.PrivateData.ResultObjectKey = "original-object"
	task.PrivateData.VideoDeliveryState = "ready"
	body, err = ApplyVideoDeliveryResponse(body, task, "https://global.beefapi.com/v1")
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusCompleted, out.Status)
}

func TestPublicVideoPayloadRedactsNestedEncodedCredential(t *testing.T) {
	task := videoDeliveryTestTask(t, "")
	task.PrivateData.Key = "private+server-key"
	body := []byte(`{"response":{"samples":[{"video":{"uri":"https://provider.example/file?key=private%2bserver-key"}}]},"publicField":"keep"}`)
	task.Data = body
	public := PublicVideoTaskData(body, task)
	require.NotContains(t, string(public), "server-key")
	require.Contains(t, string(public), `"publicField":"keep"`)
	require.Equal(t, string(body), string(task.Data), "public redaction must not change persisted provider evidence")
}
