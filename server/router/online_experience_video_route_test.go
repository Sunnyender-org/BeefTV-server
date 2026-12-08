package router

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	onlineVideoRouteModel       = "online-ws-video"
	onlineVideoRouteUserID      = 7201
	onlineVideoRouteOtherUser   = 7202
	onlineVideoRouteMemberGroup = "member"
)

type onlineVideoRouteFixture struct {
	t        *testing.T
	db       *gorm.DB
	engine   *gin.Engine
	cookies  map[int][]*http.Cookie
	upstream *httptest.Server
	hits     int
}

type onlineVideoLifecycle struct {
	Task      model.Task
	Operation model.OnlineTaskOperation
	Artifact  model.Artifact
	Ledger    model.OnlineTaskBillingLedger
}

func TestOnlineExperienceVideoQuoteAndSubmitRoutes(t *testing.T) {
	fixture := setupOnlineVideoRouteFixture(t)
	enableOnlineTaskRouteV3(t)

	quoteBody, err := common.Marshal(map[string]any{
		"operation":  "text2video",
		"model":      onlineVideoRouteModel,
		"group":      onlineVideoRouteMemberGroup,
		"seconds":    4,
		"resolution": "720p",
	})
	require.NoError(t, err)
	quote := fixture.request(http.MethodPost, "/api/online/video/quote", onlineVideoRouteUserID, "", quoteBody)
	require.Equal(t, http.StatusOK, quote.Code, quote.Body.String())
	var quoteEnvelope struct {
		Success bool                                   `json:"success"`
		Data    dto.OnlineExperienceVideoQuoteResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(quote.Body.Bytes(), &quoteEnvelope))
	require.True(t, quoteEnvelope.Success)
	require.Equal(t, int64(common.QuotaFromFloat(0.08*common.QuotaPerUnit)), quoteEnvelope.Data.EstimatedQuota)
	require.Equal(t, "720p", quoteEnvelope.Data.Breakdown.Resolution)

	badParams, err := common.Marshal(map[string]any{
		"operation":  "text2video",
		"model":      onlineVideoRouteModel,
		"seconds":    4,
		"resolution": "480p",
	})
	require.NoError(t, err)
	bad := fixture.request(http.MethodPost, "/api/online/video/quote", onlineVideoRouteUserID, "", badParams)
	require.Equal(t, http.StatusUnprocessableEntity, bad.Code, bad.Body.String())
	require.Equal(t, "VIDEO_PARAMS_UNSUPPORTED", onlineTaskErrorCode(t, bad.Body.Bytes()))
	require.Contains(t, bad.Body.String(), "参数不支持")
}

