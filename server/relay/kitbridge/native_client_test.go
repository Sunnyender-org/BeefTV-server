package kitbridge_test

import (
	"bytes"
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	rc "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type nativeClientAdaptor interface {
	Init(*rc.RelayInfo)
	ConvertOpenAIResponsesRequest(*gin.Context, *rc.RelayInfo, dto.OpenAIResponsesRequest) (any, error)
	DoRequest(*gin.Context, *rc.RelayInfo, io.Reader) (any, error)
	DoResponse(*gin.Context, *http.Response, *rc.RelayInfo) (any, *types.NewAPIError)
}

// This opt-in check runs the installed CLI against actual channel adaptors and
// their RelayKit response handlers. Both servers are loopback fixtures. A fresh
// home, dummy auth, read-only sandbox and minimal environment exclude real
// account state, MCP configuration and live upstream calls.
func TestNativeCodexRelayKitChannelStreams(t *testing.T) {
	binary := os.Getenv("BEEFAPI_CODEX_COMPAT_BIN")
	if binary == "" {
		t.Skip("set BEEFAPI_CODEX_COMPAT_BIN to run the installed Codex CLI")
	}
	version, err := exec.Command(binary, "--version").CombinedOutput()
	require.NoError(t, err, string(version))
	t.Logf("native client: %s", strings.TrimSpace(string(version)))
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	for _, source := range []struct {
		name        string
		format      types.RelayFormat
		channelType int
		adaptor     func() nativeClientAdaptor
	}{
		{"tokenhub_chat", types.RelayFormatOpenAI, constant.ChannelTypeTencent, func() nativeClientAdaptor { return &tencent.TokenHubAdaptor{} }},
		{"claude", types.RelayFormatClaude, constant.ChannelTypeAnthropic, func() nativeClientAdaptor { return &claude.Adaptor{} }},
		{"gemini", types.RelayFormatGemini, constant.ChannelTypeGemini, func() nativeClientAdaptor { return &gemini.Adaptor{} }},
	} {
		for _, withTool := range []bool{false, true} {
			name := source.name + "/text"
			if withTool {
				name = source.name + "/tool_replay"
			}
			t.Run(name, func(t *testing.T) {
				var calls, replays, completed, usageTokens atomic.Int32
				failures := make(chan error, 16)
				fail := func(w http.ResponseWriter, err error) {
					failures <- err
					http.Error(w, err.Error(), http.StatusBadGateway)
				}
				var toolIdentity atomic.Value
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					validPath := r.URL.Path == "/v1/chat/completions"
					if source.format == types.RelayFormatClaude {
						validPath = r.URL.Path == "/v1/messages"
					}
					if source.format == types.RelayFormatGemini {
						validPath = strings.HasSuffix(r.URL.Path, ":streamGenerateContent") && r.URL.Query().Get("alt") == "sse"
					}
					if r.Method != http.MethodPost || !validPath {
						fail(w, fmt.Errorf("adaptor selected incorrect upstream route %s %s", r.Method, r.URL))
						return
					}
					raw, err := io.ReadAll(r.Body)
					if err != nil {
						fail(w, err)
						return
					}
					index := calls.Add(1)
					toolName, _ := toolIdentity.Load().(string)
					if !strings.Contains(string(raw), "RELAYKIT_NATIVE_OK") {
						fail(w, fmt.Errorf("converted upstream request lost the user prompt"))
						return
					}
					if withTool && index == 1 {
						toolName = nativeFixtureToolName(raw, source.format)
						if toolName == "" {
							fail(w, fmt.Errorf("converted request has no declared exec_command tool: %s", raw))
							return
						}
						toolIdentity.Store(toolName)
					}
					if withTool && index > 1 {
						if err := nativeFixtureCheckReplay(raw, source.format, toolName); err != nil {
							fail(w, err)
							return
						}
						replays.Add(1)
					}
					w.Header().Set("Content-Type", "text/event-stream")
					for _, packet := range nativeFixturePackets(source.format, withTool && index == 1, toolName) {
						b, err := common.Marshal(packet)
						if err != nil {
							failures <- err
							return
						}
						if _, err = fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
							failures <- err
							return
						}
						w.(http.Flusher).Flush()
					}
					if source.format == types.RelayFormatOpenAI {
						_, _ = io.WriteString(w, "data: [DONE]\n\n")
					}
				}))
				defer upstream.Close()
				gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						_, _ = io.WriteString(w, `{"models":[],"data":[]}`)
						return
					}
					if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
						fail(w, fmt.Errorf("unexpected gateway request %s %s", r.Method, r.URL.Path))
						return
					}
					var request dto.OpenAIResponsesRequest
					if err := common.DecodeJson(r.Body, &request); err != nil {
						fail(w, err)
						return
					}
					c, _ := gin.CreateTestContext(w)
					c.Request = r
					c.Set(common.RequestIdKey, "native_relaykit")
					c.Set("risk_visible_warning", "")
					info := &rc.RelayInfo{RelayMode: relayconstant.RelayModeResponses, RelayFormat: types.RelayFormatOpenAIResponses, IsStream: true, ClientWantsStream: true, StartTime: time.Now(), DisablePing: true, Request: &request,
						OriginModelName: request.Model, RequestURLPath: "/v1/responses", ChannelMeta: &rc.ChannelMeta{ChannelType: source.channelType, ChannelBaseUrl: upstream.URL, ApiKey: "sk-local-fixture", UpstreamModelName: "model-test"}}
					adaptor := source.adaptor()
					adaptor.Init(info)
					converted, err := adaptor.ConvertOpenAIResponsesRequest(c, info, request)
					if err != nil {
						fail(w, err)
						return
					}
					encoded, err := common.Marshal(converted)
					if err != nil {
						fail(w, err)
						return
					}
					result, err := adaptor.DoRequest(c, info, bytes.NewReader(encoded))
					if err != nil {
						fail(w, err)
						return
					}
					response, ok := result.(*http.Response)
					if !ok || response == nil {
						fail(w, fmt.Errorf("unexpected upstream response %T", result))
						return
					}
					if response.StatusCode != http.StatusOK {
						raw, _ := io.ReadAll(response.Body)
						response.Body.Close()
						fail(w, fmt.Errorf("upstream %d: %s", response.StatusCode, raw))
						return
					}
					value, apiErr := adaptor.DoResponse(c, response, info)
					if apiErr != nil {
						failures <- fmt.Errorf("response conversion: %v", apiErr)
						return
					}
					usage, ok := value.(*dto.Usage)
					if !ok || usage.PromptTokens != 40 || usage.CompletionTokens != 7 || usage.TotalTokens != 47 {
						failures <- fmt.Errorf("observed upstream usage changed: %+v", value)
						return
					}
					usageTokens.Add(int32(usage.TotalTokens))
					completed.Add(1)
				}))
				defer gateway.Close()
				output := runNativeFixtureCLI(t, binary, gateway.URL, withTool)
				if directory := os.Getenv("BEEFAPI_RELAYKIT_NATIVE_EVIDENCE_DIR"); directory != "" {
					require.NoError(t, os.MkdirAll(directory, 0700))
					file := strings.ReplaceAll(name, "/", "-") + ".jsonl"
					require.NoError(t, os.WriteFile(filepath.Join(directory, file), []byte(output), 0600))
				}
				for len(failures) > 0 {
					require.NoError(t, <-failures, output)
				}
				expected := int32(1)
				if withTool {
					expected = 2
					require.EqualValues(t, 1, replays.Load(), output)
					var executed bool
					for _, line := range strings.Split(output, "\n") {
						event := gjson.Parse(line)
						if event.Get("type").String() == "item.completed" && event.Get("item.type").String() == "command_execution" && event.Get("item.status").String() == "completed" && event.Get("item.exit_code").Int() == 0 && strings.Contains(event.Get("item.command").String(), "pwd") {
							executed = true
						}
					}
					require.True(t, executed, "Codex must actually execute the read-only command: %s", output)
					t.Logf("declared upstream tool identity replayed by native CLI: %s", toolIdentity.Load())
				}
				require.Equal(t, expected, calls.Load(), output)
				require.Eventually(t, func() bool { return completed.Load() == expected }, time.Second, time.Millisecond, output)
				require.Equal(t, expected*47, usageTokens.Load(), output)
				require.Contains(t, output, `"type":"turn.completed"`)
				require.Contains(t, output, `"text":"RELAYKIT_NATIVE_OK"`)
				require.NotContains(t, output, "Reconnecting")
				require.NotContains(t, output, "stream closed before response.completed")
				require.NotContains(t, output, "unknown tool")
				t.Logf("real CLI completed through adaptor transport and RelayKit handler: requests=%d, tool replays=%d, observed tokens=%d", calls.Load(), replays.Load(), usageTokens.Load())
			})
		}
	}
}

