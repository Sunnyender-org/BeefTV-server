package tencent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func vodGGTestInfo(originModel, upstreamModel string, relayMode int, priceData types.PriceData) *relaycommon.RelayInfo {
	info := tokenHubImageTestInfo(upstreamModel)
	info.RelayMode = relayMode
	info.OriginModelName = originModel
	info.ApiKey = "vod|1500000001|AKIDtest|SKtest"
	info.ChannelBaseUrl = vodImageBaseURL
	info.PriceData = priceData
	return info
}

func TestVODGGImageConversionAndContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	adaptor := &VODImageAdaptor{}
	info := vodGGTestInfo(constant.NanoBanana3Model, "vod/GG/4.0", relayconstant.RelayModeImagesGenerations, types.PriceData{
		UsePrice:   true,
		ModelPrice: 0.769,
		ImagePricing: &types.ImagePricing{
			Model:          constant.NanoBanana3Model,
			Quality:        "standard",
			Size:           "5440x3060",
			Resolution:     "4K",
			ReferenceCount: 1,
			OutputCount:    1,
			OutputPrice:    0.769,
		},
	})
	adaptor.Init(info)

	req := dto.ImageRequest{
		Model:      "vod/GG/4.0",
		Prompt:     "a crystal banana floating",
		Size:       "5440x3060",
		Background: json.RawMessage(`"transparent"`),
		Images:     json.RawMessage(`["https://cos.example.com/ref1.png"]`),
		Extra: map[string]json.RawMessage{
			"thinking_level": json.RawMessage(`"medium"`),
		},
	}

	converted, err := adaptor.ConvertImageRequest(c, info, req)
	require.NoError(t, err)
	bodyMap, ok := converted.(map[string]any)
	require.True(t, ok)
	require.Equal(t, int64(1500000001), bodyMap["SubAppId"])
	require.Equal(t, "GG", bodyMap["ModelName"])
	require.Equal(t, "4.0", bodyMap["ModelVersion"])

	outCfg, ok := bodyMap["OutputConfig"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "Temporary", outCfg["StorageMode"])
	require.Equal(t, "4K", outCfg["Resolution"])
	require.Equal(t, "16:9", outCfg["AspectRatio"])
	require.Equal(t, "png", outCfg["OutputFormat"])

	var ext map[string]string
	require.NoError(t, json.Unmarshal([]byte(bodyMap["ExtInfo"].(string)), &ext))
	var addParams map[string]string
	require.NoError(t, json.Unmarshal([]byte(ext["AdditionalParameters"]), &addParams))
	require.Equal(t, "transparent", addParams["background"])
	require.Equal(t, "medium", addParams["thinkingLevel"])

	files, ok := bodyMap["FileInfos"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, files, 1)
	require.Equal(t, "Url", files[0]["Type"])
	require.Equal(t, "https://cos.example.com/ref1.png", files[0]["Url"])

	// Tampering with AspectRatio must be blocked by DoRequest contract check.
	tampered, err := common.Marshal(bodyMap)
	require.NoError(t, err)
	tampered = bytes.ReplaceAll(tampered, []byte(`"16:9"`), []byte(`"1:1"`))
	_, err = adaptor.DoRequest(c, info, bytes.NewReader(tampered))
	require.Error(t, err)
	require.NotNil(t, errors.Unwrap(err))
	require.Contains(t, errors.Unwrap(err).Error(), "VOD overrides must not change")
}

func TestVODGGRejectsPricedTierOrRefMismatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	adaptor := &VODImageAdaptor{}
	info := vodGGTestInfo(constant.NanoBanana3Model, "vod/GG/4.0", relayconstant.RelayModeImagesGenerations, types.PriceData{
		UsePrice:   true,
		ModelPrice: 0.228,
		ImagePricing: &types.ImagePricing{
			Model:          constant.NanoBanana3Model,
			Quality:        "standard",
			Resolution:     "1K",
			ReferenceCount: 0,
			OutputCount:    1,
			OutputPrice:    0.228,
		},
	})
	adaptor.Init(info)

	// Request asks for 8K while priced at 1K -> rejected.
	_, err := adaptor.ConvertImageRequest(c, info, dto.ImageRequest{
		Model:  "vod/GG/4.0",
		Prompt: "test",
		Size:   "8192x8192",
	})
	require.Error(t, err)

	// Request supplies 1 reference while priced for 0 -> rejected.
	_, err = adaptor.ConvertImageRequest(c, info, dto.ImageRequest{
		Model:  "vod/GG/4.0",
		Prompt: "test",
		Size:   "1024x1024",
		Images: json.RawMessage(`["https://cos.example.com/ref.png"]`),
	})
	require.Error(t, err)
}

