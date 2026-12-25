package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	WalletMarketDomestic   = "domestic"
	WalletMarketGlobal     = "global"
	WalletMarketEnterprise = "enterprise"
)

// UserWallet stores non-domestic balances. The existing users.quota fields
// remain the domestic wallet for backwards compatibility.
type UserWallet struct {
	Id                          int    `json:"id"`
	UserID                      int    `json:"user_id" gorm:"not null;uniqueIndex:idx_user_wallet_market,priority:1"`
	Market                      string `json:"market" gorm:"type:varchar(16);not null;uniqueIndex:idx_user_wallet_market,priority:2"`
	Quota                       int    `json:"quota" gorm:"not null;default:0"`
	UsedQuota                   int    `json:"used_quota" gorm:"not null;default:0"`
	RequestCount                int    `json:"request_count" gorm:"not null;default:0"`
	QuotaAlertNotifiedThreshold int    `json:"-" gorm:"not null;default:0"`
	QuotaAlertNotifiedAt        int64  `json:"-" gorm:"not null;default:0"`
}

type WalletSnapshot struct {
	UserID       int    `json:"user_id"`
	Market       string `json:"market"`
	Quota        int    `json:"quota"`
	UsedQuota    int    `json:"used_quota"`
	RequestCount int    `json:"request_count"`
}

func normalizeWalletMarket(market string) string {
	if market == WalletMarketGlobal || market == WalletMarketEnterprise {
		return market
	}
	return WalletMarketDomestic
}

func GetUserQuotaForMarket(userID int, market string, fromDB bool) (int, error) {
	if normalizeWalletMarket(market) == WalletMarketDomestic {
		return GetUserQuota(userID, fromDB)
	}
	wallet, err := GetUserWalletForMarket(userID, market)
	if err != nil {
		return 0, err
	}
	return wallet.Quota, nil
}

func GetUserWalletForMarket(userID int, market string) (WalletSnapshot, error) {
	return GetUserWalletForMarketWithDB(DB, userID, market)
}

func GetUserWalletForMarketWithDB(tx *gorm.DB, userID int, market string) (WalletSnapshot, error) {
	if tx == nil {
		return WalletSnapshot{}, errors.New("database transaction is nil")
	}
	market = normalizeWalletMarket(market)
	if market == WalletMarketDomestic {
		var user User
		if err := tx.Select("id", "quota", "used_quota", "request_count").First(&user, userID).Error; err != nil {
			return WalletSnapshot{}, err
		}
		return WalletSnapshot{UserID: userID, Market: market, Quota: user.Quota, UsedQuota: user.UsedQuota, RequestCount: user.RequestCount}, nil
	}

	var wallet UserWallet
	err := tx.Where("user_id = ? AND market = ?", userID, market).First(&wallet).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return WalletSnapshot{UserID: userID, Market: market}, nil
	}
	if err != nil {
		return WalletSnapshot{}, err
	}
	return WalletSnapshot{UserID: userID, Market: market, Quota: wallet.Quota, UsedQuota: wallet.UsedQuota, RequestCount: wallet.RequestCount}, nil
}

func ensureUserWalletWithDB(tx *gorm.DB, userID int, market string) error {
	wallet := UserWallet{UserID: userID, Market: normalizeWalletMarket(market)}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "market"}},
		DoNothing: true,
	}).Create(&wallet).Error
}

func IncreaseUserQuotaForMarket(userID int, market string, quota int) error {
	market = normalizeWalletMarket(market)
	err := DB.Transaction(func(tx *gorm.DB) error {
		return IncreaseUserQuotaForMarketWithDB(tx, userID, market, quota)
	})
	if err == nil {
		if market == WalletMarketDomestic {
			_ = InvalidateUserCache(userID)
		}
		if quota > 0 {
			ResetWalletQuotaAlertIfRecovered(userID, market)
		}
	}
	return err
}

func IncreaseUserQuotaForMarketWithDB(tx *gorm.DB, userID int, market string, quota int) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	market = normalizeWalletMarket(market)
	if market == WalletMarketDomestic {
		return tx.Model(&User{}).Where("id = ?", userID).Update("quota", gorm.Expr("quota + ?", quota)).Error
	}
	if err := ensureUserWalletWithDB(tx, userID, market); err != nil {
		return err
	}
	if err := tx.Model(&UserWallet{}).Where("user_id = ? AND market = ?", userID, market).
		Update("quota", gorm.Expr("quota + ?", quota)).Error; err != nil {
		return err
	}
	if common.IsBizCreditsEnabled() && market == WalletMarketEnterprise && quota > 0 {
		if err := RefundBizCreditLotsWithDB(tx, userID, int64(quota), "", time.Now()); err != nil {
			return err
		}
	}
	return nil
}

// DecreaseUserQuotaForMarket applies a settle-time debit without a zero floor.
// Pre-consume paths must keep using DecreaseUserQuotaStrictForMarket so a new
// request can never start by spending credit the user does not have.
func DecreaseUserQuotaForMarket(userID int, market string, quota int) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return nil
	}
	market = normalizeWalletMarket(market)
	err := DB.Transaction(func(tx *gorm.DB) error {
		return DecreaseUserQuotaForMarketWithDB(tx, userID, market, quota)
	})
	if err == nil && market == WalletMarketDomestic {
		_ = InvalidateUserCache(userID)
	}
	return err
}

