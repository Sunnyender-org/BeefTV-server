package middleware

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func skillHubDenied(c *gin.Context, status int, reason, message string) {
	c.AbortWithStatusJSON(status, gin.H{"success": false, "reason": reason, "message": message})
}

// SkillHubAuth deliberately does not use TokenOrUserAuth: inference/API access
// keys must never inherit publishing, browser approval or moderation rights.
func SkillHubAuth(sessionOnly, admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		token := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
		if !sessionOnly && strings.HasPrefix(token, "btvpub_") {
			h, e := service.GetSkillHub()
			if e != nil {
				skillHubDenied(c, 503, "unavailable", "投稿服务暂时不可用")
				return
			}
			u, e := h.PublishingUser(token)
			if e != nil {
				status, reason, message := service.SkillHubHTTPError(e)
				skillHubDenied(c, status, reason, message)
				return
			}
			c.Set("id", u.Id)
			c.Set("username", u.Username)
			c.Set("display_name", u.DisplayName)
			c.Set("role", u.Role)
			c.Set("skillhub_authentication", "publishing")
			c.Next()
			return
		}
		u, present := currentSessionUser(c)
		if !present {
			skillHubDenied(c, 401, "session_required", "请登录账号，或使用独立投稿授权")
			return
		}
		if u == nil {
			return
		}
		if strconv.Itoa(u.Id) != c.GetHeader("New-Api-User") {
			skillHubDenied(c, 401, "user_mismatch", "账号身份校验失败")
			return
		}
		if admin && u.Role < common.RoleAdminUser {
			skillHubDenied(c, 403, "admin_required", "需要管理员权限")
			return
		}
		if c.Request.Method != "GET" && c.Request.Method != "HEAD" {
			origin := c.GetHeader("Origin")
			if origin == "" {
				origin = c.GetHeader("Referer")
			}
			uOrigin, e := url.Parse(origin)
			if e != nil || uOrigin.Host == "" || uOrigin.User != nil || c.GetHeader("X-Requested-With") != "XMLHttpRequest" {
				skillHubDenied(c, 403, "csrf_rejected", "请从已登录的投稿页面操作")
				return
			}
			h, e := service.GetSkillHub()
			if e != nil {
				skillHubDenied(c, 503, "unavailable", "投稿服务暂时不可用")
				return
			}
			web, _ := url.Parse(h.WebURL)
			sameHost := strings.EqualFold(uOrigin.Host, c.Request.Host)
			loopback := uOrigin.Hostname() == "localhost" || uOrigin.Hostname() == "127.0.0.1" || uOrigin.Hostname() == "::1"
			sameWeb := web != nil && strings.EqualFold(uOrigin.Host, web.Host) && uOrigin.Scheme == web.Scheme
			if !(sameHost && (uOrigin.Scheme == "https" || (uOrigin.Scheme == "http" && loopback))) && !sameWeb {
				skillHubDenied(c, 403, "csrf_rejected", "投稿页面来源校验失败")
				return
			}
		}
		c.Set("id", u.Id)
		c.Set("username", u.Username)
		c.Set("display_name", u.DisplayName)
		c.Set("role", u.Role)
		c.Set("skillhub_authentication", "session")
		c.Next()
	}
}
func SkillHubWriteGate() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !service.SkillHubWritesEnabled() {
			skillHubDenied(c, http.StatusServiceUnavailable, "skillhub_disabled", "投稿服务尚未开放")
			return
		}
		h, e := service.GetSkillHub()
		if e != nil || h.Store == nil {
			skillHubDenied(c, 503, "storage_unavailable", "投稿存储尚未配置")
			return
		}
		c.Next()
	}
}
