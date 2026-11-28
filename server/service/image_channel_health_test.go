package service

import (
	"errors"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestImageTimeoutHealthIndependentOfReplay(t *testing.T) {
	old := common.RedisEnabled
	common.RedisEnabled = false
	defer func() { common.RedisEnabled = old }()
	for _, skip := range []bool{false, true} {
		c := newTestGinContext()
		c.Request = httptest.NewRequest("POST", "/v1/images/edits", nil)
		c.Set("channel_id", 87654)
		c.Set("original_model", "gpt-image-2")
		err := types.NewErrorWithStatusCode(errors.New("bad response status code 504"), types.ErrorCodeBadResponseStatusCode, 504)
		if skip {
			types.MarkSkipRetryError(err)
		}
		ApplyImageRetryPolicy(c, err, 504)
		require.Equal(t, skip, c.GetBool(ImageNoRetryKey))
		require.False(t, ImageChannelAvailable(c, 87654, "gpt-image-2"))
		require.True(t, ImageChannelAvailable(c, 87654, "gpt-image-2.5"), "other model is unaffected")
		c.Set("specific_channel_id", "87654")
		require.True(t, ImageChannelAvailable(c, 87654, "gpt-image-2"))
	}
}

func TestImageHealthSelectionSkipsCoolingRoute(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(map[bool]string{false: "database", true: "memory"}[cached], func(t *testing.T) {
			setupCompactChannelSelectTest(t, cached)
			primary := model.Channel{Id: 87655, Name: "primary", Status: 1, Group: "default", Models: "gpt-image-2", Priority: common.GetPointer(int64(4))}
			fallback := primary
			fallback.Id++
			fallback.Priority = common.GetPointer(int64(3))
			for _, ch := range []model.Channel{primary, fallback} {
				require.NoError(t, model.DB.Create(&ch).Error)
				require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "gpt-image-2", ChannelId: ch.Id, Enabled: true, Priority: ch.Priority}).Error)
			}
			model.InitChannelCache()
			c := newTestGinContext()
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			c.Set("channel_id", primary.Id)
			c.Set("original_model", "gpt-image-2")
			markImageChannelTimeout(c)
			got, err := getRandomSatisfiedChannelWithCompactFallback(c, "default", "gpt-image-2", 0, nil, "")
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, fallback.Id, got.Id)
			require.NoError(t, getImageHealthCache().SetWithTTL(imageHealthKey(primary.Id, "gpt-image-2"), int(time.Now().Add(-time.Second).Unix()), time.Minute))
			got, err = getRandomSatisfiedChannelWithCompactFallback(c, "default", "gpt-image-2", 0, nil, "")
			require.NoError(t, err)
			require.Equal(t, primary.Id, got.Id, "expired health allows recovery")
		})
	}
}

func TestImageHealthRedisSharedAndExpires(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	old := getImageHealthCache()
	cache := func() *cachex.HybridCache[int] {
		return cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{Namespace: cachex.Namespace("test:image-health"), Redis: client, RedisCodec: cachex.IntCodec{}})
	}
	imageHealthCache = cache()
	t.Cleanup(func() { imageHealthCache = old })
	c := newTestGinContext()
	c.Request = httptest.NewRequest("POST", "/v1/images/edits", nil)
	c.Set("channel_id", 88771)
	c.Set("original_model", "gpt-image-2")
	markImageChannelTimeout(c)
	imageHealthCache = cache() // another instance must observe the same Redis state
	require.False(t, ImageChannelAvailable(c, 88771, "gpt-image-2"))
	server.FastForward(imageChannelBackoff + time.Second)
	require.True(t, ImageChannelAvailable(c, 88771, "gpt-image-2"))
}
