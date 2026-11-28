package model

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestAcceptedVideoBeforeFirstPollIsQueued(t *testing.T) {
	task := Task{TaskID: "accepted-before-first-poll", Status: TaskStatusNotStart}
	require.Equal(t, dto.VideoStatusQueued, task.ToOpenAIVideo().Status)
	require.Equal(t, TaskStatusNotStart, task.Status, "projection must not change persisted lifecycle or billing")
	require.Equal(t, dto.VideoStatusUnknown, TaskStatus(TaskStatusUnknown).ToVideoStatus())
	require.Equal(t, dto.VideoStatusUnknown, TaskStatus("provider-unrecognized").ToVideoStatus())
}
