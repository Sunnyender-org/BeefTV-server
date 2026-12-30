package service

import (
	"bytes"
	"context"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func writeRestrictedTestSecret(t *testing.T, dir, name, val string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, []byte(val+"\n"), 0o600))
	return p
}

func TestInitGlobalCloudSyncCOSStorageValidation(t *testing.T) {
	t.Cleanup(SetGlobalCloudSyncCOSStoreForTest(nil))
	dir := t.TempDir()
	idFile := writeRestrictedTestSecret(t, dir, "sid", "AKIDglobal0123456789abcdef0123456789")
	keyFile := writeRestrictedTestSecret(t, dir, "skey", "globalSecretKey0123456789abcdef012345")

	clearEnv := func() {
		for _, k := range []string{
			"SYNC_GLOBAL_COS_BUCKET",
			"SYNC_GLOBAL_COS_REGION",
			"SYNC_GLOBAL_COS_SECRET_ID",
			"SYNC_GLOBAL_COS_SECRET_KEY",
			"SYNC_GLOBAL_COS_SECRET_ID_FILE",
			"SYNC_GLOBAL_COS_SECRET_KEY_FILE",
			"SYNC_GLOBAL_COS_CI_ENABLED",
		} {
			t.Setenv(k, "")
		}
	}

	// Plaintext secrets rejected.
	clearEnv()
	t.Setenv("SYNC_GLOBAL_COS_SECRET_ID", "plaintext-disallowed-value-123456")
	require.Error(t, InitGlobalCloudSyncCOSStorage(context.Background(), 0))

	clearEnv()
	t.Setenv("SYNC_GLOBAL_COS_SECRET_KEY", "plaintext-disallowed-value-123456")
	require.Error(t, InitGlobalCloudSyncCOSStorage(context.Background(), 0))

	// Empty bucket cleanly disables.
	clearEnv()
	require.NoError(t, InitGlobalCloudSyncCOSStorage(context.Background(), 0))
	require.Nil(t, GetGlobalCloudSyncCOSStore())

	// Mainland region rejected for global COS.
	clearEnv()
	t.Setenv("SYNC_GLOBAL_COS_BUCKET", "beeftv-sync-global-1234567890")
	t.Setenv("SYNC_GLOBAL_COS_REGION", "ap-guangzhou")
	t.Setenv("SYNC_GLOBAL_COS_SECRET_ID_FILE", idFile)
	t.Setenv("SYNC_GLOBAL_COS_SECRET_KEY_FILE", keyFile)
	require.Error(t, InitGlobalCloudSyncCOSStorage(context.Background(), 0))

	// Non-Tencent region rejected.
	clearEnv()
	t.Setenv("SYNC_GLOBAL_COS_BUCKET", "beeftv-sync-global-1234567890")
	t.Setenv("SYNC_GLOBAL_COS_REGION", "us-east-1")
	t.Setenv("SYNC_GLOBAL_COS_SECRET_ID_FILE", idFile)
	t.Setenv("SYNC_GLOBAL_COS_SECRET_KEY_FILE", keyFile)
	require.Error(t, InitGlobalCloudSyncCOSStorage(context.Background(), 0))

	// Invalid CI bool rejected.
	clearEnv()
	t.Setenv("SYNC_GLOBAL_COS_BUCKET", "beeftv-sync-global-1234567890")
	t.Setenv("SYNC_GLOBAL_COS_REGION", "na-siliconvalley")
	t.Setenv("SYNC_GLOBAL_COS_CI_ENABLED", "maybe")
	t.Setenv("SYNC_GLOBAL_COS_SECRET_ID_FILE", idFile)
	t.Setenv("SYNC_GLOBAL_COS_SECRET_KEY_FILE", keyFile)
	require.Error(t, InitGlobalCloudSyncCOSStorage(context.Background(), 0))

	// Valid na-siliconvalley bucket succeeds.
	clearEnv()
	t.Setenv("SYNC_GLOBAL_COS_BUCKET", "beeftv-sync-global-1234567890")
	t.Setenv("SYNC_GLOBAL_COS_REGION", "na-siliconvalley")
	t.Setenv("SYNC_GLOBAL_COS_CI_ENABLED", "true")
	t.Setenv("SYNC_GLOBAL_COS_SECRET_ID_FILE", idFile)
	t.Setenv("SYNC_GLOBAL_COS_SECRET_KEY_FILE", keyFile)
	require.NoError(t, InitGlobalCloudSyncCOSStorage(context.Background(), 0))
	st, ok := GetGlobalCloudSyncCOSStore().(*COSCloudSyncStore)
	require.True(t, ok)
	require.NotNil(t, st)
	require.Equal(t, "na-siliconvalley", st.Region())
	require.Equal(t, "beeftv-sync-global-1234567890", st.Bucket())
	require.True(t, st.isGlobalCOS)
	require.True(t, st.CIEnabled())
	require.Equal(t, model.CloudSyncStorageBackendCOSGlobal, cloudSyncStorageBackendName(st))
}

