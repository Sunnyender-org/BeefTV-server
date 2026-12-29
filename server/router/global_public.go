package router

import (
	"fmt"
	"html"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// englishPublicOrigin is the domain that owns the English public pages. The
// pages live at clean paths on that host; every legacy /en/* path answers a
// permanent redirect so old links stay alive on any host.
const (
	englishPublicOrigin       = "https://global.beefapi.com"
	englishPublicOGImageURL   = englishPublicOrigin + "/global/og-card.png"
	globalAppShellTitle       = "BeefAPI | Unified AI API for developers"
	globalAppShellDescription = "BeefAPI connects developers to text, image, and video models through one API key, with prepaid USD credit and per-request usage records."
)

func isLegacyEnglishPath(path string) bool {
	return path == "/en" || strings.HasPrefix(path, "/en/")
}

// legacyEnglishRedirectTarget maps /en/* onto the clean global path.
func legacyEnglishRedirectTarget(path string) string {
	target := strings.TrimPrefix(path, "/en")
	if target == "" || target == "/" {
		return "/"
	}
	return target
}

var buildEnglishPricingPricebook = controller.BuildGlobalUSDPublicPricebook

type englishPublicPage struct {
	Path        string
	Title       string
	Description string
	Body        string
}

func englishPublicPagesMiddleware() gin.HandlerFunc {
	pages := map[string]englishPublicPage{
		"/pricing": {
			Path:        "/pricing",
			Title:       "Model pricing in USD | BeefAPI",
			Description: "Compare current BeefAPI model input, output, and per-request prices in USD before creating an API key.",
		},
		"/faq": {
			Path:        "/faq",
			Title:       "FAQ | BeefAPI",
			Description: "Answers about BeefAPI USD credit, payment availability, refunds, API keys, service access, and support.",
			Body: `      <section class="receipt-layout" aria-labelledby="page-title">
        <div class="page-copy">
          <h1 id="page-title">Short answers.<br><em>Clear boundaries.</em></h1>
          <p class="lede">How BeefAPI works, from API keys and USD credit to usage records and refunds.</p>
          <p class="micro">CREDIT · CHECKOUT · KEYS · SUPPORT</p>
        </div>
        <section class="receipt receipt-faq" aria-labelledby="receipt-title">
          <div class="receipt-head"><h2 id="receipt-title">COMMON QUESTIONS</h2><span>BEEFAPI<br>HELP RECEIPT</span></div>
          <details open><summary>What is BeefAPI?</summary><p>BeefAPI is a unified AI API for developers building applications and using coding tools. One API key connects you to supported text, image, and video models, with prepaid USD credit and per-request usage records.</p></details>
          <details><summary>How do I get started?</summary><p>Create an API key in the <a href="/console">console</a>, add USD credit, and follow the <a href="/docs/quickstart">quickstart</a> to send your first request. OpenAI-compatible clients use <code>https://global.beefapi.com/v1</code> as the base URL. Check the <a href="/pricing">price list</a> for available model IDs and rates.</p></details>
          <details><summary>What is USD credit?</summary><p>A stable display unit for account balance and API usage. Payments, fees, refunds, and exchange rates are always settled from the original payment record.</p></details>
		  <details><summary>Can I add USD credit now?</summary><p>Yes. Sign in, open Billing, choose an amount at checkout, and wait for the confirmed credit to appear in your wallet.</p></details>
          <details><summary>Where do I create an API key?</summary><p>Sign in, open API Keys, create a key, and keep it on your server. Do not expose it in browser code or public repositories.</p></details>
          <details><summary>How are refunds handled?</summary><p>Email support with your order reference from Billing. A person reviews the request against the original payment and replies by email.</p></details>
          <details><summary>Where can I check usage?</summary><p>The Usage page shows model, time, request ID, status, and USD consumption for your account.</p></details>
          <details><summary>Which website is official?</summary><p>This service is at <a href="https://global.beefapi.com/">https://global.beefapi.com/</a>. Documentation is at <a href="https://docs.global.beefapi.com/docs">https://docs.global.beefapi.com/docs</a>. beefapi.com is the separate Chinese-site entry. Keys and credit from there cannot be used here.</p></details>
          <details><summary>How is usage charged?</summary><p>Check the unit shown for each model: text commonly uses token units, while image and video units depend on the model. Current rates are on the <a href="/pricing">price list</a>. The Usage page shows the recorded USD cost of each request.</p></details>
          <details><summary>Who is this for?</summary><p>Developers who already use an API key or an OpenAI-compatible or Anthropic-compatible client. Availability is not guaranteed for every request. For a ready-made chat or editing app, choose an end-user application instead; BeefAPI supplies the API layer.</p></details>
          <details><summary>How should I compare API services?</summary><p>Start with the exact models and endpoints your application needs. Compare pricing using the same input, output, cache and media units; check supported client features, limits, failure handling, data policies and support. Test a representative request and inspect its result and recorded cost before committing. Use the <a href="/pricing">price list</a>, <a href="/docs/clients">client guide</a> and <a href="/docs/errors">error guide</a> to evaluate BeefAPI against those requirements.</p></details>
          <div class="receipt-total"><small>NEED A STARTING POINT?</small><a class="primary" href="/docs/quickstart">Quickstart</a></div>
          <nav class="receipt-links" aria-label="BeefAPI resources"><a href="/refund">Refund policy</a><a href="/docs/billing">Billing</a></nav>
        </section>
      </section>`,
		},
		"/about": {
			Path:        "/about",
			Title:       "About BeefAPI",
			Description: "What BeefAPI is, who it is for, how billing and usage records work, and how to reach support.",
			Body: `      <section class="receipt-layout" aria-labelledby="page-title">
        <div class="page-copy">
          <h1 id="page-title">About BeefAPI.<br><em>Built for developers.</em></h1>
          <p class="lede">BeefAPI is a unified AI API for developers building applications and using coding tools. One API key connects you to supported text, image, and video models, with prepaid USD credit and per-request usage records.</p>
          <p class="micro">WHAT IT IS · WHO IT IS FOR · HOW IT WORKS</p>
        </div>
        <section class="receipt" aria-labelledby="receipt-title">
          <div class="receipt-head"><h2 id="receipt-title">BEEFAPI AT A GLANCE</h2><span>BEEFAPI<br>SERVICE FACTS</span></div>
          <div class="receipt-line"><i>01</i><b>global.beefapi.com/v1</b><span>API BASE URL</span></div>
          <div class="receipt-line"><i>02</i><b>Prepaid USD credit</b><span>BILLING</span></div>
          <div class="receipt-line"><i>03</i><b>A usage record for each request</b><span>USAGE</span></div>
          <div class="receipt-line"><i>04</i><b><!--email_off-->support@beefapi.com<!--/email_off--></b><span>SUPPORT</span></div>
          <h3>Who it is for</h3>
          <p>Developers who already use an API key or an OpenAI-compatible or Anthropic-compatible client. If you want a ready-made chat or editing app, choose an end-user application; BeefAPI supplies the API layer.</p>
          <h3>How it works</h3>
          <p>Create an API key in the <a href="/console">console</a>, add USD credit, and send requests to the base URL. Current models and rates are on the <a href="/pricing">price list</a>. The Usage page shows the model, time, request ID, status, and USD cost of each request.</p>
          <h3>Official sites</h3>
          <p>This service is at <a href="https://global.beefapi.com/">global.beefapi.com</a>, with documentation at <a href="https://docs.global.beefapi.com/docs">docs.global.beefapi.com</a>. beefapi.com is our separate Chinese site, and its keys and credit do not work here.</p>
          <h3>Open source</h3>
          <p>BeefAPI is built on <a href="https://github.com/QuantumNous/new-api" target="_blank" rel="noopener noreferrer">New API</a>, an open-source project by QuantumNous, licensed under AGPL-3.0.</p>
          <div class="receipt-note"><b>Availability</b><span>NOT GUARANTEED FOR EVERY REQUEST</span><p>Model routes can degrade or fail. The <a href="/status">status page</a> shows recorded route observations.</p></div>
          <div class="receipt-total"><small>READY TO SEND A REQUEST?</small><a class="primary" href="/docs/quickstart">Quickstart</a></div>
          <nav class="receipt-links" aria-label="BeefAPI resources"><a href="/faq">FAQ</a><a href="/pricing">Pricing</a><a href="/refund">Refunds</a></nav>
        </section>
      </section>`,
		},
		"/legal/terms": {
			Path:        "/legal/terms",
			Title:       "Terms of service | BeefAPI",
			Description: "The plain-language terms for using BeefAPI: API access billed from prepaid USD credit, key safety, fair use, and availability.",
			Body: `      <section class="receipt-layout" aria-labelledby="page-title">
        <div class="page-copy">
          <h1 id="page-title">Plain terms.<br><em>No surprises.</em></h1>
          <p class="lede">What you can expect from BeefAPI, and what BeefAPI expects from your account.</p>
          <p class="micro">API ACCESS · USD CREDIT · FAIR USE</p>
        </div>
        <section class="receipt" aria-labelledby="receipt-title">
          <div class="receipt-head"><h2 id="receipt-title">TERMS OF SERVICE</h2><span>BEEFAPI<br>SERVICE TERMS</span></div>
          <h3>The service</h3>
          <p>BeefAPI gives your API keys access to AI models through one OpenAI-compatible endpoint. Usage is billed from the prepaid USD credit on your account.</p>
          <div class="receipt-line"><i>01</i><b>Keep your API keys private</b><span>YOUR SIDE</span></div>
          <div class="receipt-line"><i>02</i><b>Use the service lawfully</b><span>FAIR USE</span></div>
          <div class="receipt-line"><i>03</i><b>Usage is charged to prepaid credit</b><span>USD</span></div>
          <div class="receipt-note"><b>Availability</b><span>NOT GUARANTEED FOR EVERY REQUEST</span><p>Model routes can degrade or fail. The status page shows recorded outages; build retries into your client. These terms can change, and the current version always lives on this page.</p></div>
          <div class="receipt-total"><small>QUESTIONS ABOUT THESE TERMS?</small><a class="primary" href="mailto:support@beefapi.com">Email support</a></div>
          <nav class="receipt-links" aria-label="BeefAPI resources"><a href="/privacy">Privacy</a><a href="/refund">Refunds</a></nav>
        </section>
      </section>`,
		},
		"/privacy": {
			Path:        "/privacy",
			Title:       "Privacy | BeefAPI",
			Description: "What BeefAPI stores about your account and requests, why it is stored, and where request content goes.",
			Body: `      <section class="receipt-layout" aria-labelledby="page-title">
        <div class="page-copy">
          <h1 id="page-title">Your data.<br><em>Only what runs the service.</em></h1>
          <p class="lede">What BeefAPI stores about your account and requests, and why.</p>
          <p class="micro">ACCOUNT · BILLING · REQUEST LOGS</p>
        </div>
        <section class="receipt" aria-labelledby="receipt-title">
          <div class="receipt-head"><h2 id="receipt-title">PRIVACY</h2><span>BEEFAPI<br>DATA PRACTICES</span></div>
          <h3>What we store</h3>
          <p>Your sign-in details, payment records, and a log for each request: time, model, token counts, and the credit charged.</p>
          <div class="receipt-line"><i>01</i><b>Account email and sign-in</b><span>ACCESS</span></div>
          <div class="receipt-line"><i>02</i><b>Payment records</b><span>BILLING</span></div>
          <div class="receipt-line"><i>03</i><b>Request logs: time, model, tokens, cost</b><span>USAGE</span></div>
          <div class="receipt-note"><b>Prompt content</b><span>ROUTED TO THE MODEL YOU CALL</span><p>Request content is forwarded to the selected model provider to produce your response. BeefAPI does not sell your data or use it for advertising.</p></div>
          <div class="receipt-total"><small>DATA QUESTIONS OR DELETION REQUESTS?</small><a class="primary" href="mailto:support@beefapi.com">Email support</a></div>
          <nav class="receipt-links" aria-label="BeefAPI resources"><a href="/legal/terms">Terms</a><a href="/refund">Refunds</a></nav>
        </section>
      </section>`,
		},
		"/refund": {
			Path:        "/refund",
			Title:       "Refunds | BeefAPI",
			Description: "How to request a refund on BeefAPI credit: email support with your order reference and a person reviews it against the original payment.",
			Body: `      <section class="receipt-layout" aria-labelledby="page-title">
        <div class="page-copy">
          <h1 id="page-title">Refunds.<br><em>Reviewed by a person.</em></h1>
          <p class="lede">How to ask for a refund on your credit, and what happens after you ask.</p>
          <p class="micro">EMAIL SUPPORT · ORDER REFERENCE · ORIGINAL PAYMENT</p>
        </div>
        <section class="receipt" aria-labelledby="receipt-title">
          <div class="receipt-head"><h2 id="receipt-title">REFUNDS</h2><span>BEEFAPI<br>REFUND PATH</span></div>
          <h3>How it works</h3>
          <p>Email support from your account email and include the order reference shown in Billing. A person reviews the request against the original payment.</p>
          <div class="receipt-line"><i>01</i><b>Send your order reference</b><span>FROM BILLING</span></div>
          <div class="receipt-line"><i>02</i><b>Review against the original payment</b><span>MANUAL</span></div>
          <div class="receipt-line"><i>03</i><b>The decision arrives by email</b><span>SUPPORT</span></div>
          <div class="receipt-note"><b>No automatic outcome</b><span>EACH CASE IS REVIEWED</span><p>Approval, amount, and method depend on the original payment and the usage already charged to your account. The reply explains the decision.</p></div>
          <div class="receipt-total"><small>START A REFUND REQUEST</small><a class="primary" href="mailto:support@beefapi.com">Email support</a></div>
          <nav class="receipt-links" aria-label="BeefAPI resources"><a href="/faq">FAQ</a><a href="/legal/terms">Terms</a></nav>
        </section>
      </section>`,
		},
	}
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		if isLegacyEnglishPath(path) {
			target := legacyEnglishRedirectTarget(path)
			if !isGlobalSiteRequest(c) {
				target = englishPublicOrigin + target
			}
			c.Redirect(http.StatusPermanentRedirect, target)
			c.Abort()
			return
		}
		if !isGlobalSiteRequest(c) {
			c.Next()
			return
		}
		if path == englishPricingJSONPath || path == sharedPricingJSONPath {
			serveEnglishPricingJSON(c)
			c.Abort()
			return
		}
		if guide, ok := globalGuideEnglishPageForPath(path); ok {
			serveEnglishGuidePage(c, guide)
			return
		}
		if normalizeEnglishPublicPath(path) == globalGuidesPath {
			serveEnglishGuidePage(c, globalGuideIndexEnglishPage())
			return
		}
		page, ok := pages[normalizeEnglishPublicPath(path)]
		if !ok {
			c.Next()
			return
		}
		if page.Path == "/pricing" {
			page.Body = renderEnglishPricingBody(buildEnglishPricingPricebook())
		}
		c.Header("Cache-Control", "public, max-age=300, must-revalidate")
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(renderEnglishPublicPage(page)))
		c.Abort()
	}
}

