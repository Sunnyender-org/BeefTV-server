package fal

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestFalAndUpscaleExecPoolExtractionAndIsolation(t *testing.T) {
	t.Run("TaskAdaptor extracts normalized exec_pool and omits it from public OpenAI video JSON", func(t *testing.T) {
		a := &TaskAdaptor{}
		raw := []byte(`{
			"request_id":"h3_12345",
			"status":"COMPLETED",
			"exec_pool":"b70",
			"timings":{"inference_s":42.5,"queue_s":1.2},
			"video":{"url":"https://cos.example.com/out.mp4","content_type":"video/mp4"}
		}`)
		info, err := a.ParseTaskResult(raw)
		require.NoError(t, err)
		require.Equal(t, "b70", info.ExecPool)

		task := &model.Task{
			TaskID:     "task-h3-1",
			Status:     model.TaskStatusSuccess,
			Data:       raw,
			Properties: model.Properties{OriginModelName: "minimax-h3-beeftv"},
			PrivateData: model.TaskPrivateData{
				ExecPool: info.ExecPool,
			},
		}
		pubJSON, err := a.ConvertToOpenAIVideo(task)
		require.NoError(t, err)
		require.NotContains(t, string(pubJSON), "exec_pool")
		require.NotContains(t, string(pubJSON), "b70")
		require.Contains(t, string(pubJSON), "inference_s")
	})

	t.Run("TaskAdaptor drops unknown exec_pool values", func(t *testing.T) {
		a := &TaskAdaptor{}
		info, err := a.ParseTaskResult([]byte(`{
			"request_id":"h3_99999",
			"status":"COMPLETED",
			"exec_pool":"internal-host-10.0.0.1",
			"video":{"url":"https://cos.example.com/out.mp4","content_type":"video/mp4"}
		}`))
		require.NoError(t, err)
		require.Empty(t, info.ExecPool)
	})

	t.Run("UpscaleAdaptor extracts normalized exec_pool and omits it from public receipt", func(t *testing.T) {
		a := &UpscaleAdaptor{}
		raw := []byte(`{
			"request_id":"up_12345",
			"status":"COMPLETED",
			"exec_pool":"pro5000",
			"video":{"url":"https://cos.example.com/up.mp4","content_type":"video/mp4"}
		}`)
		info, err := a.ParseTaskResult(raw)
		require.NoError(t, err)
		require.Equal(t, "pro5000", info.ExecPool)

		task := &model.Task{
			TaskID:     "task-up-1",
			Status:     model.TaskStatusSuccess,
			Properties: model.Properties{OriginModelName: "flashvsr-plus-beeftv"},
			PrivateData: model.TaskPrivateData{
				ExecPool: info.ExecPool,
			},
		}
		pubJSON, err := a.ConvertToOpenAIVideo(task)
		require.NoError(t, err)
		require.NotContains(t, string(pubJSON), "exec_pool")
		require.NotContains(t, string(pubJSON), "pro5000")
	})
}
