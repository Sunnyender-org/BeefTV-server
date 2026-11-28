package controller

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTencentAsyncVideoProbeUsesEndpointRegistry(t *testing.T) {
	for _, test := range []struct {
		name, models, selected, mapping string
	}{
		{name: "public model", models: "wan3.0-video"},
		{name: "provider model", models: "vod/Wan/3.0"},
		{name: "selected model", models: "gpt-image-2,wan3.0-video", selected: "wan3.0-video"},
		{name: "mapped alias", models: "custom-wan", mapping: `{"custom-wan":"vod/Wan/3.0"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			channel := &model.Channel{Type: constant.ChannelTypeTencent, Models: test.models, ModelMapping: &test.mapping}
			for _, endpoint := range []string{"", string(constant.EndpointTypeImageGeneration), string(constant.EndpointTypeOpenAIVideo)} {
				result := testChannel(channel, test.selected, endpoint, false)
				require.ErrorIs(t, result.localErr, errAsyncVideoChannelTestUnsupported)
				require.Nil(t, result.context, "stop before database/user context, request construction and upstream I/O")
				require.Nil(t, result.newAPIError, "unsupported is not a provider failure")
			}
		})
	}
	for _, name := range []string{"gpt-image-2", "tencent-og-image2", "vod/OG/image2", constant.MidjourneyV82Model} {
		require.False(t, isAsyncVideoChannelTest(&model.Channel{Type: constant.ChannelTypeTencent}, name))
	}
}

func TestTencentAsyncVideoManualAndAutomaticProbesPreserveHealth(t *testing.T) {
	db := setupChannelBillingTestDB(t)
	previousLogDB, previousMemoryCache := model.LOG_DB, common.MemoryCacheEnabled
	previousRedis := common.RedisEnabled
	model.LOG_DB, common.MemoryCacheEnabled, common.RedisEnabled = db, false, false
	t.Cleanup(func() {
		model.LOG_DB, common.MemoryCacheEnabled, common.RedisEnabled = previousLogDB, previousMemoryCache, previousRedis
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	const health = `{"last_test_success":true,"last_test_time":123,"other_monitor":"preserved"}`
	for i, status := range []int{common.ChannelStatusEnabled, common.ChannelStatusAutoDisabled} {
		channel := &model.Channel{
			Id: 459 + i, Type: constant.ChannelTypeTencent, Models: "wan3.0-video", Group: "wan",
			Key: "synthetic", BaseURL: &upstream.URL, Status: status,
			TestTime: 123, ResponseTime: 456, OtherInfo: health,
		}
		require.NoError(t, db.Create(channel).Error)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
		c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/test/"+strconv.Itoa(channel.Id), nil)
		TestChannel(c)
		require.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Success   bool   `json:"success"`
			Message   string `json:"message"`
			ErrorCode string `json:"error_code"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		require.False(t, response.Success)
		require.Equal(t, "channel_test_not_supported", response.ErrorCode)
		require.Contains(t, response.Message, "not supported")
	}

	// Use the real automatic loop: it must neither declare success nor perform
	// enable/disable decisions when no synchronous probe can be made.
	require.NoError(t, testAllChannels(false, true))
	require.Eventually(t, func() bool {
		testAllChannelsLock.Lock()
		defer testAllChannelsLock.Unlock()
		return !testAllChannelsRunning
	}, 10*time.Second, 10*time.Millisecond)
	for i, status := range []int{common.ChannelStatusEnabled, common.ChannelStatusAutoDisabled} {
		var channel model.Channel
		require.NoError(t, db.First(&channel, 459+i).Error)
		require.Equal(t, status, channel.Status)
		require.Equal(t, int64(123), channel.TestTime)
		require.Equal(t, 456, channel.ResponseTime)
		require.JSONEq(t, health, channel.OtherInfo)
	}
	var logs int64
	require.NoError(t, db.Model(&model.Log{}).Count(&logs).Error)
	require.Zero(t, logs)
	require.Zero(t, calls.Load())
}
