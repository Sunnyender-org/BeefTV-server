package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupSingleChannelRelayFixture(t *testing.T, modelName string, retryTimes int, sameChannelRetry int) {
	t.Helper()
	db := setupArtifactControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))

	oldCache, oldRedis, oldRetry, oldSameRetry, oldLog, oldError, oldBatch, oldAutoDisable :=
		common.MemoryCacheEnabled, common.RedisEnabled, common.RetryTimes, common.SameChannelRetryTimes,
		common.LogConsumeEnabled, constant.ErrorLogEnabled, common.BatchUpdateEnabled, common.AutomaticDisableChannelEnabled
	oldBackoff := sameChannelRetryBaseBackoff
	oldRatios := ratio_setting.ModelRatio2JSONString()
	oldFree := operation_setting.GetQuotaSetting().EnableFreeModelPreConsume
	oldCount := constant.CountToken

	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.RetryTimes = retryTimes
	common.SameChannelRetryTimes = sameChannelRetry
	common.LogConsumeEnabled = false
	constant.ErrorLogEnabled = false
	common.BatchUpdateEnabled = false
	common.AutomaticDisableChannelEnabled = false
	sameChannelRetryBaseBackoff = 0
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"`+modelName+`":0}`))
	operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
	constant.CountToken = false
	service.InitHttpClient()

	t.Cleanup(func() {
		common.MemoryCacheEnabled = oldCache
		common.RedisEnabled = oldRedis
		common.RetryTimes = oldRetry
		common.SameChannelRetryTimes = oldSameRetry
		common.LogConsumeEnabled = oldLog
		constant.ErrorLogEnabled = oldError
		common.BatchUpdateEnabled = oldBatch
		common.AutomaticDisableChannelEnabled = oldAutoDisable
		sameChannelRetryBaseBackoff = oldBackoff
		_ = ratio_setting.UpdateModelRatioByJSONString(oldRatios)
		operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = oldFree
		constant.CountToken = oldCount
	})
}

func insertTestChannel(t *testing.T, id int, baseURL, group, modelName string, priority int64) {
	t.Helper()
	autoBan := 0
	ch := model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeOpenAI,
		Key:      "test-key",
		Status:   common.ChannelStatusEnabled,
		Name:     "ch",
		Models:   modelName,
		Group:    group,
		BaseURL:  &baseURL,
		Priority: &priority,
		AutoBan:  &autoBan,
	}
	require.NoError(t, model.DB.Create(&ch).Error)
	ab := model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    1,
	}
	require.NoError(t, model.DB.Create(&ab).Error)
}

func runRelayRequest(t *testing.T, modelName, usingGroup, tokenGroup string, initialChannelID int, initialBaseURL string, mutate func(*gin.Context)) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+modelName+`","messages":[{"role":"user","content":"hi"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("site_brand", "beeftv")
	c.Set(common.RequestIdKey, "req-same-channel-test")
	i18n.PinLang(c, "zh-CN")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelId, initialChannelID)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, initialBaseURL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "test-key")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
	common.SetContextKey(c, constant.ContextKeyTokenGroup, tokenGroup)
	common.SetContextKey(c, constant.ContextKeyUserGroup, usingGroup)
	c.Set("auto_ban", false)
	if mutate != nil {
		mutate(c)
	}
	Relay(c, types.RelayFormatOpenAI)
	return rec
}

