package mps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

func TestBuildSubtitleEraseBodyZeroTopLeftPreserved(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := `{"model":"video-subtitle-erase","video_url":"https://example.com/sub.mp4","erase_method":"custom","subtitle_model":"area","region":{"x":0,"y":0.75,"width":1,"height":0.2},"width":1280,"height":720,"duration_seconds":6.5}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/video-subtitle-erase/estimate", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("platform", string(constant.TaskPlatformMPSSubtitleErase))
	taskcommon.SetEstimateOnly(c)

	info := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.MPSSubtitleErase,
		WalletMarket:    model.WalletMarketEnterprise,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ChannelBaseUrl:    constant.ChannelBaseURLs[constant.ChannelTypeTencent],
			UpstreamModelName: ratio_setting.MPSSubtitleErase,
			ApiKey:            "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
			ChannelSetting:    dto.ChannelSettings{},
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task_test_sub_erase_01",
		},
	}

	adaptor := &TaskAdaptor{}
	adaptor.Init(info)
	if adaptor.baseURL != tencentmps.DefaultEndpoint || info.ChannelBaseUrl != tencentmps.DefaultEndpoint {
		t.Fatalf("expected ChannelTypeTencent default BaseURL to resolve to %q, got adaptor=%q info=%q", tencentmps.DefaultEndpoint, adaptor.baseURL, info.ChannelBaseUrl)
	}
	inited := model.InitTask(constant.TaskPlatformMPSSubtitleErase, info)
	if inited.PrivateData.Key != info.ChannelMeta.ApiKey {
		t.Fatalf("expected InitTask to snapshot MPS credential, got %q", inited.PrivateData.Key)
	}
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		t.Fatalf("ValidateRequestAndSetAction failed: %+v", taskErr)
	}
	reader, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		t.Fatalf("BuildRequestBody failed: %v", err)
	}
	rawBytes, _ := io.ReadAll(reader)
	rawJSON := string(rawBytes)
	if !strings.Contains(rawJSON, `"LeftTopX":0`) {
		t.Fatalf("expected LeftTopX:0 to be preserved via pointer scalar, got %s", rawJSON)
	}
	if !strings.Contains(rawJSON, `"RightBottomX":0.9999`) {
		t.Fatalf("expected RightBottomX clamped to 0.9999 for MPS [0, 1) bound, got %s", rawJSON)
	}
	if !strings.Contains(rawJSON, `"BeginMs":0`) || !strings.Contains(rawJSON, `"EndMs":0`) {
		t.Fatalf("expected full-clip CustomAreas BeginMs:0 and EndMs:0, got %s", rawJSON)
	}
	hexID := tencentmps.StagingObjectHex("task_test_sub_erase_01")
	if !strings.Contains(rawJSON, `"Url":"https://example.com/sub.mp4"`) {
		t.Fatalf("expected frozen BuildRequestBody to preserve source URL for deferred dispatch staging, got %s", rawJSON)
	}
	if !strings.Contains(rawJSON, `"OutputDir":"/mps-transient/v1/"`) {
		t.Fatalf("expected OutputDir /mps-transient/v1/, got %s", rawJSON)
	}
	if !strings.Contains(rawJSON, `"/mps-transient/v1/`+hexID+`.{format}"`) {
		t.Fatalf("expected .{format} SmartErase output path, got %s", rawJSON)
	}
}

func TestDecodeDescribeTaskDetailSmartEraseAndSanitizeFailure(t *testing.T) {
	publicID := "task_pub_erase_99"
	hexID := tencentmps.StagingObjectHex(publicID)
	successPayload := map[string]any{
		"Response": map[string]any{
			"TaskType": "WorkflowTask",
			"Status":   "FINISH",
			"WorkflowTask": map[string]any{
				"TaskId":  "2600010949-WorkflowTask-xyz",
				"Status":  "FINISH",
				"ErrCode": 0,
				"MetaData": map[string]any{
					"Duration": 8.4,
				},
				"SmartEraseTaskResult": map[string]any{
					"Status":   "SUCCESS",
					"Progress": 100,
					"Output": map[string]any{
						"Path": "/mps-transient/v1/" + hexID + ".mp4",
					},
				},
			},
		},
	}
	raw, _ := common.Marshal(successPayload)
	snap, err := decodeDescribeTaskDetail(raw, "2600010949-WorkflowTask-xyz", publicID)
	if err != nil {
		t.Fatalf("decodeDescribeTaskDetail error: %v", err)
	}
	encoded, _ := common.Marshal(snap)
	adaptor := &TaskAdaptor{}
	info, err := adaptor.ParseTaskResult(encoded)
	if err != nil {
		t.Fatalf("ParseTaskResult error: %v", err)
	}
	if info.Status != model.TaskStatusSuccess || info.BillableSeconds != 8.4 {
		t.Fatalf("unexpected TaskInfo: %+v", info)
	}

	failPayload := map[string]any{
		"Response": map[string]any{
			"TaskType": "WorkflowTask",
			"Status":   "FINISH",
			"WorkflowTask": map[string]any{
				"TaskId":  "2600010949-WorkflowTask-fail",
				"Status":  "FINISH",
				"ErrCode": 0,
				"SmartEraseTaskResult": map[string]any{
					"Status":     "FAIL",
					"ErrCodeExt": "FailedOperation.InvalidVideo",
					"Message":    "download failed from https://secret.example.com/input.mp4?token=abc in bucket example-media-1250000000",
				},
			},
		},
	}
	rawFail, _ := common.Marshal(failPayload)
	failSnap, err := decodeDescribeTaskDetail(rawFail, "2600010949-WorkflowTask-fail", publicID)
	if err != nil {
		t.Fatalf("decode fail error: %v", err)
	}
	if strings.Contains(failSnap.Message, "https://") || strings.Contains(failSnap.Message, "example-media-1250000000") {
		t.Fatalf("expected URL and bucket name redacted, got %q", failSnap.Message)
	}
	_ = bytes.NewReader(rawFail)
}

func TestBuildUpscaleBodyUsesExplicitMP4AndRejectsOversize4K(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := `{"model":"tencent-video-enhance-real","video_url":"https://example.com/clip?sig=123","upscale_factor":2,"H264_output":true,"width":1280,"height":720,"duration_seconds":10,"frame_rate":25}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/media-upscale/estimate", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("platform", string(constant.TaskPlatformMPSUpscale))
	taskcommon.SetEstimateOnly(c)

	info := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.MPSEnhanceReal,
		WalletMarket:    model.WalletMarketEnterprise,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ChannelBaseUrl:    tencentmps.DefaultEndpoint,
			UpstreamModelName: ratio_setting.MPSEnhanceReal,
			ApiKey:            "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task_test_upscale_01",
		},
	}
	adaptor := &TaskAdaptor{}
	adaptor.Init(info)
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		t.Fatalf("ValidateRequestAndSetAction failed: %+v", taskErr)
	}
	reader, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		t.Fatalf("BuildRequestBody failed: %v", err)
	}
	rawBytes, _ := io.ReadAll(reader)
	rawJSON := string(rawBytes)
	hexID := tencentmps.StagingObjectHex("task_test_upscale_01")
	if !strings.Contains(rawJSON, `"/mps-transient/v1/`+hexID+`.mp4"`) {
		t.Fatalf("expected explicit .mp4 OutputObjectPath for TranscodeTaskInput, got %s", rawJSON)
	}
	if !strings.Contains(rawJSON, `"Definition":327015`) {
		t.Fatalf("expected 2K real enhance DetailMax preset 327015, got %s", rawJSON)
	}

	// 4K 300s 60fps (~767 MiB) now fits within the 2 GiB managed delivery ceiling.
	largeBody := `{"model":"tencent-video-enhance-real","video_url":"https://example.com/clip.mp4","upscale_factor":4,"H264_output":true,"width":1920,"height":1080,"duration_seconds":300,"frame_rate":60}`
	wLarge := httptest.NewRecorder()
	cLarge, _ := gin.CreateTestContext(wLarge)
	cLarge.Request = httptest.NewRequest(http.MethodPost, "/v1/media-upscale/estimate", strings.NewReader(largeBody))
	cLarge.Request.Header.Set("Content-Type", "application/json")
	cLarge.Set("platform", string(constant.TaskPlatformMPSUpscale))
	taskcommon.SetEstimateOnly(cLarge)
	adaptorLarge := &TaskAdaptor{}
	adaptorLarge.Init(info)
	if taskErr := adaptorLarge.ValidateRequestAndSetAction(cLarge, info); taskErr != nil {
		t.Fatalf("expected 4K 300s 60fps upscale to fit within 2 GiB delivery ceiling, got %+v", taskErr)
	}

	// Directly exercise the 2 GiB estimator ceiling (4K 60fps 900s ~ 2.25 GiB > 2 GiB, while 600s ~ 1.50 GiB <= 2 GiB).
	if service.MaxManagedVideoBytes != 2<<30 {
		t.Fatalf("expected MaxManagedVideoBytes to equal 2 GiB, got %d", service.MaxManagedVideoBytes)
	}
	if exceedsMPSManagedVideoCeiling(2160, 60, 600) {
		t.Fatalf("expected 4K 60fps 600s estimate (%d) to fit within 2 GiB", estimateMPSUpscaleOutputBytes(2160, 60, 600))
	}
	if !exceedsMPSManagedVideoCeiling(2160, 60, 900) {
		t.Fatalf("expected 4K 60fps 900s estimate (%d) to exceed 2 GiB", estimateMPSUpscaleOutputBytes(2160, 60, 900))
	}
}