// globalGuideEnglishPageForPath resolves /guides/<slug> to a catalog page. An
// unknown slug is deliberately not resolved here: it falls through to the
// global fallback handler, which answers 404 with noindex.
func globalGuideEnglishPageForPath(path string) (englishPublicPage, bool) {
	normalized := normalizeEnglishPublicPath(path)
	slug, found := strings.CutPrefix(normalized, globalGuidesPath+"/")
	if !found || slug == "" || strings.Contains(slug, "/") {
		return englishPublicPage{}, false
	}
	return globalGuideEnglishPage(slug)
}

// serveEnglishGuidePage renders a guide page and, for a real navigation,
// attributes the view through the existing attribution entry points.
//
// The /guides hub and the individual guides use different ones on purpose. The
// hub records the discovery page view, so an external referrer or campaign that
// lands on the hub is stored in the source cookies and survives the click into a
// guide. A guide page then records the answer page view, which adds the
// answer-slug cookie that registration and payment attribution read. Recording
// the hub as an answer page would fabricate an answer attribution for a visitor
// who never opened an answer.
//
// The response is private and uncacheable on purpose. A page view sets the
// visitor, session, source and answer-slug cookies and writes an attribution
// event, so a shared public cache would let one visitor's cookies and
// attribution reach another. HEAD requests, known agent user agents and the GEO
// smoke header are handled inside the recorder and never create a human page
// view.
func serveEnglishGuidePage(c *gin.Context, page englishPublicPage) {
	if c.Request.Method == http.MethodGet {
		slug, isGuide := strings.CutPrefix(page.Path, globalGuidesPath+"/")
		switch {
		case isGuide && slug != "":
			controller.RecordGlobalGuidePageView(c, slug, page.Path)
		case page.Path == globalGuidesPath:
			controller.RecordGlobalGuideIndexView(c, page.Path)
		}
	}
	c.Header("Cache-Control", "private, no-store, max-age=0")
	c.Header("Vary", "User-Agent")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(renderEnglishPublicPage(page)))
	c.Abort()
}

