package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type recordingTencentCaptchaTransport struct {
	lastReq    *http.Request
	lastBody   string
	statusCode int
	response   string
}

func (t *recordingTencentCaptchaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	bodyBytes, _ := io.ReadAll(r.Body)
	t.lastReq = r
	t.lastBody = string(bodyBytes)
	code := t.statusCode
	if code == 0 {
		code = http.StatusOK
	}
	return &http.Response{
		StatusCode: code,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(t.response)),
		Request:    r,
	}, nil
}

func saveAndRestoreCaptchaGlobals(t *testing.T) {
	t.Helper()
	prevClient := http.DefaultClient
	prevTurnstileEnabled := common.TurnstileCheckEnabled
	prevTurnstileSite := common.TurnstileSiteKey
	prevTurnstileSecret := common.TurnstileSecretKey
	prevTencentEnabled := common.TencentCaptchaEnabled
	prevAppID := common.TencentCaptchaAppId
	prevAppSecret := common.TencentCaptchaAppSecretKey
	prevSecretID := common.TencentCaptchaSecretId
	prevSecretKey := common.TencentCaptchaSecretKey
	t.Cleanup(func() {
		http.DefaultClient = prevClient
		common.TurnstileCheckEnabled = prevTurnstileEnabled
		common.TurnstileSiteKey = prevTurnstileSite
		common.TurnstileSecretKey = prevTurnstileSecret
		common.TencentCaptchaEnabled = prevTencentEnabled
		common.TencentCaptchaAppId = prevAppID
		common.TencentCaptchaAppSecretKey = prevAppSecret
		common.TencentCaptchaSecretId = prevSecretID
		common.TencentCaptchaSecretKey = prevSecretKey
	})
}

func seedReadyTencentCaptcha() {
	common.TencentCaptchaEnabled = true
	common.TencentCaptchaAppId = "198765432"
	common.TencentCaptchaAppSecretKey = "app-secret-fixture"
	common.TencentCaptchaSecretId = "AKIDfixture"
	common.TencentCaptchaSecretKey = "sk-fixture"
}

func TestTencentCaptchaTC3SignatureFixedVector(t *testing.T) {
	body := []byte(`{"CaptchaType":9,"Ticket":"tk_1","UserIp":"203.0.113.88","Randstr":"@abc","CaptchaAppId":198765432,"AppSecretKey":"app-secret-fixture"}`)
	got := signTencentCaptchaRequest("AKIDfixture", "sk-fixture", "captcha.tencentcloudapi.com", body, 1794974400)
	require.Equal(t,
		"TC3-HMAC-SHA256 Credential=AKIDfixture/2026-11-18/captcha/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=660e3e006a6e7b45c7f0a863dc1cfefe79d433f2d7b88d806ff245eeb41ce432",
		got,
	)
}

