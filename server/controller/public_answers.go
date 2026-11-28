package controller

import (
	_ "embed"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

const (
	publicAnswerEventKeyPrefix = "geo_answer:"
	publicDiscoveryEventPrefix = "public_discovery:"
	publicAnswerCookie         = "beefapi_answer_slug"
	publicAnswerCampaign       = "geo-answer"
)

//go:embed public_answers.json
var publicAnswersJSON []byte

type PublicAnswerStep struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

type PublicAnswerFAQ struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type PublicAnswerSource struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

type PublicAnswerDefinition struct {
	Slug            string               `json:"slug"`
	Kind            string               `json:"kind"`
	SidebarTitle    string               `json:"sidebar_title"`
	DocsSection     string               `json:"docs_section"`
	Question        string               `json:"question"`
	Title           string               `json:"title"`
	Description     string               `json:"description"`
	DirectAnswer    string               `json:"direct_answer"`
	ModelName       string               `json:"model_name,omitempty"`
	FeaturedModels  []string             `json:"featured_models,omitempty"`
	Keywords        []string             `json:"keywords"`
	Takeaways       []string             `json:"takeaways"`
	Steps           []PublicAnswerStep   `json:"steps"`
	FAQs            []PublicAnswerFAQ    `json:"faqs"`
	Sources         []PublicAnswerSource `json:"sources"`
	PrimaryLabel    string               `json:"primary_label"`
	PrimaryTarget   string               `json:"primary_target"`
	SecondaryLabel  string               `json:"secondary_label"`
	SecondaryTarget string               `json:"secondary_target"`
	RelatedSlugs    []string             `json:"related_slugs"`
}

type PublicAnswerCatalog struct {
	SchemaVersion string                   `json:"schema_version"`
	Pages         []PublicAnswerDefinition `json:"pages"`
}

type PublicAnswerSourceLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type PublicAnswerDocument struct {
	SchemaVersion  string                   `json:"schema_version"`
	Kind           string                   `json:"kind"`
	GeneratedAt    string                   `json:"generated_at"`
	PricingVersion string                   `json:"pricing_version"`
	CanonicalURL   string                   `json:"canonical_url"`
	MarkdownURL    string                   `json:"markdown_url"`
	JSONURL        string                   `json:"json_url"`
	Currency       PublicPricingCurrency    `json:"currency"`
	Answer         PublicAnswerDefinition   `json:"answer"`
	Models         []PublicPricingModel     `json:"models,omitempty"`
	Sources        []PublicAnswerSourceLink `json:"sources"`
	Disclaimer     string                   `json:"disclaimer"`
}

type PublicAnswerListItem struct {
	Slug         string `json:"slug"`
	Kind         string `json:"kind"`
	KindLabel    string `json:"kind_label"`
	Question     string `json:"question"`
	Description  string `json:"description"`
	CanonicalURL string `json:"canonical_url"`
}

type PublicAnswerIndexDocument struct {
	SchemaVersion string                 `json:"schema_version"`
	Kind          string                 `json:"kind"`
	GeneratedAt   string                 `json:"generated_at"`
	CanonicalURL  string                 `json:"canonical_url"`
	MarkdownURL   string                 `json:"markdown_url"`
	JSONURL       string                 `json:"json_url"`
	Pages         []PublicAnswerListItem `json:"pages"`
}

type publicAnswerPriceRow struct {
	ModelName  string
	GroupLabel string
	InputCNY   string
	InputUSD   string
	OutputCNY  string
	OutputUSD  string
	UnitLabel  string
}

var publicAnswerCatalog = mustLoadPublicAnswerCatalog()

func mustLoadPublicAnswerCatalog() PublicAnswerCatalog {
	var catalog PublicAnswerCatalog
	if err := common.Unmarshal(publicAnswersJSON, &catalog); err != nil {
		panic(fmt.Sprintf("load public answer catalog: %v", err))
	}
	if err := validatePublicAnswerCatalog(catalog); err != nil {
		panic(err)
	}
	return catalog
}

func validatePublicAnswerCatalog(catalog PublicAnswerCatalog) error {
	if strings.TrimSpace(catalog.SchemaVersion) == "" {
		return fmt.Errorf("public answer catalog schema_version is required")
	}
	if len(catalog.Pages) == 0 {
		return fmt.Errorf("public answer catalog must contain pages")
	}
	seen := make(map[string]struct{}, len(catalog.Pages))
	for _, page := range catalog.Pages {
		if page.Slug == "" || page.SidebarTitle == "" || page.DocsSection == "" || page.Question == "" || page.DirectAnswer == "" {
			return fmt.Errorf("public answer page requires slug, sidebar_title, docs_section, question, and direct_answer")
		}
		if _, ok := seen[page.Slug]; ok {
			return fmt.Errorf("duplicate public answer slug %q", page.Slug)
		}
		seen[page.Slug] = struct{}{}
		if !isPublicAnswerTarget(page.PrimaryTarget) || !isPublicAnswerTarget(page.SecondaryTarget) {
			return fmt.Errorf("public answer page %q has invalid CTA target", page.Slug)
		}
	}
	for _, page := range catalog.Pages {
		for _, related := range page.RelatedSlugs {
			if _, ok := seen[related]; !ok {
				return fmt.Errorf("public answer page %q references unknown related slug %q", page.Slug, related)
			}
		}
	}
	return nil
}

func isPublicAnswerTarget(target string) bool {
	switch target {
	case "experience", "pricing", "register":
		return true
	default:
		return false
	}
}

func publicAnswerKindLabel(kind string) string {
	switch kind {
	case "pricing":
		return "实时价格"
	case "model":
		return "模型价格"
	case "setup":
		return "一键接入"
	case "choice":
		return "模型选择"
	default:
		return "小白入门"
	}
}

func publicAnswerDefinition(slug string) (PublicAnswerDefinition, bool) {
	slug = strings.TrimSpace(slug)
	for _, definition := range publicAnswerCatalog.Pages {
		if definition.Slug == slug {
			return definition, true
		}
	}
	return publicAnswerDefinitionForSnapshot(slug, publicAnswerPricingSnapshot(time.Now()))
}

func publicAnswerListItems(snapshot PublicPricingSnapshot) []PublicAnswerListItem {
	return publicAnswerListItemsForDefinitions(publicAnswerDefinitionsForSnapshot(snapshot))
}

func publicCuratedAnswerListItems() []PublicAnswerListItem {
	return publicAnswerListItemsForDefinitions(publicAnswerCatalog.Pages)
}

func publicAnswerListItemsForDefinitions(definitions []PublicAnswerDefinition) []PublicAnswerListItem {
	items := make([]PublicAnswerListItem, 0, len(definitions))
	for _, page := range definitions {
		items = append(items, PublicAnswerListItem{
			Slug:         page.Slug,
			Kind:         page.Kind,
			KindLabel:    publicAnswerKindLabel(page.Kind),
			Question:     page.Question,
			Description:  page.Description,
			CanonicalURL: publicURL("/docs/onboarding/" + page.Slug),
		})
	}
	return items
}

func buildPublicAnswerDocument(slug string, now time.Time) (PublicAnswerDocument, bool) {
	snapshot := publicAnswerPricingSnapshot(now)
	definition, ok := publicAnswerDefinitionForSnapshot(slug, snapshot)
	if !ok {
		return PublicAnswerDocument{}, false
	}
	models := make([]PublicPricingModel, 0, 4)
	if definition.ModelName != "" {
		if item, exists := findPublicModel(snapshot.Models, definition.ModelName); exists {
			models = append(models, item)
		}
	} else {
		for _, modelName := range definition.FeaturedModels {
			if item, exists := findPublicModel(snapshot.Models, modelName); exists {
				models = append(models, item)
			}
		}
	}
	sources := make([]PublicAnswerSourceLink, 0, len(definition.Sources)+1)
	for _, source := range definition.Sources {
		sources = append(sources, PublicAnswerSourceLink{Label: source.Label, URL: publicURL(source.Path)})
	}
	canonical := publicURL("/docs/onboarding/" + definition.Slug)
	machineBase := publicURL("/answers/" + definition.Slug)
	return PublicAnswerDocument{
		SchemaVersion:  publicAnswerCatalog.SchemaVersion,
		Kind:           "beefapi.public_answer",
		GeneratedAt:    snapshot.GeneratedAt,
		PricingVersion: snapshot.PricingVersion,
		CanonicalURL:   canonical,
		MarkdownURL:    machineBase + ".md",
		JSONURL:        machineBase + ".json",
		Currency:       snapshot.Currency,
		Answer:         definition,
		Models:         models,
		Sources:        sources,
		Disclaimer:     snapshot.Disclaimer,
	}, true
}

func buildPublicAnswerIndexDocument(now time.Time) PublicAnswerIndexDocument {
	snapshot := publicAnswerPricingSnapshot(now)
	return PublicAnswerIndexDocument{
		SchemaVersion: publicAnswerCatalog.SchemaVersion,
		Kind:          "beefapi.public_answer_index",
		GeneratedAt:   now.UTC().Format(time.RFC3339),
		CanonicalURL:  publicURL("/docs/onboarding/advanced-models"),
		MarkdownURL:   publicURL("/answers.md"),
		JSONURL:       publicURL("/answers.json"),
		Pages:         publicAnswerListItems(snapshot),
	}
}

func publicAnswerEventKey(slug string) string {
	return publicAnswerEventKeyPrefix + strings.TrimSpace(slug)
}

func publicDiscoveryEventKey(page string) string {
	return publicDiscoveryEventPrefix + strings.TrimSpace(page)
}

func publicAnswerPriceRows(document PublicAnswerDocument) []publicAnswerPriceRow {
	rows := make([]publicAnswerPriceRow, 0, 8)
	for _, item := range document.Models {
		estimates := item.PriceEstimates
		if document.Answer.ModelName == "" && len(estimates) > 1 {
			estimates = []PublicModelPriceEstimate{publicAnswerLowestEstimate(estimates)}
		}
		for _, estimate := range estimates {
			groupLabel := strings.TrimSpace(estimate.GroupLabel)
			if groupLabel == "" {
				groupLabel = estimate.Group
			}
			row := publicAnswerPriceRow{ModelName: item.ModelName, GroupLabel: groupLabel}
			if estimate.FixedPriceCNY != nil {
				row.InputCNY = publicAnswerMoney("¥", estimate.FixedPriceCNY, " / 次")
				row.InputUSD = publicAnswerMoney("$", estimate.FixedPriceUSD, " / 次")
				row.OutputCNY = "按次计费"
				row.OutputUSD = "不单列输出"
				row.UnitLabel = "每次请求"
			} else {
				row.InputCNY = publicAnswerMoney("¥", estimate.InputCNY, "")
				row.InputUSD = publicAnswerMoney("$", estimate.InputUSD, "")
				row.OutputCNY = publicAnswerMoney("¥", estimate.OutputCNY, "")
				row.OutputUSD = publicAnswerMoney("$", estimate.OutputUSD, "")
				row.UnitLabel = "每 100 万 token"
			}
			rows = append(rows, row)
		}
	}
	return rows
}

func publicAnswerLowestEstimate(estimates []PublicModelPriceEstimate) PublicModelPriceEstimate {
	best := estimates[0]
	bestValue := publicAnswerEstimateValue(best)
	for _, estimate := range estimates[1:] {
		value := publicAnswerEstimateValue(estimate)
		if value >= 0 && (bestValue < 0 || value < bestValue) {
			best = estimate
			bestValue = value
		}
	}
	return best
}

func publicAnswerEstimateValue(estimate PublicModelPriceEstimate) float64 {
	if estimate.FixedPriceCNY != nil {
		return *estimate.FixedPriceCNY
	}
	if estimate.InputCNY != nil {
		return *estimate.InputCNY
	}
	return -1
}

func publicAnswerMoney(symbol string, value *float64, suffix string) string {
	if value == nil {
		return "-"
	}
	return symbol + strconv.FormatFloat(*value, 'f', 4, 64) + suffix
}

func publicAnswerCTAURL(definition PublicAnswerDefinition, target string) string {
	return publicURL("/answers/" + definition.Slug + "/go/" + target)
}

func publicAnswerMarkdown(document PublicAnswerDocument) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "# %s\n\n", document.Answer.Question)
	fmt.Fprintf(&builder, "> %s\n\n", document.Answer.DirectAnswer)
	fmt.Fprintf(&builder, "Canonical URL: %s\n\n", document.CanonicalURL)
	fmt.Fprintf(&builder, "Generated at: %s\n\nPricing version: %s\n\n", document.GeneratedAt, document.PricingVersion)
	if rows := publicAnswerPriceRows(document); len(rows) > 0 {
		builder.WriteString("## Current public pricing\n\n")
		builder.WriteString("| Model | Public route | Input | Output | Unit |\n|---|---|---:|---:|---|\n")
		for _, row := range rows {
			fmt.Fprintf(&builder, "| %s | %s | %s (%s) | %s (%s) | %s |\n", row.ModelName, row.GroupLabel, row.InputCNY, row.InputUSD, row.OutputCNY, row.OutputUSD, row.UnitLabel)
		}
		builder.WriteString("\n")
	} else if document.Answer.ModelName != "" {
		builder.WriteString("## Current public pricing\n\n")
		fmt.Fprintf(&builder, "The current public pricing snapshot does not include `%s`. The model may be unavailable publicly, renamed, or have no public route. Check %s and the authenticated model list before quoting a price.\n\n", document.Answer.ModelName, publicURL("/pricing.json"))
	}
	builder.WriteString("## What to remember\n\n")
	for _, takeaway := range document.Answer.Takeaways {
		fmt.Fprintf(&builder, "- %s\n", takeaway)
	}
	builder.WriteString("\n## Easiest path\n\n")
	for index, step := range document.Answer.Steps {
		fmt.Fprintf(&builder, "%d. **%s**: %s\n", index+1, step.Title, step.Description)
	}
	builder.WriteString("\n## FAQ\n\n")
	for _, faq := range document.Answer.FAQs {
		fmt.Fprintf(&builder, "### %s\n\n%s\n\n", faq.Question, faq.Answer)
	}
	builder.WriteString("## Sources\n\n")
	for _, source := range document.Sources {
		fmt.Fprintf(&builder, "- [%s](%s)\n", source.Label, source.URL)
	}
	fmt.Fprintf(&builder, "\n## Next action\n\n- %s: %s\n- %s: %s\n", document.Answer.PrimaryLabel, publicAnswerCTAURL(document.Answer, document.Answer.PrimaryTarget), document.Answer.SecondaryLabel, publicAnswerCTAURL(document.Answer, document.Answer.SecondaryTarget))
	fmt.Fprintf(&builder, "\nPublic prices are CNY-first with USD equivalents. This page is non-personalized; authenticated account availability and request logs are final.\n")
	return builder.String()
}

