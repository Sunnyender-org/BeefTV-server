package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	PaymentStatusPending           = "pending"
	PaymentStatusPaid              = "paid"
	PaymentStatusPartiallyRefunded = "partially_refunded"
	PaymentStatusRefunded          = "refunded"
	PaymentStatusFailed            = "failed"
	PaymentEventProcessed          = "processed"
	PaymentEventRejected           = "rejected"
	PaymentEventIgnored            = "ignored"
	GlobalFlexibleCreditProductID  = "global-credit-flexible"
)

type PaymentTransaction struct {
	ProviderCheckoutID    string `json:"provider_checkout_id,omitempty" gorm:"type:varchar(128);index"`
	ProviderProductID     string `json:"provider_product_id,omitempty" gorm:"type:varchar(128)"`
	Id                    int    `json:"id"`
	UserID                int    `json:"user_id" gorm:"index;not null"`
	TopUpID               int    `json:"top_up_id" gorm:"uniqueIndex;not null"`
	Provider              string `json:"provider" gorm:"type:varchar(32);index;not null"`
	ProviderOrderID       string `json:"provider_order_id" gorm:"type:varchar(128);index"`
	ProviderPaymentID     string `json:"provider_payment_id" gorm:"type:varchar(128);index"`
	PaymentMethod         string `json:"payment_method" gorm:"type:varchar(32);index"`
	PaymentNetwork        string `json:"payment_network" gorm:"type:varchar(64);index"`
	PayerAddress          string `json:"payer_address" gorm:"type:varchar(255)"`
	ProviderTxHash        string `json:"provider_tx_hash" gorm:"type:varchar(255);index"`
	Market                string `json:"market" gorm:"type:varchar(16);index;not null"`
	SiteVariant           string `json:"site_variant" gorm:"type:varchar(16);index;not null"`
	PricebookID           string `json:"pricebook_id" gorm:"type:varchar(64);index;not null"`
	ProductID             string `json:"product_id" gorm:"type:varchar(64);index;not null"`
	PaymentCurrency       string `json:"payment_currency" gorm:"type:varchar(16);index;not null"`
	PaymentAmountMinor    int64  `json:"payment_amount_minor" gorm:"not null"`
	FeeCurrency           string `json:"fee_currency" gorm:"type:varchar(16)"`
	FeeAmountMinor        int64  `json:"fee_amount_minor"`
	RefundCurrency        string `json:"refund_currency" gorm:"type:varchar(16)"`
	RefundAmountMinor     int64  `json:"refund_amount_minor"`
	SettlementCurrency    string `json:"settlement_currency" gorm:"type:varchar(16)"`
	SettlementAmountMinor int64  `json:"settlement_amount_minor"`
	FXRateSnapshot        string `json:"fx_rate_snapshot" gorm:"type:varchar(64)"`
	FXSource              string `json:"fx_source" gorm:"type:varchar(64)"`
	FXStatus              string `json:"fx_status" gorm:"type:varchar(32);index;not null"`
	QuotaGranted          int64  `json:"quota_granted" gorm:"not null"`
	RechargePayRateBps    int    `json:"recharge_pay_rate_bps" gorm:"not null;default:0"`
	Status                string `json:"status" gorm:"type:varchar(32);index;not null"`
	RiskStatus            string `json:"risk_status" gorm:"type:varchar(32);index"`
	Source                string `json:"source" gorm:"type:varchar(128);index"`
	Medium                string `json:"medium" gorm:"type:varchar(128);index"`
	Campaign              string `json:"campaign" gorm:"type:varchar(128);index"`
	ClickID               string `json:"click_id" gorm:"type:varchar(128);index"`
	EntryHost             string `json:"entry_host" gorm:"type:varchar(255);index"`
	StrongAttribution     bool   `json:"strong_attribution" gorm:"index;not null;default:false"`
	CreatedAt             int64  `json:"created_at" gorm:"bigint;index;not null"`
	PaidAt                int64  `json:"paid_at" gorm:"bigint;index"`
	RefundedAt            int64  `json:"refunded_at" gorm:"bigint;index"`
}

