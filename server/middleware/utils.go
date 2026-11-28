package middleware

import (
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func tokenQuotaInsufficient(token *model.Token) bool {
	return token != nil && !token.UnlimitedQuota && token.RemainQuota <= 0
}

func abortWithInsufficientQuota(c *gin.Context) {
	abortWithOpenAiMessage(c, http.StatusPaymentRequired,
		i18n.T(c, i18n.MsgBillingTokenQuotaInsufficient), types.ErrorCodeInsufficientUserQuota)
}

func abortWithOpenAiMessage(c *gin.Context, statusCode int, message string, code ...types.ErrorCode) {
	codeStr := ""
	if len(code) > 0 {
		codeStr = string(code[0])
	}
	userId := c.GetInt("id")
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"message": service.MessageWithRequestIDForSite(c, message, c.GetString(common.RequestIdKey)),
			"type":    "new_api_error",
			"code":    codeStr,
		},
	})
	c.Abort()
	logger.LogError(c.Request.Context(), fmt.Sprintf("user %d | %s", userId, message))
}

func abortWithOpenAIInvalidRequestMessage(c *gin.Context, statusCode int, message string, code types.ErrorCode) {
	userId := c.GetInt("id")
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"message": service.MessageWithRequestIDForSite(c, message, c.GetString(common.RequestIdKey)),
			"type":    "invalid_request_error",
			"code":    string(code),
		},
	})
	c.Abort()
	logger.LogError(c.Request.Context(), fmt.Sprintf("user %d | %s", userId, message))
}

func abortWithMidjourneyMessage(c *gin.Context, statusCode int, code int, description string) {
	c.JSON(statusCode, gin.H{
		"description": description,
		"type":        "new_api_error",
		"code":        code,
	})
	c.Abort()
	logger.LogError(c.Request.Context(), description)
}
