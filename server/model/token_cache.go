package model

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/go-redis/redis/v8"
)

const (
	cacheGenHashField      = "_cache_gen"
	absentCacheGenSentinel = "__ABSENT__"
)

var (
	tokenCoreFields = []string{
		"Id", "UserId", "SiteScope", "ExpiredTime",
		constant.TokenFiledRemainQuota, "Status", "UnlimitedQuota",
	}
	tokenCoreWithGenFields = append(append([]string(nil), tokenCoreFields...), cacheGenHashField)

	tokenCacheWriteSeq  atomic.Int64
	tokenCacheGenSeq    atomic.Int64
	dirtyTokenMu        sync.Mutex
	dirtyTokenDeadlines = make(map[string]time.Time)
)

func noteTokenCacheMutation() {
	tokenCacheWriteSeq.Add(1)
}

func tokenCacheKey(rawKey string) string {
	return fmt.Sprintf("token:%s", common.GenerateHMAC(rawKey))
}

func tokenAllowIpsValue(allowIps *string) string {
	if allowIps == nil {
		return ""
	}
	return *allowIps
}

func markTokenCacheDirty(hmacKey string) {
	if hmacKey == "" {
		return
	}
	sec := common.RedisKeyCacheSeconds()
	if sec <= 0 {
		sec = 60
	}
	now := time.Now()
	dirtyTokenMu.Lock()
	for k, deadline := range dirtyTokenDeadlines {
		if !now.Before(deadline) {
			delete(dirtyTokenDeadlines, k)
		}
	}
	dirtyTokenDeadlines[hmacKey] = now.Add(time.Duration(sec) * time.Second)
	dirtyTokenMu.Unlock()
}

func clearTokenCacheDirty(hmacKey string) {
	if hmacKey == "" {
		return
	}
	dirtyTokenMu.Lock()
	delete(dirtyTokenDeadlines, hmacKey)
	dirtyTokenMu.Unlock()
}

// evictDirtyTokenIfNeeded checks whether hmacKey has an unexpired failed-DEL mark.
// Returns (wasDirty=true, err=nil) when eviction succeeded (caller must bypass Redis),
// or (wasDirty=true, err!=nil) when DEL still failed (keep mark and bypass Redis).
func evictDirtyTokenIfNeeded(hmacKey string) (bool, error) {
	if hmacKey == "" {
		return false, nil
	}
	now := time.Now()
	dirtyTokenMu.Lock()
	deadline, ok := dirtyTokenDeadlines[hmacKey]
	if ok && !now.Before(deadline) {
		delete(dirtyTokenDeadlines, hmacKey)
		ok = false
	}
	dirtyTokenMu.Unlock()
	if !ok {
		return false, nil
	}
	if !common.RedisEnabled || common.RDB == nil {
		return true, fmt.Errorf("redis unavailable for dirty key eviction")
	}
	if err := common.RedisDelKey(fmt.Sprintf("token:%s", hmacKey)); err != nil {
		return true, err
	}
	clearTokenCacheDirty(hmacKey)
	return true, nil
}

// luaCheckLiveHashCore checks that KEYS[1] exists, has a positive TTL, and
// holds all 7 core fields with parseable values.
const luaCheckLiveHashCore = `
local remainField = ARGV[1]
local exists = redis.call('EXISTS', KEYS[1]) == 1
local ttl = exists and (redis.call('TTL', KEYS[1]) or -2) or -2
local validCore, idN, uidN, expN, remainN, curStatus = false, nil, nil, nil, nil, nil
if exists and ttl > 0 then
  local c = redis.call('HMGET', KEYS[1],
    'Id', 'UserId', 'SiteScope', 'ExpiredTime', remainField, 'Status', 'UnlimitedQuota')
  idN, uidN, expN, remainN, curStatus = tonumber(c[1]), tonumber(c[2]), tonumber(c[4]), tonumber(c[5]), tonumber(c[6])
  if idN and idN > 0 and uidN and uidN > 0 and c[3] and c[3] ~= ''
    and expN and remainN and curStatus and (c[7] == 'true' or c[7] == 'false') then
    validCore = true
  end
end
`

