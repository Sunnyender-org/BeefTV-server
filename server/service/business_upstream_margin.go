package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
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

// UpstreamMarginAPISummary holds top-level API model margin metrics.
type UpstreamMarginAPISummary struct {
	Calls                 int64    `json:"calls"`
	GrossCNY              float64  `json:"gross_cny"`
	RefundCNY             float64  `json:"refund_cny"`
	NetCNY                float64  `json:"net_cny"`
	CustomerNetCNY        float64  `json:"customer_net_cny"`
	InternalNetCNY        float64  `json:"internal_net_cny"`
	ListCostCNY           float64  `json:"list_cost_cny"`
	RealCostCNY           float64  `json:"real_cost_cny"`
	CashPayCNY            float64  `json:"cash_pay_cny"`
	VoucherPayCNY         float64  `json:"voucher_pay_cny"`
	GrossProfitCNY        float64  `json:"gross_profit_cny"`
	GrossMarginRate       *float64 `json:"gross_margin_rate"`
	AnomalyCount          int      `json:"anomaly_count"`
	DiscountMismatchCount int      `json:"discount_mismatch_count"`
	NegativeMarginCount   int      `json:"negative_margin_count"`
}

// UpstreamMarginProductLine aggregates models by cloud product line (VOD/MaaS/MPS).
type UpstreamMarginProductLine struct {
	Code            string   `json:"code"`
	Name            string   `json:"name"`
	ModelCount      int      `json:"model_count"`
	Calls           int64    `json:"calls"`
	NetCNY          float64  `json:"net_cny"`
	ListCostCNY     float64  `json:"list_cost_cny"`
	RealCostCNY     float64  `json:"real_cost_cny"`
	CashPayCNY      float64  `json:"cash_pay_cny"`
	VoucherPayCNY   float64  `json:"voucher_pay_cny"`
	GrossProfitCNY  float64  `json:"gross_profit_cny"`
	GrossMarginRate *float64 `json:"gross_margin_rate"`
}

// UpstreamMarginModelRow is one model-level reconciliation row.
type UpstreamMarginModelRow struct {
	Key              string               `json:"key"`
	Label            string               `json:"label"`
	RawModels        []string             `json:"raw_models,omitempty"`
	ProductLine      string               `json:"product_line"`
	ProductLineName  string               `json:"product_line_name"`
	UpstreamCode     string               `json:"upstream_code,omitempty"`
	Calls            int64                `json:"calls"`
	GrossCNY         float64              `json:"gross_cny"`
	RefundCNY        float64              `json:"refund_cny"`
	NetCNY           float64              `json:"net_cny"`
	CustomerNetCNY   float64              `json:"customer_net_cny"`
	InternalNetCNY   float64              `json:"internal_net_cny"`
	ListCostCNY      float64              `json:"list_cost_cny"`
	RealCostCNY      float64              `json:"real_cost_cny"`
	CashPayCNY       float64              `json:"cash_pay_cny"`
	VoucherPayCNY    float64              `json:"voucher_pay_cny"`
	GrossProfitCNY   float64              `json:"gross_profit_cny"`
	GrossMarginRate  *float64             `json:"gross_margin_rate"`
	BilledDiscount   *float64             `json:"billed_discount"`
	ContractDiscount *float64             `json:"contract_discount"`
	ContractNote     string               `json:"contract_note,omitempty"`
	ConcurrencyLimit string               `json:"concurrency_limit,omitempty"`
	Status           string               `json:"status"` // normal | low_margin | negative | discount_mismatch | pending
	AnomalyReasons   []string             `json:"anomaly_reasons,omitempty"`
	SubItems         []TencentBillSubItem `json:"sub_items,omitempty"`
}

// UpstreamMarginInfraSummary isolates fixed/infrastructure cloud spend (CVM/COS/etc.)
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
	Provider       string                                  `json:"provider"`
	Month          string                                  `json:"month"`
	Timezone       string                                  `json:"timezone"`
	GeneratedAt    int64                                   `json:"generated_at"`
	Cached         bool                                    `json:"cached"`
	BillStatus     UpstreamMarginBillStatus                `json:"bill_status"`
	APISummary     UpstreamMarginAPISummary                `json:"api_summary"`
	ProductLines   []UpstreamMarginProductLine             `json:"product_lines"`
	Models         []UpstreamMarginModelRow                `json:"models"`
	Infrastructure UpstreamMarginInfraSummary              `json:"infrastructure"`
	TotalBill      TencentBillProductSummary               `json:"total_bill"`
	Contracts      model.BusinessUpstreamContractsSnapshot `json:"contracts"`
	Notes          []string                                `json:"notes"`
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
	case name == "seedance-2.0":
		return "seedance-2.0", "seedance-2.0", "p_vod", "点播VOD"
	case name == "minimax-h3":
		return "minimax-h3", "minimax-h3", "p_vod", "点播VOD"
	case name == "wan3.0-video":
		return "wan3.0-video", "wan3.0-video", "p_vod", "点播VOD"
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
	case name == "kling-video-v3" || name == "minimax-music-v3.0" || name == "hy-image-v3" ||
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

