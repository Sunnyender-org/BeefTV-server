package fal

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func selfHostedUpscaleContext(body, modelName, baseURL string, estimate bool) (*gin.Context, *relaycommon.RelayInfo) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/media-upscale/tasks", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("platform", string(constant.TaskPlatformFalUpscale))
	if estimate {
		taskcommon.SetEstimateOnly(c)
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: modelName,
		WalletMarket:    model.WalletMarketEnterprise,
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeFal,
			ChannelBaseUrl:    baseURL,
			ApiKey:            "selfhosted-token",
			UpstreamModelName: modelName,
		},
	}
	return c, info
}

func TestSelfHostedUpscaleRoutesBillingAndHostSafety(t *testing.T) {
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))

	t.Run("flashvsr-plus-beeftv fixed CNY tiers and 60s cap", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			body     string
			wantCost float64
			wantTier string
			wantErr  bool
		}{
			{
				name:     "768p 5s 1.4x -> 1080p tier",
				body:     `{"model":"flashvsr-plus-beeftv","width":1344,"height":768,"duration_seconds":5,"upscale_factor":1.4}`,
				wantCost: 0.25,
				wantTier: "1080p",
			},
			{
				name:     "720p 10s 2x -> 2k tier",
				body:     `{"model":"flashvsr-plus-beeftv","width":1280,"height":720,"duration_seconds":10,"upscale_factor":2}`,
				wantCost: 0.80,
				wantTier: "2k",
			},
			{
				name:     "768p 10s 2x -> 4k tier (1536 short edge)",
				body:     `{"model":"flashvsr-plus-beeftv","width":1344,"height":768,"duration_seconds":10,"upscale_factor":2}`,
				wantCost: 1.50,
				wantTier: "4k",
			},
			{
				name:    "rejects video longer than 60s",
				body:    `{"model":"flashvsr-plus-beeftv","width":1280,"height":720,"duration_seconds":60.5,"upscale_factor":1.5}`,
				wantErr: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, info := selfHostedUpscaleContext(tc.body, ratio_setting.FlashVSRPlusBeefTV, "https://h3-gateway.example.test", true)
				a := &UpscaleAdaptor{}
				a.Init(info)
				taskErr := a.ValidateRequestAndSetAction(c, info)
				if tc.wantErr {
					require.NotNil(t, taskErr)
					return
				}
				require.Nil(t, taskErr)
				require.Equal(t, "upscale_video", info.Action)
				billing := a.EstimateBilling(c, info)
				require.InDelta(t, tc.wantCost, billing["billable_units"], 1e-9)
				rawMeta, exists := c.Get("video_second_billing")
				require.True(t, exists)
				meta := rawMeta.(map[string]any)
				require.Equal(t, "selfhosted_fixed_cny", meta["billing_mode"])
				require.Equal(t, tc.wantTier, meta["tier"])
				uri, err := a.BuildRequestURL(info)
				require.NoError(t, err)
				require.Equal(t, "https://h3-gateway.example.test/openimaginglab/flashvsr-plus", uri)
			})
		}
	})

	t.Run("seedvr2-beeftv fixed per-image pricing and parameter checks", func(t *testing.T) {
		c, info := selfHostedUpscaleContext(`{"model":"seedvr2-beeftv","width":1024,"height":1024,"upscale_factor":2,"output_format":"png"}`, ratio_setting.SeedVR2BeefTV, "https://h3-gateway.example.test", true)
		a := &UpscaleAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, "upscale_image", info.Action)
		require.InDelta(t, 0.08, a.EstimateBilling(c, info)["billable_units"], 1e-9)
		uri, err := a.BuildRequestURL(info)
		require.NoError(t, err)
		require.Equal(t, "https://h3-gateway.example.test/bytedance/seedvr2", uri)

		// Pricebook FixedCNY override takes precedence without code changes.
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"seedvr2-beeftv":{"fixed_cny":0.06}}`))
		t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`)) })
		c2, info2 := selfHostedUpscaleContext(`{"model":"seedvr2-beeftv","width":1024,"height":1024,"upscale_factor":2}`, ratio_setting.SeedVR2BeefTV, "https://h3-gateway.example.test", true)
		a2 := &UpscaleAdaptor{}
		a2.Init(info2)
		require.Nil(t, a2.ValidateRequestAndSetAction(c2, info2))
		require.InDelta(t, 0.06, a2.EstimateBilling(c2, info2)["billable_units"], 1e-9)

		// Reject unsupported Topaz-only options.
		for _, bad := range []string{
			`{"model":"seedvr2-beeftv","width":1024,"height":1024,"face_enhancement":true}`,
			`{"model":"seedvr2-beeftv","width":1024,"height":1024,"enhancement_strength":"low"}`,
		} {
			cb, ib := selfHostedUpscaleContext(bad, ratio_setting.SeedVR2BeefTV, "https://h3-gateway.example.test", true)
			ab := &UpscaleAdaptor{}
			ab.Init(ib)
			require.NotNil(t, ab.ValidateRequestAndSetAction(cb, ib), bad)
		}
	})

	t.Run("refuses official, empty, and malformed hosts for submit, poll, and cancel", func(t *testing.T) {
		for _, spec := range ratio_setting.SelfHostedUpscaleModels() {
			for _, badBase := range []string{"", "   ", "queue.fal.run", "https://queue.fal.run", "https://queue.fal.run..", "https://fal.run", "https://api.fal.ai"} {
				body := `{"model":"` + spec.ID + `","width":1280,"height":720,"duration_seconds":5,"upscale_factor":1.5}`
				if spec.MediaType == "image" {
					body = `{"model":"` + spec.ID + `","width":1024,"height":1024,"upscale_factor":2}`
				}
				c, info := selfHostedUpscaleContext(body, spec.ID, badBase, true)
				a := &UpscaleAdaptor{}
				a.Init(info)
				taskErr := a.ValidateRequestAndSetAction(c, info)
				require.NotNil(t, taskErr, spec.ID, badBase)
				require.Equal(t, "invalid_channel_route", taskErr.Code)
				_, err := a.BuildRequestURL(info)
				require.Error(t, err)
				_, err = a.FetchTaskWithContext(context.Background(), badBase, "k", map[string]any{"task_id": "up_123", "model": spec.ID}, "")
				require.Error(t, err)
				err = CancelUpscale(context.Background(), badBase, "k", "up_123", "", spec.ID)
				require.Error(t, err)
				_, err = helper.ModelPriceHelperPerCall(c, info)
				require.Error(t, err)
			}
		}
		require.Error(t, CancelUpscale(context.Background(), "https://h3-gateway.example.test", "k", "up_123", "", ""))
		require.Error(t, CancelUpscale(context.Background(), "https://h3-gateway.example.test", "k", "up_123", "", "unknown-model"))
	})

	t.Run("ModelPriceHelperPerCall succeeds without Topaz USD reservation settings", func(t *testing.T) {
		for _, spec := range ratio_setting.SelfHostedUpscaleModels() {
			body := `{"model":"` + spec.ID + `","video_url":"https://media.example.test/in.mp4","upscale_factor":2}`
			if spec.MediaType == "image" {
				body = `{"model":"` + spec.ID + `","image_url":"https://media.example.test/in.png","upscale_factor":2}`
			}
			c, info := selfHostedUpscaleContext(body, spec.ID, "https://h3-gateway.example.test", false)
			priceData, err := helper.ModelPriceHelperPerCall(c, info)
			require.NoError(t, err, spec.ID)
			require.True(t, priceData.UsePrice)
			require.Equal(t, common.QuotaFromFloat(common.QuotaPerUnit), priceData.Quota)
			require.Equal(t, "CNY", c.GetString("billing_currency"))
			require.Equal(t, "selfhosted_upscale_cny", c.GetString("pricebook_id"))
		}
	})

	t.Run("flat-priced seedvr2-beeftv skips probe on estimate only and rejects loopback on real submit", func(t *testing.T) {
		cEst, infoEst := selfHostedUpscaleContext(`{"model":"seedvr2-beeftv","image_url":"https://unreachable-probe.invalid/photo.png","upscale_factor":2}`, ratio_setting.SeedVR2BeefTV, "https://h3-gateway.example.test", true)
		aEst := &UpscaleAdaptor{}
		aEst.Init(infoEst)
		require.Nil(t, aEst.ValidateRequestAndSetAction(cEst, infoEst))
		require.InDelta(t, 0.08, aEst.EstimateBilling(cEst, infoEst)["billable_units"], 1e-9)

		cReal, infoReal := selfHostedUpscaleContext(`{"model":"seedvr2-beeftv","image_url":"https://127.0.0.1/photo.png","upscale_factor":2}`, ratio_setting.SeedVR2BeefTV, "https://h3-gateway.example.test", false)
		aReal := &UpscaleAdaptor{}
		aReal.Init(infoReal)
		taskErr := aReal.ValidateRequestAndSetAction(cReal, infoReal)
		require.NotNil(t, taskErr)
		require.Equal(t, "invalid_upscale_source", taskErr.Code)
	})

	t.Run("upstream ERROR and COMPLETED-with-error sanitize internal host details", func(t *testing.T) {
		service.InitHttpClient()
		for _, tc := range []struct {
			name       string
			statusBody string
			resultBody string
			wantHits   int
		}{
			{
				name:       "gateway ERROR status",
				statusBody: `{"request_id":"up_err1","status":"ERROR","error":"worker 198.51.100.7:18080 failed at /app/flashvsr_worker.py: video duration exceeded 60s"}`,
				wantHits:   1,
			},
			{
				name:       "COMPLETED status with inline error skips result fetch",
				statusBody: `{"request_id":"up_err1","status":"COMPLETED","error":"upstream https://198.51.100.7/internal rejected input"}`,
				wantHits:   1,
			},
			{
				name:       "COMPLETED result body error",
				statusBody: `{"request_id":"up_err1","status":"COMPLETED"}`,
				resultBody: `{"error":"CUDA OOM on 10.0.0.5:18080"}`,
				wantHits:   2,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				hits := 0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits++
					if strings.HasSuffix(r.URL.Path, "/status") {
						io.WriteString(w, tc.statusBody)
						return
					}
					io.WriteString(w, tc.resultBody)
				}))
				defer srv.Close()
				resp, err := (&UpscaleAdaptor{}).FetchTaskWithContext(context.Background(), srv.URL, "k", map[string]any{"task_id": "up_err1", "model": ratio_setting.FlashVSRPlusBeefTV}, "")
				require.NoError(t, err)
				data, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				resp.Body.Close()
				require.Equal(t, tc.wantHits, hits)
				parsed, err := (&UpscaleAdaptor{}).ParseTaskResult(data)
				require.NoError(t, err)
				require.Equal(t, model.TaskStatusFailure, parsed.Status)
				require.NotContains(t, parsed.Reason, "198.51.100.7")
				require.NotContains(t, parsed.Reason, "10.0.0.5")
				require.NotContains(t, parsed.Reason, "18080")
				require.NotContains(t, parsed.Reason, "/app/")
				require.NotContains(t, parsed.Reason, "https://")
			})
		}
	})

	t.Run("VideoOnlyTaskRoute classifies self-hosted upscale models", func(t *testing.T) {
		for _, spec := range ratio_setting.SelfHostedUpscaleModels() {
			route, ok := common.VideoOnlyTaskRoute(spec.ID)
			require.True(t, ok, spec.ID)
			require.Equal(t, "/v1/media-upscale/tasks", route)
		}
	})

	t.Run("Topaz reservation helpers reject self-hosted models", func(t *testing.T) {
		for _, spec := range ratio_setting.SelfHostedUpscaleModels() {
			_, err := ratio_setting.FalUpscaleReservation(spec.ID, 7.2, 1.0)
			require.Error(t, err, spec.ID)
		}
	})

	t.Run("polling and cancellation use self-hosted poll root", func(t *testing.T) {
		service.InitHttpClient()
		for _, spec := range ratio_setting.SelfHostedUpscaleModels() {
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				switch {
				case strings.HasSuffix(r.URL.Path, "/status"):
					io.WriteString(w, `{"request_id":"up_abc","status":"COMPLETED"}`)
				case strings.HasSuffix(r.URL.Path, "/cancel"):
					io.WriteString(w, `{"request_id":"up_abc","status":"CANCELLATION_REQUESTED","success":true}`)
				default:
					if spec.MediaType == "image" {
						io.WriteString(w, `{"image":{"url":"https://media.example.test/seedvr2/out.png","content_type":"image/png"}}`)
					} else {
						io.WriteString(w, `{"video":{"url":"https://media.example.test/flashvsr/out.mp4","content_type":"video/mp4"}}`)
					}
				}
			}))
			resp, err := (&UpscaleAdaptor{}).FetchTaskWithContext(context.Background(), srv.URL, "k", map[string]any{"task_id": "up_abc", "model": spec.ID}, "")
			require.NoError(t, err)
			data, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			resp.Body.Close()
			parsed, err := (&UpscaleAdaptor{}).ParseTaskResult(data)
			require.NoError(t, err)
			require.Equal(t, model.TaskStatusSuccess, parsed.Status)
			require.NotEmpty(t, parsed.Url)

			require.NoError(t, CancelUpscale(context.Background(), srv.URL, "k", "up_abc", "", spec.ID))
			srv.Close()
			root := "/" + spec.EffectivePollRoot() + "up_abc"
			require.Equal(t, []string{
				"GET " + root + "/status",
				"GET " + root,
				"PUT " + root + "/cancel",
			}, paths)
		}
	})

	// Sanity check ManagedUpscaleCapability alignment for self-hosted models.
	for _, spec := range ratio_setting.SelfHostedUpscaleModels() {
		cap := service.ManagedUpscaleCapability(spec)
		raw, err := common.Marshal(cap)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"upscale_factor"`)
		if spec.MediaType == "image" {
			require.Contains(t, cap.Options, "face_enhancement")
			require.Equal(t, []any{false}, cap.Controls["face_enhancement"].Enum)
			require.Equal(t, false, cap.Controls["face_enhancement"].Default)
			require.Equal(t, []string{"image"}, cap.ReferenceKinds)
		} else {
			require.Equal(t, []string{"video"}, cap.ReferenceKinds)
		}
	}

	t.Run("FlashVSR+ estimate reports actual 60s limit for both 120s and 400s videos", func(t *testing.T) {
		for _, seconds := range []int{120, 400} {
			body := fmt.Sprintf(`{"model":"flashvsr-plus-beeftv","width":1280,"height":720,"duration_seconds":%d,"upscale_factor":2}`, seconds)
			c, info := selfHostedUpscaleContext(body, ratio_setting.FlashVSRPlusBeefTV, "https://h3-gateway.example.test", true)
			a := &UpscaleAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr, "duration=%d", seconds)
			require.Equal(t, "invalid_upscale_parameters", taskErr.Code)
			require.Contains(t, taskErr.Message, fmt.Sprintf("%d 秒", seconds))
			require.Contains(t, taskErr.Message, "60 秒")
			require.Contains(t, taskErr.Message, "1 分钟")
		}
	})

	t.Run("FlashVSR+ non-estimate video_url submit passes 60s limit to source inspection", func(t *testing.T) {
		prevInspect := inspectUpscaleSourceFunc
		t.Cleanup(func() { inspectUpscaleSourceFunc = prevInspect })
		var seenLimit float64
		inspectUpscaleSourceFunc = func(_ context.Context, _, _ string, maxVideoSeconds float64) (service.UpscaleSourceMeta, error) {
			seenLimit = maxVideoSeconds
			return service.UpscaleSourceMeta{}, fmt.Errorf("视频时长为 400 秒，超过当前模型上限（最长 %s），请裁剪视频或切换支持更长时长的模型", service.FormatMediaDurationLimitZh(maxVideoSeconds))
		}
		c, info := selfHostedUpscaleContext(`{"model":"flashvsr-plus-beeftv","video_url":"https://media.example.test/long.mp4","upscale_factor":2}`, ratio_setting.FlashVSRPlusBeefTV, "https://h3-gateway.example.test", false)
		a := &UpscaleAdaptor{}
		a.Init(info)
		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr)
		require.Equal(t, 60.0, seenLimit)
		require.Equal(t, "invalid_upscale_source", taskErr.Code)
		require.Contains(t, taskErr.Message, "1 分钟 / 60 秒")
		require.NotContains(t, taskErr.Message, "300 秒")
	})
}
