package vod

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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

func vegaCatalog(t *testing.T) {
	t.Helper()
	old, enterprise := ratio_setting.VideoCatalogJSON(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(enterprise))
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))
	catalog := map[string]ratio_setting.VideoModelSpec{}
	for _, name := range []string{"seedance-2.0", "seedance-2.0-fast", "seedance-2.0-mini", "seedance-2.5"} {
		spec := ratio_setting.VideoTemplate("seedance")
		spec.ID, spec.Family, spec.SourceGroup = name, "seedance", "企业"
		spec.Label = name
		spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"480p": {Output: 46, Input: 28}, "720p": {Output: 46, Input: 28}, "1080p": {Output: 51, Input: 31}}}
		spec.Resolutions = []string{"720p", "1080p"}
		if name == "seedance-2.5" {
			spec.Resolutions = []string{"720p", "1080p", "480p"}
			spec.FrameRatioAdaptive = true
			spec.TaskTypes = []string{"auto", "reference", "edit", "extend"}
		}
		spec.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: 5, Auto: true}
		spec.Images.Max, spec.Videos.Max, spec.Audios.Max = 9, 3, 3
		spec.Audios.MaxBytes = 15 << 20
		spec.Ratios = append(spec.Ratios, "adaptive")
		spec.OutputFormats = []string{"mp4", "mov"}
		catalog[name] = spec
	}
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.ID, spec.Label = "minimax-h3", "MiniMax H3"
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"480p": {Output: .508605}, "768p": {Output: .610326}}
	spec.Resolutions = []string{"480p", "768p"}
	spec.Ratios = append(spec.Ratios, "adaptive")
	spec.Images.Max = 9
	spec.Pricing.FreeReferenceImages = 5
	catalog[spec.ID] = spec
	data, err := common.Marshal(catalog)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(data)))
}

