package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const TopUpProductTypeSupplyPack = "supply_pack"

var (
	ErrSupplyPackLimitExceeded = errors.New("supply pack purchase limit exceeded")
	ErrSupplyPackPendingExists = errors.New("supply pack pending order exists")
)

func (topUp *TopUp) IsSupplyPack() bool {
	return topUp != nil && topUp.ProductType == TopUpProductTypeSupplyPack
}

func (topUp *TopUp) ShouldApplyTopupBonus() bool {
	if topUp == nil || topUp.IsSupplyPack() {
		return false
	}
	market := topUp.WalletMarket()
	return market == WalletMarketDomestic || market == WalletMarketEnterprise
}

type SupplyPackPaymentMethodStat struct {
	PaymentMethod string  `json:"payment_method"`
	Count         int64   `json:"count"`
	Money         float64 `json:"money"`
}

type SupplyPackSalesSummary struct {
	SoldCount        int64                         `json:"sold_count"`
	BuyerCount       int64                         `json:"buyer_count"`
	TotalPayAmount   int64                         `json:"total_pay_amount"`
	TotalGrantAmount int64                         `json:"total_grant_amount"`
	TotalMoney       float64                       `json:"total_money"`
	MoneyCNY         float64                       `json:"money_cny"`
	MoneyUSD         float64                       `json:"money_usd"`
	MoneyOther       float64                       `json:"money_other"`
	PaymentMethods   []SupplyPackPaymentMethodStat `json:"payment_methods"`
}

type SupplyPackSalesRecord struct {
	Id               int     `json:"id"`
	UserId           int     `json:"user_id"`
	Username         string  `json:"username"`
	UserEmail        string  `json:"user_email"`
	Amount           int64   `json:"amount"`
	Money            float64 `json:"money"`
	TradeNo          string  `json:"trade_no"`
	PaymentMethod    string  `json:"payment_method"`
	CreateTime       int64   `json:"create_time"`
	CompleteTime     int64   `json:"complete_time"`
	Status           string  `json:"status"`
	ProductKey       string  `json:"product_key"`
	ProductName      string  `json:"product_name"`
	ProductPayAmount int64   `json:"product_pay_amount"`
}

func TopUpAffiliateBaseQuota(topUp *TopUp, grantedQuota int) int {
	if topUp == nil || !topUp.IsSupplyPack() || topUp.ProductPayAmount <= 0 {
		return grantedQuota
	}
	if common.QuotaPerUnit <= 0 {
		return grantedQuota
	}
	base := decimal.NewFromInt(topUp.ProductPayAmount).Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	maxInt := int64(^uint(0) >> 1)
	if !base.IsPositive() || base.GreaterThan(decimal.NewFromInt(maxInt)) {
		return grantedQuota
	}
	return int(base.IntPart())
}

func supplyPackSalesQuery(productKey string, start, end int64) *gorm.DB {
	query := DB.Model(&TopUp{}).
		Where("product_type = ? AND status = ?", TopUpProductTypeSupplyPack, common.TopUpStatusSuccess)
	if productKey != "" {
		query = query.Where("product_key = ?", productKey)
	}
	if start > 0 {
		query = query.Where("complete_time >= ?", start)
	}
	if end > 0 {
		query = query.Where("complete_time <= ?", end)
	}
	return query
}

func supplyPackSalesTableQuery(productKey string, start, end int64) *gorm.DB {
	query := DB.Table("top_ups").
		Where("top_ups.product_type = ? AND top_ups.status = ?", TopUpProductTypeSupplyPack, common.TopUpStatusSuccess)
	if productKey != "" {
		query = query.Where("top_ups.product_key = ?", productKey)
	}
	if start > 0 {
		query = query.Where("top_ups.complete_time >= ?", start)
	}
	if end > 0 {
		query = query.Where("top_ups.complete_time <= ?", end)
	}
	return query
}

