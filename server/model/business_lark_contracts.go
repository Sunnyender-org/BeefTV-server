package model

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultBusinessLarkContractTableID = "tblOjnzoLzk5BLRX"
	businessLarkContractsCacheTTL      = 10 * time.Minute
	businessLarkContractsErrorCacheTTL = 1 * time.Minute
	businessLarkContractsMaxPages      = 20
)

// BusinessUpstreamContract represents one row from the Feishu Base
// "上游合同与底价" table used for discount auditing and concurrency reference.
type BusinessUpstreamContract struct {
	RecordKey        string   `json:"record_key"`
	Provider         string   `json:"provider"`
	ProductLine      string   `json:"product_line"`
	Account          string   `json:"account"`
	ModelOrFeature   string   `json:"model_or_feature"`
	UpstreamCode     string   `json:"upstream_code"`
	ContractDiscount *float64 `json:"contract_discount"`
	PriceNote        string   `json:"price_note"`
	AuditStatus      string   `json:"audit_status"`
	ConcurrencyLimit string   `json:"concurrency_limit"`
	VoucherOrQuota   string   `json:"voucher_or_quota"`
	SettlementMode   string   `json:"settlement_mode"`
	EffectiveDate    string   `json:"effective_date"`
	Contact          string   `json:"contact"`
	Remark           string   `json:"remark"`
}

// BusinessUpstreamContractsSnapshot wraps the Feishu contract table readback.
type BusinessUpstreamContractsSnapshot struct {
	Configured bool                       `json:"configured"`
	Available  bool                       `json:"available"`
	Truncated  bool                       `json:"truncated,omitempty"`
	SourceURL  string                     `json:"source_url"`
	Error      string                     `json:"error,omitempty"`
	FetchedAt  int64                      `json:"fetched_at,omitempty"`
	Items      []BusinessUpstreamContract `json:"items"`
}

var businessUpstreamContractsCache = struct {
	sync.Mutex
	snapshot  BusinessUpstreamContractsSnapshot
	expiresAt time.Time
}{}

// ResetBusinessUpstreamContractsCache clears cached contract rows (for tests).
func ResetBusinessUpstreamContractsCache() {
	businessUpstreamContractsCache.Lock()
	businessUpstreamContractsCache.snapshot = BusinessUpstreamContractsSnapshot{}
	businessUpstreamContractsCache.expiresAt = time.Time{}
	businessUpstreamContractsCache.Unlock()
}

func storeBusinessUpstreamContractsCache(snapshot BusinessUpstreamContractsSnapshot, ttl time.Duration) {
	businessUpstreamContractsCache.Lock()
	businessUpstreamContractsCache.snapshot = snapshot
	businessUpstreamContractsCache.expiresAt = time.Now().Add(ttl)
	businessUpstreamContractsCache.Unlock()
}

// ParseContractDiscount parses contract discount values entered in Feishu Base
// either as numeric factors (0.8), percentages ("80%"), Chinese折 ("8折"/"8.5折"),
// or "原价" (1.0). Returns nil when unparseable or out of range (0, 2].
func ParseContractDiscount(raw interface{}) *float64 {
	if raw == nil {
		return nil
	}
	if val := larkFloat(raw); val > 0 && val <= 2.0 {
		v := val
		return &v
	}
	text := strings.TrimSpace(larkString(raw))
	if text == "" {
		return nil
	}
	if strings.Contains(text, "原价") {
		v := 1.0
		return &v
	}
	cleaned := strings.ReplaceAll(text, " ", "")
	if strings.HasSuffix(cleaned, "%") {
		if num, err := strconv.ParseFloat(strings.TrimSuffix(cleaned, "%"), 64); err == nil && num > 0 && num <= 200 {
			v := num / 100.0
			return &v
		}
	}
	if strings.HasSuffix(cleaned, "折") {
		if num, err := strconv.ParseFloat(strings.TrimSuffix(cleaned, "折"), 64); err == nil && num > 0 && num <= 10 {
			v := num / 10.0
			return &v
		}
	}
	if num, err := strconv.ParseFloat(strings.TrimSuffix(strings.ToLower(cleaned), "x"), 64); err == nil && num > 0 && num <= 2.0 {
		v := num
		return &v
	}
	return nil
}

