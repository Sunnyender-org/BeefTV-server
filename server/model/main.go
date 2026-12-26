package model

import (
	"database/sql"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var commonGroupCol string
var commonKeyCol string
var commonTrueVal string
var commonFalseVal string

var logKeyCol string
var logGroupCol string

func initCol() {
	// init common column names
	if common.UsingPostgreSQL {
		commonGroupCol = `"group"`
		commonKeyCol = `"key"`
		commonTrueVal = "true"
		commonFalseVal = "false"
	} else {
		commonGroupCol = "`group`"
		commonKeyCol = "`key`"
		commonTrueVal = "1"
		commonFalseVal = "0"
	}
	if os.Getenv("LOG_SQL_DSN") != "" {
		switch common.LogSqlType {
		case common.DatabaseTypePostgreSQL:
			logGroupCol = `"group"`
			logKeyCol = `"key"`
		default:
			logGroupCol = commonGroupCol
			logKeyCol = commonKeyCol
		}
	} else {
		// LOG_SQL_DSN 为空时，日志数据库与主数据库相同
		if common.UsingPostgreSQL {
			logGroupCol = `"group"`
			logKeyCol = `"key"`
		} else {
			logGroupCol = commonGroupCol
			logKeyCol = commonKeyCol
		}
	}
	// log sql type and database type
	//common.SysLog("Using Log SQL Type: " + common.LogSqlType)
}

var DB *gorm.DB

var LOG_DB *gorm.DB

func createRootAccountIfNeed() error {
	var user User
	//if user.Status != common.UserStatusEnabled {
	if err := DB.First(&user).Error; err != nil {
		common.SysLog("no user exists, create a root user for you: username is root, password is 123456")
		hashedPassword, err := common.Password2Hash("123456")
		if err != nil {
			return err
		}
		rootUser := User{
			Username:    "root",
			Password:    hashedPassword,
			Role:        common.RoleRootUser,
			Status:      common.UserStatusEnabled,
			DisplayName: "Root User",
			AccessToken: nil,
			Quota:       100000000,
		}
		DB.Create(&rootUser)
	}
	return nil
}

func CheckSetup() {
	setup := GetSetup()
	if setup == nil {
		// No setup record exists, check if we have a root user
		if RootUserExists() {
			common.SysLog("system is not initialized, but root user exists")
			// Create setup record
			newSetup := Setup{
				Version:       common.Version,
				InitializedAt: time.Now().Unix(),
			}
			err := DB.Create(&newSetup).Error
			if err != nil {
				common.SysLog("failed to create setup record: " + err.Error())
			}
			constant.Setup = true
		} else {
			common.SysLog("system is not initialized and no root user exists")
			constant.Setup = false
		}
	} else {
		// Setup record exists, system is initialized
		common.SysLog("system is already initialized at: " + time.Unix(setup.InitializedAt, 0).String())
		constant.Setup = true
	}
}

func newGormConfig() *gorm.Config {
	return newGormConfigForWriter(os.Stdout)
}

func newGormConfigForWriter(w io.Writer) *gorm.Config {
	return &gorm.Config{
		PrepareStmt: true, // precompile SQL
		Logger: logger.New(
			log.New(w, "\r\n", log.LstdFlags),
			logger.Config{
				SlowThreshold:             200 * time.Millisecond,
				LogLevel:                  logger.Warn,
				IgnoreRecordNotFoundError: true,
				Colorful:                  false,
			},
		),
	}
}

func chooseDB(envName string, isLog bool) (*gorm.DB, error) {
	defer func() {
		initCol()
	}()
	dsn := os.Getenv(envName)
	if dsn != "" {
		if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
			// Use PostgreSQL
			common.SysLog("using PostgreSQL as database")
			if !isLog {
				common.UsingPostgreSQL = true
			} else {
				common.LogSqlType = common.DatabaseTypePostgreSQL
			}
			return gorm.Open(postgres.New(postgres.Config{
				DSN:                  dsn,
				PreferSimpleProtocol: true, // disables implicit prepared statement usage
			}), newGormConfig())
		}
		if strings.HasPrefix(dsn, "local") {
			common.SysLog("SQL_DSN not set, using SQLite as database")
			if !isLog {
				common.UsingSQLite = true
			} else {
				common.LogSqlType = common.DatabaseTypeSQLite
			}
			return gorm.Open(sqlite.Open(common.SQLitePath), newGormConfig())
		}
		// Use MySQL
		common.SysLog("using MySQL as database")
		// check parseTime
		if !strings.Contains(dsn, "parseTime") {
			if strings.Contains(dsn, "?") {
				dsn += "&parseTime=true"
			} else {
				dsn += "?parseTime=true"
			}
		}
		if !isLog {
			common.UsingMySQL = true
		} else {
			common.LogSqlType = common.DatabaseTypeMySQL
		}
		return gorm.Open(mysql.Open(dsn), newGormConfig())
	}
	// Use SQLite
	common.SysLog("SQL_DSN not set, using SQLite as database")
	common.UsingSQLite = true
	return gorm.Open(sqlite.Open(common.SQLitePath), newGormConfig())
}

const (
	defaultSQLMaxIdleConns = 100
	defaultSQLMaxOpenConns = 1000
	defaultSQLMaxLifetime  = 1800
	defaultSQLMaxIdleTime  = 300
)

func configureSQLConnPool(sqlDB *sql.DB) {
	sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", defaultSQLMaxIdleConns))
	sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", defaultSQLMaxOpenConns))
	sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", defaultSQLMaxLifetime)))
	sqlDB.SetConnMaxIdleTime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_IDLE_TIME", defaultSQLMaxIdleTime)))
}

