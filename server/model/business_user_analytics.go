package model

import (
	"time"

	"github.com/QuantumNous/new-api/common"
)

const businessUserTrendWeeks = 8

type BusinessUserAnalyticsResponse struct {
	AsOfDate     string                    `json:"as_of_date"`
	Timezone     string                    `json:"timezone"`
	WeekWindow   BusinessUserMetricWindow  `json:"week_window"`
	MonthWindow  BusinessUserMetricWindow  `json:"month_window"`
	Metrics      BusinessUserMetrics       `json:"metrics"`
	Series       []BusinessUserWeeklyPoint `json:"series"`
	DataQuality  BusinessUserDataQuality   `json:"data_quality"`
	CalculatedAt int64                     `json:"calculated_at"`
}

type BusinessUserMetricWindow struct {
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
}

type BusinessUserMetrics struct {
	WAU                   int64   `json:"wau"`
	PreviousWAU           int64   `json:"previous_wau"`
	WAUChangeRate         float64 `json:"wau_change_rate"`
	WAUChangeAvailable    bool    `json:"wau_change_available"`
	MAU                   int64   `json:"mau"`
	WAUMAURatio           float64 `json:"wau_mau_ratio"`
	RetainedUsers         int64   `json:"retained_users"`
	PreviousWeekUsers     int64   `json:"previous_week_users"`
	WeeklyActiveRetention float64 `json:"weekly_active_retention"`
}

type BusinessUserWeeklyPoint struct {
	WeekStart             string  `json:"week_start"`
	WeekEnd               string  `json:"week_end"`
	WAU                   int64   `json:"wau"`
	PreviousWAU           int64   `json:"previous_wau"`
	RetainedUsers         int64   `json:"retained_users"`
	PreviousWeekUsers     int64   `json:"previous_week_users"`
	WeeklyActiveRetention float64 `json:"weekly_active_retention"`
}

type BusinessUserDataQuality struct {
	CustomerAccounts          int64   `json:"customer_accounts"`
	ExcludedInternalAccounts  int64   `json:"excluded_internal_accounts"`
	ExactRegistrationAccounts int64   `json:"exact_registration_accounts"`
	ExactRegistrationCoverage float64 `json:"exact_registration_coverage"`
	FirstExactRegistrationAt  int64   `json:"first_exact_registration_at"`
	ActivityFilterNote        string  `json:"activity_filter_note"`
	RegistrationCoverageNote  string  `json:"registration_coverage_note"`
}

func BuildBusinessUserAnalytics(dateRange BusinessDateRange, loc *time.Location) (BusinessUserAnalyticsResponse, error) {
	if loc == nil {
		loc = time.Local
	}
	return buildBusinessUserAnalyticsAt(dateRange, loc, time.Now().In(loc))
}

func buildBusinessUserAnalyticsAt(dateRange BusinessDateRange, loc *time.Location, now time.Time) (BusinessUserAnalyticsResponse, error) {
	asOfDay, err := businessLatestCompleteDay(dateRange.EndDate, loc, now)
	if err != nil {
		return BusinessUserAnalyticsResponse{}, err
	}
	internalUserIDs, err := businessInternalUserIDSet()
	if err != nil {
		return BusinessUserAnalyticsResponse{}, err
	}

	weekEnd := asOfDay.AddDate(0, 0, -int(asOfDay.Weekday()))
	weekStart := weekEnd.AddDate(0, 0, -6)
	monthStart := asOfDay.AddDate(0, 0, -29)

	weeklySets := make([]map[int]struct{}, 0, businessUserTrendWeeks+1)
	weeklyWindows := make([]BusinessUserMetricWindow, 0, businessUserTrendWeeks+1)
	firstWeekEnd := weekEnd.AddDate(0, 0, -7*businessUserTrendWeeks)
	for index := 0; index <= businessUserTrendWeeks; index++ {
		currentEnd := firstWeekEnd.AddDate(0, 0, 7*index)
		currentStart := currentEnd.AddDate(0, 0, -6)
		users, err := businessActiveUserSetBetween(
			currentStart.Unix(),
			businessEndOfDay(currentEnd).Unix(),
			internalUserIDs,
		)
		if err != nil {
			return BusinessUserAnalyticsResponse{}, err
		}
		weeklySets = append(weeklySets, users)
		weeklyWindows = append(weeklyWindows, BusinessUserMetricWindow{
			StartDate: currentStart.Format("2006-01-02"),
			EndDate:   currentEnd.Format("2006-01-02"),
		})
	}

	series := make([]BusinessUserWeeklyPoint, 0, businessUserTrendWeeks)
	for index := 1; index < len(weeklySets); index++ {
		currentUsers := weeklySets[index]
		previousUsers := weeklySets[index-1]
		retained := businessUserIntersectionCount(currentUsers, previousUsers)
		series = append(series, BusinessUserWeeklyPoint{
			WeekStart:             weeklyWindows[index].StartDate,
			WeekEnd:               weeklyWindows[index].EndDate,
			WAU:                   int64(len(currentUsers)),
			PreviousWAU:           int64(len(previousUsers)),
			RetainedUsers:         retained,
			PreviousWeekUsers:     int64(len(previousUsers)),
			WeeklyActiveRetention: businessRatio(retained, int64(len(previousUsers))),
		})
	}

	currentWeekUsers := weeklySets[len(weeklySets)-1]
	previousWeekUsers := weeklySets[len(weeklySets)-2]
	retainedUsers := businessUserIntersectionCount(currentWeekUsers, previousWeekUsers)
	mauUsers, err := businessActiveUserSetBetween(
		monthStart.Unix(),
		businessEndOfDay(asOfDay).Unix(),
		internalUserIDs,
	)
	if err != nil {
		return BusinessUserAnalyticsResponse{}, err
	}

	currentWAU := int64(len(currentWeekUsers))
	previousWAU := int64(len(previousWeekUsers))
	dataQuality, err := businessUserDataQuality()
	if err != nil {
		return BusinessUserAnalyticsResponse{}, err
	}
	metrics := BusinessUserMetrics{
		WAU:                   currentWAU,
		PreviousWAU:           previousWAU,
		MAU:                   int64(len(mauUsers)),
		WAUMAURatio:           businessRatio(currentWAU, int64(len(mauUsers))),
		RetainedUsers:         retainedUsers,
		PreviousWeekUsers:     previousWAU,
		WeeklyActiveRetention: businessRatio(retainedUsers, previousWAU),
		WAUChangeAvailable:    previousWAU > 0,
	}
	if previousWAU > 0 {
		metrics.WAUChangeRate = float64(currentWAU-previousWAU) / float64(previousWAU)
	}

	return BusinessUserAnalyticsResponse{
		AsOfDate: asOfDay.Format("2006-01-02"),
		Timezone: dateRange.Timezone,
		WeekWindow: BusinessUserMetricWindow{
			StartDate: weekStart.Format("2006-01-02"),
			EndDate:   weekEnd.Format("2006-01-02"),
		},
		MonthWindow: BusinessUserMetricWindow{
			StartDate: monthStart.Format("2006-01-02"),
			EndDate:   asOfDay.Format("2006-01-02"),
		},
		Metrics:      metrics,
		Series:       series,
		DataQuality:  dataQuality,
		CalculatedAt: now.Unix(),
	}, nil
}