// FetchBusinessUpstreamContracts reads the Feishu Base contract table with a
// bounded TTL cache (plus a short negative cache on error/unconfigured states).
// When Feishu credentials are not configured on this host, it degrades gracefully
// without failing the upstream margin endpoint.
func FetchBusinessUpstreamContracts(ctx context.Context, forceRefresh bool) BusinessUpstreamContractsSnapshot {
	cfg := businessLarkConfigFromEnv()
	tableID := strings.TrimSpace(os.Getenv("BUSINESS_LARK_CONTRACT_TABLE_ID"))
	if tableID == "" {
		tableID = defaultBusinessLarkContractTableID
	}
	sourceURL := ""
	if cfg.BaseURL != "" && tableID != "" {
		sourceURL = fmt.Sprintf("%s?table=%s", strings.TrimRight(cfg.BaseURL, "/"), tableID)
	}

	if !forceRefresh {
		businessUpstreamContractsCache.Lock()
		cached := businessUpstreamContractsCache.snapshot
		valid := !businessUpstreamContractsCache.expiresAt.IsZero() && time.Now().Before(businessUpstreamContractsCache.expiresAt)
		businessUpstreamContractsCache.Unlock()
		if valid {
			return cached
		}
	}

	cliAvailable := false
	if !cfg.useOpenAPI() {
		if _, err := exec.LookPath("lark-cli"); err == nil {
			cliAvailable = true
		}
	}
	if !cfg.useOpenAPI() && !cliAvailable {
		snap := BusinessUpstreamContractsSnapshot{
			Configured: false,
			Available:  false,
			SourceURL:  sourceURL,
			Items:      []BusinessUpstreamContract{},
		}
		storeBusinessUpstreamContractsCache(snap, businessLarkContractsErrorCacheTTL)
		return snap
	}

	if cfg.useOpenAPI() {
		token, err := businessLarkTenantAccessToken(ctx, cfg)
		if err != nil {
			snap := BusinessUpstreamContractsSnapshot{
				Configured: true,
				Available:  false,
				SourceURL:  sourceURL,
				Error:      "读取飞书合同表鉴权失败，已降级仅展示云账单实账",
				Items:      []BusinessUpstreamContract{},
			}
			storeBusinessUpstreamContractsCache(snap, businessLarkContractsErrorCacheTTL)
			return snap
		}
		cfg.TenantAccessToken = token
	}

	fields := []string{
		"记录键", "供应商", "产品线", "云账号", "模型或能力", "上游计费标识",
		"合同折扣", "合同价说明", "账单核对状态", "并发上限", "代金券或配额",
		"结算方式", "生效日期", "商务对接", "备注",
	}

	items := make([]BusinessUpstreamContract, 0)
	offset := 0
	pageToken := ""
	truncated := false
	for pageNum := 0; pageNum < businessLarkContractsMaxPages; pageNum++ {
		page, err := businessLarkRecordList(ctx, cfg, tableID, fields, offset, pageToken)
		if err != nil {
			snap := BusinessUpstreamContractsSnapshot{
				Configured: true,
				Available:  false,
				SourceURL:  sourceURL,
				Error:      "读取飞书合同表失败，已降级仅展示云账单实账",
				Items:      []BusinessUpstreamContract{},
			}
			storeBusinessUpstreamContractsCache(snap, businessLarkContractsErrorCacheTTL)
			return snap
		}
		for rowIdx, values := range page.Data.Rows {
			row := map[string]interface{}{}
			for idx, field := range page.Data.Fields {
				if idx < len(values) {
					row[field] = values[idx]
				}
			}
			recKey := larkString(row["记录键"])
			modelName := larkString(row["模型或能力"])
			if recKey == "" && rowIdx < len(page.Data.RecordIDs) {
				recKey = strings.TrimSpace(page.Data.RecordIDs[rowIdx])
			}
			if recKey == "" && modelName == "" {
				continue
			}
			if recKey == "" {
				recKey = fmt.Sprintf("row-%d-%s", len(items), modelName)
			}
			items = append(items, BusinessUpstreamContract{
				RecordKey:        recKey,
				Provider:         larkFirstString(row["供应商"]),
				ProductLine:      larkFirstString(row["产品线"]),
				Account:          larkString(row["云账号"]),
				ModelOrFeature:   modelName,
				UpstreamCode:     larkString(row["上游计费标识"]),
				ContractDiscount: ParseContractDiscount(row["合同折扣"]),
				PriceNote:        larkString(row["合同价说明"]),
				AuditStatus:      larkFirstString(row["账单核对状态"]),
				ConcurrencyLimit: larkString(row["并发上限"]),
				VoucherOrQuota:   larkString(row["代金券或配额"]),
				SettlementMode:   larkFirstString(row["结算方式"]),
				EffectiveDate:    larkDate(row["生效日期"]),
				Contact:          larkString(row["商务对接"]),
				Remark:           larkString(row["备注"]),
			})
		}
		if !page.Data.HasMore {
			break
		}
		if pageNum == businessLarkContractsMaxPages-1 {
			truncated = true
			break
		}
		if cfg.TenantAccessToken != "" {
			if page.Data.PageToken == "" {
				break
			}
			pageToken = page.Data.PageToken
		} else {
			if len(page.Data.Rows) == 0 {
				break
			}
			offset += len(page.Data.Rows)
		}
	}

	snapshot := BusinessUpstreamContractsSnapshot{
		Configured: true,
		Available:  true,
		Truncated:  truncated,
		SourceURL:  sourceURL,
		FetchedAt:  time.Now().Unix(),
		Items:      items,
	}
	storeBusinessUpstreamContractsCache(snapshot, businessLarkContractsCacheTTL)
	return snapshot
}
