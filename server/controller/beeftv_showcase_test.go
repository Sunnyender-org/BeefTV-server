package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBeefTVShowcaseControllerTest(t *testing.T) (*gin.Engine, *model.User, *model.User, string, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevRedis := common.RedisEnabled
	prevSQLite, prevMySQL, prevPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled = false
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = true, false, false

	t.Cleanup(func() {
		model.DB, model.LOG_DB = prevDB, prevLogDB
		common.RedisEnabled = prevRedis
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = prevSQLite, prevMySQL, prevPostgres
	})

	require.NoError(t, db.AutoMigrate(&model.User{}, &model.BeefTVShowcaseCase{}))
	require.NoError(t, model.EnsureDefaultBeefTVShowcaseCases())

	adminToken := "admin_showcase_test_token"
	userToken := "common_showcase_test_token"
	adminUser := &model.User{
		Username:    "showcase_admin",
		DisplayName: "Admin",
		Email:       "showcase-admin@beeftv.local",
		AffCode:     "aff_sc_admin",
		Password:    "x",
		Role:        common.RoleAdminUser,
		Status:      common.UserStatusEnabled,
		AccessToken: &adminToken,
	}
	commonUser := &model.User{
		Username:    "showcase_user",
		DisplayName: "User",
		Email:       "showcase-user@beeftv.local",
		AffCode:     "aff_sc_user",
		Password:    "x",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AccessToken: &userToken,
	}
	require.NoError(t, db.Create(adminUser).Error)
	require.NoError(t, db.Create(commonUser).Error)

	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("showcase-test-session-secret"))))

	apiRouter := r.Group("/api")
	apiRouter.GET("/beeftv/showcase", GetBeefTVShowcaseCatalog)

	beeftvAdminRoute := apiRouter.Group("/beeftv/admin")
	beeftvAdminRoute.Use(middleware.AdminAuth())
	{
		beeftvAdminRoute.GET("/showcase", AdminListBeefTVShowcaseCases)
		beeftvAdminRoute.POST("/showcase", AdminCreateBeefTVShowcaseCase)
		beeftvAdminRoute.PUT("/showcase/:id", AdminUpdateBeefTVShowcaseCase)
		beeftvAdminRoute.DELETE("/showcase/:id", AdminDeleteBeefTVShowcaseCase)
		beeftvAdminRoute.POST("/showcase/reorder", AdminReorderBeefTVShowcaseCases)
	}

	return r, adminUser, commonUser, adminToken, userToken
}