func publicAnswerIndexMarkdown(document PublicAnswerIndexDocument) string {
	var builder strings.Builder
	builder.WriteString("# BeefAPI Answers\n\n")
	builder.WriteString("For users who want advanced Claude and GPT models without starting from API configuration.\n\n")
	for _, page := range document.Pages {
		fmt.Fprintf(&builder, "- [%s](%s): %s\n", page.Question, page.CanonicalURL, page.Description)
	}
	fmt.Fprintf(&builder, "\nCurrent public pricing: %s\n", publicURL("/pricing.json"))
	return builder.String()
}

func publicAnswerResponseFormat(c *gin.Context, forced string) string {
	if forced != "" {
		return forced
	}
	path := c.Request.URL.Path
	switch {
	case strings.HasSuffix(path, ".json"):
		return "json"
	case strings.HasSuffix(path, ".md"):
		return "markdown"
	}
	switch strings.ToLower(strings.TrimSpace(c.Query("format"))) {
	case "json":
		return "json"
	case "md", "markdown":
		return "markdown"
	}
	markdownQuality := publicAnswerAcceptedQuality(c.GetHeader("Accept"), "text", "markdown")
	jsonQuality := publicAnswerAcceptedQuality(c.GetHeader("Accept"), "application", "json")
	htmlQuality := publicAnswerAcceptedQuality(c.GetHeader("Accept"), "text", "html")
	if markdownQuality > 0 && markdownQuality >= htmlQuality && markdownQuality >= jsonQuality {
		return "markdown"
	}
	if jsonQuality > 0 && jsonQuality > htmlQuality {
		return "json"
	}
	return "html"
}

