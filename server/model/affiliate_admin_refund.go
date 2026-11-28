package model

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	affiliateAdminRefundReasonMaxRunes = 255
	affiliateAdminRefundIdempotencyMin = 16
	affiliateAdminRefundIdempotencyMax = 80
)

var (
	ErrAffiliateAdminRefundNotAllowed          = errors.New("该订单不支持在此登记退款")
	ErrAffiliateAdminRefundIdempotencyConflict = errors.New("该幂等键已用于其他退款登记，请重新打开后重试")
	ErrAffiliateAdminRefundStaleAmount         = errors.New("退款金额不能低于已登记的累计退款")
)

// AffiliateAdminRefundFact records an already-completed provider refund for
// channels that have no verified refund webhook. It never issues a provider
// refund and never changes the user's regular wallet.
type AffiliateAdminRefundFact struct {
	Id                int    `json:"id"`
	TopUpID           int    `json:"top_up_id" gorm:"not null;index;uniqueIndex:ux_aff_admin_refund_topup_key,priority:1"`
	TradeNo           string `json:"trade_no" gorm:"type:varchar(255);not null;index"`
	Market            string `json:"market" gorm:"type:varchar(16);not null;index"`
	PaymentMethod     string `json:"payment_method" gorm:"type:varchar(50);not null;default:''"`
	Currency          string `json:"currency" gorm:"type:varchar(16);not null"`
	OriginalPayMinor  int64  `json:"original_pay_minor" gorm:"not null"`
	RefundAmountMinor int64  `json:"refund_amount_minor" gorm:"not null"`
	Reason            string `json:"reason" gorm:"type:varchar(255);not null"`
	IdempotencyKey    string `json:"-" gorm:"type:varchar(80);not null;uniqueIndex:ux_aff_admin_refund_topup_key,priority:2"`
	AdminId           int    `json:"admin_id" gorm:"not null;index"`
	CreatedAt         int64  `json:"created_at" gorm:"bigint;index"`
}

func (AffiliateAdminRefundFact) TableName() string {
	return "affiliate_admin_refund_facts"
}

type AffiliateAdminRefundFactResult struct {
	Fact     *AffiliateAdminRefundFact `json:"fact"`
	Replayed bool                      `json:"replayed"`
}

func adminAffiliateRefundAllowed(topUp *TopUp, payment *PaymentTransaction) bool {
	if topUp == nil {
		return false
	}
	market := topUp.WalletMarket()
	method := strings.ToLower(strings.TrimSpace(topUp.PaymentMethod))
	if market == WalletMarketEnterprise {
		return method != "" && method != "stripe" && method != "paypal" && method != "anyway"
	}
	if market == WalletMarketGlobal {
		if payment != nil && strings.EqualFold(payment.Provider, "anyway") {
			return true
		}
		return method == "anyway"
	}
	return false
}

func currencyMinorFromAmount(amount float64) (int64, error) {
	if !isFiniteFloat(amount) || amount <= 0 {
		return 0, errors.New("退款金额必须大于 0")
	}
	scaled := decimal.NewFromFloat(amount).Mul(decimal.NewFromInt(100)).Round(0)
	if scaled.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, errors.New("退款金额超出允许范围")
	}
	minor := scaled.IntPart()
	if minor <= 0 {
		return 0, errors.New("退款金额必须大于 0")
	}
	return minor, nil
}

func originalPayMinorFromOrder(topUp *TopUp, payment *PaymentTransaction) int64 {
	if payment != nil && payment.PaymentAmountMinor > 0 {
		return payment.PaymentAmountMinor
	}
	if topUp == nil || !isFiniteFloat(topUp.Money) || topUp.Money <= 0 {
		return 0
	}
	return decimal.NewFromFloat(topUp.Money).Mul(decimal.NewFromInt(100)).Round(0).IntPart()
}

func latestAdminRefundMinorWithDB(tx *gorm.DB, topUpID int) (int64, error) {
	var latest int64
	err := tx.Model(&AffiliateAdminRefundFact{}).
		Where("top_up_id = ?", topUpID).
		Select("COALESCE(MAX(refund_amount_minor), 0)").
		Scan(&latest).Error
	return latest, err
}

func normalizeAffiliateAdminRefundReason(reason string) (string, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" {
		return "", errors.New("退款原因不能为空")
	}
	runes := []rune(reason)
	if len(runes) > affiliateAdminRefundReasonMaxRunes {
		return "", fmt.Errorf("退款原因不能超过 %d 个字符", affiliateAdminRefundReasonMaxRunes)
	}
	return reason, nil
}

