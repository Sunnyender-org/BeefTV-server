package router

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/gpt_image"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// imageProxyHandler serves cached images from BOTH the gpt_image (59) and
// chatgpt_web (58) channels via a single /v1/images/proxy endpoint.
//
// Routing is signature-based: each channel HMACs tokens with its own
// package-specific key prefix, so a token only verifies in one of the two.
// We try gpt_image first (newest channel, expected to dominate traffic post-
// migration); on signature mismatch fall through to chatgpt_web. Any non-
// signature error from gpt_image (token expired, Redis transient failure,
// store returned malformed bytes, etc.) is surfaced verbatim — falling
// through on non-signature errors would mask real problems behind a 404
// from the wrong channel and make on-call debugging miserable.
func imageProxyHandler(c *gin.Context) {
	token := strings.TrimSpace(c.Query("t"))
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "missing token", "type": "invalid_request_error"}})
		return
	}

	if service.LooksLikeV2ImageProxyToken(token) {
		location, err := service.RedirectImageProxyToken(token)
		if err != nil || location == "" {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "invalid token", "type": "invalid_request_error"}})
			return
		}
		c.Header("Cache-Control", "private, max-age=60")
		c.Redirect(http.StatusFound, location)
		return
	}

	body, contentType, err := gpt_image.LookupImage(token)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": err.Error(), "type": "invalid_request_error"}})
		return
	}
	if contentType == "" {
		contentType = "image/png"
	}
	c.Writer.Header().Set("Content-Type", contentType)
	c.Writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	c.Writer.Header().Set("X-Content-Type-Options", "nosniff")
	if strings.EqualFold(strings.TrimSpace(strings.Split(contentType, ";")[0]), "image/svg+xml") {
		c.Writer.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	}
	// Images are immutable for their lifetime; cache aggressively in the
	// browser so repeated playground scroll / expand doesn't re-hit us.
	c.Writer.Header().Set("Cache-Control", "private, max-age=1800")
	c.Writer.WriteHeader(http.StatusOK)
	_, _ = c.Writer.Write(body)
}

func markCodexResponsesWebSocketIngress(c *gin.Context) {
	c.Set(string(constant.ContextKeyCodexResponsesWebSocketIngress), true)
	c.Next()
}

