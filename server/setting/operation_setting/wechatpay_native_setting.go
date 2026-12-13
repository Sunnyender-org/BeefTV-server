package operation_setting

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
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
	WeChatPayNativeModeOff    = "off"
	WeChatPayNativeModeCanary = "canary"
	WeChatPayNativeModeOn     = "on"

	WeChatPayNativeAPIV3KeyLength = 32
	WeChatPayNativeMinRSAKeyBits  = 2048
)

var weChatNativeTradeNoPattern = regexp.MustCompile(`^WXT[A-Za-z0-9]{10,29}$`)
var weChatNativeMembershipTradeNoPattern = regexp.MustCompile(`^WXM[A-Za-z0-9]{10,29}$`)

// WeChatPayNativeConfig holds server-only WeChat Pay Native API v3 credentials
// and rollout controls loaded exclusively from environment variables and
// controlled secret files. It is intentionally never registered in GlobalConfig
// or persisted to the database options table.
type WeChatPayNativeConfig struct {
	MchID            string          `json:"-"`
	AppID            string          `json:"-"`
	MerchantSerialNo string          `json:"-"`
	PrivateKey       *rsa.PrivateKey `json:"-"`
	APIV3Key         []byte          `json:"-"`
	PublicKey        *rsa.PublicKey  `json:"-"`
	PublicKeyID      string          `json:"-"`
	NotifyURL        string          `json:"-"`
	Mode             string          `json:"-"`
	AllowlistUserIDs []int           `json:"-"`
	MinTopUp         int             `json:"-"`
}

var weChatPayNativeSnapshot atomic.Pointer[WeChatPayNativeConfig]

func init() {
	_, _ = InitWeChatPayNativeFromEnv()
}

func defaultWeChatPayNativeConfig() WeChatPayNativeConfig {
	return WeChatPayNativeConfig{
		Mode:             WeChatPayNativeModeOff,
		AllowlistUserIDs: []int{},
	}
}

func cloneWeChatPayNativeConfig(cfg WeChatPayNativeConfig) WeChatPayNativeConfig {
	cloned := cfg
	if len(cfg.APIV3Key) > 0 {
		cloned.APIV3Key = append([]byte(nil), cfg.APIV3Key...)
	} else {
		cloned.APIV3Key = nil
	}
	if len(cfg.AllowlistUserIDs) > 0 {
		cloned.AllowlistUserIDs = append([]int(nil), cfg.AllowlistUserIDs...)
	} else {
		cloned.AllowlistUserIDs = []int{}
	}
	return cloned
}

// GetWeChatPayNativeConfig returns an immutable copy of the current WeChat Pay
// Native API v3 configuration snapshot.
func GetWeChatPayNativeConfig() WeChatPayNativeConfig {
	snapshot := weChatPayNativeSnapshot.Load()
	if snapshot == nil {
		return defaultWeChatPayNativeConfig()
	}
	return cloneWeChatPayNativeConfig(*snapshot)
}

// SetWeChatPayNativeConfigForTest replaces the in-memory WeChat Pay Native
// configuration snapshot for tests and returns a cleanup function that restores
// the prior snapshot.
func SetWeChatPayNativeConfigForTest(cfg WeChatPayNativeConfig) func() {
	previous := GetWeChatPayNativeConfig()
	next := cloneWeChatPayNativeConfig(cfg)
	next.Mode = normalizeWeChatPayNativeMode(next.Mode)
	weChatPayNativeSnapshot.Store(&next)
	return func() {
		restored := cloneWeChatPayNativeConfig(previous)
		weChatPayNativeSnapshot.Store(&restored)
	}
}

// Configured reports whether all 7 required merchant/cryptographic credentials
// are validly loaded (and any explicit WECHATPAY_NOTIFY_URL is valid HTTPS).
func (c WeChatPayNativeConfig) Configured() bool {
	if strings.TrimSpace(c.MchID) == "" ||
		strings.TrimSpace(c.AppID) == "" ||
		strings.TrimSpace(c.MerchantSerialNo) == "" ||
		strings.TrimSpace(c.PublicKeyID) == "" {
		return false
	}
	if c.PrivateKey == nil || c.PrivateKey.N == nil || c.PrivateKey.N.BitLen() < WeChatPayNativeMinRSAKeyBits {
		return false
	}
	if c.PublicKey == nil || c.PublicKey.N == nil || c.PublicKey.N.BitLen() < WeChatPayNativeMinRSAKeyBits {
		return false
	}
	if len(c.APIV3Key) != WeChatPayNativeAPIV3KeyLength {
		return false
	}
	if strings.TrimSpace(c.NotifyURL) != "" {
		if err := ValidateWeChatPayNotifyURL(c.NotifyURL); err != nil {
			return false
		}
	}
	return true
}

