package helper

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMidjourneyReservesFourImagesBeforeChannelSelection(t *testing.T) {
	for _, n := range []string{"", `,"n":4`, `,"n":1`, `,"n":0`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"`+constant.MidjourneyV82Model+`","prompt":"cube"`+n+`}`))
		c.Request.Header.Set("Content-Type", "application/json")
		req, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
		if n == "" || n == `,"n":4` {
			require.NoError(t, err)
			require.EqualValues(t, 4, *req.N)
		} else {
			require.Error(t, err)
			var apiErr *types.NewAPIError
			require.True(t, errors.As(err, &apiErr), "Midjourney validation failure must return *types.NewAPIError")
			require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		}
	}
}

func TestMidjourneyFourImagesReserveExactlyOneBatch(t *testing.T) {
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"midjourney-v8.2":{"fixed_cny":0.405}}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"midjourney-v8.2":99}`))
	ctx, _ := gin.CreateTestContext(nil)
	price, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "midjourney-v8.2",
		Request: &dto.ImageRequest{Model: "midjourney-v8.2", Prompt: "cube", N: common.GetPointer(uint(4))},
	}, 0, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.True(t, price.UsePrice)
	require.InDelta(t, 0.405, price.ModelPrice, 1e-9)
	require.Equal(t, 810_000, price.QuotaToPreConsume)
	require.NotNil(t, price.ImagePricing)
	require.Equal(t, "1K", price.ImagePricing.Resolution)
}

func TestMidjourneyTiered1KAnd2KPricingAndFailClosed(t *testing.T) {
	previousWB := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousEnt := ratio_setting.EnterpriseCNYPricebookJSON()
	previousGlobal := ratio_setting.GlobalUSDPricebook2JSONString()
	previousPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousWB))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousEnt))
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previousGlobal))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
	})

	// Flat-only pricebook allows 1K fallback (reserving 4 images even when N is nil)
	// but MUST fail closed for 2K (--hd) and reject N != 4.
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"midjourney-v8.2":{"fixed_cny":0.405}}`))
	ctxNilN, _ := gin.CreateTestContext(nil)
	flatNilN, err := ModelPriceHelper(ctxNilN, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "midjourney-v8.2",
		Request: &dto.ImageRequest{Model: "midjourney-v8.2", Prompt: "cube"},
	}, 0, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.Equal(t, 810_000, flatNilN.QuotaToPreConsume, "omitted N must reserve 4 images on flat fallback")
	require.Equal(t, ctxNilN.GetString("pricing_version"), flatNilN.ImagePricing.PricingVersion)

	ctxBadN, _ := gin.CreateTestContext(nil)
	_, err = ModelPriceHelper(ctxBadN, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "midjourney-v8.2",
		Request: &dto.ImageRequest{Model: "midjourney-v8.2", Prompt: "cube", N: common.GetPointer(uint(1))},
	}, 0, &types.TokenCountMeta{})
	require.Error(t, err)

	ctx, _ := gin.CreateTestContext(nil)
	_, err = ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "midjourney-v8.2",
		Request: &dto.ImageRequest{Model: "midjourney-v8.2", Prompt: "cube --hd", Size: "1024x1024", N: common.GetPointer(uint(4))},
	}, 0, &types.TokenCountMeta{})
	require.Error(t, err, "2K --hd must not silently fall back to 1K flat price")

	// Configure tiered-only 1K and 2K entries (no flat "midjourney-v8.2" key).
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{
		"midjourney-v8.2/standard/1K":{"fixed_cny":0.405},
		"midjourney-v8.2/standard/2K":{"fixed_cny":0.513}
	}`))
	resolvedWB, ok := ratio_setting.ResolveWorkBuddyCNYModelPrice("midjourney-v8.2")
	require.True(t, ok)
	require.InDelta(t, 0.405, resolvedWB.ModelPrice, 1e-9)

	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{
		"midjourney-v8.2/standard/1K":{"mode":"per_request","per_request_usd":0.06},
		"midjourney-v8.2/standard/2K":{"mode":"per_request","per_request_usd":0.08}
	}`))
	resolvedUSD, ok := ratio_setting.GetGlobalUSDModelPrice("midjourney-v8.2")
	require.True(t, ok)
	require.InDelta(t, 0.06, resolvedUSD.PerRequestUSD, 1e-9)

	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{
		"midjourney-v8.2/standard/1K":0.405,
		"midjourney-v8.2/standard/2K":0.513
	}`))
	resolvedDefault, ok := ratio_setting.GetModelPrice("midjourney-v8.2", false)
	require.True(t, ok)
	require.InDelta(t, 0.405, resolvedDefault, 1e-9)

	for _, tc := range []struct {
		name      string
		prompt    string
		size      string
		quality   string
		wantTier  string
		wantPrice float64
		wantQuota int
	}{
		{"1K default", "a red cube", "1024x1024", "", "1K", 0.405, 810_000},
		{"1K 21:9 with --q 4", "a red cube --ar 21:9 --q 4", "1024x1024", "", "1K", 0.405, 810_000},
		{"2K via size 2048x2048", "a red cube", "2048x2048", "", "2K", 0.513, 1_026_000},
		{"2K via size 2944x1648", "a red cube", "2944x1648", "", "2K", 0.513, 1_026_000},
		{"2K via size 2K", "a red cube", "2K", "", "2K", 0.513, 1_026_000},
		{"2K via quality hd", "a red cube", "1456x816", "hd", "2K", 0.513, 1_026_000},
		{"2K via prompt --hd with 1K UI size", "a red cube --ar 16:9 --hd --p m1234", "1024x1024", "", "2K", 0.513, 1_026_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(nil)
			price, err := ModelPriceHelper(c, &relaycommon.RelayInfo{
				UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "midjourney-v8.2",
				Request: &dto.ImageRequest{Model: "midjourney-v8.2", Prompt: tc.prompt, Size: tc.size, Quality: tc.quality, N: common.GetPointer(uint(4))},
			}, 0, &types.TokenCountMeta{})
			require.NoError(t, err)
			require.True(t, price.UsePrice)
			require.InDelta(t, tc.wantPrice, price.ModelPrice, 1e-9)
			require.Equal(t, tc.wantQuota, price.QuotaToPreConsume)
			require.NotNil(t, price.ImagePricing)
			require.Equal(t, tc.wantTier, price.ImagePricing.Resolution)
		})
	}
}
