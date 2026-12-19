package controller

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestPricingEstimateVideoReferenceAndSourceDurationCoverage(t *testing.T) {
	happywanTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName:        "happywan",
		Mode:             "per_request",
		PerSecond:        map[string]float64{"720p": 0.48},
		videoPricingMode: "combined_seconds",
	})
	require.True(t, ok)

	combinedWithRef := quotePricingTarget(happywanTable, PricingEstimateTarget{
		Model:                 "happywan",
		Kind:                  "video",
		Resolution:            "720p",
		Seconds:               5,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 4,
		Operation:             "replace_element",
	})
	require.NotNil(t, combinedWithRef.Amount)
	require.InDelta(t, 4.32, *combinedWithRef.Amount, 1e-6)
	require.True(t, combinedWithRef.Approx)
	require.Equal(t, "约 ¥4.32", combinedWithRef.Label)
	require.Equal(t, "720p ¥0.48/秒 × 9 秒（生成 5 秒 + 参考视频 4 秒）", combinedWithRef.Basis)

	editWithSource := quotePricingTarget(happywanTable, PricingEstimateTarget{
		Model:                 "happywan",
		Kind:                  "video",
		Resolution:            "720p",
		SourceDurationSeconds: 8,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 8,
		Operation:             "replace_element",
	})
	require.NotNil(t, editWithSource.Amount)
	require.InDelta(t, 7.68, *editWithSource.Amount, 1e-6)
	require.True(t, editWithSource.Approx)
	require.Equal(t, "720p ¥0.48/秒 × 16 秒（生成 8 秒 + 参考视频 8 秒）（生成时长随原视频估算）", editWithSource.Basis)

	primeTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName:           "happywan-prime",
		Mode:                "per_request",
		PerSecond:           map[string]float64{"720p": 0.8, "4k": 2.95},
		VideoInputPerSecond: map[string]float64{"720p": 0.48, "4k": 1.77},
		HDRPerSecond:        map[string]float64{"4k": 0.45},
		videoPricingMode:    "seconds",
	})
	require.True(t, ok)

	primeRef := quotePricingTarget(primeTable, PricingEstimateTarget{
		Model:                 "happywan-prime",
		Kind:                  "video",
		Resolution:            "720p",
		Seconds:               5,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 8,
	})
	require.NotNil(t, primeRef.Amount)
	require.InDelta(t, 7.84, *primeRef.Amount, 1e-6)
	require.True(t, primeRef.Approx)
	require.Equal(t, "720p 生成 ¥0.8/秒 × 5 秒 + 参考视频 8 秒 × ¥0.48/秒", primeRef.Basis)

	primeSource := quotePricingTarget(primeTable, PricingEstimateTarget{
		Model:                 "happywan-prime",
		Kind:                  "video",
		Resolution:            "720p",
		SourceDurationSeconds: 6,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 6,
		Operation:             "style_transfer",
	})
	require.NotNil(t, primeSource.Amount)
	require.InDelta(t, 7.68, *primeSource.Amount, 1e-6)
	require.Equal(t, "720p 生成 ¥0.8/秒 × 6 秒 + 参考视频 6 秒 × ¥0.48/秒（生成时长随原视频估算）", primeSource.Basis)

	primeHDRSource := quotePricingTarget(primeTable, PricingEstimateTarget{
		Model:                 "happywan-prime",
		Kind:                  "video",
		Resolution:            "4k",
		DynamicRange:          "hdr",
		SourceDurationSeconds: 2,
	})
	require.NotNil(t, primeHDRSource.Amount)
	require.InDelta(t, 6.8, *primeHDRSource.Amount, 1e-6)
	require.True(t, primeHDRSource.Approx)
	require.Equal(t, "4k HDR ¥3.4/秒 × 2 秒（生成时长随原视频估算）", primeHDRSource.Basis)

	// FREE reference-video models (input=0) must price the generated seconds only.
	freeInputTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName:           "minimax-h3",
		Mode:                "per_request",
		PerSecond:           map[string]float64{"720p": 0.6},
		VideoInputPerSecond: map[string]float64{"720p": 0},
		videoPricingMode:    "seconds",
	})
	require.True(t, ok)
	freeRef := quotePricingTarget(freeInputTable, PricingEstimateTarget{
		Model:                 "minimax-h3",
		Kind:                  "video",
		Resolution:            "720p",
		Seconds:               5,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 4,
	})
	require.NotNil(t, freeRef.Amount)
	require.InDelta(t, 3.0, *freeRef.Amount, 1e-6)
	require.False(t, freeRef.Approx)
	require.Equal(t, "720p ¥0.6/秒 × 5 秒", freeRef.Basis)

	sourceOnly := quotePricingTarget(freeInputTable, PricingEstimateTarget{
		Model:                 "minimax-h3",
		Kind:                  "video",
		Resolution:            "720p",
		SourceDurationSeconds: 7,
	})
	require.NotNil(t, sourceOnly.Amount)
	require.InDelta(t, 4.2, *sourceOnly.Amount, 1e-6)
	require.True(t, sourceOnly.Approx)
	require.Equal(t, "约 ¥4.2", sourceOnly.Label)
	require.Equal(t, "720p ¥0.6/秒 × 7 秒（生成时长随原视频估算）", sourceOnly.Basis)

	klingTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName:           "kling-4.5-preview",
		Mode:                "per_request",
		PerSecond:           map[string]float64{"1080p": 1.2},
		VideoInputPerSecond: map[string]float64{"1080p": 0},
		videoPricingMode:    "kling_v4_seconds",
	})
	require.True(t, ok)
	kling45 := quotePricingTarget(klingTable, PricingEstimateTarget{
		Model:                 "kling-4.5-preview",
		Kind:                  "video",
		Resolution:            "1080p",
		Seconds:               5,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 3,
	})
	require.NotNil(t, kling45.Amount)
	require.InDelta(t, 6.0, *kling45.Amount, 1e-6)
	require.Equal(t, "1080p ¥1.2/秒 × 5 秒", kling45.Basis)

	klingV4Table, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName:           "kling-v4",
		Mode:                "per_request",
		PerSecond:           map[string]float64{"1080p": 1.5},
		VideoInputPerSecond: map[string]float64{"1080p": 0.9},
		videoPricingMode:    "kling_v4_seconds",
	})
	require.True(t, ok)
	klingV4Ref := quotePricingTarget(klingV4Table, PricingEstimateTarget{
		Model:                 "kling-v4",
		Kind:                  "video",
		Resolution:            "1080p",
		Seconds:               5,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 3,
	})
	require.NotNil(t, klingV4Ref.Amount)
	require.InDelta(t, 9.0, *klingV4Ref.Amount, 1e-6)
	require.True(t, klingV4Ref.Approx)
	require.Equal(t, "1080p 含视频输入 ¥0.9/秒：max(生成 5 秒 × 2, 生成 5 秒 + 参考视频 3 秒) = 10 秒", klingV4Ref.Basis)

	minReferenceTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName:           "seedance-combined",
		Mode:                "per_request",
		PerSecond:           map[string]float64{"720p": 0.72},
		VideoInputPerSecond: map[string]float64{"720p": 0.72},
		videoPricingMode:    "combined_seconds",
		minReferenceSeconds: 4,
	})
	require.True(t, ok)
	minRefQuote := quotePricingTarget(minReferenceTable, PricingEstimateTarget{
		Model:                 "seedance-combined",
		Kind:                  "video",
		Resolution:            "720p",
		Seconds:               5,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 2,
	})
	require.NotNil(t, minRefQuote.Amount)
	require.InDelta(t, 6.48, *minRefQuote.Amount, 1e-6)
	require.Equal(t, "720p ¥0.72/秒 × 9 秒（生成 5 秒 + 参考视频 4 秒）", minRefQuote.Basis)

	// Token-billed video with a reference video still needs actual usage.
	tokenTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName: "seedance-2.0",
		Mode:      "video_tokens",
		VideoTokenRates: []ratio_setting.VideoTokenRate{
			{Resolution: "720p", OutputCNY: 46, InputCNY: 28},
		},
	})
	require.True(t, ok)
	tokenRef := quotePricingTarget(tokenTable, PricingEstimateTarget{
		Model:                 "seedance-2.0",
		Kind:                  "video",
		Resolution:            "720p",
		Seconds:               5,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 4,
	})
	require.Nil(t, tokenRef.Amount)
	require.True(t, tokenRef.Variable)
	require.Equal(t, "按量结算", tokenRef.Label)
}

