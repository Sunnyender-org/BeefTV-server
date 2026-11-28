package common

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGenRelayInfoCarriesAuthContextForRiskAttribution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set(string(constant.ContextKeyUserId), 123)
	ctx.Set(string(constant.ContextKeyTokenId), 456)
	ctx.Set(string(constant.ContextKeyUsingGroup), "gpt-vip")
	ctx.Set(string(constant.ContextKeyUserGroup), "default")
	ctx.Set(string(constant.ContextKeyOriginalModel), "gpt-5")

	req := &dto.GeneralOpenAIRequest{Model: "gpt-5"}
	info, err := GenRelayInfo(ctx, types.RelayFormatOpenAI, req, nil)
	require.NoError(t, err)

	require.Equal(t, 123, info.UserId)
	require.Equal(t, 456, info.TokenId)
	require.Equal(t, "gpt-vip", info.UsingGroup)
	require.Equal(t, "default", info.UserGroup)
	require.Equal(t, "gpt-5", info.OriginModelName)
}
