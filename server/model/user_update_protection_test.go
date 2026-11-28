package model

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// The generic profile write must never carry a stale balance snapshot back into
// the database, and the cache refresh must never leave a partially populated
// hash behind. These tests drive the real User.Update / User.Edit against a real
// SQLite row plus a real Redis hash (miniredis), not the helpers in isolation.

func seedBalanceUser(t *testing.T, userId int, quota, usedQuota, requestCount int) *User {
	t.Helper()
	user := &User{
		Id:           userId,
		Username:     "balance-user",
		AffCode:      "balance-user-" + strconv.Itoa(userId),
		Quota:        quota,
		UsedQuota:    usedQuota,
		RequestCount: requestCount,
		Status:       common.UserStatusEnabled,
		Group:        "default",
		Role:         common.RoleCommonUser,
	}
	require.NoError(t, DB.Create(user).Error)
	return user
}

// TestUserUpdateDoesNotRestoreSpentQuota is the database-layer regression for
// GHSA-j6gc-4893-qwmp: the caller holds a profile snapshot read before a spend,
// and the spend lands in both the row and the Redis delta before the write.
func TestUserUpdateDoesNotRestoreSpentQuota(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9301
	user := seedBalanceUser(t, userId, 1000, 0, 0)
	require.NoError(t, populateUserCache(*user))

	// The caller's snapshot, taken while the balance was still 1000.
	stale := *user
	stale.Username = "balance-user-renamed"

	// Concurrent spend: DB row and Redis delta.
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"quota":         400,
		"used_quota":    600,
		"request_count": 7,
	}).Error)
	require.NoError(t, cacheDecrUserQuota(userId, 600))
	require.Equal(t, "400", cachedHashField(t, userId, "Quota"))

	require.NoError(t, stale.Update(false))

	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, 400, persisted.Quota, "Update must not write the stale quota back to the row")
	require.Equal(t, 600, persisted.UsedQuota, "Update must not write the stale used_quota back")
	require.Equal(t, 7, persisted.RequestCount, "Update must not write the stale request_count back")
	require.Equal(t, "balance-user-renamed", persisted.Username, "the intended profile field must still be written")

	require.Equal(t, "400", cachedHashField(t, userId, "Quota"), "Update must not restore spent quota in the cache")
	require.Equal(t, "balance-user-renamed", cachedHashField(t, userId, "Username"))
}

// TestPreFixUserUpdateWouldRestoreQuota is the control: a plain struct Updates
// from the same stale snapshot does put the spent 600 back, which is what the
// Omit clause above exists to prevent.
func TestPreFixUserUpdateWouldRestoreQuota(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9302
	user := seedBalanceUser(t, userId, 1000, 0, 0)
	stale := *user

	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Update("quota", 400).Error)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Update("used_quota", 600).Error)

	current := User{}
	require.NoError(t, DB.First(&current, userId).Error)
	// The pre-fix write, verbatim.
	require.NoError(t, DB.Model(&current).Updates(stale).Error)

	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, 1000, persisted.Quota, "control: an unguarded struct Updates resurrects the spent quota")
	// GORM's struct Updates skips zero values, so a stale zero cannot clear a
	// concurrent value. The hole is specifically the non-zero stale fields —
	// quota being the money-carrying one.
	require.Equal(t, 600, persisted.UsedQuota, "a stale zero is skipped, so used_quota survives")
}

// TestUserEditDoesNotRestoreSpentQuota covers the second generic write path.
func TestUserEditDoesNotRestoreSpentQuota(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9303
	user := seedBalanceUser(t, userId, 2000, 0, 0)
	require.NoError(t, populateUserCache(*user))

	stale := *user
	stale.Group = "vip"

	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"quota":         1500,
		"used_quota":    500,
		"request_count": 3,
	}).Error)
	require.NoError(t, cacheDecrUserQuota(userId, 500))

	require.NoError(t, stale.Edit(false))

	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, 1500, persisted.Quota)
	require.Equal(t, 500, persisted.UsedQuota)
	require.Equal(t, 3, persisted.RequestCount)
	require.Equal(t, "vip", persisted.Group)
	require.Equal(t, "1500", cachedHashField(t, userId, "Quota"))
	require.Equal(t, "vip", cachedHashField(t, userId, "Group"))
}

