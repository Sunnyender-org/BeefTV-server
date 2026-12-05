package relay

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func setupSeedanceFetchTestDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "seedance-fetch.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	oldDB, oldLog := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLog
		conn, _ := db.DB()
		_ = conn.Close()
	})
}

func fetchSeedanceVideo(t *testing.T, taskID string, userID, tokenID int, limited bool, allow map[string]bool) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+taskID, nil)
	c.Set("id", userID)
	c.Set("token_id", tokenID)
	if limited {
		common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
		common.SetContextKey(c, constant.ContextKeyTokenModelLimit, allow)
	}
	c.Params = gin.Params{{Key: "task_id", Value: taskID}}
	_, err := videoFetchByIDRespBodyBuilder(c)
	if err != nil {
		c.JSON(err.StatusCode, gin.H{"error": gin.H{"message": err.Message, "code": err.Code}})
	}
	return rec
}

func TestVideoFetchByIDHidesDeletedSeedanceAndHonorsToken(t *testing.T) {
	setupSeedanceFetchTestDB(t)
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_seed_del", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Data: []byte(`{"id":"cgt-secret"}`),
		Properties:  model.Properties{OriginModelName: "seedance-2.0-mini", Deleted: true},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}).Error)
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_seed_ok", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusQueued, Data: []byte(`{"id":"cgt-secret"}`),
		Properties:  model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}).Error)
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_grok_ok", UserId: 1, Platform: constant.TaskPlatform("63"),
		Status: model.TaskStatusQueued, Data: []byte(`{}`),
		Properties:  model.Properties{OriginModelName: "grok-imagine-video-1.5"},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}).Error)

	rec := fetchSeedanceVideo(t, "task_seed_del", 1, 7, false, nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.NotContains(t, rec.Body.String(), "cgt-")

	rec = fetchSeedanceVideo(t, "task_seed_ok", 1, 8, false, nil)
	require.Equal(t, http.StatusNotFound, rec.Code)

	rec = fetchSeedanceVideo(t, "task_seed_ok", 1, 7, true, map[string]bool{"seedance-2.0-fast": true})
	require.Equal(t, http.StatusNotFound, rec.Code)

	rec = fetchSeedanceVideo(t, "task_seed_ok", 1, 0, false, nil)
	require.NotEqual(t, http.StatusNotFound, rec.Code, "session can fetch own undeleted seedance task")

	rec = fetchSeedanceVideo(t, "task_grok_ok", 1, 8, true, map[string]bool{"nope": true})
	require.NotEqual(t, http.StatusNotFound, rec.Code, "non-seedance keeps user-only access")
}

