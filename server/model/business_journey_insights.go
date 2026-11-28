package model

import (
	"sort"
	"time"
)

type BusinessJourneyFunnel struct {
	Key               string                       `json:"key"`
	Label             string                       `json:"label"`
	WindowDays        int                          `json:"window_days"`
	Stages            []BusinessJourneyStageMetric `json:"stages"`
	Eligible          int                          `json:"eligible"`
	Converted         int                          `json:"converted"`
	Pending           int                          `json:"pending"`
	ObservedConverted int                          `json:"observed_converted"`
	ConversionRate    *float64                     `json:"conversion_rate"`
}
type BusinessJourneyRetentionMetric struct {
	Eligible int      `json:"eligible"`
	Retained int      `json:"retained"`
	Rate     *float64 `json:"rate"`
}
type BusinessJourneyRetention struct {
	CohortDate string                         `json:"cohort_date"`
	CohortKind string                         `json:"cohort_kind"`
	Size       int                            `json:"size"`
	WebD1      BusinessJourneyRetentionMetric `json:"web_d1"`
	WebD7      BusinessJourneyRetentionMetric `json:"web_d7"`
	UsageD1    BusinessJourneyRetentionMetric `json:"usage_d1"`
	UsageD7    BusinessJourneyRetentionMetric `json:"usage_d7"`
}
type BusinessJourneyQuality struct {
	LegacyOrderEvents   int `json:"legacy_order_events"`
	IdentityConflicts   int `json:"identity_conflicts"`
	UnknownRegistration int `json:"unknown_registration"`
}
type BusinessJourneyInsights struct {
	Funnel       BusinessJourneyFunnel      `json:"funnel"`
	Retention    []BusinessJourneyRetention `json:"retention"`
	Notes        []string                   `json:"notes"`
	CalculatedAt int64                      `json:"calculated_at"`
	AsOf         int64                      `json:"as_of"`
	Quality      BusinessJourneyQuality     `json:"quality"`
}
type journeyProgress struct {
	start   int64
	reached int
	mature  bool
}

func journeyFunnelDefinitions(key string) []businessJourneyStageDefinition {
	switch key {
	case "registration":
		return []businessJourneyStageDefinition{{"visit", "首次访问"}, {"register", "注册成功"}}
	case "payment":
		return []businessJourneyStageDefinition{{"register", "注册成功"}, {"paid", "首次成功支付"}}
	case "checkout":
		return []businessJourneyStageDefinition{{"billing", "打开 Billing"}, {"checkout_created", "创建订单"}, {"paid", "支付成功"}}
	default:
		return []businessJourneyStageDefinition{{"register", "注册成功"}, {"model_success", "首次成功调用"}}
	}
}
func journeyFunnelProgress(p *journeyPerson, q BusinessJourneyQuery, now int64) journeyProgress {
	r := journeyProgress{reached: 0}
	r.start = p.registeredAt
	if q.Funnel == "registration" {
		r.start = p.firstSeen
	}
	var session string
	if q.Funnel == "checkout" {
		r.start = 0
		for _, e := range p.events {
			if journeyAt(e) >= q.DateRange.StartTimestamp && journeyAt(e) <= q.DateRange.EndTimestamp && (e.EventType == AnalyticsEventEntryClick || e.EventType == AnalyticsEventClick) && (CanonicalAnalyticsEntryKey(e.EventKey) == "topup" || CanonicalAnalyticsEntryKey(e.EventKey) == BusinessAnalyticsEntryTopUpStart) {
				r.start = journeyAt(e)
				session = e.SessionID
				break
			}
		}
	}
	if r.start < q.DateRange.StartTimestamp || r.start > q.DateRange.EndTimestamp || r.start == 0 {
		r.start = 0
		return r
	}
	deadline := r.start + int64(q.WindowDays)*86400
	r.mature = now >= deadline
	switch q.Funnel {
	case "registration":
		if p.registeredAt >= r.start && p.registeredAt <= deadline {
			r.reached = 1
		}
	case "activation":
		for _, e := range p.events {
			if journeySuccess(e) && journeyAt(e) >= r.start && journeyAt(e) <= deadline {
				r.reached = 1
				break
			}
		}
	case "payment":
		if len(p.payments) > 0 && p.payments[0].at >= r.start && p.payments[0].at <= deadline {
			r.reached = 1
		}
	case "checkout":
		for _, e := range p.events {
			at := journeyAt(e)
			if e.EventType != "checkout_created" || at < r.start || at > deadline || session == "" || e.SessionID != session {
				continue
			}
			r.reached = max(r.reached, 1)
			if e.OrderID == "" {
				continue
			}
			for _, pay := range p.payments {
				if pay.at >= at && pay.at <= deadline && pay.order == e.OrderID {
					r.reached = 2
					return r
				}
			}
		}
	}
	return r
}
func journeyRatio(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}

