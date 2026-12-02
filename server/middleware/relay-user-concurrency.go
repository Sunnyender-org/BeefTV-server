package middleware

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	relayUserConcurrencyLeaseKey  = "_relay_user_concurrency_lease"
	relayUserConcurrencyKeyPrefix = "relayUser:concurrency:user:"
)

// relayUserConcurrencyMaxHold bounds the maximum lifetime of a concurrency lease
// heartbeat (safely above imageExecutionLimit + drain slack) so a hung upstream
// call can never pin a user's concurrency slot indefinitely.
var relayUserConcurrencyMaxHold = 15 * time.Minute

func relayUserConcurrencyRedisKey(userKey string) string {
	return relayUserConcurrencyKeyPrefix + userKey
}

var fallbackRelayUserConcurrencyStore = newMemoryRelayIngressStore()

var currentRelayUserConcurrencyStoreFn = defaultCurrentRelayUserConcurrencyStore

func defaultCurrentRelayUserConcurrencyStore() relayConcurrencyLeaseStore {
	if common.RedisEnabled && common.RDB != nil {
		return &redisRelayConcurrencyLeaseStore{
			client:    common.RDB,
			keyPrefix: relayUserConcurrencyKeyPrefix,
			now:       time.Now,
		}
	}
	return fallbackRelayUserConcurrencyStore
}

var lookupUserRelayConcurrencyOverride = defaultLookupUserRelayConcurrencyOverride

func defaultLookupUserRelayConcurrencyOverride(userID int) (int, error) {
	if userID <= 0 {
		return 0, nil
	}
	if model.DB == nil && !common.RedisEnabled {
		return 0, nil
	}
	userSetting, err := model.GetUserSetting(userID, false)
	if err != nil {
		return 0, err
	}
	return max(0, userSetting.RelayMaxConcurrent), nil
}

type relayUserConcurrencyLease struct {
	mu            sync.Mutex
	handedOff     bool
	released      bool
	maxHoldTimer  *time.Timer
	stopHeartbeat context.CancelFunc
	store         relayConcurrencyLeaseStore
	userKey       string
	requestID     string
	releaseOnce   sync.Once
}

func (l *relayUserConcurrencyLease) release() {
	if l == nil {
		return
	}
	l.releaseOnce.Do(func() {
		l.mu.Lock()
		l.released = true
		timer := l.maxHoldTimer
		l.maxHoldTimer = nil
		l.mu.Unlock()
		if timer != nil {
			timer.Stop()
		}
		if l.stopHeartbeat != nil {
			l.stopHeartbeat()
		}
		releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := l.store.Release(releaseCtx, l.userKey, l.requestID); err != nil {
			common.SysLog(fmt.Sprintf("failed to release relay user concurrency lease for user %s: %v", l.userKey, err))
		}
	})
}

func (l *relayUserConcurrencyLease) releaseIfNotHandedOff() {
	if l == nil {
		return
	}
	l.mu.Lock()
	handedOff := l.handedOff
	l.mu.Unlock()
	if !handedOff {
		l.release()
	}
}

func (l *relayUserConcurrencyLease) handoff() func() {
	if l == nil {
		return func() {}
	}
	l.mu.Lock()
	if l.handedOff || l.released {
		l.mu.Unlock()
		return func() {}
	}
	l.handedOff = true
	if maxHold := relayUserConcurrencyMaxHold; maxHold > 0 {
		l.maxHoldTimer = time.AfterFunc(maxHold, func() {
			common.SysLog(fmt.Sprintf("handed-off relay user concurrency lease reached max hold (%s) for user %s, releasing", maxHold, l.userKey))
			l.release()
		})
	}
	l.mu.Unlock()
	return l.release
}

// handoffRelayUserConcurrencyLease transfers ownership of the current request's
// per-user concurrency slot to a detached background worker (e.g. async managed
// image execution). The returned release function MUST be deferred by the worker.
func handoffRelayUserConcurrencyLease(c *gin.Context) func() {
	if c == nil {
		return func() {}
	}
	raw, exists := c.Get(relayUserConcurrencyLeaseKey)
	if !exists {
		return func() {}
	}
	delete(c.Keys, relayUserConcurrencyLeaseKey)
	lease, ok := raw.(*relayUserConcurrencyLease)
	if !ok || lease == nil {
		return func() {}
	}
	return lease.handoff()
}

func shouldApplyRelayUserConcurrency(request *http.Request) bool {
	if request == nil {
		return false
	}
	switch request.Method {
	case http.MethodOptions, http.MethodHead:
		return false
	case http.MethodGet:
		return strings.EqualFold(strings.TrimSpace(request.Header.Get("Upgrade")), "websocket")
	}
	return true
}

