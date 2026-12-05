package controller

import (
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func exportMediaHandlerFixture(t *testing.T, name string, body []byte) {
	t.Helper()
	dir := os.Getenv("BEEFAPI_MEDIA_WIRE_FIXTURES")
	if dir == "" {
		return
	}
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name+".json"), append(body, '\n'), 0600))
}
func TestManagedMediaQueryHandlerLegacyPunctuationScopeAndSessionReload(t *testing.T) {
	service.ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(service.ResetMediaTaskNotFoundGuardForTest)
	db := setupBeefTVControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}))
	caller := service.MediaTaskCaller{UserID: 41, TokenID: 42, Market: model.WalletMarketDomestic}
	refs := []string{"old/key%value+tail?query", "/leading/slash", "literal%2Fsegment", "hash#and\\slash", "new-attempt-uuid"}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", caller.UserID)
		c.Set("token_id", caller.TokenID)
		c.Set("token_site_scope", caller.Market)
	})
	r.GET("/v1/media/tasks/*task_ref", GetMediaTask)
	for _, ref := range refs {
		row := model.ImageSubmission{ID: service.ImageSubmissionIdentity(caller, ref), CreatedAt: time.Now().Unix(), RequestID: "fixture-original"}
		require.NoError(t, db.Create(&row).Error)
		request := httptest.NewRequest("GET", "/v1/media/tasks/"+url.PathEscape(ref)+"?media_type=image", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, request)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Equal(t, ref, gjson.Get(w.Body.String(), "task_ref").String())
		require.Equal(t, "[]", gjson.Get(w.Body.String(), "outputs").Raw)
		require.Equal(t, service.ManagedMediaProtocolV1, w.Header().Get(service.MediaProtocolHeader))
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		exportMediaHandlerFixture(t, "handler-task-in-progress", w.Body.Bytes())
	}
	missing := httptest.NewRecorder()
	r.ServeHTTP(missing, httptest.NewRequest("GET", "/v1/media/tasks/not-submitted?media_type=image", nil))
	require.Equal(t, 404, missing.Code)
	require.Equal(t, "unknown", gjson.Get(missing.Body.String(), "error.category").String())
	require.Contains(t, missing.Body.String(), "do not resubmit")
	exportMediaHandlerFixture(t, "handler-task-not-found", missing.Body.Bytes())
	// A fresh GORM session has no request-local task state to rely upon.
	previous := model.DB
	model.DB = db.Session(&gorm.Session{NewDB: true})
	defer func() { model.DB = previous }()
	reloaded := httptest.NewRecorder()
	r.ServeHTTP(reloaded, httptest.NewRequest("GET", "/v1/media/tasks/"+url.PathEscape(refs[0])+"?media_type=image", nil))
	require.Equal(t, 200, reloaded.Code)
	caller.TokenID++
	denied := httptest.NewRecorder()
	r.ServeHTTP(denied, httptest.NewRequest("GET", "/v1/media/tasks/"+url.PathEscape(refs[0])+"?media_type=image", nil))
	require.Equal(t, 404, denied.Code)
}
func TestManagedMediaModelsHandlerDiscoveryAndOpaqueImageCapabilities(t *testing.T) {
	service.ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(service.ResetMediaTaskNotFoundGuardForTest)
	db := setupBeefTVControllerTestDB(t)
	oldSelfUse := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() { operation_setting.SelfUseModeEnabled = oldSelfUse })
	mapping := `{"unknown-image-public-id":"hy-image-v3"}`
	require.NoError(t, db.Create(&model.Channel{Id: 5, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled, Models: "unknown-image-public-id", Group: ratio_setting.GlobalUSDPricebookGroup, ModelMapping: &mapping}).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: 5, Model: "unknown-image-public-id", Group: ratio_setting.GlobalUSDPricebookGroup, Enabled: true}).Error)
	r := gin.New()
	r.GET("/v1/models", ListPublicModels)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/v1/models", nil))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, service.ManagedMediaProtocolV1, gjson.Get(w.Body.String(), "media_protocol.version").String())
	require.Equal(t, `["image"]`, gjson.Get(w.Body.String(), "media_protocol.supported_media_types").Raw)
	require.Equal(t, "/v1/media/tasks", gjson.Get(w.Body.String(), "media_protocol.task_submit_url").String())
	require.True(t, gjson.Get(w.Body.String(), "media_protocol.async_supported").Bool())
	require.Equal(t, `["/v1/images/generations","/v1/images/edits"]`, gjson.Get(w.Body.String(), "media_protocol.sync_compat_endpoints").Raw)
	require.Equal(t, "unknown-image-public-id", gjson.Get(w.Body.String(), "data.0.id").String())
	require.Equal(t, "0", gjson.Get(w.Body.String(), "data.0.image_capabilities.references.maxImageBytes").Raw)
	require.Equal(t, "3", gjson.Get(w.Body.String(), "data.0.image_capabilities.references.maxImages").Raw)
	require.Equal(t, `["1K"]`, gjson.Get(w.Body.String(), "data.0.image_capabilities.size.tiers").Raw)
	require.Equal(t, int64(262144), gjson.Get(w.Body.String(), "data.0.image_capabilities.size.minPixels").Int())
	require.Equal(t, int64(1048576), gjson.Get(w.Body.String(), "data.0.image_capabilities.size.maxPixels").Int())
	require.Equal(t, "[]", gjson.Get(w.Body.String(), "data.0.image_capabilities.quality.values").Raw)
	require.Len(t, gjson.Get(w.Body.String(), "data.0.image_capabilities_version").String(), 64)
	exportMediaHandlerFixture(t, "models-discovery-capabilities", w.Body.Bytes())
}

