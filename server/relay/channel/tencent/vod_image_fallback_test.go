package tencent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVODGPTFallbackPreservesRetailPriceAndRequestedTier(t *testing.T) {
	for _, tc := range []struct{ alias, family, quality, size, version, resolution, pixels, wantModel, wantVersion string }{
		{"gpt-image-2", "image2", "auto", "auto", "image2_medium", "1K", "1024x1024", "OG", "image2_medium"},
		{"gpt-image-2", "image2", "low", "1536x1024", "image2_low", "1K", "1536x1024", "OG", "image2_low"},
		{"gpt-image-2.5", "image2.5_flare", "medium", "auto", "image2.5_flare_medium", "1K", "auto", "OG", "image2.5_flare_medium"},
		{"gpt-image-2.5", "image2.5_flare", "high", "2048x2048", "image2.5_flare_high", "2K", "2048x2048", "wand-vega-image", "2.0-pro-fast-high"},
		{"gpt-image-2.5-flare", "image2.5_flare", "medium", "3840x2160", "image2.5_flare_medium", "4K", "3840x2160", "wand-vega-image", "2.0-pro-fast-medium"},
		{"gpt-image-2.5-sunburst", "image2.5_sunburst", "high", "1024x1536", "image2.5_sunburst_high", "1K", "1024x1536", "wand-vega-image", "2.0-pro-precise-high"},
		{"gpt-image-2.6", "image2.6_flare", "low", "auto", "image2.6_flare_low", "1K", "auto", "OG", "image2.6_flare_low"},
		{"gpt-image-2.6", "image2.6_flare", "xhigh", "2048x2048", "image2.6_flare_xhigh", "2K", "2048x2048", "wand-vega-image", "2.0-pro-fast-xhigh"},
		{"gpt-image-2.6-flare", "image2.6_flare", "max", "3840x2160", "image2.6_flare_max", "4K", "3840x2160", "wand-vega-image", "2.0-pro-fast-max"},
		{"gpt-image-2.6-sunburst", "image2.6_sunburst", "high", "1024x1536", "image2.6_sunburst_high", "1K", "1024x1536", "wand-vega-image", "2.0-pro-precise-high"},
	} {
		t.Run(tc.alias+"/"+tc.quality, func(t *testing.T) {
			info := vodTestInfo(vodImageBaseURL)
			info.OriginModelName, info.UpstreamModelName = tc.alias, "vod/OG/"+tc.family
			info.PriceData.ModelPrice = .36
			r := dto.ImageRequest{Model: info.UpstreamModelName, Prompt: "cat", Quality: tc.quality, Size: tc.size, N: common.GetPointer(uint(2)), Images: []byte(`["https://example/ref"]`)}
			wire, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, info, r)
			require.NoError(t, err)
			body := decodeJSONMap(t, wire)
			require.Equal(t, tc.wantModel, body["ModelName"])
			require.Equal(t, tc.wantVersion, body["ModelVersion"])
			require.Equal(t, tc.resolution, body["OutputConfig"].(map[string]any)["Resolution"])
			require.Equal(t, float64(2), body["OutputConfig"].(map[string]any)["OutputImageCount"])
			require.Len(t, body["FileInfos"], 1)
			var ext struct{ AdditionalParameters string }
			require.NoError(t, common.UnmarshalJsonStr(body["ExtInfo"].(string), &ext))
			require.JSONEq(t, `{"size":"`+tc.pixels+`"}`, ext.AdditionalParameters)
			require.Equal(t, tc.quality, r.Quality)
			require.Equal(t, tc.size, r.Size)
			require.Equal(t, tc.alias, info.OriginModelName)
			require.Equal(t, .36, info.PriceData.ModelPrice)
			require.Nil(t, info.PriceData.ImagePricing, "legacy flat pricing must not become Tencent tier pricing")
		})
	}
}

func TestVODGPTFallbackRejectsIncompatibleRequestsBeforeSending(t *testing.T) {
	for _, tc := range []struct{ alias, family, quality, size, background string }{
		{"gpt-image-2", "image2.5_flare", "medium", "1K", ""},
		{"gpt-image-2", "image2", "max", "1K", ""},
		{"gpt-image-2.5-sunburst", "image2.5_sunburst", "high", "4096x4096", ""},
		{"unrelated-alias", "image2", "medium", "1K", ""},
	} {
		info := vodTestInfo(vodImageBaseURL)
		info.OriginModelName, info.UpstreamModelName = tc.alias, "vod/OG/"+tc.family
		_, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, info, dto.ImageRequest{Prompt: "cat", Quality: tc.quality, Size: tc.size, Background: []byte(tc.background)})
		require.Error(t, err, tc.alias+"/"+tc.quality+"/"+tc.size)
	}
}

func TestVODGPTFallbackBase64DeliveryNeverRegenerates(t *testing.T) {
	service.InitHttpClient()
	var imageBytes bytes.Buffer
	require.NoError(t, png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	for _, failDownload := range []bool{false, true} {
		t.Run(map[bool]string{false: "delivered", true: "original retained on download failure"}[failDownload], func(t *testing.T) {
			restore := service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
				Mode: service.ImageDeliveryModeR2Redirect,
				DownloadURL: func(ctx context.Context, url string, limit int64) ([]byte, string, error) {
					require.Equal(t, "https://media.example/original.png", url)
					_, bounded := ctx.Deadline()
					require.True(t, bounded)
					if failDownload {
						return nil, "", errors.New("fixture download failure")
					}
					return imageBytes.Bytes(), "image/png", nil
				},
			}))
			defer restore()
			submits := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-TC-Action") == "CreateAigcImageTask" {
					submits++
					io.WriteString(w, `{"Response":{"TaskId":"original-task"}}`)
					return
				}
				io.WriteString(w, `{"Response":{"AigcImageTask":{"Status":"FINISH","Output":{"FileInfos":[{"FileUrl":"https://media.example/original.png"}]}}}}`)
			}))
			defer server.Close()
			info := vodTestInfo(server.URL)
			info.OriginModelName, info.UpstreamModelName = "gpt-image-2", "vod/OG/image2"
			info.PriceData.ModelPrice = .36
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			a := &VODImageAdaptor{}
			a.Init(info)
			a.pollInterval = time.Millisecond
			converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "cat", Quality: "auto", Size: "auto", ResponseFormat: "b64_json"})
			require.NoError(t, err)
			body, err := common.Marshal(converted)
			require.NoError(t, err)
			response, err := a.DoRequest(c, info, bytes.NewReader(body))
			require.NoError(t, err)
			result, apiErr := a.NormalizeImageResponse(c, response.(*http.Response), info)
			require.Equal(t, 1, submits)
			require.Equal(t, "original-task", service.GetSyncImageUpstreamIdentity(c).TaskID)
			if failDownload {
				require.Nil(t, result)
				require.True(t, types.IsSkipRetryError(apiErr))
				require.Contains(t, apiErr.Error(), "original-task")
				return
			}
			require.Nil(t, apiErr)
			defer result.Body.Close()
			var images dto.ImageResponse
			require.NoError(t, common.DecodeJson(result.Body, &images))
			require.Len(t, images.Data, 1)
			require.Equal(t, base64.StdEncoding.EncodeToString(imageBytes.Bytes()), images.Data[0].B64Json)
			require.Empty(t, images.Data[0].Url)
			require.Equal(t, .36, info.PriceData.ModelPrice)
			require.Equal(t, float64(1), info.PriceData.OtherRatios["n"])
		})
	}
}