func TestDoResponseMarksDefinitive200ErrorRejectedExceptSessionDedup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	info := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.MPSEnhanceReal,
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_reject_01"},
	}

	// 1. InvalidParameterValue -> sets video_submission_rejected = true
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Request = httptest.NewRequest(http.MethodPost, "/v1/media-upscale/tasks", nil)
	resp1 := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"Response":{"RequestId":"req-1","Error":{"Code":"InvalidParameterValue.Definition","Message":"bad preset"}}}`)),
	}
	adaptor := &TaskAdaptor{key: "mps|ap-guangzhou|example-media-1250000000|AKIDTEST|SKTEST"}
	_, _, taskErr := adaptor.DoResponse(c1, resp1, info)
	if taskErr == nil || taskErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 TaskError, got %+v", taskErr)
	}
	if !c1.GetBool("video_submission_rejected") {
		t.Fatalf("expected video_submission_rejected=true for InvalidParameterValue")
	}

	// 2. InternalError or SessionId conflict -> stays unknown (video_submission_rejected = false)
	for _, code := range []string{"InternalError", "FailedOperation.SessionIdDuplicate"} {
		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Request = httptest.NewRequest(http.MethodPost, "/v1/media-upscale/tasks", nil)
		resp2 := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"Response":{"RequestId":"req-2","Error":{"Code":"` + code + `","Message":"ambiguous"}}}`)),
		}
		_, _, err2 := adaptor.DoResponse(c2, resp2, info)
		if err2 == nil {
			t.Fatalf("expected TaskError for %s", code)
		}
		if c2.GetBool("video_submission_rejected") {
			t.Fatalf("expected video_submission_rejected=false for %s", code)
		}
	}
}

