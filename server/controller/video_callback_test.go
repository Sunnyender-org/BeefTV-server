package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVideoCallbackCannotPublishAnEarlierFallbackAttempt(t *testing.T) {
	db := setupArtifactControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.VideoSubmission{}, &model.VideoPoll{}, &model.VideoPollChannel{}, &model.VideoReconciliation{}, &model.VideoBatch{}, &model.VideoBatchItem{}, &model.Channel{}, &model.Log{}, &model.VideoQuotaProjection{}, &model.QuotaData{}))
	previousLogDB, previousRedis := model.LOG_DB, common.RedisEnabled
	model.LOG_DB, common.RedisEnabled = db, false
	t.Cleanup(func() { model.LOG_DB = previousLogDB; common.RedisEnabled = previousRedis })
	t.Cleanup(service.SetVideoCallbackSigningKeyForTest("attempt-callback-key"))
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://callback.test")
	task := &model.Task{TaskID: "task_fallback_callback", Platform: "54", UserId: 1, ChannelId: 702, Quota: 100, Status: model.TaskStatusSubmitting, Progress: "0%", PrivateData: model.TaskPrivateData{VideoSubmissionID: "fallback-http-sub", WalletMarket: model.WalletMarketDomestic, VideoSubmitAttempt: 1, VideoFaceFallback: &model.VideoFaceFallback{ChannelID: 701, UpstreamTaskID: "cgt-old"}}}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{ID: "fallback-http-sub", TaskID: task.ID, PublicTaskID: task.TaskID, UserID: 1, State: "accepted", ReservedQuota: 100, LogVersion: 1, PublishedLogVersion: 1}).Error)
	router := gin.New()
	router.POST("/api/task/video_callback/:task_id", VideoCallback)
	post := func(callback, upstream string) int {
		recorder := httptest.NewRecorder()
		parsed, err := url.Parse(callback)
		require.NoError(t, err)
		request := httptest.NewRequest(http.MethodPost, parsed.RequestURI(), strings.NewReader(`{"id":"`+upstream+`","status":"succeeded"}`))
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		return recorder.Code
	}
	old := service.VideoCallbackURL(task.TaskID)
	require.Equal(t, http.StatusConflict, post(old, "cgt-old"))
	require.Equal(t, http.StatusNotFound, post(old+"&attempt=1", "cgt-old"), "attempt must be covered by the signature")
	require.NoError(t, db.First(task, task.ID).Error)
	require.Equal(t, model.TaskStatusSubmitting, task.Status)
	require.Empty(t, task.PrivateData.UpstreamTaskID)
	callback := service.VideoCallbackURLForAttempt(task.TaskID, 1)
	require.Equal(t, http.StatusOK, post(callback, "cgt-new"))
	require.Equal(t, http.StatusOK, post(callback, "cgt-new"))
	require.NoError(t, db.First(task, task.ID).Error)
	require.Equal(t, "cgt-new", task.GetUpstreamTaskID())
	require.EqualValues(t, model.TaskStatusNotStart, task.Status)
	var count int64
	require.NoError(t, db.Model(&model.VideoReconciliation{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestVideoCallbackHTTPContract(t *testing.T) {
	db := setupArtifactControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.VideoSubmission{}, &model.VideoPoll{}, &model.VideoPollChannel{}, &model.VideoReconciliation{}, &model.VideoBatch{}, &model.VideoBatchItem{}, &model.Channel{}, &model.Log{}, &model.VideoQuotaProjection{}, &model.QuotaData{}))
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	previousLogDB := model.LOG_DB
	model.LOG_DB = db
	previousBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled = previousRedis
		model.LOG_DB = previousLogDB
		common.BatchUpdateEnabled = previousBatch
	})

	restoreKey := service.SetVideoCallbackSigningKeyForTest("unit-test-callback-key")
	t.Cleanup(restoreKey)

	task := &model.Task{
		TaskID: "task_callback_http", Platform: "54", UserId: 1, ChannelId: 254, Quota: 1000,
		Status: model.TaskStatusSubmitting, Progress: "0%", SubmitTime: time.Now().Unix(),
		PrivateData: model.TaskPrivateData{VideoSubmissionID: "sub-http-1", WalletMarket: model.WalletMarketDomestic},
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub-http-1", PublicTaskID: task.TaskID, TaskID: task.ID, UserID: 1, State: "submitting",
		ReservedQuota: 1000, LogVersion: 1, PublishedLogVersion: 1,
	}).Error)

	router := gin.New()
	router.POST("/api/task/video_callback/:task_id", VideoCallback)
	post := func(path, body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		return recorder
	}
	signedPath := func(taskID, signature string) string {
		return service.VideoCallbackPath + taskID + "?sig=" + signature
	}
	signature := service.SignVideoCallbackTaskID(task.TaskID)
	require.NotEmpty(t, signature)

	// An unsigned caller learns nothing, not even whether the task exists.
	require.Equal(t, http.StatusNotFound, post(service.VideoCallbackPath+task.TaskID, `{"id":"cgt-http-1"}`).Code)
	require.Equal(t, http.StatusNotFound, post(signedPath(task.TaskID, "forged"), `{"id":"cgt-http-1"}`).Code)
	require.Equal(t, http.StatusNotFound, post(signedPath("task_absent", service.SignVideoCallbackTaskID("task_absent")), `{"id":"cgt-http-1"}`).Code)

	// A signed callback without an upstream id cannot attach anything.
	require.Equal(t, http.StatusBadRequest, post(signedPath(task.TaskID, signature), `{"status":"completed"}`).Code)

	accepted := post(signedPath(task.TaskID, signature), `{"id":"cgt-http-1","status":"completed","object":"video.generation"}`)
	require.Equal(t, http.StatusOK, accepted.Code, accepted.Body.String())

	var stored model.Task
	require.NoError(t, db.First(&stored, task.ID).Error)
	require.Equal(t, model.TaskStatusNotStart, stored.Status)
	require.Equal(t, "cgt-http-1", stored.PrivateData.UpstreamTaskID)

	var poll model.VideoPoll
	require.NoError(t, db.First(&poll, "task_id = ?", task.ID).Error)
	require.True(t, poll.Active)

	// Attaching must catch the submission's log history up, exactly like the
	// synchronous path: log_version ahead of published_log_version is what the
	// video-health backlog metric reports as pending billing logs.
	var submission model.VideoSubmission
	require.NoError(t, db.First(&submission, "id = ?", "sub-http-1").Error)
	require.Equal(t, 2, submission.LogVersion)
	require.Equal(t, 2, submission.PublishedLogVersion)

	// Repeats are ack'd, and a different identity is refused without reassigning.
	require.Equal(t, http.StatusOK, post(signedPath(task.TaskID, signature), `{"id":"cgt-http-1","status":"completed"}`).Code)
	require.Equal(t, http.StatusConflict, post(signedPath(task.TaskID, signature), `{"id":"cgt-http-other","status":"completed"}`).Code)
	require.NoError(t, db.First(&stored, task.ID).Error)
	require.Equal(t, "cgt-http-1", stored.PrivateData.UpstreamTaskID)
}

