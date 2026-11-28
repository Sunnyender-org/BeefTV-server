package model

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

// All journey surfaces consume the same bounded projection. Raw events are never
// rewritten when an anonymous prefix can be associated with a signed-in account.
const journeyEventBudget = 200000

type journeyPerson struct {
	key          string
	userID       int
	visitors     map[string]bool
	events       []AnalyticsEvent
	registeredAt int64
	firstSuccess int64
	firstSeen    int64
	conflict     bool
	payments     []journeyPayment
	username     string
	source       string
	campaign     string
}
type journeyData struct {
	people  []*journeyPerson
	market  string
	now     int64
	legacy  int
	unknown int
}

func normalizeJourneyQuery(q BusinessJourneyQuery) (BusinessJourneyQuery, error) {
	if q.Market == "" {
		q.Market = BusinessMarketGlobal
	}
	if _, ok := NormalizeBusinessMarketScope(q.Market); !ok {
		return q, errors.New("无效经营市场范围")
	}
	if q.View == "" {
		q.View = "visitors"
	}
	if q.View != "users" && q.View != "visitors" {
		return q, errors.New("无效旅程视角")
	}
	if q.WindowDays == 0 {
		q.WindowDays = 7
	}
	if q.WindowDays != 1 && q.WindowDays != 7 && q.WindowDays != 30 {
		return q, errors.New("观察窗口仅支持 1、7、30 天")
	}
	if q.Funnel == "" {
		q.Funnel = "activation"
	}
	if q.Funnel != "registration" && q.Funnel != "activation" && q.Funnel != "payment" && q.Funnel != "checkout" {
		return q, errors.New("无效转化路径")
	}
	if q.Cohort == "" {
		q.Cohort = "register"
	}
	if q.Cohort != "register" && q.Cohort != "visit" {
		return q, errors.New("无效留存人群")
	}
	if q.DateRange.EndTimestamp < q.DateRange.StartTimestamp || q.DateRange.EndTimestamp-q.DateRange.StartTimestamp > 91*86400 {
		return q, errors.New("旅程查询时间范围不得超过 90 天")
	}
	q.Limit = normalizeBusinessJourneyLimit(q.Limit)
	if q.Offset < 0 {
		q.Offset = 0
	}
	return q, nil
}
func journeyMarketQuery(db *gorm.DB, market string) *gorm.DB {
	if market != "" && market != BusinessMarketConsolidated {
		return db.Where("market = ?", market)
	}
	return db
}
func journeySessionKey(e AnalyticsEvent) string {
	if e.SessionID == "" || e.VisitorID == "" {
		return ""
	}
	return e.VisitorID + "\x00" + e.SessionID
}
func journeyTimeMS(e AnalyticsEvent) int64 {
	if e.OccurredAtMS > 0 {
		return e.OccurredAtMS
	}
	return e.CreatedAt * 1000
}
func journeyAt(e AnalyticsEvent) int64 { return journeyTimeMS(e) / 1000 }
func journeyEventLess(a, b AnalyticsEvent) bool {
	if journeyTimeMS(a) != journeyTimeMS(b) {
		return journeyTimeMS(a) < journeyTimeMS(b)
	}
	// A total order is essential: mixing sequence for same-session pairs and ID
	// for other pairs produces comparison cycles for interleaved tabs.
	sa, sb := a.SessionID, b.SessionID
	if sa != sb {
		return sa < sb
	}
	if a.Sequence != b.Sequence {
		return a.Sequence < b.Sequence
	}
	return a.Id < b.Id
}
func journeyActive(e AnalyticsEvent) bool {
	return e.EventType == AnalyticsEventPageView || e.EventType == AnalyticsEventClick || e.EventType == AnalyticsEventEntryClick || e.EventType == AnalyticsEventExperienceStart || e.EventType == AnalyticsEventExperienceSuccess || e.EventType == AnalyticsEventExperienceFailure || e.EventType == "action_failure"
}
func journeyMeaningful(e AnalyticsEvent) bool {
	return journeyActive(e) || e.EventType == AnalyticsEventRegister || e.EventType == "model_success" || e.EventType == "api_key_created" || e.EventType == "checkout_created" || e.EventType == AnalyticsEventTopUp || e.EventType == AnalyticsEventSubscription
}
func journeySuccess(e AnalyticsEvent) bool { return e.EventType == "model_success" }

