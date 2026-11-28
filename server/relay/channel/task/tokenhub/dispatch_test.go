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