func TestActiveCaptchaStatusRoutingAndReadiness(t *testing.T) {
	gin.SetMode(gin.TestMode)
	saveAndRestoreCaptchaGlobals(t)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("GLOBAL_SITE_HOSTS", "global.beefapi.com")

	common.TurnstileCheckEnabled = true
	common.TurnstileSiteKey = "cf-site-key"
	common.TurnstileSecretKey = "cf-secret-key"
	seedReadyTencentCaptcha()

	engine := gin.New()
	engine.Use(SiteContext())
	engine.GET("/status", func(c *gin.Context) {
		st := ActiveCaptchaStatus(c)
		c.JSON(http.StatusOK, gin.H{
			"provider":  st.Provider,
			"turnstile": st.TurnstileEnabled,
			"tencent":   st.TencentEnabled,
		})
	})

	for _, host := range []string{"beefapi.com", "enterprise.beefapi.com", "beeftv.app"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://"+host+"/status", nil)
		req.Host = host
		engine.ServeHTTP(rec, req)
		require.Contains(t, rec.Body.String(), `"provider":"turnstile_with_tencent_fallback"`, "host=%s", host)
		require.Contains(t, rec.Body.String(), `"turnstile":true`, "host=%s", host)
		require.Contains(t, rec.Body.String(), `"tencent":true`, "host=%s", host)
	}

	// Global host keeps Turnstile only when both are enabled...
	recGlobal := httptest.NewRecorder()
	reqGlobal := httptest.NewRequest(http.MethodGet, "https://global.beefapi.com/status", nil)
	reqGlobal.Host = "global.beefapi.com"
	engine.ServeHTTP(recGlobal, reqGlobal)
	require.Contains(t, recGlobal.Body.String(), `"provider":"turnstile"`)
	require.Contains(t, recGlobal.Body.String(), `"tencent":false`)

	// ...and never silently falls back to Tencent when Turnstile is disabled on global, while domestic uses Tencent alone.
	common.TurnstileCheckEnabled = false
	recDomesticTencentOnly := httptest.NewRecorder()
	reqDomesticTencentOnly := httptest.NewRequest(http.MethodGet, "https://beeftv.app/status", nil)
	reqDomesticTencentOnly.Host = "beeftv.app"
	engine.ServeHTTP(recDomesticTencentOnly, reqDomesticTencentOnly)
	require.Contains(t, recDomesticTencentOnly.Body.String(), `"provider":"tencent"`)
	require.Contains(t, recDomesticTencentOnly.Body.String(), `"turnstile":false`)
	require.Contains(t, recDomesticTencentOnly.Body.String(), `"tencent":true`)

	recGlobalOff := httptest.NewRecorder()
	reqGlobalOff := httptest.NewRequest(http.MethodGet, "https://global.beefapi.com/status", nil)
	reqGlobalOff.Host = "global.beefapi.com"
	engine.ServeHTTP(recGlobalOff, reqGlobalOff)
	require.Contains(t, recGlobalOff.Body.String(), `"provider":""`)
	require.Contains(t, recGlobalOff.Body.String(), `"tencent":false`)

	// Incomplete Tencent credentials do not advertise Tencent as ready.
	common.TencentCaptchaSecretKey = ""
	recIncomplete := httptest.NewRecorder()
	reqIncomplete := httptest.NewRequest(http.MethodGet, "https://beeftv.app/status", nil)
	reqIncomplete.Host = "beeftv.app"
	engine.ServeHTTP(recIncomplete, reqIncomplete)
	require.Contains(t, recIncomplete.Body.String(), `"tencent":false`)

	// Incomplete Turnstile site/secret key never advertises a broken Turnstile widget on global or domestic.
	seedReadyTencentCaptcha()
	common.TurnstileCheckEnabled = true
	common.TurnstileSiteKey = "   "
	common.TurnstileSecretKey = "cf-secret-key"
	recGlobalEmptySiteKey := httptest.NewRecorder()
	reqGlobalEmptySiteKey := httptest.NewRequest(http.MethodGet, "https://global.beefapi.com/status", nil)
	reqGlobalEmptySiteKey.Host = "global.beefapi.com"
	engine.ServeHTTP(recGlobalEmptySiteKey, reqGlobalEmptySiteKey)
	require.Contains(t, recGlobalEmptySiteKey.Body.String(), `"turnstile":false`)

	common.TurnstileSiteKey = "cf-site-key"
	common.TurnstileSecretKey = ""
	recDomesticEmptySecret := httptest.NewRecorder()
	reqDomesticEmptySecret := httptest.NewRequest(http.MethodGet, "https://beeftv.app/status", nil)
	reqDomesticEmptySecret.Host = "beeftv.app"
	engine.ServeHTTP(recDomesticEmptySecret, reqDomesticEmptySecret)
	require.Contains(t, recDomesticEmptySecret.Body.String(), `"provider":"tencent"`)
	require.Contains(t, recDomesticEmptySecret.Body.String(), `"turnstile":false`)
	require.Contains(t, recDomesticEmptySecret.Body.String(), `"tencent":true`)
}

func TestTencentCaptchaVerificationRequiresFreshTicketEveryRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	saveAndRestoreCaptchaGlobals(t)
	secret := strings.Repeat("d", 32)
	t.Setenv("BEEFTV_PROXY_SECRET", secret)

	transport := &recordingTencentCaptchaTransport{
		response: `{"Response":{"CaptchaCode":1,"CaptchaMsg":"OK","EvilLevel":0,"RequestId":"req-1"}}`,
	}
	http.DefaultClient = &http.Client{Transport: transport}
	seedReadyTencentCaptcha()

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("fixture-cookie-secret"))), SiteContext(), TurnstileCheck())
	engine.GET("/protected", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	// 1. Missing ticket returns captcha_required.
	recMissing := httptest.NewRecorder()
	reqMissing := httptest.NewRequest(http.MethodGet, "https://beeftv.app/protected", nil)
	reqMissing.Host = "beeftv.app"
	engine.ServeHTTP(recMissing, reqMissing)
	require.Contains(t, recMissing.Body.String(), `"code":"captcha_required"`)

	// 2. Valid ticket passes and forwards verified visitor IP.
	recOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/protected?captcha_ticket=tk_valid&captcha_randstr=@abc", nil)
	reqOK.Host = "enterprise.beefapi.com"
	reqOK.RemoteAddr = "198.51.100.10:443"
	reqOK.Header.Set("X-BeefTV-Proxy-Token", secret)
	reqOK.Header.Set("X-BeefTV-Client-IP", "203.0.113.88")
	reqOK.Header.Set("X-BeefTV-Forwarded-Host", "beeftv.app")
	engine.ServeHTTP(recOK, reqOK)
	require.Contains(t, recOK.Body.String(), `"success":true`)
	require.Contains(t, transport.lastBody, `"UserIp":"203.0.113.88"`)

	// 3. Replaying any response cookies without a fresh ticket MUST fail closed (no cookie pass replay).
	recReplay := httptest.NewRecorder()
	reqReplay := httptest.NewRequest(http.MethodGet, "https://beeftv.app/protected", nil)
	reqReplay.Host = "beeftv.app"
	for _, ck := range recOK.Result().Cookies() {
		reqReplay.AddCookie(ck)
	}
	engine.ServeHTTP(recReplay, reqReplay)
	require.Contains(t, recReplay.Body.String(), `"success":false`)
}

