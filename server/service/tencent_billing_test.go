package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestClassifyTencentBillRow(t *testing.T) {
	tests := []struct {
		code     string
		rid      string
		pinfo    string
		item     string
		wantKey  string
		wantCode string
	}{
		{"p_vod", "1000000001_aigc_video_vega15pro_480_daily", "", "AI视频处理", "seedance-2.5", "vega15pro"},
		{"p_vod", "1000000001_aigc_video_vega15flash_480_daily", "", "AI视频处理", "seedance-2.5-flash", "vega15flash"},
		{"p_vod", "1000000001_aigc_video_sv25flash_referoutput_1080_daily", "", "AI视频处理", "seedance-2.5-flash", "sv25flash"},
		{"p_vod", "1000000001_aigc_video_sv25flash_referinput_1080_daily", "", "AI视频处理", "seedance-2.5-flash", "sv25flash"},
		{"p_vod", "1000000001_aigc_video_vega1pro_720_daily", "", "AI视频处理", "seedance-2.0", "vega1pro"},
		{"p_vod", "1000000001_aigc_video_vega1lite_768_daily", "", "AI视频处理", "minimax-h3", "vega1lite"},
		{"p_vod", "1000000001_aigc_video_wan3_720_daily", "", "大模型视频处理", "wan3.0-video", "wan3"},
		{"p_vod", "1000000001_aigc_video_pixversev7_1080_daily", "", "AI视频处理", "pixverse-v7", "pixversev7"},
		{"p_vod", "1000000001_aigc_image_ogimage25_medium_1k_daily", "", "大模型图片处理", "gpt-image-2.5", "ogimage25"},
		{"p_vod", "1000000001_aigc_image_mjv82_1k_daily", "", "大模型图片处理", "midjourney-v8.2", "mjv82"},
		{"p_vod", "1000000001_aigc_video_futuremodel_1080_daily", "", "AI视频处理", "vod:futuremodel", "futuremodel"},
		{"p_vts", "vts-fixture-0", "媒体AI功能: 去字幕 / 媒体属性: 720P", "媒体AI", "video-subtitle-erase", "去字幕"},
		{"p_vts", "vts-fixture-0", "媒体AI功能: 智能擦除-至尊版 / 媒体属性: 2K", "媒体AI", "video-subtitle-erase-mega", "智能擦除-至尊版"},
		{"p_vts", "vts-fixture-0", "媒体属性: 1080P 30FPS / 视频增强能力: 大模型增强", "视频增强", "tencent-video-enhance", "视频增强"},
		{"p_vts", "vts-fixture-0", "编码标准&分辨率: h264 4k", "视频处理-极速高清", "tencent-video-enhance", "视频增强"},
		{"p_vts", "vts-fixture-0", "媒体AI功能: OCR提取字幕 / 媒体属性: 720P", "媒体AI", "mps-ocr-subtitle", "OCR提取字幕"},
		{"p_maas", "kling-video-v3", "可灵模型版本: 可灵3.0-720P", "可灵视频生成", "kling-video-v3", "kling-video-v3"},
		{"p_maas", "custom-model-sa-1.0", "VS模型版本: custom-model-sa-1.0", "VS语音合成", "seed-audio-1.0", "custom-model-sa-1.0"},
	}
	for _, tc := range tests {
		key, code, _ := ClassifyTencentBillRow(tc.code, tc.rid, tc.pinfo, tc.item)
		require.Equal(t, tc.wantKey, key, "case %+v", tc)
		require.Equal(t, tc.wantCode, code, "case %+v", tc)
	}
}

