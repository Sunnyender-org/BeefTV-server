package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

type tokenAPIResponse struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type tokenPageResponse struct {
	Items []tokenResponseItem `json:"items"`
}

type tokenResponseItem struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Key       string `json:"key"`
	Status    int    `json:"status"`
	Managed   bool   `json:"managed"`
	CanEnable bool   `json:"can_enable"`
}

type tokenKeyResponse struct {
	Key string `json:"key"`
}

func setupTokenControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite db: %v", err)
	}
	model.DB = db
	model.LOG_DB = db

	if err := db.AutoMigrate(&model.User{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}); err != nil {
		t.Fatalf("failed to migrate token table: %v", err)
	}
	if err := db.Create(&model.User{
		Id:       1,
		Username: "token-test-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("failed to create test user: %v", err)
	}

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	return db
}

func seedToken(t *testing.T, db *gorm.DB, userID int, name string, rawKey string) *model.Token {
	t.Helper()

	token := &model.Token{
		UserId:         userID,
		Name:           name,
		Key:            rawKey,
		Status:         common.TokenStatusEnabled,
		CreatedTime:    1,
		AccessedTime:   1,
		ExpiredTime:    -1,
		RemainQuota:    100,
		UnlimitedQuota: true,
		Group:          "default",
	}
	if err := db.Create(token).Error; err != nil {
		t.Fatalf("failed to create token: %v", err)
	}
	return token
}

func newAuthenticatedContext(t *testing.T, method string, target string, body any, userID int) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()

	var requestBody *bytes.Reader
	if body != nil {
		payload, err := common.Marshal(body)
		if err != nil {
			t.Fatalf("failed to marshal request body: %v", err)
		}
		requestBody = bytes.NewReader(payload)
	} else {
		requestBody = bytes.NewReader(nil)
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(method, target, requestBody)
	if body != nil {
		ctx.Request.Header.Set("Content-Type", "application/json")
	}
	ctx.Set("id", userID)
	return ctx, recorder
}

func decodeAPIResponse(t *testing.T, recorder *httptest.ResponseRecorder) tokenAPIResponse {
	t.Helper()

	var response tokenAPIResponse
	if err := common.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode api response: %v", err)
	}
	return response
}

func TestGetAllTokensMasksKeyInResponse(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 1, "list-token", "abcd1234efgh5678")
	seedToken(t, db, 2, "other-user-token", "zzzz1234yyyy5678")

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/token/?p=1&size=10", nil, 1)
	GetAllTokens(ctx)

	response := decodeAPIResponse(t, recorder)
	if !response.Success {
		t.Fatalf("expected success response, got message: %s", response.Message)
	}

	var page tokenPageResponse
	if err := common.Unmarshal(response.Data, &page); err != nil {
		t.Fatalf("failed to decode token page response: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("expected exactly one token, got %d", len(page.Items))
	}
	if page.Items[0].Key != token.GetMaskedKey() {
		t.Fatalf("expected masked key %q, got %q", token.GetMaskedKey(), page.Items[0].Key)
	}
	if strings.Contains(recorder.Body.String(), token.Key) {
		t.Fatalf("list response leaked raw token key: %s", recorder.Body.String())
	}
}

func TestSearchTokensMasksKeyInResponse(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 1, "searchable-token", "ijkl1234mnop5678")

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/token/search?keyword=searchable-token&p=1&size=10", nil, 1)
	SearchTokens(ctx)

	response := decodeAPIResponse(t, recorder)
	if !response.Success {
		t.Fatalf("expected success response, got message: %s", response.Message)
	}

	var page tokenPageResponse
	if err := common.Unmarshal(response.Data, &page); err != nil {
		t.Fatalf("failed to decode search response: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("expected exactly one search result, got %d", len(page.Items))
	}
	if page.Items[0].Key != token.GetMaskedKey() {
		t.Fatalf("expected masked search key %q, got %q", token.GetMaskedKey(), page.Items[0].Key)
	}
	if strings.Contains(recorder.Body.String(), token.Key) {
		t.Fatalf("search response leaked raw token key: %s", recorder.Body.String())
	}
}

func TestGetTokenMasksKeyInResponse(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 1, "detail-token", "qrst1234uvwx5678")

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/token/"+strconv.Itoa(token.Id), nil, 1)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(token.Id)}}
	GetToken(ctx)

	response := decodeAPIResponse(t, recorder)
	if !response.Success {
		t.Fatalf("expected success response, got message: %s", response.Message)
	}

	var detail tokenResponseItem
	if err := common.Unmarshal(response.Data, &detail); err != nil {
		t.Fatalf("failed to decode token detail response: %v", err)
	}
	if detail.Key != token.GetMaskedKey() {
		t.Fatalf("expected masked detail key %q, got %q", token.GetMaskedKey(), detail.Key)
	}
	if strings.Contains(recorder.Body.String(), token.Key) {
		t.Fatalf("detail response leaked raw token key: %s", recorder.Body.String())
	}
}

