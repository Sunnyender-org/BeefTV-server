package dto

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"testing"
)

func TestResponsesReasoningRequiresSummaryArray(t *testing.T) {
	for _, summary := range [][]ResponsesReasoningSummaryPart{nil, {}, {{Type: "summary_text", Text: "fixture reasoning"}}} {
		body, err := common.Marshal(ResponsesOutput{Type: "reasoning", ID: "rs_fixture", Summary: summary})
		require.NoError(t, err)
		got := gjson.GetBytes(body, "summary")
		require.True(t, got.IsArray(), string(body))
		require.Len(t, got.Array(), len(summary))
		if len(summary) > 0 {
			require.Equal(t, summary[0].Text, got.Get("0.text").String())
		}
	}
	body, err := common.Marshal(ResponsesOutput{Type: "function_call", Name: "exec_command"})
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(body, "summary").Exists())
}
