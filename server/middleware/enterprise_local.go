package middleware

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// EnterpriseLocalBoundary admits only market-aware account, public status,
// Epay and HTTP Relay routes. Subscriptions and other unintegrated endpoints
// remain closed.
func EnterpriseLocalBoundary() gin.HandlerFunc {
	return func(c *gin.Context) {
		if GetSiteContext(c).Market != service.SiteMarketEnterprise {
			c.Next()
			return
		}
		site := GetSiteContext(c)
		if (site.EntryHost == constant.EnterpriseHost || service.IsBeefTVHost(site.EntryHost)) && !service.EnterpriseEnabled() {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "企业服务尚未开放"})
			return
		}
		path := c.Request.URL.Path
		// Managed task references are opaque, and a trailing slash may be part
		// of the original paid identity (including a reference equal to "/").
		if !strings.HasPrefix(path, "/v1/media/tasks/") {
			path = strings.TrimSuffix(path, "/")
		}
		if site.Brand == "beeftv" && (path == "/api/status-center" || (!service.IsDedicatedBeefTVServer() && isBeefTVPasskeyRoute(path))) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"success": false, "message": "此页面不可用"})
			return
		}
		allowed := (c.Request.Method == http.MethodGet && (path == "/api/status" || path == "/api/status-center" || path == "/api/compute/h3" || path == "/api/compute/h3/internal" || path == "/api/user/session" || path == "/api/user/self" || path == "/api/user/self/groups" || path == "/api/user/models" || path == "/api/user/groups" || path == "/api/user/token" || path == "/api/user/token/self" || path == "/api/pricing" || path == "/api/enterprise/prices" || path == "/api/enterprise/workspace" || path == "/api/enterprise/catalog" || path == "/api/user-agreement" || path == "/api/privacy-policy" || path == "/api/user/logout" || path == "/api/log/self" || path == "/api/log/self/stat" || path == "/api/task" || path == "/api/task/self" || path == "/api/task/self/stat" || path == "/api/user/topup/self" || path == "/api/data/self" || path == "/api/usage/self" || path == "/api/user/passkey" || path == "/api/user/2fa/status" || path == "/api/user/oauth/bindings")) ||
			enterpriseVoicePreviewRoute(c.Request.Method, path) ||
			enterpriseArtifactDownloadRoute(c.Request.Method, path) ||
			(c.Request.Method == http.MethodPost && (path == "/api/user/login" || path == "/api/user/register")) ||
			enterpriseTokenControlRoute(c.Request.Method, path) || enterpriseAccountControlRoute(c.Request.Method, path) || enterpriseAffiliateControlRoute(c.Request.Method, path) || enterpriseDesktopAuthRoute(c.Request.Method, path) || enterpriseWebAuthRoute(c.Request.Method, path) || enterpriseCloudSyncRoute(c.Request.Method, path) || enterpriseBeefTVMediaRoute(c.Request.Method, path) || enterpriseBeefTVSandboxRoute(c.Request.Method, path) || enterpriseBeefTVRealtimeVoiceRoute(site.Brand, c.Request.Method, path) || enterpriseBeefTVTeamMembershipRoute(c.Request.Method, path) || enterpriseBeefTVPartnerRoute(site.Brand, c.Request.Method, path) || enterpriseSkillHubRoute(c.Request.Method, path) || enterpriseEcosystemRoute(c.Request.Method, path) || enterpriseAdminControlRoute(site.Brand, c.Request.Method, path) || enterpriseWeComKFRoute(site.Brand, c.Request.Method, path)
		if service.EnterpriseEnabled() || os.Getenv("ENTERPRISE_LOCAL_PREVIEW") == "true" {
			allowed = allowed ||
				(c.Request.Method == http.MethodGet && (path == "/api/user/topup/info" || path == "/api/payments/enterprise/topup-launch" || path == "/api/payments/enterprise/topup-launch/status" || path == "/api/payments/alipay/return" || path == "/api/payments/alipay/return/embed" || path == "/v1/beeftv/topup/info" || path == "/v1/beeftv/account/activity" || path == "/v1/beeftv/topup/status" || path == "/v1/beeftv/membership" || path == "/v1/beeftv/membership/orders/status" || path == "/api/user/epay/return" || path == "/api/user/epay/notify")) ||
				(c.Request.Method == http.MethodPost && (path == "/api/user/pay" || path == "/api/user/amount" || path == "/api/user/topup/reconcile" || path == "/api/user/topup/resume" || path == "/api/user/epay/notify" || path == "/api/payments/enterprise/checkout" || path == "/api/payments/enterprise/reconcile" || path == "/api/payments/enterprise/wechat/native" || path == "/api/payments/enterprise/wechat/reconcile" || path == "/api/payments/wechat/notify" || path == "/api/payments/enterprise/alipay/checkout" || path == "/api/payments/enterprise/alipay/reconcile" || path == "/api/payments/alipay/notify" || path == "/api/payments/anyway/webhook" || path == "/v1/beeftv/topup/checkout" || path == "/v1/beeftv/topup/reconcile" || path == "/v1/beeftv/membership/orders/checkout" || path == "/v1/beeftv/membership/orders/reconcile"))
		}
		if service.EnterpriseRelayEnabled() && enterpriseHTTPRelayRoute(c.Request.Method, path) && !strings.EqualFold(c.GetHeader("Upgrade"), "websocket") {
			allowed = true
		}
		if allowed || enterpriseWebRoute(c.Request.Method, path) {
			if strings.HasPrefix(path, "/api/") {
				c.Header("X-Robots-Tag", "noindex, nofollow")
			}
			c.Next()
			return
		}
		if (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) &&
			service.EnterpriseEnabled() && service.EnterpriseRelayEnabled() &&
			(path == "/v1" || path == "/v1/health" || path == "/v1/healthz") {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "接口不存在，测活请访问 /api/status 或 /v1/models",
				"error": gin.H{
					"code":    "not_found",
					"message": "接口不存在，测活请访问 /api/status 或 /v1/models",
					"type":    "invalid_request_error",
				},
			})
			return
		}
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "此服务尚未开放", "error": gin.H{"code": "enterprise_service_not_configured", "message": "此服务尚未开放"}})
	}
}

