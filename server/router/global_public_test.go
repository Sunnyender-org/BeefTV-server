package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestEnglishPublicPagesServeSameSEOBodyToBrowserAndCrawler(t *testing.T) {
	previousBuilder := buildEnglishPricingPricebook
	buildEnglishPricingPricebook = func() controller.GlobalUSDPublicPricebook {
		return controller.GlobalUSDPublicPricebook{ID: "global_usd_v1", Version: "sha256:test"}
	}
	t.Cleanup(func() { buildEnglishPricingPricebook = previousBuilder })

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetWebRouter(engine, fstest.MapFS{}, []byte("<html>app</html>"))

	for _, path := range []string{
		"/pricing", "/about",
		"/faq", "/legal/terms", "/privacy", "/refund",
	} {
		bodies := make([]string, 0, 2)
		for _, userAgent := range []string{"Mozilla/5.0", "Googlebot/2.1"} {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, path, nil)
			request.Host = "global.beefapi.com"
			request.Header.Set("User-Agent", userAgent)
			engine.ServeHTTP(response, request)
			require.Equal(t, http.StatusOK, response.Code, path)
			body := response.Body.String()
			require.Contains(t, body, `<html lang="en">`)
			require.Contains(t, body, `rel="canonical"`)
			require.Contains(t, body, `hreflang="en"`)
			require.Contains(t, body, `hreflang="x-default"`)
			require.Contains(t, body, `https://global.beefapi.com/`)
			require.Contains(t, body, `class="skip-link"`)
			require.Contains(t, body, `id="main-content"`)
			require.Contains(t, body, `class="global-public-header"`)
			require.Contains(t, body, `class="global-brand-mark"`)
			require.NotContains(t, body, `src="/logo.png"`)
			require.Contains(t, body, `class="global-public-footer"`)
			require.Contains(t, body, `https://x.com/Beef_api`)
			require.Contains(t, body, `aria-label="Discord"`)
			require.Contains(t, body, `Get started`)
			require.Contains(t, body, `class="global-public-header-cta"`)
			require.NotContains(t, body, `nav-console`)
			// Tokens must mirror the home page palette in both schemes.
			require.Contains(t, body, `--paper: oklch(0.978 0.004 252)`)
			require.Contains(t, body, `--radius-sm: 6px`)
			require.Contains(t, body, `--radius-pill: 999px`)
			require.Contains(t, body, `border-radius: var(--radius-pill)`)
			require.NotContains(t, body, `.docs-article`)
			require.Contains(t, body, `--ink: oklch(0.225 0.015 262)`)
			require.Contains(t, body, `--accent: oklch(0.5 0.19 264)`)
			require.Contains(t, body, `prefers-color-scheme: dark`)
			require.Contains(t, body, `--paper: oklch(0.16 0.01 258)`)
			require.Contains(t, body, `"Schibsted Grotesk"`)
			require.Contains(t, body, `"Geist Mono"`)
			require.Contains(t, body, `fonts.googleapis.com`)
			require.Contains(t, body, `rel="canonical" href="https://global.beefapi.com`+path+`"`)
			require.NotContains(t, body, `href="https://beefapi.com/en`)
			require.Contains(t, body, `:focus-visible`)
			require.Contains(t, body, `prefers-reduced-motion`)
			require.Contains(t, body, `min-height: 44px`)
			require.Contains(t, body, `overflow-x: clip`)
			// Product shell: no generic marketing header / primary nav chrome.
			require.NotContains(t, body, `class="site-header"`)
			require.Contains(t, body, `class="global-public-header-links"`)
			require.Contains(t, body, `aria-label="Primary navigation"`)
			require.Contains(t, body, `href="/status"`)
			require.Contains(t, body, `href="/docs"`)
			require.Contains(t, body, `href="/faq">FAQ`)
			require.Contains(t, body, `href="/privacy">Privacy`)
			require.Contains(t, body, `href="/refund">Refunds`)
			require.Contains(t, body, `>Docs</a>`)
			require.Contains(t, body, `@media (prefers-color-scheme: dark)`)
			require.Contains(t, body, `color-scheme: dark`)
			require.NotContains(t, body, `--bg:#071018`)
			require.NotContains(t, body, `min-width:760px`)
			require.NotContains(t, body, `backdrop-filter`)
			require.NotContains(t, body, `hreflang="zh-CN"`)
			require.NotContains(t, body, `中文站`)
			require.NotContains(t, body, `href="https://beefapi.com/"`)
			require.NotContains(t, body, `BeefAPI Global`)
			require.NotContains(t, body, `English public surface`)
			require.NotContains(t, body, `TARGET / GLOBAL`)
			require.NotContains(t, body, `BEEF / GLOBAL / EN`)
			bodies = append(bodies, body)
		}
		require.Equal(t, bodies[0], bodies[1], "crawler cloaking is forbidden for %s", path)
	}
}