func effectiveRelayUserConcurrencyLimit(c *gin.Context, userID int, cfg common.RelayIngressLimitConfig) int {
	if !cfg.UserConcurrencyEnabled {
		return 0
	}
	override := 0
	if c != nil {
		if userSetting, ok := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting); ok {
			override = max(0, userSetting.RelayMaxConcurrent)
			if override > 0 {
				return override
			}
			return max(0, cfg.DefaultMaxConcurrentPerUser)
		}
	}
	var err error
	override, err = lookupUserRelayConcurrencyOverride(userID)
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to load user %d concurrency setting, falling back to global default: %v", userID, err))
		override = 0
	}
	if override > 0 {
		return override
	}
	return max(0, cfg.DefaultMaxConcurrentPerUser)
}

// RelayUserConcurrencyLimit enforces a single per-user in-flight concurrency
// budget across sync and detached async relay calls. It must run after TokenAuth
// (or UserAuth for playground routes). Read-only GET polling and quota-replay-only
// requests bypass the slot budget so clients can always query results for
// already-submitted work.
func RelayUserConcurrencyLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !shouldApplyRelayUserConcurrency(c.Request) ||
			c.GetBool(videoQuotaReplayOnlyKey) ||
			c.GetBool(imageQuotaReplayOnlyKey) {
			c.Next()
			return
		}

		userID := c.GetInt("id")
		if userID <= 0 {
			c.Next()
			return
		}

		cfg := common.GetRelayIngressLimitConfig()
		limit := effectiveRelayUserConcurrencyLimit(c, userID, cfg)
		if limit <= 0 {
			c.Next()
			return
		}

		userKey := strconv.Itoa(userID)
		requestID := c.GetString(common.RequestIdKey)
		if requestID == "" {
			requestID = common.GetUUID()
		}

		store := currentRelayUserConcurrencyStoreFn()
		acquired, err := store.TryAcquire(c.Request.Context(), userKey, requestID, limit)
		if err != nil {
			if c.Request.Context().Err() != nil {
				c.Abort()
				return
			}
			if store != fallbackRelayUserConcurrencyStore {
				common.SysLog(fmt.Sprintf("relay user concurrency Redis acquire failed, using local fallback: %v", err))
				store = fallbackRelayUserConcurrencyStore
				acquired, err = store.TryAcquire(c.Request.Context(), userKey, requestID, limit)
			}
		}
		if err != nil {
			abortWithOpenAiMessage(c, http.StatusInternalServerError, "relay_user_concurrency_limit_check_failed")
			return
		}
		if !acquired {
			abortRelayUserConcurrencyLimited(c, limit)
			return
		}

		heartbeatCtx, stopHeartbeat := context.WithCancel(context.Background())
		lease := &relayUserConcurrencyLease{
			stopHeartbeat: stopHeartbeat,
			store:         store,
			userKey:       userKey,
			requestID:     requestID,
		}
		go keepRelayUserLeaseAlive(heartbeatCtx, lease)
		c.Set(relayUserConcurrencyLeaseKey, lease)
		defer func() {
			if c.Keys != nil {
				delete(c.Keys, relayUserConcurrencyLeaseKey)
			}
			lease.releaseIfNotHandedOff()
		}()

		c.Next()
	}
}

func abortRelayUserConcurrencyLimited(c *gin.Context, limit int) {
	c.Header("Retry-After", "1")
	c.Header("X-BeefAPI-Limit-Scope", "relay-user")
	c.Header("x-should-retry", "true")
	message := fmt.Sprintf("当前账号最多允许 %d 个并发请求，请稍后重试或联系管理员提升并发配额", limit)
	if c.GetString(service.MediaTaskRefContextKey) != "" || c.Request.URL.Path == "/v1/media/tasks" {
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{
				"code":       "user_concurrency_limit_reached",
				"category":   "rate_limit",
				"message":    message,
				"request_id": c.GetString(common.RequestIdKey),
			},
		})
		return
	}
	abortWithOpenAiMessage(c, http.StatusTooManyRequests, message)
}

func keepRelayUserLeaseAlive(ctx context.Context, lease *relayUserConcurrencyLease) {
	ticker := time.NewTicker(relayIngressHeartbeatEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refreshCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := lease.store.Refresh(refreshCtx, lease.userKey, lease.requestID)
			cancel()
			if err != nil {
				common.SysLog(fmt.Sprintf("failed to refresh relay user concurrency lease for user %s: %v", lease.userKey, err))
			}
		}
	}
}
