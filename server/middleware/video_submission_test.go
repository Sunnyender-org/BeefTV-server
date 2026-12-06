package middleware

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func videoGuardDB(t *testing.T) {
	t.Helper()
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old; sql.Close() })
	require.NoError(t, db.AutoMigrate(&model.VideoSubmission{}, &model.DesktopAuthDevice{}))
}
func TestVideoSubmissionHTTPReplayAndIsolation(t *testing.T) {
	videoGuardDB(t)
	var upstream atomic.Int32
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 1)
		token := 2
		if c.GetHeader("X-Test-Token") == "other" {
			token = 3
		}
		common.SetContextKey(c, constant.ContextKeyTokenId, token)
	})
	r.Use(VideoSubmissionGuard())
	r.POST("/v1/videos", func(c *gin.Context) {
		upstream.Add(1)
		row := service.VideoSubmissionFromContext(c)
		require.NotNil(t, row)
		c.Header("X-New-Api-Other-Ratios", `{"seconds":4}`)
		c.JSON(200, gin.H{"id": row.PublicTaskID})
	})
	call := func(body, token string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "https://beefapi.com/v1/videos", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "video-http-replay-key")
		req.Header.Set("X-Test-Token", token)
		r.ServeHTTP(w, req)
		return w
	}
	first := call(`{"model":"grok","seconds":4}`, "")
	require.Equal(t, 200, first.Code)
	for i := 0; i < 20; i++ {
		w := call(`{"model":"grok","seconds":4}`, "")
		require.Equal(t, first.Body.String(), w.Body.String())
		require.Equal(t, "true", w.Header().Get("Idempotency-Replayed"))
		require.Equal(t, `{"seconds":4}`, w.Header().Get("X-New-Api-Other-Ratios"))
	}
	require.EqualValues(t, 1, upstream.Load())
	require.Equal(t, http.StatusConflict, call(`{"model":"grok","seconds":5}`, "").Code)
	require.Equal(t, 200, call(`{"model":"grok","seconds":4}`, "other").Code)
	require.EqualValues(t, 2, upstream.Load())
}
func TestVideoSubmissionCrashDoesNotReplayGeneration(t *testing.T) {
	videoGuardDB(t)
	var calls atomic.Int32
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(func(c *gin.Context) { c.Set("id", 1) })
	r.Use(VideoSubmissionGuard())
	r.POST("/v1/videos", func(c *gin.Context) { calls.Add(1); panic("simulated process failure after supplier accepted") })
	call := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{}`))
		req.Header.Set("Idempotency-Key", "crash-before-receipt")
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, 500, call().Code)
	replay := call()
	require.Equal(t, 409, replay.Code)
	require.Equal(t, "5", replay.Header().Get("Retry-After"))
	require.EqualValues(t, 1, calls.Load())
	var n int64
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&n).Error)
	require.EqualValues(t, 1, n, fmt.Sprint(n))
}

func TestVideoReceiptlessRefundReplayAndAcceptancePause(t *testing.T) {
	videoGuardDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}))
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("id", 1); c.Set("token_id", 2) })
	r.Use(VideoSubmissionGuard())
	calls := 0
	r.POST("/v1/videos", func(c *gin.Context) {
		calls++
		row := service.VideoSubmissionFromContext(c)
		task := model.Task{TaskID: row.PublicTaskID, UserId: 1, Status: model.TaskStatusFailure}
		require.NoError(t, model.DB.Create(&task).Error)
		require.NoError(t, model.DB.Model(row).Update("task_id", task.ID).Error)
		c.JSON(200, gin.H{"id": row.PublicTaskID})
	})
	call := func(key string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		r.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, 200, call("receiptless-refunded-task").Code)
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Where("1=1").Updates(map[string]any{"response_code": 0, "state": "submitting"}).Error)
	w := call("receiptless-refunded-task")
	require.Equal(t, 409, w.Code)
	require.Contains(t, w.Body.String(), "video_submission_failed")
	require.Equal(t, 1, calls)
	t.Setenv("VIDEO_SUBMISSION_ACCEPT_ENABLED", "false")
	require.Equal(t, 503, call("paused-new-submission").Code)
	require.Equal(t, 1, calls)
	require.Equal(t, 409, call("receiptless-refunded-task").Code, "pause preserves existing receipts")
}

func TestVideoRejectedSubmissionCleanupSurvivesClientCancellation(t *testing.T) {
	videoGuardDB(t)
	r := gin.New()
	r.Use(VideoSubmissionGuard())
	ctx, cancel := context.WithCancel(context.Background())
	r.POST("/v1/videos", func(c *gin.Context) {
		cancel()
		c.JSON(503, gin.H{"error": "admission unavailable"})
	})
	req := httptest.NewRequest("POST", "/v1/videos", strings.NewReader("{}")).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, 503, w.Code)
	require.Contains(t, w.Body.String(), "admission unavailable")
	var count int64
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestVideoSubmissionStorageOutageKeepsOriginalClaimReplayAndConflict(t *testing.T) {
	videoGuardDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	t.Setenv("VIDEO_SUBMISSION_ACCEPT_ENABLED", "true")
	r := gin.New()
	unavailable := true
	calls := 0
	r.Use(func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyTokenId, 2)
		c.Set(falUpscaleStorageUnavailableKey, unavailable)
	})
	r.POST("/v1/media-upscale/tasks", VideoSubmissionGuard(), func(c *gin.Context) {
		calls++
		c.JSON(http.StatusAccepted, gin.H{"task_id": service.VideoSubmissionFromContext(c).PublicTaskID})
	})
	call := func(key, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/media-upscale/tasks", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		r.ServeHTTP(response, req)
		return response
	}
	body := `{"model":"topaz-standard-v2"}`
	fresh := call("original", body)
	require.Equal(t, http.StatusServiceUnavailable, fresh.Code)
	require.Contains(t, fresh.Body.String(), "upscale_delivery_unavailable")
	require.Zero(t, calls)
	var count int64
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&count).Error)
	require.Zero(t, count)
	unavailable = false
	accepted := call("original", body)
	require.Equal(t, http.StatusAccepted, accepted.Code)
	require.Equal(t, 1, calls)
	unavailable = true
	for _, acceptanceEnabled := range []string{"true", "false"} {
		t.Setenv("VIDEO_SUBMISSION_ACCEPT_ENABLED", acceptanceEnabled)
		replay := call("original", body)
		require.Equal(t, accepted.Code, replay.Code)
		require.Equal(t, accepted.Body.String(), replay.Body.String())
		require.Equal(t, "true", replay.Header().Get("Idempotency-Replayed"))
		conflict := call("original", `{"model":"topaz-standard-v2","upscale_factor":4}`)
		require.Equal(t, http.StatusConflict, conflict.Code)
		require.Contains(t, conflict.Body.String(), "idempotency_conflict")
		require.Equal(t, http.StatusServiceUnavailable, call("new-key", body).Code)
		require.Equal(t, 1, calls)
	}
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	// The accepted task remains queryable even when its original HTTP receipt
	// was lost and both storage admission and new acceptance are disabled.
	var original model.VideoSubmission
	require.NoError(t, model.DB.First(&original).Error)
	task := model.Task{TaskID: original.PublicTaskID, UserId: original.UserID, Platform: constant.TaskPlatformFalUpscale,
		Status: model.TaskStatusQueued, Properties: model.Properties{OriginModelName: "topaz-standard-v2"}}
	require.NoError(t, model.DB.Create(&task).Error)
	require.NoError(t, model.DB.Model(&original).Updates(map[string]any{"task_id": task.ID, "response_code": 0}).Error)
	recovered := call("original", body)
	require.Equal(t, http.StatusOK, recovered.Code)
	require.Contains(t, recovered.Body.String(), task.TaskID)
	require.Contains(t, recovered.Body.String(), "media.upscale.task")
	require.Equal(t, "true", recovered.Header().Get("Idempotency-Replayed"))
	require.Equal(t, 1, calls)
}

func TestVideoSubmissionSmartEraseRecoveredReceiptUsesSmartEraseEnvelope(t *testing.T) {
	videoGuardDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	t.Setenv("VIDEO_SUBMISSION_ACCEPT_ENABLED", "true")
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyTokenId, 2)
	})
	r.POST("/v1/video-smart-erase/tasks", VideoSubmissionGuard(), func(c *gin.Context) {
		c.JSON(http.StatusAccepted, gin.H{"task_id": service.VideoSubmissionFromContext(c).PublicTaskID})
	})
	body := `{"model":"video-watermark-erase","video_url":"https://example.com/wm.mp4"}`
	req1 := httptest.NewRequest(http.MethodPost, "/v1/video-smart-erase/tasks", strings.NewReader(body))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Idempotency-Key", "smart-erase-idem-1")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusAccepted, w1.Code)

	var sub model.VideoSubmission
	require.NoError(t, model.DB.First(&sub).Error)
	task := model.Task{
		TaskID:     sub.PublicTaskID,
		UserId:     sub.UserID,
		Platform:   constant.TaskPlatformMPSSubtitleErase,
		Status:     model.TaskStatusQueued,
		Properties: model.Properties{OriginModelName: "video-watermark-erase"},
	}
	require.NoError(t, model.DB.Create(&task).Error)
	require.NoError(t, model.DB.Model(&sub).Updates(map[string]any{"task_id": task.ID, "response_code": 0}).Error)

	req2 := httptest.NewRequest(http.MethodPost, "/v1/video-smart-erase/tasks", strings.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Idempotency-Key", "smart-erase-idem-1")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusOK, w2.Code)
	require.Contains(t, w2.Body.String(), `"video.smart_erase.task"`)
	require.Contains(t, w2.Body.String(), `"/v1/video-smart-erase/tasks/`+task.TaskID+`"`)
	require.Equal(t, "true", w2.Header().Get("Idempotency-Replayed"))
}

func TestVideoSubmissionDirectVideoDeliveryValidationConflictAndReplayHeader(t *testing.T) {
	videoGuardDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	t.Setenv("VIDEO_SUBMISSION_ACCEPT_ENABLED", "true")

	r := gin.New()
	calls := 0
	r.Use(func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyTokenId, 2)
	})
	r.POST("/v1/videos", VideoSubmissionGuard(), func(c *gin.Context) {
		calls++
		sub := service.VideoSubmissionFromContext(c)
		direct := service.DirectVideoDeliveryRequested(c)
		task := model.Task{
			TaskID:     sub.PublicTaskID,
			UserId:     sub.UserID,
			Platform:   model.DoubaoVideoTaskPlatform(),
			Status:     model.TaskStatusQueued,
			Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
			PrivateData: model.TaskPrivateData{
				TokenId:             sub.TokenID,
				DirectVideoDelivery: direct,
			},
		}
		require.NoError(t, model.DB.Create(&task).Error)
		sub.TaskID = task.ID
		require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Where("id = ?", sub.ID).Update("task_id", task.ID).Error)
		if pref, _ := service.VideoDeliveryPreference(c); pref != "" {
			if direct {
				c.Header(service.DirectVideoDeliveryHeader, service.VideoDeliveryPreferenceDirect)
			} else {
				c.Header(service.DirectVideoDeliveryHeader, service.VideoDeliveryPreferenceManaged)
			}
		}
		c.JSON(http.StatusOK, gin.H{"id": task.TaskID, "status": "queued"})
	})

	call := func(idemKey, deliveryHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"seedance-2.0-fast","prompt":"waves"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", idemKey)
		if deliveryHeader != "" {
			req.Header.Set(service.DirectVideoDeliveryHeader, deliveryHeader)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Invalid header rejected with 400 invalid_video_delivery before hitting handler.
	bad := call("idem-bad-delivery", "origin")
	require.Equal(t, http.StatusBadRequest, bad.Code)
	require.Contains(t, bad.Body.String(), "invalid_video_delivery")
	require.Zero(t, calls)

	// 2. Direct submission succeeds, replays with X-Beeftv-Video-Delivery: direct, and conflicts with omitted/managed.
	directFirst := call("idem-direct-1", "direct")
	require.Equal(t, http.StatusOK, directFirst.Code)
	require.Equal(t, "direct", directFirst.Header().Get(service.DirectVideoDeliveryHeader))
	require.Equal(t, 1, calls)

	directReplay := call("idem-direct-1", "direct")
	require.Equal(t, http.StatusOK, directReplay.Code)
	require.Equal(t, "true", directReplay.Header().Get("Idempotency-Replayed"))
	require.Equal(t, "direct", directReplay.Header().Get(service.DirectVideoDeliveryHeader))
	require.Equal(t, 1, calls)

	directVsOmitted := call("idem-direct-1", "")
	require.Equal(t, http.StatusConflict, directVsOmitted.Code)
	require.Contains(t, directVsOmitted.Body.String(), "idempotency_conflict")

	directVsManaged := call("idem-direct-1", "managed")
	require.Equal(t, http.StatusConflict, directVsManaged.Code)
	require.Contains(t, directVsManaged.Body.String(), "idempotency_conflict")

	// 3. Omitted and explicit managed share the same legacy fingerprint; direct conflicts.
	managedFirst := call("idem-managed-1", "")
	require.Equal(t, http.StatusOK, managedFirst.Code)
	require.Empty(t, managedFirst.Header().Get(service.DirectVideoDeliveryHeader))
	require.Equal(t, 2, calls)

	managedReplay := call("idem-managed-1", "managed")
	require.Equal(t, http.StatusOK, managedReplay.Code)
	require.Equal(t, "true", managedReplay.Header().Get("Idempotency-Replayed"))
	require.Equal(t, "managed", managedReplay.Header().Get(service.DirectVideoDeliveryHeader))
	require.Equal(t, 2, calls)

	managedVsDirect := call("idem-managed-1", "direct")
	require.Equal(t, http.StatusConflict, managedVsDirect.Code)
	require.Contains(t, managedVsDirect.Body.String(), "idempotency_conflict")
}

func TestManagedAudioStorageOutageReleasesClaimForSameIdempotencyKeyRetry(t *testing.T) {
	videoGuardDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoBatch{}, &model.Task{}))
	storageAvailable := false
	calls := 0
	r := gin.New()
	r.POST("/v1/media/tasks", func(c *gin.Context) {
		c.Set("id", 7)
		common.SetContextKey(c, constant.ContextKeyTokenId, 9)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(service.MediaTaskTypeContextKey, "audio")
		c.Set(service.MediaTaskRefContextKey, "audio-storage-retry-1")
		c.Request.Header.Set("Idempotency-Key", "audio-storage-retry-1")
		c.Next()
	}, VideoSubmissionGuard(), func(c *gin.Context) {
		calls++
		if !storageAvailable {
			c.Set(service.VideoSubmissionReleaseClaimKey, true)
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": "media_delivery_unavailable", "message": "managed media cloud storage unavailable"})
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": "queued"})
	})

	doPost := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{"model":"minimax-music-2.5","prompt":"piano"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Transient pre-dispatch 503 with VideoSubmissionReleaseClaimKey must release the claim row.
	first := doPost()
	require.Equal(t, http.StatusServiceUnavailable, first.Code)
	require.Equal(t, 1, calls)
	var count int64
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&count).Error)
	require.Zero(t, count, "transient storage outage must release unstarted managed submission claim")

	// Once storage recovers, retrying with the exact same Idempotency-Key succeeds cleanly.
	storageAvailable = true
	second := doPost()
	require.Equal(t, http.StatusAccepted, second.Code)
	require.Equal(t, 2, calls)
}
