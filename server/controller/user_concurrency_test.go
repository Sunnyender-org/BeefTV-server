package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupUserConcurrencyTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevRedis := common.RedisEnabled
	prevCfg := common.GetRelayIngressLimitConfig()
	common.RedisEnabled = false

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.Token{}, &model.Log{}, &model.AnalyticsUserAttribution{}))
	model.DB = db
	model.LOG_DB = db

	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.RedisEnabled = prevRedis
		common.SetRelayIngressLimitConfig(prevCfg)
	})
	return db
}

func TestSetUserConcurrencyAdminOverrideAndSelfSettingPreservation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupUserConcurrencyTestDB(t)

	target := &model.User{
		Id:       42,
		Username: "vip_customer",
		AffCode:  "vip42",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "企业",
	}
	require.NoError(t, db.Create(target).Error)

	router := gin.New()
	router.PUT("/api/user/:id/concurrency", func(c *gin.Context) {
		c.Set("role", common.RoleAdminUser)
		SetUserConcurrency(c)
	})
	router.PUT("/api/user/setting", func(c *gin.Context) {
		c.Set("id", target.Id)
		UpdateUserSetting(c)
	})

	// 1. Admin sets custom concurrency = 350.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/user/42/concurrency", bytes.NewBufferString(`{"max_concurrent":350}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			RelayMaxConcurrent        int `json:"relay_max_concurrent"`
			DefaultRelayMaxConcurrent int `json:"default_relay_max_concurrent"`
			Effective                 int `json:"effective_relay_max_concurrent"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Equal(t, 350, resp.Data.RelayMaxConcurrent)
	require.Equal(t, 50, resp.Data.DefaultRelayMaxConcurrent)
	require.Equal(t, 350, resp.Data.Effective)

	// AdminUserView reflects the override and default.
	reloaded, err := model.GetUserById(42, false)
	require.NoError(t, err)
	views, err := model.BuildAdminUserViews([]*model.User{reloaded})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Equal(t, 350, views[0].RelayMaxConcurrent)
	require.Equal(t, 50, views[0].DefaultRelayMaxConcurrent)

	// 2. Self-service UpdateUserSetting cannot tamper with or erase RelayMaxConcurrent,
	// and repeating an identical save succeeds idempotently (MySQL RowsAffected==0 safe).
	for i := 0; i < 2; i++ {
		selfRec := httptest.NewRecorder()
		selfReq := httptest.NewRequest(http.MethodPut, "/api/user/setting", bytes.NewBufferString(`{"record_ip_log":true,"relay_max_concurrent":9999}`))
		selfReq.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(selfRec, selfReq)
		require.Equal(t, http.StatusOK, selfRec.Code)
		var selfResp struct {
			Success bool `json:"success"`
		}
		require.NoError(t, json.Unmarshal(selfRec.Body.Bytes(), &selfResp))
		require.True(t, selfResp.Success)
	}

	afterSelf, err := model.GetUserSetting(42, true)
	require.NoError(t, err)
	require.True(t, afterSelf.RecordIpLog)
	require.Equal(t, 350, afterSelf.RelayMaxConcurrent)

	// 3. Invalid values rejected.
	for _, badBody := range []string{`{"max_concurrent":-1}`, `{"max_concurrent":10001}`, `{}`} {
		badRec := httptest.NewRecorder()
		badReq := httptest.NewRequest(http.MethodPut, "/api/user/42/concurrency", bytes.NewBufferString(badBody))
		badReq.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(badRec, badReq)
		var errResp struct {
			Success bool `json:"success"`
		}
		require.NoError(t, json.Unmarshal(badRec.Body.Bytes(), &errResp))
		require.False(t, errResp.Success, "body=%s", badBody)
	}

	// 4. Null resets override to 0 (follow global default).
	resetRec := httptest.NewRecorder()
	resetReq := httptest.NewRequest(http.MethodPut, "/api/user/42/concurrency", bytes.NewBufferString(`{"max_concurrent":null}`))
	resetReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(resetRec, resetReq)
	require.Equal(t, http.StatusOK, resetRec.Code)

	afterReset, err := model.GetUserSetting(42, true)
	require.NoError(t, err)
	require.Equal(t, 0, afterReset.RelayMaxConcurrent)

	// 4b. Setting custom value then resetting with 0 also clears override.
	setAgainRec := httptest.NewRecorder()
	setAgainReq := httptest.NewRequest(http.MethodPut, "/api/user/42/concurrency", bytes.NewBufferString(`{"max_concurrent":120}`))
	setAgainReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(setAgainRec, setAgainReq)
	require.Equal(t, http.StatusOK, setAgainRec.Code)

	zeroRec := httptest.NewRecorder()
	zeroReq := httptest.NewRequest(http.MethodPut, "/api/user/42/concurrency", bytes.NewBufferString(`{"max_concurrent":0}`))
	zeroReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(zeroRec, zeroReq)
	require.Equal(t, http.StatusOK, zeroRec.Code)

	afterZero, err := model.GetUserSetting(42, true)
	require.NoError(t, err)
	require.Equal(t, 0, afterZero.RelayMaxConcurrent)

	// 5. Role hierarchy check: admin cannot modify root user's concurrency.
	rootUser := &model.User{
		Id:       1,
		Username: "root_admin",
		AffCode:  "root1",
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	rootUser.SetSetting(dto.UserSetting{RelayMaxConcurrent: 200})
	require.NoError(t, db.Create(rootUser).Error)

	denyRec := httptest.NewRecorder()
	denyReq := httptest.NewRequest(http.MethodPut, "/api/user/1/concurrency", bytes.NewBufferString(`{"max_concurrent":10}`))
	denyReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(denyRec, denyReq)
	var denyResp struct {
		Success bool `json:"success"`
	}
	require.NoError(t, json.Unmarshal(denyRec.Body.Bytes(), &denyResp))
	require.False(t, denyResp.Success)
	rootSetting, err := model.GetUserSetting(1, true)
	require.NoError(t, err)
	require.Equal(t, 200, rootSetting.RelayMaxConcurrent)

	// 6. When global user concurrency gate is disabled, effective_relay_max_concurrent reports 0.
	disabledCfg := common.GetRelayIngressLimitConfig()
	disabledCfg.UserConcurrencyEnabled = false
	common.SetRelayIngressLimitConfig(disabledCfg)

	disabledRec := httptest.NewRecorder()
	disabledReq := httptest.NewRequest(http.MethodPut, "/api/user/42/concurrency", bytes.NewBufferString(`{"max_concurrent":75}`))
	disabledReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(disabledRec, disabledReq)
	require.Equal(t, http.StatusOK, disabledRec.Code)
	var disabledResp struct {
		Success bool `json:"success"`
		Data    struct {
			RelayMaxConcurrent int `json:"relay_max_concurrent"`
			Effective          int `json:"effective_relay_max_concurrent"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(disabledRec.Body.Bytes(), &disabledResp))
	require.True(t, disabledResp.Success)
	require.Equal(t, 75, disabledResp.Data.RelayMaxConcurrent)
	require.Equal(t, 0, disabledResp.Data.Effective)
}

