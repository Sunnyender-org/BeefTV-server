package model

import (
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"

	"github.com/gin-gonic/gin"

	"github.com/bytedance/gopkg/util/gopool"
)

// UserBase struct remains the same as it represents the cached data structure
type UserBase struct {
	Id       int    `json:"id"`
	Group    string `json:"group"`
	Email    string `json:"email"`
	Quota    int    `json:"quota"`
	Status   int    `json:"status"`
	Username string `json:"username"`
	Setting  string `json:"setting"`
	// Role 用于 relay-time 权限判断（admin/root 在 token group 校验里
	// 走 bypass，与 controller/token.go validateTokenGroup 的 create-time
	// bypass 对齐）。Redis 缓存里如果是老数据，反序列化 Role=0（=GuestUser）
	// 不会破坏现有非 admin 用户的逻辑——他们本来就走 user_usable_groups 校验。
	// 真 admin/root 的 hot-path 只要 Redis 重新写入一次即可生效，过
	// SYNC_FREQUENCY TTL（默认 60 秒，common/init.go SyncFrequency）后自然
	// 刷新；admin 急着用可以手动触发 Redis flush 或重启服务。
	Role int `json:"role"`
}

func (user *UserBase) WriteContext(c *gin.Context) {
	c.Set("role", user.Role)
	common.SetContextKey(c, constant.ContextKeyUserGroup, user.Group)
	common.SetContextKey(c, constant.ContextKeyUserQuota, user.Quota)
	common.SetContextKey(c, constant.ContextKeyUserStatus, user.Status)
	common.SetContextKey(c, constant.ContextKeyUserEmail, user.Email)
	common.SetContextKey(c, constant.ContextKeyUserName, user.Username)
	common.SetContextKey(c, constant.ContextKeyUserSetting, user.GetSetting())
}

func (user *UserBase) GetSetting() dto.UserSetting {
	setting := dto.UserSetting{}
	if user.Setting != "" {
		err := common.Unmarshal([]byte(user.Setting), &setting)
		if err != nil {
			common.SysLog("failed to unmarshal setting: " + err.Error())
		}
	}
	return setting
}

// getUserCacheKey returns the key for user cache
func getUserCacheKey(userId int) string {
	return fmt.Sprintf("user:%d", userId)
}

// invalidateUserCache clears user cache
func invalidateUserCache(userId int) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisDelKey(getUserCacheKey(userId))
}

// populateUserCache writes the complete user hash, Quota included.
//
// It is ONLY correct when the hash is being (re)created from an authoritative
// database read — the cold-cache refill in GetUserCache. Because it overwrites
// the Quota field wholesale it must never be used by a settings/profile write:
// Quota is maintained by the atomic HINCRBY delta paths, so a stale snapshot
// here would silently hand already-spent quota back to the account
// (GHSA-j6gc-4893-qwmp).
func populateUserCache(user User) error {
	if !common.RedisEnabled {
		return nil
	}

	return common.RedisHSetObj(
		getUserCacheKey(user.Id),
		user.ToBaseUser(),
		time.Duration(common.RedisKeyCacheSeconds())*time.Second,
	)
}

// updateUserCache refreshes the cached identity and settings fields of a user.
//
// Quota is deliberately absent: cacheIncrUserQuota / cacheDecrUserQuota own it
// through Redis HINCRBY, and both the DB write and the Redis delta are
// asynchronous, so any generic profile, setting, status or role update must not
// rewrite Quota from a User snapshot that predates those deltas.
//
// Role IS included even though the upstream variant omits it: this fork caches
// Role to bypass relay-time group checks (see UserBase.Role), so a demotion
// that never reached Redis would keep elevated permissions until the TTL.
func updateUserCache(user User) error {
	if !common.RedisEnabled {
		return nil
	}

	// One atomic HSET for every refreshed field. Six sequential
	// RedisHSetField calls each read the TTL and then write in a pipeline, so a
	// key expiring in between was recreated holding only the fields of the call
	// that raced the expiry — a partially populated user hash that the next
	// GetUserCache accepts as a hit, making Status/Group/Quota read as zero.
	// Writing them together (and only when the entry is still live) removes
	// that window.
	status := common.UserStatusDisabled
	if user.Status == common.UserStatusEnabled {
		status = common.UserStatusEnabled
	}
	fields := map[string]string{
		"Group":    user.Group,
		"Email":    user.Email,
		"Status":   fmt.Sprintf("%d", status),
		"Username": user.Username,
		"Setting":  user.Setting,
		"Role":     fmt.Sprintf("%d", user.Role),
	}
	// Quota is absent by design (see the doc comment above); so are used_quota
	// and request_count, which UserBase does not cache.
	_, err := common.RedisHSetFieldsIfExists(getUserCacheKey(user.Id), fields)
	return err
}

