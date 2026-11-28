package service

import (
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/gin-gonic/gin"
	"github.com/samber/hot"
)

// Transient image routing health is independent of administrative channel status
// and of whether the current paid generation may be replayed.
const imageChannelBackoff = 2 * time.Minute

var imageHealthOnce sync.Once
var imageHealthCache *cachex.HybridCache[int]

func getImageHealthCache() *cachex.HybridCache[int] {
	imageHealthOnce.Do(func() {
		imageHealthCache = cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{
			Namespace:    cachex.Namespace("new-api:image_health:v1"),
			Redis:        common.RDB,
			RedisEnabled: func() bool { return common.RedisEnabled && common.RDB != nil },
			RedisCodec:   cachex.IntCodec{},
			Memory: func() *hot.HotCache[string, int] {
				return hot.NewHotCache[string, int](hot.LRU, 10000).WithTTL(imageChannelBackoff).WithJanitor().Build()
			},
		})
	})
	return imageHealthCache
}

func isImageRelayRequest(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.URL != nil &&
		(c.Request.URL.Path == "/v1/images/generations" || c.Request.URL.Path == "/v1/images/edits")
}

func markImageChannelTimeout(c *gin.Context) {
	if !isImageRelayRequest(c) || c.GetInt("channel_id") <= 0 {
		return
	}
	until := time.Now().Add(imageChannelBackoff)
	if err := getImageHealthCache().SetWithTTL(imageHealthKey(c.GetInt("channel_id"), c.GetString("original_model")), int(until.Unix()), imageChannelBackoff); err != nil {
		common.SysError("image channel health write failed: " + err.Error())
	}
	c.Set("image_channel_backoff_until", until.Unix())
}

// Explicitly pinned diagnostic requests bypass this advisory routing filter.
func ImageChannelAvailable(c *gin.Context, channelID int, modelName string) bool {
	if !isImageRelayRequest(c) {
		return true
	}
	if _, pinned := c.Get("specific_channel_id"); pinned {
		return true
	}
	until, found, err := getImageHealthCache().Get(imageHealthKey(channelID, modelName))
	return err != nil || !found || int64(until) <= time.Now().Unix()
}

func imageHealthKey(channelID int, modelName string) string {
	return strconv.Itoa(channelID) + ":" + modelName
}
