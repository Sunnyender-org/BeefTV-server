package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestResolveVerifiedSpaceBlobsRegionIsolation(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	user := model.User{Username: "media_region_user", Status: 1, Role: 1}
	require.NoError(t, db.Create(&user).Error)

	space := cloudSyncSpaceContext{OwnerUserID: user.Id, SpaceType: CloudSyncSpaceTypePersonal}
	now := time.Now().Unix()

	makeBlob := func(label, backend string) string {
		sum := sha256.Sum256([]byte(label))
		sha := hex.EncodeToString(sum[:])
		key, err := space.buildObjectKey(sha)
		require.NoError(t, err)
		require.NoError(t, db.Create(&model.CloudSyncBlob{
			TeamID:         0,
			UserID:         user.Id,
			UploaderUserID: user.Id,
			SHA256:         sha,
			ObjectKey:      key,
			SizeBytes:      1024,
			MimeType:       "video/mp4",
			Status:         model.CloudSyncBlobStatusReady,
			StorageBackend: backend,
			CreatedAt:      now,
			ConfirmedAt:    now,
		}).Error)
		return sha
	}

	shaCN := makeBlob("cn-clip", model.CloudSyncStorageBackendCOS)
	shaGlobal := makeBlob("global-clip", model.CloudSyncStorageBackendCOSGlobal)
	shaR2 := makeBlob("r2-clip", model.CloudSyncStorageBackendR2)

	// Single global COS blob resolves to cos_global.
	blobs, backend, err := resolveVerifiedSpaceBlobs(context.Background(), space, []string{shaGlobal})
	require.NoError(t, err)
	require.Equal(t, model.CloudSyncStorageBackendCOSGlobal, backend)
	require.Len(t, blobs, 1)

	// R2 blob rejected with 501.
	_, _, err = resolveVerifiedSpaceBlobs(context.Background(), space, []string{shaR2})
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusNotImplemented, syncErr.HTTPStatus)

	// Mixed cos + cos_global rejected with 400.
	_, _, err = resolveVerifiedSpaceBlobs(context.Background(), space, []string{shaCN, shaGlobal})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
	require.Contains(t, syncErr.Message, "same storage region")
}

