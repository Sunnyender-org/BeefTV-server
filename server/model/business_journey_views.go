package model

import (
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

func journeyPersonView(p *journeyPerson, q BusinessJourneyQuery) BusinessJourneyVisit {
	v := BusinessJourneyVisit{PersonKey: p.key, UserID: p.userID, Username: p.username, IdentityConflict: p.conflict, Registered: p.userID > 0 || (!p.conflict && p.registeredAt > 0), RegisteredAt: p.registeredAt, FirstSuccessAt: p.firstSuccess, Market: q.Market, Source: p.source, Campaign: p.campaign, Stages: []string{}, StepKeys: []string{}}
	visitors := sortedJourneyStrings(p.visitors)
	if len(visitors) > 0 {
		v.VisitorID = visitors[0]
	}
	stages := map[string]bool{}
	steps := map[string]bool{}
	sessions := map[string]bool{}
	for _, e := range p.events {
		if journeySuccess(e) && (v.FirstSuccessAt == 0 || journeyAt(e) < v.FirstSuccessAt) {
			v.FirstSuccessAt = journeyAt(e)
		}
		if journeyAt(e) < q.DateRange.StartTimestamp || journeyAt(e) > q.DateRange.EndTimestamp {
			continue
		}
		v.Events++
		if e.SessionID != "" {
			sessions[journeySessionKey(e)] = true
		}
		if v.FirstSeenAt == 0 || journeyAt(e) < v.FirstSeenAt {
			v.FirstSeenAt = journeyAt(e)
		}
		if journeyAt(e) > v.LastSeenAt {
			v.LastSeenAt = journeyAt(e)
		}
		if journeyMeaningful(e) {
			v.LastAction = businessJourneyEventLabel(e)
			v.LastActionAt = journeyTimeMS(e) / 1000
			v.LastPath = e.Path
			v.LastActionPath = e.Path
			v.Market = e.Market
			v.EntryHost = e.EntryHost
		}
		if v.Source == "" && e.Source != "" {
			v.Source = e.Source
			v.Campaign = e.Campaign
		}
		stages[BusinessJourneyStageVisit] = true
		if businessJourneyEventIsInterest(e) {
			stages[BusinessJourneyStageInterest] = true
		}
		if key := CanonicalAnalyticsEntryKey(e.EventKey); key != "" {
			steps[key] = true
		}
	}
	if v.Registered {
		stages[BusinessJourneyStageRegistered] = true
	}
	if v.FirstSuccessAt > 0 {
		stages[BusinessJourneyStageFirstCall] = true
	}
	for _, pay := range p.payments {
		v.Paid = true
		if v.FirstPaidAt == 0 {
			v.FirstPaidAt = pay.at
		}
		v.PaidAmountUSD += pay.usd
		v.PaidAmountCNY += pay.cny
		v.RefundedAmountUSD += pay.refundUSD
		v.RefundedAmountCNY += pay.refundCNY
		if pay.at >= q.DateRange.StartTimestamp && pay.at <= q.DateRange.EndTimestamp {
			v.PeriodPaidAmountUSD += pay.usd
			v.PeriodPaidAmountCNY += pay.cny
		}
	}
	if v.Paid {
		stages[BusinessJourneyStagePaid] = true
	}
	v.Stages = orderedBusinessJourneyStages(stages)
	v.LastStage = lastBusinessJourneyStage(v.Stages)
	v.LastStageLabel = businessJourneyStageLabel(v.LastStage)
	v.Sessions = len(sessions)
	v.StepKeys = sortedJourneyStrings(steps)
	return v
}
func journeyMatchesSegment(p *journeyPerson, v BusinessJourneyVisit, q BusinessJourneyQuery, now int64) bool {
	switch q.Segment {
	case "registered":
		return v.Registered
	case "paid":
		return v.Paid
	case "anonymous":
		return !v.Registered
	case "registered_no_success":
		return v.Registered && v.FirstSuccessAt == 0
	case "success_unpaid":
		return v.FirstSuccessAt > 0 && !v.Paid
	case "failed":
		for _, e := range p.events {
			if journeyAt(e) >= q.DateRange.StartTimestamp && journeyAt(e) <= q.DateRange.EndTimestamp && (strings.HasSuffix(e.EventType, "_failure") || strings.HasSuffix(e.EventType, "_failed")) {
				return true
			}
		}
		return false
	case "stalled":
		r := journeyFunnelProgress(p, q, now)
		return r.start > 0 && r.mature && r.reached < len(journeyFunnelDefinitions(q.Funnel))-1
	}
	return true
}
func BuildBusinessJourney(query BusinessJourneyQuery) (BusinessJourneyResponse, error) {
	q, err := normalizeJourneyQuery(query)
	if err != nil {
		return BusinessJourneyResponse{}, err
	}
	now := time.Now().Unix()
	follow := q.DropoffStep != nil || q.Segment == "stalled"
	dataQuery := q
	if follow && q.View == "visitors" {
		dataQuery.View = "resolved"
	}
	data, err := loadJourneyData(dataQuery, now, follow)
	if err != nil {
		return BusinessJourneyResponse{}, err
	}
	response := BusinessJourneyResponse{Range: q.DateRange, Market: q.Market, Segment: q.Segment, Page: q.Offset/q.Limit + 1, Limit: q.Limit, Items: []BusinessJourneyVisit{}, Stages: []BusinessJourneyStageMetric{}, Notes: journeyNotes()}
	viewQuery := q
	if follow {
		viewQuery.DateRange.EndTimestamp = min(now, q.DateRange.EndTimestamp+int64(q.WindowDays)*86400)
	}
	items := []BusinessJourneyVisit{}
	stageCounts := map[string]int64{}
	for _, p := range data.people {
		v := journeyPersonView(p, viewQuery)
		if (v.Events == 0 && (v.RegisteredAt < q.DateRange.StartTimestamp || v.RegisteredAt > q.DateRange.EndTimestamp || !v.Registered)) || !journeyMatchesSegment(p, v, q, now) {
			continue
		}
		if q.DropoffStep != nil {
			r := journeyFunnelProgress(p, q, now)
			if r.start == 0 || !r.mature || r.reached != *q.DropoffStep {
				continue
			}
		}
		items = append(items, v)
		for _, s := range v.Stages {
			stageCounts[s]++
		}
		if v.Registered {
			response.Totals.RegisteredVisitors++
		}
		if v.Paid {
			response.Totals.PaidVisitors++
		}
		if p.firstSeen > 0 && p.firstSeen < q.DateRange.StartTimestamp && p.firstSeen >= q.DateRange.StartTimestamp-businessJourneyReturningLookbackSeconds {
			response.Totals.ReturningVisitors++
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].LastSeenAt != items[j].LastSeenAt {
			return items[i].LastSeenAt > items[j].LastSeenAt
		}
		return items[i].PersonKey < items[j].PersonKey
	})
	response.Total = int64(len(items))
	response.Totals.Visitors = response.Total
	if response.Totals.RegisteredVisitors > 0 {
		response.Totals.RegisteredToPaidRate = float64(response.Totals.PaidVisitors) / float64(response.Totals.RegisteredVisitors)
	}
	for _, s := range businessJourneyStageDefinitions {
		response.Stages = append(response.Stages, BusinessJourneyStageMetric{Key: s.Key, Label: s.Label, Visitors: stageCounts[s.Key]})
	}
	if q.Offset < len(items) {
		response.Items = items[q.Offset:min(q.Offset+q.Limit, len(items))]
	}
	return response, nil
}

