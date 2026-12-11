package controller

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	directPaymentCustomAmountStep       int64 = 10
	directPaymentRiskLookbackWindow           = 30 * 24 * time.Hour
	directPaymentRiskPendingWindow            = 10 * time.Minute
	directPaymentRiskLivePendingWindow        = 4 * time.Minute
	directPaymentRiskMaxPendingOrders   int64 = 5 // allows up to 5 concurrent pending orders in 10m (6th blocked; low-usage still capped at 2 in 24h)
	directPaymentRiskLowUsageWindow           = 24 * time.Hour
	directPaymentRiskLowUsageMaxPaid24h int64 = 2 // allows up to 2 paid/live-pending orders in 24h (3rd blocked)
	directPaymentRiskLowUsageMaxCNY24h  int64 = 500
	directPaymentMultiPayerLowUsageLim        = 2
	directPaymentMultiPayerActiveLim          = 3
	directPaymentSharedPayerAccountLim        = 2
	directPaymentRiskFeishuTimeout            = 5 * time.Second
	directPaymentAutoCloseTimeout             = 30 * time.Second
	directPaymentAutoCloseCallTimeout         = 5 * time.Second
	weChatNativeOrderNotExistGrace            = 5 * time.Minute
)

const (
	weChatNativeAmountStepRejectMsg        = "微信支付仅支持选择推荐档位或输入 10 的整数倍金额"
	alipayDirectAmountStepRejectMsg        = "支付宝仅支持选择推荐档位或输入 10 的整数倍金额"
	directPaymentUserDisabledRejectMsg     = "当前账号已被禁用，无法发起支付"
	directPaymentMultiPayerRejectMsg       = "当前账号触发支付安全风控，直连扫码充值已暂停，请联系客服核实"
	directPaymentPendingFloodRejectMsg     = "当前待支付订单较多，请先完成已有订单或稍后再试"
	directPaymentLowUsageRepeatRejectMsg   = "当前账号已有待使用余额，请先实际调用后再继续充值，如有大额需求请联系客服"
	directPaymentLowUsageDailyCapRejectMsg = "新账号/低消耗账号 24 小时内直连充值上限为 ¥500，请先实际调用后再继续充值，如有大额需求请联系客服"
)

var directPaymentRiskMethods = []string{
	PaymentMethodWeChatNative,
	PaymentMethodAlipayDirect,
}

var (
	sendPaymentRiskFeishuNotice      = dispatchPaymentRiskFeishuNoticeAsync
	dispatchClosePendingDirectOrders = closeUserPendingDirectOrdersAsync
)

func dispatchPaymentRiskFeishuNoticeAsync(title, body string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), directPaymentRiskFeishuTimeout)
		defer cancel()
		if err := service.SendPaymentRiskFeishuNotice(ctx, title, body); err != nil {
			log.Printf("direct payment 风控飞书告警发送失败: %v", err)
		}
	}()
}

func closeUserPendingDirectOrdersAsync(userID int, excludeTradeNo string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), directPaymentAutoCloseTimeout)
		defer cancel()
		closeUserPendingDirectOrders(ctx, userID, excludeTradeNo)
	}()
}

func directPaymentMethodLabel(paymentMethod string) string {
	switch paymentMethod {
	case PaymentMethodWeChatNative:
		return "微信直连"
	case PaymentMethodAlipayDirect:
		return "支付宝直连"
	default:
		return paymentMethod
	}
}

func directPaymentLowUsageQuotaThreshold() int64 {
	threshold := decimal.NewFromFloat(common.QuotaPerUnit).IntPart()
	if threshold <= 0 {
		return 1
	}
	return threshold
}

// validateDirectPaymentTopUpAmount rejects arbitrary odd top-up amounts used by
// third-party QR laundering / amount-matching schemes while preserving presets,
// canary min_topup exact values, and clean multiples of 10.
func validateDirectPaymentTopUpAmount(paymentMethod string, amount, minTopUp int64) string {
	rejectMsg := weChatNativeAmountStepRejectMsg
	if paymentMethod == PaymentMethodAlipayDirect {
		rejectMsg = alipayDirectAmountStepRejectMsg
	}
	if amount <= 0 {
		return rejectMsg
	}
	if amount == minTopUp {
		return ""
	}
	for _, preset := range operation_setting.GetPaymentSetting().AmountOptions {
		if preset > 0 && int64(preset) == amount {
			return ""
		}
	}
	if amount%directPaymentCustomAmountStep == 0 {
		return ""
	}
	return rejectMsg
}

