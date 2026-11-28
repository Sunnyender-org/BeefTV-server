package model

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	defaultBusinessLarkBaseID      = "Ds1abEtHYayHgWsq1VfcugaWnzf"
	defaultBusinessLarkCostTableID = "tblyU4Vb2tbydFhS"
	defaultBusinessLarkCashTableID = "tblvoj284yv2x516"

	businessLarkSourceCostCenter = "lark_cost_center"
	businessLarkSourceCashEvent  = "lark_cash_event"
)

type BusinessLarkSyncResult struct {
	CostCenterScanned int      `json:"cost_center_scanned"`
	CostCenterSynced  int      `json:"cost_center_synced"`
	CashEventScanned  int      `json:"cash_event_scanned"`
	CashEventSynced   int      `json:"cash_event_synced"`
	Created           int      `json:"created"`
	Updated           int      `json:"updated"`
	Deleted           int      `json:"deleted"`
	Skipped           int      `json:"skipped"`
	Errors            []string `json:"errors"`
}

type larkRecordListEnvelope struct {
	Ok   bool `json:"ok"`
	Data struct {
		Rows      [][]interface{} `json:"data"`
		Fields    []string        `json:"fields"`
		RecordIDs []string        `json:"record_id_list"`
		HasMore   bool            `json:"has_more"`
		PageToken string          `json:"page_token"`
	} `json:"data"`
	Error map[string]interface{} `json:"error"`
}

type businessLarkOpenAPITokenResponse struct {
	Code              int    `json:"code"`
	Msg               string `json:"msg"`
	TenantAccessToken string `json:"tenant_access_token"`
}

type businessLarkOpenAPIRecordListResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		HasMore   bool   `json:"has_more"`
		PageToken string `json:"page_token"`
		Items     []struct {
			RecordID string                 `json:"record_id"`
			Fields   map[string]interface{} `json:"fields"`
		} `json:"items"`
	} `json:"data"`
}

var businessLarkHTTPClient = &http.Client{Timeout: 20 * time.Second}

func SyncBusinessLarkBase(ctx context.Context) (BusinessLarkSyncResult, error) {
	cfg := businessLarkConfigFromEnv()
	if cfg.BaseToken == "" {
		return BusinessLarkSyncResult{}, errors.New("missing lark base token")
	}
	if cfg.useOpenAPI() {
		token, err := businessLarkTenantAccessToken(ctx, cfg)
		if err != nil {
			return BusinessLarkSyncResult{}, err
		}
		cfg.TenantAccessToken = token
	}
	result := BusinessLarkSyncResult{}
	costResult, err := syncBusinessLarkCostCenter(ctx, cfg)
	result.merge(costResult)
	if err != nil {
		return result, err
	}
	cashResult, err := syncBusinessLarkCashEvents(ctx, cfg)
	result.merge(cashResult)
	return result, err
}

type businessLarkConfig struct {
	BaseToken         string
	CostTableID       string
	CashTableID       string
	Identity          string
	BaseURL           string
	AppID             string
	AppSecret         string
	APIBaseURL        string
	TenantAccessToken string
}

func businessLarkConfigFromEnv() businessLarkConfig {
	return businessLarkConfig{
		BaseToken:   businessEnvOrDefault("BUSINESS_LARK_BASE_TOKEN", defaultBusinessLarkBaseID),
		CostTableID: businessEnvOrDefault("BUSINESS_LARK_COST_TABLE_ID", defaultBusinessLarkCostTableID),
		CashTableID: businessEnvOrDefault("BUSINESS_LARK_CASH_TABLE_ID", defaultBusinessLarkCashTableID),
		Identity:    businessEnvOrDefault("BUSINESS_LARK_IDENTITY", "user"),
		BaseURL:     businessEnvOrDefault("BUSINESS_LARK_BASE_URL", "https://scnitw8fqog4.feishu.cn/base/"+defaultBusinessLarkBaseID),
		AppID:       businessEnvAny("BUSINESS_LARK_APP_ID", "LARK_APP_ID", "FEISHU_APP_ID"),
		AppSecret:   businessEnvAny("BUSINESS_LARK_APP_SECRET", "LARK_APP_SECRET", "FEISHU_APP_SECRET"),
		APIBaseURL:  businessEnvOrDefault("BUSINESS_LARK_API_BASE_URL", "https://open.feishu.cn"),
	}
}

