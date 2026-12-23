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
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.AffiliateWallet{}, &model.Token{}, &model.Log{}, &model.AnalyticsUserAttribution{}))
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

func TestSetUserExternalAPIRateOverridesAndGlobalFollow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupUserConcurrencyTestDB(t)

	prev := operation_setting.GetTokenSettingSnapshot()
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
			"external_api_image_ipm_per_user":   fmt.Sprintf("%d", prev.ExternalAPIImageIPMPerUser),
			"external_api_request_rpm_per_user": fmt.Sprintf("%d", prev.ExternalAPIRequestRPMPerUser),
		}))
		operation_setting.RefreshTokenSettingSnapshot()
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
		"external_api_image_ipm_per_user":   "20",
		"external_api_request_rpm_per_user": "30",
	}))
	operation_setting.RefreshTokenSettingSnapshot()

	target := &model.User{Id: 61, Username: "rate_partner", AffCode: "rate61", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "企业"}
	target.SetSetting(dto.UserSetting{RelayMaxConcurrent: 80, ExternalAPIMaxConcurrent: 9})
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
	put := func(path, body string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return rec.Code, out
	}

	// 1. Setting IPM/RPM leaves the other overrides untouched and reports defaults/effective values.
	_, out := put("/api/user/61/concurrency", `{"external_api_image_ipm":120,"external_api_request_rpm":300}`)
	require.Equal(t, true, out["success"])
	data := out["data"].(map[string]any)
	require.EqualValues(t, 120, data["external_api_image_ipm"])
	require.EqualValues(t, 20, data["default_external_api_image_ipm"])
	require.EqualValues(t, 120, data["effective_external_api_image_ipm"])
	require.EqualValues(t, 300, data["external_api_request_rpm"])
	require.EqualValues(t, 30, data["default_external_api_request_rpm"])
	require.EqualValues(t, 80, data["relay_max_concurrent"])
	require.EqualValues(t, 9, data["external_api_max_concurrent"])

	reloaded, err := model.GetUserById(61, false)
	require.NoError(t, err)
	views, err := model.BuildAdminUserViews([]*model.User{reloaded})
	require.NoError(t, err)
	require.Equal(t, 120, views[0].ExternalAPIImageIPM)
	require.Equal(t, 20, views[0].DefaultExternalAPIImageIPM)
	require.Equal(t, 300, views[0].ExternalAPIRequestRPM)
	require.Equal(t, 30, views[0].DefaultExternalAPIRequestRPM)

	// 2. Self-service settings can neither erase nor forge the admin overrides.
	code, _ := put("/api/user/setting", `{"record_ip_log":true,"external_api_image_ipm":99999,"external_api_request_rpm":1}`)
	require.Equal(t, http.StatusOK, code)
	afterSelf, err := model.GetUserSetting(61, true)
	require.NoError(t, err)
	require.Equal(t, 120, afterSelf.ExternalAPIImageIPM)
	require.Equal(t, 300, afterSelf.ExternalAPIRequestRPM)
	require.Equal(t, 9, afterSelf.ExternalAPIMaxConcurrent)

	// 3. Invalid values are rejected without touching storage.
	for _, bad := range []string{`{"external_api_image_ipm":-1}`, `{"external_api_request_rpm":100001}`, `{"external_api_image_ipm":"abc"}`} {
		_, badOut := put("/api/user/61/concurrency", bad)
		require.Equal(t, false, badOut["success"], bad)
	}
	stillSet, err := model.GetUserSetting(61, true)
	require.NoError(t, err)
	require.Equal(t, 120, stillSet.ExternalAPIImageIPM)

	// 4. null clears an override back to the global default; effective follows global.
	_, clearOut := put("/api/user/61/concurrency", `{"external_api_image_ipm":null}`)
	require.Equal(t, true, clearOut["success"])
	clearData := clearOut["data"].(map[string]any)
	require.EqualValues(t, 0, clearData["external_api_image_ipm"])
	require.EqualValues(t, 20, clearData["effective_external_api_image_ipm"])
	require.EqualValues(t, 300, clearData["external_api_request_rpm"])
}

