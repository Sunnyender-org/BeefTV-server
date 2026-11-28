package helper

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTencentImagePriceUsesEachMarketsExistingPricebook(t *testing.T) {
	workbuddy, enterprise, global, legacy, groups := ratio_setting.WorkBuddyCNYPricebook2JSONString(), ratio_setting.EnterpriseCNYPricebookJSON(), ratio_setting.GlobalUSDPricebook2JSONString(), ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(workbuddy))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(enterprise))
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(global))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(legacy))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
	})
	cny := `{"tencent-og-image2.5-flare/high/2K":{"fixed_cny":1.1},"tencent-og-image2.5-flare/reference":{"fixed_cny":0.2}}`
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(cny))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(cny))
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"tencent-og-image2.5-flare/high/2K":{"mode":"per_request","per_request_usd":0.11},"tencent-og-image2.5-flare/reference":{"mode":"per_request","per_request_usd":0.02}}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"tencent-og-image2.5-flare/high/2K":0.11,"tencent-og-image2.5-flare/reference":0.02}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"member":2,"workbuddy":9,"global":7}`))
	for _, tc := range []struct {
		group, market, currency string
		unit, total             float64
	}{
		{"workbuddy", model.WalletMarketDomestic, "CNY", 1.1, 2.8},
		{"member", model.WalletMarketEnterprise, "CNY", 1.1, 2.8},
		{"global", model.WalletMarketGlobal, "USD", .11, .28},
		{"member", model.WalletMarketDomestic, "", .11, .56},
	} {
		t.Run(tc.market+"/"+tc.group, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(nil)
			r := &dto.ImageRequest{Model: "tencent-og-image2.5-flare", Quality: "high", Size: "2K", N: common.GetPointer(uint(2)), Images: []byte(`["https://example/1","https://example/2","https://example/3"]`)}
			info := &relaycommon.RelayInfo{OriginModelName: r.Model, Request: r, WalletMarket: tc.market, UsingGroup: tc.group, UserGroup: "default"}
			price, err := ModelPriceHelper(ctx, info, 10, r.GetTokenCountMeta())
			require.NoError(t, err)
			require.Equal(t, tc.unit, price.ModelPrice)
			require.Equal(t, common.QuotaFromFloat(tc.total*common.QuotaPerUnit), price.QuotaToPreConsume)
			require.Equal(t, tc.currency, ctx.GetString("billing_currency"))
			require.Equal(t, 3, price.ImagePricing.ReferenceCount)
			require.Equal(t, "2048x2048", price.ImagePricing.Size)
			require.Equal(t, r.Model, info.OriginModelName)
			require.Equal(t, price, info.PriceData)
		})
	}
}

func TestTencentImagePriceAllQualityResolutionEntriesAndMissingPrice(t *testing.T) {
	previous := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	book := map[string]ratio_setting.WorkBuddyCNYModelPrice{}
	for _, family := range []string{"tencent-og-image2", "tencent-og-image2.5-flare", "tencent-og-image2.5-sunburst"} {
		for qi, quality := range dto.TencentImageQualities(family) {
			for ri, tier := range []string{"1K", "2K", "4K"} {
				amount := float64((qi+1)*10+ri+1) / 100
				book[fmt.Sprintf("%s/%s/%s", family, quality, tier)] = ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &amount}
			}
		}
	}
	raw, err := common.Marshal(book)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(string(raw)))
	for key, expected := range book {
		var modelName, quality, size string
		for _, family := range []string{"tencent-og-image2", "tencent-og-image2.5-flare", "tencent-og-image2.5-sunburst"} {
			for _, q := range dto.TencentImageQualities(family) {
				for _, s := range []string{"1K", "2K", "4K"} {
					if key == family+"/"+q+"/"+s {
						modelName, quality, size = family, q, s
					}
				}
			}
		}
		ctx, _ := gin.CreateTestContext(nil)
		r := &dto.ImageRequest{Model: modelName, Quality: quality, Size: size}
		p, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{OriginModelName: modelName, Request: r, UsingGroup: "workbuddy"}, 0, r.GetTokenCountMeta())
		require.NoError(t, err, key)
		require.Equal(t, *expected.FixedCNY, p.ModelPrice, key)
	}
	ctx, _ := gin.CreateTestContext(nil)
	r := &dto.ImageRequest{Model: "tencent-og-image2.5-flare", Image: []byte(`"https://example/ref"`)}
	_, err = ModelPriceHelper(ctx, &relaycommon.RelayInfo{OriginModelName: r.Model, Request: r, UsingGroup: "workbuddy"}, 0, &types.TokenCountMeta{})
	require.Error(t, err, "missing reference price must fail before dispatch")
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"tencent-og-image2.5-flare":{"fixed_cny":0.01}}`))
	_, err = ModelPriceHelper(ctx, &relaycommon.RelayInfo{OriginModelName: r.Model, Request: r, UsingGroup: "workbuddy"}, 0, &types.TokenCountMeta{})
	require.Error(t, err, "base-model price must not replace a missing tier")
}

func TestGPTImageFallbackKeepsOriginalCNYPriceWithoutTencentTierPrices(t *testing.T) {
	previous := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{
		"gpt-image-2":{"fixed_cny":0.36},
		"gpt-image-2.5-flare":{"fixed_cny":0.7},
		"gpt-image-2.5-sunburst":{"fixed_cny":0.8}
	}`))
	for name, expected := range map[string]float64{"gpt-image-2": .36, "gpt-image-2.5-flare": .7, "gpt-image-2.5-sunburst": .8} {
		r := &dto.ImageRequest{Model: name, Prompt: "cat", Quality: "high", Size: "3840x2160", Images: []byte(`["https://example/ref"]`)}
		ctx, _ := gin.CreateTestContext(nil)
		info := &relaycommon.RelayInfo{OriginModelName: name, Request: r, UsingGroup: "workbuddy", UserGroup: "default"}
		price, err := ModelPriceHelper(ctx, info, 0, r.GetTokenCountMeta())
		require.NoError(t, err, name)
		require.True(t, price.UsePrice)
		require.Equal(t, expected, price.ModelPrice)
		require.Nil(t, price.ImagePricing)
		require.Equal(t, name, r.Model)
		require.Equal(t, "high", r.Quality)
	}
}
