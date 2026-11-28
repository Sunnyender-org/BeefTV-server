package model

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCreditSucceedsWhenQuotaAlertLatchResetFails(t *testing.T) {
	truncateTables(t)

	prevHook := testQuotaAlertResetHook
	prevBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	testQuotaAlertResetHook = func(userID int, market string) error {
		return errors.New("simulated latch column write failure")
	}
	t.Cleanup(func() {
		testQuotaAlertResetHook = prevHook
		common.BatchUpdateEnabled = prevBatch
	})

	user := &User{
		Username:                    "latch-fail-credit-" + common.GetUUID()[:8],
		Password:                    "password",
		Quota:                       1_000_000,
		QuotaAlertNotifiedAt:        1700000000,
		QuotaAlertNotifiedThreshold: 10_000_000,
	}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, DB.Create(&UserWallet{
		UserID:                      user.Id,
		Market:                      WalletMarketEnterprise,
		Quota:                       1_000_000,
		QuotaAlertNotifiedAt:        1700000000,
		QuotaAlertNotifiedThreshold: 10_000_000,
	}).Error)

	// Domestic credit commits and returns nil even when best-effort latch reset errors.
	require.NoError(t, IncreaseUserQuota(user.Id, 15_000_000, true))
	domestic, err := GetUserQuotaForMarket(user.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	require.Equal(t, 16_000_000, domestic)

	// Enterprise market credit commits and returns nil even when best-effort latch reset errors.
	require.NoError(t, IncreaseUserQuotaForMarket(user.Id, WalletMarketEnterprise, 15_000_000))
	enterprise, err := GetUserQuotaForMarket(user.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 16_000_000, enterprise)
}

func TestReleaseWalletQuotaAlertRequiresExactClaimTokenAndThreshold(t *testing.T) {
	truncateTables(t)

	user := &User{
		Username: "release-token-" + common.GetUUID()[:8],
		Password: "password",
		Quota:    5_000_000,
	}
	require.NoError(t, DB.Create(user).Error)

	ctx, err := GetUserQuotaAlertContext(user.Id, WalletMarketDomestic)
	require.NoError(t, err)
	claimed1, token1, _, err := ClaimWalletQuotaAlert(user.Id, WalletMarketDomestic, 10_000_000, ctx.Quota, ctx.NotifiedAt, ctx.NotifiedThreshold)
	require.NoError(t, err)
	require.True(t, claimed1)
	require.Positive(t, token1)

	// User raises threshold -> second claim uses a strictly greater token.
	require.NoError(t, ResetAllWalletQuotaAlertsForUser(user.Id))
	ctx, err = GetUserQuotaAlertContext(user.Id, WalletMarketDomestic)
	require.NoError(t, err)
	claimed2, token2, _, err := ClaimWalletQuotaAlert(user.Id, WalletMarketDomestic, 15_000_000, ctx.Quota, ctx.NotifiedAt, ctx.NotifiedThreshold)
	require.NoError(t, err)
	require.True(t, claimed2)
	require.Greater(t, token2, token1)

	// Old release must NOT clear the newer claim.
	require.NoError(t, ReleaseWalletQuotaAlert(user.Id, WalletMarketDomestic, token1, 10_000_000))
	ctxAfterStaleRelease, err := GetUserQuotaAlertContext(user.Id, WalletMarketDomestic)
	require.NoError(t, err)
	require.Equal(t, token2, ctxAfterStaleRelease.NotifiedAt)
	require.Equal(t, 15_000_000, ctxAfterStaleRelease.NotifiedThreshold)

	// Exact token + threshold DOES release the slot.
	require.NoError(t, ReleaseWalletQuotaAlert(user.Id, WalletMarketDomestic, token2, 15_000_000))
	ctxAfterRelease, err := GetUserQuotaAlertContext(user.Id, WalletMarketDomestic)
	require.NoError(t, err)
	require.Zero(t, ctxAfterRelease.NotifiedAt)
	require.Zero(t, ctxAfterRelease.NotifiedThreshold)
}

func TestAdminWalletCreditsReArmLatch(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&AdminWalletAdjustment{}, &Token{}))

	user := &User{
		Username:                    "admin-rearm-" + common.GetUUID()[:8],
		Password:                    "password",
		Quota:                       8_000_000,
		QuotaAlertNotifiedAt:        1700000001,
		QuotaAlertNotifiedThreshold: 10_000_000,
	}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, DB.Create(&UserWallet{
		UserID:                      user.Id,
		Market:                      WalletMarketEnterprise,
		Quota:                       8_000_000,
		QuotaAlertNotifiedAt:        1700000001,
		QuotaAlertNotifiedThreshold: 10_000_000,
	}).Error)

	// Admin credit pushes Enterprise wallet back above the prior 10M threshold -> clears Enterprise latch.
	_, replayed, err := AdjustUserWalletByAdmin(
		user.Id,
		WalletMarketEnterprise,
		AdminWalletModeAdd,
		17_000_000,
		"top-up credit",
		user.Id,
		"admin-rearm-"+common.GetUUID()[:8],
	)
	require.NoError(t, err)
	require.False(t, replayed)

	entCtx, err := GetUserQuotaAlertContext(user.Id, WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 25_000_000, entCtx.Quota)
	require.Zero(t, entCtx.NotifiedAt)
	require.Zero(t, entCtx.NotifiedThreshold)

	// Domestic latch stays armed until domestic balance recovers.
	domCtxBefore, err := GetUserQuotaAlertContext(user.Id, WalletMarketDomestic)
	require.NoError(t, err)
	require.NotZero(t, domCtxBefore.NotifiedAt)
}