func vegaContext(t *testing.T, name, params string) (*gin.Context, *rc.RelayInfo, *TaskAdaptor) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "https://enterprise.beefapi.com/v1/videos", strings.NewReader(`{"model":"`+name+`","prompt":"a red cube",`+params+`}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("model_mapping", common.MapToJsonStr(map[string]interface{}{name: rc.WandVideoMapping(name)}))
	info := &rc.RelayInfo{OriginModelName: name, UsingGroup: "企业", WalletMarket: model.WalletMarketEnterprise,
		TaskRelayInfo: &rc.TaskRelayInfo{PublicTaskID: "task_public"}, ChannelMeta: &rc.ChannelMeta{ChannelType: constant.ChannelTypeTencent, ApiKey: "vod|123|synthetic-id|synthetic-secret", ChannelBaseUrl: BaseURL}}
	a := &TaskAdaptor{}
	a.Init(info)
	return c, info, a
}

func TestVegaAllVersionsPreservePublicIdentityAndExplicitWireMapping(t *testing.T) {
	vegaCatalog(t)
	for _, name := range []string{"seedance-2.0", "seedance-2.5", "minimax-h3"} {
		t.Run(name, func(t *testing.T) {
			c, info, a := vegaContext(t, name, `"duration":5`)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info), "pre-mapping validation")
			require.NoError(t, helper.ModelMappedHelper(c, info, nil))
			require.Nil(t, a.ValidateRequestAndSetAction(c, info), "post-mapping validation")
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, common.DecodeJson(reader, &body))
			require.Equal(t, "wand-vega-video", body["ModelName"])
			require.Equal(t, rc.WandVideoVersion(name, info.UpstreamModelName), body["ModelVersion"])
			require.Equal(t, "task_public", body["SessionId"])
			require.Equal(t, name, info.OriginModelName)
			var ext map[string]string
			require.NoError(t, common.UnmarshalJsonStr(body["ExtInfo"].(string), &ext))
			var parameters map[string]any
			require.NoError(t, common.UnmarshalJsonStr(ext["WandVegaParameters"], &parameters))
			require.Equal(t, true, parameters["ReturnVegaUsage"])
		})
	}
}

// VOD turns the H3 soundtrack off on request, so the wire follows the caller's
// explicit choice; fal's route rejects a mute instead.
func TestVegaH3AudioFollowsExplicitChoice(t *testing.T) {
	vegaCatalog(t)
	for _, tc := range []struct{ name, params, want string }{
		{"explicit mute", `"duration":5,"generate_audio":false`, "Disabled"},
		{"explicit sound", `"duration":5,"generate_audio":true`, "Enabled"},
		{"default", `"duration":5`, "Enabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info, a := vegaContext(t, "minimax-h3", tc.params)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info), "pre-mapping validation")
			require.NoError(t, helper.ModelMappedHelper(c, info, nil))
			require.Nil(t, a.ValidateRequestAndSetAction(c, info), "post-mapping validation")
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, common.DecodeJson(reader, &body))
			out := body["OutputConfig"].(map[string]any)
			require.Equal(t, tc.want, out["AudioGeneration"])
		})
	}
}

func TestVegaSeedanceControlsReferencesAndFrozenRetailPrice(t *testing.T) {
	vegaCatalog(t)
	c, info, a := vegaContext(t, "seedance-2.5", `"duration":-1,"resolution":"720p","seed":0,"generate_audio":false,"watermark":false,"return_last_frame":true,"output_format":"mov","content":[{"type":"image_url","image_url":{"url":"https://example.com/first.png"},"role":"first_frame"},{"type":"image_url","image_url":{"url":"https://example.com/last.png"},"role":"last_frame"}]`)
	require.NoError(t, helper.ModelMappedHelper(c, info, nil))
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, common.DecodeJson(reader, &body))
	require.EqualValues(t, 0, body["Seed"])
	out := body["OutputConfig"].(map[string]any)
	require.EqualValues(t, -1, out["Duration"])
	require.Equal(t, "Disabled", out["AudioGeneration"])
	require.Equal(t, "Disabled", out["LogoAdd"])
	files := body["FileInfos"].([]any)
	require.Equal(t, "FirstFrame", files[0].(map[string]any)["Usage"])
	require.Equal(t, "LastFrame", files[1].(map[string]any)["Usage"])
	info.PriceData, err = helper.ModelPriceHelperPerCall(c, info)
	require.NoError(t, err)
	for k, v := range a.EstimateBilling(c, info) {
		info.PriceData.AddOtherRatio(k, v)
	}
	quota, err := a.EstimatePreConsumedQuota(c, info)
	require.NoError(t, err)
	native := publicPricingInfo(info)
	want, err := (&doubao.TaskAdaptor{}).EstimatePreConsumedQuota(c, native)
	require.NoError(t, err)
	require.Positive(t, quota)
	require.Equal(t, want, quota)
	require.Equal(t, 46.0/51, info.PriceData.OtherRatios["video_token_tier"])
	var ext map[string]string
	require.NoError(t, common.UnmarshalJsonStr(body["ExtInfo"].(string), &ext))
	var additional map[string]any
	require.NoError(t, common.UnmarshalJsonStr(ext["AdditionalParameters"], &additional))
	require.Equal(t, true, additional["return_last_frame"])
	require.Equal(t, "mov", additional["output_format"])
}

func TestVegaRejectsCrossMarketWrongMappingAndUnsupportedOptionsBeforeSubmission(t *testing.T) {
	vegaCatalog(t)
	for _, market := range []string{"", "domestic", "global"} {
		c, info, a := vegaContext(t, "seedance-2.0", `"duration":5`)
		info.WalletMarket = market
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
	}
	for _, params := range []string{`"duration":5,"tools":[{"type":"web_search"}]`, `"duration":5,"camera_fixed":false`, `"duration":5,"callback_url":"https://example.com/callback"`, `"duration":5,"draft":true`, `"duration":5,"image":"data:image/png;base64,AAAA"`} {
		c, info, a := vegaContext(t, "seedance-2.0", params)
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info), params)
	}
	c, info, a := vegaContext(t, "seedance-2.0", `"duration":5`)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	_, err := a.BuildRequestBody(c, info)
	require.Error(t, err, "missing explicit mapping")
	info.UpstreamModelName = rc.WandVideoPrefix + "1.5-pro"
	require.NotNil(t, a.ValidateRequestAndSetAction(c, info))

	cChain, infoChain, aChain := vegaContext(t, "seedance-2.0", `"duration":5`)
	cChain.Set("model_mapping", common.MapToJsonStr(map[string]interface{}{"seedance-2.0": "seedance-2.0-alias", "seedance-2.0-alias": rc.WandVideoPrefix + "1.0-pro"}))
	require.Nil(t, aChain.ValidateRequestAndSetAction(cChain, infoChain), "chained pre-mapping validation")
	require.NoError(t, helper.ModelMappedHelper(cChain, infoChain, nil))
	require.Nil(t, aChain.ValidateRequestAndSetAction(cChain, infoChain), "chained post-mapping validation")
	_, err = aChain.BuildRequestBody(cChain, infoChain)
	require.NoError(t, err)

	cWrongChain, infoWrongChain, aWrongChain := vegaContext(t, "seedance-2.0", `"duration":5`)
	cWrongChain.Set("model_mapping", common.MapToJsonStr(map[string]interface{}{"seedance-2.0": "seedance-2.0-alias", "seedance-2.0-alias": rc.WandVideoPrefix + "1.5-pro"}))
	taskErr := aWrongChain.ValidateRequestAndSetAction(cWrongChain, infoWrongChain)
	require.NotNil(t, taskErr, "canonical model chained to wrong version must fail pre-mapping")
	require.Equal(t, "video model has no compatible supplier route", taskErr.Message)

	cNoMap, infoNoMap, aNoMap := vegaContext(t, "seedance-2.0", `"duration":5`)
	cNoMap.Set("model_mapping", "")
	noMapErr := aNoMap.ValidateRequestAndSetAction(cNoMap, infoNoMap)
	require.NotNil(t, noMapErr, "missing channel mapping must fail pre-mapping")
	require.Equal(t, "video model has no compatible supplier route", noMapErr.Message)

	for _, disallowed := range []string{"seedance-2.0-fast", "seedance-2.0-mini", "wan3.0-video"} {
		cDisallowed, infoDisallowed, aDisallowed := vegaContext(t, disallowed, `"duration":5`)
		cDisallowed.Set("model_mapping", common.MapToJsonStr(map[string]interface{}{disallowed: rc.WandVideoPrefix + "1.0-pro"}))
		require.NotNil(t, aDisallowed.ValidateRequestAndSetAction(cDisallowed, infoDisallowed), disallowed)
	}
}

func vegaResult(version, usage string) []byte {
	return []byte(`{"Response":{"AigcVideoTask":{"TaskId":"provider-original","Status":"FINISH","Input":{"ModelName":"wand-vega-video","ModelVersion":"` + version + `","OutputConfig":{"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/output.mp4","MetaData":{"Width":1280,"Height":720,"VideoDuration":4.042,"VideoStreamSet":[{"Width":1280,"Height":720,"Fps":24}]}},{"FileUrl":"https://example.com/last.png","UsageType":"last_frame_url"}],"Usage":` + usage + `}}}}`)
}

func TestVegaPollingUsesFrozenModelAndCredentialAndPublicResponse(t *testing.T) {
	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
		require.Contains(t, r.Header.Get("Authorization"), "synthetic-id")
		var request map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &request))
		require.Equal(t, "provider-original", request["TaskId"])
		_, _ = w.Write(vegaResult("1.0-pro", `{"InputSeconds":0,"OutputSeconds":4,"TotalSeconds":4,"CompletionTokens":318000}`))
	}))
	defer server.Close()
	a := &TaskAdaptor{}
	resp, err := a.FetchTaskWithContext(context.Background(), server.URL, "vod|123|synthetic-id|synthetic-secret", map[string]any{"task_id": "provider-original", "model": rc.WandVideoPrefix + "1.0-pro"}, "")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_, err = a.ParseTaskResult(body)
	require.NoError(t, err)
	task := &model.Task{TaskID: "task_public", Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: "seedance-2.0", UpstreamModelName: rc.WandVideoPrefix + "1.0-pro"}, Data: body}
	public, err := a.ConvertToOpenAIVideo(task)
	require.NoError(t, err)
	require.Contains(t, string(public), "seedance-2.0")
	require.NotContains(t, string(public), "wand-vega")
	require.NotContains(t, string(public), "provider-original")
	require.Contains(t, string(public), `"last_frame_url":"https://example.com/last.png"`)
	require.Contains(t, string(public), `"total_tokens":86400`)
}

func TestVegaLiteUsesPublicEnterprisePricesAfterMapping(t *testing.T) {
	vegaCatalog(t)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"minimax-h3":{"video_pricing":{"mode":"seconds","rates":{"480p":{"output":1},"768p":{"output":2}},"free_reference_images":5}},"wan3.0-video":{"fixed_cny":0.405}}`))
	for _, tc := range []struct {
		name, params string
		channel      int
		factor       string
		want         float64
	}{
		{"minimax-h3", `"duration":5,"resolution":"768p"`, constant.ChannelTypeFal, "billable_units", 10},
	} {
		t.Run(tc.name+tc.params, func(t *testing.T) {
			c, info, a := vegaContext(t, tc.name, tc.params)
			require.NoError(t, helper.ModelMappedHelper(c, info, nil))
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			price, err := helper.ModelPriceHelperPerCall(c, info)
			require.NoError(t, err)
			native := publicPricingInfo(info)
			native.ChannelType = tc.channel
			original, err := helper.ModelPriceHelperPerCall(c, native)
			require.NoError(t, err)
			require.Equal(t, original, price)
			require.True(t, price.UsePrice)
			require.Positive(t, price.Quota)
			require.Equal(t, ratio_setting.EnterpriseCNYPricebookID, c.GetString("pricebook_id"))
			require.Equal(t, tc.want, a.EstimateBilling(c, info)[tc.factor])
		})
	}
}

