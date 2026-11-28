package controller

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnalyticsSafePathDropsQueryAndFragment(t *testing.T) {
	for raw, want := range map[string]string{
		"/guides/verify-api-cost":                              "/guides/verify-api-cost",
		"/guides/verify-api-cost?utm_source=news&click_id=abc": "/guides/verify-api-cost",
		"/oauth/github?code=SECRET&state=x#frag":               "/oauth/github",
		"/guides?":                                             "/guides",
		"":                                                     "",
	} {
		require.Equal(t, want, analyticsSafePath(raw), raw)
	}
}

func TestAnalyticsSafeReferrerDropsQueryAndFragment(t *testing.T) {
	for raw, want := range map[string]string{
		"https://news.ycombinator.com/item?id=4242":              "https://news.ycombinator.com/item",
		"https://docs.global.beefapi.com/docs/clients?utm=x#top": "https://docs.global.beefapi.com/docs/clients",
		"https://example.com/":                                   "https://example.com/",
		"not a url":                                              "",
		"":                                                       "",
	} {
		require.Equal(t, want, analyticsSafeReferrer(raw), raw)
	}
}

// TestPublicAnalyticsInternalHostOwnsBeefAPIHostsOnly mirrors the case list in
// web/src/helpers/analytics-attribution.test.js. The server and the SPA each own
// a copy of this boundary rule, so a change on one side alone must fail the
// other suite. Bracketed IPv6 is intentionally absent here: Go's
// url.Hostname() strips the brackets, while the browser URL API keeps them, so
// that shape is a client-side input only.
func TestPublicAnalyticsInternalHostOwnsBeefAPIHostsOnly(t *testing.T) {
	for _, host := range []string{
		"beefapi.com",
		"www.beefapi.com",
		"global.beefapi.com",
		"docs.global.beefapi.com",
		"enterprise.beefapi.com",
		"docs.enterprise.beefapi.com",
		"GLOBAL.BEEFAPI.COM",
		"global.beefapi.com.",
		"global.localhost",
		"localhost",
		"127.0.0.1",
	} {
		require.True(t, publicAnalyticsInternalHost(host), host)
	}
	for _, host := range []string{
		"",
		"news.ycombinator.com",
		"beefapi.com.evil.example",
		"evilbeefapi.com",
		"notbeefapi.com",
		"openrouter.ai",
		"localhost.evil.example",
	} {
		require.False(t, publicAnalyticsInternalHost(host), host)
	}
}

// TestGenericMachineClientMirrorsAgentReadableClient keeps the controller's
// machine-client gate aligned with router.isAgentReadableClient, which the
// controller package cannot import.
func TestGenericMachineClientMirrorsAgentReadableClient(t *testing.T) {
	for _, userAgent := range []string{
		"",
		"   ",
		"curl/8.4.0",
		"Wget/1.21.4",
		"python-requests/2.31.0",
		"Go-http-client/1.1",
		"SomeCompanyBot/2.1 (+http://example.invalid/bot)",
		"Generic Crawler",
		"Mozilla/5.0 (compatible; GPTBot/1.0)",
	} {
		require.True(t, isGenericMachineClient(userAgent), userAgent)
	}
	for _, userAgent := range []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1",
	} {
		require.False(t, isGenericMachineClient(userAgent), userAgent)
	}
}