func buildTestMPSSmartEraseJSON(t *testing.T, modelName, bodyJSON string) (*TaskAdaptor, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/video-smart-erase/estimate", strings.NewReader(bodyJSON))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("platform", string(constant.TaskPlatformMPSSubtitleErase))
	taskcommon.SetEstimateOnly(c)

	info := &relaycommon.RelayInfo{
		OriginModelName: modelName,
		WalletMarket:    model.WalletMarketEnterprise,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ChannelBaseUrl:    tencentmps.DefaultEndpoint,
			UpstreamModelName: modelName,
			ApiKey:            "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_smart_erase_matrix"},
	}
	adaptor := &TaskAdaptor{}
	adaptor.Init(info)
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		t.Fatalf("ValidateRequestAndSetAction failed for %s: %+v", modelName, taskErr)
	}
	reader, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		t.Fatalf("BuildRequestBody failed for %s: %v", modelName, err)
	}
	raw, _ := io.ReadAll(reader)
	return adaptor, string(raw)
}

func TestSmartEraseModesOCRTranslationMovHintAndErrorLocalization(t *testing.T) {
	// 1. Auto + supplemental custom_areas with end_ms clamped to floor(duration * 1000) + OCR & Translation + RawParameter (use_original_pos)
	_, rawSub := buildTestMPSSmartEraseJSON(t, ratio_setting.MPSSubtitleErase, `{
		"model":"video-subtitle-erase",
		"video_url":"https://example.com/sub.mp4",
		"erase_method":"auto",
		"subtitle_model":"area",
		"auto_areas":[{"x":0.05,"y":0.78,"width":0.9,"height":0.18}],
		"custom_areas":[{"begin_ms":1000,"end_ms":99999,"x":0,"y":0.8,"width":1,"height":0.2}],
		"translate":true,
		"translate_dst_lang":"en",
		"subtitle_format":"vtt",
		"subtitle_embed_id":10001,
		"use_original_pos":true,
		"width":1280,"height":720,"duration_seconds":4.789
	}`)
	for _, needle := range []string{
		`"Definition":0`,
		`"RawParameter"`,
		`"OcrSwitch":"ON"`,
		`"TransSwitch":"ON"`,
		`"TransDstLang":"en"`,
		`"SubtitleFormat":"vtt"`,
		`"UseOriginalPos":1`,
		`"EndMs":4789`,
		`"RightBottomX":0.9999`,
		`"RightBottomY":0.9999`,
	} {
		if !strings.Contains(rawSub, needle) {
			t.Fatalf("expected %s in RawParameter subtitle payload, got %s", needle, rawSub)
		}
	}

	// 2. Subtitle Mega (Definition 303)
	_, rawMega := buildTestMPSSmartEraseJSON(t, ratio_setting.MPSSubtitleEraseMega, `{
		"model":"video-subtitle-erase-mega",
		"video_url":"https://example.com/mega.mp4",
		"width":1920,"height":1080,"duration_seconds":5
	}`)
	if !strings.Contains(rawMega, `"Definition":303`) {
		t.Fatalf("expected Definition:303 for mega model, got %s", rawMega)
	}

	// 3. Watermark erase: default watermark_model="advanced" matches Preset 201 (1.50 CNY/min at 720p, no OverrideParameter when auto);
	// explicit watermark_model="basic" sends OverrideParameter (0.17 CNY/min at 720p); custom region clamps RightBottomX to 0.9999.
	wmDefaultAdaptor, rawWMDefault := buildTestMPSSmartEraseJSON(t, ratio_setting.MPSWatermarkErase, `{
		"model":"video-watermark-erase",
		"video_url":"https://example.com/wm-default.mp4",
		"width":1280,"height":720,"duration_seconds":5
	}`)
	if wmDefaultAdaptor.plan.ratePerMinute != 1.50 || !strings.Contains(rawWMDefault, `"Definition":201`) || strings.Contains(rawWMDefault, `"OverrideParameter"`) {
		t.Fatalf("expected Preset 201 default advanced watermark without OverrideParameter at 1.50 CNY/min, got rate=%v raw=%s", wmDefaultAdaptor.plan.ratePerMinute, rawWMDefault)
	}
	wmBasicAdaptor, rawWMBasic := buildTestMPSSmartEraseJSON(t, ratio_setting.MPSWatermarkErase, `{
		"model":"video-watermark-erase",
		"video_url":"https://example.com/wm-basic.mp4",
		"watermark_model":"basic",
		"width":1280,"height":720,"duration_seconds":5
	}`)
	if wmBasicAdaptor.plan.ratePerMinute != 0.17 || !strings.Contains(rawWMBasic, `"WatermarkModel":"basic"`) {
		t.Fatalf("expected basic watermark OverrideParameter at 0.17 CNY/min, got rate=%v raw=%s", wmBasicAdaptor.plan.ratePerMinute, rawWMBasic)
	}
	_, rawWM := buildTestMPSSmartEraseJSON(t, ratio_setting.MPSWatermarkErase, `{
		"model":"video-watermark-erase",
		"video_url":"https://example.com/wm.mp4",
		"erase_method":"custom",
		"watermark_model":"advanced",
		"region":{"x":0.8,"y":0.02,"width":0.2,"height":0.1},
		"width":1280,"height":720,"duration_seconds":5
	}`)
	for _, needle := range []string{`"Definition":201`, `"EraseType":"watermark"`, `"WatermarkModel":"advanced"`, `"RightBottomX":0.9999`} {
		if !strings.Contains(rawWM, needle) {
			t.Fatalf("expected %s in watermark payload, got %s", needle, rawWM)
		}
	}

	// 4. Privacy protection (Definition 301, mosaic, license_plate -> plate)
	_, rawPriv := buildTestMPSSmartEraseJSON(t, ratio_setting.MPSPrivacyProtect, `{
		"model":"video-privacy-protect",
		"video_url":"https://example.com/priv.mp4",
		"privacy_model":"mosaic",
		"privacy_targets":["face","license_plate"],
		"width":1280,"height":720,"duration_seconds":5
	}`)
	for _, needle := range []string{`"Definition":301`, `"EraseType":"privacy"`, `"PrivacyModel":"mosaic"`, `"PrivacyTargets":["face","plate"]`} {
		if !strings.Contains(rawPriv, needle) {
			t.Fatalf("expected %s in privacy payload, got %s", needle, rawPriv)
		}
	}

	// 5. Extensionless QuickTime .mov source does not pollute BuildRequestBody with fake CosInputInfo,
	// and deferred dispatch resolves "mov" from ReservedVideoTask(c).PrivateData.BillingContext.
	movAdaptor := &TaskAdaptor{
		key: "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
		plan: &mpsTaskPlan{
			platform:      constant.TaskPlatformMPSSubtitleErase,
			modelID:       ratio_setting.MPSSubtitleErase,
			videoURL:      "https://cos.example.com/v1/ref-no-ext?sig=1",
			outputExt:     mpsSmartEraseContainerExt("https://cos.example.com/v1/ref-no-ext?sig=1", "video/quicktime"),
			smartErase:    &mpsSmartErasePlan{eraseType: "subtitle", eraseMethod: "auto", subtitleModel: "standard"},
			cosRegion:     "ap-guangzhou",
			cosBucket:     "example-media-1250000000",
			sourceMeta:    service.UpscaleSourceMeta{Mime: "video/quicktime"},
			ratePerMinute: 1.5,
			markup:        1.0,
		},
	}
	movReader, err := movAdaptor.BuildRequestBody(nil, &relaycommon.RelayInfo{
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_mov_extless"},
	})
	if err != nil {
		t.Fatalf("mov BuildRequestBody error: %v", err)
	}
	movRaw, _ := io.ReadAll(movReader)
	if strings.Contains(string(movRaw), `"CosInputInfo"`) || !strings.Contains(string(movRaw), `"UrlInputInfo"`) {
		t.Fatalf("expected clean UrlInputInfo without fake CosInputInfo in frozen BuildRequestBody JSON, got %s", string(movRaw))
	}
	cMov, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.SetReservedVideoTask(cMov, &model.Task{
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				VideoSecondBilling: map[string]any{"output_ext": "mov"},
			},
		},
	})
	if ext := resolveMPSStagedInputExt(cMov, nil, "https://cos.example.com/v1/ref-no-ext?sig=1"); ext != "mov" {
		t.Fatalf("expected deferred dispatch to resolve mov from ReservedVideoTask BillingContext, got %q", ext)
	}

	// 6. FetchTaskWithContext hydrates OriginSubtitlePath & TranslateSubtitlePath via mpsSubtitleReader
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	pubSubID := "task_fetch_subs_01"
	hexSub := tencentmps.StagingObjectHex(pubSubID)
	mpsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"Response": map[string]any{
				"TaskType": "WorkflowTask",
				"Status":   "FINISH",
				"WorkflowTask": map[string]any{
					"TaskId":   "2600010949-WorkflowTask-subs",
					"Status":   "FINISH",
					"ErrCode":  0,
					"MetaData": map[string]any{"Duration": 2.5},
					"SmartEraseTaskResult": map[string]any{
						"Status":   "SUCCESS",
						"Progress": 100,
						"Input": map[string]any{
							"OverrideParameter": map[string]any{
								"EraseSubtitleConfig": map[string]any{
									"SubtitleFormat": "srt",
									"TransDstLang":   "en",
								},
							},
						},
						"Output": map[string]any{
							"Path":                  "/mps-transient/v1/" + hexSub + ".mp4",
							"OriginSubtitlePath":    "/mps-transient/v1/" + hexSub + "_origin.srt",
							"TranslateSubtitlePath": "/mps-transient/v1/" + hexSub + "_en.srt",
						},
					},
				},
			},
		}
		b, _ := common.Marshal(resp)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	defer mpsSrv.Close()

	origReader := mpsSubtitleReader
	mpsSubtitleReader = func(_ context.Context, _ *http.Client, _, _, objectKey, _, _ string, _ time.Time) (string, string, error) {
		if strings.Contains(objectKey, "_origin.srt") {
			return "1\n00:00:00,000 --> 00:00:02,000\n测试字幕\n", "srt", nil
		}
		return "1\n00:00:00,000 --> 00:00:02,000\nTest Subtitle\n", "srt", nil
	}
	defer func() { mpsSubtitleReader = origReader }()

	pollAdaptor := &TaskAdaptor{}
	pollResp, err := pollAdaptor.FetchTaskWithContext(context.Background(), mpsSrv.URL, "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456", map[string]any{
		"task_id":        "2600010949-WorkflowTask-subs",
		"public_task_id": pubSubID,
	}, "")
	if err != nil {
		t.Fatalf("FetchTaskWithContext error: %v", err)
	}
	defer pollResp.Body.Close()
	pollBytes, _ := io.ReadAll(pollResp.Body)
	var hydrated mpsPollSnapshot
	if err := common.Unmarshal(pollBytes, &hydrated); err != nil {
		t.Fatalf("unmarshal hydrated snapshot error: %v", err)
	}
	if !strings.Contains(hydrated.OriginSubtitleText, "测试字幕") || !strings.Contains(hydrated.TranslateSubtitleText, "Test Subtitle") || hydrated.TranslateDstLang != "en" {
		t.Fatalf("expected hydrated Chinese & English subtitles, got %+v", hydrated)
	}

	// 7. MPS dotted SDK error codes translate cleanly into actionable Chinese without leaking raw dotted codes
	msgCustom := translateMPSErrorMessage("SmartEraseTask.InvalidParameterValue.CustomAreas", "SmartEraseTask.InvalidParameterValue.CustomAreas")
	if !strings.Contains(msgCustom, "区域坐标") || strings.Contains(msgCustom, "SmartEraseTask.") {
		t.Fatalf("expected localized CustomAreas message without dotted SDK code, got %q", msgCustom)
	}
	msgBare := translateMPSErrorMessage("FailedOperation.SomeUnknownSubCode", "FailedOperation.SomeUnknownSubCode")
	if strings.Contains(msgBare, "FailedOperation.") {
		t.Fatalf("expected bare dotted code fallback to Chinese message, got %q", msgBare)
	}
}