// AllowsUser reports whether new WeChat Pay Native checkout is allowed for
// userID under the current rollout mode and allowlist.
func (c WeChatPayNativeConfig) AllowsUser(userID int) bool {
	return c.Configured() && epayWxpayRolloutAllowsUser(normalizeWeChatPayNativeMode(c.Mode), c.AllowlistUserIDs, userID)
}

// EffectiveMinTopUp returns the configured minimum top-up amount in integer
// CNY, falling back to operation_setting.MinTopUp when unset or non-positive.
func (c WeChatPayNativeConfig) EffectiveMinTopUp() int {
	if c.MinTopUp > 0 {
		return c.MinTopUp
	}
	if MinTopUp > 0 {
		return MinTopUp
	}
	return 1
}

// ResolveNotifyURL returns the validated HTTPS notify URL, using explicit
// WECHATPAY_NOTIFY_URL when configured or falling back to
// strings.TrimRight(fallbackCallbackBase, "/") + "/api/payments/wechat/notify".
func (c WeChatPayNativeConfig) ResolveNotifyURL(fallbackCallbackBase string) (string, error) {
	raw := strings.TrimSpace(c.NotifyURL)
	if raw == "" {
		base := strings.TrimRight(strings.TrimSpace(fallbackCallbackBase), "/")
		if base == "" {
			return "", errors.New("wechat pay notify URL is not configured")
		}
		raw = base + "/api/payments/wechat/notify"
	}
	if err := ValidateWeChatPayNotifyURL(raw); err != nil {
		return "", err
	}
	return raw, nil
}

// AllowsWeChatNative reports whether userID is permitted to see and initiate
// self-hosted WeChat Pay Native top-ups.
func AllowsWeChatNative(userID int) bool {
	return GetWeChatPayNativeConfig().AllowsUser(userID)
}

// GetWeChatPayNativeMinTopUp returns the active minimum top-up integer amount
// for WeChat Pay Native top-ups.
func GetWeChatPayNativeMinTopUp() int {
	return GetWeChatPayNativeConfig().EffectiveMinTopUp()
}

// IsWeChatNativeTradeNo verifies the immutable server-generated order number
// format for self-hosted WeChat Pay Native orders (preventing path injection
// and cross-provider confusion).
func IsWeChatNativeTradeNo(tradeNo string) bool {
	return weChatNativeTradeNoPattern.MatchString(tradeNo)
}

// IsWeChatNativeMembershipTradeNo verifies the server-generated order number
// format for standalone BeefTV membership / seat WeChat Pay Native orders.
func IsWeChatNativeMembershipTradeNo(tradeNo string) bool {
	return weChatNativeMembershipTradeNoPattern.MatchString(tradeNo)
}

// ValidateWeChatPayNotifyURL enforces an HTTPS notify URL with no userinfo,
// query string, or fragment.
func ValidateWeChatPayNotifyURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw {
		return errors.New("wechat pay notify URL must not be empty or have surrounding whitespace")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid wechat pay notify URL: %w", err)
	}
	if u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("wechat pay notify URL must use https without userinfo, query, or fragment")
	}
	if u.Path == "" || u.Path == "/" {
		return errors.New("wechat pay notify URL must include a callback path")
	}
	return nil
}

