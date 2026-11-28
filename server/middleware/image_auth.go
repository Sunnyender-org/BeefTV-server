package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"github.com/QuantumNous/new-api/service"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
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
	if _, err := model.EnforceBeefTVMintedTokenLease(token); err != nil {
		return false
	}
	if !token.AllowsExhaustedQuotaRecovery(time.Now().Unix()) {
		return false
	}
	scope := "image:" + videoSubmissionScope(token.EffectiveSiteScope(), token.UserId, token.Id, key)
	hash := sha256.Sum256([]byte(scope))
	var n int64
	err = model.DB.WithContext(c.Request.Context()).Model(&model.ImageSubmission{}).Where("id = ?", hex.EncodeToString(hash[:])).Count(&n).Error
	if err != nil || n != 1 {
		return false
	}
	if !isMediaRead {
		c.Set(imageQuotaReplayOnlyKey, true)
	}
	return true
}
