package model

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// UpstreamChannelModelUsage holds net consumption (consume minus refund) for a
// single model and billing currency on upstream channels within a billing window.
type UpstreamChannelModelUsage struct {
	ChannelID      int
	ChannelName    string
	ChannelType    int
	ModelName      string
	Currency       string // "CNY" or "USD"
	Calls          int64
	GrossQuota     int64
	RefundQuota    int64
	NetQuota       int64
	CustomerNet    int64
	InternalNet    int64
	IsSelfHostedVM bool
}

// isTencentSelfHostedChannel reports whether a channel represents fixed-cost
// self-hosted GPU/CVM infrastructure rather than pay-as-you-go Tencent Cloud APIs.
// Explicit channel setting `{"billing_mode":"self_hosted_vm"}` takes precedence
// over legacy naming conventions.
func isTencentSelfHostedChannel(name, setting string) bool {
	if trimmed := strings.TrimSpace(setting); trimmed != "" && strings.HasPrefix(trimmed, "{") {
		var parsed struct {
			BillingMode string `json:"billing_mode"`
		}
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			mode := strings.ToLower(strings.TrimSpace(parsed.BillingMode))
			if mode == "self_hosted_vm" || mode == "self_hosted" {
				return true
			}
			if mode == "pay_as_you_go" || mode == "api" {
				return false
			}
		}
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(lower, "tencent-pro5000") ||
		(strings.Contains(lower, "tencent") && strings.Contains(lower, "beeftv"))
}

// upstreamLogCurrency normalizes a log row's billing currency using the exact
// repo pricebook convention (matching relay/helper/price.go and businessLegacyUSDQuota):
// 1. Explicit billing_currency ("CNY" / "USD") always wins.
// 2. Otherwise enterprise market and CNY pricebook groups (e.g. workbuddy) are CNY.
// 3. Legacy domestic (non-CNY group) and global rows are USD-denominated quota units.
func upstreamLogCurrency(market, billingCurrency, group string) string {
	switch strings.ToUpper(strings.TrimSpace(billingCurrency)) {
	case "CNY":
		return "CNY"
	case "USD":
		return "USD"
	}
	if strings.EqualFold(strings.TrimSpace(market), WalletMarketEnterprise) {
		return "CNY"
	}
	if ratio_setting.IsCNYPricebookGroup(strings.TrimSpace(group)) {
		return "CNY"
	}
	return "USD"
}

// BusinessUSDExchangeRate exposes the canonical business USD->CNY conversion rate.
func BusinessUSDExchangeRate() float64 {
	return businessUSDExchangeRate()
}

type upstreamChannelMeta struct {
	Name         string
	Type         int
	IsSelfHosted bool
}

func isBytePlusOfficialHost(rawURL string) bool {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return false
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" {
		return false
	}
	for _, domain := range []string{"bytepluses.com", "byteplusapi.com", "byteplus.com"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

// isBytePlusUpstreamChannel reports whether a channel routes to BytePlus
// overseas ModelArk (bytepluses.com / byteplusapi.com / byteplus.com),
// strictly excluding Tencent channels, self-hosted GPU VMs, domestic
// Volcengine (volces.com / volcengineapi.com), and third-party proxies.
func isBytePlusUpstreamChannel(name, baseURL, setting string, channelType int) bool {
	if channelType == constant.ChannelTypeTencent || isTencentSelfHostedChannel(name, setting) {
		return false
	}
	effectiveURL := strings.TrimSpace(baseURL)
	if effectiveURL == "" && channelType >= 0 && channelType < len(constant.ChannelBaseURLs) {
		effectiveURL = strings.TrimSpace(constant.ChannelBaseURLs[channelType])
	}
	if effectiveURL != "" {
		return isBytePlusOfficialHost(effectiveURL)
	}
	lowerName := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lowerName, "byteplus")
}

// LoadTencentWindowConsumption aggregates consume (type=2) minus refund (type=6)
// logs in SQL across Tencent Cloud API channels (type == ChannelTypeTencent) and
// separately flags self-hosted Tencent GPU/CVM channels so fixed machine rentals
// are never mixed into per-model pay-as-you-go API margins.
func LoadTencentWindowConsumption(startUnix, endUnix int64) ([]UpstreamChannelModelUsage, error) {
	channels := []struct {
		ID      int
		Name    string
		Type    int
		Setting string
	}{}
	if err := DB.Table("channels").Select("id, name, type, setting").Scan(&channels).Error; err != nil {
		return nil, err
	}

	channelMeta := make(map[int]upstreamChannelMeta)
	channelIDs := make([]int, 0)
	for _, ch := range channels {
		// Check self-hosted GPU channels BEFORE channel type so a self-hosted
		// channel is never misclassified as pay-as-you-go API even if type == 23.
		if isTencentSelfHostedChannel(ch.Name, ch.Setting) {
			channelMeta[ch.ID] = upstreamChannelMeta{Name: ch.Name, Type: ch.Type, IsSelfHosted: true}
			channelIDs = append(channelIDs, ch.ID)
			continue
		}
		if ch.Type == constant.ChannelTypeTencent {
			channelMeta[ch.ID] = upstreamChannelMeta{Name: ch.Name, Type: ch.Type, IsSelfHosted: false}
			channelIDs = append(channelIDs, ch.ID)
		}
	}
	return loadUpstreamWindowConsumptionByChannels(startUnix, endUnix, channelMeta, channelIDs)
}

