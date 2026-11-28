package model

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

func setupDesktopAuthTokenCache(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	previousEnabled, previousRDB := common.RedisEnabled, common.RDB
	common.RedisEnabled = true
	common.RDB = client
	if common.SyncFrequency <= 0 {
		common.SyncFrequency = 60
	}
	t.Cleanup(func() {
		common.RedisEnabled = previousEnabled
		common.RDB = previousRDB
		_ = client.Close()
	})
	return mr
}

func TestCancelDesktopAuthDeviceInvalidatesWarmTokenCache(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	device := seedApprovedBeefTVDevice(t, db, 21)
	token := loadDesktopAuthToken(t, db, device.TokenId)
	if err := cacheSetToken(token); err != nil {
		t.Fatalf("failed to warm token cache: %v", err)
	}
	cached, err := GetTokenByKey(token.Key, false)
	if err != nil || cached == nil || cached.Id != token.Id {
		t.Fatalf("expected warm cache hit before cancel, got %#v err=%v", cached, err)
	}

	if _, err := CancelDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("cancel failed: %v", err)
	}
	if _, err := GetTokenByKey(token.Key, false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("warm cache still served cancelled key: err=%v", err)
	}
	if _, err := CancelDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("repeat cancel after cache miss failed: %v", err)
	}
}

func TestCancelDesktopAuthDeviceLeavesCacheOnRollback(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	device := seedApprovedBeefTVDevice(t, db, 22)
	if _, err := AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("ack failed: %v", err)
	}
	token := loadDesktopAuthToken(t, db, device.TokenId)
	if err := cacheSetToken(token); err != nil {
		t.Fatalf("failed to warm token cache: %v", err)
	}

	if _, err := CancelDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); !errors.Is(err, ErrDesktopAuthAlreadyConsumed) {
		t.Fatalf("expected consumed cancel to roll back, got %v", err)
	}
	cached, err := GetTokenByKey(token.Key, false)
	if err != nil || cached == nil || cached.Id != token.Id {
		t.Fatalf("rollback deleted token cache: %#v err=%v", cached, err)
	}
}

func TestExpiredBeefTVCleanupInvalidatesWarmTokenCache(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	device := seedApprovedBeefTVDevice(t, db, 23)
	token := loadDesktopAuthToken(t, db, device.TokenId)
	if err := cacheSetToken(token); err != nil {
		t.Fatalf("failed to warm token cache: %v", err)
	}
	if err := db.Model(&DesktopAuthDevice{}).Where("id = ?", device.Id).Update("expires_time", common.GetTimestamp()-1).Error; err != nil {
		t.Fatalf("failed to expire device: %v", err)
	}
	if err := DeleteExpiredDesktopAuthDevices(common.GetTimestamp()); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}
	if _, err := GetTokenByKey(token.Key, false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("warm cache still served expired key: err=%v", err)
	}
}

func TestValidateUserTokenRejectsStaleReinsertedCancelledBeefTVKey(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	device := seedApprovedBeefTVDevice(t, db, 26)
	token := loadDesktopAuthToken(t, db, device.TokenId)
	if _, err := CancelDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("cancel failed: %v", err)
	}
	if err := cacheSetToken(token); err != nil {
		t.Fatalf("failed to reinsert stale token cache: %v", err)
	}
	if _, err := GetTokenByKey(token.Key, false); err != nil {
		t.Fatalf("stale cache should be readable before lease check: %v", err)
	}
	if _, err := ValidateUserToken(token.Key); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("ValidateUserToken must reject cancelled key after cache reinsertion, got %v", err)
	}
}

func TestValidateUserTokenRejectsStaleReinsertedRevokedAckedBeefTVKey(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	device := seedApprovedBeefTVDevice(t, db, 27)
	if _, err := AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("ack failed: %v", err)
	}
	token := loadDesktopAuthToken(t, db, device.TokenId)
	if err := DeleteTokenById(token.Id, token.UserId, WalletMarketEnterprise); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}
	if err := cacheSetToken(token); err != nil {
		t.Fatalf("failed to reinsert revoked token cache: %v", err)
	}
	if _, err := ValidateUserToken(token.Key); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("ValidateUserToken must reject revoked ACK'd key after cache reinsertion, got %v", err)
	}
}