func TestUpdateTokenMasksKeyInResponse(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 1, "editable-token", "yzab1234cdef5678")

	body := map[string]any{
		"id":                   token.Id,
		"name":                 "updated-token",
		"expired_time":         -1,
		"remain_quota":         100,
		"unlimited_quota":      true,
		"model_limits_enabled": false,
		"model_limits":         "",
		"group":                "default",
		"cross_group_retry":    false,
	}

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/token/", body, 1)
	UpdateToken(ctx)

	response := decodeAPIResponse(t, recorder)
	if !response.Success {
		t.Fatalf("expected success response, got message: %s", response.Message)
	}

	var detail tokenResponseItem
	if err := common.Unmarshal(response.Data, &detail); err != nil {
		t.Fatalf("failed to decode token update response: %v", err)
	}
	if detail.Key != token.GetMaskedKey() {
		t.Fatalf("expected masked update key %q, got %q", token.GetMaskedKey(), detail.Key)
	}
	if strings.Contains(recorder.Body.String(), token.Key) {
		t.Fatalf("update response leaked raw token key: %s", recorder.Body.String())
	}
}

func TestGetTokenKeyRequiresOwnershipAndReturnsFullKey(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 1, "owned-token", "owner1234token5678")

	authorizedCtx, authorizedRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/token/"+strconv.Itoa(token.Id)+"/key", nil, 1)
	authorizedCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(token.Id)}}
	GetTokenKey(authorizedCtx)

	authorizedResponse := decodeAPIResponse(t, authorizedRecorder)
	if !authorizedResponse.Success {
		t.Fatalf("expected authorized key fetch to succeed, got message: %s", authorizedResponse.Message)
	}

	var keyData tokenKeyResponse
	if err := common.Unmarshal(authorizedResponse.Data, &keyData); err != nil {
		t.Fatalf("failed to decode token key response: %v", err)
	}
	if keyData.Key != token.GetFullKey() {
		t.Fatalf("expected full key %q, got %q", token.GetFullKey(), keyData.Key)
	}

	unauthorizedCtx, unauthorizedRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/token/"+strconv.Itoa(token.Id)+"/key", nil, 2)
	unauthorizedCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(token.Id)}}
	GetTokenKey(unauthorizedCtx)

	unauthorizedResponse := decodeAPIResponse(t, unauthorizedRecorder)
	if unauthorizedResponse.Success {
		t.Fatalf("expected unauthorized key fetch to fail")
	}
	if strings.Contains(unauthorizedRecorder.Body.String(), token.Key) {
		t.Fatalf("unauthorized key response leaked raw token key: %s", unauthorizedRecorder.Body.String())
	}
}

