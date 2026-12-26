package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	epayOrderQueryTimeout = 8 * time.Second
	epayOrderQueryMaxBody = 1 << 20

	epayReconcileTickInterval = time.Minute
	epayReconcileMinAge       = 90 * time.Second
	epayReconcileMaxAge       = 24 * time.Hour
	epayReconcileBatchSize    = 50
)

type epayOrderQueryResponse struct {
	Code         int    `json:"code"`
	Message      string `json:"msg"`
	PartnerID    string `json:"pid"`
	TradeNo      string `json:"trade_no"`
	ServiceTrade string `json:"out_trade_no"`
	Type         string `json:"type"`
	Money        string `json:"money"`
	Status       int    `json:"status"`
}

type epayOrderQueryWireResponse struct {
	Code         json.RawMessage `json:"code"`
	Message      json.RawMessage `json:"msg"`
	PartnerID    json.RawMessage `json:"pid"`
	TradeNo      json.RawMessage `json:"trade_no"`
	ServiceTrade json.RawMessage `json:"out_trade_no"`
	Type         json.RawMessage `json:"type"`
	Money        json.RawMessage `json:"money"`
	Status       json.RawMessage `json:"status"`
}

type reconcileEpayTopUpRequest struct {
	TradeNo string `json:"trade_no"`
}

