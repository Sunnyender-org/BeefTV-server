package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOnlineExperienceTaskCanonicalDigestIsSemanticAndPromptOpaque(t *testing.T) {
	groupWithSpace := " member "
	emptySize := " "
	requestA := dto.OnlineExperienceTaskSubmitRequest{
		Operation: " GENERATE ",
		Model:     " gpt-image-2 ",
		Group:     &groupWithSpace,
		Prompt:    "draw PRIVATE_PROMPT_SENTINEL",
		Size:      &emptySize,
	}
	n := uint(1)
	group := "member"
	requestB := dto.OnlineExperienceTaskSubmitRequest{
		Operation: "generate",
		Model:     "gpt-image-2",
		Group:     &group,
		Prompt:    "draw PRIVATE_PROMPT_SENTINEL",
		N:         &n,
	}

	normalizedA, err := normalizeOnlineExperienceTaskRequest(requestA)
	require.NoError(t, err)
	normalizedB, err := normalizeOnlineExperienceTaskRequest(requestB)
	require.NoError(t, err)

	key := "client-operation-0001"
	keyHashA, requestHashA, payloadA, err := onlineExperienceTaskDigests(key, normalizedA)
	require.NoError(t, err)
	keyHashB, requestHashB, payloadB, err := onlineExperienceTaskDigests(key, normalizedB)
	require.NoError(t, err)
	require.Equal(t, keyHashA, keyHashB)
	require.Equal(t, requestHashA, requestHashB)
	require.JSONEq(t, string(payloadA), string(payloadB))
	require.NotContains(t, keyHashA, key)
	require.NotContains(t, requestHashA, "PRIVATE_PROMPT_SENTINEL")
	require.Len(t, keyHashA, 64)
	require.Len(t, requestHashA, 64)

	normalizedB.Prompt = "a different prompt"
	_, changedHash, _, err := onlineExperienceTaskDigests(key, normalizedB)
	require.NoError(t, err)
	require.NotEqual(t, requestHashA, changedHash)
	// The private payload is intentionally the sole durable prompt surface.
	require.True(t, strings.Contains(string(payloadA), "PRIVATE_PROMPT_SENTINEL"))
}

func TestOnlineExperienceTaskIdempotencyKeyValidation(t *testing.T) {
	request := dto.OnlineExperienceTaskSubmitRequest{
		Operation: "generate",
		Model:     "gpt-image-2",
		Prompt:    "draw a test image",
	}
	normalized, err := normalizeOnlineExperienceTaskRequest(request)
	require.NoError(t, err)

	for _, key := range []string{
		"short",
		" leading-space-key-0001",
		"trailing-space-key-0001 ",
		"control-key-0001\n",
		strings.Repeat("x", 129),
	} {
		_, _, _, err := onlineExperienceTaskDigests(key, normalized)
		require.Error(t, err, key)
	}

	_, _, _, err = onlineExperienceTaskDigests("valid-key-0000001", normalized)
	require.NoError(t, err)
}

