package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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

func TestBytePlusV4SignatureVectorAndDefaultRegion(t *testing.T) {
	fixedTime := time.Date(2026, 11, 15, 8, 30, 0, 0, time.UTC)
	body := []byte(`{"BillPeriod":"2026-11","Limit":100,"Offset":0}`)
	ak := "AKTPtest0000000000000000000000000001"
	sk := "SECRETtest00000000000000000000000001"
	query := "Action=ListBillOverviewByProd&Version=2022-01-01"

	xDate, xContentSHA256, auth := buildBytePlusV4Signature(
		fixedTime, "OPEN.BYTEPLUSAPI.COM", defaultBytePlusBillingRegion, bytePlusBillingService, query, ak, sk, body,
	)
	require.Equal(t, "20261115T083000Z", xDate)
	require.Contains(t, auth, "Credential="+ak+"/20261115/ap-singapore-1/billing/request")

	// Independently compute expected HMAC-SHA256 signature per BytePlus v4 spec.
	bodySum := sha256.Sum256(body)
	wantBodyHex := hex.EncodeToString(bodySum[:])
	require.Equal(t, wantBodyHex, xContentSHA256)

	cr := "POST\n/\n" + query + "\ncontent-type:application/json\nhost:open.byteplusapi.com\nx-content-sha256:" + wantBodyHex + "\nx-date:20261115T083000Z\n\ncontent-type;host;x-content-sha256;x-date\n" + wantBodyHex
	crSum := sha256.Sum256([]byte(cr))
	sts := "HMAC-SHA256\n20261115T083000Z\n20261115/ap-singapore-1/billing/request\n" + hex.EncodeToString(crSum[:])
	mac := func(k []byte, msg string) []byte {
		m := hmac.New(sha256.New, k)
		m.Write([]byte(msg))
		return m.Sum(nil)
	}
	wantSig := hex.EncodeToString(mac(mac(mac(mac(mac([]byte(sk), "20261115"), "ap-singapore-1"), "billing"), "request"), sts))
	require.Equal(
		t,
		"HMAC-SHA256 Credential="+ak+"/20261115/ap-singapore-1/billing/request, SignedHeaders=content-type;host;x-content-sha256;x-date, Signature="+wantSig,
		auth,
	)
}

func TestResolveBytePlusBillingEndpointValidation(t *testing.T) {
	t.Setenv("BYTEPLUS_BILLING_ENDPOINT", "")
	t.Setenv("BYTEPLUS_BILLING_REGION", "")
	ep, host, reg, loopback, err := resolveBytePlusBillingEndpoint()
	require.NoError(t, err)
	require.Equal(t, "https://open.byteplusapi.com", ep)
	require.Equal(t, "open.byteplusapi.com", host)
	require.Equal(t, "ap-singapore-1", reg)
	require.False(t, loopback)

	t.Setenv("BYTEPLUS_BILLING_ENDPOINT", "http://127.0.0.1:18080")
	_, _, _, loopback, err = resolveBytePlusBillingEndpoint()
	require.NoError(t, err)
	require.True(t, loopback)

	for _, bad := range []string{
		"http://open.byteplusapi.com",
		"https://evil.example.com",
		"https://user:pass@open.byteplusapi.com",
		"https://open.byteplusapi.com/custom/path",
		"https://open.byteplusapi.com/?foo=bar",
	} {
		t.Setenv("BYTEPLUS_BILLING_ENDPOINT", bad)
		_, _, _, _, err = resolveBytePlusBillingEndpoint()
		require.Error(t, err, "expected rejection for %s", bad)
	}
}

