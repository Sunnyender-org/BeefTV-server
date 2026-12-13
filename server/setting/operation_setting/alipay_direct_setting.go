package operation_setting

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
)

const (
	AlipayDirectModeOff    = "off"
	AlipayDirectModeCanary = "canary"
	AlipayDirectModeOn     = "on"

	AlipayDirectMinRSAKeyBits = 2048
	AlipayDefaultGatewayURL   = "https://openapi.alipay.com/gateway.do"
)

var alipayDirectTradeNoPattern = regexp.MustCompile(`^ALT[A-Za-z0-9]{10,29}$`)
var alipayDirectMembershipTradeNoPattern = regexp.MustCompile(`^ALM[A-Za-z0-9]{10,29}$`)

// AlipayDirectConfig holds server-only Alipay Open Platform (RSA2 public-key
// mode) credentials and rollout controls loaded exclusively from environment
// variables and controlled secret files. It is intentionally never registered
// in GlobalConfig or persisted to the database options table.
type AlipayDirectConfig struct {
	AppID            string          `json:"-"`
	SellerID         string          `json:"-"`
	PrivateKey       *rsa.PrivateKey `json:"-"`
	PublicKey        *rsa.PublicKey  `json:"-"`
	GatewayURL       string          `json:"-"`
	NotifyURL        string          `json:"-"`
	ReturnURL        string          `json:"-"`
	Mode             string          `json:"-"`
	AllowlistUserIDs []int           `json:"-"`
	MinTopUp         int             `json:"-"`
}

var alipayDirectSnapshot atomic.Pointer[AlipayDirectConfig]

func init() {
	_, _ = InitAlipayDirectFromEnv()
}

func defaultAlipayDirectConfig() AlipayDirectConfig {
	return AlipayDirectConfig{
		Mode:             AlipayDirectModeOff,
		AllowlistUserIDs: []int{},
	}
}

func cloneAlipayDirectConfig(cfg AlipayDirectConfig) AlipayDirectConfig {
	cloned := cfg
	if len(cfg.AllowlistUserIDs) > 0 {
		cloned.AllowlistUserIDs = append([]int(nil), cfg.AllowlistUserIDs...)
	} else {
		cloned.AllowlistUserIDs = []int{}
	}
	return cloned
}

// GetAlipayDirectConfig returns an immutable copy of the current Alipay Direct
// configuration snapshot.
func GetAlipayDirectConfig() AlipayDirectConfig {
	snapshot := alipayDirectSnapshot.Load()
	if snapshot == nil {
		return defaultAlipayDirectConfig()
	}
	return cloneAlipayDirectConfig(*snapshot)
}

// SetAlipayDirectConfigForTest replaces the in-memory Alipay Direct
// configuration snapshot for tests and returns a cleanup function that restores
// the prior snapshot.
func SetAlipayDirectConfigForTest(cfg AlipayDirectConfig) func() {
	previous := GetAlipayDirectConfig()
	next := cloneAlipayDirectConfig(cfg)
	next.Mode = normalizeAlipayDirectMode(next.Mode)
	alipayDirectSnapshot.Store(&next)
	return func() {
		restored := cloneAlipayDirectConfig(previous)
		alipayDirectSnapshot.Store(&restored)
	}
}

func rsaPublicKeysEqual(a, b *rsa.PublicKey) bool {
	if a == nil || b == nil || a.N == nil || b.N == nil {
		return false
	}
	return a.E == b.E && a.N.Cmp(b.N) == 0
}

// Configured reports whether all required Alipay Direct credentials are validly
// loaded (and any explicit gateway/notify/return URLs are valid HTTPS). It also
// fails closed if the configured Alipay Public Key matches the App Private
// Key's own public key, catching the common key-confusion mistake at startup.
func (c AlipayDirectConfig) Configured() bool {
	if strings.TrimSpace(c.AppID) == "" {
		return false
	}
	if c.PrivateKey == nil || c.PrivateKey.N == nil || c.PrivateKey.N.BitLen() < AlipayDirectMinRSAKeyBits {
		return false
	}
	if c.PublicKey == nil || c.PublicKey.N == nil || c.PublicKey.N.BitLen() < AlipayDirectMinRSAKeyBits {
		return false
	}
	if rsaPublicKeysEqual(&c.PrivateKey.PublicKey, c.PublicKey) {
		return false
	}
	if strings.TrimSpace(c.GatewayURL) != "" {
		if err := ValidateAlipayDirectHTTPSURL("gateway URL", c.GatewayURL); err != nil {
			return false
		}
	}
	if strings.TrimSpace(c.NotifyURL) != "" {
		if err := ValidateAlipayDirectHTTPSURL("notify URL", c.NotifyURL); err != nil {
			return false
		}
	}
	if strings.TrimSpace(c.ReturnURL) != "" {
		if err := ValidateAlipayDirectHTTPSURL("return URL", c.ReturnURL); err != nil {
			return false
		}
	}
	return true
}

