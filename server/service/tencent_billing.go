package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/tencenttc3"
)

const (
	defaultTencentBillingEndpoint = "https://billing.tencentcloudapi.com"
	tencentBillingService         = "billing"
	tencentBillingVersion         = "2018-07-09"
	tencentBillingCacheTTL        = 15 * time.Minute
	tencentBillingMaxCachedMonths = 12
	tencentBillingDetailPageSize  = 100
	tencentBillingMaxPagesPerCode = 50
	tencentBillingRatePace        = 250 * time.Millisecond
)

var (
	// ErrTencentBillingUnconfigured indicates no billing/COS AKSK is available.
	ErrTencentBillingUnconfigured = errors.New("tencent billing credentials not configured")
	tencentBillingHTTPClient      = &http.Client{Timeout: 25 * time.Second}
	tencentBillingDetailCodes     = []string{"p_vod", "p_vts", "p_maas"}
)

// TencentBillProductSummary mirrors one product line from cloud billing summary.
type TencentBillProductSummary struct {
	BusinessCode     string  `json:"business_code"`
	BusinessCodeName string  `json:"business_code_name"`
	ListCostCNY      float64 `json:"list_cost_cny"`
	RealCostCNY      float64 `json:"real_cost_cny"`
	CashPayCNY       float64 `json:"cash_pay_cny"`
	VoucherPayCNY    float64 `json:"voucher_pay_cny"`
	ListCostUSD      float64 `json:"list_cost_usd,omitempty"`
	RealCostUSD      float64 `json:"real_cost_usd,omitempty"`
	CashPayUSD       float64 `json:"cash_pay_usd,omitempty"`
	VoucherPayUSD    float64 `json:"voucher_pay_usd,omitempty"`
	Ratio            float64 `json:"ratio"`
}

// TencentBillSubItem aggregates identical billing sub-rows (e.g. resolution, MPS feature, or token tier).
type TencentBillSubItem struct {
	Label         string   `json:"label"`
	ResourceID    string   `json:"resource_id,omitempty"`
	ItemCodeName  string   `json:"item_code_name,omitempty"`
	Discount      *float64 `json:"discount"`
	ListCostCNY   float64  `json:"list_cost_cny"`
	RealCostCNY   float64  `json:"real_cost_cny"`
	CashPayCNY    float64  `json:"cash_pay_cny"`
	VoucherPayCNY float64  `json:"voucher_pay_cny"`
	ListCostUSD   float64  `json:"list_cost_usd,omitempty"`
	RealCostUSD   float64  `json:"real_cost_usd,omitempty"`
	RowCount      int      `json:"row_count"`
}

// TencentBillModelBucket aggregates all cloud billing detail rows mapped to one canonical model key.
type TencentBillModelBucket struct {
	ModelKey         string
	ProductLine      string // p_vod, p_vts, p_maas, bp_video, bp_image, bp_llm
	ProductLineName  string
	UpstreamCode     string
	ListCostCNY      float64
	RealCostCNY      float64
	CashPayCNY       float64
	VoucherPayCNY    float64
	ListCostUSD      float64
	RealCostUSD      float64
	CashPayUSD       float64
	VoucherPayUSD    float64
	WeightedDiscount *float64
	SubItems         []TencentBillSubItem
}

// TencentMonthBill holds a normalized monthly cloud billing snapshot (CNY-normalized,
// with optional original USD figures and exchange rate for USD-billed providers like BytePlus).
type TencentMonthBill struct {
	Month         string
	Currency      string  // "CNY" or "USD"
	ExchangeRate  float64 // USD->CNY rate used when Currency == "USD"
	Ready         bool
	FetchedAt     int64
	Cached        bool
	SummaryTotal  TencentBillProductSummary
	Products      []TencentBillProductSummary
	ModelBuckets  map[string]*TencentBillModelBucket
	DetailPartial bool
}

type monthBillCacheEntry struct {
	bill      TencentMonthBill
	expiresAt time.Time
}

