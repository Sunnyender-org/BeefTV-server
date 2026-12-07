package controller

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type googleCollisionProvider struct{}
type fakeOAuthSession struct{}

func (p googleCollisionProvider) GetName() string { return "Google" }
func (p googleCollisionProvider) IsEnabled() bool { return true }
func (p googleCollisionProvider) ExchangeToken(context.Context, string, *gin.Context) (*oauth.OAuthToken, error) {
	return nil, nil
}
func (p googleCollisionProvider) GetUserInfo(context.Context, *oauth.OAuthToken) (*oauth.OAuthUser, error) {
	return nil, nil
}
func (p googleCollisionProvider) IsUserIDTaken(string) bool { return false }
func (p googleCollisionProvider) FillUserByProviderID(*model.User, string) error {
	return nil
}
func (p googleCollisionProvider) SetProviderUserID(user *model.User, providerUserID string) {
	user.GoogleId = providerUserID
}
func (p googleCollisionProvider) GetProviderPrefix() string { return "google_" }

func (s fakeOAuthSession) Get(key interface{}) interface{}            { return nil }
func (s fakeOAuthSession) Set(key interface{}, val interface{})       {}
func (s fakeOAuthSession) Delete(key interface{})                     {}
func (s fakeOAuthSession) Clear()                                     {}
func (s fakeOAuthSession) AddFlash(value interface{}, vars ...string) {}
func (s fakeOAuthSession) Flashes(vars ...string) []interface{}       { return nil }
func (s fakeOAuthSession) Options(options sessions.Options)           {}
func (s fakeOAuthSession) Save() error                                { return nil }
func (s fakeOAuthSession) ID() string                                 { return "" }

func TestFindOrCreateOAuthUserRejectsGoogleEmailCollision(t *testing.T) {
	prevDB := model.DB
	prevRegisterEnabled := common.RegisterEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	model.DB = db
	common.RegisterEnabled = true
	t.Cleanup(func() {
		model.DB = prevDB
		common.RegisterEnabled = prevRegisterEnabled
	})

	if err := model.DB.AutoMigrate(&model.User{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}); err != nil {
		t.Fatalf("migrate user: %v", err)
	}
	if err := model.DB.Create(&model.User{
		Username: "email_user",
		Password: "password",
		Email:    "user@gmail.com",
	}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	_, err = findOrCreateOAuthUser(&gin.Context{}, googleCollisionProvider{}, &oauth.OAuthUser{
		ProviderUserID: "google-sub-123",
		Email:          "user@gmail.com",
	}, nil)
	if _, ok := err.(*OAuthEmailAlreadyExistsError); !ok {
		t.Fatalf("expected OAuthEmailAlreadyExistsError, got %#v", err)
	}
}

func TestFindOrCreateOAuthUserAppliesRegisterDefaultGroup(t *testing.T) {
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevRegisterEnabled := common.RegisterEnabled
	prevRegisterDefaultGroup := common.RegisterDefaultGroup
	prevRegisterIPLimitEnabled := common.RegisterIPLimitEnabled
	prevQuotaForNewUser := common.QuotaForNewUser
	prevRedisEnabled := common.RedisEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	model.DB = db
	model.LOG_DB = db
	common.RegisterEnabled = true
	common.RegisterDefaultGroup = "gpt-plus"
	common.RegisterIPLimitEnabled = false
	common.QuotaForNewUser = 0
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.RegisterEnabled = prevRegisterEnabled
		common.RegisterDefaultGroup = prevRegisterDefaultGroup
		common.RegisterIPLimitEnabled = prevRegisterIPLimitEnabled
		common.QuotaForNewUser = prevQuotaForNewUser
		common.RedisEnabled = prevRedisEnabled
	})

	if err := model.DB.AutoMigrate(&model.User{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}); err != nil {
		t.Fatalf("migrate user: %v", err)
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "/oauth/google", nil)

	user, err := findOrCreateOAuthUser(ctx, googleCollisionProvider{}, &oauth.OAuthUser{
		ProviderUserID: "google-sub-456",
		Email:          "new-user@gmail.com",
	}, fakeOAuthSession{})
	if err != nil {
		t.Fatalf("findOrCreateOAuthUser: %v", err)
	}
	if user.Group != "gpt-plus" {
		t.Fatalf("expected returned user group gpt-plus, got %q", user.Group)
	}

	var stored model.User
	if err := model.DB.First(&stored, user.Id).Error; err != nil {
		t.Fatalf("load stored user: %v", err)
	}
	if stored.Group != "gpt-plus" {
		t.Fatalf("expected stored user group gpt-plus, got %q", stored.Group)
	}
}

