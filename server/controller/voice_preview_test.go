package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRedirectVoicePreview(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/v1/audio/voice-previews/:family/:filename", RedirectVoicePreview)
	r.HEAD("/v1/audio/voice-previews/:family/:filename", RedirectVoicePreview)

	t.Run("unknown voice returns 404 without touching storage", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/audio/voice-previews/seed-audio/auto.mp3", nil)
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("allowlisted voice redirects 302 for GET and HEAD with safe cache headers", func(t *testing.T) {
		restore := service.SetVoicePreviewSignerForTest(func(_ context.Context, objectKey string, _ time.Duration) (string, error) {
			return "https://beeftv-prod.cos.ap-guangzhou.myqcloud.com/" + objectKey + "?X-Amz-Signature=test", nil
		})
		defer restore()

		for _, method := range []string{http.MethodGet, http.MethodHead} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(method, "/v1/audio/voice-previews/qwen3-tts/ryan.mp3", nil)
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusFound, w.Code, "method=%s", method)
			require.Equal(t,
				"https://beeftv-prod.cos.ap-guangzhou.myqcloud.com/static/voice-previews/v1/qwen3-tts/ryan.mp3?X-Amz-Signature=test",
				w.Header().Get("Location"),
			)
			require.Equal(t, "public, max-age=300", w.Header().Get("Cache-Control"))
			require.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
			require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
		}
	})
}
