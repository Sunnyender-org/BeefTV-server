package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencenttc3"
)

const (
	defaultBytePlusBillingEndpoint = "https://open.byteplusapi.com"
	defaultBytePlusBillingRegion   = "ap-singapore-1"
	bytePlusBillingService         = "billing"
	bytePlusBillingVersion         = "2022-01-01"
	bytePlusBillingCacheTTL        = 15 * time.Minute
	bytePlusBillingMaxCachedMonths = 12
	bytePlusBillingPageSize        = 100
	bytePlusBillingMaxPages        = 30
)

var (
	// ErrBytePlusBillingUnconfigured indicates no BytePlus billing IAM AKSK is configured.
	ErrBytePlusBillingUnconfigured = errors.New("byteplus billing credentials not configured")

	bytePlusBillingCache = newMonthBillCache(bytePlusBillingCacheTTL, bytePlusBillingMaxCachedMonths)
)

// ResetBytePlusBillingCache clears cached BytePlus monthly billing snapshots (for tests).
func ResetBytePlusBillingCache() {
	bytePlusBillingCache.Reset()
}

func resolveBytePlusBillingCredentials() (string, string, error) {
	if !hasAnyBillingEnv("BYTEPLUS_BILLING_ACCESS_KEY", "BYTEPLUS_BILLING_ACCESS_KEY_FILE", "BYTEPLUS_BILLING_SECRET_KEY", "BYTEPLUS_BILLING_SECRET_KEY_FILE") {
		return "", "", ErrBytePlusBillingUnconfigured
	}
	ak, err := common.ReadRestrictedSingleLineSecretFile("BYTEPLUS_BILLING_ACCESS_KEY", "BYTEPLUS_BILLING_ACCESS_KEY_FILE")
	if err != nil {
		return "", "", fmt.Errorf("read BYTEPLUS_BILLING_ACCESS_KEY failed: %w", err)
	}
	sk, err := common.ReadRestrictedSingleLineSecretFile("BYTEPLUS_BILLING_SECRET_KEY", "BYTEPLUS_BILLING_SECRET_KEY_FILE")
	if err != nil {
		return "", "", fmt.Errorf("read BYTEPLUS_BILLING_SECRET_KEY failed: %w", err)
	}
	if ak == "" || sk == "" {
		return "", "", errors.New("incomplete BYTEPLUS_BILLING key pair")
	}
	return ak, sk, nil
}

func isLoopbackBillingHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func resolveBytePlusBillingEndpoint() (endpoint, host, region string, isLoopback bool, err error) {
	raw := strings.TrimSpace(os.Getenv("BYTEPLUS_BILLING_ENDPOINT"))
	if raw == "" {
		raw = defaultBytePlusBillingEndpoint
	}
	parsed, err := tencenttc3.ValidateOrigin(raw)
	if err != nil {
		return "", "", "", false, fmt.Errorf("invalid BYTEPLUS_BILLING_ENDPOINT: %w", err)
	}
	hostname := strings.ToLower(parsed.Hostname())
	loopback := isLoopbackBillingHost(hostname)
	if parsed.Scheme == "https" && !loopback && hostname != "open.byteplusapi.com" && hostname != "billing.byteplusapi.com" {
		return "", "", "", false, errors.New("unsupported byteplus billing host")
	}
	region = strings.TrimSpace(os.Getenv("BYTEPLUS_BILLING_REGION"))
	if region == "" {
		region = defaultBytePlusBillingRegion
	}
	return strings.TrimRight(parsed.String(), "/"), strings.ToLower(parsed.Host), region, loopback, nil
}

func bytePlusBillingHTTPClient(isLoopback bool) *http.Client {
	if isLoopback {
		return &http.Client{Timeout: 25 * time.Second}
	}
	return common.OverseasControlHTTPClient(25 * time.Second)
}