func TestProviderCallbackAndMultiProviderEnvelopesWakePolls(t *testing.T) {
	db := setupArtifactControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.VideoSubmission{}, &model.VideoPoll{}, &model.VideoPollChannel{}, &model.VideoReconciliation{}, &model.VideoBatch{}, &model.VideoBatchItem{}, &model.Channel{}, &model.Log{}, &model.VideoQuotaProjection{}, &model.QuotaData{}))
	previousRedis, previousLogDB, previousBatch := common.RedisEnabled, model.LOG_DB, common.BatchUpdateEnabled
	common.RedisEnabled, model.LOG_DB, common.BatchUpdateEnabled = false, db, false
	t.Cleanup(func() {
		common.RedisEnabled, model.LOG_DB, common.BatchUpdateEnabled = previousRedis, previousLogDB, previousBatch
		service.ResetChannelCallbackStateForTest()
	})
	t.Cleanup(service.SetVideoCallbackSigningKeyForTest("provider-http-test-key"))

	router := gin.New()
	router.POST("/api/task/video_callback/:task_id", VideoCallback)
	router.POST("/api/task/provider_callback/:provider", ProviderCallback)

	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. MiniMax / Hailuo URL verification handshake echoes challenge on signed URL.
	mmSig := service.SignVideoCallbackTaskID("task_mm_1")
	handshake := post(service.VideoCallbackPath+"task_mm_1?sig="+mmSig, `{"challenge":"hailuo-ping-1"}`)
	require.Equal(t, http.StatusOK, handshake.Code)
	require.JSONEq(t, `{"challenge":"hailuo-ping-1"}`, handshake.Body.String())

	// 2. Kling / fal.ai completion payload wakes an already-accepted IN_PROGRESS task.
	inProg := &model.Task{
		TaskID:    "task_fal_woken",
		Platform:  "66",
		UserId:    1,
		ChannelId: 660,
		Quota:     500,
		Status:    model.TaskStatusInProgress,
		Progress:  "50%",
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "fal-req-live-1",
			WalletMarket:   model.WalletMarketDomestic,
		},
	}
	require.NoError(t, db.Create(inProg).Error)
	future := time.Now().Add(4 * time.Minute).UnixMilli()
	require.NoError(t, db.Create(&model.VideoPoll{
		TaskID: inProg.ID, ChannelID: 660, NextPollAt: future, Failures: 3, Active: true,
	}).Error)

	falSig := service.SignVideoCallbackTaskID(inProg.TaskID)
	wokeResp := post(service.VideoCallbackPath+inProg.TaskID+"?sig="+falSig, `{"request_id":"fal-req-live-1","status":"OK"}`)
	require.Equal(t, http.StatusOK, wokeResp.Code, wokeResp.Body.String())

	var falPoll model.VideoPoll
	require.NoError(t, db.First(&falPoll, "task_id = ?", inProg.ID).Error)
	require.LessOrEqual(t, falPoll.NextPollAt, time.Now().UnixMilli()+1000)
	require.Zero(t, falPoll.Failures)
	require.True(t, service.ChannelHasRecentCallback(660, time.Now()))

	// 3. ProviderCallback rejects unsigned/forged requests and ignores non-task VOD events.
	vodSig := service.SignProviderCallbackRoute("vod")
	vodPath := service.ProviderCallbackPath + "vod?sig=" + vodSig
	require.Equal(t, http.StatusNotFound, post(service.ProviderCallbackPath+"vod", `{"EventType":"AigcVideoTaskComplete"}`).Code)
	require.Equal(t, http.StatusNotFound, post(service.ProviderCallbackPath+"vod?sig=forged", `{"EventType":"AigcVideoTaskComplete"}`).Code)

	ignoredUpload := post(vodPath, `{"EventType":"UploadMediaComplete","UploadMediaCompleteEvent":{"FileId":"f1"}}`)
	require.Equal(t, http.StatusOK, ignoredUpload.Code)
	require.Contains(t, ignoredUpload.Body.String(), `"ignored":true`)

	// 4. ProviderCallback rescues/attaches a VOD video task via signed SessionContext.
	vodVideo := &model.Task{
		TaskID:    "task_vod_subapp_1",
		Platform:  "23",
		UserId:    1,
		ChannelId: 486,
		Quota:     800,
		Status:    model.TaskStatusSubmitting,
		Progress:  "0%",
		PrivateData: model.TaskPrivateData{
			VideoSubmissionID: "sub-vod-1",
			WalletMarket:      model.WalletMarketEnterprise,
		},
	}
	require.NoError(t, db.Create(vodVideo).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub-vod-1", PublicTaskID: vodVideo.TaskID, TaskID: vodVideo.ID, UserID: 1,
		State: "submitting", ReservedQuota: 800, LogVersion: 1, PublishedLogVersion: 1,
	}).Error)

	ctxToken := service.SignedTaskCallbackContext(vodVideo.TaskID, 0)
	vodVideoResp := post(vodPath, `{"EventHandle":"handle-vid-1","EventType":"AigcVideoTaskComplete","AigcVideoCompleteEvent":{"TaskId":"vod-up-vid-1","Status":"FINISH","SessionContext":"`+ctxToken+`"}}`)
	require.Equal(t, http.StatusOK, vodVideoResp.Code, vodVideoResp.Body.String())

	var reloadedVOD model.Task
	require.NoError(t, db.First(&reloadedVOD, vodVideo.ID).Error)
	require.Equal(t, "vod-up-vid-1", reloadedVOD.PrivateData.UpstreamTaskID)
	require.Equal(t, model.TaskStatusNotStart, reloadedVOD.Status)
	require.True(t, service.ChannelHasRecentCallback(486, time.Now()))

	// 5. ProviderCallback wakes a VOD image task via real Tencent EventContent (AigcImageCompleteEvent),
	//    both with signed SessionContext and without SessionContext.
	vodImage := &model.Task{
		TaskID:    "task_vod_img_subapp",
		Platform:  "sync_image",
		UserId:    1,
		ChannelId: 455,
		Status:    model.TaskStatusInProgress,
		Progress:  "0%",
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "1400000001-AigcImageTask-7",
			ImageRecovery:  &model.ImageRecovery{OutputCount: 1, ModelName: "OG"},
		},
	}
	require.NoError(t, db.Create(vodImage).Error)
	require.NoError(t, db.Create(&model.VideoPoll{
		TaskID: vodImage.ID, ChannelID: 455, NextPollAt: future, Failures: 1, Active: true,
	}).Error)

	vodImgResp := post(vodPath, `{"EventHandle":"handle-img-7","EventType":"AigcImageTaskComplete","AigcImageCompleteEvent":{"TaskId":"1400000001-AigcImageTask-7","Status":"FINISH"}}`)
	require.Equal(t, http.StatusOK, vodImgResp.Code, vodImgResp.Body.String())
	require.Contains(t, vodImgResp.Body.String(), `"woke":true`)

	var imgPoll model.VideoPoll
	require.NoError(t, db.First(&imgPoll, "task_id = ?", vodImage.ID).Error)
	require.LessOrEqual(t, imgPoll.NextPollAt, time.Now().UnixMilli()+1000)
	require.Zero(t, imgPoll.Failures)
	require.True(t, service.ChannelHasRecentCallback(455, time.Now()))

	// 6. ProviderCallback also wakes an already-accepted VOD image task when SessionContext IS present (exact live channel 455 PUSH path without EventHandle).
	require.NoError(t, db.Model(&model.VideoPoll{}).Where("task_id = ?", vodImage.ID).Updates(map[string]any{"next_poll_at": future, "failures": 2}).Error)
	imgCtxToken := service.SignedTaskCallbackContext(vodImage.TaskID, 0)
	vodImgSignedResp := post(vodPath, `{"EventType":"AigcImageTaskComplete","AigcImageCompleteEvent":{"TaskId":"1400000001-AigcImageTask-7","Status":"FINISH","SessionContext":"`+imgCtxToken+`"}}`)
	require.Equal(t, http.StatusOK, vodImgSignedResp.Code, vodImgSignedResp.Body.String())
	require.NoError(t, db.First(&imgPoll, "task_id = ?", vodImage.ID).Error)
	require.LessOrEqual(t, imgPoll.NextPollAt, time.Now().UnixMilli()+1000)
	require.Zero(t, imgPoll.Failures)

	// 7. Unknown/unsupported VOD EventType without TaskId returns 200 ignored cleanly instead of 400.
	unknownAudioResp := post(vodPath, `{"EventType":"AigcAudioTaskComplete","SomeFutureAudioEvent":{"FileId":"audio-1"}}`)
	require.Equal(t, http.StatusOK, unknownAudioResp.Code, unknownAudioResp.Body.String())
	require.Contains(t, unknownAudioResp.Body.String(), `"ignored":true`)
}