func TestSingleChannelTransientOverloadRetriesOnceEvenWhenRetryTimesIsZero(t *testing.T) {
	for _, retryTimes := range []int{0, 2} {
		name := "RetryTimes=0"
		if retryTimes > 0 {
			name = "RetryTimes=2"
		}
		t.Run(name, func(t *testing.T) {
			setupSingleChannelRelayFixture(t, "deepseek-v4.1-flash-test", retryTimes, 1)

			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if n == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"server overloaded"}}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","object":"chat.completion","created":1,"model":"deepseek-v4.1-flash-test","choices":[{"index":0,"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`))
			}))
			defer upstream.Close()
			insertTestChannel(t, 42, upstream.URL, "default", "deepseek-v4.1-flash-test", 10)

			rec := runRelayRequest(t, "deepseek-v4.1-flash-test", "default", "default", 42, upstream.URL, nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "recovered")
			require.EqualValues(t, 2, calls.Load())
		})
	}
}

func TestSingleChannelAutoGroupRecoversOnTransientOverload(t *testing.T) {
	setupSingleChannelRelayFixture(t, "deepseek-auto-test", 1, 1)
	oldAutoGroups := setting.GetAutoGroups()
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["default"]`))
	t.Cleanup(func() {
		raw, _ := common.Marshal(oldAutoGroups)
		_ = setting.UpdateAutoGroupsByJsonString(string(raw))
	})

	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"server overloaded"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-auto","object":"chat.completion","created":1,"model":"deepseek-auto-test","choices":[{"index":0,"message":{"role":"assistant","content":"auto-recovered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`))
	}))
	defer upstream.Close()
	insertTestChannel(t, 46, upstream.URL, "default", "deepseek-auto-test", 10)

	rec := runRelayRequest(t, "deepseek-auto-test", "default", "auto", 46, upstream.URL, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "auto-recovered")
	require.EqualValues(t, 2, calls.Load())
}

func TestSingleChannelRetryHonorsCapZeroAndPermanentErrorGuards(t *testing.T) {
	t.Run("bounded to 3 retries on persistent 503 even when configured higher", func(t *testing.T) {
		setupSingleChannelRelayFixture(t, "deepseek-cap-test", 5, 10)
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"still busy"}}`))
		}))
		defer upstream.Close()
		insertTestChannel(t, 43, upstream.URL, "default", "deepseek-cap-test", 10)

		rec := runRelayRequest(t, "deepseek-cap-test", "default", "default", 43, upstream.URL, nil)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.EqualValues(t, 4, calls.Load(), "1 initial + 3 bounded same-channel retries")
	})

	t.Run("recovers on 4th attempt after 3 consecutive transient 503s", func(t *testing.T) {
		setupSingleChannelRelayFixture(t, "deepseek-3retry-ok", 5, 3)
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n <= 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"temporarily busy"}}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"chatcmpl-3ok","object":"chat.completion","created":1,"model":"deepseek-3retry-ok","choices":[{"index":0,"message":{"role":"assistant","content":"recovered-on-4th"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`))
		}))
		defer upstream.Close()
		insertTestChannel(t, 48, upstream.URL, "default", "deepseek-3retry-ok", 10)

		rec := runRelayRequest(t, "deepseek-3retry-ok", "default", "default", 48, upstream.URL, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "recovered-on-4th")
		require.EqualValues(t, 4, calls.Load())
	})

	t.Run("zero same-channel retries disables fallback", func(t *testing.T) {
		setupSingleChannelRelayFixture(t, "deepseek-zero-test", 2, 0)
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"busy"}}`))
		}))
		defer upstream.Close()
		insertTestChannel(t, 44, upstream.URL, "default", "deepseek-zero-test", 10)

		rec := runRelayRequest(t, "deepseek-zero-test", "default", "default", 44, upstream.URL, nil)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.EqualValues(t, 1, calls.Load())
	})

	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "400 bad request", status: http.StatusBadRequest, body: `{"error":{"type":"invalid_request_error","message":"bad prompt"}}`},
		{name: "401 invalid api key", status: http.StatusUnauthorized, body: `{"error":{"type":"authentication_error","code":"invalid_api_key","message":"invalid api key"}}`},
		{name: "429 insufficient_quota with auto-disable off", status: http.StatusTooManyRequests, body: `{"error":{"type":"insufficient_quota","code":"insufficient_quota","message":"quota exceeded"}}`},
		{name: "429 rate limit never amplifies on same channel", status: http.StatusTooManyRequests, body: `{"error":{"type":"rate_limit_error","message":"too many requests"}}`},
		{name: "500 invalid_api_key permanent error", status: http.StatusInternalServerError, body: `{"error":{"type":"authentication_error","code":"invalid_api_key","message":"invalid_api_key"}}`},
	} {
		t.Run("never retries "+tc.name, func(t *testing.T) {
			setupSingleChannelRelayFixture(t, "deepseek-perm-test", 2, 1)
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()
			insertTestChannel(t, 45, upstream.URL, "default", "deepseek-perm-test", 10)

			_ = runRelayRequest(t, "deepseek-perm-test", "default", "default", 45, upstream.URL, nil)
			require.EqualValues(t, 1, calls.Load())
		})
	}

	t.Run("never retries when ImagePollingTimeoutKey is set", func(t *testing.T) {
		setupSingleChannelRelayFixture(t, "deepseek-img-timeout-test", 2, 1)
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"busy"}}`))
		}))
		defer upstream.Close()
		insertTestChannel(t, 47, upstream.URL, "default", "deepseek-img-timeout-test", 10)

		_ = runRelayRequest(t, "deepseek-img-timeout-test", "default", "default", 47, upstream.URL, func(c *gin.Context) {
			c.Set(service.ImagePollingTimeoutKey, true)
		})
		require.EqualValues(t, 1, calls.Load())
	})
}

func TestMultiChannelFailoverAndExhaustionNeverDeathSpirals(t *testing.T) {
	t.Run("healthy backup succeeds without rehitting dead channel", func(t *testing.T) {
		setupSingleChannelRelayFixture(t, "deepseek-multi-test", 2, 1)
		var deadCalls, backupCalls atomic.Int32
		dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			deadCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"dead"}}`))
		}))
		defer dead.Close()
		backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			backupCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"chatcmpl-backup","object":"chat.completion","created":1,"model":"deepseek-multi-test","choices":[{"index":0,"message":{"role":"assistant","content":"from-backup"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`))
		}))
		defer backup.Close()

		insertTestChannel(t, 51, dead.URL, "default", "deepseek-multi-test", 10)
		insertTestChannel(t, 52, backup.URL, "default", "deepseek-multi-test", 5)

		rec := runRelayRequest(t, "deepseek-multi-test", "default", "default", 51, dead.URL, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "from-backup")
		require.EqualValues(t, 1, deadCalls.Load())
		require.EqualValues(t, 1, backupCalls.Load())
	})

	t.Run("two dead channels each hit once with zero same-channel amplification", func(t *testing.T) {
		setupSingleChannelRelayFixture(t, "deepseek-two-dead-test", 3, 1)
		var ch1Calls, ch2Calls atomic.Int32
		dead1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ch1Calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"dead1"}}`))
		}))
		defer dead1.Close()
		dead2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ch2Calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"dead2"}}`))
		}))
		defer dead2.Close()

		insertTestChannel(t, 61, dead1.URL, "default", "deepseek-two-dead-test", 10)
		insertTestChannel(t, 62, dead2.URL, "default", "deepseek-two-dead-test", 5)

		rec := runRelayRequest(t, "deepseek-two-dead-test", "default", "default", 61, dead1.URL, nil)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.EqualValues(t, 1, ch1Calls.Load())
		require.EqualValues(t, 1, ch2Calls.Load())
	})
}
