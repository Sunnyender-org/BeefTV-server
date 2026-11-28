package controller

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupVideoLifecycleControllerDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	prevDB := model.DB
	prevLog := model.LOG_DB
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Log{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLog
		_ = sqlDB.Close()
	})
	return db
}

func TestListVideosReturnsCallerSeedancePage(t *testing.T) {
	setupVideoLifecycleControllerDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "owner", Quota: 10000}).Error)
	keep := &model.Task{
		TaskID: "task_keep", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{TokenId: 7, ResultURL: "https://tos.example.invalid/signed"},
	}
	otherToken := &model.Task{
		TaskID: "task_other", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{TokenId: 8},
	}
	require.NoError(t, model.DB.Create(keep).Error)
	require.NoError(t, model.DB.Create(otherToken).Error)

	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos?limit=20", nil, 1)
	c.Set("token_id", 7)
	ListVideos(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"id":"task_keep"`)
	require.Contains(t, rec.Body.String(), `/v1/videos/task_keep/content`)
	require.NotContains(t, rec.Body.String(), "task_other")
	require.NotContains(t, rec.Body.String(), "signed")
}

func TestListVideosHonorsModelLimitedToken(t *testing.T) {
	setupVideoLifecycleControllerDB(t)
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_mini", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}).Error)
	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos", nil, 1)
	c.Set("token_id", 7)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"seedance-2.0-fast": true})
	ListVideos(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"data":[]`)
}

func TestDeleteVideoNotFoundForOtherToken(t *testing.T) {
	setupVideoLifecycleControllerDB(t)
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task_secret", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusQueued, Properties: model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}).Error)
	c, rec := newAuthenticatedContext(t, http.MethodDelete, "/v1/videos/task_secret", nil, 1)
	c.Set("token_id", 8)
	c.Params = gin.Params{{Key: "task_id", Value: "task_secret"}}
	DeleteVideo(c)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Contains(t, rec.Body.String(), "Task not found")
	require.NotContains(t, rec.Body.String(), "cgt-")
}

func TestListVideosRejectsBadLimit(t *testing.T) {
	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos?limit=nope", nil, 1)
	c.Set("token_id", 7)
	ListVideos(c)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestListVideosRejectsOffsetPage(t *testing.T) {
	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos?page=9223372036854775807", nil, 1)
	c.Set("token_id", 7)
	ListVideos(c)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "after and limit")
}

func TestListVideosRejectsAfterAndCursor(t *testing.T) {
	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos?after=task_keep&cursor=abc", nil, 1)
	c.Set("token_id", 7)
	ListVideos(c)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "after or cursor")
}
