package service

import (
	"github.com/gin-gonic/gin"
	"regexp"
)

const syncImageIdentityContextKey = "sync_image_upstream_identity"

type SyncImageUpstreamIdentity struct{ TaskID, RequestID string }

var syncImageIdentityPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

// Preserve only opaque provider identifiers, never provider URLs, credentials or
// arbitrary error text. The same identity is used in presentation and audit.
func SetSyncImageUpstreamIdentity(c *gin.Context, taskID, requestID string) error {
	if c == nil {
		return nil
	}
	if !syncImageIdentityPattern.MatchString(taskID) {
		taskID = ""
	}
	if !syncImageIdentityPattern.MatchString(requestID) {
		requestID = ""
	}
	identity := SyncImageUpstreamIdentity{taskID, requestID}
	c.Set(syncImageIdentityContextKey, identity)
	if value, ok := c.Get(syncImageIdentityContextKey + "_observer"); ok {
		if observer, ok := value.(func(SyncImageUpstreamIdentity) error); ok {
			return observer(identity)
		}
	}
	return nil
}

func GetSyncImageUpstreamIdentity(c *gin.Context) SyncImageUpstreamIdentity {
	if c == nil {
		return SyncImageUpstreamIdentity{}
	}
	value, _ := c.Get(syncImageIdentityContextKey)
	identity, _ := value.(SyncImageUpstreamIdentity)
	return identity
}