type BusinessJourneyTimelineQuery struct {
	ObservationDays           int
	DateRange                 BusinessDateRange
	Market, VisitorID, Cursor string
	UserID, Limit             int
	IncludeInternal           bool
}
type journeyCursor struct {
	ID         int    `json:"id"`
	SnapshotID int    `json:"snapshot_id"`
	Binding    string `json:"binding"`
}

func BuildBusinessJourneyTimeline(visitorID string, dateRange BusinessDateRange) (BusinessJourneyTimeline, error) {
	return BuildBusinessJourneyTimelineQuery(BusinessJourneyTimelineQuery{VisitorID: visitorID, DateRange: dateRange, Market: BusinessMarketConsolidated})
}
func BuildBusinessJourneyTimelineQuery(tq BusinessJourneyTimelineQuery) (BusinessJourneyTimeline, error) {
	tq.VisitorID = strings.TrimSpace(tq.VisitorID)
	out := BusinessJourneyTimeline{Events: []BusinessJourneyTimelineEvent{}, QualityNotes: journeyNotes()}
	if (tq.VisitorID == "") == (tq.UserID <= 0) {
		return out, errBusinessJourneyVisitorRequired
	}
	q := BusinessJourneyQuery{DateRange: tq.DateRange, Market: tq.Market, IncludeInternal: tq.IncludeInternal, View: "visitors", Search: tq.VisitorID}
	if tq.UserID > 0 {
		q.View = "users"
		q.Search = strconv.Itoa(tq.UserID)
	}
	q.onlyUserID = tq.UserID
	q.onlyVisitorID = tq.VisitorID
	q, err := normalizeJourneyQuery(q)
	if err != nil {
		return out, err
	}
	if tq.ObservationDays != 0 && tq.ObservationDays != 1 && tq.ObservationDays != 7 && tq.ObservationDays != 30 {
		return out, errors.New("无效观察窗口")
	}
	q.WindowDays = tq.ObservationDays
	data, err := loadJourneyData(q, time.Now().Unix(), tq.ObservationDays > 0)
	if err != nil {
		return out, err
	}
	var person *journeyPerson
	for _, p := range data.people {
		if tq.UserID > 0 && p.userID == tq.UserID || tq.VisitorID != "" && p.visitors[tq.VisitorID] {
			person = p
			break
		}
	}
	if person == nil {
		return out, nil
	}
	if tq.ObservationDays > 0 {
		q.DateRange.EndTimestamp += int64(tq.ObservationDays) * 86400
	}
	v := journeyPersonView(person, q)
	out.VisitorID = v.VisitorID
	out.UserID = v.UserID
	out.Username = v.Username
	out.Registered = v.Registered
	out.RegisteredAt = v.RegisteredAt
	out.IdentityConflict = v.IdentityConflict
	out.Paid = v.Paid
	out.FirstPaidAt = v.FirstPaidAt
	out.PaidAmountUSD = v.PaidAmountUSD
	out.PaidAmountCNY = v.PaidAmountCNY
	out.Stages = v.Stages
	out.LastStage = v.LastStage
	out.LastAction = v.LastAction
	out.LastActionAt = v.LastActionAt
	out.LastActionPath = v.LastActionPath
	if tq.Limit <= 0 {
		tq.Limit = 100
	}
	if tq.Limit > 200 {
		tq.Limit = 200
	}
	binding := fmt.Sprintf("%s:%s:%d:%s:%d:%d:%t", q.View, tq.VisitorID, tq.UserID, q.Market, q.DateRange.StartTimestamp, q.DateRange.EndTimestamp, q.IncludeInternal)
	c := journeyCursor{Binding: binding}
	for _, e := range person.events {
		c.SnapshotID = max(c.SnapshotID, e.Id)
	}
	if tq.Cursor != "" {
		b, err := base64.RawURLEncoding.DecodeString(tq.Cursor)
		if err != nil || common.Unmarshal(b, &c) != nil || c.Binding != binding {
			return out, errors.New("无效时间线游标")
		}
	}
	page := []AnalyticsEvent{}
	found := c.ID == 0
	for _, e := range person.events {
		if e.Id > c.SnapshotID || journeyAt(e) < q.DateRange.StartTimestamp || journeyAt(e) > q.DateRange.EndTimestamp {
			continue
		}
		if !found {
			if e.Id == c.ID {
				found = true
			}
			continue
		}
		page = append(page, e)
	}
	if !found {
		return out, errors.New("时间线已更新，请重新加载")
	}
	out.HasMore = len(page) > tq.Limit
	if out.HasMore {
		page = page[:tq.Limit]
	}
	seqCounts := map[string]int{}
	millisSessions := map[int64]map[string]bool{}
	for _, e := range person.events {
		sk := journeySessionKey(e)
		if e.Sequence > 0 {
			seqCounts[fmt.Sprintf("%s:%d", sk, e.Sequence)]++
		}
		ms := journeyTimeMS(e)
		if millisSessions[ms] == nil {
			millisSessions[ms] = map[string]bool{}
		}
		millisSessions[ms][sk] = true
	}
	for _, e := range page {
		confidence := "observed"
		if seqCounts[fmt.Sprintf("%s:%d", journeySessionKey(e), e.Sequence)] > 1 || len(millisSessions[journeyTimeMS(e)]) > 1 {
			confidence = "ambiguous"
		}
		if e.OccurredAtMS == 0 {
			confidence = "received"
		}
		result := ""
		if e.EventType == "model_success" || e.EventType == "api_key_created" || e.EventType == "checkout_created" || e.EventType == AnalyticsEventRegister || e.EventType == AnalyticsEventTopUp {
			result = "success"
		} else if strings.HasSuffix(e.EventType, "_failure") || strings.HasSuffix(e.EventType, "_failed") {
			result = "failure"
		}
		out.Events = append(out.Events, BusinessJourneyTimelineEvent{ID: e.Id, EventID: e.EventID, OccurredAtMS: journeyTimeMS(e), Sequence: e.Sequence, Result: result, OrderConfidence: confidence, CreatedAt: journeyAt(e), EventType: e.EventType, EventKey: CanonicalAnalyticsEntryKey(e.EventKey), Label: businessJourneyEventLabel(e), Path: e.Path, SessionID: e.SessionID, Market: e.Market, Stage: businessJourneyEventStage(e), AmountUSD: e.AmountUSD, AmountCNY: e.AmountCNY})
	}
	if out.HasMore && len(page) > 0 {
		c.ID = page[len(page)-1].Id
		b, err := common.Marshal(c)
		if err != nil {
			return out, err
		}
		out.NextCursor = base64.RawURLEncoding.EncodeToString(b)
	}
	return out, nil
}