func TestSubtitleEmbedIDWireAndOverflowValidation(t *testing.T) {
	_, rawBoth := buildTestMPSSmartEraseJSON(t, ratio_setting.MPSSubtitleErase, `{
		"model":"video-subtitle-erase",
		"video_url":"https://example.com/sub.mp4",
		"translate":true,
		"translate_dst_lang":"en",
		"subtitle_embed_id":10001,
		"use_original_pos":true,
		"width":1280,"height":720,"duration_seconds":5
	}`)
	var parsedRaw mpsProcessMediaRequest
	if err := common.Unmarshal([]byte(rawBoth), &parsedRaw); err != nil {
		t.Fatalf("unmarshal RawParameter payload failed: %v", err)
	}
	if parsedRaw.SmartEraseTask == nil ||
		parsedRaw.SmartEraseTask.RawParameter == nil ||
		parsedRaw.SmartEraseTask.RawParameter.SubtitleEmbedId == nil ||
		*parsedRaw.SmartEraseTask.RawParameter.SubtitleEmbedId != 10001 ||
		parsedRaw.SmartEraseTask.RawParameter.EraseSubtitleConfig == nil ||
		parsedRaw.SmartEraseTask.RawParameter.EraseSubtitleConfig.SubtitleEmbedId == nil ||
		*parsedRaw.SmartEraseTask.RawParameter.EraseSubtitleConfig.SubtitleEmbedId != 10001 {
		t.Fatalf("expected RawParameter.SubtitleEmbedId and EraseSubtitleConfig.SubtitleEmbedId == 10001, got %s", rawBoth)
	}

	_, rawOverride := buildTestMPSSmartEraseJSON(t, ratio_setting.MPSSubtitleErase, `{
		"model":"video-subtitle-erase",
		"video_url":"https://example.com/sub.mp4",
		"translate":true,
		"translate_dst_lang":"en",
		"subtitle_embed_id":10001,
		"width":1280,"height":720,"duration_seconds":5
	}`)
	var parsedOverride mpsProcessMediaRequest
	if err := common.Unmarshal([]byte(rawOverride), &parsedOverride); err != nil {
		t.Fatalf("unmarshal OverrideParameter payload failed: %v", err)
	}
	if parsedOverride.SmartEraseTask == nil ||
		parsedOverride.SmartEraseTask.OverrideParameter == nil ||
		parsedOverride.SmartEraseTask.OverrideParameter.SubtitleEmbedId == nil ||
		*parsedOverride.SmartEraseTask.OverrideParameter.SubtitleEmbedId != 10001 {
		t.Fatalf("expected OverrideParameter.SubtitleEmbedId == 10001, got %s", rawOverride)
	}

	negEmbed := int64(-1)
	trTrue := true
	if _, err := populateMPSSmartErasePlan(&mpsClientRequest{
		Translate:        &trTrue,
		TranslateDstLang: "en",
		SubtitleEmbedID:  &negEmbed,
	}, ratio_setting.MPSSubtitleErase, 5); err == nil || !strings.Contains(err.Error(), "subtitle_embed_id must be positive") {
		t.Fatalf("expected populateMPSSmartErasePlan negative subtitle_embed_id rejection, got %v", err)
	}

	for _, tc := range []struct {
		raw      string
		wantCode string
		wantMsg  string
	}{
		{raw: "0", wantCode: "invalid_subtitle_erase_parameters", wantMsg: "subtitle_embed_id"},
		{raw: "-1", wantCode: "invalid_subtitle_erase_parameters", wantMsg: "subtitle_embed_id"},
		{raw: "9223372036854775808", wantCode: "invalid_parameters", wantMsg: "invalid MPS parameter type"},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		body := `{"model":"video-subtitle-erase","video_url":"https://127.0.0.1:1/never-probed.mp4","translate":true,"translate_dst_lang":"en","subtitle_embed_id":` + tc.raw + `}`
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/video-smart-erase/tasks", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("platform", string(constant.TaskPlatformMPSSubtitleErase))
		info := &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.MPSSubtitleErase,
			WalletMarket:    model.WalletMarketEnterprise,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeTencent,
				ChannelBaseUrl:    tencentmps.DefaultEndpoint,
				UpstreamModelName: ratio_setting.MPSSubtitleErase,
				ApiKey:            "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
			},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_invalid_embed"},
		}
		adaptor := &TaskAdaptor{}
		adaptor.Init(info)
		taskErr := adaptor.ValidateRequestAndSetAction(c, info)
		if taskErr == nil || taskErr.StatusCode != http.StatusBadRequest || taskErr.Code != tc.wantCode || !strings.Contains(taskErr.Message, tc.wantMsg) {
			t.Fatalf("expected 400 code=%s msg~=%q for subtitle_embed_id=%s without probing upstream, got %+v", tc.wantCode, tc.wantMsg, tc.raw, taskErr)
		}
	}
}

