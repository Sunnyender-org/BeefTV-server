package middleware

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

var timeFormat = "2006-01-02T15:04:05.000Z"

var inMemoryRateLimiter common.InMemoryRateLimiter

var defNext = func(c *gin.Context) {
	c.Next()
}

func abortRateLimited(c *gin.Context, retryAfter int64) {
	abortRateLimitedWithPolicy(c, retryAfter, "")
}

func abortRateLimitedWithPolicy(c *gin.Context, retryAfter int64, policy string) {
	if retryAfter < 1 {
		retryAfter = 1
	}
	if policy != "" {
		c.Header("X-RateLimit-Policy", policy)
	}
	c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
	c.Status(http.StatusTooManyRequests)
	c.Abort()
}

func remainingRateLimitSeconds(duration int64, elapsed time.Duration) int64 {
	remaining := duration - int64(elapsed.Seconds())
	if remaining < 1 {
		return 1
	}
	if duration > 0 && remaining > duration {
		return duration
	}
	return remaining
}

func redisRateLimiterForKey(c *gin.Context, maxRequestNum int, duration int64, key string) {
	redisRateLimiterForKeyWithPolicy(c, maxRequestNum, duration, key, "")
}

func redisRateLimiterForKeyWithPolicy(c *gin.Context, maxRequestNum int, duration int64, key string, policy string) {
	ctx := context.Background()
	rdb := common.RDB
	listLength, err := rdb.LLen(ctx, key).Result()
	if err != nil {
		fmt.Println(err.Error())
		c.Status(http.StatusInternalServerError)
		c.Abort()
		return
	}
	if listLength < int64(maxRequestNum) {
		rdb.LPush(ctx, key, time.Now().Format(timeFormat))
		rdb.Expire(ctx, key, common.RateLimitKeyExpirationDuration)
	} else {
		oldTimeStr, _ := rdb.LIndex(ctx, key, -1).Result()
		oldTime, err := time.Parse(timeFormat, oldTimeStr)
		if err != nil {
			fmt.Println(err)
			c.Status(http.StatusInternalServerError)
			c.Abort()
			return
		}
		nowTimeStr := time.Now().Format(timeFormat)
		nowTime, err := time.Parse(timeFormat, nowTimeStr)
		if err != nil {
			fmt.Println(err)
			c.Status(http.StatusInternalServerError)
			c.Abort()
			return
		}
		// time.Since will return negative number!
		// See: https://stackoverflow.com/questions/50970900/why-is-time-since-returning-negative-durations-on-windows
		if int64(nowTime.Sub(oldTime).Seconds()) < duration {
			rdb.Expire(ctx, key, common.RateLimitKeyExpirationDuration)
			abortRateLimitedWithPolicy(c, remainingRateLimitSeconds(duration, nowTime.Sub(oldTime)), policy)
			return
		} else {
			rdb.LPush(ctx, key, time.Now().Format(timeFormat))
			rdb.LTrim(ctx, key, 0, int64(maxRequestNum-1))
			rdb.Expire(ctx, key, common.RateLimitKeyExpirationDuration)
		}
	}
}

func rateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	return keyedRateLimitFactory(maxRequestNum, duration, func(c *gin.Context) string {
		return mark + requestClientIP(c)
	})
}

func keyedRateLimitFactory(maxRequestNum int, duration int64, keyForRequest func(c *gin.Context) string) func(c *gin.Context) {
	return keyedRateLimitFactoryWithPolicy(maxRequestNum, duration, "", keyForRequest)
}

func keyedRateLimitFactoryWithPolicy(maxRequestNum int, duration int64, policy string, keyForRequest func(c *gin.Context) string) func(c *gin.Context) {
	if common.RedisEnabled {
		return func(c *gin.Context) {
			redisRateLimiterForKeyWithPolicy(c, maxRequestNum, duration, "rateLimit:"+keyForRequest(c), policy)
		}
	}
	// It's safe to call multi times.
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	return func(c *gin.Context) {
		key := keyForRequest(c)
		if allowed, retryAfter := inMemoryRateLimiter.RequestWithRetryAfter(key, maxRequestNum, duration); !allowed {
			abortRateLimitedWithPolicy(c, retryAfter, policy)
			return
		}
	}
}

func GlobalWebRateLimit() func(c *gin.Context) {
	if common.GlobalWebRateLimitEnable {
		return rateLimitFactory(common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration, "GW")
	}
	return defNext
}

func GlobalAPIRateLimit() func(c *gin.Context) {
	if common.GlobalApiRateLimitEnable {
		return keyedRateLimitFactory(common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration, globalAPIRateLimitKey)
	}
	return defNext
}

