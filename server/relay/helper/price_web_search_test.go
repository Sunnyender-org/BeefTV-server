package helper

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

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
		webSearchQuotaToPreConsume("gpt-5.6-sol", "high", 1, 1),
		priceData.QuotaToPreConsume,
	)
	require.Positive(t, priceData.QuotaToPreConsume)
	require.Equal(t, priceData, info.PriceData)
}
