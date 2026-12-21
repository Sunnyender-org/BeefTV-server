package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	upstreamMarginLowThreshold = 0.15
	upstreamDiscountTolerance  = 0.005
)

// UpstreamMarginBillStatus describes the live cloud billing read status.
type UpstreamMarginBillStatus struct {
	Configured    bool   `json:"configured"`
	Available     bool   `json:"available"`
	Ready         bool   `json:"ready"`
	ReadyLabel    string `json:"ready_label"`
	DetailPartial bool   `json:"detail_partial"`
	Error         string `json:"error,omitempty"`
}

// UpstreamMarginProviderStatus summarizes per-provider billing health in merged "all" view.
type UpstreamMarginProviderStatus struct {
	Provider     string                   `json:"provider"`
	ProviderName string                   `json:"provider_name"`
	BillCurrency string                   `json:"bill_currency"`
	NetCNY       float64                  `json:"net_cny"`
	RealCostCNY  float64                  `json:"real_cost_cny"`
	RealCostUSD  float64                  `json:"real_cost_usd,omitempty"`
	BillStatus   UpstreamMarginBillStatus `json:"bill_status"`
}

// UpstreamMarginAPISummary holds top-level API model margin metrics.
type UpstreamMarginAPISummary struct {
	Calls                 int64    `json:"calls"`
	GrossCNY              float64  `json:"gross_cny"`
	RefundCNY             float64  `json:"refund_cny"`
	NetCNY                float64  `json:"net_cny"`
	BilledNetCNY          float64  `json:"billed_net_cny,omitempty"`
	CustomerNetCNY        float64  `json:"customer_net_cny"`
	InternalNetCNY        float64  `json:"internal_net_cny"`
	ListCostCNY           float64  `json:"list_cost_cny"`
	RealCostCNY           float64  `json:"real_cost_cny"`
	BilledRealCostCNY     float64  `json:"billed_real_cost_cny,omitempty"`
	ContractAdjustmentCNY float64  `json:"contract_adjustment_cny,omitempty"`
	CashPayCNY            float64  `json:"cash_pay_cny"`
	VoucherPayCNY         float64  `json:"voucher_pay_cny"`
	ListCostUSD           float64  `json:"list_cost_usd,omitempty"`
	RealCostUSD           float64  `json:"real_cost_usd,omitempty"`
	BilledRealCostUSD     float64  `json:"billed_real_cost_usd,omitempty"`
	ContractAdjustmentUSD float64  `json:"contract_adjustment_usd,omitempty"`
	ContractSettledCount  int      `json:"contract_settled_count,omitempty"`
	CashPayUSD            float64  `json:"cash_pay_usd,omitempty"`
	VoucherPayUSD         float64  `json:"voucher_pay_usd,omitempty"`
	GrossProfitCNY        float64  `json:"gross_profit_cny"`
	GrossMarginRate       *float64 `json:"gross_margin_rate"`
	AnomalyCount          int      `json:"anomaly_count"`
	DiscountMismatchCount int      `json:"discount_mismatch_count"`
	NegativeMarginCount   int      `json:"negative_margin_count"`
}

// UpstreamMarginProductLine aggregates models by cloud product line.
type UpstreamMarginProductLine struct {
	Provider        string   `json:"provider,omitempty"`
	ProviderName    string   `json:"provider_name,omitempty"`
	Code            string   `json:"code"`
	Name            string   `json:"name"`
	ModelCount      int      `json:"model_count"`
	Calls           int64    `json:"calls"`
	NetCNY          float64  `json:"net_cny"`
	ListCostCNY     float64  `json:"list_cost_cny"`
	RealCostCNY     float64  `json:"real_cost_cny"`
	CashPayCNY      float64  `json:"cash_pay_cny"`
	VoucherPayCNY   float64  `json:"voucher_pay_cny"`
	RealCostUSD     float64  `json:"real_cost_usd,omitempty"`
	GrossProfitCNY  float64  `json:"gross_profit_cny"`
	GrossMarginRate *float64 `json:"gross_margin_rate"`
}

// UpstreamMarginModelRow is one model-level reconciliation row.
type UpstreamMarginModelRow struct {
	Provider              string               `json:"provider,omitempty"`
	ProviderName          string               `json:"provider_name,omitempty"`
	Key                   string               `json:"key"`
	Label                 string               `json:"label"`
	RawModels             []string             `json:"raw_models,omitempty"`
	ProductLine           string               `json:"product_line"`
	ProductLineName       string               `json:"product_line_name"`
	UpstreamCode          string               `json:"upstream_code,omitempty"`
	Calls                 int64                `json:"calls"`
	GrossCNY              float64              `json:"gross_cny"`
	RefundCNY             float64              `json:"refund_cny"`
	NetCNY                float64              `json:"net_cny"`
	CustomerNetCNY        float64              `json:"customer_net_cny"`
	InternalNetCNY        float64              `json:"internal_net_cny"`
	ListCostCNY           float64              `json:"list_cost_cny"`
	RealCostCNY           float64              `json:"real_cost_cny"`
	BilledRealCostCNY     float64              `json:"billed_real_cost_cny,omitempty"`
	ContractAdjustmentCNY float64              `json:"contract_adjustment_cny,omitempty"`
	CashPayCNY            float64              `json:"cash_pay_cny"`
	VoucherPayCNY         float64              `json:"voucher_pay_cny"`
	ListCostUSD           float64              `json:"list_cost_usd,omitempty"`
	RealCostUSD           float64              `json:"real_cost_usd,omitempty"`
	BilledRealCostUSD     float64              `json:"billed_real_cost_usd,omitempty"`
	ContractAdjustmentUSD float64              `json:"contract_adjustment_usd,omitempty"`
	SettlementMode        string               `json:"settlement_mode,omitempty"` // "" (api bill) | "contract" (contract discount settlement)
	GrossProfitCNY        float64              `json:"gross_profit_cny"`
	GrossMarginRate       *float64             `json:"gross_margin_rate"`
	BilledDiscount        *float64             `json:"billed_discount"`
	ContractDiscount      *float64             `json:"contract_discount"`
	ContractNote          string               `json:"contract_note,omitempty"`
	ConcurrencyLimit      string               `json:"concurrency_limit,omitempty"`
	Status                string               `json:"status"` // normal | low_margin | negative | discount_mismatch | pending
	AnomalyReasons        []string             `json:"anomaly_reasons,omitempty"`
	SubItems              []TencentBillSubItem `json:"sub_items,omitempty"`
}

// UpstreamMarginInfraSummary isolates fixed/infrastructure cloud spend (CVM/COS/subscriptions)
// from pay-as-you-go API model unit economics.
type UpstreamMarginInfraSummary struct {
	TotalListCostCNY   float64                     `json:"total_list_cost_cny"`
	TotalRealCostCNY   float64                     `json:"total_real_cost_cny"`
	TotalCashPayCNY    float64                     `json:"total_cash_pay_cny"`
	TotalVoucherPayCNY float64                     `json:"total_voucher_pay_cny"`
	SelfHostedNetCNY   float64                     `json:"self_hosted_net_cny"`
	SelfHostedModels   []string                    `json:"self_hosted_models,omitempty"`
	Items              []TencentBillProductSummary `json:"items"`
}

