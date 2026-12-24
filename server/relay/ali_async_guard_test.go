package relay

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestImageHelperRejectsAreaPricingOnNonOptedInChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	req := &dto.ImageRequest{
		Model:  "dashscope-image-sample",
		Prompt: "portrait",
		Size:   "1024x1024",
	}
	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		RelayFormat:     types.RelayFormatOpenAIImage,
		OriginModelName: "dashscope-image-sample",
		Request:         req,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeAli,
			ApiType:           constant.APITypeAli,
			UpstreamModelName: "dashscope-image-sample",
			ChannelSetting:    dto.ChannelSettings{},
		},
	}
	info.PriceData.ImagePricing = &types.ImagePricing{
		Model:      "dashscope-image-sample",
		Resolution: "1K",
		TierMode:   "area_1k_2k",
	}

	apiErr := ImageHelper(c, info)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
	var safe *service.OnlineExperienceSafeChannelRetryError
	require.True(t, errors.As(apiErr, &safe))
	require.Contains(t, strings.ToLower(safe.Cause.Error()), "dashscope")
}
