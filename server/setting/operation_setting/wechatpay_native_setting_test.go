package operation_setting

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/require"
)

func generateTestWeChatRSAKeyAndCert(t *testing.T, serial *big.Int) (*rsa.PrivateKey, []byte, []byte, []byte, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	pkcs8Bytes, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	pkcs8PEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8Bytes})

	pkcs1PEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	pkixBytes, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	pkixPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkixBytes})

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "wechatpay-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	return key, pkcs8PEM, pkcs1PEM, pkixPEM, certPEM
}

func clearWeChatPayEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"WECHATPAY_MCH_ID",
		"WECHATPAY_APP_ID",
		"WECHATPAY_MERCHANT_SERIAL_NO",
		"WECHATPAY_CERT_FILE",
		"WECHATPAY_PRIVATE_KEY_FILE",
		"WECHATPAY_API_V3_KEY_FILE",
		"WECHATPAY_PUBLIC_KEY_FILE",
		"WECHATPAY_PUBLIC_KEY_ID",
		"WECHATPAY_NOTIFY_URL",
		"WECHATPAY_NATIVE_MODE",
		"WECHATPAY_NATIVE_ALLOWLIST_USER_IDS",
		"WECHATPAY_NATIVE_MIN_TOPUP",
	} {
		t.Setenv(k, "")
	}
	restore := SetWeChatPayNativeConfigForTest(defaultWeChatPayNativeConfig())
	t.Cleanup(restore)
}

func TestWeChatPayNativeConfigNotRegisteredInGlobalDBConfig(t *testing.T) {
	require.Nil(t, config.GlobalConfig.Get("wechatpay_native_setting"))
	require.Nil(t, config.GlobalConfig.Get("wechatpay_native"))
}

func TestInitWeChatPayNativeFromEnvLoadsAllCredentialsAndAutoSerial(t *testing.T) {
	clearWeChatPayEnv(t)

	serial := new(big.Int)
	serial.SetString("0A1B2C3D4E5F60718293A4B5C6D7E8F9", 16)
	_, pkcs8PEM, _, _, certPEM := generateTestWeChatRSAKeyAndCert(t, serial)
	_, _, _, wxPubPEM, _ := generateTestWeChatRSAKeyAndCert(t, big.NewInt(2))

	dir := t.TempDir()
	privPath := filepath.Join(dir, "apiclient_key.pem")
	certPath := filepath.Join(dir, "apiclient_cert.pem")
	pubPath := filepath.Join(dir, "pub_key.pem")
	v3Path := filepath.Join(dir, "apiv3_key.txt")

	require.NoError(t, os.WriteFile(privPath, pkcs8PEM, 0600))
	require.NoError(t, os.WriteFile(certPath, certPEM, 0600))
	require.NoError(t, os.WriteFile(pubPath, wxPubPEM, 0600))
	require.NoError(t, os.WriteFile(v3Path, []byte("  0123456789abcdef0123456789abcdef\n"), 0600))

	t.Setenv("WECHATPAY_MCH_ID", "1600000001")
	t.Setenv("WECHATPAY_APP_ID", "wx1234567890abcdef")
	t.Setenv("WECHATPAY_CERT_FILE", certPath)
	t.Setenv("WECHATPAY_PRIVATE_KEY_FILE", privPath)
	t.Setenv("WECHATPAY_API_V3_KEY_FILE", v3Path)
	t.Setenv("WECHATPAY_PUBLIC_KEY_FILE", pubPath)
	t.Setenv("WECHATPAY_PUBLIC_KEY_ID", "PUB_KEY_ID_01160000000120261202000001")
	t.Setenv("WECHATPAY_NOTIFY_URL", "https://beeftv.cn/api/payments/wechat/notify")
	t.Setenv("WECHATPAY_NATIVE_MODE", "canary")
	t.Setenv("WECHATPAY_NATIVE_ALLOWLIST_USER_IDS", "1, 42, 42")
	t.Setenv("WECHATPAY_NATIVE_MIN_TOPUP", "1")

	cfg, err := InitWeChatPayNativeFromEnv()
	require.NoError(t, err)
	require.True(t, cfg.Configured())
	require.Equal(t, "0A1B2C3D4E5F60718293A4B5C6D7E8F9", cfg.MerchantSerialNo)
	require.Equal(t, 32, len(cfg.APIV3Key))
	require.Equal(t, []int{1, 42}, cfg.AllowlistUserIDs)
	require.Equal(t, 1, cfg.EffectiveMinTopUp())
	require.True(t, AllowsWeChatNative(1))
	require.True(t, AllowsWeChatNative(42))
	require.False(t, AllowsWeChatNative(7))

	// Returned snapshot is defensively cloned.
	snap := GetWeChatPayNativeConfig()
	snap.AllowlistUserIDs[0] = 999
	snap.APIV3Key[0] = 'X'
	fresh := GetWeChatPayNativeConfig()
	require.Equal(t, []int{1, 42}, fresh.AllowlistUserIDs)
	require.Equal(t, byte('0'), fresh.APIV3Key[0])
}