func InitDB() (err error) {
	db, err := chooseDB("SQL_DSN", false)
	if err == nil {
		if common.DebugEnabled {
			db = db.Debug()
		}
		DB = db
		// MySQL charset/collation startup check: ensure Chinese-capable charset
		if common.UsingMySQL {
			if err := checkMySQLChineseSupport(DB); err != nil {
				panic(err)
			}
		}
		sqlDB, err := DB.DB()
		if err != nil {
			return err
		}
		configureSQLConnPool(sqlDB)

		if !common.IsMasterNode {
			return nil
		}
		if common.UsingMySQL {
			//_, _ = sqlDB.Exec("ALTER TABLE channels MODIFY model_mapping TEXT;") // TODO: delete this line when most users have upgraded
		}
		common.SysLog("database migration started")
		err = migrateDB()
		if err != nil {
			return err
		}
		// Run partial-index creation asynchronously so a slow concurrent build
		// cannot block startup or trigger blue-green deploy timeouts.
		go func(primaryDB *gorm.DB) {
			if indexErr := EnsureVideoPollingIndexesWithDB(primaryDB); indexErr != nil {
				common.SysError("background PostgreSQL video polling partial index check failed: " + indexErr.Error())
			}
		}(DB)
		return nil
	} else {
		common.FatalLog(err)
	}
	return err
}

func InitLogDB() (err error) {
	if os.Getenv("LOG_SQL_DSN") == "" {
		LOG_DB = DB
		if common.IsMasterNode {
			if err := BackfillChannelUsedQuotaGlobal(); err != nil {
				return err
			}
			// Run partial-index creation asynchronously so a slow concurrent build
			// cannot block startup or trigger blue-green deploy timeouts.
			go func(logDB *gorm.DB) {
				if err := EnsureLogQueryIndexesWithDB(logDB); err != nil {
					common.SysError("background PostgreSQL log partial index check failed: " + err.Error())
				}
			}(LOG_DB)
			return BackfillBeefTVTeamLogIDsOnce(DB, LOG_DB)
		}
		return
	}
	db, err := chooseDB("LOG_SQL_DSN", true)
	if err == nil {
		if common.DebugEnabled {
			db = db.Debug()
		}
		LOG_DB = db
		// If log DB is MySQL, also ensure Chinese-capable charset
		if common.LogSqlType == common.DatabaseTypeMySQL {
			if err := checkMySQLChineseSupport(LOG_DB); err != nil {
				panic(err)
			}
		}
		sqlDB, err := LOG_DB.DB()
		if err != nil {
			return err
		}
		configureSQLConnPool(sqlDB)

		if !common.IsMasterNode {
			return nil
		}
		common.SysLog("database migration started")
		if err = migrateLOGDB(); err != nil {
			return err
		}
		if err := BackfillChannelUsedQuotaGlobal(); err != nil {
			return err
		}
		// Run partial-index creation asynchronously so a slow concurrent build
		// cannot block startup or trigger blue-green deploy timeouts.
		go func(logDB *gorm.DB) {
			if err := EnsureLogQueryIndexesWithDB(logDB); err != nil {
				common.SysError("background PostgreSQL log partial index check failed: " + err.Error())
			}
		}(LOG_DB)
		return BackfillBeefTVTeamLogIDsOnce(DB, LOG_DB)
	} else {
		common.FatalLog(err)
	}
	return err
}

func migrateDB() error {
	if common.UsingSQLite {
		if err := prepareSQLiteSubscriptionTables(); err != nil {
			return err
		}
	}
	// Migrate price_amount column from float/double to decimal for existing tables
	migrateSubscriptionPlanPriceAmount()
	// Migrate model_limits column from varchar to text for existing tables
	if err := migrateTokenModelLimitsToText(); err != nil {
		return err
	}

	detectChannelUsedQuotaGlobalBackfill()
	_ = dropPGLogEmptyStringDefaults(DB)
	migrations := primaryMigrationModels()
	models := make([]interface{}, 0, len(migrations))
	for _, migration := range migrations {
		models = append(models, migration.Model)
	}
	err := DB.AutoMigrate(models...)
	if err != nil {
		return err
	}
	if err := ensureUserSubscriptionRefreshGrantColumn(); err != nil {
		return err
	}
	if err := EnsureDefaultBeefTVMembershipPlans(); err != nil {
		return err
	}
	if err := EnsureDefaultBeefTVShowcaseCases(); err != nil {
		return err
	}
	if err := EnsureCloudSyncSpaceIndexes(); err != nil {
		return err
	}
	if err := BackfillExistingStudioTeamCloudSyncSeats(DB); err != nil {
		return err
	}
	if common.UsingSQLite {
		if err := EnsureSQLiteSubscriptionTables(); err != nil {
			return err
		}
		reportIdentityClaimBackfill()
		return nil
	}
	if err := DB.AutoMigrate(&SubscriptionPlan{}); err != nil {
		return err
	}
	reportIdentityClaimBackfill()
	return nil
}

// reportIdentityClaimBackfill runs the add-only identity-claim backfill and
// reports a failure without failing startup.
//
// A failed backfill leaves CompletedAt unset, which keeps the claim table from
// being treated as the whole truth: the write paths stay on the legacy
// pre-filter, and no account is locked out of an identity it already holds. The
// next boot retries.
func reportIdentityClaimBackfill() {
	if err := RunUserIdentityClaimBackfill(); err != nil {
		common.SysError("identity claim backfill did not complete (claim keys stay additive only): " + err.Error())
	}
	// The explicit reconcile is opt-in (IDENTITY_CLAIM_RECONCILE=1) and is meant to
	// run once, after the previous build's slots are drained.
	MaybeReconcileUserIdentityClaims()
}