var epayOrderQueryHTTPClient = &http.Client{
	Timeout: epayOrderQueryTimeout,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

var (
	epayReconcileOnce               sync.Once
	epayReconcileRunning            atomic.Bool
	epayTopUpScanCursor             atomic.Int64
	epaySubscriptionScanCursor      atomic.Int64
	epayReconcileLastQueryTimestamp sync.Map
)

type EpayReconciliationSummary struct {
	Queried                int
	TopUpsCompleted        int
	SubscriptionsCompleted int
	Pending                int
	Mismatches             int
	Errors                 int
}

func decodeFlexibleEpayScalar(raw json.RawMessage) (string, error) {
	switch common.GetJsonType(raw) {
	case "unknown", "null":
		return "", nil
	case "string":
		var value string
		if err := common.Unmarshal(raw, &value); err != nil {
			return "", err
		}
		return strings.TrimSpace(value), nil
	case "number":
		var value json.Number
		if err := common.Unmarshal(raw, &value); err != nil {
			return "", err
		}
		return value.String(), nil
	default:
		return "", errors.New("epay query field must be a string or number")
	}
}

func decodeFlexibleEpayInt(raw json.RawMessage, field string) (int, error) {
	value, err := decodeFlexibleEpayScalar(raw)
	if err != nil {
		return 0, fmt.Errorf("decode epay %s: %w", field, err)
	}
	if value == "" {
		return 0, nil
	}
	parsed, err := strconv.ParseInt(value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("decode epay %s: expected integer", field)
	}
	return int(parsed), nil
}

func decodeEpayOrderQueryResponse(reader io.Reader) (*epayOrderQueryResponse, error) {
	var wire epayOrderQueryWireResponse
	if err := common.DecodeJson(reader, &wire); err != nil {
		return nil, err
	}

	code, err := decodeFlexibleEpayInt(wire.Code, "code")
	if err != nil {
		return nil, err
	}
	status, err := decodeFlexibleEpayInt(wire.Status, "status")
	if err != nil {
		return nil, err
	}
	message, err := decodeFlexibleEpayScalar(wire.Message)
	if err != nil {
		return nil, fmt.Errorf("decode epay msg: %w", err)
	}
	partnerID, err := decodeFlexibleEpayScalar(wire.PartnerID)
	if err != nil {
		return nil, fmt.Errorf("decode epay pid: %w", err)
	}
	tradeNo, err := decodeFlexibleEpayScalar(wire.TradeNo)
	if err != nil {
		return nil, fmt.Errorf("decode epay trade_no: %w", err)
	}
	serviceTrade, err := decodeFlexibleEpayScalar(wire.ServiceTrade)
	if err != nil {
		return nil, fmt.Errorf("decode epay out_trade_no: %w", err)
	}
	paymentType, err := decodeFlexibleEpayScalar(wire.Type)
	if err != nil {
		return nil, fmt.Errorf("decode epay type: %w", err)
	}
	money, err := decodeFlexibleEpayScalar(wire.Money)
	if err != nil {
		return nil, fmt.Errorf("decode epay money: %w", err)
	}

	return &epayOrderQueryResponse{
		Code:         code,
		Message:      message,
		PartnerID:    partnerID,
		TradeNo:      tradeNo,
		ServiceTrade: serviceTrade,
		Type:         paymentType,
		Money:        money,
		Status:       status,
	}, nil
}

func queryEpayOrder(ctx context.Context, tradeNo string) (*epayOrderQueryResponse, error) {
	tradeNo = strings.TrimSpace(tradeNo)
	if tradeNo == "" {
		return nil, errors.New("empty epay trade number")
	}
	provider := epayProviderForOrder(tradeNo)
	if provider.Gateway == "" || provider.PID == "" || provider.Key == "" {
		return nil, errors.New("epay is not configured")
	}

	endpoint, err := url.Parse(provider.Gateway)
	if err != nil {
		return nil, fmt.Errorf("parse epay address: %w", err)
	}
	endpoint.Path = path.Join(endpoint.Path, "api.php")
	query := endpoint.Query()
	query.Set("act", "order")
	query.Set("pid", provider.PID)
	query.Set("key", provider.Key)
	query.Set("out_trade_no", tradeNo)
	endpoint.RawQuery = query.Encode()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build epay order query: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "beefapi-epay-reconcile/1.0")

	response, err := epayOrderQueryHTTPClient.Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("query epay order timed out")
		}
		// net/url errors include the full request URL. The Epay V1 query puts
		// the merchant key in that URL, so never wrap or log the raw error.
		return nil, errors.New("query epay order request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("query epay order returned HTTP %d", response.StatusCode)
	}

	var queryBody io.Reader = io.LimitReader(response.Body, epayOrderQueryMaxBody)
	if provider.Zpay {
		// Live ZPAY api.php responses can be a JSON string containing the object.
		// Unwrap once, then keep the same strict amount/merchant/order validation.
		raw, readErr := io.ReadAll(queryBody)
		if readErr != nil {
			return nil, errors.New("read ZPAY order response failed")
		}
		if common.GetJsonType(raw) == "string" {
			var inner string
			if err := common.Unmarshal(raw, &inner); err != nil {
				return nil, errors.New("invalid ZPAY response envelope")
			}
			queryBody = strings.NewReader(inner)
		} else {
			queryBody = strings.NewReader(string(raw))
		}
	}
	result, err := decodeEpayOrderQueryResponse(queryBody)
	if err != nil {
		return nil, fmt.Errorf("decode epay order query: %w", err)
	}
	result.Type = epayOrderMethod(tradeNo, result.Type)
	return result, nil
}

func isReconciliableEpayMethod(method string) bool {
	return method == "alipay" || method == operation_setting.EpayPaymentMethodWxpay
}

func validateQueriedEpayOrder(result *epayOrderQueryResponse, order *model.TopUp) error {
	if result == nil || order == nil {
		return errors.New("missing epay reconciliation data")
	}
	if result.Code != 1 || result.Status != 1 {
		return errors.New("epay order is not paid")
	}
	if result.PartnerID != epayProviderForOrder(order.TradeNo).PID {
		return errors.New("epay partner id mismatch")
	}
	if result.ServiceTrade != order.TradeNo {
		return errors.New("epay merchant trade number mismatch")
	}
	if strings.TrimSpace(result.TradeNo) == "" {
		return errors.New("epay provider trade number is missing")
	}
	if result.Type != order.PaymentMethod {
		return errors.New("epay payment method mismatch")
	}
	if err := validateEpayCallbackMoney(result.Money, order.Money); err != nil {
		return fmt.Errorf("epay money mismatch: %w", err)
	}
	return nil
}

