package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const videoQuotaReplayOnlyKey = "video_quota_replay_only"

// Exhaustion must not revoke access to an already paid video. All other
// TokenAuth checks (account status, expiry, IP and site boundary) still run.
func videoQuotaReadAllowed(c *gin.Context, token *model.Token) bool {
	if !token.AllowsExhaustedQuotaRecovery(time.Now().Unix()) {
		return false
	}
	if _, err := model.EnforceBeefTVMintedTokenLease(token); err != nil {
		return false
	}
	path := c.Request.URL.Path
	mediaType := c.Query("media_type")
	managedRead := c.Request.Method == http.MethodGet && strings.HasPrefix(path, "/v1/media/tasks/") && (mediaType == "" || service.IsManagedAsyncMedia(mediaType))
	managedCreate := c.Request.Method == http.MethodPost && path == "/v1/media/tasks" && service.IsManagedAsyncMedia(c.GetString(service.MediaTaskTypeContextKey))
	if managedRead || managedCreate {
		key, err := videoIdempotencyKey(c)
		if managedRead {
			key, err = service.MediaTaskRefFromContext(c), nil
		}
		if err != nil || !service.ValidMediaTaskRef(key) || model.DB == nil {
			return false
		}
		caller := service.MediaTaskCaller{UserID: token.UserId, TokenID: token.Id, Market: token.EffectiveSiteScope()}
		var count int64
		err = model.DB.WithContext(c.Request.Context()).Model(&model.VideoSubmission{}).Where("id = ? AND user_id = ? AND token_id = ? AND market = ?", service.VideoSubmissionIdentity(caller, key), caller.UserID, caller.TokenID, caller.Market).Count(&count).Error
		if err != nil || count != 1 {
			return false
		}
		if managedCreate {
			c.Set(videoQuotaReplayOnlyKey, true)
		}
		return true
	}
	upscalePath := strings.HasPrefix(path, "/v1/media-upscale/tasks/") || strings.HasPrefix(path, "/v1/video-subtitle-erase/tasks/") || strings.HasPrefix(path, "/v1/video-smart-erase/tasks/")
	if upscalePath && (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodPost && (strings.HasSuffix(path, "/recover") || strings.HasSuffix(path, "/cancel"))) {
		return true
	}
	videoPath := path == "/v1/videos" || strings.HasPrefix(path, "/v1/videos/") || path == "/v1/video/generations" || strings.HasPrefix(path, "/v1/video/generations/") || strings.HasPrefix(path, "/v1/video/batches/") || path == "/v1/media-upscale/tasks" || path == "/v1/video-subtitle-erase/tasks" || path == "/v1/video-smart-erase/tasks"
	if !videoPath {
		return false
	}
	if c.Request.Method == http.MethodGet {
		return true
	}
	key, keyErr := videoIdempotencyKey(c)
	if c.Request.Method != http.MethodPost || !common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false) || keyErr != nil || key == "" {
		return false
	}
	scope := videoSubmissionScope(token.EffectiveSiteScope(), token.UserId, token.Id, key)
	hash := sha256.Sum256([]byte(scope))
	var n int64
	err := model.DB.WithContext(c.Request.Context()).Model(&model.VideoSubmission{}).Where("id = ?", hex.EncodeToString(hash[:])).Count(&n).Error
	if err == nil && n == 1 {
		c.Set(videoQuotaReplayOnlyKey, true)
		return true
	}
	return false
}
