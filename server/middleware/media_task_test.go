package middleware

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestManagedMediaSubmissionLosesResponseAndQueriesOriginalClaim(t *testing.T) {
	imageGuardFixture(t, func(c *gin.Context) {})
	var creates atomic.Int32
	cancelRequest := func() {}
	r := gin.New()
	r.Use(BodyStorageCleanup(), func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("token_id", 2)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, "managed-original")
	})
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), ImageSubmissionGuard(), MediaTaskRelayInput(), func(c *gin.Context) {
		creates.Add(1)
		cancelRequest()
		require.Equal(t, "/v1/images/edits", c.Request.URL.Path)
		require.NoError(t, c.Request.Context().Err(), "disconnect must not cancel the owned original execution")
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		require.Equal(t, "opaque-model", gjson.GetBytes(body, "model").String())
		require.Equal(t, "false", gjson.GetBytes(body, "watermark").Raw)
		require.False(t, gjson.GetBytes(body, "response_format").Exists())
		c.JSON(400, gin.H{"error": gin.H{"code": "invalid_option"}})
	})
	r.GET("/v1/media/tasks/*task_ref", func(c *gin.Context) {
		out, err := service.ResolveManagedImageTask(c.Request.Context(), service.MediaTaskCallerFromContext(c), service.MediaTaskRefFromContext(c))
		require.NoError(t, err)
		c.JSON(200, out)
	})
	body := `{"task_ref":"before-first-post","media_type":"image","model":"opaque-model","operation":"edit","input":{"prompt":"draw","references":[{"kind":"image","role":"reference","url":"https://media.example.invalid/reference.png"}]},"options":{"watermark":false}}`
	request := func(payload, key string) *http.Request {
		req := httptest.NewRequest("POST", "/v1/media/tasks", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		return req
	}
	req := request(body, "")
	ctx, cancel := context.WithCancel(req.Context())
	cancelRequest = cancel
	req = req.WithContext(ctx)
	first := imageGuardCall(r, req)
	require.Equal(t, 202, first.Code, first.Body.String())
	require.Equal(t, "failed", gjson.Get(first.Body.String(), "status").String())
	// Simulate loss of the POST response: only the pre-persisted task_ref is known.
	for i := 0; i < 3; i++ {
		got := imageGuardCall(r, httptest.NewRequest("GET", "/v1/media/tasks/before-first-post?media_type=image", nil))
		require.Equal(t, 200, got.Code)
		require.Equal(t, "before-first-post", gjson.Get(got.Body.String(), "task_ref").String())
	}
	require.EqualValues(t, 1, creates.Load())
	duplicate := imageGuardCall(r, request(body, "before-first-post"))
	require.Equal(t, 202, duplicate.Code, duplicate.Body.String())
	require.EqualValues(t, 1, creates.Load())
	require.Equal(t, 400, imageGuardCall(r, request(body, "different-attempt")).Code)
	conflict := strings.Replace(body, `"draw"`, `"different"`, 1)
	require.Equal(t, 409, imageGuardCall(r, request(conflict, "before-first-post")).Code)
	require.EqualValues(t, 1, creates.Load())
}

