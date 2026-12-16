package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
)

func SetVideoRouter(router *gin.Engine) {
	upscale := router.Group("/v1/media-upscale", middleware.RouteTag("relay"))
	// Normalize clientOperationId before quota-aware auth can recognize a replay.
	upscale.POST("/tasks", middleware.FalUpscaleSubmission(), middleware.TokenAuth(), middleware.RelayUserConcurrencyLimit(), middleware.VideoSubmissionGuard(), middleware.Distribute(), controller.RelayTask)
	upscale.Use(middleware.TokenAuth())
	upscale.GET("/capabilities", controller.FalUpscaleCapabilities)
	upscale.POST("/estimate", middleware.Distribute(), controller.EstimateFalUpscale)
	upscale.GET("/tasks/:task_id", controller.GetFalUpscaleTask)
	upscale.POST("/tasks/:task_id/recover", controller.RecoverFalUpscaleTask)
	upscale.POST("/tasks/:task_id/cancel", controller.CancelFalUpscaleTask)
	upscale.GET("/tasks/:task_id/content", controller.FalUpscaleContent)

	th3d := router.Group("/v1/3d", middleware.RouteTag("relay"))
	th3d.Use(middleware.TokenAuth())
	th3d.POST("/tasks", middleware.TokenHub3DSubmission(), middleware.RelayUserConcurrencyLimit(), middleware.VideoSubmissionGuard(), middleware.Distribute(), controller.RelayTask)
	th3d.GET("/capabilities", controller.TokenHub3DCapabilities)
	th3d.GET("/tasks/:task_id", controller.GetTokenHub3DTask)
	th3d.GET("/tasks/:task_id/content", controller.TokenHub3DContent)

	subtitleErase := router.Group("/v1/video-subtitle-erase", middleware.RouteTag("relay"))
	subtitleErase.POST("/tasks", middleware.MPSSubtitleEraseSubmission(), middleware.TokenAuth(), middleware.RelayUserConcurrencyLimit(), middleware.VideoSubmissionGuard(), middleware.Distribute(), controller.RelayTask)
	subtitleErase.Use(middleware.TokenAuth())
	subtitleErase.GET("/capabilities", controller.MPSSubtitleEraseCapabilities)
	subtitleErase.POST("/estimate", middleware.MPSSubtitleEraseModelDefault(), middleware.Distribute(), controller.EstimateMPSSubtitleErase)
	subtitleErase.GET("/tasks/:task_id", controller.GetMPSSubtitleEraseTask)
	subtitleErase.POST("/tasks/:task_id/recover", controller.RecoverMPSSubtitleEraseTask)
	subtitleErase.POST("/tasks/:task_id/cancel", controller.CancelMPSSubtitleEraseTask)
	subtitleErase.GET("/tasks/:task_id/content", controller.MPSSubtitleEraseContent)
	subtitleErase.GET("/tasks/:task_id/subtitles", controller.MPSSubtitleEraseSubtitles)

	smartErase := router.Group("/v1/video-smart-erase", middleware.RouteTag("relay"))
	smartErase.POST("/tasks", middleware.MPSSubtitleEraseSubmission(), middleware.TokenAuth(), middleware.RelayUserConcurrencyLimit(), middleware.VideoSubmissionGuard(), middleware.Distribute(), controller.RelayTask)
	smartErase.Use(middleware.TokenAuth())
	smartErase.GET("/capabilities", controller.MPSSmartEraseCapabilities)
	smartErase.POST("/estimate", middleware.MPSSubtitleEraseModelDefault(), middleware.Distribute(), controller.EstimateMPSSubtitleErase)
	smartErase.GET("/tasks/:task_id", controller.GetMPSSmartEraseTask)
	smartErase.POST("/tasks/:task_id/recover", controller.RecoverMPSSmartEraseTask)
	smartErase.POST("/tasks/:task_id/cancel", controller.CancelMPSSubtitleEraseTask)
	smartErase.GET("/tasks/:task_id/content", controller.MPSSubtitleEraseContent)
	smartErase.GET("/tasks/:task_id/subtitles", controller.MPSSubtitleEraseSubtitles)
	// Video proxy: accepts either session auth (dashboard) or token auth (API clients)
	videoProxyRouter := router.Group("/v1")
	videoProxyRouter.Use(middleware.RouteTag("relay"))
	videoProxyRouter.Use(middleware.TokenOrUserAuth())
	{
		videoProxyRouter.GET("/videos/:task_id/content", controller.VideoProxy)
	}

	videoV1Router := router.Group("/v1")
	videoV1Router.Use(middleware.RouteTag("relay"))
	videoV1Router.Use(middleware.TokenAuth(), middleware.RelayUserConcurrencyLimit(), middleware.VideoSubmissionGuard(), middleware.Distribute())
	{
		videoV1Router.POST("/video/generations", middleware.VideoBatchEntry(), controller.RelayTask)
		videoV1Router.GET("/video/generations/:task_id", controller.RelayTaskFetch)
		videoV1Router.POST("/videos/generations", middleware.VideoBatchEntry(), controller.RelayTask)
		videoV1Router.POST("/videos/edits", middleware.VideoBatchEntry(), controller.RelayTask)
		videoV1Router.POST("/videos/:video_id/remix", middleware.VideoBatchEntry(), controller.RelayTask)
	}

	// List/delete operate on caller-owned local tasks and must not redistribute a channel.
	videoLifecycleRouter := router.Group("/v1")
	videoLifecycleRouter.Use(middleware.RouteTag("relay"))
	videoLifecycleRouter.Use(middleware.TokenAuth())
	{
		videoLifecycleRouter.GET("/videos", controller.ListVideos)
		videoLifecycleRouter.DELETE("/videos/:task_id", controller.DeleteVideo)
		// Batch reads own no channel and start no generation, so they use the same
		// caller-owned read group as the task list.
		videoLifecycleRouter.GET("/video/batches/:batch_id", controller.GetVideoBatch)
	}

	// Temporary Seedance reference uploads never create a generation or touch
	// wallets. They stay off Distribute and the 100 MB artifact workspace.
	videoReferenceUploadRouter := router.Group("/v1")
	videoReferenceUploadRouter.Use(middleware.RouteTag("relay"))
	videoReferenceUploadRouter.Use(middleware.TokenAuth())
	{
		videoReferenceUploadRouter.POST("/video-references/uploads", middleware.BlockExternalAPIWhenGloballyDisabled(), middleware.MediaReferenceUploadEligibility(), controller.CreateVideoReferenceUpload)
		videoReferenceUploadRouter.POST("/video-references/uploads/complete", middleware.BlockExternalAPIWhenGloballyDisabled(), middleware.MediaReferenceUploadEligibility(), controller.CompleteVideoReferenceUpload)
		videoReferenceUploadRouter.POST("/video-references/uploads/resume", middleware.BlockExternalAPIWhenGloballyDisabled(), middleware.MediaReferenceUploadEligibility(), controller.ResumeVideoReferenceUpload)
		videoReferenceUploadRouter.POST("/video-references/uploads/abort", controller.AbortVideoReferenceUpload)
	}
	// openai compatible API video routes
	// docs: https://platform.openai.com/docs/api-reference/videos/create
	{
		videoV1Router.POST("/videos", middleware.VideoBatchEntry(), controller.RelayTask)
		videoV1Router.GET("/videos/:task_id", controller.RelayTaskFetch)
	}

	klingV1Router := router.Group("/kling/v1")
	klingV1Router.Use(middleware.RouteTag("relay"))
	klingV1Router.Use(middleware.KlingRequestConvert(), middleware.TokenAuth(), middleware.RelayUserConcurrencyLimit(), middleware.Distribute())
	{
		klingV1Router.POST("/videos/text2video", controller.RelayTask)
		klingV1Router.POST("/videos/image2video", controller.RelayTask)
		klingV1Router.GET("/videos/text2video/:task_id", controller.RelayTaskFetch)
		klingV1Router.GET("/videos/image2video/:task_id", controller.RelayTaskFetch)
	}

	// Jimeng official API routes - direct mapping to official API format
	jimengOfficialGroup := router.Group("jimeng")
	jimengOfficialGroup.Use(middleware.RouteTag("relay"))
	jimengOfficialGroup.Use(middleware.JimengRequestConvert(), middleware.TokenAuth(), middleware.RelayUserConcurrencyLimit(), middleware.Distribute())
	{
		// Maps to: /?Action=CVSync2AsyncSubmitTask&Version=2022-08-31 and /?Action=CVSync2AsyncGetResult&Version=2022-08-31
		jimengOfficialGroup.POST("/", controller.RelayTask)
	}
}