func TestGlobalMediaBillingSettleAndRefundUseUSDWallet(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.BeefTVMediaJob{}, &model.BeefTVMediaMonthlyUsage{}))
	user := model.User{Username: "global_media_user", Status: 1, Role: 1}
	require.NoError(t, db.Create(&user).Error)

	unit := int64(common.QuotaPerUnit)
	if unit <= 0 {
		unit = 500_000
	}
	// Seed both Global USD wallet ($10) and Enterprise CNY wallet (¥10).
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketGlobal, int(10*unit)))
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, int(10*unit)))

	space := cloudSyncSpaceContext{
		OwnerUserID:               user.Id,
		CallerUserID:              user.Id,
		SpaceType:                 CloudSyncSpaceTypePersonal,
		ScopeType:                 model.BeefTVMediaScopePersonal,
		ScopeID:                   user.Id,
		MonthlyCloudExportMinutes: 0,
	}

	// 1. Prehold 2 minutes of standard compose at $0.05/min -> $0.10 preheld from Global wallet only.
	reqID1 := "global-under-est"
	job1, replayed, err := preholdBeefTVMediaJob(context.Background(), mediaPreholdParams{
		UserID:       user.Id,
		Space:        space,
		AllowanceMin: 0,
		RequestID:    &reqID1,
		Operation:    model.BeefTVMediaOpCompose,
		Quality:      model.BeefTVMediaQualityStandard,
		EstSeconds:   120,
		RateCNY:      BeefTVMediaComposeStandardCNYPerMin,
		Meta: beefTVMediaJobMeta{
			RequestFingerprint: "fp1",
			RateCNYPerMin:      BeefTVMediaComposeStandardCNYPerMin,
			RateUSDPerMin:      BeefTVMediaComposeStandardUSDPerMin,
			WalletMarket:       model.WalletMarketGlobal,
			StorageBackend:     model.CloudSyncStorageBackendCOSGlobal,
		},
	})
	require.NoError(t, err)
	require.False(t, replayed)
	require.Equal(t, currencyAmountToQuota(0.10), job1.PreholdQuota)

	globalAfterPrehold, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	cnAfterPrehold, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, int(10*unit-currencyAmountToQuota(0.10)), globalAfterPrehold)
	require.Equal(t, int(10*unit), cnAfterPrehold)

	// Settle at 1 minute ($0.05) -> $0.05 refunded to Global wallet; Enterprise CNY wallet untouched.
	settled1, err := settleSucceededBeefTVMediaJob(context.Background(), space, 0, job1.ID, 60, nil, nil)
	require.NoError(t, err)
	require.Equal(t, currencyAmountToQuota(0.05), settled1.SettledQuota)
	globalAfterSettle1, _ := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	cnAfterSettle1, _ := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.Equal(t, int(10*unit-currencyAmountToQuota(0.05)), globalAfterSettle1)
	require.Equal(t, int(10*unit), cnAfterSettle1)

	// 2. Prehold 1 minute of edit at $0.03/min -> settle at 3 minutes ($0.09) -> extra $0.06 debited from Global wallet.
	reqID2 := "global-over-est"
	job2, _, err := preholdBeefTVMediaJob(context.Background(), mediaPreholdParams{
		UserID:       user.Id,
		Space:        space,
		AllowanceMin: 0,
		RequestID:    &reqID2,
		Operation:    model.BeefTVMediaOpCrop,
		Quality:      model.BeefTVMediaQualityStandard,
		EstSeconds:   60,
		RateCNY:      BeefTVMediaEditCNYPerMin,
		Meta: beefTVMediaJobMeta{
			RequestFingerprint: "fp2",
			RateCNYPerMin:      BeefTVMediaEditCNYPerMin,
			RateUSDPerMin:      BeefTVMediaEditUSDPerMin,
			WalletMarket:       model.WalletMarketGlobal,
			StorageBackend:     model.CloudSyncStorageBackendCOSGlobal,
		},
	})
	require.NoError(t, err)
	_, err = settleSucceededBeefTVMediaJob(context.Background(), space, 0, job2.ID, 180, nil, nil)
	require.NoError(t, err)
	globalAfterSettle2, _ := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	cnAfterSettle2, _ := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.Equal(t, int(10*unit-currencyAmountToQuota(0.14)), globalAfterSettle2)
	require.Equal(t, int(10*unit), cnAfterSettle2)

	// 3. Fail-and-refund returns full prehold strictly to Global wallet.
	reqID3 := "global-fail-refund"
	job3, _, err := preholdBeefTVMediaJob(context.Background(), mediaPreholdParams{
		UserID:       user.Id,
		Space:        space,
		AllowanceMin: 0,
		RequestID:    &reqID3,
		Operation:    model.BeefTVMediaOpTranscribe,
		Quality:      model.BeefTVMediaQualityStandard,
		EstSeconds:   60,
		RateCNY:      BeefTVMediaTranscribeCNYPerMin,
		Meta: beefTVMediaJobMeta{
			RequestFingerprint: "fp3",
			RateCNYPerMin:      BeefTVMediaTranscribeCNYPerMin,
			RateUSDPerMin:      BeefTVMediaTranscribeUSDPerMin,
			WalletMarket:       model.WalletMarketGlobal,
			StorageBackend:     model.CloudSyncStorageBackendCOSGlobal,
		},
	})
	require.NoError(t, err)
	_, err = failAndRefundBeefTVMediaJob(context.Background(), space, job3.ID, "mps_failed", "boom")
	require.NoError(t, err)
	globalAfterRefund, _ := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	cnAfterRefund, _ := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.Equal(t, globalAfterSettle2, globalAfterRefund)
	require.Equal(t, int(10*unit), cnAfterRefund)

	// 4. Quota response returns USD pricing on global market and CNY pricing on enterprise market.
	globalCOS := &COSCloudSyncStore{bucket: "beeftv-sync-global-1234567890", region: "na-siliconvalley", isGlobalCOS: true}
	t.Cleanup(SetCloudSyncStoreForTest(nil, &CloudSyncConfig{AccessMode: CloudSyncAccessModeOpen}))
	t.Cleanup(SetGlobalCloudSyncCOSStoreForTest(globalCOS))

	qGlobal, err := GetBeefTVMediaQuotaForSpace(WithCloudSyncMarket(context.Background(), SiteMarketGlobal), user.Id, "")
	require.NoError(t, err)
	require.Equal(t, "USD", qGlobal.Pricing.Currency)
	require.Equal(t, BeefTVMediaComposeStandardUSDPerMin, qGlobal.Pricing.ComposeStandardUSDPerMin)
	require.Equal(t, BeefTVMediaEditUSDPerMin, qGlobal.Pricing.EditUSDPerMin)

	qCN, err := GetBeefTVMediaQuotaForSpace(WithCloudSyncMarket(context.Background(), SiteMarketEnterprise), user.Id, "")
	require.NoError(t, err)
	require.Equal(t, "CNY", qCN.Pricing.Currency)
	require.Equal(t, 0.0, qCN.Pricing.ComposeStandardUSDPerMin)
	require.Equal(t, BeefTVMediaComposeStandardCNYPerMin, qCN.Pricing.ComposeStandardCNYPerMin)

	// Team spaces remain CNY-denominated even when accessed via the global API host.
	globalCtx := WithCloudSyncMarket(context.Background(), SiteMarketGlobal)
	require.Equal(t, model.WalletMarketGlobal, mediaWalletMarketForSpace(globalCtx, cloudSyncSpaceContext{TeamID: 0}))
	require.Equal(t, model.WalletMarketEnterprise, mediaWalletMarketForSpace(globalCtx, cloudSyncSpaceContext{TeamID: 42}))
}

