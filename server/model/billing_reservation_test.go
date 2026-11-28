package model

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

type billingPoolScenario struct {
	Name            string                          `json:"name"`
	Preference      string                          `json:"preference"`
	ConsumeOrder    string                          `json:"consume_order"`
	Amount          int64                           `json:"amount"`
	WalletAvailable int64                           `json:"wallet_available"`
	Candidates      []BillingSubscriptionCandidate  `json:"candidates"`
	WantAllocations []BillingSubscriptionAllocation `json:"want_allocations"`
	WantWallet      int64                           `json:"want_wallet"`
	WantShortfall   int64                           `json:"want_shortfall"`
}

func TestPlanBillingAllocationSpansActiveSubscriptions(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "billing_pool_scenarios.json"))
	require.NoError(t, err)

	var scenarios []billingPoolScenario
	require.NoError(t, common.Unmarshal(data, &scenarios))
	require.NotEmpty(t, scenarios)

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			plan := PlanBillingAllocation(
				scenario.Amount,
				scenario.WalletAvailable,
				scenario.Preference,
				scenario.ConsumeOrder,
				scenario.Candidates,
			)

			require.Equal(t, scenario.WantAllocations, plan.SubscriptionAllocations)
			require.Equal(t, scenario.WantWallet, plan.WalletAmount)
			require.Equal(t, scenario.WantShortfall, plan.Shortfall)
		})
	}
}

func TestReserveBillingReservationPersistsOneRequestAcrossSubscriptions(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)

	user := &User{Username: "billing-pool-user", AffCode: "bp01", Quota: 0, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-pool-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      15000,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)

	now := time.Now().Unix()
	first := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 860,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600, ResetEpoch: 3,
	}
	second := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 15000, AmountUsed: 0,
		StartTime: now - 3600, EndTime: now + 172800, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600, ResetEpoch: 1,
	}
	require.NoError(t, db.Create(first).Error)
	require.NoError(t, db.Create(second).Error)

	reservation, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-reserve-two-subscriptions",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_first",
		ConsumeOrder: "low_first",
		Amount:       158,
	})
	require.NoError(t, err)
	require.EqualValues(t, 158, reservation.SubscriptionReserved)
	require.EqualValues(t, 0, reservation.WalletReserved)
	require.Len(t, reservation.Allocations, 2)
	require.EqualValues(t, 140, reservation.Allocations[0].ReservedAmount)
	require.EqualValues(t, 18, reservation.Allocations[1].ReservedAmount)

	stored, err := GetBillingReservation("pool-reserve-two-subscriptions")
	require.NoError(t, err)
	require.Equal(t, BillingReservationStateReserved, stored.State)
	require.Equal(t, reservation.Allocations, stored.Allocations)

	summaries, err := GetAllActiveUserSubscriptions(user.Id)
	require.NoError(t, err)
	usedByID := make(map[int]int64, len(summaries))
	for _, summary := range summaries {
		usedByID[summary.Subscription.Id] = summary.Subscription.AmountUsed
	}
	require.EqualValues(t, 1000, usedByID[first.Id])
	require.EqualValues(t, 18, usedByID[second.Id])

	replayed, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-reserve-two-subscriptions",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_first",
		ConsumeOrder: "low_first",
		Amount:       158,
	})
	require.NoError(t, err)
	require.Equal(t, reservation.Id, replayed.Id)
	summaries, err = GetAllActiveUserSubscriptions(user.Id)
	require.NoError(t, err)
	usedByID = make(map[int]int64, len(summaries))
	for _, summary := range summaries {
		usedByID[summary.Subscription.Id] = summary.Subscription.AmountUsed
	}
	require.EqualValues(t, 1000, usedByID[first.Id])
	require.EqualValues(t, 18, usedByID[second.Id])
}

