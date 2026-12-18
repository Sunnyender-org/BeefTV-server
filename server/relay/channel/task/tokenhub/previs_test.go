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

func TestPrevisPricingExact1xRates(t *testing.T) {
	// Live TokenHub responses report input_tokens inclusive of cached_read_tokens and cache_write_tokens
	// (input_tokens + output_tokens == total_tokens). Here uncached input = 350k - 200k - 50k = 100k.
	u := ratio_setting.TokenHubPrevisUsage{
		InputTokens:      350_000, // inclusive: 0.1M uncached + 0.2M hit + 0.05M write
		CachedReadTokens: 200_000, // 0.2M
		CacheWriteTokens: 50_000,  // 0.05M
		OutputTokens:     10_000,  // 0.01M
		RenderDuration:   10.0,    // 10/60 * 0.21 = 0.035
	}
	pro, ok := ratio_setting.TokenHubPrevisPricingFor(ratio_setting.WandVegaPrevisProModel)
	require.True(t, ok)
	// pro: 0.1*70 + 0.05*87.5 + 0.2*7 + 0.01*350 + 0.035 = 7 + 4.375 + 1.4 + 3.5 + 0.035 = 16.31
	require.InDelta(t, 16.31, pro.ComputeCostCNY(u), 1e-6)

	// Exact real live TokenHub capture regression (239201 + 4969 == 244170):
	// uncached=30 (0.0021) + write=36867*87.5/1M (3.2258625) + hit=202304*7/1M (1.416128) + out=4969*350/1M (1.73915) + 137/60*0.21 (0.4795) = 6.8627405
	liveCapture := ratio_setting.TokenHubPrevisUsage{
		InputTokens:      239_201,
		CachedReadTokens: 202_304,
		CacheWriteTokens: 36_867,
		OutputTokens:     4_969,
		TotalTokens:      244_170,
		RenderDuration:   137.0,
	}
	require.InDelta(t, 6.8627405, pro.ComputeCostCNY(liveCapture), 1e-6)

	flash, ok := ratio_setting.TokenHubPrevisPricingFor(ratio_setting.WandVegaPrevisFlashModel)
	require.True(t, ok)
	// flash: 0.1*14 + 0.05*28 + 0.2*0.7 + 0.01*70 + 0.035 = 1.4 + 1.4 + 0.14 + 0.7 + 0.035 = 3.675
	require.InDelta(t, 3.675, flash.ComputeCostCNY(u), 1e-6)

	lite, ok := ratio_setting.TokenHubPrevisPricingFor(ratio_setting.WandVegaPrevisLiteModel)
	require.True(t, ok)
	// lite: 0.1*0.7 + 0.05*1.4 + 0.2*0.07 + 0.01*3.5 + 0.035 = 0.07 + 0.07 + 0.014 + 0.035 + 0.035 = 0.224
	require.InDelta(t, 0.224, lite.ComputeCostCNY(u), 1e-6)
}

