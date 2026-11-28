package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestArtifactDownloadRouteAllowsBrowserSessionWithoutNewApiUserHeader(t *testing.T) {
	setupArtifactDownloadRouterTest(t)

	const artifactID = "art_browser_preview"
	storageKey, err := service.BuildArtifactStorageKey(1, artifactID, "preview.png")
	require.NoError(t, err)
	_, err = service.GetArtifactObjectStore().Put(t.Context(), storageKey, bytes.NewReader([]byte("png-bytes")), "image/png")
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Artifact{
		PublicID:   artifactID,
		UserId:     1,
		Type:       model.ArtifactTypeImage,
		Filename:   "preview.png",
		MimeType:   "image/png",
		SizeBytes:  int64(len("png-bytes")),
		StorageKey: storageKey,
		Status:     model.ArtifactStatusReady,
	}).Error)

	engine := gin.New()
	store := cookie.NewStore([]byte("artifact-download-route-test-secret"))
	engine.Use(sessions.Sessions("session", store))
	engine.GET("/set-session", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("id", 1)
		session.Set("status", common.UserStatusEnabled)
		require.NoError(t, session.Save())
		c.Status(http.StatusNoContent)
	})
	SetApiRouter(engine)

	loginRecorder := httptest.NewRecorder()
	engine.ServeHTTP(loginRecorder, httptest.NewRequest(http.MethodGet, "/set-session", nil))
	require.Equal(t, http.StatusNoContent, loginRecorder.Code)
	require.NotEmpty(t, loginRecorder.Result().Cookies())

	request := httptest.NewRequest(http.MethodGet, "/api/artifacts/"+artifactID+"/download", nil)
	for _, c := range loginRecorder.Result().Cookies() {
		request.AddCookie(c)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "png-bytes", recorder.Body.String())
	require.Contains(t, recorder.Header().Get("Content-Type"), "image/png")
}

func setupArtifactDownloadRouterTest(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.GlobalApiRateLimitEnable = false

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Artifact{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "demo", Status: common.UserStatusEnabled}).Error)
	restoreStore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir()))

	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable = true
		restoreStore()
		model.DB = prevDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
}