func publicAnswerAcceptedQuality(accept, targetType, targetSubtype string) float64 {
	best := 0.0
	for _, raw := range strings.Split(accept, ",") {
		mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		parts := strings.SplitN(strings.ToLower(mediaType), "/", 2)
		if len(parts) != 2 || parts[0] != targetType || parts[1] != targetSubtype {
			continue
		}
		quality := 1.0
		if rawQuality, ok := params["q"]; ok {
			quality, err = strconv.ParseFloat(rawQuality, 64)
			if err != nil || quality < 0 || quality > 1 {
				continue
			}
		}
		if quality > best {
			best = quality
		}
	}
	return best
}

func setPublicAnswerHeaders(c *gin.Context, canonical, markdownURL, jsonURL string) {
	c.Header("Cache-Control", fmt.Sprintf("public, max-age=%d", PublicPricingCacheTTLSeconds))
	c.Header("Access-Control-Allow-Origin", "*")
	if c.Writer.Header().Get("Content-Signal") == "" {
		c.Header("Content-Signal", "search=yes, ai-input=yes, ai-train=no")
	}
	c.Header("X-Content-Type-Options", "nosniff")
	links := []string{"<" + canonical + ">; rel=\"canonical\""}
	if markdownURL != "" {
		links = append(links, "<"+markdownURL+">; rel=\"alternate\"; type=\"text/markdown\"")
	}
	if jsonURL != "" {
		links = append(links, "<"+jsonURL+">; rel=\"alternate\"; type=\"application/json\"")
	}
	links = append(links, "<"+publicURL("/pricing.json")+">; rel=\"service-meta\"; type=\"application/json\"")
	c.Header("Link", strings.Join(links, ", "))
	c.Writer.Header().Add("Vary", "Accept")
}