func TestVegaH3BeefTVFrameDefaultsKeepPricingAndSourceRatio(t *testing.T) {
	vegaCatalog(t)
	c, info, a := vegaContext(t, "minimax-h3", `"seconds":"5","resolution":"480p","first_frame_url":"https://example.com/frame.png","enable_safety_checker":true,"sync_mode":false,"prompt_expansion_mode":"balanced"`)
	require.NoError(t, helper.ModelMappedHelper(c, info, nil))
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	body, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	raw, err := io.ReadAll(body)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, common.Unmarshal(raw, &result))
	require.NotContains(t, result["OutputConfig"].(map[string]any), "AspectRatio")
	require.Equal(t, "FirstFrame", result["FileInfos"].([]any)[0].(map[string]any)["Usage"])
	require.InDelta(t, 2.543025, a.EstimateBilling(c, info)["billable_units"], 0.000001)

	cPair, infoPair, aPair := vegaContext(t, "minimax-h3", `"seconds":"5","resolution":"480p","metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/start.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/end.png"}}]`)
	cPair.Set("token_site_scope", model.WalletMarketEnterprise)
	pairMapping := common.MapToJsonStr(map[string]interface{}{"minimax-h3": rc.WandVideoMapping("minimax-h3")})
	require.True(t, service.VideoChannelAllowsRequest(cPair, "企业", "minimax-h3", &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &pairMapping}))
	require.NoError(t, helper.ModelMappedHelper(cPair, infoPair, nil))
	require.Nil(t, aPair.ValidateRequestAndSetAction(cPair, infoPair))
	pairBody, err := aPair.BuildRequestBody(cPair, infoPair)
	require.NoError(t, err)
	var pairResult map[string]any
	require.NoError(t, common.DecodeJson(pairBody, &pairResult))
	require.NotContains(t, pairResult["OutputConfig"].(map[string]any), "AspectRatio")
	pairFiles := pairResult["FileInfos"].([]any)
	require.Len(t, pairFiles, 2)
	require.Equal(t, "FirstFrame", pairFiles[0].(map[string]any)["Usage"])
	require.Equal(t, "LastFrame", pairFiles[1].(map[string]any)["Usage"])
	cNativePair, infoNativePair, aNativePair := vegaContext(t, "minimax-h3", `"seconds":"5","resolution":"480p","first_frame_url":"https://example.com/start.png","last_frame_url":"https://example.com/end.png"`)
	require.NoError(t, helper.ModelMappedHelper(cNativePair, infoNativePair, nil))
	require.Nil(t, aNativePair.ValidateRequestAndSetAction(cNativePair, infoNativePair))
	require.InDelta(t, aNativePair.EstimateBilling(cNativePair, infoNativePair)["billable_units"], aPair.EstimateBilling(cPair, infoPair)["billable_units"], 0.000001)

	video, audio := wandInlineReferences(t)
	editClip := wandInline5sVideo(t)
	for _, tc := range []struct {
		model, params string
		wantRatio     string
	}{
		{"seedance-2.0", `"duration":5,"ratio":"adaptive"`, "adaptive"},
		{"seedance-2.5", `"duration":5,"ratio":"adaptive"`, "adaptive"},
		{"seedance-2.5", `"duration":5,"ratio":"16:9"`, "16:9"},
		{"seedance-2.0", `"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/start.png"}}]`, ""},
		{"seedance-2.0", `"duration":5,"ratio":"16:9","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/start.png"}}]`, "16:9"},
		{"seedance-2.5", `"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/start.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://example.com/end.png"}}]`, ""},
		{"seedance-2.5", `"duration":5,"operation":"image_to_video","ratio":"16:9","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/start.png"}}]`, ""},
		{"seedance-2.5", `"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/ref.png"}}]`, "adaptive"},
		{"seedance-2.5", `"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/ref.png"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"` + audio + `"}}]`, "adaptive"},
		{"seedance-2.5", `"duration":-1,"ratio":"adaptive","omni_reference_task_type":"edit","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"` + editClip + `"}}]`, "adaptive"},
		{"seedance-2.5", `"duration":-1,"operation":"inpaint","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"` + editClip + `"}}]`, "adaptive"},
		{"seedance-2.5", `"duration":5,"ratio":"adaptive","omni_reference_task_type":"extend","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"` + video + `"}}]`, "adaptive"},
		{"minimax-h3", `"duration":5,"resolution":"480p","aspect_ratio":"adaptive","first_frame_url":"https://example.com/start.png"`, ""},
		{"minimax-h3", `"duration":5,"resolution":"480p","aspect_ratio":"adaptive","metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/start.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/end.png"}}]`, ""},
		{"minimax-h3", `"duration":5,"resolution":"480p","reference_image_urls":["https://example.com/ref.png"]`, "adaptive"},
		{"minimax-h3", `"duration":5,"resolution":"480p","aspect_ratio":"adaptive","reference_image_urls":["https://example.com/ref.png"]`, "adaptive"},
		{"minimax-h3", `"duration":5,"resolution":"480p","aspect_ratio":"16:9","reference_image_urls":["https://example.com/ref.png"]`, "16:9"},
	} {
		cRatio, infoRatio, aRatio := vegaContext(t, tc.model, tc.params)
		require.NoError(t, helper.ModelMappedHelper(cRatio, infoRatio, nil))
		require.Nil(t, aRatio.ValidateRequestAndSetAction(cRatio, infoRatio), tc.model+tc.params)
		ratioReader, err := aRatio.BuildRequestBody(cRatio, infoRatio)
		require.NoError(t, err)
		var ratioWire map[string]any
		require.NoError(t, common.DecodeJson(ratioReader, &ratioWire))
		out := ratioWire["OutputConfig"].(map[string]any)
		if tc.wantRatio == "" {
			require.NotContains(t, out, "AspectRatio", tc.model+tc.params)
		} else {
			require.Equal(t, tc.wantRatio, out["AspectRatio"], tc.model+tc.params)
		}
	}

	for _, bad := range []string{
		`"duration":5,"ratio":"16:9","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/start.png"}}]`,
		`"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/start.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/ref.png"}}]`,
		`"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/start.png"}},{"type":"video_url","role":"reference_video","video_url":{"url":"` + video + `"}}]`,
		`"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"last_frame","image_url":{"url":"https://example.com/end.png"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"` + audio + `"}}]`,
		`"duration":-1,"ratio":"adaptive","omni_reference_task_type":"edit","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"` + video + `"}}]`,
		`"duration":-1,"ratio":"16:9","omni_reference_task_type":"edit","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"` + editClip + `"}}]`,
		`"duration":5,"ratio":"adaptive","omni_reference_task_type":"edit","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"` + editClip + `"}}]`,
		`"duration":5,"ratio":"16:9","omni_reference_task_type":"extend","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"` + video + `"}}]`,
	} {
		cBad, infoBad, aBad := vegaContext(t, "seedance-2.5", bad)
		require.NoError(t, helper.ModelMappedHelper(cBad, infoBad, nil))
		taskErr := aBad.ValidateRequestAndSetAction(cBad, infoBad)
		require.NotNil(t, taskErr, bad)
		if strings.Contains(bad, `"omni_reference_task_type":"edit"`) && strings.Contains(bad, video) {
			require.Contains(t, taskErr.Message, "第 1 个参考视频时长为 2.000 秒，视频编辑需要 4–30 秒；请裁剪或更换素材后再提交")
		}
		if strings.Contains(bad, `"role":"first_frame"`) && strings.Contains(bad, `"role":"reference_image"`) {
			require.Equal(t, "first/last frame content cannot be mixed with reference media content", taskErr.Message)
		}
		if strings.Contains(bad, `"omni_reference_task_type":"edit"`) && strings.Contains(bad, `"ratio":"16:9"`) {
			require.Equal(t, "edit requires a reference video, ratio adaptive, and duration -1", taskErr.Message)
		}
		if strings.Contains(bad, `"omni_reference_task_type":"edit"`) && strings.Contains(bad, `"duration":5`) {
			require.Equal(t, "edit requires a reference video, ratio adaptive, and duration -1", taskErr.Message)
		}
	}
	for _, secs := range []float64{1.5, 31.0} {
		cEdge, infoEdge, aEdge := vegaContext(t, "seedance-2.5", `"duration":-1,"ratio":"adaptive","omni_reference_task_type":"edit","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.com/edge.mp4"}}]`)
		cEdge.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
			"https://example.com/edge.mp4": {Width: 1280, Height: 720, DurationSeconds: secs, FrameRate: 24, VideoCodec: "avc1", SizeBytes: 4096},
		})
		require.NoError(t, helper.ModelMappedHelper(cEdge, infoEdge, nil))
		edgeErr := aEdge.ValidateRequestAndSetAction(cEdge, infoEdge)
		require.NotNil(t, edgeErr)
		require.Contains(t, edgeErr.Message, "视频编辑需要 4–30 秒；请裁剪或更换素材后再提交")
	}

	cImgAudio, infoImgAudio, aImgAudio := vegaContext(t, "seedance-2.5", `"duration":5,"ratio":"adaptive","content":[{"type":"image_url","image_url":{"url":"https://example.com/ref.png"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"`+audio+`"}}]`)
	require.NoError(t, helper.ModelMappedHelper(cImgAudio, infoImgAudio, nil))
	require.Nil(t, aImgAudio.ValidateRequestAndSetAction(cImgAudio, infoImgAudio))
	imgAudioReader, err := aImgAudio.BuildRequestBody(cImgAudio, infoImgAudio)
	require.NoError(t, err)
	var imgAudioWire map[string]any
	require.NoError(t, common.DecodeJson(imgAudioReader, &imgAudioWire))
	require.Equal(t, "Reference", imgAudioWire["FileInfos"].([]any)[0].(map[string]any)["Usage"])
	require.Equal(t, "adaptive", imgAudioWire["OutputConfig"].(map[string]any)["AspectRatio"])
}

