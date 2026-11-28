package router

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestEnglishPublicPricingShowsImageTiersAndReferenceCharge(t *testing.T) {
	previousBuilder := buildEnglishPricingPricebook
	buildEnglishPricingPricebook = func() controller.GlobalUSDPublicPricebook {
		return controller.GlobalUSDPublicPricebook{Rows: []controller.GlobalUSDPublicPriceRow{{
			ModelName: "gpt-image-2", Mode: "per_request", Unit: "image", PerRequestUSD: .15,
			ImagePriceTable: &types.ImagePriceTable{
				Currency: "USD", DefaultQuality: "low", DefaultSize: "1K", Reference: floatPtr(.02),
				Output: map[string]map[string]float64{
					"low":    {"1K": .15, "2K": .15, "4K": .15},
					"medium": {"1K": .15, "4K": .27},
					"high":   {"1K": .32, "2K": .65, "4K": 1.07},
				},
			},
		}}}
	}
	t.Cleanup(func() { buildEnglishPricingPricebook = previousBuilder })
	body := fetchEnglishPublicBody(t, "/pricing")
	require.Contains(t, body, `aria-label="gpt-image-2 prices by quality and resolution"`)
	require.Contains(t, body, `Default: low / 1K.`)
	require.Contains(t, body, `<small class="image-price-default">Default low · 1K</small><span>$0.15<small> / image</small></span>`)
	require.Contains(t, body, `<span role="columnheader">1K</span><span role="columnheader">2K</span><span role="columnheader">4K</span>`)
	require.Contains(t, body, `<span role="cell">$0.32</span><span role="cell">$0.65</span><span role="cell">$1.07</span>`)
	require.Contains(t, body, `<span role="cell">Not offered</span>`)
	require.Contains(t, body, `Each reference image or mask: $0.02.`)
	require.NotContains(t, body, `any size or quality`)
	require.Less(t, strings.Index(body, `<b>gpt-image-2</b>`), strings.Index(body, `<tr class="image-tier-detail">`))
}

func TestEnglishImageSummaryUsesDefaultTierAndNeverInventsAMissingPrice(t *testing.T) {
	table := &types.ImagePriceTable{
		DefaultQuality: "auto", AutoQuality: "medium", DefaultSize: "2K",
		Output: map[string]map[string]float64{"medium": {"2K": 0}},
	}
	rows := []controller.GlobalUSDPublicPriceRow{{ModelName: "image", PerRequestUSD: 99, ImagePriceTable: table}}
	body := renderEnglishImagePricingRows(rows)
	require.Contains(t, body, `Default auto · 2K`)
	require.Contains(t, body, `<span>$0<small> / image</small></span>`)
	require.NotContains(t, body, `$99`)
	table.DefaultSize = "4K"
	require.Contains(t, renderEnglishImagePricingRows(rows), `<span>Not offered<small> / image</small></span>`)
	table.DefaultQuality = `<script>`
	require.NotContains(t, renderEnglishImagePricingRows(rows), `<script>`)
}

func TestEnglishImageTierDetailsPreserveAutoZeroAndEscaping(t *testing.T) {
	require.Empty(t, englishImageTierDetails("flat", nil))
	table := &types.ImagePriceTable{
		DefaultQuality: "auto", AutoQuality: "medium", DefaultSize: "1K", Reference: floatPtr(0),
		Output: map[string]map[string]float64{"medium": {"1K": 0}},
	}
	body := englishImageTierDetails(`model<script>`, table)
	require.Contains(t, body, `model&lt;script&gt; prices`)
	require.NotContains(t, body, `<script>`)
	require.Contains(t, body, `Default: auto (billed as medium) / 1K.`)
	require.Contains(t, body, `<span role="cell">$0</span>`)
	require.Contains(t, body, `Each reference image or mask: $0.`)
}