// LoadBytePlusWindowConsumption aggregates consume (type=2) minus refund (type=6)
// logs in SQL across BytePlus ModelArk channels (Seedance, Seedream, LLM, Seed Audio).
func LoadBytePlusWindowConsumption(startUnix, endUnix int64) ([]UpstreamChannelModelUsage, error) {
	channels := []struct {
		ID      int
		Name    string
		Type    int
		BaseURL string `gorm:"column:base_url"`
		Setting string
	}{}
	if err := DB.Table("channels").Select("id, name, type, base_url, setting").Scan(&channels).Error; err != nil {
		return nil, err
	}

	channelMeta := make(map[int]upstreamChannelMeta)
	channelIDs := make([]int, 0)
	for _, ch := range channels {
		if isBytePlusUpstreamChannel(ch.Name, ch.BaseURL, ch.Setting, ch.Type) {
			channelMeta[ch.ID] = upstreamChannelMeta{Name: ch.Name, Type: ch.Type, IsSelfHosted: false}
			channelIDs = append(channelIDs, ch.ID)
		}
	}
	return loadUpstreamWindowConsumptionByChannels(startUnix, endUnix, channelMeta, channelIDs)
}

func loadUpstreamWindowConsumptionByChannels(
	startUnix, endUnix int64,
	channelMeta map[int]upstreamChannelMeta,
	channelIDs []int,
) ([]UpstreamChannelModelUsage, error) {
	if len(channelIDs) == 0 {
		return []UpstreamChannelModelUsage{}, nil
	}

	internalUserIDs, err := businessInternalUserIDSet()
	if err != nil {
		return nil, err
	}
	internalIDs := businessUserIDSlice(internalUserIDs)

	type groupedRow struct {
		ChannelID       int
		ModelName       string
		Market          string
		BillingCurrency string
		GroupName       string
		Type            int
		RowCount        int64
		TotalQuota      int64
		InternalQuota   int64
	}
	grouped := []groupedRow{}
	groupCol := quotedLogGroupCol()

	query := LOG_DB.Model(&Log{}).
		Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}).
		Where("channel_id IN ?", channelIDs).
		Where("created_at >= ? AND created_at < ?", startUnix, endUnix)

	selectCols := fmt.Sprintf(
		"channel_id, model_name, market, billing_currency, %s AS group_name, type, COUNT(*) AS row_count, COALESCE(SUM(quota), 0) AS total_quota",
		groupCol,
	)
	if len(internalIDs) > 0 {
		query = query.Select(
			selectCols+", COALESCE(SUM(CASE WHEN user_id IN ? THEN quota ELSE 0 END), 0) AS internal_quota",
			internalIDs,
		)
	} else {
		query = query.Select(selectCols + ", 0 AS internal_quota")
	}
	query = query.Group(fmt.Sprintf("channel_id, model_name, market, billing_currency, %s, type", groupCol))

	if err := query.Scan(&grouped).Error; err != nil {
		return nil, err
	}

	type aggKey struct {
		channelID int
		modelName string
		currency  string
	}
	agg := make(map[aggKey]*UpstreamChannelModelUsage)
	for _, row := range grouped {
		modelName := strings.TrimSpace(row.ModelName)
		if modelName == "" {
			modelName = "unknown"
		}
		currency := upstreamLogCurrency(row.Market, row.BillingCurrency, row.GroupName)
		key := aggKey{channelID: row.ChannelID, modelName: modelName, currency: currency}
		item, ok := agg[key]
		if !ok {
			meta := channelMeta[row.ChannelID]
			item = &UpstreamChannelModelUsage{
				ChannelID:      row.ChannelID,
				ChannelName:    meta.Name,
				ChannelType:    meta.Type,
				ModelName:      modelName,
				Currency:       currency,
				IsSelfHostedVM: meta.IsSelfHosted,
			}
			agg[key] = item
		}
		customerQuota := row.TotalQuota - row.InternalQuota
		switch row.Type {
		case LogTypeConsume:
			item.Calls += row.RowCount
			item.GrossQuota += row.TotalQuota
			item.NetQuota += row.TotalQuota
			item.InternalNet += row.InternalQuota
			item.CustomerNet += customerQuota
		case LogTypeRefund:
			item.RefundQuota += row.TotalQuota
			item.NetQuota -= row.TotalQuota
			item.InternalNet -= row.InternalQuota
			item.CustomerNet -= customerQuota
		default:
			return nil, fmt.Errorf("unexpected log type %d", row.Type)
		}
	}

	result := make([]UpstreamChannelModelUsage, 0, len(agg))
	for _, item := range agg {
		result = append(result, *item)
	}
	return result, nil
}
