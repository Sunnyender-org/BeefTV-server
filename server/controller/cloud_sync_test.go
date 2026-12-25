package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type controllerMockSyncStore struct {
	mu        sync.Mutex
	objects   map[string]int64
	ciEnabled bool
}

func newControllerMockSyncStore() *controllerMockSyncStore {
	return &controllerMockSyncStore{objects: map[string]int64{}}
}

func (m *controllerMockSyncStore) CIEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ciEnabled
}

func (m *controllerMockSyncStore) PutObject(key string, size int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = size
}

func (m *controllerMockSyncStore) PresignPut(_ context.Context, objectKey, mimeType string, sizeBytes int64, _ time.Duration) (string, map[string]string, error) {
	return "https://sync.example.invalid/upload/" + objectKey, map[string]string{
		"Content-Type":           mimeType,
		"Content-Length":         fmt.Sprintf("%d", sizeBytes),
		"x-cos-forbid-overwrite": "true",
	}, nil
}

func (m *controllerMockSyncStore) HeadObject(_ context.Context, objectKey string) (bool, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	size, ok := m.objects[objectKey]
	return ok, size, nil
}

func (m *controllerMockSyncStore) PresignGet(ctx context.Context, objectKey string, ttl time.Duration) (string, error) {
	return m.PresignGetWithOptions(ctx, objectKey, ttl, service.CloudSyncPresignGetOptions{Disposition: "attachment"})
}

func (m *controllerMockSyncStore) PresignGetWithOptions(_ context.Context, objectKey string, _ time.Duration, opts service.CloudSyncPresignGetOptions) (string, error) {
	u := "https://sync.example.invalid/download/" + objectKey
	var q []string
	if opts.Disposition != "" {
		q = append(q, "disposition="+url.QueryEscape(opts.Disposition))
	}
	if opts.ImageProcess != "" {
		q = append(q, opts.ImageProcess)
	}
	if len(q) > 0 {
		u += "?" + strings.Join(q, "&")
	}
	return u, nil
}

func (m *controllerMockSyncStore) DeleteObject(_ context.Context, objectKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, objectKey)
	return nil
}

type cloudSyncTestEnv struct {
	router *gin.Engine
	db     *gorm.DB
	store  *controllerMockSyncStore
	tokenA string
	tokenB string
	userA  *model.User
	userB  *model.User
}

func setupCloudSyncHTTPTest(t *testing.T, enabled bool, quotaBytes, maxBlobBytes int64) *cloudSyncTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")

	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevSQLite := common.UsingSQLite
	prevMySQL := common.UsingMySQL
	prevPG := common.UsingPostgreSQL
	prevRedis := common.RedisEnabled
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"enterprise":1}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","enterprise":"BeefTV"}`))

	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserWallet{},
		&model.Token{},
		&model.DesktopAuthDevice{},
		&model.CloudSyncBlob{},
		&model.CloudSyncCanvas{},
		&model.CloudSyncCanvasRevision{},
		&model.CloudSyncUserPreferences{},
		&model.CloudSyncCanvasSession{},
	))
	model.DB = db
	model.LOG_DB = db

	userA := &model.User{
		Id:          101,
		Username:    "alice",
		DisplayName: "Alice Creator",
		Email:       "alice@example.com",
		Password:    "pw",
		Group:       "default",
		Status:      common.UserStatusEnabled,
		AffCode:     "sync-a",
	}
	userB := &model.User{
		Id:          102,
		Username:    "bob",
		DisplayName: "Bob Creator",
		Email:       "bob@example.com",
		Password:    "pw",
		Group:       "default",
		Status:      common.UserStatusEnabled,
		AffCode:     "sync-b",
	}
	require.NoError(t, db.Create(userA).Error)
	require.NoError(t, db.Create(userB).Error)

	keyA := "syncuserakey0123456789abcdef0123456789abcdef"
	keyB := "syncuserbkey0123456789abcdef0123456789abcdef"
	require.NoError(t, db.Create(&model.Token{
		Id:             201,
		UserId:         userA.Id,
		Key:            keyA,
		Name:           "BeefTV Alice",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}).Error)
	require.NoError(t, db.Create(&model.Token{
		Id:             202,
		UserId:         userB.Id,
		Key:            keyB,
		Name:           "BeefTV Bob",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}).Error)

	mockStore := newControllerMockSyncStore()
	cfg := &service.CloudSyncConfig{
		DefaultQuotaBytes: quotaBytes,
		MaxBlobBytes:      maxBlobBytes,
	}
	var restoreStore func()
	if enabled {
		restoreStore = service.SetCloudSyncStoreForTest(mockStore, cfg)
	} else {
		restoreStore = service.SetCloudSyncStoreForTest(nil, cfg)
	}

	t.Cleanup(func() {
		restoreStore()
		_ = ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`)
		_ = setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","vip":"vip分组"}`)
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.UsingSQLite = prevSQLite
		common.UsingMySQL = prevMySQL
		common.UsingPostgreSQL = prevPG
		common.RedisEnabled = prevRedis
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	g := r.Group("/v1/beeftv/sync")
	g.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	g.Use(middleware.CORS(), middleware.TokenAuth(), middleware.RequireEnterpriseSite())
	{
		g.GET("/status", GetCloudSyncStatus)
		g.POST("/blobs/presign-upload", PresignCloudSyncBlobUpload)
		g.POST("/blobs/confirm", ConfirmCloudSyncBlobs)
		g.POST("/blobs/import", ImportCloudSyncBlob)
		g.POST("/blobs/presign-download", PresignCloudSyncBlobDownload)
		g.GET("/canvases", ListCloudSyncCanvases)
		g.GET("/canvases/:canvas_id", GetCloudSyncCanvas)
		g.PUT("/canvases/:canvas_id", PutCloudSyncCanvas)
		g.DELETE("/canvases/:canvas_id", DeleteCloudSyncCanvas)
		g.GET("/canvases/:canvas_id/revisions", ListCloudSyncCanvasRevisions)
		g.GET("/canvases/:canvas_id/revisions/:rev", GetCloudSyncCanvasRevision)
		g.POST("/trash/purge", PurgeCloudSyncTrash)
		g.GET("/preferences", GetCloudSyncPreferences)
		g.PUT("/preferences", PutCloudSyncPreferences)
		g.GET("/canvases/:canvas_id/sessions", ListCloudSyncCanvasSessions)
		g.PUT("/canvases/:canvas_id/sessions/:session_id", PutCloudSyncCanvasSession)
		g.DELETE("/canvases/:canvas_id/sessions/:session_id", DeleteCloudSyncCanvasSession)
	}

	return &cloudSyncTestEnv{
		router: r,
		db:     db,
		store:  mockStore,
		tokenA: "sk-" + keyA,
		tokenB: "sk-" + keyB,
		userA:  userA,
		userB:  userB,
	}
}

