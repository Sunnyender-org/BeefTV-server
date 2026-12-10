package dto

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestNanoBanana3SizePresetsMatchOfficialGrid(t *testing.T) {
	presets := NanoBanana3SizePresets()
	require.Len(t, presets, 14*4)
	seen := map[string]bool{}
	for _, preset := range presets {
		require.Contains(t, []string{"1k", "2k", "4k", "8k"}, preset.Tier)
		require.Greater(t, preset.Width, 0)
		require.Greater(t, preset.Height, 0)
		require.LessOrEqual(t, int64(preset.Width)*int64(preset.Height), constant.MaxGeneratedImagePixels)
		key := preset.Tier + ":" + preset.Ratio
		require.False(t, seen[key], "duplicate preset %s", key)
		seen[key] = true
		require.Equal(t, map[string]string{
			"1k": "1K", "2k": "2K", "4k": "4K", "8k": "8K",
		}[preset.Tier], NanoBanana3TierForRequest(preset.Size, ""), "tier mismatch for preset %s", preset.Size)
	}
	require.Equal(t, "1024x1024", presets[0].Size)
	require.Equal(t, "4K", NanoBanana3TierForRequest("5440x3060", ""))
	require.Equal(t, "8K", NanoBanana3TierForRequest("8192x8192", ""))
	require.Equal(t, "8K", NanoBanana3TierForRequest("2816x22528", ""))
	require.Equal(t, "1K", NanoBanana3TierForRequest("352x2816", ""))
	require.Equal(t, "8K", NanoBanana3TierForRequest("16:9", "8K"))
	require.Equal(t, "4K", NanoBanana3TierForRequest("auto", "4K"))
	// Non-preset custom pixel sizes must never silently snap.
	require.Equal(t, "", NanoBanana3TierForRequest("3840x2160", ""))
	require.Equal(t, "", NanoBanana3TierForRequest("2880x2880", ""))
	// Route-size normalization preserves nano-banana-3 tier tokens instead of OG's 2880x2880 alias.
	require.Equal(t, "4K", ImageRouteSizeForModel(constant.NanoBanana3Model, "4k"))
	require.Equal(t, "8K", ImageRouteSizeForModel(constant.NanoBanana3Model, "8k"))
	require.Equal(t, "2880x2880", ImageRouteSizeForModel("gpt-image-2.6", "4k"))
}