// DecreaseUserQuotaForMarketWithDB is the same settle-time debit inside an
// existing transaction. Admission still uses the strict pre-consume helper.
func DecreaseUserQuotaForMarketWithDB(tx *gorm.DB, userID int, market string, quota int) error {
	if tx == nil {
		return errors.New("database transaction is nil")
	}
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return nil
	}
	market = normalizeWalletMarket(market)
	if market == WalletMarketDomestic {
		result := tx.Model(&User{}).
			Where("id = ?", userID).
			Update("quota", gorm.Expr("quota - ?", quota))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		return nil
	}
	var user User
	if err := tx.Select("id").Where("id = ?", userID).First(&user).Error; err != nil {
		return err
	}
	if err := ensureUserWalletWithDB(tx, userID, market); err != nil {
		return err
	}
	if common.IsBizCreditsEnabled() && market == WalletMarketEnterprise {
		if _, err := ExpireDueBizCreditLotsForUserWithDB(tx, userID, time.Now()); err != nil {
			return err
		}
	}
	result := tx.Model(&UserWallet{}).
		Where("user_id = ? AND market = ?", userID, market).
		Update("quota", gorm.Expr("quota - ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	if common.IsBizCreditsEnabled() && market == WalletMarketEnterprise {
		if err := ConsumeBizCreditLotsWithDB(tx, userID, int64(quota), "", time.Now()); err != nil {
			return err
		}
	}
	return nil
}

func DecreaseUserQuotaStrictForMarket(userID int, market string, quota int) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	market = normalizeWalletMarket(market)
	if market == WalletMarketDomestic {
		return DecreaseUserQuotaStrict(userID, quota)
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		return DecreaseUserQuotaStrictForMarketWithDB(tx, userID, market, quota)
	})
}

// Caller owns commit and cache invalidation, allowing a task and debit to be atomic.
func DecreaseUserQuotaStrictForMarketWithDB(tx *gorm.DB, userID int, market string, quota int) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	market = normalizeWalletMarket(market)
	if market == WalletMarketDomestic {
		return DecreaseUserQuotaStrictWithDB(tx, userID, quota)
	}
	if err := ensureUserWalletWithDB(tx, userID, market); err != nil {
		return err
	}
	if common.IsBizCreditsEnabled() && market == WalletMarketEnterprise {
		if _, err := ExpireDueBizCreditLotsForUserWithDB(tx, userID, time.Now()); err != nil {
			return err
		}
	}
	result := tx.Model(&UserWallet{}).Where("user_id = ? AND market = ? AND quota >= ?", userID, market, quota).Update("quota", gorm.Expr("quota - ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrInsufficientWalletQuota
	}
	if common.IsBizCreditsEnabled() && market == WalletMarketEnterprise {
		if err := ConsumeBizCreditLotsWithDB(tx, userID, int64(quota), "", time.Now()); err != nil {
			return err
		}
	}
	return nil
}

func DecreaseUserQuotaCappedForMarket(userID int, market string, quota int) (applied int, shortfall int, err error) {
	if quota < 0 {
		return 0, 0, errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return 0, 0, nil
	}
	market = normalizeWalletMarket(market)
	if market == WalletMarketDomestic {
		return DecreaseUserQuotaCapped(userID, quota)
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := ensureUserWalletWithDB(tx, userID, market); err != nil {
			return err
		}
		if common.IsBizCreditsEnabled() && market == WalletMarketEnterprise {
			if _, expErr := ExpireDueBizCreditLotsForUserWithDB(tx, userID, time.Now()); expErr != nil {
				return expErr
			}
		}
		var wallet UserWallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND market = ?", userID, market).First(&wallet).Error; err != nil {
			return err
		}
		applied = quota
		if applied > wallet.Quota {
			applied = wallet.Quota
		}
		shortfall = quota - applied
		if applied == 0 {
			return nil
		}
		if err := tx.Model(&UserWallet{}).Where("id = ?", wallet.Id).Update("quota", gorm.Expr("quota - ?", applied)).Error; err != nil {
			return err
		}
		if common.IsBizCreditsEnabled() && market == WalletMarketEnterprise {
			if err := ConsumeBizCreditLotsWithDB(tx, userID, int64(applied), "", time.Now()); err != nil {
				return err
			}
		}
		return nil
	})
	return applied, shortfall, err
}

func UpdateUserUsedQuotaAndRequestCountForMarket(userID int, market string, quota int) {
	UpdateUserUsedQuotaAndRequestCountDeltaForMarket(userID, market, quota, 1)
}

func UpdateUserUsedQuotaAndRequestCountDeltaForMarket(userID int, market string, quota int, count int) {
	market = normalizeWalletMarket(market)
	if market == WalletMarketDomestic {
		UpdateUserUsedQuotaAndRequestCountDelta(userID, quota, count)
		return
	}
	_ = DB.Transaction(func(tx *gorm.DB) error {
		return UpdateUserUsedQuotaAndRequestCountDeltaForMarketWithDB(tx, userID, market, quota, count)
	})
}

// UpdateUserUsedQuotaAndRequestCountDeltaForMarketWithDB keeps durable task
// settlement and the correct market counters in the caller's transaction.
func UpdateUserUsedQuotaAndRequestCountDeltaForMarketWithDB(tx *gorm.DB, userID int, market string, quota int, count int) error {
	if tx == nil {
		return errors.New("database transaction is nil")
	}
	market = normalizeWalletMarket(market)
	query := tx.Model(&User{}).Where("id = ?", userID)
	if market != WalletMarketDomestic {
		if err := ensureUserWalletWithDB(tx, userID, market); err != nil {
			return err
		}
		query = tx.Model(&UserWallet{}).Where("user_id = ? AND market = ?", userID, market)
	}
	result := query.Updates(map[string]interface{}{"used_quota": gorm.Expr("used_quota + ?", quota), "request_count": gorm.Expr("request_count + ?", count)})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 && (quota != 0 || count != 0) {
		return gorm.ErrRecordNotFound
	}
	return nil
}