func TestOnlineExperienceTaskSingleArtifactRejectsMultipleImages(t *testing.T) {
	n := uint(2)
	_, err := normalizeOnlineExperienceTaskRequest(dto.OnlineExperienceTaskSubmitRequest{
		Operation: "generate",
		Model:     "gpt-image-2",
		Prompt:    "one durable task has one fixed artifact",
		N:         &n,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "n must be 1")
}

func TestOnlineExperienceTaskFundingPreferencesPreserveAsyncSemantics(t *testing.T) {
	tests := []struct {
		name             string
		preference       string
		walletQuota      int
		subscriptionCap  int64
		estimatedQuota   int
		freeModel        bool
		wantSource       string
		wantReserved     int64
		wantWalletQuota  int
		wantSubscription int64
	}{
		{name: "wallet only", preference: "wallet_only", walletQuota: 1_000, estimatedQuota: 100, wantSource: model.OnlineTaskFundingSourceWallet, wantReserved: 100, wantWalletQuota: 900},
		{name: "subscription only zero estimate still reserves one", preference: "subscription_only", walletQuota: 1_000, subscriptionCap: 1_000, estimatedQuota: 0, wantSource: model.OnlineTaskFundingSourceSubscription, wantReserved: 1, wantWalletQuota: 1_000, wantSubscription: 1},
		{name: "wallet first uses wallet when sufficient", preference: "wallet_first", walletQuota: 1_000, subscriptionCap: 1_000, estimatedQuota: 100, wantSource: model.OnlineTaskFundingSourceWallet, wantReserved: 100, wantWalletQuota: 900},
		{name: "wallet first falls back only after insufficient wallet", preference: "wallet_first", walletQuota: 50, subscriptionCap: 1_000, estimatedQuota: 100, wantSource: model.OnlineTaskFundingSourceSubscription, wantReserved: 100, wantWalletQuota: 50, wantSubscription: 100},
		{name: "subscription first uses full subscription", preference: "subscription_first", walletQuota: 1_000, subscriptionCap: 1_000, estimatedQuota: 100, wantSource: model.OnlineTaskFundingSourceSubscription, wantReserved: 100, wantWalletQuota: 1_000, wantSubscription: 100},
		{name: "subscription first falls back when subscription insufficient", preference: "subscription_first", walletQuota: 1_000, subscriptionCap: 50, estimatedQuota: 100, wantSource: model.OnlineTaskFundingSourceWallet, wantReserved: 100, wantWalletQuota: 900},
		{name: "subscription first falls back when absent", preference: "subscription_first", walletQuota: 1_000, estimatedQuota: 100, wantSource: model.OnlineTaskFundingSourceWallet, wantReserved: 100, wantWalletQuota: 900},
		{name: "free model bypasses all funding", preference: "wallet_only", walletQuota: 0, estimatedQuota: 100, freeModel: true, wantSource: model.OnlineTaskFundingSourceFree, wantWalletQuota: 0},
		{name: "nonfree wallet zero estimate preserves wallet source", preference: "wallet_only", walletQuota: 1_000, estimatedQuota: 0, wantSource: model.OnlineTaskFundingSourceWallet, wantWalletQuota: 1_000},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db, user, subscription := setupOnlineExperienceFundingDB(t, test.preference, test.walletQuota, test.subscriptionCap)
			var reservation onlineExperienceFundingReservation
			err := db.Transaction(func(tx *gorm.DB) error {
				var reserveErr error
				reservation, reserveErr = reserveOnlineExperienceTaskFundingTx(
					tx,
					user,
					"task_funding_"+strings.ReplaceAll(test.name, " ", "_"),
					"gpt-image-2",
					test.estimatedQuota,
					test.freeModel,
					model.WalletMarketDomestic,
				)
				return reserveErr
			})
			require.NoError(t, err)
			require.Equal(t, test.wantSource, reservation.Source)
			require.Equal(t, test.wantReserved, reservation.ReservedQuota)

			var reloadedUser model.User
			require.NoError(t, db.Select("id", "quota").First(&reloadedUser, user.Id).Error)
			require.Equal(t, test.wantWalletQuota, reloadedUser.Quota)
			if subscription != nil {
				var reloadedSubscription model.UserSubscription
				require.NoError(t, db.First(&reloadedSubscription, subscription.Id).Error)
				require.Equal(t, test.wantSubscription, reloadedSubscription.AmountUsed)
			}
			require.NotEqual(t, "composite", reservation.Source)
		})
	}
}

func TestOnlineExperienceTaskMembershipBlocksNegativeWallet(t *testing.T) {
	for _, walletQuota := range []int{-1} {
		t.Run(fmt.Sprintf("wallet_%d", walletQuota), func(t *testing.T) {
			db, user, subscription := setupOnlineExperienceFundingDB(t, "subscription_only", walletQuota, 1_000)
			var reservation onlineExperienceFundingReservation
			err := db.Transaction(func(tx *gorm.DB) error {
				var reserveErr error
				reservation, reserveErr = reserveOnlineExperienceTaskFundingTx(
					tx,
					user,
					fmt.Sprintf("task_wallet_gate_%d", walletQuota),
					"gpt-image-2",
					100,
					false,
					model.WalletMarketDomestic,
				)
				return reserveErr
			})

			require.ErrorIs(t, err, model.ErrInsufficientWalletQuota)
			require.Empty(t, reservation.Source)
			var reloadedSubscription model.UserSubscription
			require.NoError(t, db.First(&reloadedSubscription, subscription.Id).Error)
			require.Zero(t, reloadedSubscription.AmountUsed)
		})
	}
}

