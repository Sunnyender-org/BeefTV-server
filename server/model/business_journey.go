package model

import (
	"errors"
	"strings"
)

var errBusinessJourneyVisitorRequired = errors.New("请选择一个访客或账号")

// Visitor journey answers the operating question "which steps did one person
// take, where did they stop, and did they pay". It is deliberately built on the
// existing public event table plus the payment fact tables, so a journey row is
// never guessed from a single signal:
//
//   - steps and stages come from analytics_events (page_view / entry_click /
//     register / first_successful_request / topup / subscribe),
//   - the "paid" flag and amount come from top_ups and subscription_orders,
//   - the person key is visitor_id, with the registered user resolved through
//     analytics_user_attributions (and, for newer events, event.user_id).
const (
	BusinessJourneySegmentAll        = "all"
	BusinessJourneySegmentRegistered = "registered"
	BusinessJourneySegmentPaid       = "paid"

	BusinessJourneyStageVisit      = "visit"
	BusinessJourneyStageInterest   = "interest"
	BusinessJourneyStageRegistered = "register"
	BusinessJourneyStageFirstCall  = "first_call"
	BusinessJourneyStagePaid       = "paid"

	businessJourneyDefaultLimit = 20
	businessJourneyMaxLimit     = 100
	businessJourneyTimelineMax  = 500
	// businessJourneyReturningLookbackSeconds bounds the "returning visitor"
	// probe so a page load never scans all history.
	businessJourneyReturningLookbackSeconds = int64(90 * 24 * 60 * 60)
)

type businessJourneyStageDefinition struct {
	Key   string
	Label string
}

var businessJourneyStageDefinitions = []businessJourneyStageDefinition{
	{Key: BusinessJourneyStageVisit, Label: "访问"},
	{Key: BusinessJourneyStageInterest, Label: "意向（价格/文档/在线体验）"},
	{Key: BusinessJourneyStageRegistered, Label: "注册"},
	{Key: BusinessJourneyStageFirstCall, Label: "首次模型成功"},
	{Key: BusinessJourneyStagePaid, Label: "付费"},
}

// businessJourneyInterestKeys are the marketing-side entries that show intent.
// Console navigation keys are excluded on purpose: reaching the console already
// means the visitor registered.
var businessJourneyInterestKeys = []string{
	analyticsEntryPricing,
	analyticsEntryDocs,
	analyticsEntryHome,
	analyticsEntryOnlineExperience,
	BusinessAnalyticsEntrySignupStart,
}

// Entry keys owned by the journey report. The frontend marks the same strings
// with data-analytics-entry. The pricing CTA keeps its existing
// `online_experience` key so the older 触点 attribution row does not split.
const (
	BusinessAnalyticsEntrySignupStart = "signup_start"
	BusinessAnalyticsEntryKeyCreate   = "api_key_create"
	BusinessAnalyticsEntryKeyCopy     = "api_key_copy"
	BusinessAnalyticsEntryTopUpStart  = "topup_start"
)

// analyticsEntryAliases maps drifted or descriptive keys onto the canonical
// step key so renaming a button label never renames the step.
var analyticsEntryAliases = map[string]string{
	"dashboard":      "console_dashboard",
	"console_detail": "console_dashboard",
	"billing":        analyticsEntryTopUp,
	"account_topup":  analyticsEntryTopUp,
	"api_keys":       analyticsEntryAPIKey,
	"apikeys":        analyticsEntryAPIKey,
	"tokens":         analyticsEntryAPIKey,
	"usage":          "usage_logs",
	"usage_log":      "usage_logs",
	"register":       BusinessAnalyticsEntrySignupStart,
	"signup":         BusinessAnalyticsEntrySignupStart,
	"create_api_key": BusinessAnalyticsEntryKeyCreate,
	"copy_api_key":   BusinessAnalyticsEntryKeyCopy,
	"topup_click":    BusinessAnalyticsEntryTopUpStart,
	"recharge":       BusinessAnalyticsEntryTopUpStart,
}

// CanonicalAnalyticsEntryKey keeps a stable step key for a public event. The
// client picks the raw key; the server owns the vocabulary, so an alias cannot
// silently create a second step.
func CanonicalAnalyticsEntryKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return ""
	}
	if canonical, ok := analyticsEntryAliases[key]; ok {
		return canonical
	}
	return truncateAnalyticsRunes(key, 64)
}

