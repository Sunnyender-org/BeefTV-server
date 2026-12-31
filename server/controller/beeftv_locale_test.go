package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func TestBeefTVSiteMsgHonorsExplicitLocaleWithoutChangingMarket(t *testing.T) {
	gin.SetMode(gin.TestMode)

	wEN := httptest.NewRecorder()
	cEN, _ := gin.CreateTestContext(wEN)
	cEN.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/beeftv/team", nil)
	cEN.Request.Header.Set(i18n.ExplicitLocaleHeader, "en")
	cEN.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketEnterprise, Brand: "beeftv"})
	if !isBeefTVEnglishCopy(cEN) {
		t.Fatal("expected English copy for enterprise site with X-BeefTV-Locale: en")
	}
	if isBeefTVEnglishSite(cEN) {
		t.Fatal("market/currency helper must remain enterprise (CNY) even when UI locale is en")
	}
	if got := beefTVSiteMsg(cEN, "中文提示", "English copy"); got != "English copy" {
		t.Fatalf("beefTVSiteMsg = %q, want English copy", got)
	}

	wZH := httptest.NewRecorder()
	cZH, _ := gin.CreateTestContext(wZH)
	cZH.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.ai/api/beeftv/team", nil)
	cZH.Request.Header.Set(i18n.ExplicitLocaleHeader, "zh-CN")
	cZH.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketGlobal, Brand: "beeftv"})
	if isBeefTVEnglishCopy(cZH) {
		t.Fatal("expected Chinese copy for global site with X-BeefTV-Locale: zh-CN")
	}
	if !isBeefTVEnglishSite(cZH) {
		t.Fatal("market/currency helper must remain global (USD) even when UI locale is zh-CN")
	}
	if got := beefTVSiteMsg(cZH, "中文提示", "English copy"); got != "中文提示" {
		t.Fatalf("beefTVSiteMsg = %q, want 中文提示", got)
	}
}