func RecordAdminAffiliateRefundFact(
	adminId int,
	tradeNo string,
	refundAmount float64,
	reason string,
	idempotencyKey string,
) (*AffiliateAdminRefundFactResult, error) {
	if adminId <= 0 {
		return nil, errors.New("无效管理员")
	}
	tradeNo = strings.TrimSpace(tradeNo)
	if tradeNo == "" {
		return nil, errors.New("未提供订单号")
	}
	var err error
	reason, err = normalizeAffiliateAdminRefundReason(reason)
	if err != nil {
		return nil, err
	}
	idempotencyKey, err = normalizeAffiliateRequestIdempotencyKey(idempotencyKey)
	if err != nil {
		return nil, err
	}
	if idempotencyKey == "" {
		return nil, errors.New("无效的幂等键")
	}
	refundMinor, err := currencyMinorFromAmount(refundAmount)
	if err != nil {
		return nil, err
	}

	result := &AffiliateAdminRefundFactResult{}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var topUp TopUp
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("trade_no = ?", tradeNo).
			First(&topUp).Error; findErr != nil {
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				return errors.New("充值订单不存在")
			}
			return findErr
		}
		if topUp.Status != common.TopUpStatusSuccess {
			return errors.New("只能登记已支付成功订单的退款")
		}

		var payment *PaymentTransaction
		var storedPayment PaymentTransaction
		if payErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("top_up_id = ?", topUp.Id).
			First(&storedPayment).Error; payErr == nil {
			payment = &storedPayment
		} else if !errors.Is(payErr, gorm.ErrRecordNotFound) {
			return payErr
		}
		if !adminAffiliateRefundAllowed(&topUp, payment) {
			return ErrAffiliateAdminRefundNotAllowed
		}

		originalPayMinor := originalPayMinorFromOrder(&topUp, payment)
		if originalPayMinor <= 0 {
			return errors.New("订单支付金额无效")
		}
		if refundMinor > originalPayMinor {
			return errors.New("退款金额不能超过原支付金额")
		}

		currency := AffiliateCurrencyForMarket(topUp.WalletMarket())
		if payment != nil && strings.TrimSpace(payment.PaymentCurrency) != "" {
			currency = strings.ToUpper(strings.TrimSpace(payment.PaymentCurrency))
		}

		var existing AffiliateAdminRefundFact
		existingErr := tx.Where("top_up_id = ? AND idempotency_key = ?", topUp.Id, idempotencyKey).
			First(&existing).Error
		if existingErr == nil {
			if existing.RefundAmountMinor != refundMinor ||
				existing.Reason != reason ||
				existing.AdminId != adminId {
				return ErrAffiliateAdminRefundIdempotencyConflict
			}
			result.Fact = &existing
			result.Replayed = true
			return nil
		}
		if !errors.Is(existingErr, gorm.ErrRecordNotFound) {
			return existingErr
		}

		previousMinor, err := latestAdminRefundMinorWithDB(tx, topUp.Id)
		if err != nil {
			return err
		}
		if payment != nil && payment.RefundAmountMinor > previousMinor {
			previousMinor = payment.RefundAmountMinor
		}
		if refundMinor < previousMinor {
			return ErrAffiliateAdminRefundStaleAmount
		}

		fact := &AffiliateAdminRefundFact{
			TopUpID:           topUp.Id,
			TradeNo:           topUp.TradeNo,
			Market:            topUp.WalletMarket(),
			PaymentMethod:     strings.TrimSpace(topUp.PaymentMethod),
			Currency:          currency,
			OriginalPayMinor:  originalPayMinor,
			RefundAmountMinor: refundMinor,
			Reason:            reason,
			IdempotencyKey:    idempotencyKey,
			AdminId:           adminId,
			CreatedAt:         common.GetTimestamp(),
		}
		if err := tx.Create(fact).Error; err != nil {
			if isUniqueConstraintError(err) {
				return ErrAffiliateAdminRefundIdempotencyConflict
			}
			return err
		}

		if payment != nil && strings.EqualFold(payment.Provider, "anyway") {
			status := PaymentStatusPartiallyRefunded
			if refundMinor == payment.PaymentAmountMinor {
				status = PaymentStatusRefunded
			}
			now := common.GetTimestamp()
			if err := tx.Model(&PaymentTransaction{}).Where("id = ?", payment.Id).Updates(map[string]interface{}{
				"refund_currency":     currency,
				"refund_amount_minor": refundMinor,
				"status":              status,
				"refunded_at":         now,
			}).Error; err != nil {
				return err
			}
			if err := reverseAffiliateForPaymentRefundTx(tx, payment, previousMinor, refundMinor, fmt.Sprintf("admin_refund:%d:%s", topUp.Id, idempotencyKey)); err != nil {
				return err
			}
		} else {
			deltaMinor := refundMinor - previousMinor
			if deltaMinor > 0 {
				if err := reverseOverseasAffiliateTx(
					tx,
					topUp.Id,
					originalPayMinor,
					deltaMinor,
					refundMinor,
					fmt.Sprintf("admin_refund:%d:%s", topUp.Id, idempotencyKey),
				); err != nil {
					return err
				}
			}
		}

		if err := CancelPendingFirstTopupRewardForOrderTx(tx, topUp.Id, "order_refunded"); err != nil {
			return err
		}

		result.Fact = fact
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !result.Replayed {
		common.SysLog(fmt.Sprintf(
			"admin affiliate refund fact recorded: admin_id=%d trade_no=%s market=%s refund_minor=%d reason=%q",
			adminId,
			tradeNo,
			result.Fact.Market,
			result.Fact.RefundAmountMinor,
			reason,
		))
	}
	return result, nil
}