type PaymentEvent struct {
	Id              int    `json:"id"`
	Provider        string `json:"provider" gorm:"type:varchar(32);uniqueIndex:idx_payment_provider_event,priority:1;not null"`
	ProviderEventID string `json:"provider_event_id" gorm:"type:varchar(128);uniqueIndex:idx_payment_provider_event,priority:2;not null"`
	TransactionID   int    `json:"transaction_id" gorm:"index"`
	EventType       string `json:"event_type" gorm:"type:varchar(64);index;not null"`
	Status          string `json:"status" gorm:"type:varchar(32);index;not null"`
	FailureCode     string `json:"failure_code" gorm:"type:varchar(64)"`
	PayloadDigest   string `json:"payload_digest" gorm:"type:varchar(64);not null"`
	CreatedAt       int64  `json:"created_at" gorm:"bigint;index;not null"`
	ProcessedAt     int64  `json:"processed_at" gorm:"bigint;index"`
}

type GlobalPaymentOrder struct {
	UserID             int
	Provider           string
	PaymentMethod      string
	ProductID          string
	PaymentAmountMinor int64
	PaymentCurrency    string
	QuotaGranted       int64
	Source             string
	Medium             string
	Campaign           string
	ClickID            string
	EntryHost          string
}

func CreateGlobalPaymentOrder(order GlobalPaymentOrder) (*PaymentTransaction, *TopUp, error) {
	order.Provider = strings.ToLower(strings.TrimSpace(order.Provider))
	order.PaymentMethod = strings.ToLower(strings.TrimSpace(order.PaymentMethod))
	if order.Provider == "" {
		order.Provider = "stripe"
	}
	if order.Provider != "stripe" && order.Provider != "paypal" && order.Provider != "anyway" {
		return nil, nil, errors.New("unsupported global payment provider")
	}
	if order.Provider == "anyway" {
		if order.PaymentMethod == "" {
			order.PaymentMethod = constant.AnywayPaymentMethodCard
		}
		if order.PaymentMethod != constant.AnywayPaymentMethodCard && order.PaymentMethod != constant.AnywayPaymentMethodCrypto {
			return nil, nil, errors.New("unsupported Anyway payment method")
		}
	}
	flexibleAnyway := order.Provider == "anyway" && order.ProductID == GlobalFlexibleCreditProductID
	if order.UserID <= 0 || order.ProductID == "" ||
		(!flexibleAnyway && order.PaymentAmountMinor <= 0) ||
		(flexibleAnyway && (order.PaymentAmountMinor != 0 || order.QuotaGranted != 0)) {
		return nil, nil, errors.New("invalid global payment order")
	}
	order.PaymentCurrency = strings.ToUpper(strings.TrimSpace(order.PaymentCurrency))
	if order.PaymentCurrency != "USD" {
		return nil, nil, errors.New("global pricebook only accepts USD")
	}
	tradeNo := "global_" + common.GetUUID()
	createdAt := common.GetTimestamp()
	var transaction *PaymentTransaction
	var topUp *TopUp
	err := DB.Transaction(func(tx *gorm.DB) error {
		payRateBps, lookupErr := lookupRechargePayRateBps(tx, order.UserID)
		if lookupErr != nil {
			return lookupErr
		}
		quotaGranted := int64(0)
		if !flexibleAnyway {
			quota, quotaErr := QuotaGrantedFromPaidMinor(order.PaymentAmountMinor, payRateBps)
			if quotaErr != nil {
				return quotaErr
			}
			quotaGranted = quota
		}
		topUp = &TopUp{
			UserId:           order.UserID,
			Amount:           quotaGranted,
			Money:            float64(order.PaymentAmountMinor) / 100,
			TradeNo:          tradeNo,
			PaymentMethod:    order.Provider,
			CreateTime:       createdAt,
			Status:           common.TopUpStatusPending,
			ProductType:      "global_credit",
			ProductKey:       order.ProductID,
			ProductName:      order.ProductID,
			ProductPayAmount: order.PaymentAmountMinor,
		}
		if err := tx.Create(topUp).Error; err != nil {
			return err
		}
		transaction = &PaymentTransaction{
			UserID: order.UserID, Provider: order.Provider, Market: "global", SiteVariant: "global",
			PricebookID: "global_usd_v1", ProductID: order.ProductID, PaymentMethod: order.PaymentMethod,
			PaymentCurrency: order.PaymentCurrency, PaymentAmountMinor: order.PaymentAmountMinor,
			QuotaGranted: quotaGranted, RechargePayRateBps: payRateBps,
			Status: PaymentStatusPending, FXStatus: "pending_fx",
			Source: NormalizeAnalyticsSource(order.Source), Medium: strings.TrimSpace(order.Medium),
			Campaign: strings.TrimSpace(order.Campaign), ClickID: strings.TrimSpace(order.ClickID),
			EntryHost: strings.TrimSpace(order.EntryHost), CreatedAt: createdAt,
		}
		transaction.StrongAttribution = transaction.Source == "g2m" && (transaction.Campaign != "" || transaction.ClickID != "")
		transaction.TopUpID = topUp.Id
		if err := tx.Create(transaction).Error; err != nil {
			return err
		}
		return freezeAffiliateForTopUpTx(tx, topUp, transaction)
	})
	if err != nil {
		return nil, nil, err
	}
	return transaction, topUp, nil
}

