package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func SetPublicDiscoveryRouter(router *gin.Engine) {
	publicRouter := router.Group("/")
	publicRouter.Use(middleware.RouteTag("web"))
	publicRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	publicRouter.Use(middleware.GlobalAPIRateLimit())
	// This exact route is registered before the web router's middleware, so the
	// global-host branch must live here rather than in englishPublicPagesMiddleware.
	publicRouter.GET(sharedPricingJSONPath, servePublicPricingJSON)
	publicRouter.GET("/model-prices-sitemap.xml", controller.GetPublicModelPriceSitemap)
	publicRouter.HEAD("/model-prices-sitemap.xml", controller.GetPublicModelPriceSitemap)
	publicRouter.GET("/answers", controller.GetPublicAnswerIndex)
	publicRouter.HEAD("/answers", controller.GetPublicAnswerIndex)
	publicRouter.GET("/answers.md", controller.GetPublicAnswerIndex)
	publicRouter.HEAD("/answers.md", controller.GetPublicAnswerIndex)
	publicRouter.GET("/answers.json", controller.GetPublicAnswerIndexJSON)
	publicRouter.HEAD("/answers.json", controller.GetPublicAnswerIndexJSON)
	publicRouter.GET("/answers/:slug/go/:target", controller.RedirectPublicAnswerCTA)
	publicRouter.GET("/answers/:slug", controller.GetPublicAnswer)
	publicRouter.HEAD("/answers/:slug", controller.GetPublicAnswer)
	publicRouter.GET("/.well-known/ai-plugin.json", controller.GetPublicAiPluginManifest)
	publicRouter.GET("/.well-known/api-catalog", controller.GetPublicAPICatalog)
	publicRouter.HEAD("/.well-known/api-catalog", controller.GetPublicAPICatalog)
	publicRouter.GET("/.well-known/mcp/server-card.json", controller.GetPublicMCPServerCard)
	publicRouter.GET("/mcp/server-card", controller.GetPublicMCPServerCard)
	publicRouter.Any("/mcp", gin.WrapH(controller.NewPublicMCPHandler()))
}
