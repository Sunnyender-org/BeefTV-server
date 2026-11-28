package controller

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type desktopStartResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type desktopErrorResponse struct {
	Error string `json:"error"`
}

type desktopTokenResponse struct {
	APIKey    string `json:"api_key"`
	BaseURL   string `json:"base_url"`
	UserEmail string `json:"user_email"`
	KeyName   string `json:"key_name"`
	Group     string `json:"group"`
}

type desktopSessionResponse struct {
	Status        string `json:"status"`
	Hostname      string `json:"hostname"`
	ClientVersion string `json:"client_version"`
	ClientId      string `json:"client_id"`
	Market        string `json:"market"`
	ExpiresAt     int64  `json:"expires_at"`
}

func setupDesktopAuthTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	system_setting.ServerAddress = ""
	if err := ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"enterprise":1}`); err != nil {
		t.Fatalf("failed to seed desktop auth group ratios: %v", err)
	}
	if err := setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","enterprise":"BeefTV"}`); err != nil {
		t.Fatalf("failed to seed user usable groups: %v", err)
	}

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite db: %v", err)
	}
	model.DB = db
	model.LOG_DB = db
	if err := db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.Ability{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}); err != nil {
		t.Fatalf("failed to migrate desktop auth tables: %v", err)
	}
	if err := db.Create(&model.User{
		Id:       1,
		Username: "desktop-user",
		Email:    "desktop@example.com",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	t.Cleanup(func() {
		system_setting.ServerAddress = "http://localhost:3000"
		_ = ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`)
		_ = setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","vip":"vip分组"}`)
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func assertDesktopAuthDeviceCount(t *testing.T, db *gorm.DB, expected int64) {
	t.Helper()
	var count int64
	if err := db.Model(&model.DesktopAuthDevice{}).Count(&count).Error; err != nil {
		t.Fatalf("failed to count desktop auth devices: %v", err)
	}
	if count != expected {
		t.Fatalf("expected %d desktop auth devices, got %d", expected, count)
	}
}

func assertDesktopAuthTokenCount(t *testing.T, db *gorm.DB, expected int64) {
	t.Helper()
	var count int64
	if err := db.Model(&model.Token{}).Where("user_id = ?", 1).Count(&count).Error; err != nil {
		t.Fatalf("failed to count desktop auth tokens: %v", err)
	}
	if count != expected {
		t.Fatalf("expected %d desktop auth tokens, got %d", expected, count)
	}
}