func TestFetchTencentMonthBillAndCaching(t *testing.T) {
	ResetTencentBillingCache()
	t.Cleanup(ResetTencentBillingCache)

	var summaryCalls, detailCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 Credential=AKIDtest0000000000000000000000000001/") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		action := r.Header.Get("X-TC-Action")
		switch action {
		case "DescribeBillSummaryByProduct":
			summaryCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"Ready": 1,
					"SummaryTotal": map[string]string{
						"TotalCost":        "1300.00",
						"RealTotalCost":    "1200.00",
						"CashPayAmount":    "1100.00",
						"VoucherPayAmount": "100.00",
					},
					"SummaryOverview": []map[string]string{
						{"BusinessCode": "p_vod", "BusinessCodeName": "点播VOD", "TotalCost": "1000.00", "RealTotalCost": "1000.00", "CashPayAmount": "900.00", "VoucherPayAmount": "100.00", "RealTotalCostRatio": "83.33"},
						{"BusinessCode": "p_cvm", "BusinessCodeName": "云服务器CVM", "TotalCost": "300.00", "RealTotalCost": "200.00", "CashPayAmount": "200.00", "VoucherPayAmount": "0.00", "RealTotalCostRatio": "16.67"},
					},
				},
			})
		case "DescribeBillDetail":
			detailCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"Total": 2,
					"DetailSet": []map[string]any{
						{
							"ResourceId": "1000000001_aigc_video_vega15pro_480_daily",
							"PriceInfo":  []string{},
							"ComponentSet": []map[string]string{
								{"ItemCodeName": "AI视频处理", "Discount": "1", "Cost": "600.00", "RealCost": "600.00", "CashPayAmount": "550.00", "VoucherPayAmount": "50.00"},
							},
						},
						{
							"ResourceId": "1000000001_aigc_video_wan3_720_daily",
							"PriceInfo":  []string{},
							"ComponentSet": []map[string]string{
								{"ItemCodeName": "大模型视频处理", "Discount": "1", "Cost": "400.00", "RealCost": "400.00", "CashPayAmount": "350.00", "VoucherPayAmount": "50.00"},
							},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	sidPath := filepath.Join(dir, "sid")
	skPath := filepath.Join(dir, "sk")
	require.NoError(t, os.WriteFile(sidPath, []byte("AKIDtest0000000000000000000000000001\n"), 0o600))
	require.NoError(t, os.WriteFile(skPath, []byte("SECRETtest00000000000000000000000001\n"), 0o600))

	t.Setenv("TENCENT_BILLING_ENDPOINT", srv.URL)
	t.Setenv("TENCENT_BILLING_SECRET_ID", "")
	t.Setenv("TENCENT_BILLING_SECRET_KEY", "")
	t.Setenv("TENCENT_BILLING_SECRET_ID_FILE", sidPath)
	t.Setenv("TENCENT_BILLING_SECRET_KEY_FILE", skPath)
	t.Setenv("COS_SECRET_ID", "")
	t.Setenv("COS_SECRET_KEY", "")
	t.Setenv("COS_SECRET_ID_FILE", "")
	t.Setenv("COS_SECRET_KEY_FILE", "")

	bill, err := FetchTencentMonthBill(context.Background(), "2026-11", false)
	require.NoError(t, err)
	require.True(t, bill.Ready)
	require.False(t, bill.Cached)
	require.InDelta(t, 1200.00, bill.SummaryTotal.RealCostCNY, 0.01)
	require.Contains(t, bill.ModelBuckets, "seedance-2.5")
	require.Contains(t, bill.ModelBuckets, "wan3.0-video")
	// Prefix stripped from ResourceId
	require.Equal(t, "aigc_video_vega15pro_480_daily", bill.ModelBuckets["seedance-2.5"].SubItems[0].ResourceID)

	// Cached second call does not hit upstream
	cachedBill, err := FetchTencentMonthBill(context.Background(), "2026-11", false)
	require.NoError(t, err)
	require.True(t, cachedBill.Cached)
	require.Equal(t, int32(1), summaryCalls.Load())
	require.Equal(t, int32(1), detailCalls.Load())

	// Force refresh bypasses cache
	refreshedBill, err := FetchTencentMonthBill(context.Background(), "2026-11", true)
	require.NoError(t, err)
	require.False(t, refreshedBill.Cached)
	require.Equal(t, int32(2), summaryCalls.Load())
}

func TestReconcileTencentUpstreamMarginFlagsAnomaliesAndSplitsCVM(t *testing.T) {
	prevQPU := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prevQPU })

	d1 := 1.0
	d05 := 0.5
	d08 := 0.8
	bill := TencentMonthBill{
		Month: "2026-11",
		Ready: true,
		SummaryTotal: TencentBillProductSummary{
			ListCostCNY:   2500,
			RealCostCNY:   1500,
			CashPayCNY:    1300,
			VoucherPayCNY: 200,
		},
		Products: []TencentBillProductSummary{
			{BusinessCode: "p_vod", BusinessCodeName: "点播VOD", ListCostCNY: 400, RealCostCNY: 400, CashPayCNY: 350, VoucherPayCNY: 50},
			{BusinessCode: "p_vts", BusinessCodeName: "媒体处理MPS", ListCostCNY: 100, RealCostCNY: 100, CashPayCNY: 100, VoucherPayCNY: 0},
			{BusinessCode: "p_cvm", BusinessCodeName: "云服务器CVM", ListCostCNY: 2000, RealCostCNY: 1000, CashPayCNY: 850, VoucherPayCNY: 150},
		},
		ModelBuckets: map[string]*TencentBillModelBucket{
			"wan3.0-video": {
				ModelKey: "wan3.0-video", ProductLine: "p_vod", ProductLineName: "点播VOD", UpstreamCode: "wan3",
				ListCostCNY: 400, RealCostCNY: 400, CashPayCNY: 350, VoucherPayCNY: 50, WeightedDiscount: &d1,
			},
			"video-subtitle-erase-mega": {
				ModelKey: "video-subtitle-erase-mega", ProductLine: "p_vts", ProductLineName: "媒体处理MPS", UpstreamCode: "智能擦除-至尊版",
				ListCostCNY: 100, RealCostCNY: 100, CashPayCNY: 100, VoucherPayCNY: 0, WeightedDiscount: &d1,
			},
		},
	}

	usages := []model.UpstreamChannelModelUsage{
		{ChannelID: 459, ModelName: "wan3.0-video", Calls: 10, GrossQuota: 500 * 500000, RefundQuota: 200 * 500000, NetQuota: 300 * 500000, CustomerNet: 300 * 500000},
		{ChannelID: 527, ModelName: "video-subtitle-erase-mega", Calls: 5, GrossQuota: 80 * 500000, RefundQuota: 0, NetQuota: 80 * 500000, CustomerNet: 80 * 500000},
		{ChannelID: 533, ModelName: "minimax-h3-beeftv", Calls: 20, GrossQuota: 600 * 500000, NetQuota: 600 * 500000, CustomerNet: 600 * 500000, IsSelfHostedVM: true},
	}
	contracts := model.BusinessUpstreamContractsSnapshot{
		Configured: true,
		Available:  true,
		Items: []model.BusinessUpstreamContract{
			{Provider: "腾讯云", ModelOrFeature: "wan3.0-video", UpstreamCode: "wan3", ContractDiscount: &d08, ConcurrencyLimit: "20 并发"},
			{Provider: "腾讯云", ModelOrFeature: "video-subtitle-erase-mega", UpstreamCode: "智能擦除-至尊版", ContractDiscount: &d05},
		},
	}

	report := ReconcileTencentUpstreamMargin("2026-11", "Asia/Shanghai", usages, bill, nil, contracts)
	// CVM self-hosted usage separated from pay-as-you-go API models
	require.InDelta(t, 380.0, report.APISummary.NetCNY, 0.01)
	require.InDelta(t, 500.0, report.APISummary.RealCostCNY, 0.01)
	require.InDelta(t, 600.0, report.Infrastructure.SelfHostedNetCNY, 0.01)
	require.InDelta(t, 1000.0, report.Infrastructure.TotalRealCostCNY, 0.01)

	// Both models flagged for discount mismatch & negative margin
	require.Equal(t, 2, report.APISummary.DiscountMismatchCount)
	require.Equal(t, 2, report.APISummary.NegativeMarginCount)
	require.Equal(t, 2, report.APISummary.AnomalyCount)
	require.Equal(t, "discount_mismatch", report.Models[0].Status)
	require.Equal(t, "20 并发", report.Models[0].ConcurrencyLimit)
}

