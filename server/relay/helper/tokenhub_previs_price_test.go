package helper

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTokenHub3DAndPrevisRequireEnterpriseWallet(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1) Domestic/global token attempting Hy3D must be rejected.
	rec3D := httptest.NewRecorder()
	c3D, _ := gin.CreateTestContext(rec3D)
	c3D.Request = httptest.NewRequest(http.MethodPost, "/v1/3d/tasks", nil)
	c3D.Set("platform", string(constant.TaskPlatformTokenHub3D))
	info3D := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.Hy3DFlashModel,
		WalletMarket:    model.WalletMarketDomestic,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTencent, ApiKey: "sk-th"},
	}
	_, err := ModelPriceHelperPerCall(c3D, info3D)
	require.Error(t, err)

	// 2) Domestic/global token attempting Previs must be rejected.
	recPV := httptest.NewRecorder()
	cPV, _ := gin.CreateTestContext(recPV)
	cPV.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	infoPV := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.WandVegaPrevisProModel,
		WalletMarket:    model.WalletMarketGlobal,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTencent, ApiKey: "sk-th"},
	}
	_, err = ModelPriceHelperPerCall(cPV, infoPV)
	require.Error(t, err)
}
