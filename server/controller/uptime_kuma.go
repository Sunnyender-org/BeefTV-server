package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/console_setting"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
)

const (
	requestTimeout   = 30 * time.Second
	httpTimeout      = 10 * time.Second
	uptimeKeySuffix  = "_24"
	apiStatusPath    = "/api/status-page/"
	apiHeartbeatPath = "/api/status-page/heartbeat/"

	// maxResponseBytes caps each upstream response. Uptime Kuma status pages
	// typically return well under 500 KiB even for busy instances; 2 MiB
	// leaves generous headroom while bounding memory from hostile / misbehaving
	// upstreams, compression bombs, or runaway JSON.
	maxResponseBytes = 2 * 1024 * 1024

	// fetchConcurrency bounds how many groups can fan-out upstream calls at
	// once. Each group spawns 2 outbound requests; with admin-configurable
	// group count we enforce a hard ceiling so a big config cannot
	// amplify one inbound request into an unbounded outbound burst.
	fetchConcurrency = 8
)

// Monitor carries the per-component status shown on the public page.
//
// Status and Uptime are POINTERS with `omitempty` — not bare int/float64 —
// because a Go zero value would be indistinguishable from a real DOWN (0)
// or 0%. When heartbeat data is unavailable (partial-success path), we
// omit both fields entirely so the frontend's `uptimeStatusMap[status]?`
// fallback renders "unknown" (grey) instead of falsely reporting an outage.
type Monitor struct {
	Name   string   `json:"name"`
	Uptime *float64 `json:"uptime,omitempty"`
	Status *int     `json:"status,omitempty"`
	Group  string   `json:"group,omitempty"`
}

type UptimeGroupResult struct {
	CategoryName string    `json:"categoryName"`
	Monitors     []Monitor `json:"monitors"`
	// DataPartial is true when the monitor list loaded but heartbeat data
	// failed, so individual Monitor.Status/Uptime are omitted and the
	// frontend should render them as "unknown" rather than DOWN/0%.
	DataPartial bool `json:"dataPartial,omitempty"`
	// Error is a stable short tag for the whole-group failure case. The
	// emitted values are fixed: "invalid_url", "status_page_unreachable".
	// Full error detail goes to server logs via common.SysError.
	Error string `json:"error,omitempty"`
}

// =============================================================================
// SSRF defence: validate admin-supplied upstream URLs and block connections
// to loopback / private / link-local / multicast / cloud metadata addresses.
// Two layers:
//   1. Pre-flight URL parse + host / IP literal check.
//   2. DialContext hook — rechecks the resolved IP at connect time so DNS
//      rebinding cannot swap a public hostname for an internal address
//      between validation and connection.
// =============================================================================

var (
	errBlockedURLScheme  = errors.New("blocked url scheme")
	errBlockedIPRange    = errors.New("blocked ip range")
	errBlockedEmptyHost  = errors.New("blocked empty host")
	errBlockedRebinding  = errors.New("blocked connection to disallowed ip (possible dns rebinding)")
	errResponseTooLarge  = errors.New("response body exceeds limit")
	errContentLengthHuge = errors.New("content-length exceeds limit")
)

