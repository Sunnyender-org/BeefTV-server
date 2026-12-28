package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type capturedRiskNotice struct {
	Title string
	Body  string
}

func captureBeefTVPaymentRiskHooks(t *testing.T) (*sync.Mutex, *[]capturedRiskNotice, *[]string) {
	t.Helper()
	var mu sync.Mutex
	notices := make([]capturedRiskNotice, 0)
	closeCalls := make([]string, 0)

	prevSend := sendPaymentRiskFeishuNotice
	prevComplaintSend := sendWeChatComplaintFeishuNotice
	prevClose := dispatchClosePendingDirectOrders

	sendPaymentRiskFeishuNotice = func(title, body string) {
		mu.Lock()
		notices = append(notices, capturedRiskNotice{Title: title, Body: body})
		mu.Unlock()
	}
	sendWeChatComplaintFeishuNotice = func(_ context.Context, title, body string) error {
		mu.Lock()
		notices = append(notices, capturedRiskNotice{Title: title, Body: body})
		mu.Unlock()
		return nil
	}
	dispatchClosePendingDirectOrders = func(userID int, excludeTradeNo string) {
		mu.Lock()
		closeCalls = append(closeCalls, fmt.Sprintf("%d:%s", userID, excludeTradeNo))
		mu.Unlock()
		closeUserPendingDirectOrders(context.Background(), userID, excludeTradeNo)
	}

	weChatComplaintsLastPollUnix.Store(0)
	weChatComplaintsAlertedMu.Lock()
	weChatComplaintsAlertedAt = make(map[string]time.Time)
	weChatComplaintsAlertedMu.Unlock()

	t.Cleanup(func() {
		sendPaymentRiskFeishuNotice = prevSend
		sendWeChatComplaintFeishuNotice = prevComplaintSend
		dispatchClosePendingDirectOrders = prevClose
		weChatComplaintsLastPollUnix.Store(0)
		weChatComplaintsAlertedMu.Lock()
		weChatComplaintsAlertedAt = make(map[string]time.Time)
		weChatComplaintsAlertedMu.Unlock()
	})

	return &mu, &notices, &closeCalls
}

func TestDirectPaymentAmountGuardAndEnterpriseFreeze(t *testing.T) {
	captureBeefTVPaymentRiskHooks(t)
	fix, _ := setupWeChatNativeControllerTest(t, func(f *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		f.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=beeftv_ok"}`))
	})
	ps := operation_setting.GetPaymentSetting()
	oldOpts := append([]int(nil), ps.AmountOptions...)
	ps.AmountOptions = []int{20, 50, 100, 200, 500}
	t.Cleanup(func() { ps.AmountOptions = oldOpts })

	// Odd laundering amounts rejected.
	for _, odd := range []int{285, 298, 359, 17} {
		w := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, fmt.Sprintf(`{"amount":%d}`, odd), CreateEnterpriseWeChatNativeTopUp)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Contains(t, w.Body.String(), "10 的整数倍")
	}

	// Exact canary min_topup=1 accepted AND preserves AffiliateOrderFreeze atomically.
	wCanary := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":1}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wCanary.Code)
	var resp struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wCanary.Body.Bytes(), &resp))
	created, err := model.FindTopUpByTradeNo(resp.Data.TradeNo)
	require.NoError(t, err)
	require.NotNil(t, created)
	require.Equal(t, int64(service.WeChatPayDefaultOrderExpiry/time.Second), created.PaymentCodeExpiresAt-created.CreateTime)
	require.Equal(t, 3*time.Minute, service.WeChatPayDefaultOrderExpiry)
	require.Equal(t, 3*time.Minute, service.AlipayDefaultOrderExpiry)

	var freezeCount int64
	require.NoError(t, model.DB.Model(&model.AffiliateOrderFreeze{}).Where("top_up_id = ?", created.Id).Count(&freezeCount).Error)
	require.Equal(t, int64(1), freezeCount, "enterprise direct top-up must preserve affiliate order freeze")
}