func (e *cloudSyncTestEnv) do(t *testing.T, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		switch v := body.(type) {
		case string:
			buf.WriteString(v)
		default:
			require.NoError(t, json.NewEncoder(&buf).Encode(v))
		}
	}
	req := httptest.NewRequest(method, "https://beeftv.cn"+path, &buf)
	req.Host = "beeftv.cn"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func TestCloudSyncDisabledReturnsStatusFalseAnd503OnEndpoints(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, false, 1024*1024, 512*1024)

	// Anonymous rejected with 401 and still carries Cache-Control: no-store.
	anonRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/status", "", nil)
	require.Equal(t, http.StatusUnauthorized, anonRec.Code)
	require.Equal(t, "no-store", anonRec.Header().Get("Cache-Control"))

	// Status reports enabled: false + user identity cleanly with 200.
	statusRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/status", env.tokenA, nil)
	require.Equal(t, http.StatusOK, statusRec.Code, statusRec.Body.String())
	require.Equal(t, "no-store", statusRec.Header().Get("Cache-Control"))
	var statusBody struct {
		Success bool                            `json:"success"`
		Data    service.CloudSyncStatusResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(statusRec.Body.Bytes(), &statusBody))
	require.True(t, statusBody.Success)
	require.False(t, statusBody.Data.Enabled)
	require.Equal(t, env.userA.Id, statusBody.Data.UserID)
	require.Equal(t, "Alice Creator", statusBody.Data.Username)
	require.Equal(t, int64(1024*1024), statusBody.Data.QuotaBytes)
	require.Equal(t, int64(512*1024), statusBody.Data.MaxBlobBytes)

	// Operational endpoints cleanly return 503 sync_disabled.
	sha := strings.Repeat("a", 64)
	cases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/v1/beeftv/sync/blobs/presign-upload", map[string]any{"items": []map[string]any{{"sha256": sha, "size_bytes": 100, "mime_type": "image/png"}}}},
		{http.MethodPost, "/v1/beeftv/sync/blobs/confirm", map[string]any{"sha256s": []string{sha}}},
		{http.MethodPost, "/v1/beeftv/sync/blobs/presign-download", map[string]any{"sha256s": []string{sha}}},
		{http.MethodGet, "/v1/beeftv/sync/canvases", nil},
		{http.MethodGet, "/v1/beeftv/sync/canvases/c1", nil},
		{http.MethodPut, "/v1/beeftv/sync/canvases/c1", map[string]any{"base_revision": 0, "title": "t", "payload_json": "{}"}},
		{http.MethodDelete, "/v1/beeftv/sync/canvases/c1", nil},
		{http.MethodGet, "/v1/beeftv/sync/canvases/c1/revisions", nil},
		{http.MethodGet, "/v1/beeftv/sync/canvases/c1/revisions/1", nil},
	}
	for _, tc := range cases {
		rec := env.do(t, tc.method, tc.path, env.tokenA, tc.body)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s %s: %s", tc.method, tc.path, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"sync_disabled"`)
	}
}

func TestCloudSyncBlobLifecycleQuotaAndCrossUserIsolation(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, true, 1000, 800)

	shaA1 := strings.Repeat("a", 64)
	shaA2 := strings.Repeat("b", 64)
	shaOversize := strings.Repeat("c", 64)

	// 1. Oversize single blob (> 800 bytes) rejected with 413.
	rec := env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/presign-upload", env.tokenA, map[string]any{
		"items": []map[string]any{{"sha256": shaOversize, "size_bytes": 900, "mime_type": "video/mp4"}},
	})
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	require.Contains(t, rec.Body.String(), `"sync_blob_too_large"`)

	// 2. Presign valid 600-byte blob for User A.
	rec = env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/presign-upload", env.tokenA, map[string]any{
		"items": []map[string]any{{"sha256": shaA1, "size_bytes": 600, "mime_type": "image/png"}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var upResp struct {
		Success bool                                       `json:"success"`
		Data    service.CloudSyncBlobPresignUploadResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &upResp))
	require.True(t, upResp.Success)
	require.Len(t, upResp.Data.Items, 1)
	item := upResp.Data.Items[0]
	require.False(t, item.Exists)
	require.Equal(t, fmt.Sprintf("sync/blobs/v1/u%d/aa/%s", env.userA.Id, shaA1), item.ObjectKey)
	require.Equal(t, "PUT", item.Method)
	require.Equal(t, "image/png", item.Headers["Content-Type"])
	require.Equal(t, "600", item.Headers["Content-Length"])
	require.Equal(t, "true", item.Headers["x-cos-forbid-overwrite"])
	require.NotEmpty(t, item.UploadURL)

	// 3. Confirm BEFORE uploading to COS fails with 400 sync_blob_not_uploaded.
	rec = env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/confirm", env.tokenA, map[string]any{
		"sha256s": []string{shaA1},
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), `"sync_blob_not_uploaded"`)

	// 4. Upload wrong size to COS -> confirm rejects with 400 sync_blob_size_mismatch.
	env.store.PutObject(item.ObjectKey, 599)
	rec = env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/confirm", env.tokenA, map[string]any{
		"sha256s": []string{shaA1},
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), `"sync_blob_size_mismatch"`)

	// 5. Upload exact size -> confirm flips pending -> ready.
	env.store.PutObject(item.ObjectKey, 600)
	rec = env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/confirm", env.tokenA, map[string]any{
		"sha256s": []string{shaA1},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var confirmResp struct {
		Success bool                                 `json:"success"`
		Data    service.CloudSyncBlobConfirmResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &confirmResp))
	require.Equal(t, []string{shaA1}, confirmResp.Data.Confirmed)
	require.Equal(t, int64(600), confirmResp.Data.UsedBytes)

	// 6. Re-presigning same shaA1 returns exists: true (dedup, no upload URL).
	rec = env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/presign-upload", env.tokenA, map[string]any{
		"items": []map[string]any{{"sha256": shaA1, "size_bytes": 600, "mime_type": "image/png"}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var dedupResp struct {
		Success bool                                       `json:"success"`
		Data    service.CloudSyncBlobPresignUploadResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &dedupResp))
	require.True(t, dedupResp.Data.Items[0].Exists)
	require.Empty(t, dedupResp.Data.Items[0].UploadURL)

	// 7. Quota exceeded (600 used + 500 requested > 1000 quota) -> 413 sync_quota_exceeded.
	rec = env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/presign-upload", env.tokenA, map[string]any{
		"items": []map[string]any{{"sha256": shaA2, "size_bytes": 500, "mime_type": "image/png"}},
	})
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	require.Contains(t, rec.Body.String(), `"sync_quota_exceeded"`)

	// 8. Status reports accurate quota, usage, and user identity for User A.
	rec = env.do(t, http.MethodGet, "/v1/beeftv/sync/status", env.tokenA, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var statusResp struct {
		Data service.CloudSyncStatusResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &statusResp))
	require.True(t, statusResp.Data.Enabled)
	require.Equal(t, env.userA.Id, statusResp.Data.UserID)
	require.Equal(t, "Alice Creator", statusResp.Data.Username)
	require.Equal(t, int64(600), statusResp.Data.UsedBytes)
	require.Equal(t, int64(400), statusResp.Data.RemainingBytes)
	require.Equal(t, int64(1), statusResp.Data.BlobCount)

	// 9. User A can presign-download shaA1 (urls map + empty missing + expires_in_seconds);
	//    User B CANNOT download User A's blob (urls empty, shaA1 listed in missing!).
	rec = env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/presign-download", env.tokenA, map[string]any{
		"sha256s": []string{shaA1},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var dlRespA struct {
		Success bool                                         `json:"success"`
		Data    service.CloudSyncBlobPresignDownloadResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &dlRespA))
	require.Contains(t, dlRespA.Data.URLs[shaA1], item.ObjectKey)
	require.Empty(t, dlRespA.Data.Missing)
	require.Equal(t, 900, dlRespA.Data.ExpiresInSeconds)
	require.Len(t, dlRespA.Data.Items, 1)

	rec = env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/presign-download", env.tokenB, map[string]any{
		"sha256s": []string{shaA1},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var dlRespB struct {
		Success bool                                         `json:"success"`
		Data    service.CloudSyncBlobPresignDownloadResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &dlRespB))
	require.Empty(t, dlRespB.Data.URLs)
	require.Equal(t, []string{shaA1}, dlRespB.Data.Missing)
	require.Empty(t, dlRespB.Data.Items)

	// 10. User B CANNOT reference User A's blob SHA256 inside User B's canvas!
	rec = env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_b", env.tokenB, map[string]any{
		"base_revision": 0,
		"title":         "Bob Canvas",
		"payload_json":  `{"nodes":[]}`,
		"resources":     []map[string]any{{"sha256": shaA1, "path": "stolen.png"}},
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), `"sync_blob_missing"`)
	require.Contains(t, rec.Body.String(), shaA1)
}

