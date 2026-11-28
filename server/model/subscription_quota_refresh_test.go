package model

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaimSubscriptionDailyRefresh_GrantsConfiguredPackWithinValidityWindow(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	user := &User{
		Username: "sub_refresh_user",
		AffCode:  "sub_refresh_aff",
		Quota:    0,
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:                 "daily-refresh-plan",
		PriceAmount:           10,
		Currency:              "USD",
		DurationUnit:          SubscriptionDurationMonth,
		DurationValue:         1,
		Enabled:               true,
		TotalAmount:           1000,
		QuotaResetPeriod:      SubscriptionResetDaily,
		DailyRefreshEnabled:   true,
		DailyRefreshLimit:     2,
		DailyRefreshValidDays: 7,
		DailyRefreshAmount:    300,
	}
	require.NoError(t, DB.Create(plan).Error)

	packGrantedAt := now - 1800
	sub := &UserSubscription{
		UserId:                user.Id,
		PlanId:                plan.Id,
		AmountTotal:           1000,
		AmountUsed:            800,
		StartTime:             now - 3600,
		EndTime:               now + 86400,
		Status:                "active",
		Source:                "test",
		LastResetTime:         now - 3600,
		NextResetTime:         now + 3600,
		DailyRefreshGrantedAt: packGrantedAt,
	}
	require.NoError(t, DB.Create(sub).Error)

	result, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.EqualValues(t, 800, result.GrantedQuota)
	require.NotNil(t, result.Subscription)
	assert.EqualValues(t, 0, result.Subscription.AmountUsed)
	require.NotNil(t, result.DailyRefresh)
	assert.Equal(t, 1, result.DailyRefresh.Remaining)
	assert.Equal(t, 7, result.DailyRefresh.ValidDays)
	assert.EqualValues(t, packGrantedAt+7*86400, result.DailyRefresh.ValidUntil)
	assert.EqualValues(t, 1000, result.DailyRefresh.RefreshQuota)

	var refreshed UserSubscription
	require.NoError(t, DB.First(&refreshed, sub.Id).Error)
	assert.EqualValues(t, 0, refreshed.AmountUsed)

	var claims []SubscriptionQuotaRefreshClaim
	require.NoError(t, DB.Where("user_subscription_id = ?", sub.Id).Find(&claims).Error)
	require.Len(t, claims, 1)
	assert.EqualValues(t, 800, claims[0].GrantedQuota)
	assert.EqualValues(t, 800, claims[0].AmountUsedBefore)
	assert.EqualValues(t, 0, claims[0].AmountUsedAfter)
	assert.True(t, strings.HasPrefix(claims[0].ClaimKey, "period:"))

	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", 600).Error)
	result, err = ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 600, result.GrantedQuota)
	require.NotNil(t, result.DailyRefresh)
	assert.Equal(t, 0, result.DailyRefresh.Remaining)

	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", 400).Error)
	_, err = ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "本期刷新次数已用完")
}

func TestClaimSubscriptionDailyRefresh_DoesNotReissueByCalendarDay(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	user := &User{
		Username: "sub_refresh_no_daily_reissue_user",
		AffCode:  "sub_refresh_no_daily_reissue_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:                 "refresh-pack-plan",
		PriceAmount:           10,
		Currency:              "USD",
		DurationUnit:          SubscriptionDurationMonth,
		DurationValue:         1,
		Enabled:               true,
		TotalAmount:           1000,
		QuotaResetPeriod:      SubscriptionResetDaily,
		DailyRefreshEnabled:   true,
		DailyRefreshLimit:     1,
		DailyRefreshValidDays: 7,
	}
	require.NoError(t, DB.Create(plan).Error)

	sub := &UserSubscription{
		UserId:                user.Id,
		PlanId:                plan.Id,
		AmountTotal:           1000,
		AmountUsed:            800,
		StartTime:             now - 3600,
		EndTime:               now + 86400,
		Status:                "active",
		Source:                "test",
		LastResetTime:         now - 3600,
		NextResetTime:         now + 3600,
		DailyRefreshGrantedAt: now - 3600,
	}
	require.NoError(t, DB.Create(sub).Error)

	_, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.NoError(t, err)
	yesterday := subscriptionRefreshDateKey(now - 86400)
	require.NoError(t, DB.Model(&SubscriptionQuotaRefreshClaim{}).
		Where("user_subscription_id = ?", sub.Id).
		Update("refresh_date", yesterday).Error)

	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", 500).Error)
	_, err = ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "本期刷新次数已用完")
}