func TestPricingEstimateValidatesOperationAndDurations(t *testing.T) {
	for _, target := range []PricingEstimateTarget{
		{Kind: "video", SourceDurationSeconds: -1},
		{Kind: "video", ReferenceVideoSeconds: maxPricingEstimateSeconds + 1},
		{Kind: "video", Operation: strings.Repeat("a", maxPricingEstimateOperationLength+1)},
	} {
		req := &PricingEstimateRequest{Targets: []PricingEstimateTarget{target}}
		require.NotEmpty(t, validatePricingEstimateRequest(req), "target=%+v should be rejected", target)
	}
	valid := &PricingEstimateRequest{Targets: []PricingEstimateTarget{{
		Model:                 "happywan",
		Kind:                  "video",
		SourceDurationSeconds: 8,
		ReferenceVideoSeconds: 8,
		Operation:             "replace_element",
	}}}
	require.Empty(t, validatePricingEstimateRequest(valid))
}

func TestEnterpriseWanRowsCarryInternalPricingMode(t *testing.T) {
	standard := enterpriseModelPrice{ModelName: ratio_setting.HappyWanVideoModel, Mode: "per_request"}
	applyWan3PerSecondRow(&standard, 0.30, true)
	require.Equal(t, "combined_seconds", standard.videoPricingMode)
	table, ok := pricingTableFromEnterpriseRow(standard)
	require.True(t, ok)
	require.Equal(t, "combined_seconds", table.VideoMode)

	prime := enterpriseModelPrice{ModelName: ratio_setting.HappyWanVideoPrimeModel, Mode: "per_request"}
	applyWan3PerSecondRow(&prime, 0.45, true)
	require.Equal(t, "seconds", prime.videoPricingMode)
	require.NotNil(t, prime.VideoInputPerSecond)
}

