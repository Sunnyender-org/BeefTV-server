package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
)

func TestPublicAnswerCatalogContainsTwelveValidatedPages(t *testing.T) {
	if got := len(publicAnswerCatalog.Pages); got != 12 {
		t.Fatalf("public answer page count = %d, want 12", got)
	}
	seen := map[string]bool{}
	for _, page := range publicAnswerCatalog.Pages {
		if seen[page.Slug] {
			t.Fatalf("duplicate slug %q", page.Slug)
		}
		seen[page.Slug] = true
		if page.SidebarTitle == "" || page.DocsSection == "" {
			t.Fatalf("page %q is missing docs navigation metadata", page.Slug)
		}
	}
	for _, slug := range []string{"what-is-beefapi", "claude-fable-5-price", "gpt-5-5-price", "codex-one-click-setup"} {
		if !seen[slug] {
			t.Fatalf("missing public answer %q", slug)
		}
	}
}

func TestPublicAnswerRedirectsHTMLToDocsAndServesMachineFormats(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	router := gin.New()
	router.GET("/answers/:slug", GetPublicAnswer)
	router.HEAD("/answers/:slug", GetPublicAnswer)

	htmlRecorder := httptest.NewRecorder()
	htmlRequest := httptest.NewRequest(http.MethodGet, "/answers/claude-fable-5-price", nil)
	htmlRequest.Header.Set("User-Agent", "OAI-SearchBot/1.0")
	htmlRequest.Header.Set("X-BeefAPI-GEO-Smoke", "1")
	router.ServeHTTP(htmlRecorder, htmlRequest)
	if htmlRecorder.Code != http.StatusFound {
		t.Fatalf("HTML status = %d, want redirect", htmlRecorder.Code)
	}
	if got := htmlRecorder.Header().Get("Location"); got != "/docs/onboarding/claude-fable-5-price" {
		t.Fatalf("HTML redirect = %q", got)
	}
	if got := htmlRecorder.Header().Get("Content-Signal"); got != "search=yes, ai-input=yes, ai-train=no" {
		t.Fatalf("Content-Signal = %q", got)
	}

	markdownRecorder := httptest.NewRecorder()
	markdownRequest := httptest.NewRequest(http.MethodGet, "/answers/claude-fable-5-price", nil)
	markdownRequest.Header.Set("Accept", "text/markdown")
	markdownRequest.Header.Set("User-Agent", "ChatGPT-User/1.0")
	markdownRequest.Header.Set("X-BeefAPI-GEO-Smoke", "1")
	router.ServeHTTP(markdownRecorder, markdownRequest)
	if got := markdownRecorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/markdown") {
		t.Fatalf("Markdown Content-Type = %q", got)
	}
	if !strings.Contains(markdownRecorder.Body.String(), "Pricing version: pricing-test-v1") {
		t.Fatalf("Markdown did not preserve pricing version: %s", markdownRecorder.Body.String())
	}

	jsonRecorder := httptest.NewRecorder()
	jsonRequest := httptest.NewRequest(http.MethodGet, "/answers/claude-fable-5-price.json", nil)
	jsonRequest.Header.Set("User-Agent", "Bytespider")
	jsonRequest.Header.Set("X-BeefAPI-GEO-Smoke", "1")
	router.ServeHTTP(jsonRecorder, jsonRequest)
	if got := jsonRecorder.Header().Get("X-BeefAPI-Pricing-Version"); got != "pricing-test-v1" {
		t.Fatalf("JSON pricing version header = %q", got)
	}
	if got := jsonRecorder.Header().Get("X-BeefAPI-Pricing-Generated-At"); got == "" {
		t.Fatal("JSON pricing generated time header is missing")
	}
	var document PublicAnswerDocument
	if err := common.Unmarshal(jsonRecorder.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode JSON answer: %v", err)
	}
	if document.Answer.Slug != "claude-fable-5-price" || len(document.Models) != 1 {
		t.Fatalf("unexpected JSON answer: %+v", document)
	}
	if document.Currency.PrimaryCurrency != "CNY" || document.Currency.SecondaryCurrency != "USD" {
		t.Fatalf("unexpected currencies: %+v", document.Currency)
	}
	if document.CanonicalURL != "https://example.test/docs/onboarding/claude-fable-5-price" {
		t.Fatalf("unexpected docs canonical: %s", document.CanonicalURL)
	}

	headRecorder := httptest.NewRecorder()
	headRequest := httptest.NewRequest(http.MethodHead, "/answers/claude-fable-5-price.json", nil)
	router.ServeHTTP(headRecorder, headRequest)
	if headRecorder.Code != http.StatusOK || !strings.HasPrefix(headRecorder.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("HEAD response = %d %q", headRecorder.Code, headRecorder.Header().Get("Content-Type"))
	}
}

