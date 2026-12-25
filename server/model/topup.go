package model

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TopUpProductTypeEnterpriseCredit = "enterprise_credit"

func (t *TopUp) WalletMarket() string {
	if t != nil {
		if t.ProductType == TopUpProductTypeEnterpriseCredit || t.ProductType == TopUpProductTypeBeefTVMembership {
			return WalletMarketEnterprise
		}
		if t.ProductType == "global_credit" {
			return WalletMarketGlobal
		}
	}
	return WalletMarketDomestic
}

type TopUp struct {
	OrderKey         string  `json:"order_key,omitempty" gorm:"-"`
	OrderSource      string  `json:"order_source,omitempty" gorm:"-"`
	PaymentCurrency  string  `json:"payment_currency,omitempty" gorm:"-"`
	CreditCurrency   string  `json:"credit_currency,omitempty" gorm:"-"`
	CreditAmount     string  `json:"credit_amount,omitempty" gorm:"-"`
	Username         string  `json:"username,omitempty" gorm:"-"`
	Email            string  `json:"email,omitempty" gorm:"-"`
	Id               int     `json:"id"`
	UserId           int     `json:"user_id" gorm:"index;index:idx_topup_user_product,priority:1;index:idx_topup_user_payer,priority:1"`
	Amount           int64   `json:"amount"`
	Money            float64 `json:"money"`
	TradeNo          string  `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod    string  `json:"payment_method" gorm:"type:varchar(50)"`
	ProviderTradeNo  string  `json:"provider_trade_no,omitempty" gorm:"type:varchar(64);default:'';index"`
	PayerID          string  `json:"-" gorm:"type:varchar(128);default:'';index;index:idx_topup_user_payer,priority:2"`
	BankType         string  `json:"bank_type,omitempty" gorm:"type:varchar(64);default:''"`
	CreateTime       int64   `json:"create_time"`
	CompleteTime     int64   `json:"complete_time"`
	Status           string  `json:"status"`
	ProductType      string  `json:"product_type" gorm:"type:varchar(32);default:'';index;index:idx_topup_user_product,priority:2"`
	ProductKey       string  `json:"product_key" gorm:"type:varchar(64);default:'';index;index:idx_topup_user_product,priority:3"`
	ProductName      string  `json:"product_name" gorm:"type:varchar(128);default:''"`
	EntryHost        string  `json:"entry_host" gorm:"type:varchar(255);default:'';index"`
	ProductPayAmount int64   `json:"product_pay_amount" gorm:"default:0"`
	// BonusQuota 记录本笔充值已发放的"大额充值赠送"额度（quota 单位）。
	// 用作 ApplyTopupBonus 的幂等键：同一 trade_no 第二次进入主额度落账后调用
	// ApplyTopupBonus，会因 BonusQuota 已>0 而跳过重复发奖。0 = 未发奖。
	BonusQuota int64 `json:"bonus_quota" gorm:"default:0"`
	// PaymentCodeURL / PaymentCodeExpiresAt persist the WeChat Pay Native QR
	// code_url and expiry returned on initial order creation so standalone
	// launch/resume survive restarts and multi-replica routing without ever
	// re-submitting a duplicate out_trade_no to WeChat Pay.
	PaymentCodeURL       string `json:"-" gorm:"type:varchar(512);default:''"`
	PaymentCodeExpiresAt int64  `json:"-" gorm:"default:0"`
}

func (topUp *TopUp) Insert() error {
	if topUp == nil {
		return errors.New("top up is nil")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(topUp).Error; err != nil {
			return err
		}
		return freezeAffiliateForTopUpTx(tx, topUp, nil)
	})
}

func (topUp *TopUp) Update() error {
	var err error
	err = DB.Save(topUp).Error
	return err
}

func GetTopUpById(id int) *TopUp {
	var topUp *TopUp
	var err error
	err = DB.Where("id = ?", id).First(&topUp).Error
	if err != nil {
		return nil
	}
	return topUp
}

func GetTopUpByTradeNo(tradeNo string) *TopUp {
	topUp, err := FindTopUpByTradeNo(tradeNo)
	if err != nil {
		return nil
	}
	return topUp
}

// FindTopUpByTradeNo looks a top-up order up by trade_no and keeps "no such
// order" apart from "the database could not answer".
//
// A nil order with a nil error means the row does not exist; a non-nil error
// means the lookup itself failed and says nothing about whether the order
// exists. Callers that act on absence — the Infini callback hands an unmatched
// order to BFShop — must use this, because treating a transient database error
// as absence would disown one of our own orders.
func FindTopUpByTradeNo(tradeNo string) (*TopUp, error) {
	var topUp TopUp
	if err := DB.Where("trade_no = ?", tradeNo).First(&topUp).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &topUp, nil
}

// Recharge 完成 Stripe 渠道的充值。
// amountPaidCents 为 Stripe 回调中的 amount_total，单位为最小货币单位（cents）。
// currency 为 Stripe 回调的币种（大写，如 "USD"）。
// 会严格校验：
//  1. 订单必须属于 stripe 渠道（防止易支付/Waffo/Creem 订单被 Stripe webhook 错误触发）；
//  2. 实际到账金额必须 >= 订单期望金额（防止 0 元支付或低额支付领高额度）；
//  3. 订单状态必须是 pending（幂等）。
func Recharge(referenceId string, customerId string, amountPaidCents int64, currency string) (err error) {
	if referenceId == "" {
		return errors.New("未提供支付单号")
	}

	var quota float64
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingPostgreSQL {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := forUpdateTx(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			return errors.New("充值订单不存在")
		}

		// 防跨渠道触发：Stripe webhook 只能完成 Stripe 订单
		if topUp.PaymentMethod != "stripe" {
			common.SysError(fmt.Sprintf("stripe webhook 尝试完成非 stripe 订单: trade_no=%s, payment_method=%s", topUp.TradeNo, topUp.PaymentMethod))
			return errors.New("充值订单支付渠道不匹配")
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("充值订单状态错误")
		}
		if err := EnsureSupplyPackCompletionAllowedTx(tx, topUp); err != nil {
			return err
		}

		// 校验实际到账金额 >= 订单期望金额
		// topUp.Money 单位为美元，amountPaidCents 单位为 cents
		expectedCents := decimal.NewFromFloat(topUp.Money).Mul(decimal.NewFromInt(100)).IntPart()
		if amountPaidCents < expectedCents {
			common.SysError(fmt.Sprintf("stripe 实际到账金额不足: trade_no=%s, expected=%d cents, paid=%d cents, currency=%s",
				topUp.TradeNo, expectedCents, amountPaidCents, currency))
			return errors.New("充值金额不足")
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		if topUp.IsSupplyPack() {
			quota = float64(topUp.Amount) * common.QuotaPerUnit
		} else {
			quota = topUp.Money * common.QuotaPerUnit
		}
		err = tx.Model(&User{}).Where("id = ?", topUp.UserId).Updates(map[string]interface{}{"stripe_customer": customerId, "quota": gorm.Expr("quota + ?", quota)}).Error
		if err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		common.SysError("topup failed: " + err.Error())
		return err
	}
	if quota > 0 {
		ResetWalletQuotaAlertIfRecovered(topUp.UserId, WalletMarketDomestic)
	}

	payAmountForLog := topUp.Amount
	if topUp.IsSupplyPack() && topUp.ProductPayAmount > 0 {
		payAmountForLog = topUp.ProductPayAmount
	}
	RecordLog(topUp.UserId, LogTypeTopup, fmt.Sprintf("使用在线充值成功，充值金额: %v，支付金额：%d", logger.FormatQuota(int(quota)), payAmountForLog))
	RecordSupplyPackSuccessNotice(topUp, int(quota))
	if topUp.ShouldApplyTopupBonus() {
		ApplyTopupBonus(topUp.UserId, int64(quota), fmt.Sprintf("$%.2f", topUp.Money), topUp.TradeNo)
	}
	RecordFirstTopupReferralReward(topUp.UserId, int64(TopUpAffiliateBaseQuota(topUp, int(quota))), topUp.TradeNo)
	RewardInviterForTopup(topUp.UserId, TopUpAffiliateBaseQuota(topUp, int(quota)))
	RecordAnalyticsTopUpSuccess(topUp, int64(quota))

	return nil
}

func scopeUserTopUpMarket(query *gorm.DB, markets ...string) *gorm.DB {
	if len(markets) == 0 || markets[0] == "" {
		return query
	}
	if markets[0] == WalletMarketEnterprise {
		return query.Where("product_type = ?", "enterprise_credit")
	}
	if markets[0] == WalletMarketGlobal {
		return query.Where("product_type = ?", "global_credit")
	}
	return query.Where("product_type IS NULL OR product_type NOT IN ?", []string{"global_credit", "enterprise_credit"})
}

func GetUserTopUps(userId int, pageInfo *common.PageInfo, markets ...string) (topups []*TopUp, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// Get total count within transaction
	query := scopeUserTopUpMarket(tx.Model(&TopUp{}).Where("user_id = ?", userId), markets...)
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated topups within same transaction
	err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return topups, total, nil
}

// GetAllTopUps 获取全平台的充值记录（管理员使用）
func GetAllTopUps(pageInfo *common.PageInfo, markets ...string) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	tx = scopeUserTopUpMarket(tx, markets...)

	if err = tx.Model(&TopUp{}).Count(&total).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return topups, total, nil
}

// SearchUserTopUps 按订单号搜索某用户的充值记录
func SearchUserTopUps(userId int, keyword string, pageInfo *common.PageInfo, markets ...string) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := scopeUserTopUpMarket(tx.Model(&TopUp{}).Where("user_id = ?", userId), markets...)
	if keyword != "" {
		like := "%%" + keyword + "%%"
		query = query.Where("trade_no LIKE ?", like)
	}

	if err = query.Count(&total).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return topups, total, nil
}

// PopulateTopUpUsers 批量补齐管理员充值订单列表所需的用户名与邮箱（不修改数据库结构）
func PopulateTopUpUsers(topups []*TopUp) {
	if len(topups) == 0 {
		return
	}
	userIDSet := make(map[int]struct{}, len(topups))
	userIDs := make([]int, 0, len(topups))
	for _, item := range topups {
		if item == nil || item.UserId <= 0 {
			continue
		}
		if _, exists := userIDSet[item.UserId]; !exists {
			userIDSet[item.UserId] = struct{}{}
			userIDs = append(userIDs, item.UserId)
		}
	}
	if len(userIDs) == 0 {
		return
	}
	var users []User
	if err := DB.Unscoped().Model(&User{}).Select("id, username, email").Where("id IN ?", userIDs).Find(&users).Error; err != nil {
		return
	}
	userMap := make(map[int]User, len(users))
	for _, u := range users {
		userMap[u.Id] = u
	}
	for _, item := range topups {
		if item == nil {
			continue
		}
		if u, ok := userMap[item.UserId]; ok {
			item.Username = u.Username
			item.Email = u.Email
		}
	}
}

// SearchAllTopUps 按订单号、用户 ID、用户名或邮箱搜索全平台充值记录（管理员使用）
func SearchAllTopUps(keyword string, pageInfo *common.PageInfo, markets ...string) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	tx = scopeUserTopUpMarket(tx, markets...)

	query := tx.Model(&TopUp{})
	trimmed := strings.TrimSpace(keyword)
	if trimmed != "" {
		like := "%" + trimmed + "%"
		userSubQuery := tx.Session(&gorm.Session{NewDB: true}).
			Unscoped().
			Model(&User{}).
			Select("id").
			Where("LOWER(username) LIKE LOWER(?) OR LOWER(email) LIKE LOWER(?) OR LOWER(display_name) LIKE LOWER(?)", like, like, like)
		if keywordInt, convErr := strconv.Atoi(trimmed); convErr == nil && keywordInt > 0 {
			query = query.Where("LOWER(trade_no) LIKE LOWER(?) OR user_id = ? OR user_id IN (?)", like, keywordInt, userSubQuery)
		} else {
			query = query.Where("LOWER(trade_no) LIKE LOWER(?) OR user_id IN (?)", like, userSubQuery)
		}
	}

	if err = query.Count(&total).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return topups, total, nil
}

// ManualCompleteTopUp 管理员手动完成订单并给用户充值
func ManualCompleteTopUp(tradeNo string) error {
	if tradeNo == "" {
		return errors.New("未提供订单号")
	}

	refCol := "`trade_no`"
	if common.UsingPostgreSQL {
		refCol = `"trade_no"`
	}

	var userId int
	var quotaToAdd int
	var payMoney float64
	var completedTopUp TopUp
	completed := false

	err := DB.Transaction(func(tx *gorm.DB) error {
		topUp := &TopUp{}
		// 行级锁，避免并发补单
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return errors.New("充值订单不存在")
		}

		// 幂等处理：已成功直接返回
		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("订单状态不是待支付，无法补单")
		}
		if topUp.ProductType == "global_credit" {
			return errors.New("海外充值订单禁止手动补单，必须通过已验证的支付事件到账")
		}
		if topUp.ProductKey == EnterpriseCardCreditProductID {
			return errors.New("银行卡充值订单禁止手动补单，必须通过已验证的支付事件到账")
		}
		if err := EnsureSupplyPackCompletionAllowedTx(tx, topUp); err != nil {
			return err
		}

		// 计算应充值额度：
		// - Stripe 订单：Money 代表经分组倍率换算后的美元数量，直接 * QuotaPerUnit
		// - 其他订单（如易支付）：Amount 为美元数量，* QuotaPerUnit
		if topUp.IsSupplyPack() {
			dAmount := decimal.NewFromInt(topUp.Amount)
			dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
			quotaToAdd = int(dAmount.Mul(dQuotaPerUnit).IntPart())
		} else if topUp.PaymentMethod == "stripe" {
			dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
			quotaToAdd = int(decimal.NewFromFloat(topUp.Money).Mul(dQuotaPerUnit).IntPart())
		} else {
			dAmount := decimal.NewFromInt(topUp.Amount)
			dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
			quotaToAdd = int(dAmount.Mul(dQuotaPerUnit).IntPart())
		}
		if quotaToAdd <= 0 {
			return errors.New("无效的充值额度")
		}

		// 标记完成
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		// 增加用户额度（立即写库，保持一致性）
		if err := IncreaseUserQuotaWithBizLotTx(tx, topUp.UserId, topUp.WalletMarket(), quotaToAdd, "", BizCreditLotSourceTopUp, topUp.TradeNo); err != nil {
			return err
		}

		if IsOverseasAffiliateMarket(topUp.WalletMarket()) {
			if err := AwardFrozenAffiliateForTopUpWithDB(tx, topUp); err != nil {
				return err
			}
		}

		userId = topUp.UserId
		payMoney = topUp.Money
		completedTopUp = *topUp
		completed = true
		return nil
	})

	if err != nil {
		return err
	}
	if !completed {
		return nil
	}
	ResetWalletQuotaAlertIfRecovered(userId, completedTopUp.WalletMarket())

	// 事务外记录日志，避免阻塞
	RecordLogForMarket(userId, LogTypeTopup, fmt.Sprintf("管理员补单成功，充值金额: %v，支付金额：%f", logger.FormatQuota(quotaToAdd), payMoney), completedTopUp.WalletMarket())
	RecordSupplyPackSuccessNotice(&completedTopUp, quotaToAdd)
	if completedTopUp.ShouldApplyTopupBonus() {
		ApplyTopupBonus(completedTopUp.UserId, int64(quotaToAdd), fmt.Sprintf("¥%.2f", payMoney), completedTopUp.TradeNo)
	}
	RecordFirstTopupReferralReward(completedTopUp.UserId, int64(TopUpAffiliateBaseQuota(&completedTopUp, quotaToAdd)), completedTopUp.TradeNo)
	if completedTopUp.WalletMarket() == WalletMarketDomestic {
		RewardInviterForTopup(completedTopUp.UserId, TopUpAffiliateBaseQuota(&completedTopUp, quotaToAdd))
	}
	RecordAnalyticsTopUpSuccess(&completedTopUp, int64(quotaToAdd))
	NotifyBizTopUpCompleted(&completedTopUp, int64(quotaToAdd))
	return nil
}
func RechargeCreem(referenceId string, customerEmail string, customerName string) (err error) {
	if referenceId == "" {
		return errors.New("未提供支付单号")
	}

	var quota int64
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingPostgreSQL {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := forUpdateTx(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			return errors.New("充值订单不存在")
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("充值订单状态错误")
		}
		if err := EnsureSupplyPackCompletionAllowedTx(tx, topUp); err != nil {
			return err
		}

		if topUp.PaymentMethod == "" {
			topUp.PaymentMethod = "creem"
		}
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		// Creem 普通 SKU 直接使用 Amount 作为 quota；补给包仍按余额充值单位落账。
		if topUp.IsSupplyPack() {
			quota = decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
		} else {
			quota = topUp.Amount
		}

		// 构建更新字段，优先使用邮箱，如果邮箱为空则使用用户名
		updateFields := map[string]interface{}{
			"quota": gorm.Expr("quota + ?", quota),
		}

		// 如果有客户邮箱，尝试更新用户邮箱（仅当用户邮箱为空时）
		if customerEmail != "" {
			// 先检查用户当前邮箱是否为空
			var user User
			err = tx.Where("id = ?", topUp.UserId).First(&user).Error
			if err != nil {
				return err
			}

			// 如果用户邮箱为空，则更新为支付时使用的邮箱。
			//
			// 账单邮箱必须走同一套占用声明：它是支付网关提供的、未经本系统验证的
			// 地址，所以一旦该地址已被其他账户占用（或属于历史冲突组），就**不再写入**，
			// 更不能因此让一笔已经真实付款的订单结算失败。冲突时保持邮箱为空即可，
			// 该地址因此不会成为第二个账户的登录凭据。
			if user.Email == "" {
				if claimErr := ClaimEmailIdentityTx(tx, user.Id, customerEmail); claimErr != nil {
					common.SysLog(fmt.Sprintf("billing email not applied for user %d (order %s): %v",
						user.Id, referenceId, claimErr))
				} else {
					updateFields["email"] = strings.TrimSpace(customerEmail)
				}
			}
		}

		err = tx.Model(&User{}).Where("id = ?", topUp.UserId).Updates(updateFields).Error
		if err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		common.SysError("creem topup failed: " + err.Error())
		return errors.New("充值失败，请稍后重试")
	}
	if quota > 0 {
		ResetWalletQuotaAlertIfRecovered(topUp.UserId, WalletMarketDomestic)
	}

	RecordLog(topUp.UserId, LogTypeTopup, fmt.Sprintf("使用Creem充值成功，充值额度: %v，支付金额：%.2f", quota, topUp.Money))
	RecordSupplyPackSuccessNotice(topUp, int(quota))
	if topUp.ShouldApplyTopupBonus() {
		ApplyTopupBonus(topUp.UserId, quota, fmt.Sprintf("$%.2f", topUp.Money), topUp.TradeNo)
	}
	RecordFirstTopupReferralReward(topUp.UserId, int64(TopUpAffiliateBaseQuota(topUp, int(quota))), topUp.TradeNo)
	RewardInviterForTopup(topUp.UserId, TopUpAffiliateBaseQuota(topUp, int(quota)))
	RecordAnalyticsTopUpSuccess(topUp, quota)

	return nil
}

func RechargeWaffo(tradeNo string) (err error) {
	if tradeNo == "" {
		return errors.New("未提供支付单号")
	}

	var quotaToAdd int
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingPostgreSQL {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := forUpdateTx(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("充值订单不存在")
		}

		if topUp.Status == common.TopUpStatusSuccess {
			return nil // 幂等：已成功直接返回
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("充值订单状态错误")
		}
		if err := EnsureSupplyPackCompletionAllowedTx(tx, topUp); err != nil {
			return err
		}

		dAmount := decimal.NewFromInt(topUp.Amount)
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		quotaToAdd = int(dAmount.Mul(dQuotaPerUnit).IntPart())
		if quotaToAdd <= 0 {
			return errors.New("无效的充值额度")
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		if err := tx.Model(&User{}).Where("id = ?", topUp.UserId).Update("quota", gorm.Expr("quota + ?", quotaToAdd)).Error; err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		common.SysError("waffo topup failed: " + err.Error())
		return errors.New("充值失败，请稍后重试")
	}

	if quotaToAdd > 0 {
		ResetWalletQuotaAlertIfRecovered(topUp.UserId, WalletMarketDomestic)
		RecordLog(topUp.UserId, LogTypeTopup, fmt.Sprintf("Waffo充值成功，充值额度: %v，支付金额: %.2f", logger.FormatQuota(quotaToAdd), topUp.Money))
		RecordSupplyPackSuccessNotice(topUp, quotaToAdd)
		if topUp.ShouldApplyTopupBonus() {
			ApplyTopupBonus(topUp.UserId, int64(quotaToAdd), fmt.Sprintf("¥%.2f", topUp.Money), topUp.TradeNo)
		}
		RecordFirstTopupReferralReward(topUp.UserId, int64(TopUpAffiliateBaseQuota(topUp, quotaToAdd)), topUp.TradeNo)
		RewardInviterForTopup(topUp.UserId, TopUpAffiliateBaseQuota(topUp, quotaToAdd))
		RecordAnalyticsTopUpSuccess(topUp, int64(quotaToAdd))
	}

	return nil
}

func RechargeInfini(referenceId string, amountPaid string, currency string) (err error) {
	if referenceId == "" {
		return errors.New("未提供支付单号")
	}

	paidAmount, err := strconv.ParseFloat(amountPaid, 64)
	if err != nil {
		return errors.New("无效的到账金额")
	}

	var quotaToAdd int
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingPostgreSQL {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := forUpdateTx(tx).Where(refCol+" = ?", referenceId).First(topUp).Error; err != nil {
			return errors.New("充值订单不存在")
		}

		if topUp.PaymentMethod != "infini" {
			common.SysError(fmt.Sprintf("infini webhook 尝试完成非 infini 订单: trade_no=%s, payment_method=%s", topUp.TradeNo, topUp.PaymentMethod))
			return errors.New("充值订单支付渠道不匹配")
		}

		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}
		if topUp.Status != common.TopUpStatusPending {
			return errors.New("充值订单状态错误")
		}
		if err := EnsureSupplyPackCompletionAllowedTx(tx, topUp); err != nil {
			return err
		}

		if math.Abs(paidAmount-topUp.Money) > 0.01 {
			common.SysError(fmt.Sprintf("infini 实际到账金额不匹配: trade_no=%s, expected=%.2f, paid=%.2f, currency=%s", topUp.TradeNo, topUp.Money, paidAmount, currency))
			return errors.New("充值金额不匹配")
		}

		dAmount := decimal.NewFromInt(topUp.Amount)
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		quotaToAdd = int(dAmount.Mul(dQuotaPerUnit).IntPart())
		if quotaToAdd <= 0 {
			return errors.New("无效的充值额度")
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		if err := tx.Model(&User{}).Where("id = ?", topUp.UserId).Update("quota", gorm.Expr("quota + ?", quotaToAdd)).Error; err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		common.SysError("infini topup failed: " + err.Error())
		return err
	}
	if quotaToAdd > 0 {
		ResetWalletQuotaAlertIfRecovered(topUp.UserId, WalletMarketDomestic)
	}

	RecordLog(topUp.UserId, LogTypeTopup, fmt.Sprintf("使用Infini充值成功，充值额度: %v，支付金额：%.2f", logger.FormatQuota(quotaToAdd), topUp.Money))
	RecordSupplyPackSuccessNotice(topUp, quotaToAdd)
	if topUp.ShouldApplyTopupBonus() {
		ApplyTopupBonus(topUp.UserId, int64(quotaToAdd), fmt.Sprintf("$%.2f", topUp.Money), topUp.TradeNo)
	}
	RecordFirstTopupReferralReward(topUp.UserId, int64(TopUpAffiliateBaseQuota(topUp, quotaToAdd)), topUp.TradeNo)
	RewardInviterForTopup(topUp.UserId, TopUpAffiliateBaseQuota(topUp, quotaToAdd))
	RecordAnalyticsTopUpSuccess(topUp, int64(quotaToAdd))
	return nil
}

// RechargePayPal completes a PayPal top-up after the Orders API reports a
// completed capture. PayPal top-ups are currently USD-only so the stored money
// value has one unambiguous settlement currency.
func RechargePayPal(referenceId string, amountPaid string, currency string) (err error) {
	if referenceId == "" {
		return errors.New("未提供支付单号")
	}
	paidAmount, err := decimal.NewFromString(amountPaid)
	if err != nil {
		return errors.New("无效的到账金额")
	}
	if currency != "USD" {
		return errors.New("PayPal 到账币种不匹配")
	}

	var quotaToAdd int
	var completed bool
	topUp := &TopUp{}
	refCol := "`trade_no`"
	if common.UsingPostgreSQL {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := forUpdateTx(tx).Where(refCol+" = ?", referenceId).First(topUp).Error; err != nil {
			return errors.New("充值订单不存在")
		}
		if topUp.PaymentMethod != "paypal" {
			common.SysError(fmt.Sprintf("paypal capture 尝试完成非 paypal 订单: trade_no=%s, payment_method=%s", topUp.TradeNo, topUp.PaymentMethod))
			return errors.New("充值订单支付渠道不匹配")
		}
		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}
		if topUp.Status != common.TopUpStatusPending {
			return errors.New("充值订单状态错误")
		}
		if err := EnsureSupplyPackCompletionAllowedTx(tx, topUp); err != nil {
			return err
		}
		expected := decimal.NewFromFloat(topUp.Money).Round(2)
		if !paidAmount.Round(2).Equal(expected) {
			common.SysError(fmt.Sprintf("paypal 实际到账金额不匹配: trade_no=%s, expected=%s, paid=%s, currency=%s", topUp.TradeNo, expected.StringFixed(2), paidAmount.StringFixed(2), currency))
			return errors.New("充值金额不匹配")
		}

		quotaToAdd = int(decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart())
		if quotaToAdd <= 0 {
			return errors.New("无效的充值额度")
		}
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}
		if err := tx.Model(&User{}).Where("id = ?", topUp.UserId).Update("quota", gorm.Expr("quota + ?", quotaToAdd)).Error; err != nil {
			return err
		}
		completed = true
		return nil
	})
	if err != nil {
		common.SysError("paypal topup failed: " + err.Error())
		return err
	}
	if !completed {
		return nil
	}
	ResetWalletQuotaAlertIfRecovered(topUp.UserId, WalletMarketDomestic)

	RecordLog(topUp.UserId, LogTypeTopup, fmt.Sprintf("使用PayPal充值成功，充值额度: %v，支付金额：%.2f USD", logger.FormatQuota(quotaToAdd), topUp.Money))
	RecordSupplyPackSuccessNotice(topUp, quotaToAdd)
	if topUp.ShouldApplyTopupBonus() {
		ApplyTopupBonus(topUp.UserId, int64(quotaToAdd), fmt.Sprintf("$%.2f", topUp.Money), topUp.TradeNo)
	}
	RecordFirstTopupReferralReward(topUp.UserId, int64(TopUpAffiliateBaseQuota(topUp, quotaToAdd)), topUp.TradeNo)
	RewardInviterForTopup(topUp.UserId, TopUpAffiliateBaseQuota(topUp, quotaToAdd))
	RecordAnalyticsTopUpSuccess(topUp, int64(quotaToAdd))
	return nil
}

// UserTopUpSummary 成功充值汇总：同时保留到账额度口径和实际支付金额口径。
//
// 注意：兑换码（Redemption）不进 top_ups 表，只写一条 LogTypeTopup 日志（见
// model/redemption.go Redeem），所以 SUM 自然只统计真金白银的在线充值，
// 符合"扣除兑换码"的语义。
//
// TotalQuota 是到账额度兼容字段；MoneyCNY/MoneyUSD 才是实际支付金额。不能把
// Money 直接 SUM 成一个数，因为不同支付通道的币种不同。
type UserTopUpSummary struct {
	TotalQuota int64   `json:"total_quota"`
	Count      int64   `json:"count"`
	MoneyCNY   float64 `json:"money_cny"` // epay/alipay/wxpay/... (epay client charges in CNY directly)
	MoneyUSD   float64 `json:"money_usd"` // stripe/infini/waffo/paypal/anyway (USD checkout amount)
}

// FindUserIDsByUsername resolves user IDs matching the exact username across
// both users (including soft-deleted rows) and historical logs (covering
// hard-deleted accounts whose logs and top_ups still remain).
func FindUserIDsByUsername(username string) ([]int, error) {
	trimmed := strings.TrimSpace(username)
	if trimmed == "" || DB == nil {
		return nil, nil
	}
	var ids []int
	if err := DB.Unscoped().Model(&User{}).Where("username = ?", trimmed).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	seen := make(map[int]struct{}, len(ids))
	result := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			result = append(result, id)
		}
	}
	if LOG_DB != nil {
		var logIDs []int
		if err := LOG_DB.Model(&Log{}).Distinct("user_id").Where("username = ? AND user_id > 0", trimmed).Pluck("user_id", &logIDs).Error; err != nil {
			return nil, err
		}
		for _, id := range logIDs {
			if id <= 0 {
				continue
			}
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				result = append(result, id)
			}
		}
	}
	return result, nil
}

// SumAllTopUpsBetween 返回 [start, end] 时间区间内**所有用户**的成功充值合计：
// 到账额度（兼容旧 topup_quota）、实际支付金额分币种、笔数。
//
// 兑换码不进 top_ups 表（同 GetUserTopUpSum 的逻辑），所以这里 SUM 只反映
// 真金白银的在线充值。时间用 complete_time（落账时间）而不是 create_time
// （订单创建时间），避免把"已下单未支付"的订单算进收入。
//
// start/end 都是 Unix 秒；end<=0 视为不限上界（含未来）；start<=0 不限下界。
func SumAllTopUpsBetween(start, end int64, markets ...string) (UserTopUpSummary, error) {
	return sumTopUpsBetween(nil, start, end, markets...)
}

// SumTopUpsForUsersBetween 返回 [start, end] 时间区间内指定用户集合的成功充值合计。
// 当 userIDs 为空时直接返回零值，避免误退化为全平台统计。
func SumTopUpsForUsersBetween(userIDs []int, start, end int64, markets ...string) (UserTopUpSummary, error) {
	if len(userIDs) == 0 {
		return UserTopUpSummary{}, nil
	}
	return sumTopUpsBetween(userIDs, start, end, markets...)
}

func sumTopUpsBetween(userIDs []int, start, end int64, markets ...string) (UserTopUpSummary, error) {
	type row struct {
		DomesticAmount int64
		GlobalQuota    int64
		Count          int64
		MoneyCNY       float64
		MoneyUSD       float64
	}
	var r row
	q := scopeUserTopUpMarket(DB.Model(&TopUp{}).Where("status = ?", common.TopUpStatusSuccess), markets...)
	if len(userIDs) > 0 {
		q = q.Where("user_id IN ?", userIDs)
	}
	if start > 0 {
		q = q.Where("complete_time >= ?", start)
	}
	if end > 0 {
		q = q.Where("complete_time <= ?", end)
	}
	if err := q.Select(
		"COALESCE(SUM(CASE WHEN product_type = 'global_credit' OR product_key = 'enterprise-card-credit' THEN 0 ELSE amount END), 0) AS domestic_amount, " +
			"COALESCE(SUM(CASE WHEN product_type = 'global_credit' OR product_key = 'enterprise-card-credit' THEN amount ELSE 0 END), 0) AS global_quota, " +
			"COUNT(*) AS count, " +
			"COALESCE(SUM(CASE WHEN payment_method IN ('stripe','infini','waffo','paypal','anyway') THEN money ELSE 0 END), 0) AS money_usd, " +
			"COALESCE(SUM(CASE WHEN payment_method NOT IN ('stripe','infini','waffo','paypal','anyway','creem') OR payment_method IS NULL OR payment_method = '' THEN money ELSE 0 END), 0) AS money_cny",
	).
		Scan(&r).Error; err != nil {
		return UserTopUpSummary{}, err
	}
	return UserTopUpSummary{
		TotalQuota: int64(float64(r.DomesticAmount)*common.QuotaPerUnit) + r.GlobalQuota,
		Count:      r.Count,
		MoneyCNY:   r.MoneyCNY,
		MoneyUSD:   r.MoneyUSD,
	}, nil
}

// TopUpPaymentMeta carries verified provider-side payment attributes (such as
// WeChat Pay transaction_id, payer.openid, and bank_type) captured at order
// settlement for auditing and anti-laundering risk detection.
type TopUpPaymentMeta struct {
	ProviderTradeNo string
	PayerID         string
	BankType        string
}

func trimTopUpMetaField(raw string, maxLen int) string {
	v := strings.TrimSpace(raw)
	if maxLen > 0 && len(v) > maxLen {
		return v[:maxLen]
	}
	return v
}

// ApplyTopUpPaymentMeta backfills non-empty provider metadata onto topUp
// without overwriting existing values, clamping lengths to column limits so
// strict-mode databases never reject a real paid settlement.
func ApplyTopUpPaymentMeta(topUp *TopUp, meta *TopUpPaymentMeta) bool {
	if topUp == nil || meta == nil {
		return false
	}
	changed := false
	if v := trimTopUpMetaField(meta.ProviderTradeNo, 64); v != "" && topUp.ProviderTradeNo == "" {
		topUp.ProviderTradeNo = v
		changed = true
	}
	if v := trimTopUpMetaField(meta.PayerID, 128); v != "" && topUp.PayerID == "" {
		topUp.PayerID = v
		changed = true
	}
	if v := trimTopUpMetaField(meta.BankType, 64); v != "" && topUp.BankType == "" {
		topUp.BankType = v
		changed = true
	}
	return changed
}

// FindTopUpByProviderTradeNo looks up a top-up order by the upstream provider
// transaction ID (e.g. WeChat Pay transaction_id or Alipay trade_no).
func FindTopUpByProviderTradeNo(providerTradeNo string) (*TopUp, error) {
	providerTradeNo = strings.TrimSpace(providerTradeNo)
	if providerTradeNo == "" {
		return nil, nil
	}
	var topUp TopUp
	err := DB.Where("provider_trade_no = ?", providerTradeNo).First(&topUp).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &topUp, nil
}

// ListDistinctTopUpPayerIDs returns sorted distinct non-empty payer IDs from
// settled top-up orders for userID on paymentMethod since sinceUnix.
func ListDistinctTopUpPayerIDs(userID int, paymentMethod string, sinceUnix int64) ([]string, error) {
	return listDistinctTopUpPayerIDsWithDB(DB, userID, paymentMethod, sinceUnix)
}

func listDistinctTopUpPayerIDsWithDB(tx *gorm.DB, userID int, paymentMethod string, sinceUnix int64) ([]string, error) {
	if tx == nil || userID <= 0 || strings.TrimSpace(paymentMethod) == "" {
		return nil, nil
	}
	var payerIDs []string
	q := tx.Model(&TopUp{}).
		Distinct("payer_id").
		Where("user_id = ? AND payment_method = ? AND status = ? AND payer_id <> ''",
			userID, paymentMethod, common.TopUpStatusSuccess)
	if sinceUnix > 0 {
		q = q.Where("complete_time >= ?", sinceUnix)
	}
	if err := q.Order("payer_id ASC").Pluck("payer_id", &payerIDs).Error; err != nil {
		return nil, err
	}
	return payerIDs, nil
}

// ListDistinctTopUpUserIDsByPayerID returns sorted distinct user IDs that
// settled top-ups with payerID on paymentMethod since sinceUnix.
func ListDistinctTopUpUserIDsByPayerID(paymentMethod, payerID string, sinceUnix int64) ([]int, error) {
	paymentMethod = strings.TrimSpace(paymentMethod)
	payerID = strings.TrimSpace(payerID)
	if paymentMethod == "" || payerID == "" {
		return nil, nil
	}
	var userIDs []int
	q := DB.Model(&TopUp{}).
		Distinct("user_id").
		Where("payment_method = ? AND payer_id = ? AND status = ?",
			paymentMethod, payerID, common.TopUpStatusSuccess)
	if sinceUnix > 0 {
		q = q.Where("complete_time >= ?", sinceUnix)
	}
	if err := q.Order("user_id ASC").Pluck("user_id", &userIDs).Error; err != nil {
		return nil, err
	}
	return userIDs, nil
}

// FirstSuccessfulTopUpIDForUserPayerSince returns the lowest top_ups.id matching
// (userID, paymentMethod, payerID) since sinceUnix.
func FirstSuccessfulTopUpIDForUserPayerSince(userID int, paymentMethod, payerID string, sinceUnix int64) (int, error) {
	paymentMethod = strings.TrimSpace(paymentMethod)
	payerID = strings.TrimSpace(payerID)
	if userID <= 0 || paymentMethod == "" || payerID == "" {
		return 0, nil
	}
	var agg struct {
		MinID int `gorm:"column:min_id"`
	}
	q := DB.Model(&TopUp{}).
		Select("COALESCE(MIN(id), 0) AS min_id").
		Where("user_id = ? AND payment_method = ? AND payer_id = ? AND status = ?",
			userID, paymentMethod, payerID, common.TopUpStatusSuccess)
	if sinceUnix > 0 {
		q = q.Where("complete_time >= ?", sinceUnix)
	}
	if err := q.Scan(&agg).Error; err != nil {
		return 0, err
	}
	return agg.MinID, nil
}

func countPendingDirectTopUpsWithDB(tx *gorm.DB, userID int, paymentMethods []string, sinceUnix int64) (int64, error) {
	if tx == nil || userID <= 0 || len(paymentMethods) == 0 {
		return 0, nil
	}
	var count int64
	q := tx.Model(&TopUp{}).
		Where("user_id = ? AND payment_method IN ? AND status = ?",
			userID, paymentMethods, common.TopUpStatusPending)
	if sinceUnix > 0 {
		q = q.Where("create_time >= ?", sinceUnix)
	}
	if err := q.Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func summarizePendingTopUpsSinceWithDB(tx *gorm.DB, userID int, paymentMethods []string, sinceUnix int64) (int64, float64, error) {
	if tx == nil || userID <= 0 || len(paymentMethods) == 0 {
		return 0, 0, nil
	}
	var agg struct {
		Count      int64   `gorm:"column:cnt"`
		TotalMoney float64 `gorm:"column:total_money"`
	}
	q := tx.Model(&TopUp{}).
		Select("COUNT(*) AS cnt, COALESCE(SUM(money), 0) AS total_money").
		Where("user_id = ? AND payment_method IN ? AND status = ?",
			userID, paymentMethods, common.TopUpStatusPending)
	if sinceUnix > 0 {
		q = q.Where("create_time >= ?", sinceUnix)
	}
	if err := q.Scan(&agg).Error; err != nil {
		return 0, 0, err
	}
	return agg.Count, agg.TotalMoney, nil
}

func summarizeSuccessfulTopUpsSinceWithDB(tx *gorm.DB, userID int, paymentMethods []string, sinceUnix int64) (int64, float64, error) {
	if tx == nil || userID <= 0 || len(paymentMethods) == 0 {
		return 0, 0, nil
	}
	var agg struct {
		Count      int64   `gorm:"column:cnt"`
		TotalMoney float64 `gorm:"column:total_money"`
	}
	q := tx.Model(&TopUp{}).
		Select("COUNT(*) AS cnt, COALESCE(SUM(money), 0) AS total_money").
		Where("user_id = ? AND payment_method IN ? AND status = ?",
			userID, paymentMethods, common.TopUpStatusSuccess)
	if sinceUnix > 0 {
		q = q.Where("complete_time >= ?", sinceUnix)
	}
	if err := q.Scan(&agg).Error; err != nil {
		return 0, 0, err
	}
	return agg.Count, agg.TotalMoney, nil
}

// ListPendingTopUpsByUser returns pending orders for userID across
// paymentMethods (excluding excludeTradeNo) ordered newest-first for best-effort
// cancellation when an account is auto-disabled by payment risk controls.
func ListPendingTopUpsByUser(userID int, paymentMethods []string, excludeTradeNo string, limit int) ([]TopUp, error) {
	if userID <= 0 || len(paymentMethods) == 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var orders []TopUp
	q := DB.Where("user_id = ? AND payment_method IN ? AND status = ?",
		userID, paymentMethods, common.TopUpStatusPending)
	if trimmed := strings.TrimSpace(excludeTradeNo); trimmed != "" {
		q = q.Where("trade_no <> ?", trimmed)
	}
	if err := q.Order("id DESC").Limit(limit).Find(&orders).Error; err != nil {
		return nil, err
	}
	return orders, nil
}

// DisableUserIfEnabledNonAdmin atomically transitions an enabled non-admin user
// to disabled in a single conditional UPDATE.
func DisableUserIfEnabledNonAdmin(userID int) (bool, error) {
	if userID <= 0 {
		return false, errors.New("invalid user id")
	}
	res := DB.Model(&User{}).
		Where("id = ? AND status = ? AND role < ?", userID, common.UserStatusEnabled, common.RoleAdminUser).
		Update("status", common.UserStatusDisabled)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

type DirectPaymentRiskRejectCode string

const (
	DirectRiskOK                  DirectPaymentRiskRejectCode = ""
	DirectRiskRejectUserDisabled  DirectPaymentRiskRejectCode = "user_disabled"
	DirectRiskRejectMultiPayer    DirectPaymentRiskRejectCode = "multi_payer"
	DirectRiskRejectPendingFlood  DirectPaymentRiskRejectCode = "pending_flood"
	DirectRiskRejectLowUsageCount DirectPaymentRiskRejectCode = "low_usage_repeat"
	DirectRiskRejectLowUsageDaily DirectPaymentRiskRejectCode = "low_usage_daily_cap"
)

type DirectTopUpRiskLimitConfig struct {
	DirectMethods          []string
	LowUsageQuotaThreshold int64
	LookbackSinceUnix      int64
	PendingSinceUnix       int64
	LivePendingSinceUnix   int64
	Paid24hSinceUnix       int64
	MaxPendingOrders       int64
	LowUsageMaxOrders24h   int64
	LowUsageMaxCNY24h      float64
	MultiPayerLowUsageLim  int
	MultiPayerActiveLim    int
	IsPack                 bool
}

type DirectTopUpRiskResult struct {
	RejectCode      DirectPaymentRiskRejectCode
	TriggeredMethod string
	DistinctPayers  int
	PendingCount    int64
	PaidCount24h    int64
	PaidMoney24h    float64
	UsedQuota       int64
}

func evaluateDirectCreateRiskLockedTx(tx *gorm.DB, userID int, requestMoney float64, cfg DirectTopUpRiskLimitConfig) (*DirectTopUpRiskResult, error) {
	profile, err := getUserPaymentRiskProfileWithDB(tx, userID)
	if err != nil {
		return nil, err
	}
	if profile.Status != common.UserStatusEnabled {
		return &DirectTopUpRiskResult{
			RejectCode: DirectRiskRejectUserDisabled,
			UsedQuota:  profile.TotalUsedQuota,
		}, nil
	}
	if profile.Role >= common.RoleAdminUser || profile.PaymentRiskExempt {
		return &DirectTopUpRiskResult{RejectCode: DirectRiskOK, UsedQuota: profile.TotalUsedQuota}, nil
	}

	effectiveLookback := EffectiveDirectRiskWindowStart(cfg.LookbackSinceUnix, profile.PaymentRiskResetAt)
	effectivePending := EffectiveDirectRiskWindowStart(cfg.PendingSinceUnix, profile.PaymentRiskResetAt)
	effectivePaid24h := EffectiveDirectRiskWindowStart(cfg.Paid24hSinceUnix, profile.PaymentRiskResetAt)
	effectiveLivePending := EffectiveDirectRiskWindowStart(cfg.LivePendingSinceUnix, profile.PaymentRiskResetAt)

	// Advanced users (RoleAdvancedUser) are manually promoted trusted customers
	// and bypass the new-account/low-usage 24h cap while keeping active-tier
	// multi-payer protections.
	isLowUsage := profile.Role < common.RoleAdvancedUser && profile.TotalUsedQuota < cfg.LowUsageQuotaThreshold
	multiPayerLimit := cfg.MultiPayerActiveLim
	if isLowUsage {
		multiPayerLimit = cfg.MultiPayerLowUsageLim
	}
	for _, method := range cfg.DirectMethods {
		payers, pErr := listDistinctTopUpPayerIDsWithDB(tx, userID, method, effectiveLookback)
		if pErr != nil {
			return nil, pErr
		}
		if len(payers) >= multiPayerLimit {
			return &DirectTopUpRiskResult{
				RejectCode:      DirectRiskRejectMultiPayer,
				TriggeredMethod: method,
				DistinctPayers:  len(payers),
				UsedQuota:       profile.TotalUsedQuota,
			}, nil
		}
	}

	pendingCount, err := countPendingDirectTopUpsWithDB(tx, userID, cfg.DirectMethods, effectivePending)
	if err != nil {
		return nil, err
	}
	if pendingCount >= cfg.MaxPendingOrders {
		return &DirectTopUpRiskResult{
			RejectCode:   DirectRiskRejectPendingFlood,
			PendingCount: pendingCount,
			UsedQuota:    profile.TotalUsedQuota,
		}, nil
	}

	if !cfg.IsPack && isLowUsage {
		paidCount24h, paidMoney24h, err := summarizeSuccessfulTopUpsSinceWithDB(tx, userID, cfg.DirectMethods, effectivePaid24h)
		if err != nil {
			return nil, err
		}
		livePendingCount, livePendingMoney, err := summarizePendingTopUpsSinceWithDB(tx, userID, cfg.DirectMethods, effectiveLivePending)
		if err != nil {
			return nil, err
		}
		if paidCount24h+livePendingCount >= cfg.LowUsageMaxOrders24h {
			return &DirectTopUpRiskResult{
				RejectCode:   DirectRiskRejectLowUsageCount,
				PaidCount24h: paidCount24h + livePendingCount,
				PaidMoney24h: paidMoney24h + livePendingMoney,
				UsedQuota:    profile.TotalUsedQuota,
			}, nil
		}
		projected := decimal.NewFromFloat(paidMoney24h).
			Add(decimal.NewFromFloat(livePendingMoney)).
			Add(decimal.NewFromFloat(requestMoney))
		if projected.GreaterThan(decimal.NewFromFloat(cfg.LowUsageMaxCNY24h)) {
			return &DirectTopUpRiskResult{
				RejectCode:   DirectRiskRejectLowUsageDaily,
				PaidCount24h: paidCount24h + livePendingCount,
				PaidMoney24h: paidMoney24h + livePendingMoney,
				UsedQuota:    profile.TotalUsedQuota,
			}, nil
		}
	}

	return &DirectTopUpRiskResult{RejectCode: DirectRiskOK, UsedQuota: profile.TotalUsedQuota}, nil
}

// directOrderSQLiteMu serializes direct-order creation transactions on SQLite
// (which omits FOR UPDATE and would otherwise hit SQLITE_BUSY/deadlock under bursts).
// MySQL and PostgreSQL rely on lockSupplyPackUserScope row locks instead.
var directOrderSQLiteMu sync.Mutex

func lockDirectOrderCreationIfSQLite(db *gorm.DB) func() {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == "sqlite" {
		directOrderSQLiteMu.Lock()
		return directOrderSQLiteMu.Unlock
	}
	return func() {}
}

// CreateDirectTopUpWithRiskLimit locks the user row, checks all anti-laundering
// caps + supply-pack caps, and inserts the pending TopUp atomically in a single
// DB transaction.
func CreateDirectTopUpWithRiskLimit(topUp *TopUp, cfg DirectTopUpRiskLimitConfig) (*DirectTopUpRiskResult, error) {
	if topUp == nil {
		return nil, errors.New("top up is nil")
	}
	unlock := lockDirectOrderCreationIfSQLite(DB)
	defer unlock()
	var result *DirectTopUpRiskResult
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockSupplyPackUserScope(tx, topUp.UserId); err != nil {
			return err
		}
		res, evalErr := evaluateDirectCreateRiskLockedTx(tx, topUp.UserId, topUp.Money, cfg)
		if evalErr != nil {
			return evalErr
		}
		result = res
		if res.RejectCode != DirectRiskOK {
			return nil
		}
		return createTopUpWithSupplyPackLimitLockedTx(tx, topUp)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// UserPaymentRiskProfile aggregates account role, status, payment-risk overrides,
// and total consumption across domestic (users) and enterprise/global (user_wallets) balances.
type UserPaymentRiskProfile struct {
	UserID             int
	Username           string
	Role               int
	Status             int
	PaymentRiskExempt  bool
	PaymentRiskResetAt int64
	TotalUsedQuota     int64
	TotalRequestCount  int64
}

func GetUserPaymentRiskProfile(userID int) (UserPaymentRiskProfile, error) {
	return getUserPaymentRiskProfileWithDB(DB, userID)
}

func getUserPaymentRiskProfileWithDB(tx *gorm.DB, userID int) (UserPaymentRiskProfile, error) {
	if tx == nil || userID <= 0 {
		return UserPaymentRiskProfile{}, errors.New("invalid user id")
	}
	var user User
	if err := tx.Select("id", "username", "role", "status", "used_quota", "request_count", "payment_risk_exempt", "payment_risk_reset_at").
		First(&user, userID).Error; err != nil {
		return UserPaymentRiskProfile{}, err
	}
	profile := UserPaymentRiskProfile{
		UserID:             user.Id,
		Username:           user.Username,
		Role:               user.Role,
		Status:             user.Status,
		PaymentRiskExempt:  user.PaymentRiskExempt,
		PaymentRiskResetAt: user.PaymentRiskResetAt,
		TotalUsedQuota:     int64(user.UsedQuota),
		TotalRequestCount:  int64(user.RequestCount),
	}
	var walletAgg struct {
		UsedQuota    int64 `gorm:"column:used_quota"`
		RequestCount int64 `gorm:"column:request_count"`
	}
	err := tx.Model(&UserWallet{}).
		Select("COALESCE(SUM(used_quota), 0) AS used_quota, COALESCE(SUM(request_count), 0) AS request_count").
		Where("user_id = ?", userID).
		Scan(&walletAgg).Error
	if err == nil {
		profile.TotalUsedQuota += walletAgg.UsedQuota
		profile.TotalRequestCount += walletAgg.RequestCount
	} else if tx.Migrator().HasTable(&UserWallet{}) {
		return UserPaymentRiskProfile{}, err
	}
	return profile, nil
}

// EffectiveDirectRiskWindowStart returns the inclusive Unix-second lower bound
// for direct-payment risk windows after an admin risk reset. When resetAt falls
// within [baseSince, now], adding 1 second guarantees orders settled at or
// before the reset second are excluded while subsequent orders are counted.
func EffectiveDirectRiskWindowStart(baseSince, resetAt int64) int64 {
	if resetAt > 0 && resetAt >= baseSince {
		return resetAt + 1
	}
	return baseSince
}

// UpdateUserPaymentRiskControl atomically updates a user's payment-risk
// whitelist flag, advances payment_risk_reset_at (preserving all historical
// audit records while clearing active checkout blocks), and optionally
// re-enables a disabled user account.
func UpdateUserPaymentRiskControl(userID int, exempt *bool, resetNow bool, reEnable bool, nowUnix int64) (UserPaymentRiskProfile, bool, error) {
	if userID <= 0 {
		return UserPaymentRiskProfile{}, false, errors.New("invalid user id")
	}
	if nowUnix <= 0 {
		nowUnix = common.GetTimestamp()
	}
	var profile UserPaymentRiskProfile
	reEnabled := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := forUpdateTx(tx).
			Select("id", "username", "role", "status", "payment_risk_exempt", "payment_risk_reset_at").
			Where("id = ?", userID).
			First(&user).Error; err != nil {
			return err
		}
		updates := map[string]any{}
		if exempt != nil {
			updates["payment_risk_exempt"] = *exempt
		}
		if resetNow {
			if nowUnix <= user.PaymentRiskResetAt {
				nowUnix = user.PaymentRiskResetAt + 1
			}
			updates["payment_risk_reset_at"] = nowUnix
		}
		if reEnable && user.Status == common.UserStatusDisabled {
			updates["status"] = common.UserStatusEnabled
			reEnabled = true
		}
		if len(updates) > 0 {
			if err := tx.Model(&User{}).Where("id = ?", userID).Updates(updates).Error; err != nil {
				return err
			}
		}
		var pErr error
		profile, pErr = getUserPaymentRiskProfileWithDB(tx, userID)
		return pErr
	})
	if err != nil {
		return UserPaymentRiskProfile{}, false, err
	}
	return profile, reEnabled, nil
}