func nativeFixtureToolName(raw []byte, format types.RelayFormat) string {
	path := "tools.#.function.name"
	if format == types.RelayFormatClaude {
		path = "tools.#.name"
	}
	if format == types.RelayFormatGemini {
		path = "tools.0.functionDeclarations.#.name"
	}
	for _, name := range gjson.GetBytes(raw, path).Array() {
		if strings.HasSuffix(name.String(), "exec_command") {
			return name.String()
		}
	}
	return ""
}

func nativeFixtureCheckReplay(raw []byte, format types.RelayFormat, toolName string) error {
	var call, result bool
	var walk func(gjson.Result)
	walk = func(value gjson.Result) {
		if value.IsObject() {
			switch format {
			case types.RelayFormatOpenAI:
				if value.Get("id").String() == "call_native" && value.Get("function.name").String() == toolName {
					call = true
				}
				if value.Get("role").String() == "tool" && value.Get("tool_call_id").String() == "call_native" && value.Get("content").String() != "" {
					result = true
				}
			case types.RelayFormatClaude:
				if value.Get("type").String() == "tool_use" && value.Get("id").String() == "call_native" && value.Get("name").String() == toolName {
					call = true
				}
				if value.Get("type").String() == "tool_result" && value.Get("tool_use_id").String() == "call_native" && value.Get("content").Exists() {
					result = true
				}
			case types.RelayFormatGemini:
				if value.Get("functionCall.name").String() == toolName && value.Get("functionCall.args.cmd").String() == "pwd" {
					call = true
				}
				if value.Get("functionResponse.name").String() == toolName && value.Get("functionResponse.response").Exists() {
					result = true
				}
			}
		}
		if value.IsObject() || value.IsArray() {
			value.ForEach(func(_, child gjson.Result) bool { walk(child); return true })
		}
	}
	walk(gjson.ParseBytes(raw))
	if !call || !result {
		return fmt.Errorf("second upstream request lost tool call or result (call=%t result=%t): %s", call, result, raw)
	}
	return nil
}