func TestCloudSyncCanvasConcurrencyRevisionsCapSoftDeleteAndRevive(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, true, 10<<20, 5<<20)

	// Prepare and confirm one blob for User A.
	sha1 := strings.Repeat("d", 64)
	upRec := env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/presign-upload", env.tokenA, map[string]any{
		"items": []map[string]any{{"sha256": sha1, "size_bytes": 256, "mime_type": "image/png"}},
	})
	require.Equal(t, http.StatusOK, upRec.Code)
	env.store.PutObject(fmt.Sprintf("sync/blobs/v1/u%d/dd/%s", env.userA.Id, sha1), 256)
	confRec := env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/confirm", env.tokenA, map[string]any{
		"sha256s": []string{sha1},
	})
	require.Equal(t, http.StatusOK, confRec.Code)

	// Invalid canvas_id and invalid JSON rejected with 400.
	rec := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/bad.id!", env.tokenA, map[string]any{
		"base_revision": 0, "title": "x", "payload_json": "{}",
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec = env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, map[string]any{
		"base_revision": 0, "title": "x", "payload_json": "{not-json",
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// Non-zero base_revision on non-existent canvas -> 409 Conflict with server_revision: 0.
	rec = env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, map[string]any{
		"base_revision": 1, "title": "v1", "payload_json": `{"v":1}`,
	})
	require.Equal(t, http.StatusConflict, rec.Code)
	var conflictResp struct {
		Code string                        `json:"code"`
		Data service.CloudSyncConflictData `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &conflictResp))
	require.Equal(t, "sync_revision_conflict", conflictResp.Code)
	require.Equal(t, int64(0), conflictResp.Data.ServerRevision)

	// Push v1 using canonical `drawings` array.
	rec = env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, map[string]any{
		"base_revision": 0,
		"title":         "Storyboard v1",
		"summary":       "初版",
		"device_name":   "MacBook Pro",
		"payload_json":  `{"v":1}`,
		"drawings":      []map[string]any{{"id": "d1", "color": "#000"}},
		"resources":     []map[string]any{{"sha256": sha1, "kind": "image", "path": "a.png"}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Push v2 using `drawings_json` string.
	rec = env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, map[string]any{
		"base_revision": 1,
		"title":         "Storyboard v2",
		"summary":       "第二版",
		"device_name":   "Mac Mini",
		"payload_json":  `{"v":2}`,
		"drawings_json": `[{"stroke":1}]`,
		"resources":     []map[string]any{{"sha256": sha1, "kind": "image", "path": "a.png"}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Stale push using base_revision=1 -> 409 Conflict with rich server metadata.
	rec = env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, map[string]any{
		"base_revision": 1,
		"title":         "Stale Push",
		"device_name":   "Old Laptop",
		"payload_json":  `{"v":"stale"}`,
	})
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &conflictResp))
	require.Equal(t, "sync_revision_conflict", conflictResp.Code)
	require.Equal(t, "canvas_1", conflictResp.Data.CanvasID)
	require.Equal(t, int64(2), conflictResp.Data.ServerRevision)
	require.NotEmpty(t, conflictResp.Data.ServerContentHash)
	require.Equal(t, "Alice Creator", conflictResp.Data.ServerEditorName)
	require.Equal(t, "Mac Mini", conflictResp.Data.ServerDeviceName)
	require.Greater(t, conflictResp.Data.ServerUpdatedAt, int64(0))

	// Cross-user canvas isolation: User B cannot read, list, update, delete, or view revisions of User A's canvas!
	require.Equal(t, http.StatusNotFound, env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1", env.tokenB, nil).Code)
	require.Equal(t, http.StatusNotFound, env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/revisions", env.tokenB, nil).Code)
	require.Equal(t, http.StatusNotFound, env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/revisions/1", env.tokenB, nil).Code)
	require.Equal(t, http.StatusNotFound, env.do(t, http.MethodDelete, "/v1/beeftv/sync/canvases/canvas_1", env.tokenB, nil).Code)
	listBRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases", env.tokenB, nil)
	require.Equal(t, http.StatusOK, listBRec.Code)
	var listResp struct {
		Data service.CloudSyncCanvasListResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(listBRec.Body.Bytes(), &listResp))
	require.Empty(t, listResp.Data.Items)
	require.False(t, listResp.Data.HasMore)

	// GET canvas returns BOTH `drawings` + `drawings_json` and `resources` + `resource_manifest_json`.
	getRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, nil)
	require.Equal(t, http.StatusOK, getRec.Code)
	var detailResp struct {
		Data service.CloudSyncCanvasDetail `json:"data"`
	}
	require.NoError(t, json.Unmarshal(getRec.Body.Bytes(), &detailResp))
	require.Equal(t, int64(2), detailResp.Data.CloudRevision)
	require.Equal(t, `{"v":2}`, detailResp.Data.PayloadJSON)
	require.Equal(t, `[{"stroke":1}]`, detailResp.Data.DrawingsJSON)
	require.JSONEq(t, `[{"stroke":1}]`, string(detailResp.Data.Drawings))
	require.Contains(t, detailResp.Data.ResourceManifestJSON, `"kind":"image"`)
	require.Equal(t, 1, detailResp.Data.ResourceCount)

	// Push revisions 3..205 to verify the 200-revision safety cap (revisions 6..205 retained; 1..5 pruned).
	for rev := int64(3); rev <= 205; rev++ {
		rec = env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, map[string]any{
			"base_revision": rev - 1,
			"title":         fmt.Sprintf("Storyboard v%d", rev),
			"summary":       fmt.Sprintf("rev %d", rev),
			"device_name":   "Mac Mini",
			"payload_json":  fmt.Sprintf(`{"v":%d}`, rev),
		})
		require.Equal(t, http.StatusOK, rec.Code, "rev %d: %s", rev, rec.Body.String())
	}

	revsRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/revisions", env.tokenA, nil)
	require.Equal(t, http.StatusOK, revsRec.Code)
	var revListResp struct {
		Data service.CloudSyncRevisionListResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(revsRec.Body.Bytes(), &revListResp))
	require.Len(t, revListResp.Data.Items, 200)
	require.Equal(t, int64(205), revListResp.Data.Items[0].CloudRevision)
	require.Equal(t, int64(6), revListResp.Data.Items[199].CloudRevision)

	// Pruned rev 5 returns 404; retained rev 6 returns exact snapshot with drawings & drawings_json.
	require.Equal(t, http.StatusNotFound, env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/revisions/5", env.tokenA, nil).Code)
	rev6Rec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/revisions/6", env.tokenA, nil)
	require.Equal(t, http.StatusOK, rev6Rec.Code)
	var revDetail struct {
		Data service.CloudSyncRevisionDetail `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rev6Rec.Body.Bytes(), &revDetail))
	require.Equal(t, int64(6), revDetail.Data.CloudRevision)
	require.Equal(t, `{"v":6}`, revDetail.Data.PayloadJSON)
	require.JSONEq(t, `[]`, string(revDetail.Data.Drawings))

	// Soft delete: stale base_revision -> 409; matching base_revision -> 200 tombstone + rev 206 summary "移出云同步".
	require.Equal(t, http.StatusConflict, env.do(t, http.MethodDelete, "/v1/beeftv/sync/canvases/canvas_1?base_revision=204", env.tokenA, nil).Code)

	delRec := env.do(t, http.MethodDelete, "/v1/beeftv/sync/canvases/canvas_1?base_revision=205&device_name=MacBook", env.tokenA, nil)
	require.Equal(t, http.StatusOK, delRec.Code, delRec.Body.String())
	var delResp struct {
		Data service.CloudSyncDeleteCanvasResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(delRec.Body.Bytes(), &delResp))
	require.True(t, delResp.Data.Deleted)
	require.Equal(t, int64(206), delResp.Data.CloudRevision)

	// Repeated DELETE is idempotent: does NOT increment cloud_revision or append duplicate revision.
	delAgainRec := env.do(t, http.MethodDelete, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, nil)
	require.Equal(t, http.StatusOK, delAgainRec.Code, delAgainRec.Body.String())
	var delAgainResp struct {
		Data service.CloudSyncDeleteCanvasResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(delAgainRec.Body.Bytes(), &delAgainResp))
	require.True(t, delAgainResp.Data.Deleted)
	require.Equal(t, int64(206), delAgainResp.Data.CloudRevision)

	// GET soft-deleted canvas returns 404 by default, 200 with include_deleted=true.
	require.Equal(t, http.StatusNotFound, env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, nil).Code)
	getDeletedRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1?include_deleted=true", env.tokenA, nil)
	require.Equal(t, http.StatusOK, getDeletedRec.Code)
	require.Contains(t, getDeletedRec.Body.String(), `"deleted":true`)

	// Hidden from default canvas list, visible with include_deleted=true.
	listDefaultRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases", env.tokenA, nil)
	require.Equal(t, http.StatusOK, listDefaultRec.Code)
	var listDefaultResp struct {
		Data service.CloudSyncCanvasListResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(listDefaultRec.Body.Bytes(), &listDefaultResp))
	require.Empty(t, listDefaultResp.Data.Items)

	listAllRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases?include_deleted=true", env.tokenA, nil)
	require.Equal(t, http.StatusOK, listAllRec.Code)
	var listAllResp struct {
		Data service.CloudSyncCanvasListResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(listAllRec.Body.Bytes(), &listAllResp))
	require.Len(t, listAllResp.Data.Items, 1)
	require.True(t, listAllResp.Data.Items[0].Deleted)
	require.Equal(t, int64(206), listAllResp.Data.Items[0].CloudRevision)

	// Delete revision recorded with exact summary "移出云同步" and cap preserved (revs 7..206).
	rev206Rec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/revisions/206", env.tokenA, nil)
	require.Equal(t, http.StatusOK, rev206Rec.Code)
	require.NoError(t, json.Unmarshal(rev206Rec.Body.Bytes(), &revDetail))
	require.Equal(t, "移出云同步", revDetail.Data.Summary)
	require.Equal(t, "MacBook", revDetail.Data.DeviceName)
	require.Equal(t, http.StatusNotFound, env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1/revisions/6", env.tokenA, nil).Code)

	// Reviving a soft-deleted canvas: stale non-zero base_revision -> 409; base_revision=0 -> revives to rev 207!
	require.Equal(t, http.StatusConflict, env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, map[string]any{
		"base_revision": 205, "title": "Stale Revive", "payload_json": `{"revived":false}`,
	}).Code)

	reviveRec := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, map[string]any{
		"base_revision": 0, "title": "Revived", "payload_json": `{"revived":true}`,
	})
	require.Equal(t, http.StatusOK, reviveRec.Code, reviveRec.Body.String())
	var reviveResp struct {
		Data service.CloudSyncCanvasSummary `json:"data"`
	}
	require.NoError(t, json.Unmarshal(reviveRec.Body.Bytes(), &reviveResp))
	require.False(t, reviveResp.Data.Deleted)
	require.Equal(t, int64(207), reviveResp.Data.CloudRevision)
	require.Equal(t, http.StatusOK, env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_1", env.tokenA, nil).Code)
}

