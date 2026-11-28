package model

import (
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func resetAffiliateManualCreditTables(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&User{}, &Log{}, &AffiliateManualCredit{}))
	DB.Exec("DELETE FROM affiliate_manual_credits")
	DB.Exec("DELETE FROM users")
	DB.Exec("DELETE FROM logs")
	t.Cleanup(func() {
		DB.Exec("DELETE FROM affiliate_manual_credits")
		DB.Exec("DELETE FROM users")
		DB.Exec("DELETE FROM logs")
	})
}

func createAffiliateManualCreditUser(t *testing.T, suffix string, affQuota int, affHistoryQuota int) int {
	t.Helper()
	uniqueSuffix := uuid.NewString()[:12]
	user := &User{
		Username:        fmt.Sprintf("aff_%s_%s", suffix, uniqueSuffix),
		AffCode:         fmt.Sprintf("ac_%s", uniqueSuffix),
		AffQuota:        affQuota,
		AffHistoryQuota: affHistoryQuota,
		Status:          common.UserStatusEnabled,
		Role:            common.RoleCommonUser,
	}
	require.NoError(t, DB.Create(user).Error)
	return user.Id
}

func affiliateManualCreditUser(t *testing.T, userId int) User {
	t.Helper()
	var user User
	require.NoError(t, DB.Where("id = ?", userId).First(&user).Error)
	return user
}

func TestAffiliateManualCreditCreatesLedgerAndReplaysOnce(t *testing.T) {
	resetAffiliateManualCreditTables(t)
	userId := createAffiliateManualCreditUser(t, "target", 100, 200)
	adminId := createAffiliateManualCreditUser(t, "admin", 0, 0)
	key := "AFF-CREDIT-CREATE-0001"

	first, err := CreateAffiliateManualCredit(
		userId,
		adminId,
		500,
		"  offline   order\nsettlement  ",
		key,
	)
	require.NoError(t, err)
	require.NotNil(t, first)
	require.NotNil(t, first.Credit)
	assert.False(t, first.Replayed)
	assert.Equal(t, int64(500), first.Credit.Amount)
	assert.Equal(t, "offline order settlement", first.Credit.Reason)
	assert.Equal(t, "aff-credit-create-0001", first.Credit.IdempotencyKey)
	assert.Equal(t, AffiliateManualCreditStatusGranted, first.Credit.Status)
	assert.Equal(t, 600, first.AffQuota)
	assert.Equal(t, 700, first.AffHistoryQuota)

	replay, err := CreateAffiliateManualCredit(
		userId,
		adminId,
		500,
		"offline order settlement",
		"aff-credit-create-0001",
	)
	require.NoError(t, err)
	require.NotNil(t, replay)
	assert.True(t, replay.Replayed)
	assert.Equal(t, first.Credit.Id, replay.Credit.Id)
	assert.Equal(t, AffiliateManualCreditStatusGranted, replay.Credit.Status)
	assert.Equal(t, 600, replay.AffQuota)
	assert.Equal(t, 700, replay.AffHistoryQuota)

	user := affiliateManualCreditUser(t, userId)
	assert.Equal(t, 600, user.AffQuota)
	assert.Equal(t, 700, user.AffHistoryQuota)

	var ledgerCount int64
	require.NoError(t, DB.Model(&AffiliateManualCredit{}).
		Where("user_id = ?", userId).
		Count(&ledgerCount).Error)
	assert.EqualValues(t, 1, ledgerCount)

	var noticeCount int64
	require.NoError(t, LOG_DB.Model(&Log{}).
		Where(
			"user_id = ? AND type = ? AND content LIKE ?",
			userId,
			LogTypeSystem,
			"%人工补记邀请返佣%",
		).
		Count(&noticeCount).Error)
	assert.EqualValues(t, 1, noticeCount)
}