func SetPaymentProviderOrderID(transactionID int, providerOrderID string) error {
	return DB.Model(&PaymentTransaction{}).Where("id = ? AND status = ?", transactionID, PaymentStatusPending).
		Update("provider_order_id", strings.TrimSpace(providerOrderID)).Error
}

func SetPaymentProviderOrderIDByReference(provider string, referenceID string, providerOrderID string) error {
	provider = strings.ToLower(strings.TrimSpace(provider))
	providerOrderID = strings.TrimSpace(providerOrderID)
	if provider == "" || strings.TrimSpace(referenceID) == "" || providerOrderID == "" {
		return errors.New("invalid payment provider order facts")
	}
	return DB.Model(&PaymentTransaction{}).
		Where("provider = ? AND top_up_id IN (?)", provider, DB.Model(&TopUp{}).Select("id").Where("trade_no = ?", referenceID)).
		Where("provider_order_id = ? OR provider_order_id = ''", providerOrderID).
		Update("provider_order_id", providerOrderID).Error
}

func CountPendingPaymentTransactions(provider string) (int64, error) {
	var count int64
	err := DB.Model(&PaymentTransaction{}).
		Where("provider = ? AND status = ?", strings.ToLower(strings.TrimSpace(provider)), PaymentStatusPending).
		Count(&count).Error
	return count, err
}

func PaymentFactExistsByProviderPaymentID(provider string, providerPaymentID string) (bool, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	providerPaymentID = strings.TrimSpace(providerPaymentID)
	if provider == "" || providerPaymentID == "" {
		return false, nil
	}
	var count int64
	err := DB.Model(&PaymentTransaction{}).
		Where("provider = ? AND provider_payment_id = ?", provider, providerPaymentID).
		Count(&count).Error
	return count > 0, err
}

func PaymentFactExistsByProviderOrderID(provider string, providerOrderID string) (bool, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	providerOrderID = strings.TrimSpace(providerOrderID)
	if provider == "" || providerOrderID == "" {
		return false, nil
	}
	var count int64
	err := DB.Model(&PaymentTransaction{}).
		Where("provider = ? AND provider_order_id = ?", provider, providerOrderID).
		Count(&count).Error
	return count > 0, err
}

type PaymentCompletionEventInput struct {
	EventID               string
	EventType             string
	ReferenceID           string
	ProviderOrderID       string
	ProviderPaymentID     string
	PaymentMethod         string
	PaymentNetwork        string
	PayerAddress          string
	ProviderTxHash        string
	AmountMinor           int64
	Currency              string
	FeeAmountMinor        int64
	FeeCurrency           string
	SettlementAmountMinor int64
	SettlementCurrency    string
	FXStatus              string
	PayloadDigest         string
}

type StripePaymentEventInput = PaymentCompletionEventInput
type PayPalPaymentEventInput = PaymentCompletionEventInput
type AnywayPaymentEventInput = PaymentCompletionEventInput

func ApplyStripePaymentEvent(input StripePaymentEventInput) (credited bool, replayed bool, err error) {
	return applyPaymentCompletionEvent("stripe", input)
}

func ApplyPayPalPaymentEvent(input PayPalPaymentEventInput) (credited bool, replayed bool, err error) {
	return applyPaymentCompletionEvent("paypal", input)
}

func ApplyAnywayPaymentEvent(input AnywayPaymentEventInput) (credited bool, replayed bool, err error) {
	return applyPaymentCompletionEvent("anyway", input)
}