func buildDirectTopUpRiskLimitConfig(isPack bool, now time.Time) model.DirectTopUpRiskLimitConfig {
	return model.DirectTopUpRiskLimitConfig{
		DirectMethods:          directPaymentRiskMethods,
		LowUsageQuotaThreshold: directPaymentLowUsageQuotaThreshold(),
		LookbackSinceUnix:      now.Add(-directPaymentRiskLookbackWindow).Unix(),
		PendingSinceUnix:       now.Add(-directPaymentRiskPendingWindow).Unix(),
		LivePendingSinceUnix:   now.Add(-directPaymentRiskLivePendingWindow).Unix(),
		Paid24hSinceUnix:       now.Add(-directPaymentRiskLowUsageWindow).Unix(),
		MaxPendingOrders:       directPaymentRiskMaxPendingOrders,
		LowUsageMaxOrders24h:   directPaymentRiskLowUsageMaxPaid24h,
		LowUsageMaxCNY24h:      float64(directPaymentRiskLowUsageMaxCNY24h),
		MultiPayerLowUsageLim:  directPaymentMultiPayerLowUsageLim,
		MultiPayerActiveLim:    directPaymentMultiPayerActiveLim,
		IsPack:                 isPack,
	}
}

func mapDirectPaymentRiskRejection(paymentMethod string, userID int, requestMoney float64, res *model.DirectTopUpRiskResult) (int, string) {
	if res == nil || res.RejectCode == model.DirectRiskOK {
		return 0, ""
	}
	switch res.RejectCode {
	case model.DirectRiskRejectUserDisabled:
		return http.StatusForbidden, directPaymentUserDisabledRejectMsg
	case model.DirectRiskRejectMultiPayer:
		common.SecurityAlert("direct_pay_multi_payer_checkout_blocked", fmt.Sprintf(
			"method=%s triggered_method=%s user_id=%d distinct_payers=%d used_quota=%d",
			paymentMethod, res.TriggeredMethod, userID, res.DistinctPayers, res.UsedQuota,
		))
		return http.StatusForbidden, directPaymentMultiPayerRejectMsg
	case model.DirectRiskRejectPendingFlood:
		return http.StatusTooManyRequests, directPaymentPendingFloodRejectMsg
	case model.DirectRiskRejectLowUsageCount:
		common.SecurityAlert("direct_pay_low_usage_repeat_blocked", fmt.Sprintf(
			"method=%s user_id=%d orders_24h=%d used_quota=%d",
			paymentMethod, userID, res.PaidCount24h, res.UsedQuota,
		))
		return http.StatusForbidden, directPaymentLowUsageRepeatRejectMsg
	case model.DirectRiskRejectLowUsageDaily:
		common.SecurityAlert("direct_pay_low_usage_daily_cap_blocked", fmt.Sprintf(
			"method=%s user_id=%d committed_money_24h=%.2f request_money=%.2f used_quota=%d",
			paymentMethod, userID, res.PaidMoney24h, requestMoney, res.UsedQuota,
		))
		return http.StatusForbidden, directPaymentLowUsageDailyCapRejectMsg
	default:
		return http.StatusForbidden, directPaymentMultiPayerRejectMsg
	}
}

// createDirectPaymentPendingTopUp atomically locks the user row, checks all
// direct-payment risk limits + supply-pack limits, and inserts the pending row.
func createDirectPaymentPendingTopUp(topUp *model.TopUp, isPack bool, now time.Time) (int, string, error) {
	res, err := model.CreateDirectTopUpWithRiskLimit(topUp, buildDirectTopUpRiskLimitConfig(isPack, now))
	if err != nil {
		if errors.Is(err, model.ErrSupplyPackPendingExists) {
			return http.StatusConflict, "您已有待支付的礼包订单，请完成支付或稍后重试", nil
		}
		if errors.Is(err, model.ErrSupplyPackLimitExceeded) {
			return http.StatusBadRequest, "已达到该礼包的购买上限", nil
		}
		return 0, "", err
	}
	if status, msg := mapDirectPaymentRiskRejection(topUp.PaymentMethod, topUp.UserId, topUp.Money, res); status != 0 {
		return status, msg, nil
	}
	return 0, "", nil
}