func migrateDBFast() error {
	if common.UsingSQLite {
		return migrateDB()
	}

	var wg sync.WaitGroup

	detectChannelUsedQuotaGlobalBackfill()
	_ = dropPGLogEmptyStringDefaults(DB)
	migrations := primaryMigrationModels()
	// 动态计算migration数量，确保errChan缓冲区足够大
	errChan := make(chan error, len(migrations))

	for _, m := range migrations {
		wg.Add(1)
		go func(model interface{}, name string) {
			defer wg.Done()
			if err := DB.AutoMigrate(model); err != nil {
				errChan <- fmt.Errorf("failed to migrate %s: %v", name, err)
			}
		}(m.Model, m.Name)
	}

	// Wait for all migrations to complete
	wg.Wait()
	close(errChan)

	// Check for any errors
	for err := range errChan {
		if err != nil {
			return err
		}
	}
	if err := ensureUserSubscriptionRefreshGrantColumn(); err != nil {
		return err
	}
	if err := EnsureDefaultBeefTVMembershipPlans(); err != nil {
		return err
	}
	if err := EnsureDefaultBeefTVShowcaseCases(); err != nil {
		return err
	}
	if err := EnsureCloudSyncSpaceIndexes(); err != nil {
		return err
	}
	if err := BackfillExistingStudioTeamCloudSyncSeats(DB); err != nil {
		return err
	}
	if common.UsingSQLite {
		if err := EnsureSQLiteSubscriptionTables(); err != nil {
			return err
		}
	} else {
		if err := DB.AutoMigrate(&SubscriptionPlan{}); err != nil {
			return err
		}
	}
	reportIdentityClaimBackfill()
	common.SysLog("database migrated")
	return nil
}

func ensureUserSubscriptionRefreshGrantColumn() error {
	if !DB.Migrator().HasColumn(&UserSubscription{}, "DailyRefreshGrantedAt") {
		if err := DB.Migrator().AddColumn(&UserSubscription{}, "DailyRefreshGrantedAt"); err != nil {
			return err
		}
	}
	if !DB.Migrator().HasIndex(&UserSubscription{}, "DailyRefreshGrantedAt") {
		return DB.Migrator().CreateIndex(&UserSubscription{}, "DailyRefreshGrantedAt")
	}
	return nil
}

func migrateLOGDB() error {
	var err error
	_ = dropPGLogEmptyStringDefaults(LOG_DB)
	if err = LOG_DB.AutoMigrate(&Log{}); err != nil {
		return err
	}
	return nil
}

type namedMigrationModel struct {
	Model interface{}
	Name  string
}