// UpstreamMarginReport is the complete response payload for /api/business/upstream-margin.
type UpstreamMarginReport struct {
	Provider         string                                  `json:"provider"`
	BillCurrency     string                                  `json:"bill_currency,omitempty"`
	ExchangeRate     float64                                 `json:"exchange_rate,omitempty"`
	Month            string                                  `json:"month"`
	Timezone         string                                  `json:"timezone"`
	GeneratedAt      int64                                   `json:"generated_at"`
	Cached           bool                                    `json:"cached"`
	BillStatus       UpstreamMarginBillStatus                `json:"bill_status"`
	ProviderStatuses []UpstreamMarginProviderStatus          `json:"provider_statuses,omitempty"`
	APISummary       UpstreamMarginAPISummary                `json:"api_summary"`
	ProductLines     []UpstreamMarginProductLine             `json:"product_lines"`
	Models           []UpstreamMarginModelRow                `json:"models"`
	Infrastructure   UpstreamMarginInfraSummary              `json:"infrastructure"`
	TotalBill        TencentBillProductSummary               `json:"total_bill"`
	Contracts        model.BusinessUpstreamContractsSnapshot `json:"contracts"`
	Notes            []string                                `json:"notes"`
}

// DefaultUpstreamReviewMonth returns the previous calendar month during days 1-5
// (typical monthly close window), and the current month otherwise.
func DefaultUpstreamReviewMonth(now time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	local := now.In(loc)
	if local.Day() <= 5 {
		firstOfThisMonth := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
		return firstOfThisMonth.AddDate(0, -1, 0).Format("2006-01")
	}
	return local.Format("2006-01")
}

// CanonicalTencentModelKey normalizes BeefTV model names (including preset/alias
// variants such as gpt-image-2.5-sunburst, custom-model-sa-1.0, or vod:<code>)
// to the same bucket keys produced by ClassifyTencentBillRow.
func CanonicalTencentModelKey(modelName string) (key, label, fallbackLine, fallbackLineName string) {
	name := strings.ToLower(strings.TrimSpace(modelName))
	if strings.HasPrefix(name, "vod:") {
		code := strings.TrimPrefix(name, "vod:")
		if mapped, ok := tencentVODCodeToModel[code]; ok {
			name = mapped
		} else {
			return name, code, "p_vod", "点播VOD"
		}
	} else if mapped, ok := tencentVODCodeToModel[name]; ok {
		name = mapped
	} else if strings.HasPrefix(name, "mps:") {
		return name, strings.TrimPrefix(name, "mps:"), "p_vts", "媒体处理MPS"
	} else if strings.HasPrefix(name, "maas:") {
		return name, strings.TrimPrefix(name, "maas:"), "p_maas", "MaaS多模态"
	}

	switch {
	case name == "gpt-image-2.5" || name == "gpt-image-2.5-sunburst" || name == "gpt-image-2.5-flare":
		return "gpt-image-2.5", "gpt-image-2.5 系列", "p_vod", "点播VOD"
	case name == "gpt-image-2.6" || name == "gpt-image-2.6-sunburst" || name == "gpt-image-2.6-flare":
		return "gpt-image-2.6", "gpt-image-2.6 系列", "p_vod", "点播VOD"
	case name == "gpt-image-2":
		return "gpt-image-2", "gpt-image-2", "p_vod", "点播VOD"
	case name == "seedance-2.5":
		return "seedance-2.5", "seedance-2.5", "p_vod", "点播VOD"
	case name == "seedance-2.5-flash":
		return "seedance-2.5-flash", "seedance-2.5-flash", "p_vod", "点播VOD"
	case name == "seedance-2.0":
		return "seedance-2.0", "seedance-2.0", "p_vod", "点播VOD"
	case name == "minimax-h3":
		return "minimax-h3", "minimax-h3", "p_vod", "点播VOD"
	case name == "wan3.0-video":
		return "wan3.0-video", "wan3.0-video", "p_vod", "点播VOD"
	case name == "kling-4.0":
		return "kling-4.0", "kling-4.0", "p_vod", "点播VOD"
	case name == "kling-4.0-flash":
		return "kling-4.0-flash", "kling-4.0-flash", "p_vod", "点播VOD"
	case name == "kling-4.5-preview":
		return "kling-4.5-preview", "kling-4.5-preview", "p_vod", "点播VOD"
	case name == "pixverse-v7":
		return "pixverse-v7", "pixverse-v7", "p_vod", "点播VOD"
	case name == "wand-vega-video-1.5-lite":
		return "wand-vega-video-1.5-lite", "wand-vega-video-1.5-lite", "p_vod", "点播VOD"
	case name == "midjourney-v8.2":
		return "midjourney-v8.2", "midjourney-v8.2", "p_vod", "点播VOD"
	case name == "minimax-music-v2.6":
		return "minimax-music-v2.6", "minimax-music-v2.6", "p_vod", "点播VOD"
	case name == "mureka-music-v8":
		return "mureka-music-v8", "mureka-music-v8", "p_vod", "点播VOD"
	case strings.HasPrefix(name, "wand-vega-vl-"):
		return name, name, "p_vod", "点播VOD"
	case strings.HasPrefix(name, "tencent-video-enhance") || name == "tencent-video-restore":
		return "tencent-video-enhance", "视频增强 / 修复 (MPS)", "p_vts", "媒体处理MPS"
	case name == "video-subtitle-erase":
		return "video-subtitle-erase", "video-subtitle-erase（去字幕）", "p_vts", "媒体处理MPS"
	case name == "video-subtitle-erase-mega":
		return "video-subtitle-erase-mega", "video-subtitle-erase-mega（至尊版）", "p_vts", "媒体处理MPS"
	case name == "video-watermark-erase":
		return "video-watermark-erase", "video-watermark-erase（去水印）", "p_vts", "媒体处理MPS"
	case name == "video-privacy-protect":
		return "video-privacy-protect", "video-privacy-protect（隐私保护）", "p_vts", "媒体处理MPS"
	case name == "mps-ocr-subtitle":
		return "mps-ocr-subtitle", "OCR 提取/翻译字幕（MPS 附加项）", "p_vts", "媒体处理MPS"
	case name == "custom-model-sa-1.0" || name == "seed-audio-1.0":
		return "seed-audio-1.0", "seed-audio-1.0", "p_maas", "MaaS多模态"
	case name == "kling-video-v3" || name == "minimax-music-v3.0" || name == "hy-image-v3" || name == "minimax-m4" ||
		strings.HasPrefix(name, "minimax-speech-") || strings.HasPrefix(name, "hy-asr-"):
		return name, name, "p_maas", "MaaS多模态"
	default:
		return name, modelName, "other", "其他"
	}
}

func quotaPerUnitCNY() float64 {
	if common.QuotaPerUnit > 0 {
		return common.QuotaPerUnit
	}
	return 500000
}

// BuildUpstreamMarginReport preserves backward compatibility for callers asking
// specifically for the Tencent Cloud monthly margin report.
func BuildUpstreamMarginReport(
	ctx context.Context,
	month string,
	loc *time.Location,
	forceRefresh bool,
) (UpstreamMarginReport, error) {
	return BuildUpstreamMarginReportForProvider(ctx, "tencent", month, loc, forceRefresh)
}

