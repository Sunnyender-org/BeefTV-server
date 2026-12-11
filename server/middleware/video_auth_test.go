package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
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

func TestExhaustedTokenAllowsManagedMediaReadByServerTaskIDNotPostReplay(t *testing.T) {
	videoGuardDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageSubmission{}, &model.Task{}))

	owner := service.MediaTaskCaller{UserID: 11, TokenID: 22, Market: model.WalletMarketEnterprise}
	token := &model.Token{
		Id: owner.TokenID, UserId: owner.UserID,
		Status: common.TokenStatusExhausted, ExpiredTime: -1, SiteScope: owner.Market,
	}
	otherToken := &model.Token{
		Id: 99, UserId: owner.UserID,
		Status: common.TokenStatusExhausted, ExpiredTime: -1, SiteScope: owner.Market,
	}

	// Seed owned video submission & task.
	vidTask := model.Task{
		TaskID: "task_exhausted_vid_01", Platform: constant.TaskPlatform(constant.TaskPlatformFalUpscale),
		UserId: owner.UserID, Status: model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{TokenId: owner.TokenID, WalletMarket: owner.Market, MediaProtocol: service.ManagedMediaProtocolV1},
	}
	require.NoError(t, model.DB.Create(&vidTask).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmission{
		ID: service.VideoSubmissionIdentity(owner, "mtask_exhausted_vid_01"),
		UserID: owner.UserID, TokenID: owner.TokenID, Market: owner.Market,
		TaskID: vidTask.ID, PublicTaskID: vidTask.TaskID, State: "accepted", RequestedCount: 1,
	}).Error)

	// Seed owned managed image submission & task.
	imgTask := model.Task{
		TaskID: "task_exhausted_img_01", Platform: constant.TaskPlatformSyncImage,
		UserId: owner.UserID, Status: model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{
			TokenId: owner.TokenID, WalletMarket: owner.Market,
			MediaProtocol: service.ManagedMediaProtocolV1, FundingRequestID: "req_exhausted_img_01",
		},
	}
	require.NoError(t, model.DB.Create(&imgTask).Error)
	require.NoError(t, model.DB.Create(&model.ImageSubmission{
		ID: service.ImageSubmissionIdentity(owner, "mtask_exhausted_img_01"),
		MediaProtocol: service.ManagedMediaProtocolV1, TaskID: imgTask.TaskID,
		RequestID: "req_exhausted_img_01", CreatedAt: time.Now().Unix(),
	}).Error)

	makeGet := func(path, ref string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", path, nil)
		c.Params = gin.Params{{Key: "task_ref", Value: "/" + ref}}
		return c
	}

	// Owner exhausted key can poll both video & image via server task_id.
	require.True(t, videoQuotaReadAllowed(makeGet("/v1/media/tasks/task_exhausted_vid_01", "task_exhausted_vid_01"), token))
	require.True(t, videoQuotaReadAllowed(makeGet("/v1/media/tasks/task_exhausted_vid_01?media_type=video", "task_exhausted_vid_01"), token))
	require.True(t, imageQuotaReplayAllowed(makeGet("/v1/media/tasks/task_exhausted_img_01", "task_exhausted_img_01"), token))
	require.True(t, imageQuotaReplayAllowed(makeGet("/v1/media/tasks/task_exhausted_img_01?media_type=image", "task_exhausted_img_01"), token))

	// Another exhausted key under the same account must still be denied.
	require.False(t, videoQuotaReadAllowed(makeGet("/v1/media/tasks/task_exhausted_vid_01", "task_exhausted_vid_01"), otherToken))
	require.False(t, imageQuotaReplayAllowed(makeGet("/v1/media/tasks/task_exhausted_img_01", "task_exhausted_img_01"), otherToken))

	// POST /v1/media/tasks replay must NEVER accept server task_id as idempotency key.
	postVid, _ := gin.CreateTestContext(httptest.NewRecorder())
	postVid.Request = httptest.NewRequest("POST", "/v1/media/tasks", nil)
	postVid.Request.Header.Set("Idempotency-Key", "task_exhausted_vid_01")
	postVid.Set(service.MediaTaskTypeContextKey, "video")
	require.False(t, videoQuotaReadAllowed(postVid, token))

	postImg, _ := gin.CreateTestContext(httptest.NewRecorder())
	postImg.Request = httptest.NewRequest("POST", "/v1/media/tasks", nil)
	postImg.Request.Header.Set("Idempotency-Key", "task_exhausted_img_01")
	postImg.Set(service.MediaTaskTypeContextKey, "image")
	require.False(t, imageQuotaReplayAllowed(postImg, token))
}
