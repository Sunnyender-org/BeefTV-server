package router

import (
	_ "embed"
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// globalGuidesJSON is the single source of truth for the English answer pages on
// global.beefapi.com/guides. The same file is read by
// web/scripts/generate-public-discovery.mjs so the sitemap, the rendered HTML and
// the tests cannot drift apart.
//
//go:embed global_guides.json
var globalGuidesJSON []byte

const globalGuidesPath = "/guides"

type globalGuideSource struct {
	Label    string `json:"label"`
	URL      string `json:"url"`
	Verified string `json:"verified"`
}

type globalGuideFAQ struct {
	Question string `json:"q"`
	Answer   string `json:"a"`
}

type globalGuideBlock struct {
	Type    string             `json:"type"`
	Text    string             `json:"text"`
	Caption string             `json:"caption"`
	Code    string             `json:"code"`
	Items   []string           `json:"items"`
	Title   string             `json:"title"`
	Tag     string             `json:"tag"`
	Rates   map[string]float64 `json:"rates_usd_per_million"`
	Tokens  map[string]int     `json:"tokens"`
	Total   float64            `json:"total_usd"`
}

type globalGuidePage struct {
	Slug         string              `json:"slug"`
	Intent       string              `json:"intent"`
	Question     string              `json:"question"`
	Title        string              `json:"title"`
	Description  string              `json:"description"`
	H1           string              `json:"h1"`
	H1Emphasis   string              `json:"h1_emphasis"`
	Lede         string              `json:"lede"`
	Micro        string              `json:"micro"`
	ReceiptLabel string              `json:"receipt_label"`
	ReceiptTag   string              `json:"receipt_tag"`
	Blocks       []globalGuideBlock  `json:"blocks"`
	FAQs         []globalGuideFAQ    `json:"faqs"`
	Sources      []globalGuideSource `json:"sources"`
	Related      []string            `json:"related"`
	CTALabel     string              `json:"cta_label"`
	CTAHref      string              `json:"cta_href"`
	CTAMicro     string              `json:"cta_micro"`
}

type globalGuideIndex struct {
	Title        string `json:"title"`
	Description  string `json:"description"`
	H1           string `json:"h1"`
	H1Emphasis   string `json:"h1_emphasis"`
	Lede         string `json:"lede"`
	Micro        string `json:"micro"`
	ReceiptLabel string `json:"receipt_label"`
	ReceiptTag   string `json:"receipt_tag"`
	CTALabel     string `json:"cta_label"`
	CTAHref      string `json:"cta_href"`
	CTAMicro     string `json:"cta_micro"`
}

type globalGuideCatalog struct {
	SchemaVersion string            `json:"schema_version"`
	VerifiedOn    string            `json:"verified_on"`
	Index         globalGuideIndex  `json:"index"`
	Pages         []globalGuidePage `json:"pages"`
}

var globalGuides = mustLoadGlobalGuideCatalog()

func mustLoadGlobalGuideCatalog() globalGuideCatalog {
	var catalog globalGuideCatalog
	// Rule 1: all JSON decoding goes through common.Unmarshal.
	if err := common.Unmarshal(globalGuidesJSON, &catalog); err != nil {
		panic(fmt.Sprintf("load global guides catalog: %v", err))
	}
	if err := validateGlobalGuideCatalog(catalog); err != nil {
		panic(fmt.Sprintf("invalid global guides catalog: %v", err))
	}
	return catalog
}

// validateGlobalGuideCatalog makes the catalog's own promises executable. A page
// without sources, a source without a verification date, an unsafe link or an
// example whose arithmetic does not add up stops the build instead of shipping.
func validateGlobalGuideCatalog(catalog globalGuideCatalog) error {
	if strings.TrimSpace(catalog.SchemaVersion) == "" {
		return fmt.Errorf("schema_version is required")
	}
	if _, err := parseGlobalGuideDate(catalog.VerifiedOn); err != nil {
		return fmt.Errorf("verified_on: %w", err)
	}
	if err := validateGlobalGuideIndex(catalog.Index); err != nil {
		return err
	}
	if len(catalog.Pages) == 0 {
		return fmt.Errorf("at least one guide page is required")
	}
	slugs := make(map[string]struct{}, len(catalog.Pages))
	for _, page := range catalog.Pages {
		if _, err := validateGlobalGuideSlug(page.Slug); err != nil {
			return err
		}
		if _, exists := slugs[page.Slug]; exists {
			return fmt.Errorf("duplicate guide slug %q", page.Slug)
		}
		slugs[page.Slug] = struct{}{}
	}
	for _, page := range catalog.Pages {
		if err := validateGlobalGuidePage(page, slugs); err != nil {
			return fmt.Errorf("guide %q: %w", page.Slug, err)
		}
	}
	return nil
}

func validateGlobalGuideIndex(index globalGuideIndex) error {
	for field, value := range map[string]string{
		"index.title":         index.Title,
		"index.description":   index.Description,
		"index.h1":            index.H1,
		"index.h1_emphasis":   index.H1Emphasis,
		"index.lede":          index.Lede,
		"index.receipt_label": index.ReceiptLabel,
		"index.receipt_tag":   index.ReceiptTag,
		"index.cta_label":     index.CTALabel,
	} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s is required", field)
		}
	}
	if err := validateGlobalGuideReceiptTag("index.receipt_tag", index.ReceiptTag); err != nil {
		return err
	}
	return validateGlobalGuideCTA("index", index.CTAHref)
}

