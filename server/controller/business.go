package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	defaultBusinessTimezone  = "Asia/Shanghai"
	maxAnalyticsBatchSize    = 25
	maxAnalyticsRequestBytes = 256 * 1024
)

type analyticsEventRequest struct {
	OccurredAtMS   *int64         `json:"occurred_at_ms,omitempty"`
	Sequence       *int64         `json:"sequence,omitempty"`
	ObservedUserID *int           `json:"observed_user_id,omitempty"`
	EventID        string         `json:"event_id"`
	EventType      string         `json:"event_type"`
	EventKey       string         `json:"event_key"`
	EventLabel     string         `json:"event_label"`
	VisitorID      string         `json:"visitor_id"`
	SessionID      string         `json:"session_id"`
	Source         string         `json:"source"`
	Medium         string         `json:"medium"`
	Campaign       string         `json:"campaign"`
	AdID           string         `json:"ad_id"`
	Path           string         `json:"path"`
	Referrer       string         `json:"referrer"`
	MetadataText   string         `json:"metadata_text"`
	Metadata       map[string]any `json:"metadata"`
}

type analyticsBatchRequest struct {
	Events []analyticsEventRequest `json:"events"`
}

func GetBusinessSummary(c *gin.Context) {
	dateRange, loc, ok := parseBusinessDateRange(c)
	if !ok {
		return
	}
	market, valid := model.NormalizeBusinessMarketScope(c.DefaultQuery("market", model.BusinessMarketConsolidated))
	if !valid {
		common.ApiErrorMsg(c, "无效经营市场范围")
		return
	}
	resp, err := model.BuildBusinessSummary(dateRange, loc, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, resp)
}

func GetBusinessUsers(c *gin.Context) {
	dateRange, loc, ok := parseBusinessDateRange(c)
	if !ok {
		return
	}
	resp, err := model.BuildBusinessUserAnalytics(dateRange, loc)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, resp)
}

func GetBusinessRenewals(c *gin.Context) {
	dateRange, loc, ok := parseBusinessRenewalDateRange(c)
	if !ok {
		return
	}
	resp, err := model.BuildBusinessRenewalAnalytics(dateRange, loc)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, resp)
}

func parseBusinessRenewalDateRange(c *gin.Context) (model.BusinessDateRange, *time.Location, bool) {
	tz := strings.TrimSpace(c.DefaultQuery("tz", defaultBusinessTimezone))
	loc, err := time.LoadLocation(tz)
	if err != nil {
		common.ApiErrorMsg(c, "无效时区")
		return model.BusinessDateRange{}, nil, false
	}
	rangeKey := strings.TrimSpace(c.DefaultQuery("range", "90d"))
	var earliest time.Time
	if rangeKey == "all" {
		earliest, err = model.EarliestSubscriptionRenewalCycleTime(loc)
		if err != nil {
			common.ApiError(c, err)
			return model.BusinessDateRange{}, nil, false
		}
	}
	dateRange, err := model.ResolveBusinessRenewalDateRange(
		rangeKey,
		c.Query("start"),
		c.Query("end"),
		loc,
		time.Now(),
		earliest,
	)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return model.BusinessDateRange{}, nil, false
	}
	return dateRange, loc, true
}