// AllowsUser reports whether new Alipay Direct checkout is allowed for userID
// under the current rollout mode and allowlist.
func (c AlipayDirectConfig) AllowsUser(userID int) bool {
	return c.Configured() && epayWxpayRolloutAllowsUser(normalizeAlipayDirectMode(c.Mode), c.AllowlistUserIDs, userID)
}

// EffectiveMinTopUp returns the configured minimum top-up amount in integer
// CNY, falling back to operation_setting.MinTopUp when unset or zero.
func (c AlipayDirectConfig) EffectiveMinTopUp() int {
	if c.MinTopUp > 0 {
		return c.MinTopUp
	}
	if MinTopUp > 0 {
		return MinTopUp
	}
	return 1
}

// EffectiveGatewayURL returns the configured HTTPS gateway URL or the official
// Alipay production gateway.
func (c AlipayDirectConfig) EffectiveGatewayURL() string {
	if trimmed := strings.TrimSpace(c.GatewayURL); trimmed != "" {
		return trimmed
	}
	return AlipayDefaultGatewayURL
}

// ResolveNotifyURL returns the validated HTTPS async notify URL, using explicit
// ALIPAY_NOTIFY_URL when set or falling back to
// strings.TrimRight(fallbackCallbackBase, "/") + "/api/payments/alipay/notify".
func (c AlipayDirectConfig) ResolveNotifyURL(fallbackCallbackBase string) (string, error) {
	raw := strings.TrimSpace(c.NotifyURL)
	if raw == "" {
		base := strings.TrimRight(strings.TrimSpace(fallbackCallbackBase), "/")
		if base == "" {
			return "", errors.New("alipay notify URL is not configured")
		}
		raw = base + "/api/payments/alipay/notify"
	}
	if err := ValidateAlipayDirectHTTPSURL("notify URL", raw); err != nil {
		return "", err
	}
	return raw, nil
}

// ResolveReturnURL returns the validated HTTPS sync return URL, using explicit
// ALIPAY_RETURN_URL when set or falling back to
// strings.TrimRight(fallbackCallbackBase, "/") + "/api/payments/alipay/return".
func (c AlipayDirectConfig) ResolveReturnURL(fallbackCallbackBase string) (string, error) {
	raw := strings.TrimSpace(c.ReturnURL)
	if raw == "" {
		base := strings.TrimRight(strings.TrimSpace(fallbackCallbackBase), "/")
		if base == "" {
			return "", errors.New("alipay return URL is not configured")
		}
		raw = base + "/api/payments/alipay/return"
	}
	if err := ValidateAlipayDirectHTTPSURL("return URL", raw); err != nil {
		return "", err
	}
	return raw, nil
}

// AllowsAlipayDirect reports whether userID is permitted to see and initiate
// self-hosted Alipay Direct top-ups.
func AllowsAlipayDirect(userID int) bool {
	return GetAlipayDirectConfig().AllowsUser(userID)
}

// GetAlipayDirectMinTopUp returns the active minimum top-up integer amount for
// Alipay Direct top-ups.
func GetAlipayDirectMinTopUp() int {
	return GetAlipayDirectConfig().EffectiveMinTopUp()
}

// IsAlipayDirectTradeNo verifies the immutable server-generated order number
// format for self-hosted Alipay Direct orders.
func IsAlipayDirectTradeNo(tradeNo string) bool {
	return alipayDirectTradeNoPattern.MatchString(tradeNo)
}

// IsAlipayDirectMembershipTradeNo verifies the server-generated order number
// format for standalone BeefTV membership / seat Alipay Direct orders.
func IsAlipayDirectMembershipTradeNo(tradeNo string) bool {
	return alipayDirectMembershipTradeNoPattern.MatchString(tradeNo)
}

