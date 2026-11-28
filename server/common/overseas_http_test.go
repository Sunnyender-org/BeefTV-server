package common

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOverseasControlProxyInvalidRedactsCredentialsAndFailsClosed(t *testing.T) {
	secretPass := "super_secret_proxy_password_999"
	directHits := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	for _, bad := range []string{
		"user:" + secretPass + "@proxy.example:18080",
		"ftp://user:" + secretPass + "@proxy.example:18080",
		"://broken-proxy-" + secretPass,
	} {
		t.Run(bad, func(t *testing.T) {
			t.Setenv("OVERSEAS_CONTROL_PROXY", bad)
			if _, err := OverseasControlProxyURL(); err == nil {
				t.Fatalf("expected invalid proxy URL %q to fail", bad)
			} else if strings.Contains(err.Error(), secretPass) {
				t.Fatalf("proxy validation error leaked secret: %v", err)
			}

			client := OverseasControlHTTPClient(2 * time.Second)
			_, err := client.Get(target.URL)
			if err == nil {
				t.Fatalf("expected invalid proxy %q to fail closed instead of direct egress", bad)
			}
			if strings.Contains(err.Error(), secretPass) {
				t.Fatalf("fail-closed request error leaked secret: %v", err)
			}
		})
	}
	if directHits != 0 {
		t.Fatalf("invalid proxy fell back to direct egress %d times", directHits)
	}
}