func TestSettleBillingReservationRefundsWalletThenSubscriptionsInReverse(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)

	user := &User{Username: "billing-settle-user", AffCode: "bp02", Quota: 10, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-settle-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)

	now := time.Now().Unix()
	first := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 97,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	second := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 96,
		StartTime: now - 3600, EndTime: now + 172800, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(first).Error)
	require.NoError(t, db.Create(second).Error)

	_, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-settle-reverse",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_first",
		ConsumeOrder: "expires_first",
		Amount:       10,
	})
	require.NoError(t, err)

	settled, err := SettleBillingReservation("pool-settle-reverse", 4)
	require.NoError(t, err)
	require.Equal(t, BillingReservationStateSettled, settled.State)
	require.EqualValues(t, 4, settled.SubscriptionSettled)
	require.EqualValues(t, 0, settled.WalletSettled)
	require.EqualValues(t, 0, settled.ShortfallAmount)
	require.Len(t, settled.Allocations, 2)
	require.EqualValues(t, 3, settled.Allocations[0].SettledAmount)
	require.EqualValues(t, 1, settled.Allocations[1].SettledAmount)
	require.EqualValues(t, -3, settled.Allocations[1].AppliedDelta)

	userQuota, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	require.Equal(t, 10, userQuota)
	summaries, err := GetAllActiveUserSubscriptions(user.Id)
	require.NoError(t, err)
	usedByID := make(map[int]int64, len(summaries))
	for _, summary := range summaries {
		usedByID[summary.Subscription.Id] = summary.Subscription.AmountUsed
	}
	require.EqualValues(t, 100, usedByID[first.Id])
	require.EqualValues(t, 97, usedByID[second.Id])

	settledAgain, err := SettleBillingReservation("pool-settle-reverse", 4)
	require.NoError(t, err)
	require.Equal(t, settled.Version, settledAgain.Version)
	_, err = SettleBillingReservation("pool-settle-reverse", 5)
	require.ErrorIs(t, err, ErrBillingReservationConflict)
	_, err = RefundBillingReservation("pool-settle-reverse")
	require.ErrorIs(t, err, ErrBillingReservationConflict)
}

func TestRefundBillingReservationIsPersistentAndIdempotent(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)

	user := &User{Username: "billing-refund-user", AffCode: "bp03", Quota: 10, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-refund-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)

	now := time.Now().Unix()
	first := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 97,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	second := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 96,
		StartTime: now - 3600, EndTime: now + 172800, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(first).Error)
	require.NoError(t, db.Create(second).Error)

	_, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-refund-idempotent",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_first",
		ConsumeOrder: "expires_first",
		Amount:       10,
	})
	require.NoError(t, err)

	refunded, err := RefundBillingReservation("pool-refund-idempotent")
	require.NoError(t, err)
	require.Equal(t, BillingReservationStateRefunded, refunded.State)
	require.EqualValues(t, 0, refunded.SubscriptionSettled)
	require.EqualValues(t, 0, refunded.WalletSettled)

	refundedAgain, err := RefundBillingReservation("pool-refund-idempotent")
	require.NoError(t, err)
	require.Equal(t, BillingReservationStateRefunded, refundedAgain.State)

	userQuota, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	require.Equal(t, 10, userQuota)
	summaries, err := GetAllActiveUserSubscriptions(user.Id)
	require.NoError(t, err)
	usedByID := make(map[int]int64, len(summaries))
	for _, summary := range summaries {
		usedByID[summary.Subscription.Id] = summary.Subscription.AmountUsed
	}
	require.EqualValues(t, 97, usedByID[first.Id])
	require.EqualValues(t, 96, usedByID[second.Id])
}

func TestSettleBillingReservationUsesSnapshotSubscriptionsThenWalletForOverage(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)

	user := &User{Username: "billing-overage-user", AffCode: "bp04", Quota: 0, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-overage-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)

	now := time.Now().Unix()
	first := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 97,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	second := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 90,
		StartTime: now - 3600, EndTime: now + 172800, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(first).Error)
	require.NoError(t, db.Create(second).Error)

	_, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-settle-overage",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_first",
		ConsumeOrder: "expires_first",
		Amount:       4,
	})
	require.NoError(t, err)

	settled, err := SettleBillingReservation("pool-settle-overage", 15)
	require.NoError(t, err)
	require.Equal(t, "composite", settled.FundingSource)
	require.EqualValues(t, 13, settled.SubscriptionSettled)
	require.EqualValues(t, 2, settled.WalletSettled)
	require.EqualValues(t, 0, settled.ShortfallAmount)
	require.Len(t, settled.Allocations, 2)
	require.EqualValues(t, 3, settled.Allocations[0].SettledAmount)
	require.EqualValues(t, 10, settled.Allocations[1].SettledAmount)
	require.EqualValues(t, 9, settled.Allocations[1].AppliedDelta)

	userQuota, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	require.Equal(t, -2, userQuota)
}

