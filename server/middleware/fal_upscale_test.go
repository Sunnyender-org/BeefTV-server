package middleware

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func falUpscaleVideoStorageFixture(t *testing.T) {
	t.Helper()
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "false")
	// Admission only checks local capabilities; no storage method is called.
	keyring, err := service.NewDeliveryKeyringForTest([]byte(strings.Repeat("a", 32)), nil)
	require.NoError(t, err)
	store := service.NewR2ObjectStoreWithClients(nil, nil, service.ObjectStorageSettings{
		Keyring: keyring, DeliveryBaseURL: "https://delivery.example",
	})
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
}

func TestFalUpscaleExhaustedKeyCanRetrievePaidTasks(t *testing.T) {
	token := &model.Token{Status: common.TokenStatusExhausted, ExpiredTime: -1}
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"GET", "/v1/media-upscale/tasks/original", true},
		{"GET", "/v1/media-upscale/tasks/original/content", true},
		{"POST", "/v1/media-upscale/tasks/original/recover", true},
		{"POST", "/v1/media-upscale/tasks/original/cancel", true},
		{"POST", "/v1/media-upscale/estimate", false},
		{"POST", "/v1/media-upscale/tasks", false},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(tc.method, tc.path, nil)
		require.Equal(t, tc.allowed, videoQuotaReadAllowed(c, token), tc.path)
	}
	token.Status = common.TokenStatusDisabled
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/v1/media-upscale/tasks/original", nil)
	require.False(t, videoQuotaReadAllowed(c, token))
}

func TestFalUpscaleEnterpriseRouteAllowlist(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{http.MethodGet, "/v1/media-upscale/capabilities", true},
		{http.MethodPost, "/v1/media-upscale/estimate", true},
		{http.MethodPost, "/v1/media-upscale/tasks", true},
		{http.MethodGet, "/v1/media-upscale/tasks/task-original", true},
		{http.MethodPost, "/v1/media-upscale/tasks/task-original/recover", true},
		{http.MethodPost, "/v1/media-upscale/tasks/task-original/cancel", true},
		{http.MethodGet, "/v1/media-upscale/tasks/task-original/content", true},
		{http.MethodPost, "/v1/media-upscale/tasks/task-original/content", false},
		{http.MethodDelete, "/v1/media-upscale/tasks/task-original", false},
		{http.MethodPost, "/v1/media-upscale/tasks/task-original/retry", false},
		{http.MethodPost, "/v1/media-upscale/arbitrary", false},
	} {
		require.Equal(t, tc.allowed, enterpriseHTTPRelayRoute(tc.method, tc.path), tc.method+" "+tc.path)
	}
}

func TestFalUpscaleOperationReplayAndConflict(t *testing.T) {
	videoGuardDB(t)
	falUpscaleVideoStorageFixture(t)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("id", 1); common.SetContextKey(c, constant.ContextKeyTokenId, 2) })
	calls := 0
	r.POST("/v1/media-upscale/tasks", FalUpscaleSubmission(), VideoSubmissionGuard(), func(c *gin.Context) {
		calls++
		c.JSON(202, gin.H{"task_id": service.VideoSubmissionFromContext(c).PublicTaskID})
	})
	call := func(extra, header string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/media-upscale/tasks", strings.NewReader(`{"model":"topaz-proteus","clientOperationId":"operation-one"`+extra+`}`))
		req.Header.Set("Content-Type", "application/json")
		if header != "" {
			req.Header.Set("Idempotency-Key", header)
		}
		r.ServeHTTP(w, req)
		return w
	}
	first := call("", "")
	require.Equal(t, 202, first.Code)
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "false")
	for i := 0; i < 3; i++ {
		replay := call("", "")
		require.Equal(t, first.Body.String(), replay.Body.String())
		require.Equal(t, "true", replay.Header().Get("Idempotency-Replayed"))
	}
	require.Equal(t, 1, calls)
	require.Equal(t, 409, call(`,"upscale_factor":4`, "").Code)
	require.Equal(t, 400, call("", "different-operation").Code)
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "false")
	require.Equal(t, 503, call("", "").Code)
	require.Equal(t, 1, calls)
}