// disallowedExtraCIDRs covers special-use ranges that Go's IsPrivate /
// IsLoopback / IsLinkLocal* / IsMulticast / IsUnspecified do NOT flag, but
// that should still be unreachable from a public-facing proxy.
//
// The list follows IANA's IPv4 / IPv6 special-purpose address registries
// (RFC 6890 and successors). Anything here is "not globally reachable OR
// otherwise reserved"; if a downstream deployment legitimately needs one of
// these ranges, it should be opted in explicitly rather than by default.
//
//   - 0.0.0.0/8         "This network" — all of RFC 1122 §3.2.1.3; Go's
//     IsUnspecified only flags 0.0.0.0 itself, not the /8
//   - 100.64.0.0/10     CGNAT (RFC 6598)
//   - 192.0.0.0/24      IETF protocol assignments (RFC 6890)
//   - 192.0.2.0/24      TEST-NET-1 documentation (RFC 5737)
//   - 192.88.99.0/24    6to4 anycast relay (RFC 7526 deprecated) — still
//     routable on some networks and used as a pivot target
//   - 198.18.0.0/15     benchmarking (RFC 2544)
//   - 198.51.100.0/24   TEST-NET-2 documentation
//   - 203.0.113.0/24    TEST-NET-3 documentation
//   - 240.0.0.0/4       reserved for future use / class E
//   - 255.255.255.255/32 limited broadcast
//
// IPv4-mapped IPv6 (::ffff:0.0.0.0/96) is NOT listed. It is handled up-front
// via ip.To4() in isDisallowedIP so the v4 predicates / CIDRs fire. Adding
// the literal /96 would be actively harmful: net.IPNet.Contains re-maps
// 4-byte IPv4 to v4-mapped-v6 on comparison, so the /96 would match every
// public IPv4 address too.
//
//   - 64:ff9b::/96      NAT64 well-known prefix (RFC 6052)
//   - 64:ff9b:1::/48    Local-use NAT64 (RFC 8215)
//   - 100::/64          IPv6 discard prefix (RFC 6666)
//   - 2002::/16         6to4 (RFC 3056) — deprecated but still allocated,
//     exposes v4 tunneling surface
//   - fc00::/7          IPv6 Unique Local (ULA) — RFC 4193
//   - fe80::/10         IPv6 link-local (covered by IsLinkLocalUnicast, kept
//     here for defensive completeness)
//   - 2001::/32         Teredo (RFC 4380)
//   - 2001:2::/48       benchmarking (RFC 5180)
//   - 2001:3::/32       AMT (RFC 7450)
//   - 2001:4:112::/48   AS112-v6 (RFC 7535)
//   - 2001:10::/28      ORCHID (RFC 4843, historic)
//   - 2001:20::/28      ORCHIDv2 (RFC 7343)
//   - 2001:30::/28      Drone Remote ID protocol entity tags (RFC 9374)
//   - 2001:db8::/32     documentation (RFC 3849)
//
// Listing the sub-blocks explicitly rather than the broader 2001::/23 is
// required because 2001:db8::/32 (documentation) is in 2001:0000::/16 but
// NOT in 2001::/23 — the latter only covers IETF Protocol Assignments
// (2001:0000::/23), which misses the documentation prefix.
var disallowedExtraCIDRs = func() []*net.IPNet {
	raw := []string{
		"0.0.0.0/8",
		"100.64.0.0/10",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.88.99.0/24",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"240.0.0.0/4",
		"255.255.255.255/32",
		"64:ff9b::/96",
		"64:ff9b:1::/48",
		"100::/64",
		"2002::/16",
		"fc00::/7",
		"fe80::/10",
		"2001::/32",
		"2001:2::/48",
		"2001:3::/32",
		"2001:4:112::/48",
		"2001:10::/28",
		"2001:20::/28",
		"2001:30::/28",
		"2001:db8::/32",
	}
	out := make([]*net.IPNet, 0, len(raw))
	for _, c := range raw {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			// A malformed literal here is a code bug, not a runtime input —
			// panic so it cannot ship silently.
			panic("invalid disallowed CIDR " + c + ": " + err.Error())
		}
		out = append(out, n)
	}
	return out
}()

// isDisallowedIP returns true for addresses that should never be reachable
// from a public-facing proxy. Combines Go's built-in predicates with an
// explicit CIDR list of special-use ranges the stdlib doesn't flag.
//
// Policy is defence-in-depth denylist rather than a pure allowlist: we keep
// hostname-based upstream flexibility (admins need to target real public
// status pages) but aggressively reject anything that could plausibly reach
// an internal / management / reserved / documentation range.
//
// fail-closed on nil input — a parse failure anywhere upstream must not
// translate into "allowed".
func isDisallowedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// Normalise IPv4-mapped v6 (::ffff:a.b.c.d) to 4-byte form so the v4
	// built-in predicates fire correctly. The ::ffff:0:0/96 CIDR below is
	// belt-and-suspenders for the literal form.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() ||
		ip.IsPrivate() {
		return true
	}
	for _, cidr := range disallowedExtraCIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// envProxyActive reports whether any of HTTP_PROXY / HTTPS_PROXY / ALL_PROXY
// are set in the environment. When true, the Transport will route outbound
// traffic via the proxy, which means the dialer Control hook inspects the
// proxy IP rather than the final target — so DNS resolution done by this
// process becomes a non-authoritative hint. We use this signal to fail-CLOSED
// on DNS errors in the URL gate, removing the silent SSRF bypass Codex
// flagged where a hostname admin URL can only be resolved by the proxy.
func envProxyActive() bool {
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		if v := os.Getenv(k); v != "" {
			return true
		}
	}
	return false
}

type lookupIPAddrFunc func(context.Context, string) ([]net.IPAddr, error)