func TestSettleBillingReservationWalletPreferencesDoNotChargeSubscriptionsFirst(t *testing.T) {
	for _, preference := range []string{"wallet_only", "wallet_first"} {
		t.Run(preference, func(t *testing.T) {
			db := setupOnlineExperienceModelTestDB(t,
				&User{},
				&SubscriptionPlan{},
				&UserSubscription{},
				&BillingReservation{},
				&BillingReservationAllocation{},
			)

			user := &User{
				Username: "billing-wallet-overage-" + preference,
				AffCode:  "bp-wallet-" + preference,
				Quota:    20,
				Status:   1,
			}
			require.NoError(t, db.Create(user).Error)
			plan := &SubscriptionPlan{
				Title:            "billing-wallet-overage-plan",
				DurationUnit:     SubscriptionDurationMonth,
				DurationValue:    1,
				Enabled:          true,
				TotalAmount:      100,
				QuotaResetPeriod: SubscriptionResetDaily,
			}
			require.NoError(t, db.Create(plan).Error)
			now := time.Now().Unix()
			subscription := &UserSubscription{
				UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 0,
				StartTime: now - 3600, EndTime: now + 86400, Status: "active",
				LastResetTime: now - 3600, NextResetTime: now + 3600,
			}
			require.NoError(t, db.Create(subscription).Error)

			requestID := "pool-wallet-overage-" + preference
			reserved, err := ReserveBillingReservation(BillingReservationRequest{
				RequestId:    requestID,
				UserId:       user.Id,
				ModelName:    "test-model",
				Preference:   preference,
				ConsumeOrder: "expires_first",
				Amount:       4,
			})
			require.NoError(t, err)
			require.EqualValues(t, 4, reserved.WalletReserved)
			require.EqualValues(t, 0, reserved.SubscriptionReserved)

			settled, err := SettleBillingReservation(requestID, 8)
			require.NoError(t, err)
			require.Equal(t, "wallet", settled.FundingSource)
			require.EqualValues(t, 8, settled.WalletSettled)
			require.EqualValues(t, 0, settled.SubscriptionSettled)
			require.EqualValues(t, 0, settled.ShortfallAmount)

			var reloaded UserSubscription
			require.NoError(t, db.First(&reloaded, subscription.Id).Error)
			require.EqualValues(t, 0, reloaded.AmountUsed)
			walletQuota, err := GetUserQuota(user.Id, false)
			require.NoError(t, err)
			require.Equal(t, 12, walletQuota)
		})
	}
}

func TestSettleBillingReservationZeroActualPreservesOriginalFundingSource(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)
	user := &User{Username: "billing-zero-actual", AffCode: "bp-zero", Quota: 0, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-zero-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)
	now := time.Now().Unix()
	subscription := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 90,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(subscription).Error)

	_, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-zero-actual",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_only",
		ConsumeOrder: "expires_first",
		Amount:       5,
	})
	require.NoError(t, err)
	settled, err := SettleBillingReservation("pool-zero-actual", 0)
	require.NoError(t, err)
	require.Equal(t, "subscription", settled.FundingSource)
	require.EqualValues(t, 0, settled.SubscriptionSettled)
	require.Len(t, settled.Allocations, 1)
	require.EqualValues(t, 0, settled.Allocations[0].SettledAmount)
}