type monthBillInFlight struct {
	done chan struct{}
	bill TencentMonthBill
	err  error
}

// monthBillCache provides TTL caching + singleflight deduplication shared by
// monthly upstream cloud billing fetchers (Tencent Cloud & BytePlus).
type monthBillCache struct {
	mu        sync.Mutex
	ttl       time.Duration
	maxMonths int
	entries   map[string]monthBillCacheEntry
	inFlight  map[string]*monthBillInFlight
}

func newMonthBillCache(ttl time.Duration, maxMonths int) *monthBillCache {
	return &monthBillCache{
		ttl:       ttl,
		maxMonths: maxMonths,
		entries:   map[string]monthBillCacheEntry{},
		inFlight:  map[string]*monthBillInFlight{},
	}
}

func (c *monthBillCache) Reset() {
	c.mu.Lock()
	c.entries = map[string]monthBillCacheEntry{}
	c.inFlight = map[string]*monthBillInFlight{}
	c.mu.Unlock()
}

func (c *monthBillCache) GetOrFetch(
	ctx context.Context,
	month string,
	forceRefresh bool,
	fetchFn func(fetchCtx context.Context) (TencentMonthBill, error),
) (TencentMonthBill, error) {
	key := strings.TrimSpace(month)
	now := time.Now()
	c.mu.Lock()
	if !forceRefresh {
		if entry, ok := c.entries[key]; ok && now.Before(entry.expiresAt) {
			bill := entry.bill
			bill.Cached = true
			c.mu.Unlock()
			return bill, nil
		}
	}
	if flight, ok := c.inFlight[key]; ok {
		c.mu.Unlock()
		select {
		case <-flight.done:
			return flight.bill, flight.err
		case <-ctx.Done():
			return TencentMonthBill{}, ctx.Err()
		}
	}
	flight := &monthBillInFlight{done: make(chan struct{})}
	c.inFlight[key] = flight
	c.mu.Unlock()

	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	go func() {
		var (
			bill     TencentMonthBill
			fetchErr error
		)
		defer cancel()
		defer func() {
			c.mu.Lock()
			delete(c.inFlight, key)
			if fetchErr == nil {
				if len(c.entries) >= c.maxMonths {
					for k, v := range c.entries {
						if time.Now().After(v.expiresAt) {
							delete(c.entries, k)
						}
					}
					if len(c.entries) >= c.maxMonths {
						for k := range c.entries {
							delete(c.entries, k)
							break
						}
					}
				}
				c.entries[key] = monthBillCacheEntry{
					bill:      bill,
					expiresAt: time.Now().Add(c.ttl),
				}
			}
			flight.bill = bill
			flight.err = fetchErr
			close(flight.done)
			c.mu.Unlock()
		}()
		bill, fetchErr = fetchFn(fetchCtx)
	}()

	select {
	case <-flight.done:
		return flight.bill, flight.err
	case <-ctx.Done():
		return TencentMonthBill{}, ctx.Err()
	}
}

var tencentBillingCache = newMonthBillCache(tencentBillingCacheTTL, tencentBillingMaxCachedMonths)

// ResetTencentBillingCache clears cached monthly billing snapshots (for tests).
func ResetTencentBillingCache() {
	tencentBillingCache.Reset()
}

