package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

// SetEcosystemRouter mounts the headless open submission & public discovery API
// for BeefTV plugins (.beeftv-plugin ZIP) and canvas showcase bundles (v4 ZIP).
// Reuses SkillHub's device-code btvpub_ publishing tokens and admin session auth.
func SetEcosystemRouter(api *gin.RouterGroup) {
	r := api.Group("/beeftv/ecosystem/v1")

	// Public approved catalog & archive downloads (Cache-Control set per-response in controller).
	r.GET("/plugins", controller.EcosystemListPlugins)
	r.GET("/plugins/:id/archive", controller.EcosystemDownloadPlugin)
	r.GET("/showcases", controller.EcosystemListShowcases)
	r.GET("/showcases/:id/archive", controller.EcosystemDownloadShowcase)

	// Authenticated author routes (browser session OR Bearer btvpub_ publishing token).
	user := r.Group("")
	user.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store"); c.Next() })
	user.Use(middleware.SkillHubAuth(false, false))
	user.GET("/submissions", controller.EcosystemListSubmissions)
	user.GET("/submissions/:id", controller.EcosystemGetSubmission)

	write := user.Group("")
	write.Use(middleware.SkillHubWriteGate())
	write.POST("/submissions", controller.EcosystemCreateSubmission)
	write.POST("/submissions/:id/upload", controller.EcosystemUploadSubmission)
	write.POST("/submissions/:id/submit", controller.EcosystemSubmitSubmission)
	write.POST("/submissions/:id/withdraw", controller.EcosystemWithdrawSubmission)

	// Admin moderation routes (browser admin session only).
	admin := r.Group("/admin")
	admin.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store"); c.Next() })
	admin.Use(middleware.SkillHubAuth(true, true))
	admin.GET("/submissions", controller.EcosystemAdminListSubmissions)
	admin.GET("/submissions/:id/archive", controller.EcosystemAdminDownloadArchive)
	admin.POST("/submissions/:id/review", controller.EcosystemAdminReviewSubmission)
	admin.POST("/submissions/:id/unlist", controller.EcosystemAdminUnlistSubmission)
}