func TestBillingReservationMigrationIsAdditiveAndIndexed(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t)
	models := []any{
		&BillingReservation{},
		&BillingReservationAllocation{},
	}
	require.NoError(t, db.AutoMigrate(models...))
	require.NoError(t, db.AutoMigrate(models...), "repeated additive migration must be safe")

	for _, table := range []string{
		"billing_reservations",
		"billing_reservation_allocations",
	} {
		require.Truef(t, db.Migrator().HasTable(table), "missing migrated table %s", table)
	}
	for modelValue, indexes := range map[any][]string{
		&BillingReservation{}: {
			"ux_bill_res_request",
			"idx_bill_res_user_state",
			"idx_bill_res_state_updated",
		},
		&BillingReservationAllocation{}: {
			"ux_bill_alloc_res_sub",
			"idx_bill_alloc_res_seq",
		},
	} {
		for _, index := range indexes {
			require.Truef(t, db.Migrator().HasIndex(modelValue, index), "missing index %s", index)
			require.Less(t, len(index), 64, "index names must remain MySQL 5.7 compatible")
		}
	}

	positions := map[string]int{}
	for position, migration := range primaryMigrationModels() {
		positions[migration.Name] = position
	}
	require.Greater(t, positions["BillingReservation"], positions["SubscriptionPreConsumeRecord"])
	require.Greater(t, positions["BillingReservationAllocation"], positions["BillingReservation"])
}

func TestReserveBillingReservationInsufficientAggregateLeavesNoPartialMutation(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)

	user := &User{Username: "billing-insufficient-user", AffCode: "bp05", Quota: 20, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-insufficient-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)

	now := time.Now().Unix()
	first := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 20,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	second := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 50,
		StartTime: now - 3600, EndTime: now + 172800, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(first).Error)
	require.NoError(t, db.Create(second).Error)

	_, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-insufficient-no-partial",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_first",
		ConsumeOrder: "expires_first",
		Amount:       160,
	})
	require.ErrorIs(t, err, ErrSubscriptionQuotaInsufficient)

	userQuota, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	require.Equal(t, 20, userQuota)
	summaries, err := GetAllActiveUserSubscriptions(user.Id)
	require.NoError(t, err)
	usedByID := make(map[int]int64, len(summaries))
	for _, summary := range summaries {
		usedByID[summary.Subscription.Id] = summary.Subscription.AmountUsed
	}
	require.EqualValues(t, 20, usedByID[first.Id])
	require.EqualValues(t, 50, usedByID[second.Id])
	_, err = GetBillingReservation("pool-insufficient-no-partial")
	require.Error(t, err)
}

func TestSettleBillingReservationSubscriptionOnlyRecordsShortfallWithoutWallet(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)

	user := &User{Username: "billing-sub-only-user", AffCode: "bp06", Quota: 100, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-sub-only-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)

	now := time.Now().Unix()
	first := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 97,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	second := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 90,
		StartTime: now - 3600, EndTime: now + 172800, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(first).Error)
	require.NoError(t, db.Create(second).Error)

	_, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-sub-only-shortfall",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_only",
		ConsumeOrder: "expires_first",
		Amount:       4,
	})
	require.NoError(t, err)

	settled, err := SettleBillingReservation("pool-sub-only-shortfall", 15)
	require.NoError(t, err)
	require.EqualValues(t, 13, settled.SubscriptionSettled)
	require.EqualValues(t, 0, settled.WalletSettled)
	require.EqualValues(t, 2, settled.ShortfallAmount)
	userQuota, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	require.Equal(t, 100, userQuota)
}

func TestSettleBillingReservationCrossPeriodDoesNotMutateNewCycle(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)

	user := &User{Username: "billing-cross-period-user", AffCode: "bp07", Quota: 0, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-cross-period-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)

	now := time.Now().Unix()
	subscription := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 90,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(subscription).Error)

	_, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-cross-period-settle",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_only",
		ConsumeOrder: "expires_first",
		Amount:       8,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&UserSubscription{}).
		Where("id = ?", subscription.Id).
		Updates(map[string]interface{}{"reset_epoch": 1, "amount_used": 5}).Error)

	settled, err := SettleBillingReservation("pool-cross-period-settle", 3)
	require.NoError(t, err)
	require.EqualValues(t, 3, settled.SubscriptionSettled)
	require.Len(t, settled.Allocations, 1)
	require.EqualValues(t, 3, settled.Allocations[0].SettledAmount)
	require.EqualValues(t, 0, settled.Allocations[0].AppliedDelta)
	require.EqualValues(t, 5, settled.Allocations[0].AbsorbedAmount)
	require.Equal(t, "period_reset", settled.Allocations[0].AbsorbedReason)

	summaries, err := GetAllActiveUserSubscriptions(user.Id)
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.EqualValues(t, 5, summaries[0].Subscription.AmountUsed)
}

