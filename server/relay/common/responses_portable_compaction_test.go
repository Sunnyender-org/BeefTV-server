package common

import (
	"encoding/json"
	"testing"

	commonpkg "github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPortableCompactionReplayKeepsTrailingSummaryAtItsOriginalPosition(t *testing.T) {
	input, err := commonpkg.Marshal([]map[string]any{
		{"role": "developer", "content": "Follow the user's current request."},
		{"role": "user", "content": "Return the receipt for order R-417.", "extra": false},
		{"type": "compaction", "encrypted_content": EncodePortableCompaction("Earlier work is complete; the summary itself is the latest task.")},
	})
	require.NoError(t, err)
	out, changed, err := ReplayPortableResponsesInput(input)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "developer", gjson.GetBytes(out, "0.role").String())
	require.Equal(t, "user", gjson.GetBytes(out, "1.role").String())
	require.Equal(t, "Return the receipt for order R-417.", gjson.GetBytes(out, "1.content").String())
	require.True(t, gjson.GetBytes(out, "1.extra").Exists())
	require.False(t, gjson.GetBytes(out, "1.extra").Bool())
	require.Equal(t, "user", gjson.GetBytes(out, "2.role").String())
	require.Contains(t, gjson.GetBytes(out, "2.content.0.text").String(), "Earlier work is complete")
}

func TestPortableCompactionReplayKeepsCompletedToolProgressAtTheTail(t *testing.T) {
	// Deliberate field order and whitespace make byte preservation observable.
	before := []json.RawMessage{
		json.RawMessage(`{ "content": "Client policy", "role": "developer" }`),
		json.RawMessage(`{"role":"user", "content":"Read the receipt, run its tests, then report the result."}`),
		json.RawMessage(`{ "type":"custom_tool_call", "name":"exec", "call_id":"call_done", "input":"read receipt; run tests" }`),
		json.RawMessage(`{"call_id":"call_done", "output":"Read completed; six tests passed; exit code 0.", "type":"custom_tool_call_output"}`),
	}
	summary, err := commonpkg.Marshal(map[string]string{"type": "compaction", "encrypted_content": EncodePortableCompaction("The requested read and tests completed successfully. Only the final report remains.")})
	require.NoError(t, err)
	input := []byte("[")
	for _, item := range before {
		input = append(input, item...)
		input = append(input, ',')
	}
	input = append(input, summary...)
	input = append(input, ']')
	out, changed, err := ReplayPortableResponsesInput(input)
	require.NoError(t, err)
	require.True(t, changed)
	var after []json.RawMessage
	require.NoError(t, commonpkg.Unmarshal(out, &after))
	require.Len(t, after, 5)
	for i := range before {
		require.Equal(t, before[i], after[i])
	}
	require.Equal(t, "user", gjson.GetBytes(after[4], "role").String())
	require.Contains(t, gjson.GetBytes(after[4], "content.0.text").String(), "Only the final report remains.")
}