func primaryMigrationModels() []namedMigrationModel {
	migrations := []namedMigrationModel{
		{&WeComKFMessage{}, "WeComKFMessage"},
		{&WeComKFInbox{}, "WeComKFInbox"},
		{&Channel{}, "Channel"},
		{&Token{}, "Token"},
		{&User{}, "User"},
		{&UserWallet{}, "UserWallet"},
		{&AdminWalletAdjustment{}, "AdminWalletAdjustment"},
		{&PasskeyCredential{}, "PasskeyCredential"},
		{&Option{}, "Option"},
		{&Redemption{}, "Redemption"},
		{&Ability{}, "Ability"},
		{&Log{}, "Log"},
		{&Midjourney{}, "Midjourney"},
		{&TopUp{}, "TopUp"},
		{&QuotaData{}, "QuotaData"},
		{&Task{}, "Task"},
		{&VideoDelivery{}, "VideoDelivery"},
		{&COSImageReference{}, "COSImageReference"},
		{&COSObjectLease{}, "COSObjectLease"},
		{&VideoHealthNotice{}, "VideoHealthNotice"},
		{&VideoPoll{}, "VideoPoll"},
		{&VideoSubmission{}, "VideoSubmission"},
		{&MediaWebhookDelivery{}, "MediaWebhookDelivery"},
		{&ImageSubmission{}, "ImageSubmission"},
		{&ImageTransfer{}, "ImageTransfer"},
		{&VideoBatch{}, "VideoBatch"},
		{&VideoBatchItem{}, "VideoBatchItem"},
		{&VideoSubmitPlan{}, "VideoSubmitPlan"},
		{&VideoReconciliation{}, "VideoReconciliation"},
		{&VideoAdmissionGate{}, "VideoAdmissionGate"},
		{&VideoPollChannel{}, "VideoPollChannel"},
		{&Model{}, "Model"},
		{&Vendor{}, "Vendor"},
		{&PrefillGroup{}, "PrefillGroup"},
		{&Setup{}, "Setup"},
		{&TwoFA{}, "TwoFA"},
		{&TwoFABackupCode{}, "TwoFABackupCode"},
		{&Checkin{}, "Checkin"},
	}
	if !common.UsingSQLite {
		migrations = append(migrations, namedMigrationModel{&SubscriptionOrder{}, "SubscriptionOrder"})
	}
	migrations = append(migrations,
		namedMigrationModel{&UserSubscription{}, "UserSubscription"},
		namedMigrationModel{&UserSubscriptionAlertState{}, "UserSubscriptionAlertState"},
		namedMigrationModel{&SubscriptionPreConsumeRecord{}, "SubscriptionPreConsumeRecord"},
		namedMigrationModel{&BillingReservation{}, "BillingReservation"},
		namedMigrationModel{&BillingReservationAllocation{}, "BillingReservationAllocation"},
		namedMigrationModel{&UsageBillingReceipt{}, "UsageBillingReceipt"},
		namedMigrationModel{&SubscriptionQuotaRefreshClaim{}, "SubscriptionQuotaRefreshClaim"},
		namedMigrationModel{&CustomOAuthProvider{}, "CustomOAuthProvider"},
		namedMigrationModel{&UserOAuthBinding{}, "UserOAuthBinding"},
		namedMigrationModel{&PromotionClaim{}, "PromotionClaim"},
		namedMigrationModel{&GlobalTesterClaim{}, "GlobalTesterClaim"},
		namedMigrationModel{&GlobalTesterGrant{}, "GlobalTesterGrant"},
		namedMigrationModel{&SubscriptionBonusClaim{}, "SubscriptionBonusClaim"},
		namedMigrationModel{&AffiliateFirstTopupReward{}, "AffiliateFirstTopupReward"},
		namedMigrationModel{&AffiliateWithdrawal{}, "AffiliateWithdrawal"},
		namedMigrationModel{&AffiliateTransfer{}, "AffiliateTransfer"},
		namedMigrationModel{&AffiliateManualCredit{}, "AffiliateManualCredit"},
		namedMigrationModel{&AffiliateWallet{}, "AffiliateWallet"},
		namedMigrationModel{&AffiliateRateOverride{}, "AffiliateRateOverride"},
		namedMigrationModel{&AffiliateOrderFreeze{}, "AffiliateOrderFreeze"},
		namedMigrationModel{&AffiliateAward{}, "AffiliateAward"},
		namedMigrationModel{&AffiliateClawback{}, "AffiliateClawback"},
		namedMigrationModel{&AffiliateLedger{}, "AffiliateLedger"},
		namedMigrationModel{&AffiliateAdminRefundFact{}, "AffiliateAdminRefundFact"},
		namedMigrationModel{&AnalyticsEvent{}, "AnalyticsEvent"},
		namedMigrationModel{&AnalyticsUserAttribution{}, "AnalyticsUserAttribution"},
		namedMigrationModel{&BusinessCostEntry{}, "BusinessCostEntry"},
		namedMigrationModel{&PaymentTransaction{}, "PaymentTransaction"},
		namedMigrationModel{&UserRechargeDiscount{}, "UserRechargeDiscount"},
		namedMigrationModel{&PaymentEvent{}, "PaymentEvent"},
		namedMigrationModel{&GEOObservation{}, "GEOObservation"},
		namedMigrationModel{&SubscriptionRenewalCycle{}, "SubscriptionRenewalCycle"},
		namedMigrationModel{&SubscriptionRenewalAction{}, "SubscriptionRenewalAction"},
		namedMigrationModel{&DesktopAuthDevice{}, "DesktopAuthDevice"},
		namedMigrationModel{&BizCreditLot{}, "BizCreditLot"},
		namedMigrationModel{&BizCreditLotEvent{}, "BizCreditLotEvent"},
		namedMigrationModel{&BizPartner{}, "BizPartner"},
		namedMigrationModel{&BizPartnerIdentity{}, "BizPartnerIdentity"},
		namedMigrationModel{&BizPartnerMigration{}, "BizPartnerMigration"},
		namedMigrationModel{&BizPartnerNonce{}, "BizPartnerNonce"},
		namedMigrationModel{&WebAuthCode{}, "WebAuthCode"},
		namedMigrationModel{&SkillHubAuthorization{}, "SkillHubAuthorization"},
		namedMigrationModel{&SkillHubSubmission{}, "SkillHubSubmission"},
		namedMigrationModel{&SkillHubRelease{}, "SkillHubRelease"},
		namedMigrationModel{&SkillHubIdempotency{}, "SkillHubIdempotency"},
		namedMigrationModel{&SkillHubReview{}, "SkillHubReview"},
		namedMigrationModel{&BeefTVEcosystemSubmission{}, "BeefTVEcosystemSubmission"},
		namedMigrationModel{&ChatSession{}, "ChatSession"},
		namedMigrationModel{&ChatMessage{}, "ChatMessage"},
		namedMigrationModel{&OnlineSessionDraft{}, "OnlineSessionDraft"},
		namedMigrationModel{&OnlineLegacyHistoryImport{}, "OnlineLegacyHistoryImport"},
		namedMigrationModel{&Artifact{}, "Artifact"},
		namedMigrationModel{&OnlineTaskOperation{}, "OnlineTaskOperation"},
		namedMigrationModel{&OnlineTaskPayload{}, "OnlineTaskPayload"},
		namedMigrationModel{&OnlineTaskBillingLedger{}, "OnlineTaskBillingLedger"},
		namedMigrationModel{&OnlineTaskQuotaProjection{}, "OnlineTaskQuotaProjection"},
		namedMigrationModel{&VideoQuotaProjection{}, "VideoQuotaProjection"},
		namedMigrationModel{&PresentationJobIdempotency{}, "PresentationJobIdempotency"},
		namedMigrationModel{&RiskIdentityMapping{}, "RiskIdentityMapping"},
		namedMigrationModel{&RiskEvent{}, "RiskEvent"},
		namedMigrationModel{&RiskUserState{}, "RiskUserState"},
		namedMigrationModel{&RiskProviderState{}, "RiskProviderState"},
		namedMigrationModel{&RiskNotificationClaim{}, "RiskNotificationClaim"},
		namedMigrationModel{&RiskReviewItem{}, "RiskReviewItem"},
		// Identity uniqueness. Additive tables only: the claim key is what makes an
		// identity value single-owner across processes, and the state row is the
		// activation gate for the backfill (see user_identity_backfill.go).
		namedMigrationModel{&UserIdentityClaim{}, "UserIdentityClaim"},
		namedMigrationModel{&UserIdentityBackfillState{}, "UserIdentityBackfillState"},
		namedMigrationModel{&CloudSyncBlob{}, "CloudSyncBlob"},
		namedMigrationModel{&CloudSyncCanvas{}, "CloudSyncCanvas"},
		namedMigrationModel{&CloudSyncCanvasRevision{}, "CloudSyncCanvasRevision"},
		namedMigrationModel{&CloudSyncDownloadUsage{}, "CloudSyncDownloadUsage"},
		namedMigrationModel{&CloudSyncUserOverride{}, "CloudSyncUserOverride"},
		namedMigrationModel{&CloudSyncUserPreferences{}, "CloudSyncUserPreferences"},
		namedMigrationModel{&CloudSyncCanvasSession{}, "CloudSyncCanvasSession"},
		// BeefTV Phase A membership tiers and team shared-wallet control tables (enterprise only).
		namedMigrationModel{&BeefTVMembershipPlan{}, "BeefTVMembershipPlan"},
		namedMigrationModel{&BeefTVMembership{}, "BeefTVMembership"},
		namedMigrationModel{&BeefTVMembershipOrder{}, "BeefTVMembershipOrder"},
		namedMigrationModel{&BeefTVTeam{}, "BeefTVTeam"},
		namedMigrationModel{&BeefTVTeamMember{}, "BeefTVTeamMember"},
		namedMigrationModel{&BeefTVTeamInvite{}, "BeefTVTeamInvite"},
		namedMigrationModel{&BeefTVTeamWalletLedger{}, "BeefTVTeamWalletLedger"},
		namedMigrationModel{&BeefTVMediaJob{}, "BeefTVMediaJob"},
		namedMigrationModel{&BeefTVMediaMonthlyUsage{}, "BeefTVMediaMonthlyUsage"},
		namedMigrationModel{&BeefTVShowcaseCase{}, "BeefTVShowcaseCase"},
	)
	return migrations
}