func resolveTencentBillingCredentials() (string, string, error) {
	if hasAnyBillingEnv("TENCENT_BILLING_SECRET_ID", "TENCENT_BILLING_SECRET_ID_FILE", "TENCENT_BILLING_SECRET_KEY", "TENCENT_BILLING_SECRET_KEY_FILE") {
		sid, err := common.ReadRestrictedSingleLineSecretFile("TENCENT_BILLING_SECRET_ID", "TENCENT_BILLING_SECRET_ID_FILE")
		if err != nil {
			return "", "", fmt.Errorf("read TENCENT_BILLING_SECRET_ID failed: %w", err)
		}
		sk, err := common.ReadRestrictedSingleLineSecretFile("TENCENT_BILLING_SECRET_KEY", "TENCENT_BILLING_SECRET_KEY_FILE")
		if err != nil {
			return "", "", fmt.Errorf("read TENCENT_BILLING_SECRET_KEY failed: %w", err)
		}
		if sid != "" && sk != "" {
			return sid, sk, nil
		}
		return "", "", errors.New("incomplete TENCENT_BILLING secret pair")
	}
	if hasAnyBillingEnv("COS_SECRET_ID", "COS_SECRET_ID_FILE", "COS_SECRET_KEY", "COS_SECRET_KEY_FILE") {
		sid, err := common.ReadRestrictedSingleLineSecretFile("COS_SECRET_ID", "COS_SECRET_ID_FILE")
		if err != nil {
			return "", "", fmt.Errorf("read COS_SECRET_ID failed: %w", err)
		}
		sk, err := common.ReadRestrictedSingleLineSecretFile("COS_SECRET_KEY", "COS_SECRET_KEY_FILE")
		if err != nil {
			return "", "", fmt.Errorf("read COS_SECRET_KEY failed: %w", err)
		}
		if sid != "" && sk != "" {
			return sid, sk, nil
		}
		return "", "", errors.New("incomplete COS secret pair")
	}
	return "", "", ErrTencentBillingUnconfigured
}

