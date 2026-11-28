package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/html"
)

func TestPublicAnswerCanonicalHTMLIsCompleteAndMachineReadable(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	for _, definition := range publicAnswerCatalog.Pages {
		document, ok := buildPublicAnswerDocument(definition.Slug, testPublicAnswerTime())
		if !ok {
			t.Fatalf("build public answer %q failed", definition.Slug)
		}
		body, err := renderPublicAnswerHTML(document)
		if err != nil {
			t.Fatalf("render public answer %q: %v", definition.Slug, err)
		}
		assertAgentReadableHTML(t, definition.Slug, body, document.CanonicalURL)
	}
}

func TestPublicAnswerIndexCanonicalHTMLIsCompleteAndMachineReadable(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()
	document := buildPublicAnswerIndexDocument(testPublicAnswerTime())
	genericBody, err := renderPublicAnswerIndexHTML(document)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(genericBody), "/answers.json") || !strings.Contains(string(genericBody), "/answers.md") {
		t.Fatal("non-retired index lost its machine-readable links")
	}
	document.MarkdownURL, document.JSONURL = "", "" // retired index response
	body, err := renderPublicAnswerIndexHTML(document)
	if err != nil {
		t.Fatalf("render public answer index: %v", err)
	}
	assertAgentReadableHTML(t, "advanced-models", body, document.CanonicalURL)
	assertNoRetiredAnswerIndex(t, "advanced-models HTML", string(body))
}

