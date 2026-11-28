package helper

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSanitizeClaudeCountTokensRequestBodyRemovesGenerationFields(t *testing.T) {
	body := []byte(`{
		"model":"claude-sonnet-4-6",
		"temperature":1,
		"top_p":1,
		"top_k":5,
		"stream":true,
		"stop_sequences":["x"],
		"stop":["y"],
		"max_tokens":100,
		"system":"You are Claude Code",
		"tools":[{"name":"Read","input_schema":{"type":"object"}}],
		"messages":[{"role":"user","content":"hi"}]
	}`)

	prepared := SanitizeClaudeCountTokensRequestBody(body)

	for _, path := range []string{"temperature", "top_p", "top_k", "stream", "stop_sequences", "stop"} {
		require.False(t, gjson.GetBytes(prepared, path).Exists(), path)
	}
	require.Equal(t, int64(100), gjson.GetBytes(prepared, "max_tokens").Int())
	require.True(t, gjson.GetBytes(prepared, "system").Exists())
	require.True(t, gjson.GetBytes(prepared, "tools").Exists())
	require.True(t, gjson.GetBytes(prepared, "messages").Exists())
}
