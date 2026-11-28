package model

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Set by migrateDB when the channels table predates used_quota_global, so the
// historical global (USD) consumption still mixed into used_quota can be moved
// once the log database is ready.
var pendingChannelUsedQuotaGlobalBackfill bool

func detectChannelUsedQuotaGlobalBackfill() {
	migrator := DB.Migrator()
	pendingChannelUsedQuotaGlobalBackfill = migrator.HasTable(&Channel{}) &&
		!migrator.HasColumn(&Channel{}, "UsedQuotaGlobal")
}

type channelMarketQuotaRow struct {
	ChannelId int
	Quota     int64
}

// BackfillChannelUsedQuotaGlobal moves the global-market share of each
// channel's historical consumption from used_quota into used_quota_global,
// using consume logs as the source of truth. It runs at most once per
// database: only right after the column is created.
func BackfillChannelUsedQuotaGlobal() error {
	if !pendingChannelUsedQuotaGlobalBackfill || LOG_DB == nil {
		return nil
	}
	pendingChannelUsedQuotaGlobalBackfill = false

	var rows []channelMarketQuotaRow
	err := LOG_DB.Model(&Log{}).
		Select("channel_id, SUM(quota) AS quota").
		Where("type = ? AND market = ?", LogTypeConsume, WalletMarketGlobal).
		Group("channel_id").
		Scan(&rows).Error
	if err != nil {
		return fmt.Errorf("backfill channel used_quota_global: read logs: %w", err)
	}
	moved := 0
	for _, row := range rows {
		if row.ChannelId <= 0 || row.Quota <= 0 {
			continue
		}
		// Never drive used_quota negative if logs were pruned or the counter
		// was reset after some of these requests were recorded.
		err := DB.Model(&Channel{}).Where("id = ?", row.ChannelId).Updates(map[string]interface{}{
			"used_quota_global": gorm.Expr("used_quota_global + ?", row.Quota),
			"used_quota":        gorm.Expr("CASE WHEN used_quota >= ? THEN used_quota - ? ELSE 0 END", row.Quota, row.Quota),
		}).Error
		if err != nil {
			return fmt.Errorf("backfill channel used_quota_global: channel %d: %w", row.ChannelId, err)
		}
		moved++
	}
	common.SysLog(fmt.Sprintf("channel used_quota_global backfilled from consume logs: channels=%d", moved))
	return nil
}
