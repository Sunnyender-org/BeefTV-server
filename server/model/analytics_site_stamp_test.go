package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// Every server-side analytics writer must stamp the same market / entry_host
// columns as the public ingestion path. Without that a person's registration,
// first call and payment would be invisible to a market-scoped journey even
// though their page views are not.

func TestRecordAnalyticsRegistrationStampsSite(t *testing.T) {
	truncateTables(t)

	RecordAnalyticsRegistration(501, AnalyticsRequestContext{
		VisitorID: "v-register-site",
		SessionID: "s-register-site",
		Source:    "twitter",
		Market:    "global",
		Locale:    "en",
		EntryHost: "global.beefapi.com",
	})

	var event AnalyticsEvent
	require.NoError(t, DB.Where("event_type = ?", AnalyticsEventRegister).First(&event).Error)
	require.Equal(t, 501, event.UserID)
	require.Equal(t, "global", event.Market)
	require.Equal(t, "global.beefapi.com", event.EntryHost)
}

func TestRecordAnalyticsTopUpSuccessStampsOrderMarket(t *testing.T) {
	truncateTables(t)

	require.NoError(t, DB.Create(&TopUp{
		UserId:        502,
		Money:         25,
		TradeNo:       "site-stamp-topup",
		PaymentMethod: "stripe",
		ProductType:   "global_credit",
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  1_780_600_000,
	}).Error)

	var topUp TopUp
	require.NoError(t, DB.Where("trade_no = ?", "site-stamp-topup").First(&topUp).Error)
	RecordAnalyticsTopUpSuccess(&topUp, 1000)

	var event AnalyticsEvent
	require.NoError(t, DB.Where("event_type = ?", AnalyticsEventTopUp).First(&event).Error)
	require.Equal(t, "global", event.Market, "a global credit order must not be filed under the signup market")
}

func TestRecordAnalyticsSubscriptionSuccessStampsSite(t *testing.T) {
	truncateTables(t)

	require.NoError(t, DB.Create(&AnalyticsUserAttribution{
		UserID:          503,
		VisitorID:       "v-subscription-site",
		SignupMarket:    "global",
		SignupEntryHost: "global.beefapi.com",
	}).Error)
	RecordAnalyticsSubscriptionSuccess(503, "site-stamp-sub", "infini", 20, 2000)

	var event AnalyticsEvent
	require.NoError(t, DB.Where("event_type = ?", AnalyticsEventSubscription).First(&event).Error)
	require.Equal(t, "global", event.Market)
	require.Equal(t, "global.beefapi.com", event.EntryHost)
	require.InDelta(t, 20, event.AmountUSD, 0.0001)
	require.Zero(t, event.AmountCNY)
}

func TestRecordAnalyticsFirstSuccessfulRequestStampsSite(t *testing.T) {
	truncateTables(t)

	require.NoError(t, DB.Create(&AnalyticsUserAttribution{UserID: 504, VisitorID: "v-first-call-site"}).Error)
	RecordAnalyticsFirstSuccessfulRequestWithSite(504, "gpt-test", "req-1", "/v1/chat/completions", "global", "global.beefapi.com")

	var event AnalyticsEvent
	require.NoError(t, DB.Where("event_type = ?", AnalyticsEventFirstSuccessfulRequest).First(&event).Error)
	require.Equal(t, "global", event.Market)
	require.Equal(t, "global.beefapi.com", event.EntryHost)
}

func TestRecordAnalyticsGlobalTopUpSuccessStampsPaymentSite(t *testing.T) {
	truncateTables(t)

	require.NoError(t, DB.Create(&TopUp{
		UserId:        505,
		Money:         30,
		TradeNo:       "site-stamp-global-topup",
		PaymentMethod: "paypal",
		ProductType:   "global_credit",
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  1_780_600_100,
	}).Error)
	var topUp TopUp
	require.NoError(t, DB.Where("trade_no = ?", "site-stamp-global-topup").First(&topUp).Error)

	require.NoError(t, DB.Create(&PaymentTransaction{
		UserID:             505,
		TopUpID:            topUp.Id,
		Provider:           "paypal",
		Market:             "global",
		SiteVariant:        "global",
		PricebookID:        "global_usd_v1",
		ProductID:          "prod_1",
		PaymentCurrency:    "USD",
		PaymentAmountMinor: 3000,
		Status:             "succeeded",
		EntryHost:          "global.beefapi.com",
		CreatedAt:          1_780_600_100,
		PaidAt:             1_780_600_100,
	}).Error)

	var payment PaymentTransaction
	require.NoError(t, DB.Where("top_up_id = ?", topUp.Id).First(&payment).Error)
	require.NoError(t, RecordAnalyticsGlobalTopUpSuccess(&payment, &topUp))

	var event AnalyticsEvent
	require.NoError(t, DB.Where("event_type = ?", AnalyticsEventTopUp).First(&event).Error)
	require.Equal(t, "global", event.Market)
	require.Equal(t, "global.beefapi.com", event.EntryHost)
}