func setPublicAnswerDocumentHeaders(c *gin.Context, document PublicAnswerDocument) {
	setPublicAnswerHeaders(c, document.CanonicalURL, document.MarkdownURL, document.JSONURL)
	setPublicAnswerPricingHeaders(c, document)
}

func setPublicAnswerPricingHeaders(c *gin.Context, document PublicAnswerDocument) {
	if publicAnswerUsesLivePricing(document.Answer) {
		c.Header("X-BeefAPI-Pricing-Version", document.PricingVersion)
		c.Header("X-BeefAPI-Pricing-Generated-At", document.GeneratedAt)
	}
}

func setPublicAnswerContentType(c *gin.Context, format string) {
	switch format {
	case "json":
		c.Header("Content-Type", "application/json; charset=utf-8")
	case "markdown":
		c.Header("Content-Type", "text/markdown; charset=utf-8")
	default:
		c.Header("Content-Type", "text/html; charset=utf-8")
	}
}

func GetPublicAnswerIndex(c *gin.Context) {
	servePublicAnswerIndex(c, "")
}

func GetPublicAnswerIndexJSON(c *gin.Context) {
	servePublicAnswerIndex(c, "json")
}

func servePublicAnswerIndex(c *gin.Context, forcedFormat string) {
	document := buildPublicAnswerIndexDocument(time.Now())
	setPublicAnswerHeaders(c, document.CanonicalURL, document.MarkdownURL, document.JSONURL)
	format := publicAnswerResponseFormat(c, forcedFormat)
	if format == "html" {
		redirectPublicAnswerToDocs(c, "/docs/onboarding/advanced-models")
		return
	}
	setPublicAnswerContentType(c, format)
	if c.Request.Method == http.MethodHead {
		c.Status(http.StatusOK)
		return
	}
	recordPublicDiscoveryRequest(c, "answers", "BeefAPI 答案中心", format)
	switch format {
	case "json":
		c.JSON(http.StatusOK, document)
	case "markdown":
		c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(publicAnswerIndexMarkdown(document)))
	}
}