func TestClaimSubscriptionDailyRefresh_NewGrantStartsNewPackWindow(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	user := &User{
		Username: "sub_refresh_new_pack_user",
		AffCode:  "sub_refresh_new_pack_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:                 "refresh-new-pack-plan",
		PriceAmount:           10,
		Currency:              "USD",
		DurationUnit:          SubscriptionDurationMonth,
		DurationValue:         1,
		Enabled:               true,
		TotalAmount:           1000,
		QuotaResetPeriod:      SubscriptionResetDaily,
		DailyRefreshEnabled:   true,
		DailyRefreshLimit:     1,
		DailyRefreshValidDays: 7,
	}
	require.NoError(t, DB.Create(plan).Error)

	oldPackGrantedAt := now - 10*86400
	sub := &UserSubscription{
		UserId:                user.Id,
		PlanId:                plan.Id,
		AmountTotal:           1000,
		AmountUsed:            400,
		StartTime:             oldPackGrantedAt,
		EndTime:               now + 30*86400,
		Status:                "active",
		Source:                "test",
		LastResetTime:         now - 3600,
		NextResetTime:         now + 3600,
		DailyRefreshGrantedAt: oldPackGrantedAt,
	}
	require.NoError(t, DB.Create(sub).Error)

	oldClaim := &SubscriptionQuotaRefreshClaim{
		UserId:             user.Id,
		UserSubscriptionId: sub.Id,
		PlanId:             plan.Id,
		RefreshDate:        subscriptionRefreshDateKey(oldPackGrantedAt),
		RefreshIndex:       1,
		ClaimKey:           "period-old-pack",
		GrantedQuota:       500,
		AmountUsedBefore:   500,
		AmountUsedAfter:    0,
		Source:             "user",
		Status:             subscriptionQuotaRefreshClaimStatusGranted,
	}
	require.NoError(t, DB.Create(oldClaim).Error)
	require.NoError(t, DB.Model(&SubscriptionQuotaRefreshClaim{}).
		Where("id = ?", oldClaim.Id).
		Update("created_at", now).Error)

	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).
		Updates(map[string]interface{}{
			"amount_used":              400,
			"daily_refresh_granted_at": now,
		}).Error)

	result, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 400, result.GrantedQuota)
	require.NotNil(t, result.DailyRefresh)
	assert.Equal(t, 0, result.DailyRefresh.Remaining)
	assert.EqualValues(t, now, result.DailyRefresh.WindowStart)
	assert.EqualValues(t, now+7*86400, result.DailyRefresh.ValidUntil)
}

