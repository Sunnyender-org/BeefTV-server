package relay_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// These tests exercise the production HTTP routes, authentication, channel
// selection, request adaptor, response handler and billing. Only the provider
// and SQLite database are isolated fixtures; no production data or paid API is used.
// The supplied provider usage is 40 input (10 cached), 7 output. At the frozen
// test prices, (40-10)*1 + 10*.5 + 7*2 = 49 quota in every client protocol.
const relayKitInitialQuota = 1_000_000
const relayKitAcceptanceModel = "relaykit-acceptance-model"

type relayKitGateway struct {
	db      *gorm.DB
	engine  *gin.Engine
	token   model.Token
	channel model.Channel
	calls   atomic.Int32
	wire    chan relayKitWire
}

type relayKitWire struct {
	path          string
	body          []byte
	authorization string
}

func relayKitFixtures(t *testing.T, name string) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("kitbridge", "testdata", name))
	require.NoError(t, err)
	var fixtures map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(raw, &fixtures))
	return fixtures
}

func relayKitNewGateway(t *testing.T, upstreamFormat string, stream bool, status int, raw []byte) *relayKitGateway {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "gateway.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Log{}, &model.AnalyticsUserAttribution{}, &model.UsageBillingReceipt{}, &model.QuotaData{}))
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldRedis, oldMemory, oldSQLite, oldBatch, oldExport := common.RedisEnabled, common.MemoryCacheEnabled, common.UsingSQLite, common.BatchUpdateEnabled, common.DataExportEnabled
	oldCount, oldRetry := constant.CountToken, common.RetryTimes
	oldPolicy := model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy
	oldPass := model_setting.GetGlobalSettings().PassThroughRequestEnabled
	oldRatios, oldCompletions, oldCache := ratio_setting.ModelRatio2JSONString(), ratio_setting.CompletionRatio2JSONString(), ratio_setting.CacheRatio2JSONString()
	oldCreation := ratio_setting.CreateCacheRatio2JSONString()
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled, common.MemoryCacheEnabled, common.UsingSQLite, common.BatchUpdateEnabled, common.DataExportEnabled = false, false, true, false, false
	constant.CountToken, common.RetryTimes = false, 0
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{}
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"`+relayKitAcceptanceModel+`":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"`+relayKitAcceptanceModel+`":2}`))
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"`+relayKitAcceptanceModel+`":0.5}`))
	require.NoError(t, ratio_setting.UpdateCreateCacheRatioByJSONString(`{"`+relayKitAcceptanceModel+`":1.25}`))
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.RedisEnabled, common.MemoryCacheEnabled, common.UsingSQLite, common.BatchUpdateEnabled, common.DataExportEnabled = oldRedis, oldMemory, oldSQLite, oldBatch, oldExport
		constant.CountToken, common.RetryTimes = oldCount, oldRetry
		model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy = oldPolicy
		model_setting.GetGlobalSettings().PassThroughRequestEnabled = oldPass
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletions))
		require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(oldCache))
		require.NoError(t, ratio_setting.UpdateCreateCacheRatioByJSONString(oldCreation))
		sqlDB, e := db.DB()
		if e == nil {
			require.NoError(t, sqlDB.Close())
		}
	})
	f := &relayKitGateway{db: db, wire: make(chan relayKitWire, 8)}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		body, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			http.Error(w, readErr.Error(), 500)
			return
		}
		f.wire <- relayKitWire{r.URL.Path, body, r.Header.Get("Authorization")}
		// A fixture must not supply SSE just because the test expects it. The
		// upstream transport mode must match the request actually sent by the host.
		requestStream := gjson.GetBytes(body, "stream").Bool()
		if upstreamFormat == "gemini" {
			requestStream = strings.HasSuffix(r.URL.Path, ":streamGenerateContent")
		}
		if status == http.StatusOK && requestStream != stream {
			t.Errorf("upstream stream mode: got %t, want %t (path %s)", requestStream, stream, r.URL.Path)
			http.Error(w, "fixture upstream stream mode mismatch", http.StatusBadRequest)
			return
		}
		w.Header().Set(common.RequestIdKey, "fixture-upstream-request-id")
		w.Header().Set("X-New-Api-Version", "fixture-upstream-version")
		w.Header().Set("X-New-Api-Commit", "fixture-upstream-commit")
		w.Header().Set("X-New-Api-Build-Source", "fixture-upstream-build")
		if stream && status == http.StatusOK {
			w.Header().Set("Content-Type", "text/event-stream")
			var packets []json.RawMessage
			if err := common.Unmarshal(raw, &packets); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			for _, packet := range packets {
				packet, err = common.Marshal(packet)
				if err != nil {
					http.Error(w, err.Error(), 500)
					return
				}
				if event := gjson.GetBytes(packet, "type").String(); event != "" {
					fmt.Fprintf(w, "event: %s\n", event)
				}
				fmt.Fprintf(w, "data: %s\n\n", packet)
				w.(http.Flusher).Flush()
			}
			if upstreamFormat == "openai" {
				fmt.Fprint(w, "data: [DONE]\n\n")
			}
		} else {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(raw)
		}
	}))
	if upstreamFormat == "codex_responses" {
		// Codex uses an HTTP/2 transport. Permit only this in-process test's
		// self-signed certificate, and clear its transport cache on both edges.
		oldTLSInsecure := common.TLSInsecureSkipVerify
		common.TLSInsecureSkipVerify = true
		t.Cleanup(func() {
			common.TLSInsecureSkipVerify = oldTLSInsecure
		})
		upstream.EnableHTTP2 = true
		upstream.StartTLS()
	} else {
		upstream.Start()
	}
	t.Cleanup(upstream.Close)
	user := model.User{Id: 870001, Username: "relaykit-acceptance", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: relayKitInitialQuota, Setting: `{"billing_preference":"wallet_only"}`}
	require.NoError(t, db.Create(&user).Error)
	f.token = model.Token{Id: 870002, UserId: user.Id, Name: "relaykit-acceptance", Key: "relaykitacceptancetoken", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: relayKitInitialQuota, SiteScope: model.WalletMarketDomestic}
	require.NoError(t, db.Create(&f.token).Error)
	channelType := constant.ChannelTypeOpenAI
	if upstreamFormat == "claude" {
		channelType = constant.ChannelTypeAnthropic
	}
	if upstreamFormat == "gemini" {
		channelType = constant.ChannelTypeGemini
	}
	if upstreamFormat == "codex_responses" {
		channelType = constant.ChannelTypeCodex
	}
	f.channel = model.Channel{Id: 870003, Type: channelType, Status: common.ChannelStatusEnabled, Name: "relaykit-fixture", Key: "synthetic-provider-key", BaseURL: &upstream.URL, Models: relayKitAcceptanceModel, Group: "default", AutoBan: common.GetPointer(0)}
	if upstreamFormat == "codex_responses" {
		// This synthetic OAuth record points exclusively to the local server.
		// Explicit legacy mode exercises the host's forced SSE buffering path.
		f.channel.Key = `{"access_token":"synthetic-provider-key","account_id":"relaykit-fixture-codex"}`
		f.channel.Setting = common.GetPointer(`{"codex_execution_engine":"legacy"}`)
	}
	require.NoError(t, f.channel.Insert())
	if upstreamFormat == "openai_responses" {
		model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{Enabled: true, ChannelIDs: []int{f.channel.Id}, ModelPatterns: []string{"^" + relayKitAcceptanceModel + "$"}}
	}
	service.InitHttpClient()
	f.engine = gin.New()
	f.engine.Use(middleware.RequestId(), middleware.PoweredBy())
	router.SetRelayRouter(f.engine)
	// Refunds run in the host pool. Do not restore global DB pointers while a
	// failed request still owns a reservation, even when a payload assertion fails.
	t.Cleanup(func() {
		require.Eventually(t, func() bool {
			var user model.User
			var token model.Token
			if db.First(&user, f.token.UserId).Error != nil || db.First(&token, f.token.Id).Error != nil {
				return false
			}
			return user.Quota+user.UsedQuota == relayKitInitialQuota && token.RemainQuota+token.UsedQuota == relayKitInitialQuota && user.UsedQuota == token.UsedQuota
		}, time.Second, 10*time.Millisecond, "host billing/refund work must finish before fixture DB cleanup")
	})
	return f
}

