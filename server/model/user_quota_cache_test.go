package model

import (
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// enableTestRedis points the package-global Redis client at an in-process
// miniredis so the quota-cache interleavings below run against real Redis hash
// semantics (HSET / HINCRBY / TTL) instead of a stubbed helper.
func enableTestRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()

	mr, err := miniredis.Run()
	require.NoError(t, err)

	prevRDB := common.RDB
	prevEnabled := common.RedisEnabled
	prevSync := common.SyncFrequency

	common.RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	common.RedisEnabled = true
	// RedisHSetField is a no-op without a positive TTL, so the cache tests must
	// run with the production-shaped sync frequency.
	common.SyncFrequency = 60

	t.Cleanup(func() {
		if common.RDB != nil {
			_ = common.RDB.Close()
		}
		common.RDB = prevRDB
		common.RedisEnabled = prevEnabled
		common.SyncFrequency = prevSync
		mr.Close()
	})

	return mr
}

func cachedHashField(t *testing.T, userId int, field string) string {
	t.Helper()
	require.NotNil(t, common.RDB)
	value, err := common.RDB.HGet(t.Context(), getUserCacheKey(userId), field).Result()
	require.NoError(t, err)
	return value
}

// waitForColdCacheRefill blocks until the asynchronous hash refill started by
// GetUserCache has landed.
//
// GetUserCache republishes the whole hash from the DB row on a cache miss via
// gopool.Go. Without this wait that goroutine can still be reading the
// package-level Redis configuration while the test cleanup restores it, which
// is a data race in the test harness (not in the production path).
func waitForColdCacheRefill(t *testing.T, userId int) UserBase {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var cached UserBase
		if err := common.RedisHGetObj(getUserCacheKey(userId), &cached); err == nil {
			return cached
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("cold-cache refill never landed for user %d", userId)
	return UserBase{}
}

func seedCachedUser(t *testing.T, userId int, quota int) *User {
	t.Helper()
	user := &User{
		Id:       userId,
		Username: "quota-cache-user",
		AffCode:  "quota-cache-" + strconv.Itoa(userId),
		Quota:    quota,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Role:     common.RoleCommonUser,
	}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, populateUserCache(*user))
	return user
}

// TestUserSettingUpdateKeepsSpentQuotaDeducted is the regression for
// GHSA-j6gc-4893-qwmp. A settings write reads the user (balance still 1000),
// then the balance is spent down to 400 through the atomic delta paths. If the
// settings write refreshes the cache from its stale snapshot the HINCRBY delta
// is reverted and the account gets the 600 back.
func TestUserSettingUpdateKeepsSpentQuotaDeducted(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9101
	user := seedCachedUser(t, userId, 1000)
	// The snapshot a settings handler holds while it parses the request.
	stale := *user
	stale.SetSetting(dto.UserSetting{Language: "zh"})

	// Spend 600: DB row and Redis delta, exactly as the relay settle path does.
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Update("quota", gorm.Expr("quota - ?", 600)).Error)
	require.NoError(t, cacheDecrUserQuota(userId, 600))
	require.Equal(t, "400", cachedHashField(t, userId, "Quota"))

	// Fixed path: the settings write touches only the setting column.
	require.NoError(t, UpdateUserSetting(userId, dto.UserSetting{Language: "zh"}))
	require.Equal(t, "400", cachedHashField(t, userId, "Quota"), "setting write must not restore spent quota")

	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, 400, persisted.Quota)
	require.Equal(t, "zh", persisted.GetSetting().Language)

	// Generic refresh driven by the stale snapshot (the shape every
	// User.Update/Edit/ClearBinding call used to take) must still not move
	// Quota, while it is expected to refresh the identity fields.
	stale.Username = "quota-cache-renamed"
	require.NoError(t, updateUserCache(stale))
	require.Equal(t, "400", cachedHashField(t, userId, "Quota"), "generic cache refresh must not restore spent quota")
	require.Equal(t, "quota-cache-renamed", cachedHashField(t, userId, "Username"))

	service := GetUserCache
	_ = service // keep the symbol explicit for readers
	cache, err := GetUserCache(userId)
	require.NoError(t, err)
	require.Equal(t, 400, cache.Quota)
	require.Equal(t, "quota-cache-renamed", cache.Username)
}

