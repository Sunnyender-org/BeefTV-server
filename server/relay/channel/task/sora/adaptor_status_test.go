package sora

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestSeedanceAcceptedUnknownStatusKeepsPolling(t *testing.T) {
	a := &TaskAdaptor{polledTokenBox: true, polledTaskID: "task_live"}
	for _, status := range []string{"unknown", "in_progress", "completed"} {
		body := []byte(`{"id":"task_live","model":"doubao-seedance-2-0-260128","status":"` + status + `","progress":0}`)
		result, err := a.ParseTaskResult(body)
		require.NoError(t, err)
		want := map[string]string{"unknown": model.TaskStatusQueued, "in_progress": model.TaskStatusInProgress, "completed": model.TaskStatusSuccess}
		require.Equal(t, want[status], result.Status)
		require.Empty(t, result.Reason)
	}
	// The wire model is whatever the channel mapping named it (TokenBox: doubao-seedance-2-0-LLm);
	// the TokenBox route marker and the polled task id decide, not the model string.
	result, err := a.ParseTaskResult([]byte(`{"id":"task_live","model":"doubao-seedance-2-0-LLm","status":"unknown"}`))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusQueued, result.Status)
}

func TestSeedanceUnknownDoesNotMaskErrorsOrUnrelatedResponses(t *testing.T) {
	a := &TaskAdaptor{polledTokenBox: true, polledTaskID: "task_live"}
	// Off the TokenBox route (plain Sora/OpenAI video channels) "unknown" never becomes a live task,
	// and on it a different task id is not ours.
	for _, other := range []*TaskAdaptor{{}, {polledTaskID: "task_live"}, {polledTokenBox: true, polledTaskID: "task_other"}} {
		for _, body := range []string{`{"id":"task_live","model":"sora-2","status":"unknown"}`, `{"id":"task_live","model":"doubao-seedance-2-0-260128","status":"unknown"}`} {
			bare, err := other.ParseTaskResult([]byte(body))
			require.NoError(t, err)
			require.Empty(t, bare.Status)
		}
	}
	for _, body := range []string{
		`{"model":"doubao-seedance-2-0-260128","status":"unknown"}`,
		`{"id":"task_live","model":"doubao-seedance-2-0-260128","status":"unknown","error":{"code":"failed","message":"upstream failure"}}`,
		`{"id":"task_live","model":"doubao-seedance-2-0-260128","status":"unexpected"}`,
	} {
		result, err := a.ParseTaskResult([]byte(body))
		require.NoError(t, err)
		require.Empty(t, result.Status)
	}
	result, err := a.ParseTaskResult([]byte(`{"id":"task_live","model":"doubao-seedance-2-0-260128","status":"failed","error":{"message":"generation failed"}}`))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusFailure, result.Status)
	require.Equal(t, "generation failed", result.Reason)
}
