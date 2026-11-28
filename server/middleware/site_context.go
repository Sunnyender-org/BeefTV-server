package middleware

import (
	"crypto/subtle"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const SiteContextKey = "site_context"
const verifiedProxyClientIPKey = "verified_proxy_client_ip"

func SiteContext() gin.HandlerFunc {
	return func(c *gin.Context) {
		// A fixed secret authenticates the website Worker, never a caller-chosen host.
		if supplied := c.GetHeader("X-BeefTV-Proxy-Token"); supplied != "" {
			expected := os.Getenv("BEEFTV_PROXY_SECRET")
			allowedProxyHost := strings.EqualFold(c.Request.Host, constant.BeefTVCNHost) || strings.EqualFold(c.Request.Host, constant.EnterpriseHost)
			if len(expected) < 32 || subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) != 1 || !allowedProxyHost {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": "入口验证失败"})
				return
			}
			c.Request.Host = constant.BeefTVHost
			if suppliedIP := c.GetHeader("X-BeefTV-Client-IP"); suppliedIP != "" {
				ip := net.ParseIP(suppliedIP)
				if ip == nil {
					c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "message": "访客地址无效"})
					return
				}
				c.Set(verifiedProxyClientIPKey, ip.String())
			}
			c.Request.Header.Del("X-BeefTV-Proxy-Token")
		}
		c.Request.Header.Del("X-BeefTV-Client-IP")
		if !service.IsRequestHostAllowed(c.Request.Host) {
			c.AbortWithStatusJSON(http.StatusMisdirectedRequest, gin.H{"success": false, "message": "无效的访问域名"})
			return
		}
		ctx := service.ResolveSiteContext(c.Request.Host)
		c.Set(SiteContextKey, ctx)
		c.Set("market", ctx.Market)
		c.Set("site_variant", ctx.SiteVariant)
		c.Set("site_brand", ctx.Brand)
		c.Set("entry_host", ctx.EntryHost)
		c.Set("pricebook_id", ctx.PricebookID)
		c.Set("billing_currency", ctx.DisplayCurrency)
		c.Next()
	}
}

func requestClientIP(c *gin.Context) string {
	if ip, ok := c.Get(verifiedProxyClientIPKey); ok {
		return ip.(string)
	}
	return c.ClientIP()
}

func GetSiteContext(c *gin.Context) service.SiteContext {
	if value, ok := c.Get(SiteContextKey); ok {
		if ctx, ok := value.(service.SiteContext); ok {
			return ctx
		}
	}
	return service.ResolveSiteContext(c.Request.Host)
}
