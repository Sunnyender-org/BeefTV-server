package tencent

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestVODFallbackUsesPublicModelTierSnapshotWithoutRepricing(t *testing.T) {
	for _, tc := range []struct{ model, family, requested, effective, wantModel, wantVersion string }{
		{"gpt-image-2", "image2", "low", "low", "OG", "image2_low"},
		{"gpt-image-2.5-flare", "image2.5_flare", "auto", "medium", "wand-vega-image", "2.0-pro-fast-medium"},
	} {
		info := vodTestInfo(vodImageBaseURL)
		info.OriginModelName, info.UpstreamModelName = tc.model, "vod/OG/"+tc.family
		p := &types.ImagePricing{Model: tc.model, Quality: tc.effective, Size: "1024x1024", Resolution: "1K", ReferenceCount: 1, OutputCount: 1, OutputPrice: .35, ReferencePrice: .15}
		info.PriceData = types.PriceData{UsePrice: true, ModelPrice: .35, ImagePricing: p}
		r := dto.ImageRequest{Model: info.UpstreamModelName, Prompt: "fixture", Quality: tc.requested, Size: "1024x1024", N: common.GetPointer(uint(1)), Images: []byte(`["https://example/ref.png"]`)}
		wire, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, info, r)
		require.NoError(t, err)
		body := decodeJSONMap(t, wire)
		require.Equal(t, tc.wantModel, body["ModelName"])
		require.Equal(t, tc.wantVersion, body["ModelVersion"])
		require.Same(t, p, info.PriceData.ImagePricing)
		require.Equal(t, tc.model, info.OriginModelName)
		p.Quality = "high"
		_, err = (&VODImageAdaptor{}).ConvertImageRequest(nil, info, r)
		require.Error(t, err, "fallback must not silently change the frozen quality")
	}
}