func TestNormalizeNanoBanana3Image(t *testing.T) {
	t.Run("defaults to 1K with omitted aspect ratio", func(t *testing.T) {
		req := &ImageRequest{Model: constant.NanoBanana3Model, Prompt: "a glass banana"}
		sel, err := req.NormalizeNanoBanana3Image()
		require.NoError(t, err)
		require.Equal(t, "1K", sel.Tier)
		require.Equal(t, "", sel.AspectRatio)
		require.Equal(t, "", sel.OutputFormat)
		require.Equal(t, "", sel.ThinkingLevel)
		require.Equal(t, 0, sel.ReferenceCount)
	})

	t.Run("exact 8K preset resolves tier, ratio, transparent PNG, and Extra thinking_level", func(t *testing.T) {
		req := &ImageRequest{
			Model:      constant.NanoBanana3Model,
			Prompt:     "ultra sharp landscape",
			Size:       "10880x6120",
			Background: json.RawMessage(`"transparent"`),
			Extra: map[string]json.RawMessage{
				"thinking_level": json.RawMessage(`"high"`),
			},
		}
		sel, err := req.NormalizeNanoBanana3Image()
		require.NoError(t, err)
		require.Equal(t, "8K", sel.Tier)
		require.Equal(t, "16:9", sel.AspectRatio)
		require.Equal(t, "transparent", sel.Background)
		require.Equal(t, "png", sel.OutputFormat)
		require.Equal(t, "high", sel.ThinkingLevel)
	})

	t.Run("explicit resolution, aspect_ratio, and thinking_level in Extra", func(t *testing.T) {
		req := &ImageRequest{
			Model:        constant.NanoBanana3Model,
			Prompt:       "panoramic banner",
			OutputFormat: json.RawMessage(`"jpeg"`),
			Extra: map[string]json.RawMessage{
				"resolution":     json.RawMessage(`"4K"`),
				"aspect_ratio":   json.RawMessage(`"21:9"`),
				"thinking_level": json.RawMessage(`"minimal"`),
			},
		}
		sel, err := req.NormalizeNanoBanana3Image()
		require.NoError(t, err)
		require.Equal(t, "4K", sel.Tier)
		require.Equal(t, "21:9", sel.AspectRatio)
		require.Equal(t, "jpeg", sel.OutputFormat)
		require.Equal(t, "minimal", sel.ThinkingLevel)
	})

	t.Run("rejects arbitrary non-preset custom pixel sizes cleanly", func(t *testing.T) {
		for _, custom := range []string{"3840x2160", "2880x2880", "1000x2000", "1920x1080"} {
			req := &ImageRequest{
				Model:  constant.NanoBanana3Model,
				Prompt: "banana",
				Size:   custom,
			}
			_, err := req.NormalizeNanoBanana3Image()
			require.Error(t, err, "custom size %s should be rejected", custom)
		}
	})

	t.Run("thinking_level stays model-scoped in Extra and never leaks into ImageRequest MarshalJSON", func(t *testing.T) {
		var req ImageRequest
		require.NoError(t, json.Unmarshal([]byte(`{"model":"gpt-image-2","prompt":"cat","thinking_level":"high"}`), &req))
		require.Equal(t, json.RawMessage(`"high"`), req.Extra["thinking_level"])
		encoded, err := json.Marshal(req)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), "thinking_level")
	})

	t.Run("rejects transparent background with jpeg", func(t *testing.T) {
		req := &ImageRequest{
			Model:        constant.NanoBanana3Model,
			Prompt:       "sticker",
			Background:   json.RawMessage(`"transparent"`),
			OutputFormat: json.RawMessage(`"jpeg"`),
		}
		_, err := req.NormalizeNanoBanana3Image()
		require.Error(t, err)
	})

	t.Run("rejects n other than 1", func(t *testing.T) {
		req := &ImageRequest{
			Model:  constant.NanoBanana3Model,
			Prompt: "banana",
			N:      common.GetPointer(uint(2)),
		}
		_, err := req.NormalizeNanoBanana3Image()
		require.Error(t, err)
	})

	t.Run("rejects mask, malformed references, and invalid thinking_level", func(t *testing.T) {
		req := &ImageRequest{
			Model:  constant.NanoBanana3Model,
			Prompt: "edit",
			Mask:   json.RawMessage(`"https://example.com/mask.png"`),
		}
		_, err := req.NormalizeNanoBanana3Image()
		require.Error(t, err)

		reqBadThinking := &ImageRequest{
			Model:  constant.NanoBanana3Model,
			Prompt: "banana",
			Extra:  map[string]json.RawMessage{"thinking_level": json.RawMessage(`"xhigh"`)},
		}
		_, err = reqBadThinking.NormalizeNanoBanana3Image()
		require.Error(t, err)

		for _, badImages := range []string{
			`["https://example.com/1.png", ""]`,
			`[{"foo": "bar"}]`,
			`[{"image_url": ""}]`,
			`""`,
		} {
			reqBadRef := &ImageRequest{
				Model:  constant.NanoBanana3Model,
				Prompt: "edit",
				Images: json.RawMessage(badImages),
			}
			_, err = reqBadRef.NormalizeNanoBanana3Image()
			require.Error(t, err, "malformed images %s should be rejected before billing", badImages)
		}
	})

	t.Run("counts up to 14 reference images and rejects 15", func(t *testing.T) {
		refs14 := make([]string, 14)
		for i := range refs14 {
			refs14[i] = "https://example.com/ref.png"
		}
		raw14, _ := json.Marshal(refs14)
		req14 := &ImageRequest{Model: constant.NanoBanana3Model, Prompt: "combine", Images: raw14}
		sel, err := req14.NormalizeNanoBanana3Image()
		require.NoError(t, err)
		require.Equal(t, 14, sel.ReferenceCount)

		refs15 := append(refs14, "https://example.com/ref15.png")
		raw15, _ := json.Marshal(refs15)
		req15 := &ImageRequest{Model: constant.NanoBanana3Model, Prompt: "combine", Images: raw15}
		_, err = req15.NormalizeNanoBanana3Image()
		require.Error(t, err)
	})

	t.Run("rejects conflicting size and resolution tier", func(t *testing.T) {
		req := &ImageRequest{
			Model:  constant.NanoBanana3Model,
			Prompt: "conflict",
			Size:   "1024x1024",
			Extra: map[string]json.RawMessage{
				"resolution": json.RawMessage(`"8K"`),
			},
		}
		_, err := req.NormalizeNanoBanana3Image()
		require.Error(t, err)
	})

	t.Run("svg output_format and task=svg_layering normalize cleanly with MaxOutputs=2", func(t *testing.T) {
		reqFormat := &ImageRequest{
			Model:        constant.NanoBanana3Model,
			Prompt:       "layered poster",
			Size:         "2K",
			OutputFormat: json.RawMessage(`"svg"`),
		}
		sel, err := reqFormat.NormalizeNanoBanana3Image()
		require.NoError(t, err)
		require.True(t, sel.SVGLayering)
		require.Equal(t, "svg", sel.OutputFormat)
		require.Equal(t, 2, sel.MaxOutputs())

		reqTask := &ImageRequest{
			Model:        constant.NanoBanana3Model,
			Prompt:       "layered poster",
			OutputFormat: json.RawMessage(`"png"`),
			Extra: map[string]json.RawMessage{
				"task": json.RawMessage(`"svg_layering"`),
			},
		}
		selTask, err := reqTask.NormalizeNanoBanana3Image()
		require.NoError(t, err)
		require.True(t, selTask.SVGLayering)
		require.Equal(t, "svg", selTask.OutputFormat)
		require.Equal(t, 2, selTask.MaxOutputs())

		// Reject transparent background with svg / svg_layering, jpeg with svg_layering, and unknown task.
		for _, bad := range []*ImageRequest{
			{Model: constant.NanoBanana3Model, Prompt: "p", Background: json.RawMessage(`"transparent"`), OutputFormat: json.RawMessage(`"svg"`)},
			{Model: constant.NanoBanana3Model, Prompt: "p", OutputFormat: json.RawMessage(`"jpeg"`), Extra: map[string]json.RawMessage{"task": json.RawMessage(`"svg_layering"`)}},
			{Model: constant.NanoBanana3Model, Prompt: "p", Extra: map[string]json.RawMessage{"task": json.RawMessage(`"upscale"`)}},
		} {
			_, err := bad.NormalizeNanoBanana3Image()
			require.Error(t, err)
		}
	})
}