func validateQueriedEpaySubscriptionOrder(result *epayOrderQueryResponse, order *model.SubscriptionOrder) error {
	if result == nil || order == nil {
		return errors.New("missing epay subscription reconciliation data")
	}
	if result.Code != 1 || result.Status != 1 {
		return errors.New("epay subscription order is not paid")
	}
	if result.PartnerID != epayProviderForOrder(order.TradeNo).PID {
		return errors.New("epay subscription partner id mismatch")
	}
	if result.ServiceTrade != order.TradeNo {
		return errors.New("epay subscription merchant trade number mismatch")
	}
	if strings.TrimSpace(result.TradeNo) == "" {
		return errors.New("epay subscription provider trade number is missing")
	}
	if result.Type != order.PaymentMethod {
		return errors.New("epay subscription payment method mismatch")
	}
	if err := validateEpayCallbackMoney(result.Money, order.Money); err != nil {
		return fmt.Errorf("epay subscription money mismatch: %w", err)
	}
	return nil
}

func completeEpayTopUp(tradeNo, paymentMethod, paidMoney string, expectedUserID int) (*model.TopUp, bool, error) {
	topUp, transitioned, _, err := completeEpayTopUpWithMeta(tradeNo, paymentMethod, paidMoney, expectedUserID, nil)
	return topUp, transitioned, err
}

func completeEpayTopUpWithMeta(tradeNo, paymentMethod, paidMoney string, expectedUserID int, meta *model.TopUpPaymentMeta) (*model.TopUp, bool, bool, error) {
	var topUp model.TopUp
	var quotaToAdd int
	var transitioned bool
	var payerBackfilled bool

	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("trade_no = ?", tradeNo).
			First(&topUp).Error; err != nil {
			return err
		}
		if expectedUserID > 0 && topUp.UserId != expectedUserID {
			return gorm.ErrRecordNotFound
		}
		if err := validateEpayCallbackMoney(paidMoney, topUp.Money); err != nil {
			return fmt.Errorf("支付金额不匹配: %w", err)
		}
		if topUp.PaymentMethod != paymentMethod {
			return fmt.Errorf("支付渠道不匹配: provider=%s local=%s", paymentMethod, topUp.PaymentMethod)
		}
		if topUp.Amount > MaxSingleTopupAmount || topUp.Amount <= 0 {
			return fmt.Errorf("订单 amount 超限: amount=%d", topUp.Amount)
		}
		if topUp.Status == common.TopUpStatusSuccess {
			hadPayer := topUp.PayerID != ""
			if model.ApplyTopUpPaymentMeta(&topUp, meta) {
				if err := tx.Model(&model.TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]any{
					"provider_trade_no": topUp.ProviderTradeNo,
					"payer_id":          topUp.PayerID,
					"bank_type":         topUp.BankType,
				}).Error; err != nil {
					return err
				}
				if !hadPayer && topUp.PayerID != "" {
					payerBackfilled = true
				}
			}
			return nil
		}
		if topUp.Status != common.TopUpStatusPending {
			return fmt.Errorf("充值订单状态错误: %s", topUp.Status)
		}
		if err := model.EnsureSupplyPackCompletionAllowedTx(tx, &topUp); err != nil {
			return err
		}

		dAmount := decimal.NewFromInt(topUp.Amount)
		dQuota := dAmount.Mul(decimal.NewFromFloat(common.QuotaPerUnit))
		if dQuota.GreaterThan(decimal.NewFromInt(math.MaxInt64 / 2)) {
			return fmt.Errorf("quota 计算溢出: amount=%d", topUp.Amount)
		}
		quotaToAdd = int(dQuota.IntPart())
		topUp.Status = common.TopUpStatusSuccess
		topUp.CompleteTime = common.GetTimestamp()
		model.ApplyTopUpPaymentMeta(&topUp, meta)
		if err := tx.Save(&topUp).Error; err != nil {
			return err
		}
		if err := model.IncreaseUserQuotaWithBizLotTx(tx, topUp.UserId, topUp.WalletMarket(), quotaToAdd, "", model.BizCreditLotSourceTopUp, topUp.TradeNo); err != nil {
			return err
		}
		if model.IsOverseasAffiliateMarket(topUp.WalletMarket()) {
			if err := model.AwardFrozenAffiliateForTopUpWithDB(tx, &topUp); err != nil {
				return err
			}
		}
		transitioned = true
		return nil
	})
	if err != nil {
		return nil, false, false, err
	}
	if !transitioned {
		if topUp.Status == common.TopUpStatusSuccess {
			alreadyQuota := int(decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart())
			if topUp.ShouldApplyTopupBonus() {
				model.ApplyTopupBonus(topUp.UserId, int64(alreadyQuota), fmt.Sprintf("¥%.2f", topUp.Money), topUp.TradeNo)
			}
			model.RecordFirstTopupReferralReward(topUp.UserId, int64(model.TopUpAffiliateBaseQuota(&topUp, alreadyQuota)), topUp.TradeNo)
		}
		return &topUp, false, payerBackfilled, nil
	}
	model.ResetWalletQuotaAlertIfRecovered(topUp.UserId, topUp.WalletMarket())

	model.RecordLogForMarket(topUp.UserId, model.LogTypeTopup, fmt.Sprintf(
		"使用在线充值成功，充值金额: %v，支付金额：%f",
		logger.LogQuota(quotaToAdd), topUp.Money,
	), topUp.WalletMarket())
	model.RecordSupplyPackSuccessNotice(&topUp, quotaToAdd)
	if topUp.ShouldApplyTopupBonus() {
		model.ApplyTopupBonus(topUp.UserId, int64(quotaToAdd), fmt.Sprintf("¥%.2f", topUp.Money), topUp.TradeNo)
	}
	model.RecordFirstTopupReferralReward(topUp.UserId, int64(model.TopUpAffiliateBaseQuota(&topUp, quotaToAdd)), topUp.TradeNo)
	if topUp.WalletMarket() == model.WalletMarketDomestic {
		model.RewardInviterForTopup(topUp.UserId, model.TopUpAffiliateBaseQuota(&topUp, quotaToAdd))
	}
	model.RecordAnalyticsTopUpSuccess(&topUp, int64(quotaToAdd))
	model.NotifyBizTopUpCompleted(&topUp, int64(quotaToAdd))
	if topUp.WalletMarket() == model.WalletMarketDomestic || topUp.WalletMarket() == model.WalletMarketEnterprise {
		sendTopUpReceiptForOrder(topUp.UserId, topUp.Money, topUp.Amount, topUp.TradeNo)
	}
	return &topUp, true, false, nil
}

