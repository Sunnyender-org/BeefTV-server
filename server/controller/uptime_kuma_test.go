package controller

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// TestIsDisallowedIP covers every address family + special-use range that
// should never be reachable from the public status page. Each case is a
// concrete attack or footgun scenario, not a synthetic category check.
func TestIsDisallowedIP(t *testing.T) {
	cases := []struct {
		name  string
		ip    string
		block bool
	}{
		// Loopback
		{"loopback v4", "127.0.0.1", true},
		{"loopback v6", "::1", true},
		// Cloud metadata / link-local
		{"link-local v4 (aws/gcp metadata)", "169.254.169.254", true},
		{"link-local v6", "fe80::1", true},
		// RFC1918 private
		{"private 10/8", "10.0.0.1", true},
		{"private 172.16/12", "172.16.5.5", true},
		{"private 192.168/16", "192.168.1.1", true},
		// Multicast / unspecified / broadcast
		{"multicast v4", "224.0.0.1", true},
		{"multicast v6", "ff02::1", true},
		{"unspecified v4", "0.0.0.0", true},
		{"unspecified v6", "::", true},
		{"limited broadcast", "255.255.255.255", true},
		// Special-use extras added in response to Codex review
		{"CGNAT 100.64/10 low", "100.64.0.1", true},
		{"CGNAT 100.64/10 high", "100.127.255.254", true},
		{"benchmark 198.18/15", "198.19.5.5", true},
		{"IETF protocol 192.0.0/24", "192.0.0.5", true},
		{"TEST-NET-1 documentation", "192.0.2.1", true},
		{"TEST-NET-2 documentation", "198.51.100.50", true},
		{"TEST-NET-3 documentation", "203.0.113.200", true},
		{"reserved class E 240/4", "240.0.0.1", true},
		{"reserved class E high", "255.255.255.254", true},
		// IPv6 special-use
		{"IPv6 ULA fc00::/7", "fc00::1", true},
		{"IPv6 ULA fd range", "fd12:3456:789a::1", true},
		{"IPv6 documentation 2001:db8::/32", "2001:db8::1", true},
		{"IPv6 discard prefix 100::/64", "100::1", true},
		{"NAT64 well-known", "64:ff9b::1", true},
		// IPv4-mapped bypass: ::ffff:127.0.0.1 must be treated as loopback
		{"IPv4-mapped loopback", "::ffff:127.0.0.1", true},
		{"IPv4-mapped aws metadata", "::ffff:169.254.169.254", true},
		{"IPv4-mapped private", "::ffff:10.0.0.1", true},
		// Public — must NOT be blocked
		{"public google dns v4", "8.8.8.8", false},
		{"public cloudflare v4", "1.1.1.1", false},
		{"public cloudflare v6", "2606:4700:4700::1111", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ip := net.ParseIP(c.ip)
			if ip == nil {
				t.Fatalf("invalid test ip %q", c.ip)
			}
			got := isDisallowedIP(ip)
			if got != c.block {
				t.Errorf("isDisallowedIP(%s) = %v, want %v", c.ip, got, c.block)
			}
		})
	}
	// Fail-closed on nil input.
	if !isDisallowedIP(nil) {
		t.Error("isDisallowedIP(nil) must return true (fail-closed)")
	}
}

