package model

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
)

// quotaDataMarketBackfillOptionKey marks that historical quota_data buckets
// have been tagged with the market recorded on their source logs. Rows written
// before the column existed all carry the default 'domestic'.
const quotaDataMarketBackfillOptionKey = "QuotaDataMarketBackfillDone"

type quotaDataMarketBucket struct {
	UserId    int
	ModelName string
	Bucket    int64
}

// BackfillQuotaDataMarket tags existing dashboard buckets whose usage came
// from the global market. It is idempotent and only runs once per deployment.
func BackfillQuotaDataMarket() error {
	if DB == nil || LOG_DB == nil {
		return nil
	}
	var done Option
	if err := DB.Where("key = ?", quotaDataMarketBackfillOptionKey).First(&done).Error; err == nil && done.Value == "true" {
		return nil
	}
	changed, err := backfillQuotaDataMarketFromLogs(BusinessMarketGlobal)
	if err != nil {
		return err
	}
	common.SysLog(fmt.Sprintf("quota_data market backfill tagged %d buckets as %s", changed, BusinessMarketGlobal))
	return DB.Save(&Option{Key: quotaDataMarketBackfillOptionKey, Value: "true"}).Error
}

func backfillQuotaDataMarketFromLogs(market string) (int64, error) {
	// Hour buckets are stored as created_at - created_at % 3600; the integer
	// arithmetic below is valid on SQLite, MySQL and PostgreSQL.
	var buckets []quotaDataMarketBucket
	err := LOG_DB.Table("logs").
		Select("user_id, model_name, (created_at - (created_at % 3600)) as bucket").
		Where("type = ? AND market = ?", LogTypeConsume, market).
		Group("user_id, model_name, (created_at - (created_at % 3600))").
		Scan(&buckets).Error
	if err != nil {
		return 0, err
	}
	var changed int64
	for _, bucket := range buckets {
		result := DB.Table("quota_data").
			Where("user_id = ? AND model_name = ? AND created_at = ? AND market = ?",
				bucket.UserId, bucket.ModelName, bucket.Bucket, QuotaDataMarketDomestic).
			Update("market", market)
		if result.Error != nil {
			return changed, result.Error
		}
		changed += result.RowsAffected
	}
	return changed, nil
}