func TestCloudSyncCanvasKeysetPagination(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, true, 10<<20, 5<<20)

	// Create 5 canvases across 3 distinct timestamps (including ties on updated_at).
	timestamps := []struct {
		id string
		ts int64
	}{
		{"c_a", 1_700_000_100},
		{"c_b", 1_700_000_200},
		{"c_c", 1_700_000_200},
		{"c_d", 1_700_000_300},
		{"c_e", 1_700_000_300},
	}
	for _, entry := range timestamps {
		ts := entry.ts
		restore := service.SetCloudSyncNowForTest(func() time.Time { return time.Unix(ts, 0) })
		rec := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/"+entry.id, env.tokenA, map[string]any{
			"base_revision": 0, "title": entry.id, "payload_json": `{}`,
		})
		restore()
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}

	// Expected order: (300, c_d), (300, c_e), (200, c_b), (200, c_c), (100, c_a).
	var collected []string
	cursor := ""
	pages := 0
	for {
		path := "/v1/beeftv/sync/canvases?limit=2"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		rec := env.do(t, http.MethodGet, path, env.tokenA, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var page struct {
			Data service.CloudSyncCanvasListResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
		for _, item := range page.Data.Items {
			collected = append(collected, item.CanvasID)
		}
		pages++
		if !page.Data.HasMore {
			require.Empty(t, page.Data.NextCursor)
			break
		}
		require.NotEmpty(t, page.Data.NextCursor)
		cursor = page.Data.NextCursor
	}
	require.Equal(t, 3, pages)
	require.Equal(t, []string{"c_d", "c_e", "c_b", "c_c", "c_a"}, collected)

	// Invalid cursor rejected with 400.
	badCursorRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases?cursor=not-a-cursor", env.tokenA, nil)
	require.Equal(t, http.StatusBadRequest, badCursorRec.Code)
}

func TestEnterpriseBoundaryRejectsInvalidCloudSyncMethodsAndPaths(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, true, 1024, 1024)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/beeftv/sync/status"},
		{http.MethodGet, "/v1/beeftv/sync/blobs/presign-upload"},
		{http.MethodPost, "/v1/beeftv/sync/canvases"},
		{http.MethodDelete, "/v1/beeftv/sync/canvases/c1/revisions"},
		{http.MethodGet, "/v1/beeftv/sync/unknown"},
	} {
		rec := env.do(t, tc.method, tc.path, env.tokenA, nil)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s %s: %s", tc.method, tc.path, rec.Body.String())
	}
}