func TestValidateUpstreamURL(t *testing.T) {
	lookupIPAddr := func(_ context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "public.test":
			return []net.IPAddr{
				{IP: net.ParseIP("8.8.8.8")},
				{IP: net.ParseIP("2606:4700:4700::1111")},
			}, nil
		case "internal.test":
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		case "mixed.test":
			return []net.IPAddr{
				{IP: net.ParseIP("8.8.8.8")},
				{IP: net.ParseIP("10.0.0.5")},
			}, nil
		default:
			return nil, fmt.Errorf("unexpected test hostname %q", host)
		}
	}
	cases := []struct {
		name    string
		url     string
		wantErr bool
	}{
		// Hostnames use the injected resolver above. Do not rely on public DNS:
		// local proxy/TUN setups commonly map domains to 198.18.0.0/15 Fake-IP
		// addresses, which the production SSRF policy correctly blocks.
		{"https public host", "https://public.test/foo", false},
		{"http public host", "http://public.test/foo", false},
		{"public ip literal v4", "https://8.8.8.8/status", false},
		{"public ip literal v6", "https://[2606:4700:4700::1111]/status", false},

		{"empty string", "", true},
		{"missing scheme", "status.example.com", true},
		{"file scheme", "file:///etc/passwd", true},
		{"gopher scheme", "gopher://evil.com/", true},
		{"javascript scheme", "javascript:alert(1)", true},
		{"ftp scheme", "ftp://example.com", true},

		{"loopback v4 literal", "http://127.0.0.1:3001/status", true},
		{"loopback v6 literal", "http://[::1]/status", true},
		{"private 10.0 literal", "https://10.0.0.5/status", true},
		{"private 192.168 literal", "https://192.168.1.1/", true},
		{"aws metadata literal", "http://169.254.169.254/latest/", true},
		{"link-local v6 literal", "http://[fe80::1]/", true},
		{"unspecified literal", "http://0.0.0.0/", true},
		{"CGNAT literal", "http://100.64.5.5/", true},
		{"IPv4-mapped loopback literal", "http://[::ffff:127.0.0.1]/", true},
		{"IPv6 ULA literal", "http://[fc00::1]/", true},

		{"hostname rejected via DNS", "http://internal.test/", true},
		{"mixed public and private DNS rejected", "https://mixed.test/", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateUpstreamURLWithResolver(c.url, lookupIPAddr, true)
			if (err != nil) != c.wantErr {
				t.Errorf("validateUpstreamURLWithResolver(%q) err=%v, wantErr=%v", c.url, err, c.wantErr)
			}
		})
	}
}

func TestValidateUpstreamURLDNSFailurePolicy(t *testing.T) {
	lookupFailure := func(_ context.Context, host string) ([]net.IPAddr, error) {
		return nil, fmt.Errorf("simulated DNS failure for %s", host)
	}

	if err := validateUpstreamURLWithResolver("https://unresolved.test", lookupFailure, false); err != nil {
		t.Fatalf("without an env proxy the dial-time guard is authoritative, got %v", err)
	}
	if err := validateUpstreamURLWithResolver("https://unresolved.test", lookupFailure, true); err == nil {
		t.Fatal("with an env proxy DNS failure must remain fail-closed")
	}
}

