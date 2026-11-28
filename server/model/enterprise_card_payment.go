package model

import (
	"errors"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const EnterpriseCardCreditProductID = "enterprise-card-credit"

// EnterpriseCardQuota converts verified USD cents using this order's frozen
// USD/CNY quote. Wallet precision is one quota unit; there is no recharge bonus.
func EnterpriseCardQuota(paidMinor int64, fxSnapshot string) (int64, error) {
	fx, err := decimal.NewFromString(strings.TrimSpace(fxSnapshot))
	if err != nil || !fx.IsPositive() || paidMinor <= 0 || common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
		return 0, errors.New("invalid enterprise card quote")
	}
	quota := decimal.NewFromInt(paidMinor).Div(decimal.NewFromInt(100)).Mul(fx).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Truncate(0)
	if !quota.IsPositive() || quota.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, errors.New("enterprise card amount is outside the supported range")
	}
	return quota.IntPart(), nil
}

func EnterpriseCardCreditValue(quota int64) string {
	if quota <= 0 || common.QuotaPerUnit <= 0 {
		return "0"
	}
	return decimal.NewFromInt(quota).Div(decimal.NewFromFloat(common.QuotaPerUnit)).String()
}

type EnterpriseCardOrder struct {
	ProviderProductID   string
	UserID              int
	IntendedAmountMinor int64
	FXRateSnapshot      string
	SiteVariant         string
	EntryHost           string
}

func CreateEnterpriseCardOrder(order EnterpriseCardOrder) (*PaymentTransaction, *TopUp, error) {
	if order.UserID <= 0 || !strings.HasPrefix(order.ProviderProductID, "PRD") || (order.SiteVariant != "enterprise" && order.SiteVariant != "beeftv") {
		return nil, nil, errors.New("invalid enterprise card order")
	}
	quoteQuota, err := EnterpriseCardQuota(order.IntendedAmountMinor, order.FXRateSnapshot)
	if err != nil {
		return nil, nil, err
	}
	now := common.GetTimestamp()
	topUp := &TopUp{
		UserId: order.UserID, Amount: quoteQuota, Money: float64(order.IntendedAmountMinor) / 100,
		TradeNo: "enterprise_" + common.GetUUID(), PaymentMethod: "anyway", CreateTime: now,
		Status: common.TopUpStatusPending, ProductType: TopUpProductTypeEnterpriseCredit,
		ProductKey: EnterpriseCardCreditProductID, ProductName: "国际银行卡充值", EntryHost: order.EntryHost,
		ProductPayAmount: order.IntendedAmountMinor,
	}
	payment := &PaymentTransaction{
		UserID: order.UserID, Provider: "anyway", ProviderProductID: order.ProviderProductID, PaymentMethod: constant.AnywayPaymentMethodCard,
		Market: WalletMarketEnterprise, SiteVariant: order.SiteVariant, PricebookID: "enterprise_cny_v1",
		ProductID: EnterpriseCardCreditProductID, PaymentCurrency: "USD", PaymentAmountMinor: order.IntendedAmountMinor, QuotaGranted: quoteQuota, Status: PaymentStatusPending,
		RechargePayRateBps: RechargePayRateFullBps, FXRateSnapshot: order.FXRateSnapshot,
		FXSource: "USDExchangeRate", FXStatus: "quote_frozen", EntryHost: order.EntryHost, CreatedAt: now,
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		// Identity exists independently of the account's mutable resource group.
		var user User
		if err := tx.Select("id").First(&user, order.UserID).Error; err != nil {
			return err
		}
		if err := tx.Create(topUp).Error; err != nil {
			return err
		}
		payment.TopUpID = topUp.Id
		if err := tx.Create(payment).Error; err != nil {
			return err
		}
		return freezeAffiliateForTopUpTx(tx, topUp, payment)
	})
	if err != nil {
		return nil, nil, err
	}
	return payment, topUp, nil
}

func validEnterpriseCardPayment(payment *PaymentTransaction, topUp *TopUp) bool {
	return payment.Market == WalletMarketEnterprise && topUp.WalletMarket() == WalletMarketEnterprise &&
		payment.UserID == topUp.UserId && payment.ProductID == EnterpriseCardCreditProductID &&
		topUp.ProductKey == EnterpriseCardCreditProductID && payment.PaymentMethod == constant.AnywayPaymentMethodCard &&
		payment.RechargePayRateBps == RechargePayRateFullBps && payment.PaymentCurrency == "USD"
}

// Decorate history without changing the legacy Epay amount storage contract.
func PopulateEnterpriseCardTopUpDetails(topUps []*TopUp) {
	for _, order := range topUps {
		if order.WalletMarket() == WalletMarketEnterprise && order.PaymentMethod == "anyway" && order.ProductKey == EnterpriseCardCreditProductID {
			order.PaymentCurrency = "USD"
			order.CreditCurrency = "CNY"
			order.CreditAmount = EnterpriseCardCreditValue(order.Amount)
		}
	}
}