func TestPublicAnswerIndexAndCTA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	router := gin.New()
	router.GET("/answers.json", GetPublicAnswerIndexJSON)
	router.GET("/answers/:slug/go/:target", RedirectPublicAnswerCTA)

	indexRecorder := httptest.NewRecorder()
	indexRequest := httptest.NewRequest(http.MethodGet, "/answers.json", nil)
	indexRequest.Header.Set("User-Agent", "BeefAPI-GEO-Smoke/1.0")
	router.ServeHTTP(indexRecorder, indexRequest)
	var index PublicAnswerIndexDocument
	if err := common.Unmarshal(indexRecorder.Body.Bytes(), &index); err != nil {
		t.Fatalf("decode answer index: %v", err)
	}
	if index.Kind != "beefapi.public_answer_index" || len(index.Pages) != 13 {
		t.Fatalf("unexpected answer index: %+v", index)
	}
	if index.CanonicalURL != "https://example.test/docs/onboarding/advanced-models" {
		t.Fatalf("unexpected index canonical: %s", index.CanonicalURL)
	}
	if index.MarkdownURL != "https://example.test/answers.md" || index.JSONURL != "https://example.test/answers.json" {
		t.Fatalf("generic answer index URLs changed: %+v", index)
	}

	ctaRecorder := httptest.NewRecorder()
	ctaRequest := httptest.NewRequest(http.MethodGet, "/answers/claude-fable-5-price/go/experience", nil)
	ctaRequest.Header.Set("User-Agent", "BeefAPI-GEO-Smoke/1.0")
	ctaRequest.Header.Set("X-BeefAPI-GEO-Smoke", "1")
	router.ServeHTTP(ctaRecorder, ctaRequest)
	if ctaRecorder.Code != http.StatusFound {
		t.Fatalf("CTA status = %d", ctaRecorder.Code)
	}
	location, err := url.Parse(ctaRecorder.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse CTA location: %v", err)
	}
	if location.Path != "/chat" || location.Query().Get("entry") != "geo_answer" || location.Query().Get("answer") != "claude-fable-5-price" || location.Query().Get("model") != "claude-fable-5" {
		t.Fatalf("unexpected CTA location: %s", location.String())
	}
}

func TestPublicModelPriceAnswersCoverEveryCurrentPublicModel(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	index := buildPublicAnswerIndexDocument(testPublicAnswerTime())
	seenSlugs := map[string]bool{}
	for _, page := range index.Pages {
		if seenSlugs[page.Slug] {
			t.Fatalf("duplicate answer slug %q", page.Slug)
		}
		seenSlugs[page.Slug] = true
	}

	dynamicSlug := publicModelPriceStableSlug("gpt-5.4-mini")
	if !seenSlugs[dynamicSlug] {
		t.Fatalf("dynamic model price page %q missing from answer index", dynamicSlug)
	}
	document, ok := buildPublicAnswerDocument(dynamicSlug, testPublicAnswerTime())
	if !ok {
		t.Fatalf("build dynamic model price answer %q failed", dynamicSlug)
	}
	if document.Answer.ModelName != "gpt-5.4-mini" || len(document.Models) != 1 {
		t.Fatalf("unexpected dynamic model answer: %+v", document)
	}
	if document.CanonicalURL != "https://example.test/docs/onboarding/"+dynamicSlug {
		t.Fatalf("unexpected dynamic canonical: %s", document.CanonicalURL)
	}
	if !isDynamicPublicModelPriceAnswerSlugForSnapshot(dynamicSlug, publicPricingSnapshotBuilder(testPublicAnswerTime())) {
		t.Fatalf("%q should be recognized as a dynamic model price page", dynamicSlug)
	}
	if isDynamicPublicModelPriceAnswerSlugForSnapshot("claude-fable-5-price", publicPricingSnapshotBuilder(testPublicAnswerTime())) {
		t.Fatal("curated model price page must not be classified as dynamic")
	}
}