func loadJourneyData(q BusinessJourneyQuery, now int64, follow bool) (journeyData, error) {
	data := journeyData{market: q.Market, now: now}
	end := q.DateRange.EndTimestamp
	if follow {
		end += int64(max(q.WindowDays, 8)) * 86400
	}
	if end > now {
		end = now
	}
	var events []AnalyticsEvent
	// The 30-minute prefix resolves only active session boundaries at the left edge.
	db := journeyMarketQuery(DB.Model(&AnalyticsEvent{}), q.Market).Where("created_at >= ? AND created_at <= ?", q.DateRange.StartTimestamp-86400, min(end+86400, now))
	if q.onlyVisitorID != "" {
		db = db.Where("visitor_id = ?", q.onlyVisitorID)
	}
	if q.onlyUserID > 0 {
		related := DB.Model(&AnalyticsEvent{}).Select("visitor_id").Where("user_id = ? AND visitor_id <> ''", q.onlyUserID)
		db = db.Where("user_id = ? OR visitor_id IN (?)", q.onlyUserID, related)
	}
	if err := db.Order("created_at, id").Limit(journeyEventBudget + 1).Find(&events).Error; err != nil {
		return data, err
	}
	if len(events) > journeyEventBudget {
		return data, errors.New("所选范围事件过多，请缩短时间范围后重试")
	}
	filtered := events[:0]
	for _, e := range events {
		if journeyAt(e) >= q.DateRange.StartTimestamp-1800 && journeyAt(e) <= end {
			filtered = append(filtered, e)
		}
	}
	events = filtered
	sessionUsers := map[string]map[int]bool{}
	firstAuth := map[string]int64{}
	visitorUsers := map[string]map[int]bool{}
	add := func(e AnalyticsEvent, uid int, at int64) {
		if uid <= 0 {
			return
		}
		if e.VisitorID != "" {
			if visitorUsers[e.VisitorID] == nil {
				visitorUsers[e.VisitorID] = map[int]bool{}
			}
			visitorUsers[e.VisitorID][uid] = true
		}
		sk := journeySessionKey(e)
		if sk == "" {
			return
		}
		if sessionUsers[sk] == nil {
			sessionUsers[sk] = map[int]bool{}
		}
		sessionUsers[sk][uid] = true
		if firstAuth[sk] == 0 || at < firstAuth[sk] {
			firstAuth[sk] = at
		}
	}
	visitorSet := map[string]bool{}
	userSet := map[int]bool{}
	for _, e := range events {
		if e.VisitorID != "" {
			visitorSet[e.VisitorID] = true
		}
		if e.UserID > 0 {
			userSet[e.UserID] = true
		}
		add(e, e.UserID, journeyAt(e))
	}
	// Only exact registration-session evidence can associate legacy anonymous
	// rows. An attribution's visitor ID alone is never account ownership.
	attrs := []AnalyticsUserAttribution{}
	visitors := sortedJourneyStrings(visitorSet)
	for i := 0; i < len(visitors); i += 500 {
		var rows []AnalyticsUserAttribution
		if err := DB.Where("visitor_id IN ?", visitors[i:min(i+500, len(visitors))]).Find(&rows).Error; err != nil {
			return data, err
		}
		attrs = append(attrs, rows...)
	}
	for _, a := range attrs {
		userSet[a.UserID] = true
		if a.SessionID != "" && a.RegisteredAt > 0 {
			add(AnalyticsEvent{VisitorID: a.VisitorID, SessionID: a.SessionID}, a.UserID, a.RegisteredAt)
		}
	}
	// Resolve conflicting sign-ins across the whole relevant session, not only
	// the visible date range. This reads identity columns via visitor indexes.
	for i := 0; i < len(visitors); i += 500 {
		var rows []AnalyticsEvent
		if err := DB.Model(&AnalyticsEvent{}).Select("visitor_id, session_id, user_id, MIN(created_at) AS created_at").Where("visitor_id IN ? AND user_id > 0", visitors[i:min(i+500, len(visitors))]).Group("visitor_id, session_id, user_id").Find(&rows).Error; err != nil {
			return data, err
		}
		for _, e := range rows {
			add(e, e.UserID, journeyAt(e))
		}
	}
	excluded := map[int]struct{}{}
	if !q.IncludeInternal {
		var err error
		excluded, err = businessInternalUserIDSet()
		if err != nil {
			return data, err
		}
	}
	people := map[string]*journeyPerson{}
	for _, e := range events {
		uid := e.UserID
		sk := journeySessionKey(e)
		if uid == 0 && sk != "" && len(sessionUsers[sk]) == 1 && journeyAt(e) <= firstAuth[sk] && firstAuth[sk]-journeyAt(e) <= 1800 {
			for id := range sessionUsers[sk] {
				uid = id
			}
		}
		if _, blocked := excluded[uid]; blocked && uid > 0 {
			continue
		}
		if e.VisitorID == "" && uid <= 0 {
			continue
		}
		key := "v:" + e.VisitorID
		if q.View == "users" && uid <= 0 {
			continue
		}
		if (q.View == "users" || q.View == "resolved" || e.VisitorID == "") && uid > 0 {
			key = fmt.Sprintf("u:%d", uid)
		}
		p := people[key]
		if p == nil {
			p = &journeyPerson{key: key, visitors: map[string]bool{}}
			people[key] = p
		}
		if e.VisitorID != "" {
			p.visitors[e.VisitorID] = true
		}
		if uid > 0 {
			if p.userID > 0 && p.userID != uid {
				p.conflict = true
			}
			if !p.conflict {
				p.userID = uid
			}
		}
		if q.View == "visitors" && len(visitorUsers[e.VisitorID]) > 1 {
			p.conflict = true
		}
		p.events = append(p.events, e)
		if e.OccurredAtMS == 0 {
			data.legacy++
		}
		if journeyActive(e) && (p.firstSeen == 0 || journeyAt(e) < p.firstSeen) {
			p.firstSeen = journeyAt(e)
		}
		if e.EventType == AnalyticsEventRegister && (p.registeredAt == 0 || journeyAt(e) < p.registeredAt) {
			p.registeredAt = journeyAt(e)
		}
	}
	// Cohorts must include registrations that never emitted a browser event.
	// These are account facts, not invented page views or timeline events.
	if q.View != "visitors" {
		var registrations []AnalyticsUserAttribution
		regQuery := DB.Where("registered_at >= ? AND registered_at <= ?", q.DateRange.StartTimestamp, q.DateRange.EndTimestamp)
		if q.Market != BusinessMarketConsolidated {
			regQuery = regQuery.Where("signup_market = ?", q.Market)
		}
		if q.onlyUserID > 0 {
			regQuery = regQuery.Where("user_id = ?", q.onlyUserID)
		}
		if err := regQuery.Limit(10001).Find(&registrations).Error; err != nil {
			return data, err
		}
		if len(registrations) > 10000 {
			return data, errors.New("所选注册人群过多，请缩短时间范围")
		}
		for _, a := range registrations {
			if _, blocked := excluded[a.UserID]; blocked || a.UserID <= 0 {
				continue
			}
			key := fmt.Sprintf("u:%d", a.UserID)
			p := people[key]
			if p == nil {
				p = &journeyPerson{key: key, userID: a.UserID, visitors: map[string]bool{}}
				people[key] = p
			}
			p.registeredAt = a.RegisteredAt
			p.source = a.FirstSource
			p.campaign = a.FirstCampaign
		}
	}
	ids := []int{}
	for _, p := range people {
		if p.conflict {
			p.userID = 0
			p.registeredAt = 0
		}
		if p.userID > 0 {
			ids = append(ids, p.userID)
		}
	}
	attrByUser := map[int]AnalyticsUserAttribution{}
	for i := 0; i < len(ids); i += 500 {
		var rows []AnalyticsUserAttribution
		if err := DB.Where("user_id IN ?", ids[i:min(i+500, len(ids))]).Find(&rows).Error; err != nil {
			return data, err
		}
		for _, a := range rows {
			attrByUser[a.UserID] = a
		}
	}
	names, err := businessJourneyUsernames(ids)
	if err != nil {
		return data, err
	}
	payments, err := loadJourneyPayments(ids, q.Market, now)
	if err != nil {
		return data, err
	}
	// First observed visit is a historical fact, not MIN within the selected range.
	firstVisitor := map[string]int64{}
	firstUser := map[int]int64{}
	for i := 0; i < len(visitors); i += 500 {
		var rows []struct {
			VisitorID string
			At        int64
		}
		db := journeyMarketQuery(DB.Model(&AnalyticsEvent{}), q.Market).Where("visitor_id IN ? AND event_type IN ?", visitors[i:min(i+500, len(visitors))], []string{AnalyticsEventPageView, AnalyticsEventClick, AnalyticsEventEntryClick})
		if err := db.Select("visitor_id, MIN(CASE WHEN occurred_at_ms > 0 THEN occurred_at_ms ELSE created_at * 1000 END) AS at").Group("visitor_id").Find(&rows).Error; err != nil {
			return data, err
		}
		for _, r := range rows {
			firstVisitor[r.VisitorID] = r.At / 1000
		}
	}
	for i := 0; i < len(ids); i += 500 {
		var rows []struct {
			UserID int
			At     int64
		}
		if err := journeyMarketQuery(DB.Model(&AnalyticsEvent{}), q.Market).Where("user_id IN ? AND event_type IN ?", ids[i:min(i+500, len(ids))], []string{AnalyticsEventPageView, AnalyticsEventClick, AnalyticsEventEntryClick}).Select("user_id, MIN(CASE WHEN occurred_at_ms > 0 THEN occurred_at_ms ELSE created_at * 1000 END) AS at").Group("user_id").Find(&rows).Error; err != nil {
			return data, err
		}
		for _, r := range rows {
			firstUser[r.UserID] = r.At / 1000
		}
	}
	firstSuccess := map[int]int64{}
	for i := 0; i < len(ids); i += 500 {
		var rows []struct {
			UserID int
			At     int64
		}
		if err := journeyMarketQuery(DB.Model(&AnalyticsEvent{}), q.Market).Where("user_id IN ? AND event_type = ? AND created_at <= ?", ids[i:min(i+500, len(ids))], "model_success", now).Select("user_id, MIN(CASE WHEN occurred_at_ms > 0 THEN occurred_at_ms ELSE created_at * 1000 END) AS at").Group("user_id").Find(&rows).Error; err != nil {
			return data, err
		}
		for _, r := range rows {
			firstSuccess[r.UserID] = r.At / 1000
		}
	}
	for _, p := range people {
		sort.SliceStable(p.events, func(i, j int) bool { return journeyEventLess(p.events[i], p.events[j]) })
		if p.userID > 0 {
			p.firstSuccess = firstSuccess[p.userID]
			p.username = names[p.userID]
			p.payments = payments[p.userID]
			a := attrByUser[p.userID]
			if p.source == "" {
				p.source = a.FirstSource
				p.campaign = a.FirstCampaign
			}
			if a.RegisteredAt > 0 && (q.Market == BusinessMarketConsolidated || a.SignupMarket == q.Market) {
				p.registeredAt = a.RegisteredAt
			}
		}
		if q.View == "visitors" {
			for v := range p.visitors {
				if at := firstVisitor[v]; at > 0 {
					p.firstSeen = at
				}
			}
		} else if at := firstUser[p.userID]; at > 0 && (p.firstSeen == 0 || at < p.firstSeen) {
			p.firstSeen = at
		}
		source, campaign := p.source, p.campaign
		for _, e := range p.events {
			if source == "" && e.Source != "" {
				source = e.Source
				campaign = e.Campaign
				break
			}
		}
		p.source, p.campaign = source, campaign
		if (q.Source == "" || q.Source == source) && (q.Campaign == "" || q.Campaign == campaign) && matchesJourneySearch(p, q.Search) {
			data.people = append(data.people, p)
		}
	}
	return data, nil
}
func sortedJourneyStrings(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
func matchesJourneySearch(p *journeyPerson, term string) bool {
	term = strings.TrimSpace(strings.NewReplacer("%", "", "_", "").Replace(term))
	if term == "" {
		return true
	}
	if id, e := strconv.Atoi(term); e == nil && id > 0 && id == p.userID {
		return true
	}
	for v := range p.visitors {
		if strings.Contains(v, term) {
			return true
		}
	}
	return false
}
func journeyNotes() []string {
	return []string{"成功调用从本版本开始验证记录，历史缺失不代表从未使用。", "Kiro 等缺少可信完成标志的协议暂不计入成功使用，数据可能偏低。", "旧订阅订单缺少市场信息，仅计入合并经营。", "最后操作与最高阶段分别展示；成功支付金额不是净收入。", "缺少注册时间的老账号不会计入新注册人群。", "历史事件可能缺少精确顺序；匿名跨设备记录不合并。", "分析使用所选市场；无法确定市场的旧记录不计入单市场统计。"}
}
func journeyLocation(q BusinessJourneyQuery) *time.Location {
	loc, err := time.LoadLocation(q.DateRange.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}
