package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/net/proxy"
)

// Video downloads retain operator proxies without letting the proxy resolve an
// unvalidated target hostname. Each request owns its transport and DNS policy.
func newProtectedVideoDownloadClient(protection *common.SSRFProtection, channelProxy string) (*http.Client, error) {
	base := GetHttpClient()
	if base == nil {
		base = http.DefaultClient
	}
	roundTripper := base.Transport
	if roundTripper == nil {
		roundTripper = http.DefaultTransport
	}
	transport, ok := roundTripper.(*http.Transport)
	if !ok {
		return nil, errors.New("video downloads require a verifiable HTTP transport")
	}
	selectProxy := transport.Proxy
	if channelProxy != "" {
		configured, err := url.Parse(channelProxy)
		if err != nil || validateVideoDownloadProxy(configured) != nil {
			return nil, errors.New("video proxy configuration invalid")
		}
		selectProxy = http.ProxyURL(configured)
	}
	client := *base
	client.Transport = &videoDownloadTransport{base: transport, protection: protection, selectProxy: selectProxy}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 video redirects")
		}
		return protection.ValidateURL(req.URL.String())
	}
	return &client, nil
}

type videoDownloadTransport struct {
	base        *http.Transport
	protection  *common.SSRFProtection
	selectProxy func(*http.Request) (*url.URL, error)
}

func (t *videoDownloadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.protection.ValidateURL(req.URL.String()); err != nil {
		return nil, errors.New("video download location blocked")
	}
	var configured *url.URL
	if t.selectProxy != nil {
		var err error
		configured, err = t.selectProxy(req)
		if err != nil || (configured != nil && validateVideoDownloadProxy(configured) != nil) {
			return nil, errors.New("video proxy configuration invalid")
		}
	}
	transport := t.base.Clone()
	transport.Proxy, transport.DialTLS, transport.DialTLSContext = nil, nil, nil
	transport.DisableKeepAlives = true
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialProtectedVideoTarget(ctx, network, address, configured, t.protection, transport.TLSClientConfig)
	}
	response, err := transport.RoundTrip(req)
	if err != nil {
		transport.CloseIdleConnections()
		return nil, err
	}
	response.Body = &videoTransportBody{ReadCloser: response.Body, transport: transport}
	return response, nil
}

type videoTransportBody struct {
	io.ReadCloser
	transport *http.Transport
}

func (b *videoTransportBody) Close() error {
	err := b.ReadCloser.Close()
	b.transport.CloseIdleConnections()
	return err
}

func validateVideoDownloadProxy(u *url.URL) error {
	if u == nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("invalid video proxy")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return nil
	default:
		return errors.New("unsupported video proxy")
	}
}

func dialProtectedVideoTarget(ctx context.Context, network, address string, configured *url.URL, protection *common.SSRFProtection, tlsConfig *tls.Config) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, relayDialTimeout)
	defer cancel()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errors.New("video target address invalid")
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return nil, errors.New("video target resolution failed")
	}
	for _, resolved := range addresses {
		if err := protection.ValidateDialIP(host, resolved.IP); err != nil {
			return nil, errors.New("video resolved target blocked")
		}
	}
	var lastErr error
	for _, resolved := range addresses {
		target := net.JoinHostPort(resolved.IP.String(), port)
		var conn net.Conn
		if configured == nil {
			conn, err = relayDialContext()(ctx, network, target)
		} else {
			conn, err = dialVideoProxy(ctx, network, target, configured, tlsConfig)
		}
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}

func videoProxyAddress(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		} else if strings.HasPrefix(u.Scheme, "socks5") {
			port = "1080"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func dialVideoProxy(ctx context.Context, network, target string, configured *url.URL, tlsConfig *tls.Config) (net.Conn, error) {
	if strings.HasPrefix(configured.Scheme, "socks5") {
		var auth *proxy.Auth
		if configured.User != nil {
			password, _ := configured.User.Password()
			auth = &proxy.Auth{User: configured.User.Username(), Password: password}
		}
		dialer, err := proxy.SOCKS5("tcp", videoProxyAddress(configured), auth, &net.Dialer{Timeout: relayDialTimeout})
		if err != nil {
			return nil, errors.New("video SOCKS proxy unavailable")
		}
		contextual, ok := dialer.(proxy.ContextDialer)
		if !ok {
			return nil, errors.New("video SOCKS proxy lacks cancellation")
		}
		return contextual.DialContext(ctx, network, target)
	}
	conn, err := relayDialContext()(ctx, network, videoProxyAddress(configured))
	if err != nil {
		return nil, errors.New("video CONNECT proxy unavailable")
	}
	rawConn := conn
	stopCancel := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stopCancel()
	success := false
	defer func() {
		if !success {
			_ = conn.Close()
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if configured.Scheme == "https" {
		proxyTLS := &tls.Config{MinVersion: tls.VersionTLS12}
		if tlsConfig != nil {
			proxyTLS.RootCAs, proxyTLS.InsecureSkipVerify = tlsConfig.RootCAs, tlsConfig.InsecureSkipVerify
		}
		proxyTLS.ServerName, proxyTLS.NextProtos = configured.Hostname(), []string{"http/1.1"}
		secured := tls.Client(conn, proxyTLS)
		if err := secured.HandshakeContext(ctx); err != nil {
			return nil, errors.New("video CONNECT proxy TLS failed")
		}
		conn = secured
	}
	connect := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: make(http.Header)}
	if configured.User != nil {
		password, _ := configured.User.Password()
		basic := configured.User.Username() + ":" + password
		connect.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(basic)))
	}
	if err := connect.Write(conn); err != nil {
		return nil, errors.New("video CONNECT proxy request failed")
	}
	reader := bufio.NewReader(io.LimitReader(conn, 64<<10))
	response, err := http.ReadResponse(reader, connect)
	if err != nil || response.StatusCode != http.StatusOK {
		return nil, errors.New("video CONNECT proxy refused tunnel")
	}
	// Preserve any bytes read ahead by the header parser while removing its
	// header-size limiter from the established media tunnel.
	if reader.Buffered() > 0 {
		buffered, _ := reader.Peek(reader.Buffered())
		conn = &videoBufferedConn{Conn: conn, reader: io.MultiReader(bytes.NewReader(bytes.Clone(buffered)), conn)}
	}
	_ = conn.SetDeadline(time.Time{})
	success = true
	return conn, nil
}

type videoBufferedConn struct {
	net.Conn
	reader io.Reader
}

func (c *videoBufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

var _ http.RoundTripper = (*videoDownloadTransport)(nil)
