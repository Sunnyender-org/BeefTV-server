package laoli

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestNamedImageRolesReachLaoliAsReferences(t *testing.T) {
	for _, mid := range []string{"seedance-2.0", "seedance-2.5"} {
		for _, source := range []string{"content", "metadata"} {
			t.Run(mid+"/"+source, func(t *testing.T) {
				items := []any{
					map[string]any{"type": "image_url", "role": "悟空", "image_url": map[string]any{"url": "https://example.test/wukong.png"}},
					map[string]any{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "https://example.test/v.mp4"}},
					map[string]any{"type": "image_url", "role": "唐僧", "image_url": map[string]any{"url": "https://example.test/tangseng.png"}},
					map[string]any{"type": "text", "text": "两人向前走。"},
				}
				raw := map[string]any{"seconds": "4", "resolution": "720p"}
				if source == "metadata" {
					raw["metadata"] = map[string]any{"content": items}
				} else {
					raw["content"] = items
				}
				probe := func(context.Context, string, string) (MediaFacts, error) {
					return MediaFacts{DurationSeconds: 4, SizeBytes: 100}, nil
				}
				var previous string
				for i := 0; i < 2; i++ {
					plan, err := Prepare(context.Background(), raw, fixtureSpec(t, mid), probe)
					require.NoError(t, err)
					wire, err := plan.Body("sd-native-full-" + strings.TrimPrefix(mid, "seedance-"))
					require.NoError(t, err)
					var got Request
					require.NoError(t, common.Unmarshal(wire, &got))
					require.Equal(t, "两人向前走。\n参考图1对应：\"悟空\"。\n参考图2对应：\"唐僧\"。", got.Prompt)
					require.Len(t, got.References, 3)
					for _, ref := range got.References {
						require.Equal(t, "reference", ref.Role)
					}
					require.Equal(t, "https://example.test/wukong.png", got.References[0].Source)
					require.Equal(t, "video", got.References[1].Type)
					require.Equal(t, "https://example.test/tangseng.png", got.References[2].Source)
					require.InDelta(t, 4*fixtureSpec(t, mid).Pricing.Rates["720p"].Output, plan.Cost, 1e-9)
					if i > 0 {
						require.Equal(t, previous, string(wire))
					}
					previous = string(wire)
				}
			})
		}
	}
}

func TestNamedImageCompatibilityKeepsLaoliRestrictions(t *testing.T) {
	for _, role := range []any{"first_frame", "last_frame", "reference_video", 42} {
		raw := map[string]any{"prompt": "original", "content": []any{
			map[string]any{"type": "image_url", "role": "悟空", "image_url": map[string]any{"url": "https://example.test/a.png"}},
			map[string]any{"type": "image_url", "role": role, "image_url": map[string]any{"url": "https://example.test/b.png"}},
		}}
		_, err := Prepare(context.Background(), raw, fixtureSpec(t, "seedance-2.5"), func(context.Context, string, string) (MediaFacts, error) { return MediaFacts{SizeBytes: 100}, nil })
		require.Error(t, err)
	}
	for _, prompt := range []string{"", strings.Repeat("字", 4000)} {
		raw := map[string]any{"prompt": prompt, "content": []any{map[string]any{"type": "image_url", "role": "悟空"}}}
		_, err := Prepare(context.Background(), raw, fixtureSpec(t, "seedance-2.5"), nil)
		require.ErrorContains(t, err, "prompt must contain 1–4000 characters")
	}
}