func TestCloudSyncUploadRoutingPrefersGlobalCOSOverR2(t *testing.T) {
	cnCOS := newMockCloudSyncBlobStore()
	globalCOS := &COSCloudSyncStore{bucket: "beeftv-sync-global-1234567890", region: "na-siliconvalley", isGlobalCOS: true}
	r2Store := &COSCloudSyncStore{bucket: "beeftv-r2-test", region: "auto", isR2: true}

	t.Cleanup(SetCloudSyncStoreForTest(cnCOS, nil))
	t.Cleanup(SetGlobalCloudSyncCOSStoreForTest(globalCOS))
	t.Cleanup(SetGlobalCloudSyncR2StoreForTest(r2Store))

	// Global market prefers cos_global over r2 and domestic cos.
	picked, backend := selectCloudSyncUploadStore(WithCloudSyncMarket(context.Background(), SiteMarketGlobal), cnCOS)
	require.Equal(t, globalCOS, picked)
	require.Equal(t, model.CloudSyncStorageBackendCOSGlobal, backend)

	// Enterprise market stays on domestic cos.
	pickedCN, backendCN := selectCloudSyncUploadStore(WithCloudSyncMarket(context.Background(), SiteMarketEnterprise), cnCOS)
	require.Equal(t, cnCOS, pickedCN)
	require.Equal(t, model.CloudSyncStorageBackendCOS, backendCN)

	// Per-row store dispatch.
	require.Equal(t, globalCOS, cloudSyncStoreForBackend(model.CloudSyncStorageBackendCOSGlobal, cnCOS))
	require.Equal(t, r2Store, cloudSyncStoreForBackend(model.CloudSyncStorageBackendR2, cnCOS))
	require.Equal(t, cnCOS, cloudSyncStoreForBackend(model.CloudSyncStorageBackendCOS, cnCOS))

	// Missing global COS fails closed to nil instead of falling back to domestic COS.
	SetGlobalCloudSyncCOSStoreForTest(nil)
	require.Nil(t, cloudSyncStoreForBackend(model.CloudSyncStorageBackendCOSGlobal, cnCOS))
}

