package relay

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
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

func TestTencentGPTFallbackDoesNotResubmitAnUnknownPrimaryResult(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeTencent)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "vod|123|test-id|test-secret")
	c.Set(service.ImageResultUnknownKey, true)
	c.Set(service.ImagePollingTimeoutKey, true)
	c.Set("image_attempt_count", 1)
	require.NoError(t, service.SetSyncImageUpstreamIdentity(c, "original-primary-task", "original-request"))
	info := &relaycommon.RelayInfo{OriginModelName: "gpt-image-2", Request: &dto.ImageRequest{Model: "gpt-image-2", Prompt: "cat"}}
	apiErr := ImageHelper(c, info)
	require.NotNil(t, apiErr)
	var safe *service.OnlineExperienceSafeChannelRetryError
	require.True(t, errors.As(apiErr, &safe))
	require.False(t, types.IsSkipRetryError(apiErr))
	require.False(t, c.GetBool(service.ImageNoRetryKey))
	require.True(t, c.GetBool(service.ImagePollingTimeoutKey))
	require.True(t, c.GetBool(service.ImageResultUnknownKey))
	require.Equal(t, "original-primary-task", service.GetSyncImageUpstreamIdentity(c).TaskID)
	require.Equal(t, 1, c.GetInt("image_attempt_count"), "skipped Tencent must not consume a paid attempt")
}

func TestTencentImageWrongProviderCanRetryWithoutSending(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	r := &dto.ImageRequest{Model: "tencent-og-image2.5-flare", Prompt: "test"}
	info := &relaycommon.RelayInfo{OriginModelName: r.Model, Request: r, PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: r.Model}}}
	apiErr := ImageHelper(c, info)
	require.NotNil(t, apiErr)
	require.Equal(t, 503, apiErr.StatusCode)
	var safe *service.OnlineExperienceSafeChannelRetryError
	require.True(t, errors.As(apiErr, &safe))
	require.False(t, types.IsSkipRetryError(apiErr))
	require.False(t, c.GetBool(service.ImageResultUnknownKey))
}

func TestTokenHubOGImageHelperConvertsMappedModelEvenInPassthroughMode(t *testing.T) {
	service.InitHttpClient()
	received := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received = true
		require.Equal(t, "/v1/wand/og-image/edits", r.URL.Path)
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		require.Equal(t, "custom-model-og-v2.5-f", body["model"])
		require.Equal(t, []any{map[string]any{"image_url": "https://example/ref.png"}}, body["images"])
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"fixture rejection","code":"invalid_value","type":"image_generation_user_error"}}`)
	}))
	defer server.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"alias","image":"https://example/ref.png"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeTencent)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "sk-fixture")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "alias")
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
	c.Set("model_mapping", `{"alias":"custom-model-og-v2.5-f"}`)
	request := &dto.ImageRequest{Model: "alias", Prompt: "edit", Image: []byte(`"https://example/ref.png"`)}
	info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, OriginModelName: "alias", Request: request}
	err := ImageHelper(c, info)
	require.True(t, received)
	require.NotNil(t, err)
	require.Equal(t, 400, err.StatusCode)
}

func TestVODInvalidSignatureOverrideDoesNotClaimAnUnknownGeneration(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeTencent)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://vod.tencentcloudapi.com")
	common.SetContextKey(c, constant.ContextKeyChannelKey, "vod|123|test-id|test-secret")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "vod/OG/image2_medium/1K")
	common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, map[string]interface{}{"X-TC-Action": "OtherAction"})
	request := &dto.ImageRequest{Model: "vod/OG/image2_medium/1K", Prompt: "cat"}
	info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, OriginModelName: request.Model, Request: request, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.1}}
	apiErr := ImageHelper(c, info)
	require.NotNil(t, apiErr)
	require.False(t, c.GetBool(service.ImageResultUnknownKey))
	require.Empty(t, service.GetSyncImageUpstreamIdentity(c).TaskID)
	service.PresentRelayErrorForUser(c, apiErr)
	require.NotEqual(t, types.ErrorCode("image_result_unknown"), apiErr.GetErrorCode())
}