func TestEnglishPublicPagesKeepSingleHeadingAndHonestCopy(t *testing.T) {
	body := fetchEnglishPublicBody(t, "/faq")
	require.Contains(t, body, `class="global-public-footer"`)
	require.Contains(t, body, `https://x.com/Beef_api`)
	require.Contains(t, body, `aria-label="Discord"`)
	require.Contains(t, body, `Get started`)
	require.Contains(t, body, `href="/console"`)
	require.NotContains(t, body, `class="site-header"`)
	require.Contains(t, body, `class="global-public-header-links"`)
	require.NotContains(t, body, `class="proof"`)
	require.Equal(t, 1, strings.Count(body, `<h1`), "each page should have exactly one H1")
	require.NotContains(t, body, `without exposing routing internals`)
	require.NotContains(t, body, `NO INVENTED COUNTS`)
	require.NotContains(t, strings.ToLower(body), `99.9%`)
}

func TestEnglishPublicPricingShowsCurrentModelPricesInUSD(t *testing.T) {
	previousBuilder := buildEnglishPricingPricebook
	buildEnglishPricingPricebook = func() controller.GlobalUSDPublicPricebook {
		return controller.GlobalUSDPublicPricebook{ID: "global_usd_v1", Version: "sha256:test", Rows: []controller.GlobalUSDPublicPriceRow{
			{
				ModelName:    "gpt-5.5",
				Mode:         "token",
				InputUSD:     2.55,
				OutputUSD:    10.22,
				CacheReadUSD: floatPtr(0.255),
			},
			{
				ModelName:           "gpt-image-2",
				Mode:                "per_request",
				Unit:                "image",
				PerRequestUSD:       0.15,
				OfficialPriceRatios: map[string]float64{"Per image": 0.15 / 0.211},
				OfficialSource:      "https://developers.openai.com/api/docs/pricing",
			},
			{
				ModelName:         "grok-imagine-video-1.5",
				Mode:              "per_request",
				Unit:              "second",
				PerRequestUSD:     0.08,
				PerSecondUSD:      map[string]float64{"480p": 0.08, "720p": 0.14, "1080p": 0.25},
				ReferenceImageUSD: floatPtr(0.01),
			},
		}}
	}
	t.Cleanup(func() { buildEnglishPricingPricebook = previousBuilder })

	body := fetchEnglishPublicBody(t, "/pricing")
	// Three billing shapes, three tables with their own headers.
	require.Contains(t, body, `Text models<small>USD per 1M tokens</small>`)
	require.Contains(t, body, `Image models<small>USD per image; quality and resolution tiers shown below</small>`)
	require.Contains(t, body, `Video models<small>USD per generated second, by output resolution</small>`)
	require.Contains(t, body, `<th>Model</th><th>Input</th><th>Output</th><th>Cache read</th><th>Cache write</th><th>Vs official</th>`)
	require.Contains(t, body, `<th>Model</th><th>Per image</th><th>Vs official</th>`)
	require.Contains(t, body, `<th>Model</th><th>480p</th><th>720p</th><th>1080p</th><th>Input image</th><th>Vs official</th>`)
	require.Contains(t, body, `<td data-label="Cache read">$0.255</td><td data-label="Cache write">—</td>`)
	require.Contains(t, body, `<td data-label="Per image"><span>$0.15<small> / image</small></span></td>`)
	require.Contains(t, body, `<td data-label="480p"><span>$0.08<small> / second</small></span></td><td data-label="720p"><span>$0.14<small> / second</small></span></td><td data-label="1080p"><span>$0.25<small> / second</small></span></td><td data-label="Input image"><span>$0.01<small> / image</small></span></td>`)
	require.Contains(t, body, `title="Per image: 0.7109× official"`)
	require.Contains(t, body, `>0.72×</a>`)
	require.NotContains(t, body, `Not separate`)
	require.NotContains(t, body, `/ request`)
	require.NotContains(t, body, `class="receipt-layout`)
	require.NotContains(t, body, `PRICEBOOK`)
	require.Contains(t, body, `<h1 id="model-pricing-title">Model pricing</h1>`)
	require.Contains(t, body, `USD credit`)
	require.NotContains(t, body, `CURRENT PUBLIC CATALOG`)
	require.Contains(t, body, `gpt-5.5`)
	require.Contains(t, body, `$2.55`)
	require.Contains(t, body, `$10.22`)
	require.NotContains(t, body, `global_usd_v1`)
	require.Contains(t, body, `Prices are shown in USD credit`)
	require.Contains(t, body, `per 1M tokens`)
	require.NotContains(t, body, `href="/pricing.usd.json"`)
	require.Equal(t, 1, strings.Count(body, `class="family-row"`), "only the text table groups by family")
	textTable := strings.Index(body, `Text models<small>`)
	imageTable := strings.Index(body, `Image models<small>`)
	videoTable := strings.Index(body, `Video models<small>`)
	require.Less(t, textTable, strings.Index(body, `<b>gpt-5.5</b>`))
	require.Less(t, strings.Index(body, `<b>gpt-5.5</b>`), imageTable)
	require.Less(t, imageTable, strings.Index(body, `<b>gpt-image-2</b>`))
	require.Less(t, strings.Index(body, `<b>gpt-image-2</b>`), videoTable)
	require.Less(t, videoTable, strings.Index(body, `<b>grok-imagine-video-1.5</b>`))
	require.NotContains(t, body, `CNY`)
	require.NotContains(t, body, `6.85`)
	require.NotContains(t, body, `SANDBOX`)
	require.NotContains(t, body, `class="evidence-ledger"`)
	require.NotContains(t, body, `class="site-header"`)
	require.NotContains(t, strings.ToLower(body), `limited-time offer`)
	require.Equal(t, 1, strings.Count(body, `<h1`))
}