func (cfg businessLarkConfig) useOpenAPI() bool {
	return cfg.AppID != "" && cfg.AppSecret != ""
}

func businessEnvOrDefault(key string, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func businessEnvAny(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

func syncBusinessLarkCostCenter(ctx context.Context, cfg businessLarkConfig) (BusinessLarkSyncResult, error) {
	fields := []string{"支出事项", "日期", "金额", "币种", "成本分类", "归属项目", "计入总成本", "同步状态", "报销情况", "退款情况", "备注", "财务备注"}
	return syncBusinessLarkRecords(ctx, cfg, cfg.CostTableID, fields, businessLarkSourceCostCenter, func(row map[string]interface{}, recordID string) (*BusinessCostEntry, bool, string) {
		if !larkSelectContains(row["归属项目"], "BeefAPI") {
			return nil, false, "非 BeefAPI 项目"
		}
		if !larkBool(row["计入总成本"]) {
			return nil, false, "未计入总成本"
		}
		if !larkSelectContainsAny(row["同步状态"], []string{"已确认", "已同步"}) {
			return nil, false, "未确认成本"
		}
		if larkSelectContains(row["退款情况"], "已退款") {
			return nil, false, "已退款"
		}
		date := larkDate(row["日期"])
		amount := larkFloat(row["金额"])
		if date == "" || amount <= 0 {
			return nil, false, "缺日期或金额"
		}
		status := BusinessCostStatusConfirmed
		if larkSelectContains(row["报销情况"], "已报销") {
			status = BusinessCostStatusReimbursed
		}
		return &BusinessCostEntry{
			Date:           date,
			Category:       larkFirstString(row["成本分类"]),
			Source:         larkFirstNonEmpty(larkString(row["支出事项"]), "成本中心"),
			AmountCNY:      amount,
			Direction:      BusinessCostDirectionExpense,
			Currency:       "CNY",
			Status:         status,
			Remark:         businessJoinNotes(larkString(row["备注"]), larkString(row["财务备注"])),
			ExternalLink:   businessLarkRecordLink(cfg, cfg.CostTableID, recordID),
			ExternalID:     recordID,
			ExternalSource: businessLarkSourceCostCenter,
		}, true, ""
	})
}

func syncBusinessLarkCashEvents(ctx context.Context, cfg businessLarkConfig) (BusinessLarkSyncResult, error) {
	fields := []string{"事件名称", "日期", "金额", "币种", "类型", "确认状态", "财务备注", "方向", "归属项目", "渠道或账户", "Lucas备注"}
	return syncBusinessLarkRecords(ctx, cfg, cfg.CashTableID, fields, businessLarkSourceCashEvent, func(row map[string]interface{}, recordID string) (*BusinessCostEntry, bool, string) {
		if !larkSelectContains(row["归属项目"], "BeefAPI") {
			return nil, false, "非 BeefAPI 项目"
		}
		if !larkSelectContains(row["确认状态"], "已确认") {
			return nil, false, "未确认现金事件"
		}
		date := larkDate(row["日期"])
		amount := larkFloat(row["金额"])
		if date == "" || amount <= 0 {
			return nil, false, "缺日期或金额"
		}
		direction := BusinessCostDirectionExpense
		if larkSelectContains(row["方向"], "收入") {
			direction = BusinessCostDirectionIncome
		}
		eventType := larkFirstString(row["类型"])
		return &BusinessCostEntry{
			Date:           date,
			Category:       larkFirstNonEmpty(eventType, "手工现金事件"),
			Source:         larkFirstNonEmpty(larkString(row["渠道或账户"]), larkString(row["事件名称"]), "手工现金事件"),
			AmountCNY:      amount,
			Direction:      direction,
			Currency:       "CNY",
			Status:         BusinessCostStatusConfirmed,
			Remark:         businessJoinNotes(larkString(row["事件名称"]), larkString(row["Lucas备注"]), larkString(row["财务备注"])),
			ExternalLink:   businessLarkRecordLink(cfg, cfg.CashTableID, recordID),
			ExternalID:     recordID,
			ExternalSource: businessLarkSourceCashEvent,
		}, true, ""
	})
}

func syncBusinessLarkRecords(ctx context.Context, cfg businessLarkConfig, tableID string, fields []string, source string, convert func(map[string]interface{}, string) (*BusinessCostEntry, bool, string)) (BusinessLarkSyncResult, error) {
	result := BusinessLarkSyncResult{}
	offset := 0
	pageToken := ""
	scanComplete := true
	activeExternalIDs := map[string]struct{}{}
	for {
		page, err := businessLarkRecordList(ctx, cfg, tableID, fields, offset, pageToken)
		if err != nil {
			return result, err
		}
		for idx, values := range page.Data.Rows {
			recordID := ""
			if idx < len(page.Data.RecordIDs) {
				recordID = page.Data.RecordIDs[idx]
			}
			if recordID == "" {
				scanComplete = false
				result.Skipped++
				result.Errors = append(result.Errors, "跳过缺 record_id 的飞书记录")
				continue
			}
			row := map[string]interface{}{}
			for fieldIdx, field := range page.Data.Fields {
				if fieldIdx < len(values) {
					row[field] = values[fieldIdx]
				}
			}
			if source == businessLarkSourceCostCenter {
				result.CostCenterScanned++
			} else {
				result.CashEventScanned++
			}
			entry, ok, reason := convert(row, recordID)
			if !ok {
				result.Skipped++
				if reason != "" && len(result.Errors) < 8 {
					result.Errors = append(result.Errors, reason)
				}
				continue
			}
			created, err := UpsertBusinessCostEntryByExternal(entry)
			if err != nil {
				return result, err
			}
			activeExternalIDs[recordID] = struct{}{}
			if created {
				result.Created++
			} else {
				result.Updated++
			}
			if source == businessLarkSourceCostCenter {
				result.CostCenterSynced++
			} else {
				result.CashEventSynced++
			}
		}
		if !page.Data.HasMore {
			break
		}
		if cfg.TenantAccessToken != "" {
			pageToken = page.Data.PageToken
			if pageToken == "" {
				return result, errors.New("飞书分页未完成：缺少 page_token")
			}
		} else {
			if len(page.Data.Rows) == 0 {
				return result, errors.New("飞书分页未完成：空页仍标记 has_more")
			}
			offset += len(page.Data.Rows)
		}
	}
	if scanComplete {
		deleted, err := deleteBusinessLarkEntriesMissingFromScan(source, activeExternalIDs)
		if err != nil {
			return result, err
		}
		result.Deleted = deleted
	}
	return result, nil
}

func deleteBusinessLarkEntriesMissingFromScan(source string, activeExternalIDs map[string]struct{}) (int, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return 0, errors.New("external source is required")
	}

	rows := []struct {
		ID         int
		ExternalID string
	}{}
	if err := DB.Model(&BusinessCostEntry{}).
		Select("id, external_id").
		Where("external_source = ?", source).
		Scan(&rows).Error; err != nil {
		return 0, err
	}

	staleIDs := make([]int, 0)
	for _, row := range rows {
		if _, active := activeExternalIDs[row.ExternalID]; !active {
			staleIDs = append(staleIDs, row.ID)
		}
	}

	deleted := 0
	const deleteBatchSize = 200
	for start := 0; start < len(staleIDs); start += deleteBatchSize {
		end := start + deleteBatchSize
		if end > len(staleIDs) {
			end = len(staleIDs)
		}
		result := DB.Delete(&BusinessCostEntry{}, staleIDs[start:end])
		if result.Error != nil {
			return deleted, result.Error
		}
		deleted += int(result.RowsAffected)
	}
	return deleted, nil
}

func businessLarkRecordList(ctx context.Context, cfg businessLarkConfig, tableID string, fields []string, offset int, pageToken string) (larkRecordListEnvelope, error) {
	if cfg.TenantAccessToken != "" {
		return businessLarkRecordListOpenAPI(ctx, cfg, tableID, fields, pageToken)
	}
	return businessLarkRecordListCLI(ctx, cfg, tableID, fields, offset)
}

func businessLarkTenantAccessToken(ctx context.Context, cfg businessLarkConfig) (string, error) {
	endpoint := strings.TrimRight(cfg.APIBaseURL, "/") + "/open-apis/auth/v3/tenant_access_token/internal"
	body, err := common.Marshal(map[string]string{
		"app_id":          cfg.AppID,
		"app_" + "secret": cfg.AppSecret,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := businessLarkHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("lark tenant_access_token request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	var result businessLarkOpenAPITokenResponse
	if err := common.Unmarshal(raw, &result); err != nil {
		return "", err
	}
	if resp.StatusCode >= http.StatusBadRequest || result.Code != 0 || result.TenantAccessToken == "" {
		return "", fmt.Errorf("lark tenant_access_token failed: status=%d code=%d msg=%s", resp.StatusCode, result.Code, result.Msg)
	}
	return result.TenantAccessToken, nil
}

func businessLarkRecordListOpenAPI(ctx context.Context, cfg businessLarkConfig, tableID string, fields []string, pageToken string) (larkRecordListEnvelope, error) {
	endpoint := fmt.Sprintf(
		"%s/open-apis/bitable/v1/apps/%s/tables/%s/records",
		strings.TrimRight(cfg.APIBaseURL, "/"),
		url.PathEscape(cfg.BaseToken),
		url.PathEscape(tableID),
	)
	query := url.Values{}
	query.Set("page_size", "200")
	if pageToken != "" {
		query.Set("page_token", pageToken)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+query.Encode(), nil)
	if err != nil {
		return larkRecordListEnvelope{}, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.TenantAccessToken)
	resp, err := businessLarkHTTPClient.Do(req)
	if err != nil {
		return larkRecordListEnvelope{}, fmt.Errorf("lark OpenAPI record-list failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return larkRecordListEnvelope{}, err
	}
	var apiResp businessLarkOpenAPIRecordListResponse
	if err := common.Unmarshal(raw, &apiResp); err != nil {
		return larkRecordListEnvelope{}, err
	}
	if resp.StatusCode >= http.StatusBadRequest || apiResp.Code != 0 {
		return larkRecordListEnvelope{}, fmt.Errorf("lark OpenAPI record-list returned status=%d code=%d msg=%s", resp.StatusCode, apiResp.Code, apiResp.Msg)
	}
	envelope := larkRecordListEnvelope{Ok: true}
	envelope.Data.Fields = fields
	envelope.Data.HasMore = apiResp.Data.HasMore
	envelope.Data.PageToken = apiResp.Data.PageToken
	for _, item := range apiResp.Data.Items {
		envelope.Data.RecordIDs = append(envelope.Data.RecordIDs, item.RecordID)
		row := make([]interface{}, 0, len(fields))
		for _, field := range fields {
			row = append(row, item.Fields[field])
		}
		envelope.Data.Rows = append(envelope.Data.Rows, row)
	}
	return envelope, nil
}

func businessLarkRecordListCLI(ctx context.Context, cfg businessLarkConfig, tableID string, fields []string, offset int) (larkRecordListEnvelope, error) {
	args := []string{
		"base", "+record-list",
		"--base-token", cfg.BaseToken,
		"--table-id", tableID,
		"--limit", "200",
		"--offset", strconv.Itoa(offset),
		"--format", "json",
		"--as", cfg.Identity,
	}
	for _, field := range fields {
		args = append(args, "--field-id", field)
	}
	cmd := exec.CommandContext(ctx, "lark-cli", args...) // #nosec G204 -- command is fixed; only argument values vary.
	output, err := cmd.CombinedOutput()
	if err != nil {
		return larkRecordListEnvelope{}, fmt.Errorf("lark-cli record-list failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	var envelope larkRecordListEnvelope
	if err := common.Unmarshal(output, &envelope); err != nil {
		return larkRecordListEnvelope{}, err
	}
	if !envelope.Ok {
		data, _ := common.Marshal(envelope.Error)
		return larkRecordListEnvelope{}, fmt.Errorf("lark-cli record-list returned error: %s", string(data))
	}
	return envelope, nil
}

func businessLarkRecordLink(cfg businessLarkConfig, tableID string, recordID string) string {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	return fmt.Sprintf("%s?table=%s&record=%s", baseURL, tableID, recordID)
}

func businessJoinNotes(values ...string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, " / ")
}

func larkString(value interface{}) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case []interface{}:
		return strings.Join(larkStringSlice(v), ",")
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case map[string]interface{}:
		for _, key := range []string{"text", "name", "value", "link"} {
			if text, ok := v[key].(string); ok && strings.TrimSpace(text) != "" {
				return strings.TrimSpace(text)
			}
		}
		return ""
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}

func larkStringSlice(values []interface{}) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if text := larkString(value); text != "" {
			result = append(result, text)
		}
	}
	return result
}

func larkFirstString(value interface{}) string {
	switch v := value.(type) {
	case []interface{}:
		if len(v) > 0 {
			return larkString(v[0])
		}
		return ""
	default:
		return larkString(v)
	}
}

func larkSelectContains(value interface{}, expected string) bool {
	expected = strings.TrimSpace(expected)
	for _, item := range larkStringSliceFromValue(value) {
		if item == expected {
			return true
		}
	}
	return false
}

func larkSelectContainsAny(value interface{}, expected []string) bool {
	for _, item := range expected {
		if larkSelectContains(value, item) {
			return true
		}
	}
	return false
}

func larkStringSliceFromValue(value interface{}) []string {
	switch v := value.(type) {
	case []interface{}:
		return larkStringSlice(v)
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{strings.TrimSpace(v)}
	default:
		return nil
	}
}

func larkBool(value interface{}) bool {
	result, _ := value.(bool)
	return result
}

func larkFloat(value interface{}) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case string:
		parsed, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return parsed
	default:
		return 0
	}
}

func larkDate(value interface{}) string {
	switch v := value.(type) {
	case float64:
		return larkDateFromTimestamp(v)
	case int:
		return larkDateFromTimestamp(float64(v))
	case int64:
		return larkDateFromTimestamp(float64(v))
	}
	text := larkString(value)
	if text == "" {
		return ""
	}
	if larkAllDigits(text) {
		if parsed, err := strconv.ParseFloat(text, 64); err == nil {
			return larkDateFromTimestamp(parsed)
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02"} {
		parsed, err := time.ParseInLocation(layout, text, time.Local)
		if err == nil {
			return parsed.Format("2006-01-02")
		}
	}
	if len(text) >= 10 {
		return text[:10]
	}
	return ""
}

func larkDateFromTimestamp(value float64) string {
	if value <= 0 {
		return ""
	}
	seconds := int64(value)
	nanoseconds := int64(0)
	if value > 100000000000 {
		seconds = int64(value / 1000)
		nanoseconds = int64(value) % 1000 * int64(time.Millisecond)
	}
	return time.Unix(seconds, nanoseconds).In(time.Local).Format("2006-01-02")
}

func larkAllDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func larkFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (result *BusinessLarkSyncResult) merge(other BusinessLarkSyncResult) {
	result.CostCenterScanned += other.CostCenterScanned
	result.CostCenterSynced += other.CostCenterSynced
	result.CashEventScanned += other.CashEventScanned
	result.CashEventSynced += other.CashEventSynced
	result.Created += other.Created
	result.Updated += other.Updated
	result.Deleted += other.Deleted
	result.Skipped += other.Skipped
	result.Errors = append(result.Errors, other.Errors...)
}
