package fal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestFalUpscaleFourNativePayloadsAndFrozenRoutes(t *testing.T) {
	for _, spec := range ratio_setting.FalUpscaleModels() {
		t.Run(spec.ID, func(t *testing.T) {
			field := spec.MediaType + "_url"
			c, info := requestContext(`{"model":"` + spec.ID + `","` + field + `":"https://media.example/input","clientOperationId":"one-operation"}`)
			p, err := buildUpscaleRequest(c, spec.ID)
			require.NoError(t, err)
			info.OriginModelName, info.UpstreamModelName = spec.ID, spec.ID
			a := &UpscaleAdaptor{plan: p}
			a.Init(info)
			path, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, "https://queue.fal.run/"+spec.Endpoint, path)
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			data, err := io.ReadAll(reader)
			require.NoError(t, err)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(data, &payload))
			require.Equal(t, spec.ProviderModel, payload["model"])
			require.Equal(t, 2.0, payload["upscale_factor"])
			require.NotContains(t, payload, "clientOperationId")
			require.NotContains(t, payload, "target_fps")
			if spec.MediaType == "image" {
				require.Equal(t, false, payload["face_enhancement"])
				require.Equal(t, "png", payload["output_format"])
			} else {
				require.Equal(t, true, payload["H264_output"])
			}
			if spec.ID == ratio_setting.TopazWonder {
				require.Equal(t, "low", payload["enhancement_strength"])
			}
			// Deferred dispatch reconstructs an adapter without the original plan.
			fresh := &UpscaleAdaptor{}
			fresh.Init(info)
			frozenPath, err := fresh.BuildRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, path, frozenPath)
		})
	}
}

func TestFalUpscaleRejectsAmbiguousUnsafeAndUnsupportedFields(t *testing.T) {
	for _, extra := range []string{`,"upscale_factor":0`, `,"upscale_factor":4.1`, `,"upscale_factor":"2"`, `,"image_url":"http://media.example/a.png"`, `,"image_url":"https://user:pass@media.example/a.png"`, `,"video_url":"https://media.example/a.mp4"`, `,"target_fps":30`, `,"n":2`, `,"output_format":"webp"`, `,"face_enhancement":"false"`, `,"enhancement_strength":"high"`, `,"metadata":{"model":"Wonder 3.5"}`} {
		c, _ := requestContext(`{"image_url":"https://media.example/a.png"` + extra + `}`)
		_, err := buildUpscaleRequest(c, ratio_setting.TopazStandard)
		require.Error(t, err, extra)
	}
	for _, extra := range []string{`,"H264_output":false`, `,"face_enhancement":false`, `,"output_format":"png"`, `,"target_fps":60`} {
		c, _ := requestContext(`{"video_url":"https://media.example/a.mp4"` + extra + `}`)
		_, err := buildUpscaleRequest(c, ratio_setting.TopazProteus)
		require.Error(t, err, extra)
	}
}

func TestFalUpscaleMissingBillingPermissionDoesNotBlockSourceValidation(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	calls := 0
	client.Transport = falResponseTransport(func(*http.Request) (*http.Response, error) { calls++; return nil, io.ErrUnexpectedEOF })
	t.Setenv("FAL_BILLING_KEY_DIR", t.TempDir())
	t.Setenv("FAL_BILLING_KEY_445", "")
	c, info := requestContext(`{"image_url":"https://127.0.0.1/a.png"}`)
	c.Set("platform", string(constant.TaskPlatformFalUpscale))
	info.OriginModelName, info.UpstreamModelName = ratio_setting.TopazStandard, ratio_setting.TopazStandard
	info.WalletMarket = model.WalletMarketEnterprise
	info.ChannelId = 445
	info.ChannelSetting.FalUpscale = &dto.FalUpscaleSettings{USDCNY: 7, ReserveUSD: map[string]float64{ratio_setting.TopazStandard: 1}}
	a := &UpscaleAdaptor{}
	a.Init(info)
	err := a.ValidateRequestAndSetAction(c, info)
	require.NotNil(t, err)
	require.Equal(t, "invalid_upscale_source", err.Code)
	require.Zero(t, calls)

	// When the source media probe itself times out (rather than being a blocked/invalid URL),
	// ValidateRequestAndSetAction must return 503 upscale_unavailable instead of 400 invalid_upscale_source.
	expiredCtx, cancel := context.WithCancel(c.Request.Context())
	cancel()
	cTimeout, infoTimeout := requestContext(`{"video_url":"https://example.com/clip.mp4"}`)
	cTimeout.Request = cTimeout.Request.WithContext(expiredCtx)
	cTimeout.Set("platform", string(constant.TaskPlatformFalUpscale))
	infoTimeout.OriginModelName, infoTimeout.UpstreamModelName = ratio_setting.TopazProteus, ratio_setting.TopazProteus
	infoTimeout.WalletMarket = model.WalletMarketEnterprise
	infoTimeout.ChannelId = 445
	infoTimeout.ChannelSetting.FalUpscale = &dto.FalUpscaleSettings{USDCNY: 7, ReserveUSD: map[string]float64{ratio_setting.TopazProteus: 5}}
	aTimeout := &UpscaleAdaptor{}
	aTimeout.Init(infoTimeout)
	errTimeout := aTimeout.ValidateRequestAndSetAction(cTimeout, infoTimeout)
	require.NotNil(t, errTimeout)
	require.Equal(t, http.StatusServiceUnavailable, errTimeout.StatusCode)
	require.Equal(t, "upscale_unavailable", errTimeout.Code)
}

