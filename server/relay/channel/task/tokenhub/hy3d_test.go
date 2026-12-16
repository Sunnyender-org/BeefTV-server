package tokenhub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHy3DPricingAndSettlement(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer test-th-key", r.Header.Get("Authorization"))
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var req map[string]any
		require.NoError(t, json.Unmarshal(raw, &req))
		switch r.URL.Path {
		case Hy3DSubmitPath:
			require.Equal(t, ratio_setting.Hy3DFlashModel, req["model"])
			require.Equal(t, "Yellow Manhattan taxi cab", req["prompt"])
			_, _ = io.WriteString(w, `{"id":"job-3d-99","status":"queued"}`)
		case Hy3DQueryPath:
			require.Equal(t, "job-3d-99", req["id"])
			_, _ = io.WriteString(w, `{"status":"completed","data":[{"type":"glb","url":"https://files.example.com/taxi.glb","preview_image_url":"https://files.example.com/taxi.png"},{"type":"obj","url":"https://files.example.com/taxi.obj"}],"result_credit_consumed":30,"result_credit_details":"30 credits"}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	a := &Hy3DTaskAdaptor{}
	info := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.Hy3DFlashModel,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ApiKey:            "test-th-key",
			ChannelBaseUrl:    srv.URL,
			UpstreamModelName: ratio_setting.Hy3DFlashModel,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_3d_public"},
	}
	a.Init(info)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := `{"model":"hy-3d-3.6-flash","prompt":"Yellow Manhattan taxi cab","enable_pbr":true}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/3d/tasks", io.NopCloser(bytesReader(body)))
	c.Request.Header.Set("Content-Type", "application/json")
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	est := a.EstimateBilling(c, info)
	require.InDelta(t, 3.60, est["billable_units"], 1e-6)

	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	submitURL, err := a.BuildRequestURL(info)
	require.NoError(t, err)
	httpReq, err := http.NewRequest(http.MethodPost, submitURL, reader)
	require.NoError(t, err)
	require.NoError(t, a.BuildRequestHeader(c, httpReq, info))
	resp, err := http.DefaultClient.Do(httpReq)
	require.NoError(t, err)
	upID, _, taskErr := a.DoResponse(c, resp, info)
	require.Nil(t, taskErr)
	require.Equal(t, "job-3d-99", upID)

	pollResp, err := a.FetchTaskWithContext(context.Background(), srv.URL, "test-th-key", map[string]any{"task_id": "job-3d-99", "model": ratio_setting.Hy3DFlashModel}, "")
	require.NoError(t, err)
	pollBytes, err := io.ReadAll(pollResp.Body)
	pollResp.Body.Close()
	require.NoError(t, err)
	parsed, err := a.ParseTaskResult(pollBytes)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, parsed.Status)
	require.Equal(t, "https://files.example.com/taxi.glb", parsed.Url)
	require.Equal(t, 30, parsed.TotalTokens)

	// 30 credits * frozen 0.12 CNY/credit = 3.60 CNY
	frozenBilling, ok := c.Get("video_second_billing")
	require.True(t, ok)
	taskRow := &model.Task{
		TaskID:   "task_3d_public",
		Platform: constant.TaskPlatformTokenHub3D,
		Status:   model.TaskStatusSuccess,
		Data:     pollBytes,
		PrivateData: model.TaskPrivateData{
			BillingState: model.TaskBillingSettled,
			BillingContext: &model.TaskBillingContext{
				BillingCurrency:    "CNY",
				VideoSecondBilling: frozenBilling.(map[string]any),
			},
		},
	}
	quota, err := service.TokenHub3DFinalQuota(taskRow)
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(3.60*common.QuotaPerUnit), quota)

	// Zero-credit success settles cleanly to 0 quota (not treated as missing).
	zeroTask := &model.Task{
		TaskID:   "task_3d_zero",
		Platform: constant.TaskPlatformTokenHub3D,
		Status:   model.TaskStatusSuccess,
		Data:     []byte(`{"status":"completed","data":[{"type":"glb","url":"https://files.example.com/free.glb"}],"result_credit_consumed":0}`),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency:    "CNY",
				VideoSecondBilling: map[string]any{"billing_mode": service.TokenHub3DBillingMode, "currency": "CNY", "credit_price_cny": 0.12},
			},
		},
	}
	zeroQuota, err := service.TokenHub3DFinalQuota(zeroTask)
	require.NoError(t, err)
	require.Equal(t, 0, zeroQuota)

	// Missing result_credit_consumed or missing frozen snapshot fails closed.
	missingCredits := &model.Task{
		TaskID:   "task_3d_missing_credits",
		Platform: constant.TaskPlatformTokenHub3D,
		Status:   model.TaskStatusSuccess,
		Data:     []byte(`{"status":"completed","data":[{"type":"glb","url":"https://files.example.com/a.glb"}]}`),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency:    "CNY",
				VideoSecondBilling: map[string]any{"billing_mode": service.TokenHub3DBillingMode, "currency": "CNY", "credit_price_cny": 0.12},
			},
		},
	}
	_, err = service.TokenHub3DFinalQuota(missingCredits)
	require.Error(t, err)
	noSnapshot := &model.Task{TaskID: "task_3d_nosnap", Platform: constant.TaskPlatformTokenHub3D, Status: model.TaskStatusSuccess, Data: pollBytes}
	_, err = service.TokenHub3DFinalQuota(noSnapshot)
	require.Error(t, err)

	// ConvertToOpenAIVideo emits structured neutral 3D receipt (never 501).
	rawVideo, err := a.ConvertToOpenAIVideo(taskRow)
	require.NoError(t, err)
	var receipt map[string]any
	require.NoError(t, json.Unmarshal(rawVideo, &receipt))
	require.Equal(t, "3d.task", receipt["object"])
	require.Equal(t, "/v1/3d/tasks/task_3d_public/content", receipt["content_url"])
	require.Equal(t, "settled", receipt["billing_status"])

	// ID-first submit precedence (matches MAGI #263): valid id wins even with warning message/code.
	warnRec := httptest.NewRecorder()
	warnCtx, _ := gin.CreateTestContext(warnRec)
	warnResp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytesReader(`{"id":"job-paid-123","code":0,"message":"ok"}`)),
	}
	paidID, _, paidErr := a.DoResponse(warnCtx, warnResp, info)
	require.Nil(t, paidErr)
	require.Equal(t, "job-paid-123", paidID)
	require.Equal(t, http.StatusAccepted, warnRec.Code)

	// Explicit 1200 rejection without ID marks rejected & returns 400; 5000 stays ambiguous (not rejected).
	rejRec := httptest.NewRecorder()
	rejCtx, _ := gin.CreateTestContext(rejRec)
	rejResp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytesReader(`{"code":1200,"message":"bad prompt (request_id: req_x)"}`)),
	}
	upErrID, _, taskErr := a.DoResponse(rejCtx, rejResp, info)
	require.Empty(t, upErrID)
	require.NotNil(t, taskErr)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	require.Equal(t, "invalid_request", taskErr.Code)
	require.True(t, rejCtx.GetBool("video_submission_rejected"))
	require.NotContains(t, taskErr.Message, "req_x")

	ambRec := httptest.NewRecorder()
	ambCtx, _ := gin.CreateTestContext(ambRec)
	ambResp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytesReader(`{"code":5000,"message":"internal timeout"}`)),
	}
	upAmbID, _, ambErr := a.DoResponse(ambCtx, ambResp, info)
	require.Empty(t, upAmbID)
	require.NotNil(t, ambErr)
	require.Equal(t, http.StatusBadGateway, ambErr.StatusCode)
	require.False(t, ambCtx.GetBool("video_submission_rejected"))
}

