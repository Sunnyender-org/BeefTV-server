package model

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestSumUsedQuotaNetsRefundsAndKeepsMarketsSeparate(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	now := time.Now().Unix()
	rows := []Log{
		{Type: LogTypeConsume, Quota: 2966862, UserId: 2, ChannelId: 343, Market: "domestic", CreatedAt: now},
		{Type: LogTypeRefund, Quota: 1674497, UserId: 2, ChannelId: 343, Market: "domestic", CreatedAt: now},
		{Type: LogTypeConsume, Quota: 100, UserId: 2, ChannelId: 343, Market: "global", CreatedAt: now},
		{Type: LogTypeRefund, Quota: 30, UserId: 2, ChannelId: 343, Market: "global", CreatedAt: now},
	}
	require.NoError(t, db.Create(&rows).Error)
	all, err := SumUsedQuota(0, 0, 0, "", "", "", 343, "")
	require.NoError(t, err)
	require.Equal(t, 1292365+70, all.Quota)
	require.Equal(t, 70, all.UsdQuota)
	require.Equal(t, 2, all.Rpm)
	cn, err := SumUsedQuota(0, 0, 0, "", "", "", 343, "", "domestic")
	require.NoError(t, err)
	require.Equal(t, 1292365, cn.Quota)
	require.Zero(t, cn.UsdQuota)
}

func TestTaskQuotaAdjustmentKeepsOriginalHourAndRequestCount(t *testing.T) {
	CacheQuotaDataLock.Lock()
	previous := CacheQuotaData
	CacheQuotaData = make(map[string]*QuotaData)
	CacheQuotaDataLock.Unlock()
	t.Cleanup(func() { CacheQuotaDataLock.Lock(); CacheQuotaData = previous; CacheQuotaDataLock.Unlock() })
	LogQuotaData(2, "test", "mini", 2966862, 1788920331, 0, "domestic")
	LogTaskQuotaAdjustment(2, "test", "mini", -1674497, 1788920331, "domestic")
	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	require.Len(t, CacheQuotaData, 1)
	for _, row := range CacheQuotaData {
		require.Equal(t, 1292365, row.Quota)
		require.Equal(t, 1, row.Count)
		require.Equal(t, int64(1788920331-1788920331%3600), row.CreatedAt)
	}
}
