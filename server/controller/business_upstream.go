package controller

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

var businessMonthPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

// GetBusinessUpstreamMargin returns the monthly upstream cloud cost vs local net
// consumption reconciliation (starting with Tencent Cloud VOD / MaaS / MPS).
func GetBusinessUpstreamMargin(c *gin.Context) {
	tz := strings.TrimSpace(c.DefaultQuery("tz", defaultBusinessTimezone))
	if _, err := time.LoadLocation(tz); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效时区"})
		return
	}
	// Cloud monthly bills follow China Standard Time (Asia/Shanghai); anchor the
	// local consumption reconciliation window to Asia/Shanghai so arbitrary tz
	// parameters cannot shift 8 hours across month boundaries.
	loc, err := time.LoadLocation(defaultBusinessTimezone)
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	provider := strings.ToLower(strings.TrimSpace(c.DefaultQuery("provider", "tencent")))
	switch provider {
	case "all", "tencent", "byteplus":
	default:
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "不支持的供应商，仅支持 all、tencent 或 byteplus"})
		return
	}
	month := strings.TrimSpace(c.Query("month"))
	if month == "" {
		month = service.DefaultUpstreamReviewMonth(time.Now(), loc)
	}
	if !businessMonthPattern.MatchString(month) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "month 必须是 YYYY-MM 格式"})
		return
	}
	parsedMonth, err := time.ParseInLocation("2006-01", month, loc)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效月份"})
		return
	}
	nowLocal := time.Now().In(loc)
	currentMonthStart := time.Date(nowLocal.Year(), nowLocal.Month(), 1, 0, 0, 0, 0, loc)
	if parsedMonth.After(currentMonthStart) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "不能查询未来月份"})
		return
	}

	refreshParam := strings.ToLower(strings.TrimSpace(c.Query("refresh")))
	forceRefresh := refreshParam == "1" || refreshParam == "true"

	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()

	report, err := service.BuildUpstreamMarginReportForProvider(ctx, provider, month, loc, forceRefresh)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, report)
}
