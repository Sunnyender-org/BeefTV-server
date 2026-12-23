package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupExternalAPIConcurrencyTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevRedis := common.RedisEnabled
	prevOptMap := common.OptionMap
	prevSnap := operation_setting.GetTokenSettingSnapshot()

	common.RedisEnabled = false
	common.OptionMap = map[string]string{}

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.User{}, &model.Channel{}, &model.Ability{}, &model.Log{}))
	model.DB = db
	model.LOG_DB = db

	ts := operation_setting.GetTokenSetting()
	ts.ExternalAPIDisabled = false
	ts.ManualTokenCreationDisabled = false
	ts.ExternalAPIMaxConcurrentPerUser = 5
	ts.ExternalAPIImageIPMPerUser = 20
	ts.ExternalAPIRequestRPMPerUser = 20
	ts.ExternalAPIModelLimits = map[string]operation_setting.ExternalAPIModelLimit{}
	operation_setting.RefreshTokenSettingSnapshot()

	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.RedisEnabled = prevRedis
		common.OptionMap = prevOptMap
		ts := operation_setting.GetTokenSetting()
		*ts = prevSnap
		operation_setting.RefreshTokenSettingSnapshot()
	})
	return db
}

func TestExternalAPIConcurrencyOverviewAndModelUpsert(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupExternalAPIConcurrencyTestDB(t)

	// Seed channels & abilities (one open self-hosted, one external-blocked commercial).
	openSetting := `{}`
	blockedSetting := `{"external_api_disabled":true}`
	chOpen := &model.Channel{
		Id:      533,
		Name:    "SelfHosted-GZ",
		Status:  common.ChannelStatusEnabled,
		Models:  "video-depth-anything-small-beeftv,flashvsr-plus-beeftv",
		Setting: &openSetting,
	}
	chBlocked := &model.Channel{
		Id:      600,
		Name:    "Blocked-Vendor",
		Status:  common.ChannelStatusEnabled,
		Models:  "subsidized-model",
		Setting: &blockedSetting,
	}
	require.NoError(t, db.Create(chOpen).Error)
	require.NoError(t, db.Create(chBlocked).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "video-depth-anything-small-beeftv", ChannelId: 533, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "flashvsr-plus-beeftv", ChannelId: 533, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "subsidized-model", ChannelId: 600, Enabled: true}).Error)

	// Seed a regular VIP user plus peer admin & root users with overrides (for non-root GET scoping).
	token := "secret-access-token"
	vip := &model.User{
		Id:          90,
		Username:    "vip_depth",
		Email:       "vip@example.com",
		Password:    "hashed-secret-password",
		AccessToken: &token,
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "企业",
		AffCode:     "vip90",
	}
	vip.SetSetting(dto.UserSetting{
		ExternalAPIModelLimits: map[string]operation_setting.ExternalAPIModelLimit{
			"video-depth-anything-small-beeftv": {MaxConcurrent: 50, RequestRPM: 120},
		},
	})
	require.NoError(t, db.Create(vip).Error)

	peerAdmin := &model.User{
		Id:       91,
		Username: "peer_admin",
		Email:    "peer@example.com",
		Role:     common.RoleAdminUser,
		Status:   common.UserStatusEnabled,
		Group:    "企业",
		AffCode:  "peer91",
	}
	peerAdmin.SetSetting(dto.UserSetting{
		ExternalAPIModelLimits: map[string]operation_setting.ExternalAPIModelLimit{
			"video-depth-anything-small-beeftv": {MaxConcurrent: 99, RequestRPM: 999},
		},
	})
	require.NoError(t, db.Create(peerAdmin).Error)

	rootOwner := &model.User{
		Id:       92,
		Username: "root_owner",
		Email:    "root@example.com",
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
		Group:    "企业",
		AffCode:  "root92",
	}
	rootOwner.SetSetting(dto.UserSetting{
		ExternalAPIMaxConcurrent: 88,
		ExternalAPIModelLimits: map[string]operation_setting.ExternalAPIModelLimit{
			"flashvsr-plus-beeftv": {MaxConcurrent: 77, RequestRPM: 300},
		},
	})
	require.NoError(t, db.Create(rootOwner).Error)

	newRouter := func(role int) *gin.Engine {
		r := gin.New()
		r.GET("/api/admin/external-api-concurrency", func(c *gin.Context) {
			c.Set("id", 2)
			c.Set("role", role)
			GetExternalAPIConcurrency(c)
		})
		r.PUT("/api/admin/external-api-concurrency/models", func(c *gin.Context) {
			c.Set("id", 2)
			c.Set("role", role)
			UpsertExternalAPIModelLimit(c)
		})
		return r
	}
	adminRouter := newRouter(common.RoleAdminUser)
	rootRouter := newRouter(common.RoleRootUser)

	// 1. Non-root admin PUT /models is rejected (403) and does not mutate DB/snapshot.
	deniedRec := httptest.NewRecorder()
	deniedReq := httptest.NewRequest(http.MethodPut, "/api/admin/external-api-concurrency/models", bytes.NewBufferString(`{"model":"video-depth-anything-small-beeftv","max_concurrent":30,"request_rpm":120}`))
	deniedReq.Header.Set("Content-Type", "application/json")
	adminRouter.ServeHTTP(deniedRec, deniedReq)
	require.Equal(t, http.StatusForbidden, deniedRec.Code)
	require.Empty(t, operation_setting.GetExternalAPIModelLimits())

	// 2. Root PUT /models succeeds (200) and canonicalizes -openai-compact alias.
	putRec := httptest.NewRecorder()
	putReq := httptest.NewRequest(http.MethodPut, "/api/admin/external-api-concurrency/models", bytes.NewBufferString(`{"model":"Video-Depth-Anything-Small-BeefTV-openai-compact","max_concurrent":30,"request_rpm":120}`))
	putReq.Header.Set("Content-Type", "application/json")
	rootRouter.ServeHTTP(putRec, putReq)
	require.Equal(t, http.StatusOK, putRec.Code)
	require.Equal(t, operation_setting.ExternalAPIModelLimit{MaxConcurrent: 30, RequestRPM: 120}, operation_setting.GetExternalAPIModelLimits()["video-depth-anything-small-beeftv"])

	type overviewResp struct {
		Success bool `json:"success"`
		Data    struct {
			Global struct {
				CanEditGlobalSwitches bool `json:"can_edit_global_switches"`
				CanEditGlobalLimits   bool `json:"can_edit_global_limits"`
				CanEditModelLimits    bool `json:"can_edit_model_limits"`
				MaxConcurrentPerUser  int  `json:"max_concurrent_per_user"`
				ImageIPMPerUser       int  `json:"image_ipm_per_user"`
				RequestRPMPerUser     int  `json:"request_rpm_per_user"`
			} `json:"global"`
			Models []struct {
				Model                      string `json:"model"`
				SelfHosted                 bool   `json:"self_hosted"`
				ChannelExternalAPIDisabled bool   `json:"channel_external_api_disabled"`
				MaxConcurrent              int    `json:"max_concurrent"`
				RequestRPM                 int    `json:"request_rpm"`
				EffectiveMaxConcurrent     int    `json:"effective_max_concurrent"`
				EffectiveRequestRPM        int    `json:"effective_request_rpm"`
				UserOverrideCount          int    `json:"user_override_count"`
			} `json:"models"`
			UserOverrides []struct {
				Username               string                                             `json:"username"`
				CanManage              bool                                               `json:"can_manage"`
				ExternalAPIModelLimits map[string]operation_setting.ExternalAPIModelLimit `json:"external_api_model_limits"`
			} `json:"user_overrides"`
		} `json:"data"`
	}

	// 3. Non-root admin GET omits global numeric defaults, global model caps, and peer/root overrides.
	adminGetRec := httptest.NewRecorder()
	adminRouter.ServeHTTP(adminGetRec, httptest.NewRequest(http.MethodGet, "/api/admin/external-api-concurrency", nil))
	require.Equal(t, http.StatusOK, adminGetRec.Code)
	require.NotContains(t, adminGetRec.Body.String(), "hashed-secret-password")
	require.NotContains(t, adminGetRec.Body.String(), "secret-access-token")
	require.NotContains(t, adminGetRec.Body.String(), "peer_admin")
	require.NotContains(t, adminGetRec.Body.String(), "root_owner")

	var adminOverview overviewResp
	require.NoError(t, json.Unmarshal(adminGetRec.Body.Bytes(), &adminOverview))
	require.True(t, adminOverview.Success)
	require.False(t, adminOverview.Data.Global.CanEditGlobalSwitches)
	require.False(t, adminOverview.Data.Global.CanEditGlobalLimits)
	require.False(t, adminOverview.Data.Global.CanEditModelLimits)
	require.Zero(t, adminOverview.Data.Global.MaxConcurrentPerUser)
	require.Zero(t, adminOverview.Data.Global.ImageIPMPerUser)
	require.Zero(t, adminOverview.Data.Global.RequestRPMPerUser)
	require.Len(t, adminOverview.Data.UserOverrides, 1)
	require.Equal(t, "vip_depth", adminOverview.Data.UserOverrides[0].Username)
	require.True(t, adminOverview.Data.UserOverrides[0].CanManage)

	for _, m := range adminOverview.Data.Models {
		if m.Model == "video-depth-anything-small-beeftv" {
			require.Zero(t, m.MaxConcurrent)
			require.Zero(t, m.RequestRPM)
			require.Zero(t, m.EffectiveMaxConcurrent)
			require.Zero(t, m.EffectiveRequestRPM)
			require.Equal(t, 1, m.UserOverrideCount, "peer/root overrides must not leak into non-root counts")
		}
		if m.Model == "flashvsr-plus-beeftv" {
			require.Zero(t, m.UserOverrideCount)
		}
	}

	// 4. Root GET returns full global defaults, global model caps, and all user overrides.
	rootGetRec := httptest.NewRecorder()
	rootRouter.ServeHTTP(rootGetRec, httptest.NewRequest(http.MethodGet, "/api/admin/external-api-concurrency", nil))
	require.Equal(t, http.StatusOK, rootGetRec.Code)
	require.NotContains(t, rootGetRec.Body.String(), "hashed-secret-password")
	require.NotContains(t, rootGetRec.Body.String(), "secret-access-token")

	var rootOverview overviewResp
	require.NoError(t, json.Unmarshal(rootGetRec.Body.Bytes(), &rootOverview))
	require.True(t, rootOverview.Success)
	require.True(t, rootOverview.Data.Global.CanEditGlobalSwitches)
	require.True(t, rootOverview.Data.Global.CanEditGlobalLimits)
	require.True(t, rootOverview.Data.Global.CanEditModelLimits)
	require.Equal(t, 5, rootOverview.Data.Global.MaxConcurrentPerUser)
	require.Equal(t, 20, rootOverview.Data.Global.ImageIPMPerUser)
	require.Equal(t, 20, rootOverview.Data.Global.RequestRPMPerUser)
	require.Len(t, rootOverview.Data.UserOverrides, 3)

	var foundDepth, foundBlocked bool
	for _, m := range rootOverview.Data.Models {
		if m.Model == "video-depth-anything-small-beeftv" {
			foundDepth = true
			require.True(t, m.SelfHosted)
			require.False(t, m.ChannelExternalAPIDisabled)
			require.Equal(t, 30, m.MaxConcurrent)
			require.Equal(t, 120, m.RequestRPM)
			require.Equal(t, 2, m.UserOverrideCount)
		}
		if m.Model == "subsidized-model" {
			foundBlocked = true
			require.True(t, m.ChannelExternalAPIDisabled)
		}
	}
	require.True(t, foundDepth)
	require.True(t, foundBlocked)

	// 5. MutateExternalAPIModelLimitsOption preserves unrelated keys across sequential/serialized updates.
	_, err := model.MutateExternalAPIModelLimitsOption(func(current map[string]operation_setting.ExternalAPIModelLimit) (map[string]operation_setting.ExternalAPIModelLimit, error) {
		current["flashvsr-plus-beeftv"] = operation_setting.ExternalAPIModelLimit{MaxConcurrent: 12, RequestRPM: 60}
		return current, nil
	})
	require.NoError(t, err)
	live := operation_setting.GetExternalAPIModelLimits()
	require.Equal(t, operation_setting.ExternalAPIModelLimit{MaxConcurrent: 30, RequestRPM: 120}, live["video-depth-anything-small-beeftv"])
	require.Equal(t, operation_setting.ExternalAPIModelLimit{MaxConcurrent: 12, RequestRPM: 60}, live["flashvsr-plus-beeftv"])

	// 6. Clearing via -openai-compact alias removes canonical key cleanly from DB & live snapshot.
	delRec := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodPut, "/api/admin/external-api-concurrency/models", bytes.NewBufferString(`{"model":"video-depth-anything-small-beeftv-openai-compact","max_concurrent":0,"request_rpm":0}`))
	delReq.Header.Set("Content-Type", "application/json")
	rootRouter.ServeHTTP(delRec, delReq)
	require.Equal(t, http.StatusOK, delRec.Code)
	_, exists := operation_setting.GetExternalAPIModelLimits()["video-depth-anything-small-beeftv"]
	require.False(t, exists, "deleted model must be removed from live snapshot")
	require.Equal(t, operation_setting.ExternalAPIModelLimit{MaxConcurrent: 12, RequestRPM: 60}, operation_setting.GetExternalAPIModelLimits()["flashvsr-plus-beeftv"])
}

func TestMutateExternalAPIModelLimitsConcurrentAndSyncReload(t *testing.T) {
	db := setupExternalAPIConcurrencyTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			key := fmt.Sprintf("model-%02d-beeftv", idx)
			_, mErr := model.MutateExternalAPIModelLimitsOption(func(current map[string]operation_setting.ExternalAPIModelLimit) (map[string]operation_setting.ExternalAPIModelLimit, error) {
				current[key] = operation_setting.ExternalAPIModelLimit{MaxConcurrent: idx + 1, RequestRPM: (idx + 1) * 10}
				return current, nil
			})
			if mErr != nil {
				errs <- mErr
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for mErr := range errs {
		require.NoError(t, mErr)
	}

	// Reload from DB and verify zero lost keys & exact DB-to-snapshot match.
	model.InitOptionMap()
	live := operation_setting.GetExternalAPIModelLimits()
	require.Len(t, live, workers)
	for i := 0; i < workers; i++ {
		key := fmt.Sprintf("model-%02d-beeftv", i)
		require.Equal(t, operation_setting.ExternalAPIModelLimit{MaxConcurrent: i + 1, RequestRPM: (i + 1) * 10}, live[key])
	}
}
