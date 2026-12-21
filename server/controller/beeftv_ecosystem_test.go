package controller_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func makeTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for k, v := range files {
		w, err := zw.Create(k)
		require.NoError(t, err)
		_, err = w.Write([]byte(v))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestEcosystemHeadlessPublishingAuthAndBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("BEEFTV_SKILLHUB_ENABLED", "true")
	t.Setenv("ENTERPRISE_ENABLED", "true")

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "eco-http.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.SkillHubAuthorization{}, &model.BeefTVEcosystemSubmission{}))
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "alice", AffCode: "alice-eco", DisplayName: "Alice", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}).Error)
	require.NoError(t, db.Create(&model.User{Id: 2, Username: "bob", AffCode: "bob-eco", DisplayName: "Bob", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}).Error)

	h := service.NewSkillHub(db, service.NewLocalObjectStore(t.TempDir()), "https://beeftv.cn")
	h.Now = func() time.Time { return time.Unix(1792160000, 0) }
	restore := service.SetSkillHubForTest(h)
	t.Cleanup(restore)

	issueToken := func(ownerID int, client string) string {
		start, err := h.StartAuthorization(client)
		require.NoError(t, err)
		userCode, _ := start["userCode"].(string)
		deviceCode, _ := start["deviceCode"].(string)
		require.NoError(t, h.ApproveAuthorization(userCode, ownerID))
		polled, err := h.PollAuthorization(deviceCode)
		require.NoError(t, err)
		tok, _ := polled["accessToken"].(string)
		require.NotEmpty(t, tok)
		return tok
	}
	aliceToken := issueToken(1, "claude-code")
	bobToken := issueToken(2, "codex")

	// Mount production SiteContext + EnterpriseLocalBoundary middleware chain.
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("synthetic-ecosystem-test-secret"))))
	engine.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	router.SetEcosystemRouter(engine.Group("/api"))

	do := func(req *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	// 1. Inference API key (sk-...) MUST be rejected by SkillHubAuth on beeftv.cn
	reqBad := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/ecosystem/v1/submissions", bytes.NewReader([]byte(`{"kind":"plugin","slug":"bad","title":"Bad"}`)))
	reqBad.Header.Set("Authorization", "Bearer sk-not-a-publishing-token")
	require.Equal(t, http.StatusUnauthorized, do(reqBad).Code)

	// 2. Headless btvpub_ token creates plugin draft -> multipart upload -> submit
	reqCreate := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/ecosystem/v1/submissions", bytes.NewReader([]byte(`{"kind":"plugin","slug":"demo-plugin","title":"Demo Plugin","summary":"Headless upload"}`)))
	reqCreate.Header.Set("Authorization", "Bearer "+aliceToken)
	reqCreate.Header.Set("Content-Type", "application/json")
	wCreate := do(reqCreate)
	require.Equal(t, http.StatusOK, wCreate.Code, "body=%s", wCreate.Body.String())
	require.Equal(t, "no-store", wCreate.Header().Get("Cache-Control"))

	var createEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCreate.Body.Bytes(), &createEnv))
	subID := createEnv.Data.ID
	require.NotEmpty(t, subID)

	// Cross-user IDOR upload must be rejected (404).
	zipBytes := makeTestZip(t, map[string]string{
		"manifest.json": `{"id":"demo-plugin","name":"Demo Plugin","version":"0.1.0"}`,
	})
	reqIDOR := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/ecosystem/v1/submissions/"+subID+"/upload", bytes.NewReader(zipBytes))
	reqIDOR.Header.Set("Authorization", "Bearer "+bobToken)
	reqIDOR.Header.Set("Content-Type", "application/zip")
	require.Equal(t, http.StatusNotFound, do(reqIDOR).Code)

	// Multipart upload through EnterpriseLocalBoundary.
	var bodyBuf bytes.Buffer
	mw := multipart.NewWriter(&bodyBuf)
	fw, err := mw.CreateFormFile("file", "demo-plugin.zip")
	require.NoError(t, err)
	_, err = fw.Write(zipBytes)
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	reqUp := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/ecosystem/v1/submissions/"+subID+"/upload", &bodyBuf)
	reqUp.Header.Set("Authorization", "Bearer "+aliceToken)
	reqUp.Header.Set("Content-Type", mw.FormDataContentType())
	wUp := do(reqUp)
	require.Equal(t, http.StatusOK, wUp.Code, "body=%s", wUp.Body.String())

	reqSub := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/ecosystem/v1/submissions/"+subID+"/submit", bytes.NewReader([]byte(`{}`)))
	reqSub.Header.Set("Authorization", "Bearer "+aliceToken)
	wSub := do(reqSub)
	require.Equal(t, http.StatusOK, wSub.Code, "body=%s", wSub.Body.String())

	// Unapproved submission MUST NOT be downloadable publicly.
	wUnpub := do(httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/beeftv/ecosystem/v1/plugins/"+subID+"/archive", nil))
	require.Equal(t, http.StatusNotFound, wUnpub.Code)

	// Public list passes EnterpriseLocalBoundary with short public cache.
	wList := do(httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/beeftv/ecosystem/v1/plugins", nil))
	require.Equal(t, http.StatusOK, wList.Code)
	require.Contains(t, wList.Header().Get("Cache-Control"), "public")

	// 3. btvpub_ token MUST NOT be allowed on any admin moderation route.
	reqAdminReview := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/ecosystem/v1/admin/submissions/"+subID+"/review", bytes.NewReader([]byte(`{"decision":"approve"}`)))
	reqAdminReview.Header.Set("Authorization", "Bearer "+aliceToken)
	require.Equal(t, http.StatusUnauthorized, do(reqAdminReview).Code)

	reqAdminArchive := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/beeftv/ecosystem/v1/admin/submissions/"+subID+"/archive", nil)
	reqAdminArchive.Header.Set("Authorization", "Bearer "+aliceToken)
	require.Equal(t, http.StatusUnauthorized, do(reqAdminArchive).Code)

	reqAdminUnlist := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/ecosystem/v1/admin/submissions/"+subID+"/unlist", bytes.NewReader([]byte(`{"reason":"test"}`)))
	reqAdminUnlist.Header.Set("Authorization", "Bearer "+aliceToken)
	require.Equal(t, http.StatusUnauthorized, do(reqAdminUnlist).Code)
}
