package middleware

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

const RouteTagKey = "route_tag"

func RouteTag(tag string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(RouteTagKey, tag)
		c.Next()
	}
}

func redactLoggedPath(rawPath string) string {
	qIdx := strings.IndexByte(rawPath, '?')
	if qIdx < 0 || qIdx == len(rawPath)-1 {
		return rawPath
	}
	pathOnly := rawPath[:qIdx]
	if strings.HasPrefix(pathOnly, constant.ProviderCallbackPath) || strings.HasPrefix(pathOnly, constant.VideoCallbackPath) {
		return pathOnly + "?[REDACTED]"
	}
	basePath := rawPath[:qIdx+1]
	parts := strings.Split(rawPath[qIdx+1:], "&")
	changed := false
	for i, part := range parts {
		eqIdx := strings.IndexByte(part, '=')
		if eqIdx <= 0 {
			continue
		}
		switch strings.ToLower(part[:eqIdx]) {
		case "sig", "token", "key", "api_key", "access_token", "fal_webhook":
			parts[i] = part[:eqIdx+1] + "[REDACTED]"
			changed = true
		}
	}
	if !changed {
		return rawPath
	}
	return basePath + strings.Join(parts, "&")
}

func SetUpLogger(server *gin.Engine) {
	server.Use(gin.LoggerWithFormatter(func(param gin.LogFormatterParams) string {
		var requestID string
		if param.Keys != nil {
			requestID, _ = param.Keys[common.RequestIdKey].(string)
		}
		tag, _ := param.Keys[RouteTagKey].(string)
		if tag == "" {
			tag = "web"
		}
		return fmt.Sprintf("[GIN] %s | %s | %s | %3d | %13v | %15s | %7s %s\n",
			param.TimeStamp.Format("2006/01/02 - 15:04:05"),
			tag,
			requestID,
			param.StatusCode,
			param.Latency,
			param.ClientIP,
			param.Method,
			redactLoggedPath(param.Path),
		)
	}))
}
