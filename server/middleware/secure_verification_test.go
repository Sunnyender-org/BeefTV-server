package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newSecureVerificationTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)

	router := gin.New()
	router.Use(sessions.Sessions("secure-verification-test", cookie.NewStore([]byte("secure-verification-test-secret"))))

	router.GET("/api/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	router.GET("/seed-secure-verification", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set(SecureVerificationSessionKey, time.Now().Unix())
		if err := session.Save(); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.Status(http.StatusNoContent)
	})

	sensitive := router.Group("/admin")
	sensitive.Use(func(c *gin.Context) {
		c.Set("id", 1001)
		c.Next()
	})
	sensitive.POST("/sensitive-write", SecureVerificationRequired(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	return router
}

func TestSecureVerificationRequiredBlocksSensitiveWriteWithoutSession(t *testing.T) {
	router := newSecureVerificationTestRouter()

	req := httptest.NewRequest(http.MethodPost, "/admin/sensitive-write", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	require.Equal(t, http.StatusForbidden, recorder.Code)
	require.Contains(t, recorder.Body.String(), "VERIFICATION_REQUIRED")
}

func TestSecureVerificationRequiredAllowsSensitiveWriteWithFreshSession(t *testing.T) {
	router := newSecureVerificationTestRouter()

	seedReq := httptest.NewRequest(http.MethodGet, "/seed-secure-verification", nil)
	seedRecorder := httptest.NewRecorder()
	router.ServeHTTP(seedRecorder, seedReq)
	require.Equal(t, http.StatusNoContent, seedRecorder.Code)

	req := httptest.NewRequest(http.MethodPost, "/admin/sensitive-write", nil)
	for _, sessionCookie := range seedRecorder.Result().Cookies() {
		req.AddCookie(sessionCookie)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	require.Equal(t, http.StatusOK, recorder.Code)
}

func TestStatusReadRouteDoesNotRequireSecureVerification(t *testing.T) {
	router := newSecureVerificationTestRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Body.String(), `"success":true`)
}
