package operation_setting

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func generateTestRSAKeyPair(t *testing.T, bits int) *rsa.PrivateKey {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, bits)
	require.NoError(t, err)
	return priv
}

func writeAlipayTestKeyFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

func TestInitAlipayDirectFromEnvSupportsRawBase64AndPEM(t *testing.T) {
	restore := SetAlipayDirectConfigForTest(AlipayDirectConfig{})
	defer restore()

	appKey := generateTestRSAKeyPair(t, 2048)
	alipayKey := generateTestRSAKeyPair(t, 2048)

	dir := t.TempDir()
	pkcs8DER, err := x509.MarshalPKCS8PrivateKey(appKey)
	require.NoError(t, err)
	spkiDER, err := x509.MarshalPKIXPublicKey(&alipayKey.PublicKey)
	require.NoError(t, err)

	// Case 1: Raw Base64 DER (Alipay Open Platform key tool default output)
	privRawPath := writeAlipayTestKeyFile(t, dir, "app_priv_raw.txt", []byte(base64.StdEncoding.EncodeToString(pkcs8DER)))
	pubRawPath := writeAlipayTestKeyFile(t, dir, "alipay_pub_raw.txt", []byte(base64.StdEncoding.EncodeToString(spkiDER)))

	t.Setenv("ALIPAY_APP_ID", "2021007129684094")
	t.Setenv("ALIPAY_SELLER_ID", "2088123456789012")
	t.Setenv("ALIPAY_PRIVATE_KEY_FILE", privRawPath)
	t.Setenv("ALIPAY_PUBLIC_KEY_FILE", pubRawPath)
	t.Setenv("ALIPAY_NOTIFY_URL", "https://beeftv.cn/api/payments/alipay/notify")
	t.Setenv("ALIPAY_RETURN_URL", "https://beeftv.cn/api/payments/alipay/return")
	t.Setenv("ALIPAY_DIRECT_MODE", "canary")
	t.Setenv("ALIPAY_DIRECT_ALLOWLIST_USER_IDS", "1, 2, 2")
	t.Setenv("ALIPAY_DIRECT_MIN_TOPUP", "1")

	cfg, err := InitAlipayDirectFromEnv()
	require.NoError(t, err)
	require.True(t, cfg.Configured())
	require.Equal(t, "2021007129684094", cfg.AppID)
	require.Equal(t, "2088123456789012", cfg.SellerID)
	require.Equal(t, AlipayDefaultGatewayURL, cfg.EffectiveGatewayURL())
	require.Equal(t, 1, GetAlipayDirectMinTopUp())
	require.True(t, AllowsAlipayDirect(1))
	require.True(t, AllowsAlipayDirect(2))
	require.False(t, AllowsAlipayDirect(3))

	// Mutating returned snapshot must not mutate global snapshot
	snap := GetAlipayDirectConfig()
	snap.AllowlistUserIDs[0] = 999
	require.Equal(t, []int{1, 2}, GetAlipayDirectConfig().AllowlistUserIDs)

	// Case 2: Standard PEM PKCS#1 private + PKIX public, min_topup=0 falls back cleanly
	oldMinTopUp := MinTopUp
	MinTopUp = 20
	t.Cleanup(func() { MinTopUp = oldMinTopUp })

	privPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(appKey)})
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: spkiDER})
	privPEMPath := writeAlipayTestKeyFile(t, dir, "app_priv.pem", privPEM)
	pubPEMPath := writeAlipayTestKeyFile(t, dir, "alipay_pub.pem", pubPEM)

	t.Setenv("ALIPAY_PRIVATE_KEY_FILE", privPEMPath)
	t.Setenv("ALIPAY_PUBLIC_KEY_FILE", pubPEMPath)
	t.Setenv("ALIPAY_DIRECT_MODE", "on")
	t.Setenv("ALIPAY_DIRECT_MIN_TOPUP", "0")

	cfg2, err := InitAlipayDirectFromEnv()
	require.NoError(t, err)
	require.True(t, cfg2.Configured())
	require.Equal(t, 20, GetAlipayDirectMinTopUp())
	require.True(t, AllowsAlipayDirect(999))
}