func TestSubscriptionLatchReArmsAcrossCompositeUsageAndTaskReservationAndFencesActiveClaim(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&UserSubscription{}, &UserSubscriptionAlertState{}, &BillingReservation{}, &BillingReservationAllocation{}, &Task{}, &Token{}))

	user := &User{
		Username: "sub-latch-paths-" + common.GetUUID()[:8],
		Password: "password",
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, DB.Create(user).Error)

	now := common.GetTimestamp()
	sub := &UserSubscription{
		UserId:      user.Id,
		AmountTotal: 20_000_000,
		AmountUsed:  12_000_000, // 8M left (< 10M threshold)
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, DB.Create(sub).Error)

	// 1) Initial claim locks the period latch and verifies remaining quota (8M).
	claimed, _, _, verifiedRem, err := ClaimSubscriptionQuotaAlert(sub.Id, user.Id, false, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.EqualValues(t, 8_000_000, verifiedRem)

	// Calling recovery while remaining is still below threshold must NOT clear the active claim.
	ResetUserSubscriptionQuotaAlertsIfRecovered(user.Id)
	var stillLatched UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&stillLatched).Error)
	require.NotZero(t, stillLatched.NotifiedAt)
	require.Equal(t, 10_000_000, stillLatched.NotifiedThreshold)
	require.EqualValues(t, 10_000_000, stillLatched.EffThreshold)

	// 2) Composite refund via PostConsumeUserSubscriptionDeltaIfSamePeriod clears latch once >= threshold.
	applied, err := PostConsumeUserSubscriptionDeltaIfSamePeriod(sub.Id, -3_000_000, 1) // remaining 11M >= 10M
	require.NoError(t, err)
	require.True(t, applied)
	var clearedAfterIfSame UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&clearedAfterIfSame).Error)
	require.Zero(t, clearedAfterIfSame.NotifiedAt)
	require.Zero(t, clearedAfterIfSame.NotifiedThreshold)

	// Claim while current live balance is >= threshold must reject without setting a latch.
	claimed, _, _, _, err = ClaimSubscriptionQuotaAlert(sub.Id, user.Id, false, 10_000_000)
	require.NoError(t, err)
	require.False(t, claimed)
	var stillUnlatched UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&stillUnlatched).Error)
	require.Zero(t, stillUnlatched.NotifiedAt)

	// 3) Re-drop & re-claim, then verify PostConsumeUserSubscriptionDeltaCappedIfSamePeriod re-arms.
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(13_000_000)).Error)
	claimed, _, _, verifiedRem, err = ClaimSubscriptionQuotaAlert(sub.Id, user.Id, false, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.EqualValues(t, 7_000_000, verifiedRem)

	cappedApplied, err := PostConsumeUserSubscriptionDeltaCappedIfSamePeriod(sub.Id, -4_000_000, 1) // remaining 11M >= 10M
	require.NoError(t, err)
	require.EqualValues(t, 4_000_000, cappedApplied)
	var clearedAfterCapped UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&clearedAfterCapped).Error)
	require.Zero(t, clearedAfterCapped.NotifiedAt)

	// 4) Reservation-based async image task commit with SubscriptionId=0 and AppliedDelta<0 re-arms latch.
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(12_000_000)).Error)
	claimed, _, _, _, err = ClaimSubscriptionQuotaAlert(sub.Id, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)

	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(8_000_000)).Error)
	PublishTaskBillingCommit(&Task{
		TaskID: "res-img-task-" + common.GetUUID()[:8],
		UserId: user.Id,
		Status: TaskStatusFailure,
		PrivateData: TaskPrivateData{
			WalletMarket:                WalletMarketDomestic,
			BillingSource:               "composite",
			BillingReservationRequestID: "res-" + common.GetUUID()[:8],
		},
	}, TaskBillingResult{
		Won:           true,
		Market:        WalletMarketDomestic,
		BillingSource: "composite",
		AppliedDelta:  -4_000_000,
	})
	var clearedAfterTask UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&clearedAfterTask).Error)
	require.Zero(t, clearedAfterTask.NotifiedAt)
	require.Zero(t, clearedAfterTask.NotifiedThreshold)
}

