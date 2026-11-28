package model

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type legacyBeefTVDesktopAuthDevice struct {
	Id             int
	DeviceCodeHash string         `gorm:"type:char(64);uniqueIndex"`
	UserCode       string         `gorm:"type:varchar(16);uniqueIndex"`
	ClientId       string         `gorm:"type:varchar(64);index"`
	ClientVersion  string         `gorm:"type:varchar(32)"`
	Hostname       string         `gorm:"type:varchar(128)"`
	Scope          string         `gorm:"type:varchar(64)"`
	PreferredGroup string         `gorm:"type:varchar(64)"`
	Status         string         `gorm:"type:varchar(16);index"`
	UserId         int            `gorm:"index"`
	TokenId        int            `gorm:"index"`
	CreatedTime    int64          `gorm:"bigint"`
	ExpiresTime    int64          `gorm:"bigint;index"`
	ApprovedTime   int64          `gorm:"bigint"`
	ConsumedTime   int64          `gorm:"bigint"`
	DeniedTime     int64          `gorm:"bigint"`
	TerminalReason string         `gorm:"type:varchar(64)"`
	TerminalTime   int64          `gorm:"bigint"`
	DeletedAt      gorm.DeletedAt `gorm:"index"`
}

func (legacyBeefTVDesktopAuthDevice) TableName() string {
	return "desktop_auth_devices"
}

func setupDesktopAuthModelTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite db: %v", err)
	}
	previousDB, previousLogDB := DB, LOG_DB
	DB, LOG_DB = db, db
	if err := db.AutoMigrate(&User{}, &Token{}, &DesktopAuthDevice{}); err != nil {
		t.Fatalf("failed to migrate desktop auth tables: %v", err)
	}
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestDesktopAuthMigrationAddsMarketAndLastPolledTime(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite db: %v", err)
	}
	previousDB := DB
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(&legacyBeefTVDesktopAuthDevice{}); err != nil {
		t.Fatalf("failed to create legacy desktop auth table: %v", err)
	}
	if err := db.AutoMigrate(&DesktopAuthDevice{}); err != nil {
		t.Fatalf("failed to migrate desktop auth table: %v", err)
	}
	if !db.Migrator().HasColumn(&DesktopAuthDevice{}, "market") {
		t.Fatalf("expected market column after migration")
	}
	if !db.Migrator().HasColumn(&DesktopAuthDevice{}, "last_polled_time") {
		t.Fatalf("expected last_polled_time column after migration")
	}
}

func TestAcknowledgeDesktopAuthDeviceIsIdempotent(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	device := seedApprovedBeefTVDevice(t, db, 11)
	if _, err := AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("first ack failed: %v", err)
	}
	if _, err := AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("repeat ack failed: %v", err)
	}
	loaded, err := GetDesktopAuthDeviceByCodeHash(device.DeviceCodeHash)
	if err != nil {
		t.Fatalf("failed to reload device: %v", err)
	}
	if loaded.Status != DesktopAuthStatusConsumed {
		t.Fatalf("expected consumed, got %s", loaded.Status)
	}
}

func TestRepeatAckDoesNotClearUserSetTokenExpiry(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	device := seedApprovedBeefTVDevice(t, db, 31)
	if _, err := AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("first ack failed: %v", err)
	}
	userExpiry := common.GetTimestamp() - 60
	if err := db.Model(&Token{}).Where("id = ?", device.TokenId).Update("expired_time", userExpiry).Error; err != nil {
		t.Fatalf("failed to set console expiry: %v", err)
	}
	if _, err := AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("repeat ack failed: %v", err)
	}
	token := Token{}
	if err := db.First(&token, device.TokenId).Error; err != nil {
		t.Fatalf("failed to reload token: %v", err)
	}
	if token.ExpiredTime != userExpiry {
		t.Fatalf("repeat ACK changed expired_time from %d to %d", userExpiry, token.ExpiredTime)
	}
	if token.ExpiredTime == -1 || token.ExpiredTime >= common.GetTimestamp() {
		t.Fatalf("repeat ACK restored a usable lease, expired_time=%d", token.ExpiredTime)
	}
	if _, err := ValidateUserToken(token.Key); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("repeat ACK must not restore authentication: %v", err)
	}
}