func doShowcaseReq(t *testing.T, r *gin.Engine, method, path string, user *model.User, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if user != nil && token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("New-Api-User", fmt.Sprintf("%d", user.Id))
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestBeefTVShowcaseSeedIdempotencyAndPublicCatalog(t *testing.T) {
	r, adminUser, _, adminToken, _ := setupBeefTVShowcaseControllerTest(t)

	// Re-running seed must be a no-op when count > 0.
	require.NoError(t, model.EnsureDefaultBeefTVShowcaseCases())

	// Public endpoint requires no login and returns 7 seeded cases in order with Cache-Control.
	w := doShowcaseReq(t, r, http.MethodGet, "/api/beeftv/showcase", nil, "", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "public, max-age=60, stale-while-revalidate=300", w.Header().Get("Cache-Control"))

	var pubResp struct {
		Success bool `json:"success"`
		Data    struct {
			Revision   string                         `json:"revision"`
			UpdatedAt  string                         `json:"updatedAt"`
			Categories []string                       `json:"categories"`
			Cases      []model.BeefTVShowcaseCaseView `json:"cases"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pubResp))
	require.True(t, pubResp.Success)
	require.NotEmpty(t, pubResp.Data.Revision)
	require.NotEmpty(t, pubResp.Data.UpdatedAt)
	require.Equal(t, []string{"模型直出", "爆款复刻", "漫剧短剧", "电商带货", "口播剪辑"}, pubResp.Data.Categories)
	require.Len(t, pubResp.Data.Cases, 7)
	require.Equal(t, "showcase-director3d-titan-45s", pubResp.Data.Cases[0].ID)
	require.Equal(t, "multi_step", pubResp.Data.Cases[0].Mode)
	require.NotEmpty(t, pubResp.Data.Cases[0].FeaturedModels)
	require.NotNil(t, pubResp.Data.Cases[0].HasAudio)
	require.True(t, *pubResp.Data.Cases[0].HasAudio)
	require.Len(t, pubResp.Data.Cases[0].ReplacementHints, 3)

	// Disable one case via admin API, verify public endpoint hides it while admin list still includes it and preserves hasAudio.
	wToggle := doShowcaseReq(t, r, http.MethodPut, "/api/beeftv/admin/showcase/showcase-director3d-titan-45s", adminUser, adminToken, map[string]any{
		"enabled": false,
	})
	require.Equal(t, http.StatusOK, wToggle.Code)
	var toggleResp struct {
		Success bool                         `json:"success"`
		Data    model.BeefTVShowcaseCaseView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wToggle.Body.Bytes(), &toggleResp))
	require.True(t, toggleResp.Success)
	require.NotNil(t, toggleResp.Data.HasAudio)
	require.True(t, *toggleResp.Data.HasAudio)

	// Explicitly clear hasAudio back to null and confirm subsequent GET drops hasAudio (omitted) rather than keeping true.
	wClearAudio := doShowcaseReq(t, r, http.MethodPut, "/api/beeftv/admin/showcase/showcase-director3d-titan-45s", adminUser, adminToken, map[string]any{
		"hasAudio": nil,
	})
	require.Equal(t, http.StatusOK, wClearAudio.Code)
	var clearAudioResp struct {
		Success bool                         `json:"success"`
		Data    model.BeefTVShowcaseCaseView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wClearAudio.Body.Bytes(), &clearAudioResp))
	require.True(t, clearAudioResp.Success)
	require.Nil(t, clearAudioResp.Data.HasAudio)

	wPub2 := doShowcaseReq(t, r, http.MethodGet, "/api/beeftv/showcase", nil, "", nil)
	require.Equal(t, http.StatusOK, wPub2.Code)
	var pubResp2 struct {
		Success bool `json:"success"`
		Data    struct {
			Revision string                         `json:"revision"`
			Cases    []model.BeefTVShowcaseCaseView `json:"cases"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wPub2.Body.Bytes(), &pubResp2))
	require.True(t, pubResp2.Success)
	require.Len(t, pubResp2.Data.Cases, 6)
	require.NotEqual(t, pubResp.Data.Revision, pubResp2.Data.Revision)
	for _, c := range pubResp2.Data.Cases {
		require.NotEqual(t, "showcase-director3d-titan-45s", c.ID)
	}

	// Re-running seed after operator edit must NOT overwrite or re-enable the edited row.
	require.NoError(t, model.EnsureDefaultBeefTVShowcaseCases())
	wAdminList := doShowcaseReq(t, r, http.MethodGet, "/api/beeftv/admin/showcase", adminUser, adminToken, nil)
	require.Equal(t, http.StatusOK, wAdminList.Code)
	var adminListResp struct {
		Success bool `json:"success"`
		Data    struct {
			Cases []model.BeefTVShowcaseCaseView `json:"cases"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wAdminList.Body.Bytes(), &adminListResp))
	require.True(t, adminListResp.Success)
	require.Len(t, adminListResp.Data.Cases, 7)
	require.False(t, adminListResp.Data.Cases[0].Enabled)
	require.Nil(t, adminListResp.Data.Cases[0].HasAudio)
}

func TestBeefTVShowcaseAdminCRUDReorderAndSecurity(t *testing.T) {
	r, adminUser, commonUser, adminToken, userToken := setupBeefTVShowcaseControllerTest(t)

	// 1. Unauthorized & non-admin blocking across all admin endpoints.
	adminEndpoints := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/beeftv/admin/showcase", nil},
		{http.MethodPost, "/api/beeftv/admin/showcase", map[string]any{"id": "x"}},
		{http.MethodPut, "/api/beeftv/admin/showcase/showcase-viral-character-swap", map[string]any{"enabled": false}},
		{http.MethodDelete, "/api/beeftv/admin/showcase/showcase-viral-character-swap", nil},
		{http.MethodPost, "/api/beeftv/admin/showcase/reorder", map[string]any{"ids": []string{"showcase-viral-character-swap"}}},
	}
	for _, ep := range adminEndpoints {
		wAnon := doShowcaseReq(t, r, ep.method, ep.path, nil, "", ep.body)
		require.Equal(t, http.StatusUnauthorized, wAnon.Code, "anon %s %s", ep.method, ep.path)

		wUser := doShowcaseReq(t, r, ep.method, ep.path, commonUser, userToken, ep.body)
		var resp struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(wUser.Body.Bytes(), &resp))
		require.False(t, resp.Success, "common user %s %s should be blocked", ep.method, ep.path)
	}

	// 2. Reject invalid URLs (javascript:, data:, http://).
	wBadJS := doShowcaseReq(t, r, http.MethodPost, "/api/beeftv/admin/showcase", adminUser, adminToken, map[string]any{
		"id":              "xss-case",
		"category":        "爆款复刻",
		"title":           "XSS 测试",
		"posterUrl":       "javascript:alert(1)",
		"previewVideoUrl": "https://cdn.beeftv.cn/v.mp4",
	})
	require.Equal(t, http.StatusBadRequest, wBadJS.Code)

	wBadHTTP := doShowcaseReq(t, r, http.MethodPost, "/api/beeftv/admin/showcase", adminUser, adminToken, map[string]any{
		"id":              "http-case",
		"category":        "爆款复刻",
		"title":           "HTTP 测试",
		"posterUrl":       "/showcase/ok.webp",
		"previewVideoUrl": "http://insecure.example.com/v.mp4",
	})
	require.Equal(t, http.StatusBadRequest, wBadHTTP.Code)

	// 3. Create valid custom showcase case.
	wCreate := doShowcaseReq(t, r, http.MethodPost, "/api/beeftv/admin/showcase", adminUser, adminToken, map[string]any{
		"id":                "custom-brand-launch",
		"category":          "电商带货",
		"title":             "新品首发 15 秒种草",
		"subtitle":          "高转化首图+口播脚本",
		"durationLabel":     "15s",
		"aspect":            "9:16",
		"coverVariant":      "ugc-3beat",
		"posterUrl":         "/showcase/custom-brand.webp",
		"previewVideoUrl":   "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v2/ugc-tiktok-3beat.mp4",
		"referenceVideoUrl": "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v1/ref.mp4",
		"defaultImageModel": "gpt-image-2.6",
		"defaultVideoModel": "minimax-h3-beeftv",
		"skillId":           "product-multilingual-ugc",
		"slotPlaceholder":   "【替换为产品名称】",
		"slotMediaKind":     "image",
		"slotLabel":         "上传产品图",
		"promptTemplate":    "制作【替换为产品名称】新品带货视频",
		"replacementHints": []map[string]string{
			{"id": "coffee", "label": "冷萃咖啡", "value": "冷萃黑咖啡液"},
		},
		"enabled": true,
	})
	require.Equal(t, http.StatusOK, wCreate.Code)

	// 4. Update the created case.
	wUpdate := doShowcaseReq(t, r, http.MethodPut, "/api/beeftv/admin/showcase/custom-brand-launch", adminUser, adminToken, map[string]any{
		"title":         "新品首发 20 秒精剪",
		"durationLabel": "20s",
	})
	require.Equal(t, http.StatusOK, wUpdate.Code)
	var updateResp struct {
		Success bool                         `json:"success"`
		Data    model.BeefTVShowcaseCaseView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wUpdate.Body.Bytes(), &updateResp))
	require.True(t, updateResp.Success)
	require.Equal(t, "新品首发 20 秒精剪", updateResp.Data.Title)
	require.Equal(t, "20s", updateResp.Data.DurationLabel)

	// 5. Reorder custom case to top and verify public endpoint reflects new order.
	wAdminList := doShowcaseReq(t, r, http.MethodGet, "/api/beeftv/admin/showcase", adminUser, adminToken, nil)
	require.Equal(t, http.StatusOK, wAdminList.Code)
	var listResp struct {
		Data struct {
			Cases []model.BeefTVShowcaseCaseView `json:"cases"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wAdminList.Body.Bytes(), &listResp))
	ids := make([]string, 0, len(listResp.Data.Cases))
	ids = append(ids, "custom-brand-launch")
	for _, c := range listResp.Data.Cases {
		if c.ID != "custom-brand-launch" {
			ids = append(ids, c.ID)
		}
	}
	wReorder := doShowcaseReq(t, r, http.MethodPost, "/api/beeftv/admin/showcase/reorder", adminUser, adminToken, map[string]any{
		"ids": ids,
	})
	require.Equal(t, http.StatusOK, wReorder.Code)

	wPub := doShowcaseReq(t, r, http.MethodGet, "/api/beeftv/showcase", nil, "", nil)
	require.Equal(t, http.StatusOK, wPub.Code)
	var pubResp struct {
		Data struct {
			Cases []model.BeefTVShowcaseCaseView `json:"cases"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wPub.Body.Bytes(), &pubResp))
	require.Len(t, pubResp.Data.Cases, 8)
	require.Equal(t, "custom-brand-launch", pubResp.Data.Cases[0].ID)

	// 6. Delete the custom case and confirm removal.
	wDelete := doShowcaseReq(t, r, http.MethodDelete, "/api/beeftv/admin/showcase/custom-brand-launch", adminUser, adminToken, nil)
	require.Equal(t, http.StatusOK, wDelete.Code)

	wPubAfterDel := doShowcaseReq(t, r, http.MethodGet, "/api/beeftv/showcase", nil, "", nil)
	require.Equal(t, http.StatusOK, wPubAfterDel.Code)
	var pubAfterDel struct {
		Data struct {
			Cases []model.BeefTVShowcaseCaseView `json:"cases"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wPubAfterDel.Body.Bytes(), &pubAfterDel))
	require.Len(t, pubAfterDel.Data.Cases, 7)
}

func TestBeefTVShowcasePublicCDNRewriteKeepsAdminRawURLs(t *testing.T) {
	t.Setenv("COS_OBJECT_BUCKET", "beeftv-prod-1234567890")
	t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
	t.Setenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL", "")

	r, adminUser, _, adminToken, _ := setupBeefTVShowcaseControllerTest(t)

	// Before CDN env is set, public catalog returns COS direct URLs.
	wBefore := doShowcaseReq(t, r, http.MethodGet, "/api/beeftv/showcase", nil, "", nil)
	require.Equal(t, http.StatusOK, wBefore.Code)
	var beforeResp struct {
		Data struct {
			Revision string                         `json:"revision"`
			Cases    []model.BeefTVShowcaseCaseView `json:"cases"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wBefore.Body.Bytes(), &beforeResp))
	require.NotEmpty(t, beforeResp.Data.Cases)
	require.True(t, strings.HasPrefix(beforeResp.Data.Cases[0].PreviewVideoURL, "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/"))

	// Turn on BEEFTV_SHOWCASE_MEDIA_BASE_URL: public catalog immediately serves CDN URLs and updates revision.
	t.Setenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL", "https://cdn.beeftv.cn/static/showcase")
	wAfter := doShowcaseReq(t, r, http.MethodGet, "/api/beeftv/showcase", nil, "", nil)
	require.Equal(t, http.StatusOK, wAfter.Code)
	var afterResp struct {
		Data struct {
			Revision string                         `json:"revision"`
			Cases    []model.BeefTVShowcaseCaseView `json:"cases"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wAfter.Body.Bytes(), &afterResp))
	require.NotEqual(t, beforeResp.Data.Revision, afterResp.Data.Revision)
	require.True(t, strings.HasPrefix(afterResp.Data.Cases[0].PreviewVideoURL, "https://cdn.beeftv.cn/static/showcase/"))

	// Admin list still exposes raw COS URLs so unrelated edits do not overwrite persisted DB URLs.
	wAdmin := doShowcaseReq(t, r, http.MethodGet, "/api/beeftv/admin/showcase", adminUser, adminToken, nil)
	require.Equal(t, http.StatusOK, wAdmin.Code)
	var adminResp struct {
		Data struct {
			Cases []model.BeefTVShowcaseCaseView `json:"cases"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wAdmin.Body.Bytes(), &adminResp))
	require.True(t, strings.HasPrefix(adminResp.Data.Cases[0].PreviewVideoURL, "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/"))
}