// FetchBytePlusMonthBill retrieves a monthly BytePlus billing snapshot via
// ListBillOverviewByProd and ListBillDetail (GroupTerm=0, GroupPeriod=0),
// normalizing USD figures to CNY using the business FX rate while preserving
// original USD amounts. Results are cached for 15 minutes with singleflight.
func FetchBytePlusMonthBill(ctx context.Context, month string, forceRefresh bool) (TencentMonthBill, error) {
	month = strings.TrimSpace(month)
	if _, _, err := parseBillingMonthBounds(month); err != nil {
		return TencentMonthBill{}, err
	}
	ak, sk, err := resolveBytePlusBillingCredentials()
	if err != nil {
		return TencentMonthBill{}, err
	}
	endpoint, host, region, isLoopback, err := resolveBytePlusBillingEndpoint()
	if err != nil {
		return TencentMonthBill{}, err
	}

	return bytePlusBillingCache.GetOrFetch(ctx, month, forceRefresh, func(fetchCtx context.Context) (TencentMonthBill, error) {
		return fetchBytePlusMonthBillUncached(fetchCtx, endpoint, host, region, isLoopback, ak, sk, month)
	})
}

// bytePlusProductMeta is the single source of truth classifying BytePlus billing
// products into pay-as-you-go API product lines vs fixed infrastructure/subscriptions.
func bytePlusProductMeta(product, productZh string) (isAPI bool, lineCode, lineName string) {
	p := strings.TrimSpace(product)
	switch p {
	case "ModelArk_video_generation":
		return true, "bp_video", "ModelArk 视频"
	case "Smart_Drawing_T2I":
		return true, "bp_image", "Seedream 生图"
	case "ModelArk_open_source_llm":
		return true, "bp_llm", "ModelArk LLM"
	}
	lower := strings.ToLower(p)
	if strings.HasPrefix(lower, "modelark_") &&
		!strings.Contains(lower, "subscription") &&
		!strings.Contains(lower, "gateway") &&
		!strings.Contains(lower, "package") {
		if label := strings.TrimSpace(productZh); label != "" {
			return true, "bp_" + lower, label
		}
		return true, "bp_other", "BytePlus 其他 API"
	}
	return false, "bp_infra", strings.TrimSpace(productZh)
}

func isBytePlusAPIProduct(product string) bool {
	isAPI, _, _ := bytePlusProductMeta(product, "")
	return isAPI
}

