package model

import (
	"testing"
)

func TestQuotaDataKeepsMarketsInSeparateBuckets(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	if err := db.AutoMigrate(&QuotaData{}); err != nil {
		t.Fatalf("failed to migrate quota_data: %v", err)
	}
	CacheQuotaData = make(map[string]*QuotaData)

	LogQuotaData(7, "alice", "gpt-5.5", 100, 3600*10+5, 30, "")
	LogQuotaData(7, "alice", "gpt-5.5", 50, 3600*10+9, 10, "domestic")
	LogQuotaData(8, "bob", "gpt-5.5", 20, 3600*10+1, 5, BusinessMarketGlobal)
	SaveQuotaDataCache()
	// A second flush must add to the existing market-specific rows.
	LogQuotaData(8, "bob", "gpt-5.5", 5, 3600*10+2, 1, BusinessMarketGlobal)
	SaveQuotaDataCache()

	rows, err := GetAllQuotaDates(0, 3600*11, "")
	if err != nil {
		t.Fatalf("failed to read quota data: %v", err)
	}
	got := map[string]int{}
	for _, row := range rows {
		got[row.Market] += row.Quota
	}
	if got[QuotaDataMarketDomestic] != 150 || got[BusinessMarketGlobal] != 25 {
		t.Fatalf("expected domestic=150 global=25, got %+v", got)
	}
}

func TestBackfillQuotaDataMarketTagsBucketsFromLogs(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	if err := db.AutoMigrate(&QuotaData{}, &Option{}); err != nil {
		t.Fatalf("failed to migrate: %v", err)
	}
	logs := []Log{
		{UserId: 8, CreatedAt: 3600*10 + 7, Type: LogTypeConsume, ModelName: "claude-opus-5", Quota: 40, Market: BusinessMarketGlobal},
		{UserId: 7, CreatedAt: 3600*10 + 7, Type: LogTypeConsume, ModelName: "claude-opus-5", Quota: 40, Market: "domestic"},
	}
	if err := db.Create(&logs).Error; err != nil {
		t.Fatalf("failed to seed logs: %v", err)
	}
	buckets := []QuotaData{
		{UserID: 8, Username: "bob", ModelName: "claude-opus-5", CreatedAt: 3600 * 10, Count: 1, Quota: 40},
		{UserID: 7, Username: "alice", ModelName: "claude-opus-5", CreatedAt: 3600 * 10, Count: 1, Quota: 40},
	}
	if err := db.Create(&buckets).Error; err != nil {
		t.Fatalf("failed to seed quota data: %v", err)
	}

	if err := BackfillQuotaDataMarket(); err != nil {
		t.Fatalf("backfill failed: %v", err)
	}
	var tagged []QuotaData
	if err := db.Order("user_id").Find(&tagged).Error; err != nil {
		t.Fatalf("failed to read quota data: %v", err)
	}
	if len(tagged) != 2 || tagged[0].Market != QuotaDataMarketDomestic || tagged[1].Market != BusinessMarketGlobal {
		t.Fatalf("unexpected markets after backfill: %+v", tagged)
	}

	// Running again is a no-op guarded by the option flag.
	if err := db.Model(&QuotaData{}).Where("user_id = ?", 8).Update("market", QuotaDataMarketDomestic).Error; err != nil {
		t.Fatalf("failed to reset marker: %v", err)
	}
	if err := BackfillQuotaDataMarket(); err != nil {
		t.Fatalf("second backfill failed: %v", err)
	}
	var again QuotaData
	if err := db.Where("user_id = ?", 8).First(&again).Error; err != nil {
		t.Fatalf("failed to reread: %v", err)
	}
	if again.Market != QuotaDataMarketDomestic {
		t.Fatalf("backfill must not run twice, got %s", again.Market)
	}
}

func TestQuotaDataAdminQueriesFilterByMarket(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	if err := db.AutoMigrate(&QuotaData{}); err != nil {
		t.Fatalf("failed to migrate quota_data: %v", err)
	}
	CacheQuotaData = make(map[string]*QuotaData)

	LogQuotaData(7, "alice", "gpt-5.5", 100, 3600*10+5, 30, "domestic")
	LogQuotaData(8, "bob", "claude-opus-5", 200, 3600*10+9, 40, BusinessMarketGlobal)
	LogQuotaData(9, "carol", "seedance-2.5", 300, 3600*10+12, 50, WalletMarketEnterprise)
	SaveQuotaDataCache()

	entModels, err := GetAllQuotaDates(0, 3600*11, "", WalletMarketEnterprise)
	if err != nil {
		t.Fatalf("GetAllQuotaDates enterprise failed: %v", err)
	}
	if len(entModels) != 1 || entModels[0].ModelName != "seedance-2.5" || entModels[0].Quota != 300 {
		t.Fatalf("expected only enterprise model bucket, got %+v", entModels)
	}

	entUsers, err := GetQuotaDataGroupByUser(0, 3600*11, WalletMarketEnterprise)
	if err != nil {
		t.Fatalf("GetQuotaDataGroupByUser enterprise failed: %v", err)
	}
	if len(entUsers) != 1 || entUsers[0].Username != "carol" || entUsers[0].Quota != 300 {
		t.Fatalf("expected only enterprise user bucket, got %+v", entUsers)
	}

	aliceInEnt, err := GetAllQuotaDates(0, 3600*11, "alice", WalletMarketEnterprise)
	if err != nil {
		t.Fatalf("GetAllQuotaDates by username enterprise failed: %v", err)
	}
	if len(aliceInEnt) != 0 {
		t.Fatalf("expected domestic user excluded from enterprise filter, got %+v", aliceInEnt)
	}
}
