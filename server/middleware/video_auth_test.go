package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestVideoExhaustedTokenOnlyReadsOrReplaysExistingSubmission(t *testing.T) {
	videoGuardDB(t)
	token := &model.Token{Id: 2, UserId: 1, Status: common.TokenStatusExhausted, ExpiredTime: -1, SiteScope: model.WalletMarketEnterprise}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/v1/videos/task-owned/content", nil)
	require.True(t, videoQuotaReadAllowed(c, token))
	c.Request = httptest.NewRequest("GET", "/v1/video/batches/batch-owned", nil)
	require.True(t, videoQuotaReadAllowed(c, token))
	token.Status = common.TokenStatusDisabled
	require.False(t, videoQuotaReadAllowed(c, token))
	token.Status = common.TokenStatusExhausted
	c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
	c.Request.Header.Set("Idempotency-Key", "stable-business-operation")
	require.False(t, videoQuotaReadAllowed(c, token))
	hash := sha256.Sum256([]byte(service.VideoSubmissionScope(service.MediaTaskCaller{UserID: 1, TokenID: 2, Market: "enterprise"}, "stable-business-operation")))
	require.NoError(t, model.DB.Create(&model.VideoSubmission{ID: hex.EncodeToString(hash[:])}).Error)
	require.True(t, videoQuotaReadAllowed(c, token))
	token.Id = 3
	require.False(t, videoQuotaReadAllowed(c, token))
	token.Id = 2
	token.ExpiredTime = 1
	require.False(t, videoQuotaReadAllowed(c, token))
}

func TestRevokedBeefTVManagedTokenCannotPollVideoBatch(t *testing.T) {
	videoGuardDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.DesktopAuthDevice{}))
	prevRedis := common.RedisEnabled
	t.Cleanup(func() { common.RedisEnabled = prevRedis })

	token := &model.Token{
		UserId:         1,
		Key:            "revoked-desktop-key-secret",
		Name:           "BeefTV Desktop",
		Status:         common.TokenStatusExhausted,
		ExpiredTime:    -1,
		UnlimitedQuota: false,
		RemainQuota:    0,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, model.DB.Create(token).Error)
	require.NoError(t, model.DB.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "revoked-desktop-device-hash",
		UserCode:       "RVKD-1234",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Status:         model.DesktopAuthStatusConsumed,
		UserId:         1,
		TokenId:        token.Id,
		Market:         model.WalletMarketEnterprise,
		ExpiresTime:    common.GetTimestamp() + 3600,
	}).Error)

	common.RedisEnabled = true
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/v1/video/batches/batch-owned", nil)
	require.True(t, videoQuotaReadAllowed(c, token))

	// Soft-delete the token in DB while simulating a stale Redis-cached copy.
	require.NoError(t, model.DB.Delete(&model.Token{}, token.Id).Error)
	staleCached := &model.Token{
		Id:             token.Id,
		UserId:         1,
		Key:            token.Key,
		Status:         common.TokenStatusExhausted,
		ExpiredTime:    -1,
		UnlimitedQuota: false,
		RemainQuota:    0,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.False(t, videoQuotaReadAllowed(c, staleCached))
}