func TestDirectPaymentMultiPayerAutoDisableAutoCloseAndSharedPayer(t *testing.T) {
	mu, notices, closeCalls := captureBeefTVPaymentRiskHooks(t)

	var closedMu sync.Mutex
	closedWeChat := make([]string, 0)
	fix, _ := setupWeChatNativeControllerTest(t, func(f *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/close") {
			parts := strings.Split(r.URL.Path, "/")
			tradeNo := parts[len(parts)-2]
			closedMu.Lock()
			closedWeChat = append(closedWeChat, tradeNo)
			closedMu.Unlock()
			if strings.Contains(tradeNo, "RECENTNOTEXIST") {
				f.writeSignedWeChatResponse(t, w, http.StatusNotFound, []byte(`{"code":"ORDERNOTEXIST","message":"订单不存在"}`))
				return
			}
			f.writeSignedWeChatResponse(t, w, http.StatusNoContent, nil)
			return
		}
		f.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=ok"}`))
	})

	now := time.Now().Unix()
	// 1st settled order with OpenID A.
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: fix.user.Id, Amount: 50, Money: 50, TradeNo: "WXTRISK00000000000001",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		ProviderTradeNo: "420000100001", PayerID: "ox_beeftv_payer_A", BankType: "OTHERS",
		CreateTime: now - 200, CompleteTime: now - 180, Status: common.TopUpStatusSuccess,
	}).Error)
	// 2nd pending order (about to settle with OpenID B).
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: fix.user.Id, Amount: 50, Money: 50, TradeNo: "WXTRISK00000000000002",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		CreateTime: now - 100, Status: common.TopUpStatusPending,
	}).Error)
	// 3rd pending order (normal close -> 204 -> expired).
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: fix.user.Id, Amount: 50, Money: 50, TradeNo: "WXTRISK00000000000003",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		CreateTime: now - 40, Status: common.TopUpStatusPending,
	}).Error)
	// 4th pending order (recent ORDERNOTEXIST within 5m grace -> must stay pending!).
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: fix.user.Id, Amount: 50, Money: 50, TradeNo: "WXTRECENTNOTEXIST0004",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		CreateTime: now - 15, Status: common.TopUpStatusPending,
	}).Error)

	// Settle 2nd order with distinct OpenID B via verified WeChat webhook.
	notifyReq := fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", map[string]any{
		"appid":          fix.cfg.AppID,
		"mchid":          fix.cfg.MchID,
		"out_trade_no":   "WXTRISK00000000000002",
		"transaction_id": "420000100002",
		"trade_type":     "NATIVE",
		"trade_state":    "SUCCESS",
		"bank_type":      "OTHERS",
		"payer":          map[string]any{"openid": "ox_beeftv_payer_B"},
		"amount":         map[string]any{"total": 5000, "payer_total": 5000, "currency": "CNY", "payer_currency": "CNY"},
	}, now, "", nil, nil)
	wNotify := performWeChatNotifyRequest(t, notifyReq)
	require.Equal(t, http.StatusOK, wNotify.Code)

	// Verify metadata persisted & PayerID hidden from JSON.
	settled, err := model.FindTopUpByTradeNo("WXTRISK00000000000002")
	require.NoError(t, err)
	require.Equal(t, "420000100002", settled.ProviderTradeNo)
	require.Equal(t, "ox_beeftv_payer_B", settled.PayerID)
	require.Equal(t, "OTHERS", settled.BankType)
	marshaled, err := common.Marshal(settled)
	require.NoError(t, err)
	require.NotContains(t, string(marshaled), "ox_beeftv_payer_B")

	// Low-usage user MUST be atomically disabled & pending order #3 closed while #4 respects 5m grace.
	var reloaded model.User
	require.NoError(t, model.DB.First(&reloaded, fix.user.Id).Error)
	require.Equal(t, common.UserStatusDisabled, reloaded.Status)

	order3, err := model.FindTopUpByTradeNo("WXTRISK00000000000003")
	require.NoError(t, err)
	require.Equal(t, common.TopUpStatusExpired, order3.Status)

	order4, err := model.FindTopUpByTradeNo("WXTRECENTNOTEXIST0004")
	require.NoError(t, err)
	require.Equal(t, common.TopUpStatusPending, order4.Status, "recent ORDERNOTEXIST within 5m grace must remain pending")

	mu.Lock()
	require.Len(t, *closeCalls, 1)
	require.Len(t, *notices, 1)
	require.Contains(t, (*notices)[0].Title, "已自动封禁")
	mu.Unlock()

	closedMu.Lock()
	require.Contains(t, closedWeChat, "WXTRISK00000000000003")
	require.Contains(t, closedWeChat, "WXTRECENTNOTEXIST0004")
	closedMu.Unlock()

	// Disabled user blocked from creating any new order under row lock.
	wBlocked := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":50}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusForbidden, wBlocked.Code)

	// Shared payer across accounts: 2nd account stays silent (threshold is 3);
	// 3rd account triggers 1 shared-payer alert.
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: fix.otherUser.Id, Amount: 50, Money: 50, TradeNo: "WXTSHARE0000000000001",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		CreateTime: now - 30, Status: common.TopUpStatusPending,
	}).Error)
	shareReq2 := fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", map[string]any{
		"appid":          fix.cfg.AppID,
		"mchid":          fix.cfg.MchID,
		"out_trade_no":   "WXTSHARE0000000000001",
		"transaction_id": "420000100098",
		"trade_type":     "NATIVE",
		"trade_state":    "SUCCESS",
		"bank_type":      "OTHERS",
		"payer":          map[string]any{"openid": "ox_beeftv_payer_A"},
		"amount":         map[string]any{"total": 5000, "payer_total": 5000, "currency": "CNY", "payer_currency": "CNY"},
	}, now, "", nil, nil)
	require.Equal(t, http.StatusOK, performWeChatNotifyRequest(t, shareReq2).Code)

	mu.Lock()
	require.Len(t, *notices, 1, "shared payer reaching only 2 accounts should stay silent")
	mu.Unlock()

	thirdUser := &model.User{Username: "third-share-beeftv", Password: "x", AffCode: "thrshr", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(thirdUser).Error)
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: thirdUser.Id, Amount: 50, Money: 50, TradeNo: "WXTSHARE0000000000002",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		CreateTime: now - 20, Status: common.TopUpStatusPending,
	}).Error)
	shareReq3 := fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", map[string]any{
		"appid":          fix.cfg.AppID,
		"mchid":          fix.cfg.MchID,
		"out_trade_no":   "WXTSHARE0000000000002",
		"transaction_id": "420000100099",
		"trade_type":     "NATIVE",
		"trade_state":    "SUCCESS",
		"bank_type":      "OTHERS",
		"payer":          map[string]any{"openid": "ox_beeftv_payer_A"},
		"amount":         map[string]any{"total": 5000, "payer_total": 5000, "currency": "CNY", "payer_currency": "CNY"},
	}, now, "", nil, nil)
	require.Equal(t, http.StatusOK, performWeChatNotifyRequest(t, shareReq3).Code)

	mu.Lock()
	require.Len(t, *notices, 2)
	require.Contains(t, (*notices)[1].Title, "跨账号同付款人")
	require.Contains(t, (*notices)[1].Body, "3 个不同账号")
	mu.Unlock()

	// Repeat settlement on thirdUser with the same payer stays silent.
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: thirdUser.Id, Amount: 50, Money: 50, TradeNo: "WXTSHARE0000000000003",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		CreateTime: now - 10, Status: common.TopUpStatusPending,
	}).Error)
	shareReq3Repeat := fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", map[string]any{
		"appid":          fix.cfg.AppID,
		"mchid":          fix.cfg.MchID,
		"out_trade_no":   "WXTSHARE0000000000003",
		"transaction_id": "420000100100",
		"trade_type":     "NATIVE",
		"trade_state":    "SUCCESS",
		"bank_type":      "OTHERS",
		"payer":          map[string]any{"openid": "ox_beeftv_payer_A"},
		"amount":         map[string]any{"total": 5000, "payer_total": 5000, "currency": "CNY", "payer_currency": "CNY"},
	}, now, "", nil, nil)
	require.Equal(t, http.StatusOK, performWeChatNotifyRequest(t, shareReq3Repeat).Code)
	mu.Lock()
	require.Len(t, *notices, 2, "repeat settlement on existing (user, payer) edge must stay silent")
	mu.Unlock()
}

