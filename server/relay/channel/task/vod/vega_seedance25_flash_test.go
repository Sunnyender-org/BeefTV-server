package vod

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/doubao"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func seedance25FlashCatalog(t *testing.T) {
	t.Helper()
	old, enterprise := ratio_setting.VideoCatalogJSON(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(enterprise))
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.Family, spec.SourceGroup = "seedance-2.5-flash", "Seedance 2.5 Flash", "seedance", "企业"
	spec.Pricing = ratio_setting.VideoPricing{
		Mode: "tokens",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 46, Input: 28},
			"720p":  {Output: 46, Input: 28},
			"1080p": {Output: 31, Input: 19},
			"2k":    {Output: 21, Input: 13},
			"4k":    {Output: 11.5, Input: 7},
		},
	}
	spec.Resolutions = []string{"720p", "480p", "1080p", "2k", "4k"}
	spec.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: 5, Auto: true}
	spec.Images = ratio_setting.VideoReferenceLimits{Max: 10, MaxBytes: 30 << 20}
	spec.Videos = ratio_setting.VideoReferenceLimits{Max: 5, MaxBytes: 200 << 20, MaxTotalSeconds: 30}
	spec.Audios = ratio_setting.VideoReferenceLimits{Max: 5, MaxBytes: 15 << 20, MaxTotalSeconds: 30}
	spec.Ratios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "adaptive"}
	spec.Audio = true
	spec.AudioOnly = true
	spec.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	spec.OutputFormats = []string{"mp4", "mov"}
	spec.FrameRatioAdaptive = true
	spec.Unsupported = []string{"seed", "camera_fixed", "frames", "draft"}
	data, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{"seedance-2.5-flash": spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(data)))
}