func canonicalBytePlusModelKey(raw string) (key, label, lineCode, lineName string, known bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "bp:")
	if s == "" {
		return "", "", "bp_other", "BytePlus 其他 API", false
	}
	norm := strings.NewReplacer(" ", "-", "_", "-").Replace(s)
	for strings.Contains(norm, "--") {
		norm = strings.ReplaceAll(norm, "--", "-")
	}

	switch {
	case strings.Contains(norm, "seedance-2.5-flash") || strings.Contains(norm, "seedance-2-5-flash"):
		return "seedance-2.5-flash", "seedance-2.5-flash", "bp_video", "ModelArk 视频", true
	case strings.Contains(norm, "seedance-2.5") || strings.Contains(norm, "seedance-2-5"):
		return "seedance-2.5", "seedance-2.5", "bp_video", "ModelArk 视频", true
	case strings.Contains(norm, "seedance-2.0-fast") || strings.Contains(norm, "seedance-2-0-fast"):
		return "seedance-2.0-fast", "seedance-2.0-fast", "bp_video", "ModelArk 视频", true
	case strings.Contains(norm, "seedance-2.0-mini") || strings.Contains(norm, "seedance-2-0-mini"):
		return "seedance-2.0-mini", "seedance-2.0-mini", "bp_video", "ModelArk 视频", true
	case strings.Contains(norm, "seedance-2.0") || strings.Contains(norm, "seedance-2-0"):
		return "seedance-2.0", "seedance-2.0", "bp_video", "ModelArk 视频", true
	case strings.Contains(norm, "seedance-1.5-pro") || strings.Contains(norm, "seedance-1-5-pro"):
		return "seedance-1.5-pro", "seedance-1.5-pro", "bp_video", "ModelArk 视频", true
	case strings.Contains(norm, "seedream-5.5") || strings.Contains(norm, "seedream-5-5"):
		return "seedream-5.5", "Seedream 5.5", "bp_image", "Seedream 生图", true
	case strings.Contains(norm, "seedream-5.0-pro") || strings.Contains(norm, "seedream-5-0-pro"):
		return "seedream-5.0-pro", "Seedream 5.0 Pro", "bp_image", "Seedream 生图", true
	case strings.Contains(norm, "seedream-5.0-flash") || strings.Contains(norm, "seedream-5-0-flash"):
		return "seedream-5.0-flash", "Seedream 5.0 Flash", "bp_image", "Seedream 生图", true
	case strings.Contains(norm, "seedream-5.0-lite") || strings.Contains(norm, "seedream-5-0-lite") || strings.Contains(norm, "seedream-5-0-260128"):
		return "seedream-5.0-lite", "Seedream 5.0 Lite", "bp_image", "Seedream 生图", true
	case strings.Contains(norm, "deepseek-v4.1-flash") || strings.Contains(norm, "deepseek-v4-1-flash"):
		return "deepseek-v4.1-flash", "deepseek-v4.1-flash", "bp_llm", "ModelArk LLM", true
	case strings.Contains(norm, "deepseek-v4-pro") || strings.Contains(norm, "deepseek-v4.0-pro"):
		return "deepseek-v4-pro", "deepseek-v4-pro", "bp_llm", "ModelArk LLM", true
	case strings.Contains(norm, "glm-5.3-flash") || strings.Contains(norm, "glm-5-3-flash"):
		return "glm-5.3-flash", "glm-5.3-flash", "bp_llm", "ModelArk LLM", true
	case strings.Contains(norm, "seed-audio-1.5") || strings.Contains(norm, "seed-audio-1-5"):
		return "seed-audio-1.5", "Seed Audio 1.5", "bp_audio", "Seed Audio 音频", true
	default:
		return norm, strings.TrimSpace(raw), "bp_other", "BytePlus 其他 API", false
	}
}

// CanonicalBytePlusModelKey maps BytePlus billing ConfigName, Feishu contract
// names, and BeefTV model names (including portrait / audio sub-variants) onto
// one canonical reconciliation key.
func CanonicalBytePlusModelKey(raw string) (key, label, lineCode, lineName string) {
	key, label, lineCode, lineName, _ = canonicalBytePlusModelKey(raw)
	return key, label, lineCode, lineName
}

// ClassifyBytePlusBillRow maps one ListBillDetail row to a canonical model key,
// upstream display code, and sub-item label. Known model families in ConfigName
// take priority, then Element, preventing generic ConfigName values from
// collapsing distinct billable elements into a single key.
func ClassifyBytePlusBillRow(product, productZh, configName, element string) (modelKey, upstreamCode, subLabel string) {
	cfg := strings.TrimSpace(configName)
	elem := strings.TrimSpace(element)

	if cfg != "" {
		if key, _, _, _, known := canonicalBytePlusModelKey(cfg); known {
			if elem == "" {
				elem = cfg
			}
			return key, cfg, elem
		}
	}
	if elem != "" {
		if key, _, _, _, known := canonicalBytePlusModelKey(elem); known {
			return key, elem, elem
		}
	}
	if cfg != "" && elem != "" && !strings.EqualFold(cfg, elem) {
		key, _, _, _, _ := canonicalBytePlusModelKey(cfg + "-" + elem)
		return key, cfg + " / " + elem, elem
	}
	if cfg != "" {
		key, _, _, _, _ := canonicalBytePlusModelKey(cfg)
		return key, cfg, cfg
	}
	if elem != "" {
		key, _, _, _, _ := canonicalBytePlusModelKey(elem)
		return key, elem, elem
	}
	fallback := strings.ToLower(strings.TrimSpace(product))
	if fallback == "" {
		fallback = "unknown"
	}
	label := strings.TrimSpace(productZh)
	if label == "" {
		label = fallback
	}
	return "bp:" + fallback, label, label
}

