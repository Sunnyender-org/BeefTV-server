package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGlobalBeefTVStatusHasNoBeefAPI(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	prevDedicated := osSetDedicatedBeefTVForTest(t, false)
	_ = prevDedicated

	for _, host := range []string{"beeftv.ai", "api.beeftv.ai"} {
		t.Run(host, func(t *testing.T) {
			r := gin.New()
			r.Use(middleware.SiteContext())
			r.GET("/api/status", GetStatus)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+host+"/api/status", nil))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			body := w.Body.String()
			require.NotContains(t, strings.ToLower(body), "beefapi")
			require.Equal(t, "https://github.com/glanderness/BeefTV#readme", gjson.Get(body, "data.docs_link").String())
			require.Equal(t, "/account-ui/beeftv/favicon.svg", gjson.Get(body, "data.logo").String())
		})
	}
}

func TestDedicatedApplyGlobalStatusBoundaryHasNoBeefAPI(t *testing.T) {
	osSetDedicatedBeefTVForTest(t, true)
	data := gin.H{
		"google_oauth": true,
	}
	applyGlobalStatusBoundary(data)
	docsLink, _ := data["docs_link"].(string)
	require.Equal(t, "https://github.com/glanderness/BeefTV#readme", docsLink)
	require.NotContains(t, strings.ToLower(docsLink), "beefapi")
}

func TestProjectBeefTVMembershipOrderForMarketLocalizesGlobal(t *testing.T) {
	order := model.BeefTVMembershipOrder{
		TradeNo:      "bfm_global_1",
		Action:       "subscribe",
		PlanCode:     "pro",
		PlanName:     "Pro 个人版",
		BillingCycle: "monthly",
		Currency:     "USD",
		AmountFen:    2900,
	}
	globalView := projectBeefTVMembershipOrderForMarket(order, service.SiteMarketGlobal)
	require.Equal(t, "Pro", globalView["plan_name"])

	studio := order
	studio.PlanCode = "studio"
	studio.PlanName = "Studio 团队版"
	studioGlobal := projectBeefTVMembershipOrderForMarket(studio, service.SiteMarketGlobal)
	require.Equal(t, "Studio", studioGlobal["plan_name"])

	domesticView := projectBeefTVMembershipOrderForMarket(order, service.SiteMarketEnterprise)
	require.Equal(t, "Pro 个人版", domesticView["plan_name"])
}

func osSetDedicatedBeefTVForTest(t *testing.T, enabled bool) bool {
	t.Helper()
	prev := common.IsDedicatedBeefTVServer()
	val := "false"
	if enabled {
		val = "true"
	}
	t.Setenv("BEEFTV_DEDICATED_SERVER", val)
	return prev
}