// BuildUpstreamMarginReportForProvider assembles the monthly upstream cloud cost
// vs local net consumption report for "tencent", "byteplus", or "all" (merged).
func BuildUpstreamMarginReportForProvider(
	ctx context.Context,
	provider string,
	month string,
	loc *time.Location,
	forceRefresh bool,
) (UpstreamMarginReport, error) {
	if loc == nil {
		var err error
		loc, err = time.LoadLocation("Asia/Shanghai")
		if err != nil {
			loc = time.UTC
		}
	}
	parsedMonth, err := time.ParseInLocation("2006-01", strings.TrimSpace(month), loc)
	if err != nil {
		return UpstreamMarginReport{}, errors.New("month 必须是 YYYY-MM 格式")
	}
	startTime := time.Date(parsedMonth.Year(), parsedMonth.Month(), 1, 0, 0, 0, 0, loc)
	endTime := startTime.AddDate(0, 1, 0)
	startUnix, endUnix := startTime.Unix(), endTime.Unix()

	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", "tencent":
		usages, err := model.LoadTencentWindowConsumption(startUnix, endUnix)
		if err != nil {
			return UpstreamMarginReport{}, err
		}
		bill, billErr := FetchTencentMonthBill(ctx, month, forceRefresh)
		contracts := model.FetchBusinessUpstreamContracts(ctx, forceRefresh)
		return ReconcileTencentUpstreamMargin(month, loc.String(), usages, bill, billErr, contracts), nil

	case "byteplus":
		usages, err := model.LoadBytePlusWindowConsumption(startUnix, endUnix)
		if err != nil {
			return UpstreamMarginReport{}, err
		}
		bill, billErr := FetchBytePlusMonthBill(ctx, month, forceRefresh)
		contracts := model.FetchBusinessUpstreamContracts(ctx, forceRefresh)
		return ReconcileBytePlusUpstreamMargin(month, loc.String(), usages, bill, billErr, contracts), nil

	case "all":
		var (
			wg         sync.WaitGroup
			tcUsages   []model.UpstreamChannelModelUsage
			tcUsageErr error
			bpUsages   []model.UpstreamChannelModelUsage
			bpUsageErr error
			tcBill     TencentMonthBill
			tcBillErr  error
			bpBill     TencentMonthBill
			bpBillErr  error
			contracts  model.BusinessUpstreamContractsSnapshot
		)
		wg.Add(5)
		go func() {
			defer wg.Done()
			tcUsages, tcUsageErr = model.LoadTencentWindowConsumption(startUnix, endUnix)
		}()
		go func() {
			defer wg.Done()
			bpUsages, bpUsageErr = model.LoadBytePlusWindowConsumption(startUnix, endUnix)
		}()
		go func() {
			defer wg.Done()
			tcBill, tcBillErr = FetchTencentMonthBill(ctx, month, forceRefresh)
		}()
		go func() {
			defer wg.Done()
			bpBill, bpBillErr = FetchBytePlusMonthBill(ctx, month, forceRefresh)
		}()
		go func() {
			defer wg.Done()
			contracts = model.FetchBusinessUpstreamContracts(ctx, forceRefresh)
		}()
		wg.Wait()
		if tcUsageErr != nil {
			return UpstreamMarginReport{}, tcUsageErr
		}
		if bpUsageErr != nil {
			return UpstreamMarginReport{}, bpUsageErr
		}
		tcReport := ReconcileTencentUpstreamMargin(month, loc.String(), tcUsages, tcBill, tcBillErr, contracts)
		bpReport := ReconcileBytePlusUpstreamMargin(month, loc.String(), bpUsages, bpBill, bpBillErr, contracts)
		return MergeUpstreamMarginReports(month, loc.String(), []UpstreamMarginReport{tcReport, bpReport}, contracts), nil

	default:
		return UpstreamMarginReport{}, errors.New("不支持的供应商，仅支持 all、tencent 或 byteplus")
	}
}

type providerReconcileSpec struct {
	provider                 string
	providerName             string
	billCurrency             string
	settleAtContractDiscount bool
	unconfiguredErr          error
	unconfiguredLabel        string
	unconfiguredDetail       string
	fetchErrPrefix           string
	readyLabel               string
	inProgressLabel          string
	notes                    []string
	contractMatcher          func(provider string) bool
	canonicalizer            func(name string) (key, label, lineCode, lineName string)
	isAPIProduct             func(businessCode string) bool
	lineOrder                map[string]int
}

// ReconcileTencentUpstreamMargin is a pure reconciliation function so unit tests
// can verify every edge case (refunds, discount mismatch, negative margin, CVM separation).
func ReconcileTencentUpstreamMargin(
	month string,
	timezone string,
	usages []model.UpstreamChannelModelUsage,
	bill TencentMonthBill,
	billErr error,
	contracts model.BusinessUpstreamContractsSnapshot,
) UpstreamMarginReport {
	spec := providerReconcileSpec{
		provider:           "tencent",
		providerName:       "腾讯云",
		billCurrency:       "CNY",
		unconfiguredErr:    ErrTencentBillingUnconfigured,
		unconfiguredLabel:  "未配置腾讯云账单密钥",
		unconfiguredDetail: "服务器未配置 TENCENT_BILLING_SECRET_ID_FILE / TENCENT_BILLING_SECRET_KEY_FILE（或 COS_SECRET_*_FILE），当前仅展示平台净消耗。",
		fetchErrPrefix:     "拉取腾讯云账单失败：",
		readyLabel:         "已正式出账",
		inProgressLabel:    "出账中（实时累计）",
		notes: []string{
			"消耗口径已扣减任务退费（LogTypeRefund），与模型实扣金额一致。",
			"账单成本按腾讯云折后金额（未扣代金券）核算毛利，真实反映模型定价健康度；代金券抵扣与现金实付单独列示。",
			"自建 H3 的 CVM GPU 租机与基础存储/服务器费用已从按量 API 模型毛利中拆出单独展示。",
		},
		contractMatcher: func(p string) bool { return strings.Contains(p, "腾讯") },
		canonicalizer:   CanonicalTencentModelKey,
		isAPIProduct: func(code string) bool {
			return code == "p_vod" || code == "p_vts" || code == "p_maas"
		},
		lineOrder: map[string]int{"p_vod": 1, "p_maas": 2, "p_vts": 3},
	}
	return reconcileProviderUpstreamMargin(spec, month, timezone, usages, bill, billErr, contracts)
}