// On the global host both paths serve the USD pricebook. The shared CNY
// snapshot that WebMCP tools and the OpenAPI spec describe is only reachable
// through its canonical origin (beefapi.com/pricing.json); serving it from
// global.beefapi.com made readers compare the wrong pricebook.
const englishPricingJSONPath = "/pricing.usd.json"
const sharedPricingJSONPath = "/pricing.json"

func serveEnglishPricingJSON(c *gin.Context) {
	c.Header("Cache-Control", "public, max-age=300, must-revalidate")
	c.JSON(http.StatusOK, buildEnglishPricingPricebook())
}

// servePublicPricingJSON backs /pricing.json: the USD pricebook on the global
// host, the shared CNY snapshot everywhere else.
func servePublicPricingJSON(c *gin.Context) {
	if isGlobalSiteRequest(c) {
		serveEnglishPricingJSON(c)
		return
	}
	controller.GetPublicPricingSnapshot(c)
}

var englishPricingFamilyOrder = []string{"Claude", "GPT", "Grok", "DeepSeek", "GLM", "Gemini", "Kimi", "Other"}

func englishPricingModelFamily(modelName string) string {
	name := strings.ToLower(strings.TrimSpace(modelName))
	switch {
	case strings.HasPrefix(name, "claude"):
		return "Claude"
	case strings.HasPrefix(name, "gpt"), strings.HasPrefix(name, "o1"), strings.HasPrefix(name, "o3"):
		return "GPT"
	case strings.HasPrefix(name, "grok"):
		return "Grok"
	case strings.HasPrefix(name, "deepseek"):
		return "DeepSeek"
	case strings.HasPrefix(name, "glm"):
		return "GLM"
	case strings.HasPrefix(name, "gemini"):
		return "Gemini"
	case strings.HasPrefix(name, "kimi"):
		return "Kimi"
	default:
		return "Other"
	}
}

func englishPricingFamilyRank(family string) int {
	for i, name := range englishPricingFamilyOrder {
		if name == family {
			return i
		}
	}
	return len(englishPricingFamilyOrder)
}

func sortEnglishPricingRowsByFamily(rows []controller.GlobalUSDPublicPriceRow) []controller.GlobalUSDPublicPriceRow {
	sorted := append([]controller.GlobalUSDPublicPriceRow(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		leftFamily := englishPricingModelFamily(sorted[i].ModelName)
		rightFamily := englishPricingModelFamily(sorted[j].ModelName)
		leftRank := englishPricingFamilyRank(leftFamily)
		rightRank := englishPricingFamilyRank(rightFamily)
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		return sorted[i].ModelName < sorted[j].ModelName
	})
	return sorted
}

// splitEnglishPricingRows separates the catalog into the three billing shapes
// the page renders with different columns: per 1M tokens, per image/unit, and per
// video second/token.
func splitEnglishPricingRows(rows []controller.GlobalUSDPublicPriceRow) (text, image, video []controller.GlobalUSDPublicPriceRow) {
	for _, item := range rows {
		switch {
		case item.Mode == ratio_setting.GlobalUSDPriceModeVideo || (item.Mode == ratio_setting.GlobalUSDPriceModeRequest && len(item.PerSecondUSD) > 0):
			video = append(video, item)
		case item.Mode == ratio_setting.GlobalUSDPriceModeRequest:
			image = append(image, item)
		default:
			text = append(text, item)
		}
	}
	return text, image, video
}

func englishPricingModelCell(item controller.GlobalUSDPublicPriceRow) string {
	note := ""
	if item.PricingNote != "" {
		note = `<br><small>` + html.EscapeString(item.PricingNote) + `</small>`
	}
	return `<td class="model-cell" data-label="Model"><b>` + html.EscapeString(item.ModelName) + `</b>` + note + `</td>`
}

func englishPricingComparisonCell(item controller.GlobalUSDPublicPriceRow) string {
	var cell strings.Builder
	cell.WriteString(`<td data-label="Vs official">`)
	comparison, explanation := englishOfficialPriceComparison(item)
	if item.OfficialSource != "" {
		cell.WriteString(`<a href="` + html.EscapeString(item.OfficialSource) + `" title="` + html.EscapeString(explanation) + `" target="_blank" rel="noopener noreferrer">`)
	}
	cell.WriteString(html.EscapeString(comparison))
	if item.OfficialSource != "" {
		cell.WriteString(`</a>`)
	}
	cell.WriteString(`</td>`)
	return cell.String()
}

func englishPricingTable(title, caption, headers string, body string) string {
	return `<h2 class="pricebook-section">` + title + `<small>` + caption + `</small></h2>
		<div class="price-table-wrap"><table><thead><tr>` + headers + `</tr></thead><tbody>` + body + `</tbody></table></div>`
}

func renderEnglishTextPricingRows(rows []controller.GlobalUSDPublicPriceRow) string {
	var out strings.Builder
	currentFamily := ""
	for _, item := range sortEnglishPricingRowsByFamily(rows) {
		family := englishPricingModelFamily(item.ModelName)
		if family != currentFamily {
			currentFamily = family
			out.WriteString(`<tr class="family-row"><th colspan="6">`)
			out.WriteString(html.EscapeString(family))
			out.WriteString(`</th></tr>`)
		}
		cacheRead, cacheWrite := "—", "—"
		if item.CacheReadUSD != nil {
			cacheRead = formatEnglishUSD(*item.CacheReadUSD)
		}
		if item.CacheWriteUSD != nil {
			cacheWrite = formatEnglishUSD(*item.CacheWriteUSD)
		}
		out.WriteString(`<tr>` + englishPricingModelCell(item))
		out.WriteString(`<td data-label="Input">` + formatEnglishUSD(item.InputUSD) + `</td>`)
		out.WriteString(`<td data-label="Output">` + formatEnglishUSD(item.OutputUSD) + `</td>`)
		out.WriteString(`<td data-label="Cache read">` + cacheRead + `</td>`)
		out.WriteString(`<td data-label="Cache write">` + cacheWrite + `</td>`)
		out.WriteString(englishPricingComparisonCell(item) + `</tr>`)
	}
	return out.String()
}

func renderEnglishImagePricingRows(rows []controller.GlobalUSDPublicPriceRow) string {
	var out strings.Builder
	for _, item := range rows {
		unit := " / image"
		switch item.Unit {
		case "request":
			unit = " / request"
		case "minute":
			unit = " / minute"
		case "credit":
			unit = " / credit"
		case "second":
			unit = " / second"
		}
		out.WriteString(`<tr>` + englishPricingModelCell(item))
		price := englishImageDefaultPrice(item.ImagePriceTable)
		if price == "" {
			price = `<span>` + formatEnglishUSD(item.PerRequestUSD) + `<small>` + unit + `</small></span>`
		}
		out.WriteString(`<td data-label="Per image">` + price + `</td>`)
		out.WriteString(englishPricingComparisonCell(item) + `</tr>`)
		out.WriteString(englishImageTierDetails(item.ModelName, item.ImagePriceTable))
	}
	return out.String()
}

func englishVideoPricingResolutions(rows []controller.GlobalUSDPublicPriceRow) []string {
	resolutions := []string{"480p", "720p", "1080p"}
	for _, item := range rows {
		if item.PerSecondUSD["4k"] > 0 {
			resolutions = append(resolutions, "4k")
			break
		}
	}
	return resolutions
}

