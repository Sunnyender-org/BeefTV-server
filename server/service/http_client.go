package service

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"golang.org/x/net/proxy"
)

var (
	httpClient      *http.Client
	proxyClientLock sync.Mutex
	proxyClients    = make(map[string]*http.Client)
)

// Relay transport timeouts bound ONLY the connect / TLS-handshake phase.
// They never apply to an already-established request, so a slow-but-healthy
// streaming or non-streaming response is never cut short. Their job is to turn
// a dial/TLS-dead upstream from a ~75s OS-TCP-retransmit stall into a fast
// failure, so controller/relay.go's retry chain can move to another channel
// well within retryDeadlineBudget. Note: ResponseHeaderTimeout is deliberately
// NOT set — for non-streaming upstreams the response header arrives only after
// full generation, so a header timeout would false-kill legitimately slow
// completions.
const (
	relayDialTimeout           = 10 * time.Second
	relayTLSHandshakeTimeout   = 10 * time.Second
	relayIdleConnTimeout       = 90 * time.Second
	relayExpectContinueTimeout = 1 * time.Second
)

func relayDialContext() func(context.Context, string, string) (net.Conn, error) {
	return (&net.Dialer{Timeout: relayDialTimeout, KeepAlive: 30 * time.Second}).DialContext
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	fetchSetting := system_setting.GetFetchSetting()
	urlStr := req.URL.String()
	if err := common.ValidateURLWithFetchSetting(urlStr, fetchSetting.EnableSSRFProtection, fetchSetting.AllowPrivateIp, fetchSetting.DomainFilterMode, fetchSetting.IpFilterMode, fetchSetting.DomainList, fetchSetting.IpList, fetchSetting.AllowedPorts, fetchSetting.ApplyIPFilterForDomain); err != nil {
		return fmt.Errorf("redirect to %s blocked: %v", urlStr, err)
	}
	if len(via) >= 10 {
		return fmt.Errorf("stopped after 10 redirects")
	}
	return nil
}

func InitHttpClient() {
	transport := &http.Transport{
		MaxIdleConns:          common.RelayMaxIdleConns,
		MaxIdleConnsPerHost:   common.RelayMaxIdleConnsPerHost,
		ForceAttemptHTTP2:     true,
		Proxy:                 http.ProxyFromEnvironment, // Support HTTP_PROXY, HTTPS_PROXY, NO_PROXY env vars
		DialContext:           relayDialContext(),
		TLSHandshakeTimeout:   relayTLSHandshakeTimeout,
		IdleConnTimeout:       relayIdleConnTimeout,
		ExpectContinueTimeout: relayExpectContinueTimeout,
	}
	if tlsConfig := common.TransportTLSClientConfig(); tlsConfig != nil {
		transport.TLSClientConfig = tlsConfig
	}

	if common.RelayTimeout == 0 {
		httpClient = &http.Client{
			Transport:     transport,
			CheckRedirect: checkRedirect,
		}
	} else {
		httpClient = &http.Client{
			Transport:     transport,
			Timeout:       time.Duration(common.RelayTimeout) * time.Second,
			CheckRedirect: checkRedirect,
		}
	}
}

func GetHttpClient() *http.Client {
	return httpClient
}

// GetHttpClientWithProxy returns the default client or a proxy-enabled one when proxyURL is provided.
func GetHttpClientWithProxy(proxyURL string) (*http.Client, error) {
	if proxyURL == "" {
		return GetHttpClient(), nil
	}
	return NewProxyHttpClient(proxyURL)
}

// ResetProxyClientCache 清空代理客户端缓存，确保下次使用时重新初始化
func ResetProxyClientCache() {
	proxyClientLock.Lock()
	defer proxyClientLock.Unlock()
	for _, client := range proxyClients {
		if transport, ok := client.Transport.(*http.Transport); ok && transport != nil {
			transport.CloseIdleConnections()
		}
	}
	proxyClients = make(map[string]*http.Client)
}