// validateGlobalGuideReceiptTag allows the line break the receipt header uses
// and nothing else, so a catalog edit cannot smuggle markup into the page.
func validateGlobalGuideReceiptTag(field, tag string) error {
	if strings.ContainsAny(strings.ReplaceAll(tag, "<br>", ""), "<>") {
		return fmt.Errorf("%s may only use a <br> line break", field)
	}
	return nil
}

func validateGlobalGuidePage(page globalGuidePage, slugs map[string]struct{}) error {
	for field, value := range map[string]string{
		"intent":        page.Intent,
		"question":      page.Question,
		"title":         page.Title,
		"description":   page.Description,
		"h1":            page.H1,
		"h1_emphasis":   page.H1Emphasis,
		"lede":          page.Lede,
		"receipt_label": page.ReceiptLabel,
		"receipt_tag":   page.ReceiptTag,
		"cta_label":     page.CTALabel,
	} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s is required", field)
		}
	}
	if err := validateGlobalGuideCTA("cta", page.CTAHref); err != nil {
		return err
	}
	if err := validateGlobalGuideReceiptTag("receipt_tag", page.ReceiptTag); err != nil {
		return err
	}
	if len(page.Blocks) == 0 {
		return fmt.Errorf("at least one content block is required")
	}
	for index, block := range page.Blocks {
		if err := validateGlobalGuideBlock(block); err != nil {
			return fmt.Errorf("block %d: %w", index, err)
		}
	}
	if len(page.Sources) == 0 {
		return fmt.Errorf("at least one source is required")
	}
	for _, source := range page.Sources {
		if strings.TrimSpace(source.Label) == "" {
			return fmt.Errorf("source label is required")
		}
		if !strings.HasPrefix(source.URL, "https://") {
			return fmt.Errorf("source %q must use an https URL", source.Label)
		}
		if _, err := parseGlobalGuideDate(source.Verified); err != nil {
			return fmt.Errorf("source %q verification date: %w", source.Label, err)
		}
	}
	if len(page.Related) == 0 {
		return fmt.Errorf("at least one related guide is required")
	}
	for _, related := range page.Related {
		if related == page.Slug {
			return fmt.Errorf("related guide %q links to itself", related)
		}
		if _, exists := slugs[related]; !exists {
			return fmt.Errorf("related guide %q does not exist", related)
		}
	}
	return nil
}

// validateGlobalGuideCTA keeps every call to action on the global signup and
// access path. It never injects campaign parameters: the page view already
// carries the real source, and the answer slug is recorded server side.
func validateGlobalGuideCTA(field, href string) error {
	if !strings.HasPrefix(href, "/console") && href != "/pricing" {
		return fmt.Errorf("%s %q must point at the global console path or /pricing", field, href)
	}
	if strings.ContainsAny(href, "?#") {
		return fmt.Errorf("%s %q must not carry query parameters", field, href)
	}
	return nil
}

