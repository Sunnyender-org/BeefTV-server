package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func jsonUnmarshalForTest(t *testing.T, raw []byte, dst any) error {
	t.Helper()
	return common.Unmarshal(raw, dst)
}

func TestBeefTVDeviceGrantCannotCrossBrand(t *testing.T) {
	for _, tc := range []struct {
		entry, request, client string
		allowed                bool
	}{
		{"beeftv.app", "beeftv.app", model.DesktopAuthBeefTVClientID, true},
		{"enterprise.beefapi.com", "enterprise.beefapi.com", model.DesktopAuthBeefTVClientID, true},
		{"beeftv.app", "enterprise.beefapi.com", model.DesktopAuthBeefTVClientID, false},
		{"enterprise.beefapi.com", "beeftv.app", model.DesktopAuthBeefTVClientID, false},
		{"", "beeftv.app", model.DesktopAuthBeefTVClientID, true},
		{"", "enterprise.beefapi.com", model.DesktopAuthBeefTVClientID, true},
		{"beeftv.app", "enterprise.beefapi.com", "another-client", true},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "https://"+tc.request+"/api/oauth/device/token", nil)
		c.Request.Header.Set("X-Forwarded-Host", tc.entry)
		require.Equal(t, tc.allowed, desktopAuthEntryMatches(c, &model.DesktopAuthDevice{ClientId: tc.client, EntryHost: tc.entry}), fmt.Sprintf("%+v", tc))
	}
}

func TestBeefTVManagedProvenancePreventsSingleAndBatchKeyExposure(t *testing.T) {
	previousDB, previousLogDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = previousDB, previousLogDB })
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.DesktopAuthDevice{}))
	managed := seedToken(t, db, 1, "managed", "managed-secret-for-test")
	manual := seedToken(t, db, 1, "manual", "manual-secret-for-test")
	for _, token := range []*model.Token{managed, manual} {
		require.NoError(t, db.Model(token).Update("site_scope", model.WalletMarketEnterprise).Error)
	}
	provenance := model.DesktopAuthDevice{DeviceCodeHash: "brand-boundary-device", UserCode: "BRND-1234", ClientId: model.DesktopAuthBeefTVClientID, UserId: 1, TokenId: managed.Id, Market: model.WalletMarketEnterprise}
	require.NoError(t, db.Create(&provenance).Error)
	assertManaged := func(user int, token int, want bool) {
		t.Helper()
		got, err := model.IsBeefTVManagedToken(token, user)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	assertManaged(1, managed.Id, true)
	assertManaged(2, managed.Id, false)
	assertManaged(1, manual.Id, false)
	// Historical/revoked provenance must remain a disclosure fence.
	require.NoError(t, db.Delete(&provenance).Error)
	assertManaged(1, managed.Id, true)
	for _, host := range []string{"beeftv.app", "enterprise.beefapi.com"} {
		c, w := newAuthenticatedContext(t, http.MethodPost, "https://"+host+"/api/token/key", nil, 1)
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(managed.Id)}}
		GetTokenKey(c)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.NotContains(t, w.Body.String(), managed.Key)

		c, w = newAuthenticatedContext(t, http.MethodPost, "https://"+host+"/api/token/key", nil, 1)
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(manual.Id)}}
		GetTokenKey(c)
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), manual.Key)

		c, w = newAuthenticatedContext(t, http.MethodPost, "https://"+host+"/api/token/keys", map[string]any{"ids": []int{managed.Id, manual.Id}}, 1)
		GetTokenKeysBatch(c)
		require.Equal(t, http.StatusOK, w.Code)
		require.NotContains(t, w.Body.String(), managed.Key)
		require.Contains(t, w.Body.String(), manual.Key)

		c, w = newAuthenticatedContext(t, http.MethodGet, "https://"+host+"/api/token/?p=1&size=10", nil, 1)
		GetAllTokens(c)
		require.Equal(t, http.StatusOK, w.Code)
		listResp := decodeAPIResponse(t, w)
		require.True(t, listResp.Success, listResp.Message)
		var page tokenPageResponse
		require.NoError(t, jsonUnmarshalForTest(t, listResp.Data, &page))
		require.Len(t, page.Items, 2)
		byID := map[int]tokenResponseItem{}
		for _, item := range page.Items {
			byID[item.ID] = item
		}
		require.True(t, byID[managed.Id].Managed, "desktop-minted token must report managed=true")
		require.False(t, byID[manual.Id].Managed, "manual API key must report managed=false")
	}
	// A provenance read failure cannot fall back to revealing a credential.
	require.NoError(t, db.Migrator().DropTable(&model.DesktopAuthDevice{}))
	c, w := newAuthenticatedContext(t, http.MethodPost, "https://enterprise.beefapi.com/api/token/key", nil, 1)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(managed.Id)}}
	GetTokenKey(c)
	require.NotContains(t, w.Body.String(), managed.Key)
	require.False(t, decodeAPIResponse(t, w).Success)
}

