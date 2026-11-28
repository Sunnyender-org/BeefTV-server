package relay

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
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