func validateGlobalGuideBlock(block globalGuideBlock) error {
	switch block.Type {
	case "heading", "paragraph":
		if strings.TrimSpace(block.Text) == "" {
			return fmt.Errorf("%s text is required", block.Type)
		}
	case "bullets":
		if len(block.Items) == 0 {
			return fmt.Errorf("bullets require at least one item")
		}
	case "code":
		if strings.TrimSpace(block.Code) == "" {
			return fmt.Errorf("code block is required")
		}
		if strings.TrimSpace(block.Caption) == "" {
			return fmt.Errorf("code block caption is required")
		}
	case "note":
		if strings.TrimSpace(block.Title) == "" || strings.TrimSpace(block.Text) == "" {
			return fmt.Errorf("note requires a title and text")
		}
	case "example":
		return validateGlobalGuideExample(block)
	default:
		return fmt.Errorf("unknown block type %q", block.Type)
	}
	return nil
}

// validateGlobalGuideExample recomputes the published worked example. The
// rendered costs come from these numbers, so an example that does not add up is
// a build failure rather than a page that quietly states wrong arithmetic.
func validateGlobalGuideExample(block globalGuideBlock) error {
	if strings.TrimSpace(block.Caption) == "" {
		return fmt.Errorf("example caption is required")
	}
	for _, key := range []string{"input", "cache_read", "output"} {
		rate, ok := block.Rates[key]
		if !ok {
			return fmt.Errorf("example is missing rate %q", key)
		}
		if rate < 0 {
			return fmt.Errorf("example rate %q is negative", key)
		}
	}
	for _, key := range []string{"input_total", "input_ordinary", "input_cache_read", "output"} {
		if _, ok := block.Tokens[key]; !ok {
			return fmt.Errorf("example is missing token count %q", key)
		}
		if block.Tokens[key] < 0 {
			return fmt.Errorf("example token count %q is negative", key)
		}
	}
	if sum := block.Tokens["input_ordinary"] + block.Tokens["input_cache_read"]; sum != block.Tokens["input_total"] {
		return fmt.Errorf("example prompt tokens double count or lose tokens: ordinary+cache_read=%d but input_total=%d", sum, block.Tokens["input_total"])
	}
	if computed := globalGuideExampleCost(block); !globalGuideMoneyEqual(computed, block.Total) {
		return fmt.Errorf("example total_usd=%v does not match the computed %v", block.Total, computed)
	}
	return nil
}

func globalGuideExampleCost(block globalGuideBlock) float64 {
	return globalGuideLineCost(block, "input_ordinary", "input") +
		globalGuideLineCost(block, "input_cache_read", "cache_read") +
		globalGuideLineCost(block, "output", "output")
}

func globalGuideLineCost(block globalGuideBlock, tokenKey, rateKey string) float64 {
	return float64(block.Tokens[tokenKey]) / 1_000_000 * block.Rates[rateKey]
}

// globalGuideMoneyEqual compares USD amounts at micro-dollar precision, which is
// the precision the rendered table shows.
func globalGuideMoneyEqual(left, right float64) bool {
	difference := left - right
	if difference < 0 {
		difference = -difference
	}
	return difference < 5e-7
}

func validateGlobalGuideSlug(slug string) (string, error) {
	trimmed := strings.TrimSpace(slug)
	if trimmed == "" {
		return "", fmt.Errorf("slug is required")
	}
	if trimmed != slug {
		return "", fmt.Errorf("slug %q must not be padded", slug)
	}
	for _, r := range slug {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
		default:
			return "", fmt.Errorf("slug %q must use lowercase letters, digits and hyphens", slug)
		}
	}
	return slug, nil
}

func parseGlobalGuideDate(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) != len("2006-01-02") {
		return "", fmt.Errorf("%q must be a YYYY-MM-DD date", value)
	}
	for index, r := range trimmed {
		if index == 4 || index == 7 {
			if r != '-' {
				return "", fmt.Errorf("%q must be a YYYY-MM-DD date", value)
			}
			continue
		}
		if r < '0' || r > '9' {
			return "", fmt.Errorf("%q must be a YYYY-MM-DD date", value)
		}
	}
	return trimmed, nil
}

func globalGuidePageBySlug(slug string) (globalGuidePage, bool) {
	for _, page := range globalGuides.Pages {
		if page.Slug == slug {
			return page, true
		}
	}
	return globalGuidePage{}, false
}