func TestSettleBillingReservationDoesNotUseMembershipPurchasedAfterRequest(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)

	user := &User{Username: "billing-snapshot-user", AffCode: "bp08", Quota: 0, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-snapshot-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)

	now := time.Now().Unix()
	original := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 97,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(original).Error)
	_, err := ReserveBillingReservation(BillingReservationRequest{
		RequestId:    "pool-candidate-snapshot",
		UserId:       user.Id,
		ModelName:    "test-model",
		Preference:   "subscription_only",
		ConsumeOrder: "expires_first",
		Amount:       3,
	})
	require.NoError(t, err)

	purchasedLater := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 0,
		StartTime: now, EndTime: now + 172800, Status: "active",
		LastResetTime: now, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(purchasedLater).Error)

	settled, err := SettleBillingReservation("pool-candidate-snapshot", 8)
	require.NoError(t, err)
	require.EqualValues(t, 3, settled.SubscriptionSettled)
	require.EqualValues(t, 5, settled.ShortfallAmount)

	var later UserSubscription
	require.NoError(t, db.Where("id = ?", purchasedLater.Id).First(&later).Error)
	require.EqualValues(t, 0, later.AmountUsed)
}

func TestReserveBillingReservationSerializedSQLiteRequestsDoNotOverrunPool(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&BillingReservation{},
		&BillingReservationAllocation{},
	)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	// SQLite has database-level write locking and returns SQLITE_BUSY instead
	// of exercising row-level FOR UPDATE behavior. Keep this portable logical
	// invariant test serialized; the external MySQL/PostgreSQL dialect test
	// below runs the same allocator with five real connections.
	sqlDB.SetMaxOpenConns(1)

	user := &User{Username: "billing-concurrent-user", AffCode: "bp09", Quota: 10, Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "billing-concurrent-plan",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	require.NoError(t, db.Create(plan).Error)
	now := time.Now().Unix()
	first := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 97,
		StartTime: now - 3600, EndTime: now + 86400, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	second := &UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 98,
		StartTime: now - 3600, EndTime: now + 172800, Status: "active",
		LastResetTime: now - 3600, NextResetTime: now + 3600,
	}
	require.NoError(t, db.Create(first).Error)
	require.NoError(t, db.Create(second).Error)

	var waitGroup sync.WaitGroup
	waitGroup.Add(2)
	errorsByRequest := make([]error, 2)
	for index := 0; index < 2; index++ {
		go func(requestIndex int) {
			defer waitGroup.Done()
			_, errorsByRequest[requestIndex] = ReserveBillingReservation(BillingReservationRequest{
				RequestId:    fmt.Sprintf("pool-concurrent-%d", requestIndex),
				UserId:       user.Id,
				ModelName:    "test-model",
				Preference:   "subscription_first",
				ConsumeOrder: "expires_first",
				Amount:       4,
			})
		}(index)
	}
	waitGroup.Wait()
	require.NoError(t, errorsByRequest[0])
	require.NoError(t, errorsByRequest[1])

	var reloadedFirst UserSubscription
	require.NoError(t, db.First(&reloadedFirst, first.Id).Error)
	require.EqualValues(t, 100, reloadedFirst.AmountUsed)
	var reloadedSecond UserSubscription
	require.NoError(t, db.First(&reloadedSecond, second.Id).Error)
	require.EqualValues(t, 100, reloadedSecond.AmountUsed)
	userQuota, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	require.Equal(t, 7, userQuota)
}

