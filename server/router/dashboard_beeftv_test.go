package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestDashboardBeefTVConnectionRequiresTokenAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	SetDashboardRouter(router)

	getRecorder := httptest.NewRecorder()
	router.ServeHTTP(getRecorder, httptest.NewRequest(http.MethodGet, "/v1/beeftv/connection", nil))
	if getRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("expected anonymous GET to be rejected, got %d: %s", getRecorder.Code, getRecorder.Body.String())
	}

	deleteRecorder := httptest.NewRecorder()
	router.ServeHTTP(deleteRecorder, httptest.NewRequest(http.MethodDelete, "/v1/beeftv/connection", nil))
	if deleteRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("expected anonymous DELETE to be rejected, got %d: %s", deleteRecorder.Code, deleteRecorder.Body.String())
	}

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/beeftv/topup/info"},
		{http.MethodGet, "/v1/beeftv/account/activity"},
		{http.MethodGet, "/v1/beeftv/topup/status?trade_no=WXT123"},
		{http.MethodPost, "/v1/beeftv/topup/checkout"},
		{http.MethodPost, "/v1/beeftv/topup/reconcile"},
		{http.MethodGet, "/v1/beeftv/membership"},
		{http.MethodGet, "/v1/beeftv/membership/orders/status?trade_no=WXM123"},
		{http.MethodPost, "/v1/beeftv/membership/orders/checkout"},
		{http.MethodPost, "/v1/beeftv/membership/orders/reconcile"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected anonymous %s %s to be rejected, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestEnterpriseBoundaryAdmitsBeefTVTopUpStatusRoutes(t *testing.T) {
	prevRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = prevRedis })
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test-session-secret"))))
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	SetApiRouter(r)
	SetDashboardRouter(r)

	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/v1/beeftv/topup/status?trade_no=WXT1234567890", http.StatusUnauthorized},
		{http.MethodGet, "/v1/beeftv/account/activity", http.StatusUnauthorized},
		{http.MethodPost, "/v1/beeftv/topup/status", http.StatusServiceUnavailable},
		{http.MethodGet, "/v1/beeftv/membership", http.StatusUnauthorized},
		{http.MethodPost, "/v1/beeftv/membership", http.StatusServiceUnavailable},
		{http.MethodGet, "/v1/beeftv/membership/orders/status?trade_no=WXM1234567890", http.StatusUnauthorized},
		{http.MethodPost, "/v1/beeftv/membership/orders/status", http.StatusServiceUnavailable},
		{http.MethodPost, "/v1/beeftv/membership/orders/checkout", http.StatusUnauthorized},
		{http.MethodPost, "/v1/beeftv/membership/orders/reconcile", http.StatusUnauthorized},
		{http.MethodGet, "/api/payments/enterprise/topup-launch/status?trade_no=WXT1234567890&exp=1&sig=00", http.StatusBadRequest},
		{http.MethodPost, "/api/payments/enterprise/topup-launch/status", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/payments/alipay/notify", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/payments/alipay/notify", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/payments/alipay/return", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/payments/alipay/return", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/payments/enterprise/alipay/checkout", http.StatusUnauthorized},
		{http.MethodPost, "/api/payments/enterprise/alipay/reconcile", http.StatusUnauthorized},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, "https://beeftv.cn"+tc.path, nil)
		req.Host = "beeftv.cn"
		r.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s through EnterpriseLocalBoundary = %d, want %d (body=%s)", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestDashboardBeefTVConnectionGetAndRevokeCurrentKeyOnly(t *testing.T) {
	db := setupDashboardBeefTVTestDB(t)
	seedDashboardBeefTVUser(t, db)
	seedDashboardBeefTVToken(t, db, 21, "beeftvconnectionkey")
	if err := db.Create(&model.DesktopAuthDevice{
		TokenId:        21,
		UserId:         1,
		DeviceCodeHash: "beeftv-connection-hash",
		UserCode:       "TVCN-CODE",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         service.SiteMarketEnterprise,
		Status:         model.DesktopAuthStatusConsumed,
		ExpiresTime:    common.GetTimestamp() + 60,
	}).Error; err != nil {
		t.Fatalf("failed to create BeefTV provenance: %v", err)
	}

	router := gin.New()
	SetDashboardRouter(router)
	getRecorder := httptest.NewRecorder()
	getRequest := httptest.NewRequest(http.MethodGet, "/v1/beeftv/connection", nil)
	getRequest.Host = "enterprise.beefapi.com"
	getRequest.Header.Set("Authorization", "Bearer sk-beeftvconnectionkey")
	router.ServeHTTP(getRecorder, getRequest)
	if getRecorder.Code != http.StatusOK {
		t.Fatalf("expected connection 200, got %d: %s", getRecorder.Code, getRecorder.Body.String())
	}
	if strings.Contains(getRecorder.Body.String(), "beeftvconnectionkey") {
		t.Fatalf("connection GET leaked raw key")
	}
	if !strings.Contains(getRecorder.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected connection GET Cache-Control no-store, got %q", getRecorder.Header().Get("Cache-Control"))
	}

	topupInfoRecorder := httptest.NewRecorder()
	topupInfoReq := httptest.NewRequest(http.MethodGet, "/v1/beeftv/topup/info", nil)
	topupInfoReq.Host = "enterprise.beefapi.com"
	topupInfoReq.Header.Set("Authorization", "Bearer sk-beeftvconnectionkey")
	router.ServeHTTP(topupInfoRecorder, topupInfoReq)
	if topupInfoRecorder.Code != http.StatusOK || !strings.Contains(topupInfoRecorder.Body.String(), `"balance_cny"`) {
		t.Fatalf("expected topup info 200 with balance_cny, got %d: %s", topupInfoRecorder.Code, topupInfoRecorder.Body.String())
	}
	if !strings.Contains(topupInfoRecorder.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected topup info Cache-Control no-store, got %q", topupInfoRecorder.Header().Get("Cache-Control"))
	}

	deleteRecorder := httptest.NewRecorder()
	deleteRequest := httptest.NewRequest(http.MethodDelete, "/v1/beeftv/connection", nil)
	deleteRequest.Host = "enterprise.beefapi.com"
	deleteRequest.Header.Set("Authorization", "Bearer sk-beeftvconnectionkey")
	router.ServeHTTP(deleteRecorder, deleteRequest)
	if deleteRecorder.Code != http.StatusNoContent {
		t.Fatalf("expected revoke 204, got %d: %s", deleteRecorder.Code, deleteRecorder.Body.String())
	}
	if err := db.First(&model.Token{}, 21).Error; err == nil {
		t.Fatalf("revoked BeefTV token still present")
	}
	var device model.DesktopAuthDevice
	if err := db.First(&device, "user_code = ?", "TVCN-CODE").Error; err != nil {
		t.Fatalf("revocation dropped provenance: %v", err)
	}
	if device.Status != model.DesktopAuthStatusConsumed {
		t.Fatalf("expected consumed provenance, got %s", device.Status)
	}
}

