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

func GetAllLogs(c *gin.Context) {
	market, valid := adminMarketQuery(c)
	if !valid {
		return
	}
	pageInfo := common.GetPageQuery(c)
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	username := strings.TrimSpace(c.Query("username"))
	tokenName := c.Query("token_name")
	modelName := strings.TrimSpace(c.Query("model_name"))
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	requestId := strings.TrimSpace(c.Query("request_id"))
	includeDeferred, _ := strconv.ParseBool(c.Query("include_deferred"))
	getLogs := model.GetAllLogs
	switch c.Query("view") {
	case "requests":
		getLogs = model.GetAllUsageLogs
	case "overview":
		getLogs = model.GetAllConsoleLogs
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
	modelName := strings.TrimSpace(c.Query("model_name"))
	group := c.Query("group")
	requestId := strings.TrimSpace(c.Query("request_id"))
	includeDeferred, _ := strconv.ParseBool(c.Query("include_deferred"))
	getLogs := model.GetUserLogs
	switch c.Query("view") {
	case "requests":
		getLogs = model.GetUserUsageLogs
	case "overview":
		getLogs = model.GetUserConsoleLogs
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
	username := strings.TrimSpace(c.Query("username"))
	modelName := strings.TrimSpace(c.Query("model_name"))
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	stat, err := model.SumUsedQuota(logType, startTimestamp, endTimestamp, modelName, username, tokenName, channel, group, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// 同窗口内的在线支付统计（admin 视角，扣除兑换码——兑换码不进 top_ups 表
	// 所以天然不计）。按用户名筛选时仅汇总该用户的支付记录；查不到该用户时返回
	// 零值，若查库出错则显式标记 topup_error=true，绝不把故障伪装成 ¥0.00。
	var topup model.UserTopUpSummary
	var terr error
	var subStat model.SubscriptionOrdersSummary
	var sterr error
	topupError := false
	if username != "" {
		userIDs, uerr := model.FindUserIDsByUsername(username)
		if uerr != nil {
			topupError = true
			common.SysError("GetLogsStat: FindUserIDsByUsername failed: " + uerr.Error())
		} else if len(userIDs) > 0 {
			topup, terr = model.SumTopUpsForUsersBetween(userIDs, startTimestamp, endTimestamp, market)
			if terr != nil {
				topupError = true
				common.SysError("GetLogsStat: SumTopUpsForUsersBetween failed: " + terr.Error())
			}
			if market == "" || market == model.WalletMarketDomestic {
				subStat, sterr = model.SumSuccessfulSubscriptionOrdersForUsersBetween(userIDs, startTimestamp, endTimestamp)
			}
			if sterr != nil {
				common.SysError("GetLogsStat: SumSuccessfulSubscriptionOrdersForUsersBetween failed: " + sterr.Error())
			}
			if market == "" || market == model.WalletMarketEnterprise || market == model.WalletMarketGlobal {
				btCurrency := ""
				if market == model.WalletMarketGlobal {
					btCurrency = "USD"
				} else if market == model.WalletMarketEnterprise {
					btCurrency = "CNY"
				}
				btSub, bterr := model.SumSuccessfulBeefTVMembershipOrdersForUsersCurrencyBetween(userIDs, startTimestamp, endTimestamp, btCurrency)
				if bterr != nil {
					topupError = true
					common.SysError("GetLogsStat: SumSuccessfulBeefTVMembershipOrdersForUsersCurrencyBetween failed: " + bterr.Error())
				} else if btSub.Count > 0 {
					topup.Count += btSub.Count
					topup.MoneyCNY += btSub.MoneyCNY
					topup.MoneyUSD += btSub.MoneyUSD
					subStat = model.MergeSubscriptionOrdersSummary(subStat, btSub)
				}
			}
		}
	} else {
		topup, terr = model.SumAllTopUpsBetween(startTimestamp, endTimestamp, market)
		if terr != nil {
			topupError = true
			common.SysError("GetLogsStat: SumAllTopUpsBetween failed: " + terr.Error())
		}
		// 同窗口内全平台月卡与 BeefTV 会员售出汇总（成功订阅/会员订单）。
		// 传统月卡在支付完成时已镜像进 top_ups；BeefTV 会员独立订单不进 top_ups，
		// 因此需把 BeefTV 会员实付金额与单量补入支付额度，并一并展示在会员售出结构 chip。
		if market == "" || market == model.WalletMarketDomestic {
			subStat, sterr = model.SumSuccessfulSubscriptionOrdersBetween(startTimestamp, endTimestamp)
		}
		if sterr != nil {
			common.SysError("GetLogsStat: SumSuccessfulSubscriptionOrdersBetween failed: " + sterr.Error())
		}
		if market == "" || market == model.WalletMarketEnterprise || market == model.WalletMarketGlobal {
			btCurrency := ""
			if market == model.WalletMarketGlobal {
				btCurrency = "USD"
			} else if market == model.WalletMarketEnterprise {
				btCurrency = "CNY"
			}
			btSub, bterr := model.SumSuccessfulBeefTVMembershipOrdersForCurrencyBetween(startTimestamp, endTimestamp, btCurrency)
			if bterr != nil {
				topupError = true
				common.SysError("GetLogsStat: SumSuccessfulBeefTVMembershipOrdersForCurrencyBetween failed: " + bterr.Error())
			} else if btSub.Count > 0 {
				topup.Count += btSub.Count
				topup.MoneyCNY += btSub.MoneyCNY
				topup.MoneyUSD += btSub.MoneyUSD
				subStat = model.MergeSubscriptionOrdersSummary(subStat, btSub)
			}
		}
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
			"topup_error":              topupError,
			"subscription_count":       subStat.Count,
			"subscription_money_cny":   subStat.MoneyCNY,
			"subscription_money_usd":   subStat.MoneyUSD,
			"subscription_plan_counts": subStat.Plans,
		},
	})
	return
}

func GetLogsSelfStat(c *gin.Context) {
	userId := c.GetInt("id")
	if userId <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "无权访问该统计",
		})
		return
	}
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	tokenName := c.Query("token_name")
	modelName := strings.TrimSpace(c.Query("model_name"))
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	requestId := strings.TrimSpace(c.Query("request_id"))
	market := middleware.GetSiteContext(c).Market
	var tokenID int
	if raw, selected := c.GetQuery("token_id"); selected && strings.TrimSpace(raw) != "" {
		parsedID, parseErr := strconv.Atoi(strings.TrimSpace(raw))
		if parseErr != nil || parsedID <= 0 {
			keyUsageError(c, 400, "Invalid API key selection")
			return
		}
		tokenID = parsedID
	}
	quotaNum, err := model.SumUserUsedQuota(userId, logType, startTimestamp, endTimestamp, modelName, tokenName, tokenID, channel, group, requestId, market)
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