func TestCancelDesktopAuthDeviceDeletesTokenOnce(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	device := seedApprovedBeefTVDevice(t, db, 12)
	if _, err := CancelDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("cancel failed: %v", err)
	}
	if _, err := CancelDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("repeat cancel failed: %v", err)
	}
	var count int64
	if err := db.Model(&Token{}).Count(&count).Error; err != nil {
		t.Fatalf("failed to count tokens: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected minted token to be deleted, got %d", count)
	}
}

func TestCleanupExpiredBeefTVSessionsDeletesMintedKeys(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	device := seedApprovedBeefTVDevice(t, db, 13)
	if err := db.Model(&DesktopAuthDevice{}).Where("id = ?", device.Id).Update("expires_time", common.GetTimestamp()-1).Error; err != nil {
		t.Fatalf("failed to expire device: %v", err)
	}
	if err := DeleteExpiredDesktopAuthDevices(common.GetTimestamp()); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}
	var tokenCount int64
	if err := db.Model(&Token{}).Count(&tokenCount).Error; err != nil {
		t.Fatalf("failed to count tokens: %v", err)
	}
	if tokenCount != 0 {
		t.Fatalf("expected expired BeefTV key cleanup, got %d tokens", tokenCount)
	}
}

func TestGetDesktopAuthDeviceForConnectionRequiresProvenance(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	device := seedApprovedBeefTVDevice(t, db, 14)
	if _, err := GetDesktopAuthDeviceForConnection(device.TokenId, device.UserId, DesktopAuthBeefTVClientID, "enterprise"); err != nil {
		t.Fatalf("approved BeefTV token should be a valid connection: %v", err)
	}
	if _, err := GetDesktopAuthDeviceForConnection(device.TokenId, device.UserId, "other-desktop-client", "enterprise"); err == nil {
		t.Fatalf("expected cross-client connection lookup to fail")
	}
	if _, err := GetDesktopAuthDeviceForConnection(device.TokenId, 99, DesktopAuthBeefTVClientID, "enterprise"); err == nil {
		t.Fatalf("expected cross-account connection lookup to fail")
	}
}

func seedApprovedBeefTVDevice(t *testing.T, db *gorm.DB, tokenID int) *DesktopAuthDevice {
	t.Helper()
	if err := db.Create(&User{
		Id:       1,
		Username: "enterprise-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	if err := db.Create(&Token{
		Id:             tokenID,
		UserId:         1,
		Key:            "tvk" + strconv.Itoa(tokenID),
		Name:           "BeefTV - Mac",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    common.GetTimestamp() + 600,
		UnlimitedQuota: true,
		Group:          "enterprise",
		SiteScope:      WalletMarketEnterprise,
	}).Error; err != nil {
		t.Fatalf("failed to create token: %v", err)
	}
	device := &DesktopAuthDevice{
		DeviceCodeHash: HashDesktopDeviceCode("beeftv-device-" + t.Name()),
		UserCode:       "TV01-CODE",
		ClientId:       DesktopAuthBeefTVClientID,
		Scope:          "inference",
		PreferredGroup: "enterprise",
		Market:         "enterprise",
		Status:         DesktopAuthStatusApproved,
		UserId:         1,
		TokenId:        tokenID,
		CreatedTime:    common.GetTimestamp(),
		ExpiresTime:    common.GetTimestamp() + 600,
		ApprovedTime:   common.GetTimestamp(),
	}
	if err := CreateDesktopAuthDevice(device); err != nil {
		t.Fatalf("failed to create BeefTV device: %v", err)
	}
	return device
}
