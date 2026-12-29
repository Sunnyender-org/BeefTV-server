package service

import (
	"net"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

const (
	SiteMarketDomestic   = "domestic"
	SiteMarketGlobal     = "global"
	SiteMarketEnterprise = "enterprise"
	EnterpriseUserGroup  = "enterprise"
	GlobalUserGroup      = "global"
)

type SiteContext struct {
	Brand               string `json:"brand"`
	Market              string `json:"market"`
	SiteVariant         string `json:"site_variant"`
	Locale              string `json:"locale"`
	DisplayCurrency     string `json:"display_currency"`
	PublicOrigin        string `json:"public_origin"`
	AppOrigin           string `json:"app_origin"`
	APIBase             string `json:"api_base"`
	PricebookID         string `json:"pricebook_id"`
	EntryHost           string `json:"entry_host"`
	Edition             string `json:"edition,omitempty"`
	BillingUnit         string `json:"billing_unit,omitempty"`
	CreditsPerCNY       int    `json:"credits_per_cny,omitempty"`
	AllowCustomChannels *bool  `json:"allow_custom_channels,omitempty"`
}

func applyBizSiteFields(ctx SiteContext) SiteContext {
	if common.IsBizEdition() {
		ctx.Edition = common.BizEditionName
		allow := common.BizAllowCustomChannels()
		ctx.AllowCustomChannels = &allow
	}
	if common.IsBizCreditsEnabled() {
		ctx.BillingUnit = common.BizBillingUnitCredits
		ctx.CreditsPerCNY = common.BizCreditsPerCNY()
	}
	return ctx
}

func parseHostAllowlistEnv(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if h := canonicalHost(part); h != "" {
			out = append(out, h)
		}
	}
	return out
}

func hostInList(host string, list []string) bool {
	for _, candidate := range list {
		if host == candidate {
			return true
		}
	}
	return false
}

// IsDedicatedBeefTVServer reports whether the server is explicitly pinned to
// standalone BeefTV hosts (rejecting beefapi.com / global / enterprise hosts).
func IsDedicatedBeefTVServer() bool {
	return common.IsDedicatedBeefTVServer()
}

// IsAllowedDedicatedHTTPHost gates cleartext HTTP origins on a standalone
// BeefTV server. Loopback is allowed for local testing; any non-loopback staging
// host must be opted in explicitly via BEEFTV_ALLOW_INSECURE_HTTP_HOSTS rather
// than hardcoded in source.
func IsAllowedDedicatedHTTPHost(host string) bool {
	if !IsDedicatedBeefTVServer() {
		return false
	}
	normalized := canonicalHost(host)
	if normalized == "127.0.0.1" || normalized == "localhost" || normalized == "::1" {
		return true
	}
	return hostInList(normalized, parseHostAllowlistEnv("BEEFTV_ALLOW_INSECURE_HTTP_HOSTS"))
}

func isBeefTVGlobalHost(host string) bool {
	if host == "global.beefapi.com" || host == "global.localhost" {
		return false
	}
	switch host {
	case "beeftv.ai", "www.beeftv.ai", "api.beeftv.ai", "app.beeftv.ai":
		return true
	}
	return hostInList(host, parseHostAllowlistEnv("BEEFTV_GLOBAL_ALLOWED_HOSTS"))
}

// IsBeefTVGlobalHost reports whether rawHost is a recognized BeefTV Global host.
func IsBeefTVGlobalHost(rawHost string) bool {
	return isBeefTVGlobalHost(canonicalHost(rawHost))
}

func isBeefTVHost(host string) bool {
	switch host {
	case constant.BeefTVHost, "www.beeftv.app", "beeftv.cn", "www.beeftv.cn", "biz.beeftv.cn", "beeftv.xyz", "www.beeftv.xyz":
		return true
	}
	return hostInList(host, parseHostAllowlistEnv("BEEFTV_ALLOWED_HOSTS"))
}

// IsBeefTVHost reports whether rawHost is a recognized public BeefTV host.
func IsBeefTVHost(rawHost string) bool {
	return isBeefTVHost(canonicalHost(rawHost))
}

