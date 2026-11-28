package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOfficialVideoTaskIDFromStoredUpstreamOrData(t *testing.T) {
	require.Equal(t, "", OfficialVideoTaskID(nil))
	require.Equal(t, "", OfficialVideoTaskID(&Task{TaskID: "task_local"}))
	require.Equal(t, "", OfficialVideoTaskID(&Task{TaskID: "cgt-same", PrivateData: TaskPrivateData{UpstreamTaskID: "cgt-same"}}))
	require.Equal(t, "cgt-20260831144243-q9cdj", OfficialVideoTaskID(&Task{
		TaskID:      "task_local",
		PrivateData: TaskPrivateData{UpstreamTaskID: "cgt-20260831144243-q9cdj"},
	}))
	require.Equal(t, "cgt-from-data", OfficialVideoTaskID(&Task{
		TaskID: "task_local",
		Data:   []byte(`{"id":"cgt-from-data","status":"succeeded"}`),
	}))
}

func TestPersistOfficialVideoTaskIDCopiesDataID(t *testing.T) {
	task := &Task{
		TaskID: "task_local",
		Data:   []byte(`{"id":"cgt-from-data"}`),
	}
	require.NoError(t, PersistOfficialVideoTaskID(task))
	require.Equal(t, "cgt-from-data", task.PrivateData.UpstreamTaskID)
}
