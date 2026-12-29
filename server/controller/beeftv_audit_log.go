package controller

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
)

const (
	logCategoryBeefTVMembershipPurchase = "beeftv_membership_purchase"
	logCategoryBeefTVMembership         = "beeftv_membership"
	logCategoryBeefTVTeam               = "beeftv_team"
	logCategoryBeefTVCloudSync          = "beeftv_cloud_sync"
	logCategoryBeefTVCloudSyncLimit     = "beeftv_cloud_sync_limit"

	cloudSyncLimitLogDebounceSec = 5 * 60
	cloudSyncLimitLogMaxEntries  = 2048
)

var (
	cloudSyncLimitLogMu   sync.Mutex
	cloudSyncLimitLogSeen = map[string]int64{}
)

func formatCloudBytesHuman(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	const (
		kb = 1024.0
		mb = kb * 1024.0
		gb = mb * 1024.0
		tb = gb * 1024.0
	)
	v := float64(bytes)
	switch {
	case v >= tb:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v/tb), "0"), ".") + " TB"
	case v >= gb:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v/gb), "0"), ".") + " GB"
	case v >= mb:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", v/mb), "0"), ".") + " MB"
	case v >= kb:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", v/kb), "0"), ".") + " KB"
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func formatCloudStorageOverrideLabel(bytes int64) string {
	if bytes <= 0 {
		return "跟随套餐默认"
	}
	return formatCloudBytesHuman(bytes)
}

func formatCloudSpaceLabel(teamPublicID, teamName string) string {
	tid := strings.TrimSpace(teamPublicID)
	tname := strings.TrimSpace(teamName)
	if tid == "" {
		return "个人空间"
	}
	if tname != "" {
		return fmt.Sprintf("团队「%s」（%s）", tname, tid)
	}
	return fmt.Sprintf("团队空间（%s）", tid)
}

func formatBillingCycleCN(cycle string) string {
	switch strings.ToLower(strings.TrimSpace(cycle)) {
	case model.BeefTVBillingCycleYearly:
		return "按年"
	case model.BeefTVBillingCycleMonthly:
		return "按月"
	default:
		return strings.TrimSpace(cycle)
	}
}

func recordEnterpriseManageLogWithOther(userID int, content string, other map[string]interface{}) {
	if model.LOG_DB == nil || userID <= 0 || strings.TrimSpace(content) == "" {
		return
	}
	model.RecordLogForMarketWithOther(userID, model.LogTypeManage, content, model.WalletMarketEnterprise, other)
}

// recordBeefTVMembershipPurchaseLog writes a LogTypeTopup (type=1, Quota=0)
// record for settled standalone BeefTV membership / seat-expansion cash orders
// so both admins and buyers see membership purchases directly in the unified
// log feed and top-up filter without affecting compute-wallet quota accounting.
func recordBeefTVMembershipPurchaseLog(order *model.BeefTVMembershipOrder, res *model.BeefTVSubscribeResult, channelLabel string) {
	if model.LOG_DB == nil || order == nil || order.UserID <= 0 {
		return
	}
	currency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if currency == "" {
		currency = "CNY"
	}
	amount := float64(order.AmountFen) / 100.0
	planLabel := strings.TrimSpace(order.PlanName)
	if planLabel == "" {
		planLabel = strings.TrimSpace(order.PlanCode)
	}
	teamPublicID := strings.TrimSpace(order.CreatedTeamPublicID)
	if teamPublicID == "" {
		teamPublicID = strings.TrimSpace(order.TeamPublicID)
	}
	teamName := strings.TrimSpace(order.TeamName)
	if res != nil && res.Team != nil {
		if teamPublicID == "" {
			teamPublicID = strings.TrimSpace(res.Team.PublicID)
		}
		if teamName == "" {
			teamName = strings.TrimSpace(res.Team.Name)
		}
	}

	other := map[string]interface{}{
		"category":       logCategoryBeefTVMembershipPurchase,
		"trade_no":       order.TradeNo,
		"action":         order.Action,
		"plan_code":      order.PlanCode,
		"plan_name":      planLabel,
		"billing_cycle":  order.BillingCycle,
		"payment_method": order.PaymentMethod,
		"currency":       currency,
		"amount_fen":     order.AmountFen,
	}
	if currency == "USD" {
		other["amount_usd"] = fmt.Sprintf("%.2f", amount)
	} else {
		other["amount_cny"] = fmt.Sprintf("%.2f", amount)
	}
	if teamPublicID != "" {
		other["team_public_id"] = teamPublicID
	}
	if teamName != "" {
		other["team_name"] = teamName
	}
	if order.AddSeats > 0 {
		other["add_seats"] = order.AddSeats
	}
	if order.ExtraSeats > 0 {
		other["extra_seats"] = order.ExtraSeats
	}

	var entitlements []string
	if res != nil && res.Membership != nil {
		if res.Membership.StorageLimitBytes > 0 {
			other["storage_limit_bytes"] = res.Membership.StorageLimitBytes
			entitlements = append(entitlements, "云空间 "+formatCloudBytesHuman(res.Membership.StorageLimitBytes))
		}
		if res.Membership.MonthlyDownloadBytes > 0 {
			other["monthly_download_limit_bytes"] = res.Membership.MonthlyDownloadBytes
			entitlements = append(entitlements, "月流量 "+formatCloudBytesHuman(res.Membership.MonthlyDownloadBytes))
		}
		if res.Membership.SeatLimit > 0 && teamPublicID != "" {
			other["seat_limit"] = res.Membership.SeatLimit
			entitlements = append(entitlements, fmt.Sprintf("%d 席位", res.Membership.SeatLimit))
		}
	}

	var detailParts []string
	if order.Action == model.BeefTVMembershipOrderActionAddSeats {
		detailParts = append(detailParts, fmt.Sprintf("%s增购 %d 席位", formatCloudSpaceLabel(teamPublicID, teamName), order.AddSeats))
	} else {
		subDesc := planLabel
		if cycleCN := formatBillingCycleCN(order.BillingCycle); cycleCN != "" {
			subDesc += " · " + cycleCN
		}
		if teamPublicID != "" {
			subDesc += " · " + formatCloudSpaceLabel(teamPublicID, teamName)
		} else {
			subDesc += " · 个人空间"
		}
		detailParts = append(detailParts, subDesc)
	}
	logMarket := model.WalletMarketEnterprise
	if currency == "USD" {
		logMarket = model.WalletMarketGlobal
		detailParts = append(detailParts, fmt.Sprintf("实付 $%.2f", amount))
	} else {
		detailParts = append(detailParts, fmt.Sprintf("实付 ¥%.2f", amount))
	}
	if len(entitlements) > 0 {
		detailParts = append(detailParts, strings.Join(entitlements, " / "))
	}

	content := fmt.Sprintf("%s完成会员订单 %s（%s）", channelLabel, order.TradeNo, strings.Join(detailParts, "，"))
	model.RecordLogForMarketWithOther(order.UserID, model.LogTypeTopup, content, logMarket, other)
}

