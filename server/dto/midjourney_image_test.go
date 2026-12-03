package dto

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeMidjourneyV82(t *testing.T) {
	t.Run("1K and 2K presets and native flags", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			prompt  string
			size    string
			quality string
			want    MidjourneyV82Selection
		}{
			{
				name:   "default 1K square",
				prompt: "a red cube",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "", HD: false, Prompt: "a red cube"},
			},
			{
				name:   "1K 21:9 preset",
				prompt: "a red cube",
				size:   "1680x720",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "21:9", HD: false, Prompt: "a red cube --ar 21:9"},
			},
			{
				name:   "1K 21:9 bare ratio",
				prompt: "a red cube",
				size:   "21:9",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "21:9", HD: false, Prompt: "a red cube --ar 21:9"},
			},
			{
				name:   "2K square preset emits --hd",
				prompt: "a red cube",
				size:   "2048x2048",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "1:1", HD: true, Prompt: "a red cube --hd"},
			},
			{
				name:   "2K 16:9 preset emits --ar and --hd",
				prompt: "a red cube",
				size:   "2944x1648",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "16:9", HD: true, Prompt: "a red cube --ar 16:9 --hd"},
			},
			{
				name:   "2K 21:9 preset",
				prompt: "a red cube",
				size:   "3376x1440",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "21:9", HD: true, Prompt: "a red cube --ar 21:9 --hd"},
			},
			{
				name:   "legacy 2K 21:9 3360x1440 alias stays accepted",
				prompt: "a red cube",
				size:   "3360x1440",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "21:9", HD: true, Prompt: "a red cube --ar 21:9 --hd"},
			},
			{
				name:   "1K 4:5 preset and bare ratio",
				prompt: "a red cube",
				size:   "960x1200",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "4:5", HD: false, Prompt: "a red cube --ar 4:5"},
			},
			{
				name:   "2K 4:5 preset",
				prompt: "a red cube",
				size:   "1968x2464",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "4:5", HD: true, Prompt: "a red cube --ar 4:5 --hd"},
			},
			{
				name:   "2K 5:4 preset",
				prompt: "a red cube",
				size:   "2464x1968",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "5:4", HD: true, Prompt: "a red cube --ar 5:4 --hd"},
			},
			{
				name:   "2K 9:21 preset",
				prompt: "a red cube",
				size:   "1440x3376",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "9:21", HD: true, Prompt: "a red cube --ar 9:21 --hd"},
			},
			{
				name:   "1K 8:1 extended preset",
				prompt: "a red cube",
				size:   "3072x384",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "8:1", HD: false, Prompt: "a red cube --ar 8:1"},
			},
			{
				name:   "arbitrary positive integer W:H ratio in size (1K)",
				prompt: "a red cube",
				size:   "16:10",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "16:10", HD: false, Prompt: "a red cube --ar 16:10"},
			},
			{
				name:    "arbitrary positive integer W:H ratio in size with quality hd (2K)",
				prompt:  "a red cube",
				size:    "16:10",
				quality: "hd",
				want:    MidjourneyV82Selection{Tier: "2K", Ratio: "16:10", HD: true, Prompt: "a red cube --ar 16:10 --hd"},
			},
			{
				name:   "size 2K token",
				prompt: "a red cube",
				size:   "2K",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "", HD: true, Prompt: "a red cube --hd"},
			},
			{
				name:    "quality hd upgrades 1K size",
				prompt:  "a red cube",
				size:    "1456x816",
				quality: "hd",
				want:    MidjourneyV82Selection{Tier: "2K", Ratio: "16:9", HD: true, Prompt: "a red cube --ar 16:9 --hd"},
			},
			{
				name:   "prompt --ar and --hd override UI default 1024x1024",
				prompt: "dramatic cyberpunk rain --ar 16:9 --hd --p m7284920",
				size:   "1024x1024",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "16:9", HD: true, Prompt: "dramatic cyberpunk rain --ar 16:9 --hd --p m7284920"},
			},
			{
				name:   "prompt --ar overrides non-square UI size",
				prompt: "a red cube --ar 1:1",
				size:   "1456x816",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "1:1", HD: false, Prompt: "a red cube --ar 1:1"},
			},
			{
				name:   "native MJ creative and quality flags allowed verbatim",
				prompt: "cinematic portrait --ar 16:9 --q 2 --raw --s 500 --c 20 --iw 1.5 --sref https://example.com/a.png --sw 100 --no blurry, text --seed 42 --tile --weird 250 --exp 50",
				size:   "1024x1024",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "16:9", HD: false, Prompt: "cinematic portrait --ar 16:9 --q 2 --raw --s 500 --c 20 --iw 1.5 --sref https://example.com/a.png --sw 100 --no blurry, text --seed 42 --tile --weird 250 --exp 50"},
			},
			{
				name:   "quality 4 and draft flags allowed",
				prompt: "minimalist chair --quality 4 --draft",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "", HD: false, Prompt: "minimalist chair --quality 4 --draft"},
			},
			{
				name:   "appending --hd preserves --no ordering when --ar is clean",
				prompt: "a red cube --ar 16:9 --no blurry",
				size:   "2048x2048",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "16:9", HD: true, Prompt: "a red cube --ar 16:9 --no blurry --hd"},
			},
			{
				name:   "unicode dashes and spaces canonicalize cleanly",
				prompt: "a red cube　－－ar 16:9 －－hd --hd",
				size:   "1024x1024",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "16:9", HD: true, Prompt: "a red cube --ar 16:9 --hd"},
			},
			{
				name:   "aspect= alias canonicalizes to --ar",
				prompt: "a red cube --aspect=16:9 cinematic",
				size:   "1456x816",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "16:9", HD: false, Prompt: "a red cube cinematic --ar 16:9"},
			},
			{
				name:   "hdr word is not mistaken for --hd",
				prompt: "sunset --hdr photo",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "", HD: false, Prompt: "sunset --hdr photo"},
			},
			{
				name:   "em-dash --hd and --ar canonicalize cleanly",
				prompt: "a red cube \u2014ar 16:9 \u2014hd",
				size:   "1024x1024",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "16:9", HD: true, Prompt: "a red cube --ar 16:9 --hd"},
			},
			{
				name:   "em-dash in prose is untouched",
				prompt: "sci-fi explorer \u2014 ultra detailed",
				size:   "1456x816",
				want:   MidjourneyV82Selection{Tier: "1K", Ratio: "16:9", HD: false, Prompt: "sci-fi explorer \u2014 ultra detailed --ar 16:9"},
			},
			{
				name:   "adjacent --hd--raw and uppercase --AR --HD canonicalize cleanly",
				prompt: "a red cube --AR\t16:9 --HD--raw",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "16:9", HD: true, Prompt: "a red cube --raw --ar 16:9 --hd"},
			},
			{
				name:   "adjacent --hd--hd collapses cleanly",
				prompt: "a red cube --hd--hd",
				want:   MidjourneyV82Selection{Tier: "2K", Ratio: "", HD: true, Prompt: "a red cube --hd"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := NormalizeMidjourneyV82(tc.prompt, tc.size, tc.quality)
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("rejects blocked flags and invalid inputs", func(t *testing.T) {
		for _, tc := range []struct {
			prompt  string
			size    string
			quality string
		}{
			{prompt: "cube --v 7"},
			{prompt: "cube \u2014v 7"},
			{prompt: "cube --version 7"},
			{prompt: "cube --niji 6"},
			{prompt: "cube --repeat 9"},
			{prompt: "cube \u2014repeat 4"},
			{prompt: "cube --r 4"},
			{prompt: "cube --turbo"},
			{prompt: "cube \u2014turbo"},
			{prompt: "cube --turbo--raw"},
			{prompt: "cube --fast"},
			{prompt: "cube --relax"},
			{prompt: "cube--repeat 4"},
			{prompt: "cube　－－v\u00a07"},
			{prompt: "cube --hd=true"},
			{prompt: "cube --hd=1"},
			{prompt: "cube \u2014hd=1"},
			{prompt: "cube --ar 16:9 --ar 1:1"},
			{prompt: "--ar 16:9 --hd"},
			{prompt: "cube --ar"},
			{prompt: "cube --ar 0:9"},
			{prompt: "cube --ar wide"},
			{prompt: "cube", size: "1824x1024"},
			{prompt: "cube", size: "0:9"},
			{prompt: "cube", size: "-4:5"},
			{prompt: "cube", size: "4:5:6"},
			{prompt: "cube", size: "99999999999999999999:1"},
			{prompt: "cube", size: "8:1", quality: "hd"},
			{prompt: "cube", size: "1:8", quality: "hd"},
			{prompt: "cube --ar 8:1 --hd"},
			{prompt: "cube --ar 5:1 --hd"},
			{prompt: "cube", quality: "high"},
		} {
			_, err := NormalizeMidjourneyV82(tc.prompt, tc.size, tc.quality)
			require.Error(t, err, "expected error for prompt=%q size=%q quality=%q", tc.prompt, tc.size, tc.quality)
		}
	})

	t.Run("1K-only managed image route rejects 2K preset size", func(t *testing.T) {
		cfg := ChannelSettings{
			ImageRoutes: map[string][]ImageRoute{
				"mj-1k-only": {{
					UpstreamModel: "vod/MJ/v8.2",
					Qualities:     []string{"default"},
					Sizes:         []string{"1:1", "16:9"},
					Operations:    []string{"generate"},
					MaxOutputs:    4,
				}},
			},
		}
		_, managed, err := cfg.ResolveImageRoute("mj-1k-only", ImageRouteInput{Size: "1456x816", Operation: "generate", Outputs: 4})
		require.NoError(t, err)
		require.True(t, managed)
		_, managed, err = cfg.ResolveImageRoute("mj-1k-only", ImageRouteInput{Size: "2944x1648", Operation: "generate", Outputs: 4})
		require.Error(t, err)
		require.True(t, managed)
		_, managed, err = cfg.ResolveImageRoute("mj-1k-only", ImageRouteInput{Size: "16:10", Operation: "generate", Outputs: 4})
		require.Error(t, err)
		require.True(t, managed)
		_, managed, err = cfg.ResolveImageRoute("mj-1k-only", ImageRouteInput{Size: "4:5", Operation: "generate", Outputs: 4})
		require.Error(t, err)
		require.True(t, managed)
	})

	t.Run("legacy 2K 21:9 route 3360x1440 and explicit 16:10 1K route stay routable", func(t *testing.T) {
		cfg := ChannelSettings{
			ImageRoutes: map[string][]ImageRoute{
				"mj-legacy-2k-21-9": {{
					UpstreamModel: "vod/MJ/v8.2",
					Qualities:     []string{"default"},
					Sizes:         []string{"3360x1440", "16:10"},
					Operations:    []string{"generate"},
					MaxOutputs:    4,
				}},
			},
		}
		for _, in := range []ImageRouteInput{
			{Size: "3360x1440", Operation: "generate", Outputs: 4},
			{Size: "3376x1440", Operation: "generate", Outputs: 4},
			{Prompt: "cube --ar 21:9 --hd", Operation: "generate", Outputs: 4},
			{Size: "16:10", Operation: "generate", Outputs: 4},
		} {
			upstream, managed, err := cfg.ResolveImageRoute("mj-legacy-2k-21-9", in)
			require.NoError(t, err, "input=%+v", in)
			require.True(t, managed)
			require.Equal(t, "vod/MJ/v8.2", upstream)
		}
		_, managed, err := cfg.ResolveImageRoute("mj-legacy-2k-21-9", ImageRouteInput{Size: "16:10", Prompt: "cube --hd", Operation: "generate", Outputs: 4})
		require.Error(t, err)
		require.True(t, managed)
	})
}
