package oauth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestGoogleRedirectURIUsesPublicOriginForBeefTVGlobal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		host string
		want string
	}{
		{"beeftv.ai", "https://beeftv.ai/oauth/google"},
		{"api.beeftv.ai", "https://beeftv.ai/oauth/google"},
		{"app.beeftv.ai", "https://beeftv.ai/oauth/google"},
		{"beeftv.cn", "https://beeftv.cn/oauth/google"},
		{"www.beeftv.cn", "https://beeftv.cn/oauth/google"},
	}
	for _, tc := range cases {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/api/oauth/google", nil)
		req.Host = tc.host
		c.Request = req
		if got := GoogleRedirectURI(c); got != tc.want {
			t.Fatalf("GoogleRedirectURI(%s) = %q, want %q", tc.host, got, tc.want)
		}
	}
}
