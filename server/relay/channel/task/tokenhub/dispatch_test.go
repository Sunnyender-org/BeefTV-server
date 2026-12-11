package tokenhub

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestDispatchPollingUsesEachStoredCredential(t *testing.T) {
	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
			io.WriteString(w, `{"Response":{"AigcVideoTask":{"TaskId":"vod-original","Status":"PROCESSING"}}}`)
			return
		}
		require.Equal(t, "Bearer old-tokenhub-key", r.Header.Get("Authorization"))
		io.WriteString(w, `{"code":0,"data":[{"id":"old-kling-original","status":"processing"}]}`)
	}))
	defer server.Close()
	a := NewDispatchAdaptor()
	a.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "vod|123|id|secret"}})
	for _, tc := range []struct{ key, id string }{{"old-tokenhub-key", "old-kling-original"}, {"vod|123|id|secret", "vod-original"}, {"old-tokenhub-key", "old-kling-original"}} {
		response, err := a.FetchTaskWithContext(context.Background(), server.URL, tc.key, map[string]any{"task_id": tc.id}, "")
		require.NoError(t, err)
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		require.NoError(t, err)
		result, err := a.ParseTaskResult(body)
		require.NoError(t, err)
		require.Equal(t, tc.id, result.TaskID)
		require.NotEqual(t, model.TaskStatusFailure, result.Status)
	}
}

func TestDispatchFreshWandPollUsesFrozenModel(t *testing.T) {
	service.InitHttpClient()
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-TC-Action") == "DeleteAigcMaterial" {
			deleted = true
			io.WriteString(w, `{"Response":{}}`)
			return
		}
		require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
		io.WriteString(w, `{"Response":{"AigcVideoTask":{"TaskId":"stored-original","Status":"FINISH","Input":{"ModelName":"wand-vega-video","ModelVersion":"1.0-pro","OutputConfig":{"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/out.mp4","MetaData":{"Width":1280,"Height":720,"VideoDuration":4.042,"VideoStreamSet":[{"Width":1280,"Height":720,"Fps":24}]}}],"Usage":{"InputSeconds":0,"OutputSeconds":4,"TotalSeconds":4,"CompletionTokens":318000}}}}}`)
	}))
	defer server.Close()
	// Production poll ticks create an adaptor independently of submission and
	// pass the persisted mapping in the request body.
	a := NewDispatchAdaptor()
	response, err := a.FetchTaskWithContext(context.Background(), server.URL, "vod|123|poll-id|poll-secret", map[string]any{"task_id": "stored-original", "model": relaycommon.WandVideoMapping("seedance-2.0")}, "")
	require.NoError(t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	result, err := a.ParseTaskResult(body)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, result.Status)
	require.Equal(t, 86400, result.TotalTokens)
	require.False(t, deleted)
	a.AfterTaskSettled(&model.Task{TaskID: "task_owner", Status: model.TaskStatusSuccess, Data: body,
		Properties:  model.Properties{OriginModelName: "seedance-2.0", UpstreamModelName: relaycommon.WandVideoMapping("seedance-2.0")},
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "stored-original"}})
	require.True(t, deleted)
}