func renderEnglishVideoPricingRows(rows []controller.GlobalUSDPublicPriceRow, resolutions []string) string {
	var out strings.Builder
	for _, item := range rows {
		referenceImage := "—"
		if item.ReferenceImageUSD != nil && *item.ReferenceImageUSD > 0 {
			referenceImage = `<span>` + formatEnglishUSD(*item.ReferenceImageUSD) + `<small> / image</small></span>`
		}
		out.WriteString(`<tr>` + englishPricingModelCell(item))
		if len(item.VideoTokenRates) > 0 && len(item.PerSecondUSD) == 0 {
			rateByRes := make(map[string]controller.GlobalUSDVideoTokenRate, len(item.VideoTokenRates))
			for _, r := range item.VideoTokenRates {
				rateByRes[r.Resolution] = r
			}
			for _, resolution := range resolutions {
				label := resolution
				if resolution == "4k" {
					label = "4K"
				}
				r, ok := rateByRes[resolution]
				cell := "—"
				if ok && r.OutputUSD > 0 {
					cell = `<span>` + formatEnglishUSD(r.OutputUSD) + `<small> / 1M tok</small></span>`
					if r.InputUSD > 0 {
						cell += `<br><small>ref ` + formatEnglishUSD(r.InputUSD) + ` / 1M tok</small>`
					}
				}
				out.WriteString(`<td data-label="` + label + `">` + cell + `</td>`)
			}
		} else {
			for _, resolution := range resolutions {
				label := resolution
				if resolution == "4k" {
					label = "4K"
				}
				rate := item.PerSecondUSD[resolution]
				cell := "—"
				if rate > 0 {
					cell = `<span>` + formatEnglishUSD(rate) + `<small> / second</small></span>`
					if hdr := item.HDRPerSecondUSD[resolution]; hdr > 0 {
						cell += `<br><small>HDR +` + formatEnglishUSD(hdr) + ` / second</small>`
					}
				}
				out.WriteString(`<td data-label="` + label + `">` + cell + `</td>`)
			}
		}
		out.WriteString(`<td data-label="Input image">` + referenceImage + `</td>`)
		out.WriteString(englishPricingComparisonCell(item) + `</tr>`)
	}
	return out.String()
}

func renderEnglishPricingBody(pricebook controller.GlobalUSDPublicPricebook) string {
	text, image, video := splitEnglishPricingRows(pricebook.Rows)
	var tables strings.Builder
	if len(text) > 0 {
		tables.WriteString(englishPricingTable("Text models", "USD per 1M tokens",
			`<th>Model</th><th>Input</th><th>Output</th><th>Cache read</th><th>Cache write</th><th>Vs official</th>`,
			renderEnglishTextPricingRows(text)))
	}
	if len(image) > 0 {
		tables.WriteString(englishPricingTable("Image models", "USD per image; quality and resolution tiers shown below",
			`<th>Model</th><th>Per image</th><th>Vs official</th>`,
			renderEnglishImagePricingRows(image)))
	}
	if len(video) > 0 {
		videoResolutions := englishVideoPricingResolutions(video)
		var headers strings.Builder
		headers.WriteString(`<th>Model</th>`)
		for _, resolution := range videoResolutions {
			if resolution == "4k" {
				headers.WriteString(`<th>4K</th>`)
			} else {
				headers.WriteString(`<th>` + resolution + `</th>`)
			}
		}
		headers.WriteString(`<th>Input image</th><th>Vs official</th>`)
		tables.WriteString(englishPricingTable("Video models", "USD per generated second, by output resolution",
			headers.String(),
			renderEnglishVideoPricingRows(video, videoResolutions)))
	}
	if tables.Len() == 0 {
		tables.WriteString(`<div class="price-table-wrap"><table><tbody><tr><td class="empty-pricebook" colspan="6">No public model prices are available right now. Check the authenticated model catalog before sending a request.</td></tr></tbody></table></div>`)
	}
	return `      <section class="pricebook pricebook-page" aria-labelledby="model-pricing-title">
		<div class="pricebook-head"><div><h1 id="model-pricing-title">Model pricing</h1><p>Text models are priced per 1M tokens, image models per image, and video models per generated second. The last column compares our price with the official reference.</p></div></div>
		` + tables.String() + `
		<p class="pricebook-note">Prices are shown in USD credit. A dash means the model has no separate cache price. A multiplier range means input, output or cache discounts differ, and an asterisk marks an incomplete comparison. Your signed-in account determines which models are available, and each completed request appears in Usage.</p>
	  </section>`
}

func englishOfficialPriceComparison(item controller.GlobalUSDPublicPriceRow) (string, string) {
	if len(item.OfficialPriceRatios) == 0 {
		return "—", "No equivalent official reference price"
	}
	low, high := math.Inf(1), 0.0
	var parts []string
	for _, label := range []string{"Input", "Output", "Cache read", "Cache write", "Per image", "Per second"} {
		if value, ok := item.OfficialPriceRatios[label]; ok {
			low = math.Min(low, value)
			high = math.Max(high, value)
			parts = append(parts, fmt.Sprintf("%s: %.4g× official", label, value))
		}
	}
	// One decimal in Chinese discount notation corresponds to two decimals
	// in a multiplier: 6.5 折 == 0.65×. Round upward only for display.
	format := func(v float64) string { return strconvFormatFloat(math.Ceil(v*100-1e-8)/100, 2) + "×" }
	text := format(high)
	if format(low) != format(high) {
		text = format(low) + "–" + format(high)
	}
	if item.OfficialComparisonNote != "" {
		text += "*"
		parts = append(parts, item.OfficialComparisonNote)
	}
	return text, strings.Join(parts, "; ")
}

func formatEnglishUSD(value float64) string {
	precision := 2
	if value > 0 && value < 0.01 {
		precision = 6
	} else if value < 1 {
		precision = 4
	}
	return "$" + strconvFormatFloat(value, precision)
}

func strconvFormatFloat(value float64, precision int) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.*f", precision, value), "0"), ".")
}

func englishPublicShareMeta(title, description, canonical string) string {
	escapedTitle := html.EscapeString(title)
	escapedDescription := html.EscapeString(description)
	escapedCanonical := html.EscapeString(canonical)
	return `<meta property="og:title" content="` + escapedTitle + `">
<meta property="og:description" content="` + escapedDescription + `">
<meta property="og:type" content="website">
<meta property="og:url" content="` + escapedCanonical + `">
<meta property="og:site_name" content="BeefAPI">
<meta property="og:image" content="` + englishPublicOGImageURL + `">
<meta property="og:image:width" content="2400">
<meta property="og:image:height" content="1260">
<meta name="twitter:card" content="summary_large_image">
<meta name="twitter:title" content="` + escapedTitle + `">
<meta name="twitter:description" content="` + escapedDescription + `">
<meta name="twitter:image" content="` + englishPublicOGImageURL + `">`
}

var globalShellTitlePattern = regexp.MustCompile(`(?is)<title\b[^>]*>.*?</title>`)
var globalShellDescriptionPattern = regexp.MustCompile(`(?is)<meta\b[^>]*\bname\s*=\s*["']description["'][^>]*>`)

func injectGlobalAppMetadata(page, title, description string) string {
	page = globalShellTitlePattern.ReplaceAllString(page, "")
	page = globalShellDescriptionPattern.ReplaceAllString(page, "")
	metadata := "<title>" + html.EscapeString(title) + "</title>\n" +
		`<meta name="description" content="` + html.EscapeString(description) + `">`
	return strings.Replace(page, "</head>", metadata+"\n</head>", 1)
}

func injectEnglishShareMeta(page, title, description, canonical string) string {
	meta := "\n" + englishPublicShareMeta(title, description, canonical)
	if strings.Contains(page, "</title>") {
		return strings.Replace(page, "</title>", "</title>"+meta, 1)
	}
	const head = "<head>"
	if i := strings.Index(strings.ToLower(page), head); i >= 0 {
		return page[:i+len(head)] + meta + page[i+len(head):]
	}
	return page
}

func englishPublicCanonicalURL(path string) string {
	normalized := normalizeEnglishPublicPath(path)
	if normalized == "" || normalized == "/" {
		return englishPublicOrigin + "/"
	}
	return englishPublicOrigin + normalized
}

// englishPublicHeaderHTML mirrors web/src/components/layout/GlobalPublicHeader.jsx.
// Go cannot import that React component; keep the markup and classes in lockstep.
func englishPublicHeaderHTML(path string) string {
	pricingCurrent, docsCurrent, statusCurrent, guidesCurrent := "", "", "", ""
	switch {
	case path == "/pricing":
		pricingCurrent = ` aria-current="page"`
	case path == "/docs" || strings.HasPrefix(path, "/docs/"):
		docsCurrent = ` aria-current="page"`
	case path == "/status":
		statusCurrent = ` aria-current="page"`
	case path == globalGuidesPath || strings.HasPrefix(path, globalGuidesPath+"/"):
		guidesCurrent = ` aria-current="page"`
	}
	return `<header class="global-public-header">
  <a class="global-public-header-brand" href="/" aria-label="BeefAPI home"><svg class="global-brand-mark" viewBox="0 0 1200 700" aria-hidden="true" focusable="false"><path fill="currentColor" fill-rule="evenodd" clip-rule="evenodd" d="M0 4H463C570 4 648 82 648 207C648 268 629 318 598 350C634 382 658 432 658 500C658 616 582 700 470 700H0ZM144 160H440C476 160 499 186 499 224C499 253 486 271 463 278H144ZM370 278H445L582 350H428ZM428 350H582L470 422H374ZM374 422H470C493 433 506 458 506 490C506 524 481 550 442 550H144V430H374Z"/><path fill="currentColor" d="M556 4H1122L1035 160H680C665 104 622 47 556 4Z"/><path fill="currentColor" d="M679 292H1200L1114 444H684C670 414 658 384 650 350C657 328 667 309 679 292Z"/></svg><span>BeefAPI</span></a>
  <nav class="global-public-header-links" aria-label="Primary navigation"><a href="/pricing"` + pricingCurrent + `>Pricing</a><a href="/guides"` + guidesCurrent + `>Guides</a><a href="/docs"` + docsCurrent + `>Docs</a><a href="/status"` + statusCurrent + `>Status</a></nav>
  <a class="global-public-header-cta" href="/console">Get started</a>
</header>`
}

