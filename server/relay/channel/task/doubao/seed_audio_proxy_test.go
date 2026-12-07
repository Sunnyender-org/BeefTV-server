package doubao

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func TestShouldUseOverseasControlProxyForSeedAudio(t *testing.T) {
	t.Setenv("OVERSEAS_CONTROL_PROXY", "")
	if shouldUseOverseasControlProxyForSeedAudio("https://ark.ap-southeast.bytepluses.com/api/v3/contents/generations") {
		t.Fatalf("must not use overseas proxy when OVERSEAS_CONTROL_PROXY is unset")
	}

	t.Setenv("OVERSEAS_CONTROL_PROXY", "http://127.0.0.1:18080")
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{name: "byteplus overseas bytepluses", url: "https://ark.ap-southeast.bytepluses.com/api/v3/contents/generations", want: true},
		{name: "byteplus overseas byteplusapi", url: "https://ark.ap-southeast-1.byteplusapi.com/api/v3/contents/generations", want: true},
		{name: "volcengine domestic volces", url: "https://ark.cn-beijing.volces.com/api/v3/contents/generations", want: false},
		{name: "volcengine domestic trailing dot", url: "https://ark.cn-beijing.volces.com./api/v3/contents/generations", want: false},
		{name: "volcengine domestic volcengineapi", url: "https://ark.volcengineapi.com/api/v3/contents/generations", want: false},
		{name: "volcengine domestic .com", url: "https://ark.volcengine.com/api/v3/contents/generations", want: false},
		{name: "custom internal .com host", url: "https://ark.private-staging.example.com/api/v3/contents/generations", want: false},
		{name: "single-label internal host", url: "http://seed-audio-relay:8080/api/v3/contents/generations", want: false},
		{name: "internal suffix", url: "https://ark.internal/api/v3/contents/generations", want: false},
		{name: "cn domain", url: "https://api.example.cn/api/v3/contents/generations", want: false},
		{name: "loopback test server", url: "http://127.0.0.1:8080/api/v3/contents/generations", want: false},
		{name: "localhost", url: "http://localhost:8080/api/v3/contents/generations", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldUseOverseasControlProxyForSeedAudio(tc.url); got != tc.want {
				t.Fatalf("shouldUseOverseasControlProxyForSeedAudio(%q) = %v, want %v", tc.url, got, tc.want)
			}
		})
	}
}

func TestSeedAudioSendArkHTTPRequestProxyPrecedence(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var overseasHits, channelProxyHits, directHits atomic.Int32
	overseasProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		overseasHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"via-overseas"}`))
	}))
	defer overseasProxy.Close()

	channelProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		channelProxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"via-channel-proxy"}`))
	}))
	defer channelProxy.Close()

	directTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"direct"}`))
	}))
	defer directTarget.Close()

	t.Setenv("OVERSEAS_CONTROL_PROXY", overseasProxy.URL)
	adaptor := &SeedAudioAdaptor{key: "test-key"}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio", nil)

	// 1. Overseas BytePlus target with empty channel proxy routes via OVERSEAS_CONTROL_PROXY.
	infoNoProxy := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelSetting: dto.ChannelSettings{}}}
	resp, err := adaptor.sendArkHTTPRequest(c, infoNoProxy, "http://ark.ap-southeast.bytepluses.com/api/v3/contents/generations", []byte(`{}`))
	if err != nil {
		t.Fatalf("overseas request failed: %v", err)
	}
	resp.Body.Close()
	if overseasHits.Load() != 1 {
		t.Fatalf("expected overseas proxy hit=1, got %d", overseasHits.Load())
	}

	// 2. Explicit channel proxy takes precedence over OVERSEAS_CONTROL_PROXY.
	infoChannelProxy := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelSetting: dto.ChannelSettings{Proxy: channelProxy.URL}}}
	resp, err = adaptor.sendArkHTTPRequest(c, infoChannelProxy, "http://ark.ap-southeast.bytepluses.com/api/v3/contents/generations", []byte(`{}`))
	if err != nil {
		t.Fatalf("channel-proxied request failed: %v", err)
	}
	resp.Body.Close()
	if channelProxyHits.Load() != 1 || overseasHits.Load() != 1 {
		t.Fatalf("expected channel proxy precedence (channel=%d overseas=%d)", channelProxyHits.Load(), overseasHits.Load())
	}

	// 3. Direct loopback/domestic target bypasses OVERSEAS_CONTROL_PROXY.
	resp, err = adaptor.sendArkHTTPRequest(c, infoNoProxy, directTarget.URL+"/api/v3/contents/generations", []byte(`{}`))
	if err != nil {
		t.Fatalf("direct request failed: %v", err)
	}
	resp.Body.Close()
	if directHits.Load() != 1 || overseasHits.Load() != 1 {
		t.Fatalf("expected direct request to bypass overseas proxy (direct=%d overseas=%d)", directHits.Load(), overseasHits.Load())
	}
}