func TestCloudSyncCanvasProjectFolderHTTPContract(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, true, 10<<20, 5<<20)

	// 1. Explicit folder_id + folder_name round-trips across PUT / GET / LIST.
	putRec := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/c_proj_1", env.tokenA, map[string]any{
		"base_revision": 0,
		"title":         "Shot 01",
		"folder_id":     "proj_100",
		"folder_name":   "广告片 A",
		"payload_json":  `{"nodes":[]}`,
	})
	require.Equal(t, http.StatusOK, putRec.Code, putRec.Body.String())
	var putResp struct {
		Data service.CloudSyncCanvasSummary `json:"data"`
	}
	require.NoError(t, json.Unmarshal(putRec.Body.Bytes(), &putResp))
	require.Equal(t, "proj_100", putResp.Data.FolderID)
	require.Equal(t, "广告片 A", putResp.Data.FolderName)

	getRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/c_proj_1", env.tokenA, nil)
	require.Equal(t, http.StatusOK, getRec.Code, getRec.Body.String())
	var getResp struct {
		Data service.CloudSyncCanvasDetail `json:"data"`
	}
	require.NoError(t, json.Unmarshal(getRec.Body.Bytes(), &getResp))
	require.Equal(t, "proj_100", getResp.Data.FolderID)
	require.Equal(t, "广告片 A", getResp.Data.FolderName)

	// 2. Legacy client omitting folder_id/folder_name falls back to payload_json.
	putLegacy := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/c_proj_2", env.tokenA, map[string]any{
		"base_revision": 0,
		"title":         "Shot 02",
		"payload_json":  `{"folderId":"proj_200","libraryFolder":{"id":"proj_200","name":"宣传片 B"}}`,
	})
	require.Equal(t, http.StatusOK, putLegacy.Code, putLegacy.Body.String())

	// 3. Ungrouped canvas omits folder_id / folder_name in JSON output (omitempty backward compatibility).
	putUngrouped := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/c_standalone", env.tokenA, map[string]any{
		"base_revision": 0,
		"title":         "Standalone",
		"payload_json":  `{"nodes":[]}`,
	})
	require.Equal(t, http.StatusOK, putUngrouped.Code, putUngrouped.Body.String())
	require.NotContains(t, putUngrouped.Body.String(), `"folder_id"`)
	require.NotContains(t, putUngrouped.Body.String(), `"folder_name"`)

	// 4. LIST returns all canvases with accurate folder metadata.
	listRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases", env.tokenA, nil)
	require.Equal(t, http.StatusOK, listRec.Code, listRec.Body.String())
	var listResp struct {
		Data service.CloudSyncCanvasListResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(listRec.Body.Bytes(), &listResp))
	byID := map[string]service.CloudSyncCanvasSummary{}
	for _, item := range listResp.Data.Items {
		byID[item.CanvasID] = item
	}
	require.Equal(t, "proj_100", byID["c_proj_1"].FolderID)
	require.Equal(t, "广告片 A", byID["c_proj_1"].FolderName)
	require.Equal(t, "proj_200", byID["c_proj_2"].FolderID)
	require.Equal(t, "宣传片 B", byID["c_proj_2"].FolderName)
	require.Empty(t, byID["c_standalone"].FolderID)
	require.Empty(t, byID["c_standalone"].FolderName)

	// 5. Legacy PUT omitting folder_id/folder_name on an already-grouped live canvas preserves grouping.
	legacyUpdateRec := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/c_proj_1", env.tokenA, map[string]any{
		"base_revision": 1,
		"title":         "Shot 01 (v2.9.4 edit)",
		"payload_json":  `{"folderId":"","libraryFolder":{"id":"proj_stale","name":"过期"},"nodes":[{"id":"n1"}]}`,
	})
	require.Equal(t, http.StatusOK, legacyUpdateRec.Code, legacyUpdateRec.Body.String())
	var legacyUpdateResp struct {
		Data service.CloudSyncCanvasSummary `json:"data"`
	}
	require.NoError(t, json.Unmarshal(legacyUpdateRec.Body.Bytes(), &legacyUpdateResp))
	require.Equal(t, "proj_100", legacyUpdateResp.Data.FolderID)
	require.Equal(t, "广告片 A", legacyUpdateResp.Data.FolderName)

	// 6. Modern explicit ungroup (`"folder_id": ""`) clears both folder_id and folder_name even with stale libraryFolder in payload_json.
	ungroupRec := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/c_proj_1", env.tokenA, map[string]any{
		"base_revision": 2,
		"title":         "Shot 01 (ungrouped)",
		"folder_id":     "",
		"payload_json":  `{"folderId":"proj_100","libraryFolder":{"id":"proj_100","name":"广告片 A"}}`,
	})
	require.Equal(t, http.StatusOK, ungroupRec.Code, ungroupRec.Body.String())
	require.NotContains(t, ungroupRec.Body.String(), `"folder_id"`)
	require.NotContains(t, ungroupRec.Body.String(), `"folder_name"`)
	getAfterUngroup := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/c_proj_1", env.tokenA, nil)
	require.Equal(t, http.StatusOK, getAfterUngroup.Code, getAfterUngroup.Body.String())
	require.NotContains(t, getAfterUngroup.Body.String(), `"folder_id"`)
	require.NotContains(t, getAfterUngroup.Body.String(), `"folder_name"`)

	// 7. Overlong explicit folder_id rejected with 400 invalid_request.
	badRec := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/c_bad_folder_http", env.tokenA, map[string]any{
		"base_revision": 0,
		"title":         "Bad",
		"folder_id":     strings.Repeat("x", 81),
		"payload_json":  `{}`,
	})
	require.Equal(t, http.StatusBadRequest, badRec.Code, badRec.Body.String())
	require.Contains(t, badRec.Body.String(), `"invalid_request"`)
}