// IsRequestHostAllowed enforces a fail-closed Host allowlist regardless of
// whether BEEFTV_DEDICATED_SERVER is set, preventing arbitrary Host headers
// from silently falling back to SiteMarketDomestic and bypassing
// EnterpriseLocalBoundary. In dedicated mode, only BeefTV and loopback hosts
// are admitted.
func IsRequestHostAllowed(rawHost string) bool {
	host := canonicalHost(rawHost)
	if host == "" {
		return false
	}
	if isBeefTVHost(host) || isBeefTVGlobalHost(host) || host == "127.0.0.1" || host == "localhost" || host == "::1" ||
		hostInList(host, parseHostAllowlistEnv("BEEFTV_ALLOW_INSECURE_HTTP_HOSTS")) {
		return true
	}
	if host == "beeftv.localhost" && os.Getenv("ENTERPRISE_LOCAL_PREVIEW") == "true" {
		return true
	}
	if IsDedicatedBeefTVServer() {
		return false
	}
	switch host {
	case constant.EnterpriseHost, "global.beefapi.com", "global.localhost", "beefapi.com", "www.beefapi.com", "api.beefapi.com", "beefapi.cn":
		return true
	case "enterprise.localhost", "beeftv.localhost":
		return os.Getenv("ENTERPRISE_LOCAL_PREVIEW") == "true"
	}
	return false
}

// IsDedicatedServerHostAllowed is kept as a compatibility alias for
// IsRequestHostAllowed.
func IsDedicatedServerHostAllowed(rawHost string) bool {
	return IsRequestHostAllowed(rawHost)
}

func ResolveSiteContext(rawHost string) SiteContext {
	host := canonicalHost(rawHost)
	if IsAllowedDedicatedHTTPHost(host) {
		target := strings.TrimSpace(rawHost)
		if target == "" {
			target = host
		}
		origin := "http://" + target
		return applyBizSiteFields(SiteContext{Brand: "beeftv", Market: SiteMarketEnterprise, SiteVariant: "beeftv", Locale: "zh-CN", DisplayCurrency: "CNY", PublicOrigin: origin + "/", AppOrigin: origin + "/", APIBase: origin + "/v1", PricebookID: "enterprise_cny_v1", EntryHost: host})
	}
	if isBeefTVGlobalHost(host) {
		return SiteContext{
			Brand:           "beeftv",
			Market:          SiteMarketGlobal,
			SiteVariant:     "global",
			Locale:          "en",
			DisplayCurrency: "USD",
			PublicOrigin:    "https://beeftv.ai/",
			AppOrigin:       "https://app.beeftv.ai/",
			APIBase:         "https://api.beeftv.ai/v1",
			PricebookID:     "global_usd_v1",
			EntryHost:       host,
		}
	}
	if isBeefTVHost(host) {
		origin := "https://" + strings.TrimPrefix(host, "www.")
		return applyBizSiteFields(SiteContext{Brand: "beeftv", Market: SiteMarketEnterprise, SiteVariant: "beeftv", Locale: "zh-CN", DisplayCurrency: "CNY", PublicOrigin: origin + "/", AppOrigin: origin + "/", APIBase: origin + "/v1", PricebookID: "enterprise_cny_v1", EntryHost: host})
	}
	if host == "beeftv.localhost" && os.Getenv("ENTERPRISE_LOCAL_PREVIEW") == "true" {
		return applyBizSiteFields(SiteContext{Brand: "beeftv", Market: SiteMarketEnterprise, SiteVariant: "beeftv", Locale: "zh-CN", DisplayCurrency: "CNY", PublicOrigin: "http://" + rawHost + "/", AppOrigin: "http://" + rawHost + "/", APIBase: "http://" + rawHost + "/v1", EntryHost: host})
	}
	if host == constant.EnterpriseHost {
		return SiteContext{Market: SiteMarketEnterprise, SiteVariant: "enterprise", Locale: "zh-CN", DisplayCurrency: "CNY", PublicOrigin: constant.EnterpriseOrigin + "/", AppOrigin: constant.EnterpriseOrigin + "/", APIBase: constant.EnterpriseOrigin + "/v1", PricebookID: "enterprise_cny_v1", EntryHost: host}
	}
	if host == "enterprise.localhost" && os.Getenv("ENTERPRISE_LOCAL_PREVIEW") == "true" {
		return SiteContext{Market: SiteMarketEnterprise, SiteVariant: "enterprise", Locale: "zh-CN", DisplayCurrency: "CNY", PublicOrigin: "http://" + rawHost + "/", AppOrigin: "http://" + rawHost + "/", APIBase: "http://" + rawHost + "/v1", EntryHost: host}
	}
	if host == "global.beefapi.com" || host == "global.localhost" {
		return SiteContext{
			Market:          SiteMarketGlobal,
			SiteVariant:     "global",
			Locale:          "en",
			DisplayCurrency: "USD",
			PublicOrigin:    "https://global.beefapi.com/",
			AppOrigin:       "https://global.beefapi.com/",
			APIBase:         "https://global.beefapi.com/v1",
			PricebookID:     "global_usd_v1",
			EntryHost:       host,
		}
	}
	return SiteContext{
		Market:          SiteMarketDomestic,
		SiteVariant:     "cn",
		Locale:          "zh-CN",
		DisplayCurrency: "",
		PublicOrigin:    "https://beefapi.com/",
		AppOrigin:       "https://beefapi.com/",
		APIBase:         "https://beefapi.com/v1",
		PricebookID:     "",
		EntryHost:       host,
	}
}