func GetPublicAnswer(c *gin.Context) {
	servePublicAnswer(c, "")
}

func GetPublicAnswerJSON(c *gin.Context) {
	servePublicAnswer(c, "json")
}

func servePublicAnswer(c *gin.Context, forcedFormat string) {
	slug := strings.TrimSpace(c.Param("slug"))
	slug = strings.TrimSuffix(strings.TrimSuffix(slug, ".json"), ".md")
	document, ok := buildPublicAnswerDocument(slug, time.Now())
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "public answer not found"})
		return
	}
	setPublicAnswerDocumentHeaders(c, document)
	format := publicAnswerResponseFormat(c, forcedFormat)
	if format == "html" {
		redirectPublicAnswerToDocs(c, "/docs/onboarding/"+document.Answer.Slug)
		return
	}
	setPublicAnswerContentType(c, format)
	if c.Request.Method == http.MethodHead {
		c.Status(http.StatusOK)
		return
	}
	recordPublicAnswerRequest(c, document.Answer.Slug, document.Answer.Question, format)
	switch format {
	case "json":
		c.JSON(http.StatusOK, document)
	case "markdown":
		c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(publicAnswerMarkdown(document)))
	}
}

func redirectPublicAnswerToDocs(c *gin.Context, path string) {
	if rawQuery := strings.TrimSpace(c.Request.URL.RawQuery); rawQuery != "" {
		path += "?" + rawQuery
	}
	c.Redirect(http.StatusFound, path)
}

