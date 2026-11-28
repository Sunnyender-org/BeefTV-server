package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupOnlineExperienceModelTestDB(t *testing.T, models ...any) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared&_busy_timeout=5000"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)

	previousDB := DB
	previousLogDB := LOG_DB
	previousSQLite := common.UsingSQLite
	previousMySQL := common.UsingMySQL
	previousPostgreSQL := common.UsingPostgreSQL
	DB = db
	LOG_DB = db
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false

	if len(models) > 0 {
		require.NoError(t, db.AutoMigrate(models...))
	}

	t.Cleanup(func() {
		DB = previousDB
		LOG_DB = previousLogDB
		common.UsingSQLite = previousSQLite
		common.UsingMySQL = previousMySQL
		common.UsingPostgreSQL = previousPostgreSQL
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestOnlineExperienceMigrationIsAdditiveAndRepeatable(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t)
	models := []any{
		&Task{},
		&Artifact{},
		&OnlineTaskOperation{},
		&OnlineTaskPayload{},
		&OnlineTaskBillingLedger{},
	}

	require.NoError(t, db.AutoMigrate(models...))
	require.NoError(t, db.Create(&Task{TaskID: "legacy-task", UserId: 11}).Error)
	require.NoError(t, db.Create(&Artifact{PublicID: "art_legacy", UserId: 11, TaskID: "legacy-task"}).Error)
	require.NoError(t, db.AutoMigrate(models...), "a repeated additive migration must be safe")

	for _, table := range []string{
		"tasks",
		"artifacts",
		"online_task_operations",
		"online_task_payloads",
		"online_task_billing_ledgers",
	} {
		require.Truef(t, db.Migrator().HasTable(table), "missing migrated table %s", table)
	}

	for modelValue, indexes := range map[any][]string{
		&OnlineTaskOperation{}: {
			"ux_oe_user_idem", "ux_oe_task", "ux_oe_artifact", "idx_oe_claim", "idx_oe_stale", "idx_oe_user_created",
		},
		&OnlineTaskPayload{}: {"ux_oe_payload_task", "idx_oe_payload_owner_source"},
		&OnlineTaskBillingLedger{}: {
			"ux_oe_ledger_task", "idx_oe_ledger_user_state", "idx_oe_ledger_reconcile",
		},
	} {
		for _, index := range indexes {
			require.Truef(t, db.Migrator().HasIndex(modelValue, index), "missing index %s", index)
			require.Less(t, len(index), 64, "index names must remain MySQL 5.7 compatible")
		}
	}

	var taskCount int64
	require.NoError(t, db.Model(&Task{}).Where("task_id = ?", "legacy-task").Count(&taskCount).Error)
	require.EqualValues(t, 1, taskCount, "repeat migration must preserve existing task rows")
	var artifactCount int64
	require.NoError(t, db.Model(&Artifact{}).Where("public_id = ?", "art_legacy").Count(&artifactCount).Error)
	require.EqualValues(t, 1, artifactCount, "repeat migration must preserve existing artifact rows")

	positions := map[string]int{}
	for position, migration := range primaryMigrationModels() {
		positions[migration.Name] = position
	}
	require.Greater(t, positions["OnlineTaskOperation"], positions["Artifact"])
	require.Greater(t, positions["OnlineTaskPayload"], positions["Artifact"])
	require.Greater(t, positions["OnlineTaskBillingLedger"], positions["Artifact"])
}

func TestOnlineExperienceModelsEnforceOwnerScopedIdempotency(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&OnlineTaskOperation{},
		&OnlineTaskPayload{},
		&OnlineTaskBillingLedger{},
	)

	first := &OnlineTaskOperation{
		UserId:             21,
		TaskID:             "task_first",
		ArtifactPublicID:   "art_first",
		IdempotencyKeyHash: strings.Repeat("a", 64),
		RequestHash:        strings.Repeat("b", 64),
		Operation:          "generate",
		Model:              "gpt-image-1",
	}
	require.NoError(t, db.Create(first).Error)

	sameOwnerAndKey := *first
	sameOwnerAndKey.ID = 0
	sameOwnerAndKey.TaskID = "task_second"
	sameOwnerAndKey.ArtifactPublicID = "art_second"
	require.Error(t, db.Create(&sameOwnerAndKey).Error)

	differentOwner := sameOwnerAndKey
	differentOwner.ID = 0
	differentOwner.UserId = 22
	require.NoError(t, db.Create(&differentOwner).Error, "the same idempotency key hash must be isolated by owner")

	duplicateTask := sameOwnerAndKey
	duplicateTask.ID = 0
	duplicateTask.UserId = 23
	duplicateTask.TaskID = first.TaskID
	duplicateTask.ArtifactPublicID = "art_third"
	duplicateTask.IdempotencyKeyHash = strings.Repeat("c", 64)
	require.Error(t, db.Create(&duplicateTask).Error)

	duplicateArtifact := duplicateTask
	duplicateArtifact.ID = 0
	duplicateArtifact.TaskID = "task_third"
	duplicateArtifact.ArtifactPublicID = first.ArtifactPublicID
	duplicateArtifact.IdempotencyKeyHash = strings.Repeat("d", 64)
	require.Error(t, db.Create(&duplicateArtifact).Error)

	require.NoError(t, db.Create(&OnlineTaskPayload{
		TaskID:      first.TaskID,
		UserId:      first.UserId,
		PayloadJSON: `{"prompt":"one"}`,
	}).Error)
	require.Error(t, db.Create(&OnlineTaskPayload{
		TaskID:      first.TaskID,
		UserId:      first.UserId,
		PayloadJSON: `{"prompt":"two"}`,
	}).Error)

	require.NoError(t, db.Create(&OnlineTaskBillingLedger{
		TaskID:              first.TaskID,
		UserId:              first.UserId,
		FundingSource:       OnlineTaskFundingSourceWallet,
		PricingSnapshotJSON: `{}`,
	}).Error)
	require.Error(t, db.Create(&OnlineTaskBillingLedger{
		TaskID:              first.TaskID,
		UserId:              first.UserId,
		FundingSource:       OnlineTaskFundingSourceWallet,
		PricingSnapshotJSON: `{}`,
	}).Error)
}

