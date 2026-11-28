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
		Request: &dto.ImageRequest{Model: "midjourney-v8.2", N: common.GetPointer(uint(4))},
	}, 0, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.True(t, price.UsePrice)
	require.InDelta(t, 0.405, price.ModelPrice, 1e-9)
	require.Equal(t, 810_000, price.QuotaToPreConsume)
}