func TestDashboardBeefTVConnectionRejectsWrongToken(t *testing.T) {
	db := setupDashboardBeefTVTestDB(t)
	seedDashboardBeefTVUser(t, db)
	seedDashboardBeefTVToken(t, db, 21, "beeftvkeepkey")
	if err := db.Create(&model.Token{
		Id:             22,
		UserId:         1,
		Key:            "manualenterprisekey",
		Name:           "manual",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}).Error; err != nil {
		t.Fatalf("failed to create generic enterprise token: %v", err)
	}
	if err := db.Create(&model.DesktopAuthDevice{
		TokenId:        21,
		UserId:         1,
		DeviceCodeHash: "beeftv-keep-hash",
		UserCode:       "TVKP-CODE",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         service.SiteMarketEnterprise,
		Status:         model.DesktopAuthStatusConsumed,
		ExpiresTime:    common.GetTimestamp() + 60,
	}).Error; err != nil {
		t.Fatalf("failed to create BeefTV provenance: %v", err)
	}

	router := gin.New()
	SetDashboardRouter(router)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodDelete, "/v1/beeftv/connection", nil)
	request.Host = "enterprise.beefapi.com"
	request.Header.Set("Authorization", "Bearer sk-manualenterprisekey")
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "desktop_token_required") {
		t.Fatalf("expected generic key to be rejected, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if err := db.First(&model.Token{}, 21).Error; err != nil {
		t.Fatalf("wrong-token revoke deleted the BeefTV key: %v", err)
	}
	if err := db.First(&model.Token{}, 22).Error; err != nil {
		t.Fatalf("generic token was deleted: %v", err)
	}
}

