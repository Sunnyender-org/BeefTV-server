package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestPublicHomeCanonicalHTMLIsCompleteAndMachineReadable(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	snapshot := publicPricingSnapshotBuilder(testPublicAnswerTime())
	body, err := renderPublicHomeHTML(snapshot)
	if err != nil {
		t.Fatalf("render public home HTML: %v", err)
	}
	assertAgentReadableHTML(t, "home", body, "https://example.test/")
	for _, expected := range []string{"pricing-test-v1", "USD/CNY", "claude-fable-5-price", "/pricing.json", "/openapi.json"} {
		if !strings.Contains(string(body), expected) {
			t.Fatalf("public home HTML missing %q", expected)
		}
	}
	assertNoRetiredAnswerIndex(t, "public home HTML", string(body))
	if dynamicSlug := publicModelPriceStableSlug("gpt-5.4-mini"); strings.Contains(string(body), dynamicSlug) {
		t.Fatalf("public home HTML included dynamic model page %q in the curated answer section", dynamicSlug)
	}
}

func TestPublicPricingCanonicalHTMLUsesCurrentCNYAndUSDPrices(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	snapshot := publicPricingSnapshotBuilder(testPublicAnswerTime())
	body, err := renderPublicPricingHTML(snapshot)
	if err != nil {
		t.Fatalf("render public pricing HTML: %v", err)
	}
	assertAgentReadableHTML(t, "pricing", body, "https://example.test/pricing")
	for _, expected := range []string{
		"claude-fable-5",
		"/docs/onboarding/" + publicModelPriceStableSlug("gpt-5.4-mini"),
		"¥22.5000",
		"$3.0000",
		"¥112.5000",
		"$15.0000",
		"pricing-test-v1",
		"每 100 万 token",
		"/pricing.json",
	} {
		if !strings.Contains(string(body), expected) {
			t.Fatalf("public pricing HTML missing %q", expected)
		}
	}
	assertNoRetiredAnswerIndex(t, "public pricing HTML", string(body))
}

func TestPublicPricingCanonicalHTMLEscapesScriptClosingModelNames(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	snapshot := publicPricingSnapshotBuilder(testPublicAnswerTime())
	snapshot.Models[0].ModelName = `</script><script>alert("x")</script>`
	body, err := renderPublicPricingHTML(snapshot)
	if err != nil {
		t.Fatalf("render public pricing HTML: %v", err)
	}
	if strings.Contains(string(body), `</script><script>`) {
		t.Fatal("public pricing HTML allowed a model name to close the JSON-LD script")
	}
	assertAgentReadableHTML(t, "pricing-script-escaping", body, "https://example.test/pricing")
}

func TestPublicPricingHTMLRowsCapsHTMLWithoutHidingTotal(t *testing.T) {
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	snapshot := publicPricingSnapshotBuilder(testPublicAnswerTime())
	secondEstimate := snapshot.Models[0].PriceEstimates[0]
	secondEstimate.Group = "claude aws"
	secondEstimate.GroupLabel = "Claude AWS"
	snapshot.Models[0].PriceEstimates = append(snapshot.Models[0].PriceEstimates, secondEstimate)

	rows, total := publicPricingHTMLRows(snapshot, 1)
	if total != 3 {
		t.Fatalf("total pricing rows = %d, want 3", total)
	}
	if len(rows) != 1 {
		t.Fatalf("rendered pricing rows = %d, want 1", len(rows))
	}
}

func TestServePublicSiteCanonicalHTMLUsesSafeHeadersAndSupportsHead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	engine := gin.New()
	engine.GET("/", ServePublicHomeCanonicalHTML)
	engine.HEAD("/", ServePublicHomeCanonicalHTML)
	engine.GET("/pricing", ServePublicPricingCanonicalHTML)
	engine.HEAD("/pricing", ServePublicPricingCanonicalHTML)

	tests := []struct {
		path      string
		canonical string
		h1        string
	}{
		{path: "/", canonical: "https://example.test/", h1: "BeefAPI：不用先配置 API"},
		{path: "/pricing", canonical: "https://example.test/pricing", h1: "BeefAPI 实时公开价格"},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			getRecorder := httptest.NewRecorder()
			getRequest := httptest.NewRequest(http.MethodGet, test.path, nil)
			getRequest.Header.Set("User-Agent", "GEORankBot/1.0")
			getRequest.Header.Set("X-BeefAPI-GEO-Smoke", "1")
			engine.ServeHTTP(getRecorder, getRequest)

			if getRecorder.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d", test.path, getRecorder.Code)
			}
			if got := getRecorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
				t.Fatalf("GET %s content type = %q", test.path, got)
			}
			if got := getRecorder.Header().Get("Cache-Control"); got != "private, no-store" {
				t.Fatalf("GET %s cache control = %q", test.path, got)
			}
			if got := getRecorder.Header().Get("Content-Signal"); got != "search=yes, ai-input=yes, ai-train=no" {
				t.Fatalf("GET %s content signal = %q", test.path, got)
			}
			vary := strings.Join(getRecorder.Header().Values("Vary"), ",")
			if !strings.Contains(vary, "Accept") || !strings.Contains(vary, "User-Agent") {
				t.Fatalf("GET %s Vary = %q", test.path, vary)
			}
			if !strings.Contains(getRecorder.Header().Get("Link"), "<"+test.canonical+">; rel=\"canonical\"") {
				t.Fatalf("GET %s canonical Link = %q", test.path, getRecorder.Header().Get("Link"))
			}
			if !strings.Contains(getRecorder.Body.String(), test.h1) {
				t.Fatalf("GET %s body missing %q", test.path, test.h1)
			}

			headRecorder := httptest.NewRecorder()
			headRequest := httptest.NewRequest(http.MethodHead, test.path, nil)
			headRequest.Header.Set("User-Agent", "OAI-SearchBot/1.0")
			engine.ServeHTTP(headRecorder, headRequest)
			if headRecorder.Code != http.StatusOK || headRecorder.Body.Len() != 0 {
				t.Fatalf("HEAD %s response = status %d, body %d bytes", test.path, headRecorder.Code, headRecorder.Body.Len())
			}
		})
	}
}