// RefreshUserCacheFields re-reads the user row and republishes the cacheable
// identity/settings fields (never Quota).
//
// Callers that changed a user column through a narrow, purpose-built UPDATE
// (identity binding, for example) use this instead of User.Update, which would
// also carry a stale quota snapshot into Redis.
func RefreshUserCacheFields(userId int) error {
	user, err := GetUserById(userId, false)
	if err != nil {
		return err
	}
	return updateUserCache(*user)
}

// GetUserCache gets complete user cache from hash
func GetUserCache(userId int) (userCache *UserBase, err error) {
	var user *User
	var fromDB bool
	defer func() {
		// Refill the hash from the DB row only when the read missed Redis.
		if shouldUpdateRedis(fromDB, err) && user != nil {
			gopool.Go(func() {
				if err := populateUserCache(*user); err != nil {
					common.SysLog("failed to update user status cache: " + err.Error())
				}
			})
		}
	}()

	// Try getting from Redis first
	userCache, err = cacheGetUserBase(userId)
	if err == nil {
		return userCache, nil
	}

	// If Redis fails, get from DB
	fromDB = true
	user, err = GetUserById(userId, false)
	if err != nil {
		return nil, err // Return nil and error if DB lookup fails
	}

	// Create cache object from user data
	userCache = &UserBase{
		Id:       user.Id,
		Group:    user.Group,
		Quota:    user.Quota,
		Status:   user.Status,
		Username: user.Username,
		Setting:  user.Setting,
		Email:    user.Email,
		Role:     user.Role,
	}

	return userCache, nil
}

func cacheGetUserBase(userId int) (*UserBase, error) {
	if !common.RedisEnabled {
		return nil, fmt.Errorf("redis is not enabled")
	}
	var userCache UserBase
	// Try getting from Redis first
	err := common.RedisHGetObj(getUserCacheKey(userId), &userCache)
	if err != nil {
		return nil, err
	}
	return &userCache, nil
}

// Add atomic quota operations using hash fields
func cacheIncrUserQuota(userId int, delta int64) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisHIncrBy(getUserCacheKey(userId), "Quota", delta)
}

func cacheDecrUserQuota(userId int, delta int64) error {
	return cacheIncrUserQuota(userId, -delta)
}

// Helper functions to get individual fields if needed
func getUserGroupCache(userId int) (string, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return "", err
	}
	return cache.Group, nil
}

func getUserQuotaCache(userId int) (int, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return 0, err
	}
	return cache.Quota, nil
}

func getUserStatusCache(userId int) (int, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return 0, err
	}
	return cache.Status, nil
}

func getUserNameCache(userId int) (string, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return "", err
	}
	return cache.Username, nil
}

func getUserSettingCache(userId int) (dto.UserSetting, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return dto.UserSetting{}, err
	}
	return cache.GetSetting(), nil
}

// New functions for individual field updates
func updateUserStatusCache(userId int, status bool) error {
	if !common.RedisEnabled {
		return nil
	}
	statusInt := common.UserStatusEnabled
	if !status {
		statusInt = common.UserStatusDisabled
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Status", fmt.Sprintf("%d", statusInt))
}

func updateUserQuotaCache(userId int, quota int) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Quota", fmt.Sprintf("%d", quota))
}

func updateUserGroupCache(userId int, group string) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Group", group)
}

func UpdateUserGroupCache(userId int, group string) error {
	return updateUserGroupCache(userId, group)
}

func updateUserNameCache(userId int, username string) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisHSetField(getUserCacheKey(userId), "Username", username)
}

// updateUserSettingCache refreshes only the cached Setting field.
//
// Routed through the same atomic if-exists helper as the generic refresh:
// RedisHSetField reads the TTL and then writes in a pipeline, so a key expiring
// in between was recreated holding only Setting, and re-issuing EXPIRE shortened
// the entry's remaining life. This keeps the change scoped to the setting column
// — the wallet and affiliate columns are untouched.
func updateUserSettingCache(userId int, setting string) error {
	if !common.RedisEnabled {
		return nil
	}
	_, err := common.RedisHSetFieldsIfExists(getUserCacheKey(userId), map[string]string{"Setting": setting})
	return err
}

// GetUserLanguage returns the user's language preference from cache
// Uses the existing GetUserCache mechanism for efficiency
func GetUserLanguage(userId int) string {
	userCache, err := GetUserCache(userId)
	if err != nil {
		return ""
	}
	return userCache.GetSetting().Language
}
