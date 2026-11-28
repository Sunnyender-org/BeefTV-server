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

	router := gin.New()
	SetApiRouter(router)

	for i := 0; i < common.CriticalRateLimitNum+1; i++ {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, newDesktopAuthJSONRequest(http.MethodPost, "/api/oauth/device/code", `{
			"client_id":"beeftv-enterprise-v1",
			"client_version":"test",
			"hostname":"Ender-Mac",
			"scope":"inference"
		}`, "198.51.100.11:1000"))
		if i < common.CriticalRateLimitNum && recorder.Code != http.StatusOK {
			t.Fatalf("start %d expected 200 before limit, got %d: %s", i+1, recorder.Code, recorder.Body.String())
		}
		if i >= common.CriticalRateLimitNum && recorder.Code != http.StatusTooManyRequests {
			t.Fatalf("start %d expected 429 after critical limit, got %d: %s", i+1, recorder.Code, recorder.Body.String())
		}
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

	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable = true
		common.CriticalRateLimitEnable = false
		common.CriticalRateLimitNum = 20
		common.CriticalRateLimitDuration = 20 * 60
		system_setting.ServerAddress = "http://localhost:3000"
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
}