func normalizeBytePlusRowCurrency(rawCurrency string, fx float64) (cnyFactor float64, isUSD bool, err error) {
	ccy := strings.ToUpper(strings.TrimSpace(rawCurrency))
	switch ccy {
	case "", "USD":
		return fx, true, nil
	case "CNY", "RMB":
		return 1.0, false, nil
	default:
		return 0, false, fmt.Errorf("unsupported byteplus billing currency: %s", ccy)
	}
}

func isBytePlusMonthSettled(month string, now time.Time) bool {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	localNow := now.In(loc)
	currentMonth := localNow.Format("2006-01")
	if month >= currentMonth {
		return false
	}
	prevMonth := time.Date(localNow.Year(), localNow.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, -1, 0).Format("2006-01")
	if month == prevMonth && localNow.Day() <= 2 {
		return false
	}
	return true
}

func formatBytePlusSubItemDesc(totalCount float64, hasCount bool, unit, price string) string {
	price = strings.TrimSpace(price)
	if !hasCount || price == "" {
		return ""
	}
	countStr := strconv.FormatFloat(roundMoney4(totalCount), 'f', -1, 64)
	unit = strings.TrimSpace(unit)
	if unit != "" {
		return fmt.Sprintf("%s %s × $%s", countStr, unit, price)
	}
	return fmt.Sprintf("%s × $%s", countStr, price)
}