func TestDashboardBeefTVTopUpReconcileRateLimit(t *testing.T) {
	db := setupDashboardBeefTVTestDB(t)
	if err := db.Create(&model.User{
		Id:          77,
		Username:    "reconcile-limit-user",
		DisplayName: "对账限流测试",
		Email:       "reconcile-limit@example.com",
		Password:    "password",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
	}).Error; err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	if err := db.Create(&model.Token{
		Id:             77,
		UserId:         77,
		Key:            "beeftvreconcilelimitkey",
		Name:           "BeefTV - Reconcile",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}).Error; err != nil {
		t.Fatalf("failed to create token: %v", err)
	}
	if err := db.Create(&model.DesktopAuthDevice{
		TokenId:        77,
		UserId:         77,
		DeviceCodeHash: "beeftv-reconcile-limit-hash",
		UserCode:       "TVRL-CODE",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         service.SiteMarketEnterprise,
		Status:         model.DesktopAuthStatusConsumed,
		ExpiresTime:    common.GetTimestamp() + 60,
	}).Error; err != nil {
		t.Fatalf("failed to create provenance: %v", err)
	}

	router := gin.New()
	prevGlobalLimit := common.GlobalApiRateLimitNum
	prevGlobalEnable := common.GlobalApiRateLimitEnable
	common.GlobalApiRateLimitEnable = true
	common.GlobalApiRateLimitNum = 2
	t.Cleanup(func() {
		common.GlobalApiRateLimitNum = prevGlobalLimit
		common.GlobalApiRateLimitEnable = prevGlobalEnable
	})
	SetDashboardRouter(router)

	// Reconcile is outside shared per-IP GlobalAPIRateLimit (set to 2 above) and
	// uses its dedicated per-user 20/60s limiter instead.
	for i := 1; i <= 20; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/beeftv/topup/reconcile", strings.NewReader(`{}`))
		req.Host = "enterprise.beefapi.com"
		req.Header.Set("Authorization", "Bearer sk-beeftvreconcilelimitkey")
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("call #%d unexpectedly hit 429 under desktop reconcile limiter: %s", i, rec.Body.String())
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("call #%d status = %d, want 400 (body=%s)", i, rec.Code, rec.Body.String())
		}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/beeftv/topup/reconcile", strings.NewReader(`{}`))
	req.Host = "enterprise.beefapi.com"
	req.Header.Set("Authorization", "Bearer sk-beeftvreconcilelimitkey")
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("call #21 status = %d, want 429 (body=%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-RateLimit-Policy"); got != "desktop-topup-reconcile" {
		t.Fatalf("X-RateLimit-Policy = %q, want desktop-topup-reconcile", got)
	}
}

func setupDashboardBeefTVTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if err := i18n.Init(); err != nil {
		t.Fatalf("failed to initialize i18n: %v", err)
	}
	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	previousServerAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.com"
	if err := ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"enterprise":1}`); err != nil {
		t.Fatalf("failed to seed group ratios: %v", err)
	}
	if err := setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组"}`); err != nil {
		t.Fatalf("failed to seed usable groups: %v", err)
	}

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite db: %v", err)
	}
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	model.DB = db
	model.LOG_DB = db
	if err := db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.Token{}, &model.DesktopAuthDevice{}); err != nil {
		t.Fatalf("failed to migrate BeefTV dashboard tables: %v", err)
	}
	t.Cleanup(func() {
		system_setting.ServerAddress = previousServerAddress
		_ = ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`)
		_ = setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","vip":"vip分组"}`)
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func seedDashboardBeefTVUser(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.Create(&model.User{
		Id:          1,
		Username:    "enterprise-user",
		DisplayName: "企业用户",
		Email:       "enterprise@example.com",
		Password:    "password",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
	}).Error; err != nil {
		t.Fatalf("failed to create BeefTV user: %v", err)
	}
}

func seedDashboardBeefTVToken(t *testing.T, db *gorm.DB, id int, key string) {
	t.Helper()
	if err := db.Create(&model.Token{
		Id:             id,
		UserId:         1,
		Key:            key,
		Name:           "BeefTV - MacBook",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}).Error; err != nil {
		t.Fatalf("failed to create BeefTV token: %v", err)
	}
}

func TestDashboardBeefTVCloudSyncRoutesRequireTokenAuthAndPassEnterpriseBoundary(t *testing.T) {
	db := setupDashboardBeefTVTestDB(t)
	if err := db.AutoMigrate(&model.CloudSyncBlob{}, &model.CloudSyncCanvas{}, &model.CloudSyncCanvasRevision{}); err != nil {
		t.Fatalf("failed to migrate cloud sync tables: %v", err)
	}
	seedDashboardBeefTVUser(t, db)
	seedDashboardBeefTVToken(t, db, 41, "beeftvsynckey")
	restoreStore := service.SetCloudSyncStoreForTest(nil, nil)
	t.Cleanup(restoreStore)

	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	SetDashboardRouter(r)

	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/beeftv/sync/status"},
		{http.MethodPost, "/v1/beeftv/sync/blobs/presign-upload"},
		{http.MethodPost, "/v1/beeftv/sync/blobs/confirm"},
		{http.MethodPost, "/v1/beeftv/sync/blobs/presign-download"},
		{http.MethodGet, "/v1/beeftv/sync/canvases"},
		{http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1"},
		{http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1"},
		{http.MethodDelete, "/v1/beeftv/sync/canvases/canvas_1"},
		{http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/revisions"},
		{http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/revisions/1"},
		{http.MethodPost, "/v1/beeftv/sync/trash/purge"},
		{http.MethodGet, "/v1/beeftv/sync/preferences"},
		{http.MethodPut, "/v1/beeftv/sync/preferences"},
		{http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/sessions"},
		{http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1/sessions/sess_1"},
		{http.MethodDelete, "/v1/beeftv/sync/canvases/canvas_1/sessions/sess_1"},
	}

	// Anonymous callers pass EnterpriseLocalBoundary, receive Cache-Control: no-store, and are rejected with 401 by TokenAuth.
	for _, tc := range routes {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, "https://beeftv.cn"+tc.path, nil)
		req.Host = "beeftv.cn"
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s %s = %d, want 401 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("anonymous %s %s Cache-Control = %q, want no-store", tc.method, tc.path, got)
		}
	}

	// Authenticated status call on enterprise host reaches controller and returns 200 with enabled: false when disabled.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/beeftv/sync/status", nil)
	req.Host = "beeftv.cn"
	req.Header.Set("Authorization", "Bearer sk-beeftvsynckey")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("authenticated GET /v1/beeftv/sync/status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("authenticated GET /v1/beeftv/sync/status Cache-Control = %q, want no-store", got)
	}

	// Domestic host with domestic token must be rejected with 403 by RequireEnterpriseSite.
	if err := db.Create(&model.Token{
		Id:             42,
		UserId:         1,
		Key:            "domesticsynckey",
		Name:           "Domestic Key",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          "default",
		SiteScope:      model.WalletMarketDomestic,
	}).Error; err != nil {
		t.Fatalf("failed to create domestic token: %v", err)
	}
	domRec := httptest.NewRecorder()
	domReq := httptest.NewRequest(http.MethodGet, "https://beefapi.com/v1/beeftv/sync/status", nil)
	domReq.Host = "beefapi.com"
	domReq.Header.Set("Authorization", "Bearer sk-domesticsynckey")
	r.ServeHTTP(domRec, domReq)
	if domRec.Code != http.StatusForbidden {
		t.Fatalf("domestic host GET /v1/beeftv/sync/status = %d, want 403 (body=%s)", domRec.Code, domRec.Body.String())
	}
}

func TestCloudSyncEveryRegisteredRoutePassesEnterpriseBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary(), func(c *gin.Context) {
		c.AbortWithStatus(http.StatusNoContent)
	})
	SetDashboardRouter(r)

	count := 0
	for _, route := range r.Routes() {
		if !strings.HasPrefix(route.Path, "/v1/beeftv/sync/") {
			continue
		}
		path := strings.ReplaceAll(route.Path, ":canvas_id", "canvas_fixture")
		path = strings.ReplaceAll(path, ":rev", "1")
		path = strings.ReplaceAll(path, ":session_id", "durable:11111111-1111-1111-1111-111111111111")
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(route.Method, "https://beeftv.cn"+path, nil)
		req.Host = "beeftv.cn"
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("registered sync route %s %s blocked by EnterpriseLocalBoundary: status=%d body=%s", route.Method, route.Path, rec.Code, rec.Body.String())
		}
		count++
	}
	if count != 17 {
		t.Fatalf("expected 17 registered /v1/beeftv/sync/ routes, got %d", count)
	}
}

func TestBeefTVCloudSyncIngressRateLimitSetsPolicyHeaderBeforeAbort(t *testing.T) {
	prevRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = prevRedis })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/v1/beeftv/sync/status", middleware.BeefTVCloudSyncIngressRateLimitWithBudget(1, 60), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	first := httptest.NewRecorder()
	firstReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/beeftv/sync/status", nil)
	firstReq.RemoteAddr = "198.51.100.77:12345"
	r.ServeHTTP(first, firstReq)
	if first.Code != http.StatusOK {
		t.Fatalf("first ingress request = %d, want 200", first.Code)
	}

	second := httptest.NewRecorder()
	secondReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/beeftv/sync/status", nil)
	secondReq.RemoteAddr = "198.51.100.77:12346"
	r.ServeHTTP(second, secondReq)
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second ingress request = %d, want 429", second.Code)
	}
	if got := second.Header().Get("X-RateLimit-Policy"); got != "beeftv-cloud-sync-ingress" {
		t.Fatalf("X-RateLimit-Policy = %q, want beeftv-cloud-sync-ingress", got)
	}
	if got := second.Header().Get("Retry-After"); got == "" {
		t.Fatalf("expected Retry-After header on 429")
	}
}