type sqliteColumnDef struct {
	Name string
	DDL  string
}

func prepareSQLiteSubscriptionTables() error {
	if !common.UsingSQLite {
		return nil
	}
	if err := repairSQLiteSubscriptionDecimalSchema(); err != nil {
		return err
	}
	return EnsureSQLiteSubscriptionTables()
}

func EnsureSQLiteSubscriptionTables() error {
	if !common.UsingSQLite {
		return nil
	}
	if err := ensureSubscriptionPlanTableSQLite(); err != nil {
		return err
	}
	if err := ensureSubscriptionOrderTableSQLite(); err != nil {
		return err
	}
	return nil
}

func repairSQLiteSubscriptionDecimalSchema() error {
	if !common.UsingSQLite {
		return nil
	}
	type schemaRow struct {
		Name string `gorm:"column:name"`
		SQL  string `gorm:"column:sql"`
	}
	var rows []schemaRow
	if err := DB.Raw(`SELECT name, sql FROM sqlite_master WHERE type = 'table' AND name IN ('subscription_plans', 'subscription_orders')`).Scan(&rows).Error; err != nil {
		return err
	}
	updates := make(map[string]string)
	for _, row := range rows {
		repaired := row.SQL
		repaired = strings.ReplaceAll(repaired, "decimal(10,6)", "numeric")
		repaired = strings.ReplaceAll(repaired, "DECIMAL(10,6)", "numeric")
		repaired = strings.ReplaceAll(repaired, "decimal(5,4)", "numeric")
		repaired = strings.ReplaceAll(repaired, "DECIMAL(5,4)", "numeric")
		if repaired != row.SQL {
			updates[row.Name] = repaired
		}
	}
	if len(updates) == 0 {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) (err error) {
		if err := tx.Exec(`PRAGMA writable_schema = ON`).Error; err != nil {
			return err
		}
		writableSchemaEnabled := true
		defer func() {
			if !writableSchemaEnabled {
				return
			}
			if offErr := tx.Exec(`PRAGMA writable_schema = OFF`).Error; err == nil && offErr != nil {
				err = offErr
			}
		}()
		disableWritableSchema := func() error {
			if !writableSchemaEnabled {
				return nil
			}
			if offErr := tx.Exec(`PRAGMA writable_schema = OFF`).Error; offErr != nil {
				return offErr
			}
			writableSchemaEnabled = false
			return nil
		}
		for name, sql := range updates {
			if err := tx.Exec(`UPDATE sqlite_master SET sql = ? WHERE type = 'table' AND name = ?`, sql, name).Error; err != nil {
				return err
			}
		}
		var schemaVersion int
		if err := tx.Raw(`PRAGMA schema_version`).Scan(&schemaVersion).Error; err != nil {
			return err
		}
		if err := tx.Exec(fmt.Sprintf(`PRAGMA schema_version = %d`, schemaVersion+1)).Error; err != nil {
			return err
		}
		if err := disableWritableSchema(); err != nil {
			return err
		}
		var integrity string
		if err := tx.Raw(`PRAGMA integrity_check`).Scan(&integrity).Error; err != nil {
			return err
		}
		if integrity != "ok" {
			return fmt.Errorf("sqlite integrity_check failed after subscription schema repair: %s", integrity)
		}
		common.SysLog(fmt.Sprintf("repaired SQLite subscription schema type declarations for %d table(s)", len(updates)))
		return nil
	})
}