func hasAnyBillingEnv(keys ...string) bool {
	for _, key := range keys {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

func resolveTencentBillingEndpoint() (string, string, error) {
	raw := strings.TrimSpace(os.Getenv("TENCENT_BILLING_ENDPOINT"))
	if raw == "" {
		raw = defaultTencentBillingEndpoint
	}
	parsed, err := tencenttc3.ValidateOrigin(raw)
	if err != nil {
		return "", "", err
	}
	host := strings.ToLower(parsed.Hostname())
	if parsed.Scheme == "https" && host != "billing.tencentcloudapi.com" {
		return "", "", errors.New("unsupported tencent billing host")
	}
	return strings.TrimRight(parsed.String(), "/"), parsed.Host, nil
}

// FetchTencentMonthBill queries Tencent Cloud Billing API for a single YYYY-MM
// month with in-flight deduplication and a 15-minute TTL cache.
func FetchTencentMonthBill(ctx context.Context, month string, forceRefresh bool) (TencentMonthBill, error) {
	month = strings.TrimSpace(month)
	monthStart, monthEnd, err := parseBillingMonthBounds(month)
	if err != nil {
		return TencentMonthBill{}, err
	}
	sid, sk, err := resolveTencentBillingCredentials()
	if err != nil {
		return TencentMonthBill{}, err
	}
	endpoint, host, err := resolveTencentBillingEndpoint()
	if err != nil {
		return TencentMonthBill{}, err
	}

	return tencentBillingCache.GetOrFetch(ctx, month, forceRefresh, func(fetchCtx context.Context) (TencentMonthBill, error) {
		return fetchTencentMonthBillUncached(fetchCtx, endpoint, host, sid, sk, month, monthStart, monthEnd)
	})
}

func parseBillingMonthBounds(month string) (string, string, error) {
	parsed, err := time.Parse("2006-01", strings.TrimSpace(month))
	if err != nil {
		return "", "", errors.New("month must be YYYY-MM")
	}
	first := time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1)
	return first.Format("2006-01-02"), last.Format("2006-01-02"), nil
}

func fetchTencentMonthBillUncached(
	ctx context.Context,
	endpoint, host, sid, sk, month, beginTime, endTime string,
) (TencentMonthBill, error) {
	summaryRaw, err := callTencentBillingAction(ctx, endpoint, host, sid, sk, "DescribeBillSummaryByProduct", map[string]any{
		"BeginTime": beginTime,
		"EndTime":   endTime,
	})
	if err != nil {
		return TencentMonthBill{}, err
	}
	var summaryResp struct {
		Response struct {
			Ready        int `json:"Ready"`
			SummaryTotal struct {
				RealTotalCost    string `json:"RealTotalCost"`
				TotalCost        string `json:"TotalCost"`
				VoucherPayAmount string `json:"VoucherPayAmount"`
				CashPayAmount    string `json:"CashPayAmount"`
			} `json:"SummaryTotal"`
			SummaryOverview []struct {
				BusinessCode       string `json:"BusinessCode"`
				BusinessCodeName   string `json:"BusinessCodeName"`
				RealTotalCost      string `json:"RealTotalCost"`
				TotalCost          string `json:"TotalCost"`
				VoucherPayAmount   string `json:"VoucherPayAmount"`
				CashPayAmount      string `json:"CashPayAmount"`
				RealTotalCostRatio string `json:"RealTotalCostRatio"`
			} `json:"SummaryOverview"`
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(summaryRaw, &summaryResp); err != nil {
		return TencentMonthBill{}, fmt.Errorf("decode DescribeBillSummaryByProduct failed: %w", err)
	}
	if summaryResp.Response.Error != nil {
		return TencentMonthBill{}, fmt.Errorf("tencent billing %s: %s", summaryResp.Response.Error.Code, summaryResp.Response.Error.Message)
	}

	bill := TencentMonthBill{
		Month:     month,
		Ready:     summaryResp.Response.Ready == 1,
		FetchedAt: time.Now().Unix(),
		SummaryTotal: TencentBillProductSummary{
			BusinessCode:     "total",
			BusinessCodeName: "腾讯云账单合计",
			ListCostCNY:      parseBillFloat(summaryResp.Response.SummaryTotal.TotalCost),
			RealCostCNY:      parseBillFloat(summaryResp.Response.SummaryTotal.RealTotalCost),
			CashPayCNY:       parseBillFloat(summaryResp.Response.SummaryTotal.CashPayAmount),
			VoucherPayCNY:    parseBillFloat(summaryResp.Response.SummaryTotal.VoucherPayAmount),
		},
		Products:     make([]TencentBillProductSummary, 0, len(summaryResp.Response.SummaryOverview)),
		ModelBuckets: map[string]*TencentBillModelBucket{},
	}

	presentCodes := map[string]string{}
	for _, item := range summaryResp.Response.SummaryOverview {
		ps := TencentBillProductSummary{
			BusinessCode:     strings.TrimSpace(item.BusinessCode),
			BusinessCodeName: strings.TrimSpace(item.BusinessCodeName),
			ListCostCNY:      parseBillFloat(item.TotalCost),
			RealCostCNY:      parseBillFloat(item.RealTotalCost),
			CashPayCNY:       parseBillFloat(item.CashPayAmount),
			VoucherPayCNY:    parseBillFloat(item.VoucherPayAmount),
			Ratio:            parseBillFloat(item.RealTotalCostRatio),
		}
		bill.Products = append(bill.Products, ps)
		presentCodes[ps.BusinessCode] = ps.BusinessCodeName
	}

	pace := tencentBillingRatePace
	if strings.HasPrefix(endpoint, "http://127.0.0.1") || strings.HasPrefix(endpoint, "http://localhost") {
		pace = 0
	}

	subAgg := map[string]map[string]*TencentBillSubItem{}
	for _, code := range tencentBillingDetailCodes {
		lineName, exists := presentCodes[code]
		if !exists {
			continue
		}
		offset := 0
		pageContext := ""
		for page := 0; page < tencentBillingMaxPagesPerCode; page++ {
			if pace > 0 {
				select {
				case <-time.After(pace):
				case <-ctx.Done():
					return TencentMonthBill{}, ctx.Err()
				}
			}
			reqPayload := map[string]any{
				"Month":         month,
				"BusinessCode":  code,
				"NeedRecordNum": 0,
				"Offset":        offset,
				"Limit":         tencentBillingDetailPageSize,
			}
			if pageContext != "" {
				reqPayload["Context"] = pageContext
			}
			detailRaw, err := callTencentBillingAction(ctx, endpoint, host, sid, sk, "DescribeBillDetail", reqPayload)
			if err != nil {
				return TencentMonthBill{}, err
			}
			var detailResp struct {
				Response struct {
					Total     int    `json:"Total"`
					Context   string `json:"Context"`
					DetailSet []struct {
						ResourceId   string   `json:"ResourceId"`
						PriceInfo    []string `json:"PriceInfo"`
						ComponentSet []struct {
							ItemCodeName     string `json:"ItemCodeName"`
							Discount         string `json:"Discount"`
							Cost             string `json:"Cost"`
							RealCost         string `json:"RealCost"`
							CashPayAmount    string `json:"CashPayAmount"`
							VoucherPayAmount string `json:"VoucherPayAmount"`
						} `json:"ComponentSet"`
					} `json:"DetailSet"`
					Error *struct {
						Code    string `json:"Code"`
						Message string `json:"Message"`
					} `json:"Error"`
				} `json:"Response"`
			}
			if err := json.Unmarshal(detailRaw, &detailResp); err != nil {
				return TencentMonthBill{}, fmt.Errorf("decode DescribeBillDetail failed: %w", err)
			}
			if detailResp.Response.Error != nil {
				return TencentMonthBill{}, fmt.Errorf("tencent billing detail %s: %s", detailResp.Response.Error.Code, detailResp.Response.Error.Message)
			}
			rows := detailResp.Response.DetailSet
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				priceJoined := strings.Join(row.PriceInfo, " / ")
				for _, comp := range row.ComponentSet {
					listCost := parseBillFloat(comp.Cost)
					realCost := parseBillFloat(comp.RealCost)
					cashPay := parseBillFloat(comp.CashPayAmount)
					voucherPay := parseBillFloat(comp.VoucherPayAmount)
					modelKey, upstreamCode, subLabel := ClassifyTencentBillRow(code, row.ResourceId, priceJoined, comp.ItemCodeName)
					bucket, ok := bill.ModelBuckets[modelKey]
					if !ok {
						bucket = &TencentBillModelBucket{
							ModelKey:        modelKey,
							ProductLine:     code,
							ProductLineName: lineName,
							UpstreamCode:    upstreamCode,
						}
						bill.ModelBuckets[modelKey] = bucket
					}
					bucket.ListCostCNY += listCost
					bucket.RealCostCNY += realCost
					bucket.CashPayCNY += cashPay
					bucket.VoucherPayCNY += voucherPay

					var discPtr *float64
					discKey := "na"
					if discVal := parseBillFloat(comp.Discount); discVal > 0 {
						d := roundMoney4(discVal)
						discPtr = &d
						discKey = fmt.Sprintf("%.4f", d)
					} else if listCost > 0.0001 && realCost >= 0 {
						d := roundMoney4(realCost / listCost)
						discPtr = &d
						discKey = fmt.Sprintf("%.4f", d)
					}
					subKey := fmt.Sprintf("%s|%s|%s", subLabel, comp.ItemCodeName, discKey)
					if subAgg[modelKey] == nil {
						subAgg[modelKey] = map[string]*TencentBillSubItem{}
					}
					sub, ok := subAgg[modelKey][subKey]
					if !ok {
						sub = &TencentBillSubItem{
							Label:        subLabel,
							ResourceID:   sanitizeBillResourceID(row.ResourceId),
							ItemCodeName: comp.ItemCodeName,
							Discount:     discPtr,
						}
						subAgg[modelKey][subKey] = sub
					}
					sub.ListCostCNY += listCost
					sub.RealCostCNY += realCost
					sub.CashPayCNY += cashPay
					sub.VoucherPayCNY += voucherPay
					sub.RowCount++
				}
			}
			offset += len(rows)
			if detailResp.Response.Context != "" {
				pageContext = detailResp.Response.Context
			}
			// Do not rely on Tencent's 24h-cached Total field (which lags mid-month);
			// paginate until a page returns fewer rows than Limit.
			if len(rows) < tencentBillingDetailPageSize {
				break
			}
			if page == tencentBillingMaxPagesPerCode-1 {
				bill.DetailPartial = true
			}
		}
	}

	for key, bucket := range bill.ModelBuckets {
		if bucket.ListCostCNY > 0.0001 {
			d := roundMoney4(bucket.RealCostCNY / bucket.ListCostCNY)
			bucket.WeightedDiscount = &d
		}
		subs := make([]TencentBillSubItem, 0, len(subAgg[key]))
		var discWeightedSum, discCostSum float64
		for _, sub := range subAgg[key] {
			if sub.Discount != nil && sub.RealCostCNY > 0.0001 {
				discWeightedSum += (*sub.Discount) * sub.RealCostCNY
				discCostSum += sub.RealCostCNY
			}
			sub.ListCostCNY = roundMoney2(sub.ListCostCNY)
			sub.RealCostCNY = roundMoney2(sub.RealCostCNY)
			sub.CashPayCNY = roundMoney2(sub.CashPayCNY)
			sub.VoucherPayCNY = roundMoney2(sub.VoucherPayCNY)
			subs = append(subs, *sub)
		}
		if bucket.WeightedDiscount == nil && discCostSum > 0.0001 {
			d := roundMoney4(discWeightedSum / discCostSum)
			bucket.WeightedDiscount = &d
		}
		bucket.SubItems = subs
	}
	return bill, nil
}

func callTencentBillingAction(
	ctx context.Context,
	endpoint, host, sid, sk, action string,
	payload map[string]any,
) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	auth, ts := tencenttc3.Sign(sid, sk, tencentBillingService, action, host, body, time.Now())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Host = host
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", tencenttc3.ContentTypeJSON)
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Timestamp", ts)
	req.Header.Set("X-TC-Version", tencentBillingVersion)

	resp, err := tencentBillingHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tencent billing %s request failed: %w", action, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fmt.Errorf("tencent billing %s returned HTTP %d", action, resp.StatusCode)
	}
	return raw, nil
}

