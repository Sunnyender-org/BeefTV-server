package controller

import (
	"crypto/rand"
	"crypto/rsa"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

func TestEpayNotifyHandlersRejectUnsignedGet(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name    string
		target  string
		handler gin.HandlerFunc
	}{
		{
			name:    "topup notify",
			target:  "/api/user/epay/notify?pid=1&type=alipay",
			handler: EpayNotify,
		},
		{
			name:    "subscription notify",
			target:  "/api/subscription/epay/notify?pid=1&type=alipay",
			handler: SubscriptionEpayNotify,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			req.RemoteAddr = "203.0.113.10:1234"
			ctx.Request = req

			tt.handler(ctx)

			if recorder.Body.String() != "fail" {
				t.Fatalf("expected GET notify to fail, got %q", recorder.Body.String())
			}
		})
	}
}

func TestSetupAllowedRequiresLoopbackOrToken(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Setenv("SETUP_TOKEN", "")
	if isSetupAllowed(testSetupContext(t, "203.0.113.10:1234", "")) {
		t.Fatalf("public remote address without SETUP_TOKEN should not be allowed")
	}
	if !isSetupAllowed(testSetupContext(t, "127.0.0.1:1234", "")) {
		t.Fatalf("loopback remote address should be allowed when SETUP_TOKEN is unset")
	}

	t.Setenv("SETUP_TOKEN", "test-bootstrap-token")
	if isSetupAllowed(testSetupContext(t, "127.0.0.1:1234", "wrong-token")) {
		t.Fatalf("SETUP_TOKEN should require exact header match even for loopback")
	}
	if !isSetupAllowed(testSetupContext(t, "203.0.113.10:1234", "test-bootstrap-token")) {
		t.Fatalf("valid SETUP_TOKEN header should allow setup")
	}
}

func TestCustomOAuthDiscoveryBlocksPrivateTargets(t *testing.T) {
	if !isPrivateHost("localhost") {
		t.Fatalf("localhost should be treated as private")
	}
	if !isPrivateHost("metadata.google.internal") {
		t.Fatalf("cloud metadata host should be treated as private")
	}

	for _, ip := range []string{
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.0.1",
		"169.254.169.254",
		"::1",
		"fc00::1",
		"fe80::1",
	} {
		if !isPrivateIP(netParseIPForTest(t, ip)) {
			t.Fatalf("expected private IP to be blocked: %s", ip)
		}
	}

	client := &http.Client{
		Timeout:   time.Second,
		Transport: ssrfSafeTransport(),
	}
	_, err := client.Get("http://127.0.0.1:1/.well-known/openid-configuration")
	if err == nil || !strings.Contains(err.Error(), "blocked private IP") {
		t.Fatalf("expected private loopback fetch to be blocked, got %v", err)
	}
}

func testSetupContext(t *testing.T, remoteAddr string, setupToken string) *gin.Context {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/setup", nil)
	req.RemoteAddr = remoteAddr
	if setupToken != "" {
		req.Header.Set("X-Setup-Token", setupToken)
	}
	ctx.Request = req
	return ctx
}

func netParseIPForTest(t *testing.T, raw string) net.IP {
	t.Helper()
	ip := net.ParseIP(raw)
	if ip == nil {
		t.Fatalf("invalid test IP: %s", raw)
	}
	return ip
}

func TestWeChatPayNativeNotifyRejectsUnconfiguredAndUnsignedRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)

	restoreEmpty := operation_setting.SetWeChatPayNativeConfigForTest(operation_setting.WeChatPayNativeConfig{})
	defer restoreEmpty()

	recUnconf := httptest.NewRecorder()
	ctxUnconf, _ := gin.CreateTestContext(recUnconf)
	ctxUnconf.Request = httptest.NewRequest(http.MethodPost, "/api/payments/wechat/notify", strings.NewReader(`{"event_type":"TRANSACTION.SUCCESS"}`))
	ctxUnconf.Request.RemoteAddr = "203.0.113.10:1234"
	WeChatPayNativeNotify(ctxUnconf)
	if recUnconf.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when unconfigured, got %d (%s)", recUnconf.Code, recUnconf.Body.String())
	}

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	pubPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate pub rsa key: %v", err)
	}
	restoreConf := operation_setting.SetWeChatPayNativeConfigForTest(operation_setting.WeChatPayNativeConfig{
		MchID:            "1600000001",
		AppID:            "wx1234567890abcdef",
		MerchantSerialNo: "SERIAL123456",
		PrivateKey:       priv,
		APIV3Key:         []byte("0123456789abcdef0123456789abcdef"),
		PublicKey:        &pubPriv.PublicKey,
		PublicKeyID:      "PUB_KEY_ID_TEST",
		Mode:             operation_setting.WeChatPayNativeModeCanary,
		AllowlistUserIDs: []int{1},
	})
	defer restoreConf()

	recUnsigned := httptest.NewRecorder()
	ctxUnsigned, _ := gin.CreateTestContext(recUnsigned)
	ctxUnsigned.Request = httptest.NewRequest(http.MethodPost, "/api/payments/wechat/notify", strings.NewReader(`{"event_type":"TRANSACTION.SUCCESS"}`))
	ctxUnsigned.Request.RemoteAddr = "203.0.113.10:1234"
	WeChatPayNativeNotify(ctxUnsigned)
	if recUnsigned.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when unsigned, got %d (%s)", recUnsigned.Code, recUnsigned.Body.String())
	}
}
