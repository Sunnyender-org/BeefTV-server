package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/http/httpproxy"
)

func videoConnectFixture(t *testing.T, secure bool, observe func(*http.Request)) *httptest.Server {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodConnect, r.Method)
		host, _, err := net.SplitHostPort(r.Host)
		require.NoError(t, err)
		require.NotNil(t, net.ParseIP(host), "CONNECT must contain only the locally validated numeric target")
		require.Empty(t, r.Header.Get("Authorization"), "provider authentication must stay inside the tunnel")
		require.Empty(t, r.Header.Get("x-goog-api-key"))
		observe(r)
		upstream, err := net.DialTimeout("tcp", r.Host, time.Second)
		require.NoError(t, err)
		defer upstream.Close()
		downstream, buffered, err := w.(http.Hijacker).Hijack()
		require.NoError(t, err)
		defer downstream.Close()
		_ = downstream.SetDeadline(time.Now().Add(3 * time.Second))
		_, err = buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		require.NoError(t, err)
		require.NoError(t, buffered.Flush())
		done := make(chan struct{})
		go func() { _, _ = io.Copy(upstream, buffered); upstream.Close(); close(done) }()
		_, _ = io.Copy(downstream, upstream)
		downstream.Close()
		<-done
	})
	if secure {
		return httptest.NewTLSServer(handler)
	}
	return httptest.NewServer(handler)
}

func TestProtectedVideoHTTPAndHTTPSProxyPreserveMediaHostRangeAndCredentials(t *testing.T) {
	for _, secureProxy := range []bool{false, true} {
		for _, selection := range []string{"channel", "environment"} {
			t.Run(fmt.Sprintf("tlsProxy=%t/%s", secureProxy, selection), func(t *testing.T) {
				settings := setupProtectedDownloadTest(t)
				settings.AllowPrivateIp = true // Only this local fixture is allowed.
				var mediaHits, proxyHits atomic.Int32
				payload := "full-video-bytes"
				target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mediaHits.Add(1)
					require.Equal(t, "example.com", r.TLS.ServerName)
					require.True(t, strings.HasPrefix(r.Host, "example.com:"))
					require.Equal(t, "Bearer pinned-provider-key", r.Header.Get("Authorization"))
					require.Empty(t, r.Header.Get("Proxy-Authorization"))
					require.Equal(t, "bytes=0-15", r.Header.Get("Range"))
					w.Header().Set("Content-Type", "video/mp4")
					w.Header().Set("Content-Range", "bytes 0-15/16")
					w.WriteHeader(206)
					fmt.Fprint(w, payload)
				}))
				defer target.Close()
				parsedTarget, err := url.Parse(target.URL)
				require.NoError(t, err)
				settings.AllowedPorts = []string{parsedTarget.Port()}
				httpClient = target.Client()
				proxyServer := videoConnectFixture(t, secureProxy, func(r *http.Request) {
					proxyHits.Add(1)
					require.Equal(t, "127.0.0.1:"+parsedTarget.Port(), r.Host)
					require.Equal(t, "Basic "+base64.StdEncoding.EncodeToString([]byte("proxy-user:proxy-secret")), r.Header.Get("Proxy-Authorization"))
				})
				defer proxyServer.Close()
				proxyURL, err := url.Parse(proxyServer.URL)
				require.NoError(t, err)
				proxyURL.User = url.UserPassword("proxy-user", "proxy-secret")
				channelProxy := proxyURL.String()
				if selection == "environment" {
					t.Setenv("HTTPS_PROXY", channelProxy)
					t.Setenv("https_proxy", channelProxy)
					t.Setenv("NO_PROXY", "unrelated.example")
					t.Setenv("no_proxy", "unrelated.example")
					fromEnvironment := httpproxy.FromEnvironment().ProxyFunc()
					probeURL, _ := url.Parse("https://example.com:" + parsedTarget.Port() + "/original")
					selected, selectErr := fromEnvironment(probeURL)
					require.NoError(t, selectErr)
					require.NotNil(t, selected, "fixture environment must choose its proxy")
					require.True(t, selected.Host == proxyURL.Host && selected.Scheme == proxyURL.Scheme, "fixture must not select a host-environment proxy")
					httpClient.Transport.(*http.Transport).Proxy = func(req *http.Request) (*url.URL, error) { return fromEnvironment(req.URL) }
					channelProxy = ""
				} else {
					badDefault, _ := url.Parse("http://127.0.0.1:1")
					httpClient.Transport.(*http.Transport).Proxy = http.ProxyURL(badDefault)
				}
				downloadTestDNS(t, func(int32) [4]byte { return [4]byte{127, 0, 0, 1} })
				source := "https://example.com:" + parsedTarget.Port() + "/original"
				response, err := openVideoMedia(context.Background(), source, source, "pinned-provider-key", false, channelProxy, "bytes=0-15")
				require.NoError(t, err)
				require.Equal(t, 206, response.StatusCode)
				require.Equal(t, "bytes 0-15/16", response.Header.Get("Content-Range"))
				require.Equal(t, payload, readVideoContent(t, response))
				require.EqualValues(t, 1, proxyHits.Load())
				require.EqualValues(t, 1, mediaHits.Load())
			})
		}
	}
}