func TestCloudSyncTrashPurgeHTTPContract(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, true, 10_000, 5_000)

	shaA := strings.Repeat("1", 64)
	presignRec := env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/presign-upload", env.tokenA, map[string]any{
		"items": []map[string]any{{"sha256": shaA, "size_bytes": 4000, "mime_type": "video/mp4"}},
	})
	require.Equal(t, http.StatusOK, presignRec.Code, presignRec.Body.String())
	var presignResp struct {
		Data service.CloudSyncBlobPresignUploadResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(presignRec.Body.Bytes(), &presignResp))
	env.store.PutObject(presignResp.Data.Items[0].ObjectKey, 4000)

	confirmRec := env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/confirm", env.tokenA, map[string]any{
		"sha256s": []string{shaA},
	})
	require.Equal(t, http.StatusOK, confirmRec.Code, confirmRec.Body.String())

	putRec := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/c_trash_http", env.tokenA, map[string]any{
		"base_revision": 0,
		"title":         "To Delete",
		"payload_json":  `{"nodes":[],"connections":[]}`,
		"resources":     []map[string]any{{"sha256": shaA, "size_bytes": 4000}},
	})
	require.Equal(t, http.StatusOK, putRec.Code, putRec.Body.String())

	delRec := env.do(t, http.MethodDelete, "/v1/beeftv/sync/canvases/c_trash_http", env.tokenA, nil)
	require.Equal(t, http.StatusOK, delRec.Code, delRec.Body.String())

	// Status reports 1 trashed canvas with 24h retention and still 4000 bytes used until purged.
	statusBefore := env.do(t, http.MethodGet, "/v1/beeftv/sync/status", env.tokenA, nil)
	require.Equal(t, http.StatusOK, statusBefore.Code)
	var stBefore struct {
		Data service.CloudSyncStatusResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(statusBefore.Body.Bytes(), &stBefore))
	require.Equal(t, int64(1), stBefore.Data.TrashCanvasCount)
	require.Equal(t, 24, stBefore.Data.TrashRetentionHours)
	require.Equal(t, int64(4000), stBefore.Data.UsedBytes)

	// User B purging their trash must NEVER affect User A's trash or blobs.
	purgeB := env.do(t, http.MethodPost, "/v1/beeftv/sync/trash/purge", env.tokenB, nil)
	require.Equal(t, http.StatusOK, purgeB.Code, purgeB.Body.String())
	var purgeBResp struct {
		Data service.CloudSyncTrashPurgeResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(purgeB.Body.Bytes(), &purgeBResp))
	require.Equal(t, 0, purgeBResp.Data.PurgedCanvases)
	require.Equal(t, 0, purgeBResp.Data.FreedBlobs)

	// User A purging frees both trash canvas and its 4000-byte blob immediately.
	purgeA := env.do(t, http.MethodPost, "/v1/beeftv/sync/trash/purge", env.tokenA, nil)
	require.Equal(t, http.StatusOK, purgeA.Code, purgeA.Body.String())
	var purgeAResp struct {
		Data service.CloudSyncTrashPurgeResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(purgeA.Body.Bytes(), &purgeAResp))
	require.Equal(t, 1, purgeAResp.Data.PurgedCanvases)
	require.Equal(t, 1, purgeAResp.Data.FreedBlobs)
	require.Equal(t, int64(4000), purgeAResp.Data.FreedBytes)
	require.Equal(t, int64(0), purgeAResp.Data.UsedBytes)

	statusAfter := env.do(t, http.MethodGet, "/v1/beeftv/sync/status", env.tokenA, nil)
	require.Equal(t, http.StatusOK, statusAfter.Code)
	var stAfter struct {
		Data service.CloudSyncStatusResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(statusAfter.Body.Bytes(), &stAfter))
	require.Equal(t, int64(0), stAfter.Data.TrashCanvasCount)
	require.Equal(t, int64(0), stAfter.Data.UsedBytes)
}