// TestUserEditWritesRoleToCache pins the fork-specific requirement that a role
// change reaches Redis immediately (relay reads the cached role to bypass group
// checks), and that the balance columns survive an administrator edit.
//
// Edit's allow-list is username/display_name/group/role/remark (+password), so
// it deliberately cannot change Status; status changes go through ManageUser
// and User.Update, covered by the next test.
func TestUserEditWritesRoleToCache(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9304
	user := seedBalanceUser(t, userId, 500, 0, 0)
	require.NoError(t, populateUserCache(*user))

	edited := *user
	edited.Role = common.RoleAdminUser
	require.NoError(t, edited.Edit(false))

	require.Equal(t, strconv.Itoa(common.RoleAdminUser), cachedHashField(t, userId, "Role"))
	require.Equal(t, "500", cachedHashField(t, userId, "Quota"))
	require.Equal(t, strconv.Itoa(common.UserStatusEnabled), cachedHashField(t, userId, "Status"))

	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, common.RoleAdminUser, persisted.Role)
	require.Equal(t, 500, persisted.Quota)
}

// TestUserUpdateWritesStatusAndGroupToCache covers the paths that actually do
// change status (ManageUser sets user.Status then calls Update) and asserts the
// balance columns still hold the concurrently deducted values.
func TestUserUpdateWritesStatusAndGroupToCache(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	const userId = 9307
	user := seedBalanceUser(t, userId, 500, 0, 0)
	require.NoError(t, populateUserCache(*user))

	// A concurrent spend lands after the handler read the row.
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Update("quota", 250).Error)
	require.NoError(t, cacheDecrUserQuota(userId, 250))

	changed := *user // still carries quota 500
	changed.Status = common.UserStatusDisabled
	changed.Group = "vip"
	require.NoError(t, changed.Update(false))

	var persisted User
	require.NoError(t, DB.First(&persisted, userId).Error)
	require.Equal(t, common.UserStatusDisabled, persisted.Status)
	require.Equal(t, "vip", persisted.Group)
	require.Equal(t, 250, persisted.Quota, "Update must not restore the pre-spend quota")

	require.Equal(t, strconv.Itoa(common.UserStatusDisabled), cachedHashField(t, userId, "Status"))
	require.Equal(t, "vip", cachedHashField(t, userId, "Group"))
	require.Equal(t, "250", cachedHashField(t, userId, "Quota"))
}

// TestUserUpdateFailsLoudlyForMissingRow: the pre-read error used to be ignored,
// so a vanished account looked like a successful update and pushed the caller's
// values into Redis.
func TestUserUpdateFailsLoudlyForMissingRow(t *testing.T) {
	truncateTables(t)
	enableTestRedis(t)

	ghost := &User{Id: 9399, Username: "ghost", Quota: 1234}
	require.Error(t, ghost.Update(false))

	exists, err := common.RDB.Exists(t.Context(), getUserCacheKey(9399)).Result()
	require.NoError(t, err)
	require.Zero(t, exists, "a failed update must not publish a cache entry")

	var persisted User
	require.Error(t, DB.First(&persisted, 9399).Error)
}