func nativeFixturePackets(format types.RelayFormat, tool bool, name string) []any {
	const marker = "RELAYKIT_NATIVE_OK"
	switch format {
	case types.RelayFormatOpenAI:
		delta := map[string]any{"role": "assistant", "content": marker}
		finish := "stop"
		if tool {
			delete(delta, "content")
			delta["tool_calls"] = []any{map[string]any{"index": 0, "id": "call_native", "type": "function", "function": map[string]any{"name": name, "arguments": `{"cmd":"pwd"}`}}}
			finish = "tool_calls"
		}
		return []any{map[string]any{"id": "chat-native", "model": "model-test", "choices": []any{map[string]any{"index": 0, "delta": delta}}}, map[string]any{"id": "chat-native", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}, "usage": map[string]any{"prompt_tokens": 40, "completion_tokens": 7, "total_tokens": 47}}}
	case types.RelayFormatClaude:
		block := map[string]any{"type": "text", "text": ""}
		delta := map[string]any{"type": "text_delta", "text": marker}
		finish := "end_turn"
		if tool {
			block = map[string]any{"type": "tool_use", "id": "call_native", "name": name, "input": map[string]any{}}
			delta = map[string]any{"type": "input_json_delta", "partial_json": `{"cmd":"pwd"}`}
			finish = "tool_use"
		}
		return []any{map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-native", "model": "model-test", "usage": map[string]any{"input_tokens": 40}}}, map[string]any{"type": "content_block_start", "index": 0, "content_block": block}, map[string]any{"type": "content_block_delta", "index": 0, "delta": delta}, map[string]any{"type": "content_block_stop", "index": 0}, map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": finish}, "usage": map[string]any{"output_tokens": 7}}, map[string]any{"type": "message_stop"}}
	case types.RelayFormatGemini:
		part := map[string]any{"text": marker}
		if tool {
			part = map[string]any{"functionCall": map[string]any{"id": "call_native", "name": name, "args": map[string]any{"cmd": "pwd"}}}
		}
		return []any{map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{part}}, "finishReason": "STOP"}}, "usageMetadata": map[string]any{"promptTokenCount": 40, "candidatesTokenCount": 7, "totalTokenCount": 47}}}
	}
	panic("unknown fixture protocol")
}