func TestTestTokenRejectsNonAdminWhenButtonRestricted(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 1, "probe-token", "probe1234probe5678")

	setting := operation_setting.GetTokenSetting()
	previous := setting.TestButtonVisibleToAllUsers
	setting.TestButtonVisibleToAllUsers = false
	operation_setting.RefreshTokenSettingSnapshot()
	t.Cleanup(func() {
		setting.TestButtonVisibleToAllUsers = previous
		operation_setting.RefreshTokenSettingSnapshot()
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/token/1/test", map[string]string{"mode": "chat"}, 1)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(token.Id)}}
	ctx.Set("role", common.RoleCommonUser)

	TestToken(ctx)

	if recorder.Code != http.StatusForbidden {
		t.Fatalf("expected HTTP 403, got %d: %s", recorder.Code, recorder.Body.String())
	}
	response := decodeAPIResponse(t, recorder)
	if response.Success {
		t.Fatalf("expected failure response")
	}
	if !strings.Contains(response.Message, "仅对管理员开放") {
		t.Fatalf("expected admin-only message, got %q", response.Message)
	}
}

func TestAddAndUpdateTokenSupportQuotaExpiryAndIPAllowlist(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	futureExpiry := common.GetTimestamp() + 86400*30

	addBody := map[string]any{
		"name":            "ip-limited-key",
		"expired_time":    futureExpiry,
		"unlimited_quota": false,
		"remain_quota":    5000000,
		"allow_ips":       "203.0.113.5, 10.0.0.0/24",
	}
	addCtx, addRec := newAuthenticatedContext(t, http.MethodPost, "/api/token/", addBody, 1)
	AddToken(addCtx)
	addResp := decodeAPIResponse(t, addRec)
	if !addResp.Success {
		t.Fatalf("expected AddToken success, got message: %s", addResp.Message)
	}
	var created struct {
		ID int `json:"id"`
	}
	if err := common.Unmarshal(addResp.Data, &created); err != nil {
		t.Fatalf("decode created token id: %v", err)
	}

	var stored model.Token
	if err := db.First(&stored, created.ID).Error; err != nil {
		t.Fatalf("load stored token: %v", err)
	}
	if stored.UnlimitedQuota || stored.RemainQuota != 5000000 || stored.ExpiredTime != futureExpiry {
		t.Fatalf("unexpected quota/expiry: %+v", stored)
	}
	limits := stored.GetIpLimits()
	if len(limits) != 2 || limits[0] != "203.0.113.5" || limits[1] != "10.0.0.0/24" {
		t.Fatalf("unexpected ip limits: %v", limits)
	}

	// Mark exhausted, then replenish via UpdateToken and clear IP allowlist
	if err := db.Model(&stored).Update("status", common.TokenStatusExhausted).Error; err != nil {
		t.Fatalf("mark exhausted: %v", err)
	}
	updateBody := map[string]any{
		"id":              stored.Id,
		"name":            "replenished-key",
		"expired_time":    -1,
		"unlimited_quota": false,
		"remain_quota":    10000000,
		"allow_ips":       "",
	}
	updCtx, updRec := newAuthenticatedContext(t, http.MethodPut, "/api/token/", updateBody, 1)
	UpdateToken(updCtx)
	updResp := decodeAPIResponse(t, updRec)
	if !updResp.Success {
		t.Fatalf("expected UpdateToken success, got message: %s", updResp.Message)
	}

	var reloaded model.Token
	if err := db.First(&reloaded, stored.Id).Error; err != nil {
		t.Fatalf("reload token: %v", err)
	}
	if reloaded.Status != common.TokenStatusEnabled || reloaded.RemainQuota != 10000000 || reloaded.ExpiredTime != -1 {
		t.Fatalf("expected re-enabled token with updated quota/expiry, got %+v", reloaded)
	}
	if len(reloaded.GetIpLimits()) != 0 {
		t.Fatalf("expected cleared ip limits, got %v", reloaded.GetIpLimits())
	}

	badCtx, badRec := newAuthenticatedContext(t, http.MethodPost, "/api/token/", map[string]any{
		"name":            "bad-ip-key",
		"expired_time":    -1,
		"unlimited_quota": true,
		"allow_ips":       "999.999.999.999",
	}, 1)
	AddToken(badCtx)
	badResp := decodeAPIResponse(t, badRec)
	if badResp.Success || !strings.Contains(badResp.Message, "IP 白名单格式不正确") {
		t.Fatalf("expected invalid IP error, got %+v", badResp)
	}

	// Dual field: empty allow_ips must not shadow non-empty subnet
	subnetCtx, subnetRec := newAuthenticatedContext(t, http.MethodPost, "/api/token/", map[string]any{
		"name":            "subnet-fallback-key",
		"expired_time":    -1,
		"unlimited_quota": true,
		"allow_ips":       "",
		"subnet":          "198.51.100.9, 198.51.100.0/24",
	}, 1)
	AddToken(subnetCtx)
	subnetResp := decodeAPIResponse(t, subnetRec)
	if !subnetResp.Success {
		t.Fatalf("expected AddToken with subnet fallback to succeed, got %s", subnetResp.Message)
	}
	var subnetCreated struct {
		ID int `json:"id"`
	}
	if err := common.Unmarshal(subnetResp.Data, &subnetCreated); err != nil {
		t.Fatalf("decode subnet token id: %v", err)
	}
	var subnetStored model.Token
	if err := db.First(&subnetStored, subnetCreated.ID).Error; err != nil {
		t.Fatalf("load subnet token: %v", err)
	}
	if got := subnetStored.GetIpLimits(); len(got) != 2 || got[0] != "198.51.100.9" || got[1] != "198.51.100.0/24" {
		t.Fatalf("expected subnet fallback ip limits, got %v", got)
	}
}

func TestUpdateTokenPreservesConcurrentQuotaDeductionsAndSupportsDeltaAdjustments(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 1, "metered-key", "metered1234key5678")
	if err := db.Model(token).Updates(map[string]any{
		"unlimited_quota": false,
		"remain_quota":    50_000_000,
		"status":          common.TokenStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("seed metered quota: %v", err)
	}

	// Simulate concurrent usage deduction down to 30_000_000 while edit dialog had stale 50_000_000
	if err := db.Model(token).Update("remain_quota", 30_000_000).Error; err != nil {
		t.Fatalf("simulate concurrent usage: %v", err)
	}

	// 1. Metadata-only edit (update_remain_quota: false) must NOT overwrite remain_quota back to 50_000_000
	metaEditCtx, metaEditRec := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                  token.Id,
		"name":                "renamed-metered-key",
		"expired_time":        -1,
		"unlimited_quota":     false,
		"remain_quota":        50_000_000,
		"update_remain_quota": false,
		"allow_ips":           "203.0.113.8",
	}, 1)
	UpdateToken(metaEditCtx)
	metaEditResp := decodeAPIResponse(t, metaEditRec)
	if !metaEditResp.Success {
		t.Fatalf("expected metadata-only UpdateToken success, got %s", metaEditResp.Message)
	}
	var afterMeta model.Token
	if err := db.First(&afterMeta, token.Id).Error; err != nil {
		t.Fatalf("load afterMeta: %v", err)
	}
	if afterMeta.RemainQuota != 30_000_000 {
		t.Fatalf("expected remain_quota to stay 30_000_000 after metadata edit, got %d", afterMeta.RemainQuota)
	}
	if afterMeta.Name != "renamed-metered-key" || len(afterMeta.GetIpLimits()) != 1 {
		t.Fatalf("expected metadata fields to update, got %+v", afterMeta)
	}

	// Also verify exhausted token stays exhausted when update_remain_quota is false
	if err := db.Model(token).Updates(map[string]any{
		"remain_quota": 0,
		"status":       common.TokenStatusExhausted,
	}).Error; err != nil {
		t.Fatalf("mark exhausted: %v", err)
	}
	exhaustedMetaCtx, exhaustedMetaRec := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                  token.Id,
		"name":                "still-exhausted-key",
		"expired_time":        -1,
		"unlimited_quota":     false,
		"remain_quota":        50_000_000,
		"update_remain_quota": false,
		"allow_ips":           "",
	}, 1)
	UpdateToken(exhaustedMetaCtx)
	if resp := decodeAPIResponse(t, exhaustedMetaRec); !resp.Success {
		t.Fatalf("expected exhausted metadata UpdateToken success, got %s", resp.Message)
	}
	var afterExhaustedMeta model.Token
	if err := db.First(&afterExhaustedMeta, token.Id).Error; err != nil {
		t.Fatalf("load afterExhaustedMeta: %v", err)
	}
	if afterExhaustedMeta.RemainQuota != 0 || afterExhaustedMeta.Status != common.TokenStatusExhausted {
		t.Fatalf("expected exhausted token to remain 0/Exhausted on metadata edit, got %+v", afterExhaustedMeta)
	}

	// 2. Concurrent consumption + explicit quota raise uses atomic delta:
	// Dialog opened at expected_remain_quota = 50_000_000, user raises to 75_000_000 (+25_000_000),
	// while live DB remain_quota concurrently dropped to 30_000_000 -> final must be 55_000_000!
	if err := db.Model(token).Updates(map[string]any{
		"remain_quota": 30_000_000,
		"status":       common.TokenStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("reset to 30_000_000: %v", err)
	}
	deltaCtx, deltaRec := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                    token.Id,
		"name":                  "delta-adjusted-key",
		"expired_time":          -1,
		"unlimited_quota":       false,
		"remain_quota":          75_000_000,
		"update_remain_quota":   true,
		"expected_remain_quota": 50_000_000,
		"allow_ips":             "",
	}, 1)
	UpdateToken(deltaCtx)
	if resp := decodeAPIResponse(t, deltaRec); !resp.Success {
		t.Fatalf("expected delta UpdateToken success, got %s", resp.Message)
	}
	var afterDelta model.Token
	if err := db.First(&afterDelta, token.Id).Error; err != nil {
		t.Fatalf("load afterDelta: %v", err)
	}
	if afterDelta.RemainQuota != 55_000_000 {
		t.Fatalf("expected atomic delta remain_quota = 55_000_000, got %d", afterDelta.RemainQuota)
	}
}

