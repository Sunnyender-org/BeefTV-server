package middleware

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

const (
	relayIngressLeaseTTL             = 2 * time.Minute
	relayIngressHeartbeatEvery       = 30 * time.Second
	relayIngressRedisKeyTTL          = 2 * relayIngressLeaseTTL
	relayIngressMemoryIdleTTL        = 5 * time.Minute
	relayIngressConcurrencyKeyPrefix = "relayIngress:concurrency:ip:"
)

type relayConcurrencyLeaseStore interface {
	TryAcquire(ctx context.Context, subjectKey, requestID string, limit int) (bool, error)
	Refresh(ctx context.Context, subjectKey, requestID string) error
	Release(ctx context.Context, subjectKey, requestID string) error
}

type relayConcurrencyLeaseCounter interface {
	Count(ctx context.Context, subjectKey string) (int, error)
}

type relayIngressStore interface {
	AllowRate(ctx context.Context, clientIP string, ratePerSecond, burst int) (bool, error)
	relayConcurrencyLeaseStore
}

var redisRelayIngressRateScript = redis.NewScript(`
local now = redis.call('TIME')
local now_ms = tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000)
local rate = tonumber(ARGV[1])
local capacity = tonumber(ARGV[2])
local ttl_ms = tonumber(ARGV[3])

local bucket = redis.call('HMGET', KEYS[1], 'tokens', 'last_ms')
local tokens = tonumber(bucket[1])
local last_ms = tonumber(bucket[2])
if not tokens or not last_ms then
  tokens = capacity
else
  local elapsed_ms = math.max(0, now_ms - last_ms)
  tokens = math.min(capacity, tokens + (elapsed_ms * rate / 1000))
end

local allowed = 0
if tokens >= 1 then
  tokens = tokens - 1
  allowed = 1
end

redis.call('HMSET', KEYS[1], 'tokens', tokens, 'last_ms', now_ms)
redis.call('PEXPIRE', KEYS[1], ttl_ms)
return allowed
`)

var redisRelayIngressAcquireScript = redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
local count = redis.call('ZCARD', KEYS[1])
if count >= tonumber(ARGV[3]) then
  redis.call('PEXPIRE', KEYS[1], ARGV[5])
  return 0
end
redis.call('ZADD', KEYS[1], ARGV[2], ARGV[4])
redis.call('PEXPIRE', KEYS[1], ARGV[5])
return 1
`)

var redisRelayIngressRefreshScript = redis.NewScript(`
if not redis.call('ZSCORE', KEYS[1], ARGV[2]) then
  return 0
end
redis.call('ZADD', KEYS[1], 'XX', ARGV[1], ARGV[2])
redis.call('PEXPIRE', KEYS[1], ARGV[3])
return 1
`)

var redisRelayIngressReleaseScript = redis.NewScript(`
redis.call('ZREM', KEYS[1], ARGV[1])
local count = redis.call('ZCARD', KEYS[1])
if count == 0 then
  redis.call('DEL', KEYS[1])
else
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return count
`)

type redisRelayConcurrencyLeaseStore struct {
	client    *redis.Client
	keyPrefix string
	now       func() time.Time
}

func (s *redisRelayConcurrencyLeaseStore) TryAcquire(ctx context.Context, subjectKey, requestID string, limit int) (bool, error) {
	now := s.now()
	result, err := redisRelayIngressAcquireScript.Run(
		ctx,
		s.client,
		[]string{s.keyPrefix + subjectKey},
		now.UnixMilli(),
		now.Add(relayIngressLeaseTTL).UnixMilli(),
		limit,
		requestID,
		relayIngressRedisKeyTTL.Milliseconds(),
	).Int()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

func (s *redisRelayConcurrencyLeaseStore) Refresh(ctx context.Context, subjectKey, requestID string) error {
	now := s.now()
	return redisRelayIngressRefreshScript.Run(
		ctx,
		s.client,
		[]string{s.keyPrefix + subjectKey},
		now.Add(relayIngressLeaseTTL).UnixMilli(),
		requestID,
		relayIngressRedisKeyTTL.Milliseconds(),
	).Err()
}

var redisRelayIngressCountScript = redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
return redis.call('ZCARD', KEYS[1])
`)

func (s *redisRelayConcurrencyLeaseStore) Count(ctx context.Context, subjectKey string) (int, error) {
	now := s.now()
	return redisRelayIngressCountScript.Run(
		ctx,
		s.client,
		[]string{s.keyPrefix + subjectKey},
		now.UnixMilli(),
	).Int()
}

func (s *redisRelayConcurrencyLeaseStore) Release(ctx context.Context, subjectKey, requestID string) error {
	return redisRelayIngressReleaseScript.Run(
		ctx,
		s.client,
		[]string{s.keyPrefix + subjectKey},
		requestID,
		relayIngressRedisKeyTTL.Milliseconds(),
	).Err()
}

type redisRelayIngressStore struct {
	redisRelayConcurrencyLeaseStore
}