// globalGuidePaths lists the index and every answer page, for the discovery
// build and for the tests that walk the collection.
func globalGuidePaths() []string {
	paths := make([]string, 0, len(globalGuides.Pages)+1)
	paths = append(paths, globalGuidesPath)
	for _, page := range globalGuides.Pages {
		paths = append(paths, globalGuidesPath+"/"+page.Slug)
	}
	return paths
}

// renderGlobalGuideInline turns the catalog's small inline vocabulary into HTML:
// [[label|href]] for links and `code` for inline code. Everything else is
// escaped, and a link is only emitted when its target is a site-relative path or
// an https URL.
func renderGlobalGuideInline(text string) string {
	var out strings.Builder
	for index := 0; index < len(text); {
		if strings.HasPrefix(text[index:], "[[") {
			if end := strings.Index(text[index+2:], "]]"); end >= 0 {
				label, href, ok := strings.Cut(text[index+2:index+2+end], "|")
				label, href = strings.TrimSpace(label), strings.TrimSpace(href)
				if ok && label != "" && isSafeGlobalGuideHref(href) {
					out.WriteString(renderGlobalGuideLink(label, href))
					index += 2 + end + 2
					continue
				}
			}
		}
		if text[index] == '`' {
			if end := strings.IndexByte(text[index+1:], '`'); end >= 0 {
				out.WriteString("<code>" + html.EscapeString(text[index+1:index+1+end]) + "</code>")
				index += 1 + end + 1
				continue
			}
		}
		next := len(text)
		if found := strings.IndexByte(text[index+1:], '`'); found >= 0 {
			next = index + 1 + found
		}
		if found := strings.Index(text[index+1:], "[["); found >= 0 && index+1+found < next {
			next = index + 1 + found
		}
		out.WriteString(html.EscapeString(text[index:next]))
		index = next
	}
	return out.String()
}

// isSafeGlobalGuideHref accepts a site path or an https URL and nothing else.
// A site path may not carry a query string or fragment: that is how a catalog
// edit could smuggle a campaign parameter onto an internal link and overwrite
// the real acquisition source when the SPA boots. Backslashes are refused
// because some clients have treated "/\host" as protocol-relative.
func isSafeGlobalGuideHref(href string) bool {
	if strings.ContainsAny(href, "<>\"'\\") {
		return false
	}
	if strings.ContainsAny(href, " \t\r\n") {
		return false
	}
	if strings.HasPrefix(href, "/") {
		if strings.HasPrefix(href, "//") {
			return false
		}
		return !strings.ContainsAny(href, "?#")
	}
	return strings.HasPrefix(href, "https://")
}

func renderGlobalGuideLink(label, href string) string {
	if strings.HasPrefix(href, "/") {
		return `<a href="` + html.EscapeString(href) + `">` + html.EscapeString(label) + `</a>`
	}
	return `<a href="` + html.EscapeString(href) + `" target="_blank" rel="noopener noreferrer">` + html.EscapeString(label) + `</a>`
}

func renderGlobalGuideBlocks(page globalGuidePage) string {
	var out strings.Builder
	for _, block := range page.Blocks {
		switch block.Type {
		case "heading":
			out.WriteString("\n          <h3>" + renderGlobalGuideInline(block.Text) + "</h3>")
		case "paragraph":
			out.WriteString("\n          <p>" + renderGlobalGuideInline(block.Text) + "</p>")
		case "bullets":
			out.WriteString("\n          <ul class=\"guide-list\">")
			for _, item := range block.Items {
				out.WriteString("\n            <li>" + renderGlobalGuideInline(item) + "</li>")
			}
			out.WriteString("\n          </ul>")
		case "code":
			out.WriteString("\n          <div class=\"code-receipt\">" +
				`<p class="guide-caption">` + html.EscapeString(block.Caption) + `</p>` +
				"<pre><code>" + html.EscapeString(block.Code) + "</code></pre></div>")
		case "note":
			out.WriteString("\n          <div class=\"receipt-note\"><b>" + html.EscapeString(block.Title) + "</b>" +
				"<span>" + html.EscapeString(block.Tag) + "</span>" +
				"<p>" + renderGlobalGuideInline(block.Text) + "</p></div>")
		case "example":
			out.WriteString("\n          " + renderGlobalGuideExample(block))
		}
	}
	return out.String()
}

