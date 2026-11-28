package service

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	ObjectStorageBackendLocal = "local"
	ObjectStorageBackendR2    = "r2"
	ObjectStorageBackendCOS   = "cos"

	ImageDeliveryModeLegacy      = "legacy"
	ImageDeliveryModeR2Shadow    = "r2_shadow"
	ImageDeliveryModeR2Redirect  = "r2_redirect"
	ImageDeliveryModeCOSRedirect = "cos_redirect"

	defaultTransientRetentionDays = 7
	defaultWorkerTokenTTLSeconds  = 300
	defaultProxyTokenTTL          = 7 * 24 * time.Hour
)

type ObjectStorageSettings struct {
	Backend                 string
	ImageDeliveryMode       string
	AccountID               string
	Bucket                  string
	Endpoint                string
	DeliveryBaseURL         string
	COSDomesticTransferURL  string
	TransientRetentionDays  int
	WorkerTokenTTL          time.Duration
	ProxyTokenTTL           time.Duration
	AccessKeyID             string
	SecretAccessKey         string
	Keyring                 *DeliveryKeyring
	ClientNeeded            bool
	ArtifactRedirectEnabled bool
}

func (s ObjectStorageSettings) String() string {
	return fmt.Sprintf("ObjectStorageSettings{backend=%s mode=%s client=%t redirect=%t}", s.Backend, s.ImageDeliveryMode, s.ClientNeeded, s.ArtifactRedirectEnabled)
}