func TestCloudSyncTeamBoundAPIKeyScopeAndMalformedWebPurge(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, true, 10<<20, 5<<20)
	require.NoError(t, env.db.AutoMigrate(
		&model.BeefTVMembershipPlan{},
		&model.BeefTVMembership{},
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
	))
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())

	// Create two Studio teams owned by User A.
	teamA, _, err := model.CreateBeefTVTeamForAdmin(env.userA.Id, "Team A", 5, 30, time.Now())
	require.NoError(t, err)
	teamB, _, err := model.CreateBeefTVTeamForAdmin(env.userA.Id, "Team B", 5, 30, time.Now())
	require.NoError(t, err)

	// Put a personal canvas under User A so we prove team-bound key never touches personal space.
	putPersonal := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/c_personal", env.tokenA, map[string]any{
		"base_revision": 0,
		"title":         "Personal Only",
		"payload_json":  `{"nodes":[]}`,
	})
	require.Equal(t, http.StatusOK, putPersonal.Code, putPersonal.Body.String())

	// Create a team-bound API key locked to Team A.
	teamKey := "syncteamakey0123456789abcdef0123456789abcdef"
	require.NoError(t, env.db.Create(&model.Token{
		Id:             205,
		UserId:         env.userA.Id,
		Key:            teamKey,
		Name:           "Team A Bound Key",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
		TeamID:         teamA.ID,
	}).Error)
	tokenTeamA := "sk-" + teamKey

	// 1. Calling /status with team-bound key and NO ?team_id/header defaults to Team A (never personal!).
	stRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/status", tokenTeamA, nil)
	require.Equal(t, http.StatusOK, stRec.Code, stRec.Body.String())
	var stBody struct {
		Data service.CloudSyncStatusResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(stRec.Body.Bytes(), &stBody))
	require.Equal(t, "team", stBody.Data.SpaceType)
	require.Equal(t, teamA.PublicID, stBody.Data.TeamID)

	// 2. Listing canvases with team-bound key sees zero personal canvases.
	listRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases", tokenTeamA, nil)
	require.Equal(t, http.StatusOK, listRec.Code, listRec.Body.String())
	require.NotContains(t, listRec.Body.String(), "c_personal")

	// 3. Attempting to escape to Team B via ?team_id=teamB is rejected with 403 sync_team_access_denied.
	escapeRec := env.do(t, http.MethodGet, "/v1/beeftv/sync/status?team_id="+teamB.PublicID, tokenTeamA, nil)
	require.Equal(t, http.StatusForbidden, escapeRec.Code, escapeRec.Body.String())
	require.Contains(t, escapeRec.Body.String(), "sync_team_access_denied")

	// 4. Personal key with conflicting header vs query team_id is rejected with 400 invalid_request.
	req := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/beeftv/sync/status?team_id="+teamB.PublicID, nil)
	req.Host = "beeftv.cn"
	req.Header.Set("Authorization", "Bearer "+env.tokenA)
	req.Header.Set("X-BeefTV-Team-ID", teamA.PublicID)
	conflictRec := httptest.NewRecorder()
	env.router.ServeHTTP(conflictRec, req)
	require.Equal(t, http.StatusBadRequest, conflictRec.Code, conflictRec.Body.String())
	require.Contains(t, conflictRec.Body.String(), "invalid_request")

	// 5. PurgeCloudSyncTrashWeb rejects malformed JSON with 400 instead of silently purging personal trash.
	webRouter := gin.New()
	webRouter.Use(middleware.SiteContext(), func(c *gin.Context) {
		c.Set("id", env.userA.Id)
		c.Next()
	})
	webRouter.POST("/api/beeftv/cloud-sync/trash/purge", PurgeCloudSyncTrashWeb)
	badReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/beeftv/cloud-sync/trash/purge", strings.NewReader(`{"team_id":`))
	badReq.Host = "beeftv.cn"
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	webRouter.ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusBadRequest, badRec.Code, badRec.Body.String())
	require.Contains(t, badRec.Body.String(), "invalid_request")
}