func TestInitWeChatPayNativeSupportsPKCS1PrivateCertPublicJSONAllowlistAndFallbackMinTopUp(t *testing.T) {
	clearWeChatPayEnv(t)

	prevMinTopUp := MinTopUp
	MinTopUp = 25
	t.Cleanup(func() { MinTopUp = prevMinTopUp })

	_, _, pkcs1PEM, _, wxCertPEM := generateTestWeChatRSAKeyAndCert(t, big.NewInt(99))
	dir := t.TempDir()
	privPath := filepath.Join(dir, "priv_pkcs1.pem")
	pubCertPath := filepath.Join(dir, "wx_cert.pem")
	v3Path := filepath.Join(dir, "v3.key")

	require.NoError(t, os.WriteFile(privPath, pkcs1PEM, 0600))
	require.NoError(t, os.WriteFile(pubCertPath, wxCertPEM, 0600))
	require.NoError(t, os.WriteFile(v3Path, []byte("abcdefghijklmnopqrstuvwxyz123456"), 0600))

	t.Setenv("WECHATPAY_MCH_ID", "1600000002")
	t.Setenv("WECHATPAY_APP_ID", "wxabcdef1234567890")
	t.Setenv("WECHATPAY_MERCHANT_SERIAL_NO", "ABCDEF123456")
	t.Setenv("WECHATPAY_PRIVATE_KEY_FILE", privPath)
	t.Setenv("WECHATPAY_API_V3_KEY_FILE", v3Path)
	t.Setenv("WECHATPAY_PUBLIC_KEY_FILE", pubCertPath)
	t.Setenv("WECHATPAY_PUBLIC_KEY_ID", "PUB_KEY_ID_TEST")
	t.Setenv("WECHATPAY_NATIVE_MODE", "canary")
	t.Setenv("WECHATPAY_NATIVE_ALLOWLIST_USER_IDS", "[5, 9]")

	cfg, err := InitWeChatPayNativeFromEnv()
	require.NoError(t, err)
	require.True(t, cfg.Configured())
	require.Equal(t, 25, GetWeChatPayNativeMinTopUp())
	require.True(t, AllowsWeChatNative(5))
	require.True(t, AllowsWeChatNative(9))
	require.False(t, AllowsWeChatNative(1))

	notifyURL, err := cfg.ResolveNotifyURL("https://beeftv.cn/")
	require.NoError(t, err)
	require.Equal(t, "https://beeftv.cn/api/payments/wechat/notify", notifyURL)
}

func TestWeChatPayNativeConfigValidationFailuresFailClosed(t *testing.T) {
	clearWeChatPayEnv(t)

	_, pkcs8PEM, _, wxPubPEM, _ := generateTestWeChatRSAKeyAndCert(t, big.NewInt(1))
	dir := t.TempDir()
	privPath := filepath.Join(dir, "priv.pem")
	pubPath := filepath.Join(dir, "pub.pem")
	shortV3Path := filepath.Join(dir, "v3_short.key")

	require.NoError(t, os.WriteFile(privPath, pkcs8PEM, 0600))
	require.NoError(t, os.WriteFile(pubPath, wxPubPEM, 0600))
	require.NoError(t, os.WriteFile(shortV3Path, []byte("only-31-bytes-long-secret-key!!"), 0600))

	t.Setenv("WECHATPAY_MCH_ID", "1600000001")
	t.Setenv("WECHATPAY_APP_ID", "wx123")
	t.Setenv("WECHATPAY_MERCHANT_SERIAL_NO", "SER123")
	t.Setenv("WECHATPAY_PRIVATE_KEY_FILE", privPath)
	t.Setenv("WECHATPAY_API_V3_KEY_FILE", shortV3Path)
	t.Setenv("WECHATPAY_PUBLIC_KEY_FILE", pubPath)
	t.Setenv("WECHATPAY_PUBLIC_KEY_ID", "PUB_KEY_ID_1")
	t.Setenv("WECHATPAY_NATIVE_MODE", "on")

	cfg, err := InitWeChatPayNativeFromEnv()
	require.Error(t, err)
	require.False(t, cfg.Configured())
	require.False(t, AllowsWeChatNative(1))

	for _, badURL := range []string{
		"",
		"http://beeftv.cn/api/payments/wechat/notify",
		"https://user:pass@beeftv.cn/api/payments/wechat/notify",
		"https://beeftv.cn/api/payments/wechat/notify?foo=bar",
		"https://beeftv.cn/api/payments/wechat/notify#frag",
		"https://beeftv.cn/",
		"https://beeftv.cn",
	} {
		require.Error(t, ValidateWeChatPayNotifyURL(badURL), badURL)
	}
	require.NoError(t, ValidateWeChatPayNotifyURL("https://beeftv.cn/api/payments/wechat/notify"))
}

func TestIsWeChatNativeTradeNo(t *testing.T) {
	require.True(t, IsWeChatNativeTradeNo("WXT1234567890"))
	require.True(t, IsWeChatNativeTradeNo("WXTAbCdEf0123456789xyz1234567890"))
	require.False(t, IsWeChatNativeTradeNo("WXT123456789"))                      // too short (9 suffix chars)
	require.False(t, IsWeChatNativeTradeNo("WXT123456789012345678901234567890")) // too long (33 chars)
	require.False(t, IsWeChatNativeTradeNo("ZPT1234567890123456"))               // wrong prefix
	require.False(t, IsWeChatNativeTradeNo("WXT1234567890/../close"))            // path injection
	require.False(t, IsWeChatNativeTradeNo("WXT1234567890?mchid=1"))             // query injection
	require.False(t, IsWeChatNativeTradeNo("WXT1234567890_abc"))                 // underscore rejected
	require.False(t, IsWeChatNativeTradeNo("WXM1234567890"))                     // membership prefix must NOT match top-up

	require.True(t, IsWeChatNativeMembershipTradeNo("WXM1234567890"))
	require.True(t, IsWeChatNativeMembershipTradeNo("WXMAbCdEf0123456789xyz1234567890"))
	require.False(t, IsWeChatNativeMembershipTradeNo("WXT1234567890")) // top-up prefix must NOT match membership
	require.False(t, IsWeChatNativeMembershipTradeNo("ALM1234567890")) // alipay membership prefix rejected
	require.False(t, IsWeChatNativeMembershipTradeNo("WXM123456789"))  // too short
	require.False(t, IsWeChatNativeMembershipTradeNo("WXM1234567890/evil"))
}