func (f *relayKitGateway) request(t *testing.T, client string, stream bool, body []byte, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	path := "/v1/chat/completions"
	switch client {
	case "openai_responses":
		path = "/v1/responses"
	case "claude":
		path = "/v1/messages"
	case "gemini":
		path = "/v1beta/models/" + relayKitAcceptanceModel + ":generateContent"
		if stream {
			path = "/v1beta/models/" + relayKitAcceptanceModel + ":streamGenerateContent?alt=sse"
		}
	}
	var err error
	if client != "gemini" {
		body, err = sjson.SetBytes(body, "model", relayKitAcceptanceModel)
		require.NoError(t, err)
		body, err = sjson.SetBytes(body, "stream", stream)
		require.NoError(t, err)
	}
	if client == "openai" && stream {
		body, err = sjson.SetBytes(body, "stream_options.include_usage", true)
		require.NoError(t, err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Host = "beefapi.com"
	req.Header.Set("Content-Type", "application/json")
	switch client {
	case "claude":
		req.Header.Set("x-api-key", "sk-"+f.token.Key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		req.Header.Set("x-goog-api-key", "sk-"+f.token.Key)
	default:
		req.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
	}
	for _, change := range mutate {
		change(req)
	}
	r := httptest.NewRecorder()
	f.engine.ServeHTTP(r, req)
	return r
}

func relayKitClientFrames(t *testing.T, r *httptest.ResponseRecorder, stream bool) []gjson.Result {
	t.Helper()
	if !stream {
		require.True(t, gjson.ValidBytes(r.Body.Bytes()), r.Body.String())
		return []gjson.Result{gjson.ParseBytes(r.Body.Bytes())}
	}
	require.Contains(t, r.Header().Get("Content-Type"), "text/event-stream")
	var frames []gjson.Result
	for _, line := range strings.Split(r.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			continue
		}
		require.True(t, gjson.Valid(data), data)
		frames = append(frames, gjson.Parse(data))
	}
	require.NotEmpty(t, frames, r.Body.String())
	return frames
}

func relayKitAssertPayload(t *testing.T, r *httptest.ResponseRecorder, client string, stream bool, inputTotalExpected ...int) {
	t.Helper()
	frames := relayKitClientFrames(t, r, stream)
	var text, arguments strings.Builder
	terminal, namedTool, cacheSeen, outputSeen := false, false, false, false
	inputSeen, totalSeen, terminalCount := int64(0), int64(0), 0
	for _, frame := range frames {
		switch client {
		case "openai":
			for _, choice := range frame.Get("choices").Array() {
				msg := choice.Get("message")
				if stream {
					msg = choice.Get("delta")
				}
				text.WriteString(msg.Get("content").String())
				for _, tool := range msg.Get("tool_calls").Array() {
					if tool.Get("function.name").String() == "lookup" {
						namedTool = true
					}
					arguments.WriteString(tool.Get("function.arguments").String())
				}
				if choice.Get("finish_reason").String() != "" {
					terminal = true
				}
			}
			cacheSeen = cacheSeen || frame.Get("usage.prompt_tokens_details.cached_tokens").Int() == 10
			outputSeen = outputSeen || frame.Get("usage.completion_tokens").Int() == 7
			inputSeen = max(inputSeen, frame.Get("usage.prompt_tokens").Int())
			totalSeen = max(totalSeen, frame.Get("usage.total_tokens").Int())
		case "openai_responses":
			if stream {
				if frame.Get("type").String() == "response.output_text.delta" {
					text.WriteString(frame.Get("delta").String())
				}
				if frame.Get("type").String() == "response.function_call_arguments.delta" {
					arguments.WriteString(frame.Get("delta").String())
				}
				if frame.Get("item.name").String() == "lookup" {
					namedTool = true
				}
				if frame.Get("type").String() == "response.completed" {
					terminal = true
					terminalCount++
				}
			}
			response := frame
			if stream {
				response = frame.Get("response")
			}
			if !stream {
				terminal = response.Get("status").String() == "completed"
				for _, item := range response.Get("output").Array() {
					if item.Get("name").String() == "lookup" {
						namedTool = true
						arguments.WriteString(item.Get("arguments").String())
					}
					for _, part := range item.Get("content").Array() {
						text.WriteString(part.Get("text").String())
					}
				}
			}
			cacheSeen = cacheSeen || response.Get("usage.input_tokens_details.cached_tokens").Int() == 10
			outputSeen = outputSeen || response.Get("usage.output_tokens").Int() == 7
			inputSeen = max(inputSeen, response.Get("usage.input_tokens").Int())
			totalSeen = max(totalSeen, response.Get("usage.total_tokens").Int())
		case "claude":
			if stream {
				switch frame.Get("type").String() {
				case "content_block_delta":
					text.WriteString(frame.Get("delta.text").String())
					arguments.WriteString(frame.Get("delta.partial_json").String())
				case "content_block_start":
					if frame.Get("content_block.name").String() == "lookup" {
						namedTool = true
					}
				case "message_stop":
					terminal = true
				}
			}
			if !stream {
				terminal = frame.Get("stop_reason").String() != ""
				for _, part := range frame.Get("content").Array() {
					text.WriteString(part.Get("text").String())
					if part.Get("name").String() == "lookup" {
						namedTool = true
						arguments.WriteString(part.Get("input").Raw)
					}
				}
			}
			cacheSeen = cacheSeen || frame.Get("usage.cache_read_input_tokens").Int() == 10 || frame.Get("message.usage.cache_read_input_tokens").Int() == 10
			outputSeen = outputSeen || frame.Get("usage.output_tokens").Int() == 7
			for _, usage := range []gjson.Result{frame.Get("usage"), frame.Get("message.usage")} {
				inputSeen = max(inputSeen, usage.Get("input_tokens").Int()+usage.Get("cache_read_input_tokens").Int()+usage.Get("cache_creation_input_tokens").Int())
			}
		case "gemini":
			for _, candidate := range frame.Get("candidates").Array() {
				if candidate.Get("finishReason").String() != "" {
					terminal = true
				}
				for _, part := range candidate.Get("content.parts").Array() {
					text.WriteString(part.Get("text").String())
					if part.Get("functionCall.name").String() == "lookup" {
						namedTool = true
						arguments.WriteString(part.Get("functionCall.args").Raw)
					}
				}
			}
			cacheSeen = cacheSeen || frame.Get("usageMetadata.cachedContentTokenCount").Int() == 10
			outputSeen = outputSeen || frame.Get("usageMetadata.candidatesTokenCount").Int() == 7
			inputSeen = max(inputSeen, frame.Get("usageMetadata.promptTokenCount").Int())
			totalSeen = max(totalSeen, frame.Get("usageMetadata.totalTokenCount").Int())
		}
	}
	require.Contains(t, text.String(), "ANSWER_MARKER", "answer text lost in client protocol: %s", r.Body.String())
	require.True(t, namedTool, "tool name lost: %s", r.Body.String())
	require.Contains(t, arguments.String(), "ARG_MARKER", "tool argument lost: %s", r.Body.String())
	require.True(t, terminal, "client never received successful terminal: %s", r.Body.String())
	require.True(t, cacheSeen, "cache usage lost: %s", r.Body.String())
	require.True(t, outputSeen, "output usage lost: %s", r.Body.String())
	wantInput := 40
	if len(inputTotalExpected) > 0 {
		wantInput = inputTotalExpected[0]
	}
	require.EqualValues(t, wantInput, inputSeen, "full input usage lost: %s", r.Body.String())
	if client != "claude" {
		require.EqualValues(t, wantInput+7, totalSeen, "full total usage lost: %s", r.Body.String())
	}
	if stream && client == "openai_responses" {
		require.Equal(t, 1, terminalCount, "a successful stream has exactly one response.completed")
	}
}

func (f *relayKitGateway) assertBilling(t *testing.T, want int, stream bool, inputTotalExpected ...int) {
	t.Helper()
	var user model.User
	var token model.Token
	var channel model.Channel
	require.Eventually(t, func() bool {
		_ = f.db.First(&user, f.token.UserId).Error
		_ = f.db.First(&token, f.token.Id).Error
		return user.Quota == relayKitInitialQuota-want && token.RemainQuota == relayKitInitialQuota-want
	}, time.Second, 10*time.Millisecond, "wallet/token should settle to %d quota spent; user=%+v token=%+v", want, user, token)
	require.NoError(t, f.db.First(&channel, f.channel.Id).Error)
	require.Equal(t, want, user.UsedQuota)
	require.Equal(t, want, token.UsedQuota)
	require.EqualValues(t, want, channel.UsedQuota)
	var logs []model.Log
	require.NoError(t, f.db.Where("user_id = ? AND type = ?", f.token.UserId, model.LogTypeConsume).Find(&logs).Error)
	if want == 0 {
		require.Empty(t, logs)
		return
	}
	require.Len(t, logs, 1, "one request must settle/log exactly once")
	log := logs[0]
	require.Equal(t, want, log.Quota)
	require.Equal(t, 7, log.CompletionTokens)
	require.Equal(t, stream, log.IsStream)
	require.Equal(t, f.token.Id, log.TokenId)
	require.Equal(t, f.channel.Id, log.ChannelId)
	require.NotEmpty(t, log.RequestId)
	require.EqualValues(t, 10, gjson.Get(log.Other, "cache_tokens").Int(), log.Other)
	inputTotal := int(gjson.Get(log.Other, "input_tokens_total").Int())
	if inputTotal == 0 {
		inputTotal = log.PromptTokens
	}
	wantInput := 40
	if len(inputTotalExpected) > 0 {
		wantInput = inputTotalExpected[0]
	}
	require.Equal(t, wantInput, inputTotal, log.Other)
}

func TestRelayKitGatewayResponseHeadersMatchHostReceipt(t *testing.T) {
	requests, responses, streams := relayKitFixtures(t, "requests.json"), relayKitFixtures(t, "responses.json"), relayKitFixtures(t, "streams.json")
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream_%t", stream), func(t *testing.T) {
			raw := responses["openai"]
			if stream {
				raw = streams["openai"]
			}
			f := relayKitNewGateway(t, "openai", stream, http.StatusOK, raw)
			r := f.request(t, "openai", stream, requests["openai"])
			require.Equal(t, http.StatusOK, r.Code, r.Body.String())
			f.assertBilling(t, 49, stream)
			var log model.Log
			require.NoError(t, f.db.Where("user_id = ? AND type = ?", f.token.UserId, model.LogTypeConsume).First(&log).Error)
			require.Equal(t, log.RequestId, r.Header().Get(common.RequestIdKey), "response ID must find the host consume log")
			require.NotEqual(t, "fixture-upstream-request-id", log.RequestId)
			require.Equal(t, common.Version, r.Header().Get("X-New-Api-Version"))
			require.Equal(t, common.BuildCommit, r.Header().Get("X-New-Api-Commit"))
			require.Equal(t, common.BuildSource, r.Header().Get("X-New-Api-Build-Source"))
		})
	}
}

