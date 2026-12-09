package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

const (
	uploadUsageGuardWindow        = 24 * time.Hour
	uploadUsageBaseFiles24h       = int64(500)
	uploadUsageBaseBytes24h       = MediaToolVideoMaxBytes // 1 GiB base so a first media_tool upload never deadlocks
	uploadUsageFilesPerGeneration = int64(50)
	uploadUsageBytesPerGeneration = int64(1 << 30) // +1 GiB allowance per generation call
	uploadUsageGuardKeyPrefix     = "uploadGuard:24h:u:"
)

// UploadUsageSnapshot reports a user's 24h reference upload vs. generation
// activity counts for abuse auditing and enforcement.
type UploadUsageSnapshot struct {
	Uploads       int64
	Bytes         int64
	Generations   int64
	AllowedFiles  int64
	AllowedBytes  int64
	WindowSeconds int64
}

type uploadUsageBucket struct {
	uploads     int64
	bytes       int64
	generations int64
	expiresAt   time.Time
}

var (
	memoryUploadUsageMu      sync.Mutex
	memoryUploadUsageBuckets = map[int]*uploadUsageBucket{}
	uploadUsageNow           = time.Now
)

// Atomic check-and-reserve in Redis: prevents concurrent bursts from bypassing
// the 24h cap via read-then-increment races and returns remaining TTL.
var redisUploadUsageReserveScript = redis.NewScript(`
local key = KEYS[1]
local incBytes = tonumber(ARGV[1])
local baseFiles = tonumber(ARGV[2])
local baseBytes = tonumber(ARGV[3])
local filesPerGen = tonumber(ARGV[4])
local bytesPerGen = tonumber(ARGV[5])
local windowSec = tonumber(ARGV[6])

local uploads = tonumber(redis.call('HGET', key, 'uploads') or '0')
local bytes = tonumber(redis.call('HGET', key, 'bytes') or '0')
local gens = tonumber(redis.call('HGET', key, 'generations') or '0')
local allowedFiles = baseFiles + gens * filesPerGen
local allowedBytes = baseBytes + gens * bytesPerGen

local ttl = redis.call('TTL', key)
if ttl < 0 then
  ttl = windowSec
end

if uploads + 1 > allowedFiles or bytes + incBytes > allowedBytes then
  return {0, uploads, bytes, gens, ttl}
end

uploads = redis.call('HINCRBY', key, 'uploads', 1)
if incBytes > 0 then
  bytes = redis.call('HINCRBY', key, 'bytes', incBytes)
end
if redis.call('TTL', key) < 0 then
  redis.call('EXPIRE', key, windowSec)
  ttl = windowSec
end
return {1, uploads, bytes, gens, ttl}
`)

var redisUploadUsageReleaseScript = redis.NewScript(`
local key = KEYS[1]
local decBytes = tonumber(ARGV[1])
if redis.call('EXISTS', key) == 0 then
  return 0
end
local uploads = tonumber(redis.call('HGET', key, 'uploads') or '0')
if uploads > 0 then
  redis.call('HINCRBY', key, 'uploads', -1)
end
if decBytes > 0 then
  local bytes = tonumber(redis.call('HGET', key, 'bytes') or '0')
  if bytes > decBytes then
    redis.call('HINCRBY', key, 'bytes', -decBytes)
  elseif bytes > 0 then
    redis.call('HSET', key, 'bytes', 0)
  end
end
return 1
`)

var redisUploadUsageIncrGenScript = redis.NewScript(`
local key = KEYS[1]
local ttl = tonumber(ARGV[1])
local nextVal = redis.call('HINCRBY', key, 'generations', 1)
if redis.call('TTL', key) < 0 then
  redis.call('EXPIRE', key, ttl)
end
return nextVal
`)

func uploadUsageAllowance(generations int64) (int64, int64) {
	if generations < 0 {
		generations = 0
	}
	return uploadUsageBaseFiles24h + generations*uploadUsageFilesPerGeneration,
		uploadUsageBaseBytes24h + generations*uploadUsageBytesPerGeneration
}

func parseRedisInt64(raw any) int64 {
	if raw == nil {
		return 0
	}
	switch v := raw.(type) {
	case int64:
		return v
	case string:
		var parsed int64
		_, _ = fmt.Sscan(v, &parsed)
		return parsed
	default:
		return 0
	}
}

