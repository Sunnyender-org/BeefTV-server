package service

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStandaloneSearchBridgeUsageDoesNotAddTextCharge(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-5.6-sol", RelayMode: relayconstant.RelayModeWebSearch,
		RelayFormat: types.RelayFormatOpenAIWebSearch, StartTime: time.Now(),
		// WebSearchPriceHelper sets these text rates to zero, independently of
		// the model's normal public text-token price.
		PriceData: types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
		ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
			dto.BuildInToolWebSearch: {ToolName: dto.BuildInToolWebSearch, CallCount: 1, SearchContextSize: "low"},
		}},
	}
	native := calculateTextQuotaSummary(c, info, &dto.Usage{})
	bridge := calculateTextQuotaSummary(c, info, &dto.Usage{PromptTokens: 12000, CompletionTokens: 4096, TotalTokens: 16096})
	require.Positive(t, native.Quota)
	require.Equal(t, native.Quota, bridge.Quota)
	require.Equal(t, 1, bridge.WebSearchCallCount)
	require.Zero(t, bridge.ModelRatio)
	require.Zero(t, bridge.CompletionRatio)
}