func TestOnlineExperiencePrivatePayloadAndPricingSnapshotDoNotSerialize(t *testing.T) {
	payloadSentinel := "private-prompt-sentinel"
	payloadJSON, err := common.Marshal(OnlineTaskPayload{
		TaskID:      "task_private",
		UserId:      31,
		PayloadJSON: `{"prompt":"` + payloadSentinel + `"}`,
	})
	require.NoError(t, err)
	require.NotContains(t, string(payloadJSON), payloadSentinel)
	require.NotContains(t, string(payloadJSON), "payload_json")

	pricingSentinel := "private-pricing-sentinel"
	ledgerJSON, err := common.Marshal(OnlineTaskBillingLedger{
		TaskID:              "task_private",
		UserId:              31,
		PricingSnapshotJSON: `{"pricing":"` + pricingSentinel + `"}`,
	})
	require.NoError(t, err)
	require.NotContains(t, string(ledgerJSON), pricingSentinel)
	require.NotContains(t, string(ledgerJSON), "pricing_snapshot_json")
}

func TestOnlineExperienceWalletReserveRollsBackWithOuterTransaction(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &User{})
	user := &User{Username: "oe-wallet", Status: 1, Quota: 900}
	require.NoError(t, db.Create(user).Error)

	rollback := errors.New("force outer transaction rollback")
	err := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, DecreaseUserQuotaStrictWithDB(tx, user.Id, 300))
		var inside User
		require.NoError(t, tx.Select("quota").First(&inside, user.Id).Error)
		require.Equal(t, 600, inside.Quota)
		return rollback
	})
	require.ErrorIs(t, err, rollback)

	var after User
	require.NoError(t, db.Select("quota").First(&after, user.Id).Error)
	require.Equal(t, 900, after.Quota)
}

