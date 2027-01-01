package router

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestEnterpriseManagedMediaRoutesReachValidationAndTokenAuth(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	for _, enabled := range []string{"false", "true"} {
		t.Setenv("ENTERPRISE_RELAY_ENABLED", enabled)
		engine := gin.New()
		engine.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
		SetRelayRouter(engine)
		SetVideoRouter(engine)
		for _, host := range []string{"enterprise.beefapi.com", "beeftv.app", "beeftv.cn"} {
			cases := []struct {
				method, path, body string
				enabledStatus      int
			}{
				{"POST", "/v1/media/tasks", `{"task_ref":"original","media_type":"image","model":"opaque","operation":"generate","input":{"prompt":"test"}}`, 401},
				{"POST", "/v1/media/tasks", `{"task_ref":"original","media_type":"video","model":"opaque","operation":"text_to_video","input":{"prompt":"test"}}`, 401},
				{"POST", "/v1/media/tasks", `{"task_ref":"original","media_type":"video","model":"opaque","operation":"text_to_video","input":{},"options":{"n":2}}`, 400},
				{"POST", "/v1/media/uploads", `{}`, 401},
				{"POST", "/v1/media/uploads/complete", `{}`, 401},
				{"POST", "/v1/media/uploads/resume", `{}`, 401},
				{"POST", "/v1/media/uploads/abort", `{}`, 401},
				{"POST", "/v1/media/uploads/from-sync-blob", `{}`, 401},
				{"GET", "/v1/media/refs/opaque.k1.sig", "", 403},
				{"HEAD", "/v1/media/refs/opaque.k1.sig", "", 403},
				{"POST", "/v1/media/refs/opaque.k1.sig", `{}`, 503},
				{"POST", "/v1/media/uploads/delete", `{}`, 503},
				{"GET", "/v1/media/uploads", "", 503},
				{"GET", "/v1/media/tasks", "", 503},
				{"DELETE", "/v1/media/tasks/attempt", "", 503},
				{"POST", "/v1/media/tasks/attempt/recover", `{}`, 503},
				{"GET", "/v1/media/tasks/foo%2Fcancel", "", 401},
				{"POST", "/v1/media/tasks/attempt/cancel", `{}`, 401},
				{"POST", "/v1/media/admin", `{}`, 503},
				{"GET", "/v1/video-subtitle-erase/capabilities", "", 401},
				{"POST", "/v1/video-subtitle-erase/estimate", `{"video_url":"https://media.example.invalid/a.mp4"}`, 401},
				{"POST", "/v1/video-subtitle-erase/tasks", `{"clientOperationId":"sub-op-1","video_url":"https://media.example.invalid/a.mp4"}`, 401},
				{"GET", "/v1/video-subtitle-erase/tasks/task_1", "", 401},
				{"GET", "/v1/video-subtitle-erase/tasks/task_1/content", "", 401},
				{"GET", "/v1/video-subtitle-erase/tasks/task_1/subtitles", "", 401},
				{"POST", "/v1/video-subtitle-erase/tasks/task_1/recover", `{}`, 401},
				{"POST", "/v1/video-subtitle-erase/tasks/task_1/cancel", `{}`, 401},
				{"DELETE", "/v1/video-subtitle-erase/tasks/task_1", "", 503},
				{"GET", "/v1/video-smart-erase/capabilities", "", 401},
				{"POST", "/v1/video-smart-erase/estimate", `{"video_url":"https://media.example.invalid/a.mp4"}`, 401},
				{"POST", "/v1/video-smart-erase/tasks", `{"clientOperationId":"smart-op-1","video_url":"https://media.example.invalid/a.mp4"}`, 401},
				{"GET", "/v1/video-smart-erase/tasks/task_1", "", 401},
				{"GET", "/v1/video-smart-erase/tasks/task_1/content", "", 401},
				{"GET", "/v1/video-smart-erase/tasks/task_1/subtitles", "", 401},
				{"POST", "/v1/video-smart-erase/tasks/task_1/recover", `{}`, 401},
				{"POST", "/v1/video-smart-erase/tasks/task_1/cancel", `{}`, 401},
				{"DELETE", "/v1/video-smart-erase/tasks/task_1", "", 503},
				{"GET", "/v1/3d/capabilities", "", 401},
				{"POST", "/v1/3d/tasks", `{"model":"hy-3d-3.6","prompt":"cube"}`, 401},
				{"GET", "/v1/3d/tasks/task_1", "", 401},
				{"GET", "/v1/3d/tasks/task_1/content", "", 401},
				{"DELETE", "/v1/3d/tasks/task_1", "", 503},
			}
			for _, ref := range []string{"attempt", "original/", "/", "a/b%2F+?#"} {
				cases = append(cases, struct {
					method, path, body string
					enabledStatus      int
				}{"GET", "/v1/media/tasks/" + url.PathEscape(ref) + "?media_type=video", "", 401})
			}
			websocket := httptest.NewRequest(http.MethodGet, "https://"+host+"/v1/media/tasks/original?media_type=video", nil)
			websocket.Header.Set("Upgrade", "websocket")
			blocked := httptest.NewRecorder()
			engine.ServeHTTP(blocked, websocket)
			require.Equal(t, http.StatusServiceUnavailable, blocked.Code)
			for _, tc := range cases {
				request := httptest.NewRequest(tc.method, "https://"+host+tc.path, strings.NewReader(tc.body))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
				w := httptest.NewRecorder()
				engine.ServeHTTP(w, request)
				want := http.StatusServiceUnavailable
				if enabled == "true" {
					want = tc.enabledStatus
				}
				require.Equal(t, want, w.Code, enabled+" "+host+" "+tc.method+" "+tc.path+" "+w.Body.String())
			}
		}
	}
}
