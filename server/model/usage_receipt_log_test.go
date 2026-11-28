package model

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func usageReceiptLogTestContext(requestID string) *gin.Context {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	ctx.Set(common.RequestIdKey, requestID)
	return ctx
}

func usageReceiptLogTestGlobalContext(requestID, pricingVersion string) *gin.Context {
	ctx := usageReceiptLogTestContext(requestID)
	ctx.Set("market", WalletMarketGlobal)
	ctx.Set("site_variant", "global")
	ctx.Set("entry_host", "global.beefapi.com")
	ctx.Set("token_site_scope", WalletMarketGlobal)
	ctx.Set("pricebook_id", "global_usd_v1")
	ctx.Set("pricing_version", pricingVersion)
	ctx.Set("billing_currency", "USD")
	return ctx
}

func usageReceiptLogTestParams(state string, quota int) RecordConsumeLogParams {
	return RecordConsumeLogParams{
		ModelName: "claude-sonnet-4-6", Quota: quota,
		PromptTokens: quota, Other: map[string]interface{}{
			"usage_receipt_state": state,
			"usage_estimated":     state == UsageBillingReceiptStateProvisional,
		},
	}
}

func TestUpsertUsageReceiptConsumeLogNeverDowngradesFinal(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &Log{}, &User{}, &AnalyticsUserAttribution{})
	gin.SetMode(gin.TestMode)
	key := "usage-receipt:monotonic"
	require.NoError(t, UpsertUsageReceiptConsumeLog(usageReceiptLogTestContext("final"), 42, key,
		usageReceiptLogTestParams(UsageBillingReceiptStateFinal, 23)))
	require.NoError(t, UpsertUsageReceiptConsumeLog(usageReceiptLogTestContext("provisional"), 42, key,
		usageReceiptLogTestParams(UsageBillingReceiptStateProvisional, 5)))

	var log Log
	require.NoError(t, LOG_DB.Where("billing_key = ?", key).First(&log).Error)
	require.Equal(t, 23, log.Quota)
	require.Equal(t, "final", log.RequestId)
}

func TestUpsertUsageReceiptConsumeLogConcurrentFinalWins(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &Log{}, &User{}, &AnalyticsUserAttribution{})
	gin.SetMode(gin.TestMode)
	for index := 0; index < 32; index++ {
		key := fmt.Sprintf("usage-receipt:race-%d", index)
		start := make(chan struct{})
		errorsByWriter := make(chan error, 2)
		var wait sync.WaitGroup
		for _, state := range []string{UsageBillingReceiptStateProvisional, UsageBillingReceiptStateFinal} {
			state := state
			wait.Add(1)
			go func() {
				defer wait.Done()
				<-start
				quota := 5
				if state == UsageBillingReceiptStateFinal {
					quota = 23
				}
				errorsByWriter <- UpsertUsageReceiptConsumeLog(
					usageReceiptLogTestContext(state), 42, key, usageReceiptLogTestParams(state, quota))
			}()
		}
		close(start)
		wait.Wait()
		close(errorsByWriter)
		for err := range errorsByWriter {
			require.NoError(t, err)
		}
		var log Log
		require.NoError(t, LOG_DB.Where("billing_key = ?", key).First(&log).Error)
		require.Equal(t, 23, log.Quota)
	}
}

func TestUpsertUsageReceiptConsumeLogPersistsGlobalSiteFacts(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &Log{}, &User{}, &AnalyticsUserAttribution{})
	gin.SetMode(gin.TestMode)
	key := "usage-receipt:global-site-facts"
	pricingVersion := "sha256:df60ddfb19b4862c962d2a2d62a5e7559de665af0b206afa8e0b4392a24f4f4b"
	require.NoError(t, UpsertUsageReceiptConsumeLog(
		usageReceiptLogTestGlobalContext("provisional", "price-v1"),
		42,
		key,
		usageReceiptLogTestParams(UsageBillingReceiptStateProvisional, 5),
	))
	require.NoError(t, UpsertUsageReceiptConsumeLog(
		usageReceiptLogTestGlobalContext("final", pricingVersion),
		42,
		key,
		usageReceiptLogTestParams(UsageBillingReceiptStateFinal, 23),
	))

	var log Log
	require.NoError(t, LOG_DB.Where("billing_key = ?", key).First(&log).Error)
	require.Equal(t, WalletMarketGlobal, log.Market)
	require.Equal(t, "global", log.SiteVariant)
	require.Equal(t, "global.beefapi.com", log.EntryHost)
	require.Equal(t, WalletMarketGlobal, log.TokenSiteScope)
	require.Equal(t, "global_usd_v1", log.PricebookID)
	require.Equal(t, pricingVersion, log.PricingVersion)
	require.Equal(t, "USD", log.BillingCurrency)
}