func TestVODGGSupportsDirectImageMediaAndUploadsLargeBase64ToCOS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)

	dispatch := &DispatchAdaptor{Adaptor: &VODImageAdaptor{}}
	info := vodGGTestInfo(constant.NanoBanana3Model, "vod/GG/4.0", relayconstant.RelayModeImagesEdits, types.PriceData{
		UsePrice:   true,
		ModelPrice: 0.228,
		ImagePricing: &types.ImagePricing{
			Model:          constant.NanoBanana3Model,
			Quality:        "standard",
			Resolution:     "1K",
			ReferenceCount: 1,
			OutputCount:    1,
			OutputPrice:    0.228,
		},
	})
	require.True(t, dispatch.SupportsDirectImageMedia(info))

	vodAdaptor := dispatch.Adaptor.(*VODImageAdaptor)
	vodAdaptor.Init(info)
	uploaded := false
	vodAdaptor.uploadReference = func(_ context.Context, data []byte) (string, error) {
		uploaded = true
		require.Greater(t, len(data), vodStandardInputBytes)
		return "https://cos.internal.example/ref-uploaded.png", nil
	}
	// Construct a >7 MB valid base64 data URL.
	big := make([]byte, vodStandardInputBytes+1024)
	rawImg, _ := json.Marshal([]string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(big)})
	converted, err := vodAdaptor.ConvertImageRequest(c, info, dto.ImageRequest{
		Model:  "vod/GG/4.0",
		Prompt: "edit large image",
		Size:   "1K",
		Images: rawImg,
	})
	require.NoError(t, err)
	require.True(t, uploaded)
	bodyMap := converted.(map[string]any)
	files := bodyMap["FileInfos"].([]map[string]any)
	require.Equal(t, "Url", files[0]["Type"])
	require.Equal(t, "https://cos.internal.example/ref-uploaded.png", files[0]["Url"])
}

func TestVODGGRejectsMissingImagePricingSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	adaptor := &VODImageAdaptor{}
	info := vodGGTestInfo(constant.NanoBanana3Model, "vod/GG/4.0", relayconstant.RelayModeImagesGenerations, types.PriceData{
		UsePrice:   true,
		ModelPrice: 0.2279,
		// ImagePricing intentionally omitted: must reject to prevent tier/ref bypass.
	})
	adaptor.Init(info)
	_, err := adaptor.ConvertImageRequest(c, info, dto.ImageRequest{
		Model:  "vod/GG/4.0",
		Prompt: "test",
		Size:   "8192x8192",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "price snapshot")
}

func TestVODMidjourneyRejectsThinkingLevelInExtra(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	adaptor := &VODImageAdaptor{}
	info := vodGGTestInfo(constant.MidjourneyV82Model, "vod/MJ/v8.2", relayconstant.RelayModeImagesGenerations, types.PriceData{
		UsePrice:   true,
		ModelPrice: 0.30,
	})
	adaptor.Init(info)
	_, err := adaptor.ConvertImageRequest(c, info, dto.ImageRequest{
		Model:  "vod/MJ/v8.2",
		Prompt: "test",
		Extra:  map[string]json.RawMessage{"thinking_level": json.RawMessage(`"high"`)},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported Midjourney parameter")
}

func TestVODGGSVGLayeringAndOpaqueBackground(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	adaptor := &VODImageAdaptor{}
	info := vodGGTestInfo(constant.NanoBanana3Model, "vod/GG/4.0", relayconstant.RelayModeImagesGenerations, types.PriceData{
		UsePrice:   true,
		ModelPrice: 0.44,
		ImagePricing: &types.ImagePricing{
			Model:          constant.NanoBanana3Model,
			Quality:        "standard",
			Resolution:     "2K",
			ReferenceCount: 0,
			OutputCount:    2,
			OutputPrice:    0.44,
		},
	})
	adaptor.Init(info)

	converted, err := adaptor.ConvertImageRequest(c, info, dto.ImageRequest{
		Model:        "vod/GG/4.0",
		Prompt:       "layered poster",
		Size:         "2K",
		Background:   json.RawMessage(`"opaque"`),
		OutputFormat: json.RawMessage(`"svg"`),
	})
	require.NoError(t, err)
	bodyMap := converted.(map[string]any)
	outCfg := bodyMap["OutputConfig"].(map[string]any)
	require.Equal(t, "png", outCfg["OutputFormat"])
	require.Equal(t, "svg", adaptor.outputFormat)
	require.Equal(t, 2, adaptor.outputCount)

	var ext map[string]string
	require.NoError(t, json.Unmarshal([]byte(bodyMap["ExtInfo"].(string)), &ext))
	var addParams map[string]string
	require.NoError(t, json.Unmarshal([]byte(ext["AdditionalParameters"]), &addParams))
	require.Equal(t, "opaque", addParams["background"])
	require.Equal(t, "svg_layering", addParams["task"])

	// Reject svg_layering if price snapshot only reserved 1 output instead of 2.
	info.PriceData.ImagePricing.OutputCount = 1
	_, err = adaptor.ConvertImageRequest(c, info, dto.ImageRequest{
		Model:        "vod/GG/4.0",
		Prompt:       "layered poster",
		Size:         "2K",
		OutputFormat: json.RawMessage(`"svg"`),
	})
	require.Error(t, err)
}