type nativeFixtureConfig struct {
	model, key string
}

func runNativeFixtureCLI(t *testing.T, binary, gateway string, tool bool, options ...nativeFixtureConfig) string {
	t.Helper()
	settings := nativeFixtureConfig{model: "gpt-5.4", key: "sk-local-fixture"}
	if len(options) > 0 {
		settings = options[0]
	}
	isolated := t.TempDir()
	home, work := filepath.Join(isolated, "codex-home"), filepath.Join(isolated, "work")
	require.NoError(t, os.Mkdir(home, 0700))
	require.NoError(t, os.Mkdir(work, 0700))
	config := fmt.Sprintf(`model_provider = "fixture"
model = "%s"
web_search = "disabled"
[features]
plugins = false
enable_request_compression = false
[model_providers.fixture]
name = "OpenAI"
base_url = "%s/v1"
wire_api = "responses"
requires_openai_auth = true
stream_max_retries = 0
request_max_retries = 0
`, settings.model, gateway)
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600))
	auth, err := common.Marshal(map[string]string{"OPENAI_API_KEY": settings.key})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(home, "auth.json"), auth, 0600))
	prompt := "Reply with RELAYKIT_NATIVE_OK. Do not use any tools."
	if tool {
		prompt = "Execute pwd once using exec_command, then reply with RELAYKIT_NATIVE_OK."
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "exec", "--skip-git-repo-check", "--json", "--ephemeral", "--sandbox", "read-only", "-C", work, prompt)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + isolated, "CODEX_HOME=" + home, "XDG_CONFIG_HOME=" + isolated, "TERM=dumb"}
	if tmp := os.Getenv("TMPDIR"); tmp != "" {
		cmd.Env = append(cmd.Env, "TMPDIR="+tmp)
	}
	output, err := cmd.CombinedOutput()
	require.NoError(t, ctx.Err(), string(output))
	require.NoError(t, err, string(output))
	return string(output)
}

const nativeGatewayModel = "relaykit-native-gateway"
const nativeGatewayInitialQuota = 1_000_000

type nativeGatewayBalance struct {
	Round       int
	UserQuota   int
	UserUsed    int
	Requests    int
	TokenQuota  int
	TokenUsed   int
	ChannelUsed int64
	Logs        []nativeGatewayLog
}

type nativeGatewayLog struct {
	RequestID  string
	Quota      int
	Prompt     int
	Completion int
	Cache      int64
	TokenID    int
	ChannelID  int
	Stream     bool
	Market     string
}