func TestSubscriptionDailyRefreshMixedPooledSingleAndSQLiteAggregateCAS(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&UserSubscription{}, &SubscriptionPlan{}, &SubscriptionQuotaRefreshClaim{}))

	user := &User{
		Username: "sub-daily-mixed-" + common.GetUUID()[:8],
		Password: "password",
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:               "Daily Refresh Test Plan",
		TotalAmount:         20_000_000,
		QuotaResetPeriod:    SubscriptionResetNever,
		DailyRefreshEnabled: true,
		DailyRefreshLimit:   2,
	}
	require.NoError(t, DB.Create(plan).Error)

	now := common.GetTimestamp()
	sub1 := &UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 20_000_000,
		AmountUsed:  12_000_000, // 8M left (< 10M threshold)
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, DB.Create(sub1).Error)

	// 1) Initial drop latches user; ClaimSubscriptionDailyRefresh clears the latch post-commit.
	claimed, _, _, rem, err := ClaimSubscriptionQuotaAlert(sub1.Id, user.Id, false, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.EqualValues(t, 8_000_000, rem)

	refreshRes, err := ClaimSubscriptionDailyRefresh(user.Id, sub1.Id)
	require.NoError(t, err)
	require.EqualValues(t, 12_000_000, refreshRes.GrantedQuota)

	var afterRefresh UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&afterRefresh).Error)
	require.Zero(t, afterRefresh.NotifiedAt)
	require.Zero(t, afterRefresh.NotifiedThreshold)

	// Dropping below threshold after refresh claims cleanly again.
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub1.Id).Update("amount_used", int64(13_000_000)).Error)
	claimed, _, _, rem, err = ClaimSubscriptionQuotaAlert(sub1.Id, user.Id, false, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.EqualValues(t, 7_000_000, rem)

	// 2) Multi-card mixed pooled and single-card concurrent claims allow at most ONE winner.
	require.NoError(t, ResetAllWalletQuotaAlertsForUser(user.Id))
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub1.Id).Update("amount_used", int64(15_000_000)).Error) // 5M left
	sub2 := &UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 10_000_000,
		AmountUsed:  7_000_000, // 3M left (agg = 8M < 10M)
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, DB.Create(sub2).Error)

	var wg sync.WaitGroup
	wins := make(chan bool, 9)
	for i := 0; i < 3; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			ok, _, _, _, _ := ClaimSubscriptionQuotaAlert(sub1.Id, user.Id, false, 10_000_000)
			wins <- ok
		}()
		go func() {
			defer wg.Done()
			ok, _, _, _, _ := ClaimSubscriptionQuotaAlert(sub2.Id, user.Id, false, 10_000_000)
			wins <- ok
		}()
		go func() {
			defer wg.Done()
			ok, _, _, _, _ := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
			wins <- ok
		}()
	}
	wg.Wait()
	close(wins)
	winCount := 0
	for ok := range wins {
		if ok {
			winCount++
		}
	}
	require.Equal(t, 1, winCount)

	// 3) Pooled SQLite CAS rejects claiming when aggregate is >= threshold and only clears once recovered.
	require.NoError(t, ResetAllWalletQuotaAlertsForUser(user.Id))
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub2.Id).Update("amount_used", int64(2_000_000)).Error) // 5M + 8M = 13M >= 10M
	claimed, _, _, _, err = ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.False(t, claimed)

	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub2.Id).Update("amount_used", int64(7_000_000)).Error) // 5M + 3M = 8M < 10M
	claimed, _, _, rem, err = ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.EqualValues(t, 8_000_000, rem)

	// Partial recovery still < 10M (5M + 4M = 9M) keeps pooled latch armed.
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub2.Id).Update("amount_used", int64(6_000_000)).Error)
	ResetUserSubscriptionQuotaAlertsIfRecovered(user.Id)
	var pooledStillLatched UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&pooledStillLatched).Error)
	require.NotZero(t, pooledStillLatched.NotifiedAt)

	// Aggregate recovery >= 10M (5M + 7M = 12M) clears pooled latch.
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub2.Id).Update("amount_used", int64(3_000_000)).Error)
	ResetUserSubscriptionQuotaAlertsIfRecovered(user.Id)
	var pooledCleared UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&pooledCleared).Error)
	require.Zero(t, pooledCleared.NotifiedAt)
	require.Zero(t, pooledCleared.NotifiedThreshold)
}