func TestManagedMediaEnvelopeAllowsOmittedHeaderAndOptionalTaskRef(t *testing.T) {
	imageGuardFixture(t, func(c *gin.Context) {})
	var creates atomic.Int32
	r := gin.New()
	r.Use(BodyStorageCleanup(), func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("token_id", 2)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, "managed-ergonomic")
	})
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), ImageSubmissionGuard(), MediaTaskRelayInput(), func(c *gin.Context) {
		creates.Add(1)
		require.Equal(t, service.ManagedMediaProtocolV1, c.GetHeader(service.MediaProtocolHeader))
		c.JSON(400, gin.H{"error": gin.H{"code": "invalid_option"}})
	})

	payload := `{"media_type":"image","model":"opaque-model","operation":"generate","input":{"prompt":"sun"}}`
	// 1. Omitted protocol header + omitted task_ref => auto-generated mtask_ reference.
	req := httptest.NewRequest("POST", "/v1/media/tasks", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	auto := imageGuardCall(r, req)
	require.Equal(t, 202, auto.Code, auto.Body.String())
	autoRef := gjson.Get(auto.Body.String(), "task_ref").String()
	require.True(t, strings.HasPrefix(autoRef, "mtask_"), autoRef)
	require.Equal(t, service.ManagedMediaProtocolV1, auto.Header().Get(service.MediaProtocolHeader))
	require.EqualValues(t, 1, creates.Load())

	// 2. Omitted protocol header + Idempotency-Key header (no body task_ref) => idempotent replay & 409 conflict.
	byHeader := func(bodyStr, key string) *httptest.ResponseRecorder {
		q := httptest.NewRequest("POST", "/v1/media/tasks", strings.NewReader(bodyStr))
		q.Header.Set("Content-Type", "application/json")
		q.Header.Set("Idempotency-Key", key)
		return imageGuardCall(r, q)
	}
	first := byHeader(payload, "client-header-ref-1")
	require.Equal(t, 202, first.Code, first.Body.String())
	require.Equal(t, "client-header-ref-1", gjson.Get(first.Body.String(), "task_ref").String())
	replay := byHeader(payload, "client-header-ref-1")
	require.Equal(t, 202, replay.Code, replay.Body.String())
	require.Equal(t, "client-header-ref-1", gjson.Get(replay.Body.String(), "task_ref").String())
	require.EqualValues(t, 2, creates.Load())
	// Cross-form replay: header-only submit -> explicit task_ref retry replays without 409.
	explicitRetryPayload := `{"task_ref":"client-header-ref-1","media_type":"image","model":"opaque-model","operation":"generate","input":{"prompt":"sun"}}`
	explicitRetry := byHeader(explicitRetryPayload, "client-header-ref-1")
	require.Equal(t, 202, explicitRetry.Code, explicitRetry.Body.String())
	require.Equal(t, "client-header-ref-1", gjson.Get(explicitRetry.Body.String(), "task_ref").String())
	require.EqualValues(t, 2, creates.Load())
	// Cross-form replay reverse: explicit task_ref submit -> header-only retry replays without 409.
	explicitFirstPayload := `{"task_ref":"client-explicit-ref-2","media_type":"image","model":"opaque-model","operation":"generate","input":{"prompt":"sun"}}`
	explicitFirst := byHeader(explicitFirstPayload, "client-explicit-ref-2")
	require.Equal(t, 202, explicitFirst.Code, explicitFirst.Body.String())
	require.EqualValues(t, 3, creates.Load())
	omittedRetry := byHeader(payload, "client-explicit-ref-2")
	require.Equal(t, 202, omittedRetry.Code, omittedRetry.Body.String())
	require.Equal(t, "client-explicit-ref-2", gjson.Get(omittedRetry.Body.String(), "task_ref").String())
	require.EqualValues(t, 3, creates.Load())
	conflict := byHeader(strings.Replace(payload, `"sun"`, `"moon"`, 1), "client-header-ref-1")
	require.Equal(t, 409, conflict.Code, conflict.Body.String())

	// 3. Explicit unsupported or duplicate protocol header is still rejected.
	badProto := httptest.NewRequest("POST", "/v1/media/tasks", strings.NewReader(payload))
	badProto.Header.Set("Content-Type", "application/json")
	badProto.Header.Set(service.MediaProtocolHeader, "managed-media-v999")
	rejected := imageGuardCall(r, badProto)
	require.Equal(t, 400, rejected.Code, rejected.Body.String())
	require.Equal(t, "unsupported_media_protocol", gjson.Get(rejected.Body.String(), "error.code").String())

	dupProto := httptest.NewRequest("POST", "/v1/media/tasks", strings.NewReader(payload))
	dupProto.Header.Set("Content-Type", "application/json")
	dupProto.Header.Add(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	dupProto.Header.Add(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	dupRejected := imageGuardCall(r, dupProto)
	require.Equal(t, 400, dupRejected.Code, dupRejected.Body.String())
	require.Equal(t, "unsupported_media_protocol", gjson.Get(dupRejected.Body.String(), "error.code").String())
}

func TestManagedMediaWebhookValidationStrippingAndStaging(t *testing.T) {
	imageGuardFixture(t, func(c *gin.Context) {})
	require.NoError(t, model.DB.AutoMigrate(&model.MediaWebhookDelivery{}))

	var upstreamBody []byte
	r := gin.New()
	r.Use(BodyStorageCleanup(), func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("token_id", 2)
		c.Set("token_site_scope", model.WalletMarketEnterprise)
		c.Set(common.RequestIdKey, "managed-webhook-req")
	})
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), ImageSubmissionGuard(), MediaTaskRelayInput(), func(c *gin.Context) {
		upstreamBody, _ = io.ReadAll(c.Request.Body)
		c.JSON(400, gin.H{"error": gin.H{"code": "invalid_option"}})
	})

	post := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/media/tasks", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		return imageGuardCall(r, req)
	}

	require.Equal(t, 400, post(`{"task_ref":"wh-bad-1","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"cat"},"webhook":{"url":"http://hooks.example.com/cb","secret":"whsec_0123456789abcdef"}}`).Code)
	require.Equal(t, 400, post(`{"task_ref":"wh-bad-2","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"cat"},"webhook":{"url":"https://127.0.0.1/cb","secret":"whsec_0123456789abcdef"}}`).Code)
	require.Equal(t, 400, post(`{"task_ref":"wh-bad-3","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"cat"},"webhook":{"url":"https://hooks.example.com/cb","secret":"whsec_0123456789abcdef","extra":true}}`).Code)

	okResp := post(`{"task_ref":"wh-ok-1","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"cat"},"webhook":{"url":"https://hooks.example.com/cb","secret":"whsec_0123456789abcdef"}}`)
	require.Equal(t, 202, okResp.Code, okResp.Body.String())
	require.False(t, gjson.GetBytes(upstreamBody, "webhook").Exists())

	var delivery model.MediaWebhookDelivery
	subKey := model.MediaWebhookSubmissionKey(model.WalletMarketEnterprise, 1, 2, "image", "wh-ok-1")
	require.NoError(t, model.DB.Where("submission_key = ?", subKey).First(&delivery).Error)
	require.Equal(t, model.MediaWebhookStatusWaiting, delivery.Status)
	require.Equal(t, "https://hooks.example.com/cb", delivery.WebhookURL)

	hijack := post(`{"task_ref":"wh-ok-1","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"cat"},"webhook":{"url":"https://evil.example.com/cb","secret":"whsec_0123456789abcdef"}}`)
	require.Equal(t, 409, hijack.Code)
}

