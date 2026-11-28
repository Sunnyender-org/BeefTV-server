package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func GetKeyBalance(c *gin.Context) {
	market := middleware.GetSiteContext(c).Market
	if market != model.WalletMarketGlobal && market != model.WalletMarketEnterprise {
		keyUsageError(c, http.StatusNotFound, "Balance API is not available on this site")
		return
	}
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	summary, err := model.GetKeyBalance(ctx, c.GetInt("id"), c.GetInt("token_id"), market)
	if err != nil {
		if model.IsKeyBalanceNotFound(err) {
			keyUsageError(c, http.StatusNotFound, "API key not found")
			return
		}
		common.SysError("key balance query failed: " + err.Error())
		keyUsageError(c, http.StatusServiceUnavailable, "Unable to load balance; please retry")
		return
	}
	c.JSON(http.StatusOK, summary)
}