func TestDefaultUpstreamReviewMonth(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	require.Equal(t, "2026-11", DefaultUpstreamReviewMonth(time.Date(2026, 12, 3, 1, 0, 0, 0, loc), loc))
	require.Equal(t, "2026-12", DefaultUpstreamReviewMonth(time.Date(2026, 12, 6, 1, 0, 0, 0, loc), loc))
}

func TestFetchTencentMonthBillPaginationIgnoresStaleTotal(t *testing.T) {
	ResetTencentBillingCache()
	t.Cleanup(ResetTencentBillingCache)

	var pageCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-TC-Action") {
		case "DescribeBillSummaryByProduct":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"Ready": 1,
					"SummaryTotal": map[string]string{
						"TotalCost": "102.00", "RealTotalCost": "102.00", "CashPayAmount": "102.00", "VoucherPayAmount": "0.00",
					},
					"SummaryOverview": []map[string]string{
						{"BusinessCode": "p_vod", "BusinessCodeName": "点播VOD", "TotalCost": "102.00", "RealTotalCost": "102.00", "CashPayAmount": "102.00", "VoucherPayAmount": "0.00", "RealTotalCostRatio": "100"},
					},
				},
			})
		case "DescribeBillDetail":
			var req struct {
				Offset  int    `json:"Offset"`
				Context string `json:"Context"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			call := pageCalls.Add(1)
			rows := make([]map[string]any, 0)
			if call == 1 {
				for i := 0; i < tencentBillingDetailPageSize; i++ {
					rows = append(rows, map[string]any{
						"ResourceId": "1000000001_aigc_video_wan3_720_daily",
						"ComponentSet": []map[string]string{
							{"ItemCodeName": "大模型视频处理", "Discount": "1", "Cost": "1.00", "RealCost": "1.00", "CashPayAmount": "1.00", "VoucherPayAmount": "0.00"},
						},
					})
				}
				// Simulate Tencent 24h-cached stale Total=0 with valid Context cursor.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Response": map[string]any{"Total": 0, "Context": "cursor-page-2", "DetailSet": rows},
				})
				return
			}
			if req.Context != "cursor-page-2" || req.Offset != tencentBillingDetailPageSize {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for i := 0; i < 2; i++ {
				rows = append(rows, map[string]any{
					"ResourceId": "1000000001_aigc_video_wan3_720_daily",
					"ComponentSet": []map[string]string{
						{"ItemCodeName": "大模型视频处理", "Discount": "1", "Cost": "1.00", "RealCost": "1.00", "CashPayAmount": "1.00", "VoucherPayAmount": "0.00"},
					},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{"Total": 0, "Context": "", "DetailSet": rows},
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	sidPath := filepath.Join(dir, "sid")
	skPath := filepath.Join(dir, "sk")
	require.NoError(t, os.WriteFile(sidPath, []byte("AKIDtest0000000000000000000000000002\n"), 0o600))
	require.NoError(t, os.WriteFile(skPath, []byte("SECRETtest00000000000000000000000002\n"), 0o600))
	t.Setenv("TENCENT_BILLING_ENDPOINT", srv.URL)
	t.Setenv("TENCENT_BILLING_SECRET_ID_FILE", sidPath)
	t.Setenv("TENCENT_BILLING_SECRET_KEY_FILE", skPath)

	bill, err := FetchTencentMonthBill(context.Background(), "2026-11", true)
	require.NoError(t, err)
	require.Equal(t, int32(2), pageCalls.Load())
	require.False(t, bill.DetailPartial)
	require.Contains(t, bill.ModelBuckets, "wan3.0-video")
	require.InDelta(t, 102.0, bill.ModelBuckets["wan3.0-video"].RealCostCNY, 0.01)
}

func TestCanonicalTencentModelKeyCatalogRoundTrip(t *testing.T) {
	for code, canonical := range tencentVODCodeToModel {
		key, _, _, _ := CanonicalTencentModelKey("vod:" + code)
		require.Equal(t, canonical, key, "vod:%s", code)
		key2, _, _, _ := CanonicalTencentModelKey(code)
		require.Equal(t, canonical, key2, "raw %s", code)
	}
	audioKey, _, _, _ := CanonicalTencentModelKey("custom-model-sa-1.0")
	require.Equal(t, "seed-audio-1.0", audioKey)
	m4Key, _, m4Line, _ := CanonicalTencentModelKey("minimax-m4")
	require.Equal(t, "minimax-m4", m4Key)
	require.Equal(t, "p_maas", m4Line)
}

func TestReconcileTencentUpstreamMarginReviewFixesAndWireContract(t *testing.T) {
	prevQPU := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prevQPU })

	fx := model.BusinessUSDExchangeRate()
	d05 := 0.5
	d08 := 0.8
	d10 := 1.0

	// 1. Mixed CNY + USD usage, component-level discount mismatch inside mixed bucket,
	//    unverifiable discount, and zero-revenue cost row.
	bill := TencentMonthBill{
		Month: "2026-11",
		Ready: true,
		SummaryTotal: TencentBillProductSummary{
			BusinessCode: "total", BusinessCodeName: "汇总", ListCostCNY: 600, RealCostCNY: 450, CashPayCNY: 450,
		},
		Products: []TencentBillProductSummary{
			{BusinessCode: "p_vod", BusinessCodeName: "点播VOD", ListCostCNY: 400, RealCostCNY: 250, CashPayCNY: 250},
			{BusinessCode: "p_cvm", BusinessCodeName: "云服务器CVM", ListCostCNY: 200, RealCostCNY: 200, CashPayCNY: 200},
		},
		ModelBuckets: map[string]*TencentBillModelBucket{
			"seedance-2.5": {
				ModelKey: "seedance-2.5", ProductLine: "p_vod", ProductLineName: "点播VOD", UpstreamCode: "vega15pro",
				ListCostCNY: 150, RealCostCNY: 100, CashPayCNY: 100, WeightedDiscount: &d05,
				SubItems: []TencentBillSubItem{
					{Label: "vega15pro_480p", ResourceID: "vega15pro_480p", ItemCodeName: "AI视频处理", Discount: &d05, ListCostCNY: 100, RealCostCNY: 50, RowCount: 2},
					{Label: "vega15pro_720p", ResourceID: "vega15pro_720p", ItemCodeName: "AI视频处理", Discount: &d10, ListCostCNY: 50, RealCostCNY: 50, RowCount: 1},
				},
			},
			"unverifiable-model": {
				ModelKey: "unverifiable-model", ProductLine: "p_vod", ProductLineName: "点播VOD", UpstreamCode: "unver",
				ListCostCNY: 0, RealCostCNY: 50, CashPayCNY: 50, WeightedDiscount: nil,
			},
			"zero-rev-model": {
				ModelKey: "zero-rev-model", ProductLine: "p_vod", ProductLineName: "点播VOD", UpstreamCode: "zrev",
				ListCostCNY: 100, RealCostCNY: 100, CashPayCNY: 100, WeightedDiscount: &d10,
			},
		},
	}
	usages := []model.UpstreamChannelModelUsage{
		{ChannelID: 1, ModelName: "seedance-2.5", Currency: "CNY", Calls: 2, GrossQuota: 100 * 500000, NetQuota: 100 * 500000, CustomerNet: 100 * 500000},
		{ChannelID: 1, ModelName: "seedance-2.5", Currency: "USD", Calls: 1, GrossQuota: 10 * 500000, NetQuota: 10 * 500000, CustomerNet: 10 * 500000},
		{ChannelID: 1, ModelName: "unverifiable-model", Currency: "CNY", Calls: 1, GrossQuota: 200 * 500000, NetQuota: 200 * 500000, CustomerNet: 200 * 500000},
	}
	contracts := model.BusinessUpstreamContractsSnapshot{
		Configured: true,
		Available:  true,
		Items: []model.BusinessUpstreamContract{
			{Provider: "腾讯云", ModelOrFeature: "seedance-2.5", UpstreamCode: "vega15pro", ContractDiscount: &d05},
			{Provider: "腾讯云", ModelOrFeature: "unverifiable-model", UpstreamCode: "unver", ContractDiscount: &d08},
		},
	}

	report := ReconcileTencentUpstreamMargin("2026-11", "Asia/Shanghai", usages, bill, nil, contracts)
	byKey := map[string]UpstreamMarginModelRow{}
	for _, m := range report.Models {
		byKey[m.Key] = m
	}

	// Mixed CNY + USD converted accurately
	require.InDelta(t, 100.0+10.0*fx, byKey["seedance-2.5"].NetCNY, 0.02)
	// Component-level 1.0x caught despite bucket weighted discount 0.5x
	require.Equal(t, "discount_mismatch", byKey["seedance-2.5"].Status)

	// Unverifiable discount is marked pending (NOT counted as AnomalyCount)
	require.Equal(t, "pending", byKey["unverifiable-model"].Status)
	require.NotEmpty(t, byKey["unverifiable-model"].AnomalyReasons)

	// Zero-revenue row has negative profit, nil margin rate (never fake -1.0), and status=negative
	require.Equal(t, "negative", byKey["zero-rev-model"].Status)
	require.Nil(t, byKey["zero-rev-model"].GrossMarginRate)
	require.InDelta(t, -100.0, byKey["zero-rev-model"].GrossProfitCNY, 0.01)

	// AnomalyCount matches discount_mismatch + negative rows only (2 rows, excluding pending)
	require.Equal(t, 2, report.APISummary.AnomalyCount)

	// Wire JSON contract matches frontend expectations (business_code, business_code_name, label, item_code_name)
	raw, err := json.Marshal(report)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(raw, &wire))
	infra := wire["infrastructure"].(map[string]any)
	infraItems := infra["items"].([]any)
	require.Len(t, infraItems, 1)
	firstInfra := infraItems[0].(map[string]any)
	require.Equal(t, "p_cvm", firstInfra["business_code"])
	require.Equal(t, "云服务器CVM", firstInfra["business_code_name"])

	// 2. When billErr != nil, GrossProfitCNY must stay 0 and GrossMarginRate must stay nil (never 1.0).
	errReport := ReconcileTencentUpstreamMargin("2026-11", "Asia/Shanghai", usages, TencentMonthBill{}, errors.New("upstream 503"), contracts)
	require.False(t, errReport.BillStatus.Available)
	require.Equal(t, 0.0, errReport.APISummary.GrossProfitCNY)
	require.Nil(t, errReport.APISummary.GrossMarginRate)
	for _, m := range errReport.Models {
		require.Equal(t, 0.0, m.GrossProfitCNY)
		require.Nil(t, m.GrossMarginRate)
		require.Equal(t, "pending", m.Status)
	}
}