func recordCloudSyncEventLog(userID int, teamPublicID, action, content string, extra map[string]interface{}) {
	if model.LOG_DB == nil || userID <= 0 || strings.TrimSpace(content) == "" {
		return
	}
	spaceType := "personal"
	tid := strings.TrimSpace(teamPublicID)
	if tid != "" {
		spaceType = "team"
	}
	other := map[string]interface{}{
		"category":   logCategoryBeefTVCloudSync,
		"action":     action,
		"space_type": spaceType,
	}
	if tid != "" {
		other["team_public_id"] = tid
	}
	for k, v := range extra {
		other[k] = v
	}
	recordEnterpriseManageLogWithOther(userID, content, other)
}

func shouldEmitCloudSyncLimitLog(key string, nowUnix int64) bool {
	cloudSyncLimitLogMu.Lock()
	defer cloudSyncLimitLogMu.Unlock()
	if last, ok := cloudSyncLimitLogSeen[key]; ok && nowUnix-last < cloudSyncLimitLogDebounceSec {
		return false
	}
	if len(cloudSyncLimitLogSeen) >= cloudSyncLimitLogMaxEntries {
		cutoff := nowUnix - cloudSyncLimitLogDebounceSec
		for k, ts := range cloudSyncLimitLogSeen {
			if ts < cutoff {
				delete(cloudSyncLimitLogSeen, k)
			}
		}
		if len(cloudSyncLimitLogSeen) >= cloudSyncLimitLogMaxEntries {
			clear(cloudSyncLimitLogSeen)
		}
	}
	cloudSyncLimitLogSeen[key] = nowUnix
	return true
}

func resetCloudSyncLimitLogDebounceForTest() {
	cloudSyncLimitLogMu.Lock()
	clear(cloudSyncLimitLogSeen)
	cloudSyncLimitLogMu.Unlock()
}

func truncateAuditTextUTF8(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	if cut == 0 {
		for len(s) > maxBytes {
			_, size := utf8.DecodeLastRuneInString(s)
			if size <= 0 {
				break
			}
			s = s[:len(s)-size]
		}
		return s
	}
	return s[:cut]
}

