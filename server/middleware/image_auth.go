package middleware

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const imageQuotaReplayOnlyKey = "image_quota_replay_only"

// A depleted token may recover its own receipt, never authorize new work.
// TokenAuth still enforces the user, site, IP and group boundaries afterwards.
func imageQuotaReplayAllowed(c *gin.Context, token *model.Token) bool {
	if token == nil {
		return false
	}
	isMediaRead := c.Request.Method == http.MethodGet && strings.HasPrefix(c.Request.URL.Path, "/v1/media/tasks/")
	isMediaCreate := c.Request.Method == http.MethodPost && c.Request.URL.Path == "/v1/media/tasks"
	mediaType := c.Query("media_type")
	if isMediaRead && mediaType != "" && mediaType != "image" || isMediaCreate && service.IsManagedAsyncMedia(c.GetString(service.MediaTaskTypeContextKey)) {
		return false
	}
	if !isMediaRead && !isMediaCreate && (c.Request.Method != http.MethodPost || (c.Request.URL.Path != "/v1/images/generations" && c.Request.URL.Path != "/v1/images/edits")) {
		return false
	}
	key, err := videoIdempotencyKey(c)
	if isMediaRead {
		key = service.MediaTaskRefFromContext(c)
		err = nil
	}
	if err != nil || key == "" || validateVideoIdempotencyKey(key) != nil || !service.ValidMediaTaskRef(key) {
		return false
	}
	authoritative, leaseErr := model.EnforceBeefTVMintedTokenLease(token)
	if leaseErr != nil {
		return false
	}
	token.BeefTVDesktopManaged = authoritative
	if !token.AllowsExhaustedQuotaRecovery(time.Now().Unix()) {
		return false
	}
	caller := service.MediaTaskCaller{UserID: token.UserId, TokenID: token.Id, Market: token.EffectiveSiteScope(), DesktopManaged: authoritative}
	_, _, err = service.FindManagedImageSubmission(c.Request.Context(), caller, key)
	if err != nil && isMediaRead && errors.Is(err, gorm.ErrRecordNotFound) {
		_, err = service.FindManagedImageSubmissionByTaskID(c.Request.Context(), caller, key)
	}
	if err != nil {
		return false
	}
	if !isMediaRead {
		c.Set(imageQuotaReplayOnlyKey, true)
	}
	return true
}