func TestGlobalCOSValidatorAndImportSecurity(t *testing.T) {
	svAllowed := "beeftv-sync-global-1234567890.cos.na-siliconvalley.myqcloud.com"
	svSameApp := "beeftv-other-global-1234567890.cos.na-siliconvalley.myqcloud.com"
	svOtherApp := "beeftv-other-global-9999999999.cos.na-siliconvalley.myqcloud.com"
	gzSameApp := "beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com"

	require.True(t, validReferenceValidatorHost(svAllowed))
	require.True(t, validValidatorTransferTargetHost(svSameApp, svAllowed, true))
	require.False(t, validValidatorTransferTargetHost(svOtherApp, svAllowed, true))
	require.False(t, validValidatorTransferTargetHost(gzSameApp, svAllowed, true))
	require.False(t, validValidatorTransferTargetHost(svSameApp, gzSameApp, true))

	require.True(t, isAllowedCloudSyncImportSourceURL("https://"+svSameApp+"/sync/blobs/v1/u1/ab/cd", svAllowed))
	require.False(t, isAllowedCloudSyncImportSourceURL("https://"+gzSameApp+"/sync/blobs/v1/u1/ab/cd", svAllowed))
	require.False(t, isAllowedCloudSyncImportSourceURL("https://"+svAllowed+"/sync/blobs/v1/u1/ab/cd", gzSameApp))

	// IP checks for global COS dialer.
	require.True(t, isAllowedGlobalCOSIP(svAllowed, net.ParseIP("169.254.0.47")))
	require.True(t, isAllowedGlobalCOSIP(svAllowed, net.ParseIP("1.1.1.1")))
	require.False(t, isAllowedGlobalCOSIP(svAllowed, net.ParseIP("169.254.169.254")))
	require.False(t, isAllowedGlobalCOSIP(svAllowed, net.ParseIP("10.0.0.5")))
	require.False(t, isAllowedGlobalCOSIP(svAllowed, net.ParseIP("127.0.0.1")))
	require.False(t, isAllowedGlobalCOSIP(svAllowed, net.ParseIP("100.64.0.1")))
	require.False(t, isAllowedGlobalCOSIP(gzSameApp, net.ParseIP("1.1.1.1")))

	// Validator endpoint for cos_global fails closed when unset.
	t.Setenv("SYNC_GLOBAL_REFERENCE_VALIDATOR_URL", "")
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://gz-validator.internal:9443")
	require.Empty(t, resolveCloudSyncValidatorEndpointForBackend(model.CloudSyncStorageBackendCOSGlobal))
	require.Equal(t, "https://gz-validator.internal:9443", resolveCloudSyncValidatorEndpointForBackend(model.CloudSyncStorageBackendCOS))

	t.Setenv("SYNC_GLOBAL_REFERENCE_VALIDATOR_URL", "https://sv-validator.internal:9443")
	require.Equal(t, "https://sv-validator.internal:9443", resolveCloudSyncValidatorEndpointForBackend(model.CloudSyncStorageBackendCOSGlobal))

	// resolveTrustedRemoteImportURL enforces region separation.
	svStore := &COSCloudSyncStore{bucket: "beeftv-sync-global-1234567890", region: "na-siliconvalley", isGlobalCOS: true}
	_, okSV, err := resolveTrustedRemoteImportURL(context.Background(), svStore, model.CloudSyncStorageBackendCOSGlobal, "https://"+svAllowed+"/a/b")
	require.NoError(t, err)
	require.True(t, okSV)
	_, okGZ, err := resolveTrustedRemoteImportURL(context.Background(), svStore, model.CloudSyncStorageBackendCOSGlobal, "https://"+gzSameApp+"/a/b")
	require.NoError(t, err)
	require.False(t, okGZ)

	// .tencentcos.cn global endpoint parsing matches .myqcloud.com.
	svTencentCN := "beeftv-sync-global-1234567890.cos.na-siliconvalley.tencentcos.cn"
	svTencentCNSameApp := "beeftv-other-global-1234567890.cos.na-siliconvalley.tencentcos.cn"
	require.True(t, validReferenceValidatorHost(svTencentCN))
	require.True(t, isGlobalCOSValidatorHost(svTencentCN))
	require.True(t, validValidatorTransferTargetHost(svTencentCNSameApp, svTencentCN, true))
	require.True(t, isAllowedGlobalCOSIP(svTencentCN, net.ParseIP("169.254.0.47")))
	require.False(t, isAllowedGlobalCOSIP(svTencentCN, net.ParseIP("10.0.0.5")))

	origLookup := validatorTransferLookupIP
	t.Cleanup(func() { validatorTransferLookupIP = origLookup })
	validatorTransferLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("169.254.0.47")}}, nil
	}
	require.True(t, validValidatorTransferSourceDNSForAllowedHost(context.Background(), "https://"+svTencentCNSameApp+"/a/b", svTencentCN))
	require.False(t, validValidatorTransferSourceDNSForAllowedHost(context.Background(), "https://"+gzSameApp+"/a/b", svTencentCN))

	// Production default source transport selects global transport for global allowedHost.
	origSrc := referenceValidatorSourceTransport
	t.Cleanup(func() { referenceValidatorSourceTransport = origSrc })
	referenceValidatorSourceTransport = nil
	require.Same(t, globalValidatorSourceTransferTransport, resolveValidatorSourceTransferTransport(svAllowed))
	require.Same(t, validatorSourceTransferTransport, resolveValidatorSourceTransferTransport(gzSameApp))
}