func fetchBytePlusMonthBillUncached(
	ctx context.Context,
	endpoint, host, region string,
	isLoopback bool,
	ak, sk, month string,
) (TencentMonthBill, error) {
	fx := model.BusinessUSDExchangeRate()
	if fx <= 0 || math.IsNaN(fx) || math.IsInf(fx, 0) {
		fx = 7.0
	}

	bill := TencentMonthBill{
		Month:        month,
		Currency:     "USD",
		ExchangeRate: fx,
		Ready:        isBytePlusMonthSettled(month, time.Now()),
		FetchedAt:    time.Now().Unix(),
		ModelBuckets: map[string]*TencentBillModelBucket{},
	}

	// 1. Fetch product-level overview (paginated) and aggregate by Product so
	// multiple BillingMode/credit rows for one product never duplicate row keys.
	type prodAgg struct {
		code       string
		name       string
		listUSD    float64
		realUSD    float64
		cashUSD    float64
		voucherUSD float64
		listCNY    float64
		realCNY    float64
		cashCNY    float64
		voucherCNY float64
	}
	prodOrder := make([]string, 0)
	prodMap := map[string]*prodAgg{}
	var (
		totalListUSD    float64
		totalRealUSD    float64
		totalCashUSD    float64
		totalVoucherUSD float64
		totalListCNY    float64
		totalRealCNY    float64
		totalCashCNY    float64
		totalVoucherCNY float64
	)
	for page := 0; page < bytePlusBillingMaxPages; page++ {
		raw, err := callBytePlusBillingAction(ctx, endpoint, host, region, isLoopback, ak, sk, "ListBillOverviewByProd", map[string]any{
			"BillPeriod": month,
			"Limit":      bytePlusBillingPageSize,
			"Offset":     page * bytePlusBillingPageSize,
		})
		if err != nil {
			return TencentMonthBill{}, fmt.Errorf("ListBillOverviewByProd: %w", err)
		}
		var resp struct {
			Result struct {
				Total int `json:"Total"`
				List  []struct {
					Product            string `json:"Product"`
					ProductZh          string `json:"ProductZh"`
					BillingMode        string `json:"BillingMode"`
					Currency           string `json:"Currency"`
					OriginalBillAmount string `json:"OriginalBillAmount"`
					DiscountBillAmount string `json:"DiscountBillAmount"`
					CouponAmount       string `json:"CouponAmount"`
					PayableAmount      string `json:"PayableAmount"`
					PosttaxAmount      string `json:"PosttaxAmount"`
				} `json:"List"`
			} `json:"Result"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return TencentMonthBill{}, fmt.Errorf("decode ListBillOverviewByProd: %w", err)
		}
		for _, item := range resp.Result.List {
			factor, isUSD, err := normalizeBytePlusRowCurrency(item.Currency, fx)
			if err != nil {
				return TencentMonthBill{}, err
			}
			origAmt := parseBillFloat(item.OriginalBillAmount)
			discAmt := parseBillFloat(item.DiscountBillAmount)
			couponAmt := parseBillFloat(item.CouponAmount)
			payAmt := parseBillFloat(item.PosttaxAmount)
			if payAmt == 0 && parseBillFloat(item.PayableAmount) != 0 {
				payAmt = parseBillFloat(item.PayableAmount)
			}

			origCNY := origAmt * factor
			discCNY := discAmt * factor
			couponCNY := couponAmt * factor
			payCNY := payAmt * factor

			totalListCNY += origCNY
			totalRealCNY += discCNY
			totalCashCNY += payCNY
			totalVoucherCNY += couponCNY
			if isUSD {
				totalListUSD += origAmt
				totalRealUSD += discAmt
				totalCashUSD += payAmt
				totalVoucherUSD += couponAmt
			}

			code := strings.TrimSpace(item.Product)
			if code == "" {
				code = "unknown"
			}
			agg, exists := prodMap[code]
			if !exists {
				name := strings.TrimSpace(item.ProductZh)
				if name == "" {
					name = code
				}
				agg = &prodAgg{code: code, name: name}
				prodMap[code] = agg
				prodOrder = append(prodOrder, code)
			} else if agg.name == agg.code && strings.TrimSpace(item.ProductZh) != "" {
				agg.name = strings.TrimSpace(item.ProductZh)
			}
			agg.listCNY += origCNY
			agg.realCNY += discCNY
			agg.cashCNY += payCNY
			agg.voucherCNY += couponCNY
			if isUSD {
				agg.listUSD += origAmt
				agg.realUSD += discAmt
				agg.cashUSD += payAmt
				agg.voucherUSD += couponAmt
			}
		}
		if len(resp.Result.List) < bytePlusBillingPageSize {
			break
		}
		if page == bytePlusBillingMaxPages-1 {
			bill.DetailPartial = true
		}
	}

	for _, code := range prodOrder {
		agg := prodMap[code]
		if math.Abs(agg.listCNY) < 0.001 && math.Abs(agg.realCNY) < 0.001 && math.Abs(agg.cashCNY) < 0.001 && math.Abs(agg.voucherCNY) < 0.001 {
			continue
		}
		bill.Products = append(bill.Products, TencentBillProductSummary{
			BusinessCode:     agg.code,
			BusinessCodeName: agg.name,
			ListCostUSD:      roundMoney4(agg.listUSD),
			RealCostUSD:      roundMoney4(agg.realUSD),
			CashPayUSD:       roundMoney4(agg.cashUSD),
			VoucherPayUSD:    roundMoney4(agg.voucherUSD),
			ListCostCNY:      roundMoney2(agg.listCNY),
			RealCostCNY:      roundMoney2(agg.realCNY),
			CashPayCNY:       roundMoney2(agg.cashCNY),
			VoucherPayCNY:    roundMoney2(agg.voucherCNY),
		})
	}

	bill.SummaryTotal = TencentBillProductSummary{
		BusinessCode:     "total",
		BusinessCodeName: "BytePlus 账单合计",
		ListCostUSD:      roundMoney4(totalListUSD),
		RealCostUSD:      roundMoney4(totalRealUSD),
		CashPayUSD:       roundMoney4(totalCashUSD),
		VoucherPayUSD:    roundMoney4(totalVoucherUSD),
		ListCostCNY:      roundMoney2(totalListCNY),
		RealCostCNY:      roundMoney2(totalRealCNY),
		CashPayCNY:       roundMoney2(totalCashCNY),
		VoucherPayCNY:    roundMoney2(totalVoucherCNY),
	}

	// 2. Fetch itemized monthly detail rows (GroupTerm=0 billable item, GroupPeriod=0 monthly).
	// Group sub-items by (label, resourceID, discKey, unit, price) so mixed-discount
	// transitions stay separated for accurate component-level contract audits.
	type subKey struct {
		label      string
		resourceID string
		discKey    string
		unit       string
		price      string
	}
	type subAcc struct {
		item       TencentBillSubItem
		totalCount float64
		hasCount   bool
		unit       string
		price      string
	}
	subMaps := map[string]map[subKey]*subAcc{}

	for page := 0; page < bytePlusBillingMaxPages; page++ {
		raw, err := callBytePlusBillingAction(ctx, endpoint, host, region, isLoopback, ak, sk, "ListBillDetail", map[string]any{
			"BillPeriod":  month,
			"Limit":       bytePlusBillingPageSize,
			"Offset":      page * bytePlusBillingPageSize,
			"GroupTerm":   0,
			"GroupPeriod": 0,
			"IgnoreZero":  1,
		})
		if err != nil {
			return TencentMonthBill{}, fmt.Errorf("ListBillDetail: %w", err)
		}
		var resp struct {
			Result struct {
				Total int `json:"Total"`
				List  []struct {
					Product            string `json:"Product"`
					ProductZh          string `json:"ProductZh"`
					Currency           string `json:"Currency"`
					Element            string `json:"Element"`
					ConfigName         string `json:"ConfigName"`
					Unit               string `json:"Unit"`
					Count              string `json:"Count"`
					Price              string `json:"Price"`
					OriginalBillAmount string `json:"OriginalBillAmount"`
					DiscountBillAmount string `json:"DiscountBillAmount"`
					CouponAmount       string `json:"CouponAmount"`
					PayableAmount      string `json:"PayableAmount"`
					PosttaxAmount      string `json:"PosttaxAmount"`
				} `json:"List"`
			} `json:"Result"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return TencentMonthBill{}, fmt.Errorf("decode ListBillDetail: %w", err)
		}

		for _, row := range resp.Result.List {
			isAPI, lineCode, lineName := bytePlusProductMeta(row.Product, row.ProductZh)
			if !isAPI {
				continue
			}
			factor, isUSD, err := normalizeBytePlusRowCurrency(row.Currency, fx)
			if err != nil {
				return TencentMonthBill{}, err
			}
			origAmt := parseBillFloat(row.OriginalBillAmount)
			discAmt := parseBillFloat(row.DiscountBillAmount)
			couponAmt := parseBillFloat(row.CouponAmount)
			payAmt := parseBillFloat(row.PosttaxAmount)
			if payAmt == 0 && parseBillFloat(row.PayableAmount) != 0 {
				payAmt = parseBillFloat(row.PayableAmount)
			}
			if math.Abs(origAmt) < 0.00001 && math.Abs(discAmt) < 0.00001 && math.Abs(payAmt) < 0.00001 {
				continue
			}

			origCNY := origAmt * factor
			discCNY := discAmt * factor
			couponCNY := couponAmt * factor
			payCNY := payAmt * factor

			modelKey, upstreamCode, subLabel := ClassifyBytePlusBillRow(row.Product, row.ProductZh, row.ConfigName, row.Element)

			bucket, ok := bill.ModelBuckets[modelKey]
			if !ok {
				bucket = &TencentBillModelBucket{
					ModelKey:        modelKey,
					ProductLine:     lineCode,
					ProductLineName: lineName,
					UpstreamCode:    upstreamCode,
				}
				bill.ModelBuckets[modelKey] = bucket
				subMaps[modelKey] = map[subKey]*subAcc{}
			}
			if bucket.UpstreamCode == "" && upstreamCode != "" {
				bucket.UpstreamCode = upstreamCode
			}
			if isUSD {
				bucket.ListCostUSD += origAmt
				bucket.RealCostUSD += discAmt
				bucket.CashPayUSD += payAmt
				bucket.VoucherPayUSD += couponAmt
			}
			bucket.ListCostCNY += origCNY
			bucket.RealCostCNY += discCNY
			bucket.CashPayCNY += payCNY
			bucket.VoucherPayCNY += couponCNY

			discKey := "na"
			if origAmt > 0.0001 {
				discKey = fmt.Sprintf("%.4f", roundMoney4(discAmt/origAmt))
			}
			cfgTrim := strings.TrimSpace(row.ConfigName)
			unitTrim := strings.TrimSpace(row.Unit)
			priceTrim := strings.TrimSpace(row.Price)
			skKey := subKey{
				label:      subLabel,
				resourceID: cfgTrim,
				discKey:    discKey,
				unit:       unitTrim,
				price:      priceTrim,
			}
			acc, exists := subMaps[modelKey][skKey]
			if !exists {
				acc = &subAcc{
					item: TencentBillSubItem{
						Label:      subLabel,
						ResourceID: cfgTrim,
					},
					unit:  unitTrim,
					price: priceTrim,
				}
				subMaps[modelKey][skKey] = acc
			}
			if cntTrim := strings.TrimSpace(row.Count); cntTrim != "" {
				if cntVal, parseErr := strconv.ParseFloat(cntTrim, 64); parseErr == nil && !math.IsNaN(cntVal) && !math.IsInf(cntVal, 0) {
					acc.totalCount += cntVal
					acc.hasCount = true
				}
			}
			if isUSD {
				acc.item.ListCostUSD += origAmt
				acc.item.RealCostUSD += discAmt
			}
			acc.item.ListCostCNY += origCNY
			acc.item.RealCostCNY += discCNY
			acc.item.CashPayCNY += payCNY
			acc.item.VoucherPayCNY += couponCNY
			acc.item.RowCount++
		}

		if len(resp.Result.List) < bytePlusBillingPageSize {
			break
		}
		if page == bytePlusBillingMaxPages-1 {
			bill.DetailPartial = true
		}
	}

	// Finalize bucket weighted discounts and rounded sub-items.
	for modelKey, bucket := range bill.ModelBuckets {
		if bucket.ListCostCNY > 0.0001 {
			d := roundMoney4(bucket.RealCostCNY / bucket.ListCostCNY)
			bucket.WeightedDiscount = &d
		}
		bucket.ListCostUSD = roundMoney4(bucket.ListCostUSD)
		bucket.RealCostUSD = roundMoney4(bucket.RealCostUSD)
		bucket.CashPayUSD = roundMoney4(bucket.CashPayUSD)
		bucket.VoucherPayUSD = roundMoney4(bucket.VoucherPayUSD)
		bucket.ListCostCNY = roundMoney2(bucket.ListCostCNY)
		bucket.RealCostCNY = roundMoney2(bucket.RealCostCNY)
		bucket.CashPayCNY = roundMoney2(bucket.CashPayCNY)
		bucket.VoucherPayCNY = roundMoney2(bucket.VoucherPayCNY)

		for _, acc := range subMaps[modelKey] {
			sub := acc.item
			if sub.ListCostCNY > 0.0001 {
				d := roundMoney4(sub.RealCostCNY / sub.ListCostCNY)
				sub.Discount = &d
			}
			sub.ItemCodeName = formatBytePlusSubItemDesc(acc.totalCount, acc.hasCount, acc.unit, acc.price)
			sub.ListCostUSD = roundMoney4(sub.ListCostUSD)
			sub.RealCostUSD = roundMoney4(sub.RealCostUSD)
			sub.ListCostCNY = roundMoney2(sub.ListCostCNY)
			sub.RealCostCNY = roundMoney2(sub.RealCostCNY)
			sub.CashPayCNY = roundMoney2(sub.CashPayCNY)
			sub.VoucherPayCNY = roundMoney2(sub.VoucherPayCNY)
			bucket.SubItems = append(bucket.SubItems, sub)
		}
	}

	return bill, nil
}

