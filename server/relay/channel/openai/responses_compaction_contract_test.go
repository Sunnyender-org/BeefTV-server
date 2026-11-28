package openai

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNativeCompactionStreamUsesCompletedItem(t *testing.T) {
	const item = `{"type":"compaction","encrypted_content":"native_ciphertext"}`
	done := func(value string) string {
		return `data: {"type":"response.output_item.done","output_index":0,"item":` + value + "}\n\n"
	}
	completed := func(output string) string {
		return `data: {"type":"response.completed","response":{"id":"resp_native","status":"completed","usage":{"input_tokens":4,"output_tokens":2,"total_tokens":6}` + output + "}}\n\n"
	}
	for _, tc := range []struct {
		name, items, terminal string
		valid                 bool
	}{
		{"omitted_final_output", done(item), completed(""), true},
		{"empty_final_output", done(item), completed(`,"output":[]`), true},
		{"null_final_output", done(item), completed(`,"output":null`), true},
		{"repeated_final_output", done(item), completed(`,"output":[` + item + `]`), true},
		{"done_terminal_alias", done(item), strings.Replace(completed(""), "response.completed", "response.done", 1), true},
		{"missing_stream_item", "", completed(`,"output":[` + item + `]`), false},
		{"duplicate_stream_items", done(item) + done(item), completed(""), false},
		{"empty_ciphertext", done(`{"type":"compaction","encrypted_content":""}`), completed(""), false},
		{"whitespace_ciphertext", done(`{"type":"compaction","encrypted_content":"  "}`), completed(""), false},
		{"ordinary_output", done(`{"type":"message","role":"assistant","content":[]}`), completed(""), false},
		{"missing_terminal", done(item), "", false},
		{"upstream_failure", done(item), "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_native\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"failed\"}}}\n\n", false},
		{"cancelled", done(item), "data: {\"type\":\"response.cancelled\",\"response\":{\"id\":\"resp_native\",\"status\":\"cancelled\"}}\n\n", false},
		{"canceled", done(item), "data: {\"type\":\"response.canceled\",\"response\":{\"id\":\"resp_native\",\"status\":\"canceled\"}}\n\n", false},
		{"incomplete", done(item), "data: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"resp_native\",\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newResponsesRiskTestContext()
			c.Set("risk_visible_warning", "")
			info := summaryInfo()
			info.ChannelSetting.ResponsesCompactionSummary = false
			body := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_native\",\"status\":\"in_progress\"}}\n\n" + tc.items + tc.terminal
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))})
			if !tc.valid {
				require.NotNil(t, err)
				require.NotContains(t, w.Body.String(), `"type":"response.completed"`)
				return
			}
			require.Nil(t, err)
			require.Equal(t, 4, usage.PromptTokens)
			require.Equal(t, 2, usage.CompletionTokens)
			require.NotContains(t, w.Body.String(), "response.failed")
			count := 0
			terminal := false
			for _, line := range strings.Split(w.Body.String(), "\n") {
				if !strings.HasPrefix(line, "data:") {
					continue
				}
				event := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				switch gjson.Get(event, "type").String() {
				case "response.output_item.done":
					count++
					require.Equal(t, "native_ciphertext", gjson.Get(event, "item.encrypted_content").String())
				case "response.completed", "response.done":
					terminal = true
				}
			}
			require.Equal(t, 1, count)
			require.True(t, terminal)
		})
	}
}