// BuildUpstreamMarginReport assembles the Tencent Cloud monthly per-model margin
// reconciliation report, joining local DB net consumption, live Tencent Cloud
// billing detail, and optional Feishu contract metadata.
func BuildUpstreamMarginReport(
	ctx context.Context,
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

	usages, err := model.LoadTencentWindowConsumption(startTime.Unix(), endTime.Unix())
	if err != nil {
		return UpstreamMarginReport{}, err
	}

	bill, billErr := FetchTencentMonthBill(ctx, month, forceRefresh)
	contracts := model.FetchBusinessUpstreamContracts(ctx, forceRefresh)

	return ReconcileTencentUpstreamMargin(month, loc.String(), usages, bill, billErr, contracts), nil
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
	qpu := quotaPerUnitCNY()
	report := UpstreamMarginReport{
		Provider:     "tencent",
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
		Notes: []string{
			"消耗口径已扣减任务退费（LogTypeRefund），与模型实扣金额一致。",
			"账单成本按腾讯云折后金额（未扣代金券）核算毛利，真实反映模型定价健康度；代金券抵扣与现金实付单独列示。",
			"自建 H3 的 CVM GPU 租机与基础存储/服务器费用已从按量 API 模型毛利中拆出单独展示。",
		},
	}

	switch {
	case billErr == nil:
		readyLabel := "出账中（实时累计）"
		if bill.Ready {
			readyLabel = "已正式出账"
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
	case errors.Is(billErr, ErrTencentBillingUnconfigured):
		report.BillStatus = UpstreamMarginBillStatus{
			Configured: false,
			Available:  false,
			ReadyLabel: "未配置腾讯云账单密钥",
			Error:      "服务器未配置 TENCENT_BILLING_SECRET_ID_FILE / TENCENT_BILLING_SECRET_KEY_FILE（或 COS_SECRET_*_FILE），当前仅展示平台净消耗。",
		}
	default:
		report.BillStatus = UpstreamMarginBillStatus{
			Configured: true,
			Available:  false,
			ReadyLabel: "账单拉取失败",
			Error:      fmt.Sprintf("拉取腾讯云账单失败：%v", billErr),
		}
	}

	// Build lookup map of Tencent contracts by canonical model key and upstream code.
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
		if !strings.Contains(item.Provider, "腾讯") {
			continue
		}
		if key, _, _, _ := CanonicalTencentModelKey(item.ModelOrFeature); key != "" {
			putContract(contractByModel, key, item)
		}
		if code := strings.ToLower(strings.TrimSpace(item.UpstreamCode)); code != "" {
			putContract(contractByCode, code, item)
		}
	}

	// 1. Aggregate local DB usage into canonical model buckets & separate self-hosted GPU models.
	// Convert USD-billed logs (global market / billing_currency=USD) into CNY using the business FX rate.
	usdCNYRate := model.BusinessUSDExchangeRate()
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
		key, label, lineCode, lineName := CanonicalTencentModelKey(u.ModelName)
		row, ok := modelMap[key]
		if !ok {
			row = &UpstreamMarginModelRow{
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

	// 2. Join Tencent Cloud Billing Detail buckets onto canonical model rows.
	apiProductSet := map[string]bool{"p_vod": true, "p_vts": true, "p_maas": true}
	if billErr == nil {
		for key, bucket := range bill.ModelBuckets {
			row, ok := modelMap[key]
			if !ok {
				_, label, _, _ := CanonicalTencentModelKey(key)
				if label == "" {
					label = key
				}
				row = &UpstreamMarginModelRow{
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
			row.BilledDiscount = bucket.WeightedDiscount
			subs := append([]TencentBillSubItem(nil), bucket.SubItems...)
			sort.Slice(subs, func(i, j int) bool {
				return math.Abs(subs[i].RealCostCNY) > math.Abs(subs[j].RealCostCNY)
			})
			row.SubItems = subs
		}

		for _, prod := range bill.Products {
			if apiProductSet[prod.BusinessCode] {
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

		if billErr == nil {
			row.GrossProfitCNY = roundMoney2(row.NetCNY - row.RealCostCNY)
			if row.NetCNY > 0.0001 {
				rate := roundMoney4((row.NetCNY - row.RealCostCNY) / row.NetCNY)
				row.GrossMarginRate = &rate
			}
		}

		// Evaluate anomalies & status (component-level + bucket-level discount audit).
		discountMismatch := false
		unverifiableDiscount := false
		if billErr == nil && row.ContractDiscount != nil && row.RealCostCNY > 0.0001 {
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
			pl = &UpstreamMarginProductLine{Code: lineCode, Name: lineName}
			productRollups[lineCode] = pl
		}
		pl.ModelCount++
		pl.Calls += row.Calls
		pl.NetCNY += row.NetCNY
		pl.ListCostCNY += row.ListCostCNY
		pl.RealCostCNY += row.RealCostCNY
		pl.CashPayCNY += row.CashPayCNY
		pl.VoucherPayCNY += row.VoucherPayCNY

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
	if billErr == nil {
		report.APISummary.GrossProfitCNY = roundMoney2(report.APISummary.NetCNY - report.APISummary.RealCostCNY)
		if report.APISummary.NetCNY > 0.0001 {
			rate := roundMoney4((report.APISummary.NetCNY - report.APISummary.RealCostCNY) / report.APISummary.NetCNY)
			report.APISummary.GrossMarginRate = &rate
		}
	}

	lineOrder := map[string]int{"p_vod": 1, "p_maas": 2, "p_vts": 3}
	for _, pl := range productRollups {
		pl.NetCNY = roundMoney2(pl.NetCNY)
		pl.ListCostCNY = roundMoney2(pl.ListCostCNY)
		pl.RealCostCNY = roundMoney2(pl.RealCostCNY)
		pl.CashPayCNY = roundMoney2(pl.CashPayCNY)
		pl.VoucherPayCNY = roundMoney2(pl.VoucherPayCNY)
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
		oi := lineOrder[report.ProductLines[i].Code]
		oj := lineOrder[report.ProductLines[j].Code]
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