// renderGlobalGuideExample prints the audited worked example. The line costs are
// recomputed here from the catalog's token counts and rates; the total is the
// authored value, which validation has already proven equal to that sum.
func renderGlobalGuideExample(block globalGuideBlock) string {
	rows := []struct {
		label    string
		tokenKey string
		rateKey  string
	}{
		{"Input (ordinary)", "input_ordinary", "input"},
		{"Input (cache reads)", "input_cache_read", "cache_read"},
		{"Output", "output", "output"},
	}
	var body strings.Builder
	for _, row := range rows {
		body.WriteString("<tr><td>" + html.EscapeString(row.label) + "</td>" +
			"<td>" + formatGlobalGuideTokens(block.Tokens[row.tokenKey]) + "</td>" +
			"<td>$" + fmt.Sprintf("%.2f", block.Rates[row.rateKey]) + "</td>" +
			"<td>$" + formatGlobalGuideMoney(globalGuideLineCost(block, row.tokenKey, row.rateKey)) + "</td></tr>")
	}
	body.WriteString("<tr class=\"guide-table-total\"><td>Request total</td><td>" +
		formatGlobalGuideTokens(block.Tokens["input_total"]+block.Tokens["output"]) + " tokens</td><td></td><td>$" +
		formatGlobalGuideMoney(block.Total) + "</td></tr>")
	return "<table class=\"guide-table\"><caption>" + html.EscapeString(block.Caption) + "</caption>" +
		"<thead><tr><th>Component</th><th>Tokens</th><th>USD / 1M</th><th>Cost</th></tr></thead>" +
		"<tbody>" + body.String() + "</tbody></table>"
}

func formatGlobalGuideMoney(value float64) string {
	return fmt.Sprintf("%.6f", value)
}

func formatGlobalGuideTokens(value int) string {
	digits := strconv.Itoa(value)
	if len(digits) <= 3 {
		return digits
	}
	var out strings.Builder
	lead := len(digits) % 3
	if lead == 0 {
		lead = 3
	}
	out.WriteString(digits[:lead])
	for index := lead; index < len(digits); index += 3 {
		out.WriteString(",")
		out.WriteString(digits[index : index+3])
	}
	return out.String()
}

func renderGlobalGuideSources(page globalGuidePage, verifiedOn string) string {
	var out strings.Builder
	out.WriteString("\n          <h3>Sources</h3>")
	out.WriteString("\n          <ul class=\"guide-list guide-sources\">")
	for _, source := range page.Sources {
		out.WriteString("\n            <li>" + renderGlobalGuideLink(source.Label, source.URL) +
			` <span class="guide-source-date">checked ` + html.EscapeString(source.Verified) + `</span></li>`)
	}
	out.WriteString("\n          </ul>")
	out.WriteString("\n          <p class=\"guide-caption\">Page facts checked " + html.EscapeString(verifiedOn) +
		". Prices, model IDs and client configurations change; the linked sources are authoritative.</p>")
	return out.String()
}

func renderGlobalGuideFAQs(page globalGuidePage) string {
	if len(page.FAQs) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("\n          <div class=\"receipt-faq\">")
	out.WriteString("\n          <h3>Still deciding</h3>")
	for _, faq := range page.FAQs {
		out.WriteString("\n            <details><summary>" + html.EscapeString(faq.Question) + "</summary><p>" +
			renderGlobalGuideInline(faq.Answer) + "</p></details>")
	}
	out.WriteString("\n          </div>")
	return out.String()
}

func renderGlobalGuideRelated(page globalGuidePage) string {
	var out strings.Builder
	out.WriteString("\n          <nav class=\"receipt-links\" aria-label=\"Related guides\">")
	for _, slug := range page.Related {
		related, ok := globalGuidePageBySlug(slug)
		if !ok {
			continue
		}
		out.WriteString(`<a href="` + globalGuidesPath + "/" + html.EscapeString(related.Slug) + `">` +
			html.EscapeString(related.Question) + `</a>`)
	}
	out.WriteString(`<a href="` + globalGuidesPath + `">All guides</a>`)
	out.WriteString("</nav>")
	return out.String()
}