// BackfillBusinessRenewalCycles is an explicit, idempotent admin operation.
// It is intentionally not run at startup because it writes historical rows.
func BackfillBusinessRenewalCycles(c *gin.Context) {
	var req struct {
		ExpectedSafeCandidates  *int64 `json:"expected_safe_candidates"`
		ExpectedExistingRepairs *int64 `json:"expected_existing_repairs"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.ExpectedSafeCandidates == nil || req.ExpectedExistingRepairs == nil || *req.ExpectedSafeCandidates < 0 || *req.ExpectedExistingRepairs < 0 {
		common.ApiErrorMsg(c, "请先预览并确认安全回填数量")
		return
	}
	created, err := model.BackfillSubscriptionRenewalCyclesIfPreviewMatches(*req.ExpectedSafeCandidates, *req.ExpectedExistingRepairs)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"created": created})
}

// PreviewBusinessRenewalBackfill exposes the exact aggregate write plan and
// never mutates renewal cycles.
func PreviewBusinessRenewalBackfill(c *gin.Context) {
	preview, err := model.PreviewSubscriptionRenewalBackfill()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, preview)
}

func GetBusinessFunnel(c *gin.Context) {
	dateRange, _, ok := parseBusinessDateRange(c)
	if !ok {
		return
	}
	resp, err := model.BuildBusinessFunnel(dateRange)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, resp)
}

func GetBusinessActivities(c *gin.Context) {
	dateRange, loc, ok := parseBusinessDateRange(c)
	if !ok {
		return
	}
	resp, err := model.BuildBusinessActivities(dateRange, loc, model.BusinessActivityFilter{
		ActivityType: strings.TrimSpace(c.Query("activity_type")),
		ActivityKey:  strings.TrimSpace(c.Query("activity_key")),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, resp)
}

func RecordAnalyticsEvent(c *gin.Context) {
	var req analyticsEventRequest
	if !decodeAnalyticsRequest(c, &req) {
		return
	}
	event, ok := analyticsEventFromRequest(req, analyticsContextFromRequest(c))
	if !ok {
		analyticsAPIError(c, http.StatusUnprocessableEntity, "不支持的事件类型")
		return
	}
	if err := model.RecordAnalyticsEvent(event); err != nil {
		common.SysError("record analytics event failed: " + err.Error())
		analyticsAPIError(c, http.StatusInternalServerError, "记录分析事件失败")
		return
	}
	common.ApiSuccess(c, gin.H{"event_id": event.EventID})
}

func RecordAnalyticsEvents(c *gin.Context) {
	var req analyticsBatchRequest
	if !decodeAnalyticsRequest(c, &req) {
		return
	}
	if len(req.Events) == 0 || len(req.Events) > maxAnalyticsBatchSize {
		analyticsAPIError(c, http.StatusBadRequest, "批量事件数量必须在 1 到 25 之间")
		return
	}
	ctx := analyticsContextFromRequest(c)
	events := make([]*model.AnalyticsEvent, 0, len(req.Events))
	for _, eventRequest := range req.Events {
		event, ok := analyticsEventFromRequest(eventRequest, ctx)
		if !ok {
			analyticsAPIError(c, http.StatusUnprocessableEntity, "不支持的事件类型")
			return
		}
		events = append(events, event)
	}
	if err := model.RecordAnalyticsEvents(events); err != nil {
		common.SysError("record analytics events failed: " + err.Error())
		analyticsAPIError(c, http.StatusInternalServerError, "记录分析事件失败")
		return
	}
	eventIDs := make([]string, 0, len(events))
	for _, event := range events {
		eventIDs = append(eventIDs, event.EventID)
	}
	common.ApiSuccess(c, gin.H{
		"accepted":  len(events),
		"event_ids": eventIDs,
	})
}

func decodeAnalyticsRequest(c *gin.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxAnalyticsRequestBytes)
	if err := common.DecodeJson(c.Request.Body, target); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			analyticsAPIError(c, http.StatusRequestEntityTooLarge, "请求体过大")
			return false
		}
		analyticsAPIError(c, http.StatusBadRequest, "参数错误")
		return false
	}
	return true
}

func analyticsAPIError(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"success": false,
		"message": message,
	})
}

func analyticsEventFromRequest(req analyticsEventRequest, ctx model.AnalyticsRequestContext) (*model.AnalyticsEvent, bool) {
	req.EventType = strings.TrimSpace(req.EventType)
	if !model.IsPublicAnalyticsEventType(req.EventType) {
		return nil, false
	}
	// Capture time and order are client observations, never server result facts.
	var occurredAtMS, sequence int64
	now := time.Now().UnixMilli()
	if req.OccurredAtMS != nil {
		if *req.OccurredAtMS < now-24*60*60*1000 || *req.OccurredAtMS > now+5*60*1000 {
			return nil, false
		}
		occurredAtMS = *req.OccurredAtMS
	}
	if req.Sequence != nil {
		if *req.Sequence < 0 || *req.Sequence > 1_000_000_000 {
			return nil, false
		}
		sequence = *req.Sequence
	}
	userID := ctx.UserID
	if req.ObservedUserID != nil && *req.ObservedUserID != userID {
		// A batch captured before logout/account switching must not inherit
		// the account that happens to submit it later.
		userID = 0
	}
	for _, prefix := range []string{"model_success:", "api_key_created:", "checkout_created:"} {
		if strings.HasPrefix(strings.TrimSpace(req.EventID), prefix) {
			return nil, false
		}
	}
	metadataText := strings.TrimSpace(req.MetadataText)
	if len(req.Metadata) > 0 {
		if data, err := common.Marshal(req.Metadata); err == nil {
			metadataText = string(data)
		}
	}
	// Keep the resolved site with public events so shared analytics can be
	// separated by market. Client metadata cannot choose the event's site.
	metadata := map[string]any{}
	if metadataText != "" {
		if err := common.UnmarshalJsonStr(metadataText, &metadata); err != nil {
			// Older clients could send plain text here. Preserve it without
			// rejecting otherwise valid sibling events in the batch.
			metadata = map[string]any{"legacy_metadata_text": metadataText}
		}
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	delete(metadata, "terminal")
	delete(metadata, "result")
	delete(metadata, "server_verified")
	metadata["market"] = ctx.Market
	metadata["entry_host"] = ctx.EntryHost
	data, err := common.Marshal(metadata)
	if err != nil {
		return nil, false
	}
	metadataText = string(data)
	return &model.AnalyticsEvent{
		EventID:    strings.TrimSpace(req.EventID),
		EventType:  req.EventType,
		EventKey:   model.CanonicalAnalyticsEntryKey(req.EventKey),
		EventLabel: strings.TrimSpace(req.EventLabel),
		VisitorID:  businessFirstNonEmpty(strings.TrimSpace(req.VisitorID), ctx.VisitorID),
		SessionID:  businessFirstNonEmpty(strings.TrimSpace(req.SessionID), ctx.SessionID),
		// Only the session cookie can name the user behind a public event.
		UserID:       userID,
		OccurredAtMS: occurredAtMS,
		Sequence:     sequence,
		Source:       businessFirstNonEmpty(strings.TrimSpace(req.Source), ctx.Source),
		Medium:       businessFirstNonEmpty(strings.TrimSpace(req.Medium), ctx.Medium),
		Campaign:     businessFirstNonEmpty(strings.TrimSpace(req.Campaign), ctx.Campaign),
		AdID:         businessFirstNonEmpty(strings.TrimSpace(req.AdID), ctx.AdID),
		Market:       ctx.Market,
		EntryHost:    ctx.EntryHost,
		Path:         businessFirstNonEmpty(strings.TrimSpace(req.Path), ctx.Path),
		Referrer:     businessFirstNonEmpty(strings.TrimSpace(req.Referrer), ctx.Referrer),
		MetadataText: metadataText,
	}, true
}

func ListBusinessCosts(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if page <= 0 {
		page = 1
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, total, err := model.ListBusinessCostEntries(model.BusinessCostListFilter{
		StartDate: strings.TrimSpace(c.Query("start")),
		EndDate:   strings.TrimSpace(c.Query("end")),
		Status:    strings.TrimSpace(c.Query("status")),
		Source:    strings.TrimSpace(c.Query("source")),
		Offset:    (page - 1) * limit,
		Limit:     limit,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items": rows,
		"total": total,
		"page":  page,
		"limit": limit,
	})
}

func CreateBusinessCost(c *gin.Context) {
	var req model.BusinessCostEntry
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	if err := model.CreateBusinessCostEntry(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, req)
}

func UpdateBusinessCost(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "无效 ID")
		return
	}
	var req model.BusinessCostEntry
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	if err := model.UpdateBusinessCostEntry(id, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": id})
}

func DeleteBusinessCost(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "无效 ID")
		return
	}
	if err := model.DeleteBusinessCostEntry(id); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": id})
}

func SyncBusinessLark(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	result, err := model.SyncBusinessLarkBase(ctx)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func analyticsContextFromRequest(c *gin.Context) model.AnalyticsRequestContext {
	site := middleware.GetSiteContext(c)
	visitorID, _ := c.Cookie("beefapi_visitor_id")
	sessionID, _ := c.Cookie("beefapi_session_id")
	sourceCookie, _ := c.Cookie("beefapi_source")
	mediumCookie, _ := c.Cookie("beefapi_medium")
	campaignCookie, _ := c.Cookie("beefapi_campaign")
	adIDCookie, _ := c.Cookie("beefapi_ad_id")
	answerSlugCookie, _ := c.Cookie("beefapi_answer_slug")
	return model.AnalyticsRequestContext{
		VisitorID:  strings.TrimSpace(visitorID),
		SessionID:  strings.TrimSpace(sessionID),
		UserID:     analyticsSessionUserID(c),
		Source:     businessFirstNonEmpty(strings.TrimSpace(c.Query("utm_source")), strings.TrimSpace(sourceCookie)),
		Medium:     businessFirstNonEmpty(strings.TrimSpace(c.Query("utm_medium")), strings.TrimSpace(mediumCookie)),
		Campaign:   businessFirstNonEmpty(strings.TrimSpace(c.Query("utm_campaign")), strings.TrimSpace(campaignCookie)),
		AdID:       businessFirstNonEmpty(strings.TrimSpace(c.Query("ad_id")), strings.TrimSpace(c.Query("utm_content")), strings.TrimSpace(adIDCookie)),
		Path:       strings.TrimSpace(c.GetHeader("X-Analytics-Path")),
		Referrer:   strings.TrimSpace(c.GetHeader("Referer")),
		UserAgent:  c.Request.UserAgent(),
		IP:         c.ClientIP(),
		AnswerSlug: strings.TrimSpace(answerSlugCookie),
		Market:     site.Market,
		Locale:     site.Locale,
		EntryHost:  site.EntryHost,
	}
}

func RecordAnalyticsRegistration(c *gin.Context, userID int) {
	model.RecordAnalyticsRegistration(userID, analyticsContextFromRequest(c))
	service.RecordXAdsRegistration(c.Request)
}

// analyticsSessionUserID resolves the logged-in user for public analytics
// events. It never aborts: an anonymous visit is a valid analytics input.
func analyticsSessionUserID(c *gin.Context) int {
	userID, ok := middleware.SessionUserID(c)
	if !ok {
		return 0
	}
	return userID
}

func parseBusinessDateRange(c *gin.Context) (model.BusinessDateRange, *time.Location, bool) {
	tz := strings.TrimSpace(c.DefaultQuery("tz", defaultBusinessTimezone))
	loc, err := time.LoadLocation(tz)
	if err != nil {
		common.ApiErrorMsg(c, "无效时区")
		return model.BusinessDateRange{}, nil, false
	}
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	rangeKey := strings.TrimSpace(c.DefaultQuery("range", "7d"))
	var startDay time.Time
	var endDay time.Time
	switch rangeKey {
	case "90d":
		startDay = today.AddDate(0, 0, -89)
		endDay = today
	case "30d":
		startDay = today.AddDate(0, 0, -29)
		endDay = today
	case "custom":
		startText := strings.TrimSpace(c.Query("start"))
		endText := strings.TrimSpace(c.Query("end"))
		if startText == "" || endText == "" {
			common.ApiErrorMsg(c, "custom range requires start and end")
			return model.BusinessDateRange{}, nil, false
		}
		startDay, err = time.ParseInLocation("2006-01-02", startText, loc)
		if err != nil {
			common.ApiErrorMsg(c, "start 必须是 YYYY-MM-DD")
			return model.BusinessDateRange{}, nil, false
		}
		endDay, err = time.ParseInLocation("2006-01-02", endText, loc)
		if err != nil {
			common.ApiErrorMsg(c, "end 必须是 YYYY-MM-DD")
			return model.BusinessDateRange{}, nil, false
		}
	default:
		startDay = today.AddDate(0, 0, -6)
		endDay = today
	}
	if endDay.Before(startDay) {
		common.ApiErrorMsg(c, "end must be after start")
		return model.BusinessDateRange{}, nil, false
	}
	days := int(endDay.Sub(startDay).Hours()/24) + 1
	if days > 90 {
		common.ApiErrorMsg(c, "range cannot exceed 90 days")
		return model.BusinessDateRange{}, nil, false
	}
	startTimestamp := startDay.Unix()
	endTimestamp := endDay.AddDate(0, 0, 1).Add(-time.Second).Unix()
	return model.BusinessDateRange{
		StartDate:      startDay.Format("2006-01-02"),
		EndDate:        endDay.Format("2006-01-02"),
		StartTimestamp: startTimestamp,
		EndTimestamp:   endTimestamp,
		Timezone:       tz,
	}, loc, true
}

func businessFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