// The selected dates identify the cohort, not the end of its observation. The
// follow-up is bounded separately, and immature users never enter denominators.
func BuildBusinessJourneyInsights(query BusinessJourneyQuery, loc *time.Location, now int64) (BusinessJourneyInsights, error) {
	q, err := normalizeJourneyQuery(query)
	if err != nil {
		return BusinessJourneyInsights{}, err
	}
	if loc == nil {
		loc = journeyLocation(q)
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	dataQ := q
	if dataQ.View == "visitors" {
		dataQ.View = "resolved"
	}
	data, err := loadJourneyData(dataQ, now, true)
	if err != nil {
		return BusinessJourneyInsights{}, err
	}
	defs := journeyFunnelDefinitions(q.Funnel)
	out := BusinessJourneyInsights{Funnel: BusinessJourneyFunnel{Key: q.Funnel, Label: defs[0].Label + " → " + defs[len(defs)-1].Label, WindowDays: q.WindowDays, Stages: []BusinessJourneyStageMetric{}}, Retention: []BusinessJourneyRetention{}, Notes: append(journeyNotes(), "转化率只计算观察期已满的人群；观察中样本不算流失。", "留存按所选时区的完整自然日计算；网站回访与模型使用分别统计。", "已关联账号按账号去重；新访客指留存记录中的首次观察。"), CalculatedAt: now, AsOf: now, Quality: BusinessJourneyQuality{}}
	counts := make([]int, len(defs))
	cohorts := map[string]*BusinessJourneyRetention{}
	for _, p := range data.people {
		view := journeyPersonView(p, q)
		if !journeyMatchesSegment(p, view, q, now) {
			continue
		}
		for _, e := range p.events {
			if e.OccurredAtMS == 0 {
				out.Quality.LegacyOrderEvents++
			}
		}
		if p.conflict {
			out.Quality.IdentityConflicts++
		}
		if p.userID > 0 && p.registeredAt == 0 {
			out.Quality.UnknownRegistration++
		}
		r := journeyFunnelProgress(p, q, now)
		if r.start > 0 {
			if r.reached == len(defs)-1 {
				out.Funnel.ObservedConverted++
			}
			if !r.mature {
				out.Funnel.Pending++
			} else {
				out.Funnel.Eligible++
				for i := 0; i <= r.reached; i++ {
					counts[i]++
				}
				if r.reached == len(defs)-1 {
					out.Funnel.Converted++
				}
			}
		}
		start := p.registeredAt
		if q.Cohort == "visit" {
			start = p.firstSeen
		}
		if start <= 0 || start < q.DateRange.StartTimestamp || start > q.DateRange.EndTimestamp {
			continue
		}
		day := time.Unix(start, 0).In(loc)
		midnight := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
		key := midnight.Format("2006-01-02")
		row := cohorts[key]
		if row == nil {
			row = &BusinessJourneyRetention{CohortDate: key, CohortKind: q.Cohort}
			cohorts[key] = row
		}
		row.Size++
		for _, n := range []int{1, 7} {
			from := midnight.AddDate(0, 0, n).Unix()
			to := midnight.AddDate(0, 0, n+1).Unix()
			if now < to {
				continue
			}
			web, use := false, false
			for _, e := range p.events {
				if journeyAt(e) >= from && journeyAt(e) < to {
					if journeyActive(e) {
						web = true
					}
					if journeySuccess(e) {
						use = true
					}
				}
			}
			w, u := &row.WebD1, &row.UsageD1
			if n == 7 {
				w, u = &row.WebD7, &row.UsageD7
			}
			w.Eligible++
			u.Eligible++
			if web {
				w.Retained++
			}
			if use {
				u.Retained++
			}
		}
	}
	for i, d := range defs {
		rate := 0.0
		if i > 0 && counts[i-1] > 0 {
			rate = float64(counts[i]) / float64(counts[i-1])
		}
		out.Funnel.Stages = append(out.Funnel.Stages, BusinessJourneyStageMetric{Key: d.Key, Label: d.Label, Visitors: int64(counts[i]), ConversionFromPrevious: rate})
	}
	out.Funnel.ConversionRate = journeyRatio(out.Funnel.Converted, out.Funnel.Eligible)
	for _, r := range cohorts {
		for _, m := range []*BusinessJourneyRetentionMetric{&r.WebD1, &r.WebD7, &r.UsageD1, &r.UsageD7} {
			m.Rate = journeyRatio(m.Retained, m.Eligible)
		}
		out.Retention = append(out.Retention, *r)
	}
	sort.Slice(out.Retention, func(i, j int) bool { return out.Retention[i].CohortDate < out.Retention[j].CohortDate })
	return out, nil
}