// BusinessJourneyEntryLabel returns the operator-facing step name for a key.
func BusinessJourneyEntryLabel(key, label string) string {
	key = CanonicalAnalyticsEntryKey(key)
	if key == "" {
		return strings.TrimSpace(label)
	}
	switch key {
	case "login_start":
		return "登录"
	case "login_2fa":
		return "提交登录验证"
	case "auth_callback":
		return "完成授权登录"
	case "api_key_connect":
		return "查看接入说明"
	case "topup_method_card":
		return "选择银行卡付款"
	case "topup_method_crypto":
		return "选择加密货币付款"
	case "topup_amount_preset":
		return "选择充值额度"
	case "topup_amount_custom":
		return "填写自定义充值额度"
	case "trial_claim":
		return "查看测试额度申领说明"
	case "trial_view":
		return "查看测试额度"
	case "trial_discord":
		return "打开 Discord"
	case "trial_account_copy":
		return "复制账号资料"
	case BusinessAnalyticsEntrySignupStart:
		return "注册入口"
	case BusinessAnalyticsEntryKeyCreate:
		return "创建 API Key"
	case BusinessAnalyticsEntryKeyCopy:
		return "复制 API Key"
	case BusinessAnalyticsEntryTopUpStart:
		return "发起充值"
	case "console_dashboard":
		return "数据看板"
	case "usage_logs":
		return "使用日志"
	case "business_review":
		return "经营复盘"
	}
	if resolved := businessEntryLabel(key, label); resolved != key {
		return resolved
	}
	if strings.TrimSpace(label) != "" {
		return strings.TrimSpace(label)
	}
	return key
}

type BusinessJourneyQuery struct {
	Source          string
	Campaign        string
	onlyUserID      int
	onlyVisitorID   string
	View            string
	IncludeInternal bool
	WindowDays      int
	Funnel          string
	DropoffStep     *int
	Cohort          string
	DateRange       BusinessDateRange
	Market          string
	Segment         string
	Search          string
	Offset          int
	Limit           int
}

type BusinessJourneyVisit struct {
	PersonKey           string  `json:"person_key"`
	IdentityConflict    bool    `json:"identity_conflict"`
	RegisteredAt        int64   `json:"registered_at"`
	LastAction          string  `json:"last_action"`
	LastActionAt        int64   `json:"last_action_at"`
	LastActionPath      string  `json:"last_action_path"`
	FirstSuccessAt      int64   `json:"first_success_at"`
	PeriodPaidAmountUSD float64 `json:"period_paid_amount_usd"`
	PeriodPaidAmountCNY float64 `json:"period_paid_amount_cny"`
	RefundedAmountUSD   float64 `json:"refunded_amount_usd"`
	RefundedAmountCNY   float64 `json:"refunded_amount_cny"`

	VisitorID      string   `json:"visitor_id"`
	UserID         int      `json:"user_id"`
	Username       string   `json:"username"`
	Market         string   `json:"market"`
	EntryHost      string   `json:"entry_host"`
	Source         string   `json:"source"`
	Campaign       string   `json:"campaign"`
	Sessions       int      `json:"sessions"`
	Events         int      `json:"events"`
	FirstSeenAt    int64    `json:"first_seen_at"`
	LastSeenAt     int64    `json:"last_seen_at"`
	LastPath       string   `json:"last_path"`
	LastStage      string   `json:"last_stage"`
	LastStageLabel string   `json:"last_stage_label"`
	Stages         []string `json:"stages"`
	StepKeys       []string `json:"step_keys"`
	Registered     bool     `json:"registered"`
	Paid           bool     `json:"paid"`
	FirstPaidAt    int64    `json:"first_paid_at"`
	PaidAmountUSD  float64  `json:"paid_amount_usd"`
	PaidAmountCNY  float64  `json:"paid_amount_cny"`
}

type BusinessJourneyStageMetric struct {
	Key                    string  `json:"key"`
	Label                  string  `json:"label"`
	Visitors               int64   `json:"visitors"`
	ConversionFromPrevious float64 `json:"conversion_from_previous"`
}

