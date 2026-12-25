package service

import (
	"crypto/hmac"
	"crypto/md5" // #nosec G501 -- Tencent Cloud CDN Type D URL auth protocol mandates MD5.
	"encoding/hex"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	cosCDNMaxTTL          = 7 * 24 * time.Hour
	cosCDNMaxValidSeconds = 630720000 // Tencent Cloud CDN Type D documented max valid duration.
	cosCDNMinKeyLen       = 6
	cosCDNMaxKeyLen       = 40 // Tencent Cloud CDN Type D pkey max length (6-40 ASCII alphanumeric).
)

// cosCDNSigner generates Tencent Cloud CDN Type D authenticated HTTPS URLs for
// client-facing COS downloads. When keyPrefixes is non-empty, only keys with a
// matching prefix route through CDN while remaining keys stay on direct COS
// presigned URLs (supporting dual-track migration without wasting prepaid COS
// direct-egress packs).
type cosCDNSigner struct {
	baseURL              string
	host                 string
	signingKey           string
	keyPrefixes          []string
	validDurationSeconds int64
	now                  func() time.Time
}

func loadCOSCDNSignerFromEnv() (*cosCDNSigner, error) {
	return loadCOSCDNSignerFromEnvWithPrefix("COS_CDN")
}

func loadSyncCOSCDNSignerFromEnv() (*cosCDNSigner, error) {
	return loadCOSCDNSignerFromEnvWithPrefix("SYNC_COS_CDN")
}

func loadCOSCDNSignerFromEnvWithPrefix(prefix string) (*cosCDNSigner, error) {
	baseEnv := prefix + "_BASE_URL"
	keyEnv := prefix + "_SIGNING_KEY"
	keyFileEnv := prefix + "_SIGNING_KEY_FILE"
	prefixesEnv := prefix + "_KEY_PREFIXES"
	validSecEnv := prefix + "_VALID_DURATION_SECONDS"

	rawBase := strings.TrimSpace(os.Getenv(baseEnv))
	rawKeyPlain := strings.TrimSpace(os.Getenv(keyEnv))
	rawKeyFile := strings.TrimSpace(os.Getenv(keyFileEnv))
	rawPrefixes := strings.TrimSpace(os.Getenv(prefixesEnv))
	rawValidSec := strings.TrimSpace(os.Getenv(validSecEnv))

	if rawBase == "" {
		if rawKeyPlain != "" || rawKeyFile != "" || rawPrefixes != "" || rawValidSec != "" {
			return nil, fmt.Errorf("%s is required when other %s_* settings are configured", baseEnv, prefix)
		}
		return nil, nil
	}

	baseURL, host, err := parseCOSCDNBaseURL(rawBase)
	if err != nil {
		return nil, err
	}
	if err := validateCOSCDNHostEnvConflicts(host); err != nil {
		return nil, err
	}
	if prefix == "COS_CDN" {
		objBucket := strings.TrimSpace(os.Getenv("COS_OBJECT_BUCKET"))
		vidBucket := strings.TrimSpace(os.Getenv("COS_VIDEO_BUCKET"))
		if objBucket != "" && vidBucket != "" && objBucket != vidBucket {
			return nil, fmt.Errorf("COS_CDN_BASE_URL requires COS_OBJECT_BUCKET and COS_VIDEO_BUCKET to match when both are configured")
		}
		if syncBase := strings.TrimSpace(os.Getenv("SYNC_COS_CDN_BASE_URL")); syncBase != "" {
			if parsed, pErr := url.Parse(syncBase); pErr == nil && parsed.Hostname() != "" && strings.EqualFold(strings.TrimSuffix(parsed.Hostname(), "."), host) {
				return nil, fmt.Errorf("COS_CDN_BASE_URL must not share a host with SYNC_COS_CDN_BASE_URL")
			}
		}
	} else if prefix == "SYNC_COS_CDN" {
		if cosBase := strings.TrimSpace(os.Getenv("COS_CDN_BASE_URL")); cosBase != "" {
			if parsed, pErr := url.Parse(cosBase); pErr == nil && parsed.Hostname() != "" && strings.EqualFold(strings.TrimSuffix(parsed.Hostname(), "."), host) {
				return nil, fmt.Errorf("SYNC_COS_CDN_BASE_URL must not share a host with COS_CDN_BASE_URL")
			}
		}
	}
	signingKey, err := common.ReadRestrictedSingleLineSecretFile(keyEnv, keyFileEnv)
	if err != nil {
		return nil, err
	}
	if err := validateCOSCDNSigningKey(signingKey); err != nil {
		return nil, err
	}
	prefixes, err := parseCOSCDNKeyPrefixes(rawPrefixes)
	if err != nil {
		return nil, err
	}
	if rawValidSec == "" {
		return nil, fmt.Errorf("%s is required when %s is configured (must match Tencent Cloud CDN Type D console setting)", validSecEnv, baseEnv)
	}
	validSec, err := parseCOSCDNValidDurationSeconds(rawValidSec)
	if err != nil {
		return nil, err
	}
	return newCOSCDNSigner(baseURL, signingKey, prefixes, validSec)
}

