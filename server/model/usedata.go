package model

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// QuotaData 柱状图数据
type QuotaData struct {
	Id        int    `json:"id"`
	UserID    int    `json:"user_id" gorm:"index"`
	Username  string `json:"username" gorm:"index:idx_qdt_model_user_name,priority:2;size:64;default:''"`
	ModelName string `json:"model_name" gorm:"index:idx_qdt_model_user_name,priority:1;size:64;default:''"`
	CreatedAt int64  `json:"created_at" gorm:"bigint;index:idx_qdt_created_at,priority:2"`
	TokenUsed int    `json:"token_used" gorm:"default:0"`
	Count     int    `json:"count" gorm:"default:0"`
	Quota     int    `json:"quota" gorm:"default:0"`
	// Market separates USD-denominated global usage from domestic usage so the
	// dashboard can total each currency on its own.
	Market string `json:"market" gorm:"type:varchar(16);index;default:'domestic'"`
}

const QuotaDataMarketDomestic = "domestic"

func normalizeQuotaDataMarket(market string) string {
	if strings.TrimSpace(market) == "" {
		return QuotaDataMarketDomestic
	}
	return market
}

// OnlineTaskQuotaProjection is the durable exactly-once inbox for projecting
// a settled online-task ledger into QuotaData. It lives in the primary DB with
// both the billing ledger and QuotaData, so projection + ledger acknowledgement
// can commit atomically even when LOG_DB is a separate database.
type OnlineTaskQuotaProjection struct {
	ID        int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	TaskID    string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:idx_online_task_quota_projection_task"`
	CreatedAt int64  `json:"-" gorm:"bigint;not null"`
}

type OnlineTaskQuotaProjectionParams struct {
	TaskID    string
	UserID    int
	Username  string
	ModelName string
	Quota     int
	CreatedAt int64
	TokenUsed int
	Market    string
}

func ProjectOnlineTaskQuotaDataOnceWithDB(tx *gorm.DB, params OnlineTaskQuotaProjectionParams) (bool, error) {
	if tx == nil || strings.TrimSpace(params.TaskID) == "" || params.UserID <= 0 {
		return false, errors.New("invalid online task quota projection")
	}
	params.TaskID = strings.TrimSpace(params.TaskID)
	params.CreatedAt -= params.CreatedAt % 3600
	params.Market = normalizeQuotaDataMarket(params.Market)
	var existingProjection OnlineTaskQuotaProjection
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", params.TaskID).First(&existingProjection).Error
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	if err := tx.Create(&OnlineTaskQuotaProjection{TaskID: params.TaskID, CreatedAt: params.CreatedAt}).Error; err != nil {
		return false, err
	}

	var bucket QuotaData
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND username = ? AND model_name = ? AND created_at = ? AND market = ?",
			params.UserID, params.Username, params.ModelName, params.CreatedAt, params.Market).
		Order("id ASC").First(&bucket).Error
	switch {
	case err == nil:
		if err := tx.Model(&QuotaData{}).Where("id = ?", bucket.Id).Updates(map[string]interface{}{
			"count":      gorm.Expr("count + ?", 1),
			"quota":      gorm.Expr("quota + ?", params.Quota),
			"token_used": gorm.Expr("token_used + ?", params.TokenUsed),
		}).Error; err != nil {
			return false, err
		}
	case errors.Is(err, gorm.ErrRecordNotFound):
		if err := tx.Create(&QuotaData{
			UserID: params.UserID, Username: params.Username, ModelName: params.ModelName,
			CreatedAt: params.CreatedAt, Count: 1, Quota: params.Quota, TokenUsed: params.TokenUsed, Market: params.Market,
		}).Error; err != nil {
			return false, err
		}
	default:
		return false, err
	}
	return true, nil
}

// VideoQuotaProjection is the durable exactly-once inbox for projecting one
// video journal row into QuotaData. Logs may live in LOG_DB; this row lives
// with QuotaData in the primary DB so recovery can fill a missed dashboard
// bucket after the log insert already won.
type VideoQuotaProjection struct {
	ID         int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	BillingKey string `json:"-" gorm:"type:varchar(96);not null;uniqueIndex:idx_video_quota_projection_key"`
	CreatedAt  int64  `json:"-" gorm:"bigint;not null"`
}

type VideoQuotaProjectionParams struct {
	BillingKey string
	UserID     int
	Username   string
	ModelName  string
	Quota      int
	Count      int
	CreatedAt  int64
	Market     string
}

func isUniqueIndexError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate")
}

