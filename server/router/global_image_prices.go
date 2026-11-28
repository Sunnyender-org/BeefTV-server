package router

import (
	"html"
	"strings"

	"github.com/QuantumNous/new-api/types"
)

func englishImageDefaultPrice(table *types.ImagePriceTable) string {
	if table == nil || len(table.Output) == 0 {
		return ""
	}
	quality := table.DefaultQuality
	if quality == "auto" {
		quality = table.AutoQuality
	}
	price := "Not offered"
	if amount, ok := table.Output[quality][table.DefaultSize]; ok {
		price = formatEnglishUSD(amount)
	}
	return `<span class="image-price-summary"><small class="image-price-default">Default ` + html.EscapeString(table.DefaultQuality) + ` · ` + html.EscapeString(table.DefaultSize) + `</small><span>` + price + `<small> / image</small></span></span>`
}

func englishImageTierDetails(model string, table *types.ImagePriceTable) string {
	if table == nil || len(table.Output) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString(`<tr class="image-tier-detail"><td colspan="3"><div class="image-tier-block">`)
	out.WriteString(`<p>Default: ` + html.EscapeString(table.DefaultQuality))
	if table.DefaultQuality == "auto" && table.AutoQuality != "" {
		out.WriteString(` (billed as ` + html.EscapeString(table.AutoQuality) + `)`)
	}
	out.WriteString(` / ` + html.EscapeString(table.DefaultSize) + `.</p>`)
	out.WriteString(`<div role="table" aria-label="` + html.EscapeString(model) + ` prices by quality and resolution">`)
	out.WriteString(`<div role="row" class="image-tier-row"><span role="columnheader">Quality</span><span role="columnheader">1K</span><span role="columnheader">2K</span><span role="columnheader">4K</span></div>`)
	for _, quality := range []string{"low", "medium", "high", "xhigh", "max"} {
		prices, ok := table.Output[quality]
		if !ok {
			continue
		}
		out.WriteString(`<div role="row" class="image-tier-row"><span role="rowheader">` + quality + `</span>`)
		for _, resolution := range []string{"1K", "2K", "4K"} {
			price := "Not offered"
			if amount, exists := prices[resolution]; exists {
				price = formatEnglishUSD(amount)
			}
			out.WriteString(`<span role="cell">` + price + `</span>`)
		}
		out.WriteString(`</div>`)
	}
	out.WriteString(`</div>`)
	if table.Reference != nil {
		out.WriteString(`<p>Each reference image or mask: ` + formatEnglishUSD(*table.Reference) + `.</p>`)
	}
	out.WriteString(`</div></td></tr>`)
	return out.String()
}
