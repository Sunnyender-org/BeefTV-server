package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const managedVideoBody = `{"task_ref":"video/attempt%2F+?#","media_type":"video","model":"doubao-seedance-2-0-260128","operation":"text_to_video","input":{"prompt":"cup"},"options":{"seconds":4}}`

func (env *videoHTTPSubmitEnv) managedCall(method, path, body string) (int, http.Header, []byte) {
	env.t.Helper()
	req, err := http.NewRequest(method, env.server.URL+path, bytes.NewBufferString(body))
	require.NoError(env.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(env.t, err)
	defer resp.Body.Close()
	result, err := io.ReadAll(resp.Body)
	require.NoError(env.t, err)
	return resp.StatusCode, resp.Header, result
}

func TestManagedVideoHTTPSubmitQueryAndReplayPreserveOnePaidAttempt(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	configureManagedVideoHTTPStorage(t)
	env.delay.Store(int64(150 * time.Millisecond))
	code, header, body := env.managedCall("POST", "/v1/media/tasks", managedVideoBody)
	require.Equal(t, http.StatusAccepted, code, string(body))
	var first dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(body, &first))
	require.Equal(t, "video", first.MediaType)
	require.Equal(t, "video/attempt%2F+?#", first.TaskRef)
	require.NotEmpty(t, first.TaskID)
	require.Equal(t, "queued", first.Status)
	require.Empty(t, first.Outputs)
	require.Equal(t, service.ManagedMediaProtocolV1, header.Get(service.MediaProtocolHeader))
	query := header.Get("Location")
	require.Contains(t, query, "?media_type=video")
	env.waitAccepted(first.TaskID)
	// Only the persisted reference is needed after a lost create response.
	for range 3 {
		code, _, body = env.managedCall("GET", query, "")
		require.Equal(t, http.StatusOK, code, string(body))
		var current dto.MediaTaskProjection
		require.NoError(t, common.Unmarshal(body, &current))
		require.Equal(t, first.TaskID, current.TaskID)
		require.Equal(t, first.TaskRef, current.TaskRef)
		require.Equal(t, first.ReservedQuota, current.ReservedQuota)
	}
	code, header, body = env.managedCall("POST", "/v1/media/tasks", managedVideoBody)
	require.Equal(t, http.StatusAccepted, code, string(body))
	require.Equal(t, "true", header.Get("Idempotency-Replayed"))
	code, _, body = env.managedCall("POST", "/v1/media/tasks", strings.Replace(managedVideoBody, "cup", "bowl", 1))
	require.Equal(t, http.StatusConflict, code, string(body))
	require.EqualValues(t, 1, env.calls.Load())
	var user model.User
	require.NoError(t, env.db.First(&user, 1).Error)
	require.Equal(t, 20000000-2376000, user.Quota)
	var claims, reservations int64
	require.NoError(t, env.db.Model(&model.VideoSubmission{}).Count(&claims).Error)
	require.EqualValues(t, 1, claims)
	require.NoError(t, env.db.Model(&model.Log{}).Where("billing_key = ?", "video-reserve:"+first.TaskID).Count(&reservations).Error)
	require.EqualValues(t, 1, reservations)
}

func TestManagedVideoHTTPProviderRejectionKeepsOriginalRefund(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	configureManagedVideoHTTPStorage(t)
	env.status.Store(400)
	code, header, body := env.managedCall("POST", "/v1/media/tasks", managedVideoBody)
	require.Equal(t, http.StatusAccepted, code, string(body))
	var projected dto.MediaTaskProjection
	require.Eventually(t, func() bool {
		code, _, body = env.managedCall("GET", header.Get("Location"), "")
		return code == 200 && common.Unmarshal(body, &projected) == nil && projected.Status == "failed"
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, model.TaskBillingRefunded, projected.BillingState)
	require.Equal(t, 0, *projected.ChargedQuota)
	code, _, body = env.managedCall("POST", "/v1/media/tasks", managedVideoBody)
	require.Equal(t, http.StatusAccepted, code, string(body))
	require.EqualValues(t, 1, env.calls.Load())
	var user model.User
	require.NoError(t, env.db.First(&user, 1).Error)
	require.Equal(t, 20000000, user.Quota)
}

func configureManagedVideoHTTPStorage(t *testing.T) {
	t.Helper()
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	ring, err := service.NewDeliveryKeyringForTest([]byte(strings.Repeat("K", 32)), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Keyring: ring, DeliveryBaseURL: "https://delivery.example.invalid"})
	t.Cleanup(service.SetImageDeliveryForTest(delivery))
	store := &cosControllerAPI{}
	t.Cleanup(service.SetCOSVideoStoreForTest(service.NewCOSVideoStoreWithClients(store, store, "beeftv-video-1234567890")))
}