func ProjectVideoQuotaDataOnce(params VideoQuotaProjectionParams) (bool, error) {
	if DB == nil || strings.TrimSpace(params.BillingKey) == "" || params.UserID <= 0 {
		return false, errors.New("invalid video quota projection")
	}
	params.BillingKey = strings.TrimSpace(params.BillingKey)
	if len(params.BillingKey) > 96 {
		return false, errors.New("invalid video quota projection")
	}
	params.CreatedAt -= params.CreatedAt % 3600
	params.Market = normalizeQuotaDataMarket(params.Market)
	applied := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing VideoQuotaProjection
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("billing_key = ?", params.BillingKey).First(&existing).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Create(&VideoQuotaProjection{BillingKey: params.BillingKey, CreatedAt: params.CreatedAt}).Error; err != nil {
			if isUniqueIndexError(err) {
				return nil
			}
			return err
		}
		var bucket QuotaData
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND username = ? AND model_name = ? AND created_at = ? AND market = ?",
				params.UserID, params.Username, params.ModelName, params.CreatedAt, params.Market).
			Order("id ASC").First(&bucket).Error
		switch {
		case err == nil:
			if err := tx.Model(&QuotaData{}).Where("id = ?", bucket.Id).Updates(map[string]interface{}{
				"count": gorm.Expr("count + ?", params.Count),
				"quota": gorm.Expr("quota + ?", params.Quota),
			}).Error; err != nil {
				return err
			}
		case errors.Is(err, gorm.ErrRecordNotFound):
			if err := tx.Create(&QuotaData{
				UserID: params.UserID, Username: params.Username, ModelName: params.ModelName,
				CreatedAt: params.CreatedAt, Count: params.Count, Quota: params.Quota, Market: params.Market,
			}).Error; err != nil {
				return err
			}
		default:
			return err
		}
		applied = true
		return nil
	})
	return applied, err
}

func UpdateQuotaData() {
	for {
		if common.DataExportEnabled {
			common.SysLog("正在更新数据看板数据...")
			SaveQuotaDataCache()
		}
		time.Sleep(time.Duration(common.DataExportInterval) * time.Minute)
	}
}

var CacheQuotaData = make(map[string]*QuotaData)
var CacheQuotaDataLock = sync.Mutex{}

func logQuotaDataCache(userId int, username string, modelName string, quota int, createdAt int64, tokenUsed int, market string) {
	logQuotaDataCacheWithCount(userId, username, modelName, quota, createdAt, tokenUsed, market, 1)
}

func logQuotaDataCacheWithCount(userId int, username string, modelName string, quota int, createdAt int64, tokenUsed int, market string, count int) {
	market = normalizeQuotaDataMarket(market)
	key := fmt.Sprintf("%d-%s-%s-%d-%s", userId, username, modelName, createdAt, market)
	quotaData, ok := CacheQuotaData[key]
	if ok {
		quotaData.Count += count
		quotaData.Quota += quota
		quotaData.TokenUsed += tokenUsed
	} else {
		quotaData = &QuotaData{
			UserID:    userId,
			Username:  username,
			ModelName: modelName,
			CreatedAt: createdAt,
			Count:     count,
			Quota:     quota,
			TokenUsed: tokenUsed,
			Market:    market,
		}
	}
	CacheQuotaData[key] = quotaData
}

func LogQuotaData(userId int, username string, modelName string, quota int, createdAt int64, tokenUsed int, market string) {
	// 只精确到小时
	createdAt = createdAt - (createdAt % 3600)

	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	logQuotaDataCache(userId, username, modelName, quota, createdAt, tokenUsed, market)
}

// LogTaskQuotaAdjustment changes the original hour's usage, not its request count.
func LogTaskQuotaAdjustment(userID int, username, modelName string, quota int, submittedAt int64, market string) {
	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	logQuotaDataCacheWithCount(userID, username, modelName, quota, submittedAt-submittedAt%3600, 0, market, 0)
}

// exportVideoSubmissionQuotaData projects durable task billing journals
// (video_submission and sync-image) into quota_data.
// Regular task settlement already calls LogTaskQuotaAdjustment; these two
// ledgers write usage logs without going through RecordConsumeLog.
func exportVideoSubmissionQuotaData(username string, params RecordTaskBillingLogParams, billingKey string) error {
	if !common.DataExportEnabled || params.Quota == 0 {
		return nil
	}
	isVideoSubmission := params.Other != nil && params.Other["video_submission"] == true
	isSyncImage := strings.HasPrefix(billingKey, "sync-image:")
	if !isVideoSubmission && !isSyncImage {
		return nil
	}
	quota := params.Quota
	switch params.LogType {
	case LogTypeRefund:
		quota = -params.Quota
	case LogTypeConsume:
	default:
		return nil
	}
	createdAt := params.SubmittedAt
	if createdAt == 0 {
		createdAt = common.GetTimestamp()
	}
	reserve := params.LogType == LogTypeConsume && (isSyncImage || billingKey == "" || strings.HasPrefix(billingKey, "video-reserve:"))
	if billingKey == "" {
		if reserve {
			LogQuotaData(params.UserId, username, params.ModelName, quota, createdAt, 0, params.Market)
			return nil
		}
		LogTaskQuotaAdjustment(params.UserId, username, params.ModelName, quota, createdAt, params.Market)
		return nil
	}
	count := 0
	if reserve {
		count = 1
	}
	_, err := ProjectVideoQuotaDataOnce(VideoQuotaProjectionParams{
		BillingKey: billingKey,
		UserID:     params.UserId,
		Username:   username,
		ModelName:  params.ModelName,
		Quota:      quota,
		Count:      count,
		CreatedAt:  createdAt,
		Market:     params.Market,
	})
	return err
}