func TestOnlineExperienceSubscriptionReserveRollsBackAndReplaysInOuterTransaction(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&SubscriptionPreConsumeRecord{},
	)
	now := time.Now().Unix()
	user := &User{Username: "oe-subscription", Status: 1, Quota: 900}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "oe-subscription-plan",
		PriceAmount:      10,
		Currency:         "USD",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      1000,
		QuotaResetPeriod: SubscriptionResetNever,
	}
	require.NoError(t, db.Create(plan).Error)
	subscription := &UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 1000,
		AmountUsed:  0,
		StartTime:   now - 60,
		EndTime:     now + 3600,
		Status:      "active",
		Source:      "test",
	}
	require.NoError(t, db.Create(subscription).Error)

	rollback := errors.New("force outer transaction rollback")
	err := db.Transaction(func(tx *gorm.DB) error {
		result, reserveErr := PreConsumeUserSubscriptionWithDB(tx, "oe-sub-rollback", user.Id, "gpt-image-1", 0, 250, "")
		require.NoError(t, reserveErr)
		require.EqualValues(t, 250, result.PreConsumed)
		return rollback
	})
	require.ErrorIs(t, err, rollback)

	var afterRollback UserSubscription
	require.NoError(t, db.First(&afterRollback, subscription.Id).Error)
	require.EqualValues(t, 0, afterRollback.AmountUsed)
	var rollbackRecordCount int64
	require.NoError(t, db.Model(&SubscriptionPreConsumeRecord{}).Where("request_id = ?", "oe-sub-rollback").Count(&rollbackRecordCount).Error)
	require.Zero(t, rollbackRecordCount)

	var firstResult *SubscriptionPreConsumeResult
	var replayInSameTx *SubscriptionPreConsumeResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		firstResult, reserveErr = PreConsumeUserSubscriptionWithDB(tx, "oe-sub-replay", user.Id, "gpt-image-1", 0, 250, "")
		if reserveErr != nil {
			return reserveErr
		}
		replayInSameTx, reserveErr = PreConsumeUserSubscriptionWithDB(tx, "oe-sub-replay", user.Id, "gpt-image-1", 0, 250, "")
		return reserveErr
	}))
	require.EqualValues(t, 250, firstResult.PreConsumed)
	require.EqualValues(t, firstResult.PreConsumed, replayInSameTx.PreConsumed)
	require.Equal(t, firstResult.UserSubscriptionId, replayInSameTx.UserSubscriptionId)

	var replayAfterCommit *SubscriptionPreConsumeResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var replayErr error
		replayAfterCommit, replayErr = PreConsumeUserSubscriptionWithDB(tx, "oe-sub-replay", user.Id, "gpt-image-1", 0, 250, "")
		return replayErr
	}))
	require.EqualValues(t, firstResult.PreConsumed, replayAfterCommit.PreConsumed)

	var afterReplay UserSubscription
	require.NoError(t, db.First(&afterReplay, subscription.Id).Error)
	require.EqualValues(t, 250, afterReplay.AmountUsed, "idempotent replay must not reserve twice")
	var replayRecordCount int64
	require.NoError(t, db.Model(&SubscriptionPreConsumeRecord{}).Where("request_id = ?", "oe-sub-replay").Count(&replayRecordCount).Error)
	require.EqualValues(t, 1, replayRecordCount)

	legacyResult, err := PreConsumeUserSubscription("oe-sub-legacy", user.Id, "gpt-image-1", 0, 100, "")
	require.NoError(t, err)
	require.EqualValues(t, 100, legacyResult.PreConsumed)
	legacyReplay, err := PreConsumeUserSubscription("oe-sub-legacy", user.Id, "gpt-image-1", 0, 100, "")
	require.NoError(t, err)
	require.EqualValues(t, legacyResult.PreConsumed, legacyReplay.PreConsumed)
	require.NoError(t, db.First(&afterReplay, subscription.Id).Error)
	require.EqualValues(t, 350, afterReplay.AmountUsed, "legacy wrapper must keep its own transaction and replay semantics")
}