func TestOnlineExperienceTaskSubscriptionFallbackRollsBackFailedAttempt(t *testing.T) {
	db, user, subscription := setupOnlineExperienceFundingDB(t, "subscription_first", 1_000, 50)
	require.NotNil(t, subscription)

	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.SubscriptionPlan{}).
		Where("id = ?", subscription.PlanId).
		Update("quota_reset_period", model.SubscriptionResetDaily).Error)
	require.NoError(t, db.Model(&model.UserSubscription{}).
		Where("id = ?", subscription.Id).
		Updates(map[string]interface{}{
			"amount_used":     int64(50),
			"reset_epoch":     int64(7),
			"start_time":      now - 3*86_400,
			"last_reset_time": now - 2*86_400,
			"next_reset_time": now - 86_400,
		}).Error)

	var reservation onlineExperienceFundingReservation
	err := db.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		reservation, reserveErr = reserveOnlineExperienceTaskFundingTx(
			tx,
			user,
			"task_subscription_fallback_savepoint",
			"gpt-image-2",
			100,
			false,
			model.WalletMarketDomestic,
		)
		return reserveErr
	})
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskFundingSourceWallet, reservation.Source)

	var reloadedUser model.User
	require.NoError(t, db.Select("id", "quota").First(&reloadedUser, user.Id).Error)
	require.Equal(t, 900, reloadedUser.Quota)

	var reloadedSubscription model.UserSubscription
	require.NoError(t, db.First(&reloadedSubscription, subscription.Id).Error)
	require.EqualValues(t, 50, reloadedSubscription.AmountUsed)
	require.EqualValues(t, 7, reloadedSubscription.ResetEpoch)
	require.Equal(t, now-2*86_400, reloadedSubscription.LastResetTime)
	require.Equal(t, now-86_400, reloadedSubscription.NextResetTime)
}

func TestOnlineExperienceTaskFundingUsesDurableSubscriptionPool(t *testing.T) {
	db, user, first := setupOnlineExperienceFundingDB(t, "subscription_first", 0, 10)
	require.NotNil(t, first)
	require.NoError(t, db.AutoMigrate(
		&model.BillingReservation{},
		&model.BillingReservationAllocation{},
	))
	var plan model.SubscriptionPlan
	require.NoError(t, db.First(&plan, first.PlanId).Error)
	now := common.GetTimestamp()
	second := &model.UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 10,
		StartTime:   now - 60,
		EndTime:     now + 172_800,
		Status:      "active",
		Source:      "test",
	}
	require.NoError(t, db.Create(second).Error)

	quotaSetting := operation_setting.GetQuotaSetting()
	previousMode := quotaSetting.SubscriptionPoolMode
	previousFallback := quotaSetting.EnableSubscriptionWalletFallback
	quotaSetting.SubscriptionPoolMode = "on"
	quotaSetting.EnableSubscriptionWalletFallback = true
	t.Cleanup(func() {
		quotaSetting.SubscriptionPoolMode = previousMode
		quotaSetting.EnableSubscriptionWalletFallback = previousFallback
	})

	var reservation onlineExperienceFundingReservation
	err := db.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		reservation, reserveErr = reserveOnlineExperienceTaskFundingTx(
			tx,
			user,
			"task_pooled_memberships",
			"gpt-image-2",
			15,
			false,
			model.WalletMarketDomestic,
		)
		return reserveErr
	})
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskFundingSourceSubscription, reservation.Source)
	require.EqualValues(t, 15, reservation.SubscriptionReserved)
	require.Equal(t, "task_pooled_memberships", reservation.BillingReservationRequestID)

	var reloadedFirst model.UserSubscription
	require.NoError(t, db.First(&reloadedFirst, first.Id).Error)
	require.EqualValues(t, 10, reloadedFirst.AmountUsed)
	var reloadedSecond model.UserSubscription
	require.NoError(t, db.First(&reloadedSecond, second.Id).Error)
	require.EqualValues(t, 5, reloadedSecond.AmountUsed)

	stored, err := model.GetBillingReservation("task_pooled_memberships")
	require.NoError(t, err)
	require.Equal(t, model.BillingReservationStateReserved, stored.State)
	require.Len(t, stored.Allocations, 2)
}