func enterpriseBeefTVPartnerRoute(brand, method, path string) bool {
	if brand != "beeftv" {
		return false
	}
	switch {
	case method == http.MethodPost && path == "/api/beeftv/partner/exchange":
		return true
	case method == http.MethodGet && (path == "/api/beeftv/partner/reconciliation" || path == "/api/beeftv/partner/orders"):
		return true
	default:
		return false
	}
}

func isBeefTVPasskeyRoute(path string) bool {
	if strings.HasPrefix(path, "/api/user/passkey") {
		return true
	}
	return strings.HasPrefix(path, "/api/user/") && strings.HasSuffix(path, "/reset_passkey")
}

func enterpriseVoicePreviewRoute(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
		return false
	}
	return strings.HasPrefix(path, "/v1/audio/voice-previews/") && len(path) > len("/v1/audio/voice-previews/")
}

// enterpriseArtifactDownloadRoute permits only read-only preview/download of a
// single managed artifact id (/api/artifacts/:artifact_id/download).
func enterpriseArtifactDownloadRoute(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	rest, ok := strings.CutPrefix(path, "/api/artifacts/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/download")
	return ok && id != "" && !strings.Contains(id, "/")
}

// Only self-service affiliate routes belong on the enterprise site. The user
// auth middleware still owns authentication; administration stays domestic.
func enterpriseAffiliateControlRoute(method, path string) bool {
	if method == http.MethodPost {
		return path == "/api/user/aff_transfer"
	}
	if method != http.MethodGet {
		return false
	}
	switch path {
	case "/api/user/aff", "/api/user/aff/summary", "/api/user/aff/invitees", "/api/user/aff/rewards", "/api/user/aff/transfers", "/api/user/aff/withdrawals":
		return true
	}
	return false
}

// Do not admit token probes/batch routes that can escape the site-scoped CRUD path.
func enterpriseTokenControlRoute(method, path string) bool {
	if path == "/api/token" {
		return method == http.MethodGet || method == http.MethodHead || method == http.MethodPost || method == http.MethodPut
	}
	parts := strings.Split(strings.TrimPrefix(path, "/api/token/"), "/")
	if !strings.HasPrefix(path, "/api/token/") || len(parts) > 2 {
		return false
	}
	id, err := strconv.Atoi(parts[0])
	if err != nil || id <= 0 {
		return false
	}
	return (len(parts) == 1 && (method == http.MethodGet || method == http.MethodHead || method == http.MethodDelete)) || (len(parts) == 2 && parts[1] == "key" && method == http.MethodPost)
}