func TestSubscriptionCreditDropResetInterleavingAndReservationConcurrency(t *testing.T) {
	dsn := "file:" + filepath.Join(t.TempDir(), "sub_conc.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, dbErr := db.DB()
	require.NoError(t, dbErr)
	sqlDB.SetMaxOpenConns(4)
	sqlDB.SetMaxIdleConns(4)

	prevDB, prevLogDB := DB, LOG_DB
	prevSQLite, prevMySQL, prevPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	DB, LOG_DB = db, db
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	t.Cleanup(func() {
		DB, LOG_DB = prevDB, prevLogDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = prevSQLite, prevMySQL, prevPostgres
		_ = sqlDB.Close()
	})
	require.NoError(t, db.AutoMigrate(
		&User{},
		&UserWallet{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&UserSubscriptionAlertState{},
		&SubscriptionPreConsumeRecord{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	))

	user := &User{
		Username: "sub-interleave-" + common.GetUUID()[:8],
		Password: "password",
		Status:   common.UserStatusEnabled,
		Quota:    20_000_000,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:            "Interleave Plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      20_000_000,
		QuotaResetPeriod: SubscriptionResetNever,
	}
	require.NoError(t, DB.Create(plan).Error)

	now := common.GetTimestamp()
	subA := &UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 15_000_000,
		AmountUsed:  10_000_000, // 5M left
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, DB.Create(subA).Error)
	subB := &UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 15_000_000,
		AmountUsed:  12_000_000, // 3M left (pool = 8M < 10M)
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, DB.Create(subB).Error)

	// 1) Initial pooled drop latches token1 and sets SubQuotaAlertPeakPool to 8M (< 10M).
	claimed, token1, _, rem, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.EqualValues(t, 8_000_000, rem)

	// 2) Order 1: Pooled reservation settle/refund credits subA & subB (6M -> 12M >= 10M) while
	// latched on token1; before post-commit Reset runs, cross-card debit consumes subB down by 7M
	// (pool = 5M < 10M), yet PeakPool preserves the 12M peak so subsequent Claim wins token2 > token1.
	require.NoError(t, ResetAllWalletQuotaAlertsForUser(user.Id))
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", subA.Id).Update("amount_used", int64(10_000_000)).Error) // 5M left
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", subB.Id).Update("amount_used", int64(8_000_000)).Error)  // 7M left

	poolResID := "pool-credit-drop-" + common.GetUUID()[:8]
	_, err = ReserveBillingReservation(BillingReservationRequest{
		RequestId:    poolResID,
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_first",
		ConsumeOrder: "expires_first",
		Amount:       6_000_000, // reserves 5M from subA + 1M from subB -> pool now 6M (< 10M)
	})
	require.NoError(t, err)

	claimed, token1, _, rem, err = ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.EqualValues(t, 6_000_000, rem)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		_, _, sErr := SettleBillingReservationWithDB(tx, poolResID, 0) // refunds 6M -> pool 12M >= 10M
		return sErr
	}))
	var statePeakCheck UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&statePeakCheck).Error)
	require.EqualValues(t, 12_000_000, statePeakCheck.PeakPool)
	require.Greater(t, statePeakCheck.PeakPoolSeq, token1)

	// Cross-card debit immediately consumes subB down to 0 left (pool drops to 5M < 10M) BEFORE Reset runs.
	require.NoError(t, PostConsumeUserSubscriptionDelta(subB.Id, 7_000_000))

	// Claim runs BEFORE delayed Reset -> must succeed via PeakPool with token2 > token1!
	claimed, token2, _, rem2, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.Greater(t, token2, token1)
	require.EqualValues(t, 5_000_000, rem2)

	// Delayed post-commit Reset arriving AFTER token2 was claimed must preserve token2.
	ResetUserSubscriptionQuotaAlertsIfRecovered(user.Id)
	var stateAfterDelayedReset UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&stateAfterDelayedReset).Error)
	require.Equal(t, token2, stateAfterDelayedReset.NotifiedAt)

	claimedDup, _, _, _, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.False(t, claimedDup)

	// 3) Partial credit that stays BELOW threshold (pool 5M -> 8M < 10M) then drop (8M -> 6M) must NOT re-arm.
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		applied, _, pErr := postConsumeUserSubscriptionDeltaIfSamePeriodWithDB(tx, subB.Id, -3_000_000, 1)
		require.True(t, applied)
		return pErr
	}))
	require.NoError(t, PostConsumeUserSubscriptionDelta(subB.Id, 2_000_000)) // 6M pool
	claimedPartial, _, _, _, err := ClaimSubscriptionQuotaAlert(subB.Id, user.Id, false, 10_000_000)
	require.NoError(t, err)
	require.False(t, claimedPartial)

	// 4) Order 2: In-tx credit (subA 5M -> 12M left, pool 13M >= 10M) -> Drop (subA -> 6M left) -> Reset runs BEFORE Claim -> clears token2 -> Claim wins token3 > token2.
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		applied, _, pErr := postConsumeUserSubscriptionDeltaIfSamePeriodWithDB(tx, subA.Id, -7_000_000, 1) // subA has 12M left
		require.True(t, applied)
		return pErr
	}))
	require.NoError(t, PostConsumeUserSubscriptionDelta(subA.Id, 6_000_000)) // subA 6M + subB 1M = 7M

	ResetUserSubscriptionQuotaAlertsIfRecovered(user.Id)
	var stateAfterOrder2Reset UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&stateAfterOrder2Reset).Error)
	require.Zero(t, stateAfterOrder2Reset.NotifiedAt)

	claimed, token3, _, rem3, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.Greater(t, token3, token2)
	require.EqualValues(t, 7_000_000, rem3)

	// 4.5) Non-reservation single-card partial refund (subA 4M -> 6M while subB stays 4M -> pool = 10M >= 10M
	// while neither card alone reaches 10M), followed by cross-card debit on subB (4M -> 1M) BEFORE Reset:
	// pool watermark records 10M cleanly so subsequent pooled Claim re-arms while delayed Reset preserves new token.
	require.NoError(t, ResetAllWalletQuotaAlertsForUser(user.Id))
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", subA.Id).Update("amount_used", int64(11_000_000)).Error) // 4M left
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", subB.Id).Update("amount_used", int64(11_000_000)).Error) // 4M left (pool 8M < 10M)
	claimedNR1, tokenNR1, _, remNR1, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimedNR1)
	require.EqualValues(t, 8_000_000, remNR1)

	reqNR := "nonres-two-card-pool-" + common.GetUUID()[:8]
	require.NoError(t, DB.Create(&SubscriptionPreConsumeRecord{
		RequestId:          reqNR,
		UserId:             user.Id,
		UserSubscriptionId: subA.Id,
		PeriodEpoch:        1,
		PreConsumed:        2_000_000,
		Status:             "consumed",
	}).Error)
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		applied, refErr := RefundSubscriptionPreConsumeWithDBResult(tx, reqNR)
		require.EqualValues(t, -2_000_000, applied)
		return refErr
	}))
	var nrPeakState UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&nrPeakState).Error)
	require.EqualValues(t, 10_000_000, nrPeakState.PeakPool)
	require.Greater(t, nrPeakState.PeakPoolSeq, tokenNR1)

	// Cross-card debit drops subB 4M -> 1M (pool = 7M < 10M) before post-commit Reset runs.
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", subB.Id).Update("amount_used", int64(14_000_000)).Error)
	claimedNR2, tokenNR2, _, remNR2, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimedNR2)
	require.Greater(t, tokenNR2, tokenNR1)
	require.EqualValues(t, 7_000_000, remNR2)

	// Delayed post-commit Reset preserves tokenNR2, and follow-up pooled claim deduplicates.
	ResetUserSubscriptionQuotaAlertsIfRecovered(user.Id)
	var nrAfterReset UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&nrAfterReset).Error)
	require.Equal(t, tokenNR2, nrAfterReset.NotifiedAt)
	claimedNRDup, _, _, _, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
	require.NoError(t, err)
	require.False(t, claimedNRDup)

	// 5) Multi-connection WAL concurrency exercise combining Reserve/Refund, Claim, and Reset.
	require.NoError(t, ResetAllWalletQuotaAlertsForUser(user.Id))
	retryBusy := func(op func() error) error {
		for attempt := 0; attempt < 15; attempt++ {
			opErr := op()
			if opErr == nil {
				return nil
			}
			msg := strings.ToLower(opErr.Error())
			if !strings.Contains(msg, "database is locked") && !strings.Contains(msg, "sqlite_busy") {
				return opErr
			}
		}
		return op()
	}
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 4; i++ {
		reqID := fmt.Sprintf("conc-res-%d-%s", i, common.GetUUID()[:6])
		wg.Add(3)
		go func(id string) {
			defer wg.Done()
			if rErr := retryBusy(func() error {
				_, e := ReserveBillingReservation(BillingReservationRequest{
					RequestId:    id,
					UserId:       user.Id,
					ModelName:    "test-model",
					Preference:   "subscription_first",
					ConsumeOrder: "expires_first",
					Amount:       500_000,
				})
				return e
			}); rErr != nil {
				errs <- rErr
				return
			}
			if refErr := retryBusy(func() error {
				_, e := RefundBillingReservation(id)
				return e
			}); refErr != nil {
				errs <- refErr
			}
		}(reqID)
		go func() {
			defer wg.Done()
			if cErr := retryBusy(func() error {
				_, _, _, _, e := ClaimSubscriptionQuotaAlert(subA.Id, user.Id, true, 10_000_000)
				return e
			}); cErr != nil {
				errs <- cErr
			}
		}()
		go func() {
			defer wg.Done()
			ResetUserSubscriptionQuotaAlertsIfRecovered(user.Id)
		}()
	}
	wg.Wait()
	close(errs)
	for opErr := range errs {
		require.NoError(t, opErr)
	}
}