func TestOnlineExperienceTaskPoolPreservesZeroEstimateWalletSemantics(t *testing.T) {
	db, user, _ := setupOnlineExperienceFundingDB(t, "wallet_only", 1_000, 0)
	quotaSetting := operation_setting.GetQuotaSetting()
	previousMode := quotaSetting.SubscriptionPoolMode
	quotaSetting.SubscriptionPoolMode = "on"
	t.Cleanup(func() { quotaSetting.SubscriptionPoolMode = previousMode })

	var funding onlineExperienceFundingReservation
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		funding, reserveErr = reserveOnlineExperienceTaskFundingTx(
			tx,
			user,
			"task_pooled_wallet_zero",
			"gpt-image-2",
			0,
			false,
			model.WalletMarketDomestic,
		)
		return reserveErr
	}))
	require.Equal(t, model.OnlineTaskFundingSourceWallet, funding.Source)
	require.EqualValues(t, 0, funding.ReservedQuota)
	require.EqualValues(t, 0, funding.WalletReserved)
	require.Empty(t, funding.BillingReservationRequestID)
	var reloaded model.User
	require.NoError(t, db.First(&reloaded, user.Id).Error)
	require.Equal(t, 1_000, reloaded.Quota)
	var reservationCount int64
	require.NoError(t, db.Model(&model.BillingReservation{}).
		Where("request_id = ?", "task_pooled_wallet_zero").
		Count(&reservationCount).Error)
	require.EqualValues(t, 0, reservationCount)
}

func TestOnlineExperienceTaskPooledReservationSettlesThroughDurableLedger(t *testing.T) {
	db, user, first := setupOnlineExperienceFundingDB(t, "subscription_first", 0, 10)
	require.NotNil(t, first)
	require.NoError(t, db.AutoMigrate(
		&model.OnlineTaskBillingLedger{},
	))
	var plan model.SubscriptionPlan
	require.NoError(t, db.First(&plan, first.PlanId).Error)
	now := common.GetTimestamp()
	second := &model.UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 10,
		StartTime:   now - 60,
		EndTime:     now + 172_800,
		Status:      "active",
		Source:      "test",
	}
	require.NoError(t, db.Create(second).Error)

	quotaSetting := operation_setting.GetQuotaSetting()
	previousMode := quotaSetting.SubscriptionPoolMode
	quotaSetting.SubscriptionPoolMode = "on"
	t.Cleanup(func() { quotaSetting.SubscriptionPoolMode = previousMode })

	var funding onlineExperienceFundingReservation
	err := db.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		funding, reserveErr = reserveOnlineExperienceTaskFundingTx(
			tx,
			user,
			"task_pooled_settle",
			"gpt-image-2",
			15,
			false,
			model.WalletMarketDomestic,
		)
		return reserveErr
	})
	require.NoError(t, err)

	ledger := &model.OnlineTaskBillingLedger{
		TaskID:                      "task_pooled_settle",
		UserId:                      user.Id,
		State:                       model.OnlineTaskBillingStateReserved,
		FundingSource:               funding.Source,
		BillingPreference:           funding.BillingPreference,
		EstimatedQuota:              15,
		ReservedQuota:               funding.ReservedQuota,
		WalletReserved:              funding.WalletReserved,
		SubscriptionReserved:        funding.SubscriptionReserved,
		BillingReservationRequestId: funding.BillingReservationRequestID,
		PricingSnapshotJSON:         "{}",
	}
	require.NoError(t, db.Create(ledger).Error)

	var appliedDelta int64
	var shortfall int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var settleErr error
		appliedDelta, shortfall, settleErr = settleOnlineExperienceReservationWithDB(tx, ledger, 18, model.WalletMarketDomestic)
		return settleErr
	}))
	require.EqualValues(t, 3, appliedDelta)
	require.EqualValues(t, 0, shortfall)
	stored, err := model.GetBillingReservation("task_pooled_settle")
	require.NoError(t, err)
	require.Equal(t, model.BillingReservationStateSettled, stored.State)
	require.EqualValues(t, 18, stored.SubscriptionSettled)
}