func RedirectPublicAnswerCTA(c *gin.Context) {
	slug := strings.TrimSpace(c.Param("slug"))
	target := strings.TrimSpace(c.Param("target"))
	definition, ok := publicAnswerDefinition(slug)
	if !ok || !isPublicAnswerTarget(target) {
		c.JSON(http.StatusNotFound, gin.H{"error": "public answer action not found"})
		return
	}
	if !isPublicAnswerSmokeRequest(c) {
		ctx := preparePublicAnswerAnalyticsContext(c, definition.Slug)
		if model.DB != nil {
			event := &model.AnalyticsEvent{
				EventType:  model.AnalyticsEventClick,
				EventKey:   publicAnswerEventKey(definition.Slug),
				EventLabel: definition.Question,
				VisitorID:  ctx.VisitorID,
				SessionID:  ctx.SessionID,
				Source:     ctx.Source,
				Medium:     ctx.Medium,
				Campaign:   ctx.Campaign,
				AdID:       ctx.AdID,
				Path:       ctx.Path,
				Referrer:   ctx.Referrer,
				MetadataText: publicAnswerMetadata(map[string]any{
					"answer_slug": definition.Slug,
					"cta_target":  target,
				}),
			}
			if err := model.RecordAnalyticsEvent(event); err != nil {
				common.SysError("public answer CTA analytics failed: " + err.Error())
			}
		}
	}
	query := url.Values{}
	query.Set("entry", "geo_answer")
	query.Set("answer", definition.Slug)
	if definition.ModelName != "" && target == "experience" {
		query.Set("model", definition.ModelName)
	}
	path := "/chat"
	switch target {
	case "pricing":
		path = "/pricing"
	case "register":
		path = "/register"
	}
	c.Redirect(http.StatusFound, path+"?"+query.Encode())
}

func recordPublicAnswerRequest(c *gin.Context, slug, label, format string) {
	recordPublicPageRequest(c, publicAnswerEventKey(slug), slug, label, format, true)
}

func recordPublicDiscoveryRequest(c *gin.Context, page, label, format string) {
	recordPublicPageRequest(c, publicDiscoveryEventKey(page), page, label, format, false)
}

// RecordGlobalGuidePageView attributes a view of a global guide page.
//
// The global guides deliberately reuse the existing answer-page attribution
// entry point instead of adding a collection path: the same answer-slug cookie
// (beefapi_answer_slug), the same visitor and session cookies, and the same
// geo_answer event key, so registration and first-successful-request
// attribution already reads them. The recorded market and entry host separate
// global guide traffic from the domestic answer pages.
func RecordGlobalGuidePageView(c *gin.Context, slug, label string) {
	recordPublicPageRequest(c, publicAnswerEventKey(slug), slug, label, "html", true)
}

// RecordGlobalGuideIndexView attributes a view of the /guides hub.
//
// The hub goes through the public discovery entry point, not the answer-page
// one: it records the real source, medium and campaign cookies so a visitor who
// lands on the hub and then opens a guide keeps the original source, but it does
// not claim an answer slug, because the hub is not the answer to a specific
// question. Only a guide page sets the answer slug.
func RecordGlobalGuideIndexView(c *gin.Context, label string) {
	recordPublicPageRequest(c, publicDiscoveryEventKey("guides"), "guides", label, "html", false)
}

// genericMachineClientSource labels an automated request that is not one of the
// named AI or search agents. It is deliberately not an agent name: an unnamed
// automation must never be readable as an AI source or as a verified crawler.
const genericMachineClientSource = "generic-machine-client"

