package router

import (
	"archive/zip"
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type hubHTTPFixture struct {
	t       *testing.T
	r       *gin.Engine
	h       *service.SkillHub
	cookies map[int]*http.Cookie
	now     time.Time
}

func newHubHTTPFixture(t *testing.T) *hubHTTPFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, e := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "http.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, e)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.SkillHubAuthorization{}, &model.SkillHubSubmission{}, &model.SkillHubRelease{}, &model.SkillHubIdempotency{}, &model.SkillHubReview{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old; s, _ := db.DB(); s.Close() })
	t.Setenv("BEEFTV_SKILLHUB_ENABLED", "true")
	h := service.NewSkillHub(db, service.NewLocalObjectStore(t.TempDir()), "https://beeftv.app")
	fixture := &hubHTTPFixture{t: t, h: h, cookies: map[int]*http.Cookie{}, now: time.Unix(1792160000, 0)}
	h.Now = func() time.Time { return fixture.now }
	t.Cleanup(service.SetSkillHubForTest(h))
	r := gin.New()
	r.Use(sessions.Sessions("hub-session", cookie.NewStore([]byte("synthetic-only-skillhub-session-secret"))))
	fixture.r = r
	for _, u := range []model.User{{Id: 1, Username: "author", AffCode: "hub-author", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}, {Id: 2, Username: "other", AffCode: "hub-other", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}, {Id: 3, Username: "admin", AffCode: "hub-admin", Status: common.UserStatusEnabled, Role: common.RoleAdminUser}} {
		require.NoError(t, db.Create(&u).Error)
	}
	// This synthetic login handler exists only inside this test's isolated engine.
	r.GET("/test-login/:id", func(c *gin.Context) {
		id, _ := strconv.Atoi(c.Param("id"))
		s := sessions.Default(c)
		s.Set("id", id)
		s.Set("username", "fixture")
		require.NoError(t, s.Save())
		c.Status(204)
	})
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	t.Setenv("ENTERPRISE_ENABLED", "true")
	SetSkillHubRouter(r.Group("/api"))
	for _, id := range []int{1, 2, 3} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/test-login/"+strconv.Itoa(id), nil))
		fixture.cookies[id] = w.Result().Cookies()[0]
	}
	return fixture
}
func (f *hubHTTPFixture) request(method, path string, body any, owner int, token, key string) *httptest.ResponseRecorder {
	f.t.Helper()
	var reader io.Reader
	if body != nil {
		b, e := common.Marshal(body)
		require.NoError(f.t, e)
		reader = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, "https://beeftv.app"+service.SkillHubPrefix+path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://beeftv.app")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	if owner > 0 {
		req.AddCookie(f.cookies[owner])
		req.Header.Set("New-Api-User", strconv.Itoa(owner))
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}
func hubData[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	require.Equal(t, status, w.Code, w.Body.String())
	var envelope struct {
		Success bool `json:"success"`
		Data    T    `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &envelope))
	require.True(t, envelope.Success, w.Body.String())
	return envelope.Data
}
func (f *hubHTTPFixture) token() string {
	start := hubData[map[string]any](f.t, f.request("POST", "/authorizations", map[string]any{"clientName": "External Codex"}, 0, "", ""), 200)
	hubData[map[string]any](f.t, f.request("POST", "/authorizations/"+start["userCode"].(string)+"/approve", nil, 1, "", ""), 200)
	data := hubData[map[string]any](f.t, f.request("POST", "/authorizations/token", map[string]any{"deviceCode": start["deviceCode"]}, 0, "", ""), 200)
	return data["accessToken"].(string)
}

func TestSkillHubHTTPExternalPublishingFullLifecycleAndAuthNegatives(t *testing.T) {
	f := newHubHTTPFixture(t)
	token := f.token()
	m := service.SkillHubMetadata{Name: "HTTP draft", Description: "A useful plan", License: "CC0-1.0", VersionLabel: "1.0.0", Requirements: []string{}, Showcase: []service.SkillHubShowcase{}}
	d := hubData[service.SkillHubDraft](t, f.request("POST", "/submissions", m, 0, token, "external-create"), 201)
	require.Equal(t, 401, f.request("GET", "/submissions", nil, 0, "sk-inference-key", "").Code)
	require.Equal(t, 404, f.request("GET", "/submissions/"+d.SubmissionID, nil, 2, "", "").Code)
	require.Equal(t, 401, f.request("POST", "/authorizations/UNKNOWN/approve", nil, 0, token, "").Code)
	require.Equal(t, 503, f.request("GET", "/admin/submissions", nil, 3, "", "").Code)
	// Upload through a real multipart HTTP request, not a direct service substitute.
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	w, e := zw.Create("SKILL.md")
	require.NoError(t, e)
	_, _ = w.Write([]byte("---\nname: http-plan\ndescription: Plan via external Agent.\n---\n# Plan\nRead the topic.\n"))
	require.NoError(t, zw.Close())
	var multipartBody bytes.Buffer
	mw := multipart.NewWriter(&multipartBody)
	fw, e := mw.CreateFormFile("file", "skill.zip")
	require.NoError(t, e)
	_, _ = fw.Write(archive.Bytes())
	require.NoError(t, mw.WriteField("revision", strconv.Itoa(d.Revision)))
	require.NoError(t, mw.Close())
	req := httptest.NewRequest("POST", "https://beeftv.app"+service.SkillHubPrefix+"/submissions/"+d.SubmissionID+"/uploads", &multipartBody)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	f.r.ServeHTTP(rec, req)
	d = hubData[service.SkillHubDraft](t, rec, 200)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.Equal(t, 404, f.request("GET", "/submissions/"+d.SubmissionID+"/archive", nil, 2, "", "").Code)
	private := f.request("GET", "/submissions/"+d.SubmissionID+"/archive", nil, 1, "", "")
	require.Equal(t, 200, private.Code)
	require.Equal(t, "application/zip", private.Header().Get("Content-Type"))
	require.Equal(t, "no-store", private.Header().Get("Cache-Control"))
	d = hubData[service.SkillHubDraft](t, f.request("POST", "/submissions/"+d.SubmissionID+"/validate", map[string]any{"revision": d.Revision}, 0, token, ""), 200)
	preview := hubData[map[string]any](t, f.request("GET", "/submissions/"+d.SubmissionID+"/preview", nil, 0, token, ""), 200)
	require.Equal(t, d.PreviewDigest, preview["previewDigest"])
	submitBody := map[string]any{"revision": d.Revision, "previewDigest": d.PreviewDigest}
	first := f.request("POST", "/submissions/"+d.SubmissionID+"/submit", submitBody, 0, token, "external-submit")
	d = hubData[service.SkillHubDraft](t, first, 200)
	require.Equal(t, "published", d.Status)
	require.NotEmpty(t, d.ReleaseID)
	second := f.request("POST", "/submissions/"+d.SubmissionID+"/submit", submitBody, 0, token, "external-submit")
	require.Equal(t, first.Body.String(), second.Body.String())
	release := hubData[service.SkillHubReleaseView](t, f.request("GET", "/skills/"+d.SkillID+"/releases/"+d.ReleaseID, nil, 0, "", ""), 200)
	archiveResult := f.request("GET", "/skills/"+d.SkillID+"/releases/"+d.ReleaseID+"/archive", nil, 0, "", "")
	require.Equal(t, 200, archiveResult.Code)
	require.Equal(t, release.ArchiveBytes, int64(archiveResult.Body.Len()))
	require.Contains(t, archiveResult.Header().Get("Content-Disposition"), release.SkillID)
	require.Contains(t, archiveResult.Header().Get("Content-Disposition"), release.VersionLabel)
	require.NotContains(t, archiveResult.Header().Get("Content-Disposition"), "\r")
	require.NotContains(t, archiveResult.Header().Get("Content-Disposition"), "\n")
	require.NotContains(t, first.Body.String(), "objectKey")
	var count int64
	require.NoError(t, f.h.DB.Model(&model.SkillHubRelease{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	hubData[map[string]any](t, f.request("POST", "/authorizations/revoke", nil, 0, token, ""), 200)
	require.Equal(t, 401, f.request("GET", "/submissions", nil, 0, token, "").Code)
}
func TestSkillHubHTTPSessionCSRFFailsClosedAndRoleUsesLiveAccount(t *testing.T) {
	f := newHubHTTPFixture(t)
	for _, origin := range []string{"", "https://evil.example", "null"} {
		req := httptest.NewRequest("POST", "https://beeftv.app"+service.SkillHubPrefix+"/submissions", strings.NewReader(`{}`))
		req.AddCookie(f.cookies[1])
		req.Header.Set("New-Api-User", "1")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		w := httptest.NewRecorder()
		f.r.ServeHTTP(w, req)
		require.Equal(t, 403, w.Code, w.Body.String())
	}
	require.NoError(t, f.h.DB.Model(&model.User{}).Where("id = ?", 3).Update("role", common.RoleCommonUser).Error)
	require.Equal(t, 403, f.request("POST", "/admin/skills/s1/releases/r1/unlist", map[string]any{"reason": "test"}, 3, "", "").Code)
	require.NoError(t, f.h.DB.Model(&model.User{}).Where("id = ?", 1).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, 403, f.request("GET", "/session", nil, 1, "", "").Code)
}
func TestSkillHubHTTPFeatureGateAndPublicExamples(t *testing.T) {
	f := newHubHTTPFixture(t)
	t.Setenv("BEEFTV_SKILLHUB_ENABLED", "false")
	require.Equal(t, 503, f.request("POST", "/authorizations", map[string]any{"clientName": "test"}, 0, "", "").Code)
	catalog := hubData[map[string]any](t, f.request("GET", "/catalog", nil, 0, "", ""), 200)
	require.EqualValues(t, 6, catalog["total"])
}