func businessLatestCompleteDay(endDate string, loc *time.Location, now time.Time) (time.Time, error) {
	endDay, err := time.ParseInLocation("2006-01-02", endDate, loc)
	if err != nil {
		return time.Time{}, err
	}
	now = now.In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	latestCompleteDay := today.AddDate(0, 0, -1)
	if endDay.After(latestCompleteDay) {
		return latestCompleteDay, nil
	}
	return endDay, nil
}

func businessEndOfDay(day time.Time) time.Time {
	return day.AddDate(0, 0, 1).Add(-time.Second)
}

func businessUserIntersectionCount(current, previous map[int]struct{}) int64 {
	if len(current) > len(previous) {
		current, previous = previous, current
	}
	var count int64
	for userID := range current {
		if _, ok := previous[userID]; ok {
			count++
		}
	}
	return count
}

func businessRatio(numerator, denominator int64) float64 {
	if denominator <= 0 {
		return 0
	}
	return float64(numerator) / float64(denominator)
}

func businessUserDataQuality() (BusinessUserDataQuality, error) {
	customerIDs := []int{}
	query := DB.Model(&User{}).Where("role < ?", common.RoleAdminUser)
	reservedIDs := []int{1, 2}
	query = query.Where("id NOT IN ?", reservedIDs)
	if err := query.Pluck("id", &customerIDs).Error; err != nil {
		return BusinessUserDataQuality{}, err
	}
	customerSet := make(map[int]struct{}, len(customerIDs))
	for _, id := range customerIDs {
		customerSet[id] = struct{}{}
	}

	var internalAccountCount int64
	if err := DB.Model(&User{}).
		Where("role >= ? OR id IN ?", common.RoleAdminUser, reservedIDs).
		Count(&internalAccountCount).Error; err != nil {
		return BusinessUserDataQuality{}, err
	}

	attributions := []AnalyticsUserAttribution{}
	if err := DB.Model(&AnalyticsUserAttribution{}).
		Where("registered_at > 0").
		Select("user_id, registered_at").
		Find(&attributions).Error; err != nil {
		return BusinessUserDataQuality{}, err
	}
	var exactRegistrationAccounts int64
	var firstExactRegistrationAt int64
	for _, attribution := range attributions {
		if _, ok := customerSet[attribution.UserID]; !ok {
			continue
		}
		exactRegistrationAccounts++
		if firstExactRegistrationAt == 0 || attribution.RegisteredAt < firstExactRegistrationAt {
			firstExactRegistrationAt = attribution.RegisteredAt
		}
	}

	return BusinessUserDataQuality{
		CustomerAccounts:          int64(len(customerIDs)),
		ExcludedInternalAccounts:  internalAccountCount,
		ExactRegistrationAccounts: exactRegistrationAccounts,
		ExactRegistrationCoverage: businessRatio(exactRegistrationAccounts, int64(len(customerIDs))),
		FirstExactRegistrationAt:  firstExactRegistrationAt,
		ActivityFilterNote:        "WAU、MAU 与周留存仅统计普通及高级用户；管理员、Root 与保留内部账号 1/2 已排除。",
		RegistrationCoverageNote:  "注册时间覆盖仅用于判断样本完整性，不参与 WAU、MAU 与周留存计算。",
	}, nil
}