func TestDirectPaymentVelocityLiveStackingAndConcurrentBurst(t *testing.T) {
	captureBeefTVPaymentRiskHooks(t)
	fix, _ := setupWeChatNativeControllerTest(t, func(f *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		f.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=ok"}`))
	})

	// Low-usage >¥500 blocked.
	wBig := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":600}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusForbidden, wBig.Code)

	// Live-pending stacking blocked: 1st ¥500 ok, 2nd ¥500 blocked.
	w500a := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":500}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, w500a.Code)
	w500b := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":500}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusForbidden, w500b.Code)

	// Disabled user (0 prior payers) rejected 403 under row lock.
	disabledUser := &model.User{Username: "disabled-beeftv", Password: "x", AffCode: "disbeeftv", Status: common.UserStatusDisabled}
	require.NoError(t, model.DB.Create(disabledUser).Error)
	fix.cfg.Mode = operation_setting.WeChatPayNativeModeOn
	operation_setting.SetWeChatPayNativeConfigForTest(fix.cfg)
	wDis := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", disabledUser.Id, `{"amount":50}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusForbidden, wDis.Code)

	// Concurrent 8-goroutine burst on an active enterprise user -> exactly 5 succeed in 10m, 3 rejected with 429.
	require.Equal(t, int64(5), directPaymentRiskMaxPendingOrders)
	require.Equal(t, 10*time.Minute, directPaymentRiskPendingWindow)
	activeUser := &model.User{Username: "active-burst", Password: "x", AffCode: "actburst", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(activeUser).Error)
	require.NoError(t, model.DB.Create(&model.UserWallet{
		UserID: activeUser.Id, Market: model.WalletMarketEnterprise,
		Quota: int(common.QuotaPerUnit) * 20, UsedQuota: int(common.QuotaPerUnit) * 5, RequestCount: 10,
	}).Error)

	const workers = 8
	var wg sync.WaitGroup
	var resMu sync.Mutex
	okCount, rateLimitedCount := 0, 0
	startCh := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startCh
			topUp := &model.TopUp{
				UserId:        activeUser.Id,
				Amount:        50,
				Money:         50,
				TradeNo:       fmt.Sprintf("WXTBRST%02d1234567890", idx),
				PaymentMethod: PaymentMethodWeChatNative,
				ProductType:   model.TopUpProductTypeEnterpriseCredit,
				CreateTime:    time.Now().Unix(),
				Status:        common.TopUpStatusPending,
			}
			status, _, err := createDirectPaymentPendingTopUp(topUp, false, time.Now())
			resMu.Lock()
			if err == nil && status == 0 {
				okCount++
			} else if status == http.StatusTooManyRequests {
				rateLimitedCount++
			}
			resMu.Unlock()
		}(i)
	}
	close(startCh)
	wg.Wait()
	require.Equal(t, int(directPaymentRiskMaxPendingOrders), okCount)
	require.Equal(t, workers-int(directPaymentRiskMaxPendingOrders), rateLimitedCount)
}

