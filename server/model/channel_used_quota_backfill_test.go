package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// legacyChannel writes rows the way code before used_quota_global existed did.
type legacyChannel struct {
	Id        int    `gorm:"primaryKey"`
	Key       string `gorm:"not null"`
	UsedQuota int64  `gorm:"bigint;default:0"`
}

func (legacyChannel) TableName() string { return "channels" }

func setupChannelUsedQuotaTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	previousBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	previousDB, previousLogDB := DB, LOG_DB
	DB, LOG_DB = db, db
	t.Cleanup(func() {
		common.BatchUpdateEnabled = previousBatch
		DB, LOG_DB = previousDB, previousLogDB
		pendingChannelUsedQuotaGlobalBackfill = false
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestUpdateChannelUsedQuotaRoutesByMarket(t *testing.T) {
	db := setupChannelUsedQuotaTestDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}))
	require.NoError(t, db.Create(&Channel{Id: 7, Name: "mixed"}).Error)

	UpdateChannelUsedQuota(7, WalletMarketDomestic, 100)
	UpdateChannelUsedQuota(7, "", 20) // legacy callers without a market are domestic
	UpdateChannelUsedQuota(7, WalletMarketGlobal, 5)

	var channel Channel
	require.NoError(t, db.First(&channel, 7).Error)
	require.Equal(t, int64(120), channel.UsedQuota)
	require.Equal(t, int64(5), channel.UsedQuotaGlobal)
}

func TestBackfillChannelUsedQuotaGlobalMovesHistoricalGlobalSpend(t *testing.T) {
	db := setupChannelUsedQuotaTestDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Log{}))
	// Turn the schema back into the pre-feature shape: every other column
	// present, used_quota_global absent.
	require.NoError(t, db.Migrator().DropColumn(&Channel{}, "UsedQuotaGlobal"))
	require.NoError(t, db.Create(&legacyChannel{Id: 1, UsedQuota: 1000}).Error)
	require.NoError(t, db.Create(&legacyChannel{Id: 2, UsedQuota: 50}).Error)
	require.NoError(t, db.Create(&legacyChannel{Id: 3, UsedQuota: 300}).Error)
	logs := []Log{
		{ChannelId: 1, Type: LogTypeConsume, Market: WalletMarketGlobal, Quota: 400},
		{ChannelId: 1, Type: LogTypeConsume, Market: WalletMarketGlobal, Quota: 100},
		{ChannelId: 1, Type: LogTypeConsume, Market: WalletMarketDomestic, Quota: 999},
		{ChannelId: 1, Type: LogTypeError, Market: WalletMarketGlobal, Quota: 77},
		// Logs may outlive a counter reset: never push used_quota below zero.
		{ChannelId: 2, Type: LogTypeConsume, Market: WalletMarketGlobal, Quota: 80},
	}
	for i := range logs {
		require.NoError(t, db.Create(&logs[i]).Error)
	}

	// Simulate startup on an existing database: detect before AutoMigrate adds
	// the column, then run the backfill once the log DB is ready.
	detectChannelUsedQuotaGlobalBackfill()
	require.True(t, pendingChannelUsedQuotaGlobalBackfill)
	require.NoError(t, db.AutoMigrate(&Channel{}))
	require.NoError(t, BackfillChannelUsedQuotaGlobal())

	var channels []Channel
	require.NoError(t, db.Order("id").Find(&channels).Error)
	require.Len(t, channels, 3)
	require.Equal(t, int64(500), channels[0].UsedQuota, "domestic share stays")
	require.Equal(t, int64(500), channels[0].UsedQuotaGlobal)
	require.Equal(t, int64(0), channels[1].UsedQuota)
	require.Equal(t, int64(80), channels[1].UsedQuotaGlobal)
	require.Equal(t, int64(300), channels[2].UsedQuota, "channels without global logs are untouched")
	require.Equal(t, int64(0), channels[2].UsedQuotaGlobal)

	// A second startup must not move anything again.
	detectChannelUsedQuotaGlobalBackfill()
	require.False(t, pendingChannelUsedQuotaGlobalBackfill)
	require.NoError(t, BackfillChannelUsedQuotaGlobal())
	var again Channel
	require.NoError(t, db.First(&again, 1).Error)
	require.Equal(t, int64(500), again.UsedQuota)
	require.Equal(t, int64(500), again.UsedQuotaGlobal)
}
