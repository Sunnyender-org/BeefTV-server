package middleware

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

const (
	globalConcurrencyShadowLeaseTTL = 2 * time.Minute
	globalConcurrencyShadowKeyTTL   = 2 * globalConcurrencyShadowLeaseTTL
	globalConcurrencyShadowRefresh  = 30 * time.Second
	globalConcurrencyShadowLogEvery = 30 * time.Second
	globalConcurrencyShadowRedisKey = "relayIngress:shadow:global"
)

var redisGlobalConcurrencyShadowAcquireScript = redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
redis.call('ZADD', KEYS[1], ARGV[2], ARGV[3])
redis.call('PEXPIRE', KEYS[1], ARGV[4])
return redis.call('ZCARD', KEYS[1])
`)

// GlobalConcurrencyShadowStats is an observe-only snapshot. It must not include
// request ids, IPs, or user content.
type GlobalConcurrencyShadowStats struct {
	Enabled     bool   `json:"enabled"`
	Limit       int    `json:"limit"`
	Current     int64  `json:"current"`
	Peak        int64  `json:"peak"`
	WouldExceed int64  `json:"would_exceed"`
	Backend     string `json:"backend"`
}

type globalConcurrencyShadowState struct {
	mu          sync.Mutex
	leases      map[string]struct{}
	current     int64
	peak        int64
	wouldExceed int64
	backend     string
	lastLog     time.Time
}

var globalConcurrencyShadow = globalConcurrencyShadowState{
	leases:  make(map[string]struct{}),
	backend: "off",
}

func observeGlobalConcurrencyShadow(c *gin.Context) func() {
	cfg := common.GetRelayIngressLimitConfig()
	if cfg.GlobalConcurrencyShadowLimit <= 0 {
		globalConcurrencyShadow.setBackend("off")
		return func() {}
	}
	requestID := c.GetString(common.RequestIdKey)
	if requestID == "" {
		requestID = common.GetUUID()
	}
	limit := cfg.GlobalConcurrencyShadowLimit
	ctx := c.Request.Context()
	backend := "memory"
	stopRefresh := func() {}
	var redisClient *redis.Client
	if common.RedisEnabled && common.RDB != nil {
		redisClient = common.RDB
		if err := redisShadowAcquire(ctx, redisClient, requestID, limit); err != nil {
			common.SysLog("relay global concurrency shadow redis failed, using local fallback")
			redisClient = nil
			memoryShadowAcquire(requestID, limit)
			globalConcurrencyShadow.setBackend("memory")
		} else {
			backend = "redis"
			globalConcurrencyShadow.setBackend("redis")
			refreshCtx, cancelRefresh := context.WithCancel(context.Background())
			stopRefresh = cancelRefresh
			go keepRedisShadowLeaseAlive(refreshCtx, redisClient, requestID)
		}
	} else {
		memoryShadowAcquire(requestID, limit)
		globalConcurrencyShadow.setBackend("memory")
	}
	return func() {
		stopRefresh()
		releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if backend == "redis" && redisClient != nil {
			_ = redisShadowRelease(releaseCtx, redisClient, requestID)
			return
		}
		memoryShadowRelease(requestID)
	}
}

func memoryShadowAcquire(requestID string, limit int) {
	globalConcurrencyShadow.mu.Lock()
	defer globalConcurrencyShadow.mu.Unlock()
	if _, exists := globalConcurrencyShadow.leases[requestID]; exists {
		return
	}
	globalConcurrencyShadow.leases[requestID] = struct{}{}
	globalConcurrencyShadow.current = int64(len(globalConcurrencyShadow.leases))
	if globalConcurrencyShadow.current > globalConcurrencyShadow.peak {
		globalConcurrencyShadow.peak = globalConcurrencyShadow.current
	}
	if int(globalConcurrencyShadow.current) > limit {
		globalConcurrencyShadow.wouldExceed++
		maybeLogShadowLocked(limit)
	}
}

func memoryShadowRelease(requestID string) {
	globalConcurrencyShadow.mu.Lock()
	defer globalConcurrencyShadow.mu.Unlock()
	delete(globalConcurrencyShadow.leases, requestID)
	globalConcurrencyShadow.current = int64(len(globalConcurrencyShadow.leases))
}

func redisShadowAcquire(ctx context.Context, client *redis.Client, requestID string, limit int) error {
	now := time.Now()
	n, err := redisGlobalConcurrencyShadowAcquireScript.Run(
		ctx,
		client,
		[]string{globalConcurrencyShadowRedisKey},
		now.UnixMilli(),
		now.Add(globalConcurrencyShadowLeaseTTL).UnixMilli(),
		requestID,
		globalConcurrencyShadowKeyTTL.Milliseconds(),
	).Int64()
	if err != nil {
		return err
	}
	globalConcurrencyShadow.record(n, limit)
	return nil
}

func redisShadowRelease(ctx context.Context, client *redis.Client, requestID string) error {
	n, err := redisRelayIngressReleaseScript.Run(
		ctx,
		client,
		[]string{globalConcurrencyShadowRedisKey},
		requestID,
		globalConcurrencyShadowKeyTTL.Milliseconds(),
	).Int64()
	if err != nil {
		return err
	}
	globalConcurrencyShadow.mu.Lock()
	globalConcurrencyShadow.current = n
	globalConcurrencyShadow.mu.Unlock()
	return nil
}

func keepRedisShadowLeaseAlive(ctx context.Context, client *redis.Client, requestID string) {
	ticker := time.NewTicker(globalConcurrencyShadowRefresh)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refreshCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			now := time.Now()
			_ = redisRelayIngressRefreshScript.Run(
				refreshCtx,
				client,
				[]string{globalConcurrencyShadowRedisKey},
				now.Add(globalConcurrencyShadowLeaseTTL).UnixMilli(),
				requestID,
				globalConcurrencyShadowKeyTTL.Milliseconds(),
			).Err()
			cancel()
		}
	}
}

func (s *globalConcurrencyShadowState) record(current int64, limit int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = current
	if current > s.peak {
		s.peak = current
	}
	if int(current) > limit {
		s.wouldExceed++
		maybeLogShadowLocked(limit)
	}
}

func (s *globalConcurrencyShadowState) setBackend(name string) {
	s.mu.Lock()
	s.backend = name
	s.mu.Unlock()
}

func maybeLogShadowLocked(limit int) {
	now := time.Now()
	if !globalConcurrencyShadow.lastLog.IsZero() && now.Sub(globalConcurrencyShadow.lastLog) < globalConcurrencyShadowLogEvery {
		return
	}
	globalConcurrencyShadow.lastLog = now
	common.SysLog(fmt.Sprintf(
		"relay global concurrency shadow would_exceed count=%d current=%d limit=%d",
		globalConcurrencyShadow.wouldExceed,
		globalConcurrencyShadow.current,
		limit,
	))
}

func SnapshotGlobalConcurrencyShadow() GlobalConcurrencyShadowStats {
	cfg := common.GetRelayIngressLimitConfig()
	globalConcurrencyShadow.mu.Lock()
	defer globalConcurrencyShadow.mu.Unlock()
	backend := globalConcurrencyShadow.backend
	if cfg.GlobalConcurrencyShadowLimit <= 0 {
		backend = "off"
	}
	return GlobalConcurrencyShadowStats{
		Enabled:     cfg.GlobalConcurrencyShadowLimit > 0,
		Limit:       cfg.GlobalConcurrencyShadowLimit,
		Current:     globalConcurrencyShadow.current,
		Peak:        globalConcurrencyShadow.peak,
		WouldExceed: globalConcurrencyShadow.wouldExceed,
		Backend:     backend,
	}
}

func resetGlobalConcurrencyShadowForTest() {
	globalConcurrencyShadow.mu.Lock()
	defer globalConcurrencyShadow.mu.Unlock()
	globalConcurrencyShadow.leases = make(map[string]struct{})
	globalConcurrencyShadow.current = 0
	globalConcurrencyShadow.peak = 0
	globalConcurrencyShadow.wouldExceed = 0
	globalConcurrencyShadow.backend = "off"
	globalConcurrencyShadow.lastLog = time.Time{}
}