func TestVegaH3RejectsNonDefaultSafetyAndSynchronousControls(t *testing.T) {
	vegaCatalog(t)
	for _, control := range []string{`"enable_safety_checker":false`, `"sync_mode":true`} {
		c, info, a := vegaContext(t, "minimax-h3", `"duration":5,"resolution":"480p",`+control)
		require.NoError(t, helper.ModelMappedHelper(c, info, nil))
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info), control)
	}
}

func TestVegaH3PromptExpansionMapsToDocumentedEnhancePrompt(t *testing.T) {
	vegaCatalog(t)
	for mode, want := range map[string]string{"disabled": "disable", "balanced": "enable", "quality": "enable"} {
		c, info, a := vegaContext(t, "minimax-h3", `"duration":5,"resolution":"480p","prompt_expansion_mode":"`+mode+`"`)
		require.NoError(t, helper.ModelMappedHelper(c, info, nil))
		require.Nil(t, a.ValidateRequestAndSetAction(c, info), mode)
		body, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		raw, err := io.ReadAll(body)
		require.NoError(t, err)
		var result map[string]any
		require.NoError(t, common.Unmarshal(raw, &result))
		var ext map[string]string
		require.NoError(t, common.UnmarshalJsonStr(result["ExtInfo"].(string), &ext))
		var parameters map[string]any
		require.NoError(t, common.UnmarshalJsonStr(ext["WandVegaParameters"], &parameters))
		require.Equal(t, want, parameters["EnhancePromptMode"], mode)
	}
}