func TestManagedMediaHiggsfieldMagi2EndToEndWithoutHeaderOrTaskRef(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "15")

	prevCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadHiggsfieldMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{
		"1080p": {Output: 0.6, Input: 0},
	}
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{ratio_setting.HiggsfieldMagi2Model: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))

	db := setupArtifactControllerTestDB(t)
	oldLog, oldBatch, oldRedis := model.LOG_DB, common.BatchUpdateEnabled, common.RedisEnabled
	model.LOG_DB = db
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.LOG_DB = oldLog
		common.BatchUpdateEnabled = oldBatch
		common.RedisEnabled = oldRedis
	})
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.ImageSubmission{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.VideoReconciliation{}, &model.VideoPoll{}, &model.VideoSubmitPlan{}, &model.Token{}, &model.Channel{}, &model.UserWallet{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 20000000).Error)
	require.NoError(t, db.Create(&model.Token{Id: 1, UserId: 1, Key: "synthetic-magi2-token", SiteScope: model.WalletMarketDomestic, RemainQuota: 20000000, Status: 1}).Error)
	configureManagedVideoHTTPStorage(t)

	var (
		mu       sync.Mutex
		calls    int
		gotPath  string
		gotAuth  string
		gotIdem  string
		gotBody  []byte
		dispatch sync.WaitGroup
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls++
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotIdem = r.Header.Get("Idempotency-Key")
		gotBody = body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"request_id":"01a2119c-8766-7b18-b686-e4e0db5e08ba","status":"queued"}`)
	}))
	t.Cleanup(upstream.Close)

	ch := model.Channel{
		Id:      304,
		Type:    constant.ChannelTypeHiggsfield,
		Name:    "synthetic-higgsfield",
		Key:     "synthetic-key-id:synthetic-key-secret",
		BaseURL: &upstream.URL,
		Models:  ratio_setting.HiggsfieldMagi2Model,
		Group:   "企业",
		Status:  1,
	}
	require.NoError(t, db.Create(&ch).Error)
	service.InitHttpClient()

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set("token_id", 1)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, common.GetUUID())
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "企业")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, ratio_setting.HiggsfieldMagi2Model)
	})
	handler := func(c *gin.Context) {
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &ch, ratio_setting.HiggsfieldMagi2Model))
		RelayTask(c)
	}
	router.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(), middleware.MediaTaskRelayInput(), handler)
	router.GET("/v1/media/tasks/*task_ref", GetMediaTask)
	srv := httptest.NewServer(router)
	restoreDispatch := relay.SetVideoSubmitDispatchObserverForTest(func() func() {
		dispatch.Add(1)
		return dispatch.Done
	})
	t.Cleanup(func() {
		srv.Close()
		dispatch.Wait()
		restoreDispatch()
	})

	payload := `{"media_type":"video","model":"magi-2","operation":"text_to_video","input":{"prompt":"misty mountain sunrise"},"options":{"seconds":4,"resolution":"1080p","aspect_ratio":"16:9","generate_audio":true,"seed":42}}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/media/tasks", bytes.NewBufferString(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
	require.Equal(t, service.ManagedMediaProtocolV1, resp.Header.Get(service.MediaProtocolHeader))

	var first dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(body, &first))
	require.Equal(t, "video", first.MediaType)
	require.True(t, strings.HasPrefix(first.TaskRef, "mtask_"), first.TaskRef)
	require.True(t, strings.HasPrefix(first.TaskID, "task_"), string(body))
	require.Equal(t, "queued", first.Status)
	require.NotNil(t, first.ReservedQuota)
	require.Greater(t, *first.ReservedQuota, 0)

	var task model.Task
	require.Eventually(t, func() bool {
		return db.Where("task_id = ?", first.TaskID).First(&task).Error == nil &&
			task.PrivateData.UpstreamTaskID == "01a2119c-8766-7b18-b686-e4e0db5e08ba"
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeHiggsfield)), task.Platform)

	mu.Lock()
	require.Equal(t, 1, calls)
	require.Equal(t, "/sand/magi-2/text-to-video", gotPath)
	require.Equal(t, "Key synthetic-key-id:synthetic-key-secret", gotAuth)
	require.Equal(t, first.TaskID, gotIdem)
	var sent map[string]any
	require.NoError(t, common.Unmarshal(gotBody, &sent))
	mu.Unlock()
	require.Equal(t, "misty mountain sunrise", sent["prompt"])
	require.Equal(t, float64(4), sent["duration"])
	require.Equal(t, "1080p", sent["resolution"])
	require.Equal(t, "16:9", sent["aspect_ratio"])
	require.Equal(t, true, sent["generate_audio"])
	require.Equal(t, float64(42), sent["seed"])
	require.NotContains(t, sent, "model")

	// Query without ?media_type= and without X-BeefAPI-Media-Protocol header.
	getResp, err := http.Get(srv.URL + "/v1/media/tasks/" + first.TaskRef)
	require.NoError(t, err)
	getBody, err := io.ReadAll(getResp.Body)
	require.NoError(t, getResp.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, getResp.StatusCode, string(getBody))
	var queried dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(getBody, &queried))
	require.Equal(t, first.TaskRef, queried.TaskRef)
	require.Equal(t, first.TaskID, queried.TaskID)
	require.Equal(t, "video", queried.MediaType)
	require.Equal(t, "queued", queried.Status)
}

