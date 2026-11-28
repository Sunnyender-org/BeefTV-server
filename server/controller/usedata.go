package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

const quotaDataMaxRangeSeconds = int64(365 * 86400)

func resolveAdminQuotaDataMarket(c *gin.Context) (string, bool) {
	if common.IsDedicatedBeefTVServer() || middleware.GetSiteContext(c).Market == model.WalletMarketEnterprise {
		return model.WalletMarketEnterprise, true
	}
	return adminMarketQuery(c)
}

func GetAllQuotaDates(c *gin.Context) {
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	if endTimestamp > startTimestamp && endTimestamp-startTimestamp > quotaDataMaxRangeSeconds {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "时间跨度不能超过 1 年",
		})
		return
	}
	username := strings.TrimSpace(c.Query("username"))
	market, ok := resolveAdminQuotaDataMarket(c)
	if !ok {
		return
	}
	dates, err := model.GetAllQuotaDates(startTimestamp, endTimestamp, username, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    dates,
	})
}

func GetQuotaDatesByUser(c *gin.Context) {
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	if endTimestamp > startTimestamp && endTimestamp-startTimestamp > quotaDataMaxRangeSeconds {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "时间跨度不能超过 1 年",
		})
		return
	}
	market, ok := resolveAdminQuotaDataMarket(c)
	if !ok {
		return
	}
	dates, err := model.GetQuotaDataGroupByUser(startTimestamp, endTimestamp, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    dates,
	})
}

func GetUserQuotaDates(c *gin.Context) {
	userId := c.GetInt("id")
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	if endTimestamp-startTimestamp > quotaDataMaxRangeSeconds {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "时间跨度不能超过 1 年",
		})
		return
	}
	market := middleware.GetSiteContext(c).Market
	dates, err := model.GetQuotaDataByUserId(userId, startTimestamp, endTimestamp, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    dates,
	})
}
