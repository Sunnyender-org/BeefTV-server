package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func SetDashboardRouter(router *gin.Engine) {
	// BeefTV desktop top-up and membership polling endpoints use dedicated per-user
	// limiters after TokenAuth so status/reconcile polling never consumes the shared
	// per-IP GlobalAPIRateLimit budget behind corporate/carrier NAT.
	desktopPollRouter := router.Group("/")
	desktopPollRouter.Use(middleware.RouteTag("old_api"))
	desktopPollRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	desktopPollRouter.Use(middleware.CORS())
	desktopPollRouter.Use(middleware.TokenAuth())
	desktopPollRouter.GET("/v1/beeftv/topup/status", middleware.DesktopTopUpStatusRateLimit(), controller.GetBeefTVTopUpStatus)
	desktopPollRouter.POST("/v1/beeftv/topup/reconcile", middleware.BeefTVDesktopReconcileRateLimit(), controller.ReconcileBeefTVTopUp)
	desktopPollRouter.GET("/v1/beeftv/membership/orders/status", middleware.DesktopTopUpStatusRateLimit(), controller.GetDesktopBeefTVMembershipOrderStatus)
	desktopPollRouter.POST("/v1/beeftv/membership/orders/reconcile", middleware.EpayReconcileRateLimit(), controller.ReconcileDesktopBeefTVMembershipOrder)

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
		apiRouter.GET("/v1/beeftv/account/activity", controller.GetBeefTVAccountActivity)
		apiRouter.POST("/v1/beeftv/topup/checkout", middleware.CriticalRateLimit(), controller.CreateBeefTVTopUpCheckout)
		apiRouter.GET("/v1/beeftv/membership", controller.GetDesktopBeefTVMembership)
		apiRouter.POST("/v1/beeftv/membership/orders/checkout", middleware.AuthenticatedCriticalRateLimit(), controller.CreateDesktopBeefTVMembershipCheckout)
	}

	syncRouter := router.Group("/v1/beeftv/sync")
	syncRouter.Use(middleware.RouteTag("old_api"))
	syncRouter.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	syncRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	syncRouter.Use(middleware.CORS())
	syncRouter.Use(middleware.BeefTVCloudSyncIngressRateLimit())
	syncRouter.Use(middleware.TokenAuth())
	syncRouter.Use(middleware.RequireBeefTVSite())
	{
		syncRouter.GET("/status", middleware.BeefTVCloudSyncReadRateLimit(), controller.GetCloudSyncStatus)
		syncRouter.POST("/blobs/presign-upload", middleware.BeefTVCloudSyncWriteRateLimit(), controller.PresignCloudSyncBlobUpload)
		syncRouter.POST("/blobs/confirm", middleware.BeefTVCloudSyncWriteRateLimit(), controller.ConfirmCloudSyncBlobs)
		syncRouter.POST("/blobs/import", middleware.BeefTVCloudSyncWriteRateLimit(), controller.ImportCloudSyncBlob)
		syncRouter.POST("/blobs/presign-download", middleware.BeefTVCloudSyncReadRateLimit(), controller.PresignCloudSyncBlobDownload)
		syncRouter.GET("/canvases", middleware.BeefTVCloudSyncReadRateLimit(), controller.ListCloudSyncCanvases)
		syncRouter.GET("/canvases/:canvas_id", middleware.BeefTVCloudSyncReadRateLimit(), controller.GetCloudSyncCanvas)
		syncRouter.PUT("/canvases/:canvas_id", middleware.BeefTVCloudSyncWriteRateLimit(), controller.PutCloudSyncCanvas)
		syncRouter.DELETE("/canvases/:canvas_id", middleware.BeefTVCloudSyncWriteRateLimit(), controller.DeleteCloudSyncCanvas)
		syncRouter.GET("/canvases/:canvas_id/revisions", middleware.BeefTVCloudSyncReadRateLimit(), controller.ListCloudSyncCanvasRevisions)
		syncRouter.GET("/canvases/:canvas_id/revisions/:rev", middleware.BeefTVCloudSyncReadRateLimit(), controller.GetCloudSyncCanvasRevision)
		syncRouter.GET("/canvases/:canvas_id/sessions", middleware.BeefTVCloudSyncReadRateLimit(), controller.ListCloudSyncCanvasSessions)
		syncRouter.PUT("/canvases/:canvas_id/sessions/:session_id", middleware.BeefTVCloudSyncWriteRateLimit(), controller.PutCloudSyncCanvasSession)
		syncRouter.DELETE("/canvases/:canvas_id/sessions/:session_id", middleware.BeefTVCloudSyncWriteRateLimit(), controller.DeleteCloudSyncCanvasSession)
		syncRouter.GET("/preferences", middleware.BeefTVCloudSyncReadRateLimit(), controller.GetCloudSyncPreferences)
		syncRouter.PUT("/preferences", middleware.BeefTVCloudSyncWriteRateLimit(), controller.PutCloudSyncPreferences)
		syncRouter.POST("/trash/purge", middleware.BeefTVCloudSyncWriteRateLimit(), controller.PurgeCloudSyncTrash)
	}

	mediaRouter := router.Group("/v1/beeftv/media")
	mediaRouter.Use(middleware.RouteTag("old_api"))
	mediaRouter.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	mediaRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	mediaRouter.Use(middleware.CORS())
	mediaRouter.Use(middleware.BeefTVCloudSyncIngressRateLimit())
	mediaRouter.Use(middleware.TokenAuth())
	// MPS overage billing still settles against Enterprise CNY wallet only;
	// keep mediaRouter Enterprise-only until USD MPS pricing is wired.
	mediaRouter.Use(middleware.RequireEnterpriseSite())
	{
		mediaRouter.POST("/compose", middleware.BeefTVCloudSyncWriteRateLimit(), controller.CreateBeefTVMediaComposeJob)
		mediaRouter.POST("/edit", middleware.BeefTVCloudSyncWriteRateLimit(), controller.CreateBeefTVMediaEditJob)
		mediaRouter.POST("/transcribe", middleware.BeefTVCloudSyncWriteRateLimit(), controller.CreateBeefTVMediaTranscribeJob)
		mediaRouter.GET("/jobs/:job_id", middleware.BeefTVCloudSyncReadRateLimit(), controller.GetBeefTVMediaJob)
		mediaRouter.GET("/quota", middleware.BeefTVCloudSyncReadRateLimit(), controller.GetBeefTVMediaQuota)
	}

	voiceRouter := router.Group("/v1/beeftv/realtime/voice")
	voiceRouter.Use(middleware.RouteTag("old_api"))
	voiceRouter.Use(middleware.DisableCache())
	voiceRouter.Use(middleware.CORS())
	voiceRouter.Use(middleware.TokenAuth())
	// Realtime voice handlers call loadBeefTVConnection (Enterprise-only).
	voiceRouter.Use(middleware.RequireEnterpriseSite())
	{
		voiceRouter.GET("/status", controller.GetDesktopRealtimeVoiceStatus)
		voiceRouter.POST("/token", middleware.RealtimeVoiceMintRateLimit(), controller.CreateDesktopRealtimeVoiceToken)
	}

	sandboxRouter := router.Group("/v1/beeftv/sandbox")
	sandboxRouter.Use(middleware.RouteTag("old_api"))
	sandboxRouter.Use(middleware.DisableCache())
	sandboxRouter.Use(middleware.CORS())
	sandboxRouter.Use(middleware.BeefTVCloudSyncIngressRateLimit())
	sandboxRouter.Use(middleware.TokenAuth())
	sandboxRouter.Use(middleware.RequireBeefTVSite())
	{
		sandboxRouter.POST("/skill-script/run", middleware.BeefTVCloudSyncWriteRateLimit(), controller.RunBeefTVSkillScriptInSandbox)
	}
}