func TestOnlineExperienceTaskPooledReservationRefundsThroughDurableLedger(t *testing.T) {
	db, user, first := setupOnlineExperienceFundingDB(t, "subscription_first", 0, 10)
	require.NotNil(t, first)
	var plan model.SubscriptionPlan
	require.NoError(t, db.First(&plan, first.PlanId).Error)
	now := common.GetTimestamp()
	second := &model.UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 10,
		StartTime:   now - 60,
		EndTime:     now + 172_800,
		Status:      "active",
		Source:      "test",
	}
	require.NoError(t, db.Create(second).Error)

	quotaSetting := operation_setting.GetQuotaSetting()
	previousMode := quotaSetting.SubscriptionPoolMode
	quotaSetting.SubscriptionPoolMode = "on"
	t.Cleanup(func() { quotaSetting.SubscriptionPoolMode = previousMode })

	var funding onlineExperienceFundingReservation
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		funding, reserveErr = reserveOnlineExperienceTaskFundingTx(
			tx,
			user,
			"task_pooled_refund",
			"gpt-image-2",
			15,
			false,
			model.WalletMarketDomestic,
		)
		return reserveErr
	}))
	ledger := &model.OnlineTaskBillingLedger{
		TaskID:                      "task_pooled_refund",
		UserId:                      user.Id,
		State:                       model.OnlineTaskBillingStateReserved,
		FundingSource:               funding.Source,
		ReservedQuota:               funding.ReservedQuota,
		SubscriptionReserved:        funding.SubscriptionReserved,
		BillingReservationRequestId: funding.BillingReservationRequestID,
	}

	var appliedDelta int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, applied, refundErr := refundOnlineExperienceReservationWithDB(tx, ledger, model.WalletMarketDomestic)
		appliedDelta = applied
		return refundErr
	}))
	require.EqualValues(t, -15, appliedDelta)
	stored, err := model.GetBillingReservation("task_pooled_refund")
	require.NoError(t, err)
	require.Equal(t, model.BillingReservationStateRefunded, stored.State)
	var reloadedFirst model.UserSubscription
	require.NoError(t, db.First(&reloadedFirst, first.Id).Error)
	require.EqualValues(t, 0, reloadedFirst.AmountUsed)
	var reloadedSecond model.UserSubscription
	require.NoError(t, db.First(&reloadedSecond, second.Id).Error)
	require.EqualValues(t, 0, reloadedSecond.AmountUsed)
}

