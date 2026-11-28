package middleware

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedUpscaleRetainsRejectedClaimAndCrossTypeConflicts(t *testing.T) {
	managedVideoMiddlewareDB(t)
	t.Setenv("MANAGED_UPSCALE_TASKS_ENABLED", "true")
	caller := service.MediaTaskCaller{UserID: 1, TokenID: 2, Market: model.WalletMarketEnterprise}
	calls := 0
	r := gin.New()
	r.Use(BodyStorageCleanup(), func(c *gin.Context) { c.Set("id", 1); c.Set("token_id", 2); c.Set("token_site_scope", caller.Market) })
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), MediaTaskSubmissionGuard(), MediaTaskRelayInput(), func(c *gin.Context) {
		calls++
		require.Equal(t, "/v1/media-upscale/tasks", c.Request.URL.Path)
		require.Equal(t, string(constant.TaskPlatformFalUpscale), c.GetString("platform"))
		c.JSON(400, gin.H{"error": gin.H{"code": "rejected"}})
	})
	payload := `{"task_ref":"one-attempt","media_type":"upscale","model":"opaque","operation":"upscale","input":{"references":[{"kind":"image","role":"source","url":"https://media.example.invalid/a.png"}]}}`
	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
		return imageGuardCall(r, req)
	}
	first := call(payload)
	require.Equal(t, 202, first.Code, first.Body.String())
	require.Equal(t, "upscale", gjson.Get(first.Body.String(), "media_type").String())
	require.Equal(t, "failed", gjson.Get(first.Body.String(), "status").String())
	require.Contains(t, first.Header().Get("Location"), "?media_type=upscale")
	for range 3 {
		replay := call(payload)
		require.Equal(t, 202, replay.Code, replay.Body.String())
		require.JSONEq(t, first.Body.String(), replay.Body.String())
	}
	changed := call(strings.Replace(payload, "a.png", "b.png", 1))
	require.Equal(t, 409, changed.Code)
	cross := call(`{"task_ref":"one-attempt","media_type":"video","model":"opaque","operation":"text_to_video","input":{}}`)
	require.Equal(t, 409, cross.Code, cross.Body.String())
	require.Equal(t, 1, calls)
}