func TestEnglishPublicPricingModelFamily(t *testing.T) {
	cases := []struct {
		modelName string
		family    string
	}{
		{"claude-sonnet-4", "Claude"},
		{"Claude-Opus", "Claude"},
		{"gpt-5.5", "GPT"},
		{"GPT-4.1", "GPT"},
		{"o1-preview", "GPT"},
		{"o3-mini", "GPT"},
		{"grok-4", "Grok"},
		{"deepseek-chat", "DeepSeek"},
		{"glm-4.5", "GLM"},
		{"gemini-2.5-pro", "Gemini"},
		{"kimi-k2", "Kimi"},
		{"image-model", "Other"},
		{"chatgpt", "Other"},
		{"", "Other"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.family, englishPricingModelFamily(tc.modelName), tc.modelName)
	}
}

func TestEnglishPublicPricingGroupsModelsByFamily(t *testing.T) {
	body := renderEnglishPricingBody(controller.GlobalUSDPublicPricebook{
		ID:      "global_usd_v1",
		Version: "sha256:test",
		Rows: []controller.GlobalUSDPublicPriceRow{
			{ModelName: "kimi-k2", Mode: "token", InputUSD: 1, OutputUSD: 2},
			{ModelName: "gpt-5.5", Mode: "token", InputUSD: 2, OutputUSD: 8},
			{ModelName: "claude-sonnet-4", Mode: "token", InputUSD: 3, OutputUSD: 15},
			{ModelName: "o3-mini", Mode: "token", InputUSD: 1.1, OutputUSD: 4.4},
			{ModelName: "grok-4", Mode: "token", InputUSD: 2.2, OutputUSD: 6},
			{ModelName: "deepseek-chat", Mode: "token", InputUSD: 0.3, OutputUSD: 1.2},
			{ModelName: "glm-4.5", Mode: "token", InputUSD: 0.5, OutputUSD: 1.5},
			{ModelName: "gemini-2.5-pro", Mode: "token", InputUSD: 1.25, OutputUSD: 10},
			{ModelName: "chatgpt", Mode: "token", InputUSD: 1, OutputUSD: 2},
			{ModelName: "image-model", Mode: "per_request", Unit: "image", PerRequestUSD: 0.04},
			{ModelName: "o1-preview", Mode: "token", InputUSD: 15, OutputUSD: 60},
			{ModelName: "claude-opus-4", Mode: "token", InputUSD: 5, OutputUSD: 25},
			{ModelName: "gpt-4.1", Mode: "token", InputUSD: 2, OutputUSD: 8},
		},
	})

	families := []string{"Claude", "GPT", "Grok", "DeepSeek", "GLM", "Gemini", "Kimi", "Other"}
	require.Equal(t, len(families), strings.Count(body, `class="family-row"`))
	headerAt := make([]int, len(families))
	for i, family := range families {
		headerAt[i] = strings.Index(body, englishPricingFamilyHeader(family))
		require.GreaterOrEqual(t, headerAt[i], 0, family)
		if i > 0 {
			require.Less(t, headerAt[i-1], headerAt[i], "%s should appear before %s", families[i-1], family)
		}
	}

	assertModelUnderFamily := func(modelName, family string, familyIndex int) {
		t.Helper()
		modelAt := strings.Index(body, `<b>`+modelName+`</b>`)
		require.GreaterOrEqual(t, modelAt, 0, modelName)
		require.Greater(t, modelAt, headerAt[familyIndex], "%s should follow %s", modelName, family)
		if familyIndex+1 < len(headerAt) {
			require.Less(t, modelAt, headerAt[familyIndex+1], "%s should stay under %s", modelName, family)
		}
	}
	assertModelUnderFamily("claude-opus-4", "Claude", 0)
	assertModelUnderFamily("claude-sonnet-4", "Claude", 0)
	assertModelUnderFamily("gpt-4.1", "GPT", 1)
	assertModelUnderFamily("gpt-5.5", "GPT", 1)
	assertModelUnderFamily("o1-preview", "GPT", 1)
	assertModelUnderFamily("o3-mini", "GPT", 1)
	assertModelUnderFamily("grok-4", "Grok", 2)
	assertModelUnderFamily("deepseek-chat", "DeepSeek", 3)
	assertModelUnderFamily("glm-4.5", "GLM", 4)
	assertModelUnderFamily("gemini-2.5-pro", "Gemini", 5)
	assertModelUnderFamily("kimi-k2", "Kimi", 6)
	assertModelUnderFamily("chatgpt", "Other", 7)
	// Fixed-price image models live in their own table after the text families.
	require.Greater(t, strings.Index(body, `<b>image-model</b>`), strings.Index(body, `Image models<small>`))
	require.Greater(t, strings.Index(body, `Image models<small>`), headerAt[7])

	claudeOpus := strings.Index(body, `<b>claude-opus-4</b>`)
	claudeSonnet := strings.Index(body, `<b>claude-sonnet-4</b>`)
	require.Less(t, claudeOpus, claudeSonnet)
	gpt41 := strings.Index(body, `<b>gpt-4.1</b>`)
	gpt55 := strings.Index(body, `<b>gpt-5.5</b>`)
	o1 := strings.Index(body, `<b>o1-preview</b>`)
	o3 := strings.Index(body, `<b>o3-mini</b>`)
	require.Less(t, gpt41, gpt55)
	require.Less(t, gpt55, o1)
	require.Less(t, o1, o3)
	require.NotContains(t, body, `href="/pricing.usd.json"`)
	require.Contains(t, body, `Prices are shown in USD credit`)
}

