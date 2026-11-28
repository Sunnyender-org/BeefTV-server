package controller

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupManagedVODImageTestEnv(t *testing.T, initialUserQuota int, describeHandler func(w http.ResponseWriter, r *http.Request, call int32)) (*gorm.DB, *gin.Engine, *model.Channel, *atomic.Int32, *atomic.Int32, []byte) {
	t.Helper()
	oldPrices := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-image-2.6":0.36}`))
	t.Cleanup(func() { _ = ratio_setting.UpdateModelPriceByJSONString(oldPrices) })
	oldRatios := ratio_setting.ModelRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-image-2.6":1}`))
	t.Cleanup(func() { _ = ratio_setting.UpdateModelRatioByJSONString(oldRatios) })

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldCache, oldRedis, oldSQLite := common.MemoryCacheEnabled, common.RedisEnabled, common.UsingSQLite
	oldLog, oldError, oldBatch := common.LogConsumeEnabled, constant.ErrorLogEnabled, common.BatchUpdateEnabled
	oldResume := service.ResumeSyncImage
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.UsingSQLite = true
	common.LogConsumeEnabled = true
	constant.ErrorLogEnabled = false
	common.BatchUpdateEnabled = false
	service.ResumeSyncImage = relay.ResumeSyncImage

	db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/managed-vod-image.db"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(service.SetImageReceiptSpoolRootForTest(t.TempDir() + "/pending"))
	restoreArtifactStore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir()))
	restoreCOSStore := service.SetCOSObjectStoreForTest(&service.COSObjectStore{})
	ring, err := service.NewDeliveryKeyringForTest([]byte(strings.Repeat("M", 32)), nil)
	require.NoError(t, err)
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	imageBytes := encoded.Bytes()
	restoreDelivery := service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode:            service.ImageDeliveryModeCOSRedirect,
		Keyring:         ring,
		DeliveryBaseURL: "https://delivery.example.invalid",
		DownloadURL:     func(context.Context, string, int64) ([]byte, string, error) { return imageBytes, "image/png", nil },
	}))
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid")
	t.Cleanup(func() {
		restoreDelivery()
		restoreCOSStore()
		restoreArtifactStore()
		service.ResumeSyncImage = oldResume
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.MemoryCacheEnabled = oldCache
		common.RedisEnabled = oldRedis
		common.UsingSQLite = oldSQLite
		common.LogConsumeEnabled = oldLog
		constant.ErrorLogEnabled = oldError
		common.BatchUpdateEnabled = oldBatch
	})

	require.NoError(t, db.AutoMigrate(
		&model.VideoPoll{}, &model.VideoPollChannel{}, &model.Option{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{},
		&model.Log{}, &model.Task{}, &model.Artifact{}, &model.UsageBillingReceipt{},
		&model.ImageSubmission{}, &model.AnalyticsUserAttribution{}, &model.UserWallet{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{},
	))

	var createCalls, describeCalls atomic.Int32
	vodServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("X-TC-Action") {
		case "CreateAigcImageTask":
			createCalls.Add(1)
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"1250000000-AigcImageTask-fixture","RequestId":"req-create-fixture"}}`)
		case "DescribeTaskDetail":
			call := describeCalls.Add(1)
			describeHandler(w, r, call)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(vodServer.Close)

	uid := 8801
	require.NoError(t, db.Create(&model.User{Id: uid, Username: "vod-managed-user", Quota: initialUserQuota, Group: "default", Status: 1}).Error)
	require.NoError(t, db.Create(&model.Token{Id: uid, UserId: uid, Key: "vod-managed-token", RemainQuota: initialUserQuota, Status: 1}).Error)
	ch := &model.Channel{
		Id:           uid,
		Type:         constant.ChannelTypeTencent,
		Name:         "tencent-vod-primary",
		Key:          "vod|1250000000|fixture-id|fixture-secret",
		BaseURL:      &vodServer.URL,
		Status:       1,
		Group:        "default",
		Models:       "gpt-image-2.6",
		ModelMapping: common.GetPointer(`{"gpt-image-2.6":"vod/OG/image2.6_flare"}`),
		AutoBan:      common.GetPointer(0),
	}
	require.NoError(t, db.Create(ch).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-image-2.6", ChannelId: ch.Id, Enabled: true, Weight: 1}).Error)
	service.InitHttpClient()

	setupAuth := func(c *gin.Context) {
		c.Request.Header.Set("Accept-Language", "zh-CN")
		common.SetContextKey(c, constant.ContextKeyUserId, uid)
		common.SetContextKey(c, constant.ContextKeyTokenId, uid)
		common.SetContextKey(c, constant.ContextKeyTokenKey, "vod-managed-token")
		common.SetContextKey(c, constant.ContextKeyUserQuota, initialUserQuota)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set("id", uid)
		c.Set("token_id", uid)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, "req-vod-managed-http")
	}

	r := gin.New()
	r.Use(middleware.BodyStorageCleanup(), setupAuth)
	r.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.ImageSubmissionGuard(), middleware.MediaTaskRelayInput(), func(c *gin.Context) {
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, "gpt-image-2.6"))
		Relay(c, types.RelayFormatOpenAIImage)
	})
	r.POST("/v1/images/generations", middleware.ImageSubmissionGuard(), func(c *gin.Context) {
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, "gpt-image-2.6"))
		Relay(c, types.RelayFormatOpenAIImage)
	})
	r.GET("/v1/media/tasks/*task_ref", GetMediaTask)
	r.GET("/v1/images/jobs/:job_id", GetImageJob)
	return db, r, ch, &createCalls, &describeCalls, imageBytes
}

func TestManagedVODImageAsyncHandoffAndCapacityFailureRefund(t *testing.T) {
	db, r, ch, createCalls, describeCalls, _ := setupManagedVODImageTestEnv(t, 50000000, func(w http.ResponseWriter, _ *http.Request, call int32) {
		if call == 1 {
			_, _ = io.WriteString(w, `{"Response":{"RequestId":"req-poll-1","AigcImageTask":{"Status":"PROCESSING"}}}`)
			return
		}
		_, _ = io.WriteString(w, `{"Response":{"RequestId":"req-poll-2","AigcImageTask":{"Status":"FINISH","ErrCode":1001,"ErrCodeExt":"FailedOperation","Message":"internal capacity busy","Output":{"FileInfos":[]}}}}`)
	})

	postBody := `{"task_ref":"vod-fast-handoff-1","media_type":"image","model":"gpt-image-2.6","operation":"generate","input":{"prompt":"sunset mountain"},"options":{"size":"1K"}}`
	postReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(postBody))
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	postRes := httptest.NewRecorder()
	r.ServeHTTP(postRes, postReq)

	require.Equal(t, http.StatusAccepted, postRes.Code, postRes.Body.String())
	require.EqualValues(t, 1, createCalls.Load())
	require.Zero(t, describeCalls.Load(), "POST /v1/media/tasks must hand off immediately after CreateAigcImageTask without blocking on DescribeTaskDetail")

	var created dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(postRes.Body.Bytes(), &created))
	require.Equal(t, "in_progress", created.Status)
	require.NotEmpty(t, created.TaskID)
	require.Nil(t, created.Error)
	require.NotNil(t, created.ReservedQuota)
	require.Greater(t, *created.ReservedQuota, 0)

	var task model.Task
	require.NoError(t, db.First(&task, "task_id = ?", created.TaskID).Error)
	require.NotNil(t, task.PrivateData.ImageRecovery)
	require.Equal(t, "1250000000-AigcImageTask-fixture", task.PrivateData.UpstreamTaskID)

	var poll model.VideoPoll
	require.NoError(t, db.First(&poll, "task_id = ?", task.ID).Error)
	require.True(t, poll.Active)
	require.Equal(t, "managed_async_handoff", poll.LastErrorCode)

	// First background poll sees PROCESSING: task stays in_progress without error.
	require.NoError(t, service.PollSyncImage(context.Background(), &task, ch))
	getPath := "/v1/media/tasks/" + url.PathEscape("vod-fast-handoff-1") + "?media_type=image"
	getRes1 := httptest.NewRecorder()
	getReq1 := httptest.NewRequest(http.MethodGet, getPath, nil)
	getReq1.Header.Set("Accept-Language", "zh-CN")
	r.ServeHTTP(getRes1, getReq1)
	require.Equal(t, http.StatusOK, getRes1.Code, getRes1.Body.String())
	var mid dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(getRes1.Body.Bytes(), &mid))
	require.Equal(t, "in_progress", mid.Status)
	require.Nil(t, mid.Error)

	// Second background poll sees FINISH + FailedOperation: refunds wallet and projects clean Chinese message.
	require.NoError(t, db.First(&task, task.ID).Error)
	require.NoError(t, service.PollSyncImage(context.Background(), &task, ch))

	getRes2 := httptest.NewRecorder()
	getReq2 := httptest.NewRequest(http.MethodGet, getPath, nil)
	getReq2.Header.Set("Accept-Language", "zh-CN")
	r.ServeHTTP(getRes2, getReq2)
	require.Equal(t, http.StatusOK, getRes2.Code, getRes2.Body.String())
	var terminal dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(getRes2.Body.Bytes(), &terminal))
	require.Equal(t, "failed", terminal.Status)
	require.Equal(t, model.TaskBillingRefunded, terminal.BillingState)
	require.NotNil(t, terminal.ChargedQuota)
	require.Zero(t, *terminal.ChargedQuota)
	require.NotNil(t, terminal.Error)
	require.Equal(t, "图片服务当前繁忙。请稍后再试。", terminal.Error.Message)
	require.Equal(t, "图片服务当前繁忙。请稍后再试。", terminal.Error.UserMessage)
	require.NotContains(t, terminal.Error.Message, "1250000000")
	require.NotContains(t, terminal.Error.Message, "图片仍在处理")

	jobRes := httptest.NewRecorder()
	jobReq := httptest.NewRequest(http.MethodGet, "/v1/images/jobs/"+created.TaskID, nil)
	r.ServeHTTP(jobRes, jobReq)
	require.Equal(t, http.StatusOK, jobRes.Code, jobRes.Body.String())
	require.Contains(t, jobRes.Body.String(), `"status":"failed"`)
	require.NotContains(t, jobRes.Body.String(), "upstream_task_id")
	require.NotContains(t, jobRes.Body.String(), "upstream_request_id")
	require.NotContains(t, jobRes.Body.String(), "1250000000")

	var user model.User
	var token model.Token
	require.NoError(t, db.First(&user, 8801).Error)
	require.NoError(t, db.First(&token, 8801).Error)
	require.Equal(t, 50000000, user.Quota)
	require.Equal(t, 50000000, token.RemainQuota)
}

func TestManagedVODImageInsufficientQuotaProjectsQuotaUser(t *testing.T) {
	_, r, _, createCalls, _, _ := setupManagedVODImageTestEnv(t, 1, func(w http.ResponseWriter, _ *http.Request, _ int32) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	postBody := `{"task_ref":"vod-quota-shortfall","media_type":"image","model":"gpt-image-2.6","operation":"generate","input":{"prompt":"sunset mountain"},"options":{"size":"1K"}}`
	postReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(postBody))
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	postRes := httptest.NewRecorder()
	r.ServeHTTP(postRes, postReq)

	require.Equal(t, http.StatusAccepted, postRes.Code, postRes.Body.String())
	require.Zero(t, createCalls.Load(), "insufficient user quota must reject before calling Tencent VOD")

	var projected dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(postRes.Body.Bytes(), &projected))
	require.Equal(t, "failed", projected.Status)
	require.NotNil(t, projected.Error)
	require.Equal(t, service.MediaErrorCategoryQuotaUser, projected.Error.Category)
	require.Equal(t, string(types.ErrorCodeInsufficientUserQuota), projected.Error.Reason)
}

func TestDirectVODImageEntersDurableSyncImageWhileAudioDoesNot(t *testing.T) {
	db, r, ch, createCalls, describeCalls, _ := setupManagedVODImageTestEnv(t, 50000000, func(w http.ResponseWriter, _ *http.Request, _ int32) {
		_, _ = io.WriteString(w, `{"Response":{"RequestId":"req-direct-poll","AigcImageTask":{"Status":"FINISH","ErrCode":1001,"ErrCodeExt":"FailedOperation","Message":"busy","Output":{"FileInfos":[]}}}}`)
	})
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2.6","prompt":"a red dot","n":1,"size":"1K","response_format":"b64_json"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "direct-vod-durable-key")
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)

	require.EqualValues(t, 1, createCalls.Load())
	require.GreaterOrEqual(t, describeCalls.Load(), int32(1), "direct /v1/images/generations still waits synchronously on DescribeTaskDetail")

	var tasks []model.Task
	require.NoError(t, db.Find(&tasks).Error)
	require.Len(t, tasks, 1)
	require.NotNil(t, tasks[0].PrivateData.ImageRecovery, "primary Tencent VOD channel on /v1/images/generations must enter durableSyncImage")

	// Verify non-image relay format (audio) on the same Tencent vod| channel does not set PreConsumeDurableSyncImage.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(`{"model":"gpt-image-2.6","input":"hello"}`))
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, "gpt-image-2.6"))
	audioInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAIAudio, nil, nil)
	require.NoError(t, err)
	require.False(t, audioInfo.PreConsumeDurableSyncImage)
	require.False(t, service.IsDurableSyncImage(audioInfo))
}

func TestGetImageJobSanitizesJSONEnvelopeURLsAndSecrets(t *testing.T) {
	db, r, _, _, _, _ := setupManagedVODImageTestEnv(t, 50000000, func(w http.ResponseWriter, _ *http.Request, _ int32) {
		w.WriteHeader(http.StatusOK)
	})
	for _, tc := range []struct {
		name      string
		jobID     string
		reason    string
		forbidden []string
	}{
		{
			name:      "json_envelope_with_secret_and_url",
			jobID:     "task_job_json_secret",
			reason:    `{"error":{"message":"upstream error at https://internal.provider.invalid/v1/images using sk-secretcredential1234567890abcdef","code":"server_error"}}`,
			forbidden: []string{"internal.provider.invalid", "sk-secretcredential1234567890abcdef"},
		},
		{
			name:      "dial_tcp_transport_leak",
			jobID:     "task_job_dial_tcp",
			reason:    `Post "https://10.0.0.12:8443/generate": dial tcp 10.0.0.12:8443: connection refused`,
			forbidden: []string{"10.0.0.12", "connection refused", "dial tcp"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Create(&model.Task{
				TaskID:     tc.jobID,
				UserId:     8801,
				Platform:   constant.TaskPlatformGptImage,
				Status:     model.TaskStatusFailure,
				FailReason: tc.reason,
			}).Error)
			res := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/v1/images/jobs/"+tc.jobID, nil)
			r.ServeHTTP(res, req)
			require.Equal(t, http.StatusOK, res.Code, res.Body.String())
			for _, f := range tc.forbidden {
				require.NotContains(t, res.Body.String(), f)
			}
		})
	}
}
