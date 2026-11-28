package service

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func setupProtectedDownloadTest(t *testing.T) *system_setting.FetchSetting {
	t.Helper()
	oldClient := httpClient
	oldSettings := *system_setting.GetFetchSetting()
	oldWorker, oldWorkerKey := system_setting.WorkerUrl, system_setting.WorkerValidKey
	system_setting.WorkerUrl = ""
	InitHttpClient()
	httpClient.Transport.(*http.Transport).Proxy = nil // No host environment/network dependency.
	settings := system_setting.GetFetchSetting()
	*settings = system_setting.FetchSetting{EnableSSRFProtection: true, ApplyIPFilterForDomain: true, AllowedPorts: []string{"80", "443", "8080", "8443"}}
	t.Cleanup(func() {
		httpClient.Transport.(*http.Transport).CloseIdleConnections()
		httpClient = oldClient
		*settings = oldSettings
		system_setting.WorkerUrl, system_setting.WorkerValidKey = oldWorker, oldWorkerKey
	})
	return settings
}

// A local DNS server makes the validation/dial race deterministic without any
// external DNS, endpoint, credential or production configuration.
func downloadTestDNS(t *testing.T, answer func(int32) [4]byte, additionalAnswers ...[4]byte) *atomic.Int32 {
	t.Helper()
	var queries atomic.Int32
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var query dnsmessage.Message
			if query.Unpack(buf[:n]) != nil {
				continue
			}
			response := dnsmessage.Message{Header: dnsmessage.Header{ID: query.ID, Response: true, Authoritative: true, RecursionAvailable: true}, Questions: query.Questions}
			for _, question := range query.Questions {
				if question.Type == dnsmessage.TypeA {
					response.Answers = append(response.Answers, dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: question.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}, Body: &dnsmessage.AResource{A: answer(queries.Add(1))}})
					for _, ip := range additionalAnswers {
						response.Answers = append(response.Answers, dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: question.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}, Body: &dnsmessage.AResource{A: ip}})
					}
				}
			}
			payload, err := response.Pack()
			if err == nil {
				_, _ = pc.WriteTo(payload, addr)
			}
		}
	}()
	oldResolver := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", pc.LocalAddr().String())
	}}
	t.Cleanup(func() { net.DefaultResolver = oldResolver; _ = pc.Close(); <-done })
	return &queries
}

func TestProtectedDownloadRejectsDNSRebindingBeforePrivateConnection(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); fmt.Fprint(w, "private-response") }))
	defer target.Close()
	parsed, err := url.Parse(target.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{parsed.Port()}
	queries := downloadTestDNS(t, func(query int32) [4]byte {
		if query == 1 {
			return [4]byte{203, 0, 113, 1}
		}
		return [4]byte{127, 0, 0, 1}
	})
	resp, err := DoDownloadRequest("http://rebind.review.invalid:" + parsed.Port() + "/private")
	if resp != nil {
		resp.Body.Close()
	}
	require.ErrorContains(t, err, "resolved IP address is not allowed")
	require.Equal(t, int32(2), queries.Load())
	require.Zero(t, hits.Load(), "the private HTTP endpoint must never be reached")
}

func TestProtectedDownloadPreservesHostTLSAndPinsResolvedAddress(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	settings.AllowPrivateIp = true // Explicit permission for the synthetic local server.
	var receivedHost, receivedSNI string
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHost, receivedSNI = r.Host, r.TLS.ServerName
		fmt.Fprint(w, "download-ok")
	}))
	defer target.Close()
	httpClient = target.Client()
	parsed, err := url.Parse(target.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{parsed.Port()}
	queries := downloadTestDNS(t, func(query int32) [4]byte {
		if query <= 2 {
			return [4]byte{127, 0, 0, 1}
		}
		return [4]byte{127, 0, 0, 2}
	})
	host := "download.example.com:" + parsed.Port()
	resp, err := DoDownloadRequest("https://" + host + "/file")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, "download-ok", string(body))
	require.Equal(t, host, receivedHost)
	require.Equal(t, "download.example.com", receivedSNI)
	require.Equal(t, int32(2), queries.Load(), "dial must not resolve the original hostname after checking its IP")
}

func TestProtectedDownloadChecksRedirectAndKeepsUpstreamClientUnchanged(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	settings.AllowPrivateIp = true
	settings.IpFilterMode = true
	settings.IpList = []string{"127.0.0.1/32"}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://127.0.0.2/blocked", http.StatusFound)
			return
		}
		fmt.Fprint(w, "trusted-upstream")
	}))
	defer target.Close()
	parsed, err := url.Parse(target.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{parsed.Port(), "80"}
	resp, err := DoDownloadRequest(target.URL + "/redirect")
	if resp != nil {
		resp.Body.Close()
	}
	require.ErrorContains(t, err, "127.0.0.2")
	settings.AllowPrivateIp = false
	_, err = DoDownloadRequest(target.URL)
	require.Error(t, err)
	// The trusted channel transport still supports an operator's private upstream.
	resp, err = GetHttpClient().Get(target.URL)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, "trusted-upstream", string(body))
}

func TestProtectedDownloadRejectsMatchedProxyWithoutSilentDirectFallback(t *testing.T) {
	setupProtectedDownloadTest(t)
	var dialed atomic.Int32
	transport := httpClient.Transport.(*http.Transport)
	proxyURL, err := url.Parse("http://synthetic-user:synthetic-secret@127.0.0.1:8888")
	require.NoError(t, err)
	transport.Proxy = http.ProxyURL(proxyURL)
	transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
		dialed.Add(1)
		return nil, fmt.Errorf("unexpected network access")
	}
	_, err = DoDownloadRequest("http://203.0.113.1/file")
	require.ErrorContains(t, err, "configured outbound proxy")
	require.NotContains(t, err.Error(), "synthetic-secret")
	require.Zero(t, dialed.Load())
	bypass := protectedDownloadProxy(func(*http.Request) (*url.URL, error) { return nil, nil })
	configured, err := bypass(httptest.NewRequest(http.MethodGet, "http://203.0.113.1", nil))
	require.NoError(t, err)
	require.Nil(t, configured)
}

func TestDownloadPreservesExplicitWorkerDelegation(t *testing.T) {
	setupProtectedDownloadTest(t)
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Contains(t, string(body), "https://203.0.113.1/file")
		fmt.Fprint(w, "worker-response")
	}))
	defer worker.Close()
	system_setting.WorkerUrl = worker.URL
	system_setting.WorkerValidKey = "synthetic-worker-key"
	resp, err := DoDownloadRequest("https://203.0.113.1/file")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, "worker-response", string(body))
}

func TestDownloadWithProtectionDisabledRetainsConfiguredProxy(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	settings.EnableSSRFProtection = false
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.True(t, strings.HasPrefix(r.RequestURI, "http://203.0.113.1/"))
		fmt.Fprint(w, "proxy-response")
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	require.NoError(t, err)
	httpClient.Transport.(*http.Transport).Proxy = http.ProxyURL(proxyURL)
	resp, err := DoDownloadRequest("http://203.0.113.1/file")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, "proxy-response", string(body))
}