func TestClaimSubscriptionDailyRefresh_RespectsAbsoluteValidityWindow(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	user := &User{
		Username: "sub_refresh_absolute_window_user",
		AffCode:  "sub_refresh_absolute_window_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:                  "absolute-window-refresh-plan",
		PriceAmount:            10,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		Enabled:                true,
		TotalAmount:            1000,
		QuotaResetPeriod:       SubscriptionResetDaily,
		DailyRefreshEnabled:    true,
		DailyRefreshLimit:      1,
		DailyRefreshValidDays:  7,
		DailyRefreshValidFrom:  now + 60,
		DailyRefreshValidUntil: now + 3600,
	}
	require.NoError(t, DB.Create(plan).Error)

	packGrantedAt := now - 3600
	sub := &UserSubscription{
		UserId:                user.Id,
		PlanId:                plan.Id,
		AmountTotal:           1000,
		AmountUsed:            500,
		StartTime:             now - 3600,
		EndTime:               now + 86400,
		Status:                "active",
		Source:                "test",
		LastResetTime:         now - 3600,
		NextResetTime:         now + 3600,
		DailyRefreshGrantedAt: packGrantedAt,
	}
	require.NoError(t, DB.Create(sub).Error)

	_, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "刷新次数尚未开始")

	require.NoError(t, DB.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).
		Updates(map[string]interface{}{
			"daily_refresh_valid_from":  now - 60,
			"daily_refresh_valid_until": now + 60,
		}).Error)

	result, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 500, result.GrantedQuota)
	require.NotNil(t, result.DailyRefresh)
	assert.EqualValues(t, now-60, result.DailyRefresh.WindowStart)
	assert.EqualValues(t, now+60, result.DailyRefresh.ValidUntil)

	var claim SubscriptionQuotaRefreshClaim
	require.NoError(t, DB.Where("user_subscription_id = ?", sub.Id).First(&claim).Error)
	assert.True(t, strings.HasPrefix(claim.ClaimKey, fmt.Sprintf("period:%d:%d:", sub.Id, packGrantedAt)))

	require.NoError(t, DB.Model(&SubscriptionQuotaRefreshClaim{}).
		Where("id = ?", claim.Id).
		Update("created_at", now-120).Error)
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", 200).Error)
	require.NoError(t, DB.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).
		Updates(map[string]interface{}{
			"daily_refresh_valid_from":  now - 60,
			"daily_refresh_valid_until": now + 3600,
		}).Error)

	_, err = ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "本期刷新次数已用完")
}

func TestClaimSubscriptionDailyRefresh_InvalidAbsoluteWindowIsEmpty(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	user := &User{
		Username: "sub_refresh_empty_window_user",
		AffCode:  "sub_refresh_empty_window_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:                  "empty-window-refresh-plan",
		PriceAmount:            10,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		Enabled:                true,
		TotalAmount:            1000,
		QuotaResetPeriod:       SubscriptionResetDaily,
		DailyRefreshEnabled:    true,
		DailyRefreshLimit:      1,
		DailyRefreshValidFrom:  now - 60,
		DailyRefreshValidUntil: now - 120,
	}
	require.NoError(t, DB.Create(plan).Error)

	sub := &UserSubscription{
		UserId:                user.Id,
		PlanId:                plan.Id,
		AmountTotal:           1000,
		AmountUsed:            500,
		StartTime:             now - 3600,
		EndTime:               now + 86400,
		Status:                "active",
		Source:                "test",
		LastResetTime:         now - 3600,
		NextResetTime:         now + 3600,
		DailyRefreshGrantedAt: now - 3600,
	}
	require.NoError(t, DB.Create(sub).Error)

	status, err := buildSubscriptionDailyRefreshStatusTx(DB, sub, plan, now)
	require.NoError(t, err)
	require.NotNil(t, status)
	assert.EqualValues(t, status.WindowStart, status.ValidUntil)
	assert.EqualValues(t, 0, status.Remaining)

	_, err = ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "刷新次数已过期")
}

func TestClaimSubscriptionDailyRefresh_LegacyGrantAnchorCountsClaimsBeforeAbsoluteStart(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	user := &User{
		Username: "sub_refresh_legacy_window_user",
		AffCode:  "sub_refresh_legacy_window_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:                  "legacy-absolute-window-refresh-plan",
		PriceAmount:            10,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		Enabled:                true,
		TotalAmount:            1000,
		QuotaResetPeriod:       SubscriptionResetDaily,
		DailyRefreshEnabled:    true,
		DailyRefreshLimit:      1,
		DailyRefreshValidFrom:  now - 60,
		DailyRefreshValidUntil: now + 3600,
	}
	require.NoError(t, DB.Create(plan).Error)

	legacyAnchor := now - 3600
	sub := &UserSubscription{
		UserId:        user.Id,
		PlanId:        plan.Id,
		AmountTotal:   1000,
		AmountUsed:    300,
		StartTime:     legacyAnchor,
		EndTime:       now + 86400,
		Status:        "active",
		Source:        "test",
		CreatedAt:     legacyAnchor,
		LastResetTime: legacyAnchor,
		NextResetTime: now + 3600,
	}
	require.NoError(t, DB.Create(sub).Error)
	require.NoError(t, DB.Model(&UserSubscription{}).
		Where("id = ?", sub.Id).
		Update("created_at", now-1800).Error)

	legacyClaim := &SubscriptionQuotaRefreshClaim{
		UserId:             user.Id,
		UserSubscriptionId: sub.Id,
		PlanId:             plan.Id,
		RefreshDate:        subscriptionRefreshDateKey(legacyAnchor),
		RefreshIndex:       1,
		ClaimKey:           fmt.Sprintf("daily:%d:%s:1", sub.Id, subscriptionRefreshDateKey(legacyAnchor)),
		GrantedQuota:       700,
		AmountUsedBefore:   700,
		AmountUsedAfter:    0,
		Source:             "user",
		Status:             subscriptionQuotaRefreshClaimStatusGranted,
	}
	require.NoError(t, DB.Create(legacyClaim).Error)
	require.NoError(t, DB.Model(&SubscriptionQuotaRefreshClaim{}).
		Where("id = ?", legacyClaim.Id).
		Update("created_at", now-3000).Error)

	_, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "本期刷新次数已用完")
}