// NewProxyHttpClient 创建支持代理的 HTTP 客户端
func NewProxyHttpClient(proxyURL string) (*http.Client, error) {
	if proxyURL == "" {
		if client := GetHttpClient(); client != nil {
			return client, nil
		}
		return http.DefaultClient, nil
	}

	proxyClientLock.Lock()
	if client, ok := proxyClients[proxyURL]; ok {
		proxyClientLock.Unlock()
		return client, nil
	}
	proxyClientLock.Unlock()

	parsedURL, err := url.Parse(proxyURL)
	if err != nil {
		return nil, err
	}

	switch parsedURL.Scheme {
	case "http", "https":
		// Disable HTTP/2 on proxy transports (ForceAttemptHTTP2=false plus an empty non-nil
		// TLSNextProto to prevent ALPN h2). Over high-RTT overseas proxies (~350ms), HTTP/2
		// multiplexes all requests onto one TCP socket and hits small upstream stream windows
		// (e.g. Envoy 64KB), throttling multi-MB prompt uploads to ~88 KB/s instead of HTTP/1.1's
		// independent per-request TCP windows.
		transport := &http.Transport{
			MaxIdleConns:          common.RelayMaxIdleConns,
			MaxIdleConnsPerHost:   common.RelayMaxIdleConnsPerHost,
			ForceAttemptHTTP2:     false,
			TLSNextProto:          make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
			Proxy:                 http.ProxyURL(parsedURL),
			DialContext:           relayDialContext(),
			TLSHandshakeTimeout:   relayTLSHandshakeTimeout,
			IdleConnTimeout:       relayIdleConnTimeout,
			ExpectContinueTimeout: relayExpectContinueTimeout,
		}
		if tlsConfig := common.TransportTLSClientConfig(); tlsConfig != nil {
			transport.TLSClientConfig = tlsConfig
		}
		client := &http.Client{
			Transport:     transport,
			CheckRedirect: checkRedirect,
		}
		client.Timeout = time.Duration(common.RelayTimeout) * time.Second
		proxyClientLock.Lock()
		proxyClients[proxyURL] = client
		proxyClientLock.Unlock()
		return client, nil

	case "socks5", "socks5h":
		// 获取认证信息
		var auth *proxy.Auth
		if parsedURL.User != nil {
			auth = &proxy.Auth{
				User:     parsedURL.User.Username(),
				Password: "",
			}
			if password, ok := parsedURL.User.Password(); ok {
				auth.Password = password
			}
		}

		// 创建 SOCKS5 代理拨号器
		// proxy.SOCKS5 使用 tcp 参数，所有 TCP 连接包括 DNS 查询都将通过代理进行。行为与 socks5h 相同
		dialer, err := proxy.SOCKS5("tcp", parsedURL.Host, auth, &net.Dialer{Timeout: relayDialTimeout, KeepAlive: 30 * time.Second})
		if err != nil {
			return nil, err
		}

		transport := &http.Transport{
			MaxIdleConns:          common.RelayMaxIdleConns,
			MaxIdleConnsPerHost:   common.RelayMaxIdleConnsPerHost,
			ForceAttemptHTTP2:     false,
			TLSNextProto:          make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
			TLSHandshakeTimeout:   relayTLSHandshakeTimeout,
			IdleConnTimeout:       relayIdleConnTimeout,
			ExpectContinueTimeout: relayExpectContinueTimeout,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				// Bound the whole SOCKS5 dial (proxy connect + handshake +
				// target CONNECT) at relayDialTimeout. The request context
				// carries no deadline of its own, so wrap one explicitly.
				dctx, cancel := context.WithTimeout(ctx, relayDialTimeout)
				defer cancel()
				if cd, ok := dialer.(proxy.ContextDialer); ok {
					return cd.DialContext(dctx, network, addr)
				}
				return dialer.Dial(network, addr)
			},
		}
		if tlsConfig := common.TransportTLSClientConfig(); tlsConfig != nil {
			transport.TLSClientConfig = tlsConfig
		}

		client := &http.Client{Transport: transport, CheckRedirect: checkRedirect}
		client.Timeout = time.Duration(common.RelayTimeout) * time.Second
		proxyClientLock.Lock()
		proxyClients[proxyURL] = client
		proxyClientLock.Unlock()
		return client, nil

	default:
		return nil, fmt.Errorf("unsupported proxy scheme: %s, must be http, https, socks5 or socks5h", parsedURL.Scheme)
	}
}