func (s *redisRelayIngressStore) AllowRate(ctx context.Context, clientIP string, ratePerSecond, burst int) (bool, error) {
	refillDuration := time.Duration(burst) * time.Second / time.Duration(ratePerSecond)
	stateTTL := 2 * refillDuration
	if stateTTL < time.Minute {
		stateTTL = time.Minute
	}
	result, err := redisRelayIngressRateScript.Run(
		ctx,
		s.client,
		[]string{relayIngressRateRedisKey(clientIP)},
		ratePerSecond,
		burst,
		stateTTL.Milliseconds(),
	).Int()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

func relayIngressRateRedisKey(clientIP string) string {
	return "relayIngress:rate:ip:" + clientIP
}

func relayIngressConcurrencyRedisKey(clientIP string) string {
	return relayIngressConcurrencyKeyPrefix + clientIP
}

type relayIngressBucket struct {
	tokens    float64
	updatedAt time.Time
}

type memoryRelayIngressStore struct {
	mu          sync.Mutex
	buckets     map[string]relayIngressBucket
	leases      map[string]map[string]time.Time
	now         func() time.Time
	lastCleanup time.Time
}

func newMemoryRelayIngressStore() *memoryRelayIngressStore {
	return &memoryRelayIngressStore{
		buckets: make(map[string]relayIngressBucket),
		leases:  make(map[string]map[string]time.Time),
		now:     time.Now,
	}
}

func (s *memoryRelayIngressStore) AllowRate(_ context.Context, clientIP string, ratePerSecond, burst int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	s.cleanupIdleBuckets(now)
	bucket, exists := s.buckets[clientIP]
	if !exists {
		bucket = relayIngressBucket{tokens: float64(burst), updatedAt: now}
	} else {
		elapsed := now.Sub(bucket.updatedAt).Seconds()
		if elapsed > 0 {
			bucket.tokens = min(float64(burst), bucket.tokens+elapsed*float64(ratePerSecond))
		}
		bucket.updatedAt = now
	}
	if bucket.tokens < 1 {
		s.buckets[clientIP] = bucket
		return false, nil
	}
	bucket.tokens--
	s.buckets[clientIP] = bucket
	return true, nil
}

func (s *memoryRelayIngressStore) TryAcquire(_ context.Context, clientIP, requestID string, limit int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	leases := s.leases[clientIP]
	if leases == nil {
		leases = make(map[string]time.Time)
		s.leases[clientIP] = leases
	}
	for id, expiresAt := range leases {
		if !expiresAt.After(now) {
			delete(leases, id)
		}
	}
	if len(leases) >= limit {
		return false, nil
	}
	leases[requestID] = now.Add(relayIngressLeaseTTL)
	return true, nil
}

func (s *memoryRelayIngressStore) Refresh(_ context.Context, clientIP, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if leases := s.leases[clientIP]; leases != nil {
		if _, exists := leases[requestID]; exists {
			leases[requestID] = s.now().Add(relayIngressLeaseTTL)
		}
	}
	return nil
}

func (s *memoryRelayIngressStore) Count(_ context.Context, clientIP string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	leases := s.leases[clientIP]
	if len(leases) == 0 {
		return 0, nil
	}
	for id, expiresAt := range leases {
		if !expiresAt.After(now) {
			delete(leases, id)
		}
	}
	if len(leases) == 0 {
		delete(s.leases, clientIP)
		return 0, nil
	}
	return len(leases), nil
}

func (s *memoryRelayIngressStore) Release(_ context.Context, clientIP, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if leases := s.leases[clientIP]; leases != nil {
		delete(leases, requestID)
		if len(leases) == 0 {
			delete(s.leases, clientIP)
		}
	}
	return nil
}

func (s *memoryRelayIngressStore) cleanupIdleBuckets(now time.Time) {
	if !s.lastCleanup.IsZero() && now.Sub(s.lastCleanup) < time.Minute {
		return
	}
	for clientIP, bucket := range s.buckets {
		if now.Sub(bucket.updatedAt) >= relayIngressMemoryIdleTTL {
			delete(s.buckets, clientIP)
		}
	}
	for clientIP, leases := range s.leases {
		for requestID, expiresAt := range leases {
			if !expiresAt.After(now) {
				delete(leases, requestID)
			}
		}
		if len(leases) == 0 {
			delete(s.leases, clientIP)
		}
	}
	s.lastCleanup = now
}

var fallbackRelayIngressStore = newMemoryRelayIngressStore()

func currentRelayIngressStore() relayIngressStore {
	if common.RedisEnabled && common.RDB != nil {
		return &redisRelayIngressStore{
			redisRelayConcurrencyLeaseStore: redisRelayConcurrencyLeaseStore{
				client:    common.RDB,
				keyPrefix: relayIngressConcurrencyKeyPrefix,
				now:       time.Now,
			},
		}
	}
	return fallbackRelayIngressStore
}

// RelayIngressLimit protects model relay endpoints only. It intentionally
// excludes normal web/static/admin traffic so users sharing one NAT address do
// not consume their API budget by loading the dashboard. Rejected requests are
// never queued; clients receive 429 plus Retry-After and may retry explicitly.
func RelayIngressLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !shouldLimitRelayIngress(c.Request) {
			c.Next()
			return
		}

		releaseShadow := observeGlobalConcurrencyShadow(c)
		defer releaseShadow()

		cfg := common.GetRelayIngressLimitConfig()
		if !cfg.Enabled {
			c.Next()
			return
		}

		clientIP := requestClientIP(c)
		store := currentRelayIngressStore()
		if cfg.RatePerSecond > 0 && cfg.Burst > 0 {
			allowed, err := store.AllowRate(c.Request.Context(), clientIP, cfg.RatePerSecond, cfg.Burst)
			if err != nil && store != fallbackRelayIngressStore {
				common.SysLog(fmt.Sprintf("relay ingress Redis rate limit failed, using local fallback: %v", err))
				store = fallbackRelayIngressStore
				allowed, err = store.AllowRate(c.Request.Context(), clientIP, cfg.RatePerSecond, cfg.Burst)
			}
			if err != nil {
				abortWithOpenAiMessage(c, http.StatusInternalServerError, "relay_ingress_rate_limit_check_failed")
				return
			}
			if !allowed {
				msg := "当前 IP 的请求速率已达到上限，请稍后重试"
				if c != nil && c.Request != nil && service.ResolveSiteContext(c.Request.Host).SiteVariant == "global" {
					msg = "Request rate limit reached for this IP. Please retry later."
				}
				abortRelayIngressLimited(c, "ip_rate_limit_reached", msg)
				return
			}
		}

		if cfg.MaxConcurrentPerIP <= 0 {
			c.Next()
			return
		}

		requestID := c.GetString(common.RequestIdKey)
		if requestID == "" {
			requestID = common.GetUUID()
		}
		acquired, err := store.TryAcquire(c.Request.Context(), clientIP, requestID, cfg.MaxConcurrentPerIP)
		if err != nil && store != fallbackRelayIngressStore {
			common.SysLog(fmt.Sprintf("relay ingress Redis concurrency limit failed, using local fallback: %v", err))
			store = fallbackRelayIngressStore
			acquired, err = store.TryAcquire(c.Request.Context(), clientIP, requestID, cfg.MaxConcurrentPerIP)
		}
		if err != nil {
			abortWithOpenAiMessage(c, http.StatusInternalServerError, "relay_ingress_concurrency_limit_check_failed")
			return
		}
		if !acquired {
			msg := "当前 IP 的并发请求已达到上限，请稍后重试"
			if c != nil && c.Request != nil && service.ResolveSiteContext(c.Request.Host).SiteVariant == "global" {
				msg = "Concurrent request limit reached for this IP. Please retry later."
			}
			abortRelayIngressLimited(c, "ip_concurrency_limit_reached", msg)
			return
		}

		heartbeatCtx, stopHeartbeat := context.WithCancel(context.Background())
		go keepRelayIngressLeaseAlive(heartbeatCtx, store, clientIP, requestID)
		defer func() {
			stopHeartbeat()
			releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := store.Release(releaseCtx, clientIP, requestID); err != nil {
				common.SysLog(fmt.Sprintf("failed to release relay ingress lease for IP %s: %v", clientIP, err))
			}
		}()

		c.Next()
	}
}