func TestTencentCaptchaRejectsBadStatusMissingEvilLevelAndBadCodes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	saveAndRestoreCaptchaGlobals(t)
	seedReadyTencentCaptcha()

	cases := []struct {
		status int
		body   string
	}{
		{http.StatusBadGateway, `{"Response":{"CaptchaCode":1,"EvilLevel":0}}`},
		{http.StatusOK, `{"Response":{"CaptchaCode":1,"CaptchaMsg":"OK"}}`},
		{http.StatusOK, `{"Response":{"CaptchaCode":1,"CaptchaMsg":"OK","EvilLevel":100,"RequestId":"req-evil"}}`},
		{http.StatusOK, `{"Response":{"CaptchaCode":21,"CaptchaMsg":"diff","EvilLevel":0,"RequestId":"req-trerror"}}`},
		{http.StatusOK, `{"Response":{"CaptchaCode":9,"CaptchaMsg":"ticket reused","EvilLevel":0,"RequestId":"req-reused"}}`},
	}

	for _, tc := range cases {
		transport := &recordingTencentCaptchaTransport{statusCode: tc.status, response: tc.body}
		http.DefaultClient = &http.Client{Transport: transport}

		engine := gin.New()
		engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("fixture-cookie-secret"))), SiteContext(), TurnstileCheck())
		engine.GET("/protected", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"success": true})
		})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://beefapi.com/protected?captcha_ticket=tk_bad&captcha_randstr=@xyz", nil)
		req.Host = "beefapi.com"
		engine.ServeHTTP(rec, req)
		require.Contains(t, rec.Body.String(), `"success":false`, "case=%+v", tc)
	}
}

type dualProviderMockTransport struct {
	cfCalls      int
	cfFail       bool
	tencentCalls int
}

