package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVoicePreviewRouteMiddlewareAllowlists(t *testing.T) {
	path := "/v1/audio/voice-previews/seed-audio/zh_female_cancan_uranus_bigtts.mp3"

	require.True(t, enterpriseVoicePreviewRoute(http.MethodGet, path))
	require.True(t, enterpriseVoicePreviewRoute(http.MethodHead, path))
	require.False(t, enterpriseVoicePreviewRoute(http.MethodPost, path))
	require.False(t, enterpriseVoicePreviewRoute(http.MethodGet, "/v1/audio/voice-previews/"))
	require.True(t, enterpriseHTTPRelayRoute(http.MethodGet, path))
	require.True(t, enterpriseHTTPRelayRoute(http.MethodHead, path))
	require.False(t, enterpriseHTTPRelayRoute(http.MethodPost, path))
	require.False(t, enterpriseHTTPRelayRoute(http.MethodGet, "/v1/audio/voice-previews/"))

	req := httptest.NewRequest(http.MethodGet, path, nil)
	require.False(t, shouldLimitRelayIngress(req))
	require.True(t, migrationReadOnlyAllowed(http.MethodGet, path))
}