func TestUpdateTokenWithRedisAndBatchUpdatePreservesLiveCacheAndRepairsOverdrawnKeys(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	prevRedisEnabled, prevRDB, prevBatch, prevSync := common.RedisEnabled, common.RDB, common.BatchUpdateEnabled, common.SyncFrequency
	common.RedisEnabled = true
	common.RDB = rdb
	common.BatchUpdateEnabled = true
	common.SyncFrequency = 60
	t.Cleanup(func() {
		common.RedisEnabled = prevRedisEnabled
		common.RDB = prevRDB
		common.BatchUpdateEnabled = prevBatch
		common.SyncFrequency = prevSync
		_ = rdb.Close()
	})

	token := seedToken(t, db, 1, "redis-batch-key", "redisbatch1234key5678")
	if err := db.Model(token).Updates(map[string]any{
		"unlimited_quota": false,
		"remain_quota":    50_000_000,
		"status":          common.TokenStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("seed token: %v", err)
	}

	// Warm Redis cache via GetTokenById, then wait briefly for initial warm write or warm directly via GetTokenByKey
	var loaded model.Token
	if err := db.First(&loaded, token.Id).Error; err != nil {
		t.Fatalf("load token: %v", err)
	}
	redisKey := fmt.Sprintf("token:%s", common.GenerateHMAC(loaded.Key))
	if err := common.RedisHSetObj(redisKey, &loaded, 60*1e9); err != nil {
		t.Fatalf("warm redis token hash: %v", err)
	}

	// Simulate BATCH_UPDATE_ENABLED consumption in Redis ONLY (-20_000_000), while DB still holds 50_000_000
	if err := common.RedisHIncrBy(redisKey, constant.TokenFiledRemainQuota, -20_000_000); err != nil {
		t.Fatalf("simulate live redis consumption: %v", err)
	}

	// 1. Metadata-only edit (update_remain_quota: false) keeps Redis RemainQuota = 30_000_000 and updates metadata synchronously
	metaCtx, metaRec := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                  token.Id,
		"name":                "redis-meta-only",
		"expired_time":        -1,
		"unlimited_quota":     false,
		"remain_quota":        50_000_000,
		"update_remain_quota": false,
		"allow_ips":           "203.0.113.7",
	}, 1)
	UpdateToken(metaCtx)
	metaResp := decodeAPIResponse(t, metaRec)
	if !metaResp.Success {
		t.Fatalf("expected meta UpdateToken success, got %s", metaResp.Message)
	}
	cachedAfterMeta, err := model.GetTokenByKey(token.Key, false)
	if err != nil {
		t.Fatalf("GetTokenByKey after meta edit: %v", err)
	}
	if cachedAfterMeta.RemainQuota != 30_000_000 || cachedAfterMeta.Name != "redis-meta-only" || len(cachedAfterMeta.GetIpLimits()) != 1 {
		t.Fatalf("expected live Redis quota 30_000_000 and updated metadata, got %+v", cachedAfterMeta)
	}

	// 2. Concurrent Redis deduction (-5_000_000 -> 25_000_000 in Redis, DB still 50_000_000) + user raises quota from 30_000_000 to 45_000_000 (+15_000_000):
	// UpdateWithQuotaDelta must apply +15_000_000 in Redis via Lua (25_000_000 + 15_000_000 = 40_000_000), NOT overwrite Redis with DB's 65_000_000!
	if err := common.RedisHIncrBy(redisKey, constant.TokenFiledRemainQuota, -5_000_000); err != nil {
		t.Fatalf("simulate concurrent redis deduction: %v", err)
	}
	deltaCtx, deltaRec := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                    token.Id,
		"name":                  "redis-delta-raised",
		"expired_time":          -1,
		"unlimited_quota":       false,
		"remain_quota":          45_000_000,
		"update_remain_quota":   true,
		"expected_remain_quota": 30_000_000,
		"allow_ips":             "198.51.100.1",
	}, 1)
	UpdateToken(deltaCtx)
	deltaResp := decodeAPIResponse(t, deltaRec)
	if !deltaResp.Success {
		t.Fatalf("expected delta UpdateToken success, got %s", deltaResp.Message)
	}
	// Synchronous verification: immediate GetTokenByKey and GetToken both return 40_000_000 without sleeping
	cachedAfterDelta, err := model.GetTokenByKey(token.Key, false)
	if err != nil {
		t.Fatalf("GetTokenByKey after delta edit: %v", err)
	}
	if cachedAfterDelta.RemainQuota != 40_000_000 || cachedAfterDelta.Name != "redis-delta-raised" {
		t.Fatalf("expected synchronous Redis quota 40_000_000 (not DB 65_000_000), got %+v", cachedAfterDelta)
	}
	getCtx, getRec := newAuthenticatedContext(t, http.MethodGet, "/api/token/"+strconv.Itoa(token.Id), nil, 1)
	getCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(token.Id)}}
	GetToken(getCtx)
	var getDetail struct {
		RemainQuota int `json:"remain_quota"`
	}
	if err := common.Unmarshal(decodeAPIResponse(t, getRec).Data, &getDetail); err != nil {
		t.Fatalf("decode GetToken response: %v", err)
	}
	if getDetail.RemainQuota != 40_000_000 {
		t.Fatalf("expected immediate GetToken remain_quota = 40_000_000, got %d", getDetail.RemainQuota)
	}

	// 3. TokenStatusExhausted with positive live Redis balance is re-enabled on update_remain_quota: false
	if err := db.Model(token).Update("status", common.TokenStatusExhausted).Error; err != nil {
		t.Fatalf("mark DB exhausted: %v", err)
	}
	_, _ = common.RedisHSetFieldsIfExists(redisKey, map[string]string{
		"Status":                       strconv.Itoa(common.TokenStatusExhausted),
		constant.TokenFiledRemainQuota: "1000000",
	})
	recoverCtx, recoverRec := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                  token.Id,
		"name":                "recovered-from-refund",
		"expired_time":        -1,
		"unlimited_quota":     false,
		"remain_quota":        0,
		"update_remain_quota": false,
		"allow_ips":           "",
	}, 1)
	UpdateToken(recoverCtx)
	if resp := decodeAPIResponse(t, recoverRec); !resp.Success {
		t.Fatalf("expected recover UpdateToken success, got %s", resp.Message)
	}
	cachedRecovered, err := model.GetTokenByKey(token.Key, false)
	if err != nil {
		t.Fatalf("GetTokenByKey after recover: %v", err)
	}
	if cachedRecovered.Status != common.TokenStatusEnabled || cachedRecovered.RemainQuota != 1_000_000 {
		t.Fatalf("expected re-enabled status with preserved 1_000_000 quota, got %+v", cachedRecovered)
	}

	// 4. Overdrawn key (remain_quota = -500) can be repaired via expected_remain_quota = -500 -> remain_quota = 1000 (delta = +1500)
	if err := db.Model(token).Updates(map[string]any{
		"remain_quota": -500,
		"status":       common.TokenStatusExhausted,
	}).Error; err != nil {
		t.Fatalf("set DB overdrawn: %v", err)
	}
	_, _ = common.RedisHSetFieldsIfExists(redisKey, map[string]string{
		"Status":                       strconv.Itoa(common.TokenStatusExhausted),
		constant.TokenFiledRemainQuota: "-500",
	})
	overdrawnCtx, overdrawnRec := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                    token.Id,
		"name":                  "repaired-overdrawn-key",
		"expired_time":          -1,
		"unlimited_quota":       false,
		"remain_quota":          1000,
		"update_remain_quota":   true,
		"expected_remain_quota": -500,
		"allow_ips":             "",
	}, 1)
	UpdateToken(overdrawnCtx)
	overdrawnResp := decodeAPIResponse(t, overdrawnRec)
	if !overdrawnResp.Success {
		t.Fatalf("expected overdrawn repair success, got %s", overdrawnResp.Message)
	}
	cachedRepaired, err := model.GetTokenByKey(token.Key, false)
	if err != nil {
		t.Fatalf("GetTokenByKey after overdrawn repair: %v", err)
	}
	if cachedRepaired.RemainQuota != 1000 || cachedRepaired.Status != common.TokenStatusEnabled {
		t.Fatalf("expected repaired Redis RemainQuota = 1000 and Enabled, got %+v", cachedRepaired)
	}
	var dbRepaired model.Token
	if err := db.First(&dbRepaired, token.Id).Error; err != nil {
		t.Fatalf("load dbRepaired: %v", err)
	}
	if dbRepaired.RemainQuota != 1000 || dbRepaired.Status != common.TokenStatusEnabled {
		t.Fatalf("expected repaired DB RemainQuota = 1000 and Enabled, got %+v", dbRepaired)
	}
}

