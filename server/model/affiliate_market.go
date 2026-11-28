package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AffiliateLedgerKindAward      = "award"
	AffiliateLedgerKindRefund     = "refund"
	AffiliateLedgerKindTransfer   = "transfer"
	AffiliateLedgerKindWithdrawal = "withdrawal"
	AffiliateLedgerKindDebtOffset = "debt_offset"

	affiliateRateSourceDefault  = "default"
	affiliateRateSourceOverride = "override"
	affiliateRateSourceDisabled = "disabled"
	affiliateRateSourceNone     = "none"
)

// AffiliateWallet holds pending / lifetime / debt invite earnings for one
// non-domestic market. Domestic balances stay on users.aff_quota / aff_history.
type AffiliateWallet struct {
	Id         int    `json:"id"`
	UserID     int    `json:"user_id" gorm:"not null;uniqueIndex:idx_aff_wallet_user_market,priority:1"`
	Market     string `json:"market" gorm:"type:varchar(16);not null;uniqueIndex:idx_aff_wallet_user_market,priority:2"`
	AffQuota   int64  `json:"aff_quota" gorm:"not null;default:0"`
	AffHistory int64  `json:"aff_history" gorm:"not null;default:0"`
	AffDebt    int64  `json:"aff_debt" gorm:"not null;default:0"`
	CreatedAt  int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt  int64  `json:"updated_at" gorm:"bigint"`
}

func (AffiliateWallet) TableName() string {
	return "affiliate_wallets"
}

type AffiliateBalanceSnapshot struct {
	UserID     int    `json:"user_id"`
	Market     string `json:"market"`
	AffQuota   int64  `json:"aff_quota"`
	AffHistory int64  `json:"aff_history"`
	AffDebt    int64  `json:"aff_debt"`
}

type AffiliateLedger struct {
	Id        int    `json:"id"`
	UserID    int    `json:"user_id" gorm:"not null;index;index:idx_aff_ledger_user_market_created,priority:1"`
	Market    string `json:"market" gorm:"type:varchar(16);not null;index;index:idx_aff_ledger_user_market_created,priority:2"`
	Kind      string `json:"kind" gorm:"type:varchar(32);not null;index"`
	Amount    int64  `json:"amount" gorm:"not null;default:0"`
	Content   string `json:"content" gorm:"type:varchar(255);not null;default:''"`
	TopUpID   int    `json:"top_up_id" gorm:"index"`
	RelatedID int    `json:"related_id" gorm:"index"`
	CreatedAt int64  `json:"created_at" gorm:"bigint;index;index:idx_aff_ledger_user_market_created,priority:3"`
}

func (AffiliateLedger) TableName() string {
	return "affiliate_ledgers"
}

var ErrAffiliateIdempotencyConflict = errors.New("该幂等键已用于其他请求，请重新打开后重试")

func normalizeAffiliateRequestIdempotencyKey(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "", nil
	}
	if len(value) < affiliateManualCreditIdempotencyKeyMinLength ||
		len(value) > affiliateManualCreditIdempotencyKeyMaxLength {
		return "", errors.New("无效的幂等键")
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') ||
			(char >= '0' && char <= '9') ||
			char == '-' ||
			char == '_' {
			continue
		}
		return "", errors.New("无效的幂等键")
	}
	return value, nil
}

func affiliateIdempotencyKeyPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func NormalizeAffiliateMarket(market string) string {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case WalletMarketGlobal:
		return WalletMarketGlobal
	case WalletMarketEnterprise:
		return WalletMarketEnterprise
	default:
		return WalletMarketDomestic
	}
}

func IsOverseasAffiliateMarket(market string) bool {
	market = NormalizeAffiliateMarket(market)
	return market == WalletMarketGlobal || market == WalletMarketEnterprise
}

func AffiliateCurrencyForMarket(market string) string {
	switch NormalizeAffiliateMarket(market) {
	case WalletMarketGlobal:
		return "USD"
	case WalletMarketEnterprise:
		return "CNY"
	default:
		return ""
	}
}

