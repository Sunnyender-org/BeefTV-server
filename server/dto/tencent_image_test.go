package dto

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestTencentImageNormalizesTiersAndCountsAllInputs(t *testing.T) {
	for _, model := range []string{"tencent-og-image2", "tencent-og-image2.5-flare", "tencent-og-image2.5-sunburst"} {
		for _, quality := range TencentImageQualities(model) {
			for _, tc := range []struct{ size, pixels, tier string }{{"1K", "1024x1024", "1K"}, {"2K", "2048x2048", "2K"}, {"4K", "2880x2880", "4K"}, {"1536x1024", "1536x1024", "1K"}} {
				r := ImageRequest{Model: model, Quality: quality, Size: tc.size, N: common.GetPointer(uint(8)), Image: []byte(`"https://example/one.png"`), Images: []byte(`[{"image_url":{"url":"https://example/two.png"}}]`), Mask: []byte(`{"url":"https://example/mask.png"}`)}
				tier, count, err := r.NormalizeTencentImage()
				require.NoError(t, err)
				require.Equal(t, tc.tier, tier)
				require.Equal(t, tc.pixels, r.Size)
				require.Equal(t, 3, count)
			}
		}
	}
	r := ImageRequest{Model: "tencent-og-image2.5-flare"}
	tier, _, err := r.NormalizeTencentImage()
	require.NoError(t, err)
	require.Equal(t, "medium", r.Quality)
	require.Equal(t, "1024x1024", r.Size)
	require.Equal(t, "1K", tier)
}

func TestTencentImageRejectsUnpricedOrInvalidSelections(t *testing.T) {
	for _, r := range []ImageRequest{
		{Quality: "auto"}, {Quality: "standard"}, {Size: "auto"}, {Size: "4096x4096"}, {Size: "1025x1024"},
		{N: common.GetPointer(uint(0))}, {N: common.GetPointer(uint(9))},
		{Mask: []byte(`"https://example/mask.png"`)},
		{Image: []byte(`"https://example/ref.png"`), Mask: []byte(`"https://example/mask.png"`), MaskImageURL: []byte(`"https://example/other.png"`)},
	} {
		r.Model = "tencent-og-image2.5-flare"
		_, _, err := r.NormalizeTencentImage()
		require.Error(t, err)
	}
	r := ImageRequest{Model: "tencent-og-image2", Quality: "max"}
	_, _, err := r.NormalizeTencentImage()
	require.Error(t, err)
	r = ImageRequest{Model: "gpt-image-2", Size: "auto", Quality: "auto"}
	_, _, err = r.NormalizeTencentImage()
	require.NoError(t, err)
	require.Equal(t, "auto", r.Size)
}