func TestManagedMediaSandAIMagi2EndToEnd(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "15")

	prevCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{
		"1080p": {Output: 0.5, Input: 0},
	}
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{ratio_setting.SandAIMagi2Model: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))

	db := setupArtifactControllerTestDB(t)
	oldLog, oldBatch, oldRedis := model.LOG_DB, common.BatchUpdateEnabled, common.RedisEnabled
	model.LOG_DB = db
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.LOG_DB = oldLog
		common.BatchUpdateEnabled = oldBatch
		common.RedisEnabled = oldRedis
	})
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.ImageSubmission{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.VideoReconciliation{}, &model.VideoPoll{}, &model.VideoSubmitPlan{}, &model.Token{}, &model.Channel{}, &model.UserWallet{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 20000000).Error)
	require.NoError(t, db.Create(&model.Token{Id: 1, UserId: 1, Key: "synthetic-sandai-token", SiteScope: model.WalletMarketDomestic, RemainQuota: 20000000, Status: 1}).Error)
	configureManagedVideoHTTPStorage(t)

	var (
		mu       sync.Mutex
		calls    int
		gotPath  string
		gotAuth  string
		gotBody  []byte
		dispatch sync.WaitGroup
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls++
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotBody = body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"987654321"}`)
	}))
	t.Cleanup(upstream.Close)

	ch := model.Channel{
		Id:      305,
		Type:    constant.ChannelTypeSandAI,
		Name:    "synthetic-sandai",
		Key:     "synthetic-sandai-key",
		BaseURL: &upstream.URL,
		Models:  ratio_setting.SandAIMagi2Model,
		Group:   "企业",
		Status:  1,
	}
	require.NoError(t, db.Create(&ch).Error)
	service.InitHttpClient()

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set("token_id", 1)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, common.GetUUID())
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "企业")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, ratio_setting.SandAIMagi2Model)
	})
	handler := func(c *gin.Context) {
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &ch, ratio_setting.SandAIMagi2Model))
		RelayTask(c)
	}
	router.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(), middleware.MediaTaskRelayInput(), handler)
	router.GET("/v1/media/tasks/*task_ref", GetMediaTask)
	srv := httptest.NewServer(router)
	restoreDispatch := relay.SetVideoSubmitDispatchObserverForTest(func() func() {
		dispatch.Add(1)
		return dispatch.Done
	})
	t.Cleanup(func() {
		srv.Close()
		dispatch.Wait()
		restoreDispatch()
	})

	payload := `{"media_type":"video","model":"magi-2","operation":"text_to_video","input":{"prompt":"misty mountain sunrise"},"options":{"seconds":4,"resolution":"1080p","aspect_ratio":"16:9","generate_audio":true,"enhance_prompt":true,"watermark":true,"seed":42}}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/media/tasks", bytes.NewBufferString(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))

	var first dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(body, &first))
	require.Equal(t, "video", first.MediaType)
	require.Equal(t, "queued", first.Status)
	require.NotNil(t, first.ReservedQuota)
	// 4s * 0.5 CNY/s = 2.0 CNY = 1,000,000 quota
	require.Equal(t, 1000000, *first.ReservedQuota)

	var task model.Task
	require.Eventually(t, func() bool {
		return db.Where("task_id = ?", first.TaskID).First(&task).Error == nil &&
			task.PrivateData.UpstreamTaskID == "987654321"
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSandAI)), task.Platform)
	require.Equal(t, "synthetic-sandai-key", task.PrivateData.Key)

	mu.Lock()
	require.Equal(t, 1, calls)
	require.Equal(t, "/compatible/ark/api/v3/contents/generations/tasks", gotPath)
	require.Equal(t, "Bearer synthetic-sandai-key", gotAuth)
	var sent map[string]any
	require.NoError(t, common.Unmarshal(gotBody, &sent))
	mu.Unlock()
	require.Equal(t, "magi-2", sent["model"])
	require.Equal(t, float64(4), sent["duration"])
	require.Equal(t, "1080p", sent["resolution"])
	require.Equal(t, "16:9", sent["ratio"])
	require.Equal(t, true, sent["generate_audio"])
	require.Equal(t, true, sent["enhance_prompt"])
	require.Equal(t, true, sent["watermark"])
	require.Equal(t, float64(42), sent["seed"])
}

