package service

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/i18n"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The visible moderation warning is read by the person who sent the request, so
// the brand in it follows the entry site. BeefAPI must keep its own name.
func TestVisibleModerationWarningUsesEntrySiteBrand(t *testing.T) {
	i18n.SetSiteLangResolver(SiteLocaleForHost)

	flagged := []openAIModerationResult{{Flagged: true, Categories: map[string]bool{"violence": true}}}

	beefTVContext := func() *gin.Context {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
		ctx.Request.Host = "beeftv.app"
		ctx.Set("site_brand", "beeftv")
		return ctx
	}
	defaultContext := func() *gin.Context {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
		ctx.Request.Host = "beefapi.com"
		return ctx
	}

	beefTVWarning := moderationFlaggedVisibleWarning(beefTVContext(), nil, flagged)
	require.Contains(t, beefTVWarning, "【BeefTV 风控提醒】")
	require.NotContains(t, beefTVWarning, "BeefAPI")

	defaultWarning := moderationFlaggedVisibleWarning(defaultContext(), nil, flagged)
	require.Contains(t, defaultWarning, "【BeefAPI 风控提醒】")
}