func TestEnglishPublicPricingSingleFamilyShowsOneHeader(t *testing.T) {
	body := renderEnglishPricingBody(controller.GlobalUSDPublicPricebook{
		ID:      "global_usd_v1",
		Version: "sha256:test",
		Rows: []controller.GlobalUSDPublicPriceRow{
			{ModelName: "o3-mini", Mode: "token", InputUSD: 1.1, OutputUSD: 4.4},
			{ModelName: "gpt-5.5", Mode: "token", InputUSD: 2.55, OutputUSD: 10.22},
		},
	})
	require.Equal(t, 1, strings.Count(body, `class="family-row"`))
	require.Contains(t, body, englishPricingFamilyHeader("GPT"))
	require.NotContains(t, body, englishPricingFamilyHeader("Claude"))
	require.NotContains(t, body, englishPricingFamilyHeader("Other"))
	gptHeader := strings.Index(body, englishPricingFamilyHeader("GPT"))
	gpt := strings.Index(body, `<b>gpt-5.5</b>`)
	o3 := strings.Index(body, `<b>o3-mini</b>`)
	require.Less(t, gptHeader, gpt)
	require.Less(t, gpt, o3)
}

func TestEnglishPublicPricingJSONUsesIndependentGlobalPricebook(t *testing.T) {
	previousBuilder := buildEnglishPricingPricebook
	buildEnglishPricingPricebook = func() controller.GlobalUSDPublicPricebook {
		return controller.GlobalUSDPublicPricebook{
			ID: "global_usd_v1", Version: "sha256:test",
			Rows: []controller.GlobalUSDPublicPriceRow{{ModelName: "gpt-test", Mode: "token", InputUSD: 2, OutputUSD: 8}},
		}
	}
	t.Cleanup(func() { buildEnglishPricingPricebook = previousBuilder })

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// Same order as SetRouter: the exact /pricing.json route is registered before
	// the web router middleware, so the global branch must work on that route.
	SetPublicDiscoveryRouter(engine)
	SetWebRouter(engine, fstest.MapFS{"web/dist/llms-full.txt": {Data: []byte("# BeefAPI\n")}}, []byte("<html>app</html>"))
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, englishPricingJSONPath, nil)
	request.Host = "global.beefapi.com"
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Header().Get("Content-Type"), "application/json")
	require.Contains(t, response.Body.String(), `"pricebook_id":"global_usd_v1"`)
	require.Contains(t, response.Body.String(), `"input_usd":2`)
	require.NotContains(t, response.Body.String(), "CNY")

	// On the global host /pricing.json must be the same USD pricebook, so a
	// reader never sees the CNY snapshot under global.beefapi.com.
	globalShared := httptest.NewRecorder()
	globalSharedRequest := httptest.NewRequest(http.MethodGet, sharedPricingJSONPath, nil)
	globalSharedRequest.Host = "global.beefapi.com"
	engine.ServeHTTP(globalShared, globalSharedRequest)
	require.Equal(t, http.StatusOK, globalShared.Code)
	require.Contains(t, globalShared.Body.String(), `"pricebook_id":"global_usd_v1"`)
	require.NotContains(t, globalShared.Body.String(), "CNY")
	// The domestic host keeps controller.GetPublicPricingSnapshot (CNY snapshot),
	// which needs a database and is covered by the controller tests.
}

func TestEnglishPublicTrustPagesKeepSandboxAndLegalReleaseBoundaries(t *testing.T) {
	faq := fetchEnglishPublicBody(t, "/faq")
	require.Contains(t, faq, `Can I add USD credit now?`)
	require.Contains(t, faq, `open Billing`)
	require.NotContains(t, faq, `PayPal`)
	require.NotContains(t, faq, `中文站`)
	require.Contains(t, faq, `href="/status"`)

	for _, path := range []string{"/legal/terms", "/privacy", "/refund"} {
		body := fetchEnglishPublicBody(t, path)
		require.Contains(t, body, `mailto:support@beefapi.com`, path)
		require.NotContains(t, body, `SANDBOX`, path)
		require.NotContains(t, body, `NOT APPROVED`, path)
		require.NotContains(t, body, `business and legal`, path)
		require.NotContains(t, body, `PREVIEW`, path)
		require.NotContains(t, body, `Anyway`, path)
	}

	terms := fetchEnglishPublicBody(t, "/legal/terms")
	require.Contains(t, terms, `Keep your API keys private`)
	require.Contains(t, terms, `prepaid USD credit`)

	privacy := fetchEnglishPublicBody(t, "/privacy")
	require.Contains(t, privacy, `Request logs`)
	require.Contains(t, privacy, `ROUTED TO THE MODEL YOU CALL`)
	require.Contains(t, privacy, `does not sell your data`)

	refund := fetchEnglishPublicBody(t, "/refund")
	require.Contains(t, refund, `order reference`)
	require.Contains(t, refund, `original payment`)
}