// validateUpstreamURL parses the URL, enforces http(s) scheme, rejects IP
// literal hosts in disallowed ranges, and — for hostname hosts — resolves
// DNS and rejects if ANY resolved address lands in a disallowed range.
//
// The hostname DNS check catches the specific case where an admin configures
// a hostname that resolves to an internal target (e.g. `metadata.google.internal`,
// or attacker DNS pointing a public-looking name at 169.254.169.254). Without
// it, the SSRF defence relies solely on the dialer Control hook — which is
// bypassed when HTTP_PROXY is set (the Transport dials the proxy, not the
// target, and the proxy performs the final resolution).
//
// DNS-failure policy depends on whether env proxy is active:
//   - No proxy: fail-OPEN. The dialer Control hook is the authoritative
//     gate at connect time, so a transient resolver failure here does not
//     create a hole.
//   - Proxy set: fail-CLOSED. The dialer cannot see the final target IP
//     (the proxy resolves it), so this URL gate is the last line of defence.
//     Refusing on DNS error is conservative.
//
// Residual limitation (documented, not fixed here): split-horizon DNS can
// still let a hostname resolve to a public IP locally while the proxy
// resolves to an internal IP. Operators who run env proxy are trusted to
// enforce their own egress policy on the proxy. If an attacker-admin
// scenario is a concern with env proxy, configure admin URLs as IP literals.
func validateUpstreamURL(rawURL string) error {
	return validateUpstreamURLWithResolver(
		rawURL,
		net.DefaultResolver.LookupIPAddr,
		envProxyActive(),
	)
}

// validateUpstreamURLWithResolver contains the URL/DNS policy while allowing
// tests to supply deterministic DNS answers. Production always calls the
// wrapper above with net.DefaultResolver; the seam exists so proxy/TUN Fake-IP
// DNS cannot make unit tests depend on the developer machine's network mode.
func validateUpstreamURLWithResolver(rawURL string, lookupIPAddr lookupIPAddrFunc, proxyActive bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errBlockedURLScheme
	}
	host := u.Hostname()
	if host == "" {
		return errBlockedEmptyHost
	}
	// IP literal: decide immediately.
	if ip := net.ParseIP(host); ip != nil {
		if isDisallowedIP(ip) {
			return errBlockedIPRange
		}
		return nil
	}
	// Hostname: resolve with a short timeout so a slow resolver can't stall
	// the whole request. Any resolved IP in a disallowed range is rejected —
	// a single bad record poisons the URL.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, err := lookupIPAddr(ctx, host)
	if err != nil {
		if proxyActive {
			return fmt.Errorf("cannot resolve %q and env proxy is active (fail-closed): %w", host, err)
		}
		return nil
	}
	for _, a := range addrs {
		if isDisallowedIP(a.IP) {
			return errBlockedIPRange
		}
	}
	return nil
}

// resolveEnvProxyAllowlist returns the set of host / IP strings the SSRF
// dialer must let through even when they fall in loopback / private ranges.
// Rationale: if the operator has set HTTP_PROXY / HTTPS_PROXY (typical dev
// boxes and datacenter setups), the dial target is the PROXY itself — which
// is very often 127.0.0.1 or a corporate private address. The old
// http.DefaultTransport accepted these by default; dropping env-proxy
// support would be a real regression from the pre-Sprint-1 behaviour.
//
// Source of allowlist entries is the env var at boot, i.e. OPERATOR
// controlled, NOT admin-controlled via the Uptime Kuma group config. So
// this does not reopen the SSRF hole.
func resolveEnvProxyAllowlist() map[string]struct{} {
	out := map[string]struct{}{}
	// Probe multiple hosts and both schemes so:
	//   - either HTTPS_PROXY or HTTP_PROXY is picked up;
	//   - NO_PROXY patterns covering one probe domain don't starve us (e.g.
	//     NO_PROXY=example.com should still let an IP-literal probe through).
	// Using both hostname and IP-literal probes gives us the best chance of
	// seeing through arbitrary NO_PROXY configurations.
	for _, raw := range []string{
		"https://example.com",
		"http://example.com",
		"https://example.org",
		"https://1.1.1.1",
	} {
		req, _ := http.NewRequest(http.MethodGet, raw, nil)
		proxyURL, err := http.ProxyFromEnvironment(req)
		if err != nil || proxyURL == nil {
			continue
		}
		host := proxyURL.Hostname()
		if host == "" {
			continue
		}
		out[host] = struct{}{}
		// Resolve hostname → IP(s) so the dialer match fires whether the
		// kernel dials by hostname or by resolved IP literal.
		if ips, err := net.LookupIP(host); err == nil {
			for _, ip := range ips {
				out[ip.String()] = struct{}{}
			}
		}
	}
	return out
}