func TestSubscriptionCreditsAndClaimsSucceedWhenWatermarkSQLFails(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(
		t,
		&User{},
		&UserWallet{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&UserSubscriptionAlertState{},
		&SubscriptionPreConsumeRecord{},
		&SubscriptionQuotaRefreshClaim{},
		&BillingReservation{},
		&BillingReservationAllocation{},
		&Log{},
	)
	sqlDB, dbErr := db.DB()
	require.NoError(t, dbErr)
	sqlDB.SetMaxOpenConns(1)

	prevWMHook := testSubWatermarkHook
	testSubWatermarkHook = func(tx *gorm.DB) error {
		return tx.Exec("UPDATE nonexistent_alert_watermark_table SET x = 1").Error
	}
	t.Cleanup(func() {
		testSubWatermarkHook = prevWMHook
	})

	user := &User{
		Username: "sub-wm-fail-" + common.GetUUID()[:8],
		Password: "password",
		Status:   common.UserStatusEnabled,
		Quota:    10_000_000,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:               "WM Fail Safe Plan",
		DurationUnit:        SubscriptionDurationMonth,
		DurationValue:       1,
		TotalAmount:         20_000_000,
		QuotaResetPeriod:    SubscriptionResetNever,
		DailyRefreshEnabled: true,
		DailyRefreshLimit:   2,
	}
	require.NoError(t, DB.Create(plan).Error)

	now := common.GetTimestamp()
	sub := &UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 20_000_000,
		AmountUsed:  15_000_000, // 5M left
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, DB.Create(sub).Error)

	// 1) RefundSubscriptionPreConsume still commits refund even when watermark SQL fails inside savepoint.
	reqSub := "sub-ref-wm-fail-" + common.GetUUID()[:8]
	require.NoError(t, DB.Create(&SubscriptionPreConsumeRecord{
		RequestId:          reqSub,
		UserId:             user.Id,
		UserSubscriptionId: sub.Id,
		PeriodEpoch:        1,
		PreConsumed:        3_000_000,
		Status:             "consumed",
	}).Error)
	require.NoError(t, RefundSubscriptionPreConsume(reqSub))
	var afterRefund UserSubscription
	require.NoError(t, DB.First(&afterRefund, sub.Id).Error)
	require.EqualValues(t, 12_000_000, afterRefund.AmountUsed)

	// 2) SettleBillingReservation (partial refund) still commits even when pooled watermark SQL fails inside savepoint.
	resID := "pool-wm-fail-" + common.GetUUID()[:8]
	_, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    resID,
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_first",
		ConsumeOrder: "expires_first",
		Amount:       4_000_000, // amount_used -> 16M
	})
	require.NoError(t, err)
	settled, err := SettleBillingReservation(resID, 1_000_000) // refunds 3M -> amount_used 13M
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, settled.ActualAmount)
	var afterSettle UserSubscription
	require.NoError(t, DB.First(&afterSettle, sub.Id).Error)
	require.EqualValues(t, 13_000_000, afterSettle.AmountUsed)

	// 3) ClaimSubscriptionDailyRefresh still commits even when watermark SQL fails inside savepoint.
	refreshRes, err := ClaimSubscriptionDailyRefresh(user.Id, sub.Id)
	require.NoError(t, err)
	require.EqualValues(t, 13_000_000, refreshRes.GrantedQuota)
	var afterRefresh UserSubscription
	require.NoError(t, DB.First(&afterRefresh, sub.Id).Error)
	require.Zero(t, afterRefresh.AmountUsed)

	// 4) Debit & ClaimSubscriptionQuotaAlert still commit cleanly when watermark SQL fails inside savepoint.
	require.NoError(t, PostConsumeUserSubscriptionDelta(sub.Id, 14_000_000))
	var afterDebit UserSubscription
	require.NoError(t, DB.First(&afterDebit, sub.Id).Error)
	require.EqualValues(t, 14_000_000, afterDebit.AmountUsed)

	claimed, claimToken, _, verifiedRem, err := ClaimSubscriptionQuotaAlert(sub.Id, user.Id, false, 10_000_000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.Positive(t, claimToken)
	require.EqualValues(t, 6_000_000, verifiedRem)

	var latchedState UserSubscriptionAlertState
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&latchedState).Error)
	require.Equal(t, claimToken, latchedState.NotifiedAt)
	require.Zero(t, latchedState.PeakPoolSeq)
	require.Equal(t, "{}", latchedState.PeakCardsJSON)

	claimedDup, _, _, _, err := ClaimSubscriptionQuotaAlert(sub.Id, user.Id, false, 10_000_000)
	require.NoError(t, err)
	require.False(t, claimedDup)
}