func TestGetSelfStripsAdminLimitOverridesAndAuditLogUsesOperator(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupUserConcurrencyTestDB(t)

	target := &model.User{
		Id:       71,
		Username: "secret_quota_user",
		AffCode:  "sq71",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "企业",
	}
	target.SetSetting(dto.UserSetting{
		RecordIpLog:              true,
		Language:                 "zh",
		RelayMaxConcurrent:       88,
		ExternalAPIMaxConcurrent: 19,
		ExternalAPIImageIPM:      66,
		ExternalAPIRequestRPM:    144,
	})
	require.NoError(t, db.Create(target).Error)

	// 1. Admin edits rate overrides with operator id=1; audit log attaches to admin, not target user.
	adminRouter := gin.New()
	adminRouter.PUT("/api/user/:id/concurrency", func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("role", common.RoleAdminUser)
		SetUserConcurrency(c)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/user/71/concurrency", bytes.NewBufferString(`{"external_api_image_ipm":77,"external_api_request_rpm":155}`))
	req.Header.Set("Content-Type", "application/json")
	adminRouter.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var targetManageLogs int64
	require.NoError(t, db.Model(&model.Log{}).Where("user_id = ? AND type = ?", target.Id, model.LogTypeManage).Count(&targetManageLogs).Error)
	require.Zero(t, targetManageLogs, "target user manage log must not disclose admin limit overrides")

	var adminManageLogs int64
	require.NoError(t, db.Model(&model.Log{}).Where("user_id = ? AND type = ?", 1, model.LogTypeManage).Count(&adminManageLogs).Error)
	require.Equal(t, int64(2), adminManageLogs)

	// 2. GET /api/user/self strips all four admin-only limit fields while keeping user self settings.
	reloaded, err := model.GetUserById(target.Id, false)
	require.NoError(t, err)
	sanitized := sanitizeSelfUserSetting(reloaded.Setting, reloaded.GetSetting())
	require.NotContains(t, sanitized, "relay_max_concurrent")
	require.NotContains(t, sanitized, "external_api_max_concurrent")
	require.NotContains(t, sanitized, "external_api_image_ipm")
	require.NotContains(t, sanitized, "external_api_request_rpm")
	require.NotContains(t, sanitized, "88")
	require.NotContains(t, sanitized, "19")
	require.NotContains(t, sanitized, "77")
	require.NotContains(t, sanitized, "155")

	var decoded map[string]any
	require.NoError(t, json.Unmarshal([]byte(sanitized), &decoded))
	require.Equal(t, true, decoded["record_ip_log"])
	require.Equal(t, "zh", decoded["language"])

	// Also verify end-to-end GetSelf response never returns admin limit keys.
	selfRouter := gin.New()
	selfRouter.GET("/api/user/self", func(c *gin.Context) {
		c.Set("id", target.Id)
		GetSelf(c)
	})
	selfRec := httptest.NewRecorder()
	selfReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/user/self", nil)
	selfRouter.ServeHTTP(selfRec, selfReq)
	require.Equal(t, http.StatusOK, selfRec.Code)
	var selfResp struct {
		Success bool `json:"success"`
		Data    struct {
			Setting string `json:"setting"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(selfRec.Body.Bytes(), &selfResp))
	require.True(t, selfResp.Success)
	require.NotContains(t, selfResp.Data.Setting, "external_api_image_ipm")
	require.NotContains(t, selfResp.Data.Setting, "external_api_request_rpm")
	require.NotContains(t, selfResp.Data.Setting, "external_api_max_concurrent")
	require.NotContains(t, selfResp.Data.Setting, "relay_max_concurrent")
	require.Contains(t, selfResp.Data.Setting, `"record_ip_log":true`)
}

func TestSetUserConcurrencyModelOverridesSanitizationAndPreservation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupUserConcurrencyTestDB(t)

	target := &model.User{
		Id:       81,
		Username: "batch_customer",
		AffCode:  "batch81",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "企业",
	}
	target.SetSetting(dto.UserSetting{
		RecordIpLog: true,
		Language:    "zh",
	})
	require.NoError(t, db.Create(target).Error)

	router := gin.New()
	router.PUT("/api/user/:id/concurrency", func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("role", common.RoleAdminUser)
		SetUserConcurrency(c)
	})
	router.GET("/api/user/self", func(c *gin.Context) {
		c.Set("id", target.Id)
		GetSelf(c)
	})
	router.PUT("/api/user/setting", func(c *gin.Context) {
		c.Set("id", target.Id)
		UpdateUserSetting(c)
	})

	// 1. Patch one model override (case-folded to lowercase).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/user/81/concurrency", bytes.NewBufferString(`{"external_api_model_limit_patch":{"model":"Video-Depth-Anything-Small-BeefTV","max_concurrent":50,"request_rpm":120}}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			ModelLimits map[string]operation_setting.ExternalAPIModelLimit `json:"external_api_model_limits"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Equal(t, operation_setting.ExternalAPIModelLimit{MaxConcurrent: 50, RequestRPM: 120}, resp.Data.ModelLimits["video-depth-anything-small-beeftv"])

	// 2. Reject invalid patch and simultaneous full map + patch.
	for _, bad := range []string{
		`{"external_api_model_limit_patch":{"model":"bad model","max_concurrent":1}}`,
		`{"external_api_model_limit_patch":{"model":"ok","max_concurrent":-1}}`,
		`{"external_api_model_limits":{},"external_api_model_limit_patch":{"model":"ok","max_concurrent":1}}`,
		`{"external_api_model_limits":{"foo":{"max_concurrent":1},"FOO":{"max_concurrent":2}}}`,
	} {
		bRec := httptest.NewRecorder()
		bReq := httptest.NewRequest(http.MethodPut, "/api/user/81/concurrency", bytes.NewBufferString(bad))
		bReq.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(bRec, bReq)
		var bResp struct {
			Success bool `json:"success"`
		}
		require.NoError(t, json.Unmarshal(bRec.Body.Bytes(), &bResp))
		require.False(t, bResp.Success, "expected failure for %s", bad)
	}

	// 3. GET /api/user/self strips external_api_model_limits.
	selfRec := httptest.NewRecorder()
	selfReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/user/self", nil)
	router.ServeHTTP(selfRec, selfReq)
	require.Equal(t, http.StatusOK, selfRec.Code)
	require.NotContains(t, selfRec.Body.String(), "external_api_model_limits")
	require.NotContains(t, selfRec.Body.String(), "video-depth-anything-small-beeftv")

	// 4. PUT /api/user/setting preserves external_api_model_limits untouched.
	updRec := httptest.NewRecorder()
	updReq := httptest.NewRequest(http.MethodPut, "/api/user/setting", bytes.NewBufferString(`{"record_ip_log":false}`))
	updReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(updRec, updReq)
	require.Equal(t, http.StatusOK, updRec.Code)

	afterUpd, err := model.GetUserSetting(81, true)
	require.NoError(t, err)
	require.False(t, afterUpd.RecordIpLog)
	require.Equal(t, 50, afterUpd.ExternalAPIModelLimits["video-depth-anything-small-beeftv"].MaxConcurrent)

	// 5. Patching both to 0 deletes the model key cleanly.
	delRec := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodPut, "/api/user/81/concurrency", bytes.NewBufferString(`{"external_api_model_limit_patch":{"model":"video-depth-anything-small-beeftv","max_concurrent":0,"request_rpm":0}}`))
	delReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(delRec, delReq)
	require.Equal(t, http.StatusOK, delRec.Code)

	afterDel, err := model.GetUserSetting(81, true)
	require.NoError(t, err)
	require.Empty(t, afterDel.ExternalAPIModelLimits)

	// 6. Full replace then null clear.
	fullRec := httptest.NewRecorder()
	fullReq := httptest.NewRequest(http.MethodPut, "/api/user/81/concurrency", bytes.NewBufferString(`{"external_api_model_limits":{"flashvsr-plus-beeftv":{"max_concurrent":20,"request_rpm":60}}}`))
	fullReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(fullRec, fullReq)
	require.Equal(t, http.StatusOK, fullRec.Code)

	clearRec := httptest.NewRecorder()
	clearReq := httptest.NewRequest(http.MethodPut, "/api/user/81/concurrency", bytes.NewBufferString(`{"external_api_model_limits":null}`))
	clearReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(clearRec, clearReq)
	require.Equal(t, http.StatusOK, clearRec.Code)

	afterClear, err := model.GetUserSetting(81, true)
	require.NoError(t, err)
	require.Empty(t, afterClear.ExternalAPIModelLimits)
}
