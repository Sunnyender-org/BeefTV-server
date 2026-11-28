package middleware

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestImageExhaustedTokenReplaysWithoutAuthorizingNewWork(t *testing.T) {
	imageGuardFixture(t, func(c *gin.Context) {})
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}))
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	user := model.User{Id: 951, Username: "image-replay-auth", Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{Id: 952, UserId: user.Id, Key: "imagereplayauthkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1, SiteScope: model.WalletMarketDomestic}
	require.NoError(t, model.DB.Create(&token).Error)
	calls := 0
	r := gin.New()
	r.Use(BodyStorageCleanup(), TokenAuth())
	r.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-Remove-Claim") == "yes" {
			require.NoError(t, model.DB.Where("1=1").Delete(&model.ImageSubmission{}).Error)
		}
	})
	r.Use(ImageSubmissionGuard())
	r.POST("/v1/images/generations", func(c *gin.Context) { calls++; c.JSON(200, gin.H{"data": []string{"paid-result"}}) })
	call := func(key, body, host, remove string) *httptest.ResponseRecorder {
		req := imageGuardRequest(body, key)
		req.Host = host
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("X-Test-Remove-Claim", remove)
		return imageGuardCall(r, req)
	}
	first := call("paid", "{}", "beefapi.com", "")
	require.Equal(t, 200, first.Code, first.Body.String())
	require.NoError(t, model.DB.Model(&token).Updates(map[string]any{"remain_quota": 0, "status": common.TokenStatusExhausted}).Error)
	replay := call("paid", "{}", "beefapi.com", "")
	require.Equal(t, 200, replay.Code, replay.Body.String())
	require.Equal(t, first.Body.String(), replay.Body.String())
	require.Equal(t, 409, call("paid", `{"n":2}`, "beefapi.com", "").Code)
	require.NotEqual(t, 200, call("new", "{}", "beefapi.com", "").Code)
	require.Equal(t, 403, call("paid", "{}", "global.beefapi.com", "").Code)
	for _, mutation := range []map[string]any{
		{"status": common.TokenStatusDisabled},
		{"status": common.TokenStatusExhausted, "expired_time": time.Now().Add(-time.Hour).Unix()},
		{"status": common.TokenStatusExhausted, "expired_time": -1, "allow_ips": "10.0.0.1"},
	} {
		require.NoError(t, model.DB.Model(&token).Updates(mutation).Error)
		require.NotEqual(t, 200, call("paid", "{}", "beefapi.com", "").Code)
	}
	require.NoError(t, model.DB.Model(&token).Updates(map[string]any{"allow_ips": "", "expired_time": -1, "status": common.TokenStatusExhausted}).Error)
	require.NoError(t, model.DB.Model(&user).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, 403, call("paid", "{}", "beefapi.com", "").Code)
	require.NoError(t, model.DB.Model(&user).Update("status", common.UserStatusEnabled).Error)
	// Receipt deletion between auth and guard cannot turn read access into generation.
	require.Equal(t, 503, call("paid", "{}", "beefapi.com", "yes").Code)
	require.Equal(t, 1, calls)
	var count int64
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestManagedMediaReadExhaustedTokenKeepsAllAuthorizationChecks(t *testing.T) {
	imageGuardFixture(t, func(c *gin.Context) {})
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}))
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	user := model.User{Id: 961, Username: "managed-read-auth", Status: common.UserStatusEnabled, Group: "default"}
	token := model.Token{Id: 962, UserId: user.Id, Key: "managedreadtokenkey", Status: common.TokenStatusExhausted, ExpiredTime: -1, RemainQuota: 0, SiteScope: model.WalletMarketDomestic}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&token).Error)
	caller := service.MediaTaskCaller{UserID: user.Id, TokenID: token.Id, Market: model.WalletMarketDomestic}
	row := model.ImageSubmission{ID: service.ImageSubmissionIdentity(caller, "old/key%value+tail?query"), OwnerNonce: "original-owner", CreatedAt: time.Now().Unix()}
	require.NoError(t, model.DB.Create(&row).Error)
	reads := 0
	r := gin.New()
	r.GET("/v1/media/tasks/*task_ref", TokenAuth(), func(c *gin.Context) { reads++; c.JSON(200, gin.H{"ok": true}) })
	call := func(ref, host, query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/v1/media/tasks/"+url.PathEscape(ref)+query, nil)
		req.Host = host
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		return imageGuardCall(r, req)
	}
	require.Equal(t, 200, call("old/key%value+tail?query", "beefapi.com", "?media_type=image").Code)
	// Exhausted token may also query its own image claim without ?media_type=.
	require.Equal(t, 200, call("old/key%value+tail?query", "beefapi.com", "").Code)
	require.NotEqual(t, 200, call("another-attempt", "beefapi.com", "").Code)
	require.NotEqual(t, 200, call("another-attempt", "beefapi.com", "?media_type=image").Code)
	require.Equal(t, 403, call("old/key%value+tail?query", "global.beefapi.com", "?media_type=image").Code)
	for _, change := range []map[string]any{{"status": common.TokenStatusDisabled}, {"status": common.TokenStatusExhausted, "expired_time": time.Now().Add(-time.Hour).Unix()}, {"status": common.TokenStatusExhausted, "expired_time": -1, "allow_ips": "10.0.0.1"}} {
		require.NoError(t, model.DB.Model(&token).Updates(change).Error)
		require.NotEqual(t, 200, call("old/key%value+tail?query", "beefapi.com", "?media_type=image").Code)
	}
	require.NoError(t, model.DB.Model(&token).Updates(map[string]any{"status": common.TokenStatusExhausted, "expired_time": -1, "allow_ips": ""}).Error)
	require.NoError(t, model.DB.Model(&user).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, 403, call("old/key%value+tail?query", "beefapi.com", "?media_type=image").Code)
	require.Equal(t, 2, reads)
}
