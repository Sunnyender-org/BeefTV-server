package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCloudSyncWriteErrorLocalizesForGlobalMarket(t *testing.T) {
	gin.SetMode(gin.TestMode)

	run := func(market string, err error) (int, map[string]any) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/beeftv/media/edit", nil)
		c.Set(middleware.SiteContextKey, service.SiteContext{Market: market})
		writeCloudSyncError(c, err)
		var payload map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
		return w.Code, payload
	}

	t.Run("global market translates validation error to English", func(t *testing.T) {
		code, body := run(service.SiteMarketGlobal, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "output_name 仅支持字母、数字、下划线和连字符，长度 1-64 位",
		})
		require.Equal(t, http.StatusBadRequest, code)
		msg, _ := body["message"].(string)
		require.NotEmpty(t, msg)
		require.False(t, service.ContainsHan(msg), "expected English error, got %q", msg)
	})

	t.Run("global market translates fallback 500 error", func(t *testing.T) {
		code, body := run(service.SiteMarketGlobal, http.ErrBodyNotAllowed)
		require.Equal(t, http.StatusInternalServerError, code)
		require.Equal(t, "Cloud sync request failed.", body["message"])
	})

	t.Run("enterprise market preserves Chinese error", func(t *testing.T) {
		orig := "output_name 仅支持字母、数字、下划线和连字符，长度 1-64 位"
		code, body := run(service.SiteMarketEnterprise, &service.CloudSyncError{
			HTTPStatus: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    orig,
		})
		require.Equal(t, http.StatusBadRequest, code)
		require.Equal(t, orig, body["message"])
	})
}