func TestPrevisSubmitQueryAndConvertToOpenAIVideo(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	var seenSubmit map[string]any
	var seenQuery map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer test-th-key", r.Header.Get("Authorization"))
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Path {
		case PrevisSubmitPath:
			require.NoError(t, json.Unmarshal(raw, &seenSubmit))
			_, _ = io.WriteString(w, `{"task_id":"pv-12345","request_id":"req-1"}`)
		case PrevisQueryPath:
			require.NoError(t, json.Unmarshal(raw, &seenQuery))
			_, _ = io.WriteString(w, `{"status":"success","video_url":"https://files.example.com/pv.mp4","blender_url":"https://files.example.com/pv.blend","brief_url":"https://files.example.com/pv.json","render_duration":8.5,"usage":{"input_tokens":60000,"cached_read_tokens":10000,"cache_write_tokens":0,"output_tokens":4000,"total_tokens":64000}}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	a := NewDispatchAdaptor()
	info := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.WandVegaPrevisProModel,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ApiKey:            "test-th-key",
			ChannelBaseUrl:    srv.URL,
			UpstreamModelName: ratio_setting.WandVegaPrevisProModel,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_pv_public"},
	}
	a.Init(info)
	_, isPrevis := a.TaskAdaptor.(*PrevisTaskAdaptor)
	require.True(t, isPrevis)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	reqBody := `{"model":"wand-vega-previs-1.0-pro","prompt":"曼哈顿警匪追逐","aspect_ratio":"16:9","image":"https://cos.example.com/ref.png","metadata":{"blender_url":"https://cos.example.com/scene.blend"}}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", io.NopCloser(bytesReader(reqBody)))
	c.Request.Header.Set("Content-Type", "application/json")
	var taskReq relaycommon.TaskSubmitReq
	require.NoError(t, json.Unmarshal([]byte(reqBody), &taskReq))
	c.Set("task_request", taskReq)

	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	est := a.EstimateBilling(c, info)
	require.InDelta(t, 15.00, est["billable_units"], 1e-6)

	urlStr, err := a.BuildRequestURL(info)
	require.NoError(t, err)
	bodyReader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	httpReq, err := http.NewRequest(http.MethodPost, urlStr, bodyReader)
	require.NoError(t, err)
	require.NoError(t, a.BuildRequestHeader(c, httpReq, info))
	resp2, err := http.DefaultClient.Do(httpReq)
	require.NoError(t, err)
	upstreamID, _, taskErr := a.DoResponse(c, resp2, info)
	require.Nil(t, taskErr)
	require.Equal(t, "pv-12345", upstreamID)
	require.Equal(t, "wand-vega-previs-1.0-pro", seenSubmit["model"])
	contents := seenSubmit["contents"].([]any)
	require.Len(t, contents, 3)

	pollResp, err := a.FetchTaskWithContext(context.Background(), srv.URL, "test-th-key", map[string]any{"task_id": "pv-12345", "model": ratio_setting.WandVegaPrevisProModel}, "")
	require.NoError(t, err)
	pollBytes, err := io.ReadAll(pollResp.Body)
	pollResp.Body.Close()
	require.NoError(t, err)
	parsed, err := a.ParseTaskResult(pollBytes)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, parsed.Status)
	require.Equal(t, "https://files.example.com/pv.mp4", parsed.Url)
	require.Equal(t, 64000, parsed.TotalTokens)

	// Settlement from frozen submission snapshot:
	// 50000*70/1M + 10000*7/1M + 4000*350/1M + 8.5/60*0.21 = 4.99975 CNY
	frozenBilling, ok := c.Get("video_second_billing")
	require.True(t, ok)
	taskRow := &model.Task{
		TaskID:     "task_pub_1",
		Status:     model.TaskStatusSuccess,
		Properties: model.Properties{OriginModelName: ratio_setting.WandVegaPrevisProModel},
		Data:       pollBytes,
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency:    "CNY",
				VideoSecondBilling: frozenBilling.(map[string]any),
			},
		},
	}
	quota, err := service.TokenHubPrevisFinalQuota(taskRow, parsed)
	require.NoError(t, err)
	expectedQuota := common.QuotaFromFloat(4.99975 * common.QuotaPerUnit)
	require.Equal(t, expectedQuota, quota)

	// Fail closed when 4-bucket usage is absent (even if render_duration or total_tokens is set)
	// or when the frozen billing snapshot is missing.
	for _, bad := range []struct {
		name string
		task *model.Task
	}{
		{
			name: "render_only_no_usage",
			task: &model.Task{
				TaskID:     "t_bad_1",
				Status:     model.TaskStatusSuccess,
				Properties: model.Properties{OriginModelName: ratio_setting.WandVegaPrevisProModel},
				Data:       []byte(`{"status":"success","video_url":"https://files.example.com/pv.mp4","render_duration":12.0}`),
				PrivateData: model.TaskPrivateData{
					BillingContext: &model.TaskBillingContext{
						BillingCurrency:    "CNY",
						VideoSecondBilling: frozenBilling.(map[string]any),
					},
				},
			},
		},
		{
			name: "total_tokens_without_buckets",
			task: &model.Task{
				TaskID:     "t_bad_2",
				Status:     model.TaskStatusSuccess,
				Properties: model.Properties{OriginModelName: ratio_setting.WandVegaPrevisProModel},
				Data:       []byte(`{"status":"success","video_url":"https://files.example.com/pv.mp4","render_duration":5.0,"usage":{"total_tokens":50000}}`),
				PrivateData: model.TaskPrivateData{
					BillingContext: &model.TaskBillingContext{
						BillingCurrency:    "CNY",
						VideoSecondBilling: frozenBilling.(map[string]any),
					},
				},
			},
		},
		{
			name: "missing_snapshot",
			task: &model.Task{
				TaskID:     "t_bad_3",
				Status:     model.TaskStatusSuccess,
				Properties: model.Properties{OriginModelName: ratio_setting.WandVegaPrevisProModel},
				Data:       pollBytes,
			},
		},
	} {
		t.Run(bad.name, func(t *testing.T) {
			_, settleErr := service.TokenHubPrevisFinalQuota(bad.task, parsed)
			require.Error(t, settleErr)
		})
	}

	// ID-first submit precedence and ambiguous 5001 handling.
	warnRec := httptest.NewRecorder()
	warnCtx, _ := gin.CreateTestContext(warnRec)
	warnResp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytesReader(`{"task_id":"pv-paid-99","code":1,"message":"minor warning"}`)),
	}
	paidID, _, paidErr := a.DoResponse(warnCtx, warnResp, info)
	require.Nil(t, paidErr)
	require.Equal(t, "pv-paid-99", paidID)

	ambRec := httptest.NewRecorder()
	ambCtx, _ := gin.CreateTestContext(ambRec)
	ambResp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytesReader(`{"code":5001,"message":"upstream timeout"}`)),
	}
	ambID, _, ambErr := a.DoResponse(ambCtx, ambResp, info)
	require.Empty(t, ambID)
	require.NotNil(t, ambErr)
	require.Equal(t, http.StatusBadGateway, ambErr.StatusCode)
	require.False(t, ambCtx.GetBool("video_submission_rejected"))

	videoBytes, err := a.ConvertToOpenAIVideo(taskRow)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(videoBytes, &out))
	meta := out["metadata"].(map[string]any)
	require.Equal(t, "https://files.example.com/pv.blend", meta["blender_url"])
	require.Equal(t, "https://files.example.com/pv.json", meta["brief_url"])
}

