package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

func GetAllLogs(c *gin.Context) {
	market, valid := adminMarketQuery(c)
	if !valid {
		return
	}
	pageInfo := common.GetPageQuery(c)
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	username := c.Query("username")
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	requestId := c.Query("request_id")
	includeDeferred, _ := strconv.ParseBool(c.Query("include_deferred"))
	getLogs := model.GetAllLogs
	if c.Query("view") == "requests" {
		getLogs = model.GetAllUsageLogs
	}
	logs, total, err := getLogs(logType, startTimestamp, endTimestamp, modelName, username, tokenName, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), channel, group, requestId, includeDeferred, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(logs)
	common.ApiSuccess(c, pageInfo)
	return
}

func GetUserLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	userId := c.GetInt("id")
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	group := c.Query("group")
	requestId := c.Query("request_id")
	includeDeferred, _ := strconv.ParseBool(c.Query("include_deferred"))
	getLogs := model.GetUserLogs
	if c.Query("view") == "requests" {
		getLogs = model.GetUserUsageLogs
	}
	var logs []*model.Log
	var total int64
	var err error
	if raw, selected := c.GetQuery("token_id"); selected {
		tokenID, parseErr := strconv.Atoi(raw)
		if parseErr != nil || tokenID <= 0 {
			keyUsageError(c, 400, "Invalid API key selection")
			return
		}
		logs, total, err = model.GetUserUsageLogsForToken(userId, tokenID, logType, startTimestamp, endTimestamp, modelName, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), requestId, middleware.GetSiteContext(c).Market)
	} else {
		logs, total, err = getLogs(userId, logType, startTimestamp, endTimestamp, modelName, tokenName, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), group, requestId, includeDeferred, middleware.GetSiteContext(c).Market)
	}

	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(logs)
	common.ApiSuccess(c, pageInfo)
	return
}

// Deprecated: SearchAllLogs 已废弃，前端未使用该接口。
func SearchAllLogs(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": false,
		"message": "该接口已废弃",
	})
}

// Deprecated: SearchUserLogs 已废弃，前端未使用该接口。
func SearchUserLogs(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": false,
		"message": "该接口已废弃",
	})
}

func GetLogByKey(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	if tokenId == 0 {
		c.JSON(200, gin.H{
			"success": false,
			"message": "无效的令牌",
		})
		return
	}
	logs, err := model.GetLogByTokenId(tokenId)
	if err != nil {
		c.JSON(200, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(200, gin.H{
		"success": true,
		"message": "",
		"data":    logs,
	})
}

func GetLogsStat(c *gin.Context) {
	market, valid := adminMarketQuery(c)
	if !valid {
		return
	}
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	tokenName := c.Query("token_name")
	username := c.Query("username")
	modelName := c.Query("model_name")
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	stat, err := model.SumUsedQuota(logType, startTimestamp, endTimestamp, modelName, username, tokenName, channel, group, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// 同窗口内的全平台在线支付统计（admin 视角，扣除兑换码——兑换码不进
	// top_ups 表所以天然不计）。订阅成功会镜像到 top_ups，因此前端
	// 的"支付额度"展示使用 topup_money_cny/topup_money_usd 作为现金主账。
	topup, terr := model.SumAllTopUpsBetween(startTimestamp, endTimestamp, market)
	if terr != nil {
		common.SysError("GetLogsStat: SumAllTopUpsBetween failed: " + terr.Error())
	}
	// 同窗口内全平台月卡售出汇总（成功订阅订单）。金额不再叠加到支付额度展示，
	// 前端主要用 plan counts 渲染 "月卡售出 N 张" chip。失败不阻塞主指标。
	var subStat model.SubscriptionOrdersSummary
	var sterr error
	if market == "" || market == model.WalletMarketDomestic {
		subStat, sterr = model.SumSuccessfulSubscriptionOrdersBetween(startTimestamp, endTimestamp)
	}
	if sterr != nil {
		common.SysError("GetLogsStat: SumSuccessfulSubscriptionOrdersBetween failed: " + sterr.Error())
	}
	//tokenNum := model.SumUsedToken(logType, startTimestamp, endTimestamp, modelName, username, "")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"quota":                    stat.Quota,
			"usd_quota":                stat.UsdQuota,
			"enterprise_quota":         stat.EnterpriseQuota,
			"rpm":                      stat.Rpm,
			"tpm":                      stat.Tpm,
			"tpm_partial":              stat.TpmPartial,
			"topup_quota":              topup.TotalQuota,
			"topup_count":              topup.Count,
			"topup_money_cny":          topup.MoneyCNY,
			"topup_money_usd":          topup.MoneyUSD,
			"subscription_count":       subStat.Count,
			"subscription_money_cny":   subStat.MoneyCNY,
			"subscription_money_usd":   subStat.MoneyUSD,
			"subscription_plan_counts": subStat.Plans,
		},
	})
	return
}

func GetLogsSelfStat(c *gin.Context) {
	username := c.GetString("username")
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	quotaNum, err := model.SumUsedQuota(logType, startTimestamp, endTimestamp, modelName, username, tokenName, channel, group, middleware.GetSiteContext(c).Market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	//tokenNum := model.SumUsedToken(logType, startTimestamp, endTimestamp, modelName, username, tokenName)
	c.JSON(200, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"quota":            quotaNum.Quota,
			"usd_quota":        quotaNum.UsdQuota,
			"enterprise_quota": quotaNum.EnterpriseQuota,
			"rpm":              quotaNum.Rpm,
			"tpm":              quotaNum.Tpm,
			"tpm_partial":      quotaNum.TpmPartial,
			//"token": tokenNum,
		},
	})
	return
}

func DeleteHistoryLogs(c *gin.Context) {
	targetTimestamp, _ := strconv.ParseInt(c.Query("target_timestamp"), 10, 64)
	if targetTimestamp == 0 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "target timestamp is required",
		})
		return
	}
	count, err := model.DeleteOldLog(c.Request.Context(), targetTimestamp, 100)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
	return
}