func TestDesktopBeefTVMembershipReconcileUsesEpayRateLimitAndIsolatesStatus(t *testing.T) {
	db := setupDashboardBeefTVTestDB(t)
	if err := db.AutoMigrate(&model.BeefTVMembershipOrder{}); err != nil {
		t.Fatalf("failed to migrate membership order table: %v", err)
	}
	// Use a unique user ID to isolate in-memory rate-limit buckets from other tests.
	if err := db.Create(&model.User{
		Id:          9012,
		Username:    "mem-rl-user",
		DisplayName: "会员限流测试",
		Email:       "mem-rl@example.com",
		Password:    "password",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
	}).Error; err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	if err := db.Create(&model.Token{
		Id:             9012,
		UserId:         9012,
		Key:            "beeftvmemreconcilelimitkey",
		Name:           "BeefTV - MacBook",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}).Error; err != nil {
		t.Fatalf("failed to create token: %v", err)
	}
	if err := db.Create(&model.DesktopAuthDevice{
		TokenId:        9012,
		UserId:         9012,
		DeviceCodeHash: "mem-rl-device-hash",
		UserCode:       "MEMR-9012",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         "enterprise",
		Status:         model.DesktopAuthStatusConsumed,
		ExpiresTime:    common.GetTimestamp() + 600,
	}).Error; err != nil {
		t.Fatalf("failed to create desktop device: %v", err)
	}

	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	SetDashboardRouter(r)

	// 1st reconcile request passes EpayReconcileRateLimit (1/20s) and hits handler validation (400 missing trade_no).
	firstRec := httptest.NewRecorder()
	firstReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/beeftv/membership/orders/reconcile", strings.NewReader(`{}`))
	firstReq.Host = "beeftv.cn"
	firstReq.Header.Set("Authorization", "Bearer sk-beeftvmemreconcilelimitkey")
	firstReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(firstRec, firstReq)
	if firstRec.Code != http.StatusBadRequest {
		t.Fatalf("1st desktop membership reconcile = %d, want 400 (body=%s)", firstRec.Code, firstRec.Body.String())
	}

	// Immediate 2nd reconcile request must be throttled with 429 by EpayReconcileRateLimit (1 req / 20s).
	secondRec := httptest.NewRecorder()
	secondReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/beeftv/membership/orders/reconcile", strings.NewReader(`{}`))
	secondReq.Host = "beeftv.cn"
	secondReq.Header.Set("Authorization", "Bearer sk-beeftvmemreconcilelimitkey")
	secondReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(secondRec, secondReq)
	if secondRec.Code != http.StatusTooManyRequests {
		t.Fatalf("2nd desktop membership reconcile = %d, want 429 (body=%s)", secondRec.Code, secondRec.Body.String())
	}

	// Read-only status polling uses DesktopTopUpStatusRateLimit and remains completely unaffected.
	statusRec := httptest.NewRecorder()
	statusReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/beeftv/membership/orders/status?trade_no=WXMNOTFOUND", nil)
	statusReq.Host = "beeftv.cn"
	statusReq.Header.Set("Authorization", "Bearer sk-beeftvmemreconcilelimitkey")
	r.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusNotFound {
		t.Fatalf("desktop membership status after reconcile 429 = %d, want 404 (body=%s)", statusRec.Code, statusRec.Body.String())
	}
}
