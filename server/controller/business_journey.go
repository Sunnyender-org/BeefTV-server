package controller

import (
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func journeyQuery(c *gin.Context) (model.BusinessJourneyQuery, bool) {
	dateRange, _, ok := parseBusinessDateRange(c)
	if !ok {
		return model.BusinessJourneyQuery{}, false
	}
	q := model.BusinessJourneyQuery{Source: strings.TrimSpace(c.Query("source")), Campaign: strings.TrimSpace(c.Query("campaign")), DateRange: dateRange, Market: c.DefaultQuery("market", model.BusinessMarketGlobal), View: c.DefaultQuery("view", "visitors"), Segment: c.DefaultQuery("segment", "all"), Search: strings.TrimSpace(c.Query("search")), Funnel: c.DefaultQuery("funnel", "activation"), Cohort: c.DefaultQuery("cohort", "register")}
	for name, dest := range map[string]*int{"window_days": &q.WindowDays, "limit": &q.Limit} {
		if s := c.Query(name); s != "" {
			v, err := strconv.Atoi(s)
			if err != nil || v <= 0 {
				common.ApiErrorMsg(c, "无效查询参数："+name)
				return q, false
			}
			*dest = v
		}
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	if q.Limit > 100 {
		q.Limit = 100
	}
	page := 1
	if s := c.Query("page"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 || v > 100000 {
			common.ApiErrorMsg(c, "无效分页参数")
			return q, false
		}
		page = v
	}
	q.Offset = (page - 1) * q.Limit
	if s := c.Query("include_internal"); s != "" {
		v, err := strconv.ParseBool(s)
		if err != nil {
			common.ApiErrorMsg(c, "无效内部账号筛选")
			return q, false
		}
		q.IncludeInternal = v
	}
	if s := c.Query("dropoff_step"); s != "" {
		v, err := strconv.Atoi(s)
		maxStep := 0
		if q.Funnel == "checkout" {
			maxStep = 1
		}
		if err != nil || v < 0 || v > maxStep {
			common.ApiErrorMsg(c, "无效流失步骤")
			return q, false
		}
		q.DropoffStep = &v
	}
	switch q.Segment {
	case "all", "anonymous", "registered", "paid", "registered_no_success", "success_unpaid", "failed", "stalled":
	default:
		common.ApiErrorMsg(c, "无效人群筛选")
		return q, false
	}
	return q, true
}
func GetBusinessJourney(c *gin.Context) {
	q, ok := journeyQuery(c)
	if !ok {
		return
	}
	v, err := model.BuildBusinessJourney(q)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, v)
}
func GetBusinessJourneyInsights(c *gin.Context) {
	q, ok := journeyQuery(c)
	if !ok {
		return
	}
	loc, err := time.LoadLocation(q.DateRange.Timezone)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	v, err := model.BuildBusinessJourneyInsights(q, loc, time.Now().Unix())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, v)
}
func GetBusinessJourneyTimeline(c *gin.Context) {
	q, ok := journeyQuery(c)
	if !ok {
		return
	}
	userID := 0
	if s := c.Query("user_id"); s != "" {
		v, e := strconv.Atoi(s)
		if e != nil || v <= 0 {
			common.ApiErrorMsg(c, "无效账号 ID")
			return
		}
		userID = v
	}
	limit := 100
	if s := c.Query("limit"); s != "" {
		v, e := strconv.Atoi(s)
		if e != nil || v <= 0 {
			common.ApiErrorMsg(c, "无效分页参数")
			return
		}
		limit = v
	}
	observationDays := 0
	if s := c.Query("observation_days"); s != "" {
		v, e := strconv.Atoi(s)
		if e != nil {
			common.ApiErrorMsg(c, "无效观察窗口")
			return
		}
		observationDays = v
	}
	v, err := model.BuildBusinessJourneyTimelineQuery(model.BusinessJourneyTimelineQuery{ObservationDays: observationDays, DateRange: q.DateRange, Market: q.Market, UserID: userID, VisitorID: strings.TrimSpace(c.Query("visitor_id")), Cursor: c.Query("cursor"), Limit: limit, IncludeInternal: q.IncludeInternal})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, v)
}