func TestCloudSyncPreferencesAndSessionsHTTP(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, true, 10<<20, 5<<20)
	require.NoError(t, env.db.AutoMigrate(
		&model.BeefTVMembershipPlan{},
		&model.BeefTVMembership{},
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
	))
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())

	team, _, err := model.CreateBeefTVTeamForAdmin(env.userA.Id, "Studio Alpha", 5, 30, time.Now())
	require.NoError(t, err)
	_, _, err = model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole:        common.RoleRootUser,
		TeamPublicID:     team.PublicID,
		TargetUserID:     env.userB.Id,
		Role:             model.BeefTVTeamRoleMember,
		LimitMode:        model.BeefTVLimitModeUnlimited,
		CloudSyncEnabled: true,
	}, time.Now())
	require.NoError(t, err)

	// Create a team-bound API key locked to Studio Alpha.
	teamKey := "syncteamalpha0123456789abcdef0123456789abcde"
	require.NoError(t, env.db.Create(&model.Token{
		Id:             209,
		UserId:         env.userA.Id,
		Key:            teamKey,
		Name:           "Studio Alpha Key",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
		TeamID:         team.ID,
	}).Error)
	tokenTeam := "sk-" + teamKey

	// 1. Preferences must reject team-bound keys, X-BeefTV-Team-ID header, and ?team_id= query with 403.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		token  string
		header string
		body   any
	}{
		{"team-bound key GET", http.MethodGet, "/v1/beeftv/sync/preferences", tokenTeam, "", nil},
		{"team-bound key PUT", http.MethodPut, "/v1/beeftv/sync/preferences", tokenTeam, "", map[string]any{"base_revision": 0, "preferences": map[string]any{"theme": "dark"}}},
		{"personal key with ?team_id= GET", http.MethodGet, "/v1/beeftv/sync/preferences?team_id=" + team.PublicID, env.tokenA, "", nil},
		{"personal key with ?team_id= PUT", http.MethodPut, "/v1/beeftv/sync/preferences?team_id=" + team.PublicID, env.tokenA, "", map[string]any{"base_revision": 0, "preferences": map[string]any{"theme": "dark"}}},
		{"personal key with X-BeefTV-Team-ID GET", http.MethodGet, "/v1/beeftv/sync/preferences", env.tokenA, team.PublicID, nil},
		{"personal key with X-BeefTV-Team-ID PUT", http.MethodPut, "/v1/beeftv/sync/preferences", env.tokenA, team.PublicID, map[string]any{"base_revision": 0, "preferences": map[string]any{"theme": "dark"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var bodyBuf bytes.Buffer
			if tc.body != nil {
				require.NoError(t, json.NewEncoder(&bodyBuf).Encode(tc.body))
			}
			req := httptest.NewRequest(tc.method, "https://beeftv.cn"+tc.path, &bodyBuf)
			req.Host = "beeftv.cn"
			req.Header.Set("Authorization", "Bearer "+tc.token)
			if tc.body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			if tc.header != "" {
				req.Header.Set("X-BeefTV-Team-ID", tc.header)
			}
			rec := httptest.NewRecorder()
			env.router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "sync_preferences_personal_only")
		})
	}

	// 2. Personal key GET/PUT preferences: 200 -> 409 CAS -> 413 oversize.
	getEmpty := env.do(t, http.MethodGet, "/v1/beeftv/sync/preferences", env.tokenA, nil)
	require.Equal(t, http.StatusOK, getEmpty.Code, getEmpty.Body.String())
	require.Contains(t, getEmpty.Body.String(), `"exists":false`)

	putPref := env.do(t, http.MethodPut, "/v1/beeftv/sync/preferences", env.tokenA, map[string]any{
		"base_revision": 0,
		"device_name":   "Alice Mac",
		"preferences": map[string]any{
			"schema_version": 1,
			"agents_md":      "Keep <shot> & lighting consistent",
		},
	})
	require.Equal(t, http.StatusOK, putPref.Code, putPref.Body.String())
	require.Contains(t, putPref.Body.String(), `"revision":1`)

	casConflict := env.do(t, http.MethodPut, "/v1/beeftv/sync/preferences", env.tokenA, map[string]any{
		"base_revision": 0,
		"device_name":   "Alice Win",
		"preferences":   map[string]any{"schema_version": 1, "agents_md": "Stale"},
	})
	require.Equal(t, http.StatusConflict, casConflict.Code, casConflict.Body.String())
	require.Contains(t, casConflict.Body.String(), "sync_preferences_conflict")

	oversizePref := env.do(t, http.MethodPut, "/v1/beeftv/sync/preferences", env.tokenA, map[string]any{
		"base_revision": 1,
		"preferences":   map[string]any{"blob": strings.Repeat("<", 520000)},
	})
	require.Equal(t, http.StatusRequestEntityTooLarge, oversizePref.Code, oversizePref.Body.String())

	// 3. Team canvas sessions: Alice & Bob private isolation, include_payload parsing, 413 body limit, DELETE.
	putCanvas := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_http_1?team_id="+team.PublicID, env.tokenA, map[string]any{
		"base_revision": 0,
		"title":         "Team Scene",
		"payload_json":  `{"nodes":[]}`,
	})
	require.Equal(t, http.StatusOK, putCanvas.Code, putCanvas.Body.String())

	putAliceSess := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_http_1/sessions/durable:11111111-1111-1111-1111-111111111111?team_id="+team.PublicID, env.tokenA, map[string]any{
		"force":       true,
		"is_current":  true,
		"title":       "Alice Thread",
		"turn_count":  2,
		"device_name": "Alice Mac",
		"payload":     map[string]any{"schemaVersion": 1, "note": "alice-only"},
	})
	require.Equal(t, http.StatusOK, putAliceSess.Code, putAliceSess.Body.String())

	putBobSess := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_http_1/sessions/durable:22222222-2222-2222-2222-222222222222?team_id="+team.PublicID, env.tokenB, map[string]any{
		"force":       true,
		"is_current":  true,
		"title":       "Bob Thread",
		"turn_count":  1,
		"device_name": "Bob Win",
		"payload":     map[string]any{"schemaVersion": 1, "note": "bob-only"},
	})
	require.Equal(t, http.StatusOK, putBobSess.Code, putBobSess.Body.String())

	// Invalid include_payload returns 400.
	badQuery := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_http_1/sessions?team_id="+team.PublicID+"&include_payload=maybe", env.tokenA, nil)
	require.Equal(t, http.StatusBadRequest, badQuery.Code, badQuery.Body.String())

	// include_payload=1 returns ONLY caller's payload.
	aliceWithPayload := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_http_1/sessions?team_id="+team.PublicID+"&include_payload=1", env.tokenA, nil)
	require.Equal(t, http.StatusOK, aliceWithPayload.Code, aliceWithPayload.Body.String())
	require.Contains(t, aliceWithPayload.Body.String(), "alice-only")
	require.NotContains(t, aliceWithPayload.Body.String(), "bob-only")

	// include_payload=0 omits payload.
	bobSummary := env.do(t, http.MethodGet, "/v1/beeftv/sync/canvases/canvas_http_1/sessions?team_id="+team.PublicID+"&include_payload=0", env.tokenB, nil)
	require.Equal(t, http.StatusOK, bobSummary.Code, bobSummary.Body.String())
	require.Contains(t, bobSummary.Body.String(), "Bob Thread")
	require.NotContains(t, bobSummary.Body.String(), "bob-only")
	require.NotContains(t, bobSummary.Body.String(), "Alice Thread")

	// Session payload > 1 MiB + 64 KiB body limit returns 413.
	oversizeSess := env.do(t, http.MethodPut, "/v1/beeftv/sync/canvases/canvas_http_1/sessions/durable:33333333-3333-3333-3333-333333333333?team_id="+team.PublicID, env.tokenA, map[string]any{
		"force":   true,
		"payload": map[string]any{"big": strings.Repeat("x", (1<<20)+(80<<10))},
	})
	require.Equal(t, http.StatusRequestEntityTooLarge, oversizeSess.Code, oversizeSess.Body.String())

	// DELETE own session returns deleted:true, repeating returns deleted:false; deleting Bob's returns deleted:false.
	delOwn := env.do(t, http.MethodDelete, "/v1/beeftv/sync/canvases/canvas_http_1/sessions/durable:11111111-1111-1111-1111-111111111111?team_id="+team.PublicID, env.tokenA, nil)
	require.Equal(t, http.StatusOK, delOwn.Code, delOwn.Body.String())
	require.Contains(t, delOwn.Body.String(), `"deleted":true`)

	delAgain := env.do(t, http.MethodDelete, "/v1/beeftv/sync/canvases/canvas_http_1/sessions/durable:11111111-1111-1111-1111-111111111111?team_id="+team.PublicID, env.tokenA, nil)
	require.Equal(t, http.StatusOK, delAgain.Code, delAgain.Body.String())
	require.Contains(t, delAgain.Body.String(), `"deleted":false`)

	delBobByAlice := env.do(t, http.MethodDelete, "/v1/beeftv/sync/canvases/canvas_http_1/sessions/durable:22222222-2222-2222-2222-222222222222?team_id="+team.PublicID, env.tokenA, nil)
	require.Equal(t, http.StatusOK, delBobByAlice.Code, delBobByAlice.Body.String())
	require.Contains(t, delBobByAlice.Body.String(), `"deleted":false`)
}

func TestCloudSyncImportBlobHTTP(t *testing.T) {
	env := setupCloudSyncHTTPTest(t, true, 10<<20, 5<<20)

	// Mock store doesn't implement cloudSyncBlobImportStore -> returns clean 501 sync_import_unavailable.
	rec := env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/import", env.tokenA, map[string]any{
		"source_type": "mps_output",
		"job_id":      "mjob_missing",
		"object_key":  "sync/mps-out/v1/u1/mjob_missing/out.mp4",
	})
	require.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "sync_import_unavailable")

	// Trailing garbage JSON returns 400.
	bad := env.do(t, http.MethodPost, "/v1/beeftv/sync/blobs/import", env.tokenA, `{"source_type":"mps_output"}{}`)
	require.Equal(t, http.StatusBadRequest, bad.Code, bad.Body.String())
}