type BusinessJourneyTotals struct {
	Visitors             int64   `json:"visitors"`
	ReturningVisitors    int64   `json:"returning_visitors"`
	RegisteredVisitors   int64   `json:"registered_visitors"`
	PaidVisitors         int64   `json:"paid_visitors"`
	RegisteredToPaidRate float64 `json:"registered_to_paid_rate"`
}

type BusinessJourneyResponse struct {
	Range   BusinessDateRange            `json:"range"`
	Market  string                       `json:"market"`
	Segment string                       `json:"segment"`
	Totals  BusinessJourneyTotals        `json:"totals"`
	Stages  []BusinessJourneyStageMetric `json:"stages"`
	Items   []BusinessJourneyVisit       `json:"items"`
	Total   int64                        `json:"total"`
	Page    int                          `json:"page"`
	Limit   int                          `json:"limit"`
	Notes   []string                     `json:"notes"`
}

type BusinessJourneyTimelineEvent struct {
	ID              int    `json:"id"`
	EventID         string `json:"event_id"`
	OccurredAtMS    int64  `json:"occurred_at_ms"`
	Sequence        int64  `json:"sequence"`
	Result          string `json:"result"`
	OrderConfidence string `json:"order_confidence"`

	CreatedAt int64   `json:"created_at"`
	EventType string  `json:"event_type"`
	EventKey  string  `json:"event_key"`
	Label     string  `json:"label"`
	Path      string  `json:"path"`
	SessionID string  `json:"session_id"`
	Market    string  `json:"market"`
	Stage     string  `json:"stage"`
	AmountUSD float64 `json:"amount_usd"`
	AmountCNY float64 `json:"amount_cny"`
}

type BusinessJourneyTimeline struct {
	NextCursor       string   `json:"next_cursor"`
	HasMore          bool     `json:"has_more"`
	QualityNotes     []string `json:"quality_notes"`
	LastAction       string   `json:"last_action"`
	LastActionAt     int64    `json:"last_action_at"`
	LastActionPath   string   `json:"last_action_path"`
	RegisteredAt     int64    `json:"registered_at"`
	IdentityConflict bool     `json:"identity_conflict"`

	VisitorID     string                         `json:"visitor_id"`
	UserID        int                            `json:"user_id"`
	Username      string                         `json:"username"`
	Registered    bool                           `json:"registered"`
	Paid          bool                           `json:"paid"`
	FirstPaidAt   int64                          `json:"first_paid_at"`
	PaidAmountUSD float64                        `json:"paid_amount_usd"`
	PaidAmountCNY float64                        `json:"paid_amount_cny"`
	Stages        []string                       `json:"stages"`
	LastStage     string                         `json:"last_stage"`
	Truncated     bool                           `json:"truncated"`
	Events        []BusinessJourneyTimelineEvent `json:"events"`
}

func normalizeBusinessJourneyLimit(limit int) int {
	if limit <= 0 {
		return businessJourneyDefaultLimit
	}
	if limit > businessJourneyMaxLimit {
		return businessJourneyMaxLimit
	}
	return limit
}

func normalizeBusinessJourneySegment(segment string) string {
	switch strings.ToLower(strings.TrimSpace(segment)) {
	case "", BusinessJourneySegmentAll:
		return BusinessJourneySegmentAll
	case BusinessJourneySegmentRegistered:
		return BusinessJourneySegmentRegistered
	case BusinessJourneySegmentPaid:
		return BusinessJourneySegmentPaid
	default:
		return BusinessJourneySegmentAll
	}
}

func orderedBusinessJourneyStages(set map[string]bool) []string {
	stages := make([]string, 0, len(set))
	for _, definition := range businessJourneyStageDefinitions {
		if set[definition.Key] {
			stages = append(stages, definition.Key)
		}
	}
	return stages
}

func lastBusinessJourneyStage(stages []string) string {
	if len(stages) == 0 {
		return ""
	}
	return stages[len(stages)-1]
}

func businessJourneyStageLabel(stage string) string {
	for _, definition := range businessJourneyStageDefinitions {
		if definition.Key == stage {
			return definition.Label
		}
	}
	return stage
}
