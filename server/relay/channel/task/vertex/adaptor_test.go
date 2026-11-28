package vertex

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/stretchr/testify/require"
)

func TestParseTaskResultPreservesOperationIdentity(t *testing.T) {
	for _, payload := range []string{
		`{"name":"projects/p/locations/global/models/video/operations/owned","done":false}`,
		`{"name":"projects/p/locations/global/models/video/operations/owned","done":true,"response":{"video":"bXA0IQ=="}}`,
		`{"name":"projects/p/locations/global/models/video/operations/owned","done":true,"error":{"message":"failed"}}`,
	} {
		result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(payload))
		require.NoError(t, err)
		require.Equal(t, taskcommon.EncodeLocalTaskID("projects/p/locations/global/models/video/operations/owned"), result.TaskID)
	}
	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{"done":true,"response":{"video":"bXA0IQ=="}}`))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, result.Status)
	require.Empty(t, result.TaskID, "a legacy reply without a name must not invent an identity")
}