func TestPublicDiscoveryPagesDoNotUseGEOAnswerEventKeys(t *testing.T) {
	if got := publicDiscoveryEventKey("home"); got != "public_discovery:home" {
		t.Fatalf("home event key = %q", got)
	}
	if got := publicDiscoveryEventKey("pricing"); got != "public_discovery:pricing" {
		t.Fatalf("pricing event key = %q", got)
	}
	if got := publicAnswerEventKey("gpt-5-4-mini-price"); got != "geo_answer:gpt-5-4-mini-price" {
		t.Fatalf("model answer event key = %q", got)
	}
}

func TestPublicModelPriceSitemapListsDynamicHumanAndMachinePages(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodGet, "/model-prices-sitemap.xml", nil)
	GetPublicModelPriceSitemap(context)

	if response.Code != http.StatusOK {
		t.Fatalf("sitemap status = %d", response.Code)
	}
	body := response.Body.String()
	dynamicSlug := publicModelPriceStableSlug("gpt-5.4-mini")
	for _, expected := range []string{
		"https://example.test/docs/onboarding/" + dynamicSlug,
		"https://example.test/answers/" + dynamicSlug + ".md",
		"https://example.test/answers/" + dynamicSlug + ".json",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("model price sitemap missing %q", expected)
		}
	}
}

func TestPublicModelPriceSlugsStayStableAcrossBaseCollisions(t *testing.T) {
	firstModel := "gpt-5.4"
	firstSlug := publicModelPriceStableSlug(firstModel)
	oneModel := PublicPricingSnapshot{Models: []PublicPricingModel{{ModelName: firstModel}}}
	twoModels := PublicPricingSnapshot{Models: []PublicPricingModel{{ModelName: firstModel}, {ModelName: "gpt-5-4"}}}

	firstDefinition, ok := publicAnswerDefinitionForSnapshot(firstSlug, oneModel)
	if !ok || firstDefinition.ModelName != firstModel {
		t.Fatalf("first model slug %q was not generated", firstSlug)
	}
	definitionAfterCollision, ok := publicAnswerDefinitionForSnapshot(firstSlug, twoModels)
	if !ok || definitionAfterCollision.ModelName != firstModel {
		t.Fatalf("first model slug changed after collision: %+v", definitionAfterCollision)
	}
	secondSlug := publicModelPriceStableSlug("gpt-5-4")
	if secondSlug == firstSlug {
		t.Fatalf("colliding model names produced the same slug %q", firstSlug)
	}
}

func TestDynamicModelSlugRejectsOrdinaryDocsBeforePricingSnapshot(t *testing.T) {
	oldBuilder := publicPricingSnapshotBuilder
	oldAvailable := publicPricingSnapshotAvailable
	builds := 0
	publicPricingSnapshotAvailable = func() bool { return true }
	publicPricingSnapshotBuilder = func(time.Time) PublicPricingSnapshot {
		builds++
		return PublicPricingSnapshot{}
	}
	t.Cleanup(func() {
		publicPricingSnapshotBuilder = oldBuilder
		publicPricingSnapshotAvailable = oldAvailable
	})

	if IsDynamicPublicModelPriceAnswerSlug("quickstart") {
		t.Fatal("ordinary docs slug must not be classified as a dynamic price page")
	}
	if builds != 0 {
		t.Fatalf("ordinary docs slug built %d pricing snapshots, want 0", builds)
	}
}

func TestDiscoveryDoesNotDefaultToGEOAnswerCampaign(t *testing.T) {
	gin.SetMode(gin.TestMode)
	discoveryRecorder := httptest.NewRecorder()
	discoveryContext, _ := gin.CreateTestContext(discoveryRecorder)
	discoveryContext.Request = httptest.NewRequest(http.MethodGet, "/pricing", nil)
	discovery := preparePublicDiscoveryAnalyticsContext(discoveryContext, "pricing", false)
	if discovery.Campaign != "" {
		t.Fatalf("discovery campaign = %q, want empty", discovery.Campaign)
	}
	if strings.Contains(strings.Join(discoveryRecorder.Header().Values("Set-Cookie"), ";"), "beefapi_campaign=geo-answer") {
		t.Fatal("discovery request wrote the geo-answer campaign cookie")
	}

	answerRecorder := httptest.NewRecorder()
	answerContext, _ := gin.CreateTestContext(answerRecorder)
	answerContext.Request = httptest.NewRequest(http.MethodGet, "/answers/example", nil)
	answer := preparePublicDiscoveryAnalyticsContext(answerContext, "example", true)
	if answer.Campaign != publicAnswerCampaign {
		t.Fatalf("answer campaign = %q, want %q", answer.Campaign, publicAnswerCampaign)
	}
}