// settleWeChatNativeTopUp is the single owner for completing a verified WeChat
// Pay Native top-up across async notify and interactive reconcile.
func settleWeChatNativeTopUp(tx *service.WeChatPayTransaction, exactPaidMoney string, expectedUserID int) (*model.TopUp, bool, error) {
	if tx == nil {
		return nil, false, errors.New("missing wechat pay transaction")
	}
	meta := &model.TopUpPaymentMeta{
		ProviderTradeNo: strings.TrimSpace(tx.TransactionID),
		PayerID:         tx.PayerOpenID(),
		BankType:        tx.NormalizedBankType(),
	}
	return settleDirectPaymentTopUp(tx.OutTradeNo, PaymentMethodWeChatNative, exactPaidMoney, expectedUserID, meta)
}

// settleAlipayDirectTopUp is the single owner for completing a verified Alipay
// Direct top-up across async notify and interactive reconcile.
func settleAlipayDirectTopUp(outTradeNo, alipayTradeNo, payerID, fundChannel, exactPaidMoney string, expectedUserID int) (*model.TopUp, bool, error) {
	meta := &model.TopUpPaymentMeta{
		ProviderTradeNo: strings.TrimSpace(alipayTradeNo),
		PayerID:         strings.TrimSpace(payerID),
		BankType:        strings.TrimSpace(fundChannel),
	}
	return settleDirectPaymentTopUp(outTradeNo, PaymentMethodAlipayDirect, exactPaidMoney, expectedUserID, meta)
}

func settleDirectPaymentTopUp(outTradeNo, paymentMethod, exactPaidMoney string, expectedUserID int, meta *model.TopUpPaymentMeta) (*model.TopUp, bool, error) {
	topUp, transitioned, payerBackfilled, err := completeEpayTopUpWithMeta(outTradeNo, paymentMethod, exactPaidMoney, expectedUserID, meta)
	if err != nil {
		return nil, false, err
	}
	if transitioned || payerBackfilled {
		evaluateDirectPaymentSettledRisk(topUp, meta, time.Now())
	}
	return topUp, transitioned, nil
}

