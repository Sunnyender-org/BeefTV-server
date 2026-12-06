package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestBeefTVDesktopMediaRotationRecoversVideoAndImageAcrossRevokedToken(t *testing.T) {
	service.ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(service.ResetMediaTaskNotFoundGuardForTest)
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("ARTIFACT_STORAGE_PATH", t.TempDir())

	prevRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = prevRedis })

	db := setupBeefTVControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Token{},
		&model.DesktopAuthDevice{},
		&model.UserWallet{},
		&model.Task{},
		&model.VideoSubmission{},
		&model.VideoBatch{},
		&model.VideoDelivery{},
		&model.ImageSubmission{},
	))

	cosAPI := &cosControllerAPI{}
	t.Cleanup(service.SetCOSVideoStoreForTest(service.NewCOSVideoStoreWithClients(cosAPI, cosAPI, "beeftv-video-1234567890")))

	user1 := &model.User{Id: 901, Username: "desktop_user_1", AffCode: "aff901", Status: common.UserStatusEnabled, Group: service.EnterpriseUserGroup}
	user2 := &model.User{Id: 902, Username: "desktop_user_2", AffCode: "aff902", Status: common.UserStatusEnabled, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(user1).Error)
	require.NoError(t, db.Create(user2).Error)
	for _, uid := range []int{user1.Id, user2.Id} {
		require.NoError(t, db.Create(&model.UserWallet{UserID: uid, Market: model.WalletMarketEnterprise, Quota: 10_000_000}).Error)
	}

	makeToken := func(uid int, key, name string, desktop bool) *model.Token {
		tok := &model.Token{
			UserId:         uid,
			Key:            key,
			Status:         common.TokenStatusEnabled,
			Name:           name,
			ExpiredTime:    -1,
			UnlimitedQuota: true,
			Group:          service.EnterpriseUserGroup,
			SiteScope:      model.WalletMarketEnterprise,
		}
		require.NoError(t, db.Create(tok).Error)
		if desktop {
			dev := &model.DesktopAuthDevice{
				DeviceCodeHash: fmt.Sprintf("hash-%d-%s", tok.Id, key),
				UserCode:       fmt.Sprintf("UC-%04d", tok.Id),
				ClientId:       model.DesktopAuthBeefTVClientID,
				Status:         model.DesktopAuthStatusConsumed,
				UserId:         uid,
				TokenId:        tok.Id,
				Market:         model.WalletMarketEnterprise,
				EntryHost:      "beeftv.cn",
				ExpiresTime:    time.Now().Add(time.Hour).Unix(),
			}
			require.NoError(t, db.Create(dev).Error)
		}
		return tok
	}

	desktopA := makeToken(user1.Id, strings.Repeat("a", 48), "BeefTV - Mac-1", true)
	desktopB := makeToken(user1.Id, strings.Repeat("b", 48), "BeefTV - Mac-2", true)
	desktopUser2 := makeToken(user2.Id, strings.Repeat("c", 48), "BeefTV - OtherUser", true)
	manual1 := makeToken(user1.Id, strings.Repeat("m", 48), "Manual Key 1", false)
	manual2 := makeToken(user1.Id, strings.Repeat("n", 48), "Manual Key 2", false)

	var videoSubmitCalls atomic.Int32
	var imageSubmitCalls atomic.Int32
	cosKey := common.COSPrimaryVideoPrefix + "0d9b5b82f6a540dd8ec9d6a1dd85aadc"
	r := gin.New()
	r.POST("/v1/media/tasks",
		middleware.MediaTaskEnvelope(),
		middleware.TokenAuth(),
		middleware.MediaTaskSubmissionGuard(),
		func(c *gin.Context) {
			if c.GetString(service.MediaTaskTypeContextKey) == "image" {
				imageSubmitCalls.Add(1)
				subID := c.GetString("image_submission_id")
				require.NotEmpty(t, subID)
				imgTask := model.Task{
					TaskID:     model.GenerateTaskID(),
					Platform:   constant.TaskPlatformSyncImage,
					UserId:     c.GetInt("id"),
					SiteMarket: model.WalletMarketEnterprise,
					Status:     model.TaskStatusSuccess,
					Quota:      1000,
					SubmitTime: time.Now().Unix(),
					FinishTime: time.Now().Unix(),
					Properties: model.Properties{OriginModelName: "seedream-4.5"},
					PrivateData: model.TaskPrivateData{
						TokenId:      c.GetInt("token_id"),
						WalletMarket: model.WalletMarketEnterprise,
						BillingState: model.TaskBillingSettled,
					},
				}
				require.NoError(t, db.Create(&imgTask).Error)
				require.NoError(t, db.Model(&model.ImageSubmission{}).Where("id = ?", subID).Update("task_id", imgTask.TaskID).Error)
				c.JSON(http.StatusOK, gin.H{"data": []gin.H{{"url": "https://img.example/ok.png"}}})
				return
			}
			videoSubmitCalls.Add(1)
			rawSub, ok := c.Get(service.VideoSubmissionContextKey)
			require.True(t, ok)
			sub := rawSub.(*model.VideoSubmission)
			task := model.Task{
				TaskID:     sub.PublicTaskID,
				Platform:   model.DoubaoVideoTaskPlatform(),
				UserId:     sub.UserID,
				SiteMarket: model.WalletMarketEnterprise,
				Status:     model.TaskStatusSuccess,
				Quota:      500000,
				SubmitTime: time.Now().Unix(),
				FinishTime: time.Now().Unix(),
				Properties: model.Properties{OriginModelName: "seedance-2.5"},
				PrivateData: model.TaskPrivateData{
					TokenId:            sub.TokenID,
					WalletMarket:       model.WalletMarketEnterprise,
					VideoSubmissionID:  sub.ID,
					BillingState:       model.TaskBillingSettled,
					ResultObjectKey:    cosKey,
					VideoDeliveryState: "ready",
				},
			}
			require.NoError(t, db.Create(&task).Error)
			require.NoError(t, db.Model(sub).Update("task_id", task.ID).Error)
			sub.TaskID = task.ID
			require.NoError(t, db.Create(&model.VideoDelivery{
				TaskID: task.ID, ObjectKey: cosKey, State: "ready", Bytes: 9260726,
			}).Error)
			c.JSON(http.StatusOK, gin.H{"id": task.TaskID, "status": "queued"})
		},
	)
	r.GET("/v1/media/tasks/*task_ref", middleware.TokenAuth(), GetMediaTask)
	r.GET("/v1/videos/:task_id/content", middleware.TokenAuth(), VideoProxy)
	r.GET("/v1/media-upscale/tasks/:task_id", middleware.TokenAuth(), GetFalUpscaleTask)
	r.GET("/v1/video-subtitle-erase/tasks/:task_id", middleware.TokenAuth(), GetMPSSubtitleEraseTask)

	doReq := func(method, path string, tok *model.Token, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://beeftv.cn"+path, bytes.NewReader(body))
		req.Host = "beeftv.cn"
		req.Header.Set("Authorization", "Bearer sk-"+tok.Key)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	desktopRef := "28093222-5fc9-5fab-ae41-09ab0602fe80"
	submitBody, err := json.Marshal(map[string]any{
		"task_ref":   desktopRef,
		"media_type": "video",
		"model":      "seedance-2.5",
		"operation":  "text_to_video",
		"input":      map[string]any{"prompt": "night street tracking shot"},
	})
	require.NoError(t, err)

	// 1. Desktop token A submits the task.
	submitW := doReq(http.MethodPost, "/v1/media/tasks", desktopA, submitBody)
	require.Equal(t, http.StatusAccepted, submitW.Code, submitW.Body.String())
	desktopTaskID := gjson.Get(submitW.Body.String(), "task_id").String()
	require.NotEmpty(t, desktopTaskID)
	require.Equal(t, int32(1), videoSubmitCalls.Load())

	// 2. Revoke desktop token A (just like DELETE /v1/beeftv/connection).
	require.NoError(t, model.DeleteTokenById(desktopA.Id, user1.Id, model.WalletMarketEnterprise))
	revokedW := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(desktopRef)+"?media_type=video", desktopA, nil)
	require.Equal(t, http.StatusUnauthorized, revokedW.Code)

	// 3. Reconnected same-user desktop token B immediately retrieves the COS result.
	recoveredW := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(desktopRef)+"?media_type=video", desktopB, nil)
	require.Equal(t, http.StatusOK, recoveredW.Code, recoveredW.Body.String())
	require.Equal(t, "completed", gjson.Get(recoveredW.Body.String(), "status").String())
	require.Equal(t, desktopTaskID, gjson.Get(recoveredW.Body.String(), "task_id").String())
	require.Contains(t, gjson.Get(recoveredW.Body.String(), "outputs.0.url").String(), "cos.ap-guangzhou.myqcloud.com")

	// 4. Desktop token B can also fetch /v1/videos/:task_id/content directly (even for Seedance).
	contentW := doReq(http.MethodGet, "/v1/videos/"+desktopTaskID+"/content", desktopB, nil)
	require.Equal(t, http.StatusFound, contentW.Code, contentW.Body.String())
	require.Contains(t, contentW.Header().Get("Location"), "cos.ap-guangzhou.myqcloud.com")

	// 5. Desktop token B replaying POST /v1/media/tasks with the same task_ref does NOT double-charge.
	replayW := doReq(http.MethodPost, "/v1/media/tasks", desktopB, submitBody)
	require.Equal(t, http.StatusAccepted, replayW.Code, replayW.Body.String())
	require.Equal(t, "true", replayW.Header().Get("Idempotency-Replayed"))
	require.Equal(t, int32(1), videoSubmitCalls.Load(), "rotated desktop token replay must never submit twice")

	// 6. Pre-deploy legacy token-scoped desktop submissions (>20 connections ago!) are recoverable
	// on GET AND deduplicated on normal POST replay (never double-charged), while changed bodies 409.
	preDeployTok := makeToken(user1.Id, strings.Repeat("p", 48), "BeefTV - PreDeploy", false)
	legacyVideoRef := "legacy-predeploy-video-ref"
	legacyVideoBody, err := json.Marshal(map[string]any{
		"task_ref":   legacyVideoRef,
		"media_type": "video",
		"model":      "seedance-2.5",
		"operation":  "text_to_video",
		"input":      map[string]any{"prompt": "pre-deploy desktop video"},
	})
	require.NoError(t, err)
	legacyVideoSubmitW := doReq(http.MethodPost, "/v1/media/tasks", preDeployTok, legacyVideoBody)
	require.Equal(t, http.StatusAccepted, legacyVideoSubmitW.Code, legacyVideoSubmitW.Body.String())
	legacyVideoTaskID := gjson.Get(legacyVideoSubmitW.Body.String(), "task_id").String()
	require.NotEmpty(t, legacyVideoTaskID)

	legacyImgRef := "legacy-predeploy-image-ref"
	legacyImgBody, err := json.Marshal(map[string]any{
		"task_ref":   legacyImgRef,
		"media_type": "image",
		"model":      "seedream-4.5",
		"operation":  "generate",
		"input":      map[string]any{"prompt": "pre-deploy desktop image"},
	})
	require.NoError(t, err)
	legacyImgSubmitW := doReq(http.MethodPost, "/v1/media/tasks", preDeployTok, legacyImgBody)
	require.Equal(t, http.StatusAccepted, legacyImgSubmitW.Code, legacyImgSubmitW.Body.String())
	require.Equal(t, int32(1), imageSubmitCalls.Load())

	// Mark preDeployTok as a historical desktop device, add 25 newer desktop devices (>20), and revoke preDeployTok.
	require.NoError(t, db.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "hash-predeploy", UserCode: "UC-PRE0", ClientId: model.DesktopAuthBeefTVClientID,
		Status: model.DesktopAuthStatusConsumed, UserId: user1.Id, TokenId: preDeployTok.Id,
		Market: model.WalletMarketEnterprise, EntryHost: "beeftv.app", ExpiresTime: time.Now().Add(time.Hour).Unix(),
	}).Error)
	for i := 0; i < 25; i++ {
		_ = makeToken(user1.Id, fmt.Sprintf("z%047d", i), fmt.Sprintf("BeefTV - History-%d", i), true)
	}
	require.NoError(t, model.DeleteTokenById(preDeployTok.Id, user1.Id, model.WalletMarketEnterprise))

	// GET recovers both pre-deploy legacy video and image even with >20 newer desktop devices.
	legacyVideoW := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(legacyVideoRef)+"?media_type=video", desktopB, nil)
	require.Equal(t, http.StatusOK, legacyVideoW.Code, legacyVideoW.Body.String())
	require.Equal(t, "completed", gjson.Get(legacyVideoW.Body.String(), "status").String())
	require.Equal(t, legacyVideoTaskID, gjson.Get(legacyVideoW.Body.String(), "task_id").String())

	legacyImgW := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(legacyImgRef)+"?media_type=image", desktopB, nil)
	require.Equal(t, http.StatusOK, legacyImgW.Code, legacyImgW.Body.String())
	require.Equal(t, legacyImgRef, gjson.Get(legacyImgW.Body.String(), "task_ref").String())

	// Normal (non-exhausted) POST replay of pre-deploy legacy video & image by desktopB MUST NOT double-charge.
	videoCallsBeforeLegacyReplay := videoSubmitCalls.Load()
	legacyVideoReplayW := doReq(http.MethodPost, "/v1/media/tasks", desktopB, legacyVideoBody)
	require.Equal(t, http.StatusAccepted, legacyVideoReplayW.Code, legacyVideoReplayW.Body.String())
	require.Equal(t, "true", legacyVideoReplayW.Header().Get("Idempotency-Replayed"))
	require.Equal(t, videoCallsBeforeLegacyReplay, videoSubmitCalls.Load(), "legacy desktop video POST replay must not submit twice")

	legacyImgReplayW := doReq(http.MethodPost, "/v1/media/tasks", desktopB, legacyImgBody)
	require.Equal(t, http.StatusAccepted, legacyImgReplayW.Code, legacyImgReplayW.Body.String())
	require.Equal(t, int32(1), imageSubmitCalls.Load(), "legacy desktop image POST replay must not submit twice")

	// Changed body on legacy video & image task_ref MUST return 409 idempotency_conflict.
	changedLegacyVideoBody, _ := json.Marshal(map[string]any{
		"task_ref": legacyVideoRef, "media_type": "video", "model": "seedance-2.5",
		"operation": "text_to_video", "input": map[string]any{"prompt": "DIFFERENT PROMPT"},
	})
	conflictVideoW := doReq(http.MethodPost, "/v1/media/tasks", desktopB, changedLegacyVideoBody)
	require.Equal(t, http.StatusConflict, conflictVideoW.Code, conflictVideoW.Body.String())

	changedLegacyImgBody, _ := json.Marshal(map[string]any{
		"task_ref": legacyImgRef, "media_type": "image", "model": "seedream-4.5",
		"operation": "generate", "input": map[string]any{"prompt": "DIFFERENT IMAGE PROMPT"},
	})
	conflictImgW := doReq(http.MethodPost, "/v1/media/tasks", desktopB, changedLegacyImgBody)
	require.Equal(t, http.StatusConflict, conflictImgW.Code, conflictImgW.Body.String())

	// 6b. Direct upscale & subtitle-erase task routes allow rotated desktop token B while blocking manual keys.
	upscaleTask := model.Task{
		TaskID: "task_upscale_desktop_1", Platform: constant.TaskPlatformFalUpscale, UserId: user1.Id,
		SiteMarket: model.WalletMarketEnterprise, Status: model.TaskStatusSuccess,
		Properties:  model.Properties{OriginModelName: "topaz-video"},
		PrivateData: model.TaskPrivateData{TokenId: desktopA.Id, WalletMarket: model.WalletMarketEnterprise},
	}
	mpsTask := model.Task{
		TaskID: "task_mps_desktop_1", Platform: constant.TaskPlatformMPSSubtitleErase, UserId: user1.Id,
		SiteMarket: model.WalletMarketEnterprise, Status: model.TaskStatusSuccess,
		Properties:  model.Properties{OriginModelName: "mps-subtitle-erase"},
		PrivateData: model.TaskPrivateData{TokenId: desktopA.Id, WalletMarket: model.WalletMarketEnterprise},
	}
	require.NoError(t, db.Create(&upscaleTask).Error)
	require.NoError(t, db.Create(&mpsTask).Error)
	require.Equal(t, http.StatusOK, doReq(http.MethodGet, "/v1/media-upscale/tasks/"+upscaleTask.TaskID, desktopB, nil).Code)
	require.Equal(t, http.StatusNotFound, doReq(http.MethodGet, "/v1/media-upscale/tasks/"+upscaleTask.TaskID, manual1, nil).Code)
	require.Equal(t, http.StatusOK, doReq(http.MethodGet, "/v1/video-subtitle-erase/tasks/"+mpsTask.TaskID, desktopB, nil).Code)
	require.Equal(t, http.StatusNotFound, doReq(http.MethodGet, "/v1/video-subtitle-erase/tasks/"+mpsTask.TaskID, manual1, nil).Code)

	// 7. Cross-user desktop token C MUST NOT access user 1's video or content.
	otherUserW := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(desktopRef)+"?media_type=video", desktopUser2, nil)
	require.Equal(t, http.StatusNotFound, otherUserW.Code)
	otherContentW := doReq(http.MethodGet, "/v1/videos/"+desktopTaskID+"/content", desktopUser2, nil)
	require.Equal(t, http.StatusNotFound, otherContentW.Code)

	// 8. Same-user manual Open API key MUST NOT access desktop tasks, and desktop token MUST NOT access manual Open API tasks.
	manualReadsDesktopW := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(desktopRef)+"?media_type=video", manual1, nil)
	require.Equal(t, http.StatusNotFound, manualReadsDesktopW.Code)
	manualContentW := doReq(http.MethodGet, "/v1/videos/"+desktopTaskID+"/content", manual1, nil)
	require.Equal(t, http.StatusNotFound, manualContentW.Code)

	manualRef := "manual-openapi-video-ref"
	manualBody, err := json.Marshal(map[string]any{
		"task_ref":   manualRef,
		"media_type": "video",
		"model":      "seedance-2.5",
		"operation":  "text_to_video",
		"input":      map[string]any{"prompt": "manual api task"},
	})
	require.NoError(t, err)
	manualSubmitW := doReq(http.MethodPost, "/v1/media/tasks", manual1, manualBody)
	require.Equal(t, http.StatusAccepted, manualSubmitW.Code, manualSubmitW.Body.String())
	manualTaskID := gjson.Get(manualSubmitW.Body.String(), "task_id").String()

	desktopReadsManualW := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(manualRef)+"?media_type=video", desktopB, nil)
	require.Equal(t, http.StatusNotFound, desktopReadsManualW.Code)
	desktopManualContentW := doReq(http.MethodGet, "/v1/videos/"+manualTaskID+"/content", desktopB, nil)
	require.Equal(t, http.StatusNotFound, desktopManualContentW.Code)
	manual2ReadsManual1W := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(manualRef)+"?media_type=video", manual2, nil)
	require.Equal(t, http.StatusNotFound, manual2ReadsManual1W.Code)

	// 9. Exhausted same-user desktop token B can still read & replay tasks submitted by revoked desktop token A.
	desktopBExhausted := makeToken(user1.Id, strings.Repeat("e", 48), "BeefTV - Mac-Exhausted", true)
	require.NoError(t, db.Model(desktopBExhausted).Updates(map[string]any{"unlimited_quota": false, "remain_quota": 0, "status": common.TokenStatusExhausted}).Error)
	exhaustedReadW := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(desktopRef)+"?media_type=video", desktopBExhausted, nil)
	require.Equal(t, http.StatusOK, exhaustedReadW.Code, exhaustedReadW.Body.String())
	require.Equal(t, "completed", gjson.Get(exhaustedReadW.Body.String(), "status").String())
	beforeExhausted := videoSubmitCalls.Load()
	exhaustedReplayW := doReq(http.MethodPost, "/v1/media/tasks", desktopBExhausted, submitBody)
	require.Equal(t, http.StatusAccepted, exhaustedReplayW.Code, exhaustedReplayW.Body.String())
	require.Equal(t, "true", exhaustedReplayW.Header().Get("Idempotency-Replayed"))
	require.Equal(t, beforeExhausted, videoSubmitCalls.Load())
	// Exhausted manual key must still be blocked from reading desktop tasks.
	manualExhausted := makeToken(user1.Id, strings.Repeat("f", 48), "Manual Exhausted", false)
	require.NoError(t, db.Model(manualExhausted).Updates(map[string]any{"unlimited_quota": false, "remain_quota": 0, "status": common.TokenStatusExhausted}).Error)
	manualExhaustedW := doReq(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(desktopRef)+"?media_type=video", manualExhausted, nil)
	require.Equal(t, http.StatusPaymentRequired, manualExhaustedW.Code)

	// 10. 404 negative cache invalidates across desktop tokens of the same user.
	service.ResetMediaTaskNotFoundGuardForTest()
	callerA := service.MediaTaskCaller{UserID: user1.Id, TokenID: desktopA.Id, Market: model.WalletMarketEnterprise, DesktopManaged: true}
	callerB := service.MediaTaskCaller{UserID: user1.Id, TokenID: desktopB.Id, Market: model.WalletMarketEnterprise, DesktopManaged: true}
	_, _, _, gen := service.CheckMediaTaskNotFoundGuard(callerB, "fresh-desktop-ref", "video")
	service.RecordMediaTaskNotFound(callerB, "fresh-desktop-ref", "video", gen)
	cached, _, _, _ := service.CheckMediaTaskNotFoundGuard(callerB, "fresh-desktop-ref", "video")
	require.True(t, cached)
	service.InvalidateMediaTaskNotFoundOnClaim(callerA, "fresh-desktop-ref")
	cachedAfter, _, _, _ := service.CheckMediaTaskNotFoundGuard(callerB, "fresh-desktop-ref", "video")
	require.False(t, cachedAfter)

	// 11. Transient DB error during ownership verification MUST return 503 and NEVER insert a second paid claim.
	var subsBefore int64
	require.NoError(t, db.Model(&model.VideoSubmission{}).Count(&subsBefore).Error)
	callsBeforeErr := videoSubmitCalls.Load()
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_desktop_count", func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "desktop_auth_devices" {
			if _, ok := tx.Statement.Dest.(*int64); ok {
				_ = tx.AddError(fmt.Errorf("transient ownership lookup failure"))
			}
		}
	}))
	defer func() { _ = db.Callback().Query().Remove("test:fail_desktop_count") }()
	transientW := doReq(http.MethodPost, "/v1/media/tasks", desktopB, legacyVideoBody)
	require.Equal(t, http.StatusServiceUnavailable, transientW.Code, transientW.Body.String())
	require.Equal(t, callsBeforeErr, videoSubmitCalls.Load(), "transient ownership DB error must never execute a second submission")
	var subsAfter int64
	require.NoError(t, db.Model(&model.VideoSubmission{}).Count(&subsAfter).Error)
	require.Equal(t, subsBefore, subsAfter, "transient ownership DB error must never insert a new VideoSubmission row")
}