func applyPaymentCompletionEvent(provider string, input PaymentCompletionEventInput) (credited bool, replayed bool, err error) {
	input.EventID = strings.TrimSpace(input.EventID)
	input.Currency = strings.ToUpper(strings.TrimSpace(input.Currency))
	input.FeeCurrency = strings.ToUpper(strings.TrimSpace(input.FeeCurrency))
	input.SettlementCurrency = strings.ToUpper(strings.TrimSpace(input.SettlementCurrency))
	input.FXStatus = strings.ToLower(strings.TrimSpace(input.FXStatus))
	input.PaymentMethod = strings.ToLower(strings.TrimSpace(input.PaymentMethod))
	input.PaymentNetwork = strings.TrimSpace(input.PaymentNetwork)
	input.PayerAddress = strings.TrimSpace(input.PayerAddress)
	input.ProviderTxHash = strings.TrimSpace(input.ProviderTxHash)
	if input.EventID == "" || input.ReferenceID == "" || input.PayloadDigest == "" {
		return false, false, fmt.Errorf("incomplete %s event", provider)
	}
	var processErr error
	var effectTransactionID int
	var creditedUserID int
	var creditedMarket string
	err = DB.Transaction(func(tx *gorm.DB) error {
		event := &PaymentEvent{
			Provider: provider, ProviderEventID: input.EventID, EventType: input.EventType,
			Status: PaymentEventIgnored, PayloadDigest: input.PayloadDigest, CreatedAt: common.GetTimestamp(),
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(event)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			replayed = true
			var existing PaymentEvent
			if err := tx.Where("provider = ? AND provider_event_id = ?", provider, input.EventID).First(&existing).Error; err != nil {
				return err
			}
			if existing.Status == PaymentEventProcessed && existing.TransactionID > 0 {
				effectTransactionID = existing.TransactionID
			}
			return nil
		}

		var topUp TopUp
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("trade_no = ?", input.ReferenceID).First(&topUp).Error; findErr != nil {
			processErr = errors.New("payment order not found")
			event.Status, event.FailureCode = PaymentEventRejected, "order_not_found"
			return tx.Save(event).Error
		}
		var payment PaymentTransaction
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("top_up_id = ?", topUp.Id).First(&payment).Error; findErr != nil {
			processErr = errors.New("payment fact not found")
			event.Status, event.FailureCode = PaymentEventRejected, "fact_not_found"
			return tx.Save(event).Error
		}
		event.TransactionID = payment.Id
		if payment.Provider != provider || topUp.PaymentMethod != provider {
			processErr = errors.New("payment provider mismatch")
			event.Status, event.FailureCode = PaymentEventRejected, "provider_mismatch"
			return tx.Save(event).Error
		}
		if payment.ProviderOrderID != "" && input.ProviderOrderID != "" && payment.ProviderOrderID != input.ProviderOrderID {
			processErr = errors.New("provider order mismatch")
			event.Status, event.FailureCode = PaymentEventRejected, "provider_order_mismatch"
			return tx.Save(event).Error
		}
		storedPaymentMethod := payment.PaymentMethod
		if provider == "anyway" && storedPaymentMethod == "" {
			storedPaymentMethod = constant.AnywayPaymentMethodCard
		}
		if input.PaymentMethod != "" && storedPaymentMethod != "" && storedPaymentMethod != input.PaymentMethod {
			processErr = errors.New("payment method mismatch")
			event.Status, event.FailureCode = PaymentEventRejected, "payment_method_mismatch"
			return tx.Save(event).Error
		}
		if payment.Status != PaymentStatusPending || topUp.Status != common.TopUpStatusPending {
			event.Status = PaymentEventIgnored
			event.FailureCode = "terminal_order"
			event.ProcessedAt = common.GetTimestamp()
			if completedPaymentStatus(payment.Status) && topUp.Status == common.TopUpStatusSuccess {
				effectTransactionID = payment.Id
			}
			return tx.Save(event).Error
		}
		if payment.PaymentCurrency != input.Currency {
			processErr = errors.New("payment currency mismatch")
			event.Status, event.FailureCode = PaymentEventRejected, "currency_mismatch"
			return tx.Save(event).Error
		}
		enterpriseCard := provider == "anyway" && payment.ProductID == EnterpriseCardCreditProductID
		if (payment.Market == WalletMarketEnterprise || enterpriseCard) && !validEnterpriseCardPayment(&payment, &topUp) {
			processErr = errors.New("enterprise card payment facts mismatch")
			event.Status, event.FailureCode = PaymentEventRejected, "market_mismatch"
			return tx.Save(event).Error
		}
		if provider == "anyway" && payment.ProductID == GlobalFlexibleCreditProductID &&
			payment.Status == PaymentStatusPending && payment.PaymentAmountMinor == 0 && payment.QuotaGranted == 0 {
			quota, quotaErr := QuotaGrantedFromPaidMinor(input.AmountMinor, payment.RechargePayRateBps)
			if quotaErr != nil {
				processErr = quotaErr
				event.Status, event.FailureCode = PaymentEventRejected, "amount_out_of_range"
				return tx.Save(event).Error
			}
			payment.PaymentAmountMinor = input.AmountMinor
			payment.QuotaGranted = quota
			topUp.Amount = quota
			topUp.Money = float64(input.AmountMinor) / 100
			topUp.ProductPayAmount = input.AmountMinor
			if err := tx.Model(&PaymentTransaction{}).Where("id = ?", payment.Id).Updates(map[string]interface{}{
				"payment_amount_minor": input.AmountMinor,
				"quota_granted":        quota,
			}).Error; err != nil {
				return err
			}
			if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]interface{}{
				"amount":             quota,
				"money":              topUp.Money,
				"product_pay_amount": input.AmountMinor,
			}).Error; err != nil {
				return err
			}
		}
		if payment.PaymentAmountMinor != input.AmountMinor {
			processErr = errors.New("payment amount mismatch")
			event.Status, event.FailureCode = PaymentEventRejected, "amount_mismatch"
			return tx.Save(event).Error
		}
		if input.FeeAmountMinor < 0 || input.SettlementAmountMinor < 0 ||
			(input.FeeAmountMinor > 0 && input.FeeCurrency == "") ||
			(input.SettlementAmountMinor > 0 && input.SettlementCurrency == "") {
			processErr = errors.New("payment settlement facts invalid")
			event.Status, event.FailureCode = PaymentEventRejected, "settlement_mismatch"
			return tx.Save(event).Error
		}
		now := common.GetTimestamp()
		if err := IncreaseUserQuotaWithBizLotTx(tx, payment.UserID, payment.Market, int(payment.QuotaGranted), "", BizCreditLotSourceTopUp, "topup:"+topUp.TradeNo); err != nil {
			return err
		}
		if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]interface{}{
			"status": common.TopUpStatusSuccess, "complete_time": now,
		}).Error; err != nil {
			return err
		}
		paymentUpdates := map[string]interface{}{
			"status": PaymentStatusPaid, "paid_at": now, "provider_payment_id": strings.TrimSpace(input.ProviderPaymentID),
		}
		if providerOrderID := strings.TrimSpace(input.ProviderOrderID); providerOrderID != "" {
			paymentUpdates["provider_order_id"] = providerOrderID
		}
		if input.FeeCurrency != "" {
			paymentUpdates["fee_currency"] = input.FeeCurrency
			paymentUpdates["fee_amount_minor"] = input.FeeAmountMinor
		}
		if input.SettlementCurrency != "" {
			paymentUpdates["settlement_currency"] = input.SettlementCurrency
			paymentUpdates["settlement_amount_minor"] = input.SettlementAmountMinor
		}
		if input.FXStatus != "" {
			paymentUpdates["fx_status"] = input.FXStatus
		}
		if input.PaymentMethod != "" {
			paymentUpdates["payment_method"] = input.PaymentMethod
		}
		if input.PaymentNetwork != "" {
			paymentUpdates["payment_network"] = input.PaymentNetwork
		}
		if input.PayerAddress != "" {
			paymentUpdates["payer_address"] = input.PayerAddress
		}
		if input.ProviderTxHash != "" {
			paymentUpdates["provider_tx_hash"] = input.ProviderTxHash
		}
		if err := tx.Model(&PaymentTransaction{}).Where("id = ?", payment.Id).Updates(paymentUpdates).Error; err != nil {
			return err
		}
		if err := AwardFrozenAffiliateForTopUpWithDB(tx, &topUp); err != nil {
			return err
		}
		event.Status = PaymentEventProcessed
		event.ProcessedAt = now
		if err := tx.Save(event).Error; err != nil {
			return err
		}
		effectTransactionID = payment.Id
		creditedUserID = payment.UserID
		creditedMarket = payment.Market
		credited = true
		return nil
	})
	if err != nil {
		return false, false, err
	}
	if processErr != nil {
		return false, false, processErr
	}
	if credited {
		ResetWalletQuotaAlertIfRecovered(creditedUserID, creditedMarket)
	}
	if effectTransactionID > 0 {
		if effectErr := recordGlobalTopupCompletionEffectsByTransactionID(effectTransactionID); effectErr != nil {
			return credited, replayed, fmt.Errorf("%w: record global top-up completion effects: %v", ErrDatabase, effectErr)
		}
		applyPaymentCompletionBonusesByTransactionID(effectTransactionID)
	}
	return credited, replayed, nil
}