func TestUpgradeAndAdminSubscriptionPathsLockUsersBeforeSubscriptions(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(
		t,
		&User{},
		&UserWallet{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&UserSubscriptionAlertState{},
		&SubscriptionOrder{},
		&Log{},
		&AffiliateAward{},
		&AffiliateOrderFreeze{},
	)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	user := &User{
		Username: "lock-order-" + common.GetUUID()[:8],
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:            "VIP Upgrade Plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      10_000_000,
		QuotaResetPeriod: SubscriptionResetNever,
		UpgradeGroup:     "vip",
	}
	require.NoError(t, db.Create(plan).Error)

	type sqlStep struct {
		op  string
		sql string
	}
	var recorded []sqlStep
	record := false
	addStep := func(op string) func(*gorm.DB) {
		return func(tx *gorm.DB) {
			if record {
				recorded = append(recorded, sqlStep{op: op, sql: tx.Statement.SQL.String()})
			}
		}
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("rec_q", addStep("query")))
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("rec_c", addStep("create")))
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("rec_u", addStep("update")))
	t.Cleanup(func() {
		_ = db.Callback().Query().Remove("rec_q")
		_ = db.Callback().Create().Remove("rec_c")
		_ = db.Callback().Update().Remove("rec_u")
	})

	// 1) CreateUserSubscriptionFromPlanWithDurationTx locks/updates users before creating user_subscriptions.
	require.NoError(t, db.Create(&SubscriptionOrder{
		UserId:  user.Id,
		PlanId:  plan.Id,
		TradeNo: "ORD-LOCK-1",
		Status:  common.TopUpStatusSuccess,
	}).Error)
	recorded = nil
	record = true
	var createdSub *UserSubscription
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var createErr error
		createdSub, createErr = CreateUserSubscriptionFromPlanWithDurationTx(tx, user.Id, plan, "order", 1, "ORD-LOCK-1")
		return createErr
	}))
	record = false
	firstUserIdx, firstSubWriteIdx := -1, -1
	for i, s := range recorded {
		if firstUserIdx == -1 && strings.Contains(s.sql, "`users`") {
			firstUserIdx = i
		}
		if firstSubWriteIdx == -1 && s.op != "query" && strings.Contains(s.sql, "`user_subscriptions`") {
			firstSubWriteIdx = i
		}
	}
	require.GreaterOrEqual(t, firstUserIdx, 0)
	require.Greater(t, firstSubWriteIdx, firstUserIdx)

	// 2) RenewUserSubscriptionFromOrderTx locks users before locking user_subscriptions.
	recorded = nil
	record = true
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, renewErr := RenewUserSubscriptionFromOrderTx(tx, &SubscriptionOrder{
			UserId:                user.Id,
			PlanId:                plan.Id,
			RenewalSubscriptionId: createdSub.Id,
		}, plan)
		return renewErr
	}))
	record = false
	renewUserLockIdx, renewSubLockIdx := -1, -1
	for i, s := range recorded {
		if renewUserLockIdx == -1 && s.op == "query" && strings.Contains(s.sql, "`users`") {
			renewUserLockIdx = i
		}
		if renewSubLockIdx == -1 && s.op == "query" && strings.Contains(s.sql, "`user_subscriptions`") && strings.Contains(s.sql, "id =") {
			renewSubLockIdx = i
		}
	}
	require.GreaterOrEqual(t, renewUserLockIdx, 0)
	require.Greater(t, renewSubLockIdx, renewUserLockIdx)

	// 3) Single-card debit locks only the target subscription row (not all user subscriptions).
	recorded = nil
	record = true
	require.NoError(t, PostConsumeUserSubscriptionDelta(createdSub.Id, 100_000))
	record = false
	for _, s := range recorded {
		if s.op == "query" && strings.Contains(s.sql, "`user_subscriptions`") {
			require.NotContains(t, s.sql, "OR user_id =")
		}
	}

	// 4) AdminInvalidateUserSubscription locks users before updating/locking subscription for downgrade.
	recorded = nil
	record = true
	_, invErr := AdminInvalidateUserSubscription(createdSub.Id)
	require.NoError(t, invErr)
	record = false
	adminUserIdx, adminSubUpdateIdx := -1, -1
	for i, s := range recorded {
		if adminUserIdx == -1 && strings.Contains(s.sql, "`users`") {
			adminUserIdx = i
		}
		if adminSubUpdateIdx == -1 && s.op == "update" && strings.Contains(s.sql, "`user_subscriptions`") {
			adminSubUpdateIdx = i
		}
	}
	require.GreaterOrEqual(t, adminUserIdx, 0)
	require.Greater(t, adminSubUpdateIdx, adminUserIdx)
}