func TestDispatchRoutesMagi2IndependentlyFromKlingAndVOD(t *testing.T) {
	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.Header.Get("X-TC-Action") == "DescribeTaskDetail":
			_, _ = io.WriteString(w, `{"Response":{"AigcVideoTask":{"TaskId":"vod-1","Status":"PROCESSING"}}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/wand/magi-video/tasks/magi-98765":
			require.Equal(t, "Bearer tokenhub-key", r.Header.Get("Authorization"))
			_, _ = io.WriteString(w, `{"id":"magi-98765","status":"succeeded","output":{"videoUrl":"https://files.tokenhub.tencentmaas.com/ok.mp4"},"tokenhub_usage":{"total_tokens":120000}}`)
		default:
			require.Equal(t, "Bearer tokenhub-key", r.Header.Get("Authorization"))
			_, _ = io.WriteString(w, `{"code":0,"data":[{"id":"kling-1","status":"processing"}]}`)
		}
	}))
	defer server.Close()

	a := NewDispatchAdaptor()
	a.Init(&relaycommon.RelayInfo{
		OriginModelName: "magi-2",
		ChannelMeta:     &relaycommon.ChannelMeta{ApiKey: "tokenhub-key"},
	})
	_, isMagi := a.TaskAdaptor.(*MagiTaskAdaptor)
	require.True(t, isMagi)

	// Poll alternating across MAGI-2, Kling, and VOD on the same DispatchAdaptor instance.
	resp, err := a.FetchTaskWithContext(context.Background(), server.URL, "tokenhub-key", map[string]any{
		"task_id":      "magi-98765",
		"model":        "custom-model-magi-v2",
		"origin_model": "magi-2",
	}, "")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	res, err := a.ParseTaskResult(body)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, res.Status)
	require.Equal(t, "https://files.tokenhub.tencentmaas.com/ok.mp4", res.Url)

	resp, err = a.FetchTaskWithContext(context.Background(), server.URL, "tokenhub-key", map[string]any{
		"task_id":      "kling-1",
		"model":        "kling-video-v3",
		"origin_model": "kling-video-v3",
	}, "")
	require.NoError(t, err)
	body, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	res, err = a.ParseTaskResult(body)
	require.NoError(t, err)
	require.Equal(t, "kling-1", res.TaskID)
	require.Equal(t, model.TaskStatusInProgress, res.Status)

	resp, err = a.FetchTaskWithContext(context.Background(), server.URL, "vod|123|id|secret", map[string]any{"task_id": "vod-1"}, "")
	require.NoError(t, err)
	body, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	res, err = a.ParseTaskResult(body)
	require.NoError(t, err)
	require.Equal(t, "vod-1", res.TaskID)

	// OpenAI projection uses persisted model, not current adaptor state.
	projected, err := a.ConvertToOpenAIVideo(&model.Task{
		TaskID:     "task_magi_proj",
		Status:     model.TaskStatusSuccess,
		Progress:   "100%",
		Properties: model.Properties{OriginModelName: "magi-2", UpstreamModelName: "custom-model-magi-v2"},
	})
	require.NoError(t, err)
	require.Contains(t, string(projected), "/v1/videos/task_magi_proj/content")

	// VOD MAGI-2 projection must route to vod.TaskAdaptor even though OriginModelName is magi-2,
	// including case-variant vod/ prefixes.
	for _, upstream := range []string{"vod/MAGI/2.0", "VOD/MAGI/2.0"} {
		vodProjected, err := a.ConvertToOpenAIVideo(&model.Task{
			TaskID:     "task_vod_magi_proj",
			Status:     model.TaskStatusSuccess,
			Progress:   "100%",
			Data:       []byte(`{"Response":{"AigcVideoTask":{"TaskId":"1234567890-AigcVideoTask-proj","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"MAGI","ModelVersion":"2.0","OutputConfig":{"Duration":4,"Resolution":"1080P"}},"Output":{"FileInfos":[{"FileUrl":"https://store.vod-qcloud.com/ok.mp4"}],"Usage":{"OutputSeconds":4,"TotalSeconds":0}}}}}`),
			Properties: model.Properties{OriginModelName: "magi-2", UpstreamModelName: upstream},
		})
		require.NoError(t, err)
		require.Contains(t, string(vodProjected), "https://store.vod-qcloud.com/ok.mp4")
	}

	// Persisted VOD VS/2.5-flash tasks also project through vod.TaskAdaptor.
	vsRaw := `{"Response":{"AigcVideoTask":{"TaskId":"vod-vs-1","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"VS","ModelVersion":"2.5-flash","OutputConfig":{"Resolution":"480P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/vs.mp4","MetaData":{"Width":854,"Height":480,"VideoDuration":4.042,"VideoStreamSet":[{"Width":854,"Height":480,"Fps":24}]}}],"Usage":{"InputSeconds":0,"OutputSeconds":4,"TotalSeconds":4}}}}}`
	projectedVS, err := a.ConvertToOpenAIVideo(&model.Task{
		TaskID:     "task_vs_proj",
		Status:     model.TaskStatusSuccess,
		Progress:   "100%",
		Properties: model.Properties{OriginModelName: "seedance-2.5-flash", UpstreamModelName: relaycommon.VODVS25FlashUpstream},
		Data:       []byte(vsRaw),
	})
	require.NoError(t, err)
	require.Contains(t, string(projectedVS), `"model":"seedance-2.5-flash"`)
	require.Contains(t, string(projectedVS), `"url":"https://example.com/vs.mp4"`)
	require.NotContains(t, string(projectedVS), `"draft":true`)
}