func TestOnlineExperienceVideoTokenQuoteIsApproximate(t *testing.T) {
	fixture := setupOnlineVideoRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	body, err := common.Marshal(map[string]any{
		"operation":  "text2video",
		"model":      "online-ws-token-video",
		"seconds":    4,
		"resolution": "720p",
	})
	require.NoError(t, err)
	recorder := fixture.request(http.MethodPost, "/api/online/video/quote", onlineVideoRouteUserID, "", body)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var quoteEnvelope struct {
		Success bool `json:"success"`
		Data    struct {
			EstimatedQuota int64 `json:"estimated_quota"`
			Approximate    bool  `json:"approximate"`
			Breakdown      struct {
				Resolution string `json:"resolution"`
				Seconds    int    `json:"seconds"`
			} `json:"breakdown"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &quoteEnvelope))
	require.True(t, quoteEnvelope.Success)
	require.True(t, quoteEnvelope.Data.Approximate)
	require.Equal(t, "720p", quoteEnvelope.Data.Breakdown.Resolution)
	require.Equal(t, 4, quoteEnvelope.Data.Breakdown.Seconds)
	require.Positive(t, quoteEnvelope.Data.EstimatedQuota)
	require.NotContains(t, recorder.Body.String(), "token")
}

func TestOnlineExperienceVideoSubmitIsIdempotentAndIsolated(t *testing.T) {
	fixture := setupOnlineVideoRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	quotaBefore := fixture.userQuota(onlineVideoRouteUserID)
	body := onlineVideoRequestBody(t, "SECRET_PROMPT_SENTINEL", nil)
	first := fixture.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-idem-key-00001", body)
	accepted := requireOnlineTaskAccepted(t, first)
	require.Zero(t, fixture.hits, "202 must commit the queue without contacting the provider")
	require.Equal(t, quotaBefore, fixture.userQuota(onlineVideoRouteUserID))
	worked, dispatchErr := service.RunOnlineVideoDispatchOnce(context.Background(), "route-worker", time.Minute, nil)
	require.NoError(t, dispatchErr)
	require.True(t, worked)
	require.Equal(t, 1, fixture.hits)
	lifecycle := fixture.loadVideoLifecycle(accepted.TaskID)
	require.Zero(t, lifecycle.Ledger.ReservedQuota)
	require.Zero(t, lifecycle.Ledger.ActualQuota)
	require.Equal(t, model.OnlineTaskDispatchPhaseLinked, lifecycle.Operation.DispatchPhase)
	quotaAfter := fixture.userQuota(onlineVideoRouteUserID)
	require.Equal(t, int64(common.QuotaFromFloat(0.08*common.QuotaPerUnit)), int64(quotaBefore-quotaAfter))
	require.Equal(t, quotaBefore-quotaAfter, lifecycle.Task.Quota)

	replay := fixture.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-idem-key-00001", body)
	replayed := requireOnlineTaskAccepted(t, replay)
	require.True(t, replayed.Replayed)
	require.Equal(t, accepted.TaskID, replayed.TaskID)
	require.Equal(t, 1, fixture.hits)
	require.Equal(t, quotaAfter, fixture.userQuota(onlineVideoRouteUserID))

	conflictBody := onlineVideoRequestBody(t, "a different prompt", nil)
	conflict := fixture.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-idem-key-00001", conflictBody)
	require.Equal(t, http.StatusConflict, conflict.Code, conflict.Body.String())
	require.Equal(t, "IDEMPOTENCY_CONFLICT", onlineTaskErrorCode(t, conflict.Body.Bytes()))
	require.NotContains(t, conflict.Body.String(), "SECRET_PROMPT_SENTINEL")
	require.Equal(t, 1, fixture.hits)

	get := fixture.request(http.MethodGet, "/api/online/tasks/"+accepted.TaskID, onlineVideoRouteUserID, "", nil)
	require.Equal(t, http.StatusOK, get.Code, get.Body.String())
	var envelope struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(get.Body.Bytes(), &envelope))
	require.Equal(t, "queued", envelope.Data["status"])
	require.Equal(t, "text2video", envelope.Data["type"])
	require.Equal(t, "uploading", envelope.Data["archive_status"])
	require.EqualValues(t, common.QuotaFromFloat(0.08*common.QuotaPerUnit), envelope.Data["estimated_quota"])
	require.NotContains(t, get.Body.String(), "SECRET_PROMPT_SENTINEL")

	ownerList := fixture.request(http.MethodGet, "/api/online/tasks", onlineVideoRouteUserID, "", nil)
	require.Equal(t, http.StatusOK, ownerList.Code, ownerList.Body.String())
	require.Contains(t, ownerList.Body.String(), accepted.TaskID)

	foreignGet := fixture.request(http.MethodGet, "/api/online/tasks/"+accepted.TaskID, onlineVideoRouteOtherUser, "", nil)
	if foreignGet.Code == http.StatusOK {
		var hidden struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(foreignGet.Body.Bytes(), &hidden))
		require.False(t, hidden.Success, foreignGet.Body.String())
	}
	require.Contains(t, foreignGet.Body.String(), "任务不存在")
	require.NotContains(t, foreignGet.Body.String(), accepted.TaskID)
	require.NotContains(t, foreignGet.Body.String(), "SECRET_PROMPT_SENTINEL")

	list := fixture.request(http.MethodGet, "/api/online/tasks", onlineVideoRouteOtherUser, "", nil)
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	require.NotContains(t, list.Body.String(), accepted.TaskID)

	foreignCancel := fixture.request(http.MethodPost, "/api/online/tasks/"+accepted.TaskID+"/cancel", onlineVideoRouteOtherUser, "", nil)
	if foreignCancel.Code == http.StatusOK {
		var hidden struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(foreignCancel.Body.Bytes(), &hidden))
		require.False(t, hidden.Success, foreignCancel.Body.String())
	}
	require.Contains(t, foreignCancel.Body.String(), "任务不存在")
	require.NotContains(t, foreignCancel.Body.String(), accepted.TaskID)
	require.NotContains(t, foreignCancel.Body.String(), "SECRET_PROMPT_SENTINEL")

	cancel := fixture.request(http.MethodPost, "/api/online/tasks/"+accepted.TaskID+"/cancel", onlineVideoRouteUserID, "", nil)
	require.Equal(t, http.StatusConflict, cancel.Code, cancel.Body.String())
	require.NotContains(t, cancel.Body.String(), "SECRET_PROMPT_SENTINEL")
}

func TestOnlineExperienceVideoImage2VideoRequiresOwnedSource(t *testing.T) {
	fixture := setupOnlineVideoRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	missing := onlineVideoRequestBody(t, "need a still", map[string]any{
		"operation": "image2video",
	})
	recorder := fixture.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-missing-src-0001", missing)
	require.Equal(t, http.StatusUnprocessableEntity, recorder.Code, recorder.Body.String())
	require.Equal(t, "VIDEO_PARAMS_UNSUPPORTED", onlineTaskErrorCode(t, recorder.Body.Bytes()))
	require.Zero(t, fixture.hits)

	foreignID := "art_foreign_video_src_01"
	require.NoError(t, fixture.db.Create(&model.Artifact{
		PublicID:   foreignID,
		UserId:     onlineVideoRouteOtherUser,
		Type:       model.ArtifactTypeImage,
		MimeType:   "image/png",
		Filename:   "still.png",
		StorageKey: "other/still.png",
		SizeBytes:  4,
		Status:     model.ArtifactStatusReady,
	}).Error)
	foreign := onlineVideoRequestBody(t, "stolen still", map[string]any{
		"operation":          "image2video",
		"source_artifact_id": foreignID,
	})
	foreignRecorder := fixture.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-foreign-src-0001", foreign)
	require.Equal(t, http.StatusNotFound, foreignRecorder.Code, foreignRecorder.Body.String())
	require.NotContains(t, foreignRecorder.Body.String(), foreignID)
	require.Zero(t, fixture.hits)

	quoteForeign, err := common.Marshal(map[string]any{
		"operation":          "image2video",
		"model":              onlineVideoRouteModel,
		"seconds":            4,
		"resolution":         "720p",
		"source_artifact_id": foreignID,
	})
	require.NoError(t, err)
	quoteRecorder := fixture.request(http.MethodPost, "/api/online/video/quote", onlineVideoRouteUserID, "", quoteForeign)
	require.Equal(t, http.StatusNotFound, quoteRecorder.Code, quoteRecorder.Body.String())
	require.Contains(t, quoteRecorder.Body.String(), "任务不存在")
	require.NotContains(t, quoteRecorder.Body.String(), foreignID)
}

func TestOnlineExperienceVideoArchiveFailureDoesNotResubmit(t *testing.T) {
	fixture := setupOnlineVideoRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	restore := service.SetOnlineExperienceVideoArchiveForTest(func(context.Context, *service.OnlineExperienceTaskSnapshot) error {
		return fmt.Errorf("archive failed")
	})
	t.Cleanup(restore)

	body := onlineVideoRequestBody(t, "archive later", nil)
	accepted := requireOnlineTaskAccepted(t, fixture.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-archive-fail-0001", body))
	worked, dispatchErr := service.RunOnlineVideoDispatchOnce(context.Background(), "archive-route-worker", time.Minute, nil)
	require.NoError(t, dispatchErr)
	require.True(t, worked)
	require.Equal(t, 1, fixture.hits)

	require.NoError(t, fixture.db.Model(&model.Task{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
		"status":      model.TaskStatusSuccess,
		"progress":    "100%",
		"finish_time": common.GetTimestamp(),
	}).Error)

	get := fixture.request(http.MethodGet, "/api/online/tasks/"+accepted.TaskID, onlineVideoRouteUserID, "", nil)
	require.Equal(t, http.StatusOK, get.Code, get.Body.String())
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(get.Body.Bytes(), &envelope))
	require.Equal(t, "in_progress", envelope.Data["status"])
	require.Equal(t, 1, fixture.hits)
}

func setupOnlineVideoRouteFixture(t *testing.T) *onlineVideoRouteFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()

	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousUsingSQLite := common.UsingSQLite
	previousUsingMySQL := common.UsingMySQL
	previousUsingPostgreSQL := common.UsingPostgreSQL
	previousRedisEnabled := common.RedisEnabled
	previousMemoryCacheEnabled := common.MemoryCacheEnabled
	previousGlobalAPIRateLimitEnabled := common.GlobalApiRateLimitEnable
	previousGroups := setting.UserUsableGroups2JSONString()
	previousModelPrices := ratio_setting.ModelPrice2JSONString()
	previousGroupRatios := ratio_setting.GroupRatio2JSONString()
	previousCatalog := ratio_setting.VideoCatalogJSON()

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.GlobalApiRateLimitEnable = false
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"member":"member"}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"online-ws-video":0.02,"online-ws-token-video":0.02}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"member":1}`))
	require.NoError(t, ratio_setting.UpdateVideoCatalog(onlineExperienceVideoCatalogJSON(t)))
	t.Setenv("ONLINE_EXPERIENCE_HARD_OFF", "")

	databasePath := filepath.Join(t.TempDir(), "online-experience-video.db")
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?_busy_timeout=5000&_journal_mode=WAL", databasePath)), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Channel{},
		&model.Ability{},
		&model.Task{},
		&model.Artifact{},
		&model.OnlineTaskOperation{},
		&model.OnlineTaskPayload{},
		&model.OnlineTaskBillingLedger{},
		&model.Log{},
		&model.Token{},
		&model.UserWallet{},
		&model.VideoSubmission{},
		&model.VideoAdmissionGate{},
	))

	fixture := &onlineVideoRouteFixture{
		t:       t,
		db:      db,
		cookies: make(map[int][]*http.Cookie),
	}
	fixture.upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.hits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"up_1","object":"video","status":"queued"}`))
	}))

	for _, user := range []*model.User{
		{
			Id:       onlineVideoRouteUserID,
			Username: "online-video-user-one",
			AffCode:  "oe-video-one",
			Password: "password",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
			Group:    onlineVideoRouteMemberGroup,
			Quota:    5_000_000,
			Setting:  `{"billing_preference":"wallet_only"}`,
		},
		{
			Id:       onlineVideoRouteOtherUser,
			Username: "online-video-user-two",
			AffCode:  "oe-video-two",
			Password: "password",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
			Group:    onlineVideoRouteMemberGroup,
			Quota:    5_000_000,
			Setting:  `{"billing_preference":"wallet_only"}`,
		},
	} {
		require.NoError(t, db.Create(user).Error)
	}

	baseURL := fixture.upstream.URL
	require.NoError(t, db.Create(&model.Channel{
		Id:      21,
		Type:    constant.ChannelTypeOpenAI,
		Key:     "fixture-video-key",
		Name:    onlineVideoRouteModel,
		Status:  common.ChannelStatusEnabled,
		Models:  onlineVideoRouteModel,
		Group:   onlineVideoRouteMemberGroup,
		BaseURL: &baseURL,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     onlineVideoRouteMemberGroup,
		Model:     onlineVideoRouteModel,
		ChannelId: 21,
		Enabled:   true,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id:      22,
		Type:    constant.ChannelTypeDoubaoVideo,
		Key:     "fixture-token-video-key",
		Name:    "online-ws-token-video",
		Status:  common.ChannelStatusEnabled,
		Models:  "online-ws-token-video",
		Group:   onlineVideoRouteMemberGroup,
		BaseURL: &baseURL,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     onlineVideoRouteMemberGroup,
		Model:     "online-ws-token-video",
		ChannelId: 22,
		Enabled:   true,
	}).Error)

	restoreStore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir()))
	engine := gin.New()
	store := cookie.NewStore([]byte("online-experience-video-route-secret"))
	engine.Use(sessions.Sessions("session", store))
	engine.GET("/__online-video/login/:id", func(c *gin.Context) {
		userID, parseErr := strconv.Atoi(c.Param("id"))
		if parseErr != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		var user model.User
		if queryErr := db.First(&user, userID).Error; queryErr != nil {
			c.Status(http.StatusNotFound)
			return
		}
		session := sessions.Default(c)
		session.Set("id", user.Id)
		session.Set("username", user.Username)
		session.Set("role", user.Role)
		session.Set("status", user.Status)
		session.Set("group", user.Group)
		if saveErr := session.Save(); saveErr != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Status(http.StatusNoContent)
	})
	SetApiRouter(engine)
	fixture.engine = engine

	for _, userID := range []int{onlineVideoRouteUserID, onlineVideoRouteOtherUser} {
		loginRecorder := httptest.NewRecorder()
		engine.ServeHTTP(loginRecorder, httptest.NewRequest(http.MethodGet, "/__online-video/login/"+strconv.Itoa(userID), nil))
		require.Equal(t, http.StatusNoContent, loginRecorder.Code)
		fixture.cookies[userID] = loginRecorder.Result().Cookies()
	}

	t.Cleanup(func() {
		restoreStore()
		fixture.upstream.Close()
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.UsingSQLite = previousUsingSQLite
		common.UsingMySQL = previousUsingMySQL
		common.UsingPostgreSQL = previousUsingPostgreSQL
		common.RedisEnabled = previousRedisEnabled
		common.MemoryCacheEnabled = previousMemoryCacheEnabled
		common.GlobalApiRateLimitEnable = previousGlobalAPIRateLimitEnabled
		_ = setting.UpdateUserUsableGroupsByJSONString(previousGroups)
		_ = ratio_setting.UpdateModelPriceByJSONString(previousModelPrices)
		_ = ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatios)
		_ = ratio_setting.UpdateVideoCatalog(previousCatalog)
		_ = sqlDB.Close()
	})
	return fixture
}

func onlineExperienceVideoCatalogJSON(t *testing.T) string {
	t.Helper()
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = onlineVideoRouteModel
	s.Label = "在线视频"
	s.SourceGroup = onlineVideoRouteMemberGroup
	s.Pricing = ratio_setting.VideoPricing{
		Mode:                "combined_seconds",
		MinReferenceSeconds: 4,
		Rates:               map[string]ratio_setting.VideoRate{"720p": {Output: 0.02, Input: 0.01}, "1080p": {Output: 0.04, Input: 0.02}},
	}
	token := ratio_setting.VideoTemplate("seedance")
	token.ID = "online-ws-token-video"
	token.Label = "Token 视频"
	token.SourceGroup = onlineVideoRouteMemberGroup
	token.Pricing = ratio_setting.VideoPricing{
		Mode:           "tokens",
		ReferenceImage: 0,
		Rates:          map[string]ratio_setting.VideoRate{"720p": {Output: 46, Input: 28}, "1080p": {Output: 51, Input: 31}},
	}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s, token.ID: token})
	require.NoError(t, err)
	return string(raw)
}

func onlineVideoRequestBody(t *testing.T, prompt string, overrides map[string]any) []byte {
	t.Helper()
	payload := map[string]any{
		"operation":  "text2video",
		"model":      onlineVideoRouteModel,
		"group":      onlineVideoRouteMemberGroup,
		"prompt":     prompt,
		"seconds":    4,
		"resolution": "720p",
	}
	for key, value := range overrides {
		payload[key] = value
	}
	body, err := common.Marshal(payload)
	require.NoError(t, err)
	return body
}

func (fixture *onlineVideoRouteFixture) request(method, path string, userID int, idempotencyKey string, body []byte) *httptest.ResponseRecorder {
	fixture.t.Helper()
	request := httptest.NewRequest(method, path, bytes.NewReader(body))
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if userID > 0 {
		request.Header.Set("New-Api-User", strconv.Itoa(userID))
		for _, sessionCookie := range fixture.cookies[userID] {
			request.AddCookie(sessionCookie)
		}
	}
	recorder := httptest.NewRecorder()
	fixture.engine.ServeHTTP(recorder, request)
	return recorder
}

func (fixture *onlineVideoRouteFixture) userQuota(userID int) int {
	fixture.t.Helper()
	var user model.User
	require.NoError(fixture.t, fixture.db.Select("id", "quota").First(&user, userID).Error)
	return user.Quota
}

func (fixture *onlineVideoRouteFixture) loadVideoLifecycle(taskID string) onlineVideoLifecycle {
	fixture.t.Helper()
	var lifecycle onlineVideoLifecycle
	require.NoError(fixture.t, fixture.db.Where("task_id = ?", taskID).First(&lifecycle.Task).Error)
	require.NoError(fixture.t, fixture.db.Where("task_id = ?", taskID).First(&lifecycle.Operation).Error)
	require.NoError(fixture.t, fixture.db.Where("task_id = ?", taskID).First(&lifecycle.Artifact).Error)
	require.NoError(fixture.t, fixture.db.Where("task_id = ?", taskID).First(&lifecycle.Ledger).Error)
	return lifecycle
}

func TestOnlineVideoUnknownProviderResponseIsNeverRetriedOrRefunded(t *testing.T) {
	fixture := setupOnlineVideoRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	oldRetries := common.RetryTimes
	common.RetryTimes = 3
	t.Cleanup(func() { common.RetryTimes = oldRetries })
	fixture.upstream.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.hits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"accepted_but_missing_task_identity":true}`))
	})
	before := fixture.userQuota(onlineVideoRouteUserID)
	accepted := requireOnlineTaskAccepted(t, fixture.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-unknown-no-replay", onlineVideoRequestBody(t, "unknown outcome", nil)))
	worked, err := service.RunOnlineVideoDispatchOnce(context.Background(), "unknown-worker", time.Minute, nil)
	require.True(t, worked)
	require.Error(t, err)
	require.Equal(t, 1, fixture.hits)
	lifecycle := fixture.loadVideoLifecycle(accepted.TaskID)
	require.Equal(t, model.TaskStatusReconciling, lifecycle.Task.Status)
	require.Equal(t, model.OnlineTaskDispatchPhaseVideoUnknown, lifecycle.Operation.DispatchPhase)
	require.Less(t, fixture.userQuota(onlineVideoRouteUserID), before, "ambiguous paid submission must not be refunded")
	after := fixture.userQuota(onlineVideoRouteUserID)
	replay := requireOnlineTaskAccepted(t, fixture.request(http.MethodPost, "/api/online/tasks", onlineVideoRouteUserID, "video-unknown-no-replay", onlineVideoRequestBody(t, "unknown outcome", nil)), "reconciling")
	require.True(t, replay.Replayed)
	worked, err = service.RunOnlineVideoDispatchOnce(context.Background(), "restart", time.Minute, nil)
	require.NoError(t, err)
	require.False(t, worked)
	require.Equal(t, 1, fixture.hits)
	require.Equal(t, after, fixture.userQuota(onlineVideoRouteUserID))
}