// englishPublicDiscordLinkHTML mirrors GlobalDiscordLink.jsx: the invite comes
// from the admin setting, and the icon is hidden when no valid invite is set.
func englishPublicDiscordLinkHTML() string {
	_, invite := model.GlobalTesterConfig()
	if invite == "" {
		return ""
	}
	return `<a href="` + html.EscapeString(invite) + `" target="_blank" rel="noopener noreferrer" aria-label="Discord"><svg stroke="currentColor" fill="currentColor" stroke-width="0" role="img" viewBox="0 0 24 24" aria-hidden="true" height="1em" width="1em" xmlns="http://www.w3.org/2000/svg"><path d="M20.317 4.3698a19.7913 19.7913 0 00-4.8851-1.5152.0741.0741 0 00-.0785.0371c-.211.3753-.4447.8648-.6083 1.2495-1.8447-.2762-3.68-.2762-5.4868 0-.1636-.3933-.4058-.8742-.6177-1.2495a.077.077 0 00-.0785-.037 19.7363 19.7363 0 00-4.8852 1.515.0699.0699 0 00-.0321.0277C.5334 9.0458-.319 13.5799.0992 18.0578a.0824.0824 0 00.0312.0561c2.0528 1.5076 4.0413 2.4228 5.9929 3.0294a.0777.0777 0 00.0842-.0276c.4616-.6304.8731-1.2952 1.226-1.9942a.076.076 0 00-.0416-.1057c-.6528-.2476-1.2743-.5495-1.8722-.8923a.077.077 0 01-.0076-.1277c.1258-.0943.2517-.1923.3718-.2914a.0743.0743 0 01.0776-.0105c3.9278 1.7933 8.18 1.7933 12.0614 0a.0739.0739 0 01.0785.0095c.1202.099.246.1981.3728.2924a.077.077 0 01-.0066.1276 12.2986 12.2986 0 01-1.873.8914.0766.0766 0 00-.0407.1067c.3604.698.7719 1.3628 1.225 1.9932a.076.076 0 00.0842.0286c1.961-.6067 3.9495-1.5219 6.0023-3.0294a.077.077 0 00.0313-.0552c.5004-5.177-.8382-9.6739-3.5485-13.6604a.061.061 0 00-.0312-.0286zM8.02 15.3312c-1.1825 0-2.1569-1.0857-2.1569-2.419 0-1.3332.9555-2.4189 2.157-2.4189 1.2108 0 2.1757 1.0952 2.1568 2.419 0 1.3332-.9555 2.4189-2.1569 2.4189zm7.9748 0c-1.1825 0-2.1569-1.0857-2.1569-2.419 0-1.3332.9554-2.4189 2.1569-2.4189 1.2108 0 2.1757 1.0952 2.1568 2.419 0 1.3332-.946 2.4189-2.1568 2.4189Z"></path></svg></a>`
}

// englishPublicFooterHTML mirrors GlobalPublicFooter.jsx and its social links.
func englishPublicFooterHTML() string {
	return `<footer class="global-public-footer"><div class="global-public-footer-inner"><a class="global-public-footer-brand" href="/"><span>BeefAPI</span></a><nav class="global-public-footer-social" aria-label="Community"><a href="https://x.com/Beef_api" target="_blank" rel="noopener noreferrer" aria-label="X"><svg stroke="currentColor" fill="currentColor" stroke-width="0" role="img" viewBox="0 0 24 24" aria-hidden="true" height="1em" width="1em" xmlns="http://www.w3.org/2000/svg"><path d="M18.901 1.153h3.68l-8.04 9.19L24 22.846h-7.406l-5.8-7.584-6.638 7.584H.474l8.6-9.83L0 1.154h7.594l5.243 6.932ZM17.61 20.644h2.039L6.486 3.24H4.298Z"></path></svg></a>` + englishPublicDiscordLinkHTML() + `</nav><nav class="global-public-footer-links" aria-label="Footer"><a href="/pricing">Pricing</a><a href="/guides">Guides</a><a href="/docs">Docs</a><a href="/status">Status</a><a href="/faq">FAQ</a><a href="/about">About</a><a href="/privacy">Privacy</a><a href="/refund">Refunds</a></nav></div></footer>`
}