func applyPaymentCompletionBonusesByTransactionID(transactionID int) {
	if transactionID <= 0 || DB == nil {
		return
	}
	var payment PaymentTransaction
	if err := DB.First(&payment, transactionID).Error; err != nil {
		return
	}
	if !completedPaymentStatus(payment.Status) || payment.QuotaGranted <= 0 {
		return
	}
	var topUp TopUp
	if err := DB.First(&topUp, payment.TopUpID).Error; err != nil || topUp.Status != common.TopUpStatusSuccess {
		return
	}
	if topUp.ShouldApplyTopupBonus() {
		moneyDesc := fmt.Sprintf("$%s", FormatUSDMinor(payment.PaymentAmountMinor))
		if payment.Market == WalletMarketEnterprise && payment.ProductID == EnterpriseCardCreditProductID {
			moneyDesc = fmt.Sprintf("USD %s（折合 ¥%s）", FormatUSDMinor(payment.PaymentAmountMinor), EnterpriseCardCreditValue(payment.QuotaGranted))
		}
		ApplyTopupBonus(payment.UserID, payment.QuotaGranted, moneyDesc, topUp.TradeNo)
	}
	RecordFirstTopupReferralReward(payment.UserID, payment.QuotaGranted, topUp.TradeNo)
	NotifyBizTopUpCompleted(&topUp, payment.QuotaGranted)
}

