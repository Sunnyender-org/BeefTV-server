package openai

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Real Codex runs a harmless local command, then receives an interrupted
// continuation through the production Responses handler. No real account,
// upstream inference, user configuration, or production billing is involved.
func TestCodexCLIContinuesAfterMidstreamOverload(t *testing.T) {
	bin := os.Getenv("BEEFAPI_CODEX_COMPAT_BIN")
	if bin == "" {
		t.Skip("set BEEFAPI_CODEX_COMPAT_BIN for the isolated real-client check")
	}
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)
	for _, tc := range []codexOverloadCase{
		{name: "legacy_stops", legacy: true, overloadAttempt: 2, completeItem: true},
		{name: "partial_text_continues", overloadAttempt: 2},
		{name: "completed_text_continues", overloadAttempt: 2, completeItem: true},
		{name: "completed_tool_in_failed_stream", overloadAttempt: 1, completeItem: true},
		{name: "persistent_overload_is_bounded", overloadAttempt: 2, completeItem: true, persistent: true},
	} {
		t.Run(tc.name, func(t *testing.T) { runCodexOverloadContinuation(t, bin, tc) })
	}
}

type codexOverloadCase struct {
	name                             string
	legacy, completeItem, persistent bool
	overloadAttempt                  int
}

func runCodexOverloadContinuation(t *testing.T, bin string, tc codexOverloadCase) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	require.NoError(t, os.MkdirAll(workspace, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(workspace, "marker.txt"), []byte("OVERLOAD_TOOL_RESULT_OK\n"), 0600))
	var mu sync.Mutex
	var packets [][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"models":[],"data":[]}`)
			return
		}
		var reader io.Reader = r.Body
		switch r.Header.Get("Content-Encoding") {
		case "zstd":
			dec, err := zstd.NewReader(r.Body)
			require.NoError(t, err)
			defer dec.Close()
			reader = dec
		case "gzip":
			dec, err := gzip.NewReader(r.Body)
			require.NoError(t, err)
			defer dec.Close()
			reader = dec
		}
		raw, err := io.ReadAll(reader)
		require.NoError(t, err)
		mu.Lock()
		packets = append(packets, raw)
		attempt := len(packets)
		mu.Unlock()
		var body bytes.Buffer
		send := func(event any) {
			data, err := common.Marshal(event)
			require.NoError(t, err)
			fmt.Fprintf(&body, "data: %s\n\n", data)
		}
		responseID := fmt.Sprintf("resp_overload_%d", attempt)
		send(gin.H{"type": "response.created", "response": gin.H{"id": responseID, "model": "gpt-5.6-sol", "status": "in_progress", "output": []any{}}})
		var item gin.H
		if attempt == 1 {
			item = gin.H{"id": "fc_overload", "type": "function_call", "name": "exec_command", "call_id": "call_overload", "arguments": `{"cmd":"cat marker.txt"}`}
		} else {
			text := "OVERLOAD_CONTINUED_OK"
			phase := "final_answer"
			if attempt == tc.overloadAttempt || (tc.persistent && attempt >= tc.overloadAttempt) {
				text, phase = "I have read the file.", "commentary"
			}
			item = gin.H{"id": "msg_" + responseID, "type": "message", "role": "assistant", "phase": phase, "content": []any{gin.H{"type": "output_text", "text": text, "annotations": []any{}}}}
		}
		send(gin.H{"type": "response.output_item.added", "output_index": 0, "item": item})
		if attempt != 1 {
			send(gin.H{"type": "response.output_text.delta", "item_id": item["id"], "output_index": 0, "content_index": 0, "delta": item["content"].([]any)[0].(gin.H)["text"]})
		}
		if attempt != tc.overloadAttempt || tc.completeItem {
			send(gin.H{"type": "response.output_item.done", "output_index": 0, "item": item})
		}
		c, _ := gin.CreateTestContext(w)
		c.Request = r
		c.Request.Host = "global.beefapi.com"
		if attempt == tc.overloadAttempt || (tc.persistent && attempt >= tc.overloadAttempt) {
			apiErr := types.WithOpenAIError(types.OpenAIError{Code: "server_is_overloaded", Type: "server_error", Message: "Our servers are currently overloaded. Please try again later."}, http.StatusOK)
			if tc.legacy {
				// Reproduce the old wire contract with the same real client.
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = c.Writer.Write(body.Bytes())
				require.NoError(t, helper.WriteResponsesStreamError(c, apiErr))
				return
			}
			send(gin.H{"type": "response.failed", "response": gin.H{"id": responseID, "status": "failed", "error": apiErr.ToOpenAIError()}})
		} else {
			send(gin.H{"type": "response.completed", "response": gin.H{"id": responseID, "model": "gpt-5.6-sol", "status": "completed", "output": []any{item}, "usage": gin.H{"input_tokens": 10, "output_tokens": 3, "total_tokens": 13}}})
		}
		_, apiErr := OaiResponsesStreamHandler(c, codexOverloadRelayInfo(), &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(&body)})
		if attempt == tc.overloadAttempt || (tc.persistent && attempt >= tc.overloadAttempt) {
			require.NotNil(t, apiErr)
			require.Equal(t, types.ErrorCode("server_is_overloaded"), apiErr.GetErrorCode(), "upstream diagnostics and gateway retry boundary stay unchanged")
		} else {
			require.Nil(t, apiErr)
		}
	}))
	defer server.Close()
	config := fmt.Sprintf(`model_provider = "custom"
