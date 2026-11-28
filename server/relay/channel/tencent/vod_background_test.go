package tencent

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestVODBackgroundPreservesCustomSizeAndTransparentPNG(t *testing.T) {
	for _, background := range []string{"transparent", "opaque", "auto"} {
		for _, size := range []string{"1K", "1536x1024"} {
			t.Run(background+"/"+size, func(t *testing.T) {
				request := dto.ImageRequest{Prompt: "isolated cat", Size: size}
				request.Background, _ = common.Marshal(background)
				body, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, vodTestInfo(vodImageBaseURL), request)
				require.NoError(t, err)
				wire := body.(map[string]any)
				parameters := map[string]string{}
				if raw, ok := wire["ExtInfo"].(string); ok {
					var ext struct{ AdditionalParameters string }
					require.NoError(t, common.UnmarshalJsonStr(raw, &ext))
					require.NoError(t, common.UnmarshalJsonStr(ext.AdditionalParameters, &parameters))
				}
				if background == "transparent" {
					require.Equal(t, background, parameters["background"])
				} else {
					require.NotContains(t, parameters, "background", "neutral defaults retain VOD's existing opaque output")
				}
				if size == "1K" {
					require.NotContains(t, parameters, "size")
				} else {
					require.Equal(t, size, parameters["size"])
				}
				if background == "transparent" {
					require.Equal(t, "png", wire["OutputConfig"].(map[string]any)["OutputFormat"])
				}
			})
		}
	}
}

func TestVODRejectsInvalidBackgroundAndTransparencyLossBeforeSubmit(t *testing.T) {
	for _, raw := range []string{
		`{"background":true}`, `{"background":"invalid"}`, `{"background":null}`,
		`{"background":"transparent","output_format":"jpeg"}`, `{"style":"vivid"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var request dto.ImageRequest
			require.NoError(t, common.UnmarshalJsonStr(raw, &request))
			request.Prompt = "cat"
			_, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, vodTestInfo(vodImageBaseURL), request)
			require.Error(t, err)
		})
	}
}

func TestVODGPTFallbackPreservesBackgroundSelection(t *testing.T) {
	for _, alias := range []struct{ model, family string }{
		{"gpt-image-2", "image2"},
		{"gpt-image-2.5-flare", "image2.5_flare"},
		{"gpt-image-2.5-sunburst", "image2.5_sunburst"},
	} {
		for _, background := range []string{"transparent", "opaque", "auto"} {
			t.Run(alias.model+"/"+background, func(t *testing.T) {
				info := vodTestInfo(vodImageBaseURL)
				info.OriginModelName, info.UpstreamModelName = alias.model, "vod/OG/"+alias.family
				info.PriceData.ModelPrice = .36
				request := dto.ImageRequest{Prompt: "isolated cat", Size: "1536x1024"}
				request.Background, _ = common.Marshal(background)
				body, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, info, request)
				require.NoError(t, err)
				wire := body.(map[string]any)
				var ext struct{ AdditionalParameters string }
				require.NoError(t, common.UnmarshalJsonStr(wire["ExtInfo"].(string), &ext))
				parameters := map[string]string{}
				require.NoError(t, common.UnmarshalJsonStr(ext.AdditionalParameters, &parameters))
				if background == "transparent" {
					require.Equal(t, background, parameters["background"])
				} else {
					require.NotContains(t, parameters, "background")
				}
				require.Equal(t, "1536x1024", parameters["size"])
				require.Equal(t, `"`+background+`"`, string(request.Background))
				require.Equal(t, .36, info.PriceData.ModelPrice)
				require.Nil(t, info.PriceData.ImagePricing, "background must not change GPT flat pricing to Tencent tier pricing")
			})
		}
	}
}