func (t *dualProviderMockTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	_, _ = io.ReadAll(r.Body)
	var body string
	switch r.URL.Host {
	case "challenges.cloudflare.com":
		t.cfCalls++
		if t.cfFail {
			body = `{"success":false}`
		} else {
			body = `{"success":true}`
		}
	case "captcha.tencentcloudapi.com":
		t.tencentCalls++
		body = `{"Response":{"CaptchaCode":1,"CaptchaMsg":"OK","EvilLevel":0,"RequestId":"req-dual"}}`
	default:
		return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

func TestDualModeAcceptsTurnstilePrimaryAndTencentFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	saveAndRestoreCaptchaGlobals(t)

	common.TurnstileCheckEnabled = true
	common.TurnstileSiteKey = "cf-site-key"
	common.TurnstileSecretKey = "cf-secret-key"
	seedReadyTencentCaptcha()

	transport := &dualProviderMockTransport{}
	http.DefaultClient = &http.Client{Transport: transport}

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("fixture-cookie-secret"))), SiteContext(), TurnstileCheck())
	engine.GET("/protected", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	// 1. Empty params -> captcha_required.
	recEmpty := httptest.NewRecorder()
	reqEmpty := httptest.NewRequest(http.MethodGet, "https://beeftv.app/protected", nil)
	reqEmpty.Host = "beeftv.app"
	engine.ServeHTTP(recEmpty, reqEmpty)
	require.Contains(t, recEmpty.Body.String(), `"code":"captcha_required"`)
	require.Equal(t, 0, transport.cfCalls)
	require.Equal(t, 0, transport.tencentCalls)

	// 2. Cloudflare Turnstile primary token passes without calling Tencent.
	recCF := httptest.NewRecorder()
	reqCF := httptest.NewRequest(http.MethodGet, "https://beeftv.app/protected?turnstile=cf_tok_ok", nil)
	reqCF.Host = "beeftv.app"
	engine.ServeHTTP(recCF, reqCF)
	require.Contains(t, recCF.Body.String(), `"success":true`)
	require.Equal(t, 1, transport.cfCalls)
	require.Equal(t, 0, transport.tencentCalls)

	// 3. Tencent fallback ticket passes on a fresh session without calling Cloudflare.
	recTC := httptest.NewRecorder()
	reqTC := httptest.NewRequest(http.MethodGet, "https://beeftv.app/protected?captcha_ticket=tk_ok&captcha_randstr=@r1", nil)
	reqTC.Host = "beeftv.app"
	engine.ServeHTTP(recTC, reqTC)
	require.Contains(t, recTC.Body.String(), `"success":true`)
	require.Equal(t, 1, transport.cfCalls)
	require.Equal(t, 1, transport.tencentCalls)

	// 4. Valid Turnstile session cookie from step 2 short-circuits even if a later fallback ticket is invalid.
	transport.cfFail = true
	recWithTurnstileSession := httptest.NewRecorder()
	reqWithTurnstileSession := httptest.NewRequest(http.MethodGet, "https://beeftv.app/protected?captcha_ticket=tk_bad&captcha_randstr=@bad", nil)
	reqWithTurnstileSession.Host = "beeftv.app"
	for _, ck := range recCF.Result().Cookies() {
		reqWithTurnstileSession.AddCookie(ck)
	}
	engine.ServeHTTP(recWithTurnstileSession, reqWithTurnstileSession)
	require.Contains(t, recWithTurnstileSession.Body.String(), `"success":true`)
	require.Equal(t, 1, transport.tencentCalls)

	// 5. Server-side Turnstile failure on a fresh session returns machine-readable code="turnstile_failed" and Tencent retry succeeds.
	recCFFail := httptest.NewRecorder()
	reqCFFail := httptest.NewRequest(http.MethodGet, "https://beeftv.app/protected?turnstile=cf_expired", nil)
	reqCFFail.Host = "beeftv.app"
	engine.ServeHTTP(recCFFail, reqCFFail)
	require.Contains(t, recCFFail.Body.String(), `"code":"turnstile_failed"`)
	require.Equal(t, 2, transport.cfCalls)

	recTCRetry := httptest.NewRecorder()
	reqTCRetry := httptest.NewRequest(http.MethodGet, "https://beeftv.app/protected?captcha_ticket=tk_retry_ok&captcha_randstr=@r2", nil)
	reqTCRetry.Host = "beeftv.app"
	engine.ServeHTTP(recTCRetry, reqTCRetry)
	require.Contains(t, recTCRetry.Body.String(), `"success":true`)
	require.Equal(t, 2, transport.tencentCalls)

	// 6. Global site with TurnstileCheckEnabled=true but missing TurnstileSecretKey fails closed instead of bypassing captcha.
	common.TurnstileSecretKey = ""
	recGlobalMisconfigured := httptest.NewRecorder()
	reqGlobalMisconfigured := httptest.NewRequest(http.MethodGet, "https://global.beefapi.com/protected", nil)
	reqGlobalMisconfigured.Host = "global.beefapi.com"
	t.Setenv("GLOBAL_SITE_HOSTS", "global.beefapi.com")
	engine.ServeHTTP(recGlobalMisconfigured, reqGlobalMisconfigured)
	require.Contains(t, recGlobalMisconfigured.Body.String(), `"success":false`)
	require.Contains(t, recGlobalMisconfigured.Body.String(), `"code":"captcha_required"`)
}

func TestTurnstileVerifyRoutesThroughOverseasControlProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	saveAndRestoreCaptchaGlobals(t)

	prevVerifyURL := turnstileVerifyURL
	t.Cleanup(func() {
		turnstileVerifyURL = prevVerifyURL
	})

	common.TurnstileCheckEnabled = true
	common.TurnstileSiteKey = "cf-site-key"
	common.TurnstileSecretKey = "cf-secret-key"

	proxiedCalls := 0
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxiedCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer proxyServer.Close()

	t.Setenv("OVERSEAS_CONTROL_PROXY", proxyServer.URL)
	turnstileVerifyURL = "http://challenges.cloudflare.test/turnstile/v0/siteverify"

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("fixture-cookie-secret"))), SiteContext(), TurnstileCheck())
	engine.GET("/protected", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/protected?turnstile=cf_proxied_tok", nil)
	req.Host = "beeftv.cn"
	engine.ServeHTTP(rec, req)
	require.Contains(t, rec.Body.String(), `"success":true`)
	require.Equal(t, 1, proxiedCalls)
}
