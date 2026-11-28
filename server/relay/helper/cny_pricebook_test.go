package helper

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExactCNYPriceNotConfiguredErrorExplainsVideoEndpoints(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"minimax-h3":{"video_pricing":{"mode":"seconds","rates":{"480p":{"output":0.5},"768p":{"output":0.6},"2k":{"output":1.3},"4k":{"output":1.6}}}},
		"seedance-2.0-mini":{"input_cny":15,"output_cny":15,"cache_read_cny":0,"cache_write_cny":0},
		"wan3.0-video":{"fixed_cny":2.5}
	}`))

	for _, tc := range []struct {
		market    string
		modelName string
		expected  string
	}{
		{model.WalletMarketEnterprise, "minimax-h3", "模型 minimax-h3 不支持当前接口，请改用 POST /v1/videos 调用"},
		{model.WalletMarketEnterprise, "seedance-2.0-mini", "模型 seedance-2.0-mini 不支持当前接口，请改用 POST /v1/videos 调用"},
		{model.WalletMarketEnterprise, "wan3.0-video", "模型 wan3.0-video 不支持当前接口，请改用 POST /v1/videos 调用"},
		{model.WalletMarketEnterprise, "topaz-proteus", "模型 topaz-proteus 不支持当前接口，请改用 POST /v1/media-upscale/tasks 调用"},
		// Unoffered edit-only model on enterprise reports missing enterprise price instead of advertising an unavailable route.
		{model.WalletMarketEnterprise, "grok-imagine-video", "企业模型 grok-imagine-video 尚未配置价格"},
		// Non-enterprise chat caller of edit-only grok-imagine-video gets the exact edit route hint.
		{"", "grok-imagine-video", "模型 grok-imagine-video 不支持当前接口，请改用 POST /v1/videos/edits 调用"},
	} {
		ctx, _ := gin.CreateTestContext(nil)
		_, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
			WalletMarket:    tc.market,
			RelayMode:       relayconstant.RelayModeChatCompletions,
			OriginModelName: tc.modelName,
		}, 64, &types.TokenCountMeta{MaxTokens: 128})
		require.EqualError(t, err, tc.expected, "%s/%s", tc.market, tc.modelName)
	}

	taskCtx, _ := gin.CreateTestContext(nil)
	taskCtx.Set("platform", "video")
	missingTaskErr := exactCNYPriceNotConfiguredError(taskCtx, &relaycommon.RelayInfo{
		WalletMarket:    model.WalletMarketEnterprise,
		OriginModelName: "minimax-h3",
	})
	require.EqualError(t, missingTaskErr, "企业模型 minimax-h3 尚未配置价格")

	missingErr := exactCNYPriceNotConfiguredError(nil, &relaycommon.RelayInfo{
		WalletMarket:    model.WalletMarketEnterprise,
		OriginModelName: "unpriced-text-model",
	})
	require.EqualError(t, missingErr, "企业模型 unpriced-text-model 尚未配置价格")
}