// safeDialer builds a net.Dialer whose Control hook runs AFTER DNS resolution
// but BEFORE the socket connects. The resolved address always arrives as an
// "ip:port" literal, so we can cheaply re-validate the IP the kernel is about
// to talk to and kill the connection if it falls into a blocked range.
//
// The allowlist argument lets operator-configured proxy hosts through; an
// empty map reverts to strict default-deny for all disallowed ranges.
func safeDialer(allowlist map[string]struct{}) *net.Dialer {
	return &net.Dialer{
		Timeout:   httpTimeout,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if _, ok := allowlist[host]; ok {
				return nil
			}
			ip := net.ParseIP(host)
			if isDisallowedIP(ip) {
				return errBlockedRebinding
			}
			return nil
		},
	}
}

// maxRedirectHops preserves the standard library default (10) that we'd
// otherwise lose by supplying a custom CheckRedirect function. A misbehaving
// or hostile upstream can otherwise chain redirects up to httpTimeout.
const maxRedirectHops = 10

// newSafeHTTPClient returns a client with the SSRF-aware dialer, an overall
// timeout, and a transport that will refuse redirects to disallowed targets.
// Redirects share the same dialer, so a 3xx hop to an internal address fails
// at connect time.
func newSafeHTTPClient() *http.Client {
	proxyAllowlist := resolveEnvProxyAllowlist()
	transport := &http.Transport{
		// Proxy: preserve stdlib default so HTTP_PROXY / HTTPS_PROXY / NO_PROXY
		// still work. Building a custom Transport drops this if not set.
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           safeDialer(proxyAllowlist).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          20,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   httpTimeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   httpTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Preserve the stdlib default redirect hop cap — by supplying a
			// custom CheckRedirect we otherwise opt out of it entirely, which
			// lets a malicious upstream chain redirects until httpTimeout.
			if len(via) >= maxRedirectHops {
				return fmt.Errorf("stopped after %d redirects", maxRedirectHops)
			}
			// Validate the redirect target URL itself too, not just the
			// resolved IP. The transport's dialer will catch IP-range
			// violations; this catches scheme escalations.
			return validateUpstreamURL(req.URL.String())
		},
	}
}

// =============================================================================
// HTTP + JSON fetch: size-capped via io.LimitReader. We do NOT trust
// Content-Length alone (it can be a lie or missing) — the LimitReader is the
// authoritative guard. If a body would exceed the cap, we treat the response
// as malformed and surface the error.
// =============================================================================

// decodeBodyWithLimit is the body-reading stage of getAndDecode, extracted so
// tests can exercise the size enforcement against an httptest server without
// tripping the SSRF gate (httptest binds loopback, which the SSRF gate
// rightly refuses). Production callers should always use getAndDecode so the
// URL validation runs first.
func decodeBodyWithLimit(resp *http.Response, dest interface{}) error {
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("non-200 status: %d", resp.StatusCode)
	}

	// Fast-fail on oversized Content-Length before we start reading. Note
	// that a missing or lying Content-Length is fine — the LimitReader below
	// is the real enforcement.
	if resp.ContentLength > maxResponseBytes {
		return errContentLengthHuge
	}

	// Read at most maxResponseBytes+1 — if we actually read that extra byte,
	// the body was larger than the cap and we refuse to decode it.
	limited := io.LimitReader(resp.Body, maxResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return err
	}
	if int64(len(body)) > maxResponseBytes {
		return errResponseTooLarge
	}

	// Per CLAUDE.md Rule 1: use common wrapper rather than raw encoding/json.
	return common.Unmarshal(body, dest)
}

func getAndDecode(ctx context.Context, client *http.Client, rawURL string, dest interface{}) error {
	if err := validateUpstreamURL(rawURL); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return decodeBodyWithLimit(resp, dest)
}

// uptimeFetchJSON is the package-level hook that fetchGroupData calls for every
// upstream HTTP round-trip. In production it points at getAndDecode (which
// enforces SSRF validation + body limits + JSON decode). Tests replace it
// with a stub so the orchestration logic in fetchGroupData — early cancel,
// partial-success semantics, WaitGroup coordination — can be exercised
// without being blocked by the SSRF gate on loopback httptest URLs.
//
// This is an internal testability seam, not a public extension point; do
// not swap it at runtime from other packages.
var uptimeFetchJSON = getAndDecode