func TestValidateUserTokenAllowsAckedBeefTVKeyAfterSessionDeadline(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	device := seedApprovedBeefTVDevice(t, db, 28)
	if _, err := AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("ack failed: %v", err)
	}
	token := loadDesktopAuthToken(t, db, device.TokenId)
	stale := token
	stale.ExpiredTime = common.GetTimestamp() - 1
	if err := cacheSetToken(stale); err != nil {
		t.Fatalf("failed to insert stale pre-ACK cache: %v", err)
	}
	if err := db.Model(&DesktopAuthDevice{}).Where("id = ?", device.Id).Update("expires_time", common.GetTimestamp()-1).Error; err != nil {
		t.Fatalf("failed to expire original session: %v", err)
	}
	if _, err := ValidateUserToken(token.Key); err != nil {
		t.Fatalf("ACK'd key must remain usable after session deadline even with stale cache: %v", err)
	}
}

func TestCleanupExpiredConsumedBeefTVSessionRetainsKey(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	device := seedApprovedBeefTVDevice(t, db, 24)
	if _, err := AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
		t.Fatalf("ack failed: %v", err)
	}
	if err := db.Model(&DesktopAuthDevice{}).Where("id = ?", device.Id).Update("expires_time", common.GetTimestamp()-1).Error; err != nil {
		t.Fatalf("failed to expire consumed device: %v", err)
	}
	if err := DeleteExpiredDesktopAuthDevices(common.GetTimestamp()); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}
	if err := db.First(&Token{}, 24).Error; err != nil {
		t.Fatalf("consumed expired session lost its key: %v", err)
	}
}

func TestCleanupExpiredBeefTVSessionsIsIdempotentUnderConcurrency(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	device := seedApprovedBeefTVDevice(t, db, 25)
	if err := db.Model(&DesktopAuthDevice{}).Where("id = ?", device.Id).Update("expires_time", common.GetTimestamp()-1).Error; err != nil {
		t.Fatalf("failed to expire device: %v", err)
	}
	now := common.GetTimestamp()
	errCh := make(chan error, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			for range 20 {
				err = DeleteExpiredDesktopAuthDevices(now)
				if err == nil || !strings.Contains(strings.ToLower(err.Error()), "lock") {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			errCh <- err
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent cleanup failed: %v", err)
		}
	}
	var tokenCount int64
	if err := db.Model(&Token{}).Count(&tokenCount).Error; err != nil {
		t.Fatalf("failed to count tokens: %v", err)
	}
	if tokenCount != 0 {
		t.Fatalf("expected minted key to be deleted once, got %d", tokenCount)
	}
}

func loadDesktopAuthToken(t *testing.T, db *gorm.DB, tokenID int) Token {
	t.Helper()
	token := Token{}
	if err := db.First(&token, tokenID).Error; err != nil {
		t.Fatalf("failed to load minted token: %v", err)
	}
	return token
}

func TestBeefTVLeasePreservesAuthoritativeTokenRestrictions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		updates map[string]interface{}
	}{
		{"disabled", map[string]interface{}{"status": common.TokenStatusDisabled}},
		{"explicit-expiry", map[string]interface{}{"expired_time": common.GetTimestamp() - 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupDesktopAuthModelTestDB(t)
			setupDesktopAuthTokenCache(t)
			device := seedApprovedBeefTVDevice(t, db, 29)
			if _, err := AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, DesktopAuthBeefTVClientID); err != nil {
				t.Fatal(err)
			}
			token := loadDesktopAuthToken(t, db, device.TokenId)
			if err := db.Model(&Token{}).Where("id = ?", token.Id).Updates(tc.updates).Error; err != nil {
				t.Fatal(err)
			}
			if err := cacheSetToken(token); err != nil {
				t.Fatal(err)
			}
			if _, err := ValidateUserToken(token.Key); !errors.Is(err, ErrTokenInvalid) {
				t.Fatalf("authoritative restriction ignored: %v", err)
			}
		})
	}
}
