package router

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const globalGuideTestHost = "global.beefapi.com"

func setupGlobalGuideAnalyticsDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	previousDB := model.DB
	previousSQLite, previousMySQL, previousPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = true, false, false
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}, &model.AnalyticsUserAttribution{}))
	t.Cleanup(func() {
		model.DB = previousDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = previousSQLite, previousMySQL, previousPostgres
		sqlDB, openErr := db.DB()
		if openErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func newGlobalGuideTestEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetWebRouter(engine, fstest.MapFS{}, []byte(`<html lang="zh"><head><title>app</title></head><body><div id="root"></div><script src="/assets/app.js"></script></body></html>`))
	return engine
}

func getGlobalGuide(engine *gin.Engine, host, path string, headers map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Host = host
	if headers == nil {
		headers = map[string]string{"User-Agent": "Mozilla/5.0 (Macintosh)"}
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func cookieValue(t *testing.T, response *httptest.ResponseRecorder, name string) string {
	t.Helper()
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

// TestGlobalGuideCatalogIsWellFormed keeps the collection honest: every page
// carries sources with verification dates, and the worked example adds up.
func TestGlobalGuideCatalogIsWellFormed(t *testing.T) {
	require.Equal(t, "global-guides-v1", globalGuides.SchemaVersion)
	require.Len(t, globalGuides.Pages, 6)
	require.Equal(t, "2026-09-26", globalGuides.VerifiedOn)

	wantSlugs := []string{
		"verify-api-cost",
		"openai-sdk-base-url",
		"claude-code-setup",
		"codex-cli-setup",
		"direct-vs-aggregator",
		"image-video-failures",
	}
	gotSlugs := make([]string, 0, len(globalGuides.Pages))
	for _, page := range globalGuides.Pages {
		gotSlugs = append(gotSlugs, page.Slug)
	}
	require.Equal(t, wantSlugs, gotSlugs)

	for _, page := range globalGuides.Pages {
		require.NotEmpty(t, page.Sources, page.Slug)
		for _, source := range page.Sources {
			require.True(t, strings.HasPrefix(source.URL, "https://"), "%s: %s", page.Slug, source.URL)
			require.Len(t, source.Verified, len("2006-01-02"), "%s: %s", page.Slug, source.Label)
		}
		require.True(t, strings.HasPrefix(page.CTAHref, "/console") || page.CTAHref == "/pricing", page.Slug)
		require.NotContains(t, page.CTAHref, "?", page.Slug)
		require.NotContains(t, page.CTAHref, "utm_", page.Slug)
	}
}

// TestGlobalGuideExampleArithmeticIsRecomputable re-derives the published worked
// example from its own token counts and rates, so the page cannot state a total
// that the line items do not produce.
func TestGlobalGuideExampleArithmeticIsRecomputable(t *testing.T) {
	var example *globalGuideBlock
	for _, page := range globalGuides.Pages {
		if page.Slug != "verify-api-cost" {
			continue
		}
		for index := range page.Blocks {
			if page.Blocks[index].Type == "example" {
				example = &page.Blocks[index]
			}
		}
	}
	require.NotNil(t, example, "verify-api-cost must publish a worked example")

	// Prompt tokens are counted once: ordinary input and cache reads are a
	// partition of the prompt, not two overlapping charges.
	require.Equal(t, example.Tokens["input_total"],
		example.Tokens["input_ordinary"]+example.Tokens["input_cache_read"])

	ordinary := float64(example.Tokens["input_ordinary"]) / 1_000_000 * example.Rates["input"]
	cacheRead := float64(example.Tokens["input_cache_read"]) / 1_000_000 * example.Rates["cache_read"]
	output := float64(example.Tokens["output"]) / 1_000_000 * example.Rates["output"]
	require.InDelta(t, 0.0012, ordinary, 5e-7)
	require.InDelta(t, 0.0012, cacheRead, 5e-7)
	require.InDelta(t, 0.00192, output, 5e-7)
	require.InDelta(t, ordinary+cacheRead+output, example.Total, 5e-7)
	require.InDelta(t, 0.00432, example.Total, 5e-7)

	// The rendered page shows the same audited numbers, not a recomputed guess.
	page, ok := globalGuideEnglishPage("verify-api-cost")
	require.True(t, ok)
	require.Contains(t, page.Body, "$0.001200")
	require.Contains(t, page.Body, "$0.001920")
	require.Contains(t, page.Body, "$0.004320")
	require.Contains(t, page.Body, ">2,000<")
	require.Contains(t, page.Body, ">10,000<")
	require.Contains(t, page.Body, ">12,800 tokens<")
	require.Contains(t, page.Body, "12,000 prompt tokens split into 2,000")
}

func TestGlobalGuidesServeReadableSEOHTMLWithoutJavaScript(t *testing.T) {
	engine := newGlobalGuideTestEngine()
	for _, path := range globalGuidePaths() {
		response := getGlobalGuide(engine, globalGuideTestHost, path, nil)
		require.Equal(t, http.StatusOK, response.Code, path)
		require.Equal(t, "private, no-store, max-age=0", response.Header().Get("Cache-Control"), path)
		body := response.Body.String()
		require.Contains(t, body, `<html lang="en">`, path)
		require.Contains(t, body, `rel="canonical" href="https://global.beefapi.com`+path+`"`, path)
		require.Contains(t, body, `hreflang="en"`, path)
		require.Contains(t, body, `class="global-public-header"`, path)
		require.Contains(t, body, `class="global-public-footer"`, path)
		require.Contains(t, body, `href="/guides"`, path)
		require.Contains(t, body, `id="main-content"`, path)
		require.NotContains(t, body, `<script`, path)
	}

	// Sources and their verification dates travel with every answer.
	for _, page := range globalGuides.Pages {
		response := getGlobalGuide(engine, globalGuideTestHost, globalGuidesPath+"/"+page.Slug, nil)
		body := response.Body.String()
		require.Contains(t, body, "checked 2026-09-26", page.Slug)
		require.Contains(t, body, "Page facts checked 2026-09-26", page.Slug)
		require.Contains(t, body, ">Sources</h3>", page.Slug)
	}

	// Answer pages are the only uncacheable public pages: the existing ones keep
	// their shared cache policy.
	faq := getGlobalGuide(engine, globalGuideTestHost, "/faq", nil)
	require.Equal(t, http.StatusOK, faq.Code)
	require.Equal(t, "public, max-age=300, must-revalidate", faq.Header().Get("Cache-Control"))
}

func TestGlobalGuidesAreScopedToTheGlobalHost(t *testing.T) {
	engine := newGlobalGuideTestEngine()
	for _, host := range []string{"beefapi.com", "www.beefapi.com", "enterprise.beefapi.com"} {
		for _, path := range globalGuidePaths() {
			response := getGlobalGuide(engine, host, path, nil)
			require.Equal(t, http.StatusOK, response.Code, host+" "+path)
			body := response.Body.String()
			require.NotContains(t, body, `class="global-public-header"`, host+" "+path)
			require.NotContains(t, body, "Verify a request cost", host+" "+path)
			require.NotContains(t, body, "guide-table", host+" "+path)
		}
	}
}

// TestGlobalGuidesTrailingSlashRedirectsToTheCanonicalHub keeps /guides/ the
// same resource as /guides, with the canonical URL pointing at the clean path.
func TestGlobalGuidesTrailingSlashRedirectsToTheCanonicalHub(t *testing.T) {
	engine := newGlobalGuideTestEngine()
	response := getGlobalGuide(engine, globalGuideTestHost, "/guides/", nil)
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), `rel="canonical" href="https://global.beefapi.com/guides"`)
}

func TestGlobalGuideUnknownSlugAnswersRealNotFound(t *testing.T) {
	engine := newGlobalGuideTestEngine()
	for _, path := range []string{"/guides/not-a-guide", "/guides/verify-api-cost/extra", "/guides/VERIFY-API-COST", "/guides/verify-api-cost/x"} {
		response := getGlobalGuide(engine, globalGuideTestHost, path, nil)
		require.Equal(t, http.StatusNotFound, response.Code, path)
		require.Equal(t, "noindex, follow", response.Header().Get("X-Robots-Tag"), path)
		require.Contains(t, response.Body.String(), `<meta name="robots" content="noindex, follow">`, path)
	}
}

// TestGlobalGuidePageViewAttributesRegistrationAndFirstSuccess walks the real
// chain: the guide handler sets the cookies, the registration handler reads them
// back, and the first successful request is linked to the same answer slug.
func TestGlobalGuidePageViewAttributesRegistrationAndFirstSuccess(t *testing.T) {
	setupGlobalGuideAnalyticsDB(t)
	engine := newGlobalGuideTestEngine()

	response := getGlobalGuide(engine, globalGuideTestHost,
		"/guides/verify-api-cost?utm_source=newsletter&utm_medium=email&utm_campaign=launch&click_id=abc123",
		nil)
	require.Equal(t, http.StatusOK, response.Code)

	visitorID := cookieValue(t, response, "beefapi_visitor_id")
	sessionID := cookieValue(t, response, "beefapi_session_id")
	answerSlug := cookieValue(t, response, "beefapi_answer_slug")
	source := cookieValue(t, response, "beefapi_source")
	require.NotEmpty(t, visitorID)
	require.NotEmpty(t, sessionID)
	require.Equal(t, "verify-api-cost", answerSlug)
	// The real campaign source survives; the page does not overwrite it.
	require.Equal(t, "newsletter", source)
	require.Equal(t, "launch", cookieValue(t, response, "beefapi_campaign"))

	var pageViews []model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_type = ?", model.AnalyticsEventPageView).Find(&pageViews).Error)
	require.Len(t, pageViews, 1)
	view := pageViews[0]
	require.Equal(t, "geo_answer:verify-api-cost", view.EventKey)
	require.Equal(t, "global", view.Market)
	require.Equal(t, globalGuideTestHost, view.EntryHost)
	require.Equal(t, "newsletter", view.Source)
	require.Equal(t, visitorID, view.VisitorID)
	require.Equal(t, 0, view.UserID, "a page view never claims a user")
	require.Equal(t, "/guides/verify-api-cost", view.Path, "the query string must not be recorded")
	require.NotContains(t, view.Path, "click_id")
	require.NotContains(t, view.Path, "utm_")

	// The registration handler is the same one the sign-up and OAuth paths call.
	const userID = 910001
	registration, _ := gin.CreateTestContext(httptest.NewRecorder())
	registration.Request = httptest.NewRequest(http.MethodPost, "/api/user/register", nil)
	registration.Request.Host = globalGuideTestHost
	for name, value := range map[string]string{
		"beefapi_visitor_id":  visitorID,
		"beefapi_session_id":  sessionID,
		"beefapi_answer_slug": answerSlug,
		"beefapi_source":      source,
		"beefapi_campaign":    cookieValue(t, response, "beefapi_campaign"),
	} {
		registration.Request.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	controller.RecordAnalyticsRegistration(registration, userID)

	var attribution model.AnalyticsUserAttribution
	require.NoError(t, model.DB.Where("user_id = ?", userID).First(&attribution).Error)
	require.Equal(t, "verify-api-cost", attribution.FirstAnswerSlug)
	require.Equal(t, "verify-api-cost", attribution.LastAnswerSlug)
	require.Equal(t, "global", attribution.SignupMarket)
	require.Equal(t, globalGuideTestHost, attribution.SignupEntryHost)
	require.Equal(t, "newsletter", attribution.FirstSource)
	require.Equal(t, visitorID, attribution.VisitorID)
	require.Greater(t, attribution.RegisteredAt, int64(0))

	model.RecordAnalyticsFirstSuccessfulRequest(userID, "gpt-5.6-sol", "req-guide-1", "/v1/chat/completions")
	require.NoError(t, model.DB.Where("user_id = ?", userID).First(&attribution).Error)
	require.Greater(t, attribution.FirstSuccessfulAt, int64(0))

	var firstSuccess []model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_type = ? AND user_id = ?", model.AnalyticsEventFirstSuccessfulRequest, userID).Find(&firstSuccess).Error)
	require.Len(t, firstSuccess, 1)
	require.Equal(t, "geo_answer:verify-api-cost", firstSuccess[0].EventKey)
}

// TestGlobalGuidePageViewKeepsInternalNavigationInternal proves that following
// our own links between BeefAPI hosts is not counted as a new acquisition
// source, while a genuine external referrer still is.
func TestGlobalGuidePageViewKeepsInternalNavigationInternal(t *testing.T) {
	setupGlobalGuideAnalyticsDB(t)
	engine := newGlobalGuideTestEngine()

	internal := getGlobalGuide(engine, globalGuideTestHost, "/guides/codex-cli-setup", map[string]string{
		"User-Agent": "Mozilla/5.0 (Macintosh)",
		"Referer":    "https://docs.global.beefapi.com/docs/clients?utm_source=elsewhere",
	})
	require.Equal(t, http.StatusOK, internal.Code)
	require.Equal(t, "direct", cookieValue(t, internal, "beefapi_source"))

	external := getGlobalGuide(engine, globalGuideTestHost, "/guides/claude-code-setup", map[string]string{
		"User-Agent": "Mozilla/5.0 (Macintosh)",
		"Referer":    "https://news.ycombinator.com/item?id=4242",
	})
	require.Equal(t, http.StatusOK, external.Code)
	require.Equal(t, "news.ycombinator.com", cookieValue(t, external, "beefapi_source"))

	var views []model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_type = ?", model.AnalyticsEventPageView).Order("id").Find(&views).Error)
	require.Len(t, views, 2)
	require.Equal(t, "direct", views[0].Source)
	require.Equal(t, "https://docs.global.beefapi.com/docs/clients", views[0].Referrer, "referrer is kept without its query string")
	require.NotContains(t, views[0].Referrer, "utm_source")
	require.Equal(t, "news.ycombinator.com", views[1].Source)
}

// TestGlobalGuidesDoNotCreateUserEventsForAgentsHeadOrSmoke keeps crawler,
// HEAD and smoke traffic out of the human acquisition funnel.
func TestGlobalGuidesDoNotCreateUserEventsForAgentsHeadOrSmoke(t *testing.T) {
	setupGlobalGuideAnalyticsDB(t)
	engine := newGlobalGuideTestEngine()

	bot := getGlobalGuide(engine, globalGuideTestHost, "/guides/verify-api-cost", map[string]string{"User-Agent": "Mozilla/5.0 (compatible; GPTBot/1.0; +https://openai.com/gptbot)"})
	require.Equal(t, http.StatusOK, bot.Code)
	require.Empty(t, cookieValue(t, bot, "beefapi_visitor_id"), "an agent fetch must not mint a visitor")
	require.Empty(t, cookieValue(t, bot, "beefapi_answer_slug"))

	head := httptest.NewRecorder()
	headRequest := httptest.NewRequest(http.MethodHead, "/guides/verify-api-cost", nil)
	headRequest.Host = globalGuideTestHost
	headRequest.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh)")
	engine.ServeHTTP(head, headRequest)
	require.Equal(t, http.StatusOK, head.Code)
	require.Empty(t, cookieValue(t, head, "beefapi_visitor_id"))

	smoke := getGlobalGuide(engine, globalGuideTestHost, "/guides/verify-api-cost", map[string]string{
		"User-Agent":          "Mozilla/5.0 (Macintosh)",
		"X-BeefAPI-GEO-Smoke": "1",
	})
	require.Equal(t, http.StatusOK, smoke.Code)
	require.Empty(t, cookieValue(t, smoke, "beefapi_visitor_id"))

	var pageViews int64
	require.NoError(t, model.DB.Model(&model.AnalyticsEvent{}).Where("event_type = ?", model.AnalyticsEventPageView).Count(&pageViews).Error)
	require.Zero(t, pageViews, "no human page view may be recorded for agent, HEAD or smoke traffic")

	var agentEvents []model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_type = ?", model.AnalyticsEventAgentFetch).Find(&agentEvents).Error)
	require.Len(t, agentEvents, 1, "the crawler fetch is recorded separately, as an unverified agent fetch")
	require.Equal(t, "GPTBot", agentEvents[0].Source)
	require.Empty(t, agentEvents[0].VisitorID)
	require.Equal(t, 0, agentEvents[0].UserID)
}

// TestGlobalGuideHubKeepsTheOriginalSourceThroughToRegistration follows one
// visit end to end: an external referrer lands on the /guides hub, the visitor
// opens one guide, and the registration is attributed to the original source
// with the guide's own answer slug. The hub must not claim an answer slug, and
// the guide must not reset the source to "direct".
func TestGlobalGuideHubKeepsTheOriginalSourceThroughToRegistration(t *testing.T) {
	setupGlobalGuideAnalyticsDB(t)
	engine := newGlobalGuideTestEngine()

	hubRequest := httptest.NewRequest(http.MethodGet, "/guides", nil)
	hubRequest.Host = globalGuideTestHost
	hubRequest.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh)")
	hubRequest.Header.Set("Referer", "https://news.ycombinator.com/item?id=99")
	hub := httptest.NewRecorder()
	engine.ServeHTTP(hub, hubRequest)
	require.Equal(t, http.StatusOK, hub.Code)
	require.Equal(t, "private, no-store, max-age=0", hub.Header().Get("Cache-Control"))

	hubVisitor := cookieValue(t, hub, "beefapi_visitor_id")
	require.NotEmpty(t, hubVisitor)
	require.Equal(t, "news.ycombinator.com", cookieValue(t, hub, "beefapi_source"))
	require.Empty(t, cookieValue(t, hub, "beefapi_answer_slug"), "the hub is not a specific answer")

	var hubViews []model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_type = ?", model.AnalyticsEventPageView).Find(&hubViews).Error)
	require.Len(t, hubViews, 1)
	require.Equal(t, "public_discovery:guides", hubViews[0].EventKey)
	require.Equal(t, "global", hubViews[0].Market)
	require.Equal(t, "news.ycombinator.com", hubViews[0].Source)
	require.Equal(t, "/guides", hubViews[0].Path)

	detailRequest := httptest.NewRequest(http.MethodGet, "/guides/claude-code-setup", nil)
	detailRequest.Host = globalGuideTestHost
	detailRequest.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh)")
	for _, cookie := range hub.Result().Cookies() {
		detailRequest.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	detail := httptest.NewRecorder()
	engine.ServeHTTP(detail, detailRequest)
	require.Equal(t, http.StatusOK, detail.Code)

	require.Equal(t, hubVisitor, cookieValue(t, detail, "beefapi_visitor_id"), "the same visitor continues")
	require.Equal(t, "news.ycombinator.com", cookieValue(t, detail, "beefapi_source"), "the source survives the click")
	require.Equal(t, "claude-code-setup", cookieValue(t, detail, "beefapi_answer_slug"))

	const userID = 910002
	registration, _ := gin.CreateTestContext(httptest.NewRecorder())
	registration.Request = httptest.NewRequest(http.MethodPost, "/api/user/register", nil)
	registration.Request.Host = globalGuideTestHost
	for _, cookie := range detail.Result().Cookies() {
		registration.Request.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	controller.RecordAnalyticsRegistration(registration, userID)

	var attribution model.AnalyticsUserAttribution
	require.NoError(t, model.DB.Where("user_id = ?", userID).First(&attribution).Error)
	require.Equal(t, "news.ycombinator.com", attribution.FirstSource)
	require.Equal(t, "claude-code-setup", attribution.FirstAnswerSlug)
	require.Equal(t, hubVisitor, attribution.VisitorID)
	require.Equal(t, "global", attribution.SignupMarket)
}

// TestGlobalGuideGenericMachineClientsAreNotHumanTraffic covers the requests the
// named agent list does not recognise. A plain curl or an empty user agent must
// not mint visitor cookies or a human page view, and must not be recorded as a
// named AI source.
func TestGlobalGuideGenericMachineClientsAreNotHumanTraffic(t *testing.T) {
	setupGlobalGuideAnalyticsDB(t)
	engine := newGlobalGuideTestEngine()

	for name, userAgent := range map[string]string{
		"curl":       "curl/8.4.0",
		"empty":      "",
		"wget":       "Wget/1.21.4",
		"genericbot": "SomeCompanyBot/2.1 (+http://example.invalid/bot)",
		"python":     "python-requests/2.31.0",
	} {
		response := getGlobalGuide(engine, globalGuideTestHost, "/guides/verify-api-cost", map[string]string{"User-Agent": userAgent})
		require.Equal(t, http.StatusOK, response.Code, name)
		require.Empty(t, cookieValue(t, response, "beefapi_visitor_id"), name+": must not mint a visitor")
		require.Empty(t, cookieValue(t, response, "beefapi_answer_slug"), name+": must not claim an answer")
	}

	var pageViews int64
	require.NoError(t, model.DB.Model(&model.AnalyticsEvent{}).Where("event_type = ?", model.AnalyticsEventPageView).Count(&pageViews).Error)
	require.Zero(t, pageViews, "machine clients must not create a human page view")

	var agentEvents []model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_type = ?", model.AnalyticsEventAgentFetch).Order("id").Find(&agentEvents).Error)
	require.Len(t, agentEvents, 5)
	for _, event := range agentEvents {
		require.Equal(t, "generic-machine-client", event.Source, "unnamed automation must not be recorded as an AI source")
		require.Empty(t, event.VisitorID)
		require.Equal(t, 0, event.UserID)
		require.NotContains(t, event.Source, "GPTBot")
	}
}

// TestGlobalGuideNamedAgentKeepsItsOwnLabel keeps the named-agent branch intact:
// a recognised crawler keeps its name but is still an unverified claim.
func TestGlobalGuideNamedAgentKeepsItsOwnLabel(t *testing.T) {
	setupGlobalGuideAnalyticsDB(t)
	engine := newGlobalGuideTestEngine()

	response := getGlobalGuide(engine, globalGuideTestHost, "/guides/verify-api-cost", map[string]string{
		"User-Agent": "Mozilla/5.0 (compatible; GPTBot/1.0; +https://openai.com/gptbot)",
	})
	require.Equal(t, http.StatusOK, response.Code)
	require.Empty(t, cookieValue(t, response, "beefapi_visitor_id"))

	var events []model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_type = ?", model.AnalyticsEventAgentFetch).Find(&events).Error)
	require.Len(t, events, 1)
	require.Equal(t, "GPTBot", events[0].Source)
	require.Contains(t, events[0].MetadataText, `"verified_agent":false`)
	require.Contains(t, events[0].MetadataText, `"agent_kind":"named"`)
}

func TestGlobalGuideInlineRendererEscapesAndRejectsUnsafeHrefs(t *testing.T) {
	for _, unsafe := range []string{
		"javascript:alert(1)",
		"//evil.example/x",
		`/\evil.example`,
		"/console?utm_source=guides",
		"/console#frag",
		"http://insecure.example/x",
		"data:text/html,<script>",
		"/docs\"><script>alert(1)</script>",
	} {
		require.False(t, isSafeGlobalGuideHref(unsafe), unsafe)
		rendered := renderGlobalGuideInline("[[label|" + unsafe + "]]")
		require.NotContains(t, rendered, "<a ", unsafe)
		require.NotContains(t, rendered, "href=", unsafe)
	}
	for _, safe := range []string{"/docs/api", "/guides", "/pricing.usd.json", "https://openrouter.ai/docs/quickstart"} {
		require.True(t, isSafeGlobalGuideHref(safe), safe)
	}

	// Ordinary text and inline code are escaped, and malformed markup stays
	// literal instead of becoming a link.
	require.Equal(t, "&lt;script&gt;alert(1)&lt;/script&gt;", renderGlobalGuideInline("<script>alert(1)</script>"))
	require.Contains(t, renderGlobalGuideInline("`a<b>&c`"), "<code>a&lt;b&gt;&amp;c</code>")
	require.Equal(t, "[[unterminated", renderGlobalGuideInline("[[unterminated"))
	require.Equal(t, "`unterminated", renderGlobalGuideInline("`unterminated"))
	require.Equal(t, "[[|/docs]]", renderGlobalGuideInline("[[|/docs]]"))
	require.Contains(t, renderGlobalGuideInline("[[Docs|/docs/api]]"), `<a href="/docs/api">Docs</a>`)
	require.Contains(t, renderGlobalGuideInline("[[Docs|https://example.com/x]]"), `rel="noopener noreferrer"`)
}

// TestGlobalGuideCatalogInlineHrefsStayInternalAndParameterFree stops a future
// edit from shipping a link that overwrites the real acquisition source.
func TestGlobalGuideCatalogInlineHrefsStayInternalAndParameterFree(t *testing.T) {
	pattern := regexp.MustCompile(`\[\[[^\]]*\|([^\]]*)\]\]`)
	checked := 0
	for _, page := range globalGuides.Pages {
		texts := []string{page.Lede}
		for _, block := range page.Blocks {
			texts = append(texts, block.Text)
			texts = append(texts, block.Items...)
		}
		for _, faq := range page.FAQs {
			texts = append(texts, faq.Answer)
		}
		for _, text := range texts {
			for _, match := range pattern.FindAllStringSubmatch(text, -1) {
				href := strings.TrimSpace(match[1])
				checked++
				require.True(t, isSafeGlobalGuideHref(href), "%s ships an unsafe inline href %q", page.Slug, href)
			}
		}
	}
	require.Greater(t, checked, 20, "the catalog should exercise inline links")
}
