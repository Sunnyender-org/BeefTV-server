package helper

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedAudioUsesOriginalPricebookAndReservation(t *testing.T) {
	old := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"opaque-call":{"mode":"per_request","per_request_usd":0.08},"opaque-token":{"mode":"token","input_usd":3,"output_usd":12}}`))
	for _, name := range []string{"opaque-call", "opaque-token"} {
		t.Run(name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(`{"input":"你好world"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("platform", string(constant.TaskPlatformManagedAudio))
			info := &relaycommon.RelayInfo{UserId: 1, UserGroup: "global", UsingGroup: "global", OriginModelName: name}
			actual, err := ModelPriceHelperPerCall(c, info)
			require.NoError(t, err)
			expected, err := modelPriceHelper(c, info, 7, (&dto.AudioRequest{Input: "你好world"}).GetTokenCountMeta())
			require.NoError(t, err)
			require.Equal(t, expected.ModelPrice, actual.ModelPrice)
			require.Equal(t, expected.ModelRatio, actual.ModelRatio)
			require.Equal(t, expected.UsePrice, actual.UsePrice)
			require.Equal(t, expected.QuotaToPreConsume, actual.Quota)
			require.Equal(t, 1.0, actual.GroupRatioInfo.GroupRatio)
			require.Equal(t, ratio_setting.GlobalUSDPricebookID, c.GetString("pricebook_id"))
			info.ChannelMeta = &relaycommon.ChannelMeta{ApiKey: "vod|123|fixture|secret"}
			if name == "opaque-token" {
				_, err = ModelPriceHelperPerCall(c, info)
				require.Error(t, err, "VOD must be per-request priced before reservation")
			}
		})
	}
}