func TestOnlineExperienceSubscriptionReserveDoesNotLoseConcurrentUsage(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&User{},
		&SubscriptionPlan{},
		&UserSubscription{},
		&SubscriptionPreConsumeRecord{},
	)
	now := time.Now().Unix()
	user := &User{Username: "oe-subscription-concurrent", Status: 1}
	require.NoError(t, db.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:            "oe-concurrent-plan",
		PriceAmount:      10,
		Currency:         "USD",
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      1000,
		QuotaResetPeriod: SubscriptionResetNever,
	}
	require.NoError(t, db.Create(plan).Error)
	subscription := &UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 1000,
		StartTime:   now - 60,
		EndTime:     now + 3600,
		Status:      "active",
		Source:      "test",
	}
	require.NoError(t, db.Create(subscription).Error)

	// This real database trigger deterministically represents another usage
	// update landing after the candidate snapshot but before this reservation's
	// quota update. A stale Save would overwrite the extra 100 units.
	require.NoError(t, db.Exec(`
CREATE TRIGGER oe_sub_usage_between_read_and_write
BEFORE INSERT ON subscription_pre_consume_records
BEGIN
  UPDATE user_subscriptions
  SET amount_used = amount_used + 100
  WHERE id = NEW.user_subscription_id;
END`).Error)

	var result *SubscriptionPreConsumeResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		result, reserveErr = PreConsumeUserSubscriptionWithDB(tx, "oe-sub-no-lost-update", user.Id, "gpt-image-1", 0, 200, "")
		return reserveErr
	}))
	require.EqualValues(t, 200, result.PreConsumed)
	require.EqualValues(t, 100, result.AmountUsedBefore)
	require.EqualValues(t, 300, result.AmountUsedAfter)

	var stored UserSubscription
	require.NoError(t, db.First(&stored, subscription.Id).Error)
	require.EqualValues(t, 300, stored.AmountUsed, "the reservation must add to, not overwrite, usage that changed after its read")
}

func TestOnlineExperienceSubscriptionRefundWithDBRollsBackWithOuterTransaction(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&UserSubscription{},
		&SubscriptionPreConsumeRecord{},
	)
	subscription := &UserSubscription{
		UserId:      41,
		AmountTotal: 1000,
		AmountUsed:  500,
		Status:      "active",
		ResetEpoch:  7,
		Source:      "test",
	}
	require.NoError(t, db.Create(subscription).Error)
	record := &SubscriptionPreConsumeRecord{
		RequestId:          "oe-sub-refund-rollback",
		UserId:             subscription.UserId,
		UserSubscriptionId: subscription.Id,
		PreConsumed:        200,
		PeriodEpoch:        subscription.ResetEpoch,
		Status:             "consumed",
	}
	require.NoError(t, db.Create(record).Error)

	rollback := errors.New("force outer refund rollback")
	err := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, RefundSubscriptionPreConsumeWithDB(tx, record.RequestId))

		var insideSubscription UserSubscription
		require.NoError(t, tx.First(&insideSubscription, subscription.Id).Error)
		require.EqualValues(t, 300, insideSubscription.AmountUsed)
		var insideRecord SubscriptionPreConsumeRecord
		require.NoError(t, tx.First(&insideRecord, record.Id).Error)
		require.Equal(t, "refunded", insideRecord.Status)
		return rollback
	})
	require.ErrorIs(t, err, rollback)

	var afterSubscription UserSubscription
	require.NoError(t, db.First(&afterSubscription, subscription.Id).Error)
	require.EqualValues(t, 500, afterSubscription.AmountUsed)
	var afterRecord SubscriptionPreConsumeRecord
	require.NoError(t, db.First(&afterRecord, record.Id).Error)
	require.Equal(t, "consumed", afterRecord.Status)
}