// TestPreFixCacheWriteWouldResurrectQuota is the control that proves the
// assertion above is load-bearing: writing the whole UserBase snapshot — what
// updateUserCache did before the fix — puts the spent 600 back into Redis.
func TestPreFixCacheWriteWouldResurrectQuota(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9102
	user := seedCachedUser(t, userId, 1000)
	stale := *user // balance read before the spend

	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Update("quota", gorm.Expr("quota - ?", 600)).Error)
	require.NoError(t, cacheDecrUserQuota(userId, 600))
	require.Equal(t, "400", cachedHashField(t, userId, "Quota"))

	// The exact pre-fix write: full hash overwrite from the stale snapshot.
	require.NoError(t, common.RedisHSetObj(
		getUserCacheKey(userId),
		stale.ToBaseUser(),
		time.Duration(common.RedisKeyCacheSeconds())*time.Second,
	))

	require.Equal(t, "1000", cachedHashField(t, userId, "Quota"),
		"control: the un-fixed write path must be able to resurrect spent quota")
}

// TestUserSettingUpdateOnColdCacheStillReadsRealQuota covers the cold-cache
// case: a settings write before the hash exists must not leave a partially
// populated user behind (a lone HSET would zero Quota/Status/Group).
func TestUserSettingUpdateOnColdCacheStillReadsRealQuota(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9103
	user := &User{
		Id:       userId,
		Username: "cold-cache-user",
		AffCode:  "cold-cache-user",
		Quota:    700,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Role:     common.RoleCommonUser,
	}
	require.NoError(t, DB.Create(user).Error)

	require.NoError(t, UpdateUserSetting(userId, dto.UserSetting{Language: "en"}))

	cache, err := GetUserCache(userId)
	require.NoError(t, err)
	require.Equal(t, 700, cache.Quota)
	require.Equal(t, common.UserStatusEnabled, cache.Status)
	require.Equal(t, "default", cache.Group)
	require.Equal(t, "en", cache.GetSetting().Language)

	// Drain the async refill before the test ends (see waitForColdCacheRefill).
	refilled := waitForColdCacheRefill(t, userId)
	require.Equal(t, 700, refilled.Quota)
	require.Equal(t, "en", refilled.GetSetting().Language)
}

