package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestInvalidParameterErrorPreservesParamAndActionableMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
	c.Set(common.RequestIdKey, "req-seedream-param-test")

	var req dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"dola-seedream-5-0-pro-260628","image":"https://example.test/a.png","layer_decomposition":true,"layer_decomposition_options":{"max_images":10}}`), &req))
	_, err := req.NormalizeSeedream()
	require.Error(t, err)

	apiErr := types.NewInvalidParameterAPIError(err)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.True(t, types.IsSkipRetryError(apiErr))

	service.PresentRelayErrorForUser(c, apiErr)
	wire := apiErr.ToOpenAIError()
	require.Equal(t, "invalid_request_error", wire.Type)
	require.Equal(t, string(types.ErrorCodeInvalidParameter), wire.Code)
	require.Equal(t, "layer_decomposition_options", wire.Param)
	require.Contains(t, wire.Message, "dola-seedream-5-0-pro-260628 supports layer_decomposition=true without layer_decomposition_options")
	require.Contains(t, wire.Message, "req-seedream-param-test")
}

func TestTencentFallbackValidationUsesPublicModelNameWithoutLeakingAlias(t *testing.T) {
	alias := constant.TencentImageFallbackModel("gpt-image-2.5")
	require.NotEmpty(t, alias)
	badN := uint(9)
	req := dto.ImageRequest{Model: alias, Prompt: "cat", Quality: "medium", N: &badN}
	_, _, err := req.NormalizeTencentImageAs("gpt-image-2.5")
	require.Error(t, err)

	apiErr := types.NewInvalidParameterAPIError(err)
	require.NotNil(t, apiErr)
	wire := apiErr.ToOpenAIError()
	require.Equal(t, "n", wire.Param)
	require.Equal(t, string(types.ErrorCodeInvalidParameter), wire.Code)
	require.Contains(t, wire.Message, "gpt-image-2.5")
	require.NotContains(t, wire.Message, "tencent-og-")
}

func TestSeedreamUnknownMappedUpstreamModelDoesNotBecomeCallerInvalidParameter(t *testing.T) {
	req := dto.ImageRequest{Model: "ep-internal-unmapped-id", Prompt: "cat"}
	_, err := req.NormalizeSeedream()
	require.Error(t, err)
	var paramErr *types.InvalidParameterError
	require.False(t, errors.As(err, &paramErr))
	require.Nil(t, types.NewInvalidParameterAPIError(err))
	require.NotContains(t, err.Error(), "ep-internal-unmapped-id")
}

func TestEnterpriseCatalogCapabilitiesStripsPresetsWithoutMutatingSource(t *testing.T) {
	presets := []dto.ImageSizePreset{{Tier: "1k", Ratio: "1:1", Size: "1024x1024", Width: 1024, Height: 1024}}
	imgCap := &dto.ImageCapabilityConfig{
		Size: dto.ImageSizeConfig{
			Parameter:   "size",
			Values:      []string{"1K", "1.5K", "2K"},
			Tiers:       []string{"1K", "1.5K", "2K"},
			Default:     "2K",
			AllowCustom: true,
			MinPixels:   921600,
			MaxPixels:   4624220,
			Presets:     presets,
		},
		Controls: map[string]dto.MediaTaskControl{
			"layer_decomposition": {Type: "boolean", Default: false},
		},
	}
	models := []dto.OpenAIModels{
		{
			Id:                "dola-seedream-5-0-pro-260628",
			ImageCapabilities: imgCap,
		},
		{
			Id: "seedance-2.5",
			VideoCapabilities: map[string]any{
				"resolutions": []string{"480p", "720p", "1080p"},
			},
		},
		{
			Id: "minimax-speech-2.8-hd",
			MediaCapabilities: map[string]dto.MediaTaskCapability{
				"audio": {Operations: []string{"synthesize"}},
			},
		},
		{
			Id: "deepseek-v4-pro",
		},
	}

	got := enterpriseCatalogCapabilities(models)
	require.Len(t, got, 3)
	require.NotContains(t, got, "deepseek-v4-pro")
	require.NotNil(t, got["dola-seedream-5-0-pro-260628"].ImageCapabilities)
	require.Nil(t, got["dola-seedream-5-0-pro-260628"].ImageCapabilities.Size.Presets)
	require.Equal(t, []string{"1K", "1.5K", "2K"}, got["dola-seedream-5-0-pro-260628"].ImageCapabilities.Size.Tiers)
	require.Equal(t, int64(921600), got["dola-seedream-5-0-pro-260628"].ImageCapabilities.Size.MinPixels)
	require.Equal(t, int64(4624220), got["dola-seedream-5-0-pro-260628"].ImageCapabilities.Size.MaxPixels)
	require.Contains(t, got["dola-seedream-5-0-pro-260628"].ImageCapabilities.Controls, "layer_decomposition")
	// Source cached pointer must remain unmutated.
	require.Len(t, imgCap.Size.Presets, 1)
	require.Contains(t, got["seedance-2.5"].VideoCapabilities, "resolutions")
	require.Contains(t, got["minimax-speech-2.8-hd"].MediaCapabilities, "audio")
}