func TestOnlineExperienceTaskPooledCrossPeriodRefundRecordsAbsorptionWithoutMutatingNewCycle(t *testing.T) {
	db, user, subscription := setupOnlineExperienceFundingDB(t, "subscription_first", 0, 10)
	require.NotNil(t, subscription)
	quotaSetting := operation_setting.GetQuotaSetting()
	previousMode := quotaSetting.SubscriptionPoolMode
	quotaSetting.SubscriptionPoolMode = "on"
	t.Cleanup(func() { quotaSetting.SubscriptionPoolMode = previousMode })

	var funding onlineExperienceFundingReservation
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		funding, reserveErr = reserveOnlineExperienceTaskFundingTx(
			tx,
			user,
			"task_pooled_cross_period_refund",
			"gpt-image-2",
			5,
			false,
			model.WalletMarketDomestic,
		)
		return reserveErr
	}))
	require.NoError(t, db.Model(&model.UserSubscription{}).
		Where("id = ?", subscription.Id).
		Updates(map[string]interface{}{
			"reset_epoch": subscription.ResetEpoch + 1,
			"amount_used": int64(17),
		}).Error)
	ledger := &model.OnlineTaskBillingLedger{
		TaskID:                      "task_pooled_cross_period_refund",
		UserId:                      user.Id,
		State:                       model.OnlineTaskBillingStateReserved,
		FundingSource:               funding.Source,
		ReservedQuota:               funding.ReservedQuota,
		SubscriptionReserved:        funding.SubscriptionReserved,
		BillingReservationRequestId: funding.BillingReservationRequestID,
	}

	var appliedDelta int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, applied, refundErr := refundOnlineExperienceReservationWithDB(tx, ledger, model.WalletMarketDomestic)
		appliedDelta = applied
		return refundErr
	}))
	require.EqualValues(t, 0, appliedDelta, "applied delta is the physical new-cycle mutation, not the absorbed economic release")
	var reloaded model.UserSubscription
	require.NoError(t, db.First(&reloaded, subscription.Id).Error)
	require.EqualValues(t, 17, reloaded.AmountUsed)
	stored, err := model.GetBillingReservation("task_pooled_cross_period_refund")
	require.NoError(t, err)
	require.Equal(t, model.BillingReservationStateRefunded, stored.State)
	require.Len(t, stored.Allocations, 1)
	require.EqualValues(t, 5, stored.Allocations[0].AbsorbedAmount)
	require.Equal(t, "period_reset", stored.Allocations[0].AbsorbedReason)
}

func TestOnlineExperienceTaskTransactionRetryClassifiesDriverErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "postgres serialization", err: &pgconn.PgError{Code: "40001"}, want: true},
		{name: "postgres deadlock", err: &pgconn.PgError{Code: "40P01"}, want: true},
		{name: "postgres unique", err: &pgconn.PgError{Code: "23505"}, want: true},
		{name: "mysql deadlock", err: &mysqldriver.MySQLError{Number: 1213}, want: true},
		{name: "mysql lock wait timeout", err: &mysqldriver.MySQLError{Number: 1205}, want: true},
		{name: "mysql duplicate", err: &mysqldriver.MySQLError{Number: 1062}, want: true},
		{name: "wrapped postgres", err: fmt.Errorf("submit: %w", &pgconn.PgError{Code: "40001"}), want: true},
		{name: "wrapped mysql", err: fmt.Errorf("submit: %w", &mysqldriver.MySQLError{Number: 1213}), want: true},
		{name: "gorm duplicate", err: gorm.ErrDuplicatedKey, want: true},
		{name: "ordinary error", err: errors.New("connection refused"), want: false},
		{name: "nil", err: nil, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, isRetryableOnlineExperienceTaskTransactionError(test.err))
		})
	}
}

func setupOnlineExperienceFundingDB(t *testing.T, preference string, walletQuota int, subscriptionCap int64) (*gorm.DB, *model.User, *model.UserSubscription) {
	t.Helper()
	previousDB := model.DB
	previousRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionPreConsumeRecord{},
		&model.BillingReservation{},
		&model.BillingReservationAllocation{},
	))
	settingJSON, err := common.Marshal(dto.UserSetting{BillingPreference: preference})
	require.NoError(t, err)
	user := &model.User{
		Username: "online-funding-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		Group:    "member",
		Quota:    walletQuota,
		Setting:  string(settingJSON),
	}
	require.NoError(t, db.Create(user).Error)

	var subscription *model.UserSubscription
	if subscriptionCap > 0 {
		plan := &model.SubscriptionPlan{
			Title:            "online funding plan",
			PriceAmount:      1,
			Currency:         "USD",
			DurationUnit:     model.SubscriptionDurationMonth,
			DurationValue:    1,
			Enabled:          true,
			TotalAmount:      subscriptionCap,
			QuotaResetPeriod: model.SubscriptionResetNever,
		}
		require.NoError(t, db.Create(plan).Error)
		now := common.GetTimestamp()
		subscription = &model.UserSubscription{
			UserId:      user.Id,
			PlanId:      plan.Id,
			AmountTotal: subscriptionCap,
			StartTime:   now - 60,
			EndTime:     now + 86_400,
			Status:      "active",
			Source:      "test",
		}
		require.NoError(t, db.Create(subscription).Error)
	}
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedisEnabled
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db, user, subscription
}