func TestVegaSeedance25DraftAndDraftToFinal(t *testing.T) {
	vegaCatalog(t)
	cDraft, infoDraft, aDraft := vegaContext(t, "seedance-2.5", `"duration":5,"draft":true`)
	require.NoError(t, helper.ModelMappedHelper(cDraft, infoDraft, nil))
	require.Nil(t, aDraft.ValidateRequestAndSetAction(cDraft, infoDraft))
	reader, err := aDraft.BuildRequestBody(cDraft, infoDraft)
	require.NoError(t, err)
	var draftBody map[string]any
	require.NoError(t, common.DecodeJson(reader, &draftBody))
	outCfg := draftBody["OutputConfig"].(map[string]any)
	require.Equal(t, "480P", outCfg["Resolution"])
	var ext map[string]string
	require.NoError(t, common.UnmarshalJsonStr(draftBody["ExtInfo"].(string), &ext))
	var additional map[string]any
	require.NoError(t, common.UnmarshalJsonStr(ext["AdditionalParameters"], &additional))
	require.Equal(t, true, additional["draft"])

	cFinal, _ := gin.CreateTestContext(httptest.NewRecorder())
	cFinal.Request = httptest.NewRequest("POST", "https://enterprise.beefapi.com/v1/videos", strings.NewReader(`{"model":"seedance-2.5","resolution":"1080p","ratio":"adaptive","operation":"draft_to_final","draft_task_id":"task_public"}`))
	cFinal.Request.Header.Set("Content-Type", "application/json")
	cFinal.Set("model_mapping", common.MapToJsonStr(map[string]interface{}{"seedance-2.5": rc.WandVideoMapping("seedance-2.5")}))
	cFinal.Set("resolved_draft_task_id", "1257126417-CreateAigcVideoTask-upstream")
	cFinal.Set("draft_origin_duration_seconds", 5)
	infoFinal := &rc.RelayInfo{OriginModelName: "seedance-2.5", UsingGroup: "企业", WalletMarket: model.WalletMarketEnterprise,
		TaskRelayInfo: &rc.TaskRelayInfo{PublicTaskID: "task_final"}, ChannelMeta: &rc.ChannelMeta{ChannelType: constant.ChannelTypeTencent, ApiKey: "vod|123|synthetic-id|synthetic-secret", ChannelBaseUrl: BaseURL}}
	aFinal := &TaskAdaptor{}
	aFinal.Init(infoFinal)
	require.NoError(t, helper.ModelMappedHelper(cFinal, infoFinal, nil))
	require.Nil(t, aFinal.ValidateRequestAndSetAction(cFinal, infoFinal))
	readerFinal, err := aFinal.BuildRequestBody(cFinal, infoFinal)
	require.NoError(t, err)
	var finalBody map[string]any
	require.NoError(t, common.DecodeJson(readerFinal, &finalBody))
	require.NotContains(t, finalBody, "Prompt")
	require.NotContains(t, finalBody, "FileInfos")
	finalOut := finalBody["OutputConfig"].(map[string]any)
	require.Equal(t, "1080P", finalOut["Resolution"])
	require.NotContains(t, finalOut, "AspectRatio")
	require.NotContains(t, finalOut, "Duration")
	var extFinal map[string]string
	require.NoError(t, common.UnmarshalJsonStr(finalBody["ExtInfo"].(string), &extFinal))
	var addFinal map[string]any
	require.NoError(t, common.UnmarshalJsonStr(extFinal["AdditionalParameters"], &addFinal))
	require.Equal(t, "1257126417-CreateAigcVideoTask-upstream", addFinal["draft_task_id"])
}

func TestVegaTaskActionClassification(t *testing.T) {
	require.Equal(t, constant.TaskActionText2Video, vegaTaskAction(nil, "", ""))
	require.Equal(t, constant.TaskActionGenerate, vegaTaskAction(nil, "draft-1", ""))
	require.Equal(t, constant.TaskActionReferenceGenerate, vegaTaskAction(nil, "", "omni"))
	require.Equal(t, constant.TaskActionImage2Video, vegaTaskAction([]map[string]string{{"Category": "Image", "Usage": "FirstFrame"}}, "", ""))
	require.Equal(t, constant.TaskActionFirstTailGenerate, vegaTaskAction([]map[string]string{{"Category": "Image", "Usage": "FirstFrame"}, {"Category": "Image", "Usage": "LastFrame"}}, "", ""))
	require.Equal(t, constant.TaskActionReferenceGenerate, vegaTaskAction([]map[string]string{{"Category": "Image", "Usage": "Reference"}}, "", ""))
	require.Equal(t, constant.TaskActionReferenceGenerate, vegaTaskAction([]map[string]string{{"Category": "Video", "Usage": "Reference"}}, "", ""))
}