func TestManagedMediaQueryWithoutMediaTypeAutoResolvesAndDetectsAmbiguity(t *testing.T) {
	service.ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(service.ResetMediaTaskNotFoundGuardForTest)
	db := setupBeefTVControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}, &model.VideoSubmission{}, &model.VideoBatch{}, &model.Task{}))
	caller := service.MediaTaskCaller{UserID: 51, TokenID: 52, Market: model.WalletMarketDomestic}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", caller.UserID)
		c.Set("token_id", caller.TokenID)
		c.Set("token_site_scope", caller.Market)
	})
	r.GET("/v1/media/tasks/*task_ref", GetMediaTask)

	require.NoError(t, db.Create(&model.ImageSubmission{
		ID: service.ImageSubmissionIdentity(caller, "auto-img"), CreatedAt: time.Now().Unix(), RequestID: "req-img",
	}).Error)

	seedAsync := func(ref, pubID string, platform constant.TaskPlatform, originModel string) {
		task := model.Task{
			TaskID: pubID, Platform: platform, UserId: caller.UserID, Status: model.TaskStatusQueued,
			Properties: model.Properties{OriginModelName: originModel},
			PrivateData: model.TaskPrivateData{
				TokenId: caller.TokenID, WalletMarket: caller.Market, MediaProtocol: service.ManagedMediaProtocolV1,
			},
		}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, db.Create(&model.VideoSubmission{
			ID: service.VideoSubmissionIdentity(caller, ref), UserID: caller.UserID, TokenID: caller.TokenID,
			Market: caller.Market, TaskID: task.ID, PublicTaskID: pubID, State: "accepted",
		}).Error)
	}
	seedAsync("auto-magi2", "task_magi2_1", constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeHiggsfield)), ratio_setting.HiggsfieldMagi2Model)
	seedAsync("auto-upscale", "task_up_1", constant.TaskPlatformFalUpscale, "topaz-proteus")
	seedAsync("auto-audio", "task_aud_1", constant.TaskPlatformManagedAudio, "seed-audio-1.0")

	// Shared ref across image + video tables tests explicit ambiguity detection.
	require.NoError(t, db.Create(&model.ImageSubmission{
		ID: service.ImageSubmissionIdentity(caller, "shared-ref"), CreatedAt: time.Now().Unix(), RequestID: "req-shared",
	}).Error)
	seedAsync("shared-ref", "task_shared_vid", constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeHiggsfield)), ratio_setting.HiggsfieldMagi2Model)

	for _, tc := range []struct {
		path     string
		wantCode int
		wantType string
		wantErr  string
	}{
		{"/v1/media/tasks/auto-img", 200, "image", ""},
		{"/v1/media/tasks/auto-magi2", 200, "video", ""},
		{"/v1/media/tasks/auto-upscale", 200, "upscale", ""},
		{"/v1/media/tasks/auto-audio", 200, "audio", ""},
		{"/v1/media/tasks/does-not-exist", 404, "", "media_task_not_found"},
		{"/v1/media/tasks/shared-ref", 409, "", "ambiguous_media_type"},
		{"/v1/media/tasks/shared-ref?media_type=image", 200, "image", ""},
		{"/v1/media/tasks/shared-ref?media_type=video", 200, "video", ""},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		require.Equal(t, tc.wantCode, w.Code, tc.path+": "+w.Body.String())
		if tc.wantType != "" {
			require.Equal(t, tc.wantType, gjson.Get(w.Body.String(), "media_type").String(), tc.path)
		}
		if tc.wantErr != "" {
			require.Equal(t, tc.wantErr, gjson.Get(w.Body.String(), "error.code").String(), tc.path)
		}
	}
}