// redisSetHashScript atomically populates a full cache hash with TTL.
// When ARGV[3] == '0' (cold refill), an existing valid live hash is preserved;
// absent, no-TTL, or incomplete hashes are cleanly replaced.
var redisSetHashScript = redis.NewScript(luaCheckLiveHashCore + `
local ttlSec, overwrite = tonumber(ARGV[2]) or 0, ARGV[3] == '1'
if not overwrite and validCore then return 0 end
redis.call('DEL', KEYS[1])
if #ARGV >= 5 then
  redis.call('HSET', KEYS[1], unpack(ARGV, 4))
end
if ttlSec > 0 then redis.call('EXPIRE', KEYS[1], ttlSec) end
return 1
`)

// redisIncrQuotaScript atomically adjusts RemainQuota only when the hash is
// live (exists, positive TTL, and holds the field), preserving existing TTL.
var redisIncrQuotaScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
local ttl = redis.call('TTL', KEYS[1])
if not ttl or ttl <= 0 then return 0 end
if redis.call('HEXISTS', KEYS[1], ARGV[1]) == 0 then return 0 end
redis.call('HINCRBY', KEYS[1], ARGV[1], tonumber(ARGV[2]) or 0)
return 1
`)

// redisUpdateStatusScript runs post-commit for status toggles: updates Status
// on a valid live hash (preserving RemainQuota and TTL), or evicts a corrupt/no-TTL hash.
var redisUpdateStatusScript = redis.NewScript(luaCheckLiveHashCore + `
if not exists then return 0 end
if not validCore then
  redis.call('DEL', KEYS[1])
  return 0
end
redis.call('HSET', KEYS[1], 'Status', ARGV[2])
return 1
`)

// redisUpdateMetadataScript runs post-commit for metadata-only edits: updates
// non-quota fields on a valid live hash while preserving RemainQuota, TTL, and Disabled(2).
var redisUpdateMetadataScript = redis.NewScript(luaCheckLiveHashCore + `
if not validCore then return {0, 0} end
local nextStatus = tonumber(ARGV[3]) or curStatus
if nextStatus == 2 or curStatus == 2 then nextStatus = 2 end
redis.call('HSET', KEYS[1],
  'Name', ARGV[2], 'Status', tostring(nextStatus), 'ExpiredTime', ARGV[4],
  'ModelLimitsEnabled', ARGV[5], 'ModelLimits', ARGV[6], 'AllowIps', ARGV[7],
  'Group', ARGV[8], 'CrossGroupRetry', ARGV[9], 'SiteScope', ARGV[10])
return {1, nextStatus}
`)

// redisUpdateQuotaDeltaScript runs post-commit for relative quota edits: verifies
// the hash generation matches the pre-tx observation (returning -1 on rebuild to
// prevent double-delta), clamps live RemainQuota + delta to [0, maxQuota] in plain
// decimal, writes Go-computed status (guarding Disabled(2)), and preserves TTL.
var redisUpdateQuotaDeltaScript = redis.NewScript(luaCheckLiveHashCore + `
if not validCore then return {0, 0, 0} end
local expectedGen = ARGV[12] or ''
local curGen = redis.call('HGET', KEYS[1], '_cache_gen') or ''
if curGen ~= expectedGen then return {-1, 0, 0} end
local deltaNum, maxQuotaStr = tonumber(ARGV[2]), ARGV[3]
local maxQuota = tonumber(maxQuotaStr)
if not deltaNum or not maxQuota then return {0, 0, 0} end
local nextRemain, nextRemainStr = remainN + deltaNum, ''
if nextRemain <= 0 then
  nextRemain, nextRemainStr = 0, '0'
elseif nextRemain >= maxQuota then
  nextRemain, nextRemainStr = maxQuota, maxQuotaStr
