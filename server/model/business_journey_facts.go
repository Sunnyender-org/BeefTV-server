package model

import (
	"sort"
	"strconv"
	"strings"
)

// Journey facts: everything this file reads about one person comes from the
// event stream (steps, stages, last step) or the payment fact tables (paid
// status and amounts). The list, funnel and timeline in business_journey.go all
// consume these helpers so they cannot drift apart.

func businessJourneyUsernames(userIDs []int) (map[int]string, error) {
	result := map[int]string{}
	unique := make([]int, 0, len(userIDs))
	seen := map[int]struct{}{}
	for _, userID := range userIDs {
		if userID <= 0 {
			continue
		}
		if _, ok := seen[userID]; ok {
			continue
		}
		seen[userID] = struct{}{}
		unique = append(unique, userID)
	}
	if len(unique) == 0 {
		return result, nil
	}
	for start := 0; start < len(unique); start += 500 {
		rows := []struct {
			Id       int
			Username string
		}{}
		if err := DB.Model(&User{}).Select("id, username").Where("id IN ?", unique[start:min(start+500, len(unique))]).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			result[row.Id] = row.Username
		}
	}
	return result, nil
}

// businessJourneyInterestEventTypes are the event types that can carry intent.
var businessJourneyInterestEventTypes = []string{
	AnalyticsEventEntryClick,
	AnalyticsEventExperienceStart,
	AnalyticsEventClick,
}

// businessJourneyInterestRawKeys is every stored key that canonicalises to an
// intent step, including aliases. The aggregate query cannot call
// CanonicalAnalyticsEntryKey, so it compares against this list instead; without
// it the funnel and the row tags would disagree on events written before
// server-side canonicalisation existed.
func businessJourneyInterestRawKeys() []string {
	canonical := map[string]struct{}{}
	keys := map[string]struct{}{}
	for _, key := range businessJourneyInterestKeys {
		canonical[key] = struct{}{}
		keys[key] = struct{}{}
	}
	for alias, target := range analyticsEntryAliases {
		if _, ok := canonical[target]; ok {
			keys[alias] = struct{}{}
		}
	}
	result := make([]string, 0, len(keys))
	for key := range keys {
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}

func businessJourneyIsInterestEventType(eventType string) bool {
	for _, candidate := range businessJourneyInterestEventTypes {
		if eventType == candidate {
			return true
		}
	}
	return false
}

func businessJourneyIsInterestKey(rawKey string) bool {
	key := CanonicalAnalyticsEntryKey(rawKey)
	if key == "" {
		return false
	}
	for _, interestKey := range businessJourneyInterestKeys {
		if key == interestKey {
			return true
		}
	}
	return false
}

func businessJourneyEventIsInterest(event AnalyticsEvent) bool {
	if !businessJourneyIsInterestEventType(event.EventType) {
		return false
	}
	return businessJourneyIsInterestKey(event.EventKey)
}

func businessJourneyEventStage(event AnalyticsEvent) string {
	switch event.EventType {
	case AnalyticsEventRegister:
		return BusinessJourneyStageRegistered
	case "model_success":
		return BusinessJourneyStageFirstCall
	case AnalyticsEventTopUp, AnalyticsEventSubscription:
		return BusinessJourneyStagePaid
	case AnalyticsEventPageView:
		return BusinessJourneyStageVisit
	}
	if businessJourneyEventIsInterest(event) {
		return BusinessJourneyStageInterest
	}
	return ""
}

func businessJourneyEventLabel(event AnalyticsEvent) string {
	switch event.EventType {
	case "action_failure":
		return "操作未完成（页面反馈）：" + BusinessJourneyEntryLabel(event.EventKey, event.EventLabel)
	case "api_key_created":
		return "创建 API Key 成功"
	case "checkout_created":
		return "创建付款订单成功"
	case AnalyticsEventPageView:
		if strings.TrimSpace(event.Path) != "" {
			return "访问 " + strings.TrimSpace(event.Path)
		}
		return "访问"
	case AnalyticsEventRegister:
		return "注册"
	case "model_success":
		return "模型调用成功"
	case AnalyticsEventTopUp:
		return "充值 " + formatBusinessJourneyAmount(event.AmountCNY, event.AmountUSD)
	case AnalyticsEventSubscription:
		return "订阅 " + formatBusinessJourneyAmount(event.AmountCNY, event.AmountUSD)
	case AnalyticsEventEntryView:
		return "看到入口 " + BusinessJourneyEntryLabel(event.EventKey, event.EventLabel)
	case AnalyticsEventEntryClick:
		return "点击入口 " + BusinessJourneyEntryLabel(event.EventKey, event.EventLabel)
	case AnalyticsEventExperienceStart:
		return "开始在线体验"
	case AnalyticsEventExperienceSuccess:
		return "体验成功"
	case AnalyticsEventExperienceFailure:
		return "体验失败"
	case AnalyticsEventExperienceView:
		return "打开在线体验"
	case AnalyticsEventClick:
		if key := CanonicalAnalyticsEntryKey(event.EventKey); key != "" {
			return "点击 " + BusinessJourneyEntryLabel(key, event.EventLabel)
		}
		if label := strings.TrimSpace(event.EventLabel); label != "" {
			return "点击 " + label
		}
		return "点击"
	}
	if label := strings.TrimSpace(event.EventLabel); label != "" {
		return label
	}
	return event.EventType
}

func formatBusinessJourneyAmount(cny, usd float64) string {
	switch {
	case usd > 0:
		return "$" + strconv.FormatFloat(usd, 'f', 2, 64)
	case cny > 0:
		return "¥" + strconv.FormatFloat(cny, 'f', 2, 64)
	default:
		return ""
	}
}
