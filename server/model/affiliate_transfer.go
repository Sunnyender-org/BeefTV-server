package model

import (
	"errors"
	"strings"

	"gorm.io/gorm"
)

type AffiliateTransfer struct {
	Id             int     `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId         int     `json:"user_id" gorm:"not null;index;index:idx_aff_transfer_user_created;uniqueIndex:ux_aff_transfer_user_key,priority:1"`
	Market         string  `json:"market" gorm:"type:varchar(16);not null;default:'domestic';index"`
	Amount         int     `json:"amount" gorm:"not null;default:0"`
	IdempotencyKey *string `json:"idempotency_key,omitempty" gorm:"type:varchar(80);uniqueIndex:ux_aff_transfer_user_key,priority:2"`
	CreatedAt      int64   `json:"created_at" gorm:"bigint;index;index:idx_aff_transfer_user_created"`
	UpdatedAt      int64   `json:"updated_at" gorm:"bigint"`
}

func (AffiliateTransfer) TableName() string {
	return "affiliate_transfers"
}

func ListAffiliateTransfers(userId, offset, limit int) (transfers []AffiliateTransfer, total int64, err error) {
	return ListAffiliateTransfersForMarket(userId, WalletMarketDomestic, offset, limit)
}

func ListAffiliateTransfersForMarket(userId int, market string, offset, limit int) (transfers []AffiliateTransfer, total int64, err error) {
	if userId <= 0 {
		return nil, 0, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	tx := affiliateMarketScope(DB.Model(&AffiliateTransfer{}), userId, market)
	if err = tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err = tx.Order("created_at desc, id desc").Limit(limit).Offset(offset).Find(&transfers).Error
	return transfers, total, err
}

func GetAffiliateTransferredQuota(userId int) (int64, error) {
	return GetAffiliateTransferredQuotaForMarket(userId, WalletMarketDomestic)
}

func GetAffiliateTransferredQuotaForMarket(userId int, market string) (int64, error) {
	if userId <= 0 {
		return 0, nil
	}
	var total int64
	err := affiliateMarketScope(DB.Model(&AffiliateTransfer{}), userId, market).
		Select("COALESCE(SUM(amount), 0)").
		Scan(&total).Error
	return total, err
}

func createAffiliateTransferTx(tx *gorm.DB, userId int, amount int, createdAt int64, market string, idempotencyKey string) (*AffiliateTransfer, error) {
	if userId <= 0 {
		return nil, errors.New("无效用户")
	}
	resolvedMarket := WalletMarketDomestic
	if strings.TrimSpace(market) != "" {
		resolvedMarket = NormalizeAffiliateMarket(market)
	}
	transfer := &AffiliateTransfer{
		UserId:         userId,
		Market:         resolvedMarket,
		Amount:         amount,
		IdempotencyKey: affiliateIdempotencyKeyPtr(idempotencyKey),
		CreatedAt:      createdAt,
		UpdatedAt:      createdAt,
	}
	if err := tx.Create(transfer).Error; err != nil {
		return nil, err
	}
	return transfer, nil
}