func fetchGroupData(ctx context.Context, client *http.Client, groupConfig map[string]interface{}) UptimeGroupResult {
	rawURL, _ := groupConfig["url"].(string)
	slug, _ := groupConfig["slug"].(string)
	categoryName, _ := groupConfig["categoryName"].(string)

	result := UptimeGroupResult{
		CategoryName: categoryName,
		Monitors:     []Monitor{},
	}

	if rawURL == "" || slug == "" {
		return result
	}
	if err := validateUpstreamURL(rawURL); err != nil {
		common.SysError(fmt.Sprintf("uptime_kuma: rejecting group %q url=%q: %v", categoryName, rawURL, err))
		result.Error = "invalid_url"
		return result
	}

	baseURL := strings.TrimSuffix(rawURL, "/")

	var statusData struct {
		PublicGroupList []struct {
			ID          int    `json:"id"`
			Name        string `json:"name"`
			MonitorList []struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
			} `json:"monitorList"`
		} `json:"publicGroupList"`
	}

	var heartbeatData struct {
		HeartbeatList map[string][]struct {
			Status int `json:"status"`
		} `json:"heartbeatList"`
		UptimeList map[string]float64 `json:"uptimeList"`
	}

	// Fan the two endpoints out in parallel. status-page is the primary
	// source (monitor list); heartbeat enriches it. We want two properties:
	//   1. If status-page fails, cancel heartbeat immediately — its data is
	//      useless without the monitor list, no point waiting for it to
	//      timeout.
	//   2. If heartbeat fails but status-page succeeds, still return the
	//      monitor list, but with Status/Uptime omitted so the frontend
	//      renders "unknown" (see Monitor struct comment) instead of DOWN.
	//
	// We intentionally DON'T use errgroup here: the previous implementation
	// swallowed errors with `return nil` which killed both the built-in
	// early-cancel and any chance of recording per-leg failures. Manual
	// WaitGroup + context gives us exact control.
	legCtx, cancelLegs := context.WithCancel(ctx)
	defer cancelLegs()

	var wg sync.WaitGroup
	var statusErr, heartbeatErr error
	wg.Add(2)

	go func() {
		defer wg.Done()
		statusErr = uptimeFetchJSON(legCtx, client, baseURL+apiStatusPath+slug, &statusData)
		if statusErr != nil {
			// Heartbeat alone is useless; kill the sibling request so we
			// don't pay a full httpTimeout waiting for data we can't use.
			cancelLegs()
		}
	}()
	go func() {
		defer wg.Done()
		heartbeatErr = uptimeFetchJSON(legCtx, client, baseURL+apiHeartbeatPath+slug, &heartbeatData)
	}()
	wg.Wait()

	if statusErr != nil {
		common.SysError(fmt.Sprintf("uptime_kuma: status-page fetch failed category=%q slug=%q: %v", categoryName, slug, statusErr))
		result.Error = "status_page_unreachable"
		return result
	}
	if heartbeatErr != nil {
		common.SysError(fmt.Sprintf("uptime_kuma: heartbeat fetch failed category=%q slug=%q: %v", categoryName, slug, heartbeatErr))
		result.DataPartial = true
		// fall through: return monitor list with Status/Uptime = nil so the
		// frontend renders them as "unknown" rather than a spurious outage.
	}

	for _, pg := range statusData.PublicGroupList {
		if len(pg.MonitorList) == 0 {
			continue
		}

		for _, m := range pg.MonitorList {
			monitor := Monitor{
				Name:  m.Name,
				Group: pg.Name,
			}

			if heartbeatErr == nil {
				monitorID := strconv.Itoa(m.ID)
				if uptime, exists := heartbeatData.UptimeList[monitorID+uptimeKeySuffix]; exists {
					u := uptime
					monitor.Uptime = &u
				}
				if heartbeats, exists := heartbeatData.HeartbeatList[monitorID]; exists && len(heartbeats) > 0 {
					s := heartbeats[0].Status
					monitor.Status = &s
				}
			}

			result.Monitors = append(result.Monitors, monitor)
		}
	}

	return result
}

func GetUptimeKumaStatus(c *gin.Context) {
	groups := console_setting.GetUptimeKumaGroups()
	if len(groups) == 0 {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": []UptimeGroupResult{}})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	client := newSafeHTTPClient()
	results := make([]UptimeGroupResult, len(groups))

	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(fetchConcurrency)
	for i, group := range groups {
		i, group := i, group
		g.Go(func() error {
			results[i] = fetchGroupData(gCtx, client, group)
			return nil // per-group errors are already logged + encoded into result
		})
	}
	_ = g.Wait()

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": results})
}
