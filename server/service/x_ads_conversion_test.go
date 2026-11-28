package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestXAdsRegistrationReadsClickIDOnlyFromBeefTV(t *testing.T) {
	cookie := "%7B%22pixelVersion%22%3A%222.4.12%22%2C%22twclid%22%3A%22abc-123_X%22%7D"
	require.Equal(t, "", xAdsRegistrationClickID(nil))
	for _, tc := range []struct {
		name, host, cookie, want string
	}{
		{"attributed visit", "beeftv.app", cookie, "abc-123_X"},
		{"beeftv cn pixel cookie", "beeftv.cn", cookie, "abc-123_X"},
		{"beeftv cn captured cookie", "beeftv.cn", "%7B%22twclid%22%3A%22abc-123_X%22%7D", "abc-123_X"},
		{"other brand", "enterprise.beefapi.com", cookie, ""},
		{"preview", "beeftv.localhost", cookie, ""},
		{"no click", "beeftv.app", "", ""},
		{"malformed cookie", "beeftv.app", "%7Bbroken", ""},
		{"invalid click ID", "beeftv.app", "%7B%22twclid%22%3A%22bad%20id%22%7D", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "https://"+tc.host+"/api/user/register", nil)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: "_twclid", Value: tc.cookie})
			}
			require.Equal(t, tc.want, xAdsRegistrationClickID(req))
		})
	}
}

type xAdsTestTransport func(*http.Request) (*http.Response, error)

func (f xAdsTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestXAdsRegistrationPostsOnlyClickAttribution(t *testing.T) {
	var sent int
	client := &http.Client{Transport: xAdsTestTransport(func(req *http.Request) (*http.Response, error) {
		sent++
		require.Equal(t, "https://ads-api.x.com/12/measurement/conversions/rd7vb", req.URL.String())
		require.Equal(t, http.MethodPost, req.Method)
		require.Equal(t, "example-token", req.Header.Get("X-Pixel-Token"))
		require.Equal(t, "application/json", req.Header.Get("Content-Type"))
		var body any
		require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
		expected := `{"conversions":[{"event_id":"tw-rd7vb-rk843","conversion_time":"2026-11-25T01:02:03.456Z","identifiers":[{"twclid":"abc-123_X"}]}]}`
		actual, err := json.Marshal(body)
		require.NoError(t, err)
		require.JSONEq(t, expected, string(actual))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[]}`))}, nil
	})}
	at := time.Date(2026, time.November, 25, 9, 2, 3, 456789000, time.FixedZone("UTC+8", 8*3600))
	require.NoError(t, sendXAdsRegistration(client, "example-token", "abc-123_X", at))
	require.Equal(t, 1, sent)
}

func TestXAdsRegistrationReportsStatusWithoutLeakingResponse(t *testing.T) {
	client := &http.Client{Transport: xAdsTestTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader(`{"error":"example-token"}`))}, nil
	})}
	require.EqualError(t, sendXAdsRegistration(client, "example-token", "abc-123_X", time.Now()), "HTTP 401")
}

func TestXAdsRegistrationClientUsesOverseasProxyAndRejectsRedirects(t *testing.T) {
	t.Setenv("OVERSEAS_CONTROL_PROXY", "http://127.0.0.1:18080")
	client := xAdsConversionHTTPClient()
	require.Equal(t, xAdsConversionTimeout, client.Timeout)
	require.NotNil(t, client.CheckRedirect)
	require.ErrorIs(t, client.CheckRedirect(nil, nil), http.ErrUseLastResponse)
	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	req, err := http.NewRequest(http.MethodPost, xAdsRegistrationEndpoint, nil)
	require.NoError(t, err)
	proxyURL, err := transport.Proxy(req)
	require.NoError(t, err)
	require.NotNil(t, proxyURL)
	require.Equal(t, "http://127.0.0.1:18080", proxyURL.String())
}