func TestCloudSyncGlobalCOSCrossRegionDeliveryImport(t *testing.T) {
	require.True(t, isOwnMediaHost("api.beeftv.ai"))
	require.True(t, isOwnMediaHost("beeftv.ai"))

	_, _, objStore, _, _ := setupImportTestEnv(t, 10<<20, 5<<20)
	svStore := &COSCloudSyncStore{bucket: "beeftv-sync-global-1234567890", region: "na-siliconvalley", isGlobalCOS: true}
	svAllowed := "beeftv-sync-global-1234567890.cos.na-siliconvalley.myqcloud.com"
	gzSameAppSigned := "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/gen/img.png?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=deadbeef"
	gzSameAppUnsigned := "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/gen/img.png"
	gzOtherAppSigned := "https://beeftv-prod-9999999999.cos.ap-guangzhou.myqcloud.com/gen/img.png?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=deadbeef"
	gzArbitrarySigned := "https://other-bucket-1234567890.cos.ap-guangzhou.myqcloud.com/gen/img.png?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=deadbeef"

	// resolveTrustedRemoteImportURL with cos_global admits official delivery bucket presigned URLs.
	presignedOfficial := "https://" + objStore.bucket + ".cos." + objStore.Region() + ".myqcloud.com/gen/img.png?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=deadbeef"
	resolvedOfficial, okOfficial, err := resolveTrustedRemoteImportURL(context.Background(), svStore, model.CloudSyncStorageBackendCOSGlobal, presignedOfficial)
	require.NoError(t, err)
	require.True(t, okOfficial)
	require.Equal(t, presignedOfficial, resolvedOfficial)

	// Tier 1c: api.beeftv.ai /v1/images/proxy?t=<v2token> resolves to an internal COS GET URL.
	objID := bytes.Repeat([]byte{0xcd}, 16)
	proxyToken, err := EncodeProxyV2Token(getImageDelivery().keyring, ProxyV2Claims{
		Namespace:    deliveryNamespaceGPTImage,
		Kind:         ObjectKindTransientImage,
		ObjectID:     objID,
		COS:          true,
		DigestPrefix: []byte{1, 2, 3, 4, 5, 6, 7, 8},
		Expiry:       time.Now().Add(10 * time.Minute),
	})
	require.NoError(t, err)
	resolvedProxy, okProxy, err := resolveTrustedRemoteImportURL(context.Background(), svStore, model.CloudSyncStorageBackendCOSGlobal, "https://api.beeftv.ai/v1/images/proxy?t="+url.QueryEscape(proxyToken))
	require.NoError(t, err)
	require.True(t, okProxy)
	require.Contains(t, resolvedProxy, objStore.bucket+".cos."+objStore.Region()+".myqcloud.com")

	// Arbitrary non-delivery Guangzhou COS buckets remain rejected for cos_global.
	_, okArb, err := resolveTrustedRemoteImportURL(context.Background(), svStore, model.CloudSyncStorageBackendCOSGlobal, gzArbitrarySigned)
	require.NoError(t, err)
	require.False(t, okArb)

	// Validator source URL checks: global host accepts signed same-AppID GZ COS only.
	require.True(t, isAllowedCloudSyncImportSourceURL(gzSameAppSigned, svAllowed))
	require.False(t, isAllowedCloudSyncImportSourceURL(gzSameAppUnsigned, svAllowed))
	require.False(t, isAllowedCloudSyncImportSourceURL(gzOtherAppSigned, svAllowed))
	// Guangzhou validator must still reject overseas SV COS URLs.
	gzAllowed := "beeftv-sync-1234567890.cos.ap-guangzhou.myqcloud.com"
	require.False(t, isAllowedCloudSyncImportSourceURL("https://"+svAllowed+"/sync/blobs/v1/u1/ab/cd", gzAllowed))

	// Cross-region Guangzhou COS IP/DNS checks: strictly public unicast only (never 169.254.0.47).
	gzHost := "beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com"
	require.True(t, isAllowedGlobalCOSImportSourceIP(gzHost, net.ParseIP("159.75.57.118")))
	require.False(t, isAllowedGlobalCOSImportSourceIP(gzHost, net.ParseIP("169.254.0.47")))
	require.False(t, isAllowedGlobalCOSImportSourceIP(gzHost, net.ParseIP("10.0.0.5")))
	require.False(t, isAllowedGlobalCOSImportSourceIP(gzHost, net.ParseIP("169.254.169.254")))
	// Same-region SV COS still allows intranet 169.254.0.47.
	require.True(t, isAllowedGlobalCOSImportSourceIP(svAllowed, net.ParseIP("169.254.0.47")))

	origLookup := validatorTransferLookupIP
	t.Cleanup(func() { validatorTransferLookupIP = origLookup })
	validatorTransferLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("159.75.57.118")}}, nil
	}
	require.True(t, validCloudSyncDNSForAllowedHost(context.Background(), gzSameAppSigned, svAllowed))
	validatorTransferLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("169.254.0.47")}}, nil
	}
	require.False(t, validCloudSyncDNSForAllowedHost(context.Background(), gzSameAppSigned, svAllowed))
}