func videoSOCKSFixture(t *testing.T, target string, connects *atomic.Int32) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var handlers sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			handlers.Add(1)
			go func() {
				defer handlers.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				var hello [2]byte
				_, err := io.ReadFull(conn, hello[:])
				require.NoError(t, err)
				require.EqualValues(t, 5, hello[0])
				methods := make([]byte, int(hello[1]))
				_, err = io.ReadFull(conn, methods)
				require.NoError(t, err)
				_, err = conn.Write([]byte{5, 2})
				require.NoError(t, err)
				var auth [2]byte
				_, err = io.ReadFull(conn, auth[:])
				require.NoError(t, err)
				user := make([]byte, int(auth[1]))
				_, err = io.ReadFull(conn, user)
				require.NoError(t, err)
				var length [1]byte
				_, err = io.ReadFull(conn, length[:])
				require.NoError(t, err)
				password := make([]byte, int(length[0]))
				_, err = io.ReadFull(conn, password)
				require.NoError(t, err)
				require.Equal(t, "proxy-user", string(user))
				require.Equal(t, "proxy-secret", string(password))
				_, err = conn.Write([]byte{1, 0})
				require.NoError(t, err)
				var request [4]byte
				_, err = io.ReadFull(conn, request[:])
				require.NoError(t, err)
				require.EqualValues(t, 1, request[1])
				require.EqualValues(t, 1, request[3], "SOCKS target must be numeric IPv4, never a hostname")
				var address [6]byte
				_, err = io.ReadFull(conn, address[:])
				require.NoError(t, err)
				actual := net.JoinHostPort(net.IP(address[:4]).String(), fmt.Sprint(int(address[4])<<8|int(address[5])))
				require.Equal(t, target, actual)
				connects.Add(1)
				upstream, err := net.DialTimeout("tcp", actual, time.Second)
				require.NoError(t, err)
				defer upstream.Close()
				_, err = conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				require.NoError(t, err)
				done := make(chan struct{})
				go func() { _, _ = io.Copy(upstream, conn); upstream.Close(); close(done) }()
				_, _ = io.Copy(conn, upstream)
				conn.Close()
				<-done
			}()
		}
	}()
	t.Cleanup(func() { listener.Close(); <-acceptDone; handlers.Wait() })
	return "socks5://proxy-user:proxy-secret@" + listener.Addr().String()
}

func TestProtectedVideoSOCKSProxyUsesNumericTarget(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	settings.AllowPrivateIp = true
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "pinned-provider-key", r.Header.Get("x-goog-api-key"))
		require.Empty(t, r.Header.Get("Proxy-Authorization"))
		w.Header().Set("Content-Type", "video/mp4")
		fmt.Fprint(w, "complete-socks-video")
	}))
	defer target.Close()
	u, err := url.Parse(target.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{u.Port()}
	var connects atomic.Int32
	configured := videoSOCKSFixture(t, u.Host, &connects)
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{127, 0, 0, 1} })
	source := "http://socks.example.invalid:" + u.Port() + "/video"
	response, err := openVideoMedia(context.Background(), source, source, "pinned-provider-key", true, configured, "")
	require.NoError(t, err)
	require.Equal(t, "complete-socks-video", readVideoContent(t, response))
	require.EqualValues(t, 1, connects.Load())
}