func TestWeChatComplaintsV2PollingRetryAndDedup(t *testing.T) {
	mu, notices, _ := captureBeefTVPaymentRiskHooks(t)

	state := "PENDING"
	pollCalls := 0
	fix, _ := setupWeChatNativeControllerTest(t, func(f *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v3/merchant-service/complaints-v2", r.URL.Path)
		pollCalls++
		payload := fmt.Sprintf(`{"limit":50,"offset":0,"total_count":2,"data":[
			{"complaint_id":"BTV-CMP-001","complaint_time":"2026-12-11T11:00:00+08:00","complaint_detail":"二维码被骗付款","complaint_state":"%s","payer_openid":"ox_victim_01","complaint_order_info":[{"transaction_id":"420000888001","out_trade_no":"WXTBTV00000000000001","amount":28500}]},
			{"complaint_id":"BTV-CMP-002","complaint_time":"2026-12-11T09:00:00+08:00","complaint_detail":"已处理","complaint_state":"PROCESSED","payer_openid":"ox_victim_02","complaint_order_info":[{"transaction_id":"420000888002","out_trade_no":"WXTBTV00000000000002","amount":5000}]}
		]}`, state)
		f.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(payload))
	})

	now := time.Date(2026, 12, 11, 13, 0, 0, 0, weChatComplaintsBeijingZone)
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: fix.user.Id, Amount: 285, Money: 285, TradeNo: "WXTBTV00000000000001",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		ProviderTradeNo: "420000888001", PayerID: "ox_victim_01",
		CreateTime: now.Add(-time.Hour).Unix(), CompleteTime: now.Add(-50 * time.Minute).Unix(),
		Status: common.TopUpStatusSuccess,
	}).Error)

	// Transient Feishu failure MUST NOT poison dedup.
	failOnce := true
	prevSend := sendWeChatComplaintFeishuNotice
	sendWeChatComplaintFeishuNotice = func(ctx context.Context, title, body string) error {
		if failOnce {
			return errors.New("feishu transient 503")
		}
		return prevSend(ctx, title, body)
	}
	checked, alerted, err := pollWeChatComplaintsNow(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, 2, checked)
	require.Equal(t, 0, alerted)

	// Next poll delivers and records dedup; skips PROCESSED.
	failOnce = false
	checked, alerted, err = pollWeChatComplaintsNow(context.Background(), now.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, 2, checked)
	require.Equal(t, 1, alerted)
	mu.Lock()
	require.Len(t, *notices, 1)
	require.Contains(t, (*notices)[0].Body, fix.user.Username)
	mu.Unlock()

	// Duplicate skipped.
	_, alerted, err = pollWeChatComplaintsNow(context.Background(), now.Add(2*time.Minute))
	require.NoError(t, err)
	require.Equal(t, 0, alerted)

	// State change alerts once.
	state = "PROCESSING"
	_, alerted, err = pollWeChatComplaintsNow(context.Background(), now.Add(3*time.Minute))
	require.NoError(t, err)
	require.Equal(t, 1, alerted)

	// 10m throttle check.
	before := pollCalls
	pollWeChatComplaintsIfDue(context.Background(), now)
	require.Equal(t, before+1, pollCalls)
	pollWeChatComplaintsIfDue(context.Background(), now.Add(5*time.Minute))
	require.Equal(t, before+1, pollCalls)
	pollWeChatComplaintsIfDue(context.Background(), now.Add(10*time.Minute))
	require.Equal(t, before+2, pollCalls)
}