func TestManagedMediaEnvelopeUnavailableVideoUsesUpstreamCategory(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "false")
	r := gin.New()
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{"media_type":"video","model":"veo3","operation":"text_to_video","input":{"prompt":"waves"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	require.Equal(t, "media_type_unavailable", gjson.Get(rec.Body.String(), "error.code").String())
	require.Equal(t, "upstream", gjson.Get(rec.Body.String(), "error.category").String())
}

func TestManagedMediaEnvelopeDirectImageDeliveryContract(t *testing.T) {
	var seenDelivery []string
	var seenBodies []string
	r := gin.New()
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), func(c *gin.Context) {
		seenDelivery = append(seenDelivery, c.Request.Header.Get(service.DirectImageDeliveryHeader))
		raw, _ := c.Get(service.MediaTaskRequestContextKey)
		if b, ok := raw.([]byte); ok {
			seenBodies = append(seenBodies, string(b))
		}
		c.Status(http.StatusOK)
	})

	imgPayload := `{"media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"sun"}}`
	imgOptDirectPayload := `{"media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"sun"},"options":{"size":"2K","delivery":"direct"}}`
	imgOptBadPayload := `{"media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"sun"},"options":{"delivery":"origin"}}`
	videoPayload := `{"media_type":"video","model":"seedance-2.0","operation":"text_to_video","input":{"prompt":"sun"}}`

	// Reject malformed header, conflicting header/option, invalid option value, and direct on video.
	for _, tc := range []struct {
		name   string
		body   string
		header string
		code   string
	}{
		{"invalid header", imgPayload, "invalid", "invalid_image_delivery"},
		{"conflict header vs option", imgOptDirectPayload, "managed", "invalid_image_delivery"},
		{"invalid options.delivery", imgOptBadPayload, "", "invalid_media_request"},
		{"direct on video", videoPayload, "direct", "invalid_image_delivery"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.header != "" {
			req.Header.Set(service.DirectImageDeliveryHeader, tc.header)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code, tc.name+": "+rec.Body.String())
		require.Equal(t, tc.code, gjson.Get(rec.Body.String(), "error.code").String(), tc.name)
	}
	require.Empty(t, seenDelivery)

	// Accept header direct, options.delivery direct (normalizing to header & stripping upstream body), and explicit managed.
	for _, tc := range []struct {
		body         string
		header       string
		wantDelivery string
	}{
		{imgPayload, "direct", "direct"},
		{imgOptDirectPayload, "", "direct"},
		{imgOptDirectPayload, "direct", "direct"},
		{imgPayload, "managed", "managed"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.header != "" {
			req.Header.Set(service.DirectImageDeliveryHeader, tc.header)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, tc.wantDelivery, seenDelivery[len(seenDelivery)-1])
		require.False(t, gjson.Get(seenBodies[len(seenBodies)-1], "delivery").Exists(), "gateway-only delivery option must never leak to upstream payload")
	}
}

func TestManagedMediaEnvelopeDirectVideoDeliveryContract(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	var seenDelivery []string
	var seenBodies []string
	r := gin.New()
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), func(c *gin.Context) {
		seenDelivery = append(seenDelivery, c.Request.Header.Get(service.DirectVideoDeliveryHeader))
		raw, _ := c.Get(service.MediaTaskRequestContextKey)
		if b, ok := raw.([]byte); ok {
			seenBodies = append(seenBodies, string(b))
		}
		c.Status(http.StatusOK)
	})

	videoPayload := `{"media_type":"video","model":"seedance-2.0-fast","operation":"text_to_video","input":{"prompt":"ocean waves"}}`
	videoOptDirectPayload := `{"media_type":"video","model":"seedance-2.0-fast","operation":"text_to_video","input":{"prompt":"ocean waves"},"options":{"duration":5,"delivery":"direct"}}`
	videoOptManagedPayload := `{"media_type":"video","model":"seedance-2.0-mini","operation":"text_to_video","input":{"prompt":"ocean waves"},"options":{"delivery":"managed"}}`
	videoOptBadPayload := `{"media_type":"video","model":"seedance-2.0-fast","operation":"text_to_video","input":{"prompt":"ocean waves"},"options":{"delivery":"origin"}}`
	imgPayload := `{"media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"sun"}}`

	// Reject malformed header, conflicting header/option, invalid option value, and video direct header on non-video media_type.
	for _, tc := range []struct {
		name   string
		body   string
		header string
		code   string
	}{
		{"invalid video header", videoPayload, "invalid", "invalid_video_delivery"},
		{"conflict header vs option", videoOptDirectPayload, "managed", "invalid_video_delivery"},
		{"conflict direct header vs managed option", videoOptManagedPayload, "direct", "invalid_video_delivery"},
		{"invalid options.delivery", videoOptBadPayload, "", "invalid_media_request"},
		{"video direct header on image", imgPayload, "direct", "invalid_video_delivery"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.header != "" {
			req.Header.Set(service.DirectVideoDeliveryHeader, tc.header)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code, tc.name+": "+rec.Body.String())
		require.Equal(t, tc.code, gjson.Get(rec.Body.String(), "error.code").String(), tc.name)
	}
	require.Empty(t, seenDelivery)

	// Accept header direct, options.delivery direct (normalizing to header & stripping upstream body), and explicit managed.
	for _, tc := range []struct {
		body         string
		header       string
		wantDelivery string
	}{
		{videoPayload, "direct", "direct"},
		{videoOptDirectPayload, "", "direct"},
		{videoOptDirectPayload, "direct", "direct"},
		{videoOptManagedPayload, "", "managed"},
		{videoPayload, "managed", "managed"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.header != "" {
			req.Header.Set(service.DirectVideoDeliveryHeader, tc.header)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, tc.wantDelivery, seenDelivery[len(seenDelivery)-1])
		require.False(t, gjson.Get(seenBodies[len(seenBodies)-1], "delivery").Exists(), "gateway-only delivery option must never leak to upstream payload")
	}

	// Audio tasks accept options.delivery (e.g. managed override for direct channels), normalize to header, and strip from upstream payload.
	audioManagedPayload := `{"media_type":"audio","model":"minimax-music-2.5","operation":"generate","input":{"prompt":"lo-fi beat"},"options":{"delivery":"managed"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(audioManagedPayload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "managed", seenDelivery[len(seenDelivery)-1])
	require.False(t, gjson.Get(seenBodies[len(seenBodies)-1], "delivery").Exists())

	// Conflicting audio header vs options.delivery is rejected.
	conflictAudioReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(audioManagedPayload))
	conflictAudioReq.Header.Set("Content-Type", "application/json")
	conflictAudioReq.Header.Set(service.DirectVideoDeliveryHeader, "direct")
	conflictAudioRec := httptest.NewRecorder()
	r.ServeHTTP(conflictAudioRec, conflictAudioReq)
	require.Equal(t, http.StatusBadRequest, conflictAudioRec.Code)
	require.Equal(t, "invalid_video_delivery", gjson.Get(conflictAudioRec.Body.String(), "error.code").String())
}