func TestAffiliateManualCreditRejectsIdempotencyConflict(t *testing.T) {
	resetAffiliateManualCreditTables(t)
	userId := createAffiliateManualCreditUser(t, "target", 0, 0)
	adminId := createAffiliateManualCreditUser(t, "admin", 0, 0)
	key := "aff-credit-conflict-0001"

	_, err := CreateAffiliateManualCredit(userId, adminId, 500, "offline order", key)
	require.NoError(t, err)
	_, err = CreateAffiliateManualCredit(userId, adminId, 600, "offline order", key)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAffiliateManualCreditIdempotencyConflict)

	user := affiliateManualCreditUser(t, userId)
	assert.Equal(t, 500, user.AffQuota)
	assert.Equal(t, 500, user.AffHistoryQuota)
}

func TestAffiliateManualCreditConcurrentSameKeyCreditsOncePostgreSQL(t *testing.T) {
	dsn := os.Getenv("AFFILIATE_MANUAL_CREDIT_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set AFFILIATE_MANUAL_CREDIT_POSTGRES_DSN to run the PostgreSQL concurrency smoke")
	}

	postgresDB, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := postgresDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(12)
	sqlDB.SetMaxIdleConns(12)

	var databaseName string
	require.NoError(t, postgresDB.Raw("SELECT current_database()").Scan(&databaseName).Error)
	require.Equal(
		t,
		"affiliate_manual_credit_test",
		databaseName,
		"the integration test refuses to mutate a database without its dedicated test name",
	)

	previousDB := DB
	previousLogDB := LOG_DB
	previousSQLite := common.UsingSQLite
	previousMySQL := common.UsingMySQL
	previousPostgreSQL := common.UsingPostgreSQL
	DB = postgresDB
	LOG_DB = postgresDB
	common.UsingSQLite = false
	common.UsingMySQL = false
	common.UsingPostgreSQL = true
	defer func() {
		DB = previousDB
		LOG_DB = previousLogDB
		common.UsingSQLite = previousSQLite
		common.UsingMySQL = previousMySQL
		common.UsingPostgreSQL = previousPostgreSQL
		_ = sqlDB.Close()
	}()

	require.NoError(t, DB.Exec("DROP TABLE IF EXISTS affiliate_manual_credits CASCADE").Error)
	require.NoError(t, DB.Exec("DROP TABLE IF EXISTS logs CASCADE").Error)
	require.NoError(t, DB.Exec("DROP TABLE IF EXISTS users CASCADE").Error)
	require.NoError(t, DB.AutoMigrate(&User{}, &Log{}, &AffiliateManualCredit{}))

	userId := createAffiliateManualCreditUser(t, "concurrent", 0, 0)
	adminId := createAffiliateManualCreditUser(t, "admin", 0, 0)
	key := "aff-credit-concurrent-0001"

	const requests = 8
	results := make([]*AffiliateManualCreditResult, requests)
	errs := make([]error, requests)
	start := make(chan struct{})
	var waitGroup sync.WaitGroup
	waitGroup.Add(requests)
	for index := 0; index < requests; index++ {
		go func(requestIndex int) {
			defer waitGroup.Done()
			<-start
			results[requestIndex], errs[requestIndex] = CreateAffiliateManualCredit(
				userId,
				adminId,
				750,
				"concurrent replay",
				key,
			)
		}(index)
	}
	close(start)
	waitGroup.Wait()

	winners := 0
	for index := 0; index < requests; index++ {
		require.NoError(t, errs[index])
		require.NotNil(t, results[index])
		if !results[index].Replayed {
			winners++
		}
	}
	assert.Equal(t, 1, winners)
	user := affiliateManualCreditUser(t, userId)
	assert.Equal(t, 750, user.AffQuota)
	assert.Equal(t, 750, user.AffHistoryQuota)

	var ledgerCount int64
	require.NoError(t, DB.Model(&AffiliateManualCredit{}).
		Where("user_id = ?", userId).
		Count(&ledgerCount).Error)
	assert.EqualValues(t, 1, ledgerCount)

	limitUserId := createAffiliateManualCreditUser(
		t,
		"int_limit",
		int(affiliateManualCreditMaxStoredQuota-50),
		int(affiliateManualCreditMaxStoredQuota-50),
	)
	exactLimit, err := CreateAffiliateManualCredit(
		limitUserId,
		adminId,
		50,
		"reach signed int limit",
		"aff-credit-int-limit-0001",
	)
	require.NoError(t, err)
	assert.Equal(t, int(affiliateManualCreditMaxStoredQuota), exactLimit.AffQuota)
	assert.Equal(t, int(affiliateManualCreditMaxStoredQuota), exactLimit.AffHistoryQuota)

	overflow, err := CreateAffiliateManualCredit(
		limitUserId,
		adminId,
		1,
		"exceed signed int limit",
		"aff-credit-int-limit-0002",
	)
	require.Error(t, err)
	require.Nil(t, overflow)
	assert.Contains(t, err.Error(), "安全范围")

	limitUser := affiliateManualCreditUser(t, limitUserId)
	assert.Equal(t, int(affiliateManualCreditMaxStoredQuota), limitUser.AffQuota)
	assert.Equal(t, int(affiliateManualCreditMaxStoredQuota), limitUser.AffHistoryQuota)
	ledgerCount = 0
	require.NoError(t, DB.Model(&AffiliateManualCredit{}).
		Where("user_id = ?", limitUserId).
		Count(&ledgerCount).Error)
	assert.EqualValues(t, 1, ledgerCount)
}

