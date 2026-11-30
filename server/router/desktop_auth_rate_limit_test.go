package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestDesktopAuthTokenPollDoesNotUseCriticalRateLimit(t *testing.T) {
	setupDesktopAuthRouterTestDB(t)

	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 2
	common.CriticalRateLimitDuration = 20 * 60

	router := gin.New()
	SetApiRouter(router)

	start := httptest.NewRecorder()
	router.ServeHTTP(start, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/code", `{
		"client_id":"beeftv-enterprise-v1",
		"client_version":"test",
		"hostname":"Ender-Mac",
		"scope":"inference"
	}`, "198.51.100.10:1000"))
	if start.Code != http.StatusOK {
		t.Fatalf("expected start 200, got %d: %s", start.Code, start.Body.String())
	}
	startResponse := struct {
		DeviceCode string `json:"device_code"`
	}{}
	if err := common.Unmarshal(start.Body.Bytes(), &startResponse); err != nil {
		t.Fatalf("failed to decode start response: %v", err)
	}
	if startResponse.DeviceCode == "" {
		t.Fatalf("missing device code in response: %s", start.Body.String())
	}

	for i := 0; i < common.CriticalRateLimitNum+2; i++ {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/token", `{
			"client_id":"beeftv-enterprise-v1",
			"device_code":"`+startResponse.DeviceCode+`"
		}`, "198.51.100.10:1000"))
		response := struct {
			Error string `json:"error"`
		}{}
		if err := common.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("failed to decode poll %d response: %v", i+1, err)
		}
		if recorder.Code == http.StatusTooManyRequests {
			t.Fatalf("poll %d hit critical rate limit: %s", i+1, recorder.Body.String())
		}
		if recorder.Code != http.StatusBadRequest || (response.Error != "authorization_pending" && response.Error != "slow_down") {
			t.Fatalf("poll %d expected authorization_pending or slow_down 400, got %d: %s", i+1, recorder.Code, recorder.Body.String())
		}
	}
}

func TestDesktopAuthCodeRetainsCriticalRateLimit(t *testing.T) {
	setupDesktopAuthRouterTestDB(t)

	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 2
	common.CriticalRateLimitDuration = 20 * 60
	common.TurnstileCheckEnabled = false

	router := gin.New()
	SetApiRouter(router)

	const codeIP = "198.51.100.11:1000"
	for i := 0; i < common.CriticalRateLimitNum+1; i++ {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/code", `{
			"client_id":"beeftv-enterprise-v1",
			"client_version":"test",
			"hostname":"Ender-Mac",
			"scope":"inference"
		}`, codeIP))
		if i < common.CriticalRateLimitNum && recorder.Code != http.StatusOK {
			t.Fatalf("start %d expected 200 before limit, got %d: %s", i+1, recorder.Code, recorder.Body.String())
		}
		if i >= common.CriticalRateLimitNum {
			if recorder.Code != http.StatusTooManyRequests {
				t.Fatalf("start %d expected 429 after desktop-auth-code limit, got %d: %s", i+1, recorder.Code, recorder.Body.String())
			}
			if got := recorder.Header().Get("X-RateLimit-Policy"); got != "desktop-auth-code" {
				t.Fatalf("expected X-RateLimit-Policy desktop-auth-code, got %q", got)
			}
		}
	}

	// Exhausting /oauth/device/code must not block login on the same IP.
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, newDesktopAuthJSONRequest(http.MethodPost, "/api/user/login", `{
		"username":"nobody@example.com",
		"password":"wrong-password"
	}`, codeIP))
	if loginRec.Code == http.StatusTooManyRequests {
		t.Fatalf("expected /api/user/login to stay isolated from /device/code rate limit, got 429")
	}
}

func TestUpdateSelfUsesAuthenticatedCriticalRateLimit(t *testing.T) {
	setupDesktopAuthRouterTestDB(t)

	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 2
	common.CriticalRateLimitDuration = 20 * 60

	user := model.User{
		Username: "profile-limit",
		Password: "password",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	if err := model.DB.Create(&user).Error; err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	router := gin.New()
	store := cookie.NewStore([]byte("profile-rate-limit-secret"))
	router.Use(sessions.Sessions("session", store))
	router.GET("/set-session", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("id", user.Id)
		session.Set("username", user.Username)
		session.Set("role", user.Role)
		session.Set("status", user.Status)
		session.Set("group", user.Group)
		if err := session.Save(); err != nil {
			t.Fatalf("failed to save session: %v", err)
		}
		c.Status(http.StatusNoContent)
	})
	SetApiRouter(router)

	loginRecorder := httptest.NewRecorder()
	router.ServeHTTP(loginRecorder, httptest.NewRequest(http.MethodGet, "/set-session", nil))
	if loginRecorder.Code != http.StatusNoContent {
		t.Fatalf("set-session expected 204, got %d: %s", loginRecorder.Code, loginRecorder.Body.String())
	}

	cookies := loginRecorder.Result().Cookies()
	for i := 0; i < common.CriticalRateLimitNum+1; i++ {
		recorder := httptest.NewRecorder()
		request := newDesktopAuthJSONRequest(http.MethodPut, "/api/user/self", `{"language":"en"}`, "198.51.100."+strconv.Itoa(10+i)+":1000")
		request.Header.Set("New-Api-User", strconv.Itoa(user.Id))
		for _, sessionCookie := range cookies {
			request.AddCookie(sessionCookie)
		}
		router.ServeHTTP(recorder, request)

		if i < common.CriticalRateLimitNum && recorder.Code != http.StatusOK {
			t.Fatalf("update %d expected 200 before limit, got %d: %s", i+1, recorder.Code, recorder.Body.String())
		}
		if i >= common.CriticalRateLimitNum && recorder.Code != http.StatusTooManyRequests {
			t.Fatalf("update %d expected 429 after per-user limit, got %d: %s", i+1, recorder.Code, recorder.Body.String())
		}
	}
}

func TestDesktopAuthSessionCompleteAndCancelIsolatedFromCriticalRateLimit(t *testing.T) {
	setupDesktopAuthRouterTestDB(t)

	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 2
	common.CriticalRateLimitDuration = 20 * 60
	common.TurnstileCheckEnabled = false

	user := model.User{
		Id:       201,
		Username: "desktop-auth-isolated",
		Password: "password",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	if err := model.DB.Create(&user).Error; err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	router, cookies := newDesktopAuthAuthenticatedRouter(t, &user)

	const limitedIP = "198.51.100.20:1000"
	const helperIP = "198.51.100.21:1000"

	// Exhaust the IP's login/register CT bucket first.
	for i := 0; i < common.CriticalRateLimitNum; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, newDesktopAuthJSONRequest(http.MethodPost, "/api/user/login", `{
			"username":"nobody@example.com",
			"password":"wrong-password"
		}`, limitedIP))
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("login %d hit 429 prematurely", i+1)
		}
	}
	blockedLogin := httptest.NewRecorder()
	router.ServeHTTP(blockedLogin, newDesktopAuthJSONRequest(http.MethodPost, "/api/user/login", `{
		"username":"nobody@example.com",
		"password":"wrong-password"
	}`, limitedIP))
	if blockedLogin.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 3rd /api/user/login from exhausted IP to hit 429, got %d: %s", blockedLogin.Code, blockedLogin.Body.String())
	}

	// Starting, approving, completing, cancelling, and denying desktop auth must
	// all stay isolated from the exhausted login/register CT bucket.
	device1 := startDesktopAuthForTest(t, router, limitedIP)
	device2 := startDesktopAuthForTest(t, router, limitedIP)

	approveReq := newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/session", `{"user_code":"`+device1.UserCode+`"}`, limitedIP)
	attachSessionCookies(approveReq, cookies, user.Id)
	approveRec := httptest.NewRecorder()
	router.ServeHTTP(approveRec, approveReq)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("expected /device/session approve 200 even when IP CT is exhausted, got %d: %s", approveRec.Code, approveRec.Body.String())
	}

	completeRec := httptest.NewRecorder()
	router.ServeHTTP(completeRec, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/complete", `{
		"client_id":"beeftv-enterprise-v1",
		"device_code":"`+device1.DeviceCode+`"
	}`, limitedIP))
	if completeRec.Code != http.StatusOK {
		t.Fatalf("expected /device/complete 200 even when IP CT is exhausted, got %d: %s", completeRec.Code, completeRec.Body.String())
	}

	cancelRec := httptest.NewRecorder()
	router.ServeHTTP(cancelRec, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/cancel", `{
		"client_id":"beeftv-enterprise-v1",
		"device_code":"`+device2.DeviceCode+`"
	}`, limitedIP))
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("expected /device/cancel 200 even when IP CT is exhausted, got %d: %s", cancelRec.Code, cancelRec.Body.String())
	}

	device3 := startDesktopAuthForTest(t, router, helperIP)
	denyReq := newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/session/deny", `{"user_code":"`+device3.UserCode+`"}`, limitedIP)
	attachSessionCookies(denyReq, cookies, user.Id)
	denyRec := httptest.NewRecorder()
	router.ServeHTTP(denyRec, denyReq)
	if denyRec.Code != http.StatusOK {
		t.Fatalf("expected /device/session/deny 200 even when IP CT is exhausted, got %d: %s", denyRec.Code, denyRec.Body.String())
	}
}

func TestDesktopAuthLifecycleAndSessionRetainOwnRateLimits(t *testing.T) {
	setupDesktopAuthRouterTestDB(t)

	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 2
	common.CriticalRateLimitDuration = 20 * 60

	user := model.User{
		Id:       202,
		Username: "desktop-auth-own-limits",
		Password: "password",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	if err := model.DB.Create(&user).Error; err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	router, cookies := newDesktopAuthAuthenticatedRouter(t, &user)

	const lifecycleIP = "198.51.100.22:1000"
	for i := 0; i < 61; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/complete", `{
			"client_id":"beeftv-enterprise-v1",
			"device_code":"missing-device-code"
		}`, lifecycleIP))
		if i < 60 && rec.Code == http.StatusTooManyRequests {
			t.Fatalf("lifecycle call %d hit 429 prematurely", i+1)
		}
		if i == 60 {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("lifecycle call 61 expected 429, got %d: %s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("X-RateLimit-Policy"); got != "desktop-auth-lifecycle" {
				t.Fatalf("expected X-RateLimit-Policy desktop-auth-lifecycle, got %q", got)
			}
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("expected Retry-After header on 429")
			}
		}
	}

	// Cancel shares the same DAL bucket and must also hit 429 once exhausted.
	cancelBlocked := httptest.NewRecorder()
	router.ServeHTTP(cancelBlocked, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/cancel", `{
		"client_id":"beeftv-enterprise-v1",
		"device_code":"missing-device-code"
	}`, lifecycleIP))
	if cancelBlocked.Code != http.StatusTooManyRequests || cancelBlocked.Header().Get("X-RateLimit-Policy") != "desktop-auth-lifecycle" {
		t.Fatalf("expected /device/cancel to share desktop-auth-lifecycle 429, got %d policy=%q", cancelBlocked.Code, cancelBlocked.Header().Get("X-RateLimit-Policy"))
	}

	// Exhausting DAL must not consume the IP's DAC or CT buckets.
	_ = startDesktopAuthForTest(t, router, lifecycleIP)
	common.TurnstileCheckEnabled = false
	loginAfterDAL := httptest.NewRecorder()
	router.ServeHTTP(loginAfterDAL, newDesktopAuthJSONRequest(http.MethodPost, "/api/user/login", `{
		"username":"nobody@example.com",
		"password":"wrong-password"
	}`, lifecycleIP))
	if loginAfterDAL.Code == http.StatusTooManyRequests {
		t.Fatalf("expected /api/user/login to stay isolated after exhausting DAL, got 429")
	}

	// Per-user session approve/deny retains its own 20/min ceiling.
	for i := 0; i < 21; i++ {
		req := newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/session", `{"user_code":"MISSING-CODE"}`, "198.51.100."+strconv.Itoa(40+i)+":1000")
		attachSessionCookies(req, cookies, user.Id)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if i < 20 && rec.Code == http.StatusTooManyRequests {
			t.Fatalf("session call %d hit 429 prematurely", i+1)
		}
		if i == 20 {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("session call 21 expected 429, got %d: %s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("X-RateLimit-Policy"); got != "desktop-auth-session" {
				t.Fatalf("expected X-RateLimit-Policy desktop-auth-session, got %q", got)
			}
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("expected Retry-After header on 429")
			}
		}
	}

	// Deny shares the same per-user DAS bucket and must also hit 429.
	denyBlockedReq := newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/session/deny", `{"user_code":"MISSING-CODE"}`, "198.51.100.99:1000")
	attachSessionCookies(denyBlockedReq, cookies, user.Id)
	denyBlockedRec := httptest.NewRecorder()
	router.ServeHTTP(denyBlockedRec, denyBlockedReq)
	if denyBlockedRec.Code != http.StatusTooManyRequests || denyBlockedRec.Header().Get("X-RateLimit-Policy") != "desktop-auth-session" {
		t.Fatalf("expected /device/session/deny to share desktop-auth-session 429, got %d policy=%q", denyBlockedRec.Code, denyBlockedRec.Header().Get("X-RateLimit-Policy"))
	}
}

type desktopAuthStartPayload struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
}

func startDesktopAuthForTest(t *testing.T, router *gin.Engine, remoteAddr string) desktopAuthStartPayload {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/code", `{
		"client_id":"beeftv-enterprise-v1",
		"client_version":"test",
		"hostname":"Ender-Mac",
		"scope":"inference"
	}`, remoteAddr))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected start 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var payload desktopAuthStartPayload
	if err := common.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode start response: %v", err)
	}
	if payload.DeviceCode == "" || payload.UserCode == "" {
		t.Fatalf("missing device_code or user_code: %s", rec.Body.String())
	}
	return payload
}

func newDesktopAuthAuthenticatedRouter(t *testing.T, user *model.User) (*gin.Engine, []*http.Cookie) {
	t.Helper()
	router := gin.New()
	store := cookie.NewStore([]byte("desktop-auth-rate-limit-secret"))
	router.Use(sessions.Sessions("session", store))
	router.GET("/set-session", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("id", user.Id)
		session.Set("username", user.Username)
		session.Set("role", user.Role)
		session.Set("status", user.Status)
		session.Set("group", user.Group)
		if err := session.Save(); err != nil {
			t.Fatalf("failed to save session: %v", err)
		}
		c.Status(http.StatusNoContent)
	})
	SetApiRouter(router)

	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, httptest.NewRequest(http.MethodGet, "/set-session", nil))
	if loginRec.Code != http.StatusNoContent {
		t.Fatalf("set-session expected 204, got %d: %s", loginRec.Code, loginRec.Body.String())
	}
	return router, loginRec.Result().Cookies()
}

func attachSessionCookies(req *http.Request, cookies []*http.Cookie, userId int) {
	req.Header.Set("New-Api-User", strconv.Itoa(userId))
	for _, sessionCookie := range cookies {
		req.AddCookie(sessionCookie)
	}
}

func newDesktopAuthJSONRequest(method string, target string, body string, remoteAddr string) *http.Request {
	if strings.HasPrefix(target, "/") {
		target = "https://beeftv.app" + target
	}
	request := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = remoteAddr
	return request
}

func setupDesktopAuthRouterTestDB(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	system_setting.ServerAddress = ""

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite db: %v", err)
	}
	model.DB = db
	model.LOG_DB = db
	if err := db.AutoMigrate(&model.User{}, &model.Token{}, &model.DesktopAuthDevice{}); err != nil {
		t.Fatalf("failed to migrate desktop auth tables: %v", err)
	}

	prevTurnstileEnabled := common.TurnstileCheckEnabled
	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable = true
		common.CriticalRateLimitEnable = false
		common.CriticalRateLimitNum = 20
		common.CriticalRateLimitDuration = 20 * 60
		common.TurnstileCheckEnabled = prevTurnstileEnabled
		system_setting.ServerAddress = "http://localhost:3000"
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
}