// Separate interactive credential access from background polling even at the
// coarse API layer. Only matched routes choose a namespace; client headers and
// arbitrary URL parameters cannot manufacture fresh buckets.
func globalAPIRateLimitKey(c *gin.Context) string {
	prefix := "GA"
	switch c.Request.Method + " " + c.FullPath() {
	case "POST /api/token/:id/key", "POST /api/token/batch/keys":
		prefix = "GA:key-read"
	case "POST /api/token/:id/test":
		prefix = "GA:key-test"
	case "GET /api/log/token", "GET /api/usage/token/", "GET /api/usage/self":
		prefix = "GA:usage-query"
	}
	if userID, ok := signedInSessionUserID(c); ok {
		return fmt.Sprintf("%s:user:%d", prefix, userID)
	}
	return prefix + ":ip:" + requestClientIP(c)
}

func signedInSessionUserID(c *gin.Context) (int64, bool) {
	value, exists := c.Get(sessions.DefaultKey)
	if !exists {
		return 0, false
	}
	session, ok := value.(sessions.Session)
	if !ok {
		return 0, false
	}
	switch userID := session.Get("id").(type) {
	case int:
		return int64(userID), userID > 0
	case int64:
		return userID, userID > 0
	case uint:
		if uint64(userID) > uint64(^uint64(0)>>1) {
			return 0, false
		}
		return int64(userID), userID > 0
	case uint64:
		if userID > uint64(^uint64(0)>>1) {
			return 0, false
		}
		return int64(userID), userID > 0
	case string:
		parsed, err := strconv.ParseInt(userID, 10, 64)
		return parsed, err == nil && parsed > 0
	default:
		return 0, false
	}
}

func AnalyticsRateLimit() func(c *gin.Context) {
	if common.AnalyticsRateLimitEnable {
		return rateLimitFactory(common.AnalyticsRateLimitNum, common.AnalyticsRateLimitDuration, "AN")
	}
	return defNext
}

// These policies run AFTER authentication and share a budget across a user's
// keys and IPs. Reading credentials, monitoring and billable tests must never
// consume each other's budget or the anonymous login/payment protection.
// UsageQueryIngressRateLimit protects token verification on /v1/usage, which
// has no /api coarse limiter. This anonymous budget is query-only.
func UsageQueryIngressRateLimit() gin.HandlerFunc {
	return rateLimitFactory(600, 60, "usage-query-ingress:")
}

func UsageQueryRateLimit() gin.HandlerFunc {
	return operationUserRateLimit(120, 60, "usage-query")
}

func TokenKeyReadRateLimit() gin.HandlerFunc {
	return operationUserRateLimit(60, 60, "key-read")
}

func TokenTestRateLimit() gin.HandlerFunc {
	return operationUserRateLimit(10, 60, "key-test")
}

func operationUserRateLimit(limit int, duration int64, policy string) gin.HandlerFunc {
	limiter := userRateLimitFactory(limit, duration, "operation:"+policy)
	return func(c *gin.Context) {
		limiter(c)
		if c.Writer.Status() == http.StatusTooManyRequests {
			c.Header("X-RateLimit-Policy", policy)
		}
	}
}

func CriticalRateLimit() func(c *gin.Context) {
	if common.CriticalRateLimitEnable {
		return rateLimitFactory(common.CriticalRateLimitNum, common.CriticalRateLimitDuration, "CT")
	}
	return defNext
}

const (
	desktopAuthSessionRateLimitNum          = 20
	desktopAuthSessionRateLimitDuration     = 60
	desktopAuthLifecycleRateLimitNum        = 60
	desktopAuthLifecycleRateLimitDuration   = 60
	enterpriseTopUpLaunchStatusRateLimitNum = 120
	enterpriseTopUpLaunchStatusRateLimitDur = 60
	desktopTopUpStatusRateLimitNum          = 60
	desktopTopUpStatusRateLimitDuration     = 60
)

// DesktopAuthCodeRateLimit bounds anonymous device-code creation per client IP
// using CriticalRateLimit thresholds in an isolated namespace ("DAC") so
// login/register retries cannot block starting desktop auth, and vice versa.
func DesktopAuthCodeRateLimit() gin.HandlerFunc {
	if !common.CriticalRateLimitEnable {
		return defNext
	}
	limiter := rateLimitFactory(
		common.CriticalRateLimitNum,
		common.CriticalRateLimitDuration,
		"DAC",
	)
	return func(c *gin.Context) {
		limiter(c)
		if c.Writer.Status() == http.StatusTooManyRequests {
			c.Header("X-RateLimit-Policy", "desktop-auth-code")
		}
	}
}