type PaymentRefundEventInput struct {
	EventID           string
	EventType         string
	ProviderPaymentID string
	RefundAmountMinor int64
	Currency          string
	PayloadDigest     string
}

type StripeRefundEventInput = PaymentRefundEventInput
type PayPalRefundEventInput = PaymentRefundEventInput

func ApplyStripeRefundEvent(input StripeRefundEventInput) (replayed bool, err error) {
	return applyPaymentRefundEvent("stripe", input, true)
}

func ApplyPayPalRefundEvent(input PayPalRefundEventInput) (replayed bool, err error) {
	return applyPaymentRefundEvent("paypal", input, false)
}

func applyPaymentRefundEvent(provider string, input PaymentRefundEventInput, cumulativeAmount bool) (replayed bool, err error) {
	input.EventID = strings.TrimSpace(input.EventID)
	input.ProviderPaymentID = strings.TrimSpace(input.ProviderPaymentID)
	input.Currency = strings.ToUpper(strings.TrimSpace(input.Currency))
	if input.EventID == "" || input.ProviderPaymentID == "" || input.RefundAmountMinor <= 0 || input.PayloadDigest == "" {
		return false, fmt.Errorf("incomplete %s refund event", provider)
	}
	var processErr error
	err = DB.Transaction(func(tx *gorm.DB) error {
		event := &PaymentEvent{Provider: provider, ProviderEventID: input.EventID, EventType: input.EventType,
			Status: PaymentEventIgnored, PayloadDigest: input.PayloadDigest, CreatedAt: common.GetTimestamp()}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(event)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			replayed = true
			return nil
		}
		var payment PaymentTransaction
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("provider = ? AND provider_payment_id = ?", provider, input.ProviderPaymentID).First(&payment).Error; findErr != nil {
			processErr = errors.New("payment fact not found")
			event.Status, event.FailureCode = PaymentEventRejected, "fact_not_found"
			return tx.Save(event).Error
		}
		event.TransactionID = payment.Id
		previousRefundMinor := payment.RefundAmountMinor
		refundAmountMinor := input.RefundAmountMinor
		if !cumulativeAmount {
			refundAmountMinor += payment.RefundAmountMinor
		}
		if payment.PaymentCurrency != input.Currency || refundAmountMinor > payment.PaymentAmountMinor {
			processErr = errors.New("refund facts mismatch")
			event.Status, event.FailureCode = PaymentEventRejected, "refund_mismatch"
			return tx.Save(event).Error
		}
		if payment.Status != PaymentStatusPaid && payment.Status != PaymentStatusPartiallyRefunded && payment.Status != PaymentStatusRefunded {
			processErr = errors.New("payment is not refundable")
			event.Status, event.FailureCode = PaymentEventRejected, "invalid_payment_state"
			return tx.Save(event).Error
		}
		if cumulativeAmount && refundAmountMinor < previousRefundMinor {
			event.Status = PaymentEventIgnored
			event.FailureCode = "stale_refund"
			event.ProcessedAt = common.GetTimestamp()
			return tx.Save(event).Error
		}
		status := PaymentStatusPartiallyRefunded
		if refundAmountMinor == payment.PaymentAmountMinor {
			status = PaymentStatusRefunded
		}
		now := common.GetTimestamp()
		if updateErr := tx.Model(&PaymentTransaction{}).Where("id = ?", payment.Id).Updates(map[string]interface{}{
			"refund_currency": input.Currency, "refund_amount_minor": refundAmountMinor,
			"status": status, "refunded_at": now,
		}).Error; updateErr != nil {
			return updateErr
		}
		if reverseErr := reverseAffiliateForPaymentRefundTx(tx, &payment, previousRefundMinor, refundAmountMinor, provider+":"+input.EventID); reverseErr != nil {
			return reverseErr
		}
		if cancelErr := CancelPendingFirstTopupRewardForOrderTx(tx, payment.TopUpID, "order_refunded"); cancelErr != nil {
			return cancelErr
		}
		event.Status, event.ProcessedAt = PaymentEventProcessed, now
		return tx.Save(event).Error
	})
	if err != nil {
		return false, err
	}
	return replayed, processErr
}