// renderGlobalGuideBody builds the server-rendered body of one answer page. It
// reuses the public-page receipt layout, so the brand header, footer, canonical
// URL and share metadata stay in the one place that already owns them.
func renderGlobalGuideBody(page globalGuidePage) string {
	return `      <section class="receipt-layout guide-layout" aria-labelledby="page-title">
        <div class="page-copy">
          <h1 id="page-title">` + html.EscapeString(page.H1) + `<br><em>` + html.EscapeString(page.H1Emphasis) + `</em></h1>
          <p class="lede">` + renderGlobalGuideInline(page.Lede) + `</p>
          <p class="micro">` + html.EscapeString(page.Micro) + `</p>
        </div>
        <section class="receipt" aria-labelledby="receipt-title">
          <div class="receipt-head"><h2 id="receipt-title">` + html.EscapeString(page.ReceiptLabel) + `</h2><span>` + page.ReceiptTag + `</span></div>
          <h3>` + html.EscapeString(page.Question) + `</h3>` +
		renderGlobalGuideBlocks(page) +
		renderGlobalGuideFAQs(page) +
		renderGlobalGuideSources(page, globalGuides.VerifiedOn) + `
          <div class="receipt-total"><small>` + html.EscapeString(page.CTAMicro) + `</small><a class="primary" href="` + html.EscapeString(page.CTAHref) + `">` + html.EscapeString(page.CTALabel) + `</a></div>` +
		renderGlobalGuideRelated(page) + `
        </section>
      </section>`
}

// renderGlobalGuideIndexBody lists every answer page so the collection is
// reachable from one crawlable URL.
func renderGlobalGuideIndexBody() string {
	index := globalGuides.Index
	var rows strings.Builder
	for position, page := range globalGuides.Pages {
		rows.WriteString("\n          <div class=\"receipt-line\"><i>" +
			fmt.Sprintf("%02d", position+1) + "</i><b><a href=\"" + globalGuidesPath + "/" + html.EscapeString(page.Slug) + "\">" +
			html.EscapeString(page.Question) + "</a></b><span>" + html.EscapeString(strings.ToUpper(page.Intent)) + "</span></div>")
	}
	return `      <section class="receipt-layout" aria-labelledby="page-title">
        <div class="page-copy">
          <h1 id="page-title">` + html.EscapeString(index.H1) + `<br><em>` + html.EscapeString(index.H1Emphasis) + `</em></h1>
          <p class="lede">` + renderGlobalGuideInline(index.Lede) + `</p>
          <p class="micro">` + html.EscapeString(index.Micro) + `</p>
        </div>
        <section class="receipt" aria-labelledby="receipt-title">
          <div class="receipt-head"><h2 id="receipt-title">` + html.EscapeString(index.ReceiptLabel) + `</h2><span>` + index.ReceiptTag + `</span></div>` +
		rows.String() + `
          <div class="receipt-total"><small>` + html.EscapeString(index.CTAMicro) + `</small><a class="primary" href="` + html.EscapeString(index.CTAHref) + `">` + html.EscapeString(index.CTALabel) + `</a></div>
          <nav class="receipt-links" aria-label="BeefAPI resources"><a href="/docs/quickstart">Quickstart</a><a href="/pricing">Pricing</a><a href="/docs/clients">Client setup</a><a href="/faq">FAQ</a></nav>
        </section>
      </section>`
}

// globalGuideEnglishPage projects an answer page into the shared public page
// shell so title, description, canonical URL, hreflang, header and footer all
// come from the existing implementation.
func globalGuideEnglishPage(slug string) (englishPublicPage, bool) {
	page, ok := globalGuidePageBySlug(slug)
	if !ok {
		return englishPublicPage{}, false
	}
	return englishPublicPage{
		Path:        globalGuidesPath + "/" + page.Slug,
		Title:       page.Title,
		Description: page.Description,
		Body:        renderGlobalGuideBody(page),
	}, true
}

func globalGuideIndexEnglishPage() englishPublicPage {
	return englishPublicPage{
		Path:        globalGuidesPath,
		Title:       globalGuides.Index.Title,
		Description: globalGuides.Index.Description,
		Body:        renderGlobalGuideIndexBody(),
	}
}
