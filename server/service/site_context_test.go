package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveSiteContextUsesTrustedRequestHost(t *testing.T) {
	global := ResolveSiteContext("GLOBAL.BEEFAPI.COM:443")
	require.Equal(t, SiteMarketGlobal, global.Market)
	require.Equal(t, "USD", global.DisplayCurrency)
	require.Equal(t, "global_usd_v1", global.PricebookID)

	domestic := ResolveSiteContext("beefapi.com")
	require.Equal(t, SiteMarketDomestic, domestic.Market)
	require.Empty(t, domestic.PricebookID)

	spoofed := ResolveSiteContext("beefapi.com/global.beefapi.com")
	require.Equal(t, SiteMarketDomestic, spoofed.Market)
}

func TestSiteLocaleForHostPinsLanguageToPublicEntryHosts(t *testing.T) {
	require.Equal(t, "en", SiteLocaleForHost("global.beefapi.com"))
	require.Equal(t, "en", SiteLocaleForHost("GLOBAL.BEEFAPI.COM:443"))
	require.Equal(t, "en", SiteLocaleForHost("global.localhost:3000"))

	require.Equal(t, "zh-CN", SiteLocaleForHost("beefapi.com"))
	require.Equal(t, "zh-CN", SiteLocaleForHost("www.beefapi.com"))
	require.Equal(t, "zh-CN", SiteLocaleForHost("api.beefapi.com:443"))

	// Hosts that are not a public BeefAPI entry keep the regular detection chain.
	require.Empty(t, SiteLocaleForHost(""))
	require.Empty(t, SiteLocaleForHost("localhost:3000"))
	require.Empty(t, SiteLocaleForHost("127.0.0.1"))
	require.Empty(t, SiteLocaleForHost("example.com"))
}

func TestSiteContextForMarketReturnsCanonicalSites(t *testing.T) {
	require.Equal(t, "https://global.beefapi.com/v1", SiteContextForMarket(SiteMarketGlobal).APIBase)
	require.Equal(t, "https://beefapi.com/v1", SiteContextForMarket(SiteMarketDomestic).APIBase)
	require.Equal(t, "https://beefapi.com/v1", SiteContextForMarket("").APIBase)
}

func TestRegistrationGroupForSiteKeepsGlobalAccountsIsolated(t *testing.T) {
	global := ResolveSiteContext("global.beefapi.com")
	require.Equal(t, GlobalUserGroup, RegistrationGroupForSite(global, "gpt-plus"))

	domestic := ResolveSiteContext("beefapi.com")
	require.Equal(t, "gpt-plus", RegistrationGroupForSite(domestic, " gpt-plus "))
	require.Empty(t, RegistrationGroupForSite(domestic, ""))
}