func TestEnglishPublicCSSGuardsLayoutAtMobileWidths(t *testing.T) {
	stubEnglishPricingPricebook(t)
	body := fetchEnglishPublicBody(t, "/pricing")
	require.Contains(t, body, `@media (max-width: 900px)`)
	require.Contains(t, body, `@media (max-width: 480px)`)
	require.Contains(t, body, `@media (max-width: 390px)`)
	require.Contains(t, body, `width: min(1180px, calc(100% - 48px))`)
	require.Contains(t, body, `transition-property: transform, background-color, color`)
	require.Contains(t, body, `text-wrap: balance`)
	require.Contains(t, body, `text-wrap: pretty`)
	require.Contains(t, body, `min-height: 44px`)
	require.Contains(t, body, `min-height: 40px`)
	require.Contains(t, body, `grid-template-columns: minmax(0, 0.9fr) minmax(390px, 0.72fr)`)
	require.Contains(t, body, `font-size: 12px`)
	require.NotContains(t, body, `.home-`)
}

func TestEnglishPublicPagesEmitOpenGraphShareCard(t *testing.T) {
	stubEnglishPricingPricebook(t)
	const image = `https://global.beefapi.com/global/og-card.png`
	for _, path := range []string{
		"/pricing",
		"/faq", "/legal/terms", "/privacy", "/refund",
	} {
		body := fetchEnglishPublicBody(t, path)
		require.Contains(t, body, `property="og:title"`, path)
		require.Contains(t, body, `property="og:description"`, path)
		require.Contains(t, body, `property="og:type" content="website"`, path)
		require.Contains(t, body, `property="og:url" content="https://global.beefapi.com`+path+`"`, path)
		require.Contains(t, body, `property="og:site_name" content="BeefAPI"`, path)
		require.Contains(t, body, `property="og:image" content="`+image+`"`, path)
		require.Contains(t, body, `property="og:image:width" content="2400"`, path)
		require.Contains(t, body, `property="og:image:height" content="1260"`, path)
		require.Contains(t, body, `name="twitter:card" content="summary_large_image"`, path)
		require.Contains(t, body, `name="twitter:title"`, path)
		require.Contains(t, body, `name="twitter:description"`, path)
		require.Contains(t, body, `name="twitter:image" content="`+image+`"`, path)
		require.NotContains(t, body, `name="twitter:card" content="summary"`, path)
	}

	pricing := fetchEnglishPublicBody(t, "/pricing")
	require.Contains(t, pricing, `property="og:title" content="Model pricing in USD | BeefAPI"`)
	require.Contains(t, pricing, `name="twitter:title" content="Model pricing in USD | BeefAPI"`)
	require.Contains(t, pricing, `property="og:description" content="Compare current BeefAPI model input, output, and per-request prices in USD before creating an API key."`)
}

func TestGlobalAppShellEmitsOpenGraphCardOnlyOnGlobalHost(t *testing.T) {
	gin.SetMode(gin.TestMode)
	index := []byte(`<!doctype html><html lang="zh"><head><title>BeefAPI — based on New API</title><meta name="description" lang="en" content="old English description"><meta name="description" lang="zh" content="旧描述"><meta name="generator" content="new-api"><meta name="application-name" content="based on new-api by QuantumNous"></head><body>app-shell</body></html>`)
	engine := gin.New()
	SetWebRouter(engine, fstest.MapFS{"web/dist/llms-full.txt": {Data: []byte("# BeefAPI\n")}}, index)
	const image = `https://global.beefapi.com/global/og-card.png`

	globalHome := httptest.NewRecorder()
	homeRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	homeRequest.Host = "global.beefapi.com"
	engine.ServeHTTP(globalHome, homeRequest)
	require.Equal(t, http.StatusOK, globalHome.Code)
	homeBody := globalHome.Body.String()
	require.Contains(t, homeBody, "<title>"+globalAppShellTitle+"</title>")
	require.Contains(t, homeBody, `name="description" content="`+globalAppShellDescription+`"`)
	require.Contains(t, homeBody, `property="og:description" content="`+globalAppShellDescription+`"`)
	require.Equal(t, 1, strings.Count(homeBody, `name="description"`))
	require.NotContains(t, homeBody, "old English description")
	require.NotContains(t, homeBody, "旧描述")
	require.Contains(t, homeBody, `name="generator" content="new-api"`)
	require.Contains(t, homeBody, "based on new-api by QuantumNous")
	require.Contains(t, homeBody, `property="og:image" content="`+image+`"`)
	require.Contains(t, homeBody, `name="twitter:card" content="summary_large_image"`)
	require.Contains(t, homeBody, `property="og:url" content="https://global.beefapi.com/"`)
	require.Contains(t, homeBody, `<link rel="canonical" href="https://global.beefapi.com/">`)
	require.Contains(t, homeBody, `property="og:title" content="BeefAPI | Unified AI API for developers"`)

	globalConsole := httptest.NewRecorder()
	consoleRequest := httptest.NewRequest(http.MethodGet, "/console", nil)
	consoleRequest.Host = "global.beefapi.com"
	engine.ServeHTTP(globalConsole, consoleRequest)
	require.Equal(t, http.StatusOK, globalConsole.Code)
	require.Contains(t, globalConsole.Body.String(), `property="og:image" content="`+image+`"`)
	require.Contains(t, globalConsole.Body.String(), `property="og:url" content="https://global.beefapi.com/console"`)

	domesticHome := httptest.NewRecorder()
	domesticHomeRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	domesticHomeRequest.Host = "beefapi.com"
	domesticHomeRequest.Header.Set("User-Agent", "Mozilla/5.0")
	engine.ServeHTTP(domesticHome, domesticHomeRequest)
	require.Equal(t, http.StatusOK, domesticHome.Code)
	require.NotContains(t, domesticHome.Body.String(), image)

	domesticConsole := httptest.NewRecorder()
	domesticConsoleRequest := httptest.NewRequest(http.MethodGet, "/console", nil)
	domesticConsoleRequest.Host = "beefapi.com"
	engine.ServeHTTP(domesticConsole, domesticConsoleRequest)
	require.Equal(t, http.StatusOK, domesticConsole.Code)
	require.NotContains(t, domesticConsole.Body.String(), image)
}

