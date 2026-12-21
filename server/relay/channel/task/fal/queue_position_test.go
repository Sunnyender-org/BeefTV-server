package fal

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestQueuePositionParseAndProject(t *testing.T) {
	pos := 3
	adaptor := &TaskAdaptor{}
	info, err := adaptor.ParseTaskResult([]byte(`{"request_id":"req_1","status":"IN_QUEUE","queue_position":3}`))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSubmitted, info.Status)
	require.NotNil(t, info.QueuePosition)
	require.Equal(t, 3, *info.QueuePosition)

	infoNoPos, err := adaptor.ParseTaskResult([]byte(`{"request_id":"req_2","status":"IN_QUEUE"}`))
	require.NoError(t, err)
	require.Nil(t, infoNoPos.QueuePosition)

	infoZero, err := adaptor.ParseTaskResult([]byte(`{"request_id":"req_3","status":"IN_QUEUE","queue_position":0}`))
	require.NoError(t, err)
	require.Nil(t, infoZero.QueuePosition)

	upscale := &UpscaleAdaptor{}
	upInfo, err := upscale.ParseTaskResult([]byte(`{"request_id":"up_1","status":"IN_QUEUE","queue_position":2}`))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSubmitted, upInfo.Status)
	require.NotNil(t, upInfo.QueuePosition)
	require.Equal(t, 2, *upInfo.QueuePosition)

	queuedTask := &model.Task{
		TaskID:      "task_queued_1",
		Status:      model.TaskStatusSubmitted,
		Properties:  model.Properties{OriginModelName: "minimax-h3-beeftv"},
		PrivateData: model.TaskPrivateData{QueuePosition: &pos},
	}

	raw, err := adaptor.ConvertToOpenAIVideo(queuedTask)
	require.NoError(t, err)
	var converted dto.OpenAIVideo
	require.NoError(t, json.Unmarshal(raw, &converted))
	require.Equal(t, dto.VideoStatusQueued, converted.Status)
	require.Equal(t, float64(3), converted.Metadata["queue_position"])

	pub := queuedTask.ToPublicOpenAIVideo()
	require.Equal(t, dto.VideoStatusQueued, pub.Status)
	require.Equal(t, 3, pub.Metadata["queue_position"])

	receipt := service.FalUpscaleReceipt(context.Background(), queuedTask)
	require.Equal(t, "queued", receipt["status"])
	require.Equal(t, 3, receipt["queue_position"])

	// Running tasks never emit queue_position even if stale data were passed.
	runningTask := &model.Task{
		TaskID:      "task_running_1",
		Status:      model.TaskStatusInProgress,
		Properties:  model.Properties{OriginModelName: "minimax-h3-beeftv"},
		PrivateData: model.TaskPrivateData{QueuePosition: &pos},
	}
	pubRunning := runningTask.ToPublicOpenAIVideo()
	require.Equal(t, dto.VideoStatusInProgress, pubRunning.Status)
	require.Nil(t, pubRunning.Metadata)

	runReceipt := service.FalUpscaleReceipt(context.Background(), runningTask)
	require.Equal(t, "in_progress", runReceipt["status"])
	_, hasQueuePos := runReceipt["queue_position"]
	require.False(t, hasQueuePos)
}

func TestNormalizeFalQueuePosition(t *testing.T) {
	intPtr := func(v int) *int { return &v }

	// Official fal.ai returns 0-based queue_position (0 = next in line).
	got := normalizeFalQueuePosition("https://queue.fal.run", intPtr(0))
	require.NotNil(t, got)
	require.Equal(t, 1, *got)

	got = normalizeFalQueuePosition("https://queue.fal.run", intPtr(3))
	require.NotNil(t, got)
	require.Equal(t, 4, *got)

	require.Nil(t, normalizeFalQueuePosition("https://queue.fal.run", intPtr(-1)))
	require.Nil(t, normalizeFalQueuePosition("https://queue.fal.run", nil))

	// Self-hosted gateway returns 1-based queue_position.
	require.Nil(t, normalizeFalQueuePosition("https://h3-gateway.example.test", intPtr(0)))
	got = normalizeFalQueuePosition("https://h3-gateway.example.test", intPtr(1))
	require.NotNil(t, got)
	require.Equal(t, 1, *got)
	got = normalizeFalQueuePosition("https://h3-gateway.example.test", intPtr(3))
	require.NotNil(t, got)
	require.Equal(t, 3, *got)
}