// isGenericMachineClient mirrors the machine-client markers that
// router.isAgentReadableClient already uses for public discovery documents. The
// controller cannot import the router package, so the list is duplicated here
// and covered by tests on both sides. Without this gate a plain curl or an empty
// user agent would mint visitor cookies and a human page view, which is exactly
// the acquisition data the named-agent branch exists to keep clean.
func isGenericMachineClient(userAgent string) bool {
	value := strings.ToLower(strings.TrimSpace(userAgent))
	if value == "" {
		return true
	}
	for _, marker := range []string{
		"bot", "crawler", "spider", "slurp", "chatgpt-user", "claude-user",
		"perplexity-user", "google-extended", "curl/", "wget/", "httpie/",
		"python-requests", "python-httpx", "go-http-client", "node-fetch", "axios/",
	} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return !strings.Contains(value, "mozilla/")
}

func recordPublicPageRequest(c *gin.Context, eventKey, page, label, format string, attributeAnswer bool) {
	if model.DB == nil || isPublicAnswerSmokeRequest(c) {
		return
	}
	agent := publicAnswerAgentName(c.Request.UserAgent())
	agentKind := "named"
	if agent == "" && isGenericMachineClient(c.Request.UserAgent()) {
		// Known automation, unknown identity: record the fetch, but not as a
		// named agent and never as a human page view.
		agent = genericMachineClientSource
		agentKind = "generic"
	}
	if agent != "" {
		event := &model.AnalyticsEvent{
			EventType:  model.AnalyticsEventAgentFetch,
			EventKey:   eventKey,
			EventLabel: label,
			Source:     agent,
			Path:       analyticsSafePath(c.Request.URL.RequestURI()),
			Referrer:   analyticsSafeReferrer(c.GetHeader("Referer")),
			Market:     middleware.GetSiteContext(c).Market,
			EntryHost:  middleware.GetSiteContext(c).EntryHost,
			MetadataText: publicAnswerMetadata(map[string]any{
				"page":               page,
				"response_format":    format,
				"claimed_user_agent": c.Request.UserAgent(),
				// A user-agent string is always a claim, never verification.
				"verified_agent": false,
				"agent_kind":     agentKind,
			}),
		}
		if err := model.RecordAnalyticsEvent(event); err != nil {
			common.SysError("public answer agent analytics failed: " + err.Error())
		}
		return
	}
	ctx := preparePublicDiscoveryAnalyticsContext(c, page, attributeAnswer)
	event := &model.AnalyticsEvent{
		EventType:  model.AnalyticsEventPageView,
		EventKey:   eventKey,
		EventLabel: label,
		VisitorID:  ctx.VisitorID,
		SessionID:  ctx.SessionID,
		Source:     ctx.Source,
		Medium:     ctx.Medium,
		Campaign:   ctx.Campaign,
		AdID:       ctx.AdID,
		Market:     ctx.Market,
		EntryHost:  ctx.EntryHost,
		Path:       ctx.Path,
		Referrer:   ctx.Referrer,
		MetadataText: publicAnswerMetadata(map[string]any{
			"page":            page,
			"response_format": format,
		}),
	}
	if err := model.RecordAnalyticsEvent(event); err != nil {
		common.SysError("public answer page analytics failed: " + err.Error())
	}
}

func isPublicAnswerSmokeRequest(c *gin.Context) bool {
	return strings.TrimSpace(c.GetHeader("X-BeefAPI-GEO-Smoke")) == "1" || publicAnswerAgentName(c.Request.UserAgent()) == "BeefAPI GEO Smoke"
}

func preparePublicAnswerAnalyticsContext(c *gin.Context, slug string) model.AnalyticsRequestContext {
	return preparePublicDiscoveryAnalyticsContext(c, slug, true)
}

