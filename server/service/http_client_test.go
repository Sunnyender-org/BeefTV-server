package service

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func startConnectProxy(t *testing.T) *httptest.Server {
	t.Helper()
	var wg sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "connect only", http.StatusMethodNotAllowed)
			return
		}
		targetConn, err := net.Dial("tcp", r.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			_ = targetConn.Close()
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		clientConn, _, err := hj.Hijack()
		if err != nil {
			_ = targetConn.Close()
			return
		}
		_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		wg.Add(2)
		go func() {
			defer wg.Done()
			defer targetConn.Close()
			_, _ = io.Copy(targetConn, clientConn)
		}()
		go func() {
			defer wg.Done()
			defer clientConn.Close()
			_, _ = io.Copy(clientConn, targetConn)
		}()
	}))
	t.Cleanup(func() {
		srv.Close()
		wg.Wait()
	})
	return srv
}

func TestNewProxyHttpClientDisablesHTTP2(t *testing.T) {
	t.Cleanup(ResetProxyClientCache)

	var gotProtoMajor atomic.Int32
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotProtoMajor.Store(int32(r.ProtoMajor))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	upstream.EnableHTTP2 = true
	upstream.StartTLS()
	t.Cleanup(upstream.Close)

	// Confirm the upstream server actually supports HTTP/2 on a normal client.
	directResp, err := upstream.Client().Get(upstream.URL)
	require.NoError(t, err)
	_ = directResp.Body.Close()
	require.Equal(t, int32(2), gotProtoMajor.Load(), "upstream fixture must negotiate HTTP/2 for direct clients")

	proxySrv := startConnectProxy(t)
	client, err := NewProxyHttpClient(proxySrv.URL)
	require.NoError(t, err)

	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	require.False(t, transport.ForceAttemptHTTP2)
	require.NotNil(t, transport.TLSNextProto)
	require.Empty(t, transport.TLSNextProto)

	// Attach only the test RootCAs (a fresh tls.Config without pre-populated h2 NextProtos)
	// so ALPN negotiation faithfully reflects the proxy transport's own HTTP/1.1 config.
	testTransport := transport.Clone()
	t.Cleanup(testTransport.CloseIdleConnections)
	testTransport.TLSClientConfig = &tls.Config{
		RootCAs: upstream.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
	}
	testClient := &http.Client{Transport: testTransport}

	gotProtoMajor.Store(0)
	proxyResp, err := testClient.Get(upstream.URL)
	require.NoError(t, err)
	_ = proxyResp.Body.Close()
	require.Equal(t, http.StatusOK, proxyResp.StatusCode)
	require.Equal(t, int32(1), gotProtoMajor.Load(), "proxy transport must negotiate HTTP/1.1 rather than HTTP/2")
}

func TestNewProxyHttpClientSocks5DisablesHTTP2(t *testing.T) {
	t.Cleanup(ResetProxyClientCache)

	client, err := NewProxyHttpClient("socks5://127.0.0.1:1080")
	require.NoError(t, err)

	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	require.False(t, transport.ForceAttemptHTTP2)
	require.NotNil(t, transport.TLSNextProto)
	require.Empty(t, transport.TLSNextProto)
}

func TestInitHttpClientKeepsHTTP2Enabled(t *testing.T) {
	prev := httpClient
	t.Cleanup(func() { httpClient = prev })
	InitHttpClient()
	client := GetHttpClient()
	require.NotNil(t, client)
	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	require.True(t, transport.ForceAttemptHTTP2)
}