func enterpriseDesktopAuthRoute(method, path string) bool {
	switch path {
	case "/api/oauth/device/code", "/api/oauth/device/token", "/api/oauth/device/complete", "/api/oauth/device/cancel":
		return method == http.MethodPost
	case "/api/oauth/device/session":
		return method == http.MethodGet || method == http.MethodPost
	case "/api/oauth/device/session/deny":
		return method == http.MethodPost
	case "/v1/beeftv/connection":
		return method == http.MethodGet || method == http.MethodDelete
	}
	return false
}

func enterpriseWebAuthRoute(method, path string) bool {
	if method == http.MethodGet && path == "/api/oauth/web/methods" {
		return true
	}
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/api/oauth/web/authorize", "/api/oauth/web/token", "/api/oauth/web/revoke", "/api/oauth/web/direct-login":
		return true
	}
	return false
}

func RequireEnterpriseSite() gin.HandlerFunc {
	return func(c *gin.Context) {
		if GetSiteContext(c).Market != service.SiteMarketEnterprise {
			msg := "此服务仅对 BeefTV 企业站开放"
			if i18n.GetLangFromContext(c) == i18n.LangEn {
				msg = "This endpoint is only available on the BeefTV enterprise site."
			}
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"success": false,
				"code":    "invalid_request",
				"message": msg,
			})
			return
		}
		c.Next()
	}
}

// RequireBeefTVSite admits both the domestic BeefTV enterprise site
// (beeftv.cn / api.beeftv.cn) and the global BeefTV site
// (beeftv.ai / app.beeftv.ai / api.beeftv.ai) while rejecting non-BeefTV hosts.
func RequireBeefTVSite() gin.HandlerFunc {
	return func(c *gin.Context) {
		site := GetSiteContext(c)
		allowed := site.Market == service.SiteMarketEnterprise ||
			(site.Brand == "beeftv" && site.Market == service.SiteMarketGlobal)
		if !allowed {
			msg := "此服务仅对 BeefTV 站点开放"
			if i18n.GetLangFromContext(c) == i18n.LangEn {
				msg = "This endpoint is only available on BeefTV."
			}
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"success": false,
				"code":    "invalid_request",
				"message": msg,
			})
			return
		}
		c.Next()
	}
}