func TestGetProviderCallbackURLsRootAuthAndVODRoundTrip(t *testing.T) {
	db := setupArtifactControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.VideoSubmission{}, &model.VideoPoll{}, &model.VideoPollChannel{}, &model.VideoReconciliation{}, &model.VideoBatch{}, &model.VideoBatchItem{}, &model.Channel{}, &model.Log{}, &model.VideoQuotaProjection{}, &model.QuotaData{}))
	previousRedis, previousLogDB, previousBatch := common.RedisEnabled, model.LOG_DB, common.BatchUpdateEnabled
	common.RedisEnabled, model.LOG_DB, common.BatchUpdateEnabled = false, db, false
	t.Cleanup(func() {
		common.RedisEnabled, model.LOG_DB, common.BatchUpdateEnabled = previousRedis, previousLogDB, previousBatch
		service.ResetChannelCallbackStateForTest()
	})
	t.Cleanup(service.SetVideoCallbackSigningKeyForTest("root-provisioning-callback-key"))
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://callback-provision.test")

	for id, role := range map[int]int{1: common.RoleCommonUser, 10: common.RoleAdminUser, 99: common.RoleRootUser} {
		if id == 1 {
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", id).Updates(map[string]any{"role": role, "status": common.UserStatusEnabled}).Error)
		} else {
			require.NoError(t, db.Create(&model.User{Id: id, Username: fmt.Sprintf("cb-op-%d", id), AffCode: fmt.Sprintf("cb%d", id), Role: role, Status: common.UserStatusEnabled}).Error)
		}
	}

	router := gin.New()
	router.Use(sessions.Sessions("session", cookie.NewStore([]byte("synthetic-provider-cb-session"))))
	router.GET("/test-login/:id", func(c *gin.Context) {
		var id int
		_, err := fmt.Sscanf(c.Param("id"), "%d", &id)
		require.NoError(t, err)
		s := sessions.Default(c)
		s.Set("id", id)
		require.NoError(t, s.Save())
		c.Status(http.StatusNoContent)
	})
	router.GET("/api/task/provider_callbacks", middleware.RootAuth(), GetProviderCallbackURLs)
	router.POST("/api/task/provider_callback/:provider", ProviderCallback)

	getCallbacks := func(userID int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/task/provider_callbacks", nil)
		req.Header.Set("New-Api-User", fmt.Sprint(userID))
		if userID > 0 {
			login := httptest.NewRecorder()
			router.ServeHTTP(login, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/test-login/%d", userID), nil))
			req.AddCookie(login.Result().Cookies()[0])
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Non-root users must never see signed provider callback URLs.
	for _, userID := range []int{0, 1, 10} {
		denied := getCallbacks(userID)
		var resp struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(denied.Body.Bytes(), &resp))
		require.False(t, resp.Success, denied.Body.String())
		require.NotContains(t, denied.Body.String(), "sig=")
	}

	rootResp := getCallbacks(99)
	require.Equal(t, http.StatusOK, rootResp.Code, rootResp.Body.String())
	require.Equal(t, "no-store", rootResp.Header().Get("Cache-Control"))

	oldServerAddr := system_setting.ServerAddress
	system_setting.ServerAddress = ""
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "")
	unconfiguredResp := getCallbacks(99)
	require.Equal(t, http.StatusServiceUnavailable, unconfiguredResp.Code, unconfiguredResp.Body.String())
	system_setting.ServerAddress = oldServerAddr
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://gateway.example.test")

	var payload struct {
		Success bool              `json:"success"`
		Data    map[string]string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rootResp.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	require.NotEmpty(t, payload.Data["vod"])
	require.NotEmpty(t, payload.Data["mps"])

	vodTask := &model.Task{
		TaskID:    "task_vod_roundtrip_1",
		Platform:  "23",
		UserId:    1,
		ChannelId: 486,
		Quota:     600,
		Status:    model.TaskStatusSubmitting,
		Progress:  "0%",
		PrivateData: model.TaskPrivateData{
			VideoSubmissionID: "sub-vod-roundtrip-1",
			WalletMarket:      model.WalletMarketEnterprise,
		},
	}
	require.NoError(t, db.Create(vodTask).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub-vod-roundtrip-1", PublicTaskID: vodTask.TaskID, TaskID: vodTask.ID, UserID: 1,
		State: "submitting", ReservedQuota: 600, LogVersion: 1, PublishedLogVersion: 1,
	}).Error)

	parsedVODURL, err := url.Parse(payload.Data["vod"])
	require.NoError(t, err)
	ctxToken := service.SignedTaskCallbackContext(vodTask.TaskID, 0)
	webhookBody := `{"EventType":"AigcVideoTaskComplete","AigcVideoTask":{"TaskId":"vod-rt-up-1","Status":"FINISH","SessionContext":"` + ctxToken + `"}}`
	webhookReq := httptest.NewRequest(http.MethodPost, parsedVODURL.RequestURI(), strings.NewReader(webhookBody))
	webhookReq.Header.Set("Content-Type", "application/json")
	webhookRec := httptest.NewRecorder()
	router.ServeHTTP(webhookRec, webhookReq)
	require.Equal(t, http.StatusOK, webhookRec.Code, webhookRec.Body.String())

	var stored model.Task
	require.NoError(t, db.First(&stored, vodTask.ID).Error)
	require.Equal(t, "vod-rt-up-1", stored.PrivateData.UpstreamTaskID)
	require.Equal(t, model.TaskStatusNotStart, stored.Status)
}
