package i18n

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExplicitLocaleHeaderPriorityOverHostDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prevResolver := siteLangResolverFunc
	SetSiteLangResolver(func(host string) string {
		if host == "beeftv.cn" {
			return LangZhCN
		}
		if host == "beeftv.ai" {
			return LangEn
		}
		return ""
	})
	t.Cleanup(func() { SetSiteLangResolver(prevResolver) })

	makeCtx := func(host, explicitLocale, acceptLang string) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "https://"+host+"/v1/media/tasks/test", nil)
		req.Host = host
		if explicitLocale != "" {
			req.Header.Set(ExplicitLocaleHeader, explicitLocale)
		}
		if acceptLang != "" {
			req.Header.Set("Accept-Language", acceptLang)
		}
		c.Request = req
		return c
	}

	// Domestic host with generic browser Accept-Language: en-US still defaults to zh-CN.
	require.Equal(t, LangZhCN, GetLangFromContext(makeCtx("beeftv.cn", "", "en-US,en;q=0.9")))
	// Global host with generic browser Accept-Language: zh-CN still defaults to en.
	require.Equal(t, LangEn, GetLangFromContext(makeCtx("beeftv.ai", "", "zh-CN,zh;q=0.9")))

	// Explicit X-BeefTV-Locale from BeefTV desktop/web UI overrides host default cleanly.
	require.Equal(t, LangEn, GetLangFromContext(makeCtx("beeftv.cn", "en", "")))
	require.Equal(t, LangEn, GetLangFromContext(makeCtx("beeftv.cn", "en-US", "")))
	require.Equal(t, LangZhCN, GetLangFromContext(makeCtx("beeftv.ai", "zh-CN", "")))
	require.Equal(t, LangZhCN, GetLangFromContext(makeCtx("beeftv.ai", "zh", "")))
	require.Equal(t, LangZhTW, GetLangFromContext(makeCtx("beeftv.ai", "zh-TW", "")))

	// Invalid / unsupported / malformed X-BeefTV-Locale values are ignored and fall back to host default.
	require.Equal(t, LangZhCN, GetLangFromContext(makeCtx("beeftv.cn", "fr-FR", "")))
	require.Equal(t, LangZhCN, GetLangFromContext(makeCtx("beeftv.cn", "invalid", "")))
	require.Equal(t, LangEn, GetLangFromContext(makeCtx("beeftv.ai", "de", "")))
	require.Equal(t, LangEn, GetLangFromContext(makeCtx("beeftv.ai", "zh-", "")))
	require.Equal(t, LangZhCN, GetLangFromContext(makeCtx("beeftv.cn", "en-", "")))
	require.Equal(t, LangEn, GetLangFromContext(makeCtx("beeftv.ai", "zh-fr", "")))
	require.Equal(t, LangZhTW, GetLangFromContext(makeCtx("beeftv.ai", "zh-hk-hant", "")))

	// Pinned internal context still takes highest precedence over explicit header.
	pinned := makeCtx("beeftv.cn", "en", "")
	PinLang(pinned, LangZhCN)
	require.Equal(t, LangZhCN, GetLangFromContext(pinned))
}
