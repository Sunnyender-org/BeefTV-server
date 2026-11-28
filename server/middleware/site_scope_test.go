package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func siteScopeContext(host string) *gin.Context {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "http://"+host+"/v1/chat/completions", nil)
	ctx.Request.Host = host
	return ctx
}

func TestTokenSiteScopeHostMatrix(t *testing.T) {
	domestic := &model.Token{SiteScope: model.WalletMarketDomestic}
	global := &model.Token{SiteScope: model.WalletMarketGlobal}

	require.True(t, tokenSiteScopeMatchesRequest(siteScopeContext("beefapi.com"), domestic))
	require.False(t, tokenSiteScopeMatchesRequest(siteScopeContext("global.beefapi.com"), domestic))
	require.False(t, tokenSiteScopeMatchesRequest(siteScopeContext("beefapi.com"), global))
	require.True(t, tokenSiteScopeMatchesRequest(siteScopeContext("global.beefapi.com"), global))
}

// The mismatch message must speak the language of the site being hit and tell
// the caller which API base their key actually belongs to.
func TestKeySiteMismatchMessageFollowsRequestHost(t *testing.T) {
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)

	domesticKeyOnGlobal := keySiteMismatchMessage(siteScopeContext("global.beefapi.com"), &model.Token{SiteScope: model.WalletMarketDomestic})
	require.Contains(t, domesticKeyOnGlobal, "issued for beefapi.com")
	require.Contains(t, domesticKeyOnGlobal, "cannot be used on global.beefapi.com")
	require.Contains(t, domesticKeyOnGlobal, "https://beefapi.com/v1")

	globalKeyOnDomestic := keySiteMismatchMessage(siteScopeContext("beefapi.com"), &model.Token{SiteScope: model.WalletMarketGlobal})
	require.Contains(t, globalKeyOnDomestic, "签发自 global.beefapi.com")
	require.Contains(t, globalKeyOnDomestic, "不能在 beefapi.com 使用")
	require.Contains(t, globalKeyOnDomestic, "https://global.beefapi.com/v1")
}

func TestLegacyTokenDefaultsToDomesticScope(t *testing.T) {
	require.Equal(t, model.WalletMarketDomestic, (&model.Token{}).EffectiveSiteScope())
}