func TestPublicAnswerAgentNameDistinguishesSearchAndTrainingCrawlers(t *testing.T) {
	cases := map[string]string{
		"OAI-SearchBot/1.0":                       "OAI-SearchBot",
		"ChatGPT-User/1.0":                        "ChatGPT-User",
		"Mozilla/5.0 (compatible; Bytespider)":    "Bytespider",
		"GPTBot/1.2 (+https://openai.com/gptbot)": "GPTBot",
		"GEORankBot/1.0":                          "GEORankBot",
		"Claude-User/1.0":                         "Claude-User",
		"Mozilla/5.0 Safari/605.1.15":             "",
	}
	for userAgent, expected := range cases {
		if got := publicAnswerAgentName(userAgent); got != expected {
			t.Fatalf("publicAnswerAgentName(%q) = %q, want %q", userAgent, got, expected)
		}
	}
}

func TestPublicAnswerResponseFormatDefaultsWildcardAcceptToHTML(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/answers/what-is-beefapi", nil)
	c.Request.Header.Set("Accept", "*/*")
	if got := publicAnswerResponseFormat(c, ""); got != "html" {
		t.Fatalf("wildcard Accept format = %q, want html", got)
	}
	c.Request.Header.Set("Accept", "application/json, text/plain, */*")
	if got := publicAnswerResponseFormat(c, ""); got != "json" {
		t.Fatalf("explicit JSON Accept format = %q, want json", got)
	}
}

func TestPublicAnswerHistoricalSlugResolvesSameModelNameOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	router := gin.New()
	router.GET("/answers/:slug", GetPublicAnswer)
	router.GET("/answers/:slug/go/:target", RedirectPublicAnswerCTA)

	curatedHash := publicModelPriceStableSlug("claude-fable-5")
	if curatedHash == "claude-fable-5-price" {
		t.Fatal("expected curated model to have a distinct hashed historical slug")
	}

	jsonRecorder := httptest.NewRecorder()
	jsonRequest := httptest.NewRequest(http.MethodGet, "/answers/"+curatedHash+".json", nil)
	jsonRequest.Header.Set("X-BeefAPI-GEO-Smoke", "1")
	router.ServeHTTP(jsonRecorder, jsonRequest)
	if jsonRecorder.Code != http.StatusOK {
		t.Fatalf("historical same-model JSON status = %d", jsonRecorder.Code)
	}
	var document PublicAnswerDocument
	if err := common.Unmarshal(jsonRecorder.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode historical JSON answer: %v", err)
	}
	if document.Answer.Slug != "claude-fable-5-price" || document.Answer.ModelName != "claude-fable-5" {
		t.Fatalf("historical slug resolved to %+v", document.Answer)
	}
	if !strings.Contains(jsonRecorder.Header().Get("Link"), "/answers/claude-fable-5-price.json") {
		t.Fatalf("historical JSON Link missing current machine URL: %s", jsonRecorder.Header().Get("Link"))
	}
	assertNoRetiredAnswerIndex(t, "historical JSON Link", jsonRecorder.Header().Get("Link"))

	ctaRecorder := httptest.NewRecorder()
	ctaRequest := httptest.NewRequest(http.MethodGet, "/answers/"+curatedHash+"/go/pricing", nil)
	ctaRequest.Header.Set("X-BeefAPI-GEO-Smoke", "1")
	router.ServeHTTP(ctaRecorder, ctaRequest)
	if ctaRecorder.Code != http.StatusFound {
		t.Fatalf("historical CTA status = %d", ctaRecorder.Code)
	}
	location, err := url.Parse(ctaRecorder.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse historical CTA location: %v", err)
	}
	if location.Path != "/pricing" || location.Query().Get("answer") != "claude-fable-5-price" {
		t.Fatalf("historical CTA location = %s", location.String())
	}

	unmapped := []string{
		publicModelPriceStableSlug("gpt-5.4"),
		publicModelPriceStableSlug("claude-opus-4.8"),
		publicModelPriceStableSlug("gpt-5.5-openai-compact"),
		publicModelPriceStableSlug("composer-2.5"),
		publicModelPriceStableSlug("kimi-k3"),
	}
	for _, slug := range unmapped {
		missing := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/answers/"+slug+".json", nil)
		router.ServeHTTP(missing, req)
		if missing.Code != http.StatusNotFound {
			t.Fatalf("unmapped slug %q status = %d, want 404", slug, missing.Code)
		}
		ctaMissing := httptest.NewRecorder()
		ctaReq := httptest.NewRequest(http.MethodGet, "/answers/"+slug+"/go/experience", nil)
		router.ServeHTTP(ctaMissing, ctaReq)
		if ctaMissing.Code != http.StatusNotFound {
			t.Fatalf("unmapped CTA %q status = %d, want 404", slug, ctaMissing.Code)
		}
	}
}