func LoadObjectStorageSettings() (ObjectStorageSettings, error) {
	settings := ObjectStorageSettings{
		Backend:                ObjectStorageBackendLocal,
		ImageDeliveryMode:      ImageDeliveryModeLegacy,
		TransientRetentionDays: defaultTransientRetentionDays,
		WorkerTokenTTL:         time.Duration(defaultWorkerTokenTTLSeconds) * time.Second,
		ProxyTokenTTL:          defaultProxyTokenTTL,
	}

	backend := strings.ToLower(strings.TrimSpace(os.Getenv("OBJECT_STORAGE_BACKEND")))
	if backend == "" {
		backend = ObjectStorageBackendLocal
	}
	switch backend {
	case ObjectStorageBackendLocal, ObjectStorageBackendR2, ObjectStorageBackendCOS:
		settings.Backend = backend
	default:
		return ObjectStorageSettings{}, fmt.Errorf("OBJECT_STORAGE_BACKEND must be local, r2, or cos")
	}

	mode := strings.ToLower(strings.TrimSpace(os.Getenv("IMAGE_DELIVERY_MODE")))
	if mode == "" {
		mode = ImageDeliveryModeLegacy
	}
	switch mode {
	case ImageDeliveryModeLegacy, ImageDeliveryModeR2Shadow, ImageDeliveryModeR2Redirect, ImageDeliveryModeCOSRedirect:
		settings.ImageDeliveryMode = mode
	default:
		return ObjectStorageSettings{}, fmt.Errorf("IMAGE_DELIVERY_MODE must be legacy, r2_shadow, r2_redirect, or cos_redirect")
	}

	settings.ClientNeeded = settings.Backend == ObjectStorageBackendR2 || settings.Backend == ObjectStorageBackendCOS || settings.ImageDeliveryMode != ImageDeliveryModeLegacy
	settings.ArtifactRedirectEnabled = settings.Backend == ObjectStorageBackendR2 || settings.Backend == ObjectStorageBackendCOS
	if raw := strings.TrimSpace(os.Getenv("R2_LEGACY_READ_ENABLED")); raw != "" {
		legacy, err := strconv.ParseBool(raw)
		if err != nil {
			return ObjectStorageSettings{}, fmt.Errorf("R2_LEGACY_READ_ENABLED must be a boolean")
		}
		if !legacy {
			if settings.Backend == ObjectStorageBackendR2 || settings.ImageDeliveryMode == ImageDeliveryModeR2Redirect || settings.ImageDeliveryMode == ImageDeliveryModeR2Shadow || !strings.EqualFold(strings.TrimSpace(os.Getenv("MEDIA_STORAGE_BACKEND")), mediaStorageBackendCOS) {
				return ObjectStorageSettings{}, fmt.Errorf("R2 legacy reads may be disabled only after all new writes select COS")
			}
			settings.ClientNeeded = false
		}
	}
	signingFileSet := strings.TrimSpace(os.Getenv("R2_DELIVERY_SIGNING_KEY_FILE")) != ""
	signingNeeded := signingFileSet || settings.ImageDeliveryMode == ImageDeliveryModeCOSRedirect || strings.EqualFold(strings.TrimSpace(os.Getenv("MEDIA_STORAGE_BACKEND")), mediaStorageBackendCOS)

	if rawDomestic := strings.TrimRight(strings.TrimSpace(os.Getenv("COS_DOMESTIC_TRANSFER_URL")), "/"); rawDomestic != "" {
		if err := validateHTTPSURL("COS_DOMESTIC_TRANSFER_URL", rawDomestic, true); err != nil {
			return ObjectStorageSettings{}, err
		}
		settings.COSDomesticTransferURL = rawDomestic
	}

	if !settings.ClientNeeded && !signingNeeded {
		if err := rejectPlainR2Secrets(); err != nil {
			return ObjectStorageSettings{}, err
		}
		return settings, nil
	}

	if err := rejectPlainR2Secrets(); err != nil {
		return ObjectStorageSettings{}, err
	}

	if !settings.ClientNeeded {
		if rawDelivery := strings.TrimRight(strings.TrimSpace(os.Getenv("R2_DELIVERY_BASE_URL")), "/"); rawDelivery != "" {
			if err := validateHTTPSURL("R2_DELIVERY_BASE_URL", rawDelivery, true); err != nil {
				return ObjectStorageSettings{}, err
			}
			settings.DeliveryBaseURL = rawDelivery
		}
	}

	if settings.ClientNeeded {
		settings.AccountID = strings.TrimSpace(os.Getenv("R2_ACCOUNT_ID"))
		settings.Bucket = strings.TrimSpace(os.Getenv("R2_BUCKET_NAME"))
		settings.Endpoint = strings.TrimSpace(os.Getenv("R2_ENDPOINT"))
		settings.DeliveryBaseURL = strings.TrimRight(strings.TrimSpace(os.Getenv("R2_DELIVERY_BASE_URL")), "/")
		if settings.AccountID == "" {
			return ObjectStorageSettings{}, fmt.Errorf("R2_ACCOUNT_ID is required")
		}
		if !validR2AccountID(settings.AccountID) {
			return ObjectStorageSettings{}, fmt.Errorf("R2_ACCOUNT_ID is invalid")
		}
		if err := validateBucketName(settings.Bucket); err != nil {
			return ObjectStorageSettings{}, err
		}
		endpoint, err := canonicalizeR2Endpoint(settings.AccountID, settings.Endpoint)
		if err != nil {
			return ObjectStorageSettings{}, err
		}
		settings.Endpoint = endpoint
		if err := validateHTTPSURL("R2_DELIVERY_BASE_URL", settings.DeliveryBaseURL, true); err != nil {
			return ObjectStorageSettings{}, err
		}
		retention, err := parsePositiveEnvInt("R2_TRANSIENT_RETENTION_DAYS", defaultTransientRetentionDays, 1, 30)
		if err != nil {
			return ObjectStorageSettings{}, err
		}
		settings.TransientRetentionDays = retention
		ttlSeconds, err := parsePositiveEnvInt("R2_WORKER_TOKEN_TTL_SECONDS", defaultWorkerTokenTTLSeconds, 30, 3600)
		if err != nil {
			return ObjectStorageSettings{}, err
		}
		settings.WorkerTokenTTL = time.Duration(ttlSeconds) * time.Second

		accessKey, err := common.ReadRestrictedSingleLineSecretFile("R2_ACCESS_KEY_ID", "R2_ACCESS_KEY_ID_FILE")
		if err != nil {
			return ObjectStorageSettings{}, err
		}
		secretKey, err := common.ReadRestrictedSingleLineSecretFile("R2_SECRET_ACCESS_KEY", "R2_SECRET_ACCESS_KEY_FILE")
		if err != nil {
			return ObjectStorageSettings{}, err
		}
		settings.AccessKeyID = accessKey
		settings.SecretAccessKey = secretKey
	}

	signingContent, err := common.ReadRestrictedSecretFile("R2_DELIVERY_SIGNING_KEY", "R2_DELIVERY_SIGNING_KEY_FILE")
	if err != nil {
		return ObjectStorageSettings{}, err
	}
	keyring, err := parseDeliveryKeyring(signingContent)
	if err != nil {
		return ObjectStorageSettings{}, fmt.Errorf("R2_DELIVERY_SIGNING_KEY_FILE is invalid")
	}
	settings.Keyring = keyring
	return settings, nil
}