func newCOSCDNSigner(baseURL, signingKey string, keyPrefixes []string, validDurationSeconds int64) (*cosCDNSigner, error) {
	normalizedBase, host, err := parseCOSCDNBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	if err := validateCOSCDNSigningKey(signingKey); err != nil {
		return nil, err
	}
	if validDurationSeconds < 0 || validDurationSeconds > cosCDNMaxValidSeconds {
		return nil, fmt.Errorf("COS_CDN_VALID_DURATION_SECONDS must be between 0 and %d", cosCDNMaxValidSeconds)
	}
	normalizedPrefixes := make([]string, 0, len(keyPrefixes))
	for _, p := range keyPrefixes {
		clean, err := normalizeCOSCDNPrefix(p)
		if err != nil {
			return nil, err
		}
		normalizedPrefixes = append(normalizedPrefixes, clean)
	}
	return &cosCDNSigner{
		baseURL:              normalizedBase,
		host:                 host,
		signingKey:           signingKey,
		keyPrefixes:          normalizedPrefixes,
		validDurationSeconds: validDurationSeconds,
		now:                  time.Now,
	}, nil
}

func parseCOSCDNBaseURL(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("COS_CDN_BASE_URL must not be empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", "", fmt.Errorf("COS_CDN_BASE_URL must be a bare https origin")
	}
	if u.Path != "" && u.Path != "/" {
		return "", "", fmt.Errorf("COS_CDN_BASE_URL must not include a path")
	}
	if u.Port() != "" {
		return "", "", fmt.Errorf("COS_CDN_BASE_URL must not include a custom port")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || strings.HasSuffix(host, ".") || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return "", "", fmt.Errorf("COS_CDN_BASE_URL must use a public HTTPS hostname")
	}
	if !imageTransferHostname.MatchString(host) {
		return "", "", fmt.Errorf("COS_CDN_BASE_URL must use a valid public HTTPS hostname")
	}
	for _, suffix := range []string{".local", ".localhost", ".internal", ".lan", ".home", ".test", ".invalid"} {
		if host == strings.TrimPrefix(suffix, ".") || strings.HasSuffix(host, suffix) {
			return "", "", fmt.Errorf("COS_CDN_BASE_URL must use a public HTTPS hostname")
		}
	}
	if isOwnMediaHost(host) {
		return "", "", fmt.Errorf("COS_CDN_BASE_URL must use a dedicated CDN hostname distinct from app/API media hosts")
	}
	return "https://" + host, host, nil
}

func validateCOSCDNHostEnvConflicts(host string) error {
	for _, envKey := range []string{"R2_DELIVERY_BASE_URL", "COS_DOMESTIC_TRANSFER_URL"} {
		raw := strings.TrimSpace(os.Getenv(envKey))
		if raw == "" {
			continue
		}
		parsed, err := url.Parse(raw)
		if err == nil && parsed.Hostname() != "" && strings.EqualFold(strings.TrimSuffix(parsed.Hostname(), "."), host) {
			return fmt.Errorf("COS_CDN_BASE_URL must not share a host with %s", envKey)
		}
	}
	return nil
}