// TestDecodeBodyWithLimit validates the Content-Length gate, streaming
// LimitReader, status code propagation, and the boundary "exactly at limit"
// case that Codex flagged as untested.
func TestDecodeBodyWithLimit(t *testing.T) {
	t.Run("body exceeds limit without content-length", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte("["))
			chunk := strings.Repeat("x", 4096)
			total := 1
			for total <= maxResponseBytes {
				n, _ := w.Write([]byte(`"` + chunk + `",`))
				total += n
			}
		}))
		defer srv.Close()
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(srv.URL)
		if err != nil {
			t.Fatalf("http get: %v", err)
		}
		defer resp.Body.Close()
		var dest any
		if err := decodeBodyWithLimit(resp, &dest); err != errResponseTooLarge {
			t.Errorf("expected errResponseTooLarge, got %v", err)
		}
	})

	t.Run("content-length header above limit fast-fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", fmt.Sprintf("%d", maxResponseBytes+1))
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(srv.URL)
		if err != nil {
			t.Fatalf("http get: %v", err)
		}
		defer resp.Body.Close()
		var dest any
		if err := decodeBodyWithLimit(resp, &dest); err != errContentLengthHuge {
			t.Errorf("expected errContentLengthHuge, got %v", err)
		}
	})

	// Boundary: exactly maxResponseBytes should succeed if JSON-valid.
	// We build a JSON array of 'x' characters sized to fit precisely.
	t.Run("body exactly at limit succeeds", func(t *testing.T) {
		// Build "[\"xxx...x\"]" where total = maxResponseBytes.
		// 3 bytes overhead: '[','"','"',']' → 4 bytes, so content = max-4
		// (using big-chunk string, avoid slow per-char build).
		payloadLen := maxResponseBytes - 4
		inner := strings.Repeat("x", payloadLen)
		body := []byte("[\"" + inner + "\"]")
		if len(body) != maxResponseBytes {
			t.Fatalf("setup: body len %d, want %d", len(body), maxResponseBytes)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write(body)
		}))
		defer srv.Close()
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(srv.URL)
		if err != nil {
			t.Fatalf("http get: %v", err)
		}
		defer resp.Body.Close()
		var dest []string
		if err := decodeBodyWithLimit(resp, &dest); err != nil {
			t.Errorf("expected success at exact limit, got %v", err)
		}
		if len(dest) != 1 || len(dest[0]) != payloadLen {
			t.Errorf("decoded payload mismatch: len=%d", len(dest))
		}
	})

	t.Run("small valid json decodes", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"hello":"world","n":42}`))
		}))
		defer srv.Close()
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(srv.URL)
		if err != nil {
			t.Fatalf("http get: %v", err)
		}
		defer resp.Body.Close()
		var dest struct {
			Hello string `json:"hello"`
			N     int    `json:"n"`
		}
		if err := decodeBodyWithLimit(resp, &dest); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dest.Hello != "world" || dest.N != 42 {
			t.Errorf("unexpected decoded value: %#v", dest)
		}
	})

	t.Run("non-200 status surfaces error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "nope", http.StatusServiceUnavailable)
		}))
		defer srv.Close()
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(srv.URL)
		if err != nil {
			t.Fatalf("http get: %v", err)
		}
		defer resp.Body.Close()
		var dest any
		err = decodeBodyWithLimit(resp, &dest)
		if err == nil {
			t.Fatal("expected non-200 to error")
		}
		if !strings.Contains(err.Error(), "503") {
			t.Errorf("expected 503 in error, got %v", err)
		}
	})
}

// TestGetAndDecode_RejectsLoopback verifies both SSRF defence layers: URL
// pre-check + dialer Control hook. httptest binds loopback, so any connection
// at all means both gates failed.
func TestGetAndDecode_RejectsLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	client := newSafeHTTPClient()
	var dest any
	err := getAndDecode(t.Context(), client, srv.URL, &dest)
	if err == nil {
		t.Fatal("expected SSRF gate to block loopback httptest URL, got nil")
	}
}

// TestGetAndDecode_RejectsRedirectToLoopback covers the subtle bypass
// where a public URL returns 302 Location: http://127.0.0.1/...: the
// client's CheckRedirect hook must validate the target before the
// transport connects.
func TestGetAndDecode_RejectsRedirectToLoopback(t *testing.T) {
	client := newSafeHTTPClient()
	if client.CheckRedirect == nil {
		t.Fatal("safe http client must set CheckRedirect")
	}

	// Redirect to loopback → rejected.
	reqLoopback, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:1/", nil)
	if err := client.CheckRedirect(reqLoopback, nil); err == nil {
		t.Error("CheckRedirect must reject redirect to loopback")
	}

	// Redirect to non-http scheme → rejected.
	reqBadScheme, _ := http.NewRequest(http.MethodGet, "file:///etc/passwd", nil)
	if err := client.CheckRedirect(reqBadScheme, nil); err == nil {
		t.Error("CheckRedirect must reject non-http scheme redirects")
	}

	// Redirect to a public target → allowed.
	reqPublic, _ := http.NewRequest(http.MethodGet, "https://8.8.8.8/", nil)
	if err := client.CheckRedirect(reqPublic, nil); err != nil {
		t.Errorf("CheckRedirect must allow public target, got %v", err)
	}

	// Redirect chain reaching the hop cap → rejected, preserving stdlib default.
	via := make([]*http.Request, maxRedirectHops)
	for i := range via {
		via[i], _ = http.NewRequest(http.MethodGet, "https://8.8.8.8/", nil)
	}
	if err := client.CheckRedirect(reqPublic, via); err == nil {
		t.Errorf("CheckRedirect must cap at %d hops, allowed one more", maxRedirectHops)
	}
}

// TestNewSafeHTTPClient_HonoursProxyEnv catches the regression where we
// drop ProxyFromEnvironment while customising Transport.
func TestNewSafeHTTPClient_HonoursProxyEnv(t *testing.T) {
	client := newSafeHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport, got %T", client.Transport)
	}
	if transport.Proxy == nil {
		t.Fatal("Transport.Proxy must be set (ProxyFromEnvironment) to honour HTTP_PROXY / HTTPS_PROXY / NO_PROXY")
	}
	// Compare function identities. If a future refactor swaps in a
	// different proxy resolver, this assertion forces us to reconsider.
	wantPC := fmt.Sprintf("%p", http.ProxyFromEnvironment)
	gotPC := fmt.Sprintf("%p", transport.Proxy)
	if wantPC != gotPC {
		t.Errorf("Transport.Proxy is not http.ProxyFromEnvironment (got %s, want %s)", gotPC, wantPC)
	}
}

// TestSafeDialer_AllowlistBypassesDisallowedCheck verifies the fix for the
// proxy-dial-through-SSRF-dialer regression: when the operator configures
// HTTP_PROXY=127.0.0.1:7890 (or any loopback/private proxy), the SSRF
// dialer must let the proxy host through even though its IP falls in a
// disallowed range. Without this, env proxy support appears wired but
// actually errors at dial time.
//
// Tests the underlying Control hook directly for deterministic behaviour.
func TestSafeDialer_AllowlistBypassesDisallowedCheck(t *testing.T) {
	allowlist := map[string]struct{}{
		"127.0.0.1":           {}, // operator proxy at loopback
		"proxy.corp.internal": {},
		"10.0.0.50":           {}, // corporate proxy on private range
	}
	dialer := safeDialer(allowlist)

	cases := []struct {
		name    string
		address string
		wantErr bool
	}{
		// Whitelisted proxy hosts must pass the SSRF check.
		{"loopback proxy allowed", "127.0.0.1:7890", false},
		{"corporate private proxy allowed", "10.0.0.50:8080", false},
		{"named corporate proxy allowed", "proxy.corp.internal:3128", false},

		// Non-allowlisted disallowed hosts still blocked — allowlist is scoped.
		{"unrelated loopback still blocked", "127.0.0.2:80", true},
		{"unrelated private still blocked", "192.168.1.1:80", true},
		{"aws metadata still blocked", "169.254.169.254:80", true},

		// Public targets pass whether allowlisted or not.
		{"public target passes", "8.8.8.8:443", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := dialer.Control("tcp", c.address, nil)
			if (err != nil) != c.wantErr {
				t.Errorf("Control(%q) err=%v, wantErr=%v", c.address, err, c.wantErr)
			}
		})
	}
}

// TestSafeDialer_EmptyAllowlistStrict confirms the allowlist is opt-in: an
// empty/nil map reverts to strict default-deny so deployments without env
// proxy don't lose any SSRF defence.
func TestSafeDialer_EmptyAllowlistStrict(t *testing.T) {
	dialer := safeDialer(nil)
	if err := dialer.Control("tcp", "127.0.0.1:80", nil); err == nil {
		t.Error("loopback must be blocked when allowlist is nil")
	}
	if err := dialer.Control("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("public target must pass with nil allowlist, got %v", err)
	}
}

// Monitor JSON serialisation contract: nil Status / Uptime must be omitted;
// a *0 Status (real DOWN) must survive `omitempty`. Keeps the wire-format
// expectations explicit and a separate unit from the orchestration tests.
func TestMonitorJSONContract(t *testing.T) {
	// nil both fields → neither appears in JSON
	jsonBytes, err := common.Marshal(&Monitor{Name: "api"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got := string(jsonBytes)
	if strings.Contains(got, `"status"`) {
		t.Errorf("Monitor with nil Status should omit the field; got %s", got)
	}
	if strings.Contains(got, `"uptime"`) {
		t.Errorf("Monitor with nil Uptime should omit the field; got %s", got)
	}

	// Real DOWN (Status=*0) must still serialise.
	zero := 0
	jsonBytes2, _ := common.Marshal(&Monitor{Name: "api", Status: &zero})
	if !strings.Contains(string(jsonBytes2), `"status":0`) {
		t.Errorf("Monitor with Status=*0 must serialise as 0 (DOWN), got %s", string(jsonBytes2))
	}
}

// withFetchJSON temporarily replaces the package-level uptimeFetchJSON hook and
// restores it on test cleanup. The orchestration tests all use this.
func withFetchJSON(t *testing.T, stub func(ctx context.Context, client *http.Client, url string, dest interface{}) error) {
	t.Helper()
	orig := uptimeFetchJSON
	uptimeFetchJSON = stub
	t.Cleanup(func() { uptimeFetchJSON = orig })
}

// statusPagePayload returns a canned JSON body matching what Uptime Kuma
// would return for /api/status-page/{slug}. Using a realistic shape means
// common.Unmarshal populates the anonymous struct in fetchGroupData exactly
// the way it does in production.
const statusPagePayload = `{
	"publicGroupList": [
		{"id": 1, "name": "API",
		 "monitorList": [{"id": 100, "name": "openai"}, {"id": 101, "name": "anthropic"}]}
	]
}`

const heartbeatPayload = `{
	"heartbeatList": {"100": [{"status": 1}], "101": [{"status": 0}]},
	"uptimeList": {"100_24": 0.9987, "101_24": 0.9123}
}`

// TestFetchGroupData_AllGreen verifies the happy path: both legs succeed,
// Status and Uptime pointers are populated with the correct values.
func TestFetchGroupData_AllGreen(t *testing.T) {
	withFetchJSON(t, func(_ context.Context, _ *http.Client, url string, dest interface{}) error {
		if strings.Contains(url, "heartbeat") {
			return common.Unmarshal([]byte(heartbeatPayload), dest)
		}
		return common.Unmarshal([]byte(statusPagePayload), dest)
	})

	res := fetchGroupData(context.Background(), newSafeHTTPClient(), map[string]interface{}{
		"categoryName": "Models",
		"url":          "https://8.8.8.8",
		"slug":         "beefapi",
	})

	if res.Error != "" || res.DataPartial {
		t.Fatalf("expected clean result, got error=%q partial=%v", res.Error, res.DataPartial)
	}
	if len(res.Monitors) != 2 {
		t.Fatalf("expected 2 monitors, got %d", len(res.Monitors))
	}
	m0 := res.Monitors[0]
	if m0.Status == nil || *m0.Status != 1 {
		t.Errorf("monitor 100: expected Status=*1, got %v", m0.Status)
	}
	if m0.Uptime == nil || *m0.Uptime < 0.998 || *m0.Uptime > 0.999 {
		t.Errorf("monitor 100: expected Uptime≈0.9987, got %v", m0.Uptime)
	}
}

// TestFetchGroupData_HeartbeatPartial is the real test for the blocking
// issue Codex raised. It drives fetchGroupData end-to-end: status-page
// succeeds with two monitors, heartbeat fails — the result MUST contain the
// monitor list with DataPartial=true, and every Monitor.Status / .Uptime
// MUST be nil so the frontend renders "unknown" rather than a false outage.
func TestFetchGroupData_HeartbeatPartial(t *testing.T) {
	withFetchJSON(t, func(_ context.Context, _ *http.Client, url string, dest interface{}) error {
		if strings.Contains(url, "heartbeat") {
			return fmt.Errorf("simulated heartbeat failure")
		}
		return common.Unmarshal([]byte(statusPagePayload), dest)
	})

	res := fetchGroupData(context.Background(), newSafeHTTPClient(), map[string]interface{}{
		"categoryName": "Models",
		"url":          "https://8.8.8.8",
		"slug":         "beefapi",
	})

	if !res.DataPartial {
		t.Errorf("expected DataPartial=true when heartbeat fails, got false")
	}
	if res.Error != "" {
		t.Errorf("partial success should not set group-level Error, got %q", res.Error)
	}
	if len(res.Monitors) != 2 {
		t.Fatalf("expected monitor list preserved on heartbeat failure, got %d", len(res.Monitors))
	}
	for _, m := range res.Monitors {
		if m.Status != nil {
			t.Errorf("monitor %q: Status must be nil on heartbeat failure (frontend renders unknown), got %v", m.Name, *m.Status)
		}
		if m.Uptime != nil {
			t.Errorf("monitor %q: Uptime must be nil on heartbeat failure, got %v", m.Name, *m.Uptime)
		}
	}

	// Marshal to JSON and verify the wire shape: no "status"/"uptime" keys.
	rawJSON, _ := common.Marshal(res)
	if strings.Contains(string(rawJSON), `"status"`) {
		t.Errorf("partial response must not contain status keys, got %s", string(rawJSON))
	}
	if strings.Contains(string(rawJSON), `"uptime"`) {
		t.Errorf("partial response must not contain uptime keys, got %s", string(rawJSON))
	}
}

// TestFetchGroupData_StatusPageFailure: when status-page fails, the whole
// group is bailed (no monitor list can be synthesised). Error tag is
// "status_page_unreachable". Timing is intentionally NOT asserted here —
// TestFetchGroupData_EarlyCancelAbortsHeartbeat is the dedicated timing
// test, which keeps this one focused on the failure-bail contract.
func TestFetchGroupData_StatusPageFailure(t *testing.T) {
	withFetchJSON(t, func(_ context.Context, _ *http.Client, url string, dest interface{}) error {
		if strings.Contains(url, "heartbeat") {
			return common.Unmarshal([]byte(heartbeatPayload), dest)
		}
		return fmt.Errorf("simulated status-page failure")
	})

	res := fetchGroupData(context.Background(), newSafeHTTPClient(), map[string]interface{}{
		"categoryName": "Models",
		"url":          "https://8.8.8.8",
		"slug":         "beefapi",
	})

	if res.Error != "status_page_unreachable" {
		t.Errorf("expected Error=status_page_unreachable, got %q", res.Error)
	}
	if len(res.Monitors) != 0 {
		t.Errorf("status-page failure should bail with no monitors, got %d", len(res.Monitors))
	}
}

// TestFetchGroupData_EarlyCancelAbortsHeartbeat is the real test for the
// orchestration high-severity concern: once status-page fails, the heartbeat
// goroutine must observe context cancellation and abort, rather than
// blocking for the full upstream httpTimeout.
//
// We measure this by having status-page fail instantly and heartbeat block
// on ctx.Done(). If cancelLegs() correctly fires, heartbeat returns in
// milliseconds; if the early-cancel wiring is broken, it waits forever (we
// assert an upper bound).
func TestFetchGroupData_EarlyCancelAbortsHeartbeat(t *testing.T) {
	heartbeatReleased := make(chan struct{})
	withFetchJSON(t, func(ctx context.Context, _ *http.Client, url string, dest interface{}) error {
		if strings.Contains(url, "heartbeat") {
			select {
			case <-ctx.Done():
				close(heartbeatReleased)
				return ctx.Err()
			case <-time.After(10 * time.Second):
				// If we hit this, early-cancel is broken.
				t.Error("heartbeat goroutine was not cancelled when status-page failed")
				return fmt.Errorf("heartbeat timed out")
			}
		}
		return fmt.Errorf("simulated status-page failure")
	})

	start := time.Now()
	_ = fetchGroupData(context.Background(), newSafeHTTPClient(), map[string]interface{}{
		"categoryName": "Models",
		"url":          "https://8.8.8.8",
		"slug":         "beefapi",
	})
	elapsed := time.Since(start)

	select {
	case <-heartbeatReleased:
		// good
	case <-time.After(time.Second):
		t.Fatal("heartbeat goroutine did not observe cancellation within 1s")
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("fetchGroupData took %v (early-cancel should short-circuit to <100ms)", elapsed)
	}
}

// TestFetchGroupData_InvalidURL verifies validateUpstreamURL fires for a
// disallowed URL in config, without any HTTP being issued.
func TestFetchGroupData_InvalidURL(t *testing.T) {
	called := false
	withFetchJSON(t, func(_ context.Context, _ *http.Client, _ string, _ interface{}) error {
		called = true
		return nil
	})

	res := fetchGroupData(context.Background(), newSafeHTTPClient(), map[string]interface{}{
		"categoryName": "Internal",
		"url":          "http://127.0.0.1:3001", // loopback
		"slug":         "bad",
	})

	if called {
		t.Error("uptimeFetchJSON must not be called for disallowed URL")
	}
	if res.Error != "invalid_url" {
		t.Errorf("expected Error=invalid_url, got %q", res.Error)
	}
	if len(res.Monitors) != 0 {
		t.Errorf("invalid url should return empty monitors, got %d", len(res.Monitors))
	}
}