func rejectPlainR2Secrets() error {
	for _, name := range []string{"R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_DELIVERY_SIGNING_KEY"} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return fmt.Errorf("%s must not be set; provide %s_FILE instead", name, name)
		}
	}
	return nil
}

func validR2AccountID(id string) bool {
	if len(id) < 3 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func validateBucketName(name string) error {
	if len(name) < 3 || len(name) > 63 {
		return fmt.Errorf("R2_BUCKET_NAME is invalid")
	}
	for i, r := range name {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (r == '-' && i > 0 && i < len(name)-1)
		if !ok {
			return fmt.Errorf("R2_BUCKET_NAME is invalid")
		}
	}
	return nil
}

func r2S3Hostname(accountID string) string {
	return strings.ToLower(strings.TrimSpace(accountID)) + ".r2.cloudflarestorage.com"
}

func CanonicalR2Endpoint(accountID string) string {
	return "https://" + r2S3Hostname(accountID)
}

func canonicalizeR2Endpoint(accountID, raw string) (string, error) {
	canonical := CanonicalR2Endpoint(accountID)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return canonical, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("R2_ENDPOINT must be the Cloudflare R2 S3 endpoint")
	}
	if parsed.Scheme != "https" ||
		parsed.User != nil ||
		parsed.Opaque != "" ||
		parsed.RawQuery != "" ||
		parsed.Fragment != "" ||
		parsed.Port() != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		return "", fmt.Errorf("R2_ENDPOINT must be the Cloudflare R2 S3 endpoint")
	}
	if !strings.EqualFold(parsed.Hostname(), r2S3Hostname(accountID)) {
		return "", fmt.Errorf("R2_ENDPOINT must be the Cloudflare R2 S3 endpoint")
	}
	return canonical, nil
}

func validateHTTPSURL(name, raw string, baseURL bool) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("%s must be an https URL", name)
	}
	localPreviewLoopback := os.Getenv("ENTERPRISE_LOCAL_PREVIEW") == "true" &&
		name == "COS_DOMESTIC_TRANSFER_URL" &&
		parsed.Scheme == "http" &&
		parsed.Hostname() == "127.0.0.1" &&
		parsed.Port() != "" &&
		(parsed.Path == "" || parsed.Path == "/")
	if parsed.Scheme != "https" && !localPreviewLoopback {
		return fmt.Errorf("%s must be an https URL", name)
	}
	if baseURL && (parsed.RawQuery != "" || parsed.Fragment != "") {
		return fmt.Errorf("%s must not include a query string", name)
	}
	return nil
}

func parsePositiveEnvInt(name string, defaultValue, min, max int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultValue, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < min || value > max {
		return 0, fmt.Errorf("%s must be an integer between %d and %d", name, min, max)
	}
	return value, nil
}

func sizeBucket(size int64) string {
	switch {
	case size < 100*1024:
		return "lt_100kb"
	case size < 1024*1024:
		return "lt_1mb"
	case size < 5*1024*1024:
		return "lt_5mb"
	default:
		return "ge_5mb"
	}
}
