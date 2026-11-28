package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm/clause"
)

const globalTopupBillingKeyPrefix = "topup:"

func completedPaymentStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case PaymentStatusPaid, PaymentStatusPartiallyRefunded:
		return true
	default:
		return false
	}
}

func globalTopupCompletionBillingKey(tradeNo string) string {
	return globalTopupBillingKeyPrefix + strings.TrimSpace(tradeNo)
}

func recordGlobalTopupCompletionEffectsByTransactionID(transactionID int) error {
	if transactionID <= 0 {
		return nil
	}
	var payment PaymentTransaction
	if err := DB.First(&payment, transactionID).Error; err != nil {
		return err
	}
	// A completion event replayed after a full refund has no success projection
	// left to repair. Treat it as a terminal no-op so providers do not retry a
	// permanent business state as if it were an infrastructure failure.
	if !completedPaymentStatus(payment.Status) {
		return nil
	}
	var topUp TopUp
	if err := DB.First(&topUp, payment.TopUpID).Error; err != nil {
		return err
	}
	return recordGlobalTopupCompletionEffects(&payment, &topUp)
}

// BackfillGlobalTopupCompletionEffects reconstructs the user-visible receipt
// and analytics projection for an already-credited global payment. It never
// changes either wallet and is safe to replay for the same trade number.
func BackfillGlobalTopupCompletionEffects(tradeNo string) error {
	tradeNo = strings.TrimSpace(tradeNo)
	if tradeNo == "" {
		return errors.New("trade number is required")
	}
	var topUp TopUp
	if err := DB.Where("trade_no = ?", tradeNo).First(&topUp).Error; err != nil {
		return err
	}
	var payment PaymentTransaction
	if err := DB.Where("top_up_id = ?", topUp.Id).First(&payment).Error; err != nil {
		return err
	}
	return recordGlobalTopupCompletionEffects(&payment, &topUp)
}

func recordGlobalTopupCompletionEffects(payment *PaymentTransaction, topUp *TopUp) error {
	if payment == nil || topUp == nil || payment.Id <= 0 || topUp.Id <= 0 {
		return errors.New("global top-up completion facts are required")
	}
	if payment.TopUpID != topUp.Id || payment.UserID != topUp.UserId {
		return errors.New("global top-up completion facts do not match")
	}
	if strings.TrimSpace(topUp.TradeNo) == "" {
		return errors.New("global top-up trade number is required")
	}
	if !(payment.Market == WalletMarketGlobal && topUp.ProductType == "global_credit") && !validEnterpriseCardPayment(payment, topUp) {
		return errors.New("global top-up completion effects require a global credit order")
	}
	if !completedPaymentStatus(payment.Status) || topUp.Status != common.TopUpStatusSuccess {
		return errors.New("global top-up has not completed")
	}
	if payment.PaymentCurrency != "USD" || payment.PaymentAmountMinor <= 0 || payment.QuotaGranted <= 0 {
		return errors.New("global top-up payment facts are invalid")
	}
	if LOG_DB == nil {
		return errors.New("log database is unavailable")
	}

	createdAt := payment.PaidAt
	if createdAt <= 0 {
		createdAt = topUp.CompleteTime
	}
	if createdAt <= 0 {
		createdAt = common.GetTimestamp()
	}
	siteVariant := strings.TrimSpace(payment.SiteVariant)
	if siteVariant == "" {
		siteVariant = WalletMarketGlobal
	}
	billingKey := globalTopupCompletionBillingKey(topUp.TradeNo)
	var username string
	if err := DB.Model(&User{}).Select("username").Where("id = ?", payment.UserID).Scan(&username).Error; err != nil {
		return err
	}
	currency, content := "USD", fmt.Sprintf("Added USD %s in credits via %s.", QuotaUSDLabel(payment.QuotaGranted), payment.Provider)
	if payment.Market == WalletMarketEnterprise {
		currency = "CNY"
		content = fmt.Sprintf("国际银行卡充值到账 ¥%s（实付 USD %s）。", EnterpriseCardCreditValue(payment.QuotaGranted), FormatUSDMinor(payment.PaymentAmountMinor))
	}
	log := &Log{
		UserId:          payment.UserID,
		Username:        username,
		CreatedAt:       createdAt,
		Type:            LogTypeTopup,
		Content:         content,
		Quota:           int(payment.QuotaGranted),
		RequestId:       topUp.TradeNo,
		Market:          payment.Market,
		SiteVariant:     siteVariant,
		EntryHost:       payment.EntryHost,
		TokenSiteScope:  payment.Market,
		PricebookID:     payment.PricebookID,
		BillingCurrency: currency,
		BillingKey:      &billingKey,
		Other: common.MapToJsonStr(map[string]interface{}{
			"trade_no":              topUp.TradeNo,
			"provider":              payment.Provider,
			"provider_order_id":     payment.ProviderOrderID,
			"provider_payment_id":   payment.ProviderPaymentID,
			"payment_method":        payment.PaymentMethod,
			"payment_network":       payment.PaymentNetwork,
			"payer_address":         payment.PayerAddress,
			"provider_tx_hash":      payment.ProviderTxHash,
			"payment_amount_minor":  payment.PaymentAmountMinor,
			"payment_currency":      payment.PaymentCurrency,
			"fx_rate_snapshot":      payment.FXRateSnapshot,
			"credit_currency":       currency,
			"quota_granted":         payment.QuotaGranted,
			"recharge_pay_rate_bps": payment.RechargePayRateBps,
			"strong_attribution":    payment.StrongAttribution,
			"source":                payment.Source,
			"medium":                payment.Medium,
			"campaign":              payment.Campaign,
			"click_id":              payment.ClickID,
			"billing_observed":      true,
			"billing_source":        "wallet_topup",
		}),
	}
	if err := LOG_DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "billing_key"}},
		DoNothing: true,
	}).Create(log).Error; err != nil {
		return err
	}
	return RecordAnalyticsGlobalTopUpSuccess(payment, topUp)
}
