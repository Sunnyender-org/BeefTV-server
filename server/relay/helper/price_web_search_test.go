package helper

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWebSearchPriceHelperPreConsumesOnlyOneSearchCall(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-5.6-sol",
		UsingGroup:      "default",
		UserGroup:       "default",
		ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
			BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
				dto.BuildInToolWebSearch: {
					ToolName:          dto.BuildInToolWebSearch,
					CallCount:         1,
					SearchContextSize: "high",
				},
			},
		},
	}

	priceData, err := WebSearchPriceHelper(context, info)

	require.NoError(t, err)
	require.False(t, priceData.UsePrice, "standalone search must not inherit a per-call model price")
	require.Zero(t, priceData.ModelPrice)
	require.Zero(t, priceData.ModelRatio)
	require.Zero(t, priceData.CompletionRatio)
	require.Equal(
		t,
		webSearchQuotaToPreConsume("", "gpt-5.6-sol", "high", 1, 1),
		priceData.QuotaToPreConsume,
	)
	require.Positive(t, priceData.QuotaToPreConsume)
	require.Equal(t, priceData, info.PriceData)
}

func TestWebSearchPriceHelperEnterpriseCNYPricing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldFX := operation_setting.USDExchangeRate
	oldGroupRatio := ratio_setting.GroupRatio2JSONString()
	oldPricebook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = oldFX
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroupRatio))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldPricebook))
	})
	operation_setting.USDExchangeRate = 7.3
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"volc":2.5}`))

	t.Run("enterprise pricebook disabled still pins web_search GroupRatio=1 across pre-consume and retry", func(t *testing.T) {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))
		require.False(t, ratio_setting.EnterpriseCNYPricebookEnabled())

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeWebSearch,
			OriginModelName: "deepseek-v4.1-flash",
			UsingGroup:      "volc",
			UserGroup:       "default",
			WalletMarket:    model.WalletMarketEnterprise,
			ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
				BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
					dto.BuildInToolWebSearch: {
						ToolName:          dto.BuildInToolWebSearch,
						CallCount:         1,
						SearchContextSize: "medium",
					},
				},
			},
		}

		priceData, err := WebSearchPriceHelper(c, info)
		require.NoError(t, err)
		require.Equal(t, 1.0, priceData.GroupRatioInfo.GroupRatio)
		require.Equal(t, -1.0, priceData.GroupRatioInfo.GroupSpecialRatio)
		require.Equal(t, "CNY", c.GetString("billing_currency"))
		// 1 call * ($60 / 1000) * 7.3 CNY/USD * 500000 quota/CNY = 219,000 quota (¥0.438).
		require.Equal(t, 219000, priceData.QuotaToPreConsume)
		require.Equal(t, priceData, info.PriceData)

		// Retry path calls HandleGroupRatio directly and must preserve GroupRatio=1.
		retryRatio := HandleGroupRatio(c, info)
		require.Equal(t, 1.0, retryRatio.GroupRatio)
		require.Equal(t, -1.0, retryRatio.GroupSpecialRatio)
	})

	t.Run("multiple calls with enterprise CNY pricing", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeWebSearch,
			OriginModelName: "deepseek-v4.1-flash",
			UsingGroup:      "volc",
			UserGroup:       "default",
			WalletMarket:    model.WalletMarketEnterprise,
			ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
				BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
					dto.BuildInToolWebSearch: {
						ToolName:          dto.BuildInToolWebSearch,
						CallCount:         2,
						SearchContextSize: "medium",
					},
				},
			},
		}

		priceData, err := WebSearchPriceHelper(c, info)
		require.NoError(t, err)
		require.Equal(t, 1.0, priceData.GroupRatioInfo.GroupRatio)
		require.Equal(t, -1.0, priceData.GroupRatioInfo.GroupSpecialRatio)
		require.Equal(t, "CNY", c.GetString("billing_currency"))
		// 2 calls * ($60 / 1000) * 7.3 CNY/USD * 500000 quota/CNY = 438,000 quota (¥0.876).
		require.Equal(t, 438000, priceData.QuotaToPreConsume)
		require.Equal(t, priceData, info.PriceData)
	})
}