func GetSupplyPackSalesSummary(productKey string, start, end int64) (*SupplyPackSalesSummary, error) {
	out := &SupplyPackSalesSummary{
		PaymentMethods: []SupplyPackPaymentMethodStat{},
	}
	var total struct {
		SoldCount        int64
		BuyerCount       int64
		TotalPayAmount   int64
		TotalGrantAmount int64
		TotalMoney       float64
		MoneyCNY         float64
		MoneyUSD         float64
		MoneyOther       float64
	}
	if err := supplyPackSalesQuery(productKey, start, end).Select(
		"COUNT(*) AS sold_count, " +
			"COUNT(DISTINCT user_id) AS buyer_count, " +
			"COALESCE(SUM(product_pay_amount), 0) AS total_pay_amount, " +
			"COALESCE(SUM(amount), 0) AS total_grant_amount, " +
			"COALESCE(SUM(money), 0) AS total_money, " +
			"COALESCE(SUM(CASE WHEN payment_method IN ('stripe','infini','waffo','paypal','anyway') THEN money ELSE 0 END), 0) AS money_usd, " +
			"COALESCE(SUM(CASE WHEN payment_method = 'creem' THEN money ELSE 0 END), 0) AS money_other, " +
			"COALESCE(SUM(CASE WHEN payment_method NOT IN ('stripe','infini','waffo','paypal','anyway','creem') OR payment_method IS NULL OR payment_method = '' THEN money ELSE 0 END), 0) AS money_cny",
	).Scan(&total).Error; err != nil {
		return nil, err
	}
	out.SoldCount = total.SoldCount
	out.BuyerCount = total.BuyerCount
	out.TotalPayAmount = total.TotalPayAmount
	out.TotalGrantAmount = total.TotalGrantAmount
	out.TotalMoney = total.TotalMoney
	out.MoneyCNY = total.MoneyCNY
	out.MoneyUSD = total.MoneyUSD
	out.MoneyOther = total.MoneyOther

	var paymentRows []SupplyPackPaymentMethodStat
	if err := supplyPackSalesQuery(productKey, start, end).Select(
		"COALESCE(payment_method, '') AS payment_method, COUNT(*) AS count, COALESCE(SUM(money), 0) AS money",
	).Group("payment_method").Order("COUNT(*) DESC, payment_method ASC").Scan(&paymentRows).Error; err != nil {
		return nil, err
	}
	out.PaymentMethods = paymentRows
	return out, nil
}