func TestInitAlipayDirectRejectsAppPublicKeyConfusionAndWeakKeys(t *testing.T) {
	restore := SetAlipayDirectConfigForTest(AlipayDirectConfig{})
	defer restore()

	appKey := generateTestRSAKeyPair(t, 2048)
	dir := t.TempDir()
	pkcs8DER, err := x509.MarshalPKCS8PrivateKey(appKey)
	require.NoError(t, err)
	appPubDER, err := x509.MarshalPKIXPublicKey(&appKey.PublicKey)
	require.NoError(t, err)

	privPath := writeAlipayTestKeyFile(t, dir, "app_priv.txt", []byte(base64.StdEncoding.EncodeToString(pkcs8DER)))
	wrongPubPath := writeAlipayTestKeyFile(t, dir, "app_pub_not_alipay.txt", []byte(base64.StdEncoding.EncodeToString(appPubDER)))

	t.Setenv("ALIPAY_APP_ID", "2021007129684094")
	t.Setenv("ALIPAY_PRIVATE_KEY_FILE", privPath)
	t.Setenv("ALIPAY_PUBLIC_KEY_FILE", wrongPubPath)
	t.Setenv("ALIPAY_DIRECT_MODE", "on")

	cfg, err := InitAlipayDirectFromEnv()
	require.Error(t, err)
	require.Contains(t, err.Error(), "not App Public Key")
	require.False(t, cfg.Configured())
	require.False(t, AllowsAlipayDirect(1))

	// Weak 1024-bit RSA key must be rejected
	weakKey := generateTestRSAKeyPair(t, 1024)
	weakPubDER, err := x509.MarshalPKIXPublicKey(&weakKey.PublicKey)
	require.NoError(t, err)
	weakPubPath := writeAlipayTestKeyFile(t, dir, "weak_pub.txt", []byte(base64.StdEncoding.EncodeToString(weakPubDER)))
	t.Setenv("ALIPAY_PUBLIC_KEY_FILE", weakPubPath)

	cfgWeak, err := InitAlipayDirectFromEnv()
	require.Error(t, err)
	require.False(t, cfgWeak.Configured())
	require.False(t, AllowsAlipayDirect(1))
}

func TestAlipayDirectTradeNoAndURLValidation(t *testing.T) {
	require.True(t, IsAlipayDirectTradeNo("ALT1234567890abcd"))
	require.False(t, IsAlipayDirectTradeNo("WXT1234567890abcd"))
	require.False(t, IsAlipayDirectTradeNo("ALT123"))
	require.False(t, IsAlipayDirectTradeNo("ALT1234567890/evil"))
	require.False(t, IsAlipayDirectTradeNo("ALM1234567890abcd")) // membership prefix must NOT match top-up

	require.True(t, IsAlipayDirectMembershipTradeNo("ALM1234567890abcd"))
	require.False(t, IsAlipayDirectMembershipTradeNo("ALT1234567890abcd")) // top-up prefix must NOT match membership
	require.False(t, IsAlipayDirectMembershipTradeNo("WXM1234567890abcd")) // wechat prefix rejected
	require.False(t, IsAlipayDirectMembershipTradeNo("ALM123"))
	require.False(t, IsAlipayDirectMembershipTradeNo("ALM1234567890/evil"))

	require.NoError(t, ValidateAlipayDirectHTTPSURL("notify URL", "https://beeftv.cn/api/payments/alipay/notify"))
	require.Error(t, ValidateAlipayDirectHTTPSURL("notify URL", "http://beeftv.cn/api/payments/alipay/notify"))
	require.Error(t, ValidateAlipayDirectHTTPSURL("notify URL", "https://beeftv.cn/api/payments/alipay/notify?foo=bar"))
	require.Error(t, ValidateAlipayDirectHTTPSURL("notify URL", "https://user:pass@beeftv.cn/api/payments/alipay/notify"))
	require.Error(t, ValidateAlipayDirectHTTPSURL("notify URL", "https://beeftv.cn/"))
}
