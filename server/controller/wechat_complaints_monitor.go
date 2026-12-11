package controller

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

const (
	weChatComplaintsPollInterval   = 10 * time.Minute
	weChatComplaintsLookbackDays   = 7
	weChatComplaintsQueryTimeout   = 10 * time.Second
	weChatComplaintsPageLimit      = 50
	weChatComplaintsMaxPages       = 5
	weChatComplaintsSeenRetention  = 7 * 24 * time.Hour
	weChatComplaintsDetailMaxRunes = 200
)

var (
	sendWeChatComplaintFeishuNotice = service.SendPaymentRiskFeishuNotice

	weChatComplaintsLastPollUnix atomic.Int64
	weChatComplaintsAlertedMu    sync.Mutex
	weChatComplaintsAlertedAt    = make(map[string]time.Time)
	weChatComplaintsBeijingZone  = time.FixedZone("CST", 8*3600)
)

// pollWeChatComplaintsIfDue polls WeChat Pay complaints-v2 at most once per
// weChatComplaintsPollInterval from the master node scheduler.
func pollWeChatComplaintsIfDue(ctx context.Context, now time.Time) {
	cfg := operation_setting.GetWeChatPayNativeConfig()
	if !cfg.Configured() {
		return
	}
	last := weChatComplaintsLastPollUnix.Load()
	nowUnix := now.Unix()
	if last > 0 && nowUnix-last < int64(weChatComplaintsPollInterval/time.Second) {
		return
	}
	if !weChatComplaintsLastPollUnix.CompareAndSwap(last, nowUnix) {
		return
	}
	checked, alerted, err := pollWeChatComplaintsNow(ctx, now)
	if err != nil {
		log.Printf("wechat complaints-v2 轮询失败: %v", err)
		return
	}
	if alerted > 0 {
		log.Printf("wechat complaints-v2 轮询完成: checked=%d alerted=%d", checked, alerted)
	}
}

