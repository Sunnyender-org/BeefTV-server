package relay

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedImageRouteReachesWireAndKeepsUnknownFields(t *testing.T) {
	service.InitHttpClient()
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		require.Equal(t, "gpt-image-2-all", body["model"])
		require.Equal(t, "low", body["quality"])
		require.Equal(t, "kept", body["custom_field"])
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":{"message":"fixture rejection"}}`)
	}))
	defer upstream.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"fixture","quality":"auto","size":"1024x1024","custom_field":"kept"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	r, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
	require.NoError(t, err)
	s := dto.ChannelSettings{ImageRoutes: map[string][]dto.ImageRoute{"gpt-image-2": {{UpstreamModel: "gpt-image-2-all", Qualities: []string{"low"}, Sizes: []string{"1024x1024"}, Operations: []string{"generate"}, MaxOutputs: 1}}}}
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-image-2")
	common.SetContextKey(c, constant.ContextKeyChannelSetting, s)
	apiErr := ImageHelper(c, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, OriginModelName: "gpt-image-2", Request: r})
	require.True(t, called)
	require.NotNil(t, apiErr)
}

func TestPublicTierOverrideCannotChangeQualityAfterQuote(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, OriginModelName: "gpt-image-2", PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: "gpt-image-2"}}}
	info.ParamOverride = map[string]interface{}{"quality": "low"}
	_, err := relaycommon.ApplyImageParamOverride([]byte(`{"model":"upstream","quality":"high","size":"2880x2880"}`), info)
	require.Error(t, err)
	info.ParamOverride = map[string]interface{}{"prompt": "safe override"}
	_, err = relaycommon.ApplyImageParamOverride([]byte(`{"model":"upstream","quality":"high","size":"2880x2880"}`), info)
	require.NoError(t, err)
}