func AffiliateQuotaFromPaidMinor(amountMinor int64) int64 {
	if amountMinor <= 0 || common.QuotaPerUnit <= 0 {
		return 0
	}
	base := decimal.NewFromInt(amountMinor).
		Div(decimal.NewFromInt(100)).
		Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	if !base.IsPositive() {
		return 0
	}
	maxBase := decimal.NewFromInt(MaxSingleQuotaIncrease)
	if base.GreaterThan(maxBase) {
		return 0
	}
	return base.IntPart()
}

func AffiliateQuotaFromMoney(money float64) int64 {
	if !isFiniteFloat(money) || money <= 0 || common.QuotaPerUnit <= 0 {
		return 0
	}
	base := decimal.NewFromFloat(money).Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	if !base.IsPositive() {
		return 0
	}
	maxBase := decimal.NewFromInt(MaxSingleQuotaIncrease)
	if base.GreaterThan(maxBase) {
		return 0
	}
	return base.IntPart()
}

func GetAffiliateBalance(userID int, market string) (AffiliateBalanceSnapshot, error) {
	return GetAffiliateBalanceWithDB(DB, userID, market)
}

func GetAffiliateBalanceWithDB(tx *gorm.DB, userID int, market string) (AffiliateBalanceSnapshot, error) {
	if tx == nil {
		return AffiliateBalanceSnapshot{}, errors.New("database transaction is nil")
	}
	market = NormalizeAffiliateMarket(market)
	if userID <= 0 {
		return AffiliateBalanceSnapshot{Market: market}, nil
	}
	if !IsOverseasAffiliateMarket(market) {
		var user User
		if err := tx.Select("id", "aff_quota", "aff_history").Where("id = ?", userID).First(&user).Error; err != nil {
			return AffiliateBalanceSnapshot{}, err
		}
		return AffiliateBalanceSnapshot{
			UserID:     userID,
			Market:     WalletMarketDomestic,
			AffQuota:   int64(user.AffQuota),
			AffHistory: int64(user.AffHistoryQuota),
		}, nil
	}
	var wallet AffiliateWallet
	err := tx.Where("user_id = ? AND market = ?", userID, market).First(&wallet).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AffiliateBalanceSnapshot{UserID: userID, Market: market}, nil
	}
	if err != nil {
		return AffiliateBalanceSnapshot{}, err
	}
	return AffiliateBalanceSnapshot{
		UserID:     userID,
		Market:     market,
		AffQuota:   wallet.AffQuota,
		AffHistory: wallet.AffHistory,
		AffDebt:    wallet.AffDebt,
	}, nil
}

func ensureAffiliateWalletWithDB(tx *gorm.DB, userID int, market string) error {
	if userID <= 0 {
		return errors.New("无效用户")
	}
	market = NormalizeAffiliateMarket(market)
	if !IsOverseasAffiliateMarket(market) {
		return errors.New("invalid affiliate market")
	}
	now := common.GetTimestamp()
	wallet := AffiliateWallet{UserID: userID, Market: market, CreatedAt: now, UpdatedAt: now}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "market"}},
		DoNothing: true,
	}).Create(&wallet).Error
}

func creditOverseasAffiliateWithDB(tx *gorm.DB, userID int, market string, amount int64) (credited int64, debtOffset int64, err error) {
	if amount <= 0 {
		return 0, 0, nil
	}
	market = NormalizeAffiliateMarket(market)
	if err = ensureAffiliateWalletWithDB(tx, userID, market); err != nil {
		return 0, 0, err
	}
	var wallet AffiliateWallet
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND market = ?", userID, market).
		First(&wallet).Error; err != nil {
		return 0, 0, err
	}
	debtOffset = wallet.AffDebt
	if debtOffset > amount {
		debtOffset = amount
	}
	credited = amount - debtOffset
	now := common.GetTimestamp()
	result := tx.Model(&AffiliateWallet{}).
		Where("id = ? AND aff_debt = ? AND aff_quota = ?", wallet.Id, wallet.AffDebt, wallet.AffQuota).
		Updates(map[string]interface{}{
			"aff_history": gorm.Expr("aff_history + ?", amount),
			"aff_debt":    gorm.Expr("aff_debt - ?", debtOffset),
			"aff_quota":   gorm.Expr("aff_quota + ?", credited),
			"updated_at":  now,
		})
	if result.Error != nil {
		return 0, 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, 0, errors.New("affiliate wallet credit conflict")
	}
	return credited, debtOffset, nil
}