// ReconcileBytePlusUpstreamMargin reconciles BytePlus ModelArk net consumption
// against live BytePlus Billing API USD figures (normalized to CNY via business FX rate).
func ReconcileBytePlusUpstreamMargin(
	month string,
	timezone string,
	usages []model.UpstreamChannelModelUsage,
	bill TencentMonthBill,
	billErr error,
	contracts model.BusinessUpstreamContractsSnapshot,
) UpstreamMarginReport {
	fx := bill.ExchangeRate
	if fx <= 0 {
		fx = model.BusinessUSDExchangeRate()
	}
	spec := providerReconcileSpec{
		provider:                 "byteplus",
		providerName:             "BytePlus",
		billCurrency:             "USD",
		settleAtContractDiscount: true,
		unconfiguredErr:          ErrBytePlusBillingUnconfigured,
		unconfiguredLabel:        "未配置 BytePlus 账单密钥",
		unconfiguredDetail:       "服务器未配置 BYTEPLUS_BILLING_ACCESS_KEY_FILE / BYTEPLUS_BILLING_SECRET_KEY_FILE，当前仅展示平台净消耗。",
		fetchErrPrefix:           "拉取 BytePlus 账单失败：",
		readyLabel:               "历史月账单",
		inProgressLabel:          "出账中（实时累计）",
		notes: []string{
			"消耗口径已扣减任务退费（LogTypeRefund），与模型实扣金额一致。",
			fmt.Sprintf("BytePlus 账单原始币种为 USD（系统业务汇率 1 USD = ¥%.4f）；已录入飞书合同折扣的模型按「刊例原价 × 合同折扣」核算结算成本与毛利（待人工复核调账），API 原始折后金额与调账差额同步展示。", fx),
			"BytePlus 包月套餐订阅（如 ModelArk-subscription 高级创作包）与网关费用已从按量 API 模型毛利中拆出单独展示。",
		},
		contractMatcher: func(p string) bool { return strings.Contains(strings.ToLower(p), "byteplus") },
		canonicalizer:   CanonicalBytePlusModelKey,
		isAPIProduct:    isBytePlusAPIProduct,
		lineOrder:       map[string]int{"bp_video": 1, "bp_image": 2, "bp_llm": 3, "bp_audio": 4},
	}
	return reconcileProviderUpstreamMargin(spec, month, timezone, usages, bill, billErr, contracts)
}