func ensureSubscriptionPlanTableSQLite() error {
	if !common.UsingSQLite {
		return nil
	}
	tableName := "subscription_plans"
	if !DB.Migrator().HasTable(tableName) {
		createSQL := `CREATE TABLE ` + "`" + tableName + "`" + ` (
` + "`id`" + ` integer,
` + "`title`" + ` varchar(128) NOT NULL,
` + "`subtitle`" + ` varchar(255) DEFAULT '',
` + "`price_amount`" + ` numeric NOT NULL,
` + "`currency`" + ` varchar(8) NOT NULL DEFAULT 'USD',
` + "`renewal_discount`" + ` numeric NOT NULL DEFAULT 1,
` + "`quarterly_discount`" + ` numeric NOT NULL DEFAULT 0.9,
` + "`duration_unit`" + ` varchar(16) NOT NULL DEFAULT 'month',
` + "`duration_value`" + ` integer NOT NULL DEFAULT 1,
` + "`custom_seconds`" + ` bigint NOT NULL DEFAULT 0,
` + "`enabled`" + ` numeric DEFAULT 1,
` + "`sort_order`" + ` integer DEFAULT 0,
` + "`stripe_price_id`" + ` varchar(128) DEFAULT '',
` + "`creem_product_id`" + ` varchar(128) DEFAULT '',
` + "`max_purchase_per_user`" + ` integer DEFAULT 0,
` + "`max_total_purchases`" + ` bigint DEFAULT 0,
` + "`current_sales_count`" + ` bigint DEFAULT 0,
` + "`upgrade_group`" + ` varchar(64) DEFAULT '',
` + "`total_amount`" + ` bigint NOT NULL DEFAULT 0,
` + "`quota_reset_period`" + ` varchar(16) DEFAULT 'never',
` + "`quota_reset_custom_seconds`" + ` bigint DEFAULT 0,
` + "`daily_refresh_enabled`" + ` integer DEFAULT 0,
` + "`daily_refresh_limit`" + ` integer DEFAULT 0,
` + "`daily_refresh_valid_days`" + ` integer DEFAULT 0,
` + "`daily_refresh_valid_from`" + ` bigint DEFAULT 0,
` + "`daily_refresh_valid_until`" + ` bigint DEFAULT 0,
` + "`daily_refresh_amount`" + ` bigint DEFAULT 0,
` + "`created_at`" + ` bigint,
` + "`updated_at`" + ` bigint,
PRIMARY KEY (` + "`id`" + `)
)`
		return DB.Exec(createSQL).Error
	}
	var cols []struct {
		Name string `gorm:"column:name"`
	}
	if err := DB.Raw("PRAGMA table_info(`" + tableName + "`)").Scan(&cols).Error; err != nil {
		return err
	}
	existing := make(map[string]struct{}, len(cols))
	for _, c := range cols {
		existing[c.Name] = struct{}{}
	}
	required := []sqliteColumnDef{
		{Name: "title", DDL: "`title` varchar(128) NOT NULL"},
		{Name: "subtitle", DDL: "`subtitle` varchar(255) DEFAULT ''"},
		{Name: "price_amount", DDL: "`price_amount` numeric NOT NULL"},
		{Name: "currency", DDL: "`currency` varchar(8) NOT NULL DEFAULT 'USD'"},
		{Name: "renewal_discount", DDL: "`renewal_discount` numeric NOT NULL DEFAULT 1"},
		{Name: "quarterly_discount", DDL: "`quarterly_discount` numeric NOT NULL DEFAULT 0.9"},
		{Name: "duration_unit", DDL: "`duration_unit` varchar(16) NOT NULL DEFAULT 'month'"},
		{Name: "duration_value", DDL: "`duration_value` integer NOT NULL DEFAULT 1"},
		{Name: "custom_seconds", DDL: "`custom_seconds` bigint NOT NULL DEFAULT 0"},
		{Name: "enabled", DDL: "`enabled` numeric DEFAULT 1"},
		{Name: "sort_order", DDL: "`sort_order` integer DEFAULT 0"},
		{Name: "stripe_price_id", DDL: "`stripe_price_id` varchar(128) DEFAULT ''"},
		{Name: "creem_product_id", DDL: "`creem_product_id` varchar(128) DEFAULT ''"},
		{Name: "max_purchase_per_user", DDL: "`max_purchase_per_user` integer DEFAULT 0"},
		{Name: "max_total_purchases", DDL: "`max_total_purchases` bigint DEFAULT 0"},
		{Name: "current_sales_count", DDL: "`current_sales_count` bigint DEFAULT 0"},
		{Name: "upgrade_group", DDL: "`upgrade_group` varchar(64) DEFAULT ''"},
		{Name: "total_amount", DDL: "`total_amount` bigint NOT NULL DEFAULT 0"},
		{Name: "quota_reset_period", DDL: "`quota_reset_period` varchar(16) DEFAULT 'never'"},
		{Name: "quota_reset_custom_seconds", DDL: "`quota_reset_custom_seconds` bigint DEFAULT 0"},
		{Name: "daily_refresh_enabled", DDL: "`daily_refresh_enabled` integer DEFAULT 0"},
		{Name: "daily_refresh_limit", DDL: "`daily_refresh_limit` integer DEFAULT 0"},
		{Name: "daily_refresh_valid_days", DDL: "`daily_refresh_valid_days` integer DEFAULT 0"},
		{Name: "daily_refresh_valid_from", DDL: "`daily_refresh_valid_from` bigint DEFAULT 0"},
		{Name: "daily_refresh_valid_until", DDL: "`daily_refresh_valid_until` bigint DEFAULT 0"},
		{Name: "daily_refresh_amount", DDL: "`daily_refresh_amount` bigint DEFAULT 0"},
		{Name: "created_at", DDL: "`created_at` bigint"},
		{Name: "updated_at", DDL: "`updated_at` bigint"},
	}
	for _, col := range required {
		if _, ok := existing[col.Name]; ok {
			continue
		}
		if err := DB.Exec("ALTER TABLE `" + tableName + "` ADD COLUMN " + col.DDL).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureSubscriptionOrderTableSQLite() error {
	if !common.UsingSQLite {
		return nil
	}
	tableName := "subscription_orders"
	if !DB.Migrator().HasTable(tableName) {
		createSQL := `CREATE TABLE ` + "`" + tableName + "`" + ` (
` + "`id`" + ` integer,
` + "`user_id`" + ` integer,
` + "`plan_id`" + ` integer,
` + "`money`" + ` real,
` + "`trade_no`" + ` varchar(255) UNIQUE,
` + "`payment_method`" + ` varchar(50),
` + "`status`" + ` text,
` + "`create_time`" + ` integer,
` + "`complete_time`" + ` integer,
` + "`provider_payload`" + ` text,
` + "`is_renewal`" + ` numeric DEFAULT false,
` + "`renewal_subscription_id`" + ` integer,
` + "`renewal_base_end_time`" + ` integer,
` + "`applied_discount`" + ` numeric NOT NULL DEFAULT 1,
` + "`billing_cycle`" + ` varchar(16) NOT NULL DEFAULT 'monthly',
` + "`duration_multiplier`" + ` integer NOT NULL DEFAULT 1,
PRIMARY KEY (` + "`id`" + `)
)`
		if err := DB.Exec(createSQL).Error; err != nil {
			return err
		}
	} else {
		var cols []struct {
			Name string `gorm:"column:name"`
		}
		if err := DB.Raw("PRAGMA table_info(`" + tableName + "`)").Scan(&cols).Error; err != nil {
			return err
		}
		existing := make(map[string]struct{}, len(cols))
		for _, c := range cols {
			existing[c.Name] = struct{}{}
		}
		required := []sqliteColumnDef{
			{Name: "user_id", DDL: "`user_id` integer"},
			{Name: "plan_id", DDL: "`plan_id` integer"},
			{Name: "money", DDL: "`money` real"},
			{Name: "trade_no", DDL: "`trade_no` varchar(255)"},
			{Name: "payment_method", DDL: "`payment_method` varchar(50)"},
			{Name: "status", DDL: "`status` text"},
			{Name: "create_time", DDL: "`create_time` integer"},
			{Name: "complete_time", DDL: "`complete_time` integer"},
			{Name: "provider_payload", DDL: "`provider_payload` text"},
			{Name: "is_renewal", DDL: "`is_renewal` numeric DEFAULT false"},
			{Name: "renewal_subscription_id", DDL: "`renewal_subscription_id` integer"},
			{Name: "renewal_base_end_time", DDL: "`renewal_base_end_time` integer"},
			{Name: "applied_discount", DDL: "`applied_discount` numeric NOT NULL DEFAULT 1"},
			{Name: "billing_cycle", DDL: "`billing_cycle` varchar(16) NOT NULL DEFAULT 'monthly'"},
			{Name: "duration_multiplier", DDL: "`duration_multiplier` integer NOT NULL DEFAULT 1"},
		}
		for _, col := range required {
			if _, ok := existing[col.Name]; ok {
				continue
			}
			if err := DB.Exec("ALTER TABLE `" + tableName + "` ADD COLUMN " + col.DDL).Error; err != nil {
				return err
			}
		}
	}
	indexes := []string{
		"CREATE UNIQUE INDEX IF NOT EXISTS `idx_subscription_orders_trade_no` ON `" + tableName + "`(`trade_no`)",
		"CREATE INDEX IF NOT EXISTS `idx_subscription_orders_user_id` ON `" + tableName + "`(`user_id`)",
		"CREATE INDEX IF NOT EXISTS `idx_subscription_orders_plan_id` ON `" + tableName + "`(`plan_id`)",
		"CREATE INDEX IF NOT EXISTS `idx_subscription_orders_is_renewal` ON `" + tableName + "`(`is_renewal`)",
		"CREATE INDEX IF NOT EXISTS `idx_subscription_orders_renewal_subscription_id` ON `" + tableName + "`(`renewal_subscription_id`)",
	}
	for _, stmt := range indexes {
		if err := DB.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

// migrateTokenModelLimitsToText migrates model_limits column from varchar(1024) to text
// This is safe to run multiple times - it checks the column type first
func migrateTokenModelLimitsToText() error {
	// SQLite uses type affinity, so TEXT and VARCHAR are effectively the same — no migration needed
	if common.UsingSQLite {
		return nil
	}

	tableName := "tokens"
	columnName := "model_limits"

	if !DB.Migrator().HasTable(tableName) {
		return nil
	}

	if !DB.Migrator().HasColumn(&Token{}, columnName) {
		return nil
	}

	var alterSQL string
	if common.UsingPostgreSQL {
		var dataType string
		if err := DB.Raw(`SELECT data_type FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`,
			tableName, columnName).Scan(&dataType).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
		} else if dataType == "text" {
			return nil
		}
		alterSQL = fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN %s TYPE text`, tableName, columnName)
	} else if common.UsingMySQL {
		var columnType string
		if err := DB.Raw(`SELECT COLUMN_TYPE FROM information_schema.columns
				WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`,
			tableName, columnName).Scan(&columnType).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
		} else if strings.ToLower(columnType) == "text" {
			return nil
		}
		alterSQL = fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s text", tableName, columnName)
	} else {
		return nil
	}

	if alterSQL != "" {
		if err := DB.Exec(alterSQL).Error; err != nil {
			return fmt.Errorf("failed to migrate %s.%s to text: %w", tableName, columnName, err)
		}
		common.SysLog(fmt.Sprintf("Successfully migrated %s.%s to text", tableName, columnName))
	}
	return nil
}

// migrateSubscriptionPlanPriceAmount migrates price_amount column from float/double to decimal(10,6)
// This is safe to run multiple times - it checks the column type first
func migrateSubscriptionPlanPriceAmount() {
	// SQLite doesn't support ALTER COLUMN, and its type affinity handles this automatically
	// Skip early to avoid GORM parsing the existing table DDL which may cause issues
	if common.UsingSQLite {
		return
	}

	tableName := "subscription_plans"
	columnName := "price_amount"

	// Check if table exists first
	if !DB.Migrator().HasTable(tableName) {
		return
	}

	// Check if column exists
	if !DB.Migrator().HasColumn(&SubscriptionPlan{}, columnName) {
		return
	}

	var alterSQL string
	if common.UsingPostgreSQL {
		// PostgreSQL: Check if already decimal/numeric
		var dataType string
		if err := DB.Raw(`SELECT data_type FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`,
			tableName, columnName).Scan(&dataType).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
		} else if dataType == "numeric" {
			return // Already decimal/numeric
		}
		alterSQL = fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN %s TYPE decimal(10,6) USING %s::decimal(10,6)`,
			tableName, columnName, columnName)
	} else if common.UsingMySQL {
		// MySQL: Check if already decimal
		var columnType string
		if err := DB.Raw(`SELECT COLUMN_TYPE FROM information_schema.columns
				WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`,
			tableName, columnName).Scan(&columnType).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
		} else if strings.HasPrefix(strings.ToLower(columnType), "decimal") {
			return // Already decimal
		}
		alterSQL = fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s decimal(10,6) NOT NULL DEFAULT 0",
			tableName, columnName)
	} else {
		return
	}

	if alterSQL != "" {
		if err := DB.Exec(alterSQL).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to migrate %s.%s to decimal: %v", tableName, columnName, err))
		} else {
			common.SysLog(fmt.Sprintf("Successfully migrated %s.%s to decimal(10,6)", tableName, columnName))
		}
	}
}