func clawbackOverseasAffiliateWithDB(tx *gorm.DB, userID int, market string, amount int64) (fromPending int64, toDebt int64, err error) {
	if amount <= 0 {
		return 0, 0, nil
	}
	market = NormalizeAffiliateMarket(market)
	if err = ensureAffiliateWalletWithDB(tx, userID, market); err != nil {
		return 0, 0, err
	}
	var wallet AffiliateWallet
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND market = ?", userID, market).
		First(&wallet).Error; err != nil {
		return 0, 0, err
	}
	fromPending = wallet.AffQuota
	if fromPending > amount {
		fromPending = amount
	}
	toDebt = amount - fromPending
	now := common.GetTimestamp()
	result := tx.Model(&AffiliateWallet{}).
		Where("id = ? AND aff_quota = ? AND aff_debt = ?", wallet.Id, wallet.AffQuota, wallet.AffDebt).
		Updates(map[string]interface{}{
			"aff_quota":  gorm.Expr("aff_quota - ?", fromPending),
			"aff_debt":   gorm.Expr("aff_debt + ?", toDebt),
			"updated_at": now,
		})
	if result.Error != nil {
		return 0, 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, 0, errors.New("affiliate wallet clawback conflict")
	}
	return fromPending, toDebt, nil
}

func debitOverseasAffiliatePendingWithDB(tx *gorm.DB, userID int, market string, amount int64) error {
	if amount <= 0 {
		return errors.New("invalid affiliate amount")
	}
	market = NormalizeAffiliateMarket(market)
	result := tx.Model(&AffiliateWallet{}).
		Where("user_id = ? AND market = ? AND aff_quota >= ? AND aff_debt = 0", userID, market, amount).
		Updates(map[string]interface{}{
			"aff_quota":  gorm.Expr("aff_quota - ?", amount),
			"updated_at": common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	balance, err := GetAffiliateBalanceWithDB(tx, userID, market)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errors.New("用户不存在")
		}
		return err
	}
	if balance.AffDebt > 0 {
		return errors.New("邀请收益有待抵退款，暂不可划转或提现")
	}
	return errors.New("邀请额度不足！")
}

func insertAffiliateLedgerWithDB(tx *gorm.DB, entry AffiliateLedger) error {
	if tx == nil {
		return errors.New("database transaction is nil")
	}
	if entry.UserID <= 0 || strings.TrimSpace(entry.Kind) == "" {
		return errors.New("invalid affiliate ledger")
	}
	entry.Market = NormalizeAffiliateMarket(entry.Market)
	if entry.CreatedAt <= 0 {
		entry.CreatedAt = common.GetTimestamp()
	}
	runes := []rune(entry.Content)
	if len(runes) > 255 {
		entry.Content = string(runes[:255])
	}
	return tx.Create(&entry).Error
}

func ListAffiliateLedgers(userID int, market string, offset, limit int) (entries []AffiliateLedger, total int64, err error) {
	if userID <= 0 {
		return nil, 0, nil
	}
	market = NormalizeAffiliateMarket(market)
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	tx := DB.Model(&AffiliateLedger{}).Where("user_id = ? AND market = ?", userID, market)
	if err = tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err = tx.Order("created_at desc, id desc").Limit(limit).Offset(offset).Find(&entries).Error
	return entries, total, err
}

func affiliateMarketScope(query *gorm.DB, userID int, market string) *gorm.DB {
	market = NormalizeAffiliateMarket(market)
	query = query.Where("user_id = ?", userID)
	if IsOverseasAffiliateMarket(market) {
		return query.Where("market = ?", market)
	}
	return query.Where("market = ? OR market = ? OR market IS NULL", WalletMarketDomestic, "")
}

func TransferAffiliateQuotaToWallet(userID int, market string, quota int) (*AffiliateTransfer, error) {
	return TransferAffiliateQuotaToWalletWithKey(userID, market, quota, "")
}