// The actual CLI performs a tool round and replay through the registered HTTP
// route, TokenAuth, Distribute, controller.Relay and local SQLite settlement.
// Prices are fixed here: (40-10)*1 + 10*.5 + 7*2 = 49 quota per request.
func TestNativeCodexRelayKitAuthenticatedGatewayBilling(t *testing.T) {
	binary := os.Getenv("BEEFAPI_CODEX_COMPAT_BIN")
	if binary == "" {
		t.Skip("set BEEFAPI_CODEX_COMPAT_BIN to run the installed Codex CLI")
	}
	db, token, provider := nativeGatewayDatabase(t)
	var calls, replays atomic.Int32
	var toolIdentity atomic.Value
	failures := make(chan error, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fail := func(err error) { failures <- err; http.Error(w, err.Error(), http.StatusBadGateway) }
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			fail(fmt.Errorf("incorrect TokenHub upstream route %s %s", r.Method, r.URL))
			return
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-provider-key" {
			fail(fmt.Errorf("channel credential was not selected by the real distributor"))
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			fail(err)
			return
		}
		if gjson.GetBytes(raw, "model").String() != nativeGatewayModel {
			fail(fmt.Errorf("wrong upstream model"))
			return
		}
		index := calls.Add(1)
		name, _ := toolIdentity.Load().(string)
		if index == 1 {
			name = nativeFixtureToolName(raw, types.RelayFormatOpenAI)
			if name == "" {
				fail(fmt.Errorf("authenticated request lost the declared exec_command tool"))
				return
			}
			toolIdentity.Store(name)
		} else {
			if err := nativeFixtureCheckReplay(raw, types.RelayFormatOpenAI, name); err != nil {
				fail(err)
				return
			}
			replays.Add(1)
		}
		packets := nativeFixturePackets(types.RelayFormatOpenAI, index == 1, name)
		packets[len(packets)-1].(map[string]any)["usage"].(map[string]any)["prompt_tokens_details"] = map[string]any{"cached_tokens": 10}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, packet := range packets {
			encoded, err := common.Marshal(packet)
			if err != nil {
				failures <- err
				return
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", encoded)
			w.(http.Flusher).Flush()
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)
	provider.BaseURL = &upstream.URL
	require.NoError(t, provider.Insert())
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(middleware.RequestId())
	router.SetRelayRouter(engine)
	var completed atomic.Int32
	balances := make(chan nativeGatewayBalance, 2)
	var readback sync.Mutex
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "beefapi.com"
		// Serialize this one CLI's generation requests so the first ledger read
		// completes before the replay can reserve its next request's quota.
		if r.Method == http.MethodPost && r.URL.Path == "/v1/responses" && r.Header.Get("Authorization") == "Bearer sk-"+token.Key {
			readback.Lock()
			defer readback.Unlock()
			engine.ServeHTTP(w, r)
			round := int(completed.Add(1))
			balance, err := nativeGatewayReadBalance(db, token, provider, round)
			if err != nil {
				failures <- err
				return
			}
			balances <- balance
			return
		}
		engine.ServeHTTP(w, r)
	}))
	t.Cleanup(gateway.Close)
	t.Cleanup(func() {
		require.Eventually(t, func() bool {
			var user model.User
			var current model.Token
			if db.First(&user, token.UserId).Error != nil || db.First(&current, token.Id).Error != nil {
				return false
			}
			return user.Quota+user.UsedQuota == nativeGatewayInitialQuota && current.RemainQuota+current.UsedQuota == nativeGatewayInitialQuota && user.UsedQuota == current.UsedQuota
		}, time.Second, 10*time.Millisecond, "all request reservations must settle or refund before closing fixture DB")
	})
	unauthenticated, err := http.Post(gateway.URL+"/v1/responses", "application/json", strings.NewReader(`{"model":"`+nativeGatewayModel+`","input":"blocked"}`))
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, unauthenticated.StatusCode)
	require.NoError(t, unauthenticated.Body.Close())
	require.Zero(t, calls.Load(), "auth rejection cannot reach the provider")
	initial, err := nativeGatewayReadBalance(db, token, provider, 0)
	require.NoError(t, err)
	nativeGatewayAssertBalance(t, initial, token, provider)
	output := runNativeFixtureCLI(t, binary, gateway.URL, true, nativeFixtureConfig{model: nativeGatewayModel, key: "sk-" + token.Key})
	require.Eventually(t, func() bool { return len(balances) == 2 }, time.Second, time.Millisecond, output)
	for len(failures) > 0 {
		require.NoError(t, <-failures, output)
	}
	require.EqualValues(t, 2, calls.Load(), output)
	require.EqualValues(t, 1, replays.Load(), output)
	first, second := <-balances, <-balances
	nativeGatewayAssertBalance(t, first, token, provider)
	nativeGatewayAssertBalance(t, second, token, provider)
	require.NotEqual(t, first.Logs[0].RequestID, second.Logs[1].RequestID, "two requests must have separate billing/log identities")
	var command, terminal bool
	for _, line := range strings.Split(output, "\n") {
		event := gjson.Parse(line)
		if event.Get("type").String() == "item.completed" && event.Get("item.type").String() == "command_execution" && event.Get("item.status").String() == "completed" && event.Get("item.exit_code").Int() == 0 {
			command = true
		}
		if event.Get("type").String() == "turn.completed" {
			terminal = true
			require.EqualValues(t, 80, event.Get("usage.input_tokens").Int(), output)
			require.EqualValues(t, 20, event.Get("usage.cached_input_tokens").Int(), output)
			require.EqualValues(t, 14, event.Get("usage.output_tokens").Int(), output)
		}
	}
	require.True(t, command, "the installed CLI must execute the local read-only tool")
	require.True(t, terminal, output)
	require.Contains(t, output, `"text":"RELAYKIT_NATIVE_OK"`)
	if directory := os.Getenv("BEEFAPI_RELAYKIT_NATIVE_EVIDENCE_DIR"); directory != "" {
		require.NoError(t, os.MkdirAll(directory, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(directory, "gateway-tokenhub-tool_replay.jsonl"), []byte(output), 0600))
		ledger, err := common.Marshal(map[string]any{"initial": initial, "after_first_request": first, "after_tool_replay": second, "upstream_calls": calls.Load(), "replays": replays.Load()})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(directory, "gateway-tokenhub-ledger.json"), ledger, 0600))
	}
	t.Logf("real authenticated CLI tool turn: user/token quota %d -> %d -> %d; used quota 0 -> 49 -> 98; channel used=98; two consume logs, each 49 quota with 40 input/10 cached/7 output", initial.UserQuota, first.UserQuota, second.UserQuota)
}