// TryReserveReferenceUploadUsage atomically checks and reserves one upload
// session (count + declared bytes) against the user's 24h upload-vs-usage cap.
// Call ReleaseReferenceUploadUsage if ticket creation subsequently fails.
func TryReserveReferenceUploadUsage(ctx context.Context, userID int, incomingBytes int64) (bool, UploadUsageSnapshot) {
	if userID <= 0 {
		return true, UploadUsageSnapshot{}
	}
	if incomingBytes < 0 {
		incomingBytes = 0
	}
	windowSec := int64(uploadUsageGuardWindow / time.Second)
	if common.RedisEnabled && common.RDB != nil {
		key := fmt.Sprintf("%s%d", uploadUsageGuardKeyPrefix, userID)
		res, err := redisUploadUsageReserveScript.Run(ctx, common.RDB, []string{key},
			incomingBytes,
			uploadUsageBaseFiles24h,
			uploadUsageBaseBytes24h,
			uploadUsageFilesPerGeneration,
			uploadUsageBytesPerGeneration,
			windowSec,
		).Result()
		if err == nil {
			if arr, ok := res.([]any); ok && len(arr) >= 5 {
				allowed := parseRedisInt64(arr[0]) == 1
				gens := parseRedisInt64(arr[3])
				allowedFiles, allowedBytes := uploadUsageAllowance(gens)
				ttl := parseRedisInt64(arr[4])
				if ttl <= 0 {
					ttl = windowSec
				}
				return allowed, UploadUsageSnapshot{
					Uploads:       parseRedisInt64(arr[1]),
					Bytes:         parseRedisInt64(arr[2]),
					Generations:   gens,
					AllowedFiles:  allowedFiles,
					AllowedBytes:  allowedBytes,
					WindowSeconds: ttl,
				}
			}
		} else {
			common.SysLog(fmt.Sprintf("upload usage guard Redis reserve fallback for user %d: %v", userID, err))
		}
	}

	now := uploadUsageNow()
	memoryUploadUsageMu.Lock()
	defer memoryUploadUsageMu.Unlock()
	if len(memoryUploadUsageBuckets) > 4096 {
		for uid, b := range memoryUploadUsageBuckets {
			if !now.Before(b.expiresAt) {
				delete(memoryUploadUsageBuckets, uid)
			}
		}
	}
	bucket := memoryUploadUsageBuckets[userID]
	if bucket == nil || !now.Before(bucket.expiresAt) {
		bucket = &uploadUsageBucket{expiresAt: now.Add(uploadUsageGuardWindow)}
		memoryUploadUsageBuckets[userID] = bucket
	}
	allowedFiles, allowedBytes := uploadUsageAllowance(bucket.generations)
	remaining := int64(bucket.expiresAt.Sub(now) / time.Second)
	if remaining <= 0 {
		remaining = windowSec
	}
	if bucket.uploads+1 > allowedFiles || bucket.bytes+incomingBytes > allowedBytes {
		return false, UploadUsageSnapshot{
			Uploads:       bucket.uploads,
			Bytes:         bucket.bytes,
			Generations:   bucket.generations,
			AllowedFiles:  allowedFiles,
			AllowedBytes:  allowedBytes,
			WindowSeconds: remaining,
		}
	}
	bucket.uploads++
	bucket.bytes += incomingBytes
	return true, UploadUsageSnapshot{
		Uploads:       bucket.uploads,
		Bytes:         bucket.bytes,
		Generations:   bucket.generations,
		AllowedFiles:  allowedFiles,
		AllowedBytes:  allowedBytes,
		WindowSeconds: remaining,
	}
}

// ReleaseReferenceUploadUsage rolls back a reservation when session creation
// fails before a ticket is returned to the caller.
func ReleaseReferenceUploadUsage(ctx context.Context, userID int, declaredBytes int64) {
	if userID <= 0 {
		return
	}
	if declaredBytes < 0 {
		declaredBytes = 0
	}
	if common.RedisEnabled && common.RDB != nil {
		key := fmt.Sprintf("%s%d", uploadUsageGuardKeyPrefix, userID)
		if err := redisUploadUsageReleaseScript.Run(ctx, common.RDB, []string{key}, declaredBytes).Err(); err == nil {
			return
		}
	}
	now := uploadUsageNow()
	memoryUploadUsageMu.Lock()
	defer memoryUploadUsageMu.Unlock()
	bucket := memoryUploadUsageBuckets[userID]
	if bucket == nil || !now.Before(bucket.expiresAt) {
		return
	}
	if bucket.uploads > 0 {
		bucket.uploads--
	}
	if bucket.bytes > declaredBytes {
		bucket.bytes -= declaredBytes
	} else {
		bucket.bytes = 0
	}
}

// RecordReferenceUploadUsageActivity records that an authenticated user
// dispatched a compute generation request, expanding their 24h upload allowance.
func RecordReferenceUploadUsageActivity(ctx context.Context, userID int) {
	if userID <= 0 {
		return
	}
	if common.RedisEnabled && common.RDB != nil {
		key := fmt.Sprintf("%s%d", uploadUsageGuardKeyPrefix, userID)
		if err := redisUploadUsageIncrGenScript.Run(ctx, common.RDB, []string{key}, int64(uploadUsageGuardWindow/time.Second)).Err(); err == nil {
			return
		}
	}
	now := uploadUsageNow()
	memoryUploadUsageMu.Lock()
	defer memoryUploadUsageMu.Unlock()
	bucket := memoryUploadUsageBuckets[userID]
	if bucket == nil || !now.Before(bucket.expiresAt) {
		bucket = &uploadUsageBucket{expiresAt: now.Add(uploadUsageGuardWindow)}
		memoryUploadUsageBuckets[userID] = bucket
	}
	bucket.generations++
}

func resetUploadUsageGuardForTest() {
	memoryUploadUsageMu.Lock()
	defer memoryUploadUsageMu.Unlock()
	memoryUploadUsageBuckets = map[int]*uploadUsageBucket{}
}