func TestFalUpscaleStorageUnavailableRejectsFreshBeforeClaim(t *testing.T) {
	for _, spec := range ratio_setting.FalUpscaleModels() {
		t.Run(spec.ID, func(t *testing.T) {
			videoGuardDB(t)
			t.Setenv("VIDEO_SUBMISSION_ACCEPT_ENABLED", "true")
			t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")
			t.Setenv("SEEDANCE_MANAGED_DELIVERY", "false")
			r := gin.New()
			r.Use(func(c *gin.Context) { c.Set("id", 1); common.SetContextKey(c, constant.ContextKeyTokenId, 2) })
			calls := 0
			r.POST("/v1/media-upscale/tasks", FalUpscaleSubmission(), VideoSubmissionGuard(), func(c *gin.Context) {
				calls++
				c.JSON(http.StatusAccepted, gin.H{"unexpected": "paid downstream reached"})
			})
			req := httptest.NewRequest(http.MethodPost, "/v1/media-upscale/tasks", strings.NewReader(`{"model":"`+spec.ID+`","clientOperationId":"fresh-offline"}`))
			req.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			r.ServeHTTP(response, req)
			require.Equal(t, http.StatusServiceUnavailable, response.Code)
			require.Contains(t, response.Body.String(), "upscale_delivery_unavailable")
			require.Equal(t, "30", response.Header().Get("Retry-After"))
			require.Zero(t, calls)
			var count int64
			require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&count).Error)
			require.Zero(t, count, "storage admission must not consume the operation key")
		})
	}
}

func TestFalUpscaleUnknownModelStillReachesValidationWithoutStorage(t *testing.T) {
	videoGuardDB(t)
	t.Setenv("VIDEO_SUBMISSION_ACCEPT_ENABLED", "true")
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "false")
	r := gin.New()
	calls := 0
	r.POST("/v1/media-upscale/tasks", FalUpscaleSubmission(), VideoSubmissionGuard(), func(c *gin.Context) {
		calls++
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "invalid_upscale_model"}})
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/media-upscale/tasks", strings.NewReader(`{"model":"unknown-upscale","clientOperationId":"invalid-model"}`))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	r.ServeHTTP(response, req)
	require.Equal(t, http.StatusBadRequest, response.Code)
	require.Contains(t, response.Body.String(), "invalid_upscale_model")
	require.NotContains(t, response.Body.String(), "upscale_delivery_unavailable")
	require.Equal(t, 1, calls)
}

func TestMPSSubtitleEraseMiddlewaresRejectNullAndNonJSONWithoutPanic(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	r := gin.New()
	r.Use(gin.Recovery())
	r.POST("/estimate", MPSSubtitleEraseModelDefault(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	r.POST("/tasks", MPSSubtitleEraseSubmission(), func(c *gin.Context) {
		c.Status(http.StatusAccepted)
	})

	for _, path := range []string{"/estimate", "/tasks"} {
		for _, tc := range []struct {
			contentType string
			body        string
		}{
			{"application/json", "null"},
			{"text/plain", "not-json"},
			{"", `{"video_url":"https://example.com/a.mp4"}`},
		} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(tc.body))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusBadRequest, w.Code, "path=%s ct=%s body=%s", path, tc.contentType, tc.body)
		}
	}
}

func TestMPSSmartEraseDefaultModelFollowsEraseTypeAndOperation(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	r := gin.New()
	readModel := func(c *gin.Context) {
		var body map[string]any
		require.NoError(t, common.UnmarshalBodyReusable(c, &body))
		c.JSON(http.StatusOK, gin.H{"model": body["model"]})
	}
	r.POST("/estimate", MPSSubtitleEraseModelDefault(), readModel)
	r.POST("/tasks", MPSSubtitleEraseSubmission(), readModel)

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"default-subtitle", `{"clientOperationId":"op-sub","video_url":"https://example.com/a.mp4"}`, ratio_setting.MPSSubtitleErase},
		{"mega-subtitle", `{"clientOperationId":"op-mega","subtitle_model":"mega","video_url":"https://example.com/a.mp4"}`, ratio_setting.MPSSubtitleEraseMega},
		{"watermark-by-erase-type", `{"clientOperationId":"op-wm1","erase_type":"watermark","video_url":"https://example.com/a.mp4"}`, ratio_setting.MPSWatermarkErase},
		{"watermark-by-operation", `{"clientOperationId":"op-wm2","operation":"watermark_erase","video_url":"https://example.com/a.mp4"}`, ratio_setting.MPSWatermarkErase},
		{"privacy-by-erase-type", `{"clientOperationId":"op-pr1","erase_type":"privacy","video_url":"https://example.com/a.mp4"}`, ratio_setting.MPSPrivacyProtect},
		{"privacy-by-operation", `{"clientOperationId":"op-pr2","operation":"privacy_protect","video_url":"https://example.com/a.mp4"}`, ratio_setting.MPSPrivacyProtect},
		{"explicit-model-preserved", `{"clientOperationId":"op-exp","model":"video-watermark-erase","erase_type":"subtitle","video_url":"https://example.com/a.mp4"}`, ratio_setting.MPSWatermarkErase},
	} {
		for _, path := range []string{"/estimate", "/tasks"} {
			t.Run(tc.name+path, func(t *testing.T) {
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				r.ServeHTTP(w, req)
				require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
				require.Contains(t, w.Body.String(), `"model":"`+tc.want+`"`)
			})
		}
	}
}
