package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func SetDashboardRouter(router *gin.Engine) {
	// BeefTV desktop top-up polling endpoints use dedicated per-user limiters
	// after TokenAuth so status/reconcile polling never consumes the shared
	// per-IP GlobalAPIRateLimit budget behind corporate/carrier NAT.
	desktopPollRouter := router.Group("/")
	desktopPollRouter.Use(middleware.RouteTag("old_api"))
	desktopPollRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	desktopPollRouter.Use(middleware.CORS())
	desktopPollRouter.Use(middleware.TokenAuth())
	desktopPollRouter.GET("/v1/beeftv/topup/status", middleware.DesktopTopUpStatusRateLimit(), controller.GetBeefTVTopUpStatus)
	desktopPollRouter.POST("/v1/beeftv/topup/reconcile", middleware.BeefTVDesktopReconcileRateLimit(), controller.ReconcileBeefTVTopUp)

	apiRouter := router.Group("/")
	apiRouter.Use(middleware.RouteTag("old_api"))
	apiRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	apiRouter.Use(middleware.GlobalAPIRateLimit())
	apiRouter.Use(middleware.CORS())
	apiRouter.Use(middleware.TokenAuth())
	{
		apiRouter.GET("/dashboard/billing/subscription", controller.GetSubscription)
		apiRouter.GET("/v1/dashboard/billing/subscription", controller.GetSubscription)
		apiRouter.GET("/dashboard/billing/usage", controller.GetUsage)
		apiRouter.GET("/v1/dashboard/billing/usage", controller.GetUsage)
		apiRouter.GET("/v1/beeftv/connection", controller.GetBeefTVConnection)
		apiRouter.DELETE("/v1/beeftv/connection", controller.RevokeBeefTVConnection)
		apiRouter.GET("/v1/beeftv/topup/info", controller.GetBeefTVTopUpInfo)
		apiRouter.POST("/v1/beeftv/topup/checkout", middleware.CriticalRateLimit(), controller.CreateBeefTVTopUpCheckout)
	}
}