func TestAffiliateManualCreditReverseIsAtomicAndReplaySafe(t *testing.T) {
	resetAffiliateManualCreditTables(t)
	userId := createAffiliateManualCreditUser(t, "target", 100, 200)
	adminId := createAffiliateManualCreditUser(t, "admin", 0, 0)
	rootId := createAffiliateManualCreditUser(t, "root", 0, 0)
	key := "aff-credit-reverse-0001"

	credit, err := CreateAffiliateManualCredit(userId, adminId, 500, "offline order", key)
	require.NoError(t, err)

	reversed, err := ReverseAffiliateManualCredit(
		userId,
		credit.Credit.Id,
		rootId,
		"wrong target selected",
	)
	require.NoError(t, err)
	require.NotNil(t, reversed)
	assert.False(t, reversed.Replayed)
	assert.Equal(t, AffiliateManualCreditStatusReversed, reversed.Credit.Status)
	assert.Equal(t, 100, reversed.AffQuota)
	assert.Equal(t, 200, reversed.AffHistoryQuota)

	replay, err := ReverseAffiliateManualCredit(
		userId,
		credit.Credit.Id,
		rootId,
		"wrong target selected",
	)
	require.NoError(t, err)
	assert.True(t, replay.Replayed)
	assert.Equal(t, AffiliateManualCreditStatusReversed, replay.Credit.Status)
	assert.Equal(t, 100, replay.AffQuota)
	assert.Equal(t, 200, replay.AffHistoryQuota)

	creditReplay, err := CreateAffiliateManualCredit(userId, adminId, 500, "offline order", key)
	require.NoError(t, err)
	assert.True(t, creditReplay.Replayed)
	assert.Equal(t, AffiliateManualCreditStatusReversed, creditReplay.Credit.Status)
	assert.Equal(t, 100, creditReplay.AffQuota)
	assert.Equal(t, 200, creditReplay.AffHistoryQuota)

	var noticeCount int64
	require.NoError(t, LOG_DB.Model(&Log{}).
		Where(
			"user_id = ? AND type = ? AND content LIKE ?",
			userId,
			LogTypeSystem,
			"%人工补记邀请返佣%",
		).
		Count(&noticeCount).Error)
	assert.EqualValues(t, 2, noticeCount)
}

func TestAffiliateManualCreditReverseInsufficientBalanceRollsBackStatus(t *testing.T) {
	resetAffiliateManualCreditTables(t)
	userId := createAffiliateManualCreditUser(t, "target", 0, 0)
	adminId := createAffiliateManualCreditUser(t, "admin", 0, 0)
	rootId := createAffiliateManualCreditUser(t, "root", 0, 0)

	credit, err := CreateAffiliateManualCredit(
		userId,
		adminId,
		500,
		"offline order",
		"aff-credit-insufficient-0001",
	)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Update("aff_quota", 400).Error)

	result, err := ReverseAffiliateManualCredit(
		userId,
		credit.Credit.Id,
		rootId,
		"insufficient balance check",
	)
	require.Error(t, err)
	require.Nil(t, result)
	assert.Contains(t, err.Error(), "无法整笔撤销")

	var stored AffiliateManualCredit
	require.NoError(t, DB.First(&stored, credit.Credit.Id).Error)
	assert.Equal(t, AffiliateManualCreditStatusGranted, stored.Status)
	assert.Equal(t, int64(0), stored.ReversedAt)

	user := affiliateManualCreditUser(t, userId)
	assert.Equal(t, 400, user.AffQuota)
	assert.Equal(t, 500, user.AffHistoryQuota)
}