func TestServePublicAnswerCanonicalHTMLUsesLivePriceSnapshotAndSafeHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	engine := gin.New()
	engine.GET("/docs/onboarding/:slug", func(c *gin.Context) {
		c.Header("Content-Signal", "search=no, ai-input=no, ai-train=no")
		if !ServePublicAnswerCanonicalHTML(c, c.Param("slug")) {
			c.Status(http.StatusNotFound)
		}
	})
	engine.HEAD("/docs/onboarding/:slug", func(c *gin.Context) {
		if !ServePublicAnswerCanonicalHTML(c, c.Param("slug")) {
			c.Status(http.StatusNotFound)
		}
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/docs/onboarding/claude-fable-5-price", nil)
	request.Header.Set("User-Agent", "GEORankBot/1.0")
	request.Header.Set("X-BeefAPI-GEO-Smoke", "1")
	engine.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("canonical HTML status = %d", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Fatalf("canonical HTML content type = %q", got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("canonical HTML cache control = %q", got)
	}
	if got := recorder.Header().Get("X-BeefAPI-Pricing-Version"); got != "pricing-test-v1" {
		t.Fatalf("canonical HTML pricing version = %q", got)
	}
	if got := recorder.Header().Get("X-BeefAPI-Pricing-Generated-At"); got == "" {
		t.Fatal("canonical HTML pricing generated time is missing")
	}
	if vary := strings.Join(recorder.Header().Values("Vary"), ","); !strings.Contains(vary, "Accept") || !strings.Contains(vary, "User-Agent") {
		t.Fatalf("canonical HTML Vary = %q", vary)
	}
	link := recorder.Header().Get("Link")
	if !strings.Contains(link, "/answers/claude-fable-5-price.md") || !strings.Contains(link, "/answers/claude-fable-5-price.json") {
		t.Fatalf("canonical HTML Link missing per-answer machine URLs: %q", link)
	}
	assertNoRetiredAnswerIndex(t, "canonical HTML Link", link)
	body := recorder.Body.String()
	for _, expected := range []string{"¥22.5000", "$3.0000", "¥112.5000", "$15.0000", "pricing-test-v1", "article:modified_time"} {
		if !strings.Contains(body, expected) {
			t.Fatalf("canonical HTML missing %q", expected)
		}
	}

	headRecorder := httptest.NewRecorder()
	headRequest := httptest.NewRequest(http.MethodHead, "/docs/onboarding/claude-fable-5-price", nil)
	headRequest.Header.Set("User-Agent", "OAI-SearchBot/1.0")
	engine.ServeHTTP(headRecorder, headRequest)
	if headRecorder.Code != http.StatusOK || headRecorder.Body.Len() != 0 {
		t.Fatalf("canonical HEAD response = status %d, body %d bytes", headRecorder.Code, headRecorder.Body.Len())
	}
}

func TestServePublicAnswerCanonicalHTMLRedirectsHistoricalSameModelSlug(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	engine := gin.New()
	engine.GET("/docs/onboarding/:slug", func(c *gin.Context) {
		c.Header("Content-Signal", "search=no, ai-input=no, ai-train=no")
		if !ServePublicAnswerCanonicalHTML(c, c.Param("slug")) {
			c.Status(http.StatusNotFound)
		}
	})

	historical := publicModelPriceStableSlug("claude-fable-5")
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/docs/onboarding/"+historical, nil)
	engine.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusFound {
		t.Fatalf("historical docs slug status = %d, want redirect", recorder.Code)
	}
	if got := recorder.Header().Get("Location"); got != "/docs/onboarding/claude-fable-5-price" {
		t.Fatalf("historical docs slug redirect = %q", got)
	}

	indexRecorder := httptest.NewRecorder()
	indexRequest := httptest.NewRequest(http.MethodGet, "/docs/onboarding/advanced-models", nil)
	indexRequest.Header.Set("User-Agent", "Googlebot")
	engine.ServeHTTP(indexRecorder, indexRequest)
	if indexRecorder.Code != http.StatusOK {
		t.Fatalf("advanced-models status = %d", indexRecorder.Code)
	}
	assertNoRetiredAnswerIndex(t, "advanced-models Link", indexRecorder.Header().Get("Link"))
	assertNoRetiredAnswerIndex(t, "advanced-models HTML", indexRecorder.Body.String())
}

func TestPublicAnswerPricingJSONLDBindsFreshnessToLiveSnapshot(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	pricingDocument, ok := buildPublicAnswerDocument("claude-fable-5-price", testPublicAnswerTime())
	if !ok {
		t.Fatal("build pricing answer failed")
	}
	pricingBlocks, err := publicAnswerDetailJSONLD(pricingDocument)
	if err != nil {
		t.Fatalf("build pricing JSON-LD: %v", err)
	}
	pricingArticle := jsonLDArticle(t, pricingBlocks)
	if pricingArticle["dateModified"] != pricingDocument.GeneratedAt {
		t.Fatalf("pricing dateModified = %v, want %s", pricingArticle["dateModified"], pricingDocument.GeneratedAt)
	}
	if pricingArticle["isBasedOn"] != "https://example.test/pricing.json" {
		t.Fatalf("pricing isBasedOn = %v", pricingArticle["isBasedOn"])
	}

	beginnerDocument, ok := buildPublicAnswerDocument("what-is-beefapi", testPublicAnswerTime())
	if !ok {
		t.Fatal("build beginner answer failed")
	}
	beginnerBlocks, err := publicAnswerDetailJSONLD(beginnerDocument)
	if err != nil {
		t.Fatalf("build beginner JSON-LD: %v", err)
	}
	if _, exists := jsonLDArticle(t, beginnerBlocks)["dateModified"]; exists {
		t.Fatal("static beginner answer must not claim live dateModified")
	}
}

func jsonLDArticle(t *testing.T, blocks []any) map[string]any {
	t.Helper()
	for _, block := range blocks {
		node, ok := block.(map[string]any)
		if ok && node["@type"] == "Article" {
			return node
		}
	}
	t.Fatal("Article JSON-LD node not found")
	return nil
}

func assertAgentReadableHTML(t *testing.T, label string, body []byte, canonicalURL string) {
	t.Helper()
	document, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("parse %s HTML: %v", label, err)
	}
	if got := len(htmlElements(document, "h1")); got != 1 {
		t.Fatalf("%s h1 count = %d, want 1", label, got)
	}
	if got := len(htmlElements(document, "h2")); got < 2 {
		t.Fatalf("%s h2 count = %d, want at least 2", label, got)
	}
	paragraphs := htmlElements(document, "p")
	if len(paragraphs) == 0 || utf8.RuneCountInString(strings.TrimSpace(htmlNodeText(paragraphs[0]))) < 80 {
		t.Fatalf("%s first paragraph is not a direct, substantial answer", label)
	}
	bodyNodes := htmlElements(document, "body")
	if len(bodyNodes) != 1 || utf8.RuneCountInString(strings.TrimSpace(htmlNodeText(bodyNodes[0]))) < 800 {
		count := 0
		if len(bodyNodes) == 1 {
			count = utf8.RuneCountInString(strings.TrimSpace(htmlNodeText(bodyNodes[0])))
		}
		t.Fatalf("%s body text has %d characters, want at least 800", label, count)
	}
	if !htmlHasCanonical(document, canonicalURL) {
		t.Fatalf("%s canonical URL missing or incorrect", label)
	}
	assertAgentReadableLinks(t, label, document, canonicalURL)
	for _, name := range []string{"description", "robots", "twitter:card", "twitter:title", "twitter:description", "twitter:image"} {
		if !htmlHasMeta(document, "name", name) {
			t.Fatalf("%s meta name %q missing", label, name)
		}
	}
	for _, property := range []string{"og:type", "og:title", "og:description", "og:url", "og:image", "og:locale"} {
		if !htmlHasMeta(document, "property", property) {
			t.Fatalf("%s meta property %q missing", label, property)
		}
	}
	jsonLDScripts := htmlElements(document, "script")
	types := map[string]bool{}
	for _, script := range jsonLDScripts {
		if htmlAttribute(script, "type") != "application/ld+json" {
			continue
		}
		var payload map[string]any
		if err := common.Unmarshal([]byte(htmlNodeText(script)), &payload); err != nil {
			t.Fatalf("%s JSON-LD is invalid: %v", label, err)
		}
		for typeName := range htmlJSONLDTypes(payload) {
			types[typeName] = true
		}
	}
	if len(types) == 0 {
		t.Fatalf("%s JSON-LD script missing", label)
	}
	for _, expected := range []string{"Organization", "WebSite", "Article", "FAQPage", "BreadcrumbList"} {
		if !types[expected] {
			t.Fatalf("%s JSON-LD is missing %s", label, expected)
		}
	}
}

func assertAgentReadableLinks(t *testing.T, label string, document *html.Node, canonicalURL string) {
	t.Helper()
	canonical, err := url.Parse(canonicalURL)
	if err != nil {
		t.Fatalf("parse %s canonical URL: %v", label, err)
	}
	internalLinks := 0
	externalLinks := 0
	for _, anchor := range htmlElements(document, "a") {
		target, err := url.Parse(htmlAttribute(anchor, "href"))
		if err != nil || target.Scheme == "" || target.Host == "" {
			continue
		}
		if strings.EqualFold(target.Host, canonical.Host) {
			internalLinks++
		} else {
			externalLinks++
		}
	}
	if internalLinks < 12 || externalLinks < 1 {
		t.Fatalf("%s links = %d internal and %d external, want at least 12 and 1", label, internalLinks, externalLinks)
	}
}

func htmlElements(node *html.Node, tag string) []*html.Node {
	var elements []*html.Node
	var visit func(*html.Node)
	visit = func(current *html.Node) {
		if current.Type == html.ElementNode && current.Data == tag {
			elements = append(elements, current)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(node)
	return elements
}

func htmlNodeText(node *html.Node) string {
	var builder strings.Builder
	var visit func(*html.Node)
	visit = func(current *html.Node) {
		if current.Type == html.TextNode {
			builder.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(node)
	return builder.String()
}

func htmlAttribute(node *html.Node, key string) string {
	for _, attribute := range node.Attr {
		if attribute.Key == key {
			return attribute.Val
		}
	}
	return ""
}

func htmlHasCanonical(document *html.Node, expected string) bool {
	for _, link := range htmlElements(document, "link") {
		if htmlAttribute(link, "rel") == "canonical" && htmlAttribute(link, "href") == expected {
			return true
		}
	}
	return false
}

func htmlHasMeta(document *html.Node, key, expected string) bool {
	for _, meta := range htmlElements(document, "meta") {
		if htmlAttribute(meta, key) == expected && strings.TrimSpace(htmlAttribute(meta, "content")) != "" {
			return true
		}
	}
	return false
}

func htmlJSONLDTypes(payload map[string]any) map[string]bool {
	types := map[string]bool{}
	if typeName, ok := payload["@type"].(string); ok {
		types[typeName] = true
	}
	graph, _ := payload["@graph"].([]any)
	for _, raw := range graph {
		item, _ := raw.(map[string]any)
		switch value := item["@type"].(type) {
		case string:
			types[value] = true
		case []any:
			for _, rawType := range value {
				if typeName, ok := rawType.(string); ok {
					types[typeName] = true
				}
			}
		}
	}
	return types
}

func testPublicAnswerTime() time.Time {
	return time.Date(2026, time.July, 17, 0, 0, 0, 0, time.UTC)
}
