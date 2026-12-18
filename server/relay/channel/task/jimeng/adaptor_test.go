package jimeng

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestJimengParseTaskResultAndOpenAIVideoProjection(t *testing.T) {
	a := &TaskAdaptor{}

	// Transient query errors (rate limit 50429, concurrency 50430, 505xx) must
	// return a Go error so the poller retains the pending task and precharge.
	for _, body := range []string{
		`{"code":50400,"message":"access denied","data":{}}`,
		`{"code":50401,"message":"unauthorized","data":null}`,
		`{"code":50429,"message":"rate limit exceeded","data":{"status":"generating"}}`,
		`{"code":50430,"message":"concurrency limit","data":{"status":"in_queue"}}`,
		`{"code":50500,"message":"internal error","data":{}}`,
	} {
		res, err := a.ParseTaskResult([]byte(body))
		require.Error(t, err)
		require.Nil(t, res)
	}

	// Terminal task statuses under code 10000 map to TaskStatusFailure.
	res, err := a.ParseTaskResult([]byte(`{"code":10000,"message":"ok","data":{"status":"failed"}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, res.Status)
	require.Equal(t, "100%", res.Progress)
	require.NotEmpty(t, res.Reason)

	// Empty task.Data on a failed task projects cleanly without HTTP 500.
	out, err := a.ConvertToOpenAIVideo(&model.Task{
		TaskID:     "task_jimeng_fail",
		Status:     model.TaskStatusFailure,
		Progress:   "100%",
		FailReason: "upstream video submission reconciliation timed out",
	})
	require.NoError(t, err)
	var video map[string]any
	require.NoError(t, common.Unmarshal(out, &video))
	require.Equal(t, "failed", video["status"])
	errObj, _ := video["error"].(map[string]any)
	require.Equal(t, "upstream video submission reconciliation timed out", errObj["message"])
	require.Equal(t, "failed", errObj["code"])
}

func TestJimengMapsTopLevelAspectRatioRatioAndSize(t *testing.T) {
	a := &TaskAdaptor{}
	for _, tc := range []struct {
		name, body, want string
	}{
		{"top-level aspect_ratio", `{"model":"jimeng_v30","prompt":"portrait","aspect_ratio":"9:16"}`, "9:16"},
		{"top-level ratio", `{"model":"jimeng_v30","prompt":"portrait","ratio":"9:16"}`, "9:16"},
		{"metadata ratio", `{"model":"jimeng_v30","prompt":"portrait","metadata":{"ratio":"9:16"}}`, "9:16"},
		{"size ratio literal", `{"model":"jimeng_v30","prompt":"portrait","size":"9:16"}`, "9:16"},
		{"size pixel portrait", `{"model":"jimeng_v30","prompt":"portrait","size":"720x1280"}`, "9:16"},
		{"top-level beats metadata", `{"model":"jimeng_v30","prompt":"portrait","aspect_ratio":"9:16","metadata":{"aspect_ratio":"16:9"}}`, "9:16"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req rc.TaskSubmitReq
			require.NoError(t, common.UnmarshalJsonStr(tc.body, &req))
			payload, err := a.convertToRequestPayload(&req, &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "jimeng_v30"}})
			require.NoError(t, err)
			require.Equal(t, tc.want, payload.AspectRatio)
		})
	}
}

func TestJimengParseTaskResultClassifiesMissingURLOnDone(t *testing.T) {
	a := &TaskAdaptor{}
	for _, body := range []string{
		`{"code":10000,"message":"ok","data":{"status":"done","video_url":""}}`,
		`{"code":10000,"message":"ok","data":{"status":"done","video_url":"http://example.invalid/out.mp4"}}`,
	} {
		res, err := a.ParseTaskResult([]byte(body))
		require.Nil(t, res, body)
		require.ErrorIs(t, err, rc.ErrTerminalSuccessMissingOutput, body)
	}
}
