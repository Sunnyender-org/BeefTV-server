package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVideoReferenceUploadRateLimitPerUserAndToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := common.RedisEnabled
	t.Cleanup(func() { common.RedisEnabled = old })
	common.RedisEnabled = false
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if id, err := strconv.Atoi(c.GetHeader("Test-User")); err == nil && id > 0 {
			c.Set("id", id)
		}
		if tokenID, err := strconv.Atoi(c.GetHeader("Test-Token")); err == nil && tokenID > 0 {
			c.Set("token_id", tokenID)
		}
	})
	r.POST("/upload", VideoReferenceUploadRateLimit(), func(c *gin.Context) { c.Status(http.StatusOK) })

	call := func(userID, tokenID int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/upload", nil)
		req.Header.Set("Test-User", strconv.Itoa(userID))
		req.Header.Set("Test-Token", strconv.Itoa(tokenID))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	user := int(time.Now().UnixNano()%1000000000) + 30000
	token := user + 1
	otherUser := user + 2
	otherToken := token + 2
	for i := 0; i < 120; i++ {
		require.Equal(t, http.StatusOK, call(user, token).Code)
	}
	limited := call(user, token)
	require.Equal(t, http.StatusTooManyRequests, limited.Code)
	require.Equal(t, "video-reference-upload", limited.Header().Get("X-RateLimit-Policy"))
	require.Equal(t, http.StatusTooManyRequests, call(user, otherToken).Code)
	require.Equal(t, http.StatusOK, call(otherUser, otherToken).Code)
	require.Equal(t, http.StatusUnauthorized, call(0, token).Code)
	require.Equal(t, http.StatusUnauthorized, call(user, 0).Code)
}