func TestGlobalSCFConfigFallbackAndValidation(t *testing.T) {
	dir := t.TempDir()
	idFile := writeRestrictedTestSecret(t, dir, "sid", "AKIDscfglobal0123456789abcdef012345")
	keyFile := writeRestrictedTestSecret(t, dir, "skey", "scfGlobalSecretKey0123456789abcdef01")
	hmacFile := writeRestrictedTestSecret(t, dir, "hmac", strings.Repeat("a", 32))

	for _, k := range []string{
		"BEEFTV_GLOBAL_SCF_REGION",
		"BEEFTV_GLOBAL_SCF_SECRET_ID",
		"BEEFTV_GLOBAL_SCF_SECRET_KEY",
		"BEEFTV_GLOBAL_SCF_HMAC_SECRET",
		"BEEFTV_GLOBAL_SCF_SECRET_ID_FILE",
		"BEEFTV_GLOBAL_SCF_SECRET_KEY_FILE",
		"BEEFTV_GLOBAL_SCF_HMAC_SECRET_FILE",
	} {
		t.Setenv(k, "")
	}

	// Empty BEEFTV_GLOBAL_SCF_REGION disables global SCF cleanly (falls back to regional MPS).
	_, enabled, err := resolveBeefTVMediaSCFConfigForBackend(model.CloudSyncStorageBackendCOSGlobal)
	require.NoError(t, err)
	require.False(t, enabled)

	// Plaintext secret rejected.
	t.Setenv("BEEFTV_GLOBAL_SCF_SECRET_ID", "plaintext-disallowed-value-123456")
	_, _, err = resolveBeefTVMediaSCFConfigForBackend(model.CloudSyncStorageBackendCOSGlobal)
	require.Error(t, err)
	t.Setenv("BEEFTV_GLOBAL_SCF_SECRET_ID", "")

	// Mainland region rejected for global SCF.
	t.Setenv("BEEFTV_GLOBAL_SCF_REGION", "ap-guangzhou")
	_, _, err = resolveBeefTVMediaSCFConfigForBackend(model.CloudSyncStorageBackendCOSGlobal)
	require.Error(t, err)

	// Valid na-siliconvalley global SCF succeeds.
	t.Setenv("BEEFTV_GLOBAL_SCF_REGION", "na-siliconvalley")
	t.Setenv("BEEFTV_GLOBAL_SCF_SECRET_ID_FILE", idFile)
	t.Setenv("BEEFTV_GLOBAL_SCF_SECRET_KEY_FILE", keyFile)
	t.Setenv("BEEFTV_GLOBAL_SCF_HMAC_SECRET_FILE", hmacFile)
	cfg, enabled, err := resolveBeefTVMediaSCFConfigForBackend(model.CloudSyncStorageBackendCOSGlobal)
	require.NoError(t, err)
	require.True(t, enabled)
	require.Equal(t, "na-siliconvalley", cfg.Region)
}

