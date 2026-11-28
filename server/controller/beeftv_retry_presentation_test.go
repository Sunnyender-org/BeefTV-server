package controller

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBeefTVRetrySelectionPreservesRawDiagnostics(t *testing.T) {
	db := setupArtifactControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	oldRedis := common.RedisEnabled
	oldCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis; common.MemoryCacheEnabled = oldCache })
	for _, brand := range []string{"beeftv", ""} {
		c, _ := newAuthenticatedContext(t, http.MethodPost, "https://beeftv.app/v1/responses", nil, 1)
		c.Set("site_brand", brand)
		c.Set("token_id", 0)
		i18n.PinLang(c, "zh-CN")
		info := &relaycommon.RelayInfo{OriginModelName: "test-model"}
		info.InitChannelMeta(c)
		channel, apiErr := getChannel(c, info, &service.RetryParam{Ctx: c, ModelName: "test-model", TokenGroup: "private-group", Retry: common.GetPointer(1)})
		require.Nil(t, channel)
		require.NotNil(t, apiErr)
		require.Equal(t, types.ErrorCodeNoAvailableChannel, apiErr.GetErrorCode())
		require.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
		require.True(t, types.IsSkipRetryError(apiErr))
		require.Contains(t, apiErr.RawError(), "private-group")
		require.Contains(t, apiErr.RawError(), "retry")
		if brand == "beeftv" {
			require.Contains(t, apiErr.Error(), "模型 test-model 的服务暂时不可用")
			require.NotContains(t, apiErr.Error(), "private-group")
		} else {
			require.Equal(t, apiErr.RawError(), apiErr.Error())
		}
		service.PresentRelayErrorForUser(c, apiErr)
		require.Equal(t, types.ErrorCodeNoAvailableChannel, apiErr.GetErrorCode())
		require.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
		require.Contains(t, apiErr.RawError(), "private-group")
		if brand == "beeftv" {
			require.NotContains(t, apiErr.Error(), "retry")
			require.NotContains(t, apiErr.Error(), "private-group")
		}
	}
}

// Capture the logger's real writer while Relay discards the selection error in
// favor of the preceding provider failure. RawError-only assertions miss this.
func TestBeefTVRetrySelectionWritesOriginalDiagnostics(t *testing.T) {
	for _, selectionFailure := range []bool{false, true} {
		name := "no_available_channel"
		if selectionFailure {
			name = "get_channel_failed"
		}
		t.Run(name, func(t *testing.T) {
			db := setupArtifactControllerTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
			oldCache, oldRedis, oldRetry, oldLog := common.MemoryCacheEnabled, common.RedisEnabled, common.RetryTimes, constant.ErrorLogEnabled
			common.MemoryCacheEnabled, common.RedisEnabled, common.RetryTimes, constant.ErrorLogEnabled = !selectionFailure, false, 1, false
			t.Cleanup(func() {
				common.MemoryCacheEnabled, common.RedisEnabled, common.RetryTimes, constant.ErrorLogEnabled = oldCache, oldRedis, oldRetry, oldLog
			})
			if selectionFailure {
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:selection_failure", func(tx *gorm.DB) {
					if tx.Statement.Table == "abilities" {
						tx.AddError(errors.New("synthetic selection database failure"))
					}
				}))
			}
			previousRatios := ratio_setting.ModelRatio2JSONString()
			previousFree := operation_setting.GetQuotaSetting().EnableFreeModelPreConsume
			previousCount := constant.CountToken
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"test-log-model":0}`))
			operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
			constant.CountToken = false
			t.Cleanup(func() {
				_ = ratio_setting.UpdateModelRatioByJSONString(previousRatios)
				operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = previousFree
				constant.CountToken = previousCount
			})

			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"synthetic provider overload"}}`))
			}))
			defer upstream.Close()
			service.InitHttpClient()
			var logged bytes.Buffer
			common.LogWriterMu.Lock()
			previousWriter := gin.DefaultErrorWriter
			gin.DefaultErrorWriter = &logged
			common.LogWriterMu.Unlock()
			t.Cleanup(func() {
				common.LogWriterMu.Lock()
				gin.DefaultErrorWriter = previousWriter
				common.LogWriterMu.Unlock()
			})
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			// A zero-priced fixture skips billing; the only upstream is this local stub.
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"test-log-model","messages":[{"role":"user","content":"test"}]}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("site_brand", "beeftv")
			c.Set(common.RequestIdKey, "req-selection-log")
			i18n.PinLang(c, "zh-CN")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "test-log-model")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(c, constant.ContextKeyChannelId, 91)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelKey, "synthetic-test-key")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "private-log-group")
			common.SetContextKey(c, constant.ContextKeyTokenGroup, "private-log-group")
			c.Set("auto_ban", false)
			Relay(c, types.RelayFormatOpenAI)
			require.EqualValues(t, 1, calls.Load(), recorder.Body.String())
			common.LogWriterMu.RLock()
			output := logged.String()
			common.LogWriterMu.RUnlock()
			require.Contains(t, output, "retry channel selection failed after prior relay error", output)
			require.Contains(t, output, "分组 private-log-group 下模型 test-log-model", output)
			require.Contains(t, output, "（retry）", output)
			if selectionFailure {
				require.Contains(t, output, "synthetic selection database failure")
			}
			require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			require.NotContains(t, recorder.Body.String(), "private-log-group")
			require.NotContains(t, recorder.Body.String(), "synthetic selection database failure")
			require.NotContains(t, recorder.Body.String(), "retry")
			require.Contains(t, recorder.Body.String(), "请求编号")
		})
	}
}