func TransferAffiliateQuotaToWalletWithKey(userID int, market string, quota int, idempotencyKey string) (*AffiliateTransfer, error) {
	if userID <= 0 {
		return nil, errors.New("无效用户")
	}
	if float64(quota) < common.QuotaPerUnit {
		return nil, fmt.Errorf("转移额度最小为%s！", logger.LogQuota(int(common.QuotaPerUnit)))
	}
	market = NormalizeAffiliateMarket(market)
	key, err := normalizeAffiliateRequestIdempotencyKey(idempotencyKey)
	if err != nil {
		return nil, err
	}
	if !IsOverseasAffiliateMarket(market) {
		if key == "" {
			user, err := GetUserById(userID, true)
			if err != nil {
				return nil, err
			}
			return user.TransferAffQuotaToQuota(quota)
		}
		return transferDomesticAffiliateQuotaWithKey(userID, quota, key)
	}

	var transfer *AffiliateTransfer
	err = DB.Transaction(func(tx *gorm.DB) error {
		if key != "" {
			var existing AffiliateTransfer
			findErr := tx.Where("user_id = ? AND idempotency_key = ?", userID, key).First(&existing).Error
			if findErr == nil {
				if existing.Amount != quota || NormalizeAffiliateMarket(existing.Market) != market {
					return ErrAffiliateIdempotencyConflict
				}
				transfer = &existing
				return nil
			}
			if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
		}
		if err := debitOverseasAffiliatePendingWithDB(tx, userID, market, int64(quota)); err != nil {
			return err
		}
		if err := IncreaseUserQuotaForMarketWithDB(tx, userID, market, quota); err != nil {
			return err
		}
		now := common.GetTimestamp()
		created, err := createAffiliateTransferTx(tx, userID, quota, now, market, key)
		if err != nil {
			if key != "" && isUniqueConstraintError(err) {
				return ErrAffiliateIdempotencyConflict
			}
			return err
		}
		transfer = created
		return insertAffiliateLedgerWithDB(tx, AffiliateLedger{
			UserID:    userID,
			Market:    market,
			Kind:      AffiliateLedgerKindTransfer,
			Amount:    int64(quota),
			Content:   fmt.Sprintf("邀请收益划转到余额 %s", logger.LogQuota(quota)),
			RelatedID: created.Id,
			CreatedAt: now,
		})
	})
	if err != nil {
		return nil, err
	}
	if quota > 0 {
		ResetWalletQuotaAlertIfRecovered(userID, market)
	}
	return transfer, nil
}

func transferDomesticAffiliateQuotaWithKey(userID int, quota int, key string) (*AffiliateTransfer, error) {
	var transfer *AffiliateTransfer
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing AffiliateTransfer
		findErr := tx.Where("user_id = ? AND idempotency_key = ?", userID, key).First(&existing).Error
		if findErr == nil {
			if existing.Amount != quota || IsOverseasAffiliateMarket(existing.Market) {
				return ErrAffiliateIdempotencyConflict
			}
			transfer = &existing
			return nil
		}
		if !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}
		var user User
		if err := forUpdateTx(tx).First(&user, userID).Error; err != nil {
			return err
		}
		if user.AffQuota < quota {
			return errors.New("邀请额度不足！")
		}
		res := tx.Model(&User{}).
			Where("id = ? AND aff_quota >= ?", userID, quota).
			Updates(map[string]interface{}{
				"aff_quota": gorm.Expr("aff_quota - ?", quota),
				"quota":     gorm.Expr("quota + ?", quota),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("邀请额度不足！")
		}
		created, err := createAffiliateTransferTx(tx, userID, quota, common.GetTimestamp(), WalletMarketDomestic, key)
		if err != nil {
			if isUniqueConstraintError(err) {
				return ErrAffiliateIdempotencyConflict
			}
			return err
		}
		transfer = created
		return nil
	})
	if err != nil {
		return nil, err
	}
	if quota > 0 {
		ResetWalletQuotaAlertIfRecovered(userID, WalletMarketDomestic)
	}
	return transfer, nil
}