// DesktopAuthSessionRateLimit bounds browser approve/deny actions per signed-in
// user so prior anonymous login/register retries from the same IP do not block
// desktop connection confirmation. Must run after UserAuth.
func DesktopAuthSessionRateLimit() gin.HandlerFunc {
	return operationUserRateLimit(
		desktopAuthSessionRateLimitNum,
		desktopAuthSessionRateLimitDuration,
		"desktop-auth-session",
	)
}

// DesktopAuthLifecycleRateLimit bounds desktop device-code complete/cancel
// calls per client IP in a namespace isolated from login/register CT. Both
// endpoints require a 48-char cryptographic device_code and cannot create
// devices or mint tokens.
func DesktopAuthLifecycleRateLimit() gin.HandlerFunc {
	limiter := rateLimitFactory(
		desktopAuthLifecycleRateLimitNum,
		desktopAuthLifecycleRateLimitDuration,
		"DAL",
	)
	return func(c *gin.Context) {
		limiter(c)
		if c.Writer.Status() == http.StatusTooManyRequests {
			c.Header("X-RateLimit-Policy", "desktop-auth-lifecycle")
		}
	}
}

// EnterpriseTopUpLaunchStatusRateLimit bounds anonymous read-only status
// polling on the signed standalone WeChat QR launch page in a dedicated per-IP
// namespace ("ETLS") isolated from GlobalAPIRateLimit and device-auth DAL.
func EnterpriseTopUpLaunchStatusRateLimit() gin.HandlerFunc {
	limiter := rateLimitFactory(
		enterpriseTopUpLaunchStatusRateLimitNum,
		enterpriseTopUpLaunchStatusRateLimitDur,
		"ETLS",
	)
	return func(c *gin.Context) {
		limiter(c)
		if c.Writer.Status() == http.StatusTooManyRequests {
			c.Header("X-RateLimit-Policy", "enterprise-topup-launch-status")
		}
	}
}

// DesktopTopUpStatusRateLimit bounds authenticated BeefTV desktop top-up
// read-only status polling per user in a dedicated namespace ("DTUS") so
// 3-second polling never exhausts the per-IP GlobalAPIRateLimit behind NAT.
func DesktopTopUpStatusRateLimit() gin.HandlerFunc {
	return operationUserRateLimit(
		desktopTopUpStatusRateLimitNum,
		desktopTopUpStatusRateLimitDuration,
		"desktop-topup-status",
	)
}

// BeefTVDesktopReconcileRateLimit bounds authenticated desktop top-up reconcile
// calls per user so legacy 4-second desktop clients can receive cached pending
// responses without hitting HTTP 429 while abusive bursts remain capped.
func BeefTVDesktopReconcileRateLimit() gin.HandlerFunc {
	return operationUserRateLimit(20, 60, "desktop-topup-reconcile")
}

// RealtimeVoiceMintRateLimit isolates ephemeral voice token minting from the
// shared critical budget used by payments and team mutations.
func RealtimeVoiceMintRateLimit() gin.HandlerFunc {
	return operationUserRateLimit(10, 60, "realtime-voice-mint")
}

// BeefTVCloudSyncIngressRateLimit provides a dedicated coarse per-IP floor
// before TokenAuth shared by /v1/beeftv/sync/* and /v1/beeftv/media/* so
// background sync traffic never starves shared /api rate-limit budgets behind
// NAT. Trusted Web BFF egress IPs/CIDRs listed in BEEFTV_CLOUD_SYNC_TRUSTED_IPS
// receive a higher shared ingress safety valve (default 24000/min) while still
// enforcing strict per-user read (600/min) and write (240/min) limits after
// TokenAuth.
func BeefTVCloudSyncIngressRateLimit() gin.HandlerFunc {
	untrusted := parsePositiveEnvInt("BEEFTV_CLOUD_SYNC_INGRESS_RATE_LIMIT", defaultCloudSyncIngressRateLimit)
	trusted := parsePositiveEnvInt("BEEFTV_CLOUD_SYNC_TRUSTED_INGRESS_RATE_LIMIT", defaultCloudSyncTrustedIngressRateLimit)
	return newCloudSyncIngressLimiter(untrusted, trusted, 60, os.Getenv("BEEFTV_CLOUD_SYNC_TRUSTED_IPS"))
}

func BeefTVCloudSyncIngressRateLimitWithBudget(maxRequestNum int, duration int64) gin.HandlerFunc {
	return keyedRateLimitFactoryWithPolicy(maxRequestNum, duration, "beeftv-cloud-sync-ingress", func(c *gin.Context) string {
		return "BTSI" + requestClientIP(c)
	})
}