func TestRelayKitGatewayGeminiPassthroughRespectsUpstreamProtocol(t *testing.T) {
	responses, streams := relayKitFixtures(t, "responses.json"), relayKitFixtures(t, "streams.json")
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"USER_MARKER"}]}],"generationConfig":{"maxOutputTokens":173,"thinkingConfig":{"thinkingBudget":0}},"native_extra":"PRESERVE_MARKER"}`)
	for _, upstream := range []string{"claude", "openai", "gemini"} {
		for _, global := range []bool{false, true} {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/global_%t/stream_%t", upstream, global, stream), func(t *testing.T) {
					raw := responses[upstream]
					if stream {
						raw = streams[upstream]
					}
					f := relayKitNewGateway(t, upstream, stream, http.StatusOK, raw)
					if global {
						model_setting.GetGlobalSettings().PassThroughRequestEnabled = true
					} else {
						require.NoError(t, f.db.Model(&model.Channel{}).Where("id = ?", f.channel.Id).Update("setting", `{"pass_through_body_enabled":true}`).Error)
					}
					r := f.request(t, "gemini", stream, body)
					require.EqualValues(t, 1, f.calls.Load())
					wire := <-f.wire
					if upstream == "claude" {
						require.Equal(t, "/v1/messages", wire.path)
						require.Equal(t, relayKitAcceptanceModel, gjson.GetBytes(wire.body, "model").String())
						require.Equal(t, "USER_MARKER", gjson.GetBytes(wire.body, "messages.0.content").String())
						require.EqualValues(t, 173, gjson.GetBytes(wire.body, "max_tokens").Int())
						require.Equal(t, "disabled", gjson.GetBytes(wire.body, "thinking.type").String())
						require.False(t, gjson.GetBytes(wire.body, "contents").Exists())
					} else if upstream == "openai" {
						require.Equal(t, "/v1/chat/completions", wire.path)
						require.Equal(t, relayKitAcceptanceModel, gjson.GetBytes(wire.body, "model").String())
						require.Contains(t, gjson.GetBytes(wire.body, "messages.0.content").Raw, "USER_MARKER")
						require.EqualValues(t, 173, gjson.GetBytes(wire.body, "max_tokens").Int())
						require.Equal(t, "none", gjson.GetBytes(wire.body, "reasoning_effort").String())
						require.False(t, gjson.GetBytes(wire.body, "contents").Exists())
					} else {
						require.Equal(t, string(body), string(wire.body), "native passthrough must preserve the original bytes and vendor extensions")
					}
					require.Equal(t, http.StatusOK, r.Code, r.Body.String())
					f.assertBilling(t, 49, stream)
				})
			}
		}
	}
}

func TestRelayKitGatewayClaudeCacheWriteBilling(t *testing.T) {
	requests, responses, streams := relayKitFixtures(t, "requests.json"), relayKitFixtures(t, "responses.json"), relayKitFixtures(t, "streams.json")
	for _, client := range []string{"openai", "openai_responses", "claude", "gemini"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream_%t", client, stream), func(t *testing.T) {
				raw := []byte(responses["claude"])
				path := "usage"
				if stream {
					raw = streams["claude"]
					path = "0.message.usage"
				}
				var err error
				for key, value := range map[string]int{"cache_creation_input_tokens": 20, "cache_creation.ephemeral_5m_input_tokens": 8, "cache_creation.ephemeral_1h_input_tokens": 12} {
					raw, err = sjson.SetBytes(raw, path+"."+key, value)
					require.NoError(t, err)
				}
				f := relayKitNewGateway(t, "claude", stream, http.StatusOK, raw)
				r := f.request(t, client, stream, requests[client])
				require.Equal(t, http.StatusOK, r.Code, r.Body.String())
				// 30 ordinary + 10 cached *.5 + 8 five-minute writes *1.25
				// + 12 one-hour writes *2 + 7 output *2 = 83 quota.
				f.assertBilling(t, 83, stream, 60)
				relayKitAssertPayload(t, r, client, stream, 60)
				var log model.Log
				require.NoError(t, f.db.Where("user_id = ? AND type = ?", f.token.UserId, model.LogTypeConsume).First(&log).Error)
				require.EqualValues(t, 8, gjson.Get(log.Other, "cache_creation_tokens_5m").Int(), log.Other)
				require.EqualValues(t, 12, gjson.Get(log.Other, "cache_creation_tokens_1h").Int(), log.Other)
				require.EqualValues(t, 20, gjson.Get(log.Other, "cache_write_tokens").Int(), log.Other)
			})
		}
	}
}

func TestRelayKitGatewayProtocolAndBillingMatrix(t *testing.T) {
	requests, responses, streams := relayKitFixtures(t, "requests.json"), relayKitFixtures(t, "responses.json"), relayKitFixtures(t, "streams.json")
	for _, upstream := range []string{"openai", "claude", "gemini", "openai_responses"} {
		for _, client := range []string{"openai", "openai_responses", "claude", "gemini"} {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s_to_%s/stream_%t", client, upstream, stream), func(t *testing.T) {
					wireFormat := upstream
					// OpenAI's native Responses ingress remains Responses on the
					// same channel; the opt-in policy only upgrades other clients.
					if client == "openai_responses" && upstream == "openai" {
						wireFormat = "openai_responses"
					}
					raw := responses[wireFormat]
					if stream {
						raw = streams[wireFormat]
					}
					f := relayKitNewGateway(t, upstream, stream, http.StatusOK, raw)
					r := f.request(t, client, stream, requests[client])
					require.Equal(t, http.StatusOK, r.Code, r.Body.String())
					require.EqualValues(t, 1, f.calls.Load(), "retry/duplicate upstream call")
					wire := <-f.wire
					for _, marker := range []string{"SYS_MARKER", "USER_MARKER", "RESULT_MARKER", "NEXT_MARKER", "ARG_MARKER", "lookup"} {
						require.Contains(t, string(wire.body), marker, "request conversion lost %s: %s", marker, wire.body)
					}
					switch wireFormat {
					case "openai":
						require.Equal(t, "/v1/chat/completions", wire.path)
					case "openai_responses":
						require.Equal(t, "/v1/responses", wire.path)
					case "claude":
						require.Equal(t, "/v1/messages", wire.path)
					case "gemini":
						require.Contains(t, wire.path, ":"+map[bool]string{false: "generateContent", true: "streamGenerateContent"}[stream])
					}
					f.assertBilling(t, 49, stream)
					relayKitAssertPayload(t, r, client, stream)
				})
			}
		}
	}
}

func TestRelayKitGatewayTruncatedStreamDoesNotCompleteOrCharge(t *testing.T) {
	requests, streams := relayKitFixtures(t, "requests.json"), relayKitFixtures(t, "streams.json")
	for _, upstream := range []string{"claude", "gemini", "openai_responses"} {
		t.Run(upstream, func(t *testing.T) {
			var packets []json.RawMessage
			require.NoError(t, common.Unmarshal(streams[upstream], &packets))
			switch upstream {
			case "openai":
				packets = packets[:2]
			case "claude":
				packets = packets[:3]
			case "openai_responses":
				packets = packets[:3]
			case "gemini":
				var err error
				packets[0], err = sjson.DeleteBytes(packets[0], "candidates.0.finishReason")
				require.NoError(t, err)
				packets[0], err = sjson.DeleteBytes(packets[0], "usageMetadata")
				require.NoError(t, err)
			}
			raw, err := common.Marshal(packets)
			require.NoError(t, err)
			f := relayKitNewGateway(t, upstream, true, http.StatusOK, raw)
			r := f.request(t, "openai_responses", true, requests["openai_responses"])
			require.EqualValues(t, 1, f.calls.Load())
			f.assertBilling(t, 0, true)
			require.NotContains(t, r.Body.String(), `"type":"response.completed"`, "EOF cannot manufacture success")
			require.NotContains(t, r.Body.String(), `"status":"completed"`)
			require.True(t, strings.Contains(r.Body.String(), "response.failed") || strings.Contains(r.Body.String(), `"error"`), "truncated stream must visibly fail: %s", r.Body.String())
		})
	}
}

func TestRelayKitGatewayRejectedRequestRefundsReservation(t *testing.T) {
	requests := relayKitFixtures(t, "requests.json")
	for _, upstream := range []string{"openai", "claude", "gemini"} {
		for _, client := range []string{"openai", "openai_responses", "claude", "gemini"} {
			t.Run(client+"_to_"+upstream, func(t *testing.T) {
				f := relayKitNewGateway(t, upstream, false, http.StatusBadRequest, []byte(`{"error":{"type":"invalid_request_error","message":"fixture upstream reject","code":400}}`))
				r := f.request(t, client, false, requests[client])
				require.Equal(t, http.StatusBadRequest, r.Code, r.Body.String())
				require.Contains(t, r.Body.String(), "fixture upstream reject")
				require.EqualValues(t, 1, f.calls.Load())
				f.assertBilling(t, 0, false)
			})
		}
	}
}

func TestRelayKitGatewayInlineImageWirePreservesContent(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jF1kAAAAASUVORK5CYII="
	requests, responses := relayKitFixtures(t, "requests.json"), relayKitFixtures(t, "responses.json")
	for _, upstream := range []string{"claude", "gemini"} {
		for _, client := range []string{"openai", "openai_responses", "claude", "gemini"} {
			t.Run(client+"_to_"+upstream, func(t *testing.T) {
				body := []byte(requests[client])
				var err error
				switch client {
				case "openai":
					body, err = sjson.SetRawBytes(body, "messages.1.content", []byte(`[{"type":"text","text":"USER_MARKER"},{"type":"image_url","image_url":{"url":"data:image/png;base64,`+png+`"}}]`))
				case "openai_responses":
					body, err = sjson.SetRawBytes(body, "input.0.content", []byte(`[{"type":"input_text","text":"USER_MARKER"},{"type":"input_image","image_url":"data:image/png;base64,`+png+`"}]`))
				case "claude":
					body, err = sjson.SetRawBytes(body, "messages.0.content", []byte(`[{"type":"text","text":"USER_MARKER"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"`+png+`"}}]`))
				case "gemini":
					body, err = sjson.SetRawBytes(body, "contents.0.parts", []byte(`[{"text":"USER_MARKER"},{"inlineData":{"mimeType":"image/png","data":"`+png+`"}}]`))
				}
				require.NoError(t, err)
				f := relayKitNewGateway(t, upstream, false, http.StatusOK, responses[upstream])
				r := f.request(t, client, false, body)
				require.Equal(t, http.StatusOK, r.Code, r.Body.String())
				require.EqualValues(t, 1, f.calls.Load())
				wire := <-f.wire
				require.Contains(t, string(wire.body), png, "inline image bytes must survive the actual HTTP request adaptor")
				if upstream == "claude" {
					require.Equal(t, png, gjson.GetBytes(wire.body, "messages.0.content.1.source.data").String())
					require.Equal(t, "image/png", gjson.GetBytes(wire.body, "messages.0.content.1.source.media_type").String())
				} else {
					require.Equal(t, png, gjson.GetBytes(wire.body, "contents.0.parts.1.inlineData.data").String())
					require.Equal(t, "image/png", gjson.GetBytes(wire.body, "contents.0.parts.1.inlineData.mimeType").String())
				}
				f.assertBilling(t, 49, false)
				relayKitAssertPayload(t, r, client, false)
			})
		}
	}
}

func TestRelayKitGatewayAuthFailureNeverReachesProviderOrBilling(t *testing.T) {
	requests, responses := relayKitFixtures(t, "requests.json"), relayKitFixtures(t, "responses.json")
	for _, client := range []string{"openai", "openai_responses", "claude", "gemini"} {
		for _, failure := range []string{"missing_key", "wrong_wallet_market"} {
			t.Run(client+"/"+failure, func(t *testing.T) {
				f := relayKitNewGateway(t, "openai", false, http.StatusOK, responses["openai"])
				status := http.StatusUnauthorized
				mutate := func(req *http.Request) {
					req.Header.Del("Authorization")
					req.Header.Del("x-api-key")
					req.Header.Del("x-goog-api-key")
				}
				if failure == "wrong_wallet_market" {
					status = http.StatusForbidden
					mutate = func(req *http.Request) { req.Host = "global.beefapi.com" }
				}
				r := f.request(t, client, false, requests[client], mutate)
				require.Equal(t, status, r.Code, r.Body.String())
				require.Zero(t, f.calls.Load())
				require.Empty(t, f.wire)
				f.assertBilling(t, 0, false)
			})
		}
	}
}

func TestRelayKitGatewayAllChannelsResponsesPolicyPreservesNativeProtocols(t *testing.T) {
	requests, responses, streams := relayKitFixtures(t, "requests.json"), relayKitFixtures(t, "responses.json"), relayKitFixtures(t, "streams.json")
	for _, upstream := range []string{"claude", "gemini"} {
		for _, client := range []string{"openai", "claude", "gemini"} {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s_to_%s/stream_%t", client, upstream, stream), func(t *testing.T) {
					body := []byte(requests[client])
					if client == "gemini" {
						var err error
						body, err = sjson.SetRawBytes(body, "generationConfig", []byte(`{"maxOutputTokens":173,"temperature":0,"seed":731,"stopSequences":["NATIVE_STOP_MARKER"],"responseLogprobs":false,"logprobs":0}`))
						require.NoError(t, err)
						body, err = sjson.SetRawBytes(body, "safetySettings", []byte(`[{"category":"HARM_CATEGORY_HATE_SPEECH","threshold":"BLOCK_MEDIUM_AND_ABOVE"}]`))
						require.NoError(t, err)
					}
					raw := responses[upstream]
					if stream {
						raw = streams[upstream]
					}
					f := relayKitNewGateway(t, upstream, stream, http.StatusOK, raw)
					// This policy has no AllModels field; an explicit catch-all
					// regex is required to enable every model, including this one.
					model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{Enabled: true, AllChannels: true, ModelPatterns: []string{".*"}}
					require.True(t, service.ShouldChatCompletionsUseResponsesGlobal(f.channel.Id, f.channel.Type, relayKitAcceptanceModel), "the test must actually activate the global policy")
					r := f.request(t, client, stream, body)
					require.EqualValues(t, 1, f.calls.Load(), r.Body.String())
					wire := <-f.wire
					for _, marker := range []string{"SYS_MARKER", "USER_MARKER", "RESULT_MARKER", "NEXT_MARKER", "ARG_MARKER", "lookup"} {
						require.Contains(t, string(wire.body), marker, "global policy lost %s: %s", marker, wire.body)
					}
					if upstream == "claude" {
						require.Equal(t, "/v1/messages", wire.path)
					} else {
						require.Contains(t, wire.path, ":"+map[bool]string{false: "generateContent", true: "streamGenerateContent"}[stream])
					}
					require.Equal(t, http.StatusOK, r.Code, r.Body.String())
					f.assertBilling(t, 49, stream)
					relayKitAssertPayload(t, r, client, stream)
					if client == "gemini" && upstream == "gemini" {
						require.EqualValues(t, 173, gjson.GetBytes(wire.body, "generationConfig.maxOutputTokens").Int())
						require.EqualValues(t, 731, gjson.GetBytes(wire.body, "generationConfig.seed").Int(), "native seed must not be lost in a redundant protocol round trip")
						require.Equal(t, "NATIVE_STOP_MARKER", gjson.GetBytes(wire.body, "generationConfig.stopSequences.0").String())
						for _, key := range []string{"temperature", "responseLogprobs", "logprobs"} {
							value := gjson.GetBytes(wire.body, "generationConfig."+key)
							require.True(t, value.Exists(), "native explicit zero/false field lost: %s", key)
							require.EqualValues(t, 0, value.Int(), key)
						}
						require.Equal(t, "HARM_CATEGORY_HATE_SPEECH", gjson.GetBytes(wire.body, "safetySettings.0.category").String())
						require.Equal(t, "BLOCK_MEDIUM_AND_ABOVE", gjson.GetBytes(wire.body, "safetySettings.0.threshold").String())
					}
				})
			}
		}
	}
}

func TestRelayKitGatewayClaudeNativeOptionsSurviveResponsesPolicy(t *testing.T) {
	requests, responses := relayKitFixtures(t, "requests.json"), relayKitFixtures(t, "responses.json")
	body := []byte(requests["claude"])
	var err error
	body, err = sjson.SetBytes(body, "max_tokens", 2048)
	require.NoError(t, err)
	body, err = sjson.SetRawBytes(body, "thinking", []byte(`{"type":"enabled","budget_tokens":1024}`))
	require.NoError(t, err)
	body, err = sjson.SetRawBytes(body, "system", []byte(`[{"type":"text","text":"SYS_MARKER","cache_control":{"type":"ephemeral","ttl":"1h"}}]`))
	require.NoError(t, err)
	body, err = sjson.SetRawBytes(body, "messages.0.content", []byte(`[{"type":"text","text":"USER_MARKER","cache_control":{"type":"ephemeral","ttl":"5m"}}]`))
	require.NoError(t, err)
	wantFields := map[string]string{
		"max_tokens":                              "2048",
		"thinking.type":                           "enabled",
		"thinking.budget_tokens":                  "1024",
		"thinking.display":                        "",
		"system.0.type":                           "text",
		"system.0.text":                           "SYS_MARKER",
		"system.0.cache_control.type":             "ephemeral",
		"system.0.cache_control.ttl":              "1h",
		"messages.0.content.0.type":               "text",
		"messages.0.content.0.text":               "USER_MARKER",
		"messages.0.content.0.cache_control.type": "ephemeral",
		"messages.0.content.0.cache_control.ttl":  "5m",
	}
	baseline := make(map[string]string)
	baselineDisplayExists := false
	for _, policyEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("policy_%t", policyEnabled), func(t *testing.T) {
			f := relayKitNewGateway(t, "claude", false, http.StatusOK, responses["claude"])
			if policyEnabled {
				model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{Enabled: true, AllChannels: true, ModelPatterns: []string{".*"}}
			}
			require.Equal(t, policyEnabled, service.ShouldChatCompletionsUseResponsesGlobal(f.channel.Id, f.channel.Type, relayKitAcceptanceModel))
			r := f.request(t, "claude", false, body)
			require.EqualValues(t, 1, f.calls.Load(), r.Body.String())
			wire := <-f.wire
			require.Equal(t, "/v1/messages", wire.path)
			require.Equal(t, http.StatusOK, r.Code, r.Body.String())
			f.assertBilling(t, 49, false)
			relayKitAssertPayload(t, r, "claude", false)
			displayExists := gjson.GetBytes(wire.body, "thinking.display").Exists()
			if !policyEnabled {
				baselineDisplayExists = displayExists
			} else if displayExists != baselineDisplayExists {
				t.Errorf("global policy changed thinking.display presence: disabled=%t enabled=%t", baselineDisplayExists, displayExists)
			}
			// Check every vendor field, so a dropped thinking option cannot hide
			// simultaneous cache-control losses in the actual provider body.
			for path, want := range wantFields {
				got := gjson.GetBytes(wire.body, path).String()
				if !policyEnabled {
					baseline[path] = got
				} else if got != baseline[path] {
					t.Errorf("global policy changed native Claude field %s: disabled=%q enabled=%q", path, baseline[path], got)
				}
				if got != want {
					t.Errorf("native Claude field %s lost with policy=%t: want=%q got=%q", path, policyEnabled, want, got)
				}
			}
		})
	}
}

type relayKitVertexTransport func(*http.Request) (*http.Response, error)

func (transport relayKitVertexTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestRelayKitGatewayVertexGeminiPreservesNativeProtocol(t *testing.T) {
	responses, streams := relayKitFixtures(t, "responses.json"), relayKitFixtures(t, "streams.json")
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"FIXTURE"}]}],"generationConfig":{"maxOutputTokens":173,"thinkingConfig":{"thinkingBudget":0}},"native_extra":{"fixture":true}}`)
	for _, mode := range []string{"channel", "global", "policy"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream_%t", mode, stream), func(t *testing.T) {
				f := relayKitNewGateway(t, "gemini", stream, http.StatusOK, responses["gemini"])
				updates := map[string]any{"type": constant.ChannelTypeVertexAi, "settings": `{"vertex_key_type":"api_key"}`, "other": "global", "model_mapping": `{"` + relayKitAcceptanceModel + `":"gemini-2.5-flash"}`}
				if mode == "channel" {
					updates["setting"] = `{"pass_through_body_enabled":true}`
				} else if mode == "global" {
					model_setting.GetGlobalSettings().PassThroughRequestEnabled = true
				} else {
					model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{Enabled: true, AllChannels: true, ModelPatterns: []string{"^" + relayKitAcceptanceModel + "$"}}
				}
				require.NoError(t, f.db.Model(&model.Channel{}).Where("id = ?", f.channel.Id).Updates(updates).Error)
				client := service.GetHttpClient()
				previous := client.Transport
				t.Cleanup(func() { client.Transport = previous })
				var captured []byte
				calls := 0
				client.Transport = relayKitVertexTransport(func(request *http.Request) (*http.Response, error) {
					// This transport never dials, even for an unexpected URL.
					if request.URL.Host != "aiplatform.googleapis.com" || request.URL.Query().Get("key") != "synthetic-provider-key" || !strings.Contains(request.URL.Path, "/publishers/google/models/gemini-2.5-flash:") {
						return nil, fmt.Errorf("unexpected synthetic Vertex route")
					}
					if !strings.HasSuffix(request.URL.Path, ":"+map[bool]string{false: "generateContent", true: "streamGenerateContent"}[stream]) {
						return nil, fmt.Errorf("synthetic Vertex stream action mismatch")
					}
					calls++
					var err error
					captured, err = io.ReadAll(request.Body)
					if err != nil {
						return nil, err
					}
					header, raw := http.Header{"Content-Type": {"application/json"}}, []byte(responses["gemini"])
					if stream {
						header.Set("Content-Type", "text/event-stream")
						var packets [][]byte
						for _, packet := range gjson.ParseBytes(streams["gemini"]).Array() {
							data, err := common.Marshal(json.RawMessage(packet.Raw))
							if err != nil {
								return nil, err
							}
							packets = append(packets, append(append([]byte("data: "), data...), '\n', '\n'))
						}
						raw = bytes.Join(packets, nil)
					}
					return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(bytes.NewReader(raw)), Request: request}, nil
				})
				r := f.request(t, "gemini", stream, body)
				require.Equal(t, http.StatusOK, r.Code)
				require.Equal(t, 1, calls)
				if mode != "policy" {
					require.Equal(t, body, captured, "native raw bytes preserved")
					require.True(t, gjson.GetBytes(captured, "native_extra.fixture").Bool(), "unknown native field preserved")
				}
				require.False(t, gjson.GetBytes(captured, "messages").Exists())
				require.True(t, gjson.GetBytes(captured, "contents").Exists())
				f.assertBilling(t, 49, stream)
			})
		}
	}
}