// TestUpdateUserCacheIsAtomicAcrossExpiry covers the partial-hash hazard: the
// previous six-call sequence could observe a live key, lose it to expiry and
// recreate it holding only the fields of the racing call.
//
// Scope note: this proves the *observable* contract on one miniredis instance
// (warm entry present with the cached balance and a live TTL -> real expiry ->
// refresh leaves it absent -> cold refresh creates nothing). It does NOT
// reproduce the mid-flight expiry window itself, which is a TOCTOU race inside
// one Redis round trip; the atomic primitive that removes it is covered
// directly in common/redis_hset_fields_test.go, and the source guard below
// keeps this path on that primitive.
func TestUpdateUserCacheIsAtomicAcrossExpiry(t *testing.T) {
	truncateTables(t)
	// One instance for the whole test: calling enableTestRedis again would swap
	// the client for a fresh server, and "the key is gone" would then only prove
	// that the new server is empty, not that the entry really expired.
	mr := enableTestRedis(t)

	const userId = 9305
	user := seedBalanceUser(t, userId, 800, 0, 0)
	require.NoError(t, populateUserCache(*user))

	// Warm entry: every refreshed field is present after one generic refresh,
	// and Quota is untouched.
	user.Username = "renamed-while-warm"
	user.Group = "vip"
	require.NoError(t, updateUserCache(*user))
	for field, want := range map[string]string{
		"Username": "renamed-while-warm",
		"Group":    "vip",
		"Status":   strconv.Itoa(common.UserStatusEnabled),
		"Role":     strconv.Itoa(common.RoleCommonUser),
		"Quota":    "800",
	} {
		require.Equal(t, want, cachedHashField(t, userId, field), "field %s", field)
	}
	key := getUserCacheKey(userId)
	ttl, err := common.RDB.TTL(t.Context(), key).Result()
	require.NoError(t, err)
	require.Greater(t, ttl, time.Duration(0), "the refreshed entry must keep a TTL")

	// Precondition on the SAME server: the warm entry is really there, with the
	// balance cached and a live TTL.
	// Asserted directly on the same miniredis instance.
	require.True(t, mr.Exists(key), "precondition: the warm entry exists on the same server")
	require.Equal(t, "800", cachedHashField(t, userId, "Quota"), "precondition: the warm entry caches the balance")

	// Real expiry on that same instance.
	mr.FastForward(time.Duration(common.RedisKeyCacheSeconds()+1) * time.Second)
	require.False(t, mr.Exists(key), "precondition: the entry actually expired on the same server")

	// Refreshing an expired entry must leave it absent rather than recreate a
	// partially populated hash that GetUserCache would accept as a hit.
	user.Username = "renamed-while-expired"
	require.NoError(t, updateUserCache(*user))
	require.False(t, mr.Exists(key), "an expired entry must not be recreated as a partial hash")

	// A cold entry (never populated) behaves the same way: nothing is created.
	require.NoError(t, updateUserCache(User{Id: 9306, Username: "cold", Group: "g", Status: common.UserStatusEnabled}))
	require.False(t, mr.Exists(getUserCacheKey(9306)), "no cache entry may be created from a cold refresh")
}

// TestUserCacheRefreshUsesTheAtomicPrimitive is the executable rule: the
// generic refresh must go through one atomic multi-field write. Reverting to a
// sequence of RedisHSetField calls re-opens the TTL window and would also make
// the refresh non-atomic for readers.
func TestUserCacheRefreshUsesTheAtomicPrimitive(t *testing.T) {
	body := readModelFunctionSource(t, "user_cache.go", "updateUserCache")

	require.Contains(t, body, "common.RedisHSetFieldsIfExists",
		"the generic refresh must use the atomic multi-field write")
	require.NotContains(t, body, "common.RedisHSetField(",
		"per-field writes reintroduce the TTL read/write window")
	for _, field := range []string{"Quota", "UsedQuota", "RequestCount"} {
		require.NotContains(t, body, `"`+field+`"`,
			"the generic refresh must not write the balance column %s", field)
	}
}

// readModelFunctionSource returns the body of a top-level func in this package's
// source directory.
func readModelFunctionSource(t *testing.T, file string, name string) string {
	t.Helper()
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	source := string(raw)
	start := strings.Index(source, "func "+name+"(")
	require.GreaterOrEqual(t, start, 0, "func %s not found in %s", name, file)
	open := strings.Index(source[start:], "{")
	require.GreaterOrEqual(t, open, 0)
	depth := 0
	for i := start + open; i < len(source); i++ {
		switch source[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return source[start : i+1]
			}
		}
	}
	t.Fatalf("unterminated function %s", name)
	return ""
}
