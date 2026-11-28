package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the actual Relay loop, HTTP adapters, request-local selection and
// wallet/log settlement. All upstreams and database state are local fixtures.
func TestRelayGPTEmptyPreludeSwitchesChannelAndBillsOnce(t *testing.T) {
	t.Run("Responses stream", func(t *testing.T) { testRelayGPTPreludeFailover(t, false, "empty") })
	t.Run("Chat unary unexpected SSE", func(t *testing.T) { testRelayGPTPreludeFailover(t, true, "empty") })
	t.Run("Capacity error", func(t *testing.T) { testRelayGPTPreludeFailover(t, false, "server_is_overloaded") })
	t.Run("Server error", func(t *testing.T) { testRelayGPTPreludeFailover(t, false, "server_error") })
	t.Run("Client cancellation", func(t *testing.T) { testRelayGPTPreludeFailover(t, false, "cancel") })
}

func TestRelayGPTInputTokenRangeSwitchesChannelAndBillsOnce(t *testing.T) {
	t.Run("Responses explicit code", func(t *testing.T) { testRelayGPTPreludeFailover(t, false, "input_token_range_code") })
	t.Run("Chat missing code", func(t *testing.T) { testRelayGPTPreludeFailover(t, true, "input_token_range_message") })
}

func testRelayGPTPreludeFailover(t *testing.T, unaryChat bool, mode string) {
	oldRatios := ratio_setting.ModelRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString("{\"gpt-5.6-sol\":1}"))
	t.Cleanup(func() { _ = ratio_setting.UpdateModelRatioByJSONString(oldRatios) })
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldCache, oldRedis, oldSQLite := common.MemoryCacheEnabled, common.RedisEnabled, common.UsingSQLite
	oldRetry, oldLog, oldError, oldBatch := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled, common.BatchUpdateEnabled
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.UsingSQLite = true
	common.RetryTimes = 2
	common.LogConsumeEnabled = true
	constant.ErrorLogEnabled = false
	common.BatchUpdateEnabled = false
	db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/relay.db"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.MemoryCacheEnabled = oldCache
		common.RedisEnabled = oldRedis
		common.UsingSQLite = oldSQLite
		common.RetryTimes = oldRetry
		common.LogConsumeEnabled = oldLog
		constant.ErrorLogEnabled = oldError
		common.BatchUpdateEnabled = oldBatch
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Log{}, &model.UsageBillingReceipt{}, &model.AnalyticsUserAttribution{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	const uid = 923232
	require.NoError(t, db.Create(&model.User{Id: uid, Username: "preoutput-fixture", Quota: 1000000, Group: "default", Status: 1}).Error)
	require.NoError(t, db.Create(&model.Token{Id: uid, UserId: uid, Key: "fixture-only", RemainQuota: 1000000, Status: 1}).Error)
	var firstCalls, secondCalls atomic.Int32
	clientContext, cancelClient := context.WithCancel(context.Background())
	defer cancelClient()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstCalls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		if strings.HasPrefix(mode, "input_token_range_") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			if mode == "input_token_range_code" {
				_, _ = io.WriteString(w, `{"error":{"code":"input_tokens_out_of_range","message":"input_tokens_out_of_range","type":"invalid_request_error"}}`)
			} else {
				_, _ = io.WriteString(w, `{"error":{"message":"input_tokens_out_of_range","type":"invalid_request_error"}}`)
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": keepalive\n\ndata: {\"type\":\"response.created\"}\n\n")
		if mode == "cancel" {
			w.(http.Flusher).Flush()
			cancelClient()
		} else if mode != "empty" {
			_, _ = io.WriteString(w, "data: {\"type\":\"error\",\"error\":{\"code\":\""+mode+"\",\"message\":\"busy\"}}\n\n")
		}
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondCalls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		if unaryChat {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "{\"id\":\"chat_fixture\",\"object\":\"chat.completion\",\"model\":\"gpt-5.6-sol\",\"choices\":[{\"index\":0,\"message\":{\"role\":\"assistant\",\"content\":\"OK\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":2,\"total_tokens\":102}}")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.created\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":100,\"output_tokens\":2,\"total_tokens\":102}}}\n\n")
	}))
	defer second.Close()
	channels := []model.Channel{
		{Id: 923363, Type: constant.ChannelTypeOpenAI, Name: "first", Key: "fixture-only", BaseURL: &first.URL, Status: 1, Group: "default", Models: "gpt-5.6-sol", AutoBan: common.GetPointer(0)},
		{Id: 923364, Type: constant.ChannelTypeOpenAI, Name: "second", Key: "fixture-only", BaseURL: &second.URL, Status: 1, Group: "default", Models: "gpt-5.6-sol", AutoBan: common.GetPointer(0)},
	}
	for _, ch := range channels {
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-5.6-sol", ChannelId: ch.Id, Enabled: true, Weight: 1}).Error)
	}
	service.InitHttpClient()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader("{\"model\":\"gpt-5.6-sol\",\"input\":\"hello\",\"stream\":true}"))
	if unaryChat {
		c.Request = httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader("{\"model\":\"gpt-5.6-sol\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":false}"))
	}
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request = c.Request.WithContext(clientContext)
	common.SetContextKey(c, constant.ContextKeyUserId, uid)
	common.SetContextKey(c, constant.ContextKeyTokenId, uid)
	common.SetContextKey(c, constant.ContextKeyTokenKey, "fixture-only")
	common.SetContextKey(c, constant.ContextKeyUserQuota, 1000000)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
	common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
	c.Set(common.RequestIdKey, "req-preoutput-local")
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channels[0], "gpt-5.6-sol"))
	if unaryChat {
		Relay(c, types.RelayFormatOpenAI)
	} else {
		Relay(c, types.RelayFormatOpenAIResponses)
	}
	require.Equal(t, int32(1), firstCalls.Load(), recorder.Body.String())
	if mode == "cancel" {
		require.Zero(t, secondCalls.Load(), "client cancellation must never start another channel")
		// Refund intentionally runs on the existing async billing worker.
		// Keep this fixture's database alive until both funding and token
		// refunds complete before restoring process-global test DB pointers.
		require.Eventually(t, func() bool {
			var user model.User
			var token model.Token
			return db.First(&user, uid).Error == nil && db.First(&token, uid).Error == nil &&
				user.Quota == 1000000 && token.RemainQuota == 1000000
		}, 2*time.Second, 5*time.Millisecond)
		var count int64
		require.NoError(t, db.Model(&model.Log{}).Where("type = ?", 2).Count(&count).Error)
		require.Zero(t, count)
		return
	}
	require.Equal(t, int32(1), secondCalls.Load(), recorder.Body.String())
	if unaryChat {
		var decoded map[string]any
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &decoded), recorder.Body.String())
		require.Contains(t, recorder.Body.String(), "\"content\":\"OK\"")
	} else {
		require.Contains(t, recorder.Body.String(), "response.completed")
		require.Equal(t, 1, strings.Count(recorder.Body.String(), "\"type\":\"response.created\""))
	}
	require.NotContains(t, recorder.Body.String(), ": keepalive")
	var logs []model.Log
	require.NoError(t, db.Where("type = ? AND request_id = ?", 2, "req-preoutput-local").Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, 923364, logs[0].ChannelId)
	require.Positive(t, logs[0].Quota)
	var user model.User
	require.NoError(t, db.First(&user, uid).Error)
	require.Equal(t, 1000000-logs[0].Quota, user.Quota, "only the winning attempt may settle")
}
