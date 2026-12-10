package helper

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestNanoBanana3PriceTiersAndReferences(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevEnterprise := ratio_setting.EnterpriseCNYPricebookJSON()
	prevWorkBuddy := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	prevGlobal := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevEnterprise))
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(prevWorkBuddy))
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(prevGlobal))
	})

	cny := `{
		"nano-banana-3/standard/1K": {"fixed_cny": 0.2279},
		"nano-banana-3/standard/2K": {"fixed_cny": 0.3418},
		"nano-banana-3/standard/4K": {"fixed_cny": 0.7690},
		"nano-banana-3/standard/8K": {"fixed_cny": 2.3070},
		"nano-banana-3/reference": {"fixed_cny": 0.0114}
	}`
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(cny))
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(cny))
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{
		"nano-banana-3/standard/1K": {"mode":"per_request","per_request_usd": 0.0336},
		"nano-banana-3/standard/2K": {"mode":"per_request","per_request_usd": 0.0504},
		"nano-banana-3/standard/4K": {"mode":"per_request","per_request_usd": 0.1134},
		"nano-banana-3/standard/8K": {"mode":"per_request","per_request_usd": 0.3402},
		"nano-banana-3/reference": {"mode":"per_request","per_request_usd": 0.00168}
	}`))

	cases := []struct {
		name      string
		market    string
		group     string
		size      string
		refs      int
		wantTier  string
		wantPrice float64
	}{
		{name: "enterprise 1K default", market: model.WalletMarketEnterprise, group: "member", size: "", refs: 0, wantTier: "1K", wantPrice: 0.2279},
		{name: "enterprise 2K with 2 refs", market: model.WalletMarketEnterprise, group: "member", size: "2720x1530", refs: 2, wantTier: "2K", wantPrice: 0.3418 + 2*0.0114},
		{name: "workbuddy 4K 16:9", market: model.WalletMarketDomestic, group: "workbuddy", size: "5440x3060", refs: 0, wantTier: "4K", wantPrice: 0.7690},
		{name: "enterprise 8K 1:1 with 1 ref", market: model.WalletMarketEnterprise, group: "member", size: "8192x8192", refs: 1, wantTier: "8K", wantPrice: 2.3070 + 0.0114},
		{name: "global USD 8K with 2 refs", market: model.WalletMarketGlobal, group: "global", size: "8K", refs: 2, wantTier: "8K", wantPrice: 0.3402 + 2*0.00168},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			req := &dto.ImageRequest{
				Model:  constant.NanoBanana3Model,
				Prompt: "test prompt",
				Size:   tc.size,
			}
			if tc.refs > 0 {
				urls := make([]string, tc.refs)
				for i := range urls {
					urls[i] = "https://cos.example.com/ref.png"
				}
				raw, _ := json.Marshal(urls)
				req.Images = raw
			}
			info := &relaycommon.RelayInfo{
				OriginModelName: constant.NanoBanana3Model,
				WalletMarket:    tc.market,
				UsingGroup:      tc.group,
				UserGroup:       "default",
				Request:         req,
			}
			price, err := ModelPriceHelper(c, info, 0, req.GetTokenCountMeta())
			require.NoError(t, err)
			require.True(t, price.UsePrice)
			require.NotNil(t, price.ImagePricing)
			require.Equal(t, tc.wantTier, price.ImagePricing.Resolution)
			require.Equal(t, tc.refs, price.ImagePricing.ReferenceCount)
			require.Equal(t, 1, price.ImagePricing.OutputCount)
			wantQuota := common.QuotaFromFloat(tc.wantPrice * common.QuotaPerUnit)
			require.InDelta(t, wantQuota, price.QuotaToPreConsume, 1)
		})
	}
}