func TestPublicAnswerExplainsWhenModelIsMissingFromCurrentSnapshot(t *testing.T) {
	definition, ok := publicAnswerDefinition("claude-fable-5-price")
	if !ok {
		t.Fatal("claude-fable-5-price definition missing")
	}
	document := PublicAnswerDocument{
		GeneratedAt:    "2026-07-15T00:00:00Z",
		PricingVersion: "pricing-test-v1",
		Answer:         definition,
	}
	if !strings.Contains(publicAnswerMarkdown(document), "does not include `claude-fable-5`") {
		t.Fatal("Markdown did not explain missing current model pricing")
	}
}

func usePublicAnswerTestSnapshot(t *testing.T) func() {
	t.Helper()
	inputCNY := 22.5
	inputUSD := 3.0
	outputCNY := 112.5
	outputUSD := 15.0
	oldBuilder := publicPricingSnapshotBuilder
	oldAvailable := publicPricingSnapshotAvailable
	publicPricingSnapshotAvailable = func() bool { return true }
	publicPricingSnapshotBuilder = func(now time.Time) PublicPricingSnapshot {
		return PublicPricingSnapshot{
			SchemaVersion:  PublicPricingSnapshotSchemaVersion,
			Kind:           PublicPricingSnapshotKind,
			GeneratedAt:    now.UTC().Format(time.RFC3339),
			PricingVersion: "pricing-test-v1",
			Currency: PublicPricingCurrency{
				PrimaryCurrency:   "CNY",
				PrimarySymbol:     "¥",
				SecondaryCurrency: "USD",
				SecondarySymbol:   "$",
				USDToCNY:          7.5,
				PrimaryToUSD:      1 / 7.5,
			},
			Models: []PublicPricingModel{
				{
					ModelName: "claude-fable-5",
					PriceEstimates: []PublicModelPriceEstimate{
						{
							Group:       "claude max",
							GroupLabel:  "Claude Max",
							BillingMode: "token_ratio",
							InputCNY:    &inputCNY,
							InputUSD:    &inputUSD,
							OutputCNY:   &outputCNY,
							OutputUSD:   &outputUSD,
						},
					},
				},
				{
					ModelName: "gpt-5.4-mini",
					PriceEstimates: []PublicModelPriceEstimate{
						{
							Group:       "default",
							GroupLabel:  "默认",
							BillingMode: "token_ratio",
							InputCNY:    &inputCNY,
							InputUSD:    &inputUSD,
							OutputCNY:   &outputCNY,
							OutputUSD:   &outputUSD,
						},
					},
				},
			},
			Disclaimer: "test disclaimer",
		}
	}
	return func() {
		publicPricingSnapshotBuilder = oldBuilder
		publicPricingSnapshotAvailable = oldAvailable
	}
}

func assertNoRetiredAnswerIndex(t *testing.T, label, value string) {
	t.Helper()
	for _, retired := range []string{"/answers.json", "/answers.md"} {
		if strings.Contains(value, retired) {
			t.Fatalf("%s still advertises retired discovery index %q", label, retired)
		}
	}
}
