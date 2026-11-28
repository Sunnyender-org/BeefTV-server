package model

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestRiskControlTablesMigrateOnPostgreSQL(t *testing.T) {
	dsn := os.Getenv("RISK_CONTROL_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("RISK_CONTROL_TEST_POSTGRES_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	requireRiskControlTablesMigrate(t, db)
}

func TestRiskControlTablesMigrateOnMySQL(t *testing.T) {
	dsn := os.Getenv("RISK_CONTROL_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("RISK_CONTROL_TEST_MYSQL_DSN not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	requireRiskControlTablesMigrate(t, db)
}

func requireRiskControlTablesMigrate(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&RiskIdentityMapping{}, &RiskEvent{}, &RiskUserState{}, &RiskProviderState{}, &RiskNotificationClaim{}, &RiskReviewItem{}))
	require.True(t, db.Migrator().HasTable(&RiskIdentityMapping{}))
	require.True(t, db.Migrator().HasTable(&RiskEvent{}))
	require.True(t, db.Migrator().HasTable(&RiskUserState{}))
	require.True(t, db.Migrator().HasTable(&RiskProviderState{}))
	require.True(t, db.Migrator().HasTable(&RiskNotificationClaim{}))
	require.True(t, db.Migrator().HasTable(&RiskReviewItem{}))
}
