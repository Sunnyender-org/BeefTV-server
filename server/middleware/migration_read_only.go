package middleware

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	defaultMigrationReadOnlyFile       = "/data/migration-read-only.enabled"
	defaultMigrationReadOnlyRetryAfter = "60"
	migrationReadOnlyCode              = "migration_read_only"
)

// MigrationReadOnly blocks write-like traffic during database cutovers.
//
// It is default-off and can be enabled either by MIGRATION_READ_ONLY=true or
// by creating the sentinel file. The file switch lets operators freeze writes
// without restarting the currently running SQLite app.
func MigrationReadOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !migrationReadOnlyEnabled() || migrationReadOnlyAllowed(c.Request.Method, c.Request.URL.Path) {
			c.Next()
			return
		}

		writeMigrationReadOnlyResponse(c)
		c.Abort()
	}
}

func migrationReadOnlyEnabled() bool {
	if envTruthy(os.Getenv("MIGRATION_READ_ONLY")) {
		return true
	}
	flagPath := strings.TrimSpace(os.Getenv("MIGRATION_READ_ONLY_FILE"))
	if flagPath == "" {
		flagPath = defaultMigrationReadOnlyFile
	}
	flagPath, ok := migrationReadOnlyFlagPath(flagPath)
	if !ok {
		return false
	}
	if _, err := os.Stat(flagPath); err == nil { // #nosec G703 -- flagPath is restricted to an absolute, cleaned operator-configured path.
		return true
	}
	return false
}

func migrationReadOnlyFlagPath(rawPath string) (string, bool) {
	flagPath := filepath.Clean(strings.TrimSpace(rawPath))
	if flagPath == "." || flagPath == "" || !filepath.IsAbs(flagPath) {
		return "", false
	}
	return flagPath, true
}

func envTruthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func migrationReadOnlyAllowed(method string, path string) bool {
	switch method {
	case http.MethodOptions:
		return true
	case http.MethodGet, http.MethodHead:
	default:
		return false
	}

	if !isProtectedReadOnlyPrefix(path) {
		return true
	}

	for _, exact := range migrationReadOnlyExactAllowedPaths {
		if path == exact {
			return true
		}
	}
	for _, prefix := range migrationReadOnlyPrefixAllowedPaths {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func isProtectedReadOnlyPrefix(path string) bool {
	for _, prefix := range migrationReadOnlyProtectedPrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

var migrationReadOnlyProtectedPrefixes = []string{
	"/api",
	"/v1",
	"/v1beta",
	"/pg",
	"/mj",
	"/suno",
	"/kling",
	"/jimeng",
}

var migrationReadOnlyExactAllowedPaths = []string{
	"/api/status",
	"/api/status-center",
	"/api/uptime/status",
	"/api/notice",
	"/api/user-agreement",
	"/api/privacy-policy",
	"/api/about",
	"/api/home_page_content",
	"/api/pricing",
	"/api/public/pricing",
	"/api/ratio_config",
	"/api/models",
	"/v1/models",
	"/v1beta/models",
	"/v1beta/openai/models",
	"/v1/images/proxy",
}

var migrationReadOnlyPrefixAllowedPaths = []string{
	"/v1/models/",
	"/v1beta/models/",
	"/v1beta/openai/models/",
	"/v1/audio/voice-previews/",
}

func writeMigrationReadOnlyResponse(c *gin.Context) {
	message := strings.TrimSpace(os.Getenv("MIGRATION_READ_ONLY_MESSAGE"))
	if message == "" {
		brand := "BeefAPI"
		if service.IsDedicatedBeefTVServer() || (c != nil && c.Request != nil && GetSiteContext(c).Brand == "beeftv") {
			brand = "BeefTV"
		}
		message = brand + " is temporarily read-only for database migration. Please retry shortly."
	}
	retryAfter := migrationReadOnlyRetryAfter()

	setMigrationReadOnlyHeaders(c, retryAfter)
	if isRelayLikePath(c.Request.URL.Path) {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": gin.H{
				"message": message,
				"type":    migrationReadOnlyCode,
				"code":    migrationReadOnlyCode,
			},
		})
		return
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{
		"success": false,
		"message": message,
		"code":    migrationReadOnlyCode,
	})
}

func migrationReadOnlyRetryAfter() string {
	value := strings.TrimSpace(os.Getenv("MIGRATION_READ_ONLY_RETRY_AFTER"))
	if value == "" {
		return defaultMigrationReadOnlyRetryAfter
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 1 {
		return defaultMigrationReadOnlyRetryAfter
	}
	return strconv.Itoa(seconds)
}

func setMigrationReadOnlyHeaders(c *gin.Context, retryAfter string) {
	c.Header("Retry-After", retryAfter)
	c.Header("X-BeefAPI-Migration-Read-Only", "true")
	c.Header("Cache-Control", "no-store")
	c.Header("Access-Control-Expose-Headers", "Retry-After, X-BeefAPI-Migration-Read-Only")
	if origin := c.GetHeader("Origin"); origin != "" {
		c.Header("Access-Control-Allow-Origin", origin)
		c.Header("Access-Control-Allow-Credentials", "true")
		c.Header("Access-Control-Allow-Headers", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		c.Header("Vary", "Origin")
	}
}

func isRelayLikePath(path string) bool {
	for _, prefix := range []string{"/v1", "/v1beta", "/pg", "/mj", "/suno", "/kling", "/jimeng"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}