func TestGlobalAccountShellsAreNoIndex(t *testing.T) {
	gin.SetMode(gin.TestMode)
	index := []byte(`<!doctype html><html lang="zh"><head><title>BeefAPI — based on New API</title></head><body>app-shell</body></html>`)
	engine := gin.New()
	SetWebRouter(engine, fstest.MapFS{"web/dist/llms-full.txt": {Data: []byte("# BeefAPI\n")}}, index)

	for _, path := range []string{"/login", "/register", "/console"} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Host = "global.beefapi.com"
		engine.ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code, path)
		require.Equal(t, "noindex, follow", response.Header().Get("X-Robots-Tag"), path)
		require.Equal(t, `<https://global.beefapi.com`+path+`>; rel="canonical"`, response.Header().Get("Link"), path)
		require.Contains(t, response.Body.String(), `name="robots" content="noindex, follow"`, path)
		require.Contains(t, response.Body.String(), "app-shell", path)
		require.NotContains(t, response.Body.String(), `<h1`, path)
	}

	home := httptest.NewRecorder()
	homeRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	homeRequest.Host = "global.beefapi.com"
	engine.ServeHTTP(home, homeRequest)
	require.Equal(t, http.StatusOK, home.Code)
	require.Empty(t, home.Header().Get("X-Robots-Tag"))
	require.Equal(t, `<https://global.beefapi.com/>; rel="canonical"`, home.Header().Get("Link"))
	require.NotContains(t, home.Body.String(), `name="robots" content="noindex, follow"`)
}

func TestLegacyEnglishPathsRedirectToCleanGlobalPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetWebRouter(engine, fstest.MapFS{"web/dist/llms-full.txt": {Data: []byte("# BeefAPI\n")}}, []byte("<html>app</html>"))

	// Any non-global host answers an absolute redirect to the global origin.
	for path, expected := range map[string]string{
		"/en":                 "https://global.beefapi.com/",
		"/en/":                "https://global.beefapi.com/",
		"/en/pricing":         "https://global.beefapi.com/pricing",
		"/en/pricing.json":    "https://global.beefapi.com/pricing.json",
		"/en/docs/quickstart": "https://global.beefapi.com/docs/quickstart",
		"/en/status":          "https://global.beefapi.com/status",
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Host = "beefapi.com"
		engine.ServeHTTP(response, request)
		require.Equal(t, http.StatusPermanentRedirect, response.Code, path)
		require.Equal(t, expected, response.Header().Get("Location"), path)
	}

	// The global host redirects legacy paths in place.
	for path, expected := range map[string]string{
		"/en/":        "/",
		"/en/pricing": "/pricing",
		"/en/status":  "/status",
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Host = "global.beefapi.com"
		engine.ServeHTTP(response, request)
		require.Equal(t, http.StatusPermanentRedirect, response.Code, path)
		require.Equal(t, expected, response.Header().Get("Location"), path)
	}

	// Clean paths only render on the global host; the domestic host keeps
	// its own /pricing surface.
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/pricing", nil)
	request.Host = "global.beefapi.com"
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), `id="model-pricing-title"`)

	domestic := httptest.NewRecorder()
	domesticRequest := httptest.NewRequest(http.MethodGet, "/pricing", nil)
	domesticRequest.Host = "beefapi.com"
	engine.ServeHTTP(domestic, domesticRequest)
	require.Equal(t, http.StatusOK, domestic.Code)
	require.NotContains(t, domestic.Body.String(), `id="model-pricing-title"`)
}