func TestMutateUserSettingCASInterleavedWritersDoNotLoseAdminOverride(t *testing.T) {
	db := setupUserConcurrencyTestDB(t)
	user := &model.User{
		Id:       99,
		Username: "cas_user",
		AffCode:  "cas99",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	require.NoError(t, db.Create(user).Error)

	// Simulate an interleaved writer: while writer A is inside its mutate callback,
	// admin writer B commits RelayMaxConcurrent=300 first. Writer A's first CAS
	// attempt sees RowsAffected==0, reloads the updated JSON, re-applies Language="en",
	// and preserves RelayMaxConcurrent=300.
	attempts := 0
	finalSetting, err := model.MutateUserSettingCAS(99, func(current *dto.UserSetting) (bool, error) {
		attempts++
		if attempts == 1 {
			_, adminErr := model.MutateUserSettingCAS(99, func(adminCurrent *dto.UserSetting) (bool, error) {
				adminCurrent.RelayMaxConcurrent = 300
				return true, nil
			})
			if adminErr != nil {
				return false, adminErr
			}
		}
		current.Language = "en"
		return true, nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, attempts, "CAS must retry once after concurrent admin update")
	require.Equal(t, "en", finalSetting.Language)
	require.Equal(t, 300, finalSetting.RelayMaxConcurrent)

	persisted, err := model.GetUserSetting(99, true)
	require.NoError(t, err)
	require.Equal(t, "en", persisted.Language)
	require.Equal(t, 300, persisted.RelayMaxConcurrent)
}

func TestSetUserExternalAPIConcurrencyAdminOverrideAndIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupUserConcurrencyTestDB(t)

	prevTokenCfg := operation_setting.GetTokenSettingSnapshot()
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
			"external_api_max_concurrent_per_user": fmt.Sprintf("%d", prevTokenCfg.ExternalAPIMaxConcurrentPerUser),
		}))
		operation_setting.RefreshTokenSettingSnapshot()
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
		"external_api_max_concurrent_per_user": "5",
	}))
	operation_setting.RefreshTokenSettingSnapshot()

	target := &model.User{
		Id:       52,
		Username: "api_partner",
		AffCode:  "api52",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "企业",
	}
	target.SetSetting(dto.UserSetting{RelayMaxConcurrent: 120})
	require.NoError(t, db.Create(target).Error)

	router := gin.New()
	router.PUT("/api/user/:id/concurrency", func(c *gin.Context) {
		c.Set("role", common.RoleAdminUser)
		SetUserConcurrency(c)
	})
	router.PUT("/api/user/setting", func(c *gin.Context) {
		c.Set("id", target.Id)
		UpdateUserSetting(c)
	})

	// 1. Setting only external_api_max_concurrent preserves RelayMaxConcurrent=120.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/user/52/concurrency", bytes.NewBufferString(`{"external_api_max_concurrent":25}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			RelayMaxConcurrent                int `json:"relay_max_concurrent"`
			ExternalAPIMaxConcurrent          int `json:"external_api_max_concurrent"`
			DefaultExternalAPIMaxConcurrent   int `json:"default_external_api_max_concurrent"`
			EffectiveExternalAPIMaxConcurrent int `json:"effective_external_api_max_concurrent"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Equal(t, 120, resp.Data.RelayMaxConcurrent)
	require.Equal(t, 25, resp.Data.ExternalAPIMaxConcurrent)
	require.Equal(t, 5, resp.Data.DefaultExternalAPIMaxConcurrent)
	require.Equal(t, 25, resp.Data.EffectiveExternalAPIMaxConcurrent)

	// AdminUserView exposes both per-user override and global default.
	reloaded, err := model.GetUserById(52, false)
	require.NoError(t, err)
	views, err := model.BuildAdminUserViews([]*model.User{reloaded})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Equal(t, 120, views[0].RelayMaxConcurrent)
	require.Equal(t, 25, views[0].ExternalAPIMaxConcurrent)
	require.Equal(t, 5, views[0].DefaultExternalAPIMaxConcurrent)

	// 2. Self-service UpdateUserSetting cannot tamper with or erase ExternalAPIMaxConcurrent.
	selfRec := httptest.NewRecorder()
	selfReq := httptest.NewRequest(http.MethodPut, "/api/user/setting", bytes.NewBufferString(`{"record_ip_log":true,"external_api_max_concurrent":9999}`))
	selfReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(selfRec, selfReq)
	require.Equal(t, http.StatusOK, selfRec.Code)
	afterSelf, err := model.GetUserSetting(52, true)
	require.NoError(t, err)
	require.Equal(t, 25, afterSelf.ExternalAPIMaxConcurrent)
	require.Equal(t, 120, afterSelf.RelayMaxConcurrent)

	// 3. Invalid external_api_max_concurrent values rejected without mutating stored setting.
	for _, badBody := range []string{`{"external_api_max_concurrent":-1}`, `{"external_api_max_concurrent":10001}`, `{"external_api_max_concurrent":"abc"}`} {
		badRec := httptest.NewRecorder()
		badReq := httptest.NewRequest(http.MethodPut, "/api/user/52/concurrency", bytes.NewBufferString(badBody))
		badReq.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(badRec, badReq)
		var badResp struct {
			Success bool `json:"success"`
		}
		require.NoError(t, json.Unmarshal(badRec.Body.Bytes(), &badResp))
		require.False(t, badResp.Success, "body %s should fail", badBody)
	}

	// 4. Clearing with null reverts to global default (5) while preserving RelayMaxConcurrent.
	clearRec := httptest.NewRecorder()
	clearReq := httptest.NewRequest(http.MethodPut, "/api/user/52/concurrency", bytes.NewBufferString(`{"external_api_max_concurrent":null}`))
	clearReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(clearRec, clearReq)
	require.NoError(t, json.Unmarshal(clearRec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Equal(t, 120, resp.Data.RelayMaxConcurrent)
	require.Equal(t, 0, resp.Data.ExternalAPIMaxConcurrent)
	require.Equal(t, 5, resp.Data.EffectiveExternalAPIMaxConcurrent)

	// 5. Updating both fields atomically in one call succeeds.
	bothRec := httptest.NewRecorder()
	bothReq := httptest.NewRequest(http.MethodPut, "/api/user/52/concurrency", bytes.NewBufferString(`{"max_concurrent":200,"external_api_max_concurrent":40}`))
	bothReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(bothRec, bothReq)
	require.NoError(t, json.Unmarshal(bothRec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Equal(t, 200, resp.Data.RelayMaxConcurrent)
	require.Equal(t, 40, resp.Data.ExternalAPIMaxConcurrent)
	require.Equal(t, 40, resp.Data.EffectiveExternalAPIMaxConcurrent)
}
