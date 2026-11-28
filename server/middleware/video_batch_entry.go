package middleware

import (
	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
)

// VideoBatchEntry marks one OpenAI-compatible video create route so the relay
// applies the request-count contract (n) before pricing and pre-charge. Only
// the create routes are marked: Kling/Jimeng/Suno dedicated protocols and the
// single-video read routes keep their current behavior.
func VideoBatchEntry() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(string(constant.ContextKeyVideoBatchEntry), true)
		c.Next()
	}
}