func TestInterleavedCrossCardDebitDuringCreditWatermarkAndNonWALSQLite(t *testing.T) {
	modes := []struct {
		name      string
		dsnSuffix string
	}{
		{name: "wal", dsnSuffix: "?_busy_timeout=5000&_journal_mode=WAL"},
		{name: "non_wal", dsnSuffix: "?_busy_timeout=5000"},
	}

	retryBusy := func(op func() error) error {
		for attempt := 0; attempt < 20; attempt++ {
			opErr := op()
			if opErr == nil {
				return nil
			}
			msg := strings.ToLower(opErr.Error())
			if !strings.Contains(msg, "database is locked") && !strings.Contains(msg, "sqlite_busy") {
				return opErr
			}
			time.Sleep(5 * time.Millisecond)
		}
		return op()
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			dsn := "file:" + filepath.Join(t.TempDir(), mode.name+".db") + mode.dsnSuffix
			db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
			require.NoError(t, err)
			sqlDB, dbErr := db.DB()
			require.NoError(t, dbErr)
			sqlDB.SetMaxOpenConns(4)
			sqlDB.SetMaxIdleConns(4)

			prevDB, prevLogDB := DB, LOG_DB
			prevSQLite, prevMySQL, prevPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
			prevBeforeHook := testBeforeSubWatermarkReadHook
			DB, LOG_DB = db, db
			common.UsingSQLite = true
			common.UsingMySQL = false
			common.UsingPostgreSQL = false
			t.Cleanup(func() {
				testBeforeSubWatermarkReadHook = prevBeforeHook
				DB, LOG_DB = prevDB, prevLogDB
				common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = prevSQLite, prevMySQL, prevPostgres
				_ = sqlDB.Close()
			})

			require.NoError(t, db.AutoMigrate(
				&User{},
				&UserWallet{},
				&SubscriptionPlan{},
				&UserSubscription{},
				&UserSubscriptionAlertState{},
				&SubscriptionPreConsumeRecord{},
				&BillingReservation{},
				&BillingReservationAllocation{},
			))

			user := &User{
				Username: "interleave-" + mode.name + "-" + common.GetUUID()[:6],
				Password: "password",
				Status:   common.UserStatusEnabled,
				Quota:    20_000_000,
			}
			require.NoError(t, DB.Create(user).Error)

			plan := &SubscriptionPlan{
				Title:            "Interleave Plan",
				DurationUnit:     SubscriptionDurationMonth,
				DurationValue:    1,
				TotalAmount:      15_000_000,
				QuotaResetPeriod: SubscriptionResetNever,
			}
			require.NoError(t, DB.Create(plan).Error)

			now := common.GetTimestamp()
			subA := &UserSubscription{
				UserId:      user.Id,
				PlanId:      plan.Id,
				AmountTotal: 15_000_000,
				AmountUsed:  11_000_000, // 4M left
				ResetEpoch:  1,
				Status:      "active",
				StartTime:   now - 60,
				EndTime:     now + 3600,
			}
			require.NoError(t, DB.Create(subA).Error)
			subB := &UserSubscription{
				UserId:      user.Id,
				PlanId:      plan.Id,
				AmountTotal: 15_000_000,
				AmountUsed:  11_000_000, // 4M left (pool = 8M < 10M)
				ResetEpoch:  1,
				Status:      "active",
				StartTime:   now - 60,
				EndTime:     now + 3600,
			}
			require.NoError(t, DB.Create(subB).Error)

			// 1) Claim initial pooled alert latch.
			claimed1, token1, _, rem1, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
			require.NoError(t, err)
			require.True(t, claimed1)
			require.EqualValues(t, 8_000_000, rem1)

			// 2) Interleave a concurrent cross-card debit on subB WHILE RefundSubscriptionPreConsumeWithDBResult
			// holds subA's credit open right before recordSubscriptionCreditWatermarkForSubsBestEffortWithDB
			// reads the active pool. Canonical pool locking keeps subB at 4M until subA's pool snapshot commits.
			reqID := "interleave-ref-" + common.GetUUID()[:8]
			require.NoError(t, DB.Create(&SubscriptionPreConsumeRecord{
				RequestId:          reqID,
				UserId:             user.Id,
				UserSubscriptionId: subA.Id,
				PeriodEpoch:        1,
				PreConsumed:        2_000_000,
				Status:             "consumed",
			}).Error)

			var debitWg sync.WaitGroup
			debitErrCh := make(chan error, 1)
			var hookOnce sync.Once
			testBeforeSubWatermarkReadHook = func() {
				hookOnce.Do(func() {
					debitStarted := make(chan struct{})
					debitWg.Add(1)
					go func() {
						defer debitWg.Done()
						close(debitStarted)
						debitErrCh <- retryBusy(func() error {
							return PostConsumeUserSubscriptionDelta(subB.Id, 3_000_000) // 4M -> 1M left
						})
					}()
					<-debitStarted
					time.Sleep(25 * time.Millisecond)
				})
			}

			require.NoError(t, retryBusy(func() error {
				return DB.Transaction(func(tx *gorm.DB) error {
					applied, refErr := RefundSubscriptionPreConsumeWithDBResult(tx, reqID)
					if refErr != nil {
						return refErr
					}
					require.EqualValues(t, -2_000_000, applied)
					return nil
				})
			}))
			testBeforeSubWatermarkReadHook = nil
			debitWg.Wait()
			require.NoError(t, <-debitErrCh)

			var peakState UserSubscriptionAlertState
			require.NoError(t, DB.Where("user_id = ?", user.Id).First(&peakState).Error)
			require.EqualValues(t, 10_000_000, peakState.PeakPool)
			require.Greater(t, peakState.PeakPoolSeq, token1)

			// Pool is now subA(6M) + subB(1M) = 7M < 10M. Claim before delayed Reset succeeds via PeakPool!
			claimed2, token2, _, rem2, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
			require.NoError(t, err)
			require.True(t, claimed2)
			require.Greater(t, token2, token1)
			require.EqualValues(t, 7_000_000, rem2)

			// Delayed Reset preserves token2, and follow-up Claim deduplicates.
			ResetUserSubscriptionQuotaAlertsIfRecovered(user.Id)
			var afterDelayedReset UserSubscriptionAlertState
			require.NoError(t, DB.Where("user_id = ?", user.Id).First(&afterDelayedReset).Error)
			require.Equal(t, token2, afterDelayedReset.NotifiedAt)

			claimedDup, _, _, _, err := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
			require.NoError(t, err)
			require.False(t, claimedDup)

			// 3) Concurrent Reserve/Refund, Debit, Upgrade Create, Claim, and Reset exercise under the mode's journal.
			require.NoError(t, ResetAllWalletQuotaAlertsForUser(user.Id))
			require.NoError(t, DB.Model(&UserSubscription{}).Where("id IN ?", []int{subA.Id, subB.Id}).Update("amount_used", int64(5_000_000)).Error)
			upgradePlan := &SubscriptionPlan{
				Title:            "Concurrent Upgrade",
				DurationUnit:     SubscriptionDurationMonth,
				DurationValue:    1,
				TotalAmount:      5_000_000,
				QuotaResetPeriod: SubscriptionResetNever,
				UpgradeGroup:     "vip",
			}
			require.NoError(t, DB.Create(upgradePlan).Error)
			var concWg sync.WaitGroup
			concErrs := make(chan error, 20)
			for i := 0; i < 4; i++ {
				concResID := fmt.Sprintf("mode-%s-res-%d-%s", mode.name, i, common.GetUUID()[:6])
				ordTradeNo := fmt.Sprintf("mode-%s-ord-%d-%s", mode.name, i, common.GetUUID()[:6])
				concWg.Add(5)
				go func(id string) {
					defer concWg.Done()
					if e := retryBusy(func() error {
						_, resErr := ReserveBillingReservation(BillingReservationRequest{
							RequestId:    id,
							UserId:       user.Id,
							ModelName:    "test-model",
							Preference:   "subscription_first",
							ConsumeOrder: "expires_first",
							Amount:       250_000,
						})
						return resErr
					}); e != nil {
						concErrs <- e
						return
					}
					if e := retryBusy(func() error {
						_, refErr := RefundBillingReservation(id)
						return refErr
					}); e != nil {
						concErrs <- e
					}
				}(concResID)
				go func() {
					defer concWg.Done()
					if e := retryBusy(func() error {
						return PostConsumeUserSubscriptionDelta(subB.Id, 100_000)
					}); e != nil {
						concErrs <- e
					}
				}()
				go func() {
					defer concWg.Done()
					if e := retryBusy(func() error {
						_, _, _, _, cErr := ClaimSubscriptionQuotaAlert(0, user.Id, true, 10_000_000)
						return cErr
					}); e != nil {
						concErrs <- e
					}
				}()
				go func() {
					defer concWg.Done()
					ResetUserSubscriptionQuotaAlertsIfRecovered(user.Id)
				}()
				go func(trade string) {
					defer concWg.Done()
					if e := retryBusy(func() error {
						return DB.Transaction(func(tx *gorm.DB) error {
							_, createErr := CreateUserSubscriptionFromPlanWithDurationTx(tx, user.Id, upgradePlan, "order", 1, trade)
							return createErr
						})
					}); e != nil {
						concErrs <- e
					}
				}(ordTradeNo)
			}
			concWg.Wait()
			close(concErrs)
			for opErr := range concErrs {
				require.NoError(t, opErr)
			}
		})
	}
}