func TestDoRequestStagesRestoreInputToCOSAndKeepsStandardURLDirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}

	var receivedPayloads []mpsProcessMediaRequest
	mpsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		var req mpsProcessMediaRequest
		_ = common.Unmarshal(bodyBytes, &req)
		receivedPayloads = append(receivedPayloads, req)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Response":{"TaskId":"2600010949-WorkflowTask-restore01","RequestId":"req-mps-001"}}`))
	}))
	defer mpsSrv.Close()

	var stagedCalls []struct {
		publicTaskID string
		videoURL     string
		ext          string
	}
	origStage := mpsStageSourceVideo
	mpsStageSourceVideo = func(_ context.Context, _, _, publicTaskID, videoURL, ext string) error {
		stagedCalls = append(stagedCalls, struct {
			publicTaskID string
			videoURL     string
			ext          string
		}{publicTaskID: publicTaskID, videoURL: videoURL, ext: ext})
		return nil
	}
	defer func() { mpsStageSourceVideo = origStage }()

	// 1. Restore preset (327023) in deferred dispatch (plan == nil) stages extensionless COS URL to CosInputInfo with source_ext (.mov).
	restorePubID := "task_restore_deferred_01"
	restoreURL := "https://example-media-1250000000.cos.ap-guangzhou.myqcloud.com/video-deliveries/noext?X-Amz-Algorithm=AWS4-HMAC-SHA256"
	frozenRestore, err := common.Marshal(mpsProcessMediaRequest{
		InputInfo: mpsInputInfo{
			Type:         "URL",
			UrlInputInfo: &mpsURLInputInfo{Url: restoreURL},
		},
		MediaProcessTask: &mpsMediaProcessTaskBody{
			TranscodeTaskSet: []mpsTranscodeTaskInput{
				{Definition: 327023, OutputObjectPath: "/mps-transient/v1/old.mp4"},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal restore request: %v", err)
	}
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Request = httptest.NewRequest(http.MethodPost, "/v1/media-upscale/tasks", nil)
	c1.Set("platform", string(constant.TaskPlatformMPSUpscale))
	service.SetReservedVideoTask(c1, &model.Task{
		TaskID: restorePubID,
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				VideoSecondBilling: map[string]any{"source_ext": "mov", "output_ext": "mp4"},
			},
		},
	})
	info1 := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.MPSVideoRestore,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeTencent,
			ChannelBaseUrl: mpsSrv.URL,
			ApiKey:         "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: restorePubID},
	}
	adaptor1 := &TaskAdaptor{}
	adaptor1.Init(info1)
	resp1, err := adaptor1.DoRequest(c1, info1, bytes.NewReader(frozenRestore))
	if err != nil {
		t.Fatalf("DoRequest restore error: %v", err)
	}
	taskID1, stored1, taskErr1 := adaptor1.DoResponse(c1, resp1, info1)
	if taskErr1 != nil {
		t.Fatalf("DoResponse restore error: %+v", taskErr1)
	}
	if taskID1 != "2600010949-WorkflowTask-restore01" {
		t.Fatalf("unexpected taskID1: %q", taskID1)
	}
	if !strings.Contains(string(stored1), `"request_id":"req-mps-001"`) {
		t.Fatalf("expected request_id saved in poll snapshot, got %s", string(stored1))
	}
	if len(stagedCalls) != 1 || stagedCalls[0].publicTaskID != restorePubID || stagedCalls[0].videoURL != restoreURL || stagedCalls[0].ext != "mov" {
		t.Fatalf("expected restore task to stage mov input, got %+v", stagedCalls)
	}
	if len(receivedPayloads) != 1 || receivedPayloads[0].InputInfo.Type != "COS" || receivedPayloads[0].InputInfo.CosInputInfo == nil {
		t.Fatalf("expected restore ProcessMedia payload to use COS InputInfo, got %+v", receivedPayloads)
	}
	wantObj := "/" + tencentmps.StagingInputObjectKey(restorePubID, "mov")
	if receivedPayloads[0].InputInfo.CosInputInfo.Object != wantObj {
		t.Fatalf("CosInputInfo.Object = %q, want %q", receivedPayloads[0].InputInfo.CosInputInfo.Object, wantObj)
	}

	// 2. Standard enhance preset (327015) does not stage and keeps UrlInputInfo directly.
	stdPubID := "task_enhance_real_01"
	frozenStd, _ := common.Marshal(mpsProcessMediaRequest{
		InputInfo: mpsInputInfo{
			Type:         "URL",
			UrlInputInfo: &mpsURLInputInfo{Url: restoreURL},
		},
		MediaProcessTask: &mpsMediaProcessTaskBody{
			TranscodeTaskSet: []mpsTranscodeTaskInput{
				{Definition: 327015, OutputObjectPath: "/mps-transient/v1/std.mp4"},
			},
		},
	})
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/media-upscale/tasks", nil)
	c2.Set("platform", string(constant.TaskPlatformMPSUpscale))
	info2 := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.MPSEnhanceReal,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeTencent,
			ChannelBaseUrl: mpsSrv.URL,
			ApiKey:         "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: stdPubID},
	}
	adaptor2 := &TaskAdaptor{}
	adaptor2.Init(info2)
	resp2, err := adaptor2.DoRequest(c2, info2, bytes.NewReader(frozenStd))
	if err != nil {
		t.Fatalf("DoRequest standard enhance error: %v", err)
	}
	_ = resp2.Body.Close()
	if len(stagedCalls) != 1 {
		t.Fatalf("expected standard enhance not to stage input, stagedCalls=%+v", stagedCalls)
	}
	if len(receivedPayloads) != 2 || receivedPayloads[1].InputInfo.Type != "URL" || receivedPayloads[1].InputInfo.UrlInputInfo == nil || receivedPayloads[1].InputInfo.UrlInputInfo.Url != restoreURL {
		t.Fatalf("expected standard enhance to keep URL InputInfo, got %+v", receivedPayloads[1].InputInfo)
	}
}