func bytePlusHMACSHA256(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))
	return mac.Sum(nil)
}

func buildBytePlusV4Signature(
	now time.Time,
	host, region, service, query, ak, sk string,
	bodyBytes []byte,
) (xDate, xContentSHA256, authHeader string) {
	utcNow := now.UTC()
	xDate = utcNow.Format("20060102T150405Z")
	shortDate := utcNow.Format("20060102")
	lowerHost := strings.ToLower(strings.TrimSpace(host))

	bodyHashBytes := sha256.Sum256(bodyBytes)
	xContentSHA256 = hex.EncodeToString(bodyHashBytes[:])
	contentType := "application/json"

	canonicalHeaders := fmt.Sprintf(
		"content-type:%s\nhost:%s\nx-content-sha256:%s\nx-date:%s\n",
		contentType, lowerHost, xContentSHA256, xDate,
	)
	signedHeaders := "content-type;host;x-content-sha256;x-date"
	canonicalRequest := strings.Join([]string{
		http.MethodPost,
		"/",
		query,
		canonicalHeaders,
		signedHeaders,
		xContentSHA256,
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalRequest))
	scope := fmt.Sprintf("%s/%s/%s/request", shortDate, region, service)
	stringToSign := strings.Join([]string{
		"HMAC-SHA256",
		xDate,
		scope,
		hex.EncodeToString(crHash[:]),
	}, "\n")

	kDate := bytePlusHMACSHA256([]byte(sk), shortDate)
	kRegion := bytePlusHMACSHA256(kDate, region)
	kService := bytePlusHMACSHA256(kRegion, service)
	kSigning := bytePlusHMACSHA256(kService, "request")
	signature := hex.EncodeToString(bytePlusHMACSHA256(kSigning, stringToSign))

	authHeader = fmt.Sprintf(
		"HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		ak, scope, signedHeaders, signature,
	)
	return xDate, xContentSHA256, authHeader
}

func callBytePlusBillingAction(
	ctx context.Context,
	endpoint, host, region string,
	isLoopback bool,
	ak, sk, action string,
	payload map[string]any,
) ([]byte, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	query := fmt.Sprintf("Action=%s&Version=%s", url.QueryEscape(action), url.QueryEscape(bytePlusBillingVersion))
	xDate, xContentSHA256, authHeader := buildBytePlusV4Signature(
		time.Now(), host, region, bytePlusBillingService, query, ak, sk, bodyBytes,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/?"+query, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Date", xDate)
	req.Header.Set("X-Content-Sha256", xContentSHA256)
	req.Header.Set("Authorization", authHeader)

	client := bytePlusBillingHTTPClient(isLoopback)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	var meta struct {
		ResponseMetadata struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"ResponseMetadata"`
	}
	if err := json.Unmarshal(raw, &meta); err == nil && meta.ResponseMetadata.Error != nil {
		return nil, fmt.Errorf("byteplus billing %s: %s", meta.ResponseMetadata.Error.Code, meta.ResponseMetadata.Error.Message)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("byteplus billing %s returned HTTP %d", action, resp.StatusCode)
	}
	return raw, nil
}