func evaluateDirectPaymentSettledRisk(topUp *model.TopUp, meta *model.TopUpPaymentMeta, now time.Time) {
	if topUp == nil || meta == nil {
		return
	}
	payerID := strings.TrimSpace(meta.PayerID)
	if payerID == "" {
		return
	}
	paymentMethod := topUp.PaymentMethod
	baseLookback := now.Add(-directPaymentRiskLookbackWindow).Unix()

	profile, profileErr := model.GetUserPaymentRiskProfile(topUp.UserId)
	if profileErr != nil {
		log.Printf("direct payment 结算后查询用户档案失败: method=%s user_id=%d trade_no=%s err=%v", paymentMethod, topUp.UserId, topUp.TradeNo, profileErr)
		return
	}
	userLookbackSince := model.EffectiveDirectRiskWindowStart(baseLookback, profile.PaymentRiskResetAt)

	distinctPayers, err := model.ListDistinctTopUpPayerIDs(topUp.UserId, paymentMethod, userLookbackSince)
	if err != nil {
		log.Printf("direct payment 结算后查询历史付款人失败: method=%s user_id=%d trade_no=%s err=%v", paymentMethod, topUp.UserId, topUp.TradeNo, err)
	}
	distinctUsers, sharedErr := model.ListDistinctTopUpUserIDsByPayerID(paymentMethod, payerID, baseLookback)
	if sharedErr != nil {
		log.Printf("direct payment 结算后查询跨账号付款人失败: method=%s user_id=%d trade_no=%s err=%v", paymentMethod, topUp.UserId, topUp.TradeNo, sharedErr)
	}

	hasMultiPayer := err == nil && len(distinctPayers) >= directPaymentMultiPayerLowUsageLim
	hasSharedPayer := sharedErr == nil && len(distinctUsers) >= directPaymentSharedPayerAccountLim
	if !hasMultiPayer && !hasSharedPayer {
		return
	}

	isFirstEdgeForPayer := false
	if firstID, edgeErr := model.FirstSuccessfulTopUpIDForUserPayerSince(topUp.UserId, paymentMethod, payerID, userLookbackSince); edgeErr != nil {
		log.Printf("direct payment 结算后查询首个(用户,付款人)订单失败: method=%s user_id=%d trade_no=%s err=%v", paymentMethod, topUp.UserId, topUp.TradeNo, edgeErr)
	} else {
		isFirstEdgeForPayer = firstID == topUp.Id
	}

	needSharedPayerAlert := hasSharedPayer && isFirstEdgeForPayer
	if !hasMultiPayer && !needSharedPayerAlert {
		return
	}

	methodLabel := directPaymentMethodLabel(paymentMethod)
	bankType := strings.TrimSpace(meta.BankType)
	if bankType == "" {
		bankType = "unknown"
	}
	providerTradeNo := strings.TrimSpace(meta.ProviderTradeNo)

	if hasMultiPayer {
		// Advanced users (RoleAdvancedUser) are manually promoted trusted customers
		// and use active-tier multi-payer protection rather than low-usage auto-ban.
		isLowUsage := profile.Role < common.RoleAdvancedUser && profile.TotalUsedQuota < directPaymentLowUsageQuotaThreshold()
		isAdmin := profile.Role >= common.RoleAdminUser
		isExempt := isAdmin || profile.PaymentRiskExempt
		isLowUsageAutoAction := isLowUsage && !isExempt

		autoDisabled := false
		var disableErr error
		alreadyDisabled := profile.Status != common.UserStatusEnabled

		if isLowUsageAutoAction {
			if !alreadyDisabled {
				autoDisabled, disableErr = model.DisableUserIfEnabledNonAdmin(topUp.UserId)
				if disableErr != nil {
					log.Printf("direct payment 多付款人自动封禁失败: method=%s user_id=%d trade_no=%s err=%v", paymentMethod, topUp.UserId, topUp.TradeNo, disableErr)
				} else if autoDisabled {
					if cacheErr := model.InvalidateUserCache(topUp.UserId); cacheErr != nil {
						log.Printf("direct payment 自动封禁后失效用户缓存失败: user_id=%d err=%v", topUp.UserId, cacheErr)
					}
					model.RecordLogForMarket(
						topUp.UserId,
						model.LogTypeSystem,
						fmt.Sprintf("%s风控自动封禁：近 30 天内出现 %d 个不同付款人（订单 %s，累计消耗额度 %d）", methodLabel, len(distinctPayers), topUp.TradeNo, profile.TotalUsedQuota),
						topUp.WalletMarket(),
					)
				} else {
					alreadyDisabled = true
				}
			}
			if dispatchClosePendingDirectOrders != nil {
				dispatchClosePendingDirectOrders(topUp.UserId, topUp.TradeNo)
			}
		}

		shouldEmitMultiPayerAlert := autoDisabled || disableErr != nil || alreadyDisabled ||
			isFirstEdgeForPayer || (!isExempt && len(distinctPayers) >= directPaymentMultiPayerActiveLim)

		if shouldEmitMultiPayerAlert {
			alertTag := "direct_pay_multi_payer_detected"
			actionLine := "已发出预警（活跃/高级账号未封禁；达 3 个不同付款人将自动暂停直连扫码充值）"
			switch {
			case autoDisabled:
				alertTag = "direct_pay_multi_payer_auto_disabled"
				actionLine = "低消耗账号已自动封禁并触发关闭其余在途待支付二维码，请立即核查订单并在商户后台评估原路退款"
			case disableErr != nil:
				alertTag = "direct_pay_multi_payer_disable_failed"
				actionLine = "低消耗账号自动封禁失败（已尝试关闭在途二维码），请立即人工封禁并核查原路退款"
			case isAdmin:
				alertTag = "direct_pay_multi_payer_admin_exempt"
				actionLine = "管理员/测试账号豁免自动封禁与下单拦截，仅记录告警"
			case profile.PaymentRiskExempt:
				alertTag = "direct_pay_multi_payer_whitelist_exempt"
				actionLine = "已加入支付风控白名单（豁免自动封禁与下单拦截，仅保留审计记录）"
			case alreadyDisabled:
				alertTag = "direct_pay_multi_payer_already_disabled"
				actionLine = "账号此前已处于封禁状态（在途订单又收到新付款人入账，已尝试关闭其余在途码），请立即核查并评估原路退款"
			case len(distinctPayers) >= directPaymentMultiPayerActiveLim:
				alertTag = "direct_pay_multi_payer_checkout_paused"
				actionLine = "已自动暂停该账号全部直连扫码充值（API 调用未受影响），请尽快核查付款人是否异常"
			}

			common.SecurityAlert(alertTag, fmt.Sprintf(
				"method=%s user_id=%d username=%s market=%s trade_no=%s provider_tx=%s money=%.2f bank_type=%s payer_id=%s distinct_payers=%d used_quota=%d auto_disabled=%v",
				paymentMethod,
				topUp.UserId,
				profile.Username,
				topUp.WalletMarket(),
				topUp.TradeNo,
				providerTradeNo,
				topUp.Money,
				bankType,
				payerID,
				len(distinctPayers),
				profile.TotalUsedQuota,
				autoDisabled,
			))

			title := fmt.Sprintf("BeefTV %s多付款人异常告警", methodLabel)
			if autoDisabled {
				title = fmt.Sprintf("BeefTV %s多付款人异常告警（已自动封禁）", methodLabel)
			}
			body := fmt.Sprintf(
				"渠道：%s｜用户：%s (ID=%d，市场=%s)\n"+
					"近 30 天不同付款人数：%d 个｜累计消耗额度：%d（请求 %d 次）\n"+
					"本笔订单：%s｜通道单号：%s\n"+
					"本笔金额：¥%.2f｜付款方式：%s｜付款人ID：%s\n"+
					"自动处置：%s",
				methodLabel,
				profile.Username,
				topUp.UserId,
				topUp.WalletMarket(),
				len(distinctPayers),
				profile.TotalUsedQuota,
				profile.TotalRequestCount,
				topUp.TradeNo,
				providerTradeNo,
				topUp.Money,
				bankType,
				payerID,
				actionLine,
			)
			if sendPaymentRiskFeishuNotice != nil {
				sendPaymentRiskFeishuNotice(title, body)
			}
		}
	}

	if needSharedPayerAlert {
		idParts := make([]string, 0, len(distinctUsers))
		for _, uid := range distinctUsers {
			idParts = append(idParts, strconv.Itoa(uid))
		}
		joinedIDs := strings.Join(idParts, ", ")
		common.SecurityAlert("direct_pay_shared_payer_across_accounts", fmt.Sprintf(
			"method=%s payer_id=%s user_id=%d username=%s distinct_users=%d user_ids=[%s] trade_no=%s money=%.2f",
			paymentMethod,
			payerID,
			topUp.UserId,
			profile.Username,
			len(distinctUsers),
			joinedIDs,
			topUp.TradeNo,
			topUp.Money,
		))
		title := fmt.Sprintf("BeefTV %s跨账号同付款人告警", methodLabel)
		body := fmt.Sprintf(
			"渠道：%s｜付款人ID：%s\n"+
				"近 30 天已为 %d 个不同账号充值：[%s]\n"+
				"本次关联用户：%s (ID=%d，市场=%s，累计消耗 %d)\n"+
				"本笔订单：%s｜通道单号：%s｜金额：¥%.2f\n"+
				"建议：核查是否为企业财务统一代付或团伙跑分/测试卡",
			methodLabel,
			payerID,
			len(distinctUsers),
			joinedIDs,
			profile.Username,
			topUp.UserId,
			topUp.WalletMarket(),
			profile.TotalUsedQuota,
			topUp.TradeNo,
			providerTradeNo,
			topUp.Money,
		)
		if sendPaymentRiskFeishuNotice != nil {
			sendPaymentRiskFeishuNotice(title, body)
		}
	}
}