func SaveQuotaDataCache() {
	CacheQuotaDataLock.Lock()
	defer CacheQuotaDataLock.Unlock()
	size := len(CacheQuotaData)
	// 如果缓存中有数据，就保存到数据库中
	// 1. 先查询数据库中是否有数据
	// 2. 如果有数据，就更新数据
	// 3. 如果没有数据，就插入数据
	for _, quotaData := range CacheQuotaData {
		quotaDataDB := &QuotaData{}
		DB.Table("quota_data").Where("user_id = ? and username = ? and model_name = ? and created_at = ? and market = ?",
			quotaData.UserID, quotaData.Username, quotaData.ModelName, quotaData.CreatedAt, quotaData.Market).First(quotaDataDB)
		if quotaDataDB.Id > 0 {
			increaseQuotaData(quotaData.UserID, quotaData.Username, quotaData.ModelName, quotaData.Count, quotaData.Quota, quotaData.CreatedAt, quotaData.TokenUsed, quotaData.Market)
		} else {
			DB.Table("quota_data").Create(quotaData)
		}
	}
	CacheQuotaData = make(map[string]*QuotaData)
	common.SysLog(fmt.Sprintf("保存数据看板数据成功，共保存%d条数据", size))
}

func increaseQuotaData(userId int, username string, modelName string, count int, quota int, createdAt int64, tokenUsed int, market string) {
	err := DB.Table("quota_data").Where("user_id = ? and username = ? and model_name = ? and created_at = ? and market = ?",
		userId, username, modelName, createdAt, market).Updates(map[string]interface{}{
		"count":      gorm.Expr("count + ?", count),
		"quota":      gorm.Expr("quota + ?", quota),
		"token_used": gorm.Expr("token_used + ?", tokenUsed),
	}).Error
	if err != nil {
		common.SysLog(fmt.Sprintf("increaseQuotaData error: %s", err))
	}
}

func applyQuotaDataMarketFilter(query *gorm.DB, markets ...string) *gorm.DB {
	if len(markets) == 0 {
		return query
	}
	market := strings.TrimSpace(markets[0])
	if market == "" {
		return query
	}
	if normalizeQuotaDataMarket(market) == QuotaDataMarketDomestic {
		return query.Where("market = ? OR market = ? OR market IS NULL", QuotaDataMarketDomestic, "")
	}
	return query.Where("market = ?", market)
}

func GetQuotaDataByUsername(username string, startTime int64, endTime int64, markets ...string) (quotaData []*QuotaData, err error) {
	var quotaDatas []*QuotaData
	query := DB.Table("quota_data").Where("username = ? and created_at >= ? and created_at <= ?", username, startTime, endTime)
	query = applyQuotaDataMarketFilter(query, markets...)
	err = query.Find(&quotaDatas).Error
	return quotaDatas, err
}

func GetQuotaDataByUserId(userId int, startTime int64, endTime int64, markets ...string) (quotaData []*QuotaData, err error) {
	var quotaDatas []*QuotaData
	query := DB.Table("quota_data").Where("user_id = ? and created_at >= ? and created_at <= ?", userId, startTime, endTime)
	query = applyQuotaDataMarketFilter(query, markets...)
	err = query.Find(&quotaDatas).Error
	return quotaDatas, err
}

func GetQuotaDataGroupByUser(startTime int64, endTime int64, markets ...string) (quotaData []*QuotaData, err error) {
	var quotaDatas []*QuotaData
	query := DB.Table("quota_data").
		Select("username, created_at, market, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used").
		Where("created_at >= ? and created_at <= ?", startTime, endTime)
	query = applyQuotaDataMarketFilter(query, markets...)
	err = query.Group("username, created_at, market").Find(&quotaDatas).Error
	return quotaDatas, err
}

func GetAllQuotaDates(startTime int64, endTime int64, username string, markets ...string) (quotaData []*QuotaData, err error) {
	if username != "" {
		return GetQuotaDataByUsername(username, startTime, endTime, markets...)
	}
	var quotaDatas []*QuotaData
	query := DB.Table("quota_data").
		Select("model_name, market, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used, created_at").
		Where("created_at >= ? and created_at <= ?", startTime, endTime)
	query = applyQuotaDataMarketFilter(query, markets...)
	err = query.Group("model_name, market, created_at").Find(&quotaDatas).Error
	return quotaDatas, err
}