// recordCloudSyncLimitLog logs quota / monthly download traffic rejections
// (413 / 429) with a 5-minute per-(user, space, code) debounce so operators can
// diagnose blocked clients without retrying clients flooding the log table.
func recordCloudSyncLimitLog(userID int, teamPublicID string, syncErr *service.CloudSyncError) {
	if model.LOG_DB == nil || userID <= 0 || syncErr == nil {
		return
	}
	var label string
	switch syncErr.Code {
	case "sync_quota_exceeded":
		label = "云空间容量已满被拦截"
	case "sync_member_storage_quota_exceeded":
		label = "团队成员云空间子上限已满被拦截"
	case "sync_download_quota_exceeded":
		label = "云空间本月下载流量已用尽被拦截"
	default:
		return
	}
	tid := strings.TrimSpace(teamPublicID)
	key := fmt.Sprintf("%d:%s:%s", userID, tid, syncErr.Code)
	if !shouldEmitCloudSyncLimitLog(key, time.Now().Unix()) {
		return
	}
	spaceType := "personal"
	if tid != "" {
		spaceType = "team"
	}
	other := map[string]interface{}{
		"category":    logCategoryBeefTVCloudSyncLimit,
		"error_code":  syncErr.Code,
		"http_status": syncErr.HTTPStatus,
		"space_type":  spaceType,
	}
	if tid != "" {
		other["team_public_id"] = tid
	}

	usageSuffix := ""
	switch data := syncErr.Data.(type) {
	case *service.CloudSyncQuotaExceededData:
		if data != nil {
			other["quota_bytes"] = data.QuotaBytes
			other["used_bytes"] = data.UsedBytes
			other["requested_bytes"] = data.RequestedBytes
			other["remaining_bytes"] = data.RemainingBytes
			usageSuffix = fmt.Sprintf("，已用 %s / 上限 %s，本次请求 %s",
				formatCloudBytesHuman(data.UsedBytes), formatCloudBytesHuman(data.QuotaBytes), formatCloudBytesHuman(data.RequestedBytes))
		}
	case service.CloudSyncQuotaExceededData:
		other["quota_bytes"] = data.QuotaBytes
		other["used_bytes"] = data.UsedBytes
		other["requested_bytes"] = data.RequestedBytes
		other["remaining_bytes"] = data.RemainingBytes
		usageSuffix = fmt.Sprintf("，已用 %s / 上限 %s，本次请求 %s",
			formatCloudBytesHuman(data.UsedBytes), formatCloudBytesHuman(data.QuotaBytes), formatCloudBytesHuman(data.RequestedBytes))
	case *service.CloudSyncDownloadQuotaExceededData:
		if data != nil {
			other["monthly_limit_bytes"] = data.MonthlyLimitBytes
			other["used_bytes"] = data.UsedBytes
			other["requested_bytes"] = data.RequestedBytes
			other["remaining_bytes"] = data.RemainingBytes
			if data.UsageMonth != "" {
				other["usage_month"] = data.UsageMonth
			}
			usageSuffix = fmt.Sprintf("，本月已用 %s / 上限 %s，本次请求 %s",
				formatCloudBytesHuman(data.UsedBytes), formatCloudBytesHuman(data.MonthlyLimitBytes), formatCloudBytesHuman(data.RequestedBytes))
		}
	case service.CloudSyncDownloadQuotaExceededData:
		other["monthly_limit_bytes"] = data.MonthlyLimitBytes
		other["used_bytes"] = data.UsedBytes
		other["requested_bytes"] = data.RequestedBytes
		other["remaining_bytes"] = data.RemainingBytes
		if data.UsageMonth != "" {
			other["usage_month"] = data.UsageMonth
		}
		usageSuffix = fmt.Sprintf("，本月已用 %s / 上限 %s，本次请求 %s",
			formatCloudBytesHuman(data.UsedBytes), formatCloudBytesHuman(data.MonthlyLimitBytes), formatCloudBytesHuman(data.RequestedBytes))
	}

	detail := truncateAuditTextUTF8(syncErr.Message, 240)
	content := fmt.Sprintf("%s（%s%s：%s）", label, formatCloudSpaceLabel(tid, ""), usageSuffix, detail)
	recordEnterpriseManageLogWithOther(userID, content, other)
}

func recordCloudSyncPurgeTrashLog(userID int, teamID string, resp *service.CloudSyncTrashPurgeResponse) {
	if resp == nil || (resp.PurgedCanvases == 0 && resp.FreedBlobs == 0) {
		return
	}
	recordCloudSyncEventLog(userID, teamID, "purge_trash",
		fmt.Sprintf("清空云空间回收站（%s，清理画布 %d 个 / 素材 %d 个，释放 %s，当前已用 %s / %s）",
			formatCloudSpaceLabel(teamID, ""), resp.PurgedCanvases, resp.FreedBlobs,
			formatCloudBytesHuman(resp.FreedBytes), formatCloudBytesHuman(resp.UsedBytes), formatCloudBytesHuman(resp.QuotaBytes)),
		map[string]interface{}{
			"purged_canvases": resp.PurgedCanvases,
			"freed_blobs":     resp.FreedBlobs,
			"freed_bytes":     resp.FreedBytes,
			"used_bytes":      resp.UsedBytes,
			"quota_bytes":     resp.QuotaBytes,
		},
	)
}