// tencentVODCodeToModel is the single source of truth mapping Tencent Cloud VOD
// ResourceId codes (e.g. "<appid>_aigc_video_vega15pro_480_daily") to canonical
// BeefTV model keys. Both ClassifyTencentBillRow and CanonicalTencentModelKey use it.
var tencentVODCodeToModel = map[string]string{
	"vega15pro":        "seedance-2.5",
	"vega15flash":      "seedance-2.5-flash",
	"sv25flash":        "seedance-2.5-flash",
	"vega15lite":       "wand-vega-video-1.5-lite",
	"vega1pro":         "seedance-2.0",
	"vega1lite":        "minimax-h3",
	"wan3":             "wan3.0-video",
	"ogimage25":        "gpt-image-2.5",
	"ogimage26":        "gpt-image-2.6",
	"ogimage2":         "gpt-image-2",
	"mjv82":            "midjourney-v8.2",
	"minimax26":        "minimax-music-v2.6",
	"murekav8":         "mureka-music-v8",
	"vegavl1flash":     "wand-vega-vl-1.0-flash",
	"vegavl1pro":       "wand-vega-vl-1.0-pro",
	"vegavl1lite":      "wand-vega-vl-1.0-lite",
	"kling40":          "kling-4.0",
	"kling4":           "kling-4.0",
	"kling4.0":         "kling-4.0",
	"kling40flash":     "kling-4.0-flash",
	"kling4flash":      "kling-4.0-flash",
	"kling4.0-flash":   "kling-4.0-flash",
	"kling45preview":   "kling-4.5-preview",
	"kling4.5-preview": "kling-4.5-preview",
	"kling45":          "kling-4.5-preview",
	"kling4.5":         "kling-4.5-preview",
	"pixversev7":       "pixverse-v7",
	"pixverse7":        "pixverse-v7",
	"pixverse-v7":      "pixverse-v7",
}

