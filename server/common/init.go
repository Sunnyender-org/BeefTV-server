package common

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
)

var (
	Port         = flag.Int("port", 3000, "the listening port")
	PrintVersion = flag.Bool("version", false, "print version and exit")
	PrintHelp    = flag.Bool("help", false, "print help and exit")
	LogDir       = flag.String("log-dir", "./logs", "specify the log directory")
)

const minimumConfiguredSecretLength = 32

func requireConfiguredSecrets() (bool, error) {
	raw := strings.TrimSpace(os.Getenv("REQUIRE_CONFIGURED_SECRETS"))
	if raw == "" {
		return false, nil
	}
	required, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("REQUIRE_CONFIGURED_SECRETS must be true or false: %w", err)
	}
	return required, nil
}

func isDeploymentSecret(secret string) bool {
	if len(secret) != 64 {
		return false
	}
	for _, char := range secret {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

func validateProductionSecrets(sessionSecret string, sessionConfigured bool, cryptoSecret string, cryptoConfigured bool) error {
	if !sessionConfigured {
		return fmt.Errorf("SESSION_SECRET or SESSION_SECRET_FILE is required")
	}
	if !cryptoConfigured {
		return fmt.Errorf("CRYPTO_SECRET or CRYPTO_SECRET_FILE is required")
	}
	if !isDeploymentSecret(sessionSecret) {
		return fmt.Errorf("SESSION_SECRET must be exactly 64 lowercase hexadecimal characters")
	}
	if !isDeploymentSecret(cryptoSecret) {
		return fmt.Errorf("CRYPTO_SECRET must be exactly 64 lowercase hexadecimal characters")
	}
	if sessionSecret == cryptoSecret {
		return fmt.Errorf("SESSION_SECRET and CRYPTO_SECRET must be different")
	}
	return nil
}

func loadConfiguredSecret(valueEnvName string, fileEnvName string) (string, bool, error) {
	directValue := strings.TrimSpace(os.Getenv(valueEnvName))
	filePath := strings.TrimSpace(os.Getenv(fileEnvName))
	if directValue != "" && filePath != "" {
		return "", false, fmt.Errorf("%s and %s cannot both be set", valueEnvName, fileEnvName)
	}

	secret := directValue
	configured := directValue != ""
	if filePath != "" {
		cleanedPath, err := inspectRestrictedSecretFile(fileEnvName, filePath)
		if err != nil {
			return "", false, err
		}
		// #nosec G304,G703 -- the administrator-provided absolute path is cleaned,
		// lstat-checked as a non-symlink regular file, and owner-only before reading.
		contents, err := os.ReadFile(cleanedPath)
		if err != nil {
			return "", false, fmt.Errorf("read %s: %w", fileEnvName, err)
		}
		secret = strings.TrimSpace(string(contents))
		configured = true
	}
	if !configured {
		return "", false, nil
	}
	if secret == "" {
		return "", false, fmt.Errorf("%s must not be empty", valueEnvName)
	}
	if strings.ContainsAny(secret, "\r\n") {
		return "", false, fmt.Errorf("%s must contain exactly one line", valueEnvName)
	}
	if secret == "random_string" {
		return "", false, fmt.Errorf("%s must not use the default value", valueEnvName)
	}
	if len(secret) < minimumConfiguredSecretLength {
		return "", false, fmt.Errorf("%s must be at least %d bytes", valueEnvName, minimumConfiguredSecretLength)
	}
	return secret, true, nil
}

func printHelp() {
	fmt.Println("NewAPI(Based OneAPI) " + Version + " - The next-generation LLM gateway and AI asset management system supports multiple languages.")
	fmt.Println("Original Project: OneAPI by JustSong - https://github.com/songquanpeng/one-api")
	fmt.Println("Maintainer: QuantumNous - https://github.com/QuantumNous/new-api")
	fmt.Println("Usage: newapi [--port <port>] [--log-dir <log directory>] [--version] [--help]")
}

func InitEnv() {
	flag.Parse()

	envVersion := os.Getenv("VERSION")
	if envVersion != "" {
		Version = envVersion
	}
	if envBuildCommit := os.Getenv("BUILD_COMMIT"); envBuildCommit != "" {
		BuildCommit = envBuildCommit
	}
	if envBuildTime := os.Getenv("BUILD_TIME"); envBuildTime != "" {
		BuildTime = envBuildTime
	}
	if envBuildSource := os.Getenv("BUILD_SOURCE"); envBuildSource != "" {
		BuildSource = envBuildSource
	}

	if *PrintVersion {
		fmt.Println(Version)
		os.Exit(0)
	}

	if *PrintHelp {
		printHelp()
		os.Exit(0)
	}

	requireSecrets, err := requireConfiguredSecrets()
	if err != nil {
		log.Fatal(err)
	}
	sessionSecret, sessionSecretConfigured, err := loadConfiguredSecret("SESSION_SECRET", "SESSION_SECRET_FILE")
	if err != nil {
		log.Fatal(err)
	}
	resolvedSessionSecret := SessionSecret
	if sessionSecretConfigured {
		resolvedSessionSecret = sessionSecret
	}
	cryptoSecret, cryptoSecretConfigured, err := loadConfiguredSecret("CRYPTO_SECRET", "CRYPTO_SECRET_FILE")
	if err != nil {
		log.Fatal(err)
	}
	resolvedCryptoSecret := resolvedSessionSecret
	if cryptoSecretConfigured {
		resolvedCryptoSecret = cryptoSecret
	}
	if requireSecrets {
		if err := validateProductionSecrets(resolvedSessionSecret, sessionSecretConfigured, resolvedCryptoSecret, cryptoSecretConfigured); err != nil {
			log.Fatal(err)
		}
	}
	SessionSecret = resolvedSessionSecret
	CryptoSecret = resolvedCryptoSecret
	// Anything derived from CryptoSecret is only stable for the life of the
	// process unless the operator configured one of the secrets above. Callers
	// that mint long-lived tokens must refuse to do so otherwise.
	CryptoSecretConfigured = sessionSecretConfigured || cryptoSecretConfigured
	if os.Getenv("SQLITE_PATH") != "" {
		SQLitePath = os.Getenv("SQLITE_PATH")
	}
	if *LogDir != "" {
		var err error
		*LogDir, err = filepath.Abs(*LogDir)
		if err != nil {
			log.Fatal(err)
		}
		if _, err := os.Stat(*LogDir); os.IsNotExist(err) {
			err = os.Mkdir(*LogDir, 0750)
			if err != nil {
				log.Fatal(err)
			}
		}
	}

	// Initialize variables from constants.go that were using environment variables
	DebugEnabled = os.Getenv("DEBUG") == "true"
	MemoryCacheEnabled = os.Getenv("MEMORY_CACHE_ENABLED") == "true"
	IsMasterNode = os.Getenv("NODE_TYPE") != "slave"
	TLSInsecureSkipVerify = GetEnvOrDefaultBool("TLS_INSECURE_SKIP_VERIFY", false)
	if TLSInsecureSkipVerify {
		log.Println("WARNING: TLS_INSECURE_SKIP_VERIFY=true disables TLS certificate verification for upstream HTTP clients.")
		if tr, ok := http.DefaultTransport.(*http.Transport); ok && tr != nil {
			tr.TLSClientConfig = TransportTLSClientConfig()
		}
	}

	// Parse requestInterval and set RequestInterval
	requestInterval, _ = strconv.Atoi(os.Getenv("POLLING_INTERVAL"))
	RequestInterval = time.Duration(requestInterval) * time.Second

	// Initialize variables with GetEnvOrDefault
	SyncFrequency = GetEnvOrDefault("SYNC_FREQUENCY", 60)
	BatchUpdateInterval = GetEnvOrDefault("BATCH_UPDATE_INTERVAL", 5)
	RelayTimeout = GetEnvOrDefault("RELAY_TIMEOUT", 0)
	RelayMaxIdleConns = GetEnvOrDefault("RELAY_MAX_IDLE_CONNS", 500)
	RelayMaxIdleConnsPerHost = GetEnvOrDefault("RELAY_MAX_IDLE_CONNS_PER_HOST", 100)

	// Initialize string variables with GetEnvOrDefaultString
	GeminiSafetySetting = GetEnvOrDefaultString("GEMINI_SAFETY_SETTING", "BLOCK_NONE")
	CohereSafetySetting = GetEnvOrDefaultString("COHERE_SAFETY_SETTING", "NONE")

	// Initialize rate limit variables
	GlobalApiRateLimitEnable = GetEnvOrDefaultBool("GLOBAL_API_RATE_LIMIT_ENABLE", true)
	GlobalApiRateLimitNum = GetEnvOrDefault("GLOBAL_API_RATE_LIMIT", 180)
	GlobalApiRateLimitDuration = int64(GetEnvOrDefault("GLOBAL_API_RATE_LIMIT_DURATION", 180))
	AnalyticsRateLimitEnable = GetEnvOrDefaultBool("ANALYTICS_RATE_LIMIT_ENABLE", true)
	AnalyticsRateLimitNum = GetEnvOrDefault("ANALYTICS_RATE_LIMIT", 60)
	AnalyticsRateLimitDuration = int64(GetEnvOrDefault("ANALYTICS_RATE_LIMIT_DURATION", 60))

	GlobalWebRateLimitEnable = GetEnvOrDefaultBool("GLOBAL_WEB_RATE_LIMIT_ENABLE", true)
	GlobalWebRateLimitNum = GetEnvOrDefault("GLOBAL_WEB_RATE_LIMIT", 60)
	GlobalWebRateLimitDuration = int64(GetEnvOrDefault("GLOBAL_WEB_RATE_LIMIT_DURATION", 180))

	CriticalRateLimitEnable = GetEnvOrDefaultBool("CRITICAL_RATE_LIMIT_ENABLE", true)
	CriticalRateLimitNum = GetEnvOrDefault("CRITICAL_RATE_LIMIT", 20)
	CriticalRateLimitDuration = int64(GetEnvOrDefault("CRITICAL_RATE_LIMIT_DURATION", 20*60))

	SearchRateLimitEnable = GetEnvOrDefaultBool("SEARCH_RATE_LIMIT_ENABLE", true)
	SearchRateLimitNum = GetEnvOrDefault("SEARCH_RATE_LIMIT", 10)
	SearchRateLimitDuration = int64(GetEnvOrDefault("SEARCH_RATE_LIMIT_DURATION", 60))

	RegisterRateLimitEnable = GetEnvOrDefaultBool("REGISTER_RATE_LIMIT_ENABLE", true)
	RegisterRateLimitNum = GetEnvOrDefault("REGISTER_RATE_LIMIT", 3)
	RegisterRateLimitDuration = int64(GetEnvOrDefault("REGISTER_RATE_LIMIT_DURATION", 60*60))
	TrustedProxyCIDRs = ParseTrustedProxyCIDRs(GetEnvOrDefaultString("TRUSTED_PROXIES", ""))
	initConstantEnv()
}

func initConstantEnv() {
	constant.StreamingTimeout = GetEnvOrDefault("STREAMING_TIMEOUT", 900)
	constant.DifyDebug = GetEnvOrDefaultBool("DIFY_DEBUG", true)
	constant.MaxFileDownloadMB = GetEnvOrDefault("MAX_FILE_DOWNLOAD_MB", 64)
	constant.StreamScannerMaxBufferMB = GetEnvOrDefault("STREAM_SCANNER_MAX_BUFFER_MB", 128)
	// MaxRequestBodyMB 请求体最大大小（解压后），用于防止超大请求/zip bomb导致内存暴涨
	constant.MaxRequestBodyMB = GetEnvOrDefault("MAX_REQUEST_BODY_MB", 128)
	// AnonymousRequestBodyLimitKB 未认证回调/登录/注册端点的请求体上限（KB）。
	// 负值 = 关闭该保护（ANONYMOUS_REQUEST_BODY_LIMIT_KB<0）。
	constant.AnonymousRequestBodyLimitKB = GetEnvOrDefault("ANONYMOUS_REQUEST_BODY_LIMIT_KB", 512)
	// ForceStreamOption 覆盖请求参数，强制返回usage信息
	constant.ForceStreamOption = GetEnvOrDefaultBool("FORCE_STREAM_OPTION", true)
	constant.CountToken = GetEnvOrDefaultBool("CountToken", true)
	constant.GetMediaToken = GetEnvOrDefaultBool("GET_MEDIA_TOKEN", true)
	constant.GetMediaTokenNotStream = GetEnvOrDefaultBool("GET_MEDIA_TOKEN_NOT_STREAM", false)
	constant.UpdateTask = GetEnvOrDefaultBool("UPDATE_TASK", true)
	constant.AzureDefaultAPIVersion = GetEnvOrDefaultString("AZURE_DEFAULT_API_VERSION", "2025-04-01-preview")
	constant.NotifyLimitCount = GetEnvOrDefault("NOTIFY_LIMIT_COUNT", 2)
	constant.NotificationLimitDurationMinute = GetEnvOrDefault("NOTIFICATION_LIMIT_DURATION_MINUTE", 10)
	// GenerateDefaultToken 是否生成初始令牌，默认关闭。
	constant.GenerateDefaultToken = GetEnvOrDefaultBool("GENERATE_DEFAULT_TOKEN", false)
	// 是否启用错误日志
	constant.ErrorLogEnabled = GetEnvOrDefaultBool("ERROR_LOG_ENABLED", false)
	// 任务轮询时查询的最大数量
	constant.TaskQueryLimit = GetEnvOrDefault("TASK_QUERY_LIMIT", 1000)
	// 异步任务超时时间（分钟），超过此时间未完成的任务将被标记为失败并退款。0 表示禁用。
	constant.TaskTimeoutMinutes = GetEnvOrDefault("TASK_TIMEOUT_MINUTES", 1440)

	soraPatchStr := GetEnvOrDefaultString("TASK_PRICE_PATCH", "")
	if soraPatchStr != "" {
		var taskPricePatches []string
		soraPatches := strings.Split(soraPatchStr, ",")
		for _, patch := range soraPatches {
			trimmedPatch := strings.TrimSpace(patch)
			if trimmedPatch != "" {
				taskPricePatches = append(taskPricePatches, trimmedPatch)
			}
		}
		constant.TaskPricePatches = taskPricePatches
	}

	// Initialize trusted redirect domains for URL validation
	trustedDomainsStr := GetEnvOrDefaultString("TRUSTED_REDIRECT_DOMAINS", "")
	var trustedDomains []string
	domains := strings.Split(trustedDomainsStr, ",")
	for _, domain := range domains {
		trimmedDomain := strings.TrimSpace(domain)
		if trimmedDomain != "" {
			// Normalize domain to lowercase
			trustedDomains = append(trustedDomains, strings.ToLower(trimmedDomain))
		}
	}
	constant.TrustedRedirectDomains = trustedDomains
}

func parseCommaList(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}
	return result
}