func TestCleanupBillingReservationsKeepsOpenRequests(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&BillingReservation{},
		&BillingReservationAllocation{},
	)
	oldTimestamp := common.GetTimestamp() - 3600
	settled := &BillingReservation{
		RequestId:             "cleanup-settled",
		UserId:                1,
		State:                 BillingReservationStateSettled,
		FundingSource:         "subscription",
		BillingPreference:     "subscription_first",
		SubscriptionOrder:     "expires_first",
		CandidateSnapshotJSON: "[]",
		UpdatedAt:             oldTimestamp,
	}
	open := &BillingReservation{
		RequestId:             "cleanup-open",
		UserId:                1,
		State:                 BillingReservationStateReserved,
		FundingSource:         "subscription",
		BillingPreference:     "subscription_first",
		SubscriptionOrder:     "expires_first",
		CandidateSnapshotJSON: "[]",
		UpdatedAt:             oldTimestamp,
	}
	require.NoError(t, db.Create(settled).Error)
	require.NoError(t, db.Create(open).Error)
	require.NoError(t, db.Model(&BillingReservation{}).
		Where("id IN ?", []int64{settled.Id, open.Id}).
		Update("updated_at", oldTimestamp).Error)
	require.NoError(t, db.Create(&BillingReservationAllocation{
		ReservationId:  settled.Id,
		Sequence:       1,
		SubscriptionId: 101,
		ReservedAmount: 1,
		SettledAmount:  1,
	}).Error)

	deleted, err := CleanupBillingReservations(60)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	openCount, err := CountOpenBillingReservations()
	require.NoError(t, err)
	require.EqualValues(t, 1, openCount)
	_, err = GetBillingReservation("cleanup-open")
	require.NoError(t, err)
	_, err = GetBillingReservation("cleanup-settled")
	require.Error(t, err)
	var allocationCount int64
	require.NoError(t, db.Model(&BillingReservationAllocation{}).
		Where("reservation_id = ?", settled.Id).
		Count(&allocationCount).Error)
	require.EqualValues(t, 0, allocationCount)
}

func TestCleanupBillingReservationsKeepsOnlineUsageLogEvidenceUntilEmitted(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&BillingReservation{},
		&BillingReservationAllocation{},
		&OnlineTaskBillingLedger{},
	)
	oldTimestamp := common.GetTimestamp() - 3600
	reservation := &BillingReservation{
		RequestId:             "cleanup-online-log-pending",
		UserId:                1,
		State:                 BillingReservationStateSettled,
		FundingSource:         "subscription",
		BillingPreference:     "subscription_first",
		SubscriptionOrder:     "expires_first",
		CandidateSnapshotJSON: "[]",
		UpdatedAt:             oldTimestamp,
	}
	require.NoError(t, db.Create(reservation).Error)
	require.NoError(t, db.Model(&BillingReservation{}).
		Where("id = ?", reservation.Id).
		Update("updated_at", oldTimestamp).Error)
	ledger := &OnlineTaskBillingLedger{
		TaskID:                      "cleanup-online-log-pending",
		UserId:                      1,
		State:                       OnlineTaskBillingStateSettled,
		FundingSource:               OnlineTaskFundingSourceSubscription,
		BillingPreference:           "subscription_first",
		BillingReservationRequestId: reservation.RequestId,
		PricingSnapshotJSON:         "{}",
		UsageLogState:               OnlineTaskUsageLogStatePending,
	}
	require.NoError(t, db.Create(ledger).Error)

	deleted, err := CleanupBillingReservations(60)
	require.NoError(t, err)
	require.EqualValues(t, 0, deleted)
	_, err = GetBillingReservation(reservation.RequestId)
	require.NoError(t, err)

	require.NoError(t, db.Model(&OnlineTaskBillingLedger{}).
		Where("id = ?", ledger.ID).
		Update("usage_log_state", OnlineTaskUsageLogStateEmitted).Error)
	deleted, err = CleanupBillingReservations(60)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	_, err = GetBillingReservation(reservation.RequestId)
	require.Error(t, err)
}