// ClassifyTencentBillRow maps a Tencent Cloud DescribeBillDetail row into a
// canonical BeefTV model key, upstream code, and human-readable sub-item label.
func ClassifyTencentBillRow(businessCode, resourceID, priceInfo, itemCodeName string) (modelKey, upstreamCode, subLabel string) {
	rid := strings.TrimSpace(resourceID)
	pinfo := strings.TrimSpace(priceInfo)
	item := strings.TrimSpace(itemCodeName)

	switch businessCode {
	case "p_vod":
		// ResourceId format: "<appid>_aigc_<media>_<modelCode>_<variant...>_daily"
		parts := strings.Split(rid, "_")
		aigcIdx := -1
		for idx, p := range parts {
			if p == "aigc" {
				aigcIdx = idx
				break
			}
		}
		if aigcIdx >= 0 && len(parts) > aigcIdx+2 {
			code := strings.ToLower(parts[aigcIdx+2])
			tail := ""
			if len(parts) > aigcIdx+3 {
				rest := parts[aigcIdx+3:]
				if len(rest) > 0 && strings.EqualFold(rest[len(rest)-1], "daily") {
					rest = rest[:len(rest)-1]
				}
				tail = strings.Join(rest, "_")
			}
			label := code
			if tail != "" {
				label = code + " · " + tail
			}
			if mapped, ok := tencentVODCodeToModel[code]; ok {
				media := strings.ToLower(parts[aigcIdx+1])
				if media == "image" && constant.IsKlingV4VideoModel(mapped) {
					if mapped == constant.KlingV4VideoModel {
						return constant.KlingImage40Model, code, label
					}
					return "vod:image:" + code, code, label
				}
				return mapped, code, label
			}
			return "vod:" + code, code, label
		}
		fallback := item
		if fallback == "" {
			fallback = "vod_other"
		}
		return "vod:" + strings.ToLower(fallback), fallback, fallback

	case "p_vts":
		label := pinfo
		if label == "" {
			label = item
		}
		switch {
		case strings.Contains(pinfo, "智能擦除-至尊版"):
			return "video-subtitle-erase-mega", "智能擦除-至尊版", label
		case strings.Contains(pinfo, "去字幕"):
			return "video-subtitle-erase", "去字幕", label
		case strings.Contains(pinfo, "去水印"):
			return "video-watermark-erase", "去水印", label
		case strings.Contains(pinfo, "隐私保护"):
			return "video-privacy-protect", "隐私保护处理", label
		case strings.Contains(pinfo, "OCR"):
			return "mps-ocr-subtitle", "OCR提取字幕", label
		case strings.Contains(pinfo, "视频增强") || strings.Contains(item, "视频增强") || strings.Contains(item, "极速高清"):
			return "tencent-video-enhance", "视频增强", label
		default:
			if item == "" {
				item = "mps_other"
			}
			return "mps:" + item, item, label
		}

	case "p_maas":
		lowerRID := strings.ToLower(rid)
		label := pinfo
		if label == "" {
			label = rid
		}
		if label == "" {
			label = item
		}
		switch lowerRID {
		case "custom-model-sa-1.0":
			return "seed-audio-1.0", lowerRID, label
		case "":
			if item == "" {
				item = "maas_other"
			}
			return "maas:" + item, item, label
		default:
			return lowerRID, lowerRID, label
		}
	default:
		fallback := item
		if fallback == "" {
			fallback = businessCode
		}
		return businessCode + ":" + fallback, fallback, fallback
	}
}

// sanitizeBillResourceID strips leading numeric account/subapp prefixes from
// VOD ResourceIds (e.g. "<appid>_aigc_..." -> "aigc_...") before returning to UI.
func sanitizeBillResourceID(rid string) string {
	rid = strings.TrimSpace(rid)
	if idx := strings.Index(rid, "_aigc_"); idx > 0 {
		return rid[idx+1:]
	}
	return rid
}

func parseBillFloat(value string) float64 {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return 0
	}
	return parsed
}

func roundMoney2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func roundMoney4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}
