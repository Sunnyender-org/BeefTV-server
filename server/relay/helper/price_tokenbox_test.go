package helper

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTokenBoxTaskUsesSeparatePricebook(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{UsingGroup: ratio_setting.TokenBoxVideoGroup, OriginModelName: ratio_setting.TokenBoxVideoModel, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}
	p, err := ModelPriceHelperPerCall(c, info)
	require.NoError(t, err)
	require.True(t, p.UsePrice)
	require.Equal(t, 1.0, p.ModelPrice)
	require.Equal(t, common.QuotaFromFloat(common.QuotaPerUnit), p.Quota)
	require.Equal(t, 1.0, p.GroupRatioInfo.GroupRatio)
	info.ChannelType = constant.ChannelTypeDoubaoVideo
	_, err = ModelPriceHelperPerCall(c, info)
	require.Error(t, err)
	info.ChannelType = constant.ChannelTypeOpenAI
	info.OriginModelName = "unpriced-model"
	_, err = ModelPriceHelperPerCall(c, info)
	require.Error(t, err)
}
