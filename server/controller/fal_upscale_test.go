package controller

import (
	"bytes"
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFalUpscaleTaskOwnershipKeyMarketAndResultRecovery(t *testing.T) {
	setupArtifactControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}))
	task := model.Task{TaskID: "upscale-owned", FinishTime: time.Now().Unix(), UserId: 1, Platform: constant.TaskPlatformFalUpscale, Action: "upscale_image", Status: model.TaskStatusSuccess, Quota: 1234, Properties: model.Properties{OriginModelName: ratio_setting.TopazStandard}, PrivateData: model.TaskPrivateData{TokenId: 2, WalletMarket: model.WalletMarketEnterprise, UpstreamTaskID: "original-paid-request", ResultURL: "https://v3.fal.media/output.png", Key: "private-inference-key", BillingState: model.TaskBillingSettled}}
	require.NoError(t, model.DB.Create(&task).Error)
	call := func(user, token int, host string, recover bool) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "https://"+host+"/v1/media-upscale/tasks/upscale-owned", nil)
		c.Set("id", user)
		common.SetContextKey(c, constant.ContextKeyTokenId, token)
		c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
		if recover {
			RecoverFalUpscaleTask(c)
		} else {
			GetFalUpscaleTask(c)
		}
		return w
	}
	for i := 0; i < 3; i++ {
		w := call(1, 2, "enterprise.beefapi.com", i%2 == 0)
		require.Equal(t, 200, w.Code)
		require.Contains(t, w.Body.String(), `"generation_status":"completed"`)
		require.NotContains(t, w.Body.String(), `"result_url"`)
		require.NotContains(t, w.Body.String(), "private-inference-key")
		require.NotContains(t, w.Body.String(), "original-paid-request")
		require.NotContains(t, w.Body.String(), "v3.fal.media")
	}
	require.Equal(t, 404, call(2, 2, "enterprise.beefapi.com", false).Code)
	require.Equal(t, 404, call(1, 3, "enterprise.beefapi.com", false).Code)
	require.Equal(t, 404, call(1, 2, "beefapi.com", false).Code)
	var after model.Task
	require.NoError(t, model.DB.First(&after, task.ID).Error)
	require.Equal(t, task.Quota, after.Quota)
	require.Equal(t, task.PrivateData.UpstreamTaskID, after.PrivateData.UpstreamTaskID)
}

type upscaleRedirectStore struct {
	*managedVideoProxyStore
	gets int
}

func (s *upscaleRedirectStore) Head(context.Context, string) (service.ObjectMeta, error) {
	return service.ObjectMeta{SizeBytes: 1024, ContentType: "video/mp4"}, nil
}
func (s *upscaleRedirectStore) Get(context.Context, string) (io.ReadCloser, service.ObjectMeta, error) {
	s.gets++
	return nil, service.ObjectMeta{}, fmt.Errorf("API media GET forbidden")
}

func TestFalUpscaleContentAndLegacyProxyOnlyRedirectSavedObjects(t *testing.T) {
	setupArtifactControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}, &model.VideoDelivery{}))
	store := &upscaleRedirectStore{managedVideoProxyStore: &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}}
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
	key, err := service.BuildOpaqueObjectKey(service.ObjectKindTransientVideo, bytes.Repeat([]byte{0x66}, 16))
	require.NoError(t, err)
	task := &model.Task{TaskID: "upscale-redirect", UserId: 1, Platform: constant.TaskPlatformFalUpscale, Action: "upscale_video", Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: ratio_setting.TopazProteus}, PrivateData: model.TaskPrivateData{TokenId: 2, WalletMarket: model.WalletMarketEnterprise, ResultObjectKey: key, VideoDeliveryState: "ready", ResultURL: "https://private-provider.invalid/result"}}
	require.NoError(t, model.DB.Create(task).Error)
	for _, legacy := range []bool{false, true} {
		for _, delivery := range []string{"", "?delivery=proxy", "?delivery=backup"} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "https://enterprise.beefapi.com/v1/media-upscale/tasks/upscale-redirect/content"+delivery, nil)
			c.Set("id", 1)
			common.SetContextKey(c, constant.ContextKeyTokenId, 2)
			c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
			if legacy {
				VideoProxy(c)
			} else {
				FalUpscaleContent(c)
			}
			require.Equal(t, 307, w.Code)
			require.Equal(t, "https://images.example.invalid/o/video-token", w.Header().Get("Location"))
			require.Less(t, w.Body.Len(), 512)
		}
	}
	require.Zero(t, store.gets)
	var count int64
	require.NoError(t, model.DB.Model(&model.VideoDelivery{}).Count(&count).Error)
	require.Zero(t, count, "GET cannot enqueue historical delivery")
	task.PrivateData.ResultObjectKey = ""
	task.PrivateData.VideoDeliveryState = ""
	require.NoError(t, task.Update())
	for _, legacy := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "https://enterprise.beefapi.com/v1/media-upscale/tasks/upscale-redirect/content?delivery=proxy", nil)
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyTokenId, 2)
		c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
		if legacy {
			VideoProxy(c)
		} else {
			FalUpscaleContent(c)
		}
		require.Equal(t, 409, w.Code)
		require.Contains(t, w.Body.String(), "upscale_delivery_pending")
	}
	require.NoError(t, model.DB.Model(&model.VideoDelivery{}).Count(&count).Error)
	require.Zero(t, count)
	require.Zero(t, store.gets)
}

func TestEstimateFalUpscaleAcceptsMetadataOnlyAndLegacyHybridPayload(t *testing.T) {
	settings := dto.ChannelSettings{
		FalUpscale: &dto.FalUpscaleSettings{
			USDCNY: 7.0,
			ReserveUSD: map[string]float64{
				ratio_setting.TopazStandard: 2.0,
				ratio_setting.TopazProteus:  10.0,
			},
		},
	}
	for _, tc := range []struct {
		name        string
		model       string
		body        string
		wantReserve float64
	}{
		{
			name:        "proteus metadata-only",
			model:       ratio_setting.TopazProteus,
			body:        `{"model":"topaz-proteus","upscale_factor":2,"H264_output":true,"width":1920,"height":1080,"duration_seconds":15}`,
			wantReserve: 16.80,
		},
		{
			name:        "proteus legacy hybrid payload",
			model:       ratio_setting.TopazProteus,
			body:        `{"model":"topaz-proteus","video_url":"https://media.example/clip.mp4","upscale_factor":2,"H264_output":true,"width":1920,"height":1080,"duration_seconds":15}`,
			wantReserve: 16.80,
		},
		{
			name:        "standard-v2 image metadata-only",
			model:       ratio_setting.TopazStandard,
			body:        `{"model":"topaz-standard-v2","upscale_factor":2,"output_format":"png","face_enhancement":false,"width":3840,"height":2160}`,
			wantReserve: 2.24,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media-upscale/estimate", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("token_site_scope", model.WalletMarketEnterprise)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.model)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeFal)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, settings)
			EstimateFalUpscale(c)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.False(t, gjson.Get(w.Body.String(), "generation_submitted").Bool())
			require.Equal(t, "CNY", gjson.Get(w.Body.String(), "currency").String())
			require.Equal(t, "fal_invoice_cny", gjson.Get(w.Body.String(), "billing_mode").String())
			require.InDelta(t, tc.wantReserve, gjson.Get(w.Body.String(), "reservation").Float(), 1e-6)
		})
	}
}