func TestBytePlusProductMetaAndSettlementWindow(t *testing.T) {
	apiProducts := []string{"ModelArk_video_generation", "Smart_Drawing_T2I", "ModelArk_open_source_llm", "ModelArk_audio_generation"}
	for _, p := range apiProducts {
		isAPI, _, _ := bytePlusProductMeta(p, "")
		require.True(t, isAPI, "expected API product for %s", p)
	}
	infraProducts := []string{
		"ModelArk_subscription",
		"ModelArk_subscription_pro",
		"ModelArk_gateway",
		"ModelArk_ai_gateway",
		"ModelArk_package_monthly",
		"AI_Acceleration_Gateway",
		"VPC",
	}
	for _, p := range infraProducts {
		isAPI, _, _ := bytePlusProductMeta(p, "")
		require.False(t, isAPI, "expected infra product for %s", p)
	}

	loc, _ := time.LoadLocation("Asia/Shanghai")
	// Day 2: previous month still settling.
	require.False(t, isBytePlusMonthSettled("2026-11", time.Date(2026, 12, 2, 10, 0, 0, 0, loc)))
	// Day 3: previous month settled.
	require.True(t, isBytePlusMonthSettled("2026-11", time.Date(2026, 12, 3, 10, 0, 0, 0, loc)))
	// Current month: never settled.
	require.False(t, isBytePlusMonthSettled("2026-12", time.Date(2026, 12, 15, 10, 0, 0, 0, loc)))
	// Two months ago: settled even on day 1.
	require.True(t, isBytePlusMonthSettled("2026-10", time.Date(2026, 12, 1, 10, 0, 0, 0, loc)))
}

func TestCanonicalBytePlusModelKeyAndClassifyRow(t *testing.T) {
	keyCases := []struct {
		raw      string
		wantKey  string
		wantLine string
	}{
		{"Dreamina-Seedance-2.5", "seedance-2.5", "bp_video"},
		{"seedance-2.5-portrait", "seedance-2.5", "bp_video"},
		{"Dreamina-Seedance-2.0-fast", "seedance-2.0-fast", "bp_video"},
		{"seedance-2.0-fast", "seedance-2.0-fast", "bp_video"},
		{"Dreamina-Seedance-2.0-mini", "seedance-2.0-mini", "bp_video"},
		{"Dreamina-Seedance-2.0", "seedance-2.0", "bp_video"},
		{"seedance-2.0-portrait", "seedance-2.0", "bp_video"},
		{"Dola-Seedream-5.5", "seedream-5.5", "bp_image"},
		{"dola-seedream-5-5-261028", "seedream-5.5", "bp_image"},
		{"Dola-Seedream-5.0-Pro", "seedream-5.0-pro", "bp_image"},
		{"dola-seedream-5-0-pro-260628", "seedream-5.0-pro", "bp_image"},
		{"Dola-Seedream-5.0-flash", "seedream-5.0-flash", "bp_image"},
		{"dola-seedream-5-0-flash-260915", "seedream-5.0-flash", "bp_image"},
		{"Seedream 5.0-Lite", "seedream-5.0-lite", "bp_image"},
		{"seedream-5-0-260128", "seedream-5.0-lite", "bp_image"},
		{"dola-seedream-5-0-lite", "seedream-5.0-lite", "bp_image"},
		{"DeepSeek-V4.1-flash", "deepseek-v4.1-flash", "bp_llm"},
		{"DeepSeek-V4-pro-0813", "deepseek-v4-pro", "bp_llm"},
		{"GLM-5.3-Flash", "glm-5.3-flash", "bp_llm"},
		{"seed-audio-1.5", "seed-audio-1.5", "bp_audio"},
	}
	for _, tc := range keyCases {
		gotKey, _, gotLine, _ := CanonicalBytePlusModelKey(tc.raw)
		require.Equal(t, tc.wantKey, gotKey, "raw=%s", tc.raw)
		require.Equal(t, tc.wantLine, gotLine, "raw=%s", tc.raw)
	}

	k, code, sub := ClassifyBytePlusBillRow("ModelArk_video_generation", "ModelArk视频生成", "Dreamina-Seedance-2.0-fast", "视频生成-含视频输入")
	require.Equal(t, "seedance-2.0-fast", k)
	require.Equal(t, "Dreamina-Seedance-2.0-fast", code)
	require.Equal(t, "视频生成-含视频输入", sub)

	// Generic ConfigName must fall through to known model in Element.
	ek, ecode, esub := ClassifyBytePlusBillRow("ModelArk_video_generation", "ModelArk视频生成", "Default", "Dreamina-Seedance-2.0-mini")
	require.Equal(t, "seedance-2.0-mini", ek)
	require.Equal(t, "Dreamina-Seedance-2.0-mini", ecode)
	require.Equal(t, "Dreamina-Seedance-2.0-mini", esub)

	// Generic ConfigName + distinct unknown Elements must NOT collapse into one key.
	uk1, _, _ := ClassifyBytePlusBillRow("ModelArk_video_generation", "ModelArk视频生成", "Default", "CustomTierA")
	uk2, _, _ := ClassifyBytePlusBillRow("ModelArk_video_generation", "ModelArk视频生成", "Default", "CustomTierB")
	require.NotEqual(t, uk1, uk2)

	fk, fcode, fsub := ClassifyBytePlusBillRow("ModelArk_new_service", "新模型服务", "", "")
	require.Equal(t, "bp:modelark_new_service", fk)
	require.Equal(t, "新模型服务", fcode)
	require.Equal(t, "新模型服务", fsub)
}

