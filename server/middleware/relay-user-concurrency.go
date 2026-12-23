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
	"github.com/QuantumNous/new-api/types"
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

func init() {
	service.ExternalAPIActiveConcurrencyCountFn = countActiveExternalAPIConcurrencyLeases
	service.ExternalAPIModelActiveConcurrencyCountFn = countActiveExternalAPIConcurrencyLeasesForModel
}

func countActiveExternalAPIConcurrencyLeasesBySubject(ctx context.Context, subjectKey string) int {
	store := currentRelayUserConcurrencyStoreFn()
	counter, ok := store.(relayConcurrencyLeaseCounter)
	if !ok {
		return 0
	}
	n, err := counter.Count(ctx, subjectKey)
	if err != nil && store != fallbackRelayUserConcurrencyStore {
		n, err = fallbackRelayUserConcurrencyStore.Count(ctx, subjectKey)
	}
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func countActiveExternalAPIConcurrencyLeases(ctx context.Context, userID int) int {
	if userID <= 0 {
		return 0
	}
	return countActiveExternalAPIConcurrencyLeasesBySubject(ctx, "ext:"+strconv.Itoa(userID))
}

func countActiveExternalAPIConcurrencyLeasesForModel(ctx context.Context, userID int, scopeModel string) int {
	if userID <= 0 {
		return 0
	}
	canon := service.CanonicalExternalAPIModelKey(scopeModel)
	if canon == "" {
		return countActiveExternalAPIConcurrencyLeases(ctx, userID)
	}
	return countActiveExternalAPIConcurrencyLeasesBySubject(ctx, "extm:"+strconv.Itoa(userID)+":"+canon)
}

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
	secondary     *relayUserConcurrencyLease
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
		secondary := l.secondary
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
		if secondary != nil {
			secondary.release()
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
	secondary := l.secondary
	l.mu.Unlock()
	var releaseSecondary func()
	if secondary != nil {
		releaseSecondary = secondary.handoff()
	}
	return func() {
		l.release()
		if releaseSecondary != nil {
			releaseSecondary()
		}
	}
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

func acquireRelayConcurrencyLease(c *gin.Context, subjectKey, requestID string, limit int) (*relayUserConcurrencyLease, bool, bool) {
	store := currentRelayUserConcurrencyStoreFn()
	acquired, err := store.TryAcquire(c.Request.Context(), subjectKey, requestID, limit)
	if err != nil {
		if c.Request.Context().Err() != nil {
			c.Abort()
			return nil, false, true
		}
		if store != fallbackRelayUserConcurrencyStore {
			common.SysLog(fmt.Sprintf("relay user concurrency Redis acquire failed, using local fallback: %v", err))
			store = fallbackRelayUserConcurrencyStore
			acquired, err = store.TryAcquire(c.Request.Context(), subjectKey, requestID, limit)
		}
	}
	if err != nil {
		abortWithOpenAiMessage(c, http.StatusInternalServerError, "relay_user_concurrency_limit_check_failed")
		return nil, false, true
	}
	if !acquired {
		return nil, false, false
	}
	heartbeatCtx, stopHeartbeat := context.WithCancel(context.Background())
	lease := &relayUserConcurrencyLease{
		stopHeartbeat: stopHeartbeat,
		store:         store,
		userKey:       subjectKey,
		requestID:     requestID,
	}
	go keepRelayUserLeaseAlive(heartbeatCtx, lease)
	return lease, true, false
}

// RelayUserConcurrencyLimit enforces a single per-user in-flight concurrency
// budget across sync and detached async relay calls, plus external-API-only
// concurrency, IPM, and RPM caps when configured. It must run after TokenAuth
// (or UserAuth for playground routes). Read-only GET polling and quota-replay-only
// requests bypass the budget so clients can always query results for
// already-submitted work.
func RelayUserConcurrencyLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !shouldApplyRelayUserConcurrency(c.Request) ||
			c.GetBool(videoQuotaReplayOnlyKey) ||
			c.GetBool(imageQuotaReplayOnlyKey) ||
			isJimengResultPoll(c) {
			c.Next()
			return
		}

		// When external API calls are globally paused, let downstream return
		// HTTP 403 access_denied without consuming concurrency or IPM/RPM.
		if service.ExternalAPIGloballyBlocked(c) {
			c.Next()
			return
		}

		userID := c.GetInt("id")
		if userID <= 0 {
			c.Next()
			return
		}

		userKey := strconv.Itoa(userID)
		requestID := c.GetString(common.RequestIdKey)
		if requestID == "" {
			requestID = common.GetUUID()
		}

		var extLease *relayUserConcurrencyLease
		isExternalCaller := service.IsExternalAPIKeyContext(c)
		isReplay := isExternalCaller && isConfirmedIdempotentReplay(c)
		if isExternalCaller && !isReplay && !isVideoSubmissionAdmittedPath(c) && service.HasAnyExternalAPIRateOrConcurrencyLimits(c, userID) {
			modelName, modelErr := resolveExternalAPIRequestModel(c)
			if modelErr != nil && common.IsRequestBodyTooLargeError(modelErr) {
				abortWithOpenAiMessage(c, http.StatusRequestEntityTooLarge, modelErr.Error(), types.ErrorCodeInvalidRequest)
				return
			}
			concRes := service.ResolveExternalAPIMaxConcurrent(c, userID, modelName)
			if concRes.Limit > 0 {
				var activeVideos int
				var subjectKey string
				if concRes.Isolated && concRes.ScopeModel != "" {
					activeVideos = model.CountUserExternalInflightVideosForModel(c.Request.Context(), userID, concRes.ScopeModel)
					subjectKey = "extm:" + userKey + ":" + concRes.ScopeModel
				} else {
					excludedModels := service.IsolatedExternalAPIConcurrencyModels(c, userID)
					activeVideos = model.CountUserExternalInflightVideosExcludingModels(c.Request.Context(), userID, excludedModels)
					subjectKey = "ext:" + userKey
				}
				remainingExt := concRes.Limit - activeVideos
				if remainingExt <= 0 {
					abortExternalAPIConcurrencyLimited(c)
					return
				}
				var acquired, aborted bool
				extLease, acquired, aborted = acquireRelayConcurrencyLease(c, subjectKey, requestID, remainingExt)
				if aborted {
					return
				}
				if !acquired {
					abortExternalAPIConcurrencyLimited(c)
					return
				}
			}
		}

		cfg := common.GetRelayIngressLimitConfig()
		limit := effectiveRelayUserConcurrencyLimit(c, userID, cfg)
		var userLease *relayUserConcurrencyLease
		if limit > 0 {
			var acquired, aborted bool
			userLease, acquired, aborted = acquireRelayConcurrencyLease(c, userKey, requestID, limit)
			if aborted {
				extLease.release()
				return
			}
			if !acquired {
				extLease.release()
				abortRelayUserConcurrencyLimited(c)
				return
			}
		}

		var activeLease *relayUserConcurrencyLease
		if userLease != nil {
			userLease.secondary = extLease
			activeLease = userLease
		} else if extLease != nil {
			activeLease = extLease
		}
		if activeLease != nil {
			c.Set(relayUserConcurrencyLeaseKey, activeLease)
			defer func() {
				if c.Keys != nil {
					delete(c.Keys, relayUserConcurrencyLeaseKey)
				}
				activeLease.releaseIfNotHandedOff()
			}()
		}

		if isExternalCaller && !isReplay {
			if !enforceExternalAPIRateLimits(c, userID) {
				return
			}
		}

		c.Next()
	}
}

func abortRelayUserConcurrencyLimited(c *gin.Context) {
	c.Header("Retry-After", "1")
	c.Header("X-BeefAPI-Limit-Scope", "relay-user")
	c.Header("x-should-retry", "true")
	// The configured ceiling is tuned per customer and deliberately not disclosed.
	message := "当前账号已达到并发上限，请稍后重试，或联系客服调整并发配额"
	if c != nil && c.Request != nil && service.ResolveSiteContext(c.Request.Host).SiteVariant == "global" {
		message = "Account concurrency limit reached. Please retry later or contact support to raise it."
	}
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
	abortWithOpenAiMessage(c, http.StatusTooManyRequests, message, types.ErrorCode("user_concurrency_limit_reached"))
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