func TestAlipayDirectPayerMetaAndCloseOrder(t *testing.T) {
	mu, notices, _ := captureBeefTVPaymentRiskHooks(t)

	closedAlipay := false
	fix, _ := setupAlipayDirectControllerTest(t, func(f *alipayDirectTestFixture, w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		method := r.Form.Get("method")
		if method == "alipay.trade.close" {
			closedAlipay = true
			nodeBytes, _ := json.Marshal(map[string]any{
				"code":         "10000",
				"msg":          "Success",
				"out_trade_no": "ALTCLOSE0000000000001",
				"trade_no":     "2026121122001400999",
			})
			sig := f.signAlipayRaw(t, nodeBytes)
			_, _ = fmt.Fprintf(w, `{"alipay_trade_close_response":%s,"sign":%q}`, nodeBytes, sig)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	now := time.Now().Unix()
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: fix.user.Id, Amount: 50, Money: 50, TradeNo: "ALTRISK00000000000001",
		PaymentMethod: PaymentMethodAlipayDirect, ProductType: model.TopUpProductTypeEnterpriseCredit,
		ProviderTradeNo: "2026121122001400001", PayerID: "ali_openid_A", BankType: "ALIPAYACCOUNT",
		CreateTime: now - 200, CompleteTime: now - 180, Status: common.TopUpStatusSuccess,
	}).Error)
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: fix.user.Id, Amount: 50, Money: 50, TradeNo: "ALTRISK00000000000002",
		PaymentMethod: PaymentMethodAlipayDirect, ProductType: model.TopUpProductTypeEnterpriseCredit,
		CreateTime: now - 80, Status: common.TopUpStatusPending,
	}).Error)
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: fix.user.Id, Amount: 50, Money: 50, TradeNo: "ALTCLOSE0000000000001",
		PaymentMethod: PaymentMethodAlipayDirect, ProductType: model.TopUpProductTypeEnterpriseCredit,
		CreateTime: now - 30, Status: common.TopUpStatusPending,
	}).Error)

	// Settle 2nd Alipay order with distinct buyer_open_id -> auto-disable + alipay.trade.close pending order!
	vals := fix.signAlipayCallback(t, map[string]string{
		"app_id":         fix.cfg.AppID,
		"seller_id":      fix.cfg.SellerID,
		"out_trade_no":   "ALTRISK00000000000002",
		"trade_no":       "2026121122001400002",
		"trade_status":   "TRADE_SUCCESS",
		"total_amount":   "50.00",
		"buyer_open_id":  "ali_openid_B",
		"fund_bill_list": `[{"fundChannel":"PCREDIT","amount":"50.00"}]`,
	})
	w := performAlipayNotifyRequest(t, vals)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "success", w.Body.String())

	var reloaded model.User
	require.NoError(t, model.DB.First(&reloaded, fix.user.Id).Error)
	require.Equal(t, common.UserStatusDisabled, reloaded.Status)
	require.True(t, closedAlipay)

	closedOrder, err := model.FindTopUpByTradeNo("ALTCLOSE0000000000001")
	require.NoError(t, err)
	require.Equal(t, common.TopUpStatusExpired, closedOrder.Status)

	mu.Lock()
	require.Len(t, *notices, 1)
	require.Contains(t, (*notices)[0].Title, "支付宝直连")
	mu.Unlock()
}

func performWeChatNotifyRequest(t *testing.T, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := createTestGinContext(w, req)
	WeChatPayNativeNotify(c)
	return w
}

func performAlipayNotifyRequest(t *testing.T, vals url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/payments/alipay/notify", strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	c, _ := createTestGinContext(w, req)
	AlipayDirectNotify(c)
	return w
}

func createTestGinContext(w *httptest.ResponseRecorder, req *http.Request) (*gin.Context, *gin.Engine) {
	c, r := gin.CreateTestContext(w)
	c.Request = req
	return c, r
}