// SiteContextForMarket returns the canonical site for a market. It is used
// when a message must reference the *other* site, e.g. telling a domestic key
// holder which API base to use when they hit the global host.
func SiteContextForMarket(market string) SiteContext {
	if market == SiteMarketEnterprise {
		return ResolveSiteContext("enterprise.beefapi.com")
	}
	if market == SiteMarketGlobal {
		if IsDedicatedBeefTVServer() {
			return ResolveSiteContext("beeftv.ai")
		}
		return ResolveSiteContext("global.beefapi.com")
	}
	return ResolveSiteContext("beefapi.com")
}

// SiteLocaleForHost returns the locale that error messages must use for a
// request arriving on rawHost. It is authoritative for the two public
// BeefAPI entry hosts (the domestic site speaks zh-CN, the global site speaks
// en) regardless of user preference or Accept-Language, so that the language
// a caller sees is decided by the site they are using, not by who they are.
// Hosts that are not a public BeefAPI entry (localhost, IPs, tests) return ""
// so that callers fall back to the regular language detection chain.
func SiteLocaleForHost(rawHost string) string {
	host := canonicalHost(rawHost)
	if host == "" {
		return ""
	}
	if isBeefTVGlobalHost(host) || host == "global.beefapi.com" || host == "global.localhost" {
		return "en"
	}
	if isBeefTVHost(host) || host == "beefapi.com" || strings.HasSuffix(host, ".beefapi.com") {
		return "zh-CN"
	}
	return ""
}

func RegistrationGroupForSite(site SiteContext, configuredDefault string) string {
	if site.Market == SiteMarketGlobal {
		return GlobalUserGroup
	}
	return strings.TrimSpace(configuredDefault)
}

func canonicalHost(rawHost string) string {
	host := strings.ToLower(strings.TrimSpace(rawHost))
	if slash := strings.IndexByte(host, '/'); slash >= 0 {
		host = host[:slash]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	} else if strings.Count(host, ":") == 1 {
		host = host[:strings.IndexByte(host, ':')]
	}
	return strings.TrimSuffix(host, ".")
}

// Public enterprise hosts are always recognized; disabled deployments fail closed.
func EnterpriseEnabled() bool { return os.Getenv("ENTERPRISE_ENABLED") == "true" }

func EnterpriseRelayEnabled() bool { return os.Getenv("ENTERPRISE_RELAY_ENABLED") == "true" }