func isWeChatOrderNotExist(err error) bool {
	var apiErr *service.WeChatPayAPIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode == http.StatusNotFound &&
		strings.EqualFold(strings.TrimSpace(apiErr.Code), "ORDERNOTEXIST")
}

func isWeChatOrderSafelyClosed(err error, createTime int64, now time.Time) bool {
	if err == nil {
		return true
	}
	if isWeChatOrderNotExist(err) {
		return createTime > 0 && now.Sub(time.Unix(createTime, 0)) >= weChatNativeOrderNotExistGrace
	}
	var apiErr *service.WeChatPayAPIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusBadRequest &&
			strings.EqualFold(strings.TrimSpace(apiErr.Code), "ORDER_CLOSED")
	}
	return false
}

// closeUserPendingDirectOrders attempts best-effort upstream closure of any
// remaining pending WeChat Native or Alipay Direct orders owned by userID so
// in-flight QR codes stop collecting funds.
func closeUserPendingDirectOrders(ctx context.Context, userID int, excludeTradeNo string) int {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now()

	var wxClient *service.WeChatPayNativeClient
	var aliClient *service.AlipayDirectClient
	getWeChatClient := func() *service.WeChatPayNativeClient {
		if wxClient != nil {
			return wxClient
		}
		cfg := operation_setting.GetWeChatPayNativeConfig()
		if !cfg.Configured() {
			return nil
		}
		client, err := newWeChatPayNativeClient(cfg)
		if err != nil {
			log.Printf("direct payment 自动关单初始化微信客户端失败: user_id=%d err=%v", userID, err)
			return nil
		}
		wxClient = client
		return wxClient
	}
	getAlipayClient := func() *service.AlipayDirectClient {
		if aliClient != nil {
			return aliClient
		}
		cfg := operation_setting.GetAlipayDirectConfig()
		if !cfg.Configured() {
			return nil
		}
		client, err := newAlipayDirectClient(cfg)
		if err != nil {
			log.Printf("direct payment 自动关单初始化支付宝客户端失败: user_id=%d err=%v", userID, err)
			return nil
		}
		aliClient = client
		return aliClient
	}

	topUps, err := model.ListPendingTopUpsByUser(userID, directPaymentRiskMethods, excludeTradeNo, 20)
	if err != nil {
		log.Printf("direct payment 自动封禁关单读取 pending 充值订单失败: user_id=%d err=%v", userID, err)
		return 0
	}

	closedCount := 0
	for i := range topUps {
		order := &topUps[i]
		switch order.PaymentMethod {
		case PaymentMethodWeChatNative:
			if !operation_setting.IsWeChatNativeTradeNo(order.TradeNo) {
				continue
			}
			client := getWeChatClient()
			if client == nil {
				continue
			}
			callCtx, cancel := context.WithTimeout(ctx, directPaymentAutoCloseCallTimeout)
			closeErr := client.CloseOrder(callCtx, order.TradeNo)
			cancel()
			if !isWeChatOrderSafelyClosed(closeErr, order.CreateTime, now) {
				log.Printf("direct payment 自动关停微信在途订单未确认关闭: user_id=%d trade_no=%s err=%v", userID, order.TradeNo, closeErr)
				continue
			}
			LockOrder(order.TradeNo)
			res := model.DB.Model(&model.TopUp{}).
				Where("trade_no = ? AND user_id = ? AND status = ?", order.TradeNo, userID, common.TopUpStatusPending).
				Update("status", common.TopUpStatusExpired)
			if res.Error != nil {
				log.Printf("direct payment 标记关单充值过期失败: trade_no=%s err=%v", order.TradeNo, res.Error)
			} else if res.RowsAffected > 0 {
				closedCount++
			}
			UnlockOrder(order.TradeNo)

		case PaymentMethodAlipayDirect:
			if !operation_setting.IsAlipayDirectTradeNo(order.TradeNo) {
				continue
			}
			client := getAlipayClient()
			if client == nil {
				continue
			}
			callCtx, cancel := context.WithTimeout(ctx, directPaymentAutoCloseCallTimeout)
			closeRes, closeErr := client.CloseOrder(callCtx, order.TradeNo)
			cancel()
			if closeErr != nil {
				log.Printf("direct payment 自动关停支付宝在途订单失败: user_id=%d trade_no=%s err=%v", userID, order.TradeNo, closeErr)
				continue
			}
			if closeRes != nil && closeRes.Closed {
				LockOrder(order.TradeNo)
				res := model.DB.Model(&model.TopUp{}).
					Where("trade_no = ? AND user_id = ? AND status = ?", order.TradeNo, userID, common.TopUpStatusPending).
					Update("status", common.TopUpStatusExpired)
				if res.Error != nil {
					log.Printf("direct payment 标记关单充值过期失败: trade_no=%s err=%v", order.TradeNo, res.Error)
				} else if res.RowsAffected > 0 {
					closedCount++
				}
				UnlockOrder(order.TradeNo)
			}
		}
	}

	if closedCount > 0 {
		log.Printf("direct payment 自动封禁已关闭在途待支付订单: user_id=%d closed=%d", userID, closedCount)
	}
	return closedCount
}

