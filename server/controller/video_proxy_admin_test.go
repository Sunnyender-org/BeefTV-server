package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Exercise the actual session middleware and content handler together: listing
// another user's task must not lead to a 404 for a current dashboard admin.
func TestVideoProxyDashboardAdminAccess(t *testing.T) {
	for _, tc := range []struct {
		name      string
		role      int
		owner     int
		market    string
		deleted   bool
		anonymous bool
		apiKey    bool
		staleRole bool
		tokenId   int
		want      int
	}{
		{name: "admin previews another user", role: common.RoleAdminUser, owner: 2, want: http.StatusFound},
		{name: "root previews another user", role: common.RoleRootUser, owner: 2, want: http.StatusFound},
		{name: "admin previews another user across enterprise boundary", role: common.RoleAdminUser, owner: 2, market: model.WalletMarketEnterprise, want: http.StatusFound},
		{name: "ordinary user previews own", role: common.RoleCommonUser, owner: 1, want: http.StatusFound},
		{name: "ordinary user cannot preview another", role: common.RoleCommonUser, owner: 2, want: http.StatusNotFound},
		{name: "ordinary user cannot cross enterprise boundary", role: common.RoleCommonUser, owner: 1, market: model.WalletMarketEnterprise, want: http.StatusNotFound},
		{name: "demoted admin cookie cannot preview another", role: common.RoleCommonUser, staleRole: true, owner: 2, want: http.StatusNotFound},
		{name: "demoted admin cookie cannot cross enterprise boundary", role: common.RoleCommonUser, staleRole: true, owner: 1, market: model.WalletMarketEnterprise, want: http.StatusNotFound},
		{name: "admin cannot preview deleted result", role: common.RoleAdminUser, owner: 2, deleted: true, want: http.StatusNotFound},
		{name: "admin API key cannot preview another user", role: common.RoleRootUser, apiKey: true, owner: 2, want: http.StatusNotFound},
		{name: "admin API key cannot cross enterprise boundary", role: common.RoleRootUser, apiKey: true, owner: 1, market: model.WalletMarketEnterprise, tokenId: 7, want: http.StatusNotFound},
		{name: "anonymous cannot preview", owner: 2, anonymous: true, want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupArtifactControllerTestDB(t)
			oldRedis := common.RedisEnabled
			common.RedisEnabled = false
			t.Cleanup(func() { common.RedisEnabled = oldRedis })
			require.NoError(t, db.AutoMigrate(&model.Token{}))
			token := model.Token{UserId: 1, Key: "syntheticadminpreviewkey", Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1}
			require.NoError(t, db.Create(&token).Error)
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Updates(map[string]any{"role": tc.role, "status": common.UserStatusEnabled}).Error)
			key, err := service.BuildOpaqueObjectKey(service.ObjectKindTransientVideo, []byte("1234567890abcdef"))
			require.NoError(t, err)
			store := &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}
			_, err = store.Put(context.Background(), key, strings.NewReader("mp4"), "video/mp4")
			require.NoError(t, err)
			t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
			taskTokenID := 7
			if tc.tokenId != 0 {
				taskTokenID = token.Id
			}
			task := &model.Task{TaskID: "task_admin_preview", UserId: tc.owner, Platform: model.DoubaoVideoTaskPlatform(), Status: model.TaskStatusSuccess,
				Properties:  model.Properties{OriginModelName: "seedance-2.0-mini", Deleted: tc.deleted},
				PrivateData: model.TaskPrivateData{ResultObjectKey: key, WalletMarket: tc.market, TokenId: taskTokenID},
			}
			require.NoError(t, db.Create(task).Error)
			r := gin.New()
			r.Use(sessions.Sessions("session", cookie.NewStore([]byte("synthetic-admin-preview-secret"))))
			r.GET("/test-login", func(c *gin.Context) {
				session := sessions.Default(c)
				session.Set("id", 1)
				session.Set("role", tc.role)
				if tc.staleRole {
					session.Set("role", common.RoleRootUser)
				}
				require.NoError(t, session.Save())
				c.Status(http.StatusNoContent)
			})
			r.GET("/v1/videos/:task_id/content", middleware.TokenOrUserAuth(), VideoProxy)
			login := httptest.NewRecorder()
			r.ServeHTTP(login, httptest.NewRequest(http.MethodGet, "/test-login", nil))
			req := httptest.NewRequest(http.MethodGet, "https://beefapi.com/v1/videos/"+task.TaskID+"/content", nil)
			if tc.apiKey {
				req.Header.Set("Authorization", "Bearer sk-"+token.Key)
			} else if !tc.anonymous {
				req.AddCookie(login.Result().Cookies()[0])
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			require.Equal(t, tc.want, rec.Code, rec.Body.String())
			if tc.want == http.StatusFound {
				require.Equal(t, "https://images.example.invalid/o/video-token", rec.Header().Get("Location"))
				require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestVideoProxyAdminRoleDoesNotElevateAPIKey(t *testing.T) {
	setupArtifactControllerTestDB(t)
	task := &model.Task{TaskID: "task_other_owner", UserId: 2, Platform: constant.TaskPlatform("63"), Status: model.TaskStatusSuccess}
	require.NoError(t, model.DB.Create(task).Error)
	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/"+task.TaskID+"/content", nil, 1)
	c.Set("role", common.RoleRootUser)
	c.Set("token_id", 7)
	c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	VideoProxy(c)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDashboardTaskListVideoResultURLUsesCurrentSiteOrigin(t *testing.T) {
	for _, host := range []string{"beefapi.com", "global.beefapi.com", "enterprise.beefapi.com"} {
		t.Run(host, func(t *testing.T) {
			db := setupArtifactControllerTestDB(t)
			oldRedis := common.RedisEnabled
			common.RedisEnabled = false
			t.Cleanup(func() { common.RedisEnabled = oldRedis })
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Updates(map[string]any{"role": common.RoleAdminUser, "status": common.UserStatusEnabled}).Error)
			key, err := service.BuildOpaqueObjectKey(service.ObjectKindTransientVideo, []byte("1234567890abcdef"))
			require.NoError(t, err)
			store := &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}
			_, err = store.Put(context.Background(), key, strings.NewReader("mp4"), "video/mp4")
			require.NoError(t, err)
			t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
			task := &model.Task{
				TaskID:     "task_enterprise_video",
				UserId:     2,
				SiteMarket: model.WalletMarketEnterprise,
				Platform:   model.DoubaoVideoTaskPlatform(),
				Status:     model.TaskStatusSuccess,
				Properties: model.Properties{OriginModelName: "seedance-2.0-fast", UpstreamModelName: "vod/wand-vega-video/1.0-pro-fast"},
				Data:       []byte(`{"ModelName":"wand-vega-video","ModelVersion":"1.0-pro-fast"}`),
				PrivateData: model.TaskPrivateData{
					ResultObjectKey:    key,
					VideoDeliveryState: "ready",
					WalletMarket:       model.WalletMarketEnterprise,
					TokenId:            7,
				},
			}
			require.NoError(t, db.Create(task).Error)

			r := gin.New()
			r.Use(sessions.Sessions("session", cookie.NewStore([]byte("synthetic-admin-task-list-secret"))))
			r.GET("/test-login", func(c *gin.Context) {
				session := sessions.Default(c)
				session.Set("id", 1)
				session.Set("role", common.RoleAdminUser)
				require.NoError(t, session.Save())
				c.Status(http.StatusNoContent)
			})
			r.GET("/api/task/", middleware.AdminAuth(), GetAllTask)
			r.GET("/v1/videos/:task_id/content", middleware.TokenOrUserAuth(), VideoProxy)

			login := httptest.NewRecorder()
			r.ServeHTTP(login, httptest.NewRequest(http.MethodGet, "https://"+host+"/test-login", nil))
			cookie := login.Result().Cookies()[0]

			listReq := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/task/?p=1&page_size=10", nil)
			listReq.Header.Set("New-Api-User", "1")
			listReq.AddCookie(cookie)
			listRec := httptest.NewRecorder()
			r.ServeHTTP(listRec, listReq)
			require.Equal(t, http.StatusOK, listRec.Code, listRec.Body.String())
			require.Contains(t, listRec.Body.String(), "vod/wand-vega-video/1.0-pro-fast", "authenticated operator keeps supplier mapping")

			var payload struct {
				Success bool `json:"success"`
				Data    struct {
					Items []struct {
						TaskID    string `json:"task_id"`
						ResultURL string `json:"result_url"`
					} `json:"items"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(listRec.Body.Bytes(), &payload))
			require.True(t, payload.Success)
			require.Len(t, payload.Data.Items, 1)
			wantURL := "https://" + host + "/v1/videos/" + task.TaskID + "/content"
			require.Equal(t, wantURL, payload.Data.Items[0].ResultURL)

			// Opening the returned result_url in the same browser session must succeed
			// without falling back to API-key auth ("无效的令牌") or 404.
			previewReq := httptest.NewRequest(http.MethodGet, payload.Data.Items[0].ResultURL, nil)
			previewReq.AddCookie(cookie)
			previewRec := httptest.NewRecorder()
			r.ServeHTTP(previewRec, previewReq)
			require.Equal(t, http.StatusFound, previewRec.Code, previewRec.Body.String())
			require.Equal(t, "https://images.example.invalid/o/video-token", previewRec.Header().Get("Location"))
		})
	}

	t.Run("preserves query parameters for admin and keeps enterprise boundary for ordinary user", func(t *testing.T) {
		task := &model.Task{
			TaskID:      "task_enterprise_query",
			UserId:      1,
			SiteMarket:  model.WalletMarketEnterprise,
			Platform:    model.DoubaoVideoTaskPlatform(),
			Status:      model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{VideoDeliveryState: "ready", WalletMarket: model.WalletMarketEnterprise},
		}
		rawWithQuery := "https://enterprise.beefapi.com/v1/videos/task_enterprise_query/content?delivery=proxy"
		domesticSite := service.ResolveSiteContext("beefapi.com")
		require.Equal(
			t,
			"https://beefapi.com/v1/videos/task_enterprise_query/content?delivery=proxy",
			rewriteDashboardVideoContentURL(rawWithQuery, task, domesticSite, true),
		)
		require.Equal(
			t,
			rawWithQuery,
			rewriteDashboardVideoContentURL(rawWithQuery, task, domesticSite, false),
			"non-admin viewers must not have enterprise URLs rewritten onto a non-enterprise host",
		)
	})
}