func ReconcileEpayTopUp(c *gin.Context) {
	var request reconcileEpayTopUpRequest
	if err := c.ShouldBindJSON(&request); err != nil || strings.TrimSpace(request.TradeNo) == "" {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	request.TradeNo = strings.TrimSpace(request.TradeNo)
	userID := c.GetInt("id")

	var order model.TopUp
	if err := model.DB.Where("trade_no = ? AND user_id = ?", request.TradeNo, userID).First(&order).Error; err != nil {
		common.ApiErrorMsg(c, "充值订单不存在")
		return
	}
	if order.WalletMarket() != middleware.GetSiteContext(c).Market {
		common.ApiErrorMsg(c, "充值订单不存在")
		return
	}
	if order.Status == common.TopUpStatusSuccess {
		common.ApiSuccess(c, gin.H{"status": common.TopUpStatusSuccess, "credited": false})
		return
	}
	if order.Status != common.TopUpStatusPending || !isReconciliableEpayMethod(order.PaymentMethod) {
		common.ApiErrorMsg(c, "当前订单不支持查询支付结果")
		return
	}

	queryContext, cancel := context.WithTimeout(c.Request.Context(), epayOrderQueryTimeout)
	defer cancel()
	result, err := queryEpayOrder(queryContext, order.TradeNo)
	if err != nil {
		log.Printf("epay 用户查单失败: trade_no=%s user_id=%d err=%v", order.TradeNo, userID, err)
		common.ApiErrorMsg(c, "查询支付结果失败，请稍后重试")
		return
	}
	if result.Code != 1 || result.Status != 1 {
		common.ApiSuccess(c, gin.H{
			"status":      common.TopUpStatusPending,
			"credited":    false,
			"retry_after": 20,
		})
		return
	}
	if err := validateQueriedEpayOrder(result, &order); err != nil {
		log.Printf("epay 用户查单校验失败: trade_no=%s user_id=%d err=%v", order.TradeNo, userID, err)
		common.SecurityAlert("epay_reconcile_mismatch", fmt.Sprintf("user_id=%d", userID))
		common.ApiErrorMsg(c, "支付结果校验失败，请联系管理员")
		return
	}

	LockOrder(order.TradeNo)
	defer UnlockOrder(order.TradeNo)
	_, transitioned, err := completeEpayTopUp(order.TradeNo, result.Type, result.Money, userID)
	if err != nil {
		log.Printf("epay 用户查单入账失败: trade_no=%s user_id=%d err=%v", order.TradeNo, userID, err)
		common.ApiErrorMsg(c, "确认支付后入账失败，请联系管理员")
		return
	}
	common.ApiSuccess(c, gin.H{"status": common.TopUpStatusSuccess, "credited": transitioned})
}

func epayReconcileQueryInterval(createdAt int64, now time.Time) (time.Duration, bool) {
	age := now.Sub(time.Unix(createdAt, 0))
	if age < epayReconcileMinAge || age > epayReconcileMaxAge {
		return 0, false
	}
	switch {
	case age < 10*time.Minute:
		return time.Minute, true
	case age < time.Hour:
		return 5 * time.Minute, true
	default:
		return 30 * time.Minute, true
	}
}

func shouldQueryPendingEpayOrder(queryKey string, createdAt int64, now time.Time) bool {
	interval, eligible := epayReconcileQueryInterval(createdAt, now)
	if !eligible {
		return false
	}
	lastValue, ok := epayReconcileLastQueryTimestamp.Load(queryKey)
	if !ok {
		return true
	}
	lastTimestamp, ok := lastValue.(int64)
	if !ok || now.Unix() < lastTimestamp {
		return true
	}
	return now.Unix()-lastTimestamp >= int64(interval.Seconds())
}

func markPendingEpayOrderQueried(queryKey string, now time.Time) {
	epayReconcileLastQueryTimestamp.Store(queryKey, now.Unix())
}

func forgetPendingEpayOrder(queryKey string) {
	epayReconcileLastQueryTimestamp.Delete(queryKey)
}

func prunePendingEpayOrderQueryTimes(now time.Time) {
	cutoff := now.Add(-2 * epayReconcileMaxAge).Unix()
	epayReconcileLastQueryTimestamp.Range(func(key, value any) bool {
		timestamp, ok := value.(int64)
		if !ok || timestamp < cutoff {
			epayReconcileLastQueryTimestamp.Delete(key)
		}
		return true
	})
}

func pendingEpayTopUpQuery(ctx context.Context, now time.Time) *gorm.DB {
	return model.DB.WithContext(ctx).
		Where("status = ? AND create_time >= ? AND create_time <= ? AND payment_method IN ?",
			common.TopUpStatusPending,
			now.Add(-epayReconcileMaxAge).Unix(),
			now.Add(-epayReconcileMinAge).Unix(),
			[]string{"alipay", operation_setting.EpayPaymentMethodWxpay},
		)
}

func loadPendingEpayTopUpBatch(ctx context.Context, now time.Time) ([]model.TopUp, error) {
	cursorID := epayTopUpScanCursor.Load()
	orders := make([]model.TopUp, 0, epayReconcileBatchSize)

	query := pendingEpayTopUpQuery(ctx, now)
	if cursorID > 0 {
		query = query.Where("id > ?", cursorID)
	}
	if err := query.Order("id ASC").Limit(epayReconcileBatchSize).Find(&orders).Error; err != nil {
		return nil, err
	}
	if cursorID > 0 && len(orders) < epayReconcileBatchSize {
		var wrapped []model.TopUp
		if err := pendingEpayTopUpQuery(ctx, now).
			Where("id <= ?", cursorID).
			Order("id ASC").
			Limit(epayReconcileBatchSize - len(orders)).
			Find(&wrapped).Error; err != nil {
			return nil, err
		}
		orders = append(orders, wrapped...)
	}
	if len(orders) > 0 {
		epayTopUpScanCursor.Store(int64(orders[len(orders)-1].Id))
	}
	return orders, nil
}

func pendingEpaySubscriptionQuery(ctx context.Context, now time.Time) *gorm.DB {
	return model.DB.WithContext(ctx).
		Where("status = ? AND create_time >= ? AND create_time <= ? AND payment_method IN ?",
			common.TopUpStatusPending,
			now.Add(-epayReconcileMaxAge).Unix(),
			now.Add(-epayReconcileMinAge).Unix(),
			[]string{"alipay", operation_setting.EpayPaymentMethodWxpay},
		)
}

func loadPendingEpaySubscriptionBatch(ctx context.Context, now time.Time) ([]model.SubscriptionOrder, error) {
	cursorID := epaySubscriptionScanCursor.Load()
	orders := make([]model.SubscriptionOrder, 0, epayReconcileBatchSize)

	query := pendingEpaySubscriptionQuery(ctx, now)
	if cursorID > 0 {
		query = query.Where("id > ?", cursorID)
	}
	if err := query.Order("id ASC").Limit(epayReconcileBatchSize).Find(&orders).Error; err != nil {
		return nil, err
	}
	if cursorID > 0 && len(orders) < epayReconcileBatchSize {
		var wrapped []model.SubscriptionOrder
		if err := pendingEpaySubscriptionQuery(ctx, now).
			Where("id <= ?", cursorID).
			Order("id ASC").
			Limit(epayReconcileBatchSize - len(orders)).
			Find(&wrapped).Error; err != nil {
			return nil, err
		}
		orders = append(orders, wrapped...)
	}
	if len(orders) > 0 {
		epaySubscriptionScanCursor.Store(int64(orders[len(orders)-1].Id))
	}
	return orders, nil
}

func RunEpayReconciliationOnce(ctx context.Context, now time.Time) EpayReconciliationSummary {
	summary := EpayReconciliationSummary{}
	if ctx == nil {
		ctx = context.Background()
	}
	if zpay := operation_setting.GetZpaySettingSnapshot(); GetEpayClient() == nil && !zpay.ConfiguredFor("wxpay") && !zpay.ConfiguredFor("alipay") {
		return summary
	}
	prunePendingEpayOrderQueryTimes(now)

	orders, err := loadPendingEpayTopUpBatch(ctx, now)
	if err != nil {
		summary.Errors++
		log.Printf("epay 自动查单读取充值订单失败: %v", err)
		return summary
	}

	for index := range orders {
		order := &orders[index]
		queryKey := "topup:" + order.TradeNo
		if !shouldQueryPendingEpayOrder(queryKey, order.CreateTime, now) {
			continue
		}
		queryContext, cancel := context.WithTimeout(ctx, epayOrderQueryTimeout)
		result, queryErr := queryEpayOrder(queryContext, order.TradeNo)
		cancel()
		markPendingEpayOrderQueried(queryKey, now)
		summary.Queried++
		if queryErr != nil {
			summary.Errors++
			log.Printf("epay 自动查单失败: trade_no=%s err=%v", order.TradeNo, queryErr)
			continue
		}
		if result.Code != 1 || result.Status != 1 {
			summary.Pending++
			continue
		}
		if err := validateQueriedEpayOrder(result, order); err != nil {
			summary.Mismatches++
			log.Printf("epay 自动查单校验失败: trade_no=%s err=%v", order.TradeNo, err)
			common.SecurityAlert("epay_auto_reconcile_mismatch", "topup")
			continue
		}

		LockOrder(order.TradeNo)
		_, transitioned, completeErr := completeEpayTopUp(order.TradeNo, result.Type, result.Money, order.UserId)
		UnlockOrder(order.TradeNo)
		if completeErr != nil {
			summary.Errors++
			log.Printf("epay 自动查单入账失败: trade_no=%s err=%v", order.TradeNo, completeErr)
			continue
		}
		if transitioned {
			summary.TopUpsCompleted++
		}
		forgetPendingEpayOrder(queryKey)
	}

	subscriptionOrders, err := loadPendingEpaySubscriptionBatch(ctx, now)
	if err != nil {
		summary.Errors++
		log.Printf("epay 自动查单读取订阅订单失败: %v", err)
		return summary
	}

	for index := range subscriptionOrders {
		order := &subscriptionOrders[index]
		queryKey := "subscription:" + order.TradeNo
		if !shouldQueryPendingEpayOrder(queryKey, order.CreateTime, now) {
			continue
		}
		queryContext, cancel := context.WithTimeout(ctx, epayOrderQueryTimeout)
		result, queryErr := queryEpayOrder(queryContext, order.TradeNo)
		cancel()
		markPendingEpayOrderQueried(queryKey, now)
		summary.Queried++
		if queryErr != nil {
			summary.Errors++
			log.Printf("epay 自动查单订阅失败: trade_no=%s err=%v", order.TradeNo, queryErr)
			continue
		}
		if result.Code != 1 || result.Status != 1 {
			summary.Pending++
			continue
		}
		if err := validateQueriedEpaySubscriptionOrder(result, order); err != nil {
			summary.Mismatches++
			log.Printf("epay 自动查单订阅校验失败: trade_no=%s err=%v", order.TradeNo, err)
			common.SecurityAlert("epay_auto_reconcile_mismatch", "subscription")
			continue
		}

		payload, marshalErr := common.Marshal(result)
		if marshalErr != nil {
			summary.Errors++
			log.Printf("epay 自动查单订阅结果序列化失败: trade_no=%s err=%v", order.TradeNo, marshalErr)
			continue
		}
		LockOrder(order.TradeNo)
		transitioned, completeErr := model.CompleteSubscriptionOrderWithTransition(order.TradeNo, string(payload))
		UnlockOrder(order.TradeNo)
		if completeErr != nil {
			summary.Errors++
			log.Printf("epay 自动查单订阅入账失败: trade_no=%s err=%v", order.TradeNo, completeErr)
			continue
		}
		if transitioned {
			summary.SubscriptionsCompleted++
		}
		forgetPendingEpayOrder(queryKey)
	}
	return summary
}

func StartEpayReconciliationTask() {
	epayReconcileOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			log.Printf("epay 自动查单任务启动: tick=%s", epayReconcileTickInterval)
			ticker := time.NewTicker(epayReconcileTickInterval)
			defer ticker.Stop()

			runScheduledEpayReconciliation()
			for range ticker.C {
				runScheduledEpayReconciliation()
			}
		})
	})
}

func runScheduledEpayReconciliation() {
	if !epayReconcileRunning.CompareAndSwap(false, true) {
		return
	}
	defer epayReconcileRunning.Store(false)

	now := time.Now()
	summary := RunEpayReconciliationOnce(context.Background(), now)
	if summary.TopUpsCompleted > 0 || summary.SubscriptionsCompleted > 0 || summary.Mismatches > 0 || summary.Errors > 0 {
		log.Printf(
			"epay 自动查单完成: queried=%d topups_completed=%d subscriptions_completed=%d pending=%d mismatches=%d errors=%d",
			summary.Queried,
			summary.TopUpsCompleted,
			summary.SubscriptionsCompleted,
			summary.Pending,
			summary.Mismatches,
			summary.Errors,
		)
	}
	pollWeChatComplaintsIfDue(context.Background(), now)
	gopool.Go(func() {
		runScheduledEnterpriseCardReconciliation(context.Background(), now)
	})
}
