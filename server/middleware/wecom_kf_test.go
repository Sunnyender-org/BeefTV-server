package middleware

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWeComKFEnterpriseRoutes(t *testing.T) {
	// Non-beeftv enterprise brands must never expose BeefTV WeCom KF callback or support endpoints.
	for _, path := range []string{
		"/api/support/wechat/callback",
		"/api/support/wechat/messages",
		"/api/support/wechat/feedback",
		"/api/support/wechat/feedback/12/media",
		"/api/support/wechat/pending",
		"/api/support/wechat/reply",
		"/api/support/wechat/handoff",
	} {
		require.False(t, enterpriseWeComKFRoute("", "GET", path))
		require.False(t, enterpriseWeComKFRoute("", "POST", path))
		require.False(t, enterpriseWeComKFRoute("beefapi", "GET", path))
		require.False(t, enterpriseWeComKFRoute("beefapi", "POST", path))
	}

	// Dedicated beeftv brand admits exact method+path pairs only.
	require.True(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/callback"))
	require.True(t, enterpriseWeComKFRoute("beeftv", "POST", "/api/support/wechat/callback"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "DELETE", "/api/support/wechat/callback"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/callback/extra"))

	require.True(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/feedback"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "POST", "/api/support/wechat/feedback"))
	require.True(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/feedback/42/media"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "POST", "/api/support/wechat/feedback/42/media"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/feedback/0/media"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/feedback/abc/media"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/feedback/1/2/media"))

	require.True(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/pending"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "POST", "/api/support/wechat/pending"))
	require.True(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/messages"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "POST", "/api/support/wechat/messages"))

	require.True(t, enterpriseWeComKFRoute("beeftv", "POST", "/api/support/wechat/reply"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/reply"))
	require.True(t, enterpriseWeComKFRoute("beeftv", "POST", "/api/support/wechat/handoff"))
	require.False(t, enterpriseWeComKFRoute("beeftv", "GET", "/api/support/wechat/handoff"))
}