func SetRelayRouter(router *gin.Engine) {
	router.Use(middleware.CORS())
	// Read-only accounting does not consume model-generation concurrency slots.
	usage := router.Group("/v1/usage", middleware.UsageQueryIngressRateLimit(), middleware.DisableCache(), middleware.KeyUsageTokenAuth(), middleware.UsageQueryRateLimit())
	usage.GET("", controller.GetKeyUsage)
	usage.GET("/requests", controller.GetKeyUsageRequests)

	balance := router.Group("/v1/balance", middleware.UsageQueryIngressRateLimit(), middleware.DisableCache(), middleware.KeyUsageTokenAuth(), middleware.UsageQueryRateLimit())
	balance.GET("", controller.GetKeyBalance)

	// Apply the configurable model-API ingress guard before request-body
	// decompression and relay authentication. The middleware is path-scoped and
	// deliberately bypasses web/static/admin traffic and the signed image proxy.
	router.Use(middleware.RelayIngressLimit())
	router.Use(middleware.DecompressRequestMiddleware())
	router.Use(middleware.BodyStorageCleanup()) // 清理请求体存储
	router.Use(middleware.StatsMiddleware())

	// Image proxy — HMAC-signed URL served without auth so playground
	// <img src> can load cached images from gpt_image (59) and chatgpt_web
	// (58) channels. The handler tries each lookup in turn until one
	// verifies; see imageProxyHandler comment for the routing rules.
	router.GET("/v1/images/proxy", imageProxyHandler)
	router.GET("/v1/audio/voice-previews/:family/:filename", controller.RedirectVoicePreview)
	router.HEAD("/v1/audio/voice-previews/:family/:filename", controller.RedirectVoicePreview)
	// https://platform.openai.com/docs/api-reference/introduction
	//
	// /v1/models 走"软鉴权"：列表 GET 在完全没带任何鉴权头时返回平台公开
	// 模型列表（用于 Hermes / 第三方客户端裸探测端点合法性），有 token 才
	// 走精确的 ListModels（按 token 分组返回）。这条 fallback 不影响安全
	// 边界——返回的只是平台已 enabled 的模型名，与首页 / pricing 页公开
	// 信息一致。/v1/models/:model（具体 model 详情）保留强鉴权，避免被
	// 拿来枚举具体模型的元数据。
	router.GET("/v1/video-models", middleware.TokenAuth(), controller.ListVideoModels)
	pricingRouter := router.Group("/v1/pricing")
	pricingRouter.Use(middleware.RouteTag("relay"))
	pricingRouter.Use(middleware.TokenAuth())
	{
		pricingRouter.POST("/estimate", controller.EstimatePricing)
	}
	modelsRouter := router.Group("/v1/models")
	modelsRouter.Use(middleware.RouteTag("relay"))
	{
		modelsRouter.GET("", func(c *gin.Context) {
			c.Header("X-Image-Submission-Protocol", "idempotency-key-v1")
			c.Header(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
			// 任意一个鉴权头存在就走 TokenAuth 严格路径
			hasAuth := strings.TrimSpace(c.GetHeader("Authorization")) != "" ||
				strings.TrimSpace(c.GetHeader("x-api-key")) != "" ||
				strings.TrimSpace(c.GetHeader("x-goog-api-key")) != "" ||
				strings.TrimSpace(c.Query("key")) != ""
			if !hasAuth {
				controller.ListPublicModels(c)
				return
			}
			middleware.TokenAuth()(c)
			if c.IsAborted() {
				return
			}
			switch {
			case c.GetHeader("x-api-key") != "" && c.GetHeader("anthropic-version") != "":
				controller.ListModels(c, constant.ChannelTypeAnthropic)
			case c.GetHeader("x-goog-api-key") != "" || c.Query("key") != "": // 单独的适配
				controller.ListModels(c, constant.ChannelTypeGemini)
			default:
				controller.ListModels(c, constant.ChannelTypeOpenAI)
			}
		})

		// /:model 详情仍强制鉴权——不暴露给匿名探测，避免被用来批量
		// scrape 平台模型元数据
		retrieveGroup := modelsRouter.Group("")
		retrieveGroup.Use(middleware.TokenAuth())
		retrieveGroup.GET("/:model", func(c *gin.Context) {
			switch {
			case c.GetHeader("x-api-key") != "" && c.GetHeader("anthropic-version") != "":
				controller.RetrieveModel(c, constant.ChannelTypeAnthropic)
			case c.GetHeader("x-goog-api-key") != "" || c.Query("key") != "":
				controller.RetrieveModel(c, constant.ChannelTypeGemini)
			default:
				controller.RetrieveModel(c, constant.ChannelTypeOpenAI)
			}
		})
	}

	geminiRouter := router.Group("/v1beta/models")
	geminiRouter.Use(middleware.RouteTag("relay"))
	geminiRouter.Use(middleware.TokenAuth())
	{
		geminiRouter.GET("", func(c *gin.Context) {
			controller.ListModels(c, constant.ChannelTypeGemini)
		})
		geminiRouter.GET("/:model", func(c *gin.Context) {
			controller.RetrieveModel(c, constant.ChannelTypeGemini)
		})
	}

	geminiCompatibleRouter := router.Group("/v1beta/openai/models")
	geminiCompatibleRouter.Use(middleware.RouteTag("relay"))
	geminiCompatibleRouter.Use(middleware.TokenAuth())
	{
		geminiCompatibleRouter.GET("", func(c *gin.Context) {
			controller.ListModels(c, constant.ChannelTypeOpenAI)
		})
	}

	playgroundRouter := router.Group("/pg")
	playgroundRouter.Use(middleware.RouteTag("relay"))
	playgroundRouter.Use(middleware.SystemPerformanceCheck())
	playgroundRouter.Use(middleware.UserAuth(), middleware.RelayUserConcurrencyLimit(), middleware.Distribute())
	{
		playgroundRouter.POST("/chat/completions", controller.Playground)
		playgroundRouter.POST("/images/generations", controller.Playground)
	}

	// Phase 2.5 web search: V2 ChatPlayground 联网 tool 回灌入口。
	// 走 SearXNG 自建（SEARXNG_URL env）+ Go readability 抓全文。
	// 注：单独 group 不挂 Distribute()——本 endpoint 无 upstream channel，
	// body 也没有 model 字段，挂 Distribute 会被 reject。仅保留 UserAuth +
	// Performance gate 跟 chat/images 同安全级别。
	playgroundExtRouter := router.Group("/pg")
	playgroundExtRouter.Use(middleware.RouteTag("relay"))
	playgroundExtRouter.Use(middleware.SystemPerformanceCheck())
	playgroundExtRouter.Use(middleware.UserAuth())
	{
		playgroundExtRouter.POST("/web_search", controller.PlaygroundWebSearch)
	}
	relayV1Router := router.Group("/v1")
	relayV1Router.Use(middleware.RouteTag("relay"))
	relayV1Router.Use(middleware.SystemPerformanceCheck())
	relayV1Router.Use(middleware.TokenAuth())
	relayV1Router.Use(middleware.RelayUserConcurrencyLimit())
	relayV1Router.Use(middleware.ModelRequestRateLimit())
	{
		// Standalone managed web search & fetch tools (/v1/tools/search, /v1/tools/fetch).
		// Mounted outside Distribute() because tool payloads do not carry a model field.
		toolsRouter := relayV1Router.Group("/tools")
		toolsRouter.Use(middleware.BlockExternalAPIWhenGloballyDisabled())
		toolsRouter.POST("/search", controller.ToolWebSearch)
		toolsRouter.POST("/fetch", controller.ToolWebFetch)

		// Read-only Kling official preset catalogs (owned_by == "kling" only).
		klingPresetsRouter := relayV1Router.Group("/kling/presets")
		klingPresetsRouter.Use(middleware.BlockExternalAPIWhenGloballyDisabled())
		klingPresetsRouter.GET("/elements", controller.ListKlingPresetElements)
		klingPresetsRouter.GET("/voices", controller.ListKlingPresetVoices)
	}
	{
		// WebSocket 路由（统一到 Relay）
		wsRouter := relayV1Router.Group("")
		wsRouter.Use(middleware.Distribute())
		wsRouter.GET("/realtime", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIRealtime)
		})
	}
	{
		//http router
		httpRouter := relayV1Router.Group("")
		httpRouter.Use(middleware.ImageSubmissionGuard(), middleware.Distribute())

		// claude related routes
		httpRouter.POST("/messages/count_tokens", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatClaude)
		})
		httpRouter.POST("/messages", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatClaude)
		})

		// chat related routes
		httpRouter.POST("/completions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})
		httpRouter.POST("/chat/completions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})

		// response related routes
		httpRouter.POST("/responses", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIResponses)
		})
		httpRouter.POST("/responses/compact", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIResponsesCompaction)
		})
		httpRouter.POST("/alpha/search", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIWebSearch)
		})

		// image related routes
		httpRouter.POST("/edits", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIImage)
		})
		httpRouter.POST("/images/generations", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIImage)
		})
		httpRouter.POST("/images/edits", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIImage)
		})
		// Async image-job submit endpoints go through Distribute() like the
		// sync /images/edits POST above — channel resolution + slot acquire.
		httpRouter.POST("/images/edits/jobs", controller.SubmitImageEditJob)
		httpRouter.POST("/images/generations/jobs", controller.SubmitImageGenerationJob)

		// embedding related routes
		httpRouter.POST("/embeddings", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatEmbedding)
		})

		// audio related routes
		httpRouter.POST("/audio/transcriptions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAudio)
		})
		httpRouter.POST("/audio/translations", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAudio)
		})
		httpRouter.POST("/audio/speech", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAudio)
		})

		// rerank related routes
		httpRouter.POST("/rerank", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatRerank)
		})

		// gemini relay routes
		httpRouter.POST("/engines/:model/embeddings", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatGemini)
		})
		httpRouter.POST("/models/*path", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatGemini)
		})

		// other relay routes
		httpRouter.POST("/moderations", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})

		// not implemented
		httpRouter.POST("/images/variations", controller.RelayNotImplemented)
		httpRouter.GET("/files", controller.RelayNotImplemented)
		httpRouter.POST("/files", controller.RelayNotImplemented)
		httpRouter.DELETE("/files/:id", controller.RelayNotImplemented)
		httpRouter.GET("/files/:id", controller.RelayNotImplemented)
		httpRouter.GET("/files/:id/content", controller.RelayNotImplemented)
		httpRouter.POST("/fine-tunes", controller.RelayNotImplemented)
		httpRouter.GET("/fine-tunes", controller.RelayNotImplemented)
		httpRouter.GET("/fine-tunes/:id", controller.RelayNotImplemented)
		httpRouter.POST("/fine-tunes/:id/cancel", controller.RelayNotImplemented)
		httpRouter.GET("/fine-tunes/:id/events", controller.RelayNotImplemented)
		httpRouter.DELETE("/models/:model", controller.RelayNotImplemented)
	}

	// Managed media reuses each media kind's existing claim and relay.
	// Managed image tasks execute through a bounded detached dispatcher so sync
	// image upstreams can safely transition to async 202 polling without holding
	// client HTTP connections past edge timeouts.
	managedImageDispatcher := service.NewManagedImageAsyncDispatcher(
		middleware.MediaTaskRelayInput(),
		middleware.Distribute(),
		func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIImage)
		},
	)
	mediaRouter := router.Group("/v1/media", middleware.RouteTag("relay"))
	mediaRouter.POST("/tasks", middleware.MediaTaskEnvelope(), middleware.SystemPerformanceCheck(), middleware.TokenAuth(), middleware.RelayUserConcurrencyLimit(), middleware.ModelRequestRateLimit(), middleware.MediaTaskSubmissionGuard(managedImageDispatcher), middleware.MediaTaskRelayInput(), middleware.Distribute(), func(c *gin.Context) {
		switch c.GetString(service.MediaTaskTypeContextKey) {
		case "video", "upscale", "audio":
			controller.RelayTask(c)
			return
		}
		controller.Relay(c, types.RelayFormatOpenAIImage)
	})
	mediaRouter.GET("/tasks/*task_ref", middleware.TokenAuth(), controller.GetMediaTask)
	mediaRouter.POST("/tasks/*task_ref", middleware.TokenAuth(), controller.CancelMediaTask)
	mediaRouter.GET("/refs/*ref", controller.RejectPublicMediaReference)
	mediaRouter.HEAD("/refs/*ref", controller.RejectPublicMediaReference)
	mediaRouter.POST("/uploads", middleware.TokenAuth(), middleware.BlockExternalAPIWhenGloballyDisabled(), middleware.MediaReferenceUploadEligibility(), controller.CreateVideoReferenceUpload)
	mediaRouter.POST("/uploads/complete", middleware.TokenAuth(), middleware.BlockExternalAPIWhenGloballyDisabled(), middleware.MediaReferenceUploadEligibility(), controller.CompleteVideoReferenceUpload)
	mediaRouter.POST("/uploads/resume", middleware.TokenAuth(), middleware.BlockExternalAPIWhenGloballyDisabled(), middleware.MediaReferenceUploadEligibility(), controller.ResumeVideoReferenceUpload)
	mediaRouter.POST("/uploads/abort", middleware.TokenAuth(), controller.AbortVideoReferenceUpload)
	mediaRouter.POST("/uploads/from-sync-blob", middleware.TokenAuth(), middleware.BlockExternalAPIWhenGloballyDisabled(), middleware.MediaReferenceUploadEligibility(), controller.CreateVideoReferenceFromSyncBlob)

	// Async image-job status/result endpoints — read-only DB lookups by
	// job_id. They must NOT go through Distribute() because there is no
	// model to route to; Distribute() requires a model name and would 400.
	// They still need TokenAuth (already on relayV1Router) for ownership.
	{
		imageJobsRouter := relayV1Router.Group("")
		imageJobsRouter.GET("/images/jobs/:job_id", controller.GetImageJob)
		imageJobsRouter.GET("/images/jobs/:job_id/result", controller.GetImageJobResult)
	}

	codexResponsesAliasRouter := router.Group("")
	codexResponsesAliasRouter.Use(middleware.RouteTag("relay"))
	codexResponsesAliasRouter.Use(middleware.SystemPerformanceCheck())
	codexResponsesAliasRouter.Use(middleware.TokenAuth())
	codexResponsesAliasRouter.Use(middleware.RelayUserConcurrencyLimit())
	codexResponsesAliasRouter.Use(middleware.ModelRequestRateLimit())
	codexResponsesAliasRouter.Use(middleware.Distribute())
	{
		codexResponsesAliasRouter.POST("/responses", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIResponses)
		})
		codexResponsesAliasRouter.POST("/responses/compact", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIResponsesCompaction)
		})
	}

	relayMjRouter := router.Group("/mj")
	relayMjRouter.Use(middleware.RouteTag("relay"))
	relayMjRouter.Use(middleware.SystemPerformanceCheck())
	registerMjRouterGroup(relayMjRouter)

	relayMjModeRouter := router.Group("/:mode/mj")
	relayMjModeRouter.Use(middleware.RouteTag("relay"))
	relayMjModeRouter.Use(middleware.SystemPerformanceCheck())
	registerMjRouterGroup(relayMjModeRouter)
	//relayMjRouter.Use()

	relaySunoRouter := router.Group("/suno")
	relaySunoRouter.Use(middleware.RouteTag("relay"))
	relaySunoRouter.Use(middleware.SystemPerformanceCheck())
	relaySunoRouter.Use(middleware.TokenAuth())
	{
		relaySunoRouter.POST("/submit/:action", middleware.RelayUserConcurrencyLimit(), middleware.Distribute(), controller.RelayTask)
		relaySunoRouter.POST("/fetch", middleware.Distribute(), controller.RelayTaskFetch)
		relaySunoRouter.GET("/fetch/:id", middleware.Distribute(), controller.RelayTaskFetch)
	}

	relayGeminiRouter := router.Group("/v1beta")
	relayGeminiRouter.Use(middleware.RouteTag("relay"))
	relayGeminiRouter.Use(middleware.SystemPerformanceCheck())
	relayGeminiRouter.Use(middleware.TokenAuth())
	relayGeminiRouter.Use(middleware.RelayUserConcurrencyLimit())
	relayGeminiRouter.Use(middleware.ModelRequestRateLimit())
	relayGeminiRouter.Use(middleware.Distribute())
	{
		// Gemini API 路径格式: /v1beta/models/{model_name}:{action}
		relayGeminiRouter.POST("/models/*path", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatGemini)
		})
	}
}