func TestManagedMediaSandAIMagi2Explicit429FailoverAndAmbiguousStop(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "15")

	prevCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"1080p": {Output: 0.5}}
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{ratio_setting.SandAIMagi2Model: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))

	db := setupArtifactControllerTestDB(t)
	oldLog, oldBatch, oldRedis := model.LOG_DB, common.BatchUpdateEnabled, common.RedisEnabled
	model.LOG_DB = db
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.LOG_DB = oldLog
		common.BatchUpdateEnabled = oldBatch
		common.RedisEnabled = oldRedis
	})
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.ImageSubmission{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.VideoReconciliation{}, &model.VideoPoll{}, &model.VideoSubmitPlan{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.UserWallet{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 40000000).Error)
	require.NoError(t, db.Create(&model.Token{Id: 1, UserId: 1, Key: "synthetic-sandai-token", SiteScope: model.WalletMarketDomestic, RemainQuota: 40000000, Status: 1}).Error)
	configureManagedVideoHTTPStorage(t)
	service.InitHttpClient()

	t.Run("explicit 429 fails over to second key and persists winning credential", func(t *testing.T) {
		var (
			mu       sync.Mutex
			seenAuth []string
			dispatch sync.WaitGroup
		)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			auth := r.Header.Get("Authorization")
			mu.Lock()
			seenAuth = append(seenAuth, auth)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if auth == "Bearer key-org-1" {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"code":"RateLimitExceeded","message":"too many concurrent tasks"}}`)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"id":"555002"}`)
		}))
		t.Cleanup(upstream.Close)

		ch := model.Channel{
			Id:      306,
			Type:    constant.ChannelTypeSandAI,
			Name:    "sandai-multi",
			Key:     "key-org-1\nkey-org-2",
			BaseURL: &upstream.URL,
			Models:  ratio_setting.SandAIMagi2Model,
			Group:   "企业",
			Status:  1,
			ChannelInfo: model.ChannelInfo{
				IsMultiKey:   true,
				MultiKeySize: 2,
			},
		}
		require.NoError(t, db.Create(&ch).Error)

		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set("id", 1)
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
			c.Set("token_id", 1)
			c.Set("token_site_scope", model.WalletMarketDomestic)
			c.Set(common.RequestIdKey, common.GetUUID())
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "企业")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, ratio_setting.SandAIMagi2Model)
		})
		router.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(), middleware.MediaTaskRelayInput(), func(c *gin.Context) {
			require.Nil(t, middleware.SetupContextForPinnedChannelCredential(c, &ch, ratio_setting.SandAIMagi2Model, "key-org-1", 0))
			RelayTask(c)
		})
		srv := httptest.NewServer(router)
		restoreDispatch := relay.SetVideoSubmitDispatchObserverForTest(func() func() {
			dispatch.Add(1)
			return dispatch.Done
		})
		t.Cleanup(func() {
			srv.Close()
			dispatch.Wait()
			restoreDispatch()
		})

		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/media/tasks", bytes.NewBufferString(`{"media_type":"video","model":"magi-2","operation":"text_to_video","input":{"prompt":"ocean waves"},"options":{"seconds":4,"resolution":"1080p"}}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))

		var proj dto.MediaTaskProjection
		require.NoError(t, common.Unmarshal(body, &proj))
		var task model.Task
		require.Eventually(t, func() bool {
			return db.Where("task_id = ?", proj.TaskID).First(&task).Error == nil &&
				task.PrivateData.UpstreamTaskID == "555002"
		}, 5*time.Second, 20*time.Millisecond)
		require.Equal(t, "key-org-2", task.PrivateData.Key)
		require.Equal(t, model.ChannelCredentialFingerprint("key-org-2"), task.PrivateData.CredentialFingerprint)
		var updatedPlan model.VideoSubmitPlan
		require.NoError(t, db.Where("task_id = ?", task.ID).First(&updatedPlan).Error)
		require.Equal(t, 1, updatedPlan.ChannelKeyIndex)
		require.Equal(t, model.ChannelCredentialFingerprint("key-org-2"), updatedPlan.CredentialFingerprint)
		mu.Lock()
		require.Equal(t, []string{"Bearer key-org-1", "Bearer key-org-2"}, seenAuth)
		mu.Unlock()
	})

	t.Run("429 then ambiguous 500 stops immediately without calling third key or blindly refunding", func(t *testing.T) {
		var (
			mu       sync.Mutex
			seenAuth []string
			dispatch sync.WaitGroup
		)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			auth := r.Header.Get("Authorization")
			mu.Lock()
			seenAuth = append(seenAuth, auth)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if auth == "Bearer key-stop-1" {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"code":"RateLimitExceeded","message":"busy"}}`)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":{"code":"InternalError","message":"upstream timeout"}}`)
		}))
		t.Cleanup(upstream.Close)

		ch := model.Channel{
			Id:      307,
			Type:    constant.ChannelTypeSandAI,
			Name:    "sandai-multi-stop",
			Key:     "key-stop-1\nkey-stop-2\nkey-stop-3",
			BaseURL: &upstream.URL,
			Models:  ratio_setting.SandAIMagi2Model,
			Group:   "企业",
			Status:  1,
			ChannelInfo: model.ChannelInfo{
				IsMultiKey:   true,
				MultiKeySize: 3,
			},
		}
		require.NoError(t, db.Create(&ch).Error)

		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set("id", 1)
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
			c.Set("token_id", 1)
			c.Set("token_site_scope", model.WalletMarketDomestic)
			c.Set(common.RequestIdKey, common.GetUUID())
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "企业")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, ratio_setting.SandAIMagi2Model)
		})
		router.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(), middleware.MediaTaskRelayInput(), func(c *gin.Context) {
			require.Nil(t, middleware.SetupContextForPinnedChannelCredential(c, &ch, ratio_setting.SandAIMagi2Model, "key-stop-1", 0))
			RelayTask(c)
		})
		srv := httptest.NewServer(router)
		restoreDispatch := relay.SetVideoSubmitDispatchObserverForTest(func() func() {
			dispatch.Add(1)
			return dispatch.Done
		})
		t.Cleanup(func() {
			srv.Close()
			dispatch.Wait()
			restoreDispatch()
		})

		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/media/tasks", bytes.NewBufferString(`{"media_type":"video","model":"magi-2","operation":"text_to_video","input":{"prompt":"storm clouds"},"options":{"seconds":4,"resolution":"1080p"}}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))

		var proj dto.MediaTaskProjection
		require.NoError(t, common.Unmarshal(body, &proj))
		dispatch.Wait()

		mu.Lock()
		require.Equal(t, []string{"Bearer key-stop-1", "Bearer key-stop-2"}, seenAuth)
		mu.Unlock()

		var task model.Task
		require.NoError(t, db.Where("task_id = ?", proj.TaskID).First(&task).Error)
		// Ambiguous 500 on key-stop-2 must enter reconciling (NOT blindly refunded as FAILURE).
		require.NotEqual(t, model.TaskStatusFailure, task.Status)
	})
}

