package model

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The explicit JOURNEY_* DSNs must point to disposable fixture databases. This
// suite migrates the journey tables and each scenario cleans its fixture rows.
// Do not call Parallel: DB and the dialect configuration are package globals.
func TestJourneyV1ExternalDialects(t *testing.T) {
	// MySQL fixture database must use utf8mb4, matching the application schema.
	scenarios := []struct {
		name string
		run  func(*testing.T)
	}{
		{"RegistrationWithoutBrowserEventsStaysInDenominator", TestJourneyV1RegistrationWithoutBrowserEventsStaysInDenominator},
		{"AuthenticatedBuyerWithoutRegistrationAttribution", TestJourneyV1AcceptanceAuthenticatedBuyerWithoutRegistrationAttribution},
		{"MarketScopedPaymentFacts", TestJourneyV1AcceptanceMarketScopedPaymentFacts},
		{"SharedBrowserNeverReassignsAccountHistory", TestJourneyV1AcceptanceSharedBrowserNeverReassignsAccountHistory},
		{"AccountDedupAcrossBrowsersAndInternalFilter", TestJourneyV1AcceptanceAccountDedupAcrossBrowsersAndInternalFilter},
		{"OrderedActivationAndMatureObservationWindow", TestJourneyV1AcceptanceOrderedActivationAndMatureObservationWindow},
		{"PaymentIsFirstOrderedRealPayment", TestJourneyV1AcceptancePaymentIsFirstOrderedRealPayment},
		{"D1D7WebAndUsageAreSeparateAndUseLocalDay", TestJourneyV1AcceptanceD1D7WebAndUsageAreSeparateAndUseLocalDay},
		{"TimelinePaginationKeepsAllEventsAndTail", TestJourneyV1AcceptanceTimelinePaginationKeepsAllEventsAndTail},
		{"TimelineUsesOccurrenceBeforeNetworkArrival", TestJourneyV1AcceptanceTimelineUsesOccurrenceBeforeNetworkArrival},
		{"DropoffUsesSameMatureOrderedCohort", TestJourneyV1AcceptanceDropoffUsesSameMatureOrderedCohort},
		{"VisitCohortStartsAtWebActivityNotEarlierAPIUse", TestJourneyV1AcceptanceVisitCohortStartsAtWebActivityNotEarlierAPIUse},
		{"PriorSuccessfulUseIsNotForgottenByDateFilter", TestJourneyV1AcceptancePriorSuccessfulUseIsNotForgottenByDateFilter},
		{"CheckoutServerProjectionJoinsThePaidOrder", TestJourneyV1AcceptanceCheckoutServerProjectionJoinsThePaidOrder},
		{"SameMillisecondCrossSessionOrderIsTransitive", TestJourneyV1AcceptanceSameMillisecondCrossSessionOrderIsTransitive},
		{"LateBillingClickUsesOccurrenceForCheckoutOrder", TestJourneyV1AcceptanceLateBillingClickUsesOccurrenceForCheckoutOrder},
		{"LateWebActivityUsesOccurrenceForLocalRetentionDay", TestJourneyV1AcceptanceLateWebActivityUsesOccurrenceForLocalRetentionDay},
		{"CheckoutRetryCanCompleteWithItsOwnPaidOrder", TestJourneyV1AcceptanceCheckoutRetryCanCompleteWithItsOwnPaidOrder},
		{"SuccessfulAPIUseIsLastActionWithoutWebRetention", TestJourneyV1AcceptanceSuccessfulAPIUseIsLastActionWithoutWebRetention},
		{"VisitorDropoffDeduplicatesAccountAndKeepsFollowupTimeline", TestJourneyV1AcceptanceVisitorDropoffDeduplicatesAccountAndKeepsFollowupTimeline},
	}
	for _, dialect := range []struct {
		name, env string
		open      func(string) gorm.Dialector
	}{
		{"postgres", "JOURNEY_POSTGRES_DSN", func(dsn string) gorm.Dialector { return postgres.Open(dsn) }},
		{"mysql", "JOURNEY_MYSQL_DSN", func(dsn string) gorm.Dialector { return mysql.Open(dsn) }},
	} {
		t.Run(dialect.name, func(t *testing.T) {
			dsn := strings.TrimSpace(os.Getenv(dialect.env))
			if dsn == "" {
				t.Skipf("%s is not set; isolated dialect fixture unavailable", dialect.env)
			}
			db, err := gorm.Open(dialect.open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(2)
			oldDB, oldLogDB := DB, LOG_DB
			oldSQLite, oldMySQL, oldPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
			oldRedis := common.RedisEnabled
			oldGroup, oldKey, oldTrue, oldFalse := commonGroupCol, commonKeyCol, commonTrueVal, commonFalseVal
			oldLogGroup, oldLogKey := logGroupCol, logKeyCol
			DB, LOG_DB = db, db
			common.UsingSQLite = false
			common.UsingMySQL = dialect.name == "mysql"
			common.UsingPostgreSQL = dialect.name == "postgres"
			common.RedisEnabled = false
			if common.UsingPostgreSQL {
				commonGroupCol, commonKeyCol, commonTrueVal, commonFalseVal = `"group"`, `"key"`, "true", "false"
			} else {
				commonGroupCol, commonKeyCol, commonTrueVal, commonFalseVal = "`group`", "`key`", "1", "0"
			}
			logGroupCol, logKeyCol = commonGroupCol, commonKeyCol
			t.Cleanup(func() {
				DB, LOG_DB = oldDB, oldLogDB
				common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = oldSQLite, oldMySQL, oldPostgres
				common.RedisEnabled = oldRedis
				commonGroupCol, commonKeyCol, commonTrueVal, commonFalseVal = oldGroup, oldKey, oldTrue, oldFalse
				logGroupCol, logKeyCol = oldLogGroup, oldLogKey
				_ = sqlDB.Close()
			})
			models := []interface{}{&User{}, &AnalyticsEvent{}, &AnalyticsUserAttribution{}, &TopUp{}, &PaymentTransaction{}, &SubscriptionOrder{}}
			require.NoError(t, db.AutoMigrate(models...))
			require.NoError(t, db.AutoMigrate(models...), "additive journey migration must also be safe on an existing schema")
			for _, scenario := range scenarios {
				t.Run(scenario.name, scenario.run)
			}
		})
	}
}