else
  nextRemainStr = string.format('%.0f', nextRemain)
end
local nextStatus = tonumber(ARGV[13]) or curStatus
if nextStatus == 2 or curStatus == 2 then nextStatus = 2 end
redis.call('HSET', KEYS[1],
  remainField, nextRemainStr, 'UnlimitedQuota', 'false', 'Status', tostring(nextStatus),
  'Name', ARGV[5], 'ExpiredTime', ARGV[4], 'ModelLimitsEnabled', ARGV[6],
  'ModelLimits', ARGV[7], 'AllowIps', ARGV[8], 'Group', ARGV[9],
  'CrossGroupRetry', ARGV[10], 'SiteScope', ARGV[11])
return {1, nextRemain, nextStatus}
`)

func cacheSetToken(token Token) error         { return writeTokenCacheHash(token, true) }
func cacheSetTokenIfAbsent(token Token) error { return writeTokenCacheHash(token, false) }

func writeTokenCacheHash(token Token, overwrite bool) error {
	if !common.RedisEnabled || common.RDB == nil || token.Key == "" {
		return nil
	}
	hmacKey := common.GenerateHMAC(token.Key)
	if !overwrite {
		if _, err := evictDirtyTokenIfNeeded(hmacKey); err != nil {
			return err
		}
	}
	redisKey := fmt.Sprintf("token:%s", hmacKey)
	token.Clean()
	token.SiteScope = token.EffectiveSiteScope()
	overwriteFlag := "0"
	if overwrite {
		overwriteFlag = "1"
	}
	cacheGen := strconv.FormatInt(tokenCacheGenSeq.Add(1), 10)
	err := redisSetHashScript.Run(
		context.Background(), common.RDB, []string{redisKey},
		constant.TokenFiledRemainQuota, strconv.Itoa(common.RedisKeyCacheSeconds()), overwriteFlag,
		"Id", strconv.Itoa(token.Id), "UserId", strconv.Itoa(token.UserId), "Key", token.Key,
		"Status", strconv.Itoa(token.Status), "Name", token.Name,
		"CreatedTime", strconv.FormatInt(token.CreatedTime, 10),
		"AccessedTime", strconv.FormatInt(token.AccessedTime, 10),
		"ExpiredTime", strconv.FormatInt(token.ExpiredTime, 10),
		constant.TokenFiledRemainQuota, strconv.Itoa(token.RemainQuota),
		"UnlimitedQuota", strconv.FormatBool(token.UnlimitedQuota),
		"ModelLimitsEnabled", strconv.FormatBool(token.ModelLimitsEnabled),
		"ModelLimits", token.ModelLimits, "AllowIps", tokenAllowIpsValue(token.AllowIps),
		"UsedQuota", strconv.Itoa(token.UsedQuota), "Group", token.Group,
		"CrossGroupRetry", strconv.FormatBool(token.CrossGroupRetry),
		"SiteScope", token.SiteScope, "TeamID", strconv.Itoa(token.TeamID),
		"Managed", strconv.FormatBool(token.Managed),
		"CanEnable", strconv.FormatBool(token.CanEnable),
		cacheGenHashField, cacheGen,
	).Err()
	if err == nil && overwrite {
		clearTokenCacheDirty(hmacKey)
	}
	return err
}

func cacheDeleteToken(key string) error {
	noteTokenCacheMutation()
	if !common.RedisEnabled || common.RDB == nil || key == "" {
		return nil
	}
	hmacKey := common.GenerateHMAC(key)
	err := common.RedisDelKey(fmt.Sprintf("token:%s", hmacKey))
	if err == nil {
		clearTokenCacheDirty(hmacKey)
	}
	return err
}

func invalidateTokenCacheAfterCommit(key string) {
	noteTokenCacheMutation()
	if !common.RedisEnabled || common.RDB == nil || key == "" {
		return
	}
	hmacKey := common.GenerateHMAC(key)
	redisKey := fmt.Sprintf("token:%s", hmacKey)
	if err := common.RedisDelKey(redisKey); err != nil {
		if retryErr := common.RedisDelKey(redisKey); retryErr != nil {
			common.SysLog("failed to invalidate token cache after commit: " + retryErr.Error())
			markTokenCacheDirty(hmacKey)
			return
		}
	}
	clearTokenCacheDirty(hmacKey)
}

func cacheIncrTokenQuota(key string, increment int64) error {
	if !common.RedisEnabled || common.RDB == nil || key == "" {
		return nil
	}
	return redisIncrQuotaScript.Run(
		context.Background(), common.RDB, []string{tokenCacheKey(key)},
		constant.TokenFiledRemainQuota, strconv.FormatInt(increment, 10),
	).Err()
}

func cacheDecrTokenQuota(key string, decrement int64) error {
	return cacheIncrTokenQuota(key, -decrement)
}

func cacheUpdateTokenStatus(key string, status int) error {
	if !common.RedisEnabled || common.RDB == nil || key == "" {
		return nil
	}
	return redisUpdateStatusScript.Run(
		context.Background(), common.RDB, []string{tokenCacheKey(key)},
		constant.TokenFiledRemainQuota, strconv.Itoa(status),
	).Err()
}

func cacheUpdateTokenMetadata(token Token) (bool, int, error) {
	if !common.RedisEnabled || common.RDB == nil || token.Key == "" {
		return false, 0, nil
	}
	res, err := redisUpdateMetadataScript.Run(
		context.Background(), common.RDB, []string{tokenCacheKey(token.Key)},
		constant.TokenFiledRemainQuota, token.Name, strconv.Itoa(token.Status),
		strconv.FormatInt(token.ExpiredTime, 10), strconv.FormatBool(token.ModelLimitsEnabled),
		token.ModelLimits, tokenAllowIpsValue(token.AllowIps), token.Group,
		strconv.FormatBool(token.CrossGroupRetry), token.EffectiveSiteScope(),
	).Int64Slice()
	if err != nil || len(res) < 2 || res[0] != 1 {
		return false, 0, err
	}
	return true, int(res[1]), nil
}

func cacheUpdateTokenWithQuotaDelta(token Token, delta int, maxQuota int, expectedGen string) (int64, int, int, error) {
	if !common.RedisEnabled || common.RDB == nil || token.Key == "" {
		return 0, 0, 0, nil
	}
	res, err := redisUpdateQuotaDeltaScript.Run(
		context.Background(), common.RDB, []string{tokenCacheKey(token.Key)},
		constant.TokenFiledRemainQuota, strconv.FormatInt(int64(delta), 10),
		strconv.FormatInt(int64(maxQuota), 10), strconv.FormatInt(token.ExpiredTime, 10),
		token.Name, strconv.FormatBool(token.ModelLimitsEnabled), token.ModelLimits,
		tokenAllowIpsValue(token.AllowIps), token.Group,
		strconv.FormatBool(token.CrossGroupRetry), token.EffectiveSiteScope(),
		expectedGen, strconv.Itoa(token.Status),
	).Int64Slice()
	if err != nil || len(res) < 3 {
		return 0, 0, 0, err
	}
	return res[0], int(res[1]), int(res[2]), nil
}

type parsedTokenCoreFields struct {
	id        int
	userId    int
	siteScope string
	expired   int64
	remain    int
	status    int
	unlimited bool
	cacheGen  string
}

func parseValidTokenCoreFields(vals []any) (parsedTokenCoreFields, bool) {
	if len(vals) < 7 {
		return parsedTokenCoreFields{}, false
	}
	var strs [7]string
	for i := range strs {
		s, ok := vals[i].(string)
		if !ok || s == "" {
			return parsedTokenCoreFields{}, false
		}
		strs[i] = s
	}
	id, err := strconv.Atoi(strs[0])
	if err != nil || id <= 0 {
		return parsedTokenCoreFields{}, false
	}
	userId, err := strconv.Atoi(strs[1])
	if err != nil || userId <= 0 {
		return parsedTokenCoreFields{}, false
	}
	expired, err := strconv.ParseInt(strs[3], 10, 64)
	if err != nil {
		return parsedTokenCoreFields{}, false
	}
	remain, err := strconv.Atoi(strs[4])
	if err != nil {
		return parsedTokenCoreFields{}, false
	}
	status, err := strconv.Atoi(strs[5])
	if err != nil {
		return parsedTokenCoreFields{}, false
	}
	if strs[6] != "true" && strs[6] != "false" {
		return parsedTokenCoreFields{}, false
	}
	cacheGen := ""
	if len(vals) >= 8 {
		if s, ok := vals[7].(string); ok {
			cacheGen = s
		}
	}
	return parsedTokenCoreFields{
		id: id, userId: userId, siteScope: strs[2], expired: expired,
		remain: remain, status: status, unlimited: strs[6] == "true", cacheGen: cacheGen,
	}, true
}

func decodeTokenHash(fields map[string]string) (*Token, error) {
	core, ok := parseValidTokenCoreFields([]any{
		fields["Id"], fields["UserId"], fields["SiteScope"], fields["ExpiredTime"],
		fields[constant.TokenFiledRemainQuota], fields["Status"], fields["UnlimitedQuota"],
	})
	if !ok {
		return nil, fmt.Errorf("incomplete token hash")
	}
	token := &Token{
		Id: core.id, UserId: core.userId, SiteScope: core.siteScope,
		ExpiredTime: core.expired, RemainQuota: core.remain, Status: core.status,
		UnlimitedQuota: core.unlimited, Name: fields["Name"],
		ModelLimits: fields["ModelLimits"], Group: fields["Group"],
	}
	if v := fields["AllowIps"]; v != "" {
		token.AllowIps = &v
	}
	var err error
	if v := fields["CreatedTime"]; v != "" {
		if token.CreatedTime, err = strconv.ParseInt(v, 10, 64); err != nil {
			return nil, fmt.Errorf("parse CreatedTime: %w", err)
		}
	}
	if v := fields["AccessedTime"]; v != "" {
		if token.AccessedTime, err = strconv.ParseInt(v, 10, 64); err != nil {
			return nil, fmt.Errorf("parse AccessedTime: %w", err)
		}
	}
	if v := fields["UsedQuota"]; v != "" {
		if token.UsedQuota, err = strconv.Atoi(v); err != nil {
			return nil, fmt.Errorf("parse UsedQuota: %w", err)
		}
	}
	if v := fields["ModelLimitsEnabled"]; v != "" {
		if token.ModelLimitsEnabled, err = strconv.ParseBool(v); err != nil {
			return nil, fmt.Errorf("parse ModelLimitsEnabled: %w", err)
		}
	}
	if v := fields["CrossGroupRetry"]; v != "" {
		if token.CrossGroupRetry, err = strconv.ParseBool(v); err != nil {
			return nil, fmt.Errorf("parse CrossGroupRetry: %w", err)
		}
	}
	if v := fields["TeamID"]; v != "" {
		if token.TeamID, err = strconv.Atoi(v); err != nil {
			return nil, fmt.Errorf("parse TeamID: %w", err)
		}
	}
	return token, nil
}

func resolveTokenCoreCmds(ttlCmd *redis.DurationCmd, hmCmd *redis.SliceCmd) (parsedTokenCoreFields, bool) {
	if ttl, err := ttlCmd.Result(); err != nil || ttl <= 0 {
		return parsedTokenCoreFields{}, false
	}
	vals, err := hmCmd.Result()
	if err != nil {
		return parsedTokenCoreFields{}, false
	}
	return parseValidTokenCoreFields(vals)
}

// cacheGetTokenByKey reads and validates a cached token hash in one pipelined
// round-trip; dirty, missing, persistent/no-TTL, or incomplete hashes fall back to DB.
func cacheGetTokenByKey(key string) (*Token, error) {
	if !common.RedisEnabled || common.RDB == nil {
		return nil, fmt.Errorf("redis is not enabled")
	}
	hmacKey := common.GenerateHMAC(key)
	if wasDirty, err := evictDirtyTokenIfNeeded(hmacKey); wasDirty {
		if err != nil {
			return nil, fmt.Errorf("dirty token cache pending eviction: %w", err)
		}
		return nil, fmt.Errorf("dirty token cache evicted: token:%s", hmacKey)
	}
	redisKey := fmt.Sprintf("token:%s", hmacKey)
	ctx := context.Background()
	pipe := common.RDB.Pipeline()
	ttlCmd := pipe.TTL(ctx, redisKey)
	hgetallCmd := pipe.HGetAll(ctx, redisKey)
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	if ttl, err := ttlCmd.Result(); err != nil || ttl <= 0 {
		return nil, fmt.Errorf("expired or persistent token hash without ttl in redis: %s", redisKey)
	}
	fields, err := hgetallCmd.Result()
	if err != nil {
		return nil, err
	}
	token, err := decodeTokenHash(fields)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, redisKey)
	}
	token.Key = key
	return token, nil
}

func cacheGetTokenCoreState(key string) (parsedTokenCoreFields, bool) {
	if !common.RedisEnabled || common.RDB == nil || key == "" {
		return parsedTokenCoreFields{}, false
	}
	hmacKey := common.GenerateHMAC(key)
	if wasDirty, _ := evictDirtyTokenIfNeeded(hmacKey); wasDirty {
		return parsedTokenCoreFields{}, false
	}
	redisKey := fmt.Sprintf("token:%s", hmacKey)
	ctx := context.Background()
	pipe := common.RDB.Pipeline()
	ttlCmd := pipe.TTL(ctx, redisKey)
	hmCmd := pipe.HMGet(ctx, redisKey, tokenCoreWithGenFields...)
	if _, err := pipe.Exec(ctx); err != nil {
		return parsedTokenCoreFields{}, false
	}
	return resolveTokenCoreCmds(ttlCmd, hmCmd)
}

// OverlayCachedTokenStates overlays live Redis token state onto DB-loaded tokens
// in one pipelined round-trip so list/detail/enable checks agree with TokenAuth
// even when BATCH_UPDATE_ENABLED delays DB quota flushes.
func OverlayCachedTokenStates(tokens []*Token) {
	if !common.RedisEnabled || common.RDB == nil || len(tokens) == 0 {
		return
	}
	type pending struct {
		token  *Token
		ttlCmd *redis.DurationCmd
		hmCmd  *redis.SliceCmd
	}
	ctx := context.Background()
	pipe := common.RDB.Pipeline()
	items := make([]pending, 0, len(tokens))
	for _, token := range tokens {
		if token == nil || token.Key == "" {
			continue
		}
		hmacKey := common.GenerateHMAC(token.Key)
		if wasDirty, _ := evictDirtyTokenIfNeeded(hmacKey); wasDirty {
			continue
		}
		redisKey := fmt.Sprintf("token:%s", hmacKey)
		items = append(items, pending{
			token:  token,
			ttlCmd: pipe.TTL(ctx, redisKey),
			hmCmd:  pipe.HMGet(ctx, redisKey, tokenCoreFields...),
		})
	}
	if len(items) == 0 {
		return
	}
	_, _ = pipe.Exec(ctx)
	for _, item := range items {
		core, ok := resolveTokenCoreCmds(item.ttlCmd, item.hmCmd)
		if !ok {
			continue
		}
		if (item.token.Id > 0 && core.id != item.token.Id) || (item.token.UserId > 0 && core.userId != item.token.UserId) {
			continue
		}
		item.token.Status = core.status
		item.token.ExpiredTime = core.expired
		item.token.RemainQuota = core.remain
		item.token.UnlimitedQuota = core.unlimited
	}
}