func TestFalUpscaleEstimateFreezesDoubleSupplierCost(t *testing.T) {
	for _, spec := range ratio_setting.FalUpscaleModels() {
		t.Run(spec.ID, func(t *testing.T) {
			c, info := requestContext(`{}`)
			cost, err := ratio_setting.FalUpscaleReservation(spec.ID, 7, 1)
			require.NoError(t, err)
			a := &UpscaleAdaptor{plan: &upscalePlan{spec: spec, fx: 7, reserveUSD: 1, cost: cost}}
			a.EstimateBilling(c, info)
			snapshot := c.MustGet("video_second_billing").(map[string]any)
			require.Equal(t, 2.0, snapshot["markup"])
			require.Equal(t, 7.0, snapshot["usd_cny"])
			require.Equal(t, 1.0, snapshot["reserve_usd"])
			require.Equal(t, 14.0, cost)
		})
	}
}

func TestFalUpscaleAccepted202AndSanitizedReceipt(t *testing.T) {
	for _, status := range []int{200, 202} {
		c, info := requestContext(`{}`)
		info.PublicTaskID = "task-receipt-only"
		info.OriginModelName = ratio_setting.TopazStandard
		id, data, err := (&UpscaleAdaptor{}).DoResponse(c, &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"request_id":"known-original-id"}`))}, info)
		require.Nil(t, err)
		require.Equal(t, "known-original-id", id)
		require.Contains(t, string(data), `"status":"IN_QUEUE"`)
	}
	c, info := requestContext(`{}`)
	info.PublicTaskID = "task-local"
	info.OriginModelName = ratio_setting.TopazStandard
	a := &UpscaleAdaptor{}
	id, data, err := a.DoResponse(c, &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(`{"request_id":"original-id","status":"IN_QUEUE","status_url":"https://untrusted.example/secret"}`))}, info)
	require.Nil(t, err)
	require.Equal(t, "original-id", id)
	require.NotContains(t, string(data), "untrusted")
}

func TestFalUpscaleOriginalTaskDeliveryAndCancelNeverSubmitOrReadInvoice(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	t.Setenv("FAL_BILLING_KEY_445", "billing-fixture")
	for _, spec := range ratio_setting.FalUpscaleModels() {
		t.Run(spec.ID, func(t *testing.T) {
			state := "IN_PROGRESS"
			var calls []string
			client.Transport = falResponseTransport(func(req *http.Request) (*http.Response, error) {
				calls = append(calls, req.Method+" "+req.URL.Path)
				require.NotEqual(t, http.MethodPost, req.Method)
				status := 200
				payload := ""
				switch req.URL.Path {
				case "/topaz/upscale/requests/original-id/status":
					status = 202
					payload = `{"request_id":"original-id","status":"` + state + `"}`
				case "/topaz/upscale/requests/original-id":
					payload = `{"` + spec.MediaType + `":{"url":"https://v3.fal.media/result","content_type":"` + map[string]string{"image": "image/png", "video": "video/mp4"}[spec.MediaType] + `"}}`
				case "/topaz/upscale/requests/original-id/cancel":
					require.Equal(t, http.MethodPut, req.Method)
					status = 202
					payload = `{"status":"CANCELLATION_REQUESTED"}`
				default:
					t.Fatalf("unexpected route %s", req.URL.String())
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}, nil
			})
			a := &UpscaleAdaptor{}
			body := map[string]any{"model": spec.ID, "task_id": "original-id", "channel_id": 445, "submit_time": time.Now().Unix(), "fal_billing": map[string]any{"billing_mode": "fal_invoice"}}
			resp, err := a.FetchTaskWithContext(context.Background(), "https://queue.fal.run", "inference-fixture", body, "")
			require.NoError(t, err)
			data, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			result, err := a.ParseTaskResult(data)
			require.NoError(t, err)
			require.Equal(t, string(model.TaskStatusInProgress), result.Status)
			state = "COMPLETED"
			resp, err = a.FetchTaskWithContext(context.Background(), "https://queue.fal.run", "inference-fixture", body, "")
			require.NoError(t, err)
			data, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
			result, err = a.ParseTaskResult(data)
			require.NoError(t, err)
			require.Equal(t, string(model.TaskStatusSuccess), result.Status)
			require.Nil(t, result.SupplierInvoiceNanoUSD)
			require.NoError(t, CancelUpscale(context.Background(), "https://queue.fal.run", "inference-fixture", "original-id", ""))
			require.NotEmpty(t, calls)
		})
	}
}

func TestFalUpscaleUnknownAndWrongIdentityStayPending(t *testing.T) {
	cancelling, err := (&UpscaleAdaptor{}).ParseTaskResult([]byte(`{"request_id":"original-id","status":"CANCELLATION_REQUESTED"}`))
	require.NoError(t, err)
	require.Equal(t, string(model.TaskStatusInProgress), cancelling.Status)
	for _, payload := range []string{`{"request_id":"original-id","status":"UNKNOWN"}`, `{"request_id":"original-id","status":"COMPLETED"}`, `{"request_id":"original-id","status":"COMPLETED","invoice_nano_usd":0,"image":{"url":"http://private/a.png"}}`} {
		_, err := (&UpscaleAdaptor{}).ParseTaskResult([]byte(payload))
		require.Error(t, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"request_id":"other-id","status":"IN_QUEUE"}`)
	}))
	defer server.Close()
	service.InitHttpClient()
	_, err = (&UpscaleAdaptor{}).FetchTask(server.URL, "fixture", map[string]any{"model": ratio_setting.TopazStandard, "task_id": "original-id"}, "")
	require.ErrorContains(t, err, "identity mismatch")
}