func TestRespondTaskErrorPreservesVideoReservation402ForManagedProjection(t *testing.T) {
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)
	db := setupArtifactControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.VideoSubmission{}, &model.VideoBatch{}, &model.Task{}))
	require.NoError(t, db.Create(&model.UserWallet{UserID: 77, Market: model.WalletMarketEnterprise, Quota: 863019}).Error)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/tasks", nil)
	c.Request.Host = "beeftv.cn"
	c.Set("site_brand", "beeftv")
	c.Set(common.RequestIdKey, "req-wallet-402")
	i18n.PinLang(c, "zh-CN")

	info := &relaycommon.RelayInfo{UserId: 77, TokenId: 12, WalletMarket: model.WalletMarketEnterprise}
	taskErr := service.VideoReservationTaskError(c, info, model.ErrInsufficientWalletQuota, 880414)
	require.True(t, taskErr.LocalError)
	require.True(t, taskErr.UserFacing)
	respondTaskError(c, taskErr)

	// 503 reservation failure must NOT be marked UserFacing and must stay redacted.
	rec503 := httptest.NewRecorder()
	c503, _ := gin.CreateTestContext(rec503)
	c503.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/tasks", nil)
	c503.Request.Host = "beeftv.cn"
	c503.Set("site_brand", "beeftv")
	c503.Set(common.RequestIdKey, "req-wallet-503")
	i18n.PinLang(c503, "zh-CN")
	dbErr := service.VideoReservationTaskError(c503, info, errors.New("private db timeout"), 880414)
	require.False(t, dbErr.UserFacing)
	respondTaskError(c503, dbErr)
	require.Equal(t, http.StatusServiceUnavailable, rec503.Code)
	require.NotContains(t, rec503.Body.String(), "private db timeout")
	require.NotContains(t, rec503.Body.String(), "video submission is temporarily unavailable")

	require.Equal(t, http.StatusPaymentRequired, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"code":"video_reservation_failed"`)
	require.Contains(t, rec.Body.String(), `"reason":"wallet_quota_insufficient"`)
	require.NotContains(t, rec.Body.String(), "upstream_crowded")

	caller := service.MediaTaskCaller{UserID: 77, TokenID: 12, Market: model.WalletMarketEnterprise, Lang: "zh-CN"}
	sub := model.VideoSubmission{
		ID:           service.VideoSubmissionIdentity(caller, "wallet-shortfall-ref"),
		UserID:       77,
		TokenID:      12,
		Market:       model.WalletMarketEnterprise,
		PublicTaskID: "task_wallet_shortfall",
		RequestID:    "req-wallet-402",
		State:        "rejected",
		ResponseCode: rec.Code,
		ResponseBody: rec.Body.String(),
		ResponseType: "application/json",
	}
	require.NoError(t, db.Create(&sub).Error)

	proj, err := service.ResolveManagedVideoTask(context.Background(), caller, "wallet-shortfall-ref")
	require.NoError(t, err)
	require.Equal(t, "failed", proj.Status)
	require.NotNil(t, proj.Error)
	require.Equal(t, service.MediaErrorCategoryQuotaUser, proj.Error.Category)
	require.Equal(t, "wallet_quota_insufficient", proj.Error.Reason)
	require.Contains(t, proj.Error.Message, "账户余额不足")
	require.Contains(t, proj.Error.Message, "¥1.726038")
	require.Contains(t, proj.Error.Message, "¥1.760828")
	require.Equal(t, proj.Error.Message, proj.Error.UserMessage)
	require.NotContains(t, proj.Error.Message, "模型服务暂时繁忙")
}

func TestTaskGetChannelFailurePreservesNoAvailableChannelAndRedactsInternal(t *testing.T) {
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)

	t.Run("no_available_channel", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
		c.Request.Host = "beeftv.cn"
		c.Set("site_brand", "beeftv")
		c.Set(common.RequestIdKey, "req-no-ch")
		i18n.PinLang(c, "zh-CN")

		channelErr := types.NewErrorWithStatusCode(
			errors.New(i18n.T(c, i18n.MsgRelayNoAvailableChannelRetry, map[string]any{"Group": "private-group", "Model": "seedance-2.0-fast"})),
			types.ErrorCodeNoAvailableChannel,
			http.StatusServiceUnavailable,
			types.ErrOptionWithSkipRetry(),
		)
		channelErr.SetMessage(i18n.TForSite(c, i18n.MsgRelayNoAvailableChannelRetry, map[string]any{"Group": "private-group", "Model": "seedance-2.0-fast"}))

		respondTaskError(c, service.TaskErrorFromAPIError(channelErr))
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"code":"no_available_channel"`)
		require.Contains(t, rec.Body.String(), "seedance-2.0-fast")
		require.NotContains(t, rec.Body.String(), "private-group")
	})

	t.Run("internal_get_channel_failed_stays_redacted", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", nil)
		c.Request.Host = "beeftv.cn"
		c.Set("site_brand", "beeftv")
		c.Set(common.RequestIdKey, "req-int-ch")
		i18n.PinLang(c, "zh-CN")

		channelErr := types.NewError(errors.New("sqlite: database is locked for channel #42"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		respondTaskError(c, service.TaskErrorFromAPIError(channelErr))
		require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"code":"upstream_error"`)
		require.NotContains(t, rec.Body.String(), "sqlite")
		require.NotContains(t, rec.Body.String(), "#42")
	})

	t.Run("retry_exhausted_keeps_primary_upstream_error_and_hides_group", func(t *testing.T) {
		service.InitHttpClient()
		db := setupArtifactControllerTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.User{}, &model.Token{}, &model.UserSubscription{}, &model.UserWallet{}))
		require.NoError(t, db.Create(&model.User{Id: 78, Username: "retry-user", AffCode: "retry78", Quota: 10000000}).Error)
		require.NoError(t, db.Create(&model.Token{Id: 78, UserId: 78, Key: "retry-tok", UnlimitedQuota: true}).Error)
		oldCache, oldRedis, oldRetry := common.MemoryCacheEnabled, common.RedisEnabled, common.RetryTimes
		oldModelRatios := ratio_setting.ModelRatio2JSONString()
		oldGroupRatios := ratio_setting.GroupRatio2JSONString()
		common.MemoryCacheEnabled, common.RedisEnabled, common.RetryTimes = true, false, 1
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"doubao-seedance-2-0-260128":0}`))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"private-group":1}`))
		t.Cleanup(func() {
			common.MemoryCacheEnabled, common.RedisEnabled, common.RetryTimes = oldCache, oldRedis, oldRetry
			_ = ratio_setting.UpdateModelRatioByJSONString(oldModelRatios)
			_ = ratio_setting.UpdateGroupRatioByJSONString(oldGroupRatios)
		})

		var upstreamCalls int
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"RateLimitExceeded","message":"too many requests"}}`))
		}))
		defer upstream.Close()

		ch := model.Channel{
			Id:      91,
			Type:    constant.ChannelTypeDoubaoVideo,
			Name:    "single-retry-ch",
			Status:  common.ChannelStatusEnabled,
			Key:     "key-91",
			BaseURL: common.GetPointer(upstream.URL),
			Models:  "doubao-seedance-2-0-260128",
			Group:   "private-group",
		}
		require.NoError(t, db.Create(&ch).Error)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "https://global.beefapi.com/v1/videos", bytes.NewBufferString(`{"model":"doubao-seedance-2-0-260128","prompt":"waves"}`))
		c.Request.Host = "global.beefapi.com"
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 78)
		c.Set("token_id", 78)
		c.Set("group", "private-group")
		c.Set("token_group", "private-group")
		c.Set(common.RequestIdKey, "req-retry-primary")
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "private-group")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "doubao-seedance-2-0-260128")
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &ch, "doubao-seedance-2-0-260128"))

		RelayTask(c)
		require.Equal(t, 1, upstreamCalls, "must actually hit upstream before retry exhausts getChannel")
		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"code":"upstream_crowded"`)
		require.NotContains(t, rec.Body.String(), "no_available_channel")
		require.NotContains(t, rec.Body.String(), "private-group")
	})

	t.Run("ark_seed_audio_upstream_auth_or_balance_redacted", func(t *testing.T) {
		for _, tc := range []struct {
			status     int
			body       string
			wantStatus int
			wantCode   string
		}{
			{http.StatusUnauthorized, `{"error":{"code":"Unauthorized","message":"invalid api key"}}`, http.StatusBadGateway, `"code":"upstream_unavailable"`},
			{http.StatusPaymentRequired, `{"error":{"code":"InsufficientBalance","message":"insufficient balance"}}`, http.StatusTooManyRequests, `"code":"upstream_crowded"`},
			{http.StatusForbidden, `{"error":{"code":"Forbidden","message":"account suspended"}}`, http.StatusBadGateway, `"code":"upstream_unavailable"`},
			{http.StatusInternalServerError, `{"error":{"code":"InternalError","message":"upstream storage panic"}}`, http.StatusInternalServerError, `"code":"upstream_error"`},
			{http.StatusBadGateway, `{"error":{"code":"BadGateway","message":"bad gateway"}}`, http.StatusBadGateway, `"code":"upstream_crowded"`},
		} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/tasks", nil)
			c.Request.Host = "beeftv.cn"
			c.Set("site_brand", "beeftv")
			c.Set(common.RequestIdKey, "req-audio-up")
			i18n.PinLang(c, "zh-CN")
			respondTaskError(c, service.TaskErrorWrapper(errors.New(tc.body), "seed_audio_upstream_error", tc.status))
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), tc.wantCode)
			require.NotContains(t, rec.Body.String(), "音频生成参数不符合要求")
			require.NotContains(t, rec.Body.String(), "invalid api key")
		}
	})
}

func TestManagedMediaVODMagi2EndToEnd(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "15")

	prevCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{
		"1080p": {Output: 0.5, Input: 0},
	}
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{ratio_setting.SandAIMagi2Model: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))

	db := setupArtifactControllerTestDB(t)
	oldLog, oldBatch, oldRedis := model.LOG_DB, common.BatchUpdateEnabled, common.RedisEnabled
	model.LOG_DB = db
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.LOG_DB = oldLog
		common.BatchUpdateEnabled = oldBatch
		common.RedisEnabled = oldRedis
	})
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.ImageSubmission{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.VideoReconciliation{}, &model.VideoPoll{}, &model.VideoSubmitPlan{}, &model.Token{}, &model.Channel{}, &model.UserWallet{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 20000000).Error)
	require.NoError(t, db.Create(&model.Token{Id: 1, UserId: 1, Key: "synthetic-vod-magi-token", SiteScope: model.WalletMarketDomestic, RemainQuota: 20000000, Status: 1}).Error)
	configureManagedVideoHTTPStorage(t)

	var (
		mu        sync.Mutex
		calls     int
		gotAction string
		gotAuth   string
		gotBody   []byte
		dispatch  sync.WaitGroup
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls++
		gotAction = r.Header.Get("X-TC-Action")
		gotAuth = r.Header.Get("Authorization")
		gotBody = body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"Response":{"TaskId":"1234567890-AigcVideoTask-e2e","RequestId":"req-e2e"}}`)
	}))
	t.Cleanup(upstream.Close)

	mapping := `{"magi-2":"vod/MAGI/2.0"}`
	settingJSON := `{"video_max_concurrent":5,"media_delivery_mode":"direct"}`
	ch := model.Channel{
		Id:           542,
		Type:         constant.ChannelTypeTencent,
		Name:         "synthetic-vod-magi2",
		Key:          "vod|1234567890|synthetic-id|synthetic-secret",
		BaseURL:      &upstream.URL,
		Models:       ratio_setting.SandAIMagi2Model,
		ModelMapping: &mapping,
		Setting:      &settingJSON,
		Group:        "企业",
		Status:       1,
	}
	require.NoError(t, db.Create(&ch).Error)
	service.InitHttpClient()

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set("token_id", 1)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, common.GetUUID())
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "企业")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, ratio_setting.SandAIMagi2Model)
	})
	handler := func(c *gin.Context) {
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &ch, ratio_setting.SandAIMagi2Model))
		RelayTask(c)
	}
	router.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(), middleware.MediaTaskRelayInput(), handler)
	router.GET("/v1/videos/:task_id", RelayTask)
	srv := httptest.NewServer(router)
	restoreDispatch := relay.SetVideoSubmitDispatchObserverForTest(func() func() {
		dispatch.Add(1)
		return dispatch.Done
	})
	t.Cleanup(func() {
		srv.Close()
		dispatch.Wait()
		restoreDispatch()
	})

	payload := `{"media_type":"video","model":"magi-2","operation":"text_to_video","input":{"prompt":"misty mountain sunrise"},"options":{"seconds":4,"resolution":"1080p","aspect_ratio":"16:9","generate_audio":true,"enhance_prompt":false,"seed":42}}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/media/tasks", bytes.NewBufferString(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))

	var first dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(body, &first))
	require.Equal(t, "video", first.MediaType)
	require.Equal(t, "queued", first.Status)
	require.NotNil(t, first.ReservedQuota)
	// 4s * 0.5 CNY/s = 2.0 CNY = 1,000,000 quota
	require.Equal(t, 1000000, *first.ReservedQuota)

	var task model.Task
	require.Eventually(t, func() bool {
		return db.Where("task_id = ?", first.TaskID).First(&task).Error == nil &&
			task.PrivateData.UpstreamTaskID == "1234567890-AigcVideoTask-e2e"
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTencent)), task.Platform)
	require.Equal(t, "vod/MAGI/2.0", task.Properties.UpstreamModelName)
	require.Equal(t, "magi-2", task.Properties.OriginModelName)

	mu.Lock()
	require.Equal(t, 1, calls)
	require.Equal(t, "CreateAigcVideoTask", gotAction)
	require.True(t, strings.HasPrefix(gotAuth, "TC3-HMAC-SHA256 "))
	var sent map[string]any
	require.NoError(t, common.Unmarshal(gotBody, &sent))
	mu.Unlock()
	require.Equal(t, float64(1234567890), sent["SubAppId"])
	require.Equal(t, "MAGI", sent["ModelName"])
	require.Equal(t, "2.0", sent["ModelVersion"])
	require.Equal(t, "Disabled", sent["EnhancePrompt"])
	require.Equal(t, float64(42), sent["Seed"])
	require.Equal(t, first.TaskID, sent["SessionId"])
	outCfg := sent["OutputConfig"].(map[string]any)
	require.Equal(t, "Temporary", outCfg["StorageMode"])
	require.Equal(t, float64(4), outCfg["Duration"])
	require.Equal(t, "1080P", outCfg["Resolution"])
	require.Equal(t, "16:9", outCfg["AspectRatio"])
	require.Equal(t, "Enabled", outCfg["AudioGeneration"])
}

func TestManagedMediaVODMagi2AdmissionRaceReselectsSandAIWithoutDoubleCharge(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "15")
	t.Setenv("VIDEO_INFLIGHT_PER_CHANNEL", "0")
	t.Setenv("VIDEO_INFLIGHT_CHANNEL_LIMITS", "{}")

	prevCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{
		"1080p": {Output: 0.5, Input: 0},
	}
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{ratio_setting.SandAIMagi2Model: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))

	db := setupArtifactControllerTestDB(t)
	oldLog, oldBatch, oldRedis, oldCache, oldRetry := model.LOG_DB, common.BatchUpdateEnabled, common.RedisEnabled, common.MemoryCacheEnabled, common.RetryTimes
	model.LOG_DB = db
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.RetryTimes = 0
	t.Cleanup(func() {
		model.LOG_DB = oldLog
		common.BatchUpdateEnabled = oldBatch
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldCache
		common.RetryTimes = oldRetry
	})
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.ImageSubmission{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.VideoReconciliation{}, &model.VideoPoll{}, &model.VideoSubmitPlan{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.UserWallet{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 20000000).Error)
	require.NoError(t, db.Create(&model.Token{Id: 1, UserId: 1, Key: "synthetic-race-token", SiteScope: model.WalletMarketDomestic, RemainQuota: 20000000, Status: 1}).Error)
	configureManagedVideoHTTPStorage(t)

	var (
		mu          sync.Mutex
		vodCalls    int
		sandAICalls int
		dispatch    sync.WaitGroup
	)
	vodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		vodCalls++
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(vodSrv.Close)

	sandSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sandAICalls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"sand-race-fallback-1","status":"queued"}`)
	}))
	t.Cleanup(sandSrv.Close)

	prio50 := int64(50)
	prio10 := int64(10)
	mapping := `{"magi-2":"vod/MAGI/2.0"}`
	vodSetting := `{"video_max_concurrent":1,"media_delivery_mode":"direct"}`
	vodCh := model.Channel{
		Id:           542,
		Type:         constant.ChannelTypeTencent,
		Name:         "synthetic-vod-magi2",
		Key:          "vod|1234567890|synthetic-id|synthetic-secret",
		BaseURL:      &vodSrv.URL,
		Models:       ratio_setting.SandAIMagi2Model,
		ModelMapping: &mapping,
		Setting:      &vodSetting,
		Group:        "企业",
		Priority:     &prio50,
		Status:       common.ChannelStatusEnabled,
	}
	sandCh := model.Channel{
		Id:       540,
		Type:     constant.ChannelTypeSandAI,
		Name:     "synthetic-sandai-magi2",
		Key:      "sk-sandai-synthetic",
		BaseURL:  &sandSrv.URL,
		Models:   ratio_setting.SandAIMagi2Model,
		Group:    "企业",
		Priority: &prio10,
		Status:   common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(&vodCh).Error)
	require.NoError(t, db.Create(&sandCh).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: ratio_setting.SandAIMagi2Model, ChannelId: vodCh.Id, Enabled: true, Priority: &prio50, Weight: 10}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: ratio_setting.SandAIMagi2Model, ChannelId: sandCh.Id, Enabled: true, Priority: &prio10, Weight: 10}).Error)

	// Saturate VOD channel 542 with 1 active inflight task before our racing request enters admission.
	require.NoError(t, db.Create(&model.Task{
		TaskID:    "task_vod_already_busy",
		UserId:    99,
		ChannelId: vodCh.Id,
		Platform:  constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTencent)),
		Status:    model.TaskStatusInProgress,
	}).Error)
	service.InitHttpClient()

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set("token_id", 1)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set("group", "企业")
		c.Set("token_group", "企业")
		c.Set(common.RequestIdKey, common.GetUUID())
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "企业")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, ratio_setting.SandAIMagi2Model)
	})
	// Simulate the race where distributor selected VOD before the competing task committed admission.
	handler := func(c *gin.Context) {
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &vodCh, ratio_setting.SandAIMagi2Model))
		RelayTask(c)
	}
	router.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(), middleware.MediaTaskRelayInput(), handler)
	router.POST("/v1/videos", middleware.VideoSubmissionGuard(), handler)
	srv := httptest.NewServer(router)
	restoreDispatch := relay.SetVideoSubmitDispatchObserverForTest(func() func() {
		dispatch.Add(1)
		return dispatch.Done
	})
	t.Cleanup(func() {
		srv.Close()
		dispatch.Wait()
		restoreDispatch()
	})

	payload := `{"media_type":"video","model":"magi-2","operation":"text_to_video","input":{"prompt":"misty mountain sunrise"},"options":{"seconds":4,"resolution":"1080p","aspect_ratio":"16:9"}}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/media/tasks", bytes.NewBufferString(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
	require.Empty(t, resp.Header.Get("Retry-After"), "successful reselection must clear stale Retry-After")

	var first dto.MediaTaskProjection
	require.NoError(t, common.Unmarshal(body, &first))
	var task model.Task
	require.Eventually(t, func() bool {
		return db.Where("task_id = ?", first.TaskID).First(&task).Error == nil &&
			task.PrivateData.UpstreamTaskID == "sand-race-fallback-1"
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, sandCh.Id, task.ChannelId)
	require.Equal(t, constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSandAI)), task.Platform)
	mu.Lock()
	require.Equal(t, 0, vodCalls, "saturated VOD channel must not be called")
	require.Equal(t, 1, sandAICalls, "Sand AI fallback channel must receive exactly 1 call")
	mu.Unlock()

	// Exactly one ¥2.00 (1,000,000 quota) reservation debit.
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 19000000, user.Quota)

	// When no fallback channel is active, the same admission race on /v1/videos returns 429 Retry-After: 5 with zero charge.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", sandCh.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", sandCh.Id).Update("enabled", false).Error)
	req2, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/videos", bytes.NewBufferString(`{"model":"magi-2","prompt":"misty mountain sunrise","duration":4}`))
	require.NoError(t, err)
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Idempotency-Key", "race-no-fallback-key")
	resp2, err := http.DefaultClient.Do(req2)
	require.NoError(t, err)
	body2, err := io.ReadAll(resp2.Body)
	require.NoError(t, resp2.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusTooManyRequests, resp2.StatusCode, string(body2))
	require.Equal(t, "5", resp2.Header.Get("Retry-After"))
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 19000000, user.Quota)
}