func TestGlobalMPSConfigOverridesAndFallback(t *testing.T) {
	dir := t.TempDir()
	idFile := writeRestrictedTestSecret(t, dir, "mps_sid", "AKIDmpsglobal0123456789abcdef012345")
	keyFile := writeRestrictedTestSecret(t, dir, "mps_skey", "mpsGlobalSecretKey0123456789abcdef01")

	globalCOS := &COSCloudSyncStore{bucket: "beeftv-sync-global-1234567890", region: "na-siliconvalley", isGlobalCOS: true}
	t.Cleanup(SetGlobalCloudSyncCOSStoreForTest(globalCOS))

	clearEnv := func() {
		for _, k := range []string{
			"SYNC_COS_BUCKET",
			"SYNC_COS_REGION",
			"BEEFTV_GLOBAL_MPS_ENDPOINT",
			"BEEFTV_GLOBAL_MPS_SECRET_ID",
			"BEEFTV_GLOBAL_MPS_SECRET_KEY",
			"BEEFTV_GLOBAL_MPS_SECRET_ID_FILE",
			"BEEFTV_GLOBAL_MPS_SECRET_KEY_FILE",
			"BEEFTV_GLOBAL_MPS_PROXY",
		} {
			t.Setenv(k, "")
		}
	}

	// Plaintext secrets rejected.
	clearEnv()
	t.Setenv("BEEFTV_GLOBAL_MPS_SECRET_ID", "plaintext-disallowed-value-123456")
	_, err := buildMPSRuntimeConfigFromChannelForBackend(nil, model.CloudSyncStorageBackendCOSGlobal, "", "")
	require.Error(t, err)

	// Half-configured secret files fail closed.
	clearEnv()
	t.Setenv("BEEFTV_GLOBAL_MPS_SECRET_ID_FILE", idFile)
	_, err = buildMPSRuntimeConfigFromChannelForBackend(nil, model.CloudSyncStorageBackendCOSGlobal, "", "")
	require.Error(t, err)

	// Dedicated global MPS credentials work even when chosen channel and domestic SYNC_COS_* are absent.
	clearEnv()
	t.Setenv("BEEFTV_GLOBAL_MPS_SECRET_ID_FILE", idFile)
	t.Setenv("BEEFTV_GLOBAL_MPS_SECRET_KEY_FILE", keyFile)
	t.Setenv("BEEFTV_GLOBAL_MPS_PROXY", "http://127.0.0.1:8888")
	t.Setenv("BEEFTV_GLOBAL_MPS_ENDPOINT", "https://mps.na-siliconvalley.tencentcloudapi.com")
	cfg, err := buildMPSRuntimeConfigFromChannelForBackend(nil, model.CloudSyncStorageBackendCOSGlobal, "", "")
	require.NoError(t, err)
	require.Equal(t, 0, cfg.ChannelID)
	require.Equal(t, "na-siliconvalley", cfg.Region)
	require.Equal(t, "beeftv-sync-global-1234567890", cfg.Bucket)
	require.Equal(t, "http://127.0.0.1:8888", cfg.Proxy)
	require.Equal(t, "https://mps.na-siliconvalley.tencentcloudapi.com", cfg.Endpoint)
	require.Contains(t, cfg.ChannelKey, "mps|na-siliconvalley|beeftv-sync-global-1234567890|AKIDmpsglobal")

	// Dedicated global creds do not silently inherit the domestic channel proxy, id, or base URL.
	cnProxy := "http://cn-proxy.internal:3128"
	cnBaseURL := "https://mps.ap-guangzhou.tencentcloudapi.com"
	settingJSON := `{"proxy":"` + cnProxy + `"}`
	chosen := &model.Channel{
		Id:      7,
		Key:     "mps|ap-guangzhou|beeftv-prod-1234567890|AKIDcn123456|cnSecret123456",
		BaseURL: &cnBaseURL,
		Setting: &settingJSON,
	}
	t.Setenv("BEEFTV_GLOBAL_MPS_PROXY", "")
	t.Setenv("BEEFTV_GLOBAL_MPS_ENDPOINT", "")
	cfgGlobalOnly, err := buildMPSRuntimeConfigFromChannelForBackend(chosen, model.CloudSyncStorageBackendCOSGlobal, "", "")
	require.NoError(t, err)
	require.Equal(t, 0, cfgGlobalOnly.ChannelID)
	require.Empty(t, cfgGlobalOnly.Proxy)
	require.NotEqual(t, cnBaseURL, cfgGlobalOnly.Endpoint)

	// Same-account fallback reuses domestic channel key and proxy when global secret files are unset.
	clearEnv()
	cfgFallback, err := buildMPSRuntimeConfigFromChannelForBackend(chosen, model.CloudSyncStorageBackendCOSGlobal, "", "")
	require.NoError(t, err)
	require.Equal(t, 7, cfgFallback.ChannelID)
	require.Equal(t, cnProxy, cfgFallback.Proxy)
	require.Equal(t, chosen.Key, cfgFallback.ChannelKey)
	require.Equal(t, "na-siliconvalley", cfgFallback.Region)
	require.Equal(t, "beeftv-sync-global-1234567890", cfgFallback.Bucket)
}
