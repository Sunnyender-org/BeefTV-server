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
		"POST /api/payments/wechat/notify",
		"POST /api/payments/enterprise/wechat/native",
		"POST /api/payments/enterprise/wechat/reconcile",
		"POST /api/payments/alipay/notify",
		"GET /api/payments/alipay/return",
		"POST /api/payments/enterprise/alipay/checkout",
		"POST /api/payments/enterprise/alipay/reconcile",
		"POST /api/user/topup/reconcile-anyway",
	} {
		if !routes[route] {
			t.Fatalf("expected route to remain registered: %s", route)
		}
	}
	if routes["GET /api/payments/wechat/notify"] {
		t.Fatalf("GET /api/payments/wechat/notify must not be registered")
	}
	if routes["GET /api/payments/alipay/notify"] {
		t.Fatalf("GET /api/payments/alipay/notify must not be registered")
	}
	if routes["POST /api/payments/alipay/return"] {
		t.Fatalf("POST /api/payments/alipay/return must not be registered")
	}
}