func englishPricingFamilyHeader(family string) string {
	return `<tr class="family-row"><th colspan="6">` + family + `</th></tr>`
}

func floatPtr(v float64) *float64 { return &v }

func stubEnglishPricingPricebook(t *testing.T) {
	t.Helper()
	previous := buildEnglishPricingPricebook
	buildEnglishPricingPricebook = func() controller.GlobalUSDPublicPricebook {
		return controller.GlobalUSDPublicPricebook{ID: "global_usd_v1", Version: "sha256:test"}
	}
	t.Cleanup(func() { buildEnglishPricingPricebook = previous })
}

func englishPublicMain(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, "<main")
	end := strings.Index(body, "</main>")
	require.GreaterOrEqual(t, start, 0)
	require.Greater(t, end, start)
	return body[start:end]
}

func fetchEnglishPublicBody(t *testing.T, path string) string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetWebRouter(engine, fstest.MapFS{}, []byte("<html>app</html>"))
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Host = "global.beefapi.com"
	request.Header.Set("User-Agent", "Mozilla/5.0")
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, path)
	return response.Body.String()
}

func TestEnglishPricingReplacesUnitWithActualOfficialMultipliers(t *testing.T) {
	body := renderEnglishPricingBody(controller.GlobalUSDPublicPricebook{Rows: []controller.GlobalUSDPublicPriceRow{
		{ModelName: "same", Mode: "token", OfficialPriceRatios: map[string]float64{"Input": .65, "Output": .65, "Cache read": .65}},
		{ModelName: "mixed", Mode: "token", OfficialPriceRatios: map[string]float64{"Input": .5, "Output": .5, "Cache read": 2.666667}},
		{ModelName: "missing", Mode: "per_request", PerRequestUSD: 1},
	}})
	require.Contains(t, body, "<th>Vs official</th>")
	require.NotContains(t, body, "<th>Unit</th>")
	require.Contains(t, body, "0.65×")
	require.Contains(t, body, "0.5×–2.67×")
	require.NotContains(t, body, "NaN")
}

func TestGlobalFAQExplainsProductAndStartPath(t *testing.T) {
	body := fetchEnglishPublicBody(t, "/faq")
	require.Contains(t, body, "What is BeefAPI?")
	require.Contains(t, body, "unified AI API for developers")
	require.Contains(t, body, "supported text, image, and video models")
	require.Contains(t, body, "prepaid USD credit")
	require.Contains(t, body, "https://global.beefapi.com/v1")
	require.Contains(t, body, `href="/docs/quickstart"`)
	require.Contains(t, body, "Which website is official?")
	require.Contains(t, body, "https://global.beefapi.com/")
	require.Contains(t, body, "https://docs.global.beefapi.com/docs")
	require.Contains(t, body, "beefapi.com is the separate Chinese-site entry")
	require.Contains(t, body, "Keys and credit from there cannot be used here.")
	require.Contains(t, body, "How is usage charged?")
	require.Contains(t, body, "Check the unit shown for each model:")
	require.Contains(t, body, `href="/pricing"`)
	require.Contains(t, body, "The Usage page shows the recorded USD cost of each request.")
	require.Contains(t, body, `href="/docs/billing"`)
	require.Contains(t, body, "Who is this for?")
	require.Contains(t, body, "OpenAI-compatible or Anthropic-compatible client")
	require.Contains(t, body, "Availability is not guaranteed for every request.")
	require.Contains(t, body, "How should I compare API services?")
	require.NotContains(t, body, `href="https://beefapi.com/"`)
	require.NotContains(t, strings.ToLower(englishPublicMain(t, body)), "sla")
	require.NotContains(t, strings.ToLower(englishPublicMain(t, body)), "cheapest")
}

func TestEnglishPublicFooterDiscordFollowsAdminSetting(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	original := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = original
		common.OptionMapRWMutex.Unlock()
	})
	for invite, expected := range map[string]string{
		"https://discord.gg/5cz4yjWY3C": `href="https://discord.gg/5cz4yjWY3C"`,
		"":                              "",
		"javascript:alert(1)":           "",
	} {
		common.OptionMapRWMutex.Lock()
		common.OptionMap["GlobalTesterInviteURL"] = invite
		common.OptionMapRWMutex.Unlock()
		body := fetchEnglishPublicBody(t, "/faq")
		require.NotContains(t, body, "k9JcW52qeY")
		if expected == "" {
			require.NotContains(t, body, `aria-label="Discord"`, invite)
			continue
		}
		require.Contains(t, body, expected)
	}
}

