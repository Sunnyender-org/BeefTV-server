package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCreateVideoReferenceUploadRequiresTokenAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, rec := newAuthenticatedContext(t, http.MethodPost, "/v1/video-references/uploads", map[string]any{
		"kind": "image", "bytes": 12, "sha256": strings.Repeat("ab", 32), "mime": "image/png",
	}, 8)
	CreateVideoReferenceUpload(c)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), "请使用有效的 API 密钥")
}

func TestCompleteVideoReferenceUploadRequiresTokenAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, rec := newAuthenticatedContext(t, http.MethodPost, "/v1/video-references/uploads/complete", map[string]any{
		"ticket": "x",
	}, 8)
	CompleteVideoReferenceUpload(c)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestVideoReferenceResumeAndAbortRequireTokenAuth(t *testing.T) {
	for _, handler := range []func(*gin.Context){ResumeVideoReferenceUpload, AbortVideoReferenceUpload} {
		c, rec := newAuthenticatedContext(t, http.MethodPost, "/v1/video-references/uploads/resume", map[string]any{"ticket": "x"}, 8)
		handler(c)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
		c, rec = newAuthenticatedContext(t, http.MethodPost, "/v1/video-references/uploads/resume", map[string]any{"ticket": "x"}, 8)
		c.Set("token_id", 9)
		handler(c)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	}
}

func TestCreateVideoReferenceUploadRejectsMalformedJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video-references/uploads", strings.NewReader("{"))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("id", 8)
	ctx.Set("token_id", 9)
	CreateVideoReferenceUpload(ctx)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "请检查文件类型、大小和校验后再上传")
}

func TestCreateVideoReferenceUploadUnavailableWithoutStore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(nil))
	c, rec := newAuthenticatedContext(t, http.MethodPost, "/v1/video-references/uploads", map[string]any{
		"kind": "image", "bytes": 12, "sha256": strings.Repeat("ab", 32), "mime": "image/png",
	}, 8)
	c.Set("token_id", 9)
	CreateVideoReferenceUpload(c)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var body map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &body))
	errObj, _ := body["error"].(map[string]any)
	require.Equal(t, "暂时无法接收文件，请稍后重试", errObj["message"])
	require.Equal(t, "video_reference_upload_unavailable", errObj["type"])
	require.NotContains(t, rec.Body.String(), "R2")
}

func TestCreateVideoReferenceUploadDropsUnknownJSONFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(nil))
	c, rec := newAuthenticatedContext(t, http.MethodPost, "/v1/video-references/uploads", map[string]any{
		"kind": "image", "bytes": 12, "sha256": strings.Repeat("ab", 32), "mime": "image/png",
		"url": "https://evil.example",
	}, 8)
	c.Set("token_id", 9)
	CreateVideoReferenceUpload(c)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.NotContains(t, rec.Body.String(), "evil.example")
}
