package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMediaReferenceUploadEligibility(t *testing.T) {
	gin.SetMode(gin.TestMode)

	run := func(setup func(*gin.Context)) *httptest.ResponseRecorder {
		r := gin.New()
		r.POST("/v1/media/uploads", func(c *gin.Context) {
			if setup != nil {
				setup(c)
			}
			c.Next()
		}, MediaReferenceUploadEligibility(), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/media/uploads", nil)
		r.ServeHTTP(rec, req)
		return rec
	}

	t.Run("missing auth returns 401", func(t *testing.T) {
		rec := run(nil)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("zero balance returns 402 insufficient_user_quota", func(t *testing.T) {
		rec := run(func(c *gin.Context) {
			c.Set("id", 10)
			c.Set("token_id", 20)
			c.Set("role", common.RoleCommonUser)
			common.SetContextKey(c, constant.ContextKeyUserQuota, 0)
		})
		require.Equal(t, http.StatusPaymentRequired, rec.Code)
		require.Contains(t, rec.Body.String(), "insufficient_user_quota")
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	})

	t.Run("negative balance returns 402", func(t *testing.T) {
		rec := run(func(c *gin.Context) {
			c.Set("id", 10)
			c.Set("token_id", 20)
			c.Set("role", common.RoleCommonUser)
			common.SetContextKey(c, constant.ContextKeyUserQuota, -5)
		})
		require.Equal(t, http.StatusPaymentRequired, rec.Code)
	})

	t.Run("positive balance passes", func(t *testing.T) {
		rec := run(func(c *gin.Context) {
			c.Set("id", 10)
			c.Set("token_id", 20)
			c.Set("role", common.RoleCommonUser)
			common.SetContextKey(c, constant.ContextKeyUserQuota, 1)
		})
		require.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("admin bypasses zero balance", func(t *testing.T) {
		rec := run(func(c *gin.Context) {
			c.Set("id", 1)
			c.Set("token_id", 2)
			c.Set("role", common.RoleAdminUser)
			common.SetContextKey(c, constant.ContextKeyUserQuota, 0)
		})
		require.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("localizes error messages by site language", func(t *testing.T) {
		i18n.SetSiteLangResolver(service.SiteLocaleForHost)
		t.Cleanup(func() {
			i18n.SetSiteLangResolver(nil)
		})
		runHost := func(host string, teamID int) *httptest.ResponseRecorder {
			r := gin.New()
			r.POST("/v1/media/uploads", func(c *gin.Context) {
				c.Set("id", 10)
				c.Set("token_id", 20)
				c.Set("role", common.RoleCommonUser)
				common.SetContextKey(c, constant.ContextKeyUserQuota, 0)
				if teamID > 0 {
					common.SetContextKey(c, constant.ContextKeyTeamId, teamID)
				}
				c.Next()
			}, MediaReferenceUploadEligibility(), func(c *gin.Context) {
				c.JSON(http.StatusOK, gin.H{"ok": true})
			})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/media/uploads", nil)
			req.Host = host
			r.ServeHTTP(rec, req)
			return rec
		}
		enPersonal := runHost("api.beeftv.ai", 0)
		require.Equal(t, http.StatusPaymentRequired, enPersonal.Code)
		require.Contains(t, enPersonal.Body.String(), "Insufficient account balance")
		enTeam := runHost("api.beeftv.ai", 5)
		require.Contains(t, enTeam.Body.String(), "Team shared balance is insufficient")
		zhPersonal := runHost("beeftv.cn", 0)
		require.Contains(t, zhPersonal.Body.String(), "账户余额不足")
	})
}

func TestEnterpriseLocalRouteAllowsPrivateRefRejectHandler(t *testing.T) {
	require.True(t, enterpriseHTTPRelayRoute(http.MethodGet, "/v1/media/refs/abc.k1.sig"))
	require.True(t, enterpriseHTTPRelayRoute(http.MethodHead, "/v1/media/refs/abc.k1.sig"))
	require.False(t, enterpriseHTTPRelayRoute(http.MethodPost, "/v1/media/refs/abc.k1.sig"))
	require.False(t, enterpriseHTTPRelayRoute(http.MethodDelete, "/v1/media/refs/abc.k1.sig"))
}

func TestResolvePrivateMediaReferencesInRequestEdgeCases(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("fast path preserves ordinary JSON body", func(t *testing.T) {
		payload := `{"model":"seedream","image":["https://cdn.example.com/a.png"]}`
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewBufferString(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 42)
		defer common.CleanupBodyStorage(c)

		require.True(t, resolvePrivateMediaReferencesInRequest(c))
		got, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		require.Equal(t, payload, string(got))
	})

	t.Run("audio transcription multipart route skips body buffering", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", bytes.NewBufferString("binary-audio"))
		c.Set("id", 42)
		require.True(t, resolvePrivateMediaReferencesInRequest(c))
		_, cached := c.Get(common.KeyBodyStorage)
		require.False(t, cached)
	})

	t.Run("oversized body returns HTTP 413 instead of swallowing error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewBuffer(bytes.Repeat([]byte("a"), 64)))
		c.Request.Body = http.MaxBytesReader(rec, c.Request.Body, 16)
		c.Set("id", 42)
		defer common.CleanupBodyStorage(c)

		require.False(t, resolvePrivateMediaReferencesInRequest(c))
		require.True(t, c.IsAborted())
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		require.Contains(t, rec.Body.String(), "request_body_too_large")
	})

	t.Run("invalid private ref aborts with 400 including JSON-escaped slashes", func(t *testing.T) {
		payload := []byte(`{"model":"seedream","image":["https:\/\/beeftv.cn\/v1\/media\/refs\/bad.k1.sig"]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 42)
		defer common.CleanupBodyStorage(c)

		require.False(t, resolvePrivateMediaReferencesInRequest(c))
		require.True(t, c.IsAborted())
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), "invalid_media_reference")
	})

	t.Run("invalid private ref on media task returns structured category envelope", func(t *testing.T) {
		payload, _ := json.Marshal(map[string]any{
			"model": "seedream",
			"image": []string{"https://beeftv.cn" + service.PrivateMediaReferencePathPrefix + "bad.k1.sig"},
		})
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 42)
		c.Set(service.MediaTaskRefContextKey, "mtask_test_1")
		defer common.CleanupBodyStorage(c)

		require.False(t, resolvePrivateMediaReferencesInRequest(c))
		require.True(t, c.IsAborted())
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), `"category"`)
		require.Contains(t, rec.Body.String(), "invalid_media_reference")
	})
}

func TestShouldCountReferenceUploadUsageActivity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	makeCtx := func(method, path string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(method, path, nil)
		return c
	}
	require.True(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/v1/media/tasks")))
	require.True(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/v1/images/edits")))
	require.True(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/v1/videos")))
	require.False(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodGet, "/v1/videos/123")))
	require.False(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/v1/media-upscale/estimate")))
	require.False(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/v1/messages/count_tokens")))
	require.False(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/suno/fetch")))
	require.False(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/mj/task/list-by-condition")))
	require.False(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/v1/embeddings")))
	require.False(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/v1/rerank")))
	require.False(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/v1/moderations")))
	require.False(t, shouldCountReferenceUploadUsageActivity(makeCtx(http.MethodPost, "/v1/responses/compact")))
}
