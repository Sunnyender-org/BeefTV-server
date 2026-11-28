package model

import (
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

// The setting-only cache refresh writes one field and nothing else. These tests
// run against a real user hash on one miniredis instance, so the "did not
// recreate it" and "did not touch the balance" claims are observed on the same
// server the entry lived on.

func seedSettingCacheUser(t *testing.T, userId int, quota int) *User {
	t.Helper()
	user := &User{
		Id:       userId,
		Username: "setting-cache-user",
		AffCode:  "setting-cache-" + strconv.Itoa(userId),
		Quota:    quota,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Role:     common.RoleCommonUser,
	}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, populateUserCache(*user))
	return user
}

func TestUpdateUserSettingCacheWarmEntry(t *testing.T) {
	truncateTables(t)
	mr := enableTestRedis(t)

	const userId = 9401
	_ = seedSettingCacheUser(t, userId, 7777)
	cacheKey := getUserCacheKey(userId)
	require.True(t, mr.Exists(cacheKey), "precondition: warm entry on this server")
	before := mr.TTL(cacheKey)
	require.Greater(t, before, time.Duration(0))

	require.NoError(t, UpdateUserSetting(userId, dto.UserSetting{Language: "ja"}))

	var cached UserBase
	require.NoError(t, common.RedisHGetObj(cacheKey, &cached))
	require.Equal(t, "ja", cached.GetSetting().Language, "the Setting field must be refreshed")
	require.Equal(t, 7777, cached.Quota, "the balance must not be rewritten by a setting change")
	require.Equal(t, "setting-cache-user", cached.Username)
	require.Equal(t, common.UserStatusEnabled, cached.Status)

	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, "ja", persisted.GetSetting().Language)
	require.Equal(t, 7777, persisted.Quota, "the row's balance must not be rewritten either")

	require.True(t, mr.Exists(cacheKey), "the entry must survive the refresh")
}

func TestUpdateUserSettingCachePreservesTheExactExpiry(t *testing.T) {
	truncateTables(t)
	mr := enableTestRedis(t)

	const userId = 9402
	seedSettingCacheUser(t, userId, 100)
	cacheKey := getUserCacheKey(userId)

	// Move the entry to a known, non-integral remaining life.
	mr.SetTTL(cacheKey, 5*time.Second)
	mr.FastForward(1500 * time.Millisecond)
	require.Equal(t, 3500*time.Millisecond, mr.TTL(cacheKey))

	require.NoError(t, UpdateUserSetting(userId, dto.UserSetting{Language: "ko"}))

	require.Contains(t, cachedHashField(t, userId, "Setting"), `"language":"ko"`)
	require.Equal(t, 3500*time.Millisecond, mr.TTL(cacheKey),
		"refreshing Setting must not shorten the entry's life (the old path re-issued EXPIRE with the rounded-down TTL)")
}

func TestUpdateUserSettingCacheExpiredEntryIsNotRecreated(t *testing.T) {
	truncateTables(t)
	mr := enableTestRedis(t)

	const userId = 9403
	seedSettingCacheUser(t, userId, 555)
	cacheKey := getUserCacheKey(userId)
	require.True(t, mr.Exists(cacheKey))

	mr.FastForward(time.Duration(common.RedisKeyCacheSeconds()+1) * time.Second)
	require.False(t, mr.Exists(cacheKey), "precondition: really expired on the same server")

	require.NoError(t, UpdateUserSetting(userId, dto.UserSetting{Language: "fr"}))

	require.False(t, mr.Exists(cacheKey),
		"an expired entry must be left for the database-backed refill, not recreated holding only Setting")

	// The database write still happened; only the cache was left alone.
	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, "fr", persisted.GetSetting().Language)
}

func TestUpdateUserSettingCacheColdEntryCreatesNothing(t *testing.T) {
	truncateTables(t)
	mr := enableTestRedis(t)

	const userId = 9404
	user := &User{
		Id:       userId,
		Username: "setting-cache-cold",
		AffCode:  "setting-cache-cold",
		Quota:    10,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Role:     common.RoleCommonUser,
	}
	require.NoError(t, DB.Create(user).Error)
	cacheKey := getUserCacheKey(userId)
	require.False(t, mr.Exists(cacheKey), "precondition: no cache entry")

	require.NoError(t, UpdateUserSetting(userId, dto.UserSetting{Language: "ru"}))

	require.False(t, mr.Exists(cacheKey),
		"a setting change must not create a partially populated hash from nothing")

	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, "ru", persisted.GetSetting().Language)
	require.Equal(t, 10, persisted.Quota)
}

func TestUpdateUserSettingLeavesTheBalanceColumnsAlone(t *testing.T) {
	truncateTables(t)
	mr := enableTestRedis(t)

	const userId = 9405
	seedSettingCacheUser(t, userId, 5000)

	// A concurrent spend lands after the entry was populated.
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"quota":         2000,
		"used_quota":    3000,
		"request_count": 11,
	}).Error)
	require.NoError(t, cacheDecrUserQuota(userId, 3000))
	require.Equal(t, "2000", cachedHashField(t, userId, "Quota"))

	require.NoError(t, UpdateUserSetting(userId, dto.UserSetting{Language: "en"}))

	require.Equal(t, "2000", cachedHashField(t, userId, "Quota"),
		"a setting write must not restore spent quota")
	require.Contains(t, cachedHashField(t, userId, "Setting"), `"language":"en"`)
	require.True(t, mr.Exists(getUserCacheKey(userId)))
}
