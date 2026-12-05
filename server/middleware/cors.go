package middleware

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
)

func CORS() gin.HandlerFunc {
	config := cors.DefaultConfig()
	config.AllowAllOrigins = true
	config.AllowCredentials = true
	config.AllowMethods = []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"}
	config.AllowHeaders = []string{"*"}
	config.ExposeHeaders = []string{
		"ETag",
		"Retry-After",
		"Idempotency-Replayed",
		constant.MediaProtocolHeader,
		constant.DirectImageDeliveryHeader,
		constant.DirectVideoDeliveryHeader,
		"X-BeefTV-Catalog-ETag",
		"X-BeefTV-Catalog-Pricing",
		"X-Image-Submission-Protocol",
		"X-Image-Request-Id",
		"x-should-retry",
		"X-RateLimit-Policy",
		"X-BeefAPI-Risk-Warning",
		"X-BeefAPI-Risk-Signal",
		"X-BeefAPI-Risk-Categories",
		"X-BeefAPI-Risk-Category-Labels",
		"X-BeefAPI-Risk-Request-Id",
	}
	return cors.New(config)
}

func PoweredBy() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-New-Api-Version", common.Version)
		c.Header("X-New-Api-Commit", common.BuildCommit)
		c.Header("X-New-Api-Build-Source", common.BuildSource)
		c.Next()
	}
}
