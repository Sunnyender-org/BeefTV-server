package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestEnterpriseVideoReferenceRoutesKeepTokenAuth(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	gin.SetMode(gin.TestMode)
	for _, enabled := range []string{"false", "true"} {
		t.Setenv("ENTERPRISE_RELAY_ENABLED", enabled)
		engine := gin.New()
		engine.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
		SetVideoRouter(engine)
		for _, path := range []string{
			"/v1/video-references/uploads",
			"/v1/video-references/uploads/complete",
			"/v1/video-references/uploads/resume",
			"/v1/video-references/uploads/abort",
		} {
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "https://enterprise.beefapi.com"+path, nil))
			want := http.StatusServiceUnavailable
			if enabled == "true" {
				want = http.StatusUnauthorized
			}
			require.Equal(t, want, rec.Code, enabled+" "+path)
		}
	}
}

func TestVideoLifecycleRoutesRegisteredWithoutDistribute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)
	var list, del, fetch bool
	for _, route := range engine.Routes() {
		switch {
		case route.Method == http.MethodGet && route.Path == "/v1/videos":
			list = true
			require.Contains(t, route.Handler, "ListVideos")
		case route.Method == http.MethodDelete && route.Path == "/v1/videos/:task_id":
			del = true
			require.Contains(t, route.Handler, "DeleteVideo")
		case route.Method == http.MethodGet && route.Path == "/v1/videos/:task_id":
			fetch = true
		}
	}
	require.True(t, list)
	require.True(t, del)
	require.True(t, fetch, "existing GET by id must remain")
}

func TestVideoReferenceUploadRoutesRegisteredWithoutDistribute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)
	var create, complete, resume, abort bool
	for _, route := range engine.Routes() {
		switch {
		case route.Method == http.MethodPost && route.Path == "/v1/video-references/uploads":
			create = true
			require.Contains(t, route.Handler, "CreateVideoReferenceUpload")
		case route.Method == http.MethodPost && route.Path == "/v1/video-references/uploads/complete":
			complete = true
			require.Contains(t, route.Handler, "CompleteVideoReferenceUpload")
		case route.Method == http.MethodPost && route.Path == "/v1/video-references/uploads/resume":
			resume = true
		case route.Method == http.MethodPost && route.Path == "/v1/video-references/uploads/abort":
			abort = true
		}
	}
	require.True(t, create)
	require.True(t, complete)
	require.True(t, resume)
	require.True(t, abort)
}
