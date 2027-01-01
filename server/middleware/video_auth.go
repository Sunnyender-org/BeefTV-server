package middleware

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const videoQuotaReplayOnlyKey = "video_quota_replay_only"

// Exhaustion must not revoke access to an already paid video. All other
// TokenAuth checks (account status, expiry, IP and site boundary) still run.
func videoQuotaReadAllowed(c *gin.Context, token *model.Token) bool {
	if !token.AllowsExhaustedQuotaRecovery(time.Now().Unix()) {
		return false
	}
	authoritative, err := model.EnforceBeefTVMintedTokenLease(token)
	if err != nil {
		return false
	}
	token.BeefTVDesktopManaged = authoritative
	path := c.Request.URL.Path
	mediaType := c.Query("media_type")
	managedRead := c.Request.Method == http.MethodGet && strings.HasPrefix(path, "/v1/media/tasks/") && (mediaType == "" || service.IsManagedAsyncMedia(mediaType))
	managedCancel := c.Request.Method == http.MethodPost && strings.HasPrefix(path, "/v1/media/tasks/") && strings.HasSuffix(path, "/cancel") && (mediaType == "" || service.IsManagedAsyncMedia(mediaType))
	managedCreate := c.Request.Method == http.MethodPost && path == "/v1/media/tasks" && service.IsManagedAsyncMedia(c.GetString(service.MediaTaskTypeContextKey))
	if managedRead || managedCancel || managedCreate {
		key, err := videoIdempotencyKey(c)
		if managedRead {
			key, err = service.MediaTaskRefFromContext(c), nil
		} else if managedCancel {
			var ok bool
			key, ok = service.MediaTaskCancelRefFromContext(c)
			if !ok {
				return false
			}
			err = nil
		}
		if err != nil || !service.ValidMediaTaskRef(key) || model.DB == nil {
			return false
		}
		caller := service.MediaTaskCaller{UserID: token.UserId, TokenID: token.Id, Market: token.EffectiveSiteScope(), DesktopManaged: authoritative || token.BeefTVWebManaged}
		_, _, err = service.FindManagedVideoSubmission(c.Request.Context(), caller, key)
		if err != nil && (managedRead || managedCancel) && errors.Is(err, gorm.ErrRecordNotFound) {
			_, err = service.FindManagedVideoSubmissionByTaskID(c.Request.Context(), caller, key)
		}
		if err != nil {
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
	if (path == "/v1/3d/capabilities" || strings.HasPrefix(path, "/v1/3d/tasks/")) && c.Request.Method == http.MethodGet {
		return true
	}
	videoPath := path == "/v1/videos" || strings.HasPrefix(path, "/v1/videos/") || path == "/v1/video/generations" || strings.HasPrefix(path, "/v1/video/generations/") || strings.HasPrefix(path, "/v1/video/batches/") || path == "/v1/media-upscale/tasks" || path == "/v1/video-subtitle-erase/tasks" || path == "/v1/video-smart-erase/tasks" || path == "/v1/3d/tasks"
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
	caller := service.MediaTaskCaller{UserID: token.UserId, TokenID: token.Id, Market: token.EffectiveSiteScope(), DesktopManaged: authoritative}
	if _, _, err := service.FindManagedVideoSubmission(c.Request.Context(), caller, key); err == nil {
		c.Set(videoQuotaReplayOnlyKey, true)
		return true
	}
	var n int64
	if model.DB != nil && model.DB.WithContext(c.Request.Context()).Model(&model.VideoSubmission{}).Where("id = ?", service.VideoSubmissionIdentity(caller, key)).Count(&n).Error == nil && n == 1 {
		c.Set(videoQuotaReplayOnlyKey, true)
		return true
	}
	return false
}