func TestTokenEffectiveStatusReflectsExpiryAndQuotaUnderRedis(t *testing.T) {
	previousDB, previousLogDB, previousRedis := model.DB, model.LOG_DB, common.RedisEnabled
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled = previousDB, previousLogDB, previousRedis
	})
	db := setupTokenControllerTestDB(t)
	require.NoError(t, i18n.Init())
	common.RedisEnabled = true

	expired := seedToken(t, db, 1, "expired-under-redis", "expired-secret-123456")
	exhausted := seedToken(t, db, 1, "exhausted-under-redis", "exhausted-secret-123456")
	active := seedToken(t, db, 1, "active-under-redis", "active-secret-123456")
	require.NoError(t, db.Model(expired).Updates(map[string]any{
		"site_scope":   model.WalletMarketEnterprise,
		"status":       common.TokenStatusEnabled,
		"expired_time": common.GetTimestamp() - 60,
	}).Error)
	require.NoError(t, db.Model(exhausted).Updates(map[string]any{
		"site_scope":      model.WalletMarketEnterprise,
		"status":          common.TokenStatusEnabled,
		"unlimited_quota": false,
		"remain_quota":    0,
	}).Error)
	require.NoError(t, db.Model(active).Update("site_scope", model.WalletMarketEnterprise).Error)

	c, w := newAuthenticatedContext(t, http.MethodGet, "https://beeftv.app/api/token/?p=1&size=10", nil, 1)
	GetAllTokens(c)
	require.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	require.True(t, resp.Success, resp.Message)
	var page tokenPageResponse
	require.NoError(t, common.Unmarshal(resp.Data, &page))
	byID := map[int]tokenResponseItem{}
	for _, item := range page.Items {
		byID[item.ID] = item
	}
	require.Equal(t, common.TokenStatusExpired, byID[expired.Id].Status)
	require.Equal(t, common.TokenStatusExhausted, byID[exhausted.Id].Status)
	require.Equal(t, common.TokenStatusEnabled, byID[active.Id].Status)

	for _, id := range []int{expired.Id, exhausted.Id} {
		c, w = newAuthenticatedContext(t, http.MethodPut, "https://beeftv.app/api/token/?status_only=true", map[string]any{
			"id":     id,
			"status": common.TokenStatusEnabled,
		}, 1)
		UpdateToken(c)
		require.False(t, decodeAPIResponse(t, w).Success)
	}
}

func TestRedisCachedExhaustedTokenReportsStatusAndBlocksEnable(t *testing.T) {
	previousDB, previousLogDB := model.DB, model.LOG_DB
	prevRedis, prevRDB, prevSecret := common.RedisEnabled, common.RDB, common.CryptoSecret
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = prevRedis
		common.RDB = prevRDB
		common.CryptoSecret = prevSecret
	})
	db := setupTokenControllerTestDB(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	common.RDB = rdb
	common.RedisEnabled = true
	common.CryptoSecret = "0123456789abcdef0123456789abcdef"
	require.NoError(t, i18n.Init())

	// DB still shows healthy remain_quota=500 (simulating un-flushed batch update),
	// while Redis already reflects RemainQuota=0.
	cachedExhausted := seedToken(t, db, 1, "redis-exhausted", "redisexhausted1234")
	require.NoError(t, db.Model(cachedExhausted).Updates(map[string]any{
		"site_scope":      model.WalletMarketEnterprise,
		"status":          common.TokenStatusEnabled,
		"unlimited_quota": false,
		"remain_quota":    500,
		"used_quota":      1200,
	}).Error)
	redisKey := fmt.Sprintf("token:%s", common.GenerateHMAC(cachedExhausted.Key))
	require.NoError(t, rdb.HSet(context.Background(), redisKey, map[string]any{
		"Id":                           strconv.Itoa(cachedExhausted.Id),
		"UserId":                       "1",
		"SiteScope":                    model.WalletMarketEnterprise,
		"Status":                       "1",
		"ExpiredTime":                  "-1",
		constant.TokenFiledRemainQuota: "0",
		"UnlimitedQuota":               "false",
	}).Err())
	require.NoError(t, rdb.Expire(context.Background(), redisKey, 10*time.Minute).Err())

	c, w := newAuthenticatedContext(t, http.MethodGet, "https://beeftv.app/api/token/?p=1&size=10", nil, 1)
	GetAllTokens(c)
	require.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	require.True(t, resp.Success, resp.Message)
	var page tokenPageResponse
	require.NoError(t, common.Unmarshal(resp.Data, &page))
	require.Len(t, page.Items, 1)
	require.Equal(t, common.TokenStatusExhausted, page.Items[0].Status)
	require.False(t, page.Items[0].CanEnable)

	// Disabling the token in DB and attempting to re-enable while Redis shows RemainQuota=0 must be rejected.
	require.NoError(t, db.Model(cachedExhausted).Update("status", common.TokenStatusDisabled).Error)
	require.NoError(t, rdb.HSet(context.Background(), redisKey, "Status", "2").Err())
	c, w = newAuthenticatedContext(t, http.MethodPut, "https://beeftv.app/api/token/?status_only=true", map[string]any{
		"id":     cachedExhausted.Id,
		"status": common.TokenStatusEnabled,
	}, 1)
	UpdateToken(c)
	require.False(t, decodeAPIResponse(t, w).Success)
}

