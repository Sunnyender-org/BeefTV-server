package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/gin-gonic/gin"
)

func TestDetectLanguageExplicitHeaderOverridesHostNotAcceptLanguage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	i18n.SetSiteLangResolver(func(host string) string {
		if host == "beeftv.ai" {
			return i18n.LangEn
		}
		return i18n.LangZhCN
	})
	t.Cleanup(func() { i18n.SetSiteLangResolver(nil) })

	// Generic Accept-Language stays below Host pin
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/status", nil)
	c1.Request.Host = "beeftv.cn"
	c1.Request.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if got := detectLanguage(c1); got != i18n.LangZhCN {
		t.Fatalf("generic Accept-Language on beeftv.cn = %q, want %q", got, i18n.LangZhCN)
	}

	// Explicit X-BeefTV-Locale overrides Host pin
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/status", nil)
	c2.Request.Host = "beeftv.cn"
	c2.Request.Header.Set(i18n.ExplicitLocaleHeader, "en")
	if got := detectLanguage(c2); got != i18n.LangEn {
		t.Fatalf("X-BeefTV-Locale: en on beeftv.cn = %q, want %q", got, i18n.LangEn)
	}

	// Malformed X-BeefTV-Locale falls back to Host pin
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	c3.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.ai/api/status", nil)
	c3.Request.Host = "beeftv.ai"
	c3.Request.Header.Set(i18n.ExplicitLocaleHeader, "zh-fr")
	if got := detectLanguage(c3); got != i18n.LangEn {
		t.Fatalf("malformed X-BeefTV-Locale on beeftv.ai = %q, want %q", got, i18n.LangEn)
	}
}
