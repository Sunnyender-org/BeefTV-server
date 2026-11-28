package middleware

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const (
	AdminAnalyticsMCPTokensEnv   = "ANALYTICS_MCP_TOKENS"
	AdminAnalyticsMCPCallerKey   = "admin_analytics_mcp_caller"
	adminAnalyticsMCPMinSecret   = 32
	adminAnalyticsMCPMaxInFlight = 4
)

type adminAnalyticsMCPContextKey string

const (
	adminAnalyticsMCPCallerCtxKey   adminAnalyticsMCPContextKey = "admin_analytics_mcp_caller"
	adminAnalyticsMCPClientIPCtxKey adminAnalyticsMCPContextKey = "admin_analytics_mcp_client_ip"
)

type adminAnalyticsMCPTokenEntry struct {
	Label  string
	Digest [32]byte
}

var (
	errAdminAnalyticsMCPNotConfigured = errors.New("analytics MCP is not configured")
	errAdminAnalyticsMCPInvalidConfig = errors.New("analytics MCP token configuration is invalid")
)

func parseAdminAnalyticsMCPTokens(raw string) ([]adminAnalyticsMCPTokenEntry, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errAdminAnalyticsMCPNotConfigured
	}
	parts := strings.Split(trimmed, ",")
	entries := make([]adminAnalyticsMCPTokenEntry, 0, len(parts))
	seenDigests := make(map[[32]byte]struct{}, len(parts))
	for _, rawPart := range parts {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			continue
		}
		var label, secret string
		if idx := strings.IndexByte(part, ':'); idx >= 0 {
			label = strings.TrimSpace(part[:idx])
			secret = strings.TrimSpace(part[idx+1:])
			if label == "" {
				return nil, errAdminAnalyticsMCPInvalidConfig
			}
		} else {
			label = "token-" + strconv.Itoa(len(entries)+1)
			secret = part
		}
		if len(secret) < adminAnalyticsMCPMinSecret || strings.ContainsAny(secret, " \t\r\n") {
			return nil, errAdminAnalyticsMCPInvalidConfig
		}
		digest := sha256.Sum256([]byte(secret))
		if _, dup := seenDigests[digest]; dup {
			return nil, errAdminAnalyticsMCPInvalidConfig
		}
		seenDigests[digest] = struct{}{}
		entries = append(entries, adminAnalyticsMCPTokenEntry{
			Label:  label,
			Digest: digest,
		})
	}
	if len(entries) == 0 {
		return nil, errAdminAnalyticsMCPNotConfigured
	}
	return entries, nil
}

func extractBearerToken(header string) (string, bool) {
	fields := strings.Fields(strings.TrimSpace(header))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || fields[1] == "" {
		return "", false
	}
	return fields[1], true
}

func matchAdminAnalyticsMCPToken(candidate string, entries []adminAnalyticsMCPTokenEntry) (string, bool) {
	candDigest := sha256.Sum256([]byte(candidate))
	matchedLabel := ""
	matched := 0
	for _, entry := range entries {
		ok := subtle.ConstantTimeCompare(candDigest[:], entry.Digest[:])
		if ok == 1 {
			matchedLabel = entry.Label
			matched = 1
		}
	}
	return matchedLabel, matched == 1
}

// AdminAnalyticsMCPCallerFromContext returns the authenticated caller label set
// by AdminAnalyticsMCPAuth.
func AdminAnalyticsMCPCallerFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(adminAnalyticsMCPCallerCtxKey).(string)
	return v
}

// AdminAnalyticsMCPClientIPFromContext returns the verified client IP recorded
// by AdminAnalyticsMCPAuth.
func AdminAnalyticsMCPClientIPFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(adminAnalyticsMCPClientIPCtxKey).(string)
	return v
}

// AdminAnalyticsMCPAuth guards the read-only admin analytics MCP endpoint with
// dedicated Bearer tokens configured via ANALYTICS_MCP_TOKENS and enforces a
// bounded in-flight concurrency budget to protect the production database.
//
// Security invariants:
//   - Fail-closed when unconfigured or misconfigured (HTTP 503).
//   - Strictly separate from browser cookies, legacy users.access_token, and
//     relay sk- API keys.
//   - Never emits permissive CORS headers and marks every response no-store.
func AdminAnalyticsMCPAuth() gin.HandlerFunc {
	return newAdminAnalyticsMCPAuth(adminAnalyticsMCPMaxInFlight)
}

func newAdminAnalyticsMCPAuth(maxInFlight int) gin.HandlerFunc {
	if maxInFlight <= 0 {
		maxInFlight = adminAnalyticsMCPMaxInFlight
	}
	sem := make(chan struct{}, maxInFlight)
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store, no-transform")
		c.Header("X-Robots-Tag", "noindex, nofollow")

		entries, err := parseAdminAnalyticsMCPTokens(os.Getenv(AdminAnalyticsMCPTokensEnv))
		if err != nil {
			if errors.Is(err, errAdminAnalyticsMCPInvalidConfig) {
				common.SysError("AdminAnalyticsMCPAuth: invalid ANALYTICS_MCP_TOKENS configuration (secrets must be unique, whitespace-free, and >= 32 bytes); failing closed")
			}
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"success": false,
				"message": "Analytics MCP is not configured",
			})
			return
		}

		clientIP := requestClientIP(c)
		token, ok := extractBearerToken(c.GetHeader("Authorization"))
		if !ok {
			common.SysLog(fmt.Sprintf("[analytics-mcp-auth] rejected ip=%s reason=missing_or_malformed_bearer", clientIP))
			c.Header("WWW-Authenticate", `Bearer realm="admin-analytics-mcp"`)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"message": "Missing or invalid Bearer token",
			})
			return
		}

		label, valid := matchAdminAnalyticsMCPToken(token, entries)
		if !valid {
			common.SysLog(fmt.Sprintf("[analytics-mcp-auth] rejected ip=%s reason=invalid_token", clientIP))
			c.Header("WWW-Authenticate", `Bearer realm="admin-analytics-mcp", error="invalid_token"`)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"message": "Invalid analytics MCP token",
			})
			return
		}

		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			c.Header("Retry-After", "2")
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"success": false,
				"message": "Too many concurrent analytics MCP requests; retry shortly",
			})
			return
		}

		c.Set(AdminAnalyticsMCPCallerKey, label)
		ctx := context.WithValue(c.Request.Context(), adminAnalyticsMCPCallerCtxKey, label)
		ctx = context.WithValue(ctx, adminAnalyticsMCPClientIPCtxKey, clientIP)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