func ApplyStripeDisputeEvent(input StripeRefundEventInput) (replayed bool, err error) {
	return applyPaymentDisputeEvent("stripe", input)
}

func ApplyPayPalDisputeEvent(input PayPalRefundEventInput) (replayed bool, err error) {
	return applyPaymentDisputeEvent("paypal", input)
}

func applyPaymentDisputeEvent(provider string, input PaymentRefundEventInput) (replayed bool, err error) {
	input.EventID = strings.TrimSpace(input.EventID)
	input.ProviderPaymentID = strings.TrimSpace(input.ProviderPaymentID)
	if input.EventID == "" || input.ProviderPaymentID == "" || input.PayloadDigest == "" {
		return false, fmt.Errorf("incomplete %s dispute event", provider)
	}
	var processErr error
	err = DB.Transaction(func(tx *gorm.DB) error {
		event := &PaymentEvent{Provider: provider, ProviderEventID: input.EventID, EventType: input.EventType,
			Status: PaymentEventIgnored, PayloadDigest: input.PayloadDigest, CreatedAt: common.GetTimestamp()}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(event)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			replayed = true
			return nil
		}
		var payment PaymentTransaction
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("provider = ? AND provider_payment_id = ?", provider, input.ProviderPaymentID).First(&payment).Error; findErr != nil {
			processErr = errors.New("payment fact not found")
			event.Status, event.FailureCode = PaymentEventRejected, "fact_not_found"
			return tx.Save(event).Error
		}
		event.TransactionID = payment.Id
		now := common.GetTimestamp()
		if updateErr := tx.Model(&PaymentTransaction{}).Where("id = ?", payment.Id).Update("risk_status", "disputed").Error; updateErr != nil {
			return updateErr
		}
		if cancelErr := CancelPendingFirstTopupRewardForOrderTx(tx, payment.TopUpID, "order_disputed"); cancelErr != nil {
			return cancelErr
		}
		event.Status, event.ProcessedAt = PaymentEventProcessed, now
		return tx.Save(event).Error
	})
	if err != nil {
		return false, err
	}
	return replayed, processErr
}

func ApplyStripePaymentFailureEvent(input StripePaymentEventInput) (replayed bool, err error) {
	return applyPaymentFailureEvent("stripe", input)
}