func TestStatusOnlyTogglePreservesLiveRedisQuotaAndBlocksImmediateAuth(t *testing.T) {
	previousDB, previousLogDB := model.DB, model.LOG_DB
	prevRedis, prevRDB, prevSecret := common.RedisEnabled, common.RDB, common.CryptoSecret
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = prevRedis
		common.RDB = prevRDB
		common.CryptoSecret = prevSecret
	})
	db := setupTokenControllerTestDB(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	common.RDB = rdb
	common.RedisEnabled = true
	common.CryptoSecret = "0123456789abcdef0123456789abcdef"
	require.NoError(t, i18n.Init())

	// DB still holds pre-debit remain_quota=1000 while Redis holds live RemainQuota=300 (700 queued in batch update).
	tok := seedToken(t, db, 1, "in-flight-debit", "inflightdebit12345")
	require.NoError(t, db.Model(tok).Updates(map[string]any{
		"site_scope":      model.WalletMarketEnterprise,
		"status":          common.TokenStatusEnabled,
		"unlimited_quota": false,
		"remain_quota":    1000,
		"used_quota":      200,
	}).Error)
	redisKey := fmt.Sprintf("token:%s", common.GenerateHMAC(tok.Key))
	require.NoError(t, rdb.HSet(context.Background(), redisKey, map[string]any{
		"Id":                           strconv.Itoa(tok.Id),
		"UserId":                       "1",
		"Status":                       "1",
		"ExpiredTime":                  "-1",
		constant.TokenFiledRemainQuota: "300",
		"UnlimitedQuota":               "false",
		"SiteScope":                    model.WalletMarketEnterprise,
	}).Err())
	require.NoError(t, rdb.Expire(context.Background(), redisKey, 10*time.Minute).Err())

	// 1. Disable: must update Status=2 synchronously without wiping Redis RemainQuota=300 or DB remain_quota=1000.
	c, w := newAuthenticatedContext(t, http.MethodPut, "https://beeftv.app/api/token/?status_only=true", map[string]any{
		"id":     tok.Id,
		"status": common.TokenStatusDisabled,
	}, 1)
	UpdateToken(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, decodeAPIResponse(t, w).Success)

	var dbAfterDisable model.Token
	require.NoError(t, db.First(&dbAfterDisable, tok.Id).Error)
	require.Equal(t, common.TokenStatusDisabled, dbAfterDisable.Status)
	require.Equal(t, 1000, dbAfterDisable.RemainQuota, "status toggle must not overwrite DB remain_quota")
	gotRedisQuota, err := rdb.HGet(context.Background(), redisKey, constant.TokenFiledRemainQuota).Result()
	require.NoError(t, err)
	require.Equal(t, "300", gotRedisQuota, "status toggle must not overwrite live Redis RemainQuota")
	gotRedisStatus, err := rdb.HGet(context.Background(), redisKey, "Status").Result()
	require.NoError(t, err)
	require.Equal(t, "2", gotRedisStatus)

	_, authErr := model.ValidateUserToken(tok.Key)
	require.Error(t, authErr, "disabled token must immediately fail ValidateUserToken via Redis cache")

	// 2. Re-enable: must keep DB remain_quota=1000 (avoiding double-debit when pending -700 flushes) and Redis RemainQuota=300.
	c, w = newAuthenticatedContext(t, http.MethodPut, "https://beeftv.app/api/token/?status_only=true", map[string]any{
		"id":     tok.Id,
		"status": common.TokenStatusEnabled,
	}, 1)
	UpdateToken(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, decodeAPIResponse(t, w).Success)

	var dbAfterEnable model.Token
	require.NoError(t, db.First(&dbAfterEnable, tok.Id).Error)
	require.Equal(t, common.TokenStatusEnabled, dbAfterEnable.Status)
	require.Equal(t, 1000, dbAfterEnable.RemainQuota, "enable must not persist overlaid Redis RemainQuota to DB")
	gotRedisQuota, err = rdb.HGet(context.Background(), redisKey, constant.TokenFiledRemainQuota).Result()
	require.NoError(t, err)
	require.Equal(t, "300", gotRedisQuota)
	authedAfterEnable, authErr := model.ValidateUserToken(tok.Key)
	require.NoError(t, authErr)
	require.Equal(t, 300, authedAfterEnable.RemainQuota)

	// 3. Orphan/no-TTL partial Redis hash must neither overwrite RemainQuota on overlay nor poison re-enable auth.
	orphanTok := seedToken(t, db, 1, "orphan-delta", "orphandelta1234567")
	require.NoError(t, db.Model(orphanTok).Updates(map[string]any{
		"site_scope":      model.WalletMarketEnterprise,
		"status":          common.TokenStatusDisabled,
		"unlimited_quota": false,
		"remain_quota":    800,
	}).Error)
	orphanKey := fmt.Sprintf("token:%s", common.GenerateHMAC(orphanTok.Key))
	require.NoError(t, rdb.HSet(context.Background(), orphanKey, map[string]any{
		"Status":                       "2",
		constant.TokenFiledRemainQuota: "-50",
	}).Err())
	probe := *orphanTok
	probe.RemainQuota = 800
	model.OverlayCachedTokenStates([]*model.Token{&probe})
	require.Equal(t, 800, probe.RemainQuota, "orphan partial hash must not overwrite RemainQuota")

	require.NoError(t, orphanTok.UpdateStatus(common.TokenStatusEnabled))
	authedOrphan, authErr := model.ValidateUserToken(orphanTok.Key)
	require.NoError(t, authErr, "UpdateStatus must evict no-TTL/partial Redis hash so ValidateUserToken reloads from DB")
	require.Equal(t, 800, authedOrphan.RemainQuota)
}

