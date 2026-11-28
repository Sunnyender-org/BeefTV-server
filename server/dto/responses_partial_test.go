package dto

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"testing"
)

func TestResponsesOutputPreservesExplicitPartial(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		var output ResponsesOutput
		require.NoError(t, common.UnmarshalJsonStr(`{"type":"message","role":"assistant","partial":`+value+`}`, &output))
		raw, err := common.Marshal(output)
		require.NoError(t, err)
		require.Equal(t, value, gjson.GetBytes(raw, "partial").Raw)
	}
	raw, err := common.Marshal(ResponsesOutput{Type: "message"})
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(raw, "partial").Exists())
}
