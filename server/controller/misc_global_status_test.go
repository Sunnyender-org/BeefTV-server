package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestApplyGlobalStatusBoundaryPreservesAnywayFlexibleAmountMode(t *testing.T) {
	data := gin.H{
		"global_anyway_flexible_amount":           true,
		"global_anyway_payment_methods":           []string{"card", "crypto"},
		"global_anyway_flexible_amount_by_method": gin.H{"card": true, "crypto": true},
		"global_anyway_min_credit_usd":            5,
		"global_anyway_credit_presets_usd":        []int{5, 10, 20, 50, 100},
	}
	applyGlobalStatusBoundary(data)
	require.Equal(t, true, data["global_anyway_flexible_amount"])
	require.Equal(t, []string{"card", "crypto"}, data["global_anyway_payment_methods"])
	require.Equal(t, 5, data["global_anyway_min_credit_usd"])
	require.Equal(t, []int{5, 10, 20, 50, 100}, data["global_anyway_credit_presets_usd"])
}

func TestApplyGlobalStatusBoundaryDoesNotInjectStatusFamilies(t *testing.T) {
	data := gin.H{
		"services": []any{
			gin.H{"key": "openai", "name": "GPT"},
			gin.H{"key": "xai", "name": "Grok"},
		},
	}
	applyGlobalStatusBoundary(data)

	require.Equal(t, []any{
		gin.H{"key": "openai", "name": "GPT"},
		gin.H{"key": "xai", "name": "Grok"},
	}, data["services"])
	_, hasGrok := data["grok"]
	_, hasDeepSeek := data["deepseek"]
	_, hasGLM := data["glm"]
	require.False(t, hasGrok)
	require.False(t, hasDeepSeek)
	require.False(t, hasGLM)
}

func TestBeefTVStatusDerivesLinksFromRequestOrigin(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	for _, tc := range []struct {
		host      string
		wantTopUp string
		wantDocs  string
	}{
		{"beeftv.cn", "https://beeftv.cn/console/topup", "https://beeftv.cn/help"},
		{"www.beeftv.cn", "https://beeftv.cn/console/topup", "https://beeftv.cn/help"},
		{"beeftv.app", "https://beeftv.app/console/topup", "https://beeftv.app/help"},
	} {
		t.Run(tc.host, func(t *testing.T) {
			r := gin.New()
			r.Use(middleware.SiteContext())
			r.GET("/api/status", GetStatus)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/api/status", nil))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, tc.wantTopUp, gjson.Get(w.Body.String(), "data.top_up_link").String())
			require.Equal(t, tc.wantDocs, gjson.Get(w.Body.String(), "data.docs_link").String())
		})
	}
}