func enterpriseCloudSyncRoute(method, path string) bool {
	if !strings.HasPrefix(path, "/v1/beeftv/sync/") {
		return false
	}
	rest := strings.TrimPrefix(path, "/v1/beeftv/sync/")
	switch rest {
	case "status", "canvases":
		return method == http.MethodGet || method == http.MethodOptions
	case "preferences":
		return method == http.MethodGet || method == http.MethodPut || method == http.MethodOptions
	case "blobs/presign-upload", "blobs/confirm", "blobs/import", "blobs/presign-download", "trash/purge":
		return method == http.MethodPost || method == http.MethodOptions
	}
	if !strings.HasPrefix(rest, "canvases/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(rest, "canvases/"), "/")
	if len(parts) == 1 && parts[0] != "" {
		return method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete || method == http.MethodOptions
	}
	if len(parts) == 2 && parts[0] != "" && (parts[1] == "revisions" || parts[1] == "sessions") {
		return method == http.MethodGet || method == http.MethodOptions
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "revisions" && parts[2] != "" {
		return method == http.MethodGet || method == http.MethodOptions
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "sessions" && parts[2] != "" {
		return method == http.MethodPut || method == http.MethodDelete || method == http.MethodOptions
	}
	return false
}

func enterpriseBeefTVRealtimeVoiceRoute(brand, method, path string) bool {
	if brand != "beeftv" {
		return false
	}
	switch path {
	case "/api/beeftv/realtime/voice/status":
		return method == http.MethodGet
	case "/api/beeftv/realtime/voice/token":
		return method == http.MethodPost
	case "/v1/beeftv/realtime/voice/status":
		return method == http.MethodGet || method == http.MethodOptions
	case "/v1/beeftv/realtime/voice/token":
		return method == http.MethodPost || method == http.MethodOptions
	}
	return false
}

func enterpriseBeefTVSandboxRoute(method, path string) bool {
	if path != "/v1/beeftv/sandbox/skill-script/run" {
		return false
	}
	return method == http.MethodPost || method == http.MethodOptions
}

func enterpriseBeefTVMediaRoute(method, path string) bool {
	if !strings.HasPrefix(path, "/v1/beeftv/media/") {
		return false
	}
	rest := strings.TrimPrefix(path, "/v1/beeftv/media/")
	switch rest {
	case "compose", "edit", "transcribe", "inspect":
		return method == http.MethodPost || method == http.MethodOptions
	case "quota":
		return method == http.MethodGet || method == http.MethodOptions
	}
	if strings.HasPrefix(rest, "jobs/") {
		jobID := strings.TrimPrefix(rest, "jobs/")
		return jobID != "" && !strings.Contains(jobID, "/") && (method == http.MethodGet || method == http.MethodOptions)
	}
	return false
}

func enterpriseAccountControlRoute(method, path string) bool {
	if method == http.MethodGet {
		return path == "/api/reset_password" || path == "/api/verification" || path == "/api/oauth/state" || path == "/api/oauth/google" || path == "/api/user/email/bind/code"
	}
	if method == http.MethodPut {
		return path == "/api/user/self" || path == "/api/user/setting"
	}
	if method == http.MethodDelete {
		return path == "/api/user/passkey" || strings.HasPrefix(path, "/api/user/oauth/bindings/")
	}
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/api/verify", "/api/user/login/2fa", "/api/user/reset", "/api/oauth/email/bind", "/api/user/email/bind/start", "/api/user/email/bind/resend", "/api/user/passkey/login/begin", "/api/user/passkey/login/finish", "/api/user/passkey/register/begin", "/api/user/passkey/register/finish", "/api/user/passkey/verify/begin", "/api/user/passkey/verify/finish", "/api/user/2fa/setup", "/api/user/2fa/enable", "/api/user/2fa/disable", "/api/user/2fa/backup_codes":
		return true
	}
	return false
}

// Unknown endpoint families stay closed even when their handlers are mounted
// outside /v1 or added in a later gateway release.
func enterpriseHTTPRelayRoute(method, path string) bool {
	read := method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
	write := method == http.MethodPost || method == http.MethodOptions
	switch path {
	case "/v1/models", "/v1beta/models", "/v1beta/openai/models", "/v1/balance", "/v1/usage", "/v1/usage/requests", "/v1/images/proxy":
		return read
	case "/v1/chat/completions", "/v1/completions", "/v1/responses", "/v1/responses/compact", "/responses", "/responses/compact", "/backend-api/codex/responses", "/backend-api/codex/responses/compact", "/v1/messages", "/v1/messages/count_tokens", "/v1/embeddings", "/v1/rerank", "/v1/moderations", "/v1/audio/speech", "/v1/audio/transcriptions", "/v1/audio/translations", "/v1/images/generations", "/v1/images/edits", "/v1/images/generations/jobs", "/v1/images/edits/jobs", "/v1/video/generations", "/v1/videos/generations", "/v1/videos/edits":
		return write
	case "/v1/videos":
		return read || write
	case "/v1/video-references/uploads", "/v1/video-references/uploads/complete", "/v1/video-references/uploads/resume", "/v1/video-references/uploads/abort":
		return write
	case "/v1/media/tasks", "/v1/media/uploads", "/v1/media/uploads/complete", "/v1/media/uploads/resume", "/v1/media/uploads/abort", "/v1/media/uploads/from-sync-blob":
		return write
	case "/v1/media-upscale/capabilities", "/v1/video-subtitle-erase/capabilities", "/v1/video-smart-erase/capabilities", "/v1/3d/capabilities":
		return read
	case "/v1/media-upscale/estimate", "/v1/media-upscale/tasks", "/v1/video-subtitle-erase/estimate", "/v1/video-subtitle-erase/tasks", "/v1/video-smart-erase/estimate", "/v1/video-smart-erase/tasks", "/v1/3d/tasks", "/v1/pricing/estimate", "/v1/tools/search", "/v1/tools/fetch":
		return write
	}
	if strings.HasPrefix(path, "/v1/media/tasks/") && len(path) > len("/v1/media/tasks/") {
		if (method == http.MethodPost || method == http.MethodOptions) && strings.HasSuffix(path, "/cancel") && len(path) > len("/v1/media/tasks/")+len("/cancel") {
			return write
		}
		return read
	}
	if strings.HasPrefix(path, "/v1/media/refs/") && len(path) > len("/v1/media/refs/") {
		return read
	}
	if enterpriseVoicePreviewRoute(method, path) {
		return true
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) >= 4 && parts[0] == "v1" && (parts[1] == "media-upscale" || parts[1] == "video-subtitle-erase" || parts[1] == "video-smart-erase") && parts[2] == "tasks" && parts[3] != "" {
		isSmartErase := parts[1] == "video-subtitle-erase" || parts[1] == "video-smart-erase"
		return len(parts) == 4 && read || len(parts) == 5 && ((parts[4] == "content" || (isSmartErase && parts[4] == "subtitles")) && read || (parts[4] == "recover" || parts[4] == "cancel") && write)
	}
	if len(parts) >= 4 && parts[0] == "v1" && parts[1] == "3d" && parts[2] == "tasks" && parts[3] != "" {
		return (len(parts) == 4 || (len(parts) == 5 && parts[4] == "content")) && read
	}
	if len(parts) == 3 && (parts[0] == "v1" || parts[0] == "v1beta") && parts[1] == "models" && !strings.Contains(parts[2], ":") {
		return read
	}
	if len(parts) >= 3 && (parts[0] == "v1beta" || parts[0] == "v1") && parts[1] == "models" && strings.Contains(parts[len(parts)-1], ":") {
		return write
	}
	if len(parts) == 3 && parts[0] == "v1" && parts[1] == "videos" {
		return read || method == http.MethodDelete
	}
	if len(parts) == 4 && parts[0] == "v1" && parts[1] == "videos" {
		return (parts[3] == "remix" && write) || (parts[3] == "content" && read)
	}
	if len(parts) == 4 && parts[0] == "v1" && parts[1] == "video" && (parts[2] == "generations" || parts[2] == "batches") && parts[3] != "" {
		return read
	}
	if len(parts) >= 4 && parts[0] == "v1" && parts[1] == "images" && parts[2] == "jobs" {
		return read && (len(parts) == 4 || len(parts) == 5 && parts[4] == "result")
	}
	if method == http.MethodPost && ((strings.HasPrefix(path, constant.VideoCallbackPath) && len(path) > len(constant.VideoCallbackPath)) || (strings.HasPrefix(path, constant.ProviderCallbackPath) && len(path) > len(constant.ProviderCallbackPath))) {
		return true
	}
	return false
}

func enterpriseAdminUserRoute(method, path string) bool {
	if path == "/api/user" {
		return method == http.MethodGet || method == http.MethodPost || method == http.MethodPut
	}
	if !strings.HasPrefix(path, "/api/user/") {
		return false
	}
	rest := strings.TrimPrefix(path, "/api/user/")
	switch rest {
	case "topup":
		return method == http.MethodGet
	case "topup/complete", "topup/reconcile-anyway", "manage", "recharge-discounts/grant":
		return method == http.MethodPost
	case "search", "testers", "recharge-discounts", "2fa/stats":
		return method == http.MethodGet
	case "2fa":
		return method == http.MethodDelete
	}
	if method == http.MethodPost && strings.HasPrefix(rest, "topup/") && strings.HasSuffix(rest, "/refund_fact") {
		return true
	}
	if method == http.MethodPost && strings.HasPrefix(rest, "aff/first_topup/") && strings.HasSuffix(rest, "/cancel") {
		return true
	}
	// Numeric user-id admin routes (/api/user/:id and /api/user/:id/...).
	parts := strings.Split(rest, "/")
	if len(parts) >= 1 {
		if id, err := strconv.Atoi(parts[0]); err == nil && id > 0 {
			return true
		}
	}
	return false
}

func enterpriseAdminControlRoute(brand, method, path string) bool {
	if brand != "beeftv" {
		return false
	}
	if enterpriseAdminUserRoute(method, path) {
		return true
	}
	for _, prefix := range []string{
		"/api/channel", "/api/option", "/api/performance", "/api/models",
		"/api/redemption", "/api/business", "/api/risk/admin", "/api/risk/root",
		"/api/subscription/admin",
		"/api/prefill_group", "/api/vendors", "/api/ratio_sync",
		"/api/secure-verification", "/api/log", "/api/data", "/api/group",
		"/api/deployments", "/api/admin", "/api/task", "/api/beeftv/admin",
	} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func enterpriseWebRoute(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	if path == "/console/invitation" {
		return true
	}
	switch path {
	case "", "/login", "/register", "/reset", "/user/reset", "/oauth/google", "/pricing", "/terms", "/user-agreement", "/privacy", "/privacy-policy", "/status", "/console", "/console/token", "/token", "/console/log", "/console/task", "/task", "/console/compute", "/compute", "/console/topup", "/console/membership", "/membership", "/console/cloud-space", "/cloud-space", "/console/team", "/team", "/console/pricing", "/console/models", "/models", "/console/account", "/console/personal", "/console/docs", "/console/status", "/docs", "/desktop-auth", "/console/channel", "/channel", "/console/user", "/user", "/console/concurrency", "/concurrency", "/console/deployment", "/deployment", "/console/redemption", "/redemption", "/console/business", "/business", "/console/risk", "/risk", "/console/subscription", "/subscription", "/console/setting", "/setting", "/console/admin/data", "/console/admin/showcase", "/console/admin/log", "/console/admin/task", "/console/admin/topup", "/favicon.ico", "/global-icon.svg", "/logo.png", "/logo.svg":
		return true
	}
	for _, prefix := range []string{"/assets/", "/beeftv/", "/enterprise/", "/global-docs/", "/docs/", "/console/docs/", "/console/token/", "/token/", "/console/business/", "/business/", "/console/risk/", "/risk/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	// Vite module routes exist only in the isolated local development surface.
	return os.Getenv("ENTERPRISE_LOCAL_PREVIEW") == "true" && (strings.HasPrefix(path, "/@") || strings.HasPrefix(path, "/src/") || strings.HasPrefix(path, "/node_modules/"))
}

// Dedicated BeefTV WeCom KF callback, operator, and scheduled-agent support
// routes are admitted only on BeefTV brand hosts and remain closed (503)
// unless explicitly configured with dedicated credentials/tokens.
func enterpriseWeComKFRoute(brand, method, path string) bool {
	if brand != "beeftv" {
		return false
	}
	if path == "/api/support/wechat/callback" && (method == http.MethodGet || method == http.MethodPost) {
		return true
	}
	switch path {
	case "/api/support/wechat/feedback", "/api/support/wechat/pending", "/api/support/wechat/messages":
		return method == http.MethodGet
	case "/api/support/wechat/reply", "/api/support/wechat/handoff":
		return method == http.MethodPost
	}
	if method == http.MethodGet && strings.HasPrefix(path, "/api/support/wechat/feedback/") && strings.HasSuffix(path, "/media") {
		rawID := strings.TrimSuffix(strings.TrimPrefix(path, "/api/support/wechat/feedback/"), "/media")
		if id, err := strconv.ParseInt(rawID, 10, 64); err == nil && id > 0 && !strings.Contains(rawID, "/") {
			return true
		}
	}
	return false
}

func enterpriseBeefTVTeamMembershipRoute(method, path string) bool {
	switch path {
	case "/api/beeftv/showcase":
		return method == http.MethodGet || method == http.MethodHead
	case "/api/beeftv/membership":
		return method == http.MethodGet
	case "/api/beeftv/membership/subscribe":
		return method == http.MethodPost
	case "/api/beeftv/membership/orders":
		return method == http.MethodGet
	case "/api/beeftv/membership/orders/checkout", "/api/beeftv/membership/orders/reconcile":
		return method == http.MethodPost
	case "/api/beeftv/teams":
		return method == http.MethodGet || method == http.MethodPost
	case "/api/beeftv/teams/invites/accept":
		return method == http.MethodPost
	case "/api/beeftv/cloud-sync/trash/purge":
		return method == http.MethodPost
	}
	if !strings.HasPrefix(path, "/api/beeftv/teams/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(path, "/api/beeftv/teams/"), "/")
	if len(parts) == 0 || parts[0] == "" || parts[0] == "invites" {
		return false
	}
	switch len(parts) {
	case 1:
		return method == http.MethodGet || method == http.MethodPut
	case 2:
		switch parts[1] {
		case "seats":
			return method == http.MethodPost
		case "ledger", "usage-logs":
			return method == http.MethodGet
		case "invites":
			return method == http.MethodGet || method == http.MethodPost
		}
	case 3:
		switch parts[1] {
		case "wallet":
			return parts[2] == "transfer" && method == http.MethodPost
		case "invites":
			id, err := strconv.Atoi(parts[2])
			return err == nil && id > 0 && method == http.MethodDelete
		case "members":
			id, err := strconv.Atoi(parts[2])
			return err == nil && id > 0 && (method == http.MethodPut || method == http.MethodDelete)
		}
	}
	return false
}