func TestVideoFetchByIDDeletedAliasSurvivesCatalogRemoval(t *testing.T) {
	setupSeedanceFetchTestDB(t)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_alias_del", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Data: []byte(`{"id":"cgt-secret"}`),
		Properties:  model.Properties{OriginModelName: "custom-seedance-alias", Deleted: true},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}).Error)
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_alias_ok", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusQueued, Data: []byte(`{"id":"cgt-secret"}`),
		Properties:  model.Properties{OriginModelName: "custom-seedance-alias"},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}).Error)
	rec := fetchSeedanceVideo(t, "task_alias_del", 1, 7, false, nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.NotContains(t, rec.Body.String(), "cgt-")
	rec = fetchSeedanceVideo(t, "task_alias_ok", 1, 8, false, nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestVideoFetchByIDDirectVideoDeliveryResponseAndHeader(t *testing.T) {
	setupSeedanceFetchTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoDelivery{}))
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	const directURL = "https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/fetch-direct.mp4?X-Tos-Expires=86400"

	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_seed_direct_ok", SiteMarket: model.WalletMarketEnterprise, UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Data: []byte(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"` + directURL + `"}}`),
		Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: model.TaskPrivateData{
			TokenId:             7,
			WalletMarket:        model.WalletMarketEnterprise,
			BillingState:        model.TaskBillingSettled,
			DirectVideoDelivery: true,
			ResultURL:           directURL,
		},
	}).Error)

	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_seed_managed_ok", SiteMarket: model.WalletMarketEnterprise, UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Data: []byte(`{"id":"cgt-2","status":"succeeded","content":{"video_url":"` + directURL + `"}}`),
		Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: model.TaskPrivateData{
			TokenId:             7,
			WalletMarket:        model.WalletMarketEnterprise,
			BillingState:        model.TaskBillingSettled,
			DirectVideoDelivery: false,
			ResultURL:           directURL,
		},
	}).Error)

	fetch := func(taskID string, sendGetDirectHeader bool) ([]byte, *httptest.ResponseRecorder) {
		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+taskID, nil)
		c.Request.RequestURI = "/v1/videos/" + taskID
		c.Request.Host = "beeftv.cn"
		if sendGetDirectHeader {
			c.Request.Header.Set(service.DirectVideoDeliveryHeader, service.VideoDeliveryPreferenceDirect)
		}
		c.Set("id", 1)
		c.Set("token_id", 7)
		c.Params = gin.Params{{Key: "task_id", Value: taskID}}
		body, err := videoFetchByIDRespBodyBuilder(c)
		require.Nil(t, err)
		return body, rec
	}

	// 1. Server-approved direct video task returns official BytePlus URL, metadata.delivery="direct", and response header without enqueuing COS.
	body, rec := fetch("task_seed_direct_ok", false)
	require.Equal(t, service.VideoDeliveryPreferenceDirect, rec.Header().Get(service.DirectVideoDeliveryHeader))
	var out dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusCompleted, out.Status)
	require.Equal(t, directURL, gjson.GetBytes(body, "video_url").String())
	require.Equal(t, directURL, out.Metadata["url"])
	require.Equal(t, service.VideoDeliveryPreferenceDirect, out.Metadata["delivery"])
	var deliveryCount int64
	require.NoError(t, model.DB.Model(&model.VideoDelivery{}).Count(&deliveryCount).Error)
	require.Zero(t, deliveryCount)

	// 2. Managed task ignores GET-time X-Beeftv-Video-Delivery: direct (legacy desktop backward compatibility) and enqueues COS delivery.
	body, rec = fetch("task_seed_managed_ok", true)
	require.Empty(t, rec.Header().Get(service.DirectVideoDeliveryHeader))
	require.NotContains(t, string(body), directURL)
	out = dto.OpenAIVideo{}
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusInProgress, out.Status)
	require.NoError(t, model.DB.Model(&model.VideoDelivery{}).Count(&deliveryCount).Error)
	require.EqualValues(t, 1, deliveryCount)

	// 3. Legacy GET /v1/video/generations/{id} enforces the same settlement & URL safety gates via TaskModel2Dto.
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_seed_direct_unsettled", SiteMarket: model.WalletMarketEnterprise, UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Data: []byte(`{"id":"cgt-3","content":{"video_url":"` + directURL + `"}}`),
		Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: model.TaskPrivateData{
			TokenId:             7,
			WalletMarket:        model.WalletMarketEnterprise,
			BillingState:        "pending",
			DirectVideoDelivery: true,
			ResultURL:           directURL,
		},
	}).Error)
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_seed_direct_badurl", SiteMarket: model.WalletMarketEnterprise, UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Data: []byte(`{"id":"cgt-4","content":{"video_url":"https://127.0.0.1/private.mp4"}}`),
		Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: model.TaskPrivateData{
			TokenId:             7,
			WalletMarket:        model.WalletMarketEnterprise,
			BillingState:        model.TaskBillingSettled,
			DirectVideoDelivery: true,
			ResultURL:           "https://127.0.0.1/private.mp4",
		},
	}).Error)

	fetchLegacy := func(taskID string) ([]byte, *httptest.ResponseRecorder) {
		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/"+taskID, nil)
		c.Request.RequestURI = "/v1/video/generations/" + taskID
		c.Request.Host = "beeftv.cn"
		c.Set("id", 1)
		c.Set("token_id", 7)
		c.Params = gin.Params{{Key: "task_id", Value: taskID}}
		body, err := videoFetchByIDRespBodyBuilder(c)
		require.Nil(t, err)
		return body, rec
	}

	legacyUnsettled, _ := fetchLegacy("task_seed_direct_unsettled")
	require.Equal(t, string(model.TaskStatusInProgress), gjson.GetBytes(legacyUnsettled, "data.status").String())
	require.Empty(t, gjson.GetBytes(legacyUnsettled, "data.result_url").String())
	require.NotContains(t, string(legacyUnsettled), directURL)

	legacyBad, _ := fetchLegacy("task_seed_direct_badurl")
	require.Equal(t, string(model.TaskStatusFailure), gjson.GetBytes(legacyBad, "data.status").String())
	require.Empty(t, gjson.GetBytes(legacyBad, "data.result_url").String())
	require.NotContains(t, string(legacyBad), "127.0.0.1")

	legacyOK, _ := fetchLegacy("task_seed_direct_ok")
	require.Equal(t, string(model.TaskStatusSuccess), gjson.GetBytes(legacyOK, "data.status").String())
	require.Equal(t, directURL, gjson.GetBytes(legacyOK, "data.result_url").String())
}
