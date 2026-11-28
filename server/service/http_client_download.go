package service

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"

	"github.com/QuantumNous/new-api/common"
)

// User-supplied download URLs need a separate transport: upstream channels may
// intentionally use private addresses, while downloads must bind each socket
// to the IP that passed the fetch policy.
func newProtectedDownloadClient(protection *common.SSRFProtection) (*http.Client, error) {
	base := GetHttpClient()
	if base == nil {
		base = http.DefaultClient
	}
	roundTripper := base.Transport
	if roundTripper == nil {
		roundTripper = http.DefaultTransport
	}
	baseTransport, ok := roundTripper.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("SSRF-protected downloads require a verifiable HTTP transport")
	}
	transport := baseTransport.Clone()
	transport.DialContext = protectedDownloadDialContext(protection)
	transport.DialTLS = nil
	transport.DialTLSContext = nil
	// Each download owns its policy snapshot. Do not keep sockets after the
	// response closes, or reuse connections approved under an older policy.
	transport.DisableKeepAlives = true
	transport.Proxy = protectedDownloadProxy(baseTransport.Proxy)
	client := *base
	client.Transport = transport
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		return protection.ValidateURL(req.URL.String())
	}
	return &client, nil
}

func protectedDownloadProxy(proxy func(*http.Request) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if proxy == nil {
			return nil, nil
		}
		configured, err := proxy(req)
		if err != nil {
			return nil, err
		}
		if configured != nil {
			// A remote proxy would resolve the original hostname outside this
			// process. Do not claim that local IP validation protects that hop,
			// and do not silently bypass an operator's configured proxy.
			return nil, fmt.Errorf("SSRF-protected downloads cannot verify target IPs through the configured outbound proxy")
		}
		return nil, nil
	}
}

var protectedDownloadDial = relayDialContext

func protectedDownloadDialContext(protection *common.SSRFProtection) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, relayDialTimeout)
		defer cancel()
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(addresses) == 0 {
			return nil, fmt.Errorf("download host has no IP addresses")
		}
		for _, address := range addresses {
			if err := protection.ValidateDialIP(host, address.IP); err != nil {
				return nil, err
			}
		}
		var lastErr error
		for _, address := range addresses {
			// Dial the validated numeric address, preserving the request URL,
			// Host header and TLS SNI on the HTTP transport above us.
			conn, err := protectedDownloadDial()(ctx, network, net.JoinHostPort(address.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}