func TestClaimSubscriptionDailyRefresh_ConcurrentRequestsOnlyGrantOnce(t *testing.T) {
	truncateTables(t)
	now := common.GetTimestamp()
	user := &User{
		Username: "sub_refresh_concurrent_user",
		AffCode:  "sub_refresh_concurrent_aff",
		Quota:    0,
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:               "daily-refresh-concurrent-plan",
		PriceAmount:         10,
		Currency:            "USD",
		DurationUnit:        SubscriptionDurationMonth,
		DurationValue:       1,
		Enabled:             true,
		TotalAmount:         1000,
		QuotaResetPeriod:    SubscriptionResetDaily,
		DailyRefreshEnabled: true,
		DailyRefreshLimit:   1,
		DailyRefreshAmount:  300,
	}
	require.NoError(t, DB.Create(plan).Error)

	sub := &UserSubscription{
		UserId:                user.Id,
		PlanId:                plan.Id,
		AmountTotal:           1000,
		AmountUsed:            800,
		StartTime:             now - 3600,
		EndTime:               now + 86400,
		Status:                "active",
		Source:                "test",
		LastResetTime:         now - 3600,
		NextResetTime:         now + 3600,
		DailyRefreshGrantedAt: now - 3600,
	}
	require.NoError(t, DB.Create(sub).Error)

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	successes := 0
	failures := 0
	for err := range errs {
		if err == nil {
			successes++
		} else {
			failures++
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, 1, failures)

	var refreshed UserSubscription
	require.NoError(t, DB.First(&refreshed, sub.Id).Error)
	assert.EqualValues(t, 0, refreshed.AmountUsed)

	var count int64
	require.NoError(t, DB.Model(&SubscriptionQuotaRefreshClaim{}).Where("user_subscription_id = ?", sub.Id).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestClaimSubscriptionDailyRefresh_RejectsInvalidStates(t *testing.T) {
	t.Run("amount unused", func(t *testing.T) {
		truncateTables(t)
		now := common.GetTimestamp()
		user := &User{Username: "sub_refresh_unused", AffCode: "sub_refresh_unused_aff", Status: 1}
		require.NoError(t, DB.Create(user).Error)
		plan := &SubscriptionPlan{
			Title:               "daily-refresh-unused-plan",
			PriceAmount:         10,
			Currency:            "USD",
			DurationUnit:        SubscriptionDurationMonth,
			DurationValue:       1,
			Enabled:             true,
			TotalAmount:         1000,
			QuotaResetPeriod:    SubscriptionResetDaily,
			DailyRefreshEnabled: true,
			DailyRefreshLimit:   1,
			DailyRefreshAmount:  300,
		}
		require.NoError(t, DB.Create(plan).Error)
		sub := &UserSubscription{
			UserId:        user.Id,
			PlanId:        plan.Id,
			AmountTotal:   1000,
			AmountUsed:    0,
			StartTime:     now - 3600,
			EndTime:       now + 86400,
			Status:        "active",
			Source:        "test",
			LastResetTime: now - 3600,
			NextResetTime: now + 3600,
		}
		require.NoError(t, DB.Create(sub).Error)
		_, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "当前无需刷新")
	})

	t.Run("weekly plan refreshes current period", func(t *testing.T) {
		truncateTables(t)
		now := common.GetTimestamp()
		user := &User{Username: "sub_refresh_non_daily", AffCode: "sub_refresh_non_daily_aff", Status: 1}
		require.NoError(t, DB.Create(user).Error)
		plan := &SubscriptionPlan{
			Title:               "weekly-refresh-plan",
			PriceAmount:         10,
			Currency:            "USD",
			DurationUnit:        SubscriptionDurationMonth,
			DurationValue:       1,
			Enabled:             true,
			TotalAmount:         1000,
			QuotaResetPeriod:    SubscriptionResetWeekly,
			DailyRefreshEnabled: true,
			DailyRefreshLimit:   1,
			DailyRefreshAmount:  300,
		}
		require.NoError(t, DB.Create(plan).Error)
		sub := &UserSubscription{
			UserId:        user.Id,
			PlanId:        plan.Id,
			AmountTotal:   1000,
			AmountUsed:    500,
			StartTime:     now - 3600,
			EndTime:       now + 86400,
			Status:        "active",
			Source:        "test",
			LastResetTime: now - 3600,
			NextResetTime: now + 3600,
		}
		require.NoError(t, DB.Create(sub).Error)
		result, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
		require.NoError(t, err)
		assert.EqualValues(t, 500, result.GrantedQuota)
		require.NotNil(t, result.Subscription)
		assert.EqualValues(t, 0, result.Subscription.AmountUsed)
	})

	t.Run("inactive subscription", func(t *testing.T) {
		truncateTables(t)
		now := common.GetTimestamp()
		user := &User{Username: "sub_refresh_inactive", AffCode: "sub_refresh_inactive_aff", Status: 1}
		require.NoError(t, DB.Create(user).Error)
		plan := &SubscriptionPlan{
			Title:               "inactive-refresh-plan",
			PriceAmount:         10,
			Currency:            "USD",
			DurationUnit:        SubscriptionDurationMonth,
			DurationValue:       1,
			Enabled:             true,
			TotalAmount:         1000,
			QuotaResetPeriod:    SubscriptionResetDaily,
			DailyRefreshEnabled: true,
			DailyRefreshLimit:   1,
			DailyRefreshAmount:  300,
		}
		require.NoError(t, DB.Create(plan).Error)
		sub := &UserSubscription{
			UserId:        user.Id,
			PlanId:        plan.Id,
			AmountTotal:   1000,
			AmountUsed:    500,
			StartTime:     now - 7200,
			EndTime:       now - 3600,
			Status:        "expired",
			Source:        "test",
			LastResetTime: now - 7200,
			NextResetTime: now - 3600,
		}
		require.NoError(t, DB.Create(sub).Error)
		_, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "当前订阅未生效")
	})

	t.Run("refresh pack expired", func(t *testing.T) {
		truncateTables(t)
		now := common.GetTimestamp()
		user := &User{Username: "sub_refresh_expired_window", AffCode: "sub_refresh_expired_window_aff", Status: 1}
		require.NoError(t, DB.Create(user).Error)
		plan := &SubscriptionPlan{
			Title:                 "expired-window-refresh-plan",
			PriceAmount:           10,
			Currency:              "USD",
			DurationUnit:          SubscriptionDurationMonth,
			DurationValue:         1,
			Enabled:               true,
			TotalAmount:           1000,
			QuotaResetPeriod:      SubscriptionResetDaily,
			DailyRefreshEnabled:   true,
			DailyRefreshLimit:     1,
			DailyRefreshValidDays: 7,
		}
		require.NoError(t, DB.Create(plan).Error)
		sub := &UserSubscription{
			UserId:                user.Id,
			PlanId:                plan.Id,
			AmountTotal:           1000,
			AmountUsed:            500,
			StartTime:             now - 8*86400,
			EndTime:               now + 86400,
			Status:                "active",
			Source:                "test",
			LastResetTime:         now - 3600,
			NextResetTime:         now + 3600,
			DailyRefreshGrantedAt: now - 8*86400,
		}
		require.NoError(t, DB.Create(sub).Error)
		_, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "刷新次数已过期")
	})
}