func nativeGatewayDatabase(t *testing.T) (*gorm.DB, model.Token, model.Channel) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "native-gateway.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Log{}, &model.AnalyticsUserAttribution{}, &model.AnalyticsEvent{}, &model.UsageBillingReceipt{}, &model.QuotaData{}))
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldRedis, oldMemory, oldSQLite, oldBatch, oldExport, oldConsume := common.RedisEnabled, common.MemoryCacheEnabled, common.UsingSQLite, common.BatchUpdateEnabled, common.DataExportEnabled, common.LogConsumeEnabled
	oldCount, oldRetry := constant.CountToken, common.RetryTimes
	oldPolicy, oldPass := model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy, model_setting.GetGlobalSettings().PassThroughRequestEnabled
	oldRatios, oldCompletions, oldCache := ratio_setting.ModelRatio2JSONString(), ratio_setting.CompletionRatio2JSONString(), ratio_setting.CacheRatio2JSONString()
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled, common.MemoryCacheEnabled, common.UsingSQLite, common.BatchUpdateEnabled, common.DataExportEnabled, common.LogConsumeEnabled = false, false, true, false, false, true
	constant.CountToken, common.RetryTimes = false, 0
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{}
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"`+nativeGatewayModel+`":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"`+nativeGatewayModel+`":2}`))
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"`+nativeGatewayModel+`":0.5}`))
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.RedisEnabled, common.MemoryCacheEnabled, common.UsingSQLite, common.BatchUpdateEnabled, common.DataExportEnabled, common.LogConsumeEnabled = oldRedis, oldMemory, oldSQLite, oldBatch, oldExport, oldConsume
		constant.CountToken, common.RetryTimes = oldCount, oldRetry
		model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy, model_setting.GetGlobalSettings().PassThroughRequestEnabled = oldPolicy, oldPass
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletions))
		require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(oldCache))
		sqlDB, err := db.DB()
		if err == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	user := model.User{Id: 880001, Username: "relaykit-native-cli", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: nativeGatewayInitialQuota, Setting: `{"billing_preference":"wallet_only"}`}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{Id: 880002, UserId: user.Id, Name: "relaykit-native-cli", Key: "relaykitnativegatewaytoken0001", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: nativeGatewayInitialQuota, SiteScope: model.WalletMarketDomestic}
	require.NoError(t, db.Create(&token).Error)
	provider := model.Channel{Id: 880003, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled, Name: "relaykit-native-fixture", Key: "synthetic-provider-key", Models: nativeGatewayModel, Group: "default", AutoBan: common.GetPointer(0)}
	return db, token, provider
}