func ListSupplyPackSalesRecords(productKey string, start, end int64, startIdx, pageSize int) ([]SupplyPackSalesRecord, int64, error) {
	if startIdx < 0 {
		startIdx = 0
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	baseQuery := func() *gorm.DB {
		return supplyPackSalesTableQuery(productKey, start, end).
			Joins("LEFT JOIN users ON users.id = top_ups.user_id")
	}

	var total int64
	if err := baseQuery().Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var records []SupplyPackSalesRecord
	err := baseQuery().Select(
		"top_ups.id, top_ups.user_id, users.username, users.email AS user_email, " +
			"top_ups.amount, top_ups.money, top_ups.trade_no, top_ups.payment_method, " +
			"top_ups.create_time, top_ups.complete_time, top_ups.status, " +
			"top_ups.product_key, top_ups.product_name, top_ups.product_pay_amount",
	).Order("top_ups.complete_time DESC, top_ups.id DESC").
		Offset(startIdx).
		Limit(pageSize).
		Scan(&records).Error
	if err != nil {
		return nil, 0, err
	}
	return records, total, nil
}

func CountSuccessfulSupplyPackTopUps(userId int, productKey string, windowStart int64) (int64, error) {
	return countSuccessfulSupplyPackTopUps(DB, userId, productKey, windowStart, "")
}

func CountSuccessfulTopUpsByUser(userId int) (int64, error) {
	if userId <= 0 {
		return 0, nil
	}
	var count int64
	if err := DB.Model(&TopUp{}).
		Where("user_id = ? AND status = ?", userId, common.TopUpStatusSuccess).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func countSuccessfulSupplyPackTopUps(tx *gorm.DB, userId int, productKey string, windowStart int64, excludeTradeNo string) (int64, error) {
	if userId <= 0 || productKey == "" {
		return 0, nil
	}
	if tx == nil {
		tx = DB
	}
	query := tx.Model(&TopUp{}).
		Where("user_id = ? AND product_type = ? AND product_key = ? AND status = ?",
			userId, TopUpProductTypeSupplyPack, productKey, common.TopUpStatusSuccess)
	if windowStart > 0 {
		query = query.Where("complete_time >= ?", windowStart)
	}
	if excludeTradeNo != "" {
		query = query.Where("trade_no <> ?", excludeTradeNo)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func CountOpenSupplyPackTopUps(userId int, productKey string, minCreateTime int64) (int64, error) {
	return countOpenSupplyPackTopUps(DB, userId, productKey, minCreateTime)
}

func countOpenSupplyPackTopUps(tx *gorm.DB, userId int, productKey string, minCreateTime int64) (int64, error) {
	if userId <= 0 || productKey == "" {
		return 0, nil
	}
	if tx == nil {
		tx = DB
	}
	query := tx.Model(&TopUp{}).
		Where("user_id = ? AND product_type = ? AND product_key = ? AND status = ?",
			userId, TopUpProductTypeSupplyPack, productKey, common.TopUpStatusPending)
	if minCreateTime > 0 {
		query = query.Where("create_time >= ?", minCreateTime)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func ExpireSupplyPackPendingTopUps(userId int, productKey string, expireBefore int64) error {
	if userId <= 0 || productKey == "" || expireBefore <= 0 {
		return nil
	}
	return DB.Model(&TopUp{}).
		Where("user_id = ? AND product_type = ? AND product_key = ? AND status = ? AND create_time < ?",
			userId, TopUpProductTypeSupplyPack, productKey, common.TopUpStatusPending, expireBefore).
		Update("status", common.TopUpStatusExpired).Error
}

func RecordSupplyPackSuccessNotice(topUp *TopUp, grantedQuota int) {
	if topUp == nil || !topUp.IsSupplyPack() || grantedQuota <= 0 {
		return
	}
	packKind := "补给包"
	newUserPackSetting := operation_setting.GetNewUserPackSetting().Normalized()
	if topUp.ProductKey != "" && topUp.ProductKey == newUserPackSetting.Key {
		packKind = "新人福利包"
	}
	packName := strings.TrimSpace(topUp.ProductName)
	if packName == "" {
		packName = packKind
	}
	quotaText := logger.FormatQuota(grantedQuota)
	if packName == packKind {
		RecordActivityRewardNotice(topUp.UserId, packKind+"已到账", fmt.Sprintf("%s已到账：获得 %s", packKind, quotaText))
		return
	}
	RecordActivityRewardNotice(topUp.UserId, packKind+"已到账", fmt.Sprintf("%s已到账：%s，获得 %s", packKind, packName, quotaText))
}

func supplyPackSettingForProductKey(productKey string) (operation_setting.SupplyPackSetting, bool) {
	if productKey == "" {
		return operation_setting.SupplyPackSetting{}, false
	}
	supplyPackSetting := operation_setting.GetSupplyPackSetting().Normalized()
	if supplyPackSetting.Key == productKey {
		return supplyPackSetting, true
	}
	newUserPackSetting := operation_setting.GetNewUserPackSetting().Normalized()
	if newUserPackSetting.Key == productKey {
		return newUserPackSetting, true
	}
	return operation_setting.SupplyPackSetting{}, false
}

func EnsureSupplyPackCompletionAllowed(topUp *TopUp) error {
	return EnsureSupplyPackCompletionAllowedTx(DB, topUp)
}

func EnsureSupplyPackCompletionAllowedTx(tx *gorm.DB, topUp *TopUp) error {
	if topUp == nil || !topUp.IsSupplyPack() {
		return nil
	}
	if tx == nil {
		tx = DB
	}
	if err := lockSupplyPackUserScope(tx, topUp.UserId); err != nil {
		return err
	}
	windowStart := int64(0)
	if setting, ok := supplyPackSettingForProductKey(topUp.ProductKey); ok {
		windowStart = setting.WindowStartAt(common.GetTimestamp())
	}
	count, err := countSuccessfulSupplyPackTopUps(tx, topUp.UserId, topUp.ProductKey, windowStart, topUp.TradeNo)
	if err != nil {
		return err
	}
	if count > 0 {
		return ErrSupplyPackLimitExceeded
	}
	return nil
}

func CreateTopUpWithSupplyPackLimit(topUp *TopUp) error {
	if topUp == nil {
		return errors.New("top up is nil")
	}
	if !topUp.IsSupplyPack() {
		return topUp.Insert()
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockSupplyPackUserScope(tx, topUp.UserId); err != nil {
			return err
		}
		return createTopUpWithSupplyPackLimitLockedTx(tx, topUp)
	})
}

// createTopUpWithSupplyPackLimitLockedTx enforces supply-pack limits and inserts
// topUp inside a transaction where the caller already holds lockSupplyPackUserScope.
func createTopUpWithSupplyPackLimitLockedTx(tx *gorm.DB, topUp *TopUp) error {
	if topUp.IsSupplyPack() {
		now := common.GetTimestamp()
		windowStart := int64(0)
		pendingSince := int64(0)
		if setting, ok := supplyPackSettingForProductKey(topUp.ProductKey); ok {
			windowStart = setting.WindowStartAt(now)
			pendingSince = now - setting.PendingOrderTTLSeconds
			if err := expireSupplyPackPendingTopUpsTx(tx, topUp.UserId, topUp.ProductKey, pendingSince); err != nil {
				return err
			}
		}
		successCount, err := countSuccessfulSupplyPackTopUps(tx, topUp.UserId, topUp.ProductKey, windowStart, "")
		if err != nil {
			return err
		}
		if successCount > 0 {
			return ErrSupplyPackLimitExceeded
		}
		pendingCount, err := countOpenSupplyPackTopUps(tx, topUp.UserId, topUp.ProductKey, pendingSince)
		if err != nil {
			return err
		}
		if pendingCount > 0 {
			return ErrSupplyPackPendingExists
		}
	}
	if err := tx.Create(topUp).Error; err != nil {
		return err
	}
	if !topUp.IsSupplyPack() {
		return freezeAffiliateForTopUpTx(tx, topUp, nil)
	}
	return nil
}

func lockSupplyPackUserScope(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return nil
	}
	var user User
	return forUpdateTx(tx).
		Select("id").
		Where("id = ?", userId).
		First(&user).Error
}

func expireSupplyPackPendingTopUpsTx(tx *gorm.DB, userId int, productKey string, expireBefore int64) error {
	if tx == nil {
		tx = DB
	}
	if userId <= 0 || productKey == "" || expireBefore <= 0 {
		return nil
	}
	return tx.Model(&TopUp{}).
		Where("user_id = ? AND product_type = ? AND product_key = ? AND status = ? AND create_time < ?",
			userId, TopUpProductTypeSupplyPack, productKey, common.TopUpStatusPending, expireBefore).
		Update("status", common.TopUpStatusExpired).Error
}