func reconcileProviderUpstreamMargin(
	spec providerReconcileSpec,
	month string,
	timezone string,
	usages []model.UpstreamChannelModelUsage,
	bill TencentMonthBill,
	billErr error,
	contracts model.BusinessUpstreamContractsSnapshot,
) UpstreamMarginReport {
	qpu := quotaPerUnitCNY()
	usdCNYRate := bill.ExchangeRate
	if usdCNYRate <= 0 {
		usdCNYRate = model.BusinessUSDExchangeRate()
	}
	report := UpstreamMarginReport{
		Provider:     spec.provider,
		BillCurrency: spec.billCurrency,
		ExchangeRate: roundMoney4(usdCNYRate),
		Month:        month,
		Timezone:     timezone,
		GeneratedAt:  time.Now().Unix(),
		Cached:       billErr == nil && bill.Cached,
		ProductLines: []UpstreamMarginProductLine{},
		Models:       []UpstreamMarginModelRow{},
		Infrastructure: UpstreamMarginInfraSummary{
			Items: []TencentBillProductSummary{},
		},
		Contracts: contracts,
		Notes:     append([]string(nil), spec.notes...),
	}

	switch {
	case billErr == nil:
		readyLabel := spec.inProgressLabel
		if bill.Ready {
			readyLabel = spec.readyLabel
		}
		report.BillStatus = UpstreamMarginBillStatus{
			Configured:    true,
			Available:     true,
			Ready:         bill.Ready,
			ReadyLabel:    readyLabel,
			DetailPartial: bill.DetailPartial,
		}
		report.TotalBill = bill.SummaryTotal
		if bill.DetailPartial {
			report.Notes = append(report.Notes, "本月账单明细行数超过单次拉取上限，部分细分行可能未完全覆盖。")
		}
	case errors.Is(billErr, spec.unconfiguredErr):
		report.BillStatus = UpstreamMarginBillStatus{
			Configured: false,
			Available:  false,
			ReadyLabel: spec.unconfiguredLabel,
			Error:      spec.unconfiguredDetail,
		}
	default:
		report.BillStatus = UpstreamMarginBillStatus{
			Configured: true,
			Available:  false,
			ReadyLabel: "账单拉取失败",
			Error:      fmt.Sprintf("%s%v", spec.fetchErrPrefix, billErr),
		}
	}

	// Build lookup map of provider contracts by canonical model key and upstream code.
	// Preserve a non-nil ContractDiscount when multiple Feishu rows map to one key.
	contractByModel := map[string]model.BusinessUpstreamContract{}
	contractByCode := map[string]model.BusinessUpstreamContract{}
	putContract := func(m map[string]model.BusinessUpstreamContract, k string, item model.BusinessUpstreamContract) {
		if existing, exists := m[k]; exists && existing.ContractDiscount != nil && item.ContractDiscount == nil {
			if existing.PriceNote == "" {
				existing.PriceNote = item.PriceNote
			}
			if existing.ConcurrencyLimit == "" {
				existing.ConcurrencyLimit = item.ConcurrencyLimit
			}
			m[k] = existing
			return
		}
		m[k] = item
	}
	for _, item := range contracts.Items {
		if !spec.contractMatcher(item.Provider) {
			continue
		}
		if key, _, _, _ := spec.canonicalizer(item.ModelOrFeature); key != "" {
			putContract(contractByModel, key, item)
		}
		if code := strings.ToLower(strings.TrimSpace(item.UpstreamCode)); code != "" {
			putContract(contractByCode, code, item)
			if key, _, _, _ := spec.canonicalizer(item.UpstreamCode); key != "" {
				putContract(contractByModel, key, item)
			}
		}
	}

	// 1. Aggregate local DB usage into canonical model buckets & separate self-hosted GPU models.
	quotaToCNY := func(quota int64, currency string) float64 {
		units := float64(quota) / qpu
		if strings.EqualFold(strings.TrimSpace(currency), "USD") {
			return units * usdCNYRate
		}
		return units
	}

	modelMap := map[string]*UpstreamMarginModelRow{}
	rawModelSets := map[string]map[string]struct{}{}
	selfHostedSet := map[string]struct{}{}

	for _, u := range usages {
		netCNY := quotaToCNY(u.NetQuota, u.Currency)
		if u.IsSelfHostedVM {
			report.Infrastructure.SelfHostedNetCNY += netCNY
			selfHostedSet[u.ModelName] = struct{}{}
			continue
		}
		if u.Calls == 0 && u.GrossQuota == 0 && u.RefundQuota == 0 {
			continue
		}
		key, label, lineCode, lineName := spec.canonicalizer(u.ModelName)
		row, ok := modelMap[key]
		if !ok {
			row = &UpstreamMarginModelRow{
				Provider:        spec.provider,
				ProviderName:    spec.providerName,
				Key:             key,
				Label:           label,
				ProductLine:     lineCode,
				ProductLineName: lineName,
			}
			modelMap[key] = row
			rawModelSets[key] = map[string]struct{}{}
		}
		rawModelSets[key][u.ModelName] = struct{}{}
		row.Calls += u.Calls
		row.GrossCNY += quotaToCNY(u.GrossQuota, u.Currency)
		row.RefundCNY += quotaToCNY(u.RefundQuota, u.Currency)
		row.NetCNY += netCNY
		row.CustomerNetCNY += quotaToCNY(u.CustomerNet, u.Currency)
		row.InternalNetCNY += quotaToCNY(u.InternalNet, u.Currency)
	}

	for name := range selfHostedSet {
		report.Infrastructure.SelfHostedModels = append(report.Infrastructure.SelfHostedModels, name)
	}
	sort.Strings(report.Infrastructure.SelfHostedModels)
	report.Infrastructure.SelfHostedNetCNY = roundMoney2(report.Infrastructure.SelfHostedNetCNY)

	// 2. Join cloud billing detail buckets onto canonical model rows.
	if billErr == nil {
		for key, bucket := range bill.ModelBuckets {
			row, ok := modelMap[key]
			if !ok {
				_, label, _, _ := spec.canonicalizer(key)
				if label == "" {
					label = key
				}
				row = &UpstreamMarginModelRow{
					Provider:        spec.provider,
					ProviderName:    spec.providerName,
					Key:             key,
					Label:           label,
					ProductLine:     bucket.ProductLine,
					ProductLineName: bucket.ProductLineName,
				}
				modelMap[key] = row
			}
			if bucket.ProductLine != "" {
				row.ProductLine = bucket.ProductLine
			}
			if bucket.ProductLineName != "" {
				row.ProductLineName = bucket.ProductLineName
			}
			row.UpstreamCode = bucket.UpstreamCode
			row.ListCostCNY += bucket.ListCostCNY
			row.RealCostCNY += bucket.RealCostCNY
			row.CashPayCNY += bucket.CashPayCNY
			row.VoucherPayCNY += bucket.VoucherPayCNY
			row.ListCostUSD += bucket.ListCostUSD
			row.RealCostUSD += bucket.RealCostUSD
			row.BilledDiscount = bucket.WeightedDiscount
			subs := append([]TencentBillSubItem(nil), bucket.SubItems...)
			sort.Slice(subs, func(i, j int) bool {
				return math.Abs(subs[i].RealCostCNY) > math.Abs(subs[j].RealCostCNY)
			})
			row.SubItems = subs
		}

		for _, prod := range bill.Products {
			if spec.isAPIProduct(prod.BusinessCode) {
				continue
			}
			report.Infrastructure.Items = append(report.Infrastructure.Items, prod)
			report.Infrastructure.TotalListCostCNY += prod.ListCostCNY
			report.Infrastructure.TotalRealCostCNY += prod.RealCostCNY
			report.Infrastructure.TotalCashPayCNY += prod.CashPayCNY
			report.Infrastructure.TotalVoucherPayCNY += prod.VoucherPayCNY
		}
		sort.Slice(report.Infrastructure.Items, func(i, j int) bool {
			return report.Infrastructure.Items[i].RealCostCNY > report.Infrastructure.Items[j].RealCostCNY
		})
		report.Infrastructure.TotalListCostCNY = roundMoney2(report.Infrastructure.TotalListCostCNY)
		report.Infrastructure.TotalRealCostCNY = roundMoney2(report.Infrastructure.TotalRealCostCNY)
		report.Infrastructure.TotalCashPayCNY = roundMoney2(report.Infrastructure.TotalCashPayCNY)
		report.Infrastructure.TotalVoucherPayCNY = roundMoney2(report.Infrastructure.TotalVoucherPayCNY)
	}

	// 3. Finalize each model row, audit against contract discount, and roll up totals.
	productRollups := map[string]*UpstreamMarginProductLine{}
	var totalBilledRealCNY, totalBilledRealUSD float64
	for key, row := range modelMap {
		if set, ok := rawModelSets[key]; ok {
			for raw := range set {
				row.RawModels = append(row.RawModels, raw)
			}
			sort.Strings(row.RawModels)
		}

		// Attach matching contract row if present.
		var contract model.BusinessUpstreamContract
		hasContract := false
		if c, ok := contractByModel[key]; ok {
			contract = c
			hasContract = true
		} else if row.UpstreamCode != "" {
			if c, ok := contractByCode[strings.ToLower(row.UpstreamCode)]; ok {
				contract = c
				hasContract = true
			}
		}
		if hasContract {
			row.ContractDiscount = contract.ContractDiscount
			row.ContractNote = contract.PriceNote
			row.ConcurrencyLimit = contract.ConcurrencyLimit
		}

		row.GrossCNY = roundMoney2(row.GrossCNY)
		row.RefundCNY = roundMoney2(row.RefundCNY)
		row.NetCNY = roundMoney2(row.NetCNY)
		row.CustomerNetCNY = roundMoney2(row.CustomerNetCNY)
		row.InternalNetCNY = roundMoney2(row.InternalNetCNY)
		row.ListCostCNY = roundMoney2(row.ListCostCNY)
		row.RealCostCNY = roundMoney2(row.RealCostCNY)
		row.CashPayCNY = roundMoney2(row.CashPayCNY)
		row.VoucherPayCNY = roundMoney2(row.VoucherPayCNY)
		row.ListCostUSD = roundMoney4(row.ListCostUSD)
		row.RealCostUSD = roundMoney4(row.RealCostUSD)

		// For contract-settled providers (e.g. BytePlus manual contract review),
		// calculate effective cost from ListCost * ContractDiscount while keeping
		// the raw API discounted bill and adjustment delta visible for audit.
		rawBilledCNY := row.RealCostCNY
		rawBilledUSD := row.RealCostUSD
		if billErr == nil && spec.settleAtContractDiscount && row.ContractDiscount != nil &&
			*row.ContractDiscount > 0 && !math.IsNaN(*row.ContractDiscount) && !math.IsInf(*row.ContractDiscount, 0) &&
			row.ListCostCNY > 0.0001 {
			settledUSD := roundMoney4(row.ListCostUSD * (*row.ContractDiscount))
			var settledCNY float64
			if row.ListCostUSD > 0.0001 && math.Abs(row.ListCostCNY-roundMoney2(row.ListCostUSD*usdCNYRate)) < 0.05 {
				settledCNY = roundMoney2(settledUSD * usdCNYRate)
			} else {
				settledCNY = roundMoney2(row.ListCostCNY * (*row.ContractDiscount))
			}
			row.BilledRealCostCNY = rawBilledCNY
			row.BilledRealCostUSD = rawBilledUSD
			row.RealCostCNY = settledCNY
			row.RealCostUSD = settledUSD
			row.ContractAdjustmentCNY = roundMoney2(rawBilledCNY - settledCNY)
			row.ContractAdjustmentUSD = roundMoney4(rawBilledUSD - settledUSD)
			row.SettlementMode = "contract"
			report.APISummary.ContractSettledCount++
		}
		totalBilledRealCNY += rawBilledCNY
		totalBilledRealUSD += rawBilledUSD

		if billErr == nil {
			row.GrossProfitCNY = roundMoney2(row.NetCNY - row.RealCostCNY)
			if row.NetCNY > 0.0001 {
				rate := roundMoney4((row.NetCNY - row.RealCostCNY) / row.NetCNY)
				row.GrossMarginRate = &rate
			}
		}

		// Evaluate anomalies & status (component-level + bucket-level discount audit).
		// Skip discount_mismatch alarms for rows settled directly at contract discount.
		discountMismatch := false
		unverifiableDiscount := false
		if billErr == nil && row.SettlementMode != "contract" && row.ContractDiscount != nil && row.RealCostCNY > 0.0001 {
			threshold := *row.ContractDiscount + upstreamDiscountTolerance
			worstSubDisc := 0.0
			anySubVerifiable := false
			for _, sub := range row.SubItems {
				if sub.RealCostCNY < 0.01 {
					continue
				}
				if sub.Discount != nil {
					anySubVerifiable = true
					if *sub.Discount > threshold && *sub.Discount > worstSubDisc {
						worstSubDisc = *sub.Discount
					}
				}
			}
			if worstSubDisc > 0 {
				discountMismatch = true
				row.AnomalyReasons = append(row.AnomalyReasons, fmt.Sprintf("子项最高按 %.2fx 出账，高于合同 %.2fx（疑漏挂折扣）", worstSubDisc, *row.ContractDiscount))
			} else if row.BilledDiscount != nil && *row.BilledDiscount > threshold {
				discountMismatch = true
				row.AnomalyReasons = append(row.AnomalyReasons, fmt.Sprintf("账单按 %.2fx 出账，高于合同 %.2fx（疑漏挂折扣）", *row.BilledDiscount, *row.ContractDiscount))
			} else if row.BilledDiscount == nil && !anySubVerifiable && *row.ContractDiscount < 0.999 {
				unverifiableDiscount = true
				row.AnomalyReasons = append(row.AnomalyReasons, "账单未返回原价/折扣，无法核对合同折扣")
			}
		}
		negativeMargin := billErr == nil && row.RealCostCNY > 0 && row.GrossProfitCNY < -0.01
		if negativeMargin {
			row.AnomalyReasons = append(row.AnomalyReasons, fmt.Sprintf("不含券倒挂 %.2f 元", row.GrossProfitCNY))
		}
		unmatchedUsage := billErr == nil && row.NetCNY > 0.0001 && row.RealCostCNY <= 0.0001

		switch {
		case billErr != nil:
			row.Status = "pending"
		case discountMismatch:
			row.Status = "discount_mismatch"
		case negativeMargin:
			row.Status = "negative"
		case unverifiableDiscount || unmatchedUsage:
			row.Status = "pending"
		case row.GrossMarginRate != nil && *row.GrossMarginRate < upstreamMarginLowThreshold && row.RealCostCNY > 0:
			row.Status = "low_margin"
		default:
			row.Status = "normal"
		}

		if discountMismatch {
			report.APISummary.DiscountMismatchCount++
		}
		if negativeMargin {
			report.APISummary.NegativeMarginCount++
		}
		if discountMismatch || negativeMargin {
			report.APISummary.AnomalyCount++
		}

		report.APISummary.Calls += row.Calls
		report.APISummary.GrossCNY += row.GrossCNY
		report.APISummary.RefundCNY += row.RefundCNY
		report.APISummary.NetCNY += row.NetCNY
		report.APISummary.CustomerNetCNY += row.CustomerNetCNY
		report.APISummary.InternalNetCNY += row.InternalNetCNY
		report.APISummary.ListCostCNY += row.ListCostCNY
		report.APISummary.RealCostCNY += row.RealCostCNY
		report.APISummary.CashPayCNY += row.CashPayCNY
		report.APISummary.VoucherPayCNY += row.VoucherPayCNY
		report.APISummary.ListCostUSD += row.ListCostUSD
		report.APISummary.RealCostUSD += row.RealCostUSD
		if spec.billCurrency == "USD" && billErr == nil {
			if b, ok := bill.ModelBuckets[key]; ok {
				report.APISummary.CashPayUSD += b.CashPayUSD
				report.APISummary.VoucherPayUSD += b.VoucherPayUSD
			}
		}

		lineCode := row.ProductLine
		if lineCode == "" {
			lineCode = "other"
		}
		lineName := row.ProductLineName
		if lineName == "" {
			lineName = "其他"
		}
		pl, ok := productRollups[lineCode]
		if !ok {
			pl = &UpstreamMarginProductLine{
				Provider:     spec.provider,
				ProviderName: spec.providerName,
				Code:         lineCode,
				Name:         lineName,
			}
			productRollups[lineCode] = pl
		}
		pl.ModelCount++
		pl.Calls += row.Calls
		pl.NetCNY += row.NetCNY
		pl.ListCostCNY += row.ListCostCNY
		pl.RealCostCNY += row.RealCostCNY
		pl.CashPayCNY += row.CashPayCNY
		pl.VoucherPayCNY += row.VoucherPayCNY
		pl.RealCostUSD += row.RealCostUSD

		report.Models = append(report.Models, *row)
	}

	sort.Slice(report.Models, func(i, j int) bool {
		if report.Models[i].NetCNY != report.Models[j].NetCNY {
			return report.Models[i].NetCNY > report.Models[j].NetCNY
		}
		return report.Models[i].RealCostCNY > report.Models[j].RealCostCNY
	})

	report.APISummary.GrossCNY = roundMoney2(report.APISummary.GrossCNY)
	report.APISummary.RefundCNY = roundMoney2(report.APISummary.RefundCNY)
	report.APISummary.NetCNY = roundMoney2(report.APISummary.NetCNY)
	report.APISummary.CustomerNetCNY = roundMoney2(report.APISummary.CustomerNetCNY)
	report.APISummary.InternalNetCNY = roundMoney2(report.APISummary.InternalNetCNY)
	report.APISummary.ListCostCNY = roundMoney2(report.APISummary.ListCostCNY)
	report.APISummary.RealCostCNY = roundMoney2(report.APISummary.RealCostCNY)
	report.APISummary.CashPayCNY = roundMoney2(report.APISummary.CashPayCNY)
	report.APISummary.VoucherPayCNY = roundMoney2(report.APISummary.VoucherPayCNY)
	report.APISummary.ListCostUSD = roundMoney4(report.APISummary.ListCostUSD)
	report.APISummary.RealCostUSD = roundMoney4(report.APISummary.RealCostUSD)
	report.APISummary.CashPayUSD = roundMoney4(report.APISummary.CashPayUSD)
	report.APISummary.VoucherPayUSD = roundMoney4(report.APISummary.VoucherPayUSD)
	if billErr == nil && report.APISummary.ContractSettledCount > 0 {
		report.APISummary.BilledRealCostCNY = roundMoney2(totalBilledRealCNY)
		report.APISummary.BilledRealCostUSD = roundMoney4(totalBilledRealUSD)
		report.APISummary.ContractAdjustmentCNY = roundMoney2(report.APISummary.BilledRealCostCNY - report.APISummary.RealCostCNY)
		report.APISummary.ContractAdjustmentUSD = roundMoney4(report.APISummary.BilledRealCostUSD - report.APISummary.RealCostUSD)
	}
	if billErr == nil {
		report.APISummary.GrossProfitCNY = roundMoney2(report.APISummary.NetCNY - report.APISummary.RealCostCNY)
		if report.APISummary.NetCNY > 0.0001 {
			rate := roundMoney4((report.APISummary.NetCNY - report.APISummary.RealCostCNY) / report.APISummary.NetCNY)
			report.APISummary.GrossMarginRate = &rate
		}
	}

	for _, pl := range productRollups {
		pl.NetCNY = roundMoney2(pl.NetCNY)
		pl.ListCostCNY = roundMoney2(pl.ListCostCNY)
		pl.RealCostCNY = roundMoney2(pl.RealCostCNY)
		pl.CashPayCNY = roundMoney2(pl.CashPayCNY)
		pl.VoucherPayCNY = roundMoney2(pl.VoucherPayCNY)
		pl.RealCostUSD = roundMoney4(pl.RealCostUSD)
		if billErr == nil {
			pl.GrossProfitCNY = roundMoney2(pl.NetCNY - pl.RealCostCNY)
			if pl.NetCNY > 0.0001 {
				rate := roundMoney4((pl.NetCNY - pl.RealCostCNY) / pl.NetCNY)
				pl.GrossMarginRate = &rate
			}
		}
		report.ProductLines = append(report.ProductLines, *pl)
	}
	sort.Slice(report.ProductLines, func(i, j int) bool {
		oi := spec.lineOrder[report.ProductLines[i].Code]
		oj := spec.lineOrder[report.ProductLines[j].Code]
		if oi == 0 {
			oi = 99
		}
		if oj == 0 {
			oj = 99
		}
		if oi != oj {
			return oi < oj
		}
		return report.ProductLines[i].RealCostCNY > report.ProductLines[j].RealCostCNY
	})

	return report
}