func TestFalUpscaleDeliveryIgnoresUntrustedInvoiceFields(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	t.Setenv("FAL_BILLING_KEY_DIR", t.TempDir())
	t.Setenv("FAL_BILLING_KEY_445", "")
	for _, spec := range ratio_setting.FalUpscaleModels() {
		t.Run(spec.ID, func(t *testing.T) {
			invoiceCalls := 0
			client.Transport = falResponseTransport(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, http.MethodGet, req.Method)
				require.Equal(t, "Key original-inference-key", req.Header.Get("Authorization"))
				code, payload := 200, ""
				switch req.URL.Path {
				case "/topaz/upscale/requests/original-id/status":
					payload = `{"request_id":"original-id","status":"COMPLETED","invoice_nano_usd":999999999}`
				case "/topaz/upscale/requests/original-id":
					payload = `{"` + spec.MediaType + `":{"url":"https://v3.fal.media/result"}}`
				case "/v1/models/billing-events":
					invoiceCalls++
					require.Equal(t, "original-id", req.URL.Query().Get("request_id"))
					code = 403
				default:
					t.Fatalf("unexpected request %s", req.URL.Path)
				}
				return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}, nil
			})
			a := &UpscaleAdaptor{}
			query := map[string]any{"model": spec.ID, "task_id": "original-id", "channel_id": 445, "fal_billing": map[string]any{"billing_mode": "fal_invoice"}}
			response, err := a.FetchTaskWithContext(context.Background(), "https://queue.fal.run", "original-inference-key", query, "")
			require.NoError(t, err)
			data, err := io.ReadAll(response.Body)
			response.Body.Close()
			require.NoError(t, err)
			result, err := a.ParseTaskResult(data)
			require.NoError(t, err)
			require.Equal(t, "original-id", result.TaskID)
			require.Equal(t, string(model.TaskStatusSuccess), result.Status)
			require.Nil(t, result.SupplierInvoiceNanoUSD)
			require.Zero(t, invoiceCalls)
		})
	}
}