// TestConcurrentSettingUpdatesDoNotResurrectQuota runs real concurrent settings
// writes against a concurrent stream of quota deltas and asserts the balance
// lands exactly on the spent amount.
func TestConcurrentSettingUpdatesDoNotResurrectQuota(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9104
	const deltas = 200
	const step = 5
	user := seedCachedUser(t, userId, 1000)
	stale := *user

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < deltas; i++ {
			require.NoError(t, cacheDecrUserQuota(userId, step))
		}
	}()

	settingsWriters := 8
	wg.Add(settingsWriters)
	for i := 0; i < settingsWriters; i++ {
		go func(n int) {
			defer wg.Done()
			snapshot := stale
			snapshot.SetSetting(dto.UserSetting{Language: "zh"})
			for j := 0; j < 25; j++ {
				if err := updateUserCache(snapshot); err != nil {
					t.Errorf("updateUserCache failed: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()

	expected := 1000 - deltas*step
	require.Equal(t, strconv.Itoa(expected), cachedHashField(t, userId, "Quota"),
		"concurrent setting updates must not inflate the cached balance")

	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Update("quota", expected).Error)
	cache, err := GetUserCache(userId)
	require.NoError(t, err)
	require.Equal(t, expected, cache.Quota)
}

// TestGenericCacheRefreshUpdatesRoleAndStatusWithoutQuota guards the fork's
// extra cached Role field (relay-time group bypass) as well as Status, while
// still refusing to touch Quota.
func TestGenericCacheRefreshUpdatesRoleAndStatusWithoutQuota(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9105
	user := seedCachedUser(t, userId, 2500)
	stale := *user

	updated := stale
	updated.Role = common.RoleRootUser
	updated.Status = common.UserStatusDisabled
	updated.Email = "quota-cache@example.com"
	updated.Quota = 9999 // a stale/hostile balance must be ignored

	require.NoError(t, updateUserCache(updated))

	require.Equal(t, strconv.Itoa(common.RoleRootUser), cachedHashField(t, userId, "Role"))
	require.Equal(t, strconv.Itoa(common.UserStatusDisabled), cachedHashField(t, userId, "Status"))
	require.Equal(t, "quota-cache@example.com", cachedHashField(t, userId, "Email"))
	require.Equal(t, "2500", cachedHashField(t, userId, "Quota"))
}

// TestUpdateUserSettingDoesNotWriteCacheWhenDBUpdateFails pins the ordering:
// the cache is only refreshed after the column write succeeded, so a failed
// persistence cannot leave Redis advertising a setting that was never stored.
func TestUpdateUserSettingDoesNotWriteCacheWhenDBUpdateFails(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9106
	seedCachedUser(t, userId, 1200)
	require.NoError(t, UpdateUserSetting(userId, dto.UserSetting{Language: "ja"}))
	require.Equal(t, "ja", hashSettingLanguage(t, userId))

	prevDB := DB
	brokenDSN := "file:" + filepath.Join(t.TempDir(), "broken.db") + "?mode=rwc"
	broken, err := gorm.Open(sqlite.Open(brokenDSN), &gorm.Config{})
	require.NoError(t, err)
	DB = broken
	t.Cleanup(func() { DB = prevDB })

	err = UpdateUserSetting(userId, dto.UserSetting{Language: "fr"})
	require.Error(t, err, "writing a missing table must surface the DB error")

	require.Equal(t, "ja", hashSettingLanguage(t, userId),
		"cache must not be refreshed when the DB write failed")

	DB = prevDB
	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, "ja", persisted.GetSetting().Language,
		"the failed write must not have persisted the new setting either")
}

func hashSettingLanguage(t *testing.T, userId int) string {
	t.Helper()
	var cached UserBase
	require.NoError(t, common.RedisHGetObj(getUserCacheKey(userId), &cached))
	return cached.GetSetting().Language
}

// TestUpdateUserSettingLeavesMarketWalletsUntouched proves the settings path is
// market-agnostic: it writes users.setting only and never touches any wallet.
func TestUpdateUserSettingLeavesMarketWalletsUntouched(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9107
	user := &User{
		Id:       userId,
		Username: "multi-market-user",
		AffCode:  "multi-market-user",
		Quota:    100,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Role:     common.RoleCommonUser,
	}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, DB.Create(&UserWallet{UserID: userId, Market: WalletMarketGlobal, Quota: 2000}).Error)
	require.NoError(t, DB.Create(&UserWallet{UserID: userId, Market: WalletMarketEnterprise, Quota: 3000}).Error)
	require.NoError(t, populateUserCache(*user))

	require.NoError(t, UpdateUserSetting(userId, dto.UserSetting{Language: "ru"}))

	for market, want := range map[string]int{WalletMarketDomestic: 100, WalletMarketGlobal: 2000, WalletMarketEnterprise: 3000} {
		if market == WalletMarketDomestic {
			var persisted User
			require.NoError(t, DB.First(&persisted, userId).Error)
			require.Equal(t, want, persisted.Quota)
			continue
		}
		snapshot, err := GetUserWalletForMarket(userId, market)
		require.NoError(t, err)
		require.Equal(t, want, snapshot.Quota, "wallet %s must be untouched", market)
	}
	require.Equal(t, "100", cachedHashField(t, userId, "Quota"))
	require.Equal(t, "ru", hashSettingLanguage(t, userId))
}