func TestFindOrCreateOAuthUserUsesGlobalGroupForGlobalHost(t *testing.T) {
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevRegisterEnabled := common.RegisterEnabled
	prevRegisterDefaultGroup := common.RegisterDefaultGroup
	prevRegisterIPLimitEnabled := common.RegisterIPLimitEnabled
	prevQuotaForNewUser := common.QuotaForNewUser
	prevRedisEnabled := common.RedisEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	model.DB = db
	model.LOG_DB = db
	common.RegisterEnabled = true
	common.RegisterDefaultGroup = "gpt-plus"
	common.RegisterIPLimitEnabled = false
	common.QuotaForNewUser = 0
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.RegisterEnabled = prevRegisterEnabled
		common.RegisterDefaultGroup = prevRegisterDefaultGroup
		common.RegisterIPLimitEnabled = prevRegisterIPLimitEnabled
		common.QuotaForNewUser = prevQuotaForNewUser
		common.RedisEnabled = prevRedisEnabled
	})

	if err := model.DB.AutoMigrate(&model.User{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}); err != nil {
		t.Fatalf("migrate user: %v", err)
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "https://global.beefapi.com/oauth/google", nil)

	user, err := findOrCreateOAuthUser(ctx, googleCollisionProvider{}, &oauth.OAuthUser{
		ProviderUserID: "google-sub-global",
		Email:          "global-user@gmail.com",
	}, fakeOAuthSession{})
	if err != nil {
		t.Fatalf("findOrCreateOAuthUser: %v", err)
	}
	if user.Group != service.GlobalUserGroup {
		t.Fatalf("expected returned user group %q, got %q", service.GlobalUserGroup, user.Group)
	}

	var stored model.User
	if err := model.DB.First(&stored, user.Id).Error; err != nil {
		t.Fatalf("load stored user: %v", err)
	}
	if stored.Group != service.GlobalUserGroup {
		t.Fatalf("expected stored user group %q, got %q", service.GlobalUserGroup, stored.Group)
	}
}

func TestGetStatusSelectsBeefTVGoogleClientIDOnlyWhenFullyConfigured(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousGoogle := *system_setting.GetGoogleSettings()
	t.Cleanup(func() {
		*system_setting.GetGoogleSettings() = previousGoogle
	})

	callStatus := func(host string) map[string]any {
		recorder := httptest.NewRecorder()
		engine := gin.New()
		engine.Use(middleware.SiteContext())
		engine.GET("/api/status", GetStatus)
		req := httptest.NewRequest("GET", "https://"+host+"/api/status", nil)
		req.Host = host
		engine.ServeHTTP(recorder, req)
		if recorder.Code != 200 {
			t.Fatalf("GET /api/status on %s returned %d: %s", host, recorder.Code, recorder.Body.String())
		}
		var envelope struct {
			Data map[string]any `json:"data"`
		}
		if err := common.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("unmarshal status on %s: %v", host, err)
		}
		return envelope.Data
	}

	// Half-configured BeefTV Google OAuth falls back to default ClientId.
	*system_setting.GetGoogleSettings() = system_setting.GoogleSettings{
		Enabled:            true,
		ClientId:           "beefapi-client-id",
		ClientSecret:       "beefapi-client-secret",
		BeefTVClientId:     "beeftv-client-id",
		BeefTVClientSecret: "",
	}
	if got := callStatus("beeftv.cn")["google_client_id"]; got != "beefapi-client-id" {
		t.Fatalf("expected fallback client_id on beeftv.cn when secret missing, got %#v", got)
	}

	// Fully configured BeefTV Google OAuth serves BeefTVClientId on both beeftv.cn and beeftv.app.
	system_setting.GetGoogleSettings().BeefTVClientSecret = "beeftv-client-secret"
	for _, host := range []string{"beeftv.cn", "beeftv.app"} {
		st := callStatus(host)
		if got := st["google_client_id"]; got != "beeftv-client-id" {
			t.Fatalf("expected dedicated client_id on %s, got %#v", host, got)
		}
		if got := st["google_redirect_uri"]; got != "https://"+host+"/oauth/google" {
			t.Fatalf("expected canonical google_redirect_uri on %s, got %#v", host, got)
		}
	}
	if got := callStatus("www.beeftv.cn")["google_redirect_uri"]; got != "https://beeftv.cn/oauth/google" {
		t.Fatalf("expected www.beeftv.cn google_redirect_uri to normalize to apex, got %#v", got)
	}
	for _, host := range []string{"beefapi.com", "enterprise.beefapi.com", "global.beefapi.com"} {
		if got := callStatus(host)["google_client_id"]; got != "beefapi-client-id" {
			t.Fatalf("expected default client_id on %s, got %#v", host, got)
		}
	}

	// Dedicated BeefTV credentials alone must not advertise google_oauth=true on non-BeefTV brands.
	*system_setting.GetGoogleSettings() = system_setting.GoogleSettings{
		Enabled:            true,
		BeefTVClientId:     "beeftv-only-client-id",
		BeefTVClientSecret: "beeftv-only-client-secret",
	}
	beeftvStatus := callStatus("beeftv.cn")
	if beeftvStatus["google_oauth"] != true || beeftvStatus["google_client_id"] != "beeftv-only-client-id" {
		t.Fatalf("expected beeftv.cn google_oauth=true with dedicated client id, got %#v", beeftvStatus)
	}
	sharedStatus := callStatus("beefapi.com")
	if sharedStatus["google_oauth"] != false || sharedStatus["google_client_id"] != "" {
		t.Fatalf("expected beefapi.com google_oauth=false when default creds empty, got %#v", sharedStatus)
	}
}
