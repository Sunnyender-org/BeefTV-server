package model

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AffiliateRateOverride stores a per-inviter, per-market commission rate.
// A missing row means inherit the market default. Explicit 0 disables.
// Domestic personal overrides stay on users.aff_rate_override and are never
// copied onto global or enterprise.
type AffiliateRateOverride struct {
	Id        int     `json:"id"`
	UserID    int     `json:"user_id" gorm:"not null;uniqueIndex:idx_aff_rate_user_market,priority:1"`
	Market    string  `json:"market" gorm:"type:varchar(16);not null;uniqueIndex:idx_aff_rate_user_market,priority:2"`
	Rate      float64 `json:"rate" gorm:"not null"`
	CreatedAt int64   `json:"created_at" gorm:"bigint"`
	UpdatedAt int64   `json:"updated_at" gorm:"bigint"`
}

func (AffiliateRateOverride) TableName() string {
	return "affiliate_rate_overrides"
}

type AffiliateResolvedRate struct {
	Rate       float64
	Source     string
	Overridden bool
}

func DefaultAffiliateRate(market string) float64 {
	switch NormalizeAffiliateMarket(market) {
	case WalletMarketGlobal:
		return common.QuotaForInviterRateGlobal
	case WalletMarketEnterprise:
		return common.QuotaForInviterRateEnterprise
	default:
		return common.QuotaForInviterRate
	}
}

func isFiniteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func ValidateAffiliateRate(rate float64) error {
	if !isFiniteFloat(rate) || rate < 0 || rate > 1 {
		return errors.New("rate must be between 0 and 1")
	}
	return nil
}

func ResolveAffiliateRate(inviterID int, market string) (AffiliateResolvedRate, error) {
	return ResolveAffiliateRateWithDB(DB, inviterID, market)
}

func ResolveAffiliateRateWithDB(tx *gorm.DB, inviterID int, market string) (AffiliateResolvedRate, error) {
	if tx == nil {
		return AffiliateResolvedRate{}, errors.New("database transaction is nil")
	}
	market = NormalizeAffiliateMarket(market)
	if inviterID <= 0 {
		return AffiliateResolvedRate{Source: affiliateRateSourceNone}, nil
	}
	if !IsOverseasAffiliateMarket(market) {
		var inviterCfg struct {
			AffRateOverride *float64 `gorm:"column:aff_rate_override"`
		}
		if err := tx.Model(&User{}).Where("id = ?", inviterID).Select("aff_rate_override").Scan(&inviterCfg).Error; err != nil {
			return AffiliateResolvedRate{}, err
		}
		rate := DefaultAffiliateRate(market)
		source := affiliateRateSourceDefault
		overridden := false
		if inviterCfg.AffRateOverride != nil {
			rate = *inviterCfg.AffRateOverride
			source = affiliateRateSourceOverride
			overridden = true
		}
		if rate <= 0 {
			source = affiliateRateSourceDisabled
		}
		return AffiliateResolvedRate{Rate: rate, Source: source, Overridden: overridden}, nil
	}

	var override AffiliateRateOverride
	err := tx.Where("user_id = ? AND market = ?", inviterID, market).First(&override).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		rate := DefaultAffiliateRate(market)
		source := affiliateRateSourceDefault
		if rate <= 0 {
			source = affiliateRateSourceDisabled
		}
		return AffiliateResolvedRate{Rate: rate, Source: source}, nil
	}
	if err != nil {
		return AffiliateResolvedRate{}, err
	}
	source := affiliateRateSourceOverride
	if override.Rate <= 0 {
		source = affiliateRateSourceDisabled
	}
	return AffiliateResolvedRate{Rate: override.Rate, Source: source, Overridden: true}, nil
}

func GetAffiliateRateOverrides(userID int) (map[string]*float64, error) {
	result := map[string]*float64{
		WalletMarketGlobal:     nil,
		WalletMarketEnterprise: nil,
	}
	if userID <= 0 {
		return result, nil
	}
	var rows []AffiliateRateOverride
	if err := DB.Where("user_id = ? AND market IN ?", userID, []string{WalletMarketGlobal, WalletMarketEnterprise}).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rate := rows[i].Rate
		result[rows[i].Market] = &rate
	}
	return result, nil
}

func SetAffiliateRateOverride(userID int, market string, rate *float64) error {
	if userID <= 0 {
		return errors.New("无效用户")
	}
	market = NormalizeAffiliateMarket(market)
	if rate != nil {
		if err := ValidateAffiliateRate(*rate); err != nil {
			return err
		}
	}
	if !IsOverseasAffiliateMarket(market) {
		if rate == nil {
			return DB.Exec("UPDATE users SET aff_rate_override = NULL WHERE id = ?", userID).Error
		}
		return DB.Exec("UPDATE users SET aff_rate_override = ? WHERE id = ?", *rate, userID).Error
	}
	if rate == nil {
		return DB.Where("user_id = ? AND market = ?", userID, market).Delete(&AffiliateRateOverride{}).Error
	}
	now := common.GetTimestamp()
	row := AffiliateRateOverride{
		UserID:    userID,
		Market:    market,
		Rate:      *rate,
		CreatedAt: now,
		UpdatedAt: now,
	}
	return DB.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}, {Name: "market"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"rate":       *rate,
			"updated_at": now,
		}),
	}).Create(&row).Error
}

func affiliateRateLogValue(rate *float64, market string) string {
	if rate == nil {
		return fmt.Sprintf("NULL (use %s default)", NormalizeAffiliateMarket(market))
	}
	return fmt.Sprintf("%.4f (%.2f%%) [%s]", *rate, *rate*100, strings.TrimSpace(market))
}