func TestAffiliateManualCreditValidationAndMigration(t *testing.T) {
	resetAffiliateManualCreditTables(t)
	userId := createAffiliateManualCreditUser(t, "target", 0, 0)
	adminId := createAffiliateManualCreditUser(t, "admin", 0, 0)

	_, err := CreateAffiliateManualCredit(userId, adminId, 0, "reason", "aff-credit-valid-0001")
	require.Error(t, err)
	_, err = CreateAffiliateManualCredit(userId, adminId, 100, "   ", "aff-credit-valid-0002")
	require.Error(t, err)
	_, err = CreateAffiliateManualCredit(userId, adminId, 100, "reason", "short")
	require.Error(t, err)
	_, err = CreateAffiliateManualCredit(userId, adminId, 100, "reason", "返佣-credit-valid-0003")
	require.Error(t, err)
	_, err = CreateAffiliateManualCredit(
		userId,
		adminId,
		affiliateManualCreditMaxStoredQuota+1,
		"reason",
		"aff-credit-overflow-0001",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "字段安全上限")
	_, err = CreateAffiliateManualCredit(999999, adminId, 100, "reason", "aff-credit-missing-0001")
	require.Error(t, err)

	token, err := newAffiliateManualCreditClaimToken()
	require.NoError(t, err)
	assert.NotEmpty(t, token)
	_, err = uuid.Parse(token)
	require.NoError(t, err)

	require.True(t, DB.Migrator().HasIndex(&AffiliateManualCredit{}, "ux_aff_credit_user_key"))
	require.True(t, DB.Migrator().HasIndex(&AffiliateManualCredit{}, "ux_aff_credit_claim"))

	foundMigration := false
	for _, migration := range primaryMigrationModels() {
		if migration.Name == "AffiliateManualCredit" {
			foundMigration = true
			break
		}
	}
	assert.True(t, foundMigration)

	var ledgerCount int64
	require.NoError(t, DB.Model(&AffiliateManualCredit{}).Count(&ledgerCount).Error)
	assert.EqualValues(t, 0, ledgerCount)
	user := affiliateManualCreditUser(t, userId)
	assert.Equal(t, 0, user.AffQuota)
	assert.Equal(t, 0, user.AffHistoryQuota)

}

func TestAffiliateManualCreditBalanceOverflowRollsBackLedger(t *testing.T) {
	resetAffiliateManualCreditTables(t)
	userId := createAffiliateManualCreditUser(
		t,
		"near_limit",
		int(affiliateManualCreditMaxStoredQuota-25),
		int(affiliateManualCreditMaxStoredQuota-25),
	)
	adminId := createAffiliateManualCreditUser(t, "admin", 0, 0)

	result, err := CreateAffiliateManualCredit(
		userId,
		adminId,
		26,
		"would exceed signed int limit",
		"aff-credit-overflow-0002",
	)
	require.Error(t, err)
	require.Nil(t, result)
	assert.Contains(t, err.Error(), "安全范围")

	user := affiliateManualCreditUser(t, userId)
	assert.Equal(t, int(affiliateManualCreditMaxStoredQuota-25), user.AffQuota)
	assert.Equal(t, int(affiliateManualCreditMaxStoredQuota-25), user.AffHistoryQuota)

	var ledgerCount int64
	require.NoError(t, DB.Model(&AffiliateManualCredit{}).
		Where("user_id = ?", userId).
		Count(&ledgerCount).Error)
	assert.EqualValues(t, 0, ledgerCount)
}
