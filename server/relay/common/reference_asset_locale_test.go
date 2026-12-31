package common

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/gin-gonic/gin"
)

func TestReferenceAssetUsesChineseHonorsExplicitLocaleHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	i18n.SetSiteLangResolver(func(host string) string {
		if host == "beeftv.ai" {
			return i18n.LangEn
		}
		return i18n.LangZhCN
	})
	t.Cleanup(func() { i18n.SetSiteLangResolver(nil) })

	// Domestic host + explicit en header => English
	wEN := httptest.NewRecorder()
	cEN, _ := gin.CreateTestContext(wEN)
	cEN.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", nil)
	cEN.Request.Host = "beeftv.cn"
	cEN.Request.Header.Set(i18n.ExplicitLocaleHeader, "en")
	if ReferenceAssetUsesChinese(cEN, &RelayInfo{WalletMarket: "enterprise"}) {
		t.Fatal("expected English for beeftv.cn with X-BeefTV-Locale: en")
	}

	// Global host + explicit zh-CN header => Chinese
	wZH := httptest.NewRecorder()
	cZH, _ := gin.CreateTestContext(wZH)
	cZH.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.ai/v1/images/generations", nil)
	cZH.Request.Host = "beeftv.ai"
	cZH.Request.Header.Set(i18n.ExplicitLocaleHeader, "zh-CN")
	if !ReferenceAssetUsesChinese(cZH, &RelayInfo{WalletMarket: "global"}) {
		t.Fatal("expected Chinese for beeftv.ai with X-BeefTV-Locale: zh-CN")
	}

	// Nil gin context (sync image task) falls back to info.RequestHeaders
	if ReferenceAssetUsesChinese(nil, &RelayInfo{
		WalletMarket:   "enterprise",
		RequestHeaders: map[string]string{"x-beeftv-locale": "en-US"},
	}) {
		t.Fatal("expected English when c==nil and RequestHeaders carries X-BeefTV-Locale: en-US")
	}
	if !ReferenceAssetUsesChinese(nil, &RelayInfo{
		WalletMarket:   "global",
		RequestHeaders: map[string]string{"X-BeefTV-Locale": "zh-CN"},
	}) {
		t.Fatal("expected Chinese when c==nil and RequestHeaders carries X-BeefTV-Locale: zh-CN")
	}
}