func isOwnCOSCDNHost(host string) bool {
	normalized := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if normalized == "" {
		return false
	}
	if cosObjectStore != nil && cosObjectStore.cdn != nil && cosObjectStore.cdn.host == normalized {
		return true
	}
	if cosVideoStore != nil && cosVideoStore.cdn != nil && cosVideoStore.cdn.host == normalized {
		return true
	}
	cloudSyncStoreMu.RLock()
	syncStore, _ := cloudSyncStore.(*COSCloudSyncStore)
	var syncCDN *cosCDNSigner
	if syncStore != nil {
		syncCDN = syncStore.cdn
	}
	cloudSyncStoreMu.RUnlock()
	if syncCDN != nil && syncCDN.host == normalized {
		return true
	}
	return false
}

func validateCOSCDNSigningKey(key string) error {
	if len(key) < cosCDNMinKeyLen || len(key) > cosCDNMaxKeyLen {
		return fmt.Errorf("COS_CDN_SIGNING_KEY length must be between %d and %d ASCII alphanumeric characters", cosCDNMinKeyLen, cosCDNMaxKeyLen)
	}
	for i := 0; i < len(key); i++ {
		b := key[i]
		isDigit := b >= '0' && b <= '9'
		isUpper := b >= 'A' && b <= 'Z'
		isLower := b >= 'a' && b <= 'z'
		if !isDigit && !isUpper && !isLower {
			return fmt.Errorf("COS_CDN_SIGNING_KEY must contain only ASCII letters and digits")
		}
	}
	return nil
}

func parseCOSCDNKeyPrefixes(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		clean, err := normalizeCOSCDNPrefix(part)
		if err != nil {
			return nil, err
		}
		out = append(out, clean)
	}
	return out, nil
}

func normalizeCOSCDNPrefix(raw string) (string, error) {
	p := strings.TrimPrefix(strings.TrimSpace(raw), "/")
	if p == "" {
		return "", fmt.Errorf("COS_CDN_KEY_PREFIXES contains an empty prefix")
	}
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("COS_CDN_KEY_PREFIXES invalid: disallowed leading double slash")
	}
	if err := validateCOSCDNPathChars(p); err != nil {
		return "", fmt.Errorf("COS_CDN_KEY_PREFIXES invalid: %w", err)
	}
	return p, nil
}

func parseCOSCDNValidDurationSeconds(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 || v > cosCDNMaxValidSeconds {
		return 0, fmt.Errorf("COS_CDN_VALID_DURATION_SECONDS must be an integer between 0 and %d", cosCDNMaxValidSeconds)
	}
	return v, nil
}

func validateCOSCDNPathChars(v string) error {
	if strings.ContainsAny(v, "?#\\") || strings.Contains(v, "//") {
		return fmt.Errorf("disallowed path character")
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] == 0x7f {
			return fmt.Errorf("control character in path")
		}
	}
	for _, seg := range strings.Split(v, "/") {
		if seg == ".." || seg == "." {
			return fmt.Errorf("dot path segment is not allowed")
		}
	}
	return nil
}

func encodeCOSCDNObjectPath(key string) (string, error) {
	if key == "" || strings.HasPrefix(key, "/") || strings.HasSuffix(key, "/") {
		return "", fmt.Errorf("invalid COS CDN object key")
	}
	if err := validateCOSCDNPathChars(key); err != nil {
		return "", fmt.Errorf("invalid COS CDN object key: %w", err)
	}
	segments := strings.Split(key, "/")
	for i, seg := range segments {
		if seg == "" {
			return "", fmt.Errorf("invalid COS CDN object key: empty segment")
		}
		segments[i] = url.PathEscape(seg)
	}
	return "/" + strings.Join(segments, "/"), nil
}

