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

func TestAdminUpstreamTaskIDCoversAllSuppliersAndRequestIDs(t *testing.T) {
	require.Equal(t, "", AdminUpstreamTaskID(nil))
	require.Equal(t, "", AdminUpstreamTaskID(&Task{TaskID: "task_local"}))
	require.Equal(t, "", AdminUpstreamTaskID(&Task{
		TaskID:      "task_local",
		PrivateData: TaskPrivateData{UpstreamTaskID: "task_local"},
	}))
	require.Equal(t, "", AdminUpstreamTaskID(&Task{
		TaskID:      "task_local",
		PrivateData: TaskPrivateData{UpstreamTaskID: "local:task_local"},
	}))
	for _, tc := range []struct {
		name string
		task *Task
		want string
	}{
		{
			name: "tencent mps workflow task",
			task: &Task{
				TaskID:      "task_mps_1",
				PrivateData: TaskPrivateData{UpstreamTaskID: "2600010949-WorkflowTask-example0001"},
			},
			want: "2600010949-WorkflowTask-example0001",
		},
		{
			name: "tencent vod video task",
			task: &Task{
				TaskID:      "task_vod_1",
				PrivateData: TaskPrivateData{UpstreamTaskID: "1250000000-kling_video_v3-example0001"},
			},
			want: "1250000000-kling_video_v3-example0001",
		},
		{
			name: "fal uuid",
			task: &Task{
				TaskID:      "task_fal_1",
				PrivateData: TaskPrivateData{UpstreamTaskID: "00000000-0000-7000-8000-000000000001"},
			},
			want: "00000000-0000-7000-8000-000000000001",
		},
		{
			name: "minimax h3",
			task: &Task{
				TaskID:      "task_h3_1",
				PrivateData: TaskPrivateData{UpstreamTaskID: "h3_example0000000000000001"},
			},
			want: "h3_example0000000000000001",
		},
		{
			name: "tencent response request id fallback",
			task: &Task{
				TaskID: "task_req_1",
				Data:   []byte(`{"Response":{"RequestId":"a1b2c3d4-req"}}`),
			},
			want: "a1b2c3d4-req",
		},
		{
			name: "generic request_id fallback",
			task: &Task{
				TaskID: "task_req_2",
				Data:   []byte(`{"request_id":"req_upstream_999"}`),
			},
			want: "req_upstream_999",
		},
		{
			name: "array data extracts first element id over request_id",
			task: &Task{
				TaskID: "task_th_1",
				Data:   []byte(`{"code":0,"request_id":"req_th_1","data":[{"id":"upstream-array-01"}]}`),
			},
			want: "upstream-array-01",
		},
		{
			name: "empty array data still falls back to top-level request_id",
			task: &Task{
				TaskID: "task_th_2",
				Data:   []byte(`{"code":40001,"request_id":"req_th_empty","data":[]}`),
			},
			want: "req_th_empty",
		},
		{
			name: "data.id fallback ignores local prefix",
			task: &Task{
				TaskID:      "task_mps_2",
				PrivateData: TaskPrivateData{UpstreamTaskID: "local:task_mps_2"},
				Data:        []byte(`{"id":"2600010949-WorkflowTask-fallback"}`),
			},
			want: "2600010949-WorkflowTask-fallback",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, AdminUpstreamTaskID(tc.task))
		})
	}
}
