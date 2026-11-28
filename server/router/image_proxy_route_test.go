package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relay/channel/gpt_image"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestImageProxyHandlerServesV1BytesAndRedirectsV2(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/v1/images/proxy", imageProxyHandler)

	body := []byte("v1-image-bytes")
	v1Token, err := gpt_image.CacheImage(body, "image/png")
	require.NoError(t, err)
	require.False(t, service.LooksLikeV2ImageProxyToken(v1Token))

	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/images/proxy?t="+v1Token, nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, body, recorder.Body.Bytes())
	require.Equal(t, "image/png", recorder.Header().Get("Content-Type"))

	keyring, err := service.NewDeliveryKeyringForTest(bytesRepeat(0x1b, 32), nil)
	require.NoError(t, err)
	store := service.NewInMemoryObjectStore()
	restore := service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode:            service.ImageDeliveryModeR2Redirect,
		Store:           store,
		Keyring:         keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		Now:             func() time.Time { return time.Unix(1_900_000_000, 0).UTC() },
		WorkerTTL:       time.Minute,
	}))
	t.Cleanup(restore)

	v2Token, err := gpt_image.CacheImage([]byte("v2-image-bytes"), "image/png")
	require.NoError(t, err)
	require.True(t, service.LooksLikeV2ImageProxyToken(v2Token))
	redirectRecorder := httptest.NewRecorder()
	engine.ServeHTTP(redirectRecorder, httptest.NewRequest(http.MethodGet, "/v1/images/proxy?t="+v2Token, nil))
	require.Equal(t, http.StatusFound, redirectRecorder.Code)
	location := redirectRecorder.Header().Get("Location")
	require.True(t, strings.HasPrefix(location, "https://images.example.invalid/o/"))
	require.NotContains(t, location, "v2-image-bytes")
	require.NotContains(t, redirectRecorder.Body.String(), "v2-image-bytes")
	require.NotContains(t, location, "transient/")

	expiredRecorder := httptest.NewRecorder()
	engine.ServeHTTP(expiredRecorder, httptest.NewRequest(http.MethodGet, "/v1/images/proxy?t=v2.aaaa.k1.bbbb", nil))
	require.Equal(t, http.StatusNotFound, expiredRecorder.Code)
	require.NotContains(t, expiredRecorder.Body.String(), "transient/")
}

func bytesRepeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}