// MergeUpstreamMarginReports combines multiple per-cloud reports (Tencent + BytePlus)
// into a unified "all" report while preserving per-cloud bill health and avoiding
// distorted margins if one provider's bill failed to load.
func MergeUpstreamMarginReports(
	month string,
	timezone string,
	reports []UpstreamMarginReport,
	contracts model.BusinessUpstreamContractsSnapshot,
) UpstreamMarginReport {
	fx := model.BusinessUSDExchangeRate()
	for _, r := range reports {
		if r.BillCurrency == "USD" && r.ExchangeRate > 0 {
			fx = r.ExchangeRate
			break
		}
	}
	merged := UpstreamMarginReport{
		Provider:         "all",
		BillCurrency:     "MIXED",
		ExchangeRate:     roundMoney4(fx),
		Month:            month,
		Timezone:         timezone,
		GeneratedAt:      time.Now().Unix(),
		Cached:           len(reports) > 0,
		ProviderStatuses: make([]UpstreamMarginProviderStatus, 0, len(reports)),
		ProductLines:     []UpstreamMarginProductLine{},
		Models:           []UpstreamMarginModelRow{},
		Infrastructure: UpstreamMarginInfraSummary{
			Items: []TencentBillProductSummary{},
		},
		TotalBill: TencentBillProductSummary{
			BusinessCode:     "total",
			BusinessCodeName: "两云全账号总账单（CNY 折算）",
		},
		Contracts: contracts,
		Notes: []string{
			"已汇总腾讯云（CNY 实账）与 BytePlus（USD 按系统业务汇率折算 CNY；已录入飞书合同折扣的模型按合同价核算、待人工复核调账）两大上游的按量 API 净消耗与结算成本。",
			"固定基础设施（腾讯云 CVM/COS 等）与 BytePlus 包月套餐订阅（ModelArk-subscription）均已从按量模型毛利中拆出单独核算。",
		},
	}

	var (
		anyConfigured     bool
		anyAvailable      bool
		anyFailed         bool
		anyPartial        bool
		allAvailableReady = true
		failedErrors      []string
		availableNetCNY   float64
		mergedBilledCNY   float64
		mergedBilledUSD   float64
		selfHostedSet     = map[string]struct{}{}
	)

	for _, r := range reports {
		if !r.Cached {
			merged.Cached = false
		}
		providerLabel := r.Provider
		if r.Provider == "tencent" {
			providerLabel = "腾讯云"
		} else if r.Provider == "byteplus" {
			providerLabel = "BytePlus"
		}
		merged.ProviderStatuses = append(merged.ProviderStatuses, UpstreamMarginProviderStatus{
			Provider:     r.Provider,
			ProviderName: providerLabel,
			BillCurrency: r.BillCurrency,
			NetCNY:       r.APISummary.NetCNY,
			RealCostCNY:  r.APISummary.RealCostCNY,
			RealCostUSD:  r.APISummary.RealCostUSD,
			BillStatus:   r.BillStatus,
		})

		if r.BillStatus.Configured {
			anyConfigured = true
		}
		if r.BillStatus.Available {
			anyAvailable = true
			if !r.BillStatus.Ready {
				allAvailableReady = false
			}
			if r.BillStatus.DetailPartial {
				anyPartial = true
			}
			availableNetCNY += r.APISummary.NetCNY
			merged.APISummary.ListCostCNY += r.APISummary.ListCostCNY
			merged.APISummary.RealCostCNY += r.APISummary.RealCostCNY
			if r.APISummary.ContractSettledCount > 0 {
				mergedBilledCNY += r.APISummary.BilledRealCostCNY
				mergedBilledUSD += r.APISummary.BilledRealCostUSD
				merged.APISummary.ContractSettledCount += r.APISummary.ContractSettledCount
			} else {
				mergedBilledCNY += r.APISummary.RealCostCNY
				mergedBilledUSD += r.APISummary.RealCostUSD
			}
			merged.APISummary.CashPayCNY += r.APISummary.CashPayCNY
			merged.APISummary.VoucherPayCNY += r.APISummary.VoucherPayCNY
			merged.APISummary.ListCostUSD += r.APISummary.ListCostUSD
			merged.APISummary.RealCostUSD += r.APISummary.RealCostUSD
			merged.APISummary.CashPayUSD += r.APISummary.CashPayUSD
			merged.APISummary.VoucherPayUSD += r.APISummary.VoucherPayUSD
			merged.APISummary.AnomalyCount += r.APISummary.AnomalyCount
			merged.APISummary.DiscountMismatchCount += r.APISummary.DiscountMismatchCount
			merged.APISummary.NegativeMarginCount += r.APISummary.NegativeMarginCount

			merged.TotalBill.ListCostCNY += r.TotalBill.ListCostCNY
			merged.TotalBill.RealCostCNY += r.TotalBill.RealCostCNY
			merged.TotalBill.CashPayCNY += r.TotalBill.CashPayCNY
			merged.TotalBill.VoucherPayCNY += r.TotalBill.VoucherPayCNY
			merged.TotalBill.ListCostUSD += r.TotalBill.ListCostUSD
			merged.TotalBill.RealCostUSD += r.TotalBill.RealCostUSD
			merged.TotalBill.CashPayUSD += r.TotalBill.CashPayUSD
			merged.TotalBill.VoucherPayUSD += r.TotalBill.VoucherPayUSD

			merged.Infrastructure.TotalListCostCNY += r.Infrastructure.TotalListCostCNY
			merged.Infrastructure.TotalRealCostCNY += r.Infrastructure.TotalRealCostCNY
			merged.Infrastructure.TotalCashPayCNY += r.Infrastructure.TotalCashPayCNY
			merged.Infrastructure.TotalVoucherPayCNY += r.Infrastructure.TotalVoucherPayCNY
			for _, item := range r.Infrastructure.Items {
				tagged := item
				tagged.BusinessCode = r.Provider + ":" + item.BusinessCode
				tagged.BusinessCodeName = providerLabel + " · " + item.BusinessCodeName
				merged.Infrastructure.Items = append(merged.Infrastructure.Items, tagged)
			}
		} else {
			anyFailed = true
			if r.BillStatus.Error != "" {
				failedErrors = append(failedErrors, r.BillStatus.Error)
			} else {
				failedErrors = append(failedErrors, providerLabel+" 账单不可用")
			}
		}

		merged.APISummary.Calls += r.APISummary.Calls
		merged.APISummary.GrossCNY += r.APISummary.GrossCNY
		merged.APISummary.RefundCNY += r.APISummary.RefundCNY
		merged.APISummary.NetCNY += r.APISummary.NetCNY
		merged.APISummary.CustomerNetCNY += r.APISummary.CustomerNetCNY
		merged.APISummary.InternalNetCNY += r.APISummary.InternalNetCNY

		merged.Infrastructure.SelfHostedNetCNY += r.Infrastructure.SelfHostedNetCNY
		for _, m := range r.Infrastructure.SelfHostedModels {
			selfHostedSet[m] = struct{}{}
		}

		for _, pl := range r.ProductLines {
			merged.ProductLines = append(merged.ProductLines, pl)
		}
		for _, row := range r.Models {
			tagged := row
			tagged.Key = r.Provider + ":" + row.Key
			merged.Models = append(merged.Models, tagged)
		}
	}

	merged.BillStatus = UpstreamMarginBillStatus{
		Configured:    anyConfigured,
		Available:     anyAvailable,
		Ready:         anyAvailable && !anyFailed && allAvailableReady,
		DetailPartial: anyPartial || (anyAvailable && anyFailed),
	}
	switch {
	case anyAvailable && !anyFailed && allAvailableReady:
		merged.BillStatus.ReadyLabel = "两云已出账"
	case anyAvailable && !anyFailed:
		merged.BillStatus.ReadyLabel = "两云出账中"
	case anyAvailable && anyFailed:
		merged.BillStatus.ReadyLabel = "部分云商账单降级"
		merged.BillStatus.Error = strings.Join(failedErrors, "；") + "（下方毛利汇总仅计入已出账云商）"
	default:
		merged.BillStatus.ReadyLabel = "账单暂不可用"
		merged.BillStatus.Error = strings.Join(failedErrors, "；")
	}

	merged.APISummary.GrossCNY = roundMoney2(merged.APISummary.GrossCNY)
	merged.APISummary.RefundCNY = roundMoney2(merged.APISummary.RefundCNY)
	merged.APISummary.NetCNY = roundMoney2(merged.APISummary.NetCNY)
	merged.APISummary.CustomerNetCNY = roundMoney2(merged.APISummary.CustomerNetCNY)
	merged.APISummary.InternalNetCNY = roundMoney2(merged.APISummary.InternalNetCNY)
	merged.APISummary.ListCostCNY = roundMoney2(merged.APISummary.ListCostCNY)
	merged.APISummary.RealCostCNY = roundMoney2(merged.APISummary.RealCostCNY)
	merged.APISummary.CashPayCNY = roundMoney2(merged.APISummary.CashPayCNY)
	merged.APISummary.VoucherPayCNY = roundMoney2(merged.APISummary.VoucherPayCNY)
	merged.APISummary.ListCostUSD = roundMoney4(merged.APISummary.ListCostUSD)
	merged.APISummary.RealCostUSD = roundMoney4(merged.APISummary.RealCostUSD)
	merged.APISummary.CashPayUSD = roundMoney4(merged.APISummary.CashPayUSD)
	merged.APISummary.VoucherPayUSD = roundMoney4(merged.APISummary.VoucherPayUSD)
	if anyAvailable && merged.APISummary.ContractSettledCount > 0 {
		merged.APISummary.BilledRealCostCNY = roundMoney2(mergedBilledCNY)
		merged.APISummary.BilledRealCostUSD = roundMoney4(mergedBilledUSD)
		merged.APISummary.ContractAdjustmentCNY = roundMoney2(merged.APISummary.BilledRealCostCNY - merged.APISummary.RealCostCNY)
		merged.APISummary.ContractAdjustmentUSD = roundMoney4(merged.APISummary.BilledRealCostUSD - merged.APISummary.RealCostUSD)
	}
	if anyAvailable {
		billedNet := roundMoney2(availableNetCNY)
		if anyFailed {
			merged.APISummary.BilledNetCNY = billedNet
		}
		merged.APISummary.GrossProfitCNY = roundMoney2(billedNet - merged.APISummary.RealCostCNY)
		if billedNet > 0.0001 {
			rate := roundMoney4((billedNet - merged.APISummary.RealCostCNY) / billedNet)
			merged.APISummary.GrossMarginRate = &rate
		}
	}

	merged.TotalBill.ListCostCNY = roundMoney2(merged.TotalBill.ListCostCNY)
	merged.TotalBill.RealCostCNY = roundMoney2(merged.TotalBill.RealCostCNY)
	merged.TotalBill.CashPayCNY = roundMoney2(merged.TotalBill.CashPayCNY)
	merged.TotalBill.VoucherPayCNY = roundMoney2(merged.TotalBill.VoucherPayCNY)
	merged.TotalBill.ListCostUSD = roundMoney4(merged.TotalBill.ListCostUSD)
	merged.TotalBill.RealCostUSD = roundMoney4(merged.TotalBill.RealCostUSD)
	merged.TotalBill.CashPayUSD = roundMoney4(merged.TotalBill.CashPayUSD)
	merged.TotalBill.VoucherPayUSD = roundMoney4(merged.TotalBill.VoucherPayUSD)

	merged.Infrastructure.TotalListCostCNY = roundMoney2(merged.Infrastructure.TotalListCostCNY)
	merged.Infrastructure.TotalRealCostCNY = roundMoney2(merged.Infrastructure.TotalRealCostCNY)
	merged.Infrastructure.TotalCashPayCNY = roundMoney2(merged.Infrastructure.TotalCashPayCNY)
	merged.Infrastructure.TotalVoucherPayCNY = roundMoney2(merged.Infrastructure.TotalVoucherPayCNY)
	merged.Infrastructure.SelfHostedNetCNY = roundMoney2(merged.Infrastructure.SelfHostedNetCNY)
	for m := range selfHostedSet {
		merged.Infrastructure.SelfHostedModels = append(merged.Infrastructure.SelfHostedModels, m)
	}
	sort.Strings(merged.Infrastructure.SelfHostedModels)

	sort.Slice(merged.Infrastructure.Items, func(i, j int) bool {
		return merged.Infrastructure.Items[i].RealCostCNY > merged.Infrastructure.Items[j].RealCostCNY
	})
	sort.Slice(merged.Models, func(i, j int) bool {
		if merged.Models[i].NetCNY != merged.Models[j].NetCNY {
			return merged.Models[i].NetCNY > merged.Models[j].NetCNY
		}
		return merged.Models[i].RealCostCNY > merged.Models[j].RealCostCNY
	})
	sort.Slice(merged.ProductLines, func(i, j int) bool {
		return merged.ProductLines[i].NetCNY > merged.ProductLines[j].NetCNY
	})

	return merged
}