func TestOnlineExperienceSubscriptionRefundWithDBIsExactIdempotentAndDoesNotLoseConcurrentUsage(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&UserSubscription{},
		&SubscriptionPreConsumeRecord{},
	)
	subscription := &UserSubscription{
		UserId:      42,
		AmountTotal: 1000,
		AmountUsed:  500,
		Status:      "active",
		ResetEpoch:  9,
		Source:      "test",
	}
	require.NoError(t, db.Create(subscription).Error)
	record := &SubscriptionPreConsumeRecord{
		RequestId:          "oe-sub-refund-idempotent",
		UserId:             subscription.UserId,
		UserSubscriptionId: subscription.Id,
		PreConsumed:        200,
		PeriodEpoch:        subscription.ResetEpoch,
		Status:             "consumed",
	}
	require.NoError(t, db.Create(record).Error)

	// Inject another 100 units of usage immediately before the refund update.
	// A stale read-modify-Save writes 300 and loses that usage; an SQL expression
	// against the current row produces the exact 500 + 100 - 200 = 400 result.
	callbackName := "oe_refund_usage_between_read_and_write"
	injected := false
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callbackName, func(callbackTx *gorm.DB) {
		if injected || callbackTx.Statement.Table != "user_subscriptions" {
			return
		}
		injected = true
		if err := callbackTx.Exec(
			"UPDATE user_subscriptions SET amount_used = amount_used + ? WHERE id = ?",
			100,
			subscription.Id,
		).Error; err != nil {
			callbackTx.AddError(err)
		}
	}))
	t.Cleanup(func() {
		_ = db.Callback().Update().Remove(callbackName)
	})

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return RefundSubscriptionPreConsumeWithDB(tx, record.RequestId)
	}))
	require.True(t, injected)
	// Retries in both a fresh transaction and the legacy wrapper are no-ops.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return RefundSubscriptionPreConsumeWithDB(tx, record.RequestId)
	}))
	require.NoError(t, RefundSubscriptionPreConsume(record.RequestId))

	var storedSubscription UserSubscription
	require.NoError(t, db.First(&storedSubscription, subscription.Id).Error)
	require.EqualValues(t, 400, storedSubscription.AmountUsed)
	var storedRecord SubscriptionPreConsumeRecord
	require.NoError(t, db.First(&storedRecord, record.Id).Error)
	require.Equal(t, "refunded", storedRecord.Status)
}

func TestOnlineExperienceSubscriptionRefundWithDBCrossPeriodOnlyMarksRefunded(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t,
		&UserSubscription{},
		&SubscriptionPreConsumeRecord{},
	)
	subscription := &UserSubscription{
		UserId:      43,
		AmountTotal: 1000,
		AmountUsed:  75,
		Status:      "active",
		ResetEpoch:  12,
		Source:      "test",
	}
	require.NoError(t, db.Create(subscription).Error)
	record := &SubscriptionPreConsumeRecord{
		RequestId:          "oe-sub-refund-cross-period",
		UserId:             subscription.UserId,
		UserSubscriptionId: subscription.Id,
		PreConsumed:        200,
		PeriodEpoch:        11,
		Status:             "consumed",
	}
	require.NoError(t, db.Create(record).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return RefundSubscriptionPreConsumeWithDB(tx, record.RequestId)
	}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return RefundSubscriptionPreConsumeWithDB(tx, record.RequestId)
	}))

	var storedSubscription UserSubscription
	require.NoError(t, db.First(&storedSubscription, subscription.Id).Error)
	require.EqualValues(t, 75, storedSubscription.AmountUsed, "a reset absorbs the old-period reservation")
	var storedRecord SubscriptionPreConsumeRecord
	require.NoError(t, db.First(&storedRecord, record.Id).Error)
	require.Equal(t, "refunded", storedRecord.Status)
}