func seedance25FlashContext(t *testing.T, mappingTarget, params string) (*gin.Context, *rc.RelayInfo, *TaskAdaptor) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "https://beeftv.cn/v1/videos", strings.NewReader(`{"model":"seedance-2.5-flash","prompt":"a sunlit bamboo path",`+params+`}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("model_mapping", common.MapToJsonStr(map[string]interface{}{"seedance-2.5-flash": mappingTarget}))
	info := &rc.RelayInfo{
		OriginModelName: "seedance-2.5-flash",
		UsingGroup:      "企业",
		WalletMarket:    model.WalletMarketEnterprise,
		TaskRelayInfo:   &rc.TaskRelayInfo{PublicTaskID: "task_flash_pub"},
		ChannelMeta: &rc.ChannelMeta{
			ChannelType:    constant.ChannelTypeTencent,
			ApiKey:         "vod|123|synthetic-id|synthetic-secret",
			ChannelBaseUrl: BaseURL,
		},
	}
	a := &TaskAdaptor{}
	a.Init(info)
	return c, info, a
}

func TestVegaSeedance25FlashConditionalRoutingAndPricing(t *testing.T) {
	seedance25FlashCatalog(t)
	videoURL := "https://example.com/ref-4s.mp4"
	refContent := `"content":[{"type":"video_url","role":"reference_video","video_url":{"url":"` + videoURL + `"}}]`

	cases := []struct {
		name           string
		mapping        string
		params         string
		hasRef         bool
		wantModelName  string
		wantVersion    string
		wantUpstream   string
		wantExtVegaKey bool
		wantHasExtInfo bool
	}{
		{
			name:           "t2v_480p_stays_wand_vega",
			mapping:        rc.WandVideoPrefix + "1.5-flash",
			params:         `"duration":4,"resolution":"480p"`,
			wantModelName:  "wand-vega-video",
			wantVersion:    "1.5-flash",
			wantUpstream:   rc.WandVideoPrefix + "1.5-flash",
			wantExtVegaKey: true,
			wantHasExtInfo: true,
		},
		{
			name:           "t2v_1080p_stays_wand_vega",
			mapping:        rc.WandVideoPrefix + "1.5-flash",
			params:         `"duration":5,"resolution":"1080p"`,
			wantModelName:  "wand-vega-video",
			wantVersion:    "1.5-flash",
			wantUpstream:   rc.WandVideoPrefix + "1.5-flash",
			wantExtVegaKey: true,
			wantHasExtInfo: true,
		},
		{
			name:           "t2v_4k_stays_wand_vega",
			mapping:        rc.WandVideoPrefix + "1.5-flash",
			params:         `"duration":5,"resolution":"4k"`,
			wantModelName:  "wand-vega-video",
			wantVersion:    "1.5-flash",
			wantUpstream:   rc.WandVideoPrefix + "1.5-flash",
			wantExtVegaKey: true,
			wantHasExtInfo: true,
		},
		{
			name:           "ref_video_480p_stays_wand_vega",
			mapping:        rc.WandVideoPrefix + "1.5-flash",
			params:         `"duration":4,"resolution":"480p",` + refContent,
			hasRef:         true,
			wantModelName:  "wand-vega-video",
			wantVersion:    "1.5-flash",
			wantUpstream:   rc.WandVideoPrefix + "1.5-flash",
			wantExtVegaKey: true,
			wantHasExtInfo: true,
		},
		{
			name:           "ref_video_720p_stays_wand_vega",
			mapping:        rc.WandVideoPrefix + "1.5-flash",
			params:         `"duration":4,"resolution":"720p",` + refContent,
			hasRef:         true,
			wantModelName:  "wand-vega-video",
			wantVersion:    "1.5-flash",
			wantUpstream:   rc.WandVideoPrefix + "1.5-flash",
			wantExtVegaKey: true,
			wantHasExtInfo: true,
		},
		{
			name:           "ref_video_1080p_switches_to_VS",
			mapping:        rc.WandVideoPrefix + "1.5-flash",
			params:         `"duration":4,"resolution":"1080p",` + refContent,
			hasRef:         true,
			wantModelName:  "VS",
			wantVersion:    "2.5-flash",
			wantUpstream:   rc.VODVS25FlashUpstream,
			wantExtVegaKey: false,
			wantHasExtInfo: false,
		},
		{
			name:           "ref_video_2k_switches_to_VS",
			mapping:        rc.WandVideoPrefix + "1.5-flash",
			params:         `"duration":4,"resolution":"2k",` + refContent,
			hasRef:         true,
			wantModelName:  "VS",
			wantVersion:    "2.5-flash",
			wantUpstream:   rc.VODVS25FlashUpstream,
			wantExtVegaKey: false,
			wantHasExtInfo: false,
		},
		{
			name:           "ref_video_4k_switches_to_VS_with_additional_params",
			mapping:        rc.WandVideoPrefix + "1.5-flash",
			params:         `"duration":-1,"resolution":"4k","ratio":"adaptive","omni_reference_task_type":"edit","return_last_frame":true,"output_format":"mov",` + refContent,
			hasRef:         true,
			wantModelName:  "VS",
			wantVersion:    "2.5-flash",
			wantUpstream:   rc.VODVS25FlashUpstream,
			wantExtVegaKey: false,
			wantHasExtInfo: true,
		},
		{
			name:           "explicit_VS_mapping_pinned_even_for_t2v_480p",
			mapping:        rc.VODVS25FlashUpstream,
			params:         `"duration":4,"resolution":"480p"`,
			wantModelName:  "VS",
			wantVersion:    "2.5-flash",
			wantUpstream:   rc.VODVS25FlashUpstream,
			wantExtVegaKey: false,
			wantHasExtInfo: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, info, a := seedance25FlashContext(t, tc.mapping, tc.params)
			if tc.hasRef {
				c.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
					videoURL: {Width: 1280, Height: 720, DurationSeconds: 4.5, FrameRate: 24, VideoCodec: "avc1", SizeBytes: 4096},
				})
			}
			// Pass 1 (pre-mapping)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			// Apply model mapping as RelayTaskSubmit does
			info.UpstreamModelName = info.OriginModelName
			require.NoError(t, helper.ModelMappedHelper(c, info, nil))
			// Pass 2 (post-mapping)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			require.Equal(t, tc.wantUpstream, info.UpstreamModelName)

			// Verify pricing & precharge work seamlessly on both routes
			priceData, err := helper.ModelPriceHelperPerCall(c, info)
			require.NoError(t, err)
			info.PriceData = priceData
			for k, v := range a.EstimateBilling(c, info) {
				info.PriceData.AddOtherRatio(k, v)
			}
			quota, err := a.EstimatePreConsumedQuota(c, info)
			require.NoError(t, err)
			require.Positive(t, quota)
			wantQuota, err := (&doubao.TaskAdaptor{}).EstimatePreConsumedQuota(c, publicPricingInfo(info))
			require.NoError(t, err)
			require.Equal(t, wantQuota, quota)

			// Verify frozen billing version matches selected upstream
			rawBilling, exists := c.Get("wand_video_billing")
			require.True(t, exists)
			billing := rawBilling.(*rc.WandVideoBilling)
			require.Equal(t, tc.wantVersion, billing.Version)
			if tc.hasRef {
				require.Equal(t, 1, billing.InputVideoCount)
				require.InDelta(t, 4.5, billing.InputVideoSeconds, 1e-6)
			} else {
				require.Equal(t, 0, billing.InputVideoCount)
			}

			// Verify wire body
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, common.DecodeJson(reader, &body))
			require.Equal(t, tc.wantModelName, body["ModelName"])
			require.Equal(t, tc.wantVersion, body["ModelVersion"])
			if !tc.wantHasExtInfo {
				require.NotContains(t, body, "ExtInfo")
			} else {
				var ext map[string]string
				require.NoError(t, common.UnmarshalJsonStr(body["ExtInfo"].(string), &ext))
				if tc.wantExtVegaKey {
					require.Contains(t, ext, "WandVegaParameters")
				} else {
					require.NotContains(t, ext, "WandVegaParameters")
					require.Contains(t, ext, "AdditionalParameters")
				}
			}
		})
	}
}

func TestVegaSeedance25FlashAudioOnlyDraftRejectionAndBoundaries(t *testing.T) {
	seedance25FlashCatalog(t)
	audioBytes, err := os.ReadFile("../../../../service/testdata/wand-reference-2s.wav")
	require.NoError(t, err)
	clipAudio := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(audioBytes)

	// Audio-only succeeds on 1.5-flash and stays on wand-vega-video/1.5-flash (no ref video).
	cAudio, infoAudio, aAudio := seedance25FlashContext(t, rc.WandVideoPrefix+"1.5-flash",
		`"duration":5,"resolution":"1080p","content":[{"type":"audio_url","role":"reference_audio","audio_url":{"url":"`+clipAudio+`"}}]`)
	require.NoError(t, helper.ModelMappedHelper(cAudio, infoAudio, nil))
	require.Nil(t, aAudio.ValidateRequestAndSetAction(cAudio, infoAudio))
	require.Equal(t, rc.WandVideoPrefix+"1.5-flash", infoAudio.UpstreamModelName)
	reader, err := aAudio.BuildRequestBody(cAudio, infoAudio)
	require.NoError(t, err)
	var audioBody map[string]any
	require.NoError(t, common.DecodeJson(reader, &audioBody))
	require.Equal(t, "wand-vega-video", audioBody["ModelName"])
	files := audioBody["FileInfos"].([]any)
	require.Len(t, files, 1)
	require.Equal(t, "Audio", files[0].(map[string]any)["Category"])

	// Draft, draft_task_id, web_search, and non-adaptive first_frame must be rejected.
	for _, bad := range []string{
		`"duration":5,"resolution":"480p","draft":true`,
		`"resolution":"720p","draft_task_id":"task_draft_1"`,
		`"duration":5,"tools":[{"type":"web_search"}]`,
		`"duration":5,"ratio":"16:9","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/a.png"}}]`,
	} {
		cBad, infoBad, aBad := seedance25FlashContext(t, rc.WandVideoPrefix+"1.5-flash", bad)
		require.NoError(t, helper.ModelMappedHelper(cBad, infoBad, nil))
		require.NotNil(t, aBad.ValidateRequestAndSetAction(cBad, infoBad), bad)
	}

	// Cross-model mapping spoofing must be rejected.
	require.Empty(t, rc.WandVideoVersion("seedance-2.5", rc.VODVS25FlashUpstream))
	require.Empty(t, rc.WandVideoVersion("seedance-2.5-flash", rc.WandVideoPrefix+"1.5-pro"))
	require.False(t, rc.IsValidWandVideoVersionForModel("seedance-2.5", "2.5-flash"))
	require.True(t, rc.IsValidWandVideoVersionForModel("seedance-2.5-flash", "1.5-flash"))
	require.True(t, rc.IsValidWandVideoVersionForModel("seedance-2.5-flash", "2.5-flash"))
}

func TestVegaSeedance25FlashResultParsingNoDraftFlagAndCleanup(t *testing.T) {
	service.InitHttpClient()

	// 1. 480P output on 1.5-flash must NOT be marked draft=true (unlike 1.5-pro).
	raw480 := `{"Response":{"AigcVideoTask":{"TaskId":"vod-flash-480","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"wand-vega-video","ModelVersion":"1.5-flash","OutputConfig":{"Resolution":"480P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/480.mp4","UsageType":"","MetaData":{"Width":854,"Height":480,"VideoDuration":4.042,"VideoStreamSet":[{"Width":854,"Height":480,"Fps":24}]}}],"Usage":{"InputSeconds":0,"OutputSeconds":4,"TotalSeconds":4}}}}}`
	task480 := &model.Task{
		TaskID:     "task_flash_480",
		Status:     model.TaskStatusSuccess,
		Properties: model.Properties{OriginModelName: "seedance-2.5-flash", UpstreamModelName: rc.WandVideoPrefix + "1.5-flash"},
		Data:       []byte(raw480),
	}
	out480, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(task480)
	require.NoError(t, err)
	require.NotContains(t, string(out480), `"draft":true`)
	require.Contains(t, string(out480), `"total_tokens":38430`)

	// 2. 1080P + ref video on VS/2.5-flash parses tokens with frozen measured seconds.
	rawVS1080 := `{"Response":{"AigcVideoTask":{"TaskId":"vod-vs-1080","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"VS","ModelVersion":"2.5-flash","FileInfos":[{"Category":"Video"}],"OutputConfig":{"Resolution":"1080P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/1080.mp4","UsageType":"","MetaData":{"Width":1920,"Height":1080,"VideoDuration":4.042,"VideoStreamSet":[{"Width":1920,"Height":1080,"Fps":24}]}}],"Usage":{"InputSeconds":4,"OutputSeconds":4,"TotalSeconds":8}}}}}`
	billingVS := &rc.WandVideoBilling{Version: "2.5-flash", InputVideoCount: 1, InputVideoSeconds: 4.042}
	aVS := &TaskAdaptor{upstream: rc.VODVS25FlashUpstream, wandBilling: billingVS}
	resVS, err := aVS.ParseTaskResult([]byte(rawVS1080))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, resVS.Status)
	require.Equal(t, model.WandVegaBillableTokens(1920, 1080, 4, 4.042), resVS.TotalTokens)

	// Mismatched upstream model name fails closed.
	aMismatch := &TaskAdaptor{upstream: rc.WandVideoPrefix + "1.5-flash", wandBilling: &rc.WandVideoBilling{Version: "1.5-flash", InputVideoCount: 1, InputVideoSeconds: 4.042}}
	_, err = aMismatch.ParseTaskResult([]byte(rawVS1080))
	require.Error(t, err)

	// 3. Failure reason sanitization strips internal supplier tokens (including raw VS / 2.5-flash / 1.5-flash).
	for _, rawMsg := range []string{
		"sv25flash upstream failed on tencent vod",
		"VS 2.5-flash request failed with internal error",
		"wand-vega 1.5-flash backend error",
	} {
		failVS := `{"Response":{"AigcVideoTask":{"TaskId":"vod-vs-fail","Status":"FINISH","ErrCode":10000,"ErrCodeExt":"InternalError","Message":"` + rawMsg + `"}}}`
		failRes, err := aVS.ParseTaskResult([]byte(failVS))
		require.NoError(t, err, rawMsg)
		require.Equal(t, model.TaskStatusFailure, failRes.Status, rawMsg)
		require.Equal(t, "视频生成失败，请保留任务编号联系支持", failRes.Reason, rawMsg)
	}

	// 4. Frozen deferred/batch body (a.vega == nil) with VS/2.5-flash still runs CreateAigcMaterial.
	createCalls := 0
	matSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-TC-Action") {
		case "CreateAigcMaterial":
			createCalls++
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"mat-task-1"}}`)
		case "DescribeTaskDetail":
			_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"mat-task-1","Status":"FINISH","ErrCode":0,"Output":{"AssetId":"asset-vs-1"}}}}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer matSrv.Close()
	aDeferred := &TaskAdaptor{baseURL: matSrv.URL, key: "vod|123|id|secret"}
	frozenBody := `{"SubAppId":123,"ModelName":"VS","ModelVersion":"2.5-flash","FileInfos":[{"Type":"Url","Category":"Video","Usage":"Reference","Url":"https://example.com/ref.mp4"}],"Prompt":"test","OutputConfig":{"StorageMode":"Temporary","Resolution":"1080P","Duration":4}}`
	deferredInfo := &rc.RelayInfo{
		OriginModelName: "seedance-2.5-flash",
		WalletMarket:    model.WalletMarketEnterprise,
		TaskRelayInfo:   &rc.TaskRelayInfo{PublicTaskID: "task_deferred_vs"},
		ChannelMeta: &rc.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			UpstreamModelName: rc.VODVS25FlashUpstream,
			IsModelMapped:     true,
		},
	}
	preparedReader, err := aDeferred.prepareMaterials(nil, deferredInfo, strings.NewReader(frozenBody))
	require.NoError(t, err)
	require.Equal(t, 1, createCalls)
	var prepared map[string]any
	require.NoError(t, common.DecodeJson(preparedReader, &prepared))
	require.Equal(t, "task_deferred_vs", prepared["SessionId"])
	preparedFiles := prepared["FileInfos"].([]any)
	require.Equal(t, "asset://asset-vs-1", preparedFiles[0].(map[string]any)["Url"])

	// 5. Flash reference-video pixel boundaries (407,696 and 8,847,360) are unified across admission and preflight.
	minPx, maxPx := rc.SeedanceReferenceVideoPixelBounds("seedance-2.5-flash", rc.VODVS25FlashUpstream, false)
	require.Equal(t, int64(407696), minPx)
	require.Equal(t, int64(8847360), maxPx)
	for _, dim := range [][2]int{{614, 664}, {4096, 2160}} {
		cDim, infoDim, aDim := seedance25FlashContext(t, rc.WandVideoPrefix+"1.5-flash",
			`"duration":4,"resolution":"1080p","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.com/dim.mp4"}}]`)
		cDim.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
			"https://example.com/dim.mp4": {Width: dim[0], Height: dim[1], DurationSeconds: 4.0, FrameRate: 24, VideoCodec: "avc1", SizeBytes: 4096},
		})
		require.NoError(t, helper.ModelMappedHelper(cDim, infoDim, nil))
		require.Nil(t, aDim.ValidateRequestAndSetAction(cDim, infoDim), "dim %v should pass", dim)
	}

	// 6. AfterTaskSettled cleans up registered materials for both 1.5-flash and VS/2.5-flash.
	for _, tc := range []struct {
		upstream, taskID, raw string
	}{
		{rc.WandVideoPrefix + "1.5-flash", "vod-flash-480", raw480},
		{rc.VODVS25FlashUpstream, "vod-vs-1080", rawVS1080},
	} {
		deleted := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-TC-Action") == "DeleteAigcMaterial" {
				deleted = true
			}
			_, _ = io.WriteString(w, `{"Response":{}}`)
		}))
		aClean := &TaskAdaptor{baseURL: srv.URL, key: "vod|123|id|secret"}
		aClean.AfterTaskSettled(&model.Task{
			TaskID:      "task_owner_flash",
			Status:      model.TaskStatusSuccess,
			Data:        []byte(tc.raw),
			Properties:  model.Properties{OriginModelName: "seedance-2.5-flash", UpstreamModelName: tc.upstream},
			PrivateData: model.TaskPrivateData{UpstreamTaskID: tc.taskID},
		})
		srv.Close()
		require.True(t, deleted, tc.upstream)
	}
}