// InitWeChatPayNativeFromEnv loads WeChat Pay Native API v3 configuration from
// environment variables and secret files into an immutable atomic snapshot.
// When no WECHATPAY_* variables are set, it stores a disabled empty snapshot
// and returns nil. When partially configured or invalid, it still stores a safe
// snapshot (with Configured() == false on any credential error) and returns a
// descriptive error without leaking secret values.
func InitWeChatPayNativeFromEnv() (WeChatPayNativeConfig, error) {
	cfg := defaultWeChatPayNativeConfig()

	cfg.MchID = strings.TrimSpace(os.Getenv("WECHATPAY_MCH_ID"))
	cfg.AppID = strings.TrimSpace(os.Getenv("WECHATPAY_APP_ID"))
	cfg.MerchantSerialNo = strings.TrimSpace(os.Getenv("WECHATPAY_MERCHANT_SERIAL_NO"))
	certFile := strings.TrimSpace(os.Getenv("WECHATPAY_CERT_FILE"))
	privateKeyFile := strings.TrimSpace(os.Getenv("WECHATPAY_PRIVATE_KEY_FILE"))
	apiV3KeyFile := strings.TrimSpace(os.Getenv("WECHATPAY_API_V3_KEY_FILE"))
	publicKeyFile := strings.TrimSpace(os.Getenv("WECHATPAY_PUBLIC_KEY_FILE"))
	cfg.PublicKeyID = strings.TrimSpace(os.Getenv("WECHATPAY_PUBLIC_KEY_ID"))
	cfg.NotifyURL = strings.TrimSpace(os.Getenv("WECHATPAY_NOTIFY_URL"))
	rawMode := strings.TrimSpace(os.Getenv("WECHATPAY_NATIVE_MODE"))
	rawAllowlist := strings.TrimSpace(os.Getenv("WECHATPAY_NATIVE_ALLOWLIST_USER_IDS"))
	rawMinTopUp := strings.TrimSpace(os.Getenv("WECHATPAY_NATIVE_MIN_TOPUP"))

	anyConfigured := cfg.MchID != "" ||
		cfg.AppID != "" ||
		cfg.MerchantSerialNo != "" ||
		certFile != "" ||
		privateKeyFile != "" ||
		apiV3KeyFile != "" ||
		publicKeyFile != "" ||
		cfg.PublicKeyID != "" ||
		cfg.NotifyURL != "" ||
		rawMode != "" ||
		rawAllowlist != "" ||
		rawMinTopUp != ""

	if !anyConfigured {
		stored := cloneWeChatPayNativeConfig(cfg)
		weChatPayNativeSnapshot.Store(&stored)
		return cfg, nil
	}

	var loadErrs []error

	if rawMode != "" {
		normalizedMode := normalizeWeChatPayNativeMode(rawMode)
		if !strings.EqualFold(rawMode, normalizedMode) {
			loadErrs = append(loadErrs, fmt.Errorf("invalid WECHATPAY_NATIVE_MODE %q", rawMode))
		}
		cfg.Mode = normalizedMode
	}

	if rawAllowlist != "" {
		ids, err := parseWeChatPayAllowlist(rawAllowlist)
		if err != nil {
			loadErrs = append(loadErrs, fmt.Errorf("invalid WECHATPAY_NATIVE_ALLOWLIST_USER_IDS: %w", err))
		} else {
			cfg.AllowlistUserIDs = ids
		}
	}

	if rawMinTopUp != "" {
		parsed, err := strconv.Atoi(rawMinTopUp)
		if err != nil || parsed <= 0 {
			loadErrs = append(loadErrs, fmt.Errorf("invalid WECHATPAY_NATIVE_MIN_TOPUP: must be a positive integer"))
		} else {
			cfg.MinTopUp = parsed
		}
	}

	if cfg.NotifyURL != "" {
		if err := ValidateWeChatPayNotifyURL(cfg.NotifyURL); err != nil {
			loadErrs = append(loadErrs, err)
		}
	}

	if cfg.MerchantSerialNo == "" && certFile != "" {
		serial, err := readCertificateSerialFromPEMFile(certFile)
		if err != nil {
			loadErrs = append(loadErrs, fmt.Errorf("load WECHATPAY_CERT_FILE: %w", err))
		} else {
			cfg.MerchantSerialNo = serial
		}
	}

	if privateKeyFile != "" {
		privKey, err := readRSAPrivateKeyFromPEMFile(privateKeyFile)
		if err != nil {
			loadErrs = append(loadErrs, fmt.Errorf("load WECHATPAY_PRIVATE_KEY_FILE: %w", err))
		} else {
			cfg.PrivateKey = privKey
		}
	}

	if apiV3KeyFile != "" {
		keyBytes, err := readWeChatAPIV3KeyFile(apiV3KeyFile)
		if err != nil {
			loadErrs = append(loadErrs, fmt.Errorf("load WECHATPAY_API_V3_KEY_FILE: %w", err))
		} else {
			cfg.APIV3Key = keyBytes
		}
	}

	if publicKeyFile != "" {
		pubKey, err := readRSAPublicKeyFromPEMFile(publicKeyFile)
		if err != nil {
			loadErrs = append(loadErrs, fmt.Errorf("load WECHATPAY_PUBLIC_KEY_FILE: %w", err))
		} else {
			cfg.PublicKey = pubKey
		}
	}

	stored := cloneWeChatPayNativeConfig(cfg)
	weChatPayNativeSnapshot.Store(&stored)
	return cfg, errors.Join(loadErrs...)
}

func normalizeWeChatPayNativeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case WeChatPayNativeModeCanary:
		return WeChatPayNativeModeCanary
	case WeChatPayNativeModeOn:
		return WeChatPayNativeModeOn
	default:
		return WeChatPayNativeModeOff
	}
}