func (c *cosCDNSigner) MatchesKey(key string) bool {
	if c == nil {
		return false
	}
	if len(c.keyPrefixes) == 0 {
		return true
	}
	for _, prefix := range c.keyPrefixes {
		if strings.HasSuffix(prefix, "/") {
			if strings.HasPrefix(key, prefix) {
				return true
			}
			continue
		}
		if key == prefix || strings.HasPrefix(key, prefix+"/") {
			return true
		}
	}
	return false
}

// Sign returns a Tencent Cloud CDN Type D URL when CDN is configured and key
// matches the configured dual-track prefix filter. matched=false signals the
// caller to fall back to direct COS S3 presigning.
func (c *cosCDNSigner) Sign(key string, ttl time.Duration) (string, bool, error) {
	if c == nil || !c.MatchesKey(key) {
		return "", false, nil
	}
	if ttl <= 0 || ttl > cosCDNMaxTTL {
		return "", true, fmt.Errorf("COS CDN signature TTL out of range")
	}
	rawPath, err := encodeCOSCDNObjectPath(key)
	if err != nil {
		return "", true, err
	}
	nowFn := c.now
	if nowFn == nil {
		nowFn = time.Now
	}
	// Tencent Cloud CDN Type D expires when: CurrentTime > (t + ValidDuration).
	// Choosing t = expiry - ValidDuration honors the caller's exact ttl/lease.
	ts := nowFn().Add(ttl).Unix() - c.validDurationSeconds
	if ts <= 0 {
		return "", true, fmt.Errorf("COS CDN signature timestamp invalid")
	}
	tStr := strconv.FormatInt(ts, 10)
	sum := md5.Sum([]byte(c.signingKey + rawPath + tStr)) // #nosec G401 -- Tencent Cloud CDN Type D protocol mandates MD5.
	sign := hex.EncodeToString(sum[:])
	return c.baseURL + rawPath + "?sign=" + sign + "&t=" + tStr, true, nil
}

// Verify validates a Tencent Cloud CDN Type D authenticated URL issued by this
// signer and returns the canonical COS object key when the origin, prefix,
// expiration window, and MD5 signature all match.
func (c *cosCDNSigner) Verify(rawURL string) (string, bool) {
	if c == nil || c.baseURL == "" || c.signingKey == "" {
		return "", false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return "", false
	}
	if u.Port() != "" || !strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), c.host) {
		return "", false
	}
	q := u.Query()
	signValues := q["sign"]
	tValues := q["t"]
	if len(signValues) != 1 || len(tValues) != 1 {
		return "", false
	}
	sign := strings.ToLower(strings.TrimSpace(signValues[0]))
	tStr := strings.TrimSpace(tValues[0])
	if len(sign) != md5.Size*2 || tStr == "" {
		return "", false
	}
	tVal, err := strconv.ParseInt(tStr, 10, 64)
	if err != nil || tVal <= 0 || strconv.FormatInt(tVal, 10) != tStr {
		return "", false
	}
	nowFn := c.now
	if nowFn == nil {
		nowFn = time.Now
	}
	if tVal > math.MaxInt64-c.validDurationSeconds || nowFn().Unix() > tVal+c.validDurationSeconds {
		return "", false
	}
	rawPath := u.EscapedPath()
	if rawPath == "" || !strings.HasPrefix(rawPath, "/") {
		return "", false
	}
	objectKey, err := url.PathUnescape(strings.TrimPrefix(rawPath, "/"))
	if err != nil {
		return "", false
	}
	canonicalPath, err := encodeCOSCDNObjectPath(objectKey)
	if err != nil || canonicalPath != rawPath || !c.MatchesKey(objectKey) {
		return "", false
	}
	expected := md5.Sum([]byte(c.signingKey + rawPath + tStr)) // #nosec G401 -- Tencent Cloud CDN Type D protocol mandates MD5.
	gotBytes, err := hex.DecodeString(sign)
	if err != nil || len(gotBytes) != md5.Size || !hmac.Equal(gotBytes, expected[:]) {
		return "", false
	}
	return objectKey, true
}