func TestProtectedVideoProxyRedirectKeepsBothCredentialsSeparated(t *testing.T) {
	var proxyHits atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Authorization"))
		require.Empty(t, r.Header.Get("x-goog-api-key"))
		require.Empty(t, r.Header.Get("Proxy-Authorization"))
		require.Empty(t, r.Header.Get("Referer"))
		w.Header().Set("Content-Type", "video/mp4")
		fmt.Fprint(w, "redirected-complete-video")
	}))
	defer cdn.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "provider-key", r.Header.Get("x-goog-api-key"))
		require.Empty(t, r.Header.Get("Proxy-Authorization"))
		http.Redirect(w, r, cdn.URL+"/video", 302)
	}))
	defer origin.Close()
	allowVideoContentServers(t, origin, cdn)
	proxyServer := videoConnectFixture(t, false, func(r *http.Request) {
		proxyHits.Add(1)
		require.Equal(t, "Basic "+base64.StdEncoding.EncodeToString([]byte("proxy-user:proxy-secret")), r.Header.Get("Proxy-Authorization"))
	})
	defer proxyServer.Close()
	configured, err := url.Parse(proxyServer.URL)
	require.NoError(t, err)
	configured.User = url.UserPassword("proxy-user", "proxy-secret")
	response, err := openVideoMedia(context.Background(), origin.URL+"/start", origin.URL, "provider-key", true, configured.String(), "")
	require.NoError(t, err)
	require.Equal(t, "redirected-complete-video", readVideoContent(t, response))
	require.EqualValues(t, 2, proxyHits.Load())
}

func TestProtectedVideoEnvironmentNoProxyKeepsValidatedDirectRoute(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	settings.AllowPrivateIp = true
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		fmt.Fprint(w, "no-proxy-video")
	}))
	defer target.Close()
	u, err := url.Parse(target.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{u.Port()}
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "example.com")
	t.Setenv("no_proxy", "example.com")
	fromEnvironment := httpproxy.FromEnvironment().ProxyFunc()
	httpClient.Transport.(*http.Transport).Proxy = func(req *http.Request) (*url.URL, error) { return fromEnvironment(req.URL) }
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{127, 0, 0, 1} })
	source := "http://example.com:" + u.Port() + "/video"
	response, err := openVideoMedia(context.Background(), source, source, "", false, "", "")
	require.NoError(t, err)
	require.Equal(t, "no-proxy-video", readVideoContent(t, response))
}

func TestProtectedVideoProxyRejectsMixedAndReboundDNSBeforeCONNECT(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprintf("mixed=%t", mixed), func(t *testing.T) {
			settings := setupProtectedDownloadTest(t)
			settings.AllowedPorts = []string{"8443"}
			var connects atomic.Int32
			proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { connects.Add(1); w.WriteHeader(500) }))
			defer proxyServer.Close()
			if mixed {
				downloadTestDNS(t, func(int32) [4]byte { return [4]byte{203, 0, 113, 1} }, [4]byte{127, 0, 0, 1})
			} else {
				downloadTestDNS(t, func(query int32) [4]byte {
					if query <= 2 {
						return [4]byte{203, 0, 113, 1}
					}
					return [4]byte{127, 0, 0, 1}
				})
			}
			source := "https://rebound.example.invalid:8443/video"
			_, err := openVideoMedia(context.Background(), source, source, "", false, proxyServer.URL, "")
			require.Error(t, err)
			require.Zero(t, connects.Load(), "proxy must not receive a CONNECT for a rejected target")
		})
	}
}

func TestProtectedVideoProxyCONNECTCancellationClosesSocket(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	settings.AllowPrivateIp = true
	settings.AllowedPorts = []string{"8443"}
	connected, closed := make(chan struct{}), make(chan struct{})
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		require.NoError(t, err)
		defer conn.Close()
		close(connected)
		var b [1]byte
		_, _ = conn.Read(b[:])
		close(closed)
	}))
	defer proxyServer.Close()
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{127, 0, 0, 1} })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	source := "https://cancel.example.invalid:8443/video"
	go func() { _, err := openVideoMedia(ctx, source, source, "", false, proxyServer.URL, ""); done <- err }()
	select {
	case <-connected:
	case <-time.After(time.Second):
		t.Fatal("CONNECT did not arrive")
	}
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("video proxy ignored cancellation")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("cancelled CONNECT socket stayed open")
	}
}
