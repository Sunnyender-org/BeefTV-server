package controller

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"strings"
)

func adminMarketQuery(c *gin.Context) (string, bool) {
	market := strings.ToLower(strings.TrimSpace(c.Query("market")))
	switch market {
	case "", "all":
		return "", true
	case model.WalletMarketDomestic, model.WalletMarketGlobal, model.WalletMarketEnterprise:
		return market, true
	default:
		c.JSON(400, gin.H{"success": false, "message": "无效的市场筛选"})
		return "", false
	}
}