func TestMPSDecodeDescribeTaskDetailClassifiesMissingOutputOnSuccess(t *testing.T) {
	pubID := "task_mpsemptyoutput0001"
	for _, tc := range []struct {
		taskID string
		raw    string
	}{
		{"wf-1", `{"Response":{"Status":"FINISH","WorkflowTask":{"TaskId":"wf-1","Status":"FINISH","SmartEraseTaskResult":{"Status":"SUCCESS","Output":null}}}}`},
		{"wf-2", `{"Response":{"Status":"FINISH","WorkflowTask":{"TaskId":"wf-2","Status":"FINISH","SmartEraseTaskResult":{"Status":"SUCCESS","Output":{"Path":""}}}}}`},
		{"wf-3", `{"Response":{"Status":"FINISH","WorkflowTask":{"TaskId":"wf-3","Status":"FINISH","MediaProcessResultSet":[{"TranscodeTask":{"Status":"SUCCESS","Output":null}}]}}}`},
		{"wf-4", `{"Response":{"Status":"FINISH","WorkflowTask":{"TaskId":"wf-4","Status":"FINISH","MediaProcessResultSet":[{"TranscodeTask":{"Status":"SUCCESS","Output":{"Path":""}}}]}}}`},
	} {
		snap, err := decodeDescribeTaskDetail([]byte(tc.raw), tc.taskID, pubID)
		if snap != nil {
			t.Fatalf("expected nil snap for %s, got %+v", tc.taskID, snap)
		}
		if !errors.Is(err, relaycommon.ErrTerminalSuccessMissingOutput) {
			t.Fatalf("expected ErrTerminalSuccessMissingOutput for %s, got %v", tc.taskID, err)
		}
	}
	// ParseTaskResult raw-detail fallback must preserve ErrTerminalSuccessMissingOutput too.
	rawDirect := `{"Response":{"Status":"FINISH","WorkflowTask":{"TaskId":"mps-direct-test","Status":"FINISH","SmartEraseTaskResult":{"Status":"SUCCESS","Output":null}}}}`
	if _, err := (&TaskAdaptor{}).ParseTaskResult([]byte(rawDirect)); !errors.Is(err, relaycommon.ErrTerminalSuccessMissingOutput) {
		t.Fatalf("expected ErrTerminalSuccessMissingOutput from ParseTaskResult raw fallback, got %v", err)
	}
}