func TestGlobalAboutStatesServiceFactsAndUpstreamProject(t *testing.T) {
	body := fetchEnglishPublicBody(t, "/about")
	require.Equal(t, 1, strings.Count(body, `<h1`))
	require.Contains(t, body, "<title>About BeefAPI</title>")
	require.Contains(t, body, "unified AI API for developers")
	require.Contains(t, body, "global.beefapi.com/v1")
	require.Contains(t, body, "Prepaid USD credit")
	require.Contains(t, body, "<!--email_off-->support@beefapi.com<!--/email_off-->")
	require.Contains(t, body, "its keys and credit do not work here")
	require.Contains(t, body, `href="https://github.com/QuantumNous/new-api"`)
	require.Contains(t, body, "an open-source project by QuantumNous, licensed under AGPL-3.0")
	require.Contains(t, body, "NOT GUARANTEED FOR EVERY REQUEST")
	require.Contains(t, body, `href="/docs/quickstart"`)
	require.Contains(t, body, `<a href="/about">About</a>`)
	main := strings.ToLower(englishPublicMain(t, body))
	require.NotContains(t, main, "cheapest")
	require.NotContains(t, main, "sla")
}

func TestGlobalUnknownPathsAnswerNotFoundButKnownAppRoutesStayOK(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	shell := []byte(`<html lang="zh"><head><title>app</title></head><body><div id="root"></div><script src="/assets/app.js"></script></body></html>`)
	SetWebRouter(engine, fstest.MapFS{}, shell)
	serve := func(host, path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Host = host
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		return response
	}

	for _, path := range []string{"/zzz-not-exist", "/company", "/about-us", "/chatbot", "/consoles", "/blog/post"} {
		response := serve("global.beefapi.com", path)
		require.Equal(t, http.StatusNotFound, response.Code, path)
		require.Equal(t, "noindex, follow", response.Header().Get("X-Robots-Tag"), path)
		require.Contains(t, response.Body.String(), `<meta name="robots" content="noindex, follow">`, path)
		require.Contains(t, response.Body.String(), `/assets/app.js`, path)
		require.Empty(t, response.Header().Get("Link"), path)
	}

	for _, path := range []string{"/", "/status", "/login", "/register", "/console", "/console/token", "/console/log", "/oauth/github", "/chat", "/chat/image", "/user/reset", "/download"} {
		response := serve("global.beefapi.com", path)
		require.Equal(t, http.StatusOK, response.Code, path)
	}

	domestic := serve("beefapi.com", "/zzz-not-exist")
	require.Equal(t, http.StatusOK, domestic.Code)
}

func TestGlobalStatusKeepsApplicationAndInitialExplanation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	shell := []byte(`<html lang="zh"><head><title>app</title></head><body><div id="root"></div><script src="/assets/app.js"></script></body></html>`)
	SetWebRouter(engine, fstest.MapFS{}, shell)
	request := httptest.NewRequest(http.MethodGet, "/status", nil)
	request.Host = "global.beefapi.com"
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	body := response.Body.String()
	require.Contains(t, body, "Model availability")
	require.Contains(t, body, "<title>Status | BeefAPI</title>")
	require.NotContains(t, body, "based on New API")
	require.Contains(t, body, "No current status is included")
	require.Contains(t, body, `/assets/app.js`)
	require.Contains(t, response.Header().Get("Link"), "https://global.beefapi.com/status")
	require.NotContains(t, body, "99.9%")
}

func TestGlobalHomepagePrerenderOnlyReplacesGlobalRoot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	index := []byte(`<html><head><title>New API</title></head><body><div id="root"></div></body></html>`)
	engine := gin.New()
	SetWebRouter(engine, fstest.MapFS{"web/dist/global-home.html": {Data: []byte(`<main><h1>One AI API.</h1><a href="/console">Get started</a></main>`)}}, index)
	for _, tc := range []struct {
		host, path string
		present    bool
	}{{"global.beefapi.com", "/", true}, {"global.beefapi.com", "/console", false}, {"beefapi.com", "/", false}, {"enterprise.beefapi.com", "/", false}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		r.Host = tc.host
		r.Header.Set("User-Agent", "Mozilla/5.0")
		r.Header.Set("Accept", "text/html")
		engine.ServeHTTP(w, r)
		if tc.present {
			require.Contains(t, w.Body.String(), "One AI API.")
			require.Contains(t, w.Body.String(), `href="/console"`)
		} else {
			require.NotContains(t, w.Body.String(), "One AI API.")
		}
	}
}

func TestEnglishPublicPricingRenders4KAndHDRSurchargeColumns(t *testing.T) {
	body := renderEnglishPricingBody(controller.GlobalUSDPublicPricebook{
		ID:      "global_usd_v1",
		Version: "sha256:test",
		Rows: []controller.GlobalUSDPublicPriceRow{
			{
				ModelName:       "happywan-prime",
				Mode:            "per_request",
				Unit:            "second",
				PerSecondUSD:    map[string]float64{"480p": 0.068, "720p": 0.136, "1080p": 0.272, "4k": 0.5015},
				HDRPerSecondUSD: map[string]float64{"4k": 0.0765},
			},
			{
				ModelName:    "happywan",
				Mode:         "per_request",
				Unit:         "second",
				PerSecondUSD: map[string]float64{"480p": 0.04, "720p": 0.08, "1080p": 0.16},
			},
		},
	})
	require.Contains(t, body, `<th>4K</th>`)
	require.Contains(t, body, `<td data-label="4K"><span>$0.5015<small> / second</small></span><br><small>HDR +$0.0765 / second</small></td>`)
	require.Contains(t, body, `<td data-label="4K">—</td>`)
}