func closeDB(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	err = sqlDB.Close()
	return err
}

func CloseDB() error {
	if LOG_DB != DB {
		err := closeDB(LOG_DB)
		if err != nil {
			return err
		}
	}
	return closeDB(DB)
}

// checkMySQLChineseSupport ensures the MySQL connection and current schema
// default charset/collation can store Chinese characters. It allows common
// Chinese-capable charsets (utf8mb4, utf8, gbk, big5, gb18030) and panics otherwise.
func checkMySQLChineseSupport(db *gorm.DB) error {
	// 仅检测：当前库默认字符集/排序规则 + 各表的排序规则（隐含字符集）

	// Read current schema defaults
	var schemaCharset, schemaCollation string
	err := db.Raw("SELECT DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = DATABASE()").Row().Scan(&schemaCharset, &schemaCollation)
	if err != nil {
		return fmt.Errorf("读取当前库默认字符集/排序规则失败 / Failed to read schema default charset/collation: %v", err)
	}

	toLower := func(s string) string { return strings.ToLower(s) }
	// Allowed charsets that can store Chinese text
	allowedCharsets := map[string]string{
		"utf8mb4": "utf8mb4_",
		"utf8":    "utf8_",
		"gbk":     "gbk_",
		"big5":    "big5_",
		"gb18030": "gb18030_",
	}
	isChineseCapable := func(cs, cl string) bool {
		csLower := toLower(cs)
		clLower := toLower(cl)
		if prefix, ok := allowedCharsets[csLower]; ok {
			if clLower == "" {
				return true
			}
			return strings.HasPrefix(clLower, prefix)
		}
		// 如果仅提供了排序规则，尝试按排序规则前缀判断
		for _, prefix := range allowedCharsets {
			if strings.HasPrefix(clLower, prefix) {
				return true
			}
		}
		return false
	}

	// 1) 当前库默认值必须支持中文
	if !isChineseCapable(schemaCharset, schemaCollation) {
		return fmt.Errorf("当前库默认字符集/排序规则不支持中文：schema(%s/%s)。请将库设置为 utf8mb4/utf8/gbk/big5/gb18030 / Schema default charset/collation is not Chinese-capable: schema(%s/%s). Please set to utf8mb4/utf8/gbk/big5/gb18030",
			schemaCharset, schemaCollation, schemaCharset, schemaCollation)
	}

	// 2) 所有物理表的排序规则（隐含字符集）必须支持中文
	type tableInfo struct {
		Name      string
		Collation *string
	}
	var tables []tableInfo
	if err := db.Raw("SELECT TABLE_NAME, TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE'").Scan(&tables).Error; err != nil {
		return fmt.Errorf("读取表排序规则失败 / Failed to read table collations: %v", err)
	}

	var badTables []string
	for _, t := range tables {
		// NULL 或空表示继承库默认设置，已在上面校验库默认，视为通过
		if t.Collation == nil || *t.Collation == "" {
			continue
		}
		cl := *t.Collation
		// 仅凭排序规则判断是否中文可用
		ok := false
		lower := strings.ToLower(cl)
		for _, prefix := range allowedCharsets {
			if strings.HasPrefix(lower, prefix) {
				ok = true
				break
			}
		}
		if !ok {
			badTables = append(badTables, fmt.Sprintf("%s(%s)", t.Name, cl))
		}
	}

	if len(badTables) > 0 {
		// 限制输出数量以避免日志过长
		maxShow := 20
		shown := badTables
		if len(shown) > maxShow {
			shown = shown[:maxShow]
		}
		return fmt.Errorf(
			"存在不支持中文的表，请修复其排序规则/字符集。示例（最多展示 %d 项）：%v / Found tables not Chinese-capable. Please fix their collation/charset. Examples (showing up to %d): %v",
			maxShow, shown, maxShow, shown,
		)
	}
	return nil
}

var (
	lastPingTime time.Time
	pingMutex    sync.Mutex
)

func PingDB() error {
	pingMutex.Lock()
	defer pingMutex.Unlock()

	if time.Since(lastPingTime) < time.Second*10 {
		return nil
	}

	sqlDB, err := DB.DB()
	if err != nil {
		log.Printf("Error getting sql.DB from GORM: %v", err)
		return err
	}

	err = sqlDB.Ping()
	if err != nil {
		log.Printf("Error pinging DB: %v", err)
		return err
	}

	lastPingTime = time.Now()
	common.SysLog("Database pinged successfully")
	return nil
}
