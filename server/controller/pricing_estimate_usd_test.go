package controller

import (
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"
)

func assertNoHanChars(t *testing.T, label, s string) {
	t.Helper()
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			t.Fatalf("%s contains Han character %q in %q", label, r, s)
		}
	}
}

func TestQuotePricingTargetGlobalUSDEnglish(t *testing.T) {
	usdRate := 0.10
	refImg := 0.01
	imgPerReq := 0.02
	audioPerM := 30.0
	perMin := 0.15

	happywan := &pricingQuoteTable{
		Mode:                "per_request",
		PerSecond:           map[string]float64{"720p": usdRate},
		VideoInputPerSecond: map[string]float64{"720p": usdRate},
		HDRPerSecond:        map[string]float64{"720p": 0.02},
		VideoMode:           "combined_seconds",
	}
	seedance := &pricingQuoteTable{
		Mode:         "video_tokens",
		VideoSeconds: []pricingVideoSecondRate{{Resolution: "720p", Output: 0.27, Input: 0.16}},
		VideoTokens:  []pricingVideoTokenRate{{Resolution: "720p", Output: 12.5, Input: 7.4}},
	}
	image := &pricingQuoteTable{
		Mode: "per_request",
		Image: &pricingImageTable{
			Output: map[string]map[string]float64{
				"standard": {"1K": 0.015, "2K": 0.02},
				"layers":   {"2K": 0.01},
			},
			Reference: &refImg,
			TierMode:  "seedream",
		},
	}
	imageFlat := &pricingQuoteTable{Mode: "per_request", PerRequest: &imgPerReq}
	audioChars := &pricingQuoteTable{Mode: "tokens", InputPerMillion: &audioPerM}
	audioTokens := &pricingQuoteTable{Mode: "tokens", Unit: "audio_tokens", InputPerMillion: &audioPerM}
	audioMin := &pricingQuoteTable{Mode: "per_request", Unit: "minute", PerRequest: &perMin}

	cases := []struct {
		name   string
		table  *pricingQuoteTable
		target PricingEstimateTarget
	}{
		{"happywan 720p 5s", happywan, PricingEstimateTarget{Model: "happywan", Kind: "video", Resolution: "720p", Seconds: 5}},
		{"happywan 720p hdr ref", happywan, PricingEstimateTarget{Model: "happywan", Kind: "video", Resolution: "720p", DynamicRange: "hdr", Seconds: 5, ReferenceVideos: 1, ReferenceVideoSeconds: 3}},
		{"happywan missing duration", happywan, PricingEstimateTarget{Model: "happywan", Kind: "video", Resolution: "720p"}},
		{"happywan unsupported resolution", happywan, PricingEstimateTarget{Model: "happywan", Kind: "video", Resolution: "4k", Seconds: 5}},
		{"seedance token equiv", seedance, PricingEstimateTarget{Model: "seedance-2.5", Kind: "video", Resolution: "720p", Seconds: 10, Count: 2}},
		{"seedance ref video", seedance, PricingEstimateTarget{Model: "seedance-2.5", Kind: "video", Resolution: "720p", Seconds: 5, ReferenceVideos: 1, ReferenceVideoSeconds: 2}},
		{"seedream 2K", image, PricingEstimateTarget{Model: "dola-seedream-5-0-flash", Kind: "image", Size: "2K", Count: 2, ReferenceImages: 3}},
		{"seedream layers", image, PricingEstimateTarget{Model: "dola-seedream-5-0-flash", Kind: "image", Size: "2K", Layers: true}},
		{"image flat", imageFlat, PricingEstimateTarget{Model: "flux", Kind: "image", Count: 1}},
		{"audio chars", audioChars, PricingEstimateTarget{Model: "minimax-speech-2.8-hd", Kind: "audio", Characters: 100, WeightedCharacters: 150}},
		{"audio tokens", audioTokens, PricingEstimateTarget{Model: "minimax-music", Kind: "audio"}},
		{"audio per minute", audioMin, PricingEstimateTarget{Model: "seed-audio", Kind: "audio", Seconds: 30}},
		{"missing table", nil, PricingEstimateTarget{Model: "unknown", Kind: "video"}},
	}

	var items []PricingEstimateItem
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := quotePricingTargetForCurrency(tc.table, tc.target, true)
			assertNoHanChars(t, tc.name+".Label", item.Label)
			assertNoHanChars(t, tc.name+".Basis", item.Basis)
			assertNoHanChars(t, tc.name+".Text", item.Text)
			items = append(items, item)
		})
	}

	summary := summarizePricingEstimatesForCurrency(items, true)
	assertNoHanChars(t, "summary.Text", summary.Text)

	hw := quotePricingTargetForCurrency(happywan, PricingEstimateTarget{Model: "happywan", Kind: "video", Resolution: "720p", Seconds: 5}, true)
	require.Equal(t, "Est. $0.5", hw.Label)
	require.Equal(t, "Est. $0.5 (720p $0.1/s × 5s)", hw.Text)

	// Confirm CNY remains unchanged.
	hwCNY := quotePricingTarget(happywan, PricingEstimateTarget{Model: "happywan", Kind: "video", Resolution: "720p", Seconds: 5})
	require.Equal(t, "预计 ¥0.5", hwCNY.Label)
	require.Equal(t, "预计 ¥0.5（720p ¥0.1/秒 × 5 秒）", hwCNY.Text)
}