func BeefTVCloudSyncReadRateLimit() gin.HandlerFunc {
	budget := parsePositiveEnvInt("BEEFTV_CLOUD_SYNC_READ_RATE_LIMIT", defaultCloudSyncReadRateLimit)
	return operationUserRateLimit(budget, 60, "beeftv-cloud-sync-read")
}

func BeefTVCloudSyncWriteRateLimit() gin.HandlerFunc {
	budget := parsePositiveEnvInt("BEEFTV_CLOUD_SYNC_WRITE_RATE_LIMIT", defaultCloudSyncWriteRateLimit)
	return operationUserRateLimit(budget, 60, "beeftv-cloud-sync-write")
}

func WebAuthAuthorizeRateLimit() gin.HandlerFunc {
	return operationUserRateLimit(30, 60, "beeftv-web-auth-authorize")
}

func WebAuthServerRateLimit() gin.HandlerFunc {
	return keyedRateLimitFactoryWithPolicy(300, 60, "beeftv-web-auth-server", func(c *gin.Context) string {
		return "BWAS" + requestClientIP(c)
	})
}

func AuthenticatedCriticalRateLimit() func(c *gin.Context) {
	if common.CriticalRateLimitEnable {
		return userRateLimitFactory(common.CriticalRateLimitNum, common.CriticalRateLimitDuration, "UCT")
	}
	return defNext
}

func EpayReconcileRateLimit() func(c *gin.Context) {
	return userRateLimitFactory(1, 20, "EPR")
}

// AccountSecurityRateLimit bounds per-account security operations (identity
// binding, credential changes) by authenticated user id.
//
// The route-level CriticalRateLimit is keyed by client IP, which a distributed
// attacker rotates freely; these endpoints consume short verification codes, so
// the attempt budget must follow the account being targeted. Must be mounted
// after UserAuth.
func AccountSecurityRateLimit() func(c *gin.Context) {
	return userRateLimitFactory(10, 60, "AS")
}

func WebhookRateLimit() func(c *gin.Context) {
	return rateLimitFactory(30, 60, "WH")
}

// VideoCallbackRateLimit bounds the provider-facing video callback route. The
// signed task URL is the credential, so the ceiling only has to stop a flood:
// throttling a provider that finishes many videos at once would lose exactly
// the callbacks this route exists to receive.
func VideoCallbackRateLimit() func(c *gin.Context) {
	return rateLimitFactory(600, 60, "VC")
}

func DownloadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(common.DownloadRateLimitNum, common.DownloadRateLimitDuration, "DW")
}

func UploadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(common.UploadRateLimitNum, common.UploadRateLimitDuration, "UP")
}

// userRateLimitFactory creates a rate limiter keyed by authenticated user ID
// instead of client IP, making it resistant to proxy rotation attacks.
// Must be used AFTER authentication middleware (UserAuth).
func userRateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	if common.RedisEnabled {
		return func(c *gin.Context) {
			userId := c.GetInt("id")
			if userId == 0 {
				c.Status(http.StatusUnauthorized)
				c.Abort()
				return
			}
			key := fmt.Sprintf("rateLimit:%s:user:%d", mark, userId)
			userRedisRateLimiter(c, maxRequestNum, duration, key)
		}
	}
	// It's safe to call multi times.
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	return func(c *gin.Context) {
		userId := c.GetInt("id")
		if userId == 0 {
			c.Status(http.StatusUnauthorized)
			c.Abort()
			return
		}
		key := fmt.Sprintf("%s:user:%d", mark, userId)
		if allowed, retryAfter := inMemoryRateLimiter.RequestWithRetryAfter(key, maxRequestNum, duration); !allowed {
			abortRateLimited(c, retryAfter)
			return
		}
	}
}

// userRedisRateLimiter is like redisRateLimiter but accepts a pre-built key
// (to support user-ID-based keys).
func userRedisRateLimiter(c *gin.Context, maxRequestNum int, duration int64, key string) {
	redisRateLimiterForKey(c, maxRequestNum, duration, key)
}

// SearchRateLimit returns a per-user rate limiter for search endpoints.
// Configurable via SEARCH_RATE_LIMIT_ENABLE / SEARCH_RATE_LIMIT / SEARCH_RATE_LIMIT_DURATION.
func SearchRateLimit() func(c *gin.Context) {
	if !common.SearchRateLimitEnable {
		return defNext
	}
	return userRateLimitFactory(common.SearchRateLimitNum, common.SearchRateLimitDuration, "SR")
}
