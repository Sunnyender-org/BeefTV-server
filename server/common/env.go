package common

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	overseasControlTransportMu  sync.Mutex
	overseasControlTransportKey string
	overseasControlTransport    http.RoundTripper
)

type failClosedRoundTripper struct {
	err error
}

func (f failClosedRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, f.err
}

// IsDedicatedBeefTVServer reports whether the server is explicitly pinned to
// standalone BeefTV hosts and its own dedicated BeefTV channel database.
func IsDedicatedBeefTVServer() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("BEEFTV_DEDICATED_SERVER")), "true")
}

// OverseasControlProxyURL returns the validated proxy URL from
// OVERSEAS_CONTROL_PROXY for lightweight overseas control-plane calls (such as
// Google OAuth token/JWKS exchange and Cloudflare Turnstile verification) from
// domestic hosts. Error messages never embed raw proxy credentials.
func OverseasControlProxyURL() (*url.URL, error) {
	raw := strings.TrimSpace(os.Getenv("OVERSEAS_CONTROL_PROXY"))
	if raw == "" {
		return nil, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid OVERSEAS_CONTROL_PROXY URL")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return parsed, nil
	default:
		return nil, fmt.Errorf("unsupported OVERSEAS_CONTROL_PROXY scheme %q", parsed.Scheme)
	}
}

// OverseasControlHTTPClient returns an HTTP client for lightweight overseas
// control-plane verification requests. When OVERSEAS_CONTROL_PROXY is set and
// valid, requests route through that proxy using a cached transport. When
// OVERSEAS_CONTROL_PROXY is set but invalid, the client fails closed instead of
// silently falling back to direct egress. When unset, it uses http.DefaultTransport.
func OverseasControlHTTPClient(timeout time.Duration) *http.Client {
	raw := strings.TrimSpace(os.Getenv("OVERSEAS_CONTROL_PROXY"))
	if raw == "" {
		return &http.Client{Timeout: timeout}
	}
	overseasControlTransportMu.Lock()
	if overseasControlTransport == nil || overseasControlTransportKey != raw {
		proxyURL, err := OverseasControlProxyURL()
		if err != nil {
			SysError(err.Error())
			overseasControlTransport = failClosedRoundTripper{err: err}
		} else {
			var cloned *http.Transport
			if base, ok := http.DefaultTransport.(*http.Transport); ok {
				cloned = base.Clone()
			} else {
				cloned = &http.Transport{}
			}
			cloned.Proxy = http.ProxyURL(proxyURL)
			overseasControlTransport = cloned
		}
		overseasControlTransportKey = raw
	}
	transport := overseasControlTransport
	overseasControlTransportMu.Unlock()
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
}

func GetEnvOrDefault(env string, defaultValue int) int {
	if env == "" || os.Getenv(env) == "" {
		return defaultValue
	}
	num, err := strconv.Atoi(os.Getenv(env))
	if err != nil {
		SysError(fmt.Sprintf("failed to parse %s: %s, using default value: %d", env, err.Error(), defaultValue))
		return defaultValue
	}
	return num
}

func GetEnvOrDefaultString(env string, defaultValue string) string {
	if env == "" || os.Getenv(env) == "" {
		return defaultValue
	}
	return os.Getenv(env)
}

func GetEnvOrDefaultBool(env string, defaultValue bool) bool {
	if env == "" || os.Getenv(env) == "" {
		return defaultValue
	}
	b, err := strconv.ParseBool(os.Getenv(env))
	if err != nil {
		SysError(fmt.Sprintf("failed to parse %s: %s, using default value: %t", env, err.Error(), defaultValue))
		return defaultValue
	}
	return b
}