func TestMPSUpscaleAllows600sAndAppliesPerModelMarkup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := dto.ChannelSettings{
		MPSUpscale: &dto.MPSUpscaleSettings{
			Markup: 1.5,
			ModelMarkups: map[string]float64{
				ratio_setting.MPSEnhanceAnime:      2.0,
				ratio_setting.MPSSubtitleEraseMega: 1.25,
			},
		},
	}

	makeCtx := func(platform, body string) (*gin.Context, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/media-upscale/estimate", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("platform", platform)
		taskcommon.SetEstimateOnly(c)
		return c, w
	}

	makeInfo := func(modelName string) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{
			OriginModelName: modelName,
			WalletMarket:    model.WalletMarketEnterprise,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeTencent,
				ChannelBaseUrl:    tencentmps.DefaultEndpoint,
				UpstreamModelName: modelName,
				ApiKey:            "mps|ap-guangzhou|example-media-1250000000|AKIDTEST123456|SKTEST123456",
				ChannelSetting:    settings,
			},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_mps_600s_test"},
		}
	}

	// 1. 315s & 600s anime 1080p accepted with 2.0x override: 600/60 * 3.095 * 2.0 = 61.9
	for _, tc := range []struct {
		dur  float64
		want float64
	}{
		{315, (315.0 / 60.0) * 3.095 * 2.0},
		{600, 61.9},
	} {
		body := fmt.Sprintf(`{"model":"tencent-video-enhance-anime","video_url":"https://example.com/clip.mp4","upscale_factor":2,"H264_output":true,"width":854,"height":480,"duration_seconds":%g,"frame_rate":24}`, tc.dur)
		c, _ := makeCtx(string(constant.TaskPlatformMPSUpscale), body)
		info := makeInfo(ratio_setting.MPSEnhanceAnime)
		adaptor := &TaskAdaptor{}
		adaptor.Init(info)
		if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
			t.Fatalf("expected %gs MPS upscale to pass, got %+v", tc.dur, taskErr)
		}
		got := adaptor.EstimateBilling(c, info)["billable_units"]
		if math.Abs(got-tc.want) > 1e-5 {
			t.Fatalf("duration %g: expected %.6f CNY (2.0x), got %.6f", tc.dur, tc.want, got)
		}
	}

	// 2. 601s rejected
	cOver, _ := makeCtx(string(constant.TaskPlatformMPSUpscale), `{"model":"tencent-video-enhance-anime","video_url":"https://example.com/clip.mp4","upscale_factor":2,"H264_output":true,"width":854,"height":480,"duration_seconds":601,"frame_rate":24}`)
	infoOver := makeInfo(ratio_setting.MPSEnhanceAnime)
	adOver := &TaskAdaptor{}
	adOver.Init(infoOver)
	if taskErr := adOver.ValidateRequestAndSetAction(cOver, infoOver); taskErr == nil {
		t.Fatalf("expected 601s MPS upscale to be rejected")
	}

	// 3. Mega erase uses 1.25x override: 60/60 * 75.0 * 1.25 = 93.75
	cMega, _ := makeCtx(string(constant.TaskPlatformMPSSubtitleErase), `{"model":"video-subtitle-erase-mega","video_url":"https://example.com/clip.mp4","erase_method":"auto","subtitle_model":"mega","width":1920,"height":1080,"duration_seconds":60,"frame_rate":24}`)
	infoMega := makeInfo(ratio_setting.MPSSubtitleEraseMega)
	adMega := &TaskAdaptor{}
	adMega.Init(infoMega)
	if taskErr := adMega.ValidateRequestAndSetAction(cMega, infoMega); taskErr != nil {
		t.Fatalf("mega erase validate failed: %+v", taskErr)
	}
	if got := adMega.EstimateBilling(cMega, infoMega)["billable_units"]; math.Abs(got-93.75) > 1e-5 {
		t.Fatalf("expected mega erase 93.75 CNY (1.25x), got %.6f", got)
	}

	// 4. Privacy falls back to base 1.5x: 60/60 * 2.0 * 1.5 = 3.0
	cPriv, _ := makeCtx(string(constant.TaskPlatformMPSSubtitleErase), `{"model":"video-privacy-protect","video_url":"https://example.com/clip.mp4","privacy_model":"blur","privacy_targets":["face"],"width":1920,"height":1080,"duration_seconds":60,"frame_rate":24}`)
	infoPriv := makeInfo(ratio_setting.MPSPrivacyProtect)
	adPriv := &TaskAdaptor{}
	adPriv.Init(infoPriv)
	if taskErr := adPriv.ValidateRequestAndSetAction(cPriv, infoPriv); taskErr != nil {
		t.Fatalf("privacy validate failed: %+v", taskErr)
	}
	if got := adPriv.EstimateBilling(cPriv, infoPriv)["billable_units"]; math.Abs(got-3.0) > 1e-5 {
		t.Fatalf("expected privacy 3.0 CNY (1.5x fallback), got %.6f", got)
	}

	// 5. Multi-mode requests submitted via model="video-subtitle-erase" resolve markup by effective mode ID
	multiSettings := dto.ChannelSettings{
		MPSUpscale: &dto.MPSUpscaleSettings{
			Markup: 1.5,
			ModelMarkups: map[string]float64{
				ratio_setting.MPSSubtitleErase:     2.0,
				ratio_setting.MPSSubtitleEraseMega: 1.25,
				ratio_setting.MPSWatermarkErase:    1.8,
			},
		},
	}
	for _, tc := range []struct {
		name string
		body string
		want float64
	}{
		{"sub_via_std_2x", `{"model":"video-subtitle-erase","video_url":"https://example.com/clip.mp4","erase_type":"subtitle","subtitle_model":"standard","erase_method":"auto","width":1920,"height":1080,"duration_seconds":60,"frame_rate":24}`, 3.0 * 2.0},
		{"mega_via_std_1.25x", `{"model":"video-subtitle-erase","video_url":"https://example.com/clip.mp4","erase_type":"subtitle","subtitle_model":"mega","erase_method":"auto","width":1920,"height":1080,"duration_seconds":60,"frame_rate":24}`, 75.0 * 1.25},
		{"wm_via_std_1.8x", `{"model":"video-subtitle-erase","video_url":"https://example.com/clip.mp4","erase_type":"watermark","watermark_model":"advanced","erase_method":"auto","width":1920,"height":1080,"duration_seconds":60,"frame_rate":24}`, 3.0 * 1.8},
		{"priv_via_std_fallback_1.5x", `{"model":"video-subtitle-erase","video_url":"https://example.com/clip.mp4","erase_type":"privacy","privacy_model":"blur","privacy_targets":["face"],"width":1920,"height":1080,"duration_seconds":60,"frame_rate":24}`, 2.0 * 1.5},
	} {
		cMode, _ := makeCtx(string(constant.TaskPlatformMPSSubtitleErase), tc.body)
		infoMode := makeInfo(ratio_setting.MPSSubtitleErase)
		infoMode.ChannelSetting = multiSettings
		adMode := &TaskAdaptor{}
		adMode.Init(infoMode)
		if taskErr := adMode.ValidateRequestAndSetAction(cMode, infoMode); taskErr != nil {
			t.Fatalf("%s validate failed: %+v", tc.name, taskErr)
		}
		if got := adMode.EstimateBilling(cMode, infoMode)["billable_units"]; math.Abs(got-tc.want) > 1e-5 {
			t.Fatalf("%s: expected %.6f CNY, got %.6f", tc.name, tc.want, got)
		}
	}
}