func abortRelayIngressLimited(c *gin.Context, code, message string) {
	c.Header("Retry-After", "1")
	c.Header("X-BeefAPI-Limit-Scope", "relay-ip")
	c.Header("x-should-retry", "true")
	if c.GetString(service.MediaTaskRefContextKey) != "" || c.Request.URL.Path == "/v1/media/tasks" {
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{
				"code":       code,
				"category":   "rate_limit",
				"message":    message,
				"request_id": c.GetString(common.RequestIdKey),
			},
		})
		return
	}
	abortWithOpenAiMessage(c, http.StatusTooManyRequests, message, types.ErrorCode(code))
}

func keepRelayIngressLeaseAlive(ctx context.Context, store relayIngressStore, clientIP, requestID string) {
	ticker := time.NewTicker(relayIngressHeartbeatEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refreshCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := store.Refresh(refreshCtx, clientIP, requestID)
			cancel()
			if err != nil {
				common.SysLog(fmt.Sprintf("failed to refresh relay ingress lease for IP %s: %v", clientIP, err))
			}
		}
	}
}

func shouldLimitRelayIngress(request *http.Request) bool {
	if request == nil || request.Method == http.MethodOptions {
		return false
	}
	path := request.URL.Path
	if path == "/v1/images/proxy" || strings.HasPrefix(path, "/v1/audio/voice-previews/") {
		return false
	}
	if hasRelayPathPrefix(path, "/v1") ||
		hasRelayPathPrefix(path, "/v1beta") ||
		hasRelayPathPrefix(path, "/mj") ||
		hasRelayPathPrefix(path, "/suno") {
		return true
	}
	if path == "/responses" || path == "/responses/compact" ||
		path == "/backend-api/codex/responses" || path == "/backend-api/codex/responses/compact" {
		return true
	}
	segments := strings.Split(strings.Trim(path, "/"), "/")
	return len(segments) >= 2 && segments[1] == "mj"
}

func hasRelayPathPrefix(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}