func ApplyPayPalPaymentFailureEvent(input PayPalPaymentEventInput) (replayed bool, err error) {
	return applyPaymentFailureEvent("paypal", input)
}

func ApplyAnywayPaymentFailureEvent(input AnywayPaymentEventInput) (replayed bool, err error) {
	return applyPaymentFailureEvent("anyway", input)
}

func applyPaymentFailureEvent(provider string, input PaymentCompletionEventInput) (replayed bool, err error) {
	input.EventID = strings.TrimSpace(input.EventID)
	if input.EventID == "" || input.ReferenceID == "" || input.PayloadDigest == "" {
		return false, fmt.Errorf("incomplete %s failure event", provider)
	}
	var processErr error
	err = DB.Transaction(func(tx *gorm.DB) error {
		event := &PaymentEvent{
			Provider: provider, ProviderEventID: input.EventID, EventType: input.EventType,
			Status: PaymentEventIgnored, PayloadDigest: input.PayloadDigest, CreatedAt: common.GetTimestamp(),
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(event)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			replayed = true
			return nil
		}
		var topUp TopUp
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("trade_no = ?", input.ReferenceID).First(&topUp).Error; findErr != nil {
			processErr = errors.New("payment order not found")
			event.Status, event.FailureCode = PaymentEventRejected, "order_not_found"
			return tx.Save(event).Error
		}
		var payment PaymentTransaction
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("top_up_id = ?", topUp.Id).First(&payment).Error; findErr != nil {
			processErr = errors.New("payment fact not found")
			event.Status, event.FailureCode = PaymentEventRejected, "fact_not_found"
			return tx.Save(event).Error
		}
		event.TransactionID = payment.Id
		if payment.Provider != provider || topUp.PaymentMethod != provider {
			processErr = errors.New("payment provider mismatch")
			event.Status, event.FailureCode = PaymentEventRejected, "provider_mismatch"
			return tx.Save(event).Error
		}
		if payment.ProviderOrderID != "" && input.ProviderOrderID != "" && payment.ProviderOrderID != input.ProviderOrderID {
			processErr = errors.New("provider order mismatch")
			event.Status, event.FailureCode = PaymentEventRejected, "provider_order_mismatch"
			return tx.Save(event).Error
		}
		now := common.GetTimestamp()
		if payment.Status == PaymentStatusPending && topUp.Status == common.TopUpStatusPending {
			if err := tx.Model(&PaymentTransaction{}).Where("id = ?", payment.Id).Update("status", PaymentStatusFailed).Error; err != nil {
				return err
			}
			if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", common.TopUpStatusExpired).Error; err != nil {
				return err
			}
			event.Status = PaymentEventProcessed
		} else {
			event.Status, event.FailureCode = PaymentEventIgnored, "terminal_order"
		}
		event.ProcessedAt = now
		return tx.Save(event).Error
	})
	if err != nil {
		return false, err
	}
	return replayed, processErr
}

type G2MStrongAttributionPreview struct {
	Currency          string `json:"currency"`
	GrossAmountMinor  int64  `json:"gross_amount_minor"`
	RefundAmountMinor int64  `json:"refund_amount_minor"`
	FeeAmountMinor    int64  `json:"fee_amount_minor"`
	NetAmountMinor    int64  `json:"net_amount_minor"`
	PaidOrders        int64  `json:"paid_orders"`
}

func GetG2MStrongAttributionPreview() (G2MStrongAttributionPreview, error) {
	var result G2MStrongAttributionPreview
	result.Currency = "USD"
	err := DB.Model(&PaymentTransaction{}).
		Select("COUNT(*) AS paid_orders, COALESCE(SUM(payment_amount_minor), 0) AS gross_amount_minor, COALESCE(SUM(refund_amount_minor), 0) AS refund_amount_minor, COALESCE(SUM(fee_amount_minor), 0) AS fee_amount_minor").
		Where("market = ? AND strong_attribution = ? AND status IN ?", "global", true, []string{PaymentStatusPaid, PaymentStatusPartiallyRefunded, PaymentStatusRefunded}).
		Scan(&result).Error
	result.NetAmountMinor = result.GrossAmountMinor - result.RefundAmountMinor - result.FeeAmountMinor
	if result.NetAmountMinor < 0 {
		return result, fmt.Errorf("invalid negative G2M net amount")
	}
	return result, err
}