func TestFetchBytePlusMonthBillAggregationPaginationAndErrors(t *testing.T) {
	ResetBytePlusBillingCache()
	t.Cleanup(ResetBytePlusBillingCache)

	var overviewCalls, detailCalls atomic.Int32
	var mode atomic.Int32 // 0=normal, 1=403 structured error, 2=502 raw HTML

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ResponseMetadata": map[string]any{
					"Error": map[string]string{
						"Code":    "AccessDenied",
						"Message": "missing BillingCenterReadOnlyAccess",
					},
				},
			})
			return
		case 2:
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html><body>INTERNAL-PROXY-SECRET-DO-NOT-LEAK</body></html>"))
			return
		}

		// Verify default signing region is ap-singapore-1.
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "HMAC-SHA256 Credential=AKTPtest0000000000000000000000000001/") ||
			!strings.Contains(auth, "/ap-singapore-1/billing/request") ||
			r.Header.Get("X-Date") == "" ||
			r.Header.Get("X-Content-Sha256") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		action := r.URL.Query().Get("Action")
		switch action {
		case "ListBillOverviewByProd":
			overviewCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Result": map[string]any{
					"Total": 5,
					"List": []map[string]string{
						// Two BillingMode rows for the same Product must aggregate into 1 product entry.
						{
							"Product": "ModelArk_video_generation", "ProductZh": "ModelArk视频生成",
							"BillingMode": "PostPaid", "Currency": "USD",
							"OriginalBillAmount": "150.00", "DiscountBillAmount": "75.00",
							"CouponAmount": "5.00", "PayableAmount": "70.00", "PosttaxAmount": "70.00",
						},
						{
							"Product": "ModelArk_video_generation", "ProductZh": "ModelArk视频生成",
							"BillingMode": "Adjustment", "Currency": "USD",
							"OriginalBillAmount": "50.00", "DiscountBillAmount": "50.00",
							"CouponAmount": "5.00", "PayableAmount": "45.00", "PosttaxAmount": "45.00",
						},
						// CNY-denominated row must NOT be multiplied by USD FX.
						{
							"Product": "Smart_Drawing_T2I", "ProductZh": "Seedream生图",
							"BillingMode": "PostPaid", "Currency": "CNY",
							"OriginalBillAmount": "70.00", "DiscountBillAmount": "70.00",
							"CouponAmount": "0.00", "PayableAmount": "70.00", "PosttaxAmount": "70.00",
						},
						// Subscription & gateway must both be isolated into Infrastructure.
						{
							"Product": "ModelArk_subscription", "ProductZh": "ModelArk包月订阅",
							"BillingMode": "PrePaid", "Currency": "USD",
							"OriginalBillAmount": "100.00", "DiscountBillAmount": "100.00",
							"CouponAmount": "100.00", "PayableAmount": "0.00", "PosttaxAmount": "0.00",
						},
						{
							"Product": "ModelArk_ai_gateway", "ProductZh": "ModelArk 网关",
							"BillingMode": "PostPaid", "Currency": "USD",
							"OriginalBillAmount": "10.00", "DiscountBillAmount": "10.00",
							"CouponAmount": "0.00", "PayableAmount": "10.00", "PosttaxAmount": "10.00",
						},
					},
				},
			})
		case "ListBillDetail":
			var req struct {
				Offset int `json:"Offset"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			detailCalls.Add(1)
			rows := make([]map[string]string, 0)
			if req.Offset == 0 {
				// 100 rows (page 1): 99 rows of 0.5x + 1 row of 1.0x -> must NOT merge different discounts.
				for i := 0; i < 99; i++ {
					rows = append(rows, map[string]string{
						"Product": "ModelArk_video_generation", "ProductZh": "ModelArk视频生成",
						"Currency": "USD", "ConfigName": "Dreamina-Seedance-2.0-fast",
						"Element": "视频生成-不含视频输入", "Unit": "千tokens", "Count": "10", "Price": "0.10",
						"OriginalBillAmount": "1.00", "DiscountBillAmount": "0.50",
						"CouponAmount": "0.00", "PayableAmount": "0.50", "PosttaxAmount": "0.50",
					})
				}
				rows = append(rows, map[string]string{
					"Product": "ModelArk_video_generation", "ProductZh": "ModelArk视频生成",
					"Currency": "USD", "ConfigName": "Dreamina-Seedance-2.0-fast",
					"Element": "视频生成-不含视频输入", "Unit": "千tokens", "Count": "10", "Price": "0.10",
					"OriginalBillAmount": "50.00", "DiscountBillAmount": "50.00",
					"CouponAmount": "5.00", "PayableAmount": "45.00", "PosttaxAmount": "45.00",
				})
			} else {
				// Page 2: CNY row + gateway row (must be skipped from API buckets).
				rows = append(rows,
					map[string]string{
						"Product": "Smart_Drawing_T2I", "ProductZh": "Seedream生图",
						"Currency": "CNY", "ConfigName": "Dola-Seedream-5.5",
						"Element": "生成张数", "Unit": "张", "Count": "100", "Price": "0.70",
						"OriginalBillAmount": "70.00", "DiscountBillAmount": "70.00",
						"CouponAmount": "0.00", "PayableAmount": "70.00", "PosttaxAmount": "70.00",
					},
					map[string]string{
						"Product": "ModelArk_ai_gateway", "ProductZh": "ModelArk 网关",
						"Currency": "USD", "ConfigName": "Gateway-Default",
						"Element":            "请求次数",
						"OriginalBillAmount": "10.00", "DiscountBillAmount": "10.00",
						"CouponAmount": "0.00", "PayableAmount": "10.00", "PosttaxAmount": "10.00",
					},
				)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Result": map[string]any{"Total": 102, "List": rows},
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	akPath := filepath.Join(dir, "ak")
	skPath := filepath.Join(dir, "sk")
	require.NoError(t, os.WriteFile(akPath, []byte("AKTPtest0000000000000000000000000001\n"), 0o600))
	require.NoError(t, os.WriteFile(skPath, []byte("SECRETtest00000000000000000000000001\n"), 0o600))

	t.Setenv("BYTEPLUS_BILLING_ENDPOINT", srv.URL)
	t.Setenv("BYTEPLUS_BILLING_REGION", "") // assert default ap-singapore-1
	t.Setenv("BYTEPLUS_BILLING_ACCESS_KEY", "")
	t.Setenv("BYTEPLUS_BILLING_SECRET_KEY", "")
	t.Setenv("BYTEPLUS_BILLING_ACCESS_KEY_FILE", akPath)
	t.Setenv("BYTEPLUS_BILLING_SECRET_KEY_FILE", skPath)

	fx := model.BusinessUSDExchangeRate()
	bill, err := FetchBytePlusMonthBill(context.Background(), "2026-11", false)
	require.NoError(t, err)
	require.False(t, bill.Cached)
	require.False(t, bill.DetailPartial)
	require.Equal(t, int32(1), overviewCalls.Load())
	require.Equal(t, int32(2), detailCalls.Load())

	// Overview aggregated duplicate Product rows -> 4 distinct products (no duplicate BusinessCode).
	require.Len(t, bill.Products, 4)
	prodCodes := map[string]TencentBillProductSummary{}
	for _, p := range bill.Products {
		prodCodes[p.BusinessCode] = p
	}
	require.InDelta(t, 125.0, prodCodes["ModelArk_video_generation"].RealCostUSD, 0.01)
	require.InDelta(t, 70.0, prodCodes["Smart_Drawing_T2I"].RealCostCNY, 0.01)
	require.Equal(t, 0.0, prodCodes["Smart_Drawing_T2I"].RealCostUSD)

	// Gateway row must NOT enter API model buckets.
	require.NotContains(t, bill.ModelBuckets, "gateway-default")
	require.Contains(t, bill.ModelBuckets, "seedance-2.0-fast")
	require.Contains(t, bill.ModelBuckets, "seedream-5.5")
	// CNY row was NOT multiplied by FX.
	require.InDelta(t, 70.0, bill.ModelBuckets["seedream-5.5"].RealCostCNY, 0.01)

	// Mixed 0.5x (99 merged rows with summed count 990) and 1.0x (1 row) kept as 2 distinct SubItems!
	fast := bill.ModelBuckets["seedance-2.0-fast"]
	require.Len(t, fast.SubItems, 2)
	var sawHalf, sawFull bool
	for _, sub := range fast.SubItems {
		require.NotNil(t, sub.Discount)
		if *sub.Discount < 0.6 {
			sawHalf = true
			require.Equal(t, 99, sub.RowCount)
			require.Equal(t, "990 千tokens × $0.10", sub.ItemCodeName)
			require.InDelta(t, 49.5*fx, sub.RealCostCNY, 0.05)
		} else if *sub.Discount > 0.99 {
			sawFull = true
			require.Equal(t, 1, sub.RowCount)
			require.InDelta(t, 50.0*fx, sub.RealCostCNY, 0.05)
		}
	}
	require.True(t, sawHalf && sawFull, "expected both 0.5x and 1.0x sub-items preserved")

	// Cached second call does not re-hit upstream.
	cachedBill, err := FetchBytePlusMonthBill(context.Background(), "2026-11", false)
	require.NoError(t, err)
	require.True(t, cachedBill.Cached)
	require.Equal(t, int32(1), overviewCalls.Load())

	// 403 structured error decodes ResponseMetadata.Error cleanly.
	mode.Store(1)
	_, err = FetchBytePlusMonthBill(context.Background(), "2026-10", true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "AccessDenied")
	require.Contains(t, err.Error(), "BillingCenterReadOnlyAccess")

	// 502 raw HTML does NOT leak raw response body into error string.
	mode.Store(2)
	_, err = FetchBytePlusMonthBill(context.Background(), "2026-09", true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "HTTP 502")
	require.NotContains(t, err.Error(), "INTERNAL-PROXY-SECRET-DO-NOT-LEAK")
}

func TestReconcileBytePlusAndMergeAllUpstreamMargin(t *testing.T) {
	prevQPU := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prevQPU })

	const fx = 7.0
	d05 := 0.5
	d08 := 0.8
	d10 := 1.0

	bpBill := TencentMonthBill{
		Month:        "2026-11",
		Currency:     "USD",
		ExchangeRate: fx,
		Ready:        true,
		SummaryTotal: TencentBillProductSummary{
			BusinessCode: "total", BusinessCodeName: "BytePlus 账单合计",
			ListCostUSD: 360, RealCostUSD: 260, CashPayUSD: 145, VoucherPayUSD: 115,
			ListCostCNY: 360 * fx, RealCostCNY: 260 * fx, CashPayCNY: 145 * fx, VoucherPayCNY: 115 * fx,
		},
		Products: []TencentBillProductSummary{
			{BusinessCode: "ModelArk_video_generation", BusinessCodeName: "ModelArk视频生成", ListCostUSD: 200, RealCostUSD: 100, CashPayUSD: 90, VoucherPayUSD: 10, ListCostCNY: 1400, RealCostCNY: 700, CashPayCNY: 630, VoucherPayCNY: 70},
			{BusinessCode: "Smart_Drawing_T2I", BusinessCodeName: "Seedream生图", ListCostUSD: 50, RealCostUSD: 50, CashPayUSD: 45, VoucherPayUSD: 5, ListCostCNY: 350, RealCostCNY: 350, CashPayCNY: 315, VoucherPayCNY: 35},
			{BusinessCode: "ModelArk_subscription", BusinessCodeName: "ModelArk包月订阅", ListCostUSD: 100, RealCostUSD: 100, CashPayUSD: 0, VoucherPayUSD: 100, ListCostCNY: 700, RealCostCNY: 700, CashPayCNY: 0, VoucherPayCNY: 700},
			{BusinessCode: "ModelArk_ai_gateway", BusinessCodeName: "ModelArk 网关", ListCostUSD: 10, RealCostUSD: 10, CashPayUSD: 10, VoucherPayUSD: 0, ListCostCNY: 70, RealCostCNY: 70, CashPayCNY: 70, VoucherPayCNY: 0},
		},
		ModelBuckets: map[string]*TencentBillModelBucket{
			"seedance-2.0-fast": {
				ModelKey: "seedance-2.0-fast", ProductLine: "bp_video", ProductLineName: "ModelArk 视频", UpstreamCode: "Dreamina-Seedance-2.0-fast",
				ListCostUSD: 200, RealCostUSD: 100, CashPayUSD: 90, VoucherPayUSD: 10,
				ListCostCNY: 1400, RealCostCNY: 700, CashPayCNY: 630, VoucherPayCNY: 70,
				WeightedDiscount: &d05,
			},
			"seedream-5.5": {
				ModelKey: "seedream-5.5", ProductLine: "bp_image", ProductLineName: "Seedream 生图", UpstreamCode: "Dola-Seedream-5.5",
				ListCostUSD: 50, RealCostUSD: 50, CashPayUSD: 45, VoucherPayUSD: 5,
				ListCostCNY: 350, RealCostCNY: 350, CashPayCNY: 315, VoucherPayCNY: 35,
				WeightedDiscount: &d10,
			},
			"glm-5.3-flash": {
				ModelKey: "glm-5.3-flash", ProductLine: "bp_llm", ProductLineName: "ModelArk LLM", UpstreamCode: "GLM-5.3-Flash",
				ListCostUSD: 10, RealCostUSD: 10, CashPayUSD: 10, VoucherPayUSD: 0,
				ListCostCNY: 70, RealCostCNY: 70, CashPayCNY: 70, VoucherPayCNY: 0,
				WeightedDiscount: &d10,
			},
		},
	}

	bpUsages := []model.UpstreamChannelModelUsage{
		{ChannelID: 452, ModelName: "seedance-2.0-fast", Currency: "CNY", Calls: 10, GrossQuota: 1000 * 500000, NetQuota: 1000 * 500000, CustomerNet: 1000 * 500000},
		{ChannelID: 485, ModelName: "dola-seedream-5-5-261028", Currency: "CNY", Calls: 5, GrossQuota: 300 * 500000, NetQuota: 300 * 500000, CustomerNet: 300 * 500000},
		{ChannelID: 529, ModelName: "glm-5.3-flash", Currency: "CNY", Calls: 2, GrossQuota: 50 * 500000, NetQuota: 50 * 500000, CustomerNet: 50 * 500000},
	}

	tcBill := TencentMonthBill{
		Month: "2026-11",
		Ready: true,
		SummaryTotal: TencentBillProductSummary{
			BusinessCode: "total", BusinessCodeName: "腾讯云汇总", ListCostCNY: 500, RealCostCNY: 400, CashPayCNY: 400,
		},
		Products: []TencentBillProductSummary{
			{BusinessCode: "p_vod", BusinessCodeName: "点播VOD", ListCostCNY: 300, RealCostCNY: 200, CashPayCNY: 200},
			{BusinessCode: "p_cvm", BusinessCodeName: "云服务器CVM", ListCostCNY: 200, RealCostCNY: 200, CashPayCNY: 200},
		},
		ModelBuckets: map[string]*TencentBillModelBucket{
			"seedance-2.5": {
				ModelKey: "seedance-2.5", ProductLine: "p_vod", ProductLineName: "点播VOD", UpstreamCode: "vega15pro",
				ListCostCNY: 300, RealCostCNY: 200, CashPayCNY: 200, WeightedDiscount: &d08,
			},
		},
	}
	tcUsages := []model.UpstreamChannelModelUsage{
		{ChannelID: 459, ModelName: "seedance-2.5", Currency: "CNY", Calls: 4, GrossQuota: 500 * 500000, NetQuota: 500 * 500000, CustomerNet: 500 * 500000},
	}

	contracts := model.BusinessUpstreamContractsSnapshot{
		Configured: true,
		Available:  true,
		Items: []model.BusinessUpstreamContract{
			{Provider: "BytePlus", ModelOrFeature: "seedance-2.0-fast", ContractDiscount: &d05, ConcurrencyLimit: "30 RPM"},
			{Provider: "BytePlus", ModelOrFeature: "dola-seedream-5-5-261028", ContractDiscount: &d08},
			{Provider: "腾讯云", ModelOrFeature: "seedance-2.5", UpstreamCode: "vega15pro", ContractDiscount: &d08},
		},
	}

	bpReport := ReconcileBytePlusUpstreamMargin("2026-11", "Asia/Shanghai", bpUsages, bpBill, nil, contracts)
	require.Equal(t, "byteplus", bpReport.Provider)
	require.Equal(t, "USD", bpReport.BillCurrency)
	require.Equal(t, "历史月账单", bpReport.BillStatus.ReadyLabel)
	// BytePlus settles contracted models at ListCost * ContractDiscount (manual reconciliation):
	// - seedance-2.0-fast: list $200 * 0.5 = $100 (¥700), billed $100 -> adj ¥0
	// - seedream-5.5: list $50 * 0.8 = $40 (¥280), billed $50 (¥350) -> adj ¥70 ($10), GP = 300 - 280 = +¥20 (low_margin, NOT discount_mismatch!)
	// - glm-5.3-flash: no Feishu contract -> stays on raw API bill ¥70 ($10), GP = 50 - 70 = -¥20 (negative)
	require.InDelta(t, 1350.0, bpReport.APISummary.NetCNY, 0.01)
	require.InDelta(t, 1050.0, bpReport.APISummary.RealCostCNY, 0.01)       // 700 + 280 + 70
	require.InDelta(t, 150.0, bpReport.APISummary.RealCostUSD, 0.01)        // 100 + 40 + 10
	require.InDelta(t, 1120.0, bpReport.APISummary.BilledRealCostCNY, 0.01) // 700 + 350 + 70
	require.InDelta(t, 160.0, bpReport.APISummary.BilledRealCostUSD, 0.01)  // 100 + 50 + 10
	require.InDelta(t, 70.0, bpReport.APISummary.ContractAdjustmentCNY, 0.01)
	require.InDelta(t, 10.0, bpReport.APISummary.ContractAdjustmentUSD, 0.01)
	require.Equal(t, 2, bpReport.APISummary.ContractSettledCount)
	require.InDelta(t, 300.0, bpReport.APISummary.GrossProfitCNY, 0.01)
	// Both ModelArk_subscription and ModelArk_ai_gateway must be isolated into Infrastructure.
	require.Len(t, bpReport.Infrastructure.Items, 2)
	require.InDelta(t, 770.0, bpReport.Infrastructure.TotalRealCostCNY, 0.01)

	bpByKey := map[string]UpstreamMarginModelRow{}
	for _, m := range bpReport.Models {
		bpByKey[m.Key] = m
	}
	require.Equal(t, "normal", bpByKey["seedance-2.0-fast"].Status)
	require.Equal(t, "contract", bpByKey["seedance-2.0-fast"].SettlementMode)
	require.Equal(t, "30 RPM", bpByKey["seedance-2.0-fast"].ConcurrencyLimit)

	// seedream-5.5 settles at 0.8x contract (¥280 vs net ¥300 => +6.7% low_margin), NO discount_mismatch alarm.
	require.Equal(t, "contract", bpByKey["seedream-5.5"].SettlementMode)
	require.InDelta(t, 280.0, bpByKey["seedream-5.5"].RealCostCNY, 0.01)
	require.InDelta(t, 350.0, bpByKey["seedream-5.5"].BilledRealCostCNY, 0.01)
	require.InDelta(t, 70.0, bpByKey["seedream-5.5"].ContractAdjustmentCNY, 0.01)
	require.Equal(t, "low_margin", bpByKey["seedream-5.5"].Status)

	// glm-5.3-flash has no contract row -> falls back to raw API bill and stays flagged negative.
	require.Equal(t, "", bpByKey["glm-5.3-flash"].SettlementMode)
	require.Equal(t, "negative", bpByKey["glm-5.3-flash"].Status)
	require.Equal(t, 0, bpReport.APISummary.DiscountMismatchCount)
	require.Equal(t, 1, bpReport.APISummary.NegativeMarginCount)
	require.Equal(t, 1, bpReport.APISummary.AnomalyCount)

	// 1. Merged "all" when both clouds are healthy.
	tcReport := ReconcileTencentUpstreamMargin("2026-11", "Asia/Shanghai", tcUsages, tcBill, nil, contracts)
	// Tencent never switches to contract-price override; ContractSettledCount must remain 0.
	require.Equal(t, 0, tcReport.APISummary.ContractSettledCount)
	require.Equal(t, 0.0, tcReport.APISummary.ContractAdjustmentCNY)

	merged := MergeUpstreamMarginReports("2026-11", "Asia/Shanghai", []UpstreamMarginReport{tcReport, bpReport}, contracts)
	require.Equal(t, "all", merged.Provider)
	require.Equal(t, "MIXED", merged.BillCurrency)
	require.InDelta(t, fx, merged.ExchangeRate, 0.001)
	require.True(t, merged.BillStatus.Available)
	require.True(t, merged.BillStatus.Ready)
	require.False(t, merged.BillStatus.DetailPartial)
	require.Equal(t, 0.0, merged.APISummary.BilledNetCNY)
	require.Len(t, merged.ProviderStatuses, 2)
	require.InDelta(t, 1850.0, merged.APISummary.NetCNY, 0.01)
	require.InDelta(t, 1250.0, merged.APISummary.RealCostCNY, 0.01)
	require.InDelta(t, 1320.0, merged.APISummary.BilledRealCostCNY, 0.01)
	require.InDelta(t, 70.0, merged.APISummary.ContractAdjustmentCNY, 0.01)
	require.InDelta(t, 10.0, merged.APISummary.ContractAdjustmentUSD, 0.01)
	require.Equal(t, 2, merged.APISummary.ContractSettledCount)
	require.InDelta(t, 150.0, merged.APISummary.RealCostUSD, 0.01)
	require.InDelta(t, 600.0, merged.APISummary.GrossProfitCNY, 0.01)
	require.NotNil(t, merged.APISummary.GrossMarginRate)
	require.InDelta(t, 600.0/1850.0, *merged.APISummary.GrossMarginRate, 0.001)
	require.Len(t, merged.Infrastructure.Items, 3)

	keys := map[string]bool{}
	for _, m := range merged.Models {
		keys[m.Key] = true
	}
	require.True(t, keys["tencent:seedance-2.5"])
	require.True(t, keys["byteplus:seedance-2.0-fast"])
	require.True(t, keys["byteplus:seedream-5.5"])
	require.True(t, keys["byteplus:glm-5.3-flash"])

	// 2. Partial outage: Tencent succeeds, BytePlus billing fails.
	//    Merged GrossProfitCNY & GrossMarginRate MUST use ONLY Tencent's NetCNY (500 - 200 = 300),
	//    explicitly exposed via BilledNetCNY, NEVER inflating profit with BytePlus's unbilled NetCNY!
	bpFailed := ReconcileBytePlusUpstreamMargin("2026-11", "Asia/Shanghai", bpUsages, TencentMonthBill{}, errors.New("upstream timeout"), contracts)
	partial := MergeUpstreamMarginReports("2026-11", "Asia/Shanghai", []UpstreamMarginReport{tcReport, bpFailed}, contracts)
	require.True(t, partial.BillStatus.Available)
	require.False(t, partial.BillStatus.Ready)
	require.True(t, partial.BillStatus.DetailPartial)
	require.Contains(t, partial.BillStatus.Error, "下方毛利汇总仅计入已出账云商")
	require.InDelta(t, 1850.0, partial.APISummary.NetCNY, 0.01)
	require.InDelta(t, 500.0, partial.APISummary.BilledNetCNY, 0.01)
	require.InDelta(t, 200.0, partial.APISummary.RealCostCNY, 0.01)
	require.Equal(t, 0, partial.APISummary.ContractSettledCount)
	require.Equal(t, 0.0, partial.APISummary.ContractAdjustmentCNY)
	require.InDelta(t, 300.0, partial.APISummary.GrossProfitCNY, 0.01)
	require.NotNil(t, partial.APISummary.GrossMarginRate)
	require.InDelta(t, 300.0/500.0, *partial.APISummary.GrossMarginRate, 0.001)
}
