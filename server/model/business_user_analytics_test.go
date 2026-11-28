package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestBuildBusinessUserAnalyticsUsesCompleteWindowsAndExcludesInternalAccounts(t *testing.T) {
	truncateTables(t)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	customers := []*User{
		{Id: 101, Username: "user-analytics-a", Password: "x", Role: common.RoleCommonUser, AffCode: "user-analytics-a"},
		{Id: 102, Username: "user-analytics-b", Password: "x", Role: common.RoleAdvancedUser, AffCode: "user-analytics-b"},
		{Id: 103, Username: "user-analytics-c", Password: "x", Role: common.RoleCommonUser, AffCode: "user-analytics-c"},
	}
	for _, user := range customers {
		require.NoError(t, DB.Create(user).Error)
	}
	admin := &User{Id: 104, Username: "user-analytics-admin", Password: "x", Role: common.RoleAdminUser, AffCode: "user-analytics-admin"}
	require.NoError(t, DB.Create(admin).Error)

	logAt := func(userID int, date string) {
		day, parseErr := time.ParseInLocation("2006-01-02", date, loc)
		require.NoError(t, parseErr)
		require.NoError(t, LOG_DB.Create(&Log{
			UserId:    userID,
			Type:      LogTypeConsume,
			CreatedAt: day.Add(12 * time.Hour).Unix(),
			Quota:     100,
		}).Error)
	}

	// Previous complete week: 2026-06-29 to 2026-07-05.
	logAt(customers[0].Id, "2026-07-01")
	logAt(customers[1].Id, "2026-07-02")
	logAt(admin.Id, "2026-07-03")
	logAt(1, "2026-07-04")

	// Current complete week: 2026-07-06 to 2026-07-12.
	logAt(customers[0].Id, "2026-07-08")
	logAt(customers[2].Id, "2026-07-10")
	logAt(admin.Id, "2026-07-11")
	logAt(2, "2026-07-12")

	// MAU continues through the latest complete day (2026-07-16).
	logAt(customers[1].Id, "2026-07-14")

	require.NoError(t, DB.Create(&AnalyticsUserAttribution{
		UserID:       customers[0].Id,
		RegisteredAt: time.Date(2026, 7, 1, 9, 0, 0, 0, loc).Unix(),
	}).Error)
	require.NoError(t, DB.Create(&AnalyticsUserAttribution{
		UserID:       customers[1].Id,
		RegisteredAt: time.Date(2026, 7, 2, 9, 0, 0, 0, loc).Unix(),
	}).Error)
	require.NoError(t, DB.Create(&AnalyticsUserAttribution{
		UserID:       admin.Id,
		RegisteredAt: time.Date(2026, 7, 2, 10, 0, 0, 0, loc).Unix(),
	}).Error)

	dateRange := BusinessDateRange{
		StartDate:      "2026-07-11",
		EndDate:        "2026-07-17",
		StartTimestamp: time.Date(2026, 7, 11, 0, 0, 0, 0, loc).Unix(),
		EndTimestamp:   time.Date(2026, 7, 18, 0, 0, 0, 0, loc).Add(-time.Second).Unix(),
		Timezone:       "Asia/Shanghai",
	}
	now := time.Date(2026, 7, 17, 16, 0, 0, 0, loc)
	resp, err := buildBusinessUserAnalyticsAt(dateRange, loc, now)
	require.NoError(t, err)

	require.Equal(t, "2026-07-16", resp.AsOfDate)
	require.Equal(t, BusinessUserMetricWindow{StartDate: "2026-07-06", EndDate: "2026-07-12"}, resp.WeekWindow)
	require.Equal(t, BusinessUserMetricWindow{StartDate: "2026-06-17", EndDate: "2026-07-16"}, resp.MonthWindow)
	require.EqualValues(t, 2, resp.Metrics.WAU)
	require.EqualValues(t, 2, resp.Metrics.PreviousWAU)
	require.EqualValues(t, 3, resp.Metrics.MAU)
	require.InDelta(t, 2.0/3.0, resp.Metrics.WAUMAURatio, 0.000001)
	require.EqualValues(t, 1, resp.Metrics.RetainedUsers)
	require.InDelta(t, 0.5, resp.Metrics.WeeklyActiveRetention, 0.000001)
	require.Len(t, resp.Series, businessUserTrendWeeks)
	require.EqualValues(t, 2, resp.Series[len(resp.Series)-1].WAU)
	require.EqualValues(t, 1, resp.Series[len(resp.Series)-1].RetainedUsers)
	require.EqualValues(t, 3, resp.DataQuality.CustomerAccounts)
	require.EqualValues(t, 1, resp.DataQuality.ExcludedInternalAccounts)
	require.EqualValues(t, 2, resp.DataQuality.ExactRegistrationAccounts)
	require.InDelta(t, 2.0/3.0, resp.DataQuality.ExactRegistrationCoverage, 0.000001)
}
