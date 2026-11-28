package router

import (
	"testing"

	"github.com/gin-gonic/gin"
)

func TestEpayNotifyRoutesSupportGetAndPost(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)

	routes := map[string]bool{}
	for _, route := range engine.Routes() {
		routes[route.Method+" "+route.Path] = true
	}

	for _, route := range []string{
		"GET /api/user/epay/notify",
		"GET /api/user/epay/return",
		"POST /api/user/epay/notify",
		"POST /api/user/topup/reconcile",
		"GET /api/subscription/epay/notify",
		"POST /api/subscription/epay/notify",
		"GET /api/subscription/epay/return",
		"POST /api/subscription/epay/return",
	} {
		if !routes[route] {
			t.Fatalf("expected route to remain registered: %s", route)
		}
	}
}