func TestDirectPaymentAdvancedUserAdminResetAndExempt(t *testing.T) {
	mu, notices, _ := captureBeefTVPaymentRiskHooks(t)
	fix, _ := setupWeChatNativeControllerTest(t, func(f *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		f.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=beeftv_admin_risk"}`))
	})
	fix.cfg.Mode = operation_setting.WeChatPayNativeModeOn
	operation_setting.SetWeChatPayNativeConfigForTest(fix.cfg)
	require.NoError(t, model.DB.AutoMigrate(
		&model.Token{},
		&model.AnalyticsUserAttribution{},
		&model.Option{},
		&model.AffiliateRateOverride{},
		&model.AffiliateWallet{},
	))

	adminActor := &model.User{Username: "ops-admin", Password: "x", AffCode: "opsadm", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	peerAdmin := &model.User{Username: "peer-admin", Password: "x", AffCode: "peeradm", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(adminActor).Error)
	require.NoError(t, model.DB.Create(peerAdmin).Error)

	callAdminPaymentRisk := func(actorID, actorRole, targetID int, payload map[string]any) *httptest.ResponseRecorder {
		raw, err := common.Marshal(payload)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/user/%d/payment_risk", targetID), strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		c, _ := createTestGinContext(w, req)
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(targetID)}}
		c.Set("id", actorID)
		c.Set("role", actorRole)
		AdminUpdateUserPaymentRisk(c)
		return w
	}

	settleWx := func(tradeNo, txID, openID string, cents int) {
		notifyReq := fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", map[string]any{
			"appid":          fix.cfg.AppID,
			"mchid":          fix.cfg.MchID,
			"out_trade_no":   tradeNo,
			"transaction_id": txID,
			"trade_type":     "NATIVE",
			"trade_state":    "SUCCESS",
			"bank_type":      "OTHERS",
			"payer":          map[string]any{"openid": openID},
			"amount":         map[string]any{"total": cents, "payer_total": cents, "currency": "CNY", "payer_currency": "CNY"},
		}, time.Now().Unix(), "", nil, nil)
		require.Equal(t, http.StatusOK, performWeChatNotifyRequest(t, notifyReq).Code)
	}

	// 1. RoleAdvancedUser (role=2) with 0 usage bypasses low-usage ¥500/24h cap and 2-payer auto-disable.
	advUser := &model.User{Username: "vip-beeftv", Password: "x", AffCode: "vipbtv", Role: common.RoleAdvancedUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(advUser).Error)

	wAdvBig := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", advUser.Id, `{"amount":1000}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wAdvBig.Code, "advanced user should bypass low-usage 24h cap: %s", wAdvBig.Body.String())
	var advResp1 struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wAdvBig.Body.Bytes(), &advResp1))
	settleWx(advResp1.Data.TradeNo, "420000910001", "ox_adv_A", 100000)

	wAdv2 := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", advUser.Id, `{"amount":100}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wAdv2.Code)
	var advResp2 struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wAdv2.Body.Bytes(), &advResp2))
	settleWx(advResp2.Data.TradeNo, "420000910002", "ox_adv_B", 10000)

	var reloadedAdv model.User
	require.NoError(t, model.DB.First(&reloadedAdv, advUser.Id).Error)
	require.Equal(t, common.UserStatusEnabled, reloadedAdv.Status)
	mu.Lock()
	require.Empty(t, *notices, "advanced/active user at 2 distinct payers should not emit early warning alert")
	mu.Unlock()

	// 3rd distinct payer on advanced user triggers checkout-pause alert.
	wAdv3 := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", advUser.Id, `{"amount":100}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wAdv3.Code)
	var advResp3 struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wAdv3.Body.Bytes(), &advResp3))
	settleWx(advResp3.Data.TradeNo, "420000910003", "ox_adv_C", 10000)

	mu.Lock()
	require.Len(t, *notices, 1)
	require.Contains(t, (*notices)[0].Body, "已自动暂停该账号全部直连扫码充值")
	mu.Unlock()

	// 4th top-up attempt on advanced user is now paused.
	wAdv4 := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", advUser.Id, `{"amount":100}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusForbidden, wAdv4.Code)

	// 2. Role boundary: Admin cannot modify peer Admin; empty request rejected.
	wDenied := callAdminPaymentRisk(adminActor.Id, common.RoleAdminUser, peerAdmin.Id, map[string]any{"reset_payment_risk": true})
	var deniedResp struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(wDenied.Body.Bytes(), &deniedResp))
	require.False(t, deniedResp.Success)

	// 3. Admin reset_payment_risk + re_enable_user unblocks disabled common user while keeping audit payer_id rows.
	resetUser := &model.User{Username: "reset-beeftv", Password: "x", AffCode: "rstbtv", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(resetUser).Error)
	now := time.Now().Unix()
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: resetUser.Id, Amount: 50, Money: 50, TradeNo: "WXTRST00000000000001",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		ProviderTradeNo: "420000920001", PayerID: "ox_rst_A",
		CreateTime: now - 120, CompleteTime: now - 100, Status: common.TopUpStatusSuccess,
	}).Error)
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: resetUser.Id, Amount: 50, Money: 50, TradeNo: "WXTRST00000000000002",
		PaymentMethod: PaymentMethodWeChatNative, ProductType: model.TopUpProductTypeEnterpriseCredit,
		CreateTime: now - 60, Status: common.TopUpStatusPending,
	}).Error)
	settleWx("WXTRST00000000000002", "420000920002", "ox_rst_B", 5000)

	var rawResetUser model.User
	require.NoError(t, model.DB.First(&rawResetUser, resetUser.Id).Error)
	require.Equal(t, common.UserStatusDisabled, rawResetUser.Status)

	rawJSON, err := common.Marshal(&rawResetUser)
	require.NoError(t, err)
	require.NotContains(t, string(rawJSON), "payment_risk_exempt")
	require.NotContains(t, string(rawJSON), "payment_risk_reset_at")

	// GetUser hydrates payment-risk fields for admin UI.
	wGet := httptest.NewRecorder()
	reqGet := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/user/%d", resetUser.Id), nil)
	cGet, _ := createTestGinContext(wGet, reqGet)
	cGet.Params = gin.Params{{Key: "id", Value: strconv.Itoa(resetUser.Id)}}
	cGet.Set("id", adminActor.Id)
	cGet.Set("role", common.RoleAdminUser)
	GetUser(cGet)
	require.Equal(t, http.StatusOK, wGet.Code)
	var getResp struct {
		Success bool `json:"success"`
		Data    struct {
			PaymentRiskPaused    bool `json:"payment_risk_paused"`
			PaymentRiskPayers30d int  `json:"payment_risk_payers_30d"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wGet.Body.Bytes(), &getResp))
	require.True(t, getResp.Success)
	require.True(t, getResp.Data.PaymentRiskPaused)
	require.Equal(t, 2, getResp.Data.PaymentRiskPayers30d)

	// Admin unblocks and re-enables user.
	wReset := callAdminPaymentRisk(adminActor.Id, common.RoleAdminUser, resetUser.Id, map[string]any{
		"reset_payment_risk": true,
		"re_enable_user":     true,
	})
	require.Equal(t, http.StatusOK, wReset.Code)
	var resetResp struct {
		Success bool `json:"success"`
		Data    struct {
			Status               int   `json:"status"`
			ReEnabled            bool  `json:"re_enabled"`
			PaymentRiskResetAt   int64 `json:"payment_risk_reset_at"`
			PaymentRiskPaused    bool  `json:"payment_risk_paused"`
			PaymentRiskPayers30d int   `json:"payment_risk_payers_30d"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wReset.Body.Bytes(), &resetResp))
	require.True(t, resetResp.Success)
	require.Equal(t, common.UserStatusEnabled, resetResp.Data.Status)
	require.True(t, resetResp.Data.ReEnabled)
	require.False(t, resetResp.Data.PaymentRiskPaused)
	require.Equal(t, 0, resetResp.Data.PaymentRiskPayers30d)
	require.Greater(t, resetResp.Data.PaymentRiskResetAt, int64(0))

	var histCount int64
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("user_id = ? AND payer_id != ''", resetUser.Id).Count(&histCount).Error)
	require.Equal(t, int64(2), histCount)

	wAfterReset := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", resetUser.Id, `{"amount":50}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wAfterReset.Code, wAfterReset.Body.String())

	// 4. payment_risk_exempt survives generic User.Update() and exempts low-usage cap & multi-payer ban/pause.
	wlUser := &model.User{Username: "wl-beeftv", Password: "x", AffCode: "wlbtv", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(wlUser).Error)

	wWL := callAdminPaymentRisk(adminActor.Id, common.RoleAdminUser, wlUser.Id, map[string]any{
		"payment_risk_exempt": true,
		"reset_payment_risk":  true,
	})
	require.Equal(t, http.StatusOK, wWL.Code)
	var wlResp struct {
		Success bool `json:"success"`
		Data    struct {
			PaymentRiskExempt  bool  `json:"payment_risk_exempt"`
			PaymentRiskResetAt int64 `json:"payment_risk_reset_at"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wWL.Body.Bytes(), &wlResp))
	require.True(t, wlResp.Success)
	require.True(t, wlResp.Data.PaymentRiskExempt)

	genericSave := &model.User{
		Id:          wlUser.Id,
		Username:    wlUser.Username,
		DisplayName: "Saved Name",
		Group:       "default",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
	}
	require.NoError(t, genericSave.Update(false))
	var checkWL model.User
	require.NoError(t, model.DB.First(&checkWL, wlUser.Id).Error)
	require.True(t, checkWL.PaymentRiskExempt)
	require.Equal(t, wlResp.Data.PaymentRiskResetAt, checkWL.PaymentRiskResetAt)

	wWLBig := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", wlUser.Id, `{"amount":1000}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wWLBig.Code)

	// Exempt user stays silent at 2 payers, emits whitelist-exempt alert on 3rd distinct payer,
	// and stays silent on repeat settlement from an already-seen payer at >= 3.
	// Shift reset_at back by 5s so orders settled in the current Unix second fall inside the active window
	// (EffectiveDirectRiskWindowStart uses resetAt+1 to exclude pre-reset same-second orders).
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", wlUser.Id).
		Update("payment_risk_reset_at", time.Now().Unix()-5).Error)
	mu.Lock()
	beforeWLNotices := len(*notices)
	mu.Unlock()
	for i, payer := range []string{"ox_wl_A", "ox_wl_B"} {
		w := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", wlUser.Id, `{"amount":50}`, CreateEnterpriseWeChatNativeTopUp)
		require.Equal(t, http.StatusOK, w.Code)
		var r struct {
			Data struct {
				TradeNo string `json:"trade_no"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &r))
		settleWx(r.Data.TradeNo, fmt.Sprintf("42000093000%d", i+1), payer, 5000)
	}
	mu.Lock()
	require.Len(t, *notices, beforeWLNotices, "exempt user at 2 distinct payers should stay silent")
	mu.Unlock()

	for i, payer := range []string{"ox_wl_C", "ox_wl_A"} {
		w := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", wlUser.Id, `{"amount":50}`, CreateEnterpriseWeChatNativeTopUp)
		require.Equal(t, http.StatusOK, w.Code)
		var r struct {
			Data struct {
				TradeNo string `json:"trade_no"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &r))
		settleWx(r.Data.TradeNo, fmt.Sprintf("42000093000%d", i+3), payer, 5000)
	}
	mu.Lock()
	require.Len(t, *notices, beforeWLNotices+1, "exempt user should alert once on 3rd distinct payer and stay silent on repeat payer")
	require.Contains(t, (*notices)[beforeWLNotices].Body, "支付风控白名单")
	mu.Unlock()

	// 5. High-usage RoleCommonUser (TotalUsedQuota >= threshold) stays silent at 2 payers
	// and pauses + alerts at 3 distinct payers.
	activeCommon := &model.User{Username: "active-common-beeftv", Password: "x", AffCode: "actcmn", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(activeCommon).Error)
	require.NoError(t, model.DB.Create(&model.UserWallet{
		UserID: activeCommon.Id, Market: model.WalletMarketEnterprise,
		Quota: int(common.QuotaPerUnit) * 20, UsedQuota: int(common.QuotaPerUnit) * 2, RequestCount: 20,
	}).Error)
	mu.Lock()
	beforeActiveNotices := len(*notices)
	mu.Unlock()
	for i, payer := range []string{"ox_act_A", "ox_act_B"} {
		w := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", activeCommon.Id, `{"amount":50}`, CreateEnterpriseWeChatNativeTopUp)
		require.Equal(t, http.StatusOK, w.Code)
		var r struct {
			Data struct {
				TradeNo string `json:"trade_no"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &r))
		settleWx(r.Data.TradeNo, fmt.Sprintf("42000094000%d", i+1), payer, 5000)
	}
	mu.Lock()
	require.Len(t, *notices, beforeActiveNotices, "high-usage common user at 2 distinct payers should stay silent")
	mu.Unlock()

	wAct3 := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", activeCommon.Id, `{"amount":50}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wAct3.Code)
	var actResp3 struct {
		Data struct {
			TradeNo string `json:"trade_no"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wAct3.Body.Bytes(), &actResp3))
	settleWx(actResp3.Data.TradeNo, "420000940003", "ox_act_C", 5000)
	mu.Lock()
	require.Len(t, *notices, beforeActiveNotices+1)
	require.Contains(t, (*notices)[beforeActiveNotices].Body, "已自动暂停该账号全部直连扫码充值")
	mu.Unlock()
	wAct4 := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", activeCommon.Id, `{"amount":50}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusForbidden, wAct4.Code)
}
