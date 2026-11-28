package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"gorm.io/gorm"
)

const AffiliateWithdrawalStatusCompleted = "completed"

type AffiliateWithdrawal struct {
	Id             int     `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId         int     `json:"user_id" gorm:"not null;index;index:idx_aff_withdraw_user_created;uniqueIndex:ux_aff_withdraw_user_key,priority:1"`
	AdminId        int     `json:"admin_id" gorm:"not null;index"`
	Market         string  `json:"market" gorm:"type:varchar(16);not null;default:'domestic';index"`
	Amount         int     `json:"amount" gorm:"not null;default:0"`
	Status         string  `json:"status" gorm:"type:varchar(32);not null;default:'completed';index"`
	Remark         string  `json:"remark" gorm:"type:varchar(255);not null;default:''"`
	IdempotencyKey *string `json:"idempotency_key,omitempty" gorm:"type:varchar(80);uniqueIndex:ux_aff_withdraw_user_key,priority:2"`
	CreatedAt      int64   `json:"created_at" gorm:"bigint;index;index:idx_aff_withdraw_user_created"`
	UpdatedAt      int64   `json:"updated_at" gorm:"bigint"`
}

func (AffiliateWithdrawal) TableName() string {
	return "affiliate_withdrawals"
}

func normalizeAffiliateWithdrawalRemark(remark string) string {
	remark = strings.TrimSpace(remark)
	runes := []rune(remark)
	if len(runes) > 255 {
		return string(runes[:255])
	}
	return remark
}

func CreateAffiliateWithdrawal(userId int, adminId int, amount int, remark string) (*AffiliateWithdrawal, error) {
	return CreateAffiliateWithdrawalForMarket(userId, adminId, amount, remark, WalletMarketDomestic)
}

func CreateAffiliateWithdrawalForMarket(userId int, adminId int, amount int, remark string, market string) (*AffiliateWithdrawal, error) {
	return CreateAffiliateWithdrawalForMarketWithKey(userId, adminId, amount, remark, market, "")
}

func CreateAffiliateWithdrawalForMarketWithKey(userId int, adminId int, amount int, remark string, market string, idempotencyKey string) (*AffiliateWithdrawal, error) {
	if userId <= 0 {
		return nil, errors.New("无效用户")
	}
	if adminId <= 0 {
		return nil, errors.New("无效管理员")
	}
	if float64(amount) < common.QuotaPerUnit {
		return nil, fmt.Errorf("提现金额最小为%s！", logger.LogQuota(int(common.QuotaPerUnit)))
	}
	market = NormalizeAffiliateMarket(market)
	key, err := normalizeAffiliateRequestIdempotencyKey(idempotencyKey)
	if err != nil {
		return nil, err
	}
	remark = normalizeAffiliateWithdrawalRemark(remark)

	now := common.GetTimestamp()
	withdrawal := &AffiliateWithdrawal{
		UserId:         userId,
		AdminId:        adminId,
		Market:         market,
		Amount:         amount,
		Status:         AffiliateWithdrawalStatusCompleted,
		Remark:         remark,
		IdempotencyKey: affiliateIdempotencyKeyPtr(key),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	replayed := false

	err = DB.Transaction(func(tx *gorm.DB) error {
		if key != "" {
			var existing AffiliateWithdrawal
			findErr := tx.Where("user_id = ? AND idempotency_key = ?", userId, key).First(&existing).Error
			if findErr == nil {
				if existing.Amount != amount || NormalizeAffiliateMarket(existing.Market) != market || existing.Remark != remark {
					return ErrAffiliateIdempotencyConflict
				}
				*withdrawal = existing
				replayed = true
				return nil
			}
			if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
		}
		if IsOverseasAffiliateMarket(market) {
			if err := debitOverseasAffiliatePendingWithDB(tx, userId, market, int64(amount)); err != nil {
				return err
			}
			if err := tx.Create(withdrawal).Error; err != nil {
				if key != "" && isUniqueConstraintError(err) {
					return ErrAffiliateIdempotencyConflict
				}
				return err
			}
			return insertAffiliateLedgerWithDB(tx, AffiliateLedger{
				UserID:    userId,
				Market:    market,
				Kind:      AffiliateLedgerKindWithdrawal,
				Amount:    int64(amount),
				Content:   fmt.Sprintf("邀请收益提现 %s", logger.LogQuota(amount)),
				RelatedID: withdrawal.Id,
				CreatedAt: now,
			})
		}
		res := tx.Model(&User{}).
			Where("id = ? AND aff_quota >= ?", userId, amount).
			Update("aff_quota", gorm.Expr("aff_quota - ?", amount))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			var user User
			if err := tx.Select("id", "aff_quota").Where("id = ?", userId).First(&user).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return errors.New("用户不存在")
				}
				return err
			}
			return errors.New("邀请额度不足！")
		}
		if err := tx.Create(withdrawal).Error; err != nil {
			if key != "" && isUniqueConstraintError(err) {
				return ErrAffiliateIdempotencyConflict
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if !replayed && !IsOverseasAffiliateMarket(market) {
		RecordActivityRewardNotice(userId, "邀请收益提现完成", fmt.Sprintf("邀请收益提现 %s（管理员 %d，提现记录 %d）",
			logger.LogQuota(amount), adminId, withdrawal.Id))
	}
	return withdrawal, nil
}

func ListAffiliateWithdrawals(userId, offset, limit int) (withdrawals []AffiliateWithdrawal, total int64, err error) {
	return ListAffiliateWithdrawalsForMarket(userId, WalletMarketDomestic, offset, limit)
}

func ListAffiliateWithdrawalsForMarket(userId int, market string, offset, limit int) (withdrawals []AffiliateWithdrawal, total int64, err error) {
	if userId <= 0 {
		return nil, 0, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	tx := affiliateMarketScope(DB.Model(&AffiliateWithdrawal{}), userId, market)
	if err = tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err = tx.Order("created_at desc, id desc").Limit(limit).Offset(offset).Find(&withdrawals).Error
	return withdrawals, total, err
}

func GetAffiliateWithdrawnQuota(userId int) (int64, error) {
	return GetAffiliateWithdrawnQuotaForMarket(userId, WalletMarketDomestic)
}

func GetAffiliateWithdrawnQuotaForMarket(userId int, market string) (int64, error) {
	if userId <= 0 {
		return 0, nil
	}
	var total int64
	err := affiliateMarketScope(DB.Model(&AffiliateWithdrawal{}), userId, market).
		Where("status = ?", AffiliateWithdrawalStatusCompleted).
		Select("COALESCE(SUM(amount), 0)").
		Scan(&total).Error
	return total, err
}