type directPaymentRiskStateSnapshot struct {
	Exempt       bool
	ResetAt      int64
	Paused       bool
	PausedMethod string
	MaxPayers30d int
}

func computeDirectPaymentRiskState(profile model.UserPaymentRiskProfile, now time.Time) directPaymentRiskStateSnapshot {
	snap := directPaymentRiskStateSnapshot{
		Exempt:  profile.PaymentRiskExempt,
		ResetAt: profile.PaymentRiskResetAt,
	}
	since := model.EffectiveDirectRiskWindowStart(now.Add(-directPaymentRiskLookbackWindow).Unix(), profile.PaymentRiskResetAt)
	isLowUsage := profile.Role < common.RoleAdvancedUser && profile.TotalUsedQuota < directPaymentLowUsageQuotaThreshold()
	multiPayerLimit := directPaymentMultiPayerActiveLim
	if isLowUsage {
		multiPayerLimit = directPaymentMultiPayerLowUsageLim
	}
	isBypassed := profile.Role >= common.RoleAdminUser || profile.PaymentRiskExempt
	for _, method := range directPaymentRiskMethods {
		payers, err := model.ListDistinctTopUpPayerIDs(profile.UserID, method, since)
		if err != nil {
			continue
		}
		if len(payers) > snap.MaxPayers30d {
			snap.MaxPayers30d = len(payers)
		}
		if !isBypassed && !snap.Paused && len(payers) >= multiPayerLimit {
			snap.Paused = true
			snap.PausedMethod = method
		}
	}
	return snap
}