// ValidateAlipayDirectHTTPSURL enforces a clean HTTPS URL with no userinfo,
// query string, or fragment and a non-root path.
func ValidateAlipayDirectHTTPSURL(label, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw {
		return fmt.Errorf("alipay %s must not be empty or have surrounding whitespace", label)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid alipay %s: %w", label, err)
	}
	if u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("alipay %s must use https without userinfo, query, or fragment", label)
	}
	if u.Path == "" || u.Path == "/" {
		return fmt.Errorf("alipay %s must include a path", label)
	}
	return nil
}

// InitAlipayDirectFromEnv loads Alipay Direct configuration from environment
// variables and secret files into an immutable atomic snapshot.
func InitAlipayDirectFromEnv() (AlipayDirectConfig, error) {
	cfg := defaultAlipayDirectConfig()

	cfg.AppID = strings.TrimSpace(os.Getenv("ALIPAY_APP_ID"))
	cfg.SellerID = strings.TrimSpace(os.Getenv("ALIPAY_SELLER_ID"))
	privateKeyFile := strings.TrimSpace(os.Getenv("ALIPAY_PRIVATE_KEY_FILE"))
	publicKeyFile := strings.TrimSpace(os.Getenv("ALIPAY_PUBLIC_KEY_FILE"))
	cfg.GatewayURL = strings.TrimSpace(os.Getenv("ALIPAY_GATEWAY_URL"))
	cfg.NotifyURL = strings.TrimSpace(os.Getenv("ALIPAY_NOTIFY_URL"))
	cfg.ReturnURL = strings.TrimSpace(os.Getenv("ALIPAY_RETURN_URL"))
	rawMode := strings.TrimSpace(os.Getenv("ALIPAY_DIRECT_MODE"))
	rawAllowlist := strings.TrimSpace(os.Getenv("ALIPAY_DIRECT_ALLOWLIST_USER_IDS"))
	rawMinTopUp := strings.TrimSpace(os.Getenv("ALIPAY_DIRECT_MIN_TOPUP"))

	anyConfigured := cfg.AppID != "" ||
		cfg.SellerID != "" ||
		privateKeyFile != "" ||
		publicKeyFile != "" ||
		cfg.GatewayURL != "" ||
		cfg.NotifyURL != "" ||
		cfg.ReturnURL != "" ||
		rawMode != "" ||
		rawAllowlist != "" ||
		rawMinTopUp != ""

	if !anyConfigured {
		stored := cloneAlipayDirectConfig(cfg)
		alipayDirectSnapshot.Store(&stored)
		return cfg, nil
	}

	var loadErrs []error

	if rawMode != "" {
		normalizedMode := normalizeAlipayDirectMode(rawMode)
		if !strings.EqualFold(rawMode, normalizedMode) {
			loadErrs = append(loadErrs, fmt.Errorf("invalid ALIPAY_DIRECT_MODE %q", rawMode))
		}
		cfg.Mode = normalizedMode
	}

	if rawAllowlist != "" {
		ids, err := parseWeChatPayAllowlist(rawAllowlist)
		if err != nil {
			loadErrs = append(loadErrs, fmt.Errorf("invalid ALIPAY_DIRECT_ALLOWLIST_USER_IDS: %w", err))
		} else {
			cfg.AllowlistUserIDs = ids
		}
	}

	if rawMinTopUp != "" {
		parsed, err := strconv.Atoi(rawMinTopUp)
		if err != nil || parsed < 0 {
			loadErrs = append(loadErrs, errors.New("invalid ALIPAY_DIRECT_MIN_TOPUP: must be a non-negative integer"))
		} else {
			cfg.MinTopUp = parsed
		}
	}

	if cfg.GatewayURL != "" {
		if err := ValidateAlipayDirectHTTPSURL("gateway URL", cfg.GatewayURL); err != nil {
			loadErrs = append(loadErrs, err)
		}
	}
	if cfg.NotifyURL != "" {
		if err := ValidateAlipayDirectHTTPSURL("notify URL", cfg.NotifyURL); err != nil {
			loadErrs = append(loadErrs, err)
		}
	}
	if cfg.ReturnURL != "" {
		if err := ValidateAlipayDirectHTTPSURL("return URL", cfg.ReturnURL); err != nil {
			loadErrs = append(loadErrs, err)
		}
	}

	if privateKeyFile != "" {
		privKey, err := readAlipayRSAPrivateKeyFile(privateKeyFile)
		if err != nil {
			loadErrs = append(loadErrs, fmt.Errorf("load ALIPAY_PRIVATE_KEY_FILE: %w", err))
		} else {
			cfg.PrivateKey = privKey
		}
	}

	if publicKeyFile != "" {
		pubKey, err := readAlipayRSAPublicKeyFile(publicKeyFile)
		if err != nil {
			loadErrs = append(loadErrs, fmt.Errorf("load ALIPAY_PUBLIC_KEY_FILE: %w", err))
		} else {
			cfg.PublicKey = pubKey
		}
	}

	if cfg.PrivateKey != nil && cfg.PublicKey != nil && rsaPublicKeysEqual(&cfg.PrivateKey.PublicKey, cfg.PublicKey) {
		loadErrs = append(loadErrs, errors.New("ALIPAY_PUBLIC_KEY_FILE matches ALIPAY_PRIVATE_KEY_FILE (must be Alipay Public Key, not App Public Key)"))
	}

	stored := cloneAlipayDirectConfig(cfg)
	alipayDirectSnapshot.Store(&stored)
	return cfg, errors.Join(loadErrs...)
}

func normalizeAlipayDirectMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case AlipayDirectModeCanary:
		return AlipayDirectModeCanary
	case AlipayDirectModeOn:
		return AlipayDirectModeOn
	default:
		return AlipayDirectModeOff
	}
}

func readAlipayRSAPrivateKeyFile(path string) (*rsa.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseAlipayRSAPrivateKey(data)
}

// ParseAlipayRSAPrivateKey parses an RSA-2048+ private key from either standard
// PEM or Alipay's raw Base64 DER text format (PKCS#8 or PKCS#1).
func ParseAlipayRSAPrivateKey(raw []byte) (*rsa.PrivateKey, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, errors.New("empty private key")
	}
	if strings.Contains(trimmed, "-----BEGIN ") {
		return ParseRSAPrivateKeyFromPEM(raw)
	}
	compact := stripWhitespace(trimmed)
	der, err := base64.StdEncoding.DecodeString(compact)
	if err != nil {
		return nil, errors.New("invalid base64 private key")
	}
	if parsed, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		key, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("PKCS#8 private key is not RSA")
		}
		if key.N == nil || key.N.BitLen() < AlipayDirectMinRSAKeyBits {
			return nil, errors.New("RSA private key must be at least 2048 bits")
		}
		return key, nil
	}
	if key, err := x509.ParsePKCS1PrivateKey(der); err == nil {
		if key.N == nil || key.N.BitLen() < AlipayDirectMinRSAKeyBits {
			return nil, errors.New("RSA private key must be at least 2048 bits")
		}
		return key, nil
	}
	return nil, errors.New("unsupported RSA private key format")
}

func readAlipayRSAPublicKeyFile(path string) (*rsa.PublicKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseAlipayRSAPublicKey(data)
}

// ParseAlipayRSAPublicKey parses an RSA-2048+ public key from either standard
// PEM or Alipay's raw Base64 DER text format (PKIX SPKI or PKCS#1).
func ParseAlipayRSAPublicKey(raw []byte) (*rsa.PublicKey, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, errors.New("empty public key")
	}
	if strings.Contains(trimmed, "-----BEGIN ") {
		return ParseRSAPublicKeyFromPEM(raw)
	}
	compact := stripWhitespace(trimmed)
	der, err := base64.StdEncoding.DecodeString(compact)
	if err != nil {
		return nil, errors.New("invalid base64 public key")
	}
	if parsed, err := x509.ParsePKIXPublicKey(der); err == nil {
		key, ok := parsed.(*rsa.PublicKey)
		if !ok {
			return nil, errors.New("PKIX public key is not RSA")
		}
		if key.N == nil || key.N.BitLen() < AlipayDirectMinRSAKeyBits {
			return nil, errors.New("RSA public key must be at least 2048 bits")
		}
		return key, nil
	}
	if key, err := x509.ParsePKCS1PublicKey(der); err == nil {
		if key.N == nil || key.N.BitLen() < AlipayDirectMinRSAKeyBits {
			return nil, errors.New("RSA public key must be at least 2048 bits")
		}
		return key, nil
	}
	return nil, errors.New("unsupported RSA public key format")
}

func stripWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