func TestGetMediaTaskNegativeCacheAndRateLimitsRepeated404Polls(t *testing.T) {
	service.ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(service.ResetMediaTaskNotFoundGuardForTest)

	db := setupBeefTVControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}))
	caller := service.MediaTaskCaller{UserID: 77, TokenID: 88, Market: model.WalletMarketEnterprise}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", caller.UserID)
		c.Set("token_id", caller.TokenID)
		c.Set("token_site_scope", caller.Market)
	})
	r.GET("/v1/media/tasks/*task_ref", GetMediaTask)

	missingRef := "ec8a8b0f-71a8-5bac-858f-60166df3166a"
	for i := 0; i < 6; i++ {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/v1/media/tasks/"+missingRef+"?media_type=image", nil))
		require.Equal(t, 404, w.Code, "attempt %d: %s", i+1, w.Body.String())
		require.Equal(t, "media_task_not_found", gjson.Get(w.Body.String(), "error.code").String())
	}

	// 7th poll inside 60s window receives HTTP 429 + Retry-After: 60 without hitting DB.
	limited := httptest.NewRecorder()
	r.ServeHTTP(limited, httptest.NewRequest("GET", "/v1/media/tasks/"+missingRef+"?media_type=image", nil))
	require.Equal(t, 429, limited.Code, limited.Body.String())
	require.Equal(t, "60", limited.Header().Get("Retry-After"))
	require.Equal(t, "media_task_poll_rate_limited", gjson.Get(limited.Body.String(), "error.code").String())
	require.Equal(t, "rate_limit", gjson.Get(limited.Body.String(), "error.category").String())

	// Normal existing task for same caller stays 200 unaffected by dead-task rate limit.
	validRef := "valid-live-task"
	require.NoError(t, db.Create(&model.ImageSubmission{
		ID: service.ImageSubmissionIdentity(caller, validRef), CreatedAt: time.Now().Unix(), RequestID: "live-req",
	}).Error)
	okRec := httptest.NewRecorder()
	r.ServeHTTP(okRec, httptest.NewRequest("GET", "/v1/media/tasks/"+validRef+"?media_type=image", nil))
	require.Equal(t, 200, okRec.Code, okRec.Body.String())

	// Once submission is claimed and cache invalidated, previously-404 ref immediately returns 200.
	require.NoError(t, db.Create(&model.ImageSubmission{
		ID: service.ImageSubmissionIdentity(caller, missingRef), CreatedAt: time.Now().Unix(), RequestID: "late-req",
	}).Error)
	service.InvalidateMediaTaskNotFound(caller, missingRef)
	recovered := httptest.NewRecorder()
	r.ServeHTTP(recovered, httptest.NewRequest("GET", "/v1/media/tasks/"+missingRef+"?media_type=image", nil))
	require.Equal(t, 200, recovered.Code, recovered.Body.String())
}