func TestPrevisMultiImagesAndSecurePreviousTaskID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origResolver := resolveOwnedPrevisPreviousTask
	t.Cleanup(func() { resolveOwnedPrevisPreviousTask = origResolver })

	// 1) Up to 30 images via content[] + images[] are collected and forwarded.
	a := &PrevisTaskAdaptor{}
	info := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.WandVegaPrevisFlashModel,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTencent, ApiKey: "k", UpstreamModelName: ratio_setting.WandVegaPrevisFlashModel},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_pv_multi"},
	}
	a.Init(info)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	multiBody := `{"model":"wand-vega-previs-1.0-flash","prompt":"两张参考图拼接片场","aspect_ratio":"9:16","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/1.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/2.png"}}]}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", io.NopCloser(bytesReader(multiBody)))
	c.Request.Header.Set("Content-Type", "application/json")
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	var payload previsCreateRequest
	require.NoError(t, json.Unmarshal(raw, &payload))
	require.Len(t, payload.Contents, 3) // 1 text + 2 image_url
	require.Equal(t, "9:16", payload.Settings.AspectRatio)

	// 2) Owned completed previous_task_id translates public task_id to upstream TokenHub task_id.
	resolveOwnedPrevisPreviousTask = func(_ *gin.Context, publicOrRefID string) (*model.Task, error) {
		switch publicOrRefID {
		case "task_prev_done":
			return &model.Task{
				TaskID:      "task_prev_done",
				Status:      model.TaskStatusSuccess,
				Properties:  model.Properties{OriginModelName: ratio_setting.WandVegaPrevisProModel},
				PrivateData: model.TaskPrivateData{UpstreamTaskID: "th-previs-upstream-777"},
			}, nil
		case "task_prev_running":
			return &model.Task{
				TaskID:      "task_prev_running",
				Status:      model.TaskStatusInProgress,
				Properties:  model.Properties{OriginModelName: ratio_setting.WandVegaPrevisProModel},
				PrivateData: model.TaskPrivateData{UpstreamTaskID: "th-previs-upstream-888"},
			}, nil
		default:
			return nil, nil
		}
	}

	aTurn2 := &PrevisTaskAdaptor{}
	infoTurn2 := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.WandVegaPrevisProModel,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTencent, ApiKey: "k", UpstreamModelName: ratio_setting.WandVegaPrevisProModel},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_pv_turn2"},
	}
	aTurn2.Init(infoTurn2)
	rec2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(rec2)
	turn2Body := `{"model":"wand-vega-previs-1.0-pro","prompt":"把第二个镜头改成俯拍","aspect_ratio":"16:9","previous_task_id":"task_prev_done"}`
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", io.NopCloser(bytesReader(turn2Body)))
	c2.Request.Header.Set("Content-Type", "application/json")
	require.Nil(t, aTurn2.ValidateRequestAndSetAction(c2, infoTurn2))
	r2, err := aTurn2.BuildRequestBody(c2, infoTurn2)
	require.NoError(t, err)
	raw2, err := io.ReadAll(r2)
	require.NoError(t, err)
	var p2 previsCreateRequest
	require.NoError(t, json.Unmarshal(raw2, &p2))
	require.Equal(t, "th-previs-upstream-777", p2.Settings.PreviousTaskID)

	// 3) Rejections: non-completed previous_task_id (409), unowned previous_task_id (404), blender_url + previous_task_id (400), unsafe http image (400).
	for _, tc := range []struct {
		name       string
		body       string
		wantStatus int
	}{
		{"http_image", `{"model":"wand-vega-previs-1.0-flash","prompt":"test","image":"http://127.0.0.1/evil.png"}`, http.StatusBadRequest},
		{"non_base64_data_uri", `{"model":"wand-vega-previs-1.0-flash","prompt":"test","image":"data:image/png,rawdata"}`, http.StatusBadRequest},
		{"previous_task_not_found", `{"model":"wand-vega-previs-1.0-pro","prompt":"test","metadata":{"previous_task_id":"task_other_user"}}`, http.StatusNotFound},
		{"previous_task_in_progress", `{"model":"wand-vega-previs-1.0-pro","prompt":"test","metadata":{"previous_task_id":"task_prev_running"}}`, http.StatusConflict},
		{"blender_and_previous_task", `{"model":"wand-vega-previs-1.0-pro","prompt":"test","metadata":{"previous_task_id":"task_prev_done","blender_url":"https://cos.example.com/s.blend"}}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ad := &PrevisTaskAdaptor{}
			ad.Init(infoTurn2)
			r := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(r)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", io.NopCloser(bytesReader(tc.body)))
			ctx.Request.Header.Set("Content-Type", "application/json")
			taskErr := ad.ValidateRequestAndSetAction(ctx, infoTurn2)
			require.NotNil(t, taskErr)
			require.Equal(t, tc.wantStatus, taskErr.StatusCode)
		})
	}
}

func TestPrevisSuccessWithEmptyVideoURLClassifiesAsTerminalMissingOutput(t *testing.T) {
	// Exact production shape from task 376120 (channel 405): upstream reports
	// status="success" with usage & render_duration but all output URLs empty.
	a := &PrevisTaskAdaptor{}
	raw := []byte(`{"status":"success","video_url":"","blender_url":"","error_message":"","brief_url":"","usage":{"input_tokens":26593,"cached_read_tokens":17273,"cache_write_tokens":9312,"output_tokens":885,"total_tokens":27478},"render_duration":24}`)
	res, err := a.ParseTaskResult(raw)
	require.Nil(t, res)
	require.ErrorIs(t, err, relaycommon.ErrTerminalSuccessMissingOutput)
	require.ErrorContains(t, err, "TokenHub Previs result has no valid HTTPS video_url")
}

func bytesReader(s string) *testStringReader { return &testStringReader{data: []byte(s)} }

type testStringReader struct {
	data []byte
	pos  int
}

func (r *testStringReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}