func TestFalUpscaleEstimateMetadataOnlyAndLegacyHybridPayload(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	httpCalls := 0
	client.Transport = falResponseTransport(func(*http.Request) (*http.Response, error) {
		httpCalls++
		return nil, io.ErrUnexpectedEOF
	})

	falSettings := &dto.FalUpscaleSettings{
		USDCNY: 7.0,
		ReserveUSD: map[string]float64{
			ratio_setting.TopazStandard:  2.0,
			ratio_setting.TopazWonder:    2.0,
			ratio_setting.TopazProteus:   10.0,
			ratio_setting.TopazStarlight: 20.0,
		},
	}

	cases := []struct {
		name        string
		model       string
		body        string
		wantReserve float64
	}{
		{"image standard metadata-only", ratio_setting.TopazStandard, `{"model":"topaz-standard-v2","upscale_factor":2,"output_format":"png","face_enhancement":false,"width":3840,"height":2160}`, 2.24},
		{"image standard 33.28MP within 32MiB pixel limit", ratio_setting.TopazStandard, `{"model":"topaz-standard-v2","upscale_factor":1,"width":6400,"height":5200}`, 2.24},
		{"image wonder <=8MP single block", ratio_setting.TopazWonder, `{"model":"topaz-wonder-3.5","upscale_factor":2,"width":1280,"height":720}`, 1.12},
		{"image wonder metadata-only 8.29MP two 8MP blocks", ratio_setting.TopazWonder, `{"model":"topaz-wonder-3.5","upscale_factor":2,"width":1920,"height":1080}`, 2.24},
		{"video proteus metadata-only", ratio_setting.TopazProteus, `{"model":"topaz-proteus","upscale_factor":2,"H264_output":true,"width":1920,"height":1080,"duration_seconds":15}`, 16.80},
		{"video proteus legacy hybrid payload", ratio_setting.TopazProteus, `{"model":"topaz-proteus","video_url":"https://media.example/clip.mp4","upscale_factor":2,"H264_output":true,"width":1920,"height":1080,"duration_seconds":15}`, 16.80},
		{"video starlight 60fps doubles unit pricing", ratio_setting.TopazStarlight, `{"model":"topaz-starlight-fast-2","upscale_factor":2,"H264_output":true,"width":1920,"height":1080,"duration_seconds":10,"frame_rate":60}`, 36.40},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, info := requestContext(tc.body)
			c.Set("platform", string(constant.TaskPlatformFalUpscale))
			taskcommon.SetEstimateOnly(c)
			info.OriginModelName, info.UpstreamModelName = tc.model, tc.model
			info.WalletMarket = model.WalletMarketEnterprise
			info.ChannelSetting.FalUpscale = falSettings
			a := &UpscaleAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.Nil(t, taskErr)
			billing := a.EstimateBilling(c, info)
			require.InDelta(t, tc.wantReserve, billing["billable_units"], 1e-6)
			if !strings.Contains(tc.body, "_url") {
				_, bodyErr := a.BuildRequestBody(c, info)
				require.Error(t, bodyErr)
			}
		})
	}
	require.Zero(t, httpCalls, "metadata-based estimates must not fetch source media")

	for _, tc := range []struct {
		name  string
		model string
		body  string
	}{
		{"image partial width falls back to probe", ratio_setting.TopazStandard, `{"model":"topaz-standard-v2","image_url":"https://127.0.0.1/a.png","width":1920}`},
		{"video zero duration falls back to probe", ratio_setting.TopazProteus, `{"model":"topaz-proteus","video_url":"https://127.0.0.1/clip.mp4","width":1920,"height":1080,"duration_seconds":0}`},
		{"video negative frame rate falls back to probe", ratio_setting.TopazProteus, `{"model":"topaz-proteus","video_url":"https://127.0.0.1/clip.mp4","width":1920,"height":1080,"duration_seconds":10,"frame_rate":-1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := requestContext(tc.body)
			c.Set("platform", string(constant.TaskPlatformFalUpscale))
			taskcommon.SetEstimateOnly(c)
			info.OriginModelName, info.UpstreamModelName = tc.model, tc.model
			info.WalletMarket = model.WalletMarketEnterprise
			info.ChannelSetting.FalUpscale = falSettings
			p, err := buildUpscaleRequestWithMode(c, tc.model, true)
			require.NoError(t, err)
			require.Nil(t, p.estimateMeta)
			a := &UpscaleAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr)
			require.Equal(t, "invalid_upscale_source", taskErr.Code)
		})
	}

	for _, tc := range []struct {
		model string
		body  string
	}{
		{ratio_setting.TopazStandard, `{"model":"topaz-standard-v2","width":0,"height":1080}`},
		{ratio_setting.TopazStandard, `{"model":"topaz-standard-v2","width":8000,"height":5000}`},
		{ratio_setting.TopazStandard, `{"model":"topaz-standard-v2","width":1920}`},
		{ratio_setting.TopazStandard, `{"model":"topaz-standard-v2","width":1920,"height":1080,"duration_seconds":10}`},
		{ratio_setting.TopazProteus, `{"model":"topaz-proteus","width":1920,"height":1080,"duration_seconds":301}`},
		{ratio_setting.TopazProteus, `{"model":"topaz-proteus","width":1920,"height":1080,"duration_seconds":10,"frame_rate":0}`},
		{ratio_setting.TopazProteus, `{"model":"topaz-proteus","width":1920,"height":1080}`},
		{ratio_setting.TopazProteus, `{"model":"topaz-proteus","width":"bad","height":1080,"duration_seconds":10}`},
	} {
		c, _ := requestContext(tc.body)
		_, err := buildUpscaleRequestWithMode(c, tc.model, true)
		require.Error(t, err, tc.body)
	}

	for _, body := range []string{
		`{"model":"topaz-proteus","video_url":"https://media.example/a.mp4","width":1920,"height":1080,"duration_seconds":10}`,
		`{"model":"topaz-proteus","width":1920,"height":1080,"duration_seconds":10}`,
		`{"model":"topaz-standard-v2","image_url":"https://media.example/a.png","width":1920,"height":1080}`,
		`{"model":"topaz-standard-v2","width":1920,"height":1080}`,
	} {
		modelName := ratio_setting.TopazProteus
		if strings.Contains(body, "topaz-standard-v2") {
			modelName = ratio_setting.TopazStandard
		}
		c, _ := requestContext(body)
		_, err := buildUpscaleRequest(c, modelName)
		require.Error(t, err, body)
	}
}

func TestFalUpscaleMediaTasksSmartPreflightRouting(t *testing.T) {
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid/validate")
	t.Setenv("REFERENCE_VALIDATOR_COS_HOST", "owned-1234567890.cos.ap-guangzhou.myqcloud.com")

	cosImgKey, err := service.BuildCOSObjectKey(service.ObjectKindTransientImage, bytes.Repeat([]byte{0x12}, 16))
	require.NoError(t, err)
	cosVidKey, err := service.BuildCOSObjectKey(service.ObjectKindTransientVideo, bytes.Repeat([]byte{0x34}, 16))
	require.NoError(t, err)
	sigQuery := "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=synthetic&X-Amz-Expires=3600"
	managedImgURL := "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/" + cosImgKey + sigQuery
	managedVidURL := "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/" + cosVidKey + sigQuery
	externalImgURL := "https://cdn.example.com/photos/portrait.png"
	externalVidURL := "https://cdn.example.com/videos/clip.mp4"
	generatedDeliveryVidURL := "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/" + common.COSPrimaryVideoPrefix + strings.Repeat("b", 32) + sigQuery

	falSettings := &dto.FalUpscaleSettings{
		USDCNY: 7.0,
		ReserveUSD: map[string]float64{
			ratio_setting.TopazStandard: 2.0,
			ratio_setting.TopazProteus:  10.0,
		},
	}

	cases := []struct {
		name        string
		model       string
		refKind     string
		sourceURL   string
		selfHosted  bool
		wantManaged bool
	}{
		{"seedvr2 public HTTPS image uses fal preflight", ratio_setting.SeedVR2BeefTV, "image", externalImgURL, true, false},
		{"flashvsr public HTTPS video uses fal preflight", ratio_setting.FlashVSRPlusBeefTV, "video", externalVidURL, true, false},
		{"flashvsr generated delivery COS video uses fal preflight", ratio_setting.FlashVSRPlusBeefTV, "video", generatedDeliveryVidURL, true, false},
		{"topaz image public HTTPS URL uses fal preflight", ratio_setting.TopazStandard, "image", externalImgURL, false, false},
		{"topaz video public HTTPS URL uses fal preflight", ratio_setting.TopazProteus, "video", externalVidURL, false, false},
		{"seedvr2 managed COS transient image stays on validator", ratio_setting.SeedVR2BeefTV, "image", managedImgURL, true, true},
		{"flashvsr managed COS transient video stays on validator", ratio_setting.FlashVSRPlusBeefTV, "video", managedVidURL, true, true},
		{"topaz image managed COS transient stays on validator", ratio_setting.TopazStandard, "image", managedImgURL, false, true},
		{"topaz video managed COS transient stays on validator", ratio_setting.TopazProteus, "video", managedVidURL, false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prevInspect := inspectUpscaleSourceFunc
			t.Cleanup(func() { inspectUpscaleSourceFunc = prevInspect })
			inspectCalls := 0
			var seenManaged bool
			inspectUpscaleSourceFunc = func(_ context.Context, imgURL, vidURL string, _ float64) (service.UpscaleSourceMeta, error) {
				inspectCalls++
				seenManaged = service.CanInspectManagedUpscaleSource(imgURL, vidURL)
				if vidURL != "" {
					return service.UpscaleSourceMeta{Width: 1280, Height: 720, DurationSeconds: 5, FrameRate: 24, Mime: "video/mp4"}, nil
				}
				return service.UpscaleSourceMeta{Width: 1024, Height: 1024, Mime: "image/png"}, nil
			}

			envelope := `{"task_ref":"upscale-routing-test","media_type":"upscale","model":"` + tc.model + `","operation":"upscale","input":{"references":[{"kind":"` + tc.refKind + `","role":"source","url":"` + tc.sourceURL + `"}]},"options":{"upscale_factor":2}}`
			req, normalized, path, decodeErr := service.DecodeMediaTaskRequest([]byte(envelope))
			require.NoError(t, decodeErr)
			require.Equal(t, "/v1/media-upscale/tasks", path)

			c, info := requestContext(string(normalized))
			c.Set("platform", string(constant.TaskPlatformFalUpscale))
			c.Set(service.MediaTaskTypeContextKey, req.MediaType)
			info.OriginModelName, info.UpstreamModelName = tc.model, tc.model
			info.WalletMarket = model.WalletMarketEnterprise
			if tc.selfHosted {
				info.ChannelBaseUrl = "https://h3-gateway.example.test"
			} else {
				info.ChannelSetting.FalUpscale = falSettings
			}

			a := &UpscaleAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.Nil(t, taskErr)
			require.Equal(t, "upscale_"+tc.refKind, info.Action)
			require.Equal(t, 1, inspectCalls)
			require.Equal(t, tc.wantManaged, seenManaged)
			billing := a.EstimateBilling(c, info)
			require.Positive(t, billing["billable_units"])
		})
	}

	t.Run("client validation error maps to 400 invalid_upscale_source and unavailable error maps to 503 upscale_unavailable", func(t *testing.T) {
		prevInspect := inspectUpscaleSourceFunc
		t.Cleanup(func() { inspectUpscaleSourceFunc = prevInspect })

		for _, tc := range []struct {
			name       string
			probeErr   error
			wantStatus int
			wantCode   string
		}{
			{"client validation error", errors.New("source does not meet format, size, pixel or duration limits"), http.StatusBadRequest, "invalid_upscale_source"},
			{"unavailable error", service.ErrUpscaleSourceUnavailable, http.StatusServiceUnavailable, "upscale_unavailable"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				inspectUpscaleSourceFunc = func(context.Context, string, string, float64) (service.UpscaleSourceMeta, error) {
					return service.UpscaleSourceMeta{}, tc.probeErr
				}
				c, info := selfHostedUpscaleContext(`{"model":"seedvr2-beeftv","image_url":"`+managedImgURL+`","upscale_factor":2}`, ratio_setting.SeedVR2BeefTV, "https://h3-gateway.example.test", false)
				c.Set(service.MediaTaskTypeContextKey, "upscale")
				a := &UpscaleAdaptor{}
				a.Init(info)
				taskErr := a.ValidateRequestAndSetAction(c, info)
				require.NotNil(t, taskErr)
				require.Equal(t, tc.wantStatus, taskErr.StatusCode)
				require.Equal(t, tc.wantCode, taskErr.Code)
			})
		}
	})
}