func nativeGatewayReadBalance(db *gorm.DB, token model.Token, provider model.Channel, round int) (nativeGatewayBalance, error) {
	var user model.User
	var currentToken model.Token
	var currentChannel model.Channel
	var logs []model.Log
	for _, read := range []func() error{func() error { return db.First(&user, token.UserId).Error }, func() error { return db.First(&currentToken, token.Id).Error }, func() error { return db.First(&currentChannel, provider.Id).Error }, func() error {
		return db.Where("user_id = ? AND type = ?", token.UserId, model.LogTypeConsume).Order("id").Find(&logs).Error
	}} {
		if err := read(); err != nil {
			return nativeGatewayBalance{}, err
		}
	}
	value := nativeGatewayBalance{Round: round, UserQuota: user.Quota, UserUsed: user.UsedQuota, Requests: user.RequestCount, TokenQuota: currentToken.RemainQuota, TokenUsed: currentToken.UsedQuota, ChannelUsed: currentChannel.UsedQuota}
	for _, log := range logs {
		value.Logs = append(value.Logs, nativeGatewayLog{RequestID: log.RequestId, Quota: log.Quota, Prompt: log.PromptTokens, Completion: log.CompletionTokens, Cache: gjson.Get(log.Other, "cache_tokens").Int(), TokenID: log.TokenId, ChannelID: log.ChannelId, Stream: log.IsStream, Market: log.Market})
	}
	return value, nil
}

func nativeGatewayAssertBalance(t *testing.T, value nativeGatewayBalance, token model.Token, provider model.Channel) {
	t.Helper()
	want := value.Round * 49
	require.Equal(t, nativeGatewayInitialQuota-want, value.UserQuota)
	require.Equal(t, nativeGatewayInitialQuota-want, value.TokenQuota)
	require.Equal(t, want, value.UserUsed)
	require.Equal(t, want, value.TokenUsed)
	require.EqualValues(t, want, value.ChannelUsed)
	require.Equal(t, value.Round, value.Requests)
	require.Len(t, value.Logs, value.Round)
	for _, log := range value.Logs {
		require.Equal(t, 49, log.Quota)
		require.Equal(t, 40, log.Prompt)
		require.Equal(t, 7, log.Completion)
		require.EqualValues(t, 10, log.Cache)
		require.Equal(t, token.Id, log.TokenID)
		require.Equal(t, provider.Id, log.ChannelID)
		require.True(t, log.Stream)
		require.Equal(t, model.WalletMarketDomestic, log.Market)
		require.NotEmpty(t, log.RequestID)
	}
}