func TestHy3DOfficialParamsMultiViewAndBase64Normalization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Valid 1x1 transparent PNG.
	const onePxPNGB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="

	// 1) Data URI in image_url is normalized into pure image_base64; face_count / tex_res / result_format / polygon_type forward cleanly.
	a := &Hy3DTaskAdaptor{}
	info := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.Hy3DModel,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTencent, ApiKey: "k", UpstreamModelName: ratio_setting.Hy3DModel},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_3d_full"},
	}
	a.Init(info)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := `{"model":"hy-3d-3.6","image_url":"data:image/png;base64,` + onePxPNGB64 + `","generate_type":"Normal","enable_pbr":true,"face_count":250000,"face_strict_mode":true,"tex_res":"8K","result_format":"FBX","polygon_type":"quadrilateral"}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/3d/tasks", io.NopCloser(bytesReader(body)))
	c.Request.Header.Set("Content-Type", "application/json")
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, "image_to_3d", info.Action)
	// hy-3d-3.6 reserves 75 credits * 0.12 = 9.00 CNY.
	require.InDelta(t, 9.00, a.EstimateBilling(c, info)["billable_units"], 1e-6)

	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	rawBytes, err := io.ReadAll(reader)
	require.NoError(t, err)
	var forwarded map[string]any
	require.NoError(t, json.Unmarshal(rawBytes, &forwarded))
	_, hasImageURL := forwarded["image_url"]
	require.False(t, hasImageURL, "data URI must be converted to image_base64")
	require.Equal(t, onePxPNGB64, forwarded["image_base64"])
	require.Equal(t, float64(250000), forwarded["face_count"])
	require.Equal(t, true, forwarded["face_strict_mode"])
	require.Equal(t, "8k", forwarded["tex_res"])
	require.Equal(t, "fbx", forwarded["result_format"])
	require.Equal(t, "quadrilateral", forwarded["polygon_type"])
	require.Equal(t, true, forwarded["enable_pbr"])

	// 2) Geometry mode omits enable_pbr and tex_res when forwarding upstream.
	aGeom := &Hy3DTaskAdaptor{}
	aGeom.Init(info)
	recGeom := httptest.NewRecorder()
	cGeom, _ := gin.CreateTestContext(recGeom)
	cGeom.Request = httptest.NewRequest(http.MethodPost, "/v1/3d/tasks", io.NopCloser(bytesReader(`{"model":"hy-3d-3.6-flash","prompt":"white statue","generate_type":"Geometry","enable_pbr":true,"tex_res":"4k","face_count":50000}`)))
	cGeom.Request.Header.Set("Content-Type", "application/json")
	infoGeom := &relaycommon.RelayInfo{OriginModelName: ratio_setting.Hy3DFlashModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_3d_geom"}}
	require.Nil(t, aGeom.ValidateRequestAndSetAction(cGeom, infoGeom))
	geomReader, err := aGeom.BuildRequestBody(cGeom, infoGeom)
	require.NoError(t, err)
	geomBytes, err := io.ReadAll(geomReader)
	require.NoError(t, err)
	var geomPayload map[string]any
	require.NoError(t, json.Unmarshal(geomBytes, &geomPayload))
	_, hasPBR := geomPayload["enable_pbr"]
	_, hasTex := geomPayload["tex_res"]
	require.False(t, hasPBR)
	require.False(t, hasTex)
	require.Equal(t, "Geometry", geomPayload["generate_type"])

	// 3) Multi-view input normalizes views and sets multi_view_to_3d action.
	aMV := &Hy3DTaskAdaptor{}
	aMV.Init(info)
	recMV := httptest.NewRecorder()
	cMV, _ := gin.CreateTestContext(recMV)
	mvBody := `{"model":"hy-3d-3.6","multi_view_images":[{"view_type":"front","view_image_url":"https://cos.example.com/front.png"},{"view_type":"back","view_image_url":"data:image/png;base64,` + onePxPNGB64 + `"}]}`
	cMV.Request = httptest.NewRequest(http.MethodPost, "/v1/3d/tasks", io.NopCloser(bytesReader(mvBody)))
	cMV.Request.Header.Set("Content-Type", "application/json")
	infoMV := &relaycommon.RelayInfo{OriginModelName: ratio_setting.Hy3DModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_3d_mv"}}
	require.Nil(t, aMV.ValidateRequestAndSetAction(cMV, infoMV))
	require.Equal(t, "multi_view_to_3d", infoMV.Action)
	mvReader, err := aMV.BuildRequestBody(cMV, infoMV)
	require.NoError(t, err)
	mvBytes, err := io.ReadAll(mvReader)
	require.NoError(t, err)
	var mvPayload struct {
		MultiViewImages []hy3DMultiViewImage `json:"multi_view_images"`
	}
	require.NoError(t, json.Unmarshal(mvBytes, &mvPayload))
	require.Len(t, mvPayload.MultiViewImages, 2)
	require.Equal(t, "https://cos.example.com/front.png", mvPayload.MultiViewImages[0].ViewImageURL)
	require.Equal(t, onePxPNGB64, mvPayload.MultiViewImages[1].ViewImageBase64)

	// 4) Live hy-3d-3.6-flash payload exposes preview via type="image" entry without preview_image_url.
	flashLiveTask := &model.Task{
		TaskID:   "task_flash_live",
		Platform: constant.TaskPlatformTokenHub3D,
		Status:   model.TaskStatusSuccess,
		Data:     []byte(`{"status":"completed","result_credit_consumed":30,"data":[{"type":"obj","url":"https://files.example.com/a.obj"},{"type":"glb","url":"https://files.example.com/a.glb"},{"type":"image","url":"https://files.example.com/a_latent.png"},{"type":"mtl","url":"https://files.example.com/a.mtl"},{"type":"zip","url":"https://files.example.com/a.zip"}]}`),
	}
	flashReceipt := service.TokenHub3DReceipt(flashLiveTask)
	require.Equal(t, "/v1/3d/tasks/task_flash_live/content?format=preview", flashReceipt["preview_url"])
	require.Equal(t, []string{"obj", "glb", "mtl", "zip"}, flashReceipt["formats"])
	prevURL, prevFmt, err := service.ResolveTokenHub3DUpstreamContentURL(flashLiveTask, "preview")
	require.NoError(t, err)
	require.Equal(t, "preview", prevFmt)
	require.Equal(t, "https://files.example.com/a_latent.png", prevURL)

	// 5) Single-format STL result parses cleanly.
	stlParsed, err := a.ParseTaskResult([]byte(`{"id":"job-stl","status":"completed","result_credit_consumed":25,"data":[{"type":"stl","url":"https://files.example.com/print.stl"}]}`))
	require.NoError(t, err)
	require.Equal(t, "https://files.example.com/print.stl", stlParsed.Url)

	// 5) Mutual exclusivity & bounds rejections.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"prompt_and_image_url", `{"model":"hy-3d-3.6","prompt":"car","image_url":"https://cos.example.com/car.png"}`},
		{"image_url_and_base64", `{"model":"hy-3d-3.6","image_url":"https://cos.example.com/car.png","image_base64":"` + onePxPNGB64 + `"}`},
		{"multi_view_without_front", `{"model":"hy-3d-3.6","multi_view_images":[{"view_type":"left","view_image_url":"https://cos.example.com/l.png"}]}`},
		{"face_count_too_low", `{"model":"hy-3d-3.6","prompt":"car","face_count":500}`},
		{"face_count_too_high", `{"model":"hy-3d-3.6","prompt":"car","face_count":2500000}`},
		{"bad_tex_res", `{"model":"hy-3d-3.6","prompt":"car","tex_res":"16k"}`},
		{"bad_result_format", `{"model":"hy-3d-3.6","prompt":"car","result_format":"blend"}`},
		{"bad_polygon_type", `{"model":"hy-3d-3.6","prompt":"car","polygon_type":"voxel"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ad := &Hy3DTaskAdaptor{}
			ad.Init(info)
			r := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(r)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/3d/tasks", io.NopCloser(bytesReader(tc.body)))
			ctx.Request.Header.Set("Content-Type", "application/json")
			require.NotNil(t, ad.ValidateRequestAndSetAction(ctx, info))
		})
	}
}