func TestManagedDesktopTokenRejectsUpdatesAndBatchReveal(t *testing.T) {
	previousDB, previousLogDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = previousDB, previousLogDB })
	db := setupTokenControllerTestDB(t)
	require.NoError(t, i18n.Init())

	manual := seedToken(t, db, 1, "manual-ent", "manualentkey123456")
	require.NoError(t, db.Model(manual).Update("site_scope", model.WalletMarketEnterprise).Error)

	managed := seedToken(t, db, 1, "BeefTV 桌面端", "managedentkey12345")
	require.NoError(t, db.Model(managed).Update("site_scope", model.WalletMarketEnterprise).Error)
	require.NoError(t, db.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "hash-managed-imm",
		UserCode:       "ABCD-9999",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         model.WalletMarketEnterprise,
		UserId:         1,
		TokenId:        managed.Id,
		Status:         model.DesktopAuthStatusConsumed,
		ExpiresTime:    time.Now().Add(time.Hour).Unix(),
	}).Error)

	// Status-only update on managed token is forbidden.
	c, w := newAuthenticatedContext(t, http.MethodPut, "https://beeftv.app/api/token/?status_only=true", map[string]any{
		"id":     managed.Id,
		"status": common.TokenStatusDisabled,
	}, 1)
	UpdateToken(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "桌面应用管理")

	// Full update on managed token is forbidden.
	c, w = newAuthenticatedContext(t, http.MethodPut, "https://beeftv.app/api/token/", map[string]any{
		"id":              managed.Id,
		"name":            "hijacked-name",
		"expired_time":    -1,
		"unlimited_quota": true,
	}, 1)
	UpdateToken(c)
	require.Equal(t, http.StatusForbidden, w.Code)

	// Batch key reveal omits managed token while returning manual token.
	c, w = newAuthenticatedContext(t, http.MethodPost, "https://beeftv.app/api/token/batch/keys", map[string]any{
		"ids": []int{manual.Id, managed.Id},
	}, 1)
	GetTokenKeysBatch(c)
	require.Equal(t, http.StatusOK, w.Code)
	var batchResp struct {
		Data struct {
			Keys map[int]string `json:"keys"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &batchResp))
	require.Equal(t, manual.GetFullKey(), batchResp.Data.Keys[manual.Id])
	_, leaked := batchResp.Data.Keys[managed.Id]
	require.False(t, leaked, "managed token must not be revealed in batch keys")
}