model = "gpt-5.6-sol"
disable_response_storage = true
[model_providers.custom]
name = "OpenAI"
base_url = %q
wire_api = "responses"
requires_openai_auth = true
`, server.URL+"/v1")
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"OPENAI_API_KEY":"local-fixture-no-secret"}`), 0600))
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "exec", "--json", "--sandbox", "read-only", "--ignore-rules", "--skip-git-repo-check", "-C", workspace, "Read marker.txt with a shell command, then reply OVERLOAD_CONTINUED_OK.")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + home, "XDG_CONFIG_HOME=" + home, "TERM=dumb"}
	output, err := cmd.CombinedOutput()
	require.NoError(t, ctx.Err(), string(output))
	mu.Lock()
	defer mu.Unlock()
	if tc.legacy {
		require.Error(t, err, string(output))
		require.Len(t, packets, 2, "the old capacity code ends the turn without a retry")
		require.Contains(t, string(output), `"type":"turn.failed"`)
	} else if tc.persistent {
		require.Error(t, err, string(output))
		require.Len(t, packets, 7, "one tool turn, one failed continuation, and five default retries")
		require.Contains(t, string(output), `"type":"turn.failed"`)
		require.NotContains(t, string(output), "Our servers are currently overloaded")
	} else {
		require.NoError(t, err, string(output))
		require.Len(t, packets, tc.overloadAttempt+1, "only the interrupted continuation is retried")
		require.Contains(t, string(output), "OVERLOAD_CONTINUED_OK")
		require.NotContains(t, string(output), `"type":"turn.failed"`)
		require.NotContains(t, string(output), "Our servers are currently overloaded")
		for _, packet := range packets[1:] {
			toolOutput := gjson.GetBytes(packet, `input.#(type=="function_call_output")`)
			require.Equal(t, "call_overload", toolOutput.Get("call_id").String())
			require.Contains(t, toolOutput.Raw, "OVERLOAD_TOOL_RESULT_OK", "the successful tool result survives recovery")
		}
	}
	completedCommands := 0
	for _, line := range strings.Split(string(output), "\n") {
		if gjson.Get(line, "type").String() == "item.completed" && gjson.Get(line, "item.type").String() == "command_execution" {
			completedCommands++
		}
	}
	require.Equal(t, 1, completedCommands, string(output))
	t.Logf("requests=%d completed_commands=%d case=%s", len(packets), completedCommands, tc.name)
}

func codexOverloadRelayInfo() *relaycommon.RelayInfo {
	info := newResponsesRelayInfo(true)
	info.OriginModelName = "gpt-5.6-sol"
	info.ChannelMeta.UpstreamModelName = "gpt-5.6-sol"
	return info
}