func renderEnglishPublicPage(page englishPublicPage) string {
	canonical := englishPublicOrigin + page.Path
	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>` + html.EscapeString(page.Title) + `</title>
<meta name="description" content="` + html.EscapeString(page.Description) + `">
<link rel="icon" href="/global-icon.svg?v=3">
<link rel="canonical" href="` + canonical + `">
<link rel="alternate" hreflang="en" href="` + canonical + `">
<link rel="alternate" hreflang="x-default" href="` + canonical + `">
` + englishPublicShareMeta(page.Title, page.Description, canonical) + `
<link rel="preconnect" href="https://fonts.googleapis.com">
<link rel="preconnect" href="https://fonts.gstatic.com" crossorigin>
<link rel="stylesheet" href="https://fonts.googleapis.com/css2?family=Schibsted+Grotesk:ital,wght@0,400..900;1,400..900&family=Geist+Mono:wght@400..700&display=swap">
<style>` + englishPublicCSS + `</style>
</head>
<body>
<a class="skip-link" href="#main-content">Skip to main content</a>
` + englishPublicHeaderHTML(page.Path) + `
<main id="main-content">
` + page.Body + `
</main>
` + englishPublicFooterHTML() + `
</body>
</html>`
}

func legalReceiptBody(label string, heading string, copy string, nextPath string, nextLabel string) string {
	return `      <section class="receipt-layout" aria-labelledby="page-title">
        <div class="page-copy">
          <h1 id="page-title">Operational rules.<br><em>Plain language.</em></h1>
          <p class="lede">A concise preview for sandbox validation. Final terms require business and legal approval before real-money launch.</p>
          <p class="micro">SANDBOX PREVIEW · REVIEW REQUIRED · NO REAL PAYMENT</p>
        </div>
        <section class="receipt" aria-labelledby="receipt-title">
          <div class="receipt-head"><h2 id="receipt-title">` + html.EscapeString(label) + `</h2><span>BEEFAPI<br>POLICY RECEIPT</span></div>
          <h3>` + html.EscapeString(heading) + `</h3>
          <p>` + html.EscapeString(copy) + `</p>
          <div class="receipt-line"><i>01</i><b>Scope</b><span>SANDBOX V1</span></div>
          <div class="receipt-line"><i>02</i><b>Review owner</b><span>BUSINESS / LEGAL</span></div>
          <div class="receipt-line"><i>03</i><b>Real-money launch</b><span>NOT APPROVED</span></div>
          <div class="receipt-note"><b>Release boundary</b><span>PREVIEW, NOT FINAL LEGAL ADVICE</span><p>This page documents the implemented product boundary. It does not replace final jurisdiction, tax, privacy, or consumer-law review.</p></div>
          <div class="receipt-total"><small>NEXT POLICY</small><a class="primary" href="` + html.EscapeString(nextPath) + `">` + html.EscapeString(nextLabel) + `</a></div>
          <nav class="receipt-links" aria-label="BeefAPI resources"><a href="/legal/terms">Terms</a><a href="/privacy">Privacy</a><a href="/refund">Refunds</a></nav>
        </section>
      </section>`
}

const englishPublicCSS = `
/* Tokens mirror the home page palette (global-home.css) in both schemes. */
:root {
  color-scheme: light;
  --paper: oklch(0.978 0.004 252);
  --card: oklch(0.995 0.002 255);
  --accent: oklch(0.5 0.19 264);
  --accent-deep: oklch(0.42 0.17 265);
  --ink: oklch(0.225 0.015 262);
  --soft: rgba(29, 36, 50, 0.64);
  --line: rgba(29, 36, 50, 0.14);
  --amber: #a58326;
  --sans: "Schibsted Grotesk", "Helvetica Neue", Arial, sans-serif;
  --mono: "Geist Mono", "JetBrains Mono", "SFMono-Regular", "SF Mono", Menlo, Consolas, monospace;
  --radius-sm: 6px;
  --radius-pill: 999px;
}
*, *::before, *::after { box-sizing: border-box; }
html {
  scroll-behavior: smooth;
  -webkit-text-size-adjust: 100%;
  overflow-x: clip;
}
body {
  margin: 0;
  min-height: 100vh;
  overflow-x: clip;
  background: var(--paper);
  color: var(--ink);
  font-family: var(--sans);
  font-size: 16px;
  line-height: 1.6;
  -webkit-font-smoothing: antialiased;
  touch-action: manipulation;
  background-image: none;
}
a { color: var(--ink); text-underline-offset: 4px; }
a:hover { color: var(--accent-deep); }
:focus-visible { outline: 2px solid var(--accent); outline-offset: 4px; }
.skip-link {
  position: fixed;
  top: 8px;
  left: 8px;
  z-index: 40;
  transform: translateY(-160%);
  min-height: 40px;
  display: inline-flex;
  align-items: center;
  padding: 8px 14px;
  background: var(--ink);
  color: var(--paper);
  text-decoration: none;
  font: 700 12px/1 var(--mono);
}
.skip-link:focus, .skip-link:focus-visible { transform: translateY(0); }
main, footer { width: min(1180px, calc(100% - 48px)); margin-inline: auto; }
.global-public-header {
  width: min(1240px, calc(100% - 64px));
  height: 84px;
  margin-inline: auto;
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  align-items: center;
  position: relative;
  z-index: 20;
}
.global-public-header-brand {
  display: inline-flex;
  align-items: center;
  gap: 11px;
  justify-self: start;
  color: var(--ink);
  font-size: 20px;
  font-weight: 700;
  letter-spacing: -0.02em;
  text-decoration: none;
}
.global-public-header-brand .global-brand-mark { width: 36px; height: auto; }
.global-public-header-links {
  display: flex;
  align-items: center;
  justify-self: center;
  gap: 32px;
}
.global-public-header-links a {
  min-height: 44px;
  display: inline-flex;
  align-items: center;
  color: var(--soft);
  font-size: 18px;
  font-weight: 600;
  text-decoration: none;
}
.global-public-header-links a:hover,
.global-public-header-links a[aria-current="page"] { color: var(--ink); }
.global-public-header-cta {
  justify-self: end;
  min-height: 48px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding-inline: 22px;
  border: 1px solid #fff;
  border-radius: var(--radius-pill);
  color: #14171f;
  background: #fff;
  font-size: 15px;
  font-weight: 700;
  text-decoration: none;
}
.global-public-header-cta:hover { transform: translateY(-1px); background: #f3f5f8; }
.receipt-layout {
  min-height: calc(100vh - 170px);
  display: grid;
  grid-template-columns: minmax(0, 0.9fr) minmax(390px, 0.72fr);
  gap: clamp(60px, 10vw, 150px);
  align-items: center;
  padding: 54px 0 72px;
}
.page-copy { min-width: 0; }
h1, h2, h3 { margin: 0; text-wrap: balance; overflow-wrap: anywhere; }
h1 {
  max-width: 690px;
  font-size: clamp(3.65rem, 6.6vw, 6.5rem);
  line-height: 0.94;
  letter-spacing: -0.04em;
  font-weight: 700;
}
h1 em { color: var(--accent); font-style: normal; }
.lede {
  max-width: 560px;
  margin: 28px 0 0;
  color: var(--soft);
  font-size: clamp(1.05rem, 1.7vw, 1.25rem);
  line-height: 1.6;
  text-wrap: pretty;
}
.micro {
  margin: 68px 0 0;
  color: var(--soft);
  font: 700 11px/1.7 var(--mono);
  letter-spacing: 0.08em;
}
.receipt {
  position: relative;
  min-width: 0;
  padding: 44px 38px 38px;
  background: var(--card);
  border: 1px solid var(--line);
  box-shadow: 0 30px 90px rgba(16, 22, 34, 0.1);
}
.receipt::before, .receipt::after {
  content: "";
  position: absolute;
  left: -1px;
  right: -1px;
  height: 13px;
  background: linear-gradient(135deg, transparent 8px, var(--card) 0) 0 0 / 16px 16px repeat-x;
}
.receipt::before { top: -13px; }
.receipt::after { bottom: -13px; transform: rotate(180deg); }
.receipt-head {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 20px;
  padding-bottom: 28px;
  border-bottom: 2px solid var(--ink);
}
.receipt-head h2 { font-size: clamp(1.35rem, 2vw, 1.65rem); line-height: 1.1; }
.receipt-head span {
  flex: 0 0 auto;
  color: var(--soft);
  font: 600 11px/1.4 var(--mono);
  letter-spacing: 0.1em;
  text-align: right;
}
.receipt h3 { margin: 28px 0 8px; font-size: 17px; }
.receipt > p { margin: 0 0 26px; color: var(--soft); text-wrap: pretty; }
.receipt-line {
  min-width: 0;
  display: grid;
  grid-template-columns: 44px minmax(0, 1fr) auto;
  gap: 12px;
  align-items: center;
  padding: 15px 0;
  border-top: 1px dashed var(--line);
}
.receipt-line i { color: var(--accent); font: 700 11px/1 var(--mono); font-style: normal; }
.receipt-line b { min-width: 0; font-size: 15px; overflow-wrap: anywhere; }
.receipt-line span { color: var(--soft); font: 600 11px/1 var(--mono); }
.receipt-note {
  display: grid;
  gap: 6px;
  margin-top: 18px;
  padding: 17px 0 4px;
  border-top: 2px solid var(--ink);
}
.receipt-note b { font-size: 1.05rem; }
.receipt-note span { color: var(--accent-deep); font: 600 11px/1.4 var(--mono); letter-spacing: 0.08em; }
.receipt-note p { margin: 2px 0 0; color: var(--soft); font-size: 0.85rem; line-height: 1.5; }
.receipt-faq details { border-top: 1px dashed var(--line); padding: 15px 0; }
.receipt-faq summary { cursor: pointer; font-size: 14px; font-weight: 600; }
.receipt-faq details p { margin: 8px 0 0; color: var(--soft); font-size: 13px; line-height: 1.55; }
.status-dot { width: 10px; height: 10px; border-radius: 50%; background: #2e7d57; }
.status-dot.gated { background: var(--amber); }
.receipt-total {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 18px;
  margin-top: 14px;
  padding-top: 20px;
  border-top: 2px solid var(--ink);
}
.receipt-total small {
  max-width: 190px;
  color: var(--soft);
  font: 600 11px/1.45 var(--mono);
  letter-spacing: 0.08em;
  overflow-wrap: anywhere;
}
.primary {
  min-width: 44px;
  min-height: 50px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0 20px;
  background: var(--ink);
  color: var(--paper);
  font: 700 11px/1 var(--mono);
  letter-spacing: 0.12em;
  text-decoration: none;
  transition-property: transform, background-color, color;
  transition-duration: 160ms;
}
.primary:active { transform: scale(0.97); }
.receipt-links {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px 20px;
  margin-top: 28px;
}
.receipt-links a {
  min-height: 40px;
  display: inline-flex;
  align-items: center;
  font-size: 13px;
  font-weight: 600;
}
/* Answer pages (/guides): bullet lists, inline code and the worked example.
   Everything here follows the receipt tokens and wraps at 390px. */
.receipt-layout.guide-layout {
  /* A guide runs several screens long; centering its receipt would leave the
     headline in the middle of the document. The hub keeps the centered hero. */
  align-items: start;
}
.guide-list {
  margin: 6px 0 0;
  padding-left: 20px;
  color: var(--soft);
}
.guide-list li {
  margin: 0 0 8px;
  font-size: 14px;
  line-height: 1.55;
  overflow-wrap: anywhere;
  text-wrap: pretty;
}
.guide-list li::marker { color: var(--accent); }
.receipt p code, .receipt li code {
  padding: 1px 5px;
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--ink) 7%, transparent);
  font: 500 0.86em/1.5 var(--mono);
  overflow-wrap: anywhere;
}
.guide-caption {
  margin: 20px 0 0;
  color: var(--soft);
  font: 600 11px/1.55 var(--mono);
  letter-spacing: 0.04em;
  text-wrap: pretty;
}
.guide-source-date {
  color: var(--soft);
  font: 600 11px/1.4 var(--mono);
  white-space: nowrap;
}
.guide-table {
  width: 100%;
  margin: 16px 0 0;
  border-collapse: collapse;
}
.guide-table caption {
  margin-bottom: 10px;
  color: var(--soft);
  font-size: 12px;
  line-height: 1.5;
  text-align: left;
  text-wrap: pretty;
}
.guide-table th, .guide-table td {
  padding: 10px 8px;
  border-bottom: 1px dashed var(--line);
  text-align: right;
  font: 500 12px/1.35 var(--mono);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.guide-table th {
  color: var(--soft);
  font-size: 10px;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  white-space: normal;
}
.guide-table th:first-child, .guide-table td:first-child {
  padding-left: 0;
  text-align: left;
  white-space: normal;
}
.guide-table tr.guide-table-total td {
  border-bottom: 0;
  border-top: 2px solid var(--ink);
  font-weight: 700;
}
.code-receipt pre {
  max-width: 100%;
  margin: 18px 0 0;
  padding: 16px;
  overflow-x: auto;
  -webkit-overflow-scrolling: touch;
  background: var(--paper);
  border: 1px solid var(--line);
  color: var(--ink);
  font: 12px/1.65 var(--mono);
  white-space: pre;
}
.code-receipt code { font: inherit; }
.pricebook {
  margin: 0 0 88px;
  padding: 42px;
  background: var(--card);
  border: 1px solid var(--line);
  box-shadow: 0 24px 70px rgba(16, 22, 34, 0.08);
}
.pricebook-head {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 28px;
  padding-bottom: 24px;
  border-bottom: 0;
}
.pricebook-head h1, .pricebook-head h2 {
  max-width: none;
  font-size: clamp(2rem, 4vw, 3.5rem);
  line-height: 1;
  letter-spacing: -0.035em;
  font-weight: 700;
}
.pricebook.pricebook-page {
  margin-top: clamp(40px, 6vw, 72px);
  padding-top: 0;
  border-top: 0;
}
.pricebook-head p:not(.micro) { margin: 10px 0 0; color: var(--soft); }
.pricebook-head > a {
  flex: 0 0 auto;
  min-height: 44px;
  display: inline-flex;
  align-items: center;
  font: 700 11px/1 var(--mono);
  letter-spacing: 0.08em;
}
.price-table-wrap { width: 100%; -webkit-overflow-scrolling: touch; }
.pricebook table { width: 100%; border-collapse: collapse; }
.pricebook th, .pricebook td {
  padding: 18px 16px;
  border-bottom: 1px dashed var(--line);
  text-align: center;
  vertical-align: middle;
}
.pricebook tbody tr { transition: background-color 120ms ease; }
.pricebook tbody tr:hover { background: color-mix(in srgb, var(--accent) 4%, transparent); }
.pricebook th {
  position: sticky;
  top: 0;
  z-index: 2;
  color: var(--soft);
  background: var(--paper);
  font: 600 11px/1.3 var(--mono);
  letter-spacing: 0.09em;
  text-transform: uppercase;
}
.pricebook th:first-child, .pricebook td:first-child { padding-left: 0; text-align: left; }
.pricebook td { font: 500 13px/1.35 var(--mono); font-variant-numeric: tabular-nums; }
.pricebook .model-cell {
  max-width: 440px;
  font-family: var(--sans);
  font-size: 15px;
  overflow-wrap: anywhere;
}
.pricebook .family-row th {
  position: static;
  padding: 26px 0 10px;
  color: var(--soft);
  background: transparent;
  font: 700 11px/1.3 var(--mono);
  letter-spacing: 0.12em;
  text-align: left;
  text-transform: uppercase;
}
.pricebook tbody tr.family-row:hover { background: transparent; }
.pricebook-section {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 6px 14px;
  margin: 40px 0 6px;
  color: var(--ink);
  font: 600 17px/1.3 var(--sans);
  letter-spacing: -0.01em;
}
.pricebook-section:first-of-type { margin-top: 8px; }
.pricebook-section small {
  color: var(--soft);
  font: 500 12px/1.4 var(--mono);
  letter-spacing: 0;
}
.pricebook-note {
  max-width: 760px;
  margin: 22px 0 0;
  color: var(--soft);
  font-size: 13px;
  text-wrap: pretty;
}
.empty-pricebook { padding-block: 34px !important; color: var(--soft); text-align: left !important; border-bottom: 0 !important; }
.image-price-summary { display: inline-flex; flex-direction: column; align-items: flex-end; }
.image-price-default { display: block; margin-bottom: 4px; color: var(--soft); font: 500 11px/1.5 var(--mono); }
.pricebook .image-tier-detail > td { padding: 0 0 26px; text-align: left; }
.image-tier-block { max-width: 720px; }
.image-tier-block p { margin: 10px 0; color: var(--soft); font: 500 12px/1.5 var(--sans); }
.image-tier-row { display: grid; grid-template-columns: minmax(72px, 1.2fr) repeat(3, minmax(0, 1fr)); gap: 12px; padding: 10px 0; border-bottom: 1px solid var(--line); }
.image-tier-row span { text-align: right; font: 500 12px/1.4 var(--mono); }
.image-tier-row span:first-child { text-align: left; }
.image-tier-row [role="columnheader"] { color: var(--soft); }
.global-public-footer {
  --gpf-ink: var(--global-home-ink, var(--ink, oklch(0.225 0.015 262)));
  --gpf-soft: var(--global-home-soft, var(--soft, rgba(29, 36, 50, 0.64)));
  --gpf-line: var(--global-home-line, var(--global-line, rgba(29, 36, 50, 0.14)));
  --gpf-max: var(--global-home-max, 1240px);
  border-top: 1px solid var(--gpf-line);
}

.global-public-footer-inner {
  box-sizing: border-box;
  width: min(var(--gpf-max), calc(100% - 64px));
  min-height: 115px;
  margin-inline: auto;
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  align-items: center;
  gap: 20px;
}

.global-public-footer-brand {
  display: inline-flex;
  align-items: center;
  color: var(--gpf-ink);
  font-size: 20px;
  font-weight: 700;
  letter-spacing: -0.02em;
  text-decoration: none;
}

.global-public-footer-links {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  justify-self: end;
  max-width: 280px;
  gap: 8px 20px;
}

.global-public-footer-links a {
  color: var(--gpf-soft);
  font-size: 14px;
  font-weight: 600;
  text-decoration: none;
}

.global-public-footer-links a:hover {
  color: var(--gpf-ink);
}

.global-public-footer-social {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 22px;
}

.global-public-footer-social a {
  display: inline-flex;
  color: var(--gpf-soft);
  line-height: 0;
  text-decoration: none;
}

.global-public-footer-social a:hover {
  color: var(--gpf-ink);
}

.global-public-footer-social svg {
  width: 16px;
  height: 16px;
  flex: 0 0 auto;
}

@media (max-width: 820px) {
  .global-public-footer-inner {
    width: min(100% - 40px, var(--gpf-max));
  }
}

@media (max-width: 480px) {
  .global-public-footer-inner {
    width: calc(100% - 32px);
    grid-template-columns: 1fr;
    justify-items: start;
    padding-block: 28px;
  }

  .global-public-footer-brand {
    font-size: 17px;
  }

  .global-public-footer-links {
    flex-wrap: wrap;
    justify-self: start;
  }
}

.global-public-footer { width: 100%; padding: 0; }
@media (prefers-color-scheme: dark) {
  :root {
    color-scheme: dark;
    --paper: #14161d;
    --card: #1b1e27;
    --ink: #e8ecf4;
    --soft: rgba(232, 236, 244, 0.7);
    --line: rgba(232, 236, 244, 0.17);
    --accent: #7d97ff;
    --accent-deep: #9db4ff;
    --amber: #b08d3f;
  }
  .receipt, .pricebook { box-shadow: 0 30px 90px rgba(0, 0, 0, 0.34); }
  .code-receipt pre { background: #12161f; color: #dbe2ee; }
}
@media (hover: hover) {
  .primary:hover { transform: translateY(-2px); background: var(--accent); color: #fff; }
}
@media (max-width: 900px) {
  main, footer { width: min(100% - 32px, 720px); }
  .receipt-layout {
    min-height: 0;
    grid-template-columns: 1fr;
    gap: 56px;
    padding: 54px 0 66px;
  }
  h1 { max-width: 12ch; font-size: clamp(3.6rem, 14vw, 5rem); }
  .micro { margin-top: 38px; }
  .pricebook { margin-bottom: 64px; padding: 32px; }
}
@media (max-width: 820px) {
  .global-public-header {
    width: min(100% - 40px, 1240px);
    height: 72px;
    display: flex;
    justify-content: space-between;
  }
  .global-public-header-links { display: none; }
}
@media (max-width: 480px) {
  main, footer { width: calc(100% - 28px); }
  .receipt-layout { gap: 48px; padding-top: 46px; }
  h1 { font-size: clamp(3.35rem, 15vw, 4.6rem); }
  .lede { font-size: 1.05rem; }
  .micro { display: none; }
  .receipt { padding: 36px 24px 32px; }
  .receipt-head { padding-bottom: 22px; }
  .receipt-total { align-items: stretch; flex-direction: column; }
  .receipt-total small { max-width: none; }
  .primary { width: 100%; }
  .code-receipt pre { padding: 12px; font-size: 11.5px; }
  .guide-list { padding-left: 18px; }
  .guide-list li { font-size: 13px; }
  .guide-table th, .guide-table td { padding: 9px 5px; font-size: 11px; }
  .guide-table th { font-size: 9.5px; letter-spacing: 0.04em; }
  .pricebook { padding: 26px 20px; }
  .pricebook-head { align-items: flex-start; flex-direction: column; gap: 12px; }
  .price-table-wrap { overflow: visible; }
  .pricebook table, .pricebook tbody { display: block; }
  .pricebook thead { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
  .pricebook tr {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 10px;
    padding: 18px 0;
    border-bottom: 1px dashed var(--line);
  }
  .pricebook td, .pricebook th {
    display: grid;
    grid-template-columns: 90px minmax(0, 1fr);
    gap: 12px;
    padding: 0;
    border: 0;
    text-align: right;
  }
  .pricebook td small { white-space: nowrap; }
  .pricebook td::before {
    content: attr(data-label);
    color: var(--soft);
    font: 700 9px/1.45 var(--mono);
    letter-spacing: 0.08em;
    text-align: left;
    text-transform: uppercase;
  }
  .pricebook .model-cell { display: block; grid-column: 1 / -1; max-width: none; text-align: left; }
  .pricebook .model-cell::before { display: none; }
  .pricebook .family-row {
    display: block;
    padding: 22px 0 8px;
    border-bottom: 1px solid var(--line);
  }
  .pricebook .family-row th {
    display: block;
    padding: 0;
    background: transparent;
    text-align: left;
  }
  .pricebook .empty-pricebook { display: block; grid-column: 1 / -1; }
  .pricebook .empty-pricebook::before { display: none; }
  .pricebook tr.image-tier-detail { display: block; padding-top: 0; }
  .pricebook .image-tier-detail > td { display: block; padding: 0 0 10px; }
  .pricebook .image-tier-detail > td::before { display: none; }
  .image-tier-row { gap: 8px; }
}
@media (max-width: 390px) {
  main, footer { width: calc(100% - 24px); }
  .receipt { padding-inline: 20px; }
  .receipt-line { grid-template-columns: 34px minmax(0, 1fr) auto; gap: 8px; }
  .receipt-line span { font-size: 10px; }
}

/* Sculpted Receipt: refinements shared by every public page. */
body { background-image: none; }
.receipt-layout {
  min-height: calc(100vh - 120px);
  grid-template-columns: minmax(0, 1fr) minmax(380px, 0.72fr);
  gap: clamp(64px, 9vw, 126px);
  padding: clamp(86px, 9vw, 122px) 0 104px;
}
.page-copy h1 {
  max-width: 720px;
  font-size: clamp(4rem, 6.3vw, 5.8rem);
  line-height: 0.98;
  letter-spacing: -0.04em;
  font-weight: 500;
}
.page-copy h1 em { color: var(--ink); }
.lede { max-width: 540px; margin-top: 30px; font-size: 18px; }
.micro { margin-top: 54px; color: var(--accent-deep); font-size: 11px; }
.receipt {
  padding: 38px 34px 34px;
  border: 0;
  box-shadow: 0 20px 58px rgba(16, 22, 34, 0.09), 0 1px 2px rgba(16, 22, 34, 0.1);
}
.receipt-head { padding-bottom: 22px; border-bottom-width: 1px; }
.receipt-head h2 { font-size: 21px; font-weight: 600; }
.receipt h3 { font-size: 16px; font-weight: 600; }
.receipt > p { font-size: 14px; }
.receipt-line { min-height: 56px; padding: 14px 0; border-top-style: solid; }
.receipt-line b { font-size: 14px; font-weight: 600; }
.receipt-line span { font-size: 11px; }
.receipt-note { border-top-width: 1px; }
.receipt-total { margin-top: 18px; border-top-width: 1px; }
.primary {
  min-height: 44px;
  padding-inline: 18px;
  border-radius: var(--radius-pill);
  font: 700 13px/1 var(--sans);
  letter-spacing: -0.01em;
}
.receipt-links { justify-content: flex-start; margin-top: 20px; }
.receipt-links a { font-size: 12px; font-weight: 600; }
.code-receipt pre { padding: 18px; border: 0; color: #dbe2ee; background: #141927; font-size: 11px; white-space: pre-wrap; overflow-wrap: anywhere; }
.pricebook {
  margin-bottom: 96px;
  padding: 38px 0 0;
  border: 0;
  border-top: 2px solid var(--ink);
  background: transparent;
  box-shadow: none;
}
.pricebook-head { border-bottom: 0; }
.pricebook-head h1, .pricebook-head h2 { font-weight: 500; }
.pricebook-head > a { font-family: var(--sans); font-size: 12px; letter-spacing: 0; }
.pricebook th, .pricebook td { border-bottom-style: solid; }
.pricebook .model-cell { font-size: 14px; font-weight: 600; }
.pricebook-note { font-size: 12px; }

@media (prefers-color-scheme: dark) {
  .receipt { box-shadow: 0 20px 58px rgba(0, 0, 0, 0.28); }
  .pricebook { box-shadow: none; }
}

@media (hover: hover) {
  .primary:hover { transform: translateY(-1px); background: #232a3a; color: #fff; }
}

@media (max-width: 900px) {
  .receipt-layout { grid-template-columns: 1fr; gap: 48px; padding-top: 70px; }
  .page-copy h1 { max-width: 13ch; font-size: clamp(3.5rem, 13vw, 4.7rem); }
  .lede { font-size: 17px; }
  .pricebook { padding-top: 30px; }
}

@media (max-width: 480px) {
  .receipt-layout { gap: 42px; padding: 54px 0 72px; }
  .page-copy h1 { font-size: clamp(3.25rem, 14vw, 4.2rem); }
  .lede { margin-top: 22px; font-size: 16px; }
  .receipt { padding: 32px 22px 28px; }
  .receipt-total { align-items: stretch; }
  .receipt-total .primary { width: 100%; }
  .pricebook { padding-inline: 0; }
}
@media (prefers-color-scheme: dark) {
  :root {
    color-scheme: dark;
    --paper: oklch(0.16 0.01 258);
    --card: oklch(0.2 0.012 258);
    --accent: oklch(0.68 0.14 262);
    --accent-deep: oklch(0.76 0.11 260);
    --ink: oklch(0.93 0.008 252);
    --soft: rgba(226, 232, 244, 0.7);
    --line: rgba(226, 232, 244, 0.17);
    --amber: #d8b25c;
  }
  /* Receipts stay printed paper, matching the home hero receipt; re-pin
     their inner tokens and inherited text color for light-surface contrast.
     The pricebook is a transparent surface and follows the dark tokens. */
  .receipt {
    --paper: oklch(0.978 0.004 252);
    --card: #fdfdfe;
    --ink: #1d2430;
    --soft: rgba(29, 36, 50, 0.64);
    --line: rgba(29, 36, 50, 0.16);
    --accent: #3d5ad7;
    --accent-deep: #2e46b8;
    color: var(--ink);
    color-scheme: light;
  }
  .global-public-header-cta { border-color: #fff; color: #14171f; background: #fff; }
}

@media (prefers-reduced-motion: reduce) {
  html { scroll-behavior: auto; }
  *, *::before, *::after {
    animation-duration: 0.01ms !important;
    animation-iteration-count: 1 !important;
    transition-duration: 0.01ms !important;
    scroll-behavior: auto !important;
  }
  .primary:hover, .primary:active { transform: none; }
}

`

func normalizeEnglishPublicPath(path string) string {
	if path == "/" {
		return path
	}
	return strings.TrimSuffix(path, "/")
}