func TestPortableCompactionReplayPreservesMixedInputOrder(t *testing.T) {
	input, err := commonpkg.Marshal([]map[string]any{
		{"type": "additional_tools", "tools": []any{}, "vendor": true},
		{"role": "system", "content": "System policy"},
		{"role": "developer", "content": "Developer policy"},
		{"role": "user", "content": "Earlier request", "unknown": map[string]any{"zero": 0, "false": false}},
		{"type": "compaction_summary", "encrypted_content": EncodePortableCompaction("First historical state")},
		{"type": "compaction", "encrypted_content": "gAAAA_native", "native_field": json.RawMessage(`9007199254740993`)},
		{"role": "user", "content": "Ordinary text beefapi:summary:v1:not-an-envelope"},
		{"role": "developer", "content": "Later developer update"},
		{"type": "context_compaction", "encrypted_content": EncodePortableCompaction("Second historical state")},
		{"role": "user", "content": "Current request", "custom": []any{false, 0, "keep"}},
	})
	require.NoError(t, err)
	out, changed, err := ReplayPortableResponsesInput(input)
	require.NoError(t, err)
	require.True(t, changed)
	var before, after []map[string]json.RawMessage
	require.NoError(t, commonpkg.Unmarshal(input, &before))
	require.NoError(t, commonpkg.Unmarshal(out, &after))
	require.Len(t, after, len(before))
	// Every non-owned item keeps all fields and its order, including opaque
	// ciphertext, ordinary prefix-like text and non-leading developer updates.
	for _, i := range []int{0, 1, 2, 3, 5, 6, 7, 9} {
		require.Equal(t, before[i], after[i])
	}
	for i, expected := range map[int]string{4: "First historical state", 8: "Second historical state"} {
		var role string
		require.NoError(t, commonpkg.Unmarshal(after[i]["role"], &role))
		require.Equal(t, "user", role)
		var content []map[string]string
		require.NoError(t, commonpkg.Unmarshal(after[i]["content"], &content))
		require.Contains(t, content[0]["text"], expected)
	}
	again, changed, err := ReplayPortableResponsesInput(out)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, out, again)
}

func TestPortableCompactionReplayAcrossProviders(t *testing.T) {
	for _, kind := range []string{"compaction", "compaction_summary", "context_compaction"} {
		t.Run(kind, func(t *testing.T) {
			input, err := commonpkg.Marshal([]map[string]any{{"type": kind, "id": "cmp_old", "encrypted_content": EncodePortableCompaction("项目 Cedar；下一步补测试")}, {"type": "message", "role": "user", "content": "continue"}})
			require.NoError(t, err)
			out, changed, err := ReplayPortableResponsesInput(input)
			require.NoError(t, err)
			require.True(t, changed)
			require.Equal(t, "message", gjson.GetBytes(out, "0.type").String())
			require.Contains(t, gjson.GetBytes(out, "0.content.0.text").String(), "项目 Cedar；下一步补测试")
			require.False(t, gjson.GetBytes(out, "0.encrypted_content").Exists())
			require.False(t, gjson.GetBytes(out, "0.id").Exists())
			require.Equal(t, "continue", gjson.GetBytes(out, "1.content").String())
			again, changed, err := ReplayPortableResponsesInput(out)
			require.NoError(t, err)
			require.False(t, changed)
			require.Equal(t, out, again)
		})
	}
}

func TestPortableCompactionRejectsCorruptAndFutureEnvelopes(t *testing.T) {
	for _, value := range []string{PortableCompactionPrefix, PortableCompactionPrefix + "***", PortableCompactionPrefix + "/w==", "beefapi:summary:v2:YWJj"} {
		input, _ := commonpkg.Marshal([]map[string]string{
			{"type": "compaction", "encrypted_content": EncodePortableCompaction("Valid history before the invalid envelope")},
			{"role": "user", "content": "Current request"},
			{"type": "compaction", "encrypted_content": value},
		})
		out, changed, err := ReplayPortableResponsesInput(input)
		require.Error(t, err)
		require.False(t, changed)
		require.Nil(t, out)
	}
}

func TestPortableCompactionLeavesNativeAndOrdinaryInputUntouched(t *testing.T) {
	for _, input := range []string{`[{"type":"compaction","encrypted_content":"gAAAA_native"}]`, `[{"role":"user","content":"beefapi:summary:v1:hello"}]`, `"plain input"`} {
		out, changed, err := ReplayPortableResponsesInput([]byte(input))
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, input, string(out))
	}
}

func TestPortableCompactionReplayOnBodyPassthrough(t *testing.T) {
	body, _ := commonpkg.Marshal(map[string]any{"model": "native", "custom_field": true, "input": []map[string]string{{"type": "compaction", "encrypted_content": EncodePortableCompaction("Cedar")}}})
	out, err := SanitizeOpenAIResponsesPayload(body)
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(out, "custom_field").Bool())
	require.Contains(t, gjson.GetBytes(out, "input.0.content.0.text").String(), "Cedar")
}
