package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The async video path (relay.ExternalAPIConcurrencyTaskError, called by
// RelayTaskSubmit on model.ErrExternalVideoConcurrency) must reach callers as a
// number-free "concurrency limit" message instead of being rewritten into the
// generic "model service busy" text — flat TaskError on /v1/videos and the
// standard {"error": {...}} envelope on /v1/media/tasks.
func TestExternalAPIConcurrencyTaskErrorKeepsLimitMessage(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	for _, host := range []string{"beeftv.cn", "global.beefapi.com"} {
		t.Run("legacy_videos_"+host, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/videos", nil)

			// Calls production constructor directly — never sets UserFacing in the test.
			taskErr := relay.ExternalAPIConcurrencyTaskError(c)
			require.True(t, taskErr.UserFacing, "production constructor must mark message user-facing")
			require.True(t, c.GetBool(service.VideoSubmissionReleaseClaimKey))
			require.Equal(t, "external-api-concurrency", rec.Header().Get("X-BeefAPI-Limit-Scope"))
			require.Equal(t, "true", rec.Header().Get("x-should-retry"))

			respondTaskError(c, taskErr)

			require.Equal(t, http.StatusTooManyRequests, rec.Code, host)
			var body struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, "external_api_concurrency_limit_reached", body.Code, host)
			require.NotContains(t, body.Message, "繁忙", host)
			require.NotContains(t, body.Message, "busy", host)
			require.NotRegexp(t, `\d`, body.Message, host)
			if host == "global.beefapi.com" {
				require.Contains(t, body.Message, "concurrency")
			} else {
				require.Contains(t, body.Message, "并发")
			}
		})

		t.Run("managed_media_tasks_"+host, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/media/tasks", nil)
			c.Set(service.MediaTaskRefContextKey, "mt_test_123")
			c.Set(common.RequestIdKey, "req-test-abc")

			taskErr := relay.ExternalAPIConcurrencyTaskError(c)
			respondTaskError(c, taskErr)

			require.Equal(t, http.StatusTooManyRequests, rec.Code, host)
			require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			require.Equal(t, "true", rec.Header().Get("x-should-retry"))
			require.Equal(t, "external-api-concurrency", rec.Header().Get("X-BeefAPI-Limit-Scope"))
			var body struct {
				Error struct {
					Code      string `json:"code"`
					Category  string `json:"category"`
					Message   string `json:"message"`
					RequestID string `json:"request_id"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, "external_api_concurrency_limit_reached", body.Error.Code, host)
			require.Equal(t, "rate_limit", body.Error.Category, host)
			require.Equal(t, "req-test-abc", body.Error.RequestID, host)
			require.NotContains(t, body.Error.Message, "繁忙", host)
			require.NotContains(t, body.Error.Message, "busy", host)
			require.NotRegexp(t, `\d`, body.Error.Message, host)
			if host == "global.beefapi.com" {
				require.Contains(t, body.Error.Message, "concurrency")
			} else {
				require.Contains(t, body.Error.Message, "并发")
			}
		})
	}
}

// Public GET /api/status must not expose global external API concurrency/IPM/RPM
// numbers even when non-zero limits are configured.
func TestGetStatusOmitsExternalAPILimits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()

	prev := operation_setting.GetTokenSettingSnapshot()
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
			"external_api_max_concurrent_per_user": fmt.Sprintf("%d", prev.ExternalAPIMaxConcurrentPerUser),
			"external_api_image_ipm_per_user":      fmt.Sprintf("%d", prev.ExternalAPIImageIPMPerUser),
			"external_api_request_rpm_per_user":    fmt.Sprintf("%d", prev.ExternalAPIRequestRPMPerUser),
		}))
		operation_setting.RefreshTokenSettingSnapshot()
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
		"external_api_max_concurrent_per_user": "7",
		"external_api_image_ipm_per_user":      "37",
		"external_api_request_rpm_per_user":    "91",
	}))
	operation_setting.RefreshTokenSettingSnapshot()

	for _, host := range []string{"beeftv.cn", "global.beefapi.com"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "https://"+host+"/api/status", nil)
		GetStatus(c)
		require.Equal(t, http.StatusOK, rec.Code, host)

		var resp struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.True(t, resp.Success, host)
		for _, secretKey := range []string{
			"external_api_max_concurrent_per_user",
			"external_api_image_ipm_per_user",
			"external_api_request_rpm_per_user",
		} {
			_, present := resp.Data[secretKey]
			require.False(t, present, "public /api/status on %s must omit %s", host, secretKey)
		}
	}
}