func TestMPSEstimateDurationErrorUsesLocalizedDynamicLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/media-upscale/estimate", strings.NewReader(`{"model":"tencent-video-enhance-real","upscale_factor":2,"H264_output":true,"width":1920,"height":1080,"duration_seconds":650,"frame_rate":24}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("platform", string(constant.TaskPlatformMPSUpscale))
	taskcommon.SetEstimateOnly(c)

	info := &relaycommon.RelayInfo{
		OriginModelName: ratio_setting.MPSEnhanceReal,
		WalletMarket:    model.WalletMarketEnterprise,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ChannelBaseUrl:    constant.ChannelBaseURLs[constant.ChannelTypeTencent],
			UpstreamModelName: ratio_setting.MPSEnhanceReal,
			ApiKey:            "mps|ap-guangzhou|example-media-1250000000|AKIDTEST|SKTEST",
			ChannelSetting:    dto.ChannelSettings{MPSUpscale: &dto.MPSUpscaleSettings{Markup: 1.5}},
		},
	}
	ad := &TaskAdaptor{}
	ad.Init(info)
	taskErr := ad.ValidateRequestAndSetAction(c, info)
	if taskErr == nil {
		t.Fatal("expected duration error for 650s MPS upscale")
	}
	if taskErr.Code != "invalid_source_video" {
		t.Fatalf("unexpected code: %s", taskErr.Code)
	}
	if !strings.Contains(taskErr.Message, "650 秒") || !strings.Contains(taskErr.Message, "600 秒") || !strings.Contains(taskErr.Message, "10 分钟") {
		t.Fatalf("expected localized dynamic MPS limit message, got: %q", taskErr.Message)
	}
}