func TestPricingEstimateCombinedSecondsFallsBackWhenInputRateMissingOrZero(t *testing.T) {
	for name, input := range map[string]map[string]float64{
		"missing": nil,
		"zero":    {"720p": 0},
	} {
		t.Run(name, func(t *testing.T) {
			table, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
				ModelName:           "happywan",
				Mode:                "per_request",
				PerSecond:           map[string]float64{"720p": 0.48},
				VideoInputPerSecond: input,
				videoPricingMode:    "combined_seconds",
				minReferenceSeconds: 4,
			})
			require.True(t, ok)
			quote := quotePricingTarget(table, PricingEstimateTarget{
				Model:                 "happywan",
				Kind:                  "video",
				Resolution:            "720p",
				Seconds:               5,
				ReferenceVideos:       1,
				ReferenceVideoSeconds: 2,
			})
			require.NotNil(t, quote.Amount)
			require.InDelta(t, 4.32, *quote.Amount, 1e-6)
			require.True(t, quote.Approx)
			require.Equal(t, "720p ¥0.48/秒 × 9 秒（生成 5 秒 + 参考视频 4 秒）", quote.Basis)
		})
	}
}

func TestPricingEstimateCombinedSecondsUsesInputRateForTotalSeconds(t *testing.T) {
	table, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
		ModelName:           "combined-split",
		Mode:                "per_request",
		PerSecond:           map[string]float64{"720p": 2},
		VideoInputPerSecond: map[string]float64{"720p": 0.5},
		videoPricingMode:    "combined_seconds",
		minReferenceSeconds: 4,
	})
	require.True(t, ok)
	quote := quotePricingTarget(table, PricingEstimateTarget{
		Model:                 "combined-split",
		Kind:                  "video",
		Resolution:            "720p",
		Seconds:               5,
		ReferenceVideos:       1,
		ReferenceVideoSeconds: 2,
	})
	require.NotNil(t, quote.Amount)
	require.InDelta(t, 4.5, *quote.Amount, 1e-6)
	require.True(t, quote.Approx)
	require.Contains(t, quote.Basis, "9 秒")
}

func TestPricingEstimateOperationLengthUsesRunes(t *testing.T) {
	req := &PricingEstimateRequest{Targets: []PricingEstimateTarget{{
		Model:     "happywan",
		Kind:      "video",
		Operation: strings.Repeat("画", maxPricingEstimateOperationLength),
	}}}
	require.Empty(t, validatePricingEstimateRequest(req))
	req.Targets[0].Operation += "画"
	require.NotEmpty(t, validatePricingEstimateRequest(req))
}
