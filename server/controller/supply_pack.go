package controller

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

func parseSupplyPackStatsTime(c *gin.Context, key string, fallback int64) (int64, bool) {
	raw := c.Query(key)
	if raw == "" {
		return fallback, true
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		common.ApiErrorMsg(c, key+" 参数无效")
		return 0, false
	}
	return value, true
}

func GetSupplyPackStats(c *gin.Context) {
	setting := operation_setting.GetSupplyPackSetting().Normalized()
	productKey := setting.Key
	if raw := c.Query("key"); raw != "" {
		productKey = operation_setting.NormalizeSupplyPackKey(raw)
		newUserSetting := operation_setting.GetNewUserPackSetting().Normalized()
		if productKey == newUserSetting.Key {
			setting = newUserSetting
		}
	}
	if err := operation_setting.ValidateSupplyPackKey(productKey); err != nil {
		common.ApiError(c, err)
		return
	}

	startAt, ok := parseSupplyPackStatsTime(c, "start_at", setting.StartAt)
	if !ok {
		return
	}
	endAt, ok := parseSupplyPackStatsTime(c, "end_at", setting.EndAt)
	if !ok {
		return
	}
	if startAt > 0 && endAt > 0 && endAt < startAt {
		common.ApiErrorMsg(c, "end_at 不能早于 start_at")
		return
	}

	summary, err := model.GetSupplyPackSalesSummary(productKey, startAt, endAt)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	pageInfo := common.GetPageQuery(c)
	records, total, err := model.ListSupplyPackSalesRecords(productKey, startAt, endAt, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(records)

	common.ApiSuccess(c, gin.H{
		"setting":     setting,
		"product_key": productKey,
		"start_at":    startAt,
		"end_at":      endAt,
		"summary":     summary,
		"records":     pageInfo,
	})
}