func hydrateAdminUserPaymentRiskView(view *model.AdminUserView, now time.Time) {
	if view == nil || view.Id <= 0 {
		return
	}
	profile, err := model.GetUserPaymentRiskProfile(view.Id)
	if err != nil {
		return
	}
	snap := computeDirectPaymentRiskState(profile, now)
	view.PaymentRiskExempt = snap.Exempt
	view.PaymentRiskResetAt = snap.ResetAt
	view.PaymentRiskPaused = snap.Paused
	view.PaymentRiskPausedMethod = snap.PausedMethod
	view.PaymentRiskPayers30d = snap.MaxPayers30d
}

type adminUpdateUserPaymentRiskRequest struct {
	PaymentRiskExempt *bool `json:"payment_risk_exempt"`
	ResetPaymentRisk  bool  `json:"reset_payment_risk"`
	ReEnableUser      bool  `json:"re_enable_user"`
}

// AdminUpdateUserPaymentRisk updates a user's direct-payment risk whitelist
// flag and/or resets the active payment-risk lookback window (optionally
// re-enabling a disabled user) without deleting historical payer audit rows.
// Route: PUT /api/user/:id/payment_risk (AdminAuth)
func AdminUpdateUserPaymentRisk(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	var req adminUpdateUserPaymentRiskRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if req.PaymentRiskExempt == nil && !req.ResetPaymentRisk {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	target, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, target.Role) {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionSameLevel)
		return
	}

	now := time.Now()
	profile, reEnabled, err := model.UpdateUserPaymentRiskControl(target.Id, req.PaymentRiskExempt, req.ResetPaymentRisk, req.ReEnableUser, now.Unix())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if cacheErr := model.InvalidateUserCache(target.Id); cacheErr != nil {
		log.Printf("direct payment 后台更新支付风控后失效用户缓存失败: user_id=%d err=%v", target.Id, cacheErr)
	}

	var actions []string
	if req.PaymentRiskExempt != nil {
		if *req.PaymentRiskExempt {
			actions = append(actions, "加入支付风控白名单")
		} else {
			actions = append(actions, "移出支付风控白名单")
		}
	}
	if req.ResetPaymentRisk {
		actions = append(actions, fmt.Sprintf("解除支付风控拦截(reset_at=%d)", profile.PaymentRiskResetAt))
	}
	if reEnabled {
		actions = append(actions, "重新启用账号")
	}
	adminID := c.GetInt("id")
	logMsg := fmt.Sprintf("admin_id=%d 更新支付风控: user_id=%d username=%s actions=[%s]",
		adminID, target.Id, target.Username, strings.Join(actions, ", "))
	model.RecordLog(target.Id, model.LogTypeManage, logMsg)
	common.SysLog(logMsg)

	snap := computeDirectPaymentRiskState(profile, now)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"id":                         target.Id,
			"status":                     profile.Status,
			"re_enabled":                 reEnabled,
			"payment_risk_exempt":        snap.Exempt,
			"payment_risk_reset_at":      snap.ResetAt,
			"payment_risk_paused":        snap.Paused,
			"payment_risk_paused_method": snap.PausedMethod,
			"payment_risk_payers_30d":    snap.MaxPayers30d,
		},
	})
}
