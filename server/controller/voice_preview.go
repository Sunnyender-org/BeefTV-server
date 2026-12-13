package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// RedirectVoicePreview issues an unauthenticated 302 redirect from a stable
// public /v1/audio/voice-previews/:family/:filename URL to a short-lived signed
// COS/CDN download URL so clients stream pre-generated MP3 samples directly
// from object storage without routing media bytes through the API process.
func RedirectVoicePreview(c *gin.Context) {
	family := c.Param("family")
	filename := c.Param("filename")
	signedURL, err := service.SignVoicePreviewURL(c.Request.Context(), family, filename)
	if err != nil {
		if errors.Is(err, service.ErrVoicePreviewNotFound) {
			c.JSON(http.StatusNotFound, gin.H{
				"error": gin.H{
					"message": "voice preview not found",
					"type":    "invalid_request_error",
					"code":    "voice_preview_not_found",
				},
			})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": gin.H{
				"message": "voice preview temporarily unavailable",
				"type":    "server_error",
				"code":    "voice_preview_unavailable",
			},
		})
		return
	}
	c.Header("Cache-Control", "public, max-age=300")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Redirect(http.StatusFound, signedURL)
}