func parseWeChatPayAllowlist(raw string) ([]int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []int{}, nil
	}
	var rawIDs []int
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &rawIDs); err != nil {
			return nil, errors.New("malformed JSON integer array")
		}
	} else {
		parts := strings.Split(trimmed, ",")
		rawIDs = make([]int, 0, len(parts))
		for _, part := range parts {
			item := strings.TrimSpace(part)
			if item == "" {
				continue
			}
			id, err := strconv.Atoi(item)
			if err != nil {
				return nil, fmt.Errorf("invalid user id %q", item)
			}
			rawIDs = append(rawIDs, id)
		}
	}

	seen := make(map[int]struct{}, len(rawIDs))
	result := make([]int, 0, len(rawIDs))
	for _, id := range rawIDs {
		if id <= 0 {
			return nil, fmt.Errorf("user id must be positive: %d", id)
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result, nil
}

func readCertificateSerialFromPEMFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return ParseCertificateSerialFromPEM(data)
}

// ParseCertificateSerialFromPEM extracts the uppercase hexadecimal serial
// number from an X.509 certificate PEM block.
func ParseCertificateSerialFromPEM(pemBytes []byte) (string, error) {
	rest := pemBytes
	for len(rest) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return "", err
		}
		if cert.SerialNumber == nil || cert.SerialNumber.Sign() <= 0 {
			return "", errors.New("certificate serial number is empty or non-positive")
		}
		rawBytes := cert.SerialNumber.Bytes()
		if len(rawBytes) == 0 {
			return strings.ToUpper(cert.SerialNumber.Text(16)), nil
		}
		return fmt.Sprintf("%X", rawBytes), nil
	}
	return "", errors.New("no CERTIFICATE PEM block found")
}

func readRSAPrivateKeyFromPEMFile(path string) (*rsa.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseRSAPrivateKeyFromPEM(data)
}

// ParseRSAPrivateKeyFromPEM parses an RSA private key in either PKCS#8 or PKCS#1
// PEM format.
func ParseRSAPrivateKeyFromPEM(pemBytes []byte) (*rsa.PrivateKey, error) {
	rest := pemBytes
	for len(rest) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		switch block.Type {
		case "PRIVATE KEY":
			parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				return nil, err
			}
			key, ok := parsed.(*rsa.PrivateKey)
			if !ok {
				return nil, errors.New("PKCS#8 private key is not RSA")
			}
			if key.N == nil || key.N.BitLen() < WeChatPayNativeMinRSAKeyBits {
				return nil, errors.New("RSA private key must be at least 2048 bits")
			}
			return key, nil
		case "RSA PRIVATE KEY":
			key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
			if err != nil {
				return nil, err
			}
			if key.N == nil || key.N.BitLen() < WeChatPayNativeMinRSAKeyBits {
				return nil, errors.New("RSA private key must be at least 2048 bits")
			}
			return key, nil
		}
	}
	return nil, errors.New("no RSA PRIVATE KEY or PKCS#8 PRIVATE KEY PEM block found")
}

func readRSAPublicKeyFromPEMFile(path string) (*rsa.PublicKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseRSAPublicKeyFromPEM(data)
}

// ParseRSAPublicKeyFromPEM parses an RSA public key from a PKIX PUBLIC KEY,
// PKCS#1 RSA PUBLIC KEY, or X.509 CERTIFICATE PEM block.
func ParseRSAPublicKeyFromPEM(pemBytes []byte) (*rsa.PublicKey, error) {
	rest := pemBytes
	for len(rest) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		switch block.Type {
		case "PUBLIC KEY":
			parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
			if err != nil {
				return nil, err
			}
			key, ok := parsed.(*rsa.PublicKey)
			if !ok {
				return nil, errors.New("PKIX public key is not RSA")
			}
			if key.N == nil || key.N.BitLen() < WeChatPayNativeMinRSAKeyBits {
				return nil, errors.New("RSA public key must be at least 2048 bits")
			}
			return key, nil
		case "RSA PUBLIC KEY":
			key, err := x509.ParsePKCS1PublicKey(block.Bytes)
			if err != nil {
				return nil, err
			}
			if key.N == nil || key.N.BitLen() < WeChatPayNativeMinRSAKeyBits {
				return nil, errors.New("RSA public key must be at least 2048 bits")
			}
			return key, nil
		case "CERTIFICATE":
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, err
			}
			key, ok := cert.PublicKey.(*rsa.PublicKey)
			if !ok {
				return nil, errors.New("certificate public key is not RSA")
			}
			if key.N == nil || key.N.BitLen() < WeChatPayNativeMinRSAKeyBits {
				return nil, errors.New("RSA public key must be at least 2048 bits")
			}
			return key, nil
		}
	}
	return nil, errors.New("no RSA PUBLIC KEY or CERTIFICATE PEM block found")
}

func readWeChatAPIV3KeyFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(data))
	if len(trimmed) != WeChatPayNativeAPIV3KeyLength {
		return nil, fmt.Errorf("APIv3 key must be strictly %d bytes, got %d", WeChatPayNativeAPIV3KeyLength, len(trimmed))
	}
	return []byte(trimmed), nil
}