func preparePublicDiscoveryAnalyticsContext(c *gin.Context, page string, attributeAnswer bool) model.AnalyticsRequestContext {
	visitorID, _ := c.Cookie("beefapi_visitor_id")
	if strings.TrimSpace(visitorID) == "" {
		visitorID = "v-" + common.GetUUID()
	}
	sessionID, _ := c.Cookie("beefapi_session_id")
	if strings.TrimSpace(sessionID) == "" {
		sessionID = "s-" + common.GetUUID()
	}
	sourceCookie, _ := c.Cookie("beefapi_source")
	mediumCookie, _ := c.Cookie("beefapi_medium")
	campaignCookie, _ := c.Cookie("beefapi_campaign")
	adIDCookie, _ := c.Cookie("beefapi_ad_id")
	source := firstPublicAnswerValue(c.Query("utm_source"), sourceCookie, publicAnswerReferrerSource(c), "direct")
	medium := firstPublicAnswerValue(c.Query("utm_medium"), mediumCookie)
	defaultCampaign := ""
	if attributeAnswer {
		defaultCampaign = publicAnswerCampaign
	}
	campaign := firstPublicAnswerValue(c.Query("utm_campaign"), campaignCookie, defaultCampaign)
	adID := firstPublicAnswerValue(c.Query("ad_id"), c.Query("utm_content"), adIDCookie)
	secure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	c.SetSameSite(http.SameSiteLaxMode)
	setPublicAnswerCookie(c, "beefapi_visitor_id", visitorID, 60*60*24*365, secure)
	setPublicAnswerCookie(c, "beefapi_session_id", sessionID, 60*60*8, secure)
	setPublicAnswerCookie(c, "beefapi_source", source, 60*60*24*365, secure)
	setPublicAnswerCookie(c, "beefapi_medium", medium, 60*60*24*365, secure)
	setPublicAnswerCookie(c, "beefapi_campaign", campaign, 60*60*24*365, secure)
	setPublicAnswerCookie(c, "beefapi_ad_id", adID, 60*60*24*365, secure)
	if attributeAnswer {
		setPublicAnswerCookie(c, publicAnswerCookie, page, 60*60*24*30, secure)
	}
	answerSlug := ""
	if attributeAnswer {
		answerSlug = page
	}
	site := middleware.GetSiteContext(c)
	return model.AnalyticsRequestContext{
		VisitorID:  visitorID,
		SessionID:  sessionID,
		Source:     source,
		Medium:     medium,
		Campaign:   campaign,
		AdID:       adID,
		Path:       analyticsSafePath(c.Request.URL.RequestURI()),
		Referrer:   analyticsSafeReferrer(c.GetHeader("Referer")),
		UserAgent:  c.Request.UserAgent(),
		AnswerSlug: answerSlug,
		Market:     site.Market,
		Locale:     site.Locale,
		EntryHost:  site.EntryHost,
	}
}

func setPublicAnswerCookie(c *gin.Context, name, value string, maxAge int, secure bool) {
	if strings.TrimSpace(value) == "" {
		return
	}
	c.SetCookie(name, value, maxAge, "/", "", secure, false)
}

func publicAnswerReferrerSource(c *gin.Context) string {
	referrer := strings.TrimSpace(c.GetHeader("Referer"))
	if referrer == "" {
		return ""
	}
	parsed, err := url.Parse(referrer)
	if err != nil {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || host == strings.ToLower(c.Request.Host) {
		return ""
	}
	// BeefAPI's own hosts are navigation, not acquisition. A page-to-page link
	// between our domains must not be recorded as a new external source.
	if publicAnalyticsInternalHost(host) {
		return ""
	}
	return host
}

func firstPublicAnswerValue(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func publicAnswerAgentName(userAgent string) string {
	value := strings.ToLower(userAgent)
	agents := []struct {
		needle string
		name   string
	}{
		{"oai-searchbot", "OAI-SearchBot"},
		{"chatgpt-user", "ChatGPT-User"},
		{"gptbot", "GPTBot"},
		{"bytespider", "Bytespider"},
		{"perplexitybot", "PerplexityBot"},
		{"perplexity-user", "Perplexity-User"},
		{"claude-searchbot", "Claude-SearchBot"},
		{"claude-user", "Claude-User"},
		{"claudebot", "ClaudeBot"},
		{"georankbot", "GEORankBot"},
		{"deepseekbot", "DeepSeekBot"},
		{"googlebot", "Googlebot"},
		{"bingbot", "Bingbot"},
		{"beefapi-geo-smoke", "BeefAPI GEO Smoke"},
	}
	for _, agent := range agents {
		if strings.Contains(value, agent.needle) {
			return agent.name
		}
	}
	return ""
}

func publicAnswerMetadata(value map[string]any) string {
	data, err := common.Marshal(value)
	if err != nil {
		return ""
	}
	return string(data)
}

func sortedPublicAnswerDefinitions() []PublicAnswerDefinition {
	pages := append([]PublicAnswerDefinition(nil), publicAnswerCatalog.Pages...)
	sort.SliceStable(pages, func(i, j int) bool {
		if pages[i].Kind != pages[j].Kind {
			return pages[i].Kind < pages[j].Kind
		}
		return pages[i].Slug < pages[j].Slug
	})
	return pages
}