func pollWeChatComplaintsNow(ctx context.Context, now time.Time) (int, int, error) {
	cfg := operation_setting.GetWeChatPayNativeConfig()
	if !cfg.Configured() {
		return 0, 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := newWeChatPayNativeClient(cfg)
	if err != nil {
		return 0, 0, err
	}

	cstNow := now.In(weChatComplaintsBeijingZone)
	beginDate := cstNow.AddDate(0, 0, -weChatComplaintsLookbackDays).Format("2006-01-02")
	endDate := cstNow.Format("2006-01-02")

	pruneWeChatComplaintsAlerted(now)

	checked := 0
	alerted := 0
	offset := 0
	for page := 0; page < weChatComplaintsMaxPages; page++ {
		callCtx, cancel := context.WithTimeout(ctx, weChatComplaintsQueryTimeout)
		list, listErr := client.ListComplaints(callCtx, beginDate, endDate, weChatComplaintsPageLimit, offset)
		cancel()
		if listErr != nil {
			return checked, alerted, listErr
		}
		if list == nil || len(list.Data) == 0 {
			break
		}
		for i := range list.Data {
			checked++
			if handleWeChatComplaintAlert(ctx, &list.Data[i], now) {
				alerted++
			}
		}
		offset += len(list.Data)
		if offset >= list.TotalCount || len(list.Data) < weChatComplaintsPageLimit {
			break
		}
	}
	return checked, alerted, nil
}

func pruneWeChatComplaintsAlerted(now time.Time) {
	weChatComplaintsAlertedMu.Lock()
	defer weChatComplaintsAlertedMu.Unlock()
	cutoff := now.Add(-weChatComplaintsSeenRetention)
	for key, ts := range weChatComplaintsAlertedAt {
		if ts.Before(cutoff) {
			delete(weChatComplaintsAlertedAt, key)
		}
	}
}

func complaintDedupKey(complaintID, state string) string {
	id := strings.TrimSpace(complaintID)
	st := strings.ToUpper(strings.TrimSpace(state))
	if id == "" || st == "" {
		return ""
	}
	return id + ":" + st
}

func isWeChatComplaintAlerted(key string) bool {
	if key == "" {
		return true
	}
	weChatComplaintsAlertedMu.Lock()
	defer weChatComplaintsAlertedMu.Unlock()
	_, exists := weChatComplaintsAlertedAt[key]
	return exists
}

func recordWeChatComplaintAlerted(key string, now time.Time) {
	if key == "" {
		return
	}
	weChatComplaintsAlertedMu.Lock()
	defer weChatComplaintsAlertedMu.Unlock()
	weChatComplaintsAlertedAt[key] = now
}

func truncateComplaintSummary(raw string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if cleaned == "" {
		return "(无详情)"
	}
	if utf8.RuneCountInString(cleaned) <= maxRunes {
		return cleaned
	}
	var b strings.Builder
	count := 0
	for _, r := range cleaned {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	b.WriteString("...")
	return b.String()
}

func handleWeChatComplaintAlert(ctx context.Context, complaint *service.WeChatPayComplaint, now time.Time) bool {
	if complaint == nil {
		return false
	}
	complaintID := strings.TrimSpace(complaint.ComplaintID)
	state := strings.ToUpper(strings.TrimSpace(complaint.ComplaintState))
	if complaintID == "" || state == "PROCESSED" {
		return false
	}
	dedupKey := complaintDedupKey(complaintID, state)
	if isWeChatComplaintAlerted(dedupKey) {
		return false
	}

	var matchedUserID int
	var matchedMarket string
	var orderLines []string
	for _, info := range complaint.ComplaintOrderInfo {
		outTradeNo := strings.TrimSpace(info.OutTradeNo)
		txID := strings.TrimSpace(info.TransactionID)
		amountYuan := decimal.New(info.Amount, -2).StringFixed(2)
		orderLines = append(orderLines, fmt.Sprintf("%s / 微信单号:%s / ¥%s", outTradeNo, txID, amountYuan))
		if matchedUserID == 0 {
			if outTradeNo != "" {
				if found, err := model.FindTopUpByTradeNo(outTradeNo); err == nil && found != nil {
					matchedUserID = found.UserId
					matchedMarket = found.WalletMarket()
				}
			}
			if matchedUserID == 0 && txID != "" {
				if found, err := model.FindTopUpByProviderTradeNo(txID); err == nil && found != nil {
					matchedUserID = found.UserId
					matchedMarket = found.WalletMarket()
				}
			}
		}
	}

	userSummary := "未匹配到本地订单（请按单号在后台核查）"
	if matchedUserID > 0 {
		if profile, err := model.GetUserPaymentRiskProfile(matchedUserID); err == nil {
			statusText := "正常"
			if profile.Status != common.UserStatusEnabled {
				statusText = fmt.Sprintf("非正常(status=%d)", profile.Status)
			}
			userSummary = fmt.Sprintf("%s (ID=%d，状态=%s，市场=%s，累计消耗=%d，请求=%d)",
				profile.Username, profile.UserID, statusText, matchedMarket, profile.TotalUsedQuota, profile.TotalRequestCount)
		} else {
			userSummary = fmt.Sprintf("user_id=%d (市场=%s)", matchedUserID, matchedMarket)
		}
	}

	orderSummary := "(无关联订单信息)"
	if len(orderLines) > 0 {
		orderSummary = strings.Join(orderLines, "；")
	}
	detailSummary := truncateComplaintSummary(complaint.ComplaintDetail, weChatComplaintsDetailMaxRunes)

	common.SecurityAlert("wechatpay_complaint_received", fmt.Sprintf(
		"complaint_id=%s state=%s user_id=%d payer_openid=%s orders=%s",
		complaintID,
		state,
		matchedUserID,
		strings.TrimSpace(complaint.PayerOpenID),
		orderSummary,
	))

	title := fmt.Sprintf("【紧急】BeefTV 微信支付消费者投诉告警 (%s)", state)
	body := fmt.Sprintf(
		"投诉单号：%s｜状态：%s｜投诉时间：%s\n"+
			"关联订单：%s\n"+
			"站内用户：%s\n"+
			"投诉人 OpenID：%s\n"+
			"投诉内容：%s\n"+
			"处置指引：请立即在微信商户后台核查并评估原路退款及回复结单，防止客诉升级触发商户号风控",
		complaintID,
		state,
		strings.TrimSpace(complaint.ComplaintTime),
		orderSummary,
		userSummary,
		strings.TrimSpace(complaint.PayerOpenID),
		detailSummary,
	)

	if sendWeChatComplaintFeishuNotice != nil {
		sendCtx, cancel := context.WithTimeout(ctx, directPaymentRiskFeishuTimeout)
		sendErr := sendWeChatComplaintFeishuNotice(sendCtx, title, body)
		cancel()
		if sendErr != nil {
			log.Printf("wechat complaints-v2 飞书告警发送失败（将在下次轮询重试）: complaint_id=%s state=%s err=%v", complaintID, state, sendErr)
			return false
		}
	}
	recordWeChatComplaintAlerted(dedupKey, now)
	return true
}