type controllerScriptErrorHook struct {
	failScripts bool
	delCalls    int
}

func (h *controllerScriptErrorHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	name := strings.ToLower(cmd.Name())
	if name == "del" {
		h.delCalls++
	}
	if h.failScripts && (name == "eval" || name == "evalsha") {
		return ctx, errors.New("ERR simulated transient script failure")
	}
	return ctx, nil
}

func (h *controllerScriptErrorHook) AfterProcess(ctx context.Context, cmd redis.Cmder) error {
	return nil
}

func (h *controllerScriptErrorHook) BeforeProcessPipeline(ctx context.Context, cmds []redis.Cmder) (context.Context, error) {
	return ctx, nil
}

func (h *controllerScriptErrorHook) AfterProcessPipeline(ctx context.Context, cmds []redis.Cmder) error {
	return nil
}

func TestUpdateTokenRedisErrorInjectionPartialHashMaxClampAndDisabledPriority(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	prevRedisEnabled, prevRDB, prevBatch, prevSync := common.RedisEnabled, common.RDB, common.BatchUpdateEnabled, common.SyncFrequency
	common.RedisEnabled = true
	common.RDB = rdb
	common.BatchUpdateEnabled = true
	common.SyncFrequency = 60
	t.Cleanup(func() {
		common.RedisEnabled = prevRedisEnabled
		common.RDB = prevRDB
		common.BatchUpdateEnabled = prevBatch
		common.SyncFrequency = prevSync
		_ = rdb.Close()
	})
	ctx := context.Background()

	// (a) Post-commit DB mutations survive Redis script failures and fall back to DEL invalidation
	errToken := seedToken(t, db, 1, "err-live-key", "errlivekey1234567890")
	if err := db.Model(errToken).Updates(map[string]any{
		"unlimited_quota": false,
		"remain_quota":    40_000_000,
		"status":          common.TokenStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("seed errToken: %v", err)
	}
	var errLoaded model.Token
	if err := db.First(&errLoaded, errToken.Id).Error; err != nil {
		t.Fatalf("load errToken: %v", err)
	}
	errRedisKey := fmt.Sprintf("token:%s", common.GenerateHMAC(errLoaded.Key))
	if err := common.RedisHSetObj(errRedisKey, &errLoaded, 60*time.Second); err != nil {
		t.Fatalf("warm errRedisKey: %v", err)
	}
	if err := common.RedisHIncrBy(errRedisKey, constant.TokenFiledRemainQuota, -25_000_000); err != nil {
		t.Fatalf("decr errRedisKey: %v", err)
	}

	hook := &controllerScriptErrorHook{failScripts: true}
	rdb.AddHook(hook)
	cMetaErr, rMetaErr := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                  errToken.Id,
		"name":                "err-meta-update",
		"allow_ips":           "203.0.113.9",
		"expired_time":        -1,
		"unlimited_quota":     false,
		"remain_quota":        15_000_000,
		"update_remain_quota": false,
	}, 1)
	UpdateToken(cMetaErr)
	if resp := decodeAPIResponse(t, rMetaErr); !resp.Success {
		t.Fatalf("expected UpdateToken(meta) to commit DB and invalidate cache on Redis script failure, got %s", resp.Message)
	}
	if hook.delCalls < 1 {
		t.Fatalf("expected fallback Redis DEL call on cache script error, got %d", hook.delCalls)
	}
	if exists := rdb.Exists(ctx, errRedisKey).Val(); exists != 0 {
		t.Fatalf("expected stale Redis hash evicted after script failure, got exists=%d", exists)
	}

	// Re-warm cache and verify delta update also commits DB + falls back to DEL on script error
	if err := common.RedisHSetObj(errRedisKey, &errLoaded, 60*time.Second); err != nil {
		t.Fatalf("rewarm errRedisKey: %v", err)
	}
	cDeltaErr, rDeltaErr := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                    errToken.Id,
		"name":                  "err-delta-update",
		"allow_ips":             "203.0.113.9",
		"expired_time":          -1,
		"unlimited_quota":       false,
		"remain_quota":          20_000_000,
		"update_remain_quota":   true,
		"expected_remain_quota": 15_000_000,
	}, 1)
	UpdateToken(cDeltaErr)
	if resp := decodeAPIResponse(t, rDeltaErr); !resp.Success {
		t.Fatalf("expected UpdateToken(delta) to commit DB and invalidate cache on Redis script failure, got %s", resp.Message)
	}
	if exists := rdb.Exists(ctx, errRedisKey).Val(); exists != 0 {
		t.Fatalf("expected stale Redis hash evicted after delta script failure, got exists=%d", exists)
	}

	hook.failScripts = false
	var dbAfterErr model.Token
	if err := db.First(&dbAfterErr, errToken.Id).Error; err != nil {
		t.Fatalf("load dbAfterErr: %v", err)
	}
	liveAfterErr, err := model.GetTokenByKey(errToken.Key, false)
	if err != nil {
		t.Fatalf("GetTokenByKey after recovery: %v", err)
	}
	if dbAfterErr.RemainQuota != 45_000_000 || liveAfterErr.RemainQuota != 45_000_000 || liveAfterErr.Name != "err-delta-update" || liveAfterErr.AllowIps == nil || *liveAfterErr.AllowIps != "203.0.113.9" {
		t.Fatalf("expected authoritative DB state refilled after fallback DEL (DB=45_000_000, Name=err-delta-update, AllowIps=203.0.113.9), got DB=%d live=%+v", dbAfterErr.RemainQuota, liveAfterErr)
	}
	cDisableRetry, rDisableRetry := newAuthenticatedContext(t, http.MethodPut, "/api/token/?status_only=true", map[string]any{
		"id":     errToken.Id,
		"status": common.TokenStatusDisabled,
	}, 1)
	UpdateToken(cDisableRetry)
	if resp := decodeAPIResponse(t, rDisableRetry); !resp.Success {
		t.Fatalf("expected UpdateToken(status_only) success, got %s", resp.Message)
	}
	liveDisabled, err := model.GetTokenByKey(errToken.Key, false)
	if err != nil || liveDisabled.Status != common.TokenStatusDisabled {
		t.Fatalf("expected manual Disable immediately visible in live cache, got %+v err=%v", liveDisabled, err)
	}

	// (b) Partial hash with Status/UnlimitedQuota + TTL but missing SiteScope/UserId is neither modified nor deleted
	partialToken := seedToken(t, db, 1, "partial-ctrl-key", "partialctrlkey123456")
	if err := db.Model(partialToken).Updates(map[string]any{
		"unlimited_quota": false,
		"remain_quota":    500_000,
	}).Error; err != nil {
		t.Fatalf("seed partialToken finite quota: %v", err)
	}
	partialRedisKey := fmt.Sprintf("token:%s", common.GenerateHMAC(partialToken.Key))
	if err := rdb.Del(ctx, partialRedisKey).Err(); err != nil {
		t.Fatalf("del partialRedisKey: %v", err)
	}
	if err := rdb.HSet(ctx, partialRedisKey, map[string]any{
		"Status":         "1",
		"UnlimitedQuota": "false",
	}).Err(); err != nil {
		t.Fatalf("seed partialRedisKey: %v", err)
	}
	if err := rdb.Expire(ctx, partialRedisKey, 60*time.Second).Err(); err != nil {
		t.Fatalf("expire partialRedisKey: %v", err)
	}
	cPartialMeta, rPartialMeta := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                  partialToken.Id,
		"name":                "partial-meta-edited",
		"expired_time":        -1,
		"unlimited_quota":     false,
		"remain_quota":        500_000,
		"update_remain_quota": false,
	}, 1)
	UpdateToken(cPartialMeta)
	if !decodeAPIResponse(t, rPartialMeta).Success {
		t.Fatalf("expected partial meta UpdateToken success")
	}
	cPartialDelta, rPartialDelta := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                    partialToken.Id,
		"name":                  "partial-delta-edited",
		"expired_time":          -1,
		"unlimited_quota":       false,
		"remain_quota":          1_000_000,
		"update_remain_quota":   true,
		"expected_remain_quota": 500_000,
	}, 1)
	UpdateToken(cPartialDelta)
	if !decodeAPIResponse(t, rPartialDelta).Success {
		t.Fatalf("expected partial delta UpdateToken success")
	}
	partialFields, err := rdb.HGetAll(ctx, partialRedisKey).Result()
	if err != nil {
		t.Fatalf("HGetAll partialRedisKey: %v", err)
	}
	if len(partialFields) != 2 || partialFields["Status"] != "1" || partialFields["UnlimitedQuota"] != "false" {
		t.Fatalf("expected partial hash neither modified nor deleted, got %#v", partialFields)
	}

	// (c) Clamping above maxQuota (500_000_000_000_000) writes decimal string parseable by strconv.ParseInt
	maxQuota := int(1000000000 * common.QuotaPerUnit)
	clampToken := seedToken(t, db, 1, "clamp-ctrl-key", "clampctrlkey12345678")
	if err := db.Model(clampToken).Updates(map[string]any{
		"unlimited_quota": false,
		"remain_quota":    400_000_000_000_000,
		"status":          common.TokenStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("seed clampToken: %v", err)
	}
	var clampLoaded model.Token
	if err := db.First(&clampLoaded, clampToken.Id).Error; err != nil {
		t.Fatalf("load clampToken: %v", err)
	}
	clampLoaded.RemainQuota = 450_000_000_000_000
	clampRedisKey := fmt.Sprintf("token:%s", common.GenerateHMAC(clampLoaded.Key))
	if err := common.RedisHSetObj(clampRedisKey, &clampLoaded, 60*time.Second); err != nil {
		t.Fatalf("warm clampRedisKey: %v", err)
	}
	cClamp, rClamp := newAuthenticatedContext(t, http.MethodPut, "/api/token/", map[string]any{
		"id":                    clampToken.Id,
		"name":                  "clamp-ctrl-edited",
		"expired_time":          -1,
		"unlimited_quota":       false,
		"remain_quota":          maxQuota,
		"update_remain_quota":   true,
		"expected_remain_quota": 400_000_000_000_000,
	}, 1)
	UpdateToken(cClamp)
	if resp := decodeAPIResponse(t, rClamp); !resp.Success {
		t.Fatalf("expected clamp UpdateToken success, got %s", resp.Message)
	}
	rawClamped, err := rdb.HGet(ctx, clampRedisKey, constant.TokenFiledRemainQuota).Result()
	if err != nil {
		t.Fatalf("HGet clamped RemainQuota: %v", err)
	}
	if strings.ContainsAny(rawClamped, "eE+") || rawClamped != "500000000000000" {
		t.Fatalf("expected plain decimal 500000000000000 without scientific notation, got %q", rawClamped)
	}
	if parsed, err := strconv.ParseInt(rawClamped, 10, 64); err != nil || parsed != int64(maxQuota) {
		t.Fatalf("expected strconv.ParseInt(%q) = %d, got %d err=%v", rawClamped, maxQuota, parsed, err)
	}
	cachedClamped, err := model.GetTokenByKey(clampToken.Key, false)
	if err != nil || cachedClamped.RemainQuota != maxQuota {
		t.Fatalf("expected GetTokenByKey RemainQuota=%d, got %+v err=%v", maxQuota, cachedClamped, err)
	}

	// (d) Manual Disabled (2) preserved bidirectionally (DB=2,cache=1 and DB=1,cache=2) across metadata & quota edits
	disabledCases := []struct {
		name        string
		dbStatus    int
		cacheStatus int
		updateQuota bool
	}{
		{name: "ctrl_db2_cache1_meta", dbStatus: common.TokenStatusDisabled, cacheStatus: common.TokenStatusEnabled, updateQuota: false},
		{name: "ctrl_db1_cache2_meta", dbStatus: common.TokenStatusEnabled, cacheStatus: common.TokenStatusDisabled, updateQuota: false},
		{name: "ctrl_db2_cache1_quota", dbStatus: common.TokenStatusDisabled, cacheStatus: common.TokenStatusEnabled, updateQuota: true},
		{name: "ctrl_db1_cache2_quota", dbStatus: common.TokenStatusEnabled, cacheStatus: common.TokenStatusDisabled, updateQuota: true},
	}
	for idx, tc := range disabledCases {
		tok := seedToken(t, db, 1, tc.name, fmt.Sprintf("ctrldisabledkey%05d", idx+1))
		if err := db.Model(tok).Updates(map[string]any{
			"unlimited_quota": false,
			"remain_quota":    10_000_000,
			"status":          tc.dbStatus,
		}).Error; err != nil {
			t.Fatalf("seed %s: %v", tc.name, err)
		}
		var seedCache model.Token
		if err := db.First(&seedCache, tok.Id).Error; err != nil {
			t.Fatalf("load %s: %v", tc.name, err)
		}
		seedCache.Status = tc.cacheStatus
		rKey := fmt.Sprintf("token:%s", common.GenerateHMAC(seedCache.Key))
		if err := common.RedisHSetObj(rKey, &seedCache, 60*time.Second); err != nil {
			t.Fatalf("warm %s: %v", tc.name, err)
		}

		body := map[string]any{
			"id":                  tok.Id,
			"name":                tc.name + "-saved",
			"expired_time":        -1,
			"unlimited_quota":     false,
			"remain_quota":        20_000_000,
			"update_remain_quota": tc.updateQuota,
		}
		if tc.updateQuota {
			body["expected_remain_quota"] = 10_000_000
		}
		reqCtx, reqRec := newAuthenticatedContext(t, http.MethodPut, "/api/token/", body, 1)
		UpdateToken(reqCtx)
		resp := decodeAPIResponse(t, reqRec)
		if !resp.Success {
			t.Fatalf("%s UpdateToken failed: %s", tc.name, resp.Message)
		}
		var respItem tokenResponseItem
		if err := common.Unmarshal(resp.Data, &respItem); err != nil {
			t.Fatalf("%s decode response: %v", tc.name, err)
		}
		if respItem.Status != common.TokenStatusDisabled {
			t.Fatalf("%s expected response status Disabled(2), got %d", tc.name, respItem.Status)
		}
		var dbAfter model.Token
		if err := db.First(&dbAfter, tok.Id).Error; err != nil {
			t.Fatalf("%s load dbAfter: %v", tc.name, err)
		}
		if dbAfter.Status != common.TokenStatusDisabled {
			t.Fatalf("%s expected DB status Disabled(2), got %d", tc.name, dbAfter.Status)
		}
		gotRedisStatus, err := rdb.HGet(ctx, rKey, "Status").Result()
		if err != nil || gotRedisStatus != strconv.Itoa(common.TokenStatusDisabled) {
			t.Fatalf("%s expected Redis Status=2, got %q err=%v", tc.name, gotRedisStatus, err)
		}
	}
}
