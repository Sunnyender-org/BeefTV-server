package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestConfigureSQLConnPoolDefaultsAndEnvOverrides(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()

	require.Equal(t, 1800, defaultSQLMaxLifetime)
	require.Equal(t, 300, defaultSQLMaxIdleTime)

	t.Setenv("SQL_MAX_OPEN_CONNS", "42")
	t.Setenv("SQL_MAX_IDLE_CONNS", "16")
	t.Setenv("SQL_MAX_LIFETIME", "1800")
	t.Setenv("SQL_MAX_IDLE_TIME", "300")

	configureSQLConnPool(sqlDB)
	require.Equal(t, 42, sqlDB.Stats().MaxOpenConnections)
}
