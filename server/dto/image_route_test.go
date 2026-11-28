package dto

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestImageRoutePreservesExplicitTierAndRejectsUnverifiedFeatures(t *testing.T) {
	s := ChannelSettings{ImageRoutes: map[string][]ImageRoute{"gpt-image-2": {{UpstreamModel: "gpt-image-2-all", Qualities: []string{"low"}, Sizes: []string{"1024x1024"}, Operations: []string{"generate"}, MaxOutputs: 1}}}}
	input := ImageRouteInput{Quality: DefaultImageQuality("gpt-image-2", "auto"), Size: "1K", Operation: "generate", Outputs: 1}
	name, managed, err := s.ResolveImageRoute("gpt-image-2", input)
	require.NoError(t, err)
	require.True(t, managed)
	require.Equal(t, "gpt-image-2-all", name)
	for _, change := range []func(*ImageRouteInput){
		func(i *ImageRouteInput) { i.Quality = "high" },
		func(i *ImageRouteInput) { i.Size = "2880x2880" },
		func(i *ImageRouteInput) { i.References = 1 },
		func(i *ImageRouteInput) { i.Mask = true },
		func(i *ImageRouteInput) { i.Transparent = true },
		func(i *ImageRouteInput) { i.Outputs = 2 },
	} {
		modified := input
		change(&modified)
		_, _, err := s.ResolveImageRoute("gpt-image-2", modified)
		require.Error(t, err)
	}
	input.Quality = "auto"
	s.ImageRoutes["gpt-image-2.5-flare"] = s.ImageRoutes["gpt-image-2"]
	_, _, err = s.ResolveImageRoute("gpt-image-2.5-flare", input)
	require.Error(t, err, "2.5 auto must not become low")
	s.ImageRoutes["gpt-image-2"] = nil
	_, _, err = s.ResolveImageRoute("gpt-image-2", input)
	require.Error(t, err, "empty allowlist disables this model")
	_, managed, err = s.ResolveImageRoute("unmanaged-model", input)
	require.NoError(t, err)
	require.False(t, managed)
}