func registerMjRouterGroup(relayMjRouter *gin.RouterGroup) {
	relayMjRouter.GET("/image/:id", relay.RelayMidjourneyImage)
	relayMjRouter.Use(middleware.TokenAuth())
	{
		submitGroup := relayMjRouter.Group("")
		submitGroup.Use(middleware.RelayUserConcurrencyLimit(), middleware.Distribute())
		submitGroup.POST("/submit/action", controller.RelayMidjourney)
		submitGroup.POST("/submit/shorten", controller.RelayMidjourney)
		submitGroup.POST("/submit/modal", controller.RelayMidjourney)
		submitGroup.POST("/submit/imagine", controller.RelayMidjourney)
		submitGroup.POST("/submit/change", controller.RelayMidjourney)
		submitGroup.POST("/submit/simple-change", controller.RelayMidjourney)
		submitGroup.POST("/submit/describe", controller.RelayMidjourney)
		submitGroup.POST("/submit/blend", controller.RelayMidjourney)
		submitGroup.POST("/submit/edits", controller.RelayMidjourney)
		submitGroup.POST("/submit/video", controller.RelayMidjourney)
		//submitGroup.POST("/notify", controller.RelayMidjourney)
		submitGroup.POST("/insight-face/swap", controller.RelayMidjourney)
		submitGroup.POST("/submit/upload-discord-images", controller.RelayMidjourney)

		// Read-only polling endpoints stay outside the user concurrency budget.
		fetchGroup := relayMjRouter.Group("")
		fetchGroup.Use(middleware.Distribute())
		fetchGroup.GET("/task/:id/fetch", controller.RelayMidjourney)
		fetchGroup.GET("/task/:id/image-seed", controller.RelayMidjourney)
		fetchGroup.POST("/task/list-by-condition", controller.RelayMidjourney)
	}
}
