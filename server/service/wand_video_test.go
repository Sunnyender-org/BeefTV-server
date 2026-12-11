package service

import (
	"bytes"
	"encoding/base64"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWandRoutesUseValidatedEnterpriseMarketAndExactMapping(t *testing.T) {
	for _, name := range []string{"seedance-2.0", "seedance-2.5", "seedance-2.5-flash", "minimax-h3"} {
		mapping := common.MapToJsonStr(map[string]interface{}{name: rc.WandVideoMapping(name)})
		ch := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &mapping}
		for _, market := range []string{"enterprise", "domestic", "global", ""} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"`+name+`","prompt":"cube","duration":5}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("token_site_scope", market)
			require.Equal(t, market == "enterprise", VideoChannelAllowsRequest(c, "企业", name, ch), name+market)
		}
	}
	chained := common.MapToJsonStr(map[string]interface{}{"seedance-2.0": "seedance-2.0-alias", "seedance-2.0-alias": rc.WandVideoPrefix + "1.0-pro"})
	chChained := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &chained}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.0","prompt":"cube","duration":5}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("token_site_scope", "enterprise")
	require.True(t, VideoChannelAllowsRequest(c, "企业", "seedance-2.0", chChained))

	wrongChain := common.MapToJsonStr(map[string]interface{}{"seedance-2.0": "seedance-2.0-alias", "seedance-2.0-alias": rc.WandVideoPrefix + "1.5-pro"})
	require.False(t, VideoChannelAllowsRequest(c, "企业", "seedance-2.0", &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &wrongChain}))
	for _, disallowed := range []string{"seedance-2.0-fast", "seedance-2.0-mini", "wan3.0-video"} {
		disallowedMap := common.MapToJsonStr(map[string]interface{}{disallowed: rc.WandVideoPrefix + "1.0-pro"})
		require.False(t, VideoChannelAllowsRequest(c, "企业", disallowed, &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &disallowedMap}), disallowed)
	}
	handled, allowed := wandVideoAllowsRequest(c, "seedance-2.0", &model.Channel{Type: constant.ChannelTypeTencent})
	require.False(t, handled)
	require.False(t, allowed)

	// Explicit vod/VS/2.5-flash mapping is accepted only for seedance-2.5-flash in enterprise market.
	vsMap := common.MapToJsonStr(map[string]interface{}{"seedance-2.5-flash": rc.VODVS25FlashUpstream})
	chVS := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &vsMap}
	cVS, _ := gin.CreateTestContext(httptest.NewRecorder())
	cVS.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.5-flash","prompt":"cube","duration":5}`))
	cVS.Request.Header.Set("Content-Type", "application/json")
	cVS.Set("token_site_scope", "enterprise")
	require.True(t, VideoChannelAllowsRequest(cVS, "企业", "seedance-2.5-flash", chVS))

	vsWrong := common.MapToJsonStr(map[string]interface{}{"seedance-2.5": rc.VODVS25FlashUpstream})
	require.False(t, VideoChannelAllowsRequest(cVS, "企业", "seedance-2.5", &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &vsWrong}))

	// Audio-only is accepted on seedance-2.5-flash while draft and >20 references are rejected.
	audioBytes, err := os.ReadFile("testdata/wand-reference-2s.wav")
	require.NoError(t, err)
	clipAudio := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(audioBytes)
	flashMap := common.MapToJsonStr(map[string]interface{}{"seedance-2.5-flash": rc.WandVideoMapping("seedance-2.5-flash")})
	chFlash := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &flashMap}
	cAudioOnly, _ := gin.CreateTestContext(httptest.NewRecorder())
	cAudioOnly.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.5-flash","prompt":"sing","duration":5,"content":[{"type":"audio_url","role":"reference_audio","audio_url":{"url":"`+clipAudio+`"}}]}`))
	cAudioOnly.Request.Header.Set("Content-Type", "application/json")
	cAudioOnly.Set("token_site_scope", "enterprise")
	require.True(t, VideoChannelAllowsRequest(cAudioOnly, "企业", "seedance-2.5-flash", chFlash))

	for _, bad := range []string{
		`{"model":"seedance-2.5-flash","prompt":"cube","duration":5,"draft":true}`,
		`{"model":"seedance-2.5-flash","operation":"draft_to_final","draft_task_id":"task_123"}`,
	} {
		cBad, _ := gin.CreateTestContext(httptest.NewRecorder())
		cBad.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(bad))
		cBad.Request.Header.Set("Content-Type", "application/json")
		cBad.Set("token_site_scope", "enterprise")
		require.False(t, VideoChannelAllowsRequest(cBad, "企业", "seedance-2.5-flash", chFlash), bad)
	}
}

func TestWandUnsupportedRequestsRemainOnOriginalSupplier(t *testing.T) {
	for _, tc := range []struct{ name, params string }{
		{"seedance-2.0", `"tools":[{"type":"web_search"}]`},
		{"seedance-2.0", `"camera_fixed":false`},
		{"seedance-2.0", `"duration":30`},
		{"seedance-2.0", `"image":"data:image/png;base64,AAAA"`},
		{"seedance-2.5", `"content":[{"type":"video_url","video_url":{"url":"https://example.com/ref.mp4"},"role":"reference_video"}]`},
		{"minimax-h3", `"reference_conditions":[{"type":"image","url":"https://example.com/a.png"}]`},
		{"minimax-h3", `"seed":0`},
		{"minimax-h3", `"enable_safety_checker":false`},
		{"minimax-h3", `"sync_mode":true`},
		{"minimax-h3", `"enable_safety_checker":"true"`},
		{"minimax-h3", `"metadata":{"sync_mode":true}`},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("token_site_scope", "enterprise")
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"`+tc.name+`","prompt":"cube",`+tc.params+`}`))
		c.Request.Header.Set("Content-Type", "application/json")
		mapping := common.MapToJsonStr(map[string]interface{}{tc.name: rc.WandVideoMapping(tc.name)})
		ch := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &mapping}
		require.False(t, VideoChannelAllowsRequest(c, "企业", tc.name, ch), tc.params)
	}
}

func TestWandH3BeefTVMixedInlineReferencesRemainEligible(t *testing.T) {
	video, err := os.ReadFile("testdata/wand-reference-2s.mp4")
	require.NoError(t, err)
	audio, err := os.ReadFile("testdata/wand-reference-2s.wav")
	require.NoError(t, err)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("token_site_scope", "enterprise")
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"minimax-h3","duration":14,"resolution":"768P","reference_image_urls":["https://example.com/face.png"],"reference_video_urls":["data:video/mp4;base64,`+base64.StdEncoding.EncodeToString(video)+`"],"reference_audio_urls":["data:audio/wav;base64,`+base64.StdEncoding.EncodeToString(audio)+`"],"enable_safety_checker":true,"sync_mode":false,"prompt_expansion_mode":"balanced"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	mapping := common.MapToJsonStr(map[string]interface{}{"minimax-h3": rc.WandVideoMapping("minimax-h3")})
	require.True(t, VideoChannelAllowsRequest(c, "企业", "minimax-h3", &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &mapping}))

	oldCatalog, oldPricebook := ratio_setting.VideoCatalogJSON(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldPricebook))
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Family, spec.SourceGroup, spec.Label = "seedance-2.5", "seedance", "企业", "seedance-2.5"
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"480p": {Output: 46, Input: 28}, "720p": {Output: 46, Input: 28}, "1080p": {Output: 51, Input: 31}}}
	spec.Resolutions = []string{"720p", "1080p", "480p"}
	spec.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: 5, Auto: true}
	spec.Images.Max, spec.Videos.Max, spec.Audios.Max = 30, 10, 10
	spec.Audios.MaxBytes = 15 << 20
	spec.Ratios = append(spec.Ratios, "adaptive")
	spec.FrameRatioAdaptive = true
	spec.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	spec.OutputFormats = []string{"mp4", "mov"}
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{"seedance-2.5": spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))

	video5s, err := os.ReadFile("testdata/wand-reference-5s.mp4")
	require.NoError(t, err)
	clip2s := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(video)
	clip5s := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(video5s)
	clipAudio := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(audio)

	proMap := common.MapToJsonStr(map[string]interface{}{"seedance-2.5": rc.WandVideoMapping("seedance-2.5")})
	proCh := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &proMap}
	allowsPro := func(params string) bool {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Set("token_site_scope", "enterprise")
		ctx.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.5","prompt":"edit",`+params+`}`))
		ctx.Request.Header.Set("Content-Type", "application/json")
		return VideoChannelAllowsRequest(ctx, "企业", "seedance-2.5", proCh)
	}

	// Universal Seedance parameter/duration errors stay on Tencent WAND so the
	// request fails with an actionable 400 validation message instead of 503 无可用渠道.
	require.True(t, allowsPro(`"duration":-1,"ratio":"adaptive","omni_reference_task_type":"edit","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"`+clip2s+`"}}]`))
	require.True(t, allowsPro(`"duration":-1,"ratio":"adaptive","omni_reference_task_type":"edit","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"`+clip5s+`"}}]`))
	for _, op := range []string{"inpaint", "replace_element", "style_transfer"} {
		require.True(t, allowsPro(`"duration":-1,"operation":"`+op+`","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"`+clip5s+`"}}]`), op+" 5s")
		require.True(t, allowsPro(`"duration":-1,"operation":"`+op+`","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"`+clip2s+`"}}]`), op+" 2s")
		require.True(t, allowsPro(`"duration":5,"operation":"`+op+`","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"`+clip5s+`"}}]`), op+" fixed duration")
	}
	require.True(t, allowsPro(`"duration":5,"operation":"extend","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"`+clip2s+`"}}]`))
	require.True(t, allowsPro(`"duration":5,"operation":"extend","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"`+clip5s+`"}}]`))
	require.True(t, allowsPro(`"seconds":"5","image_urls":["https://example.com/ref.png"],"audio_urls":["`+clipAudio+`"]`))
	require.True(t, allowsPro(`"duration":5,"operation":"extend","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/ref.png"}}]`))
	require.True(t, allowsPro(`"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/start.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.com/ref.png"}}]`))
	require.True(t, allowsPro(`"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.com/start.png"}},{"type":"video_url","role":"reference_video","video_url":{"url":"`+clip2s+`"}}]`))
	require.True(t, allowsPro(`"duration":5,"ratio":"adaptive","content":[{"type":"image_url","role":"last_frame","image_url":{"url":"https://example.com/end.png"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"`+clipAudio+`"}}]`))
	// Supplier-specific incompatibilities still route away from Tencent WAND.
	require.False(t, allowsPro(`"duration":5,"callback_url":"https://example.com/hook"`))
	require.False(t, allowsPro(`"operation":"draft_to_final","draft_task_id":"cgt-20261113-ark"`))

	pro20Map := common.MapToJsonStr(map[string]interface{}{"seedance-2.0": rc.WandVideoMapping("seedance-2.0")})
	pro20Ch := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &pro20Map}
	for _, op := range []string{"inpaint", "extend", "draft_to_final"} {
		ctx20, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx20.Set("token_site_scope", "enterprise")
		ctx20.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.0","prompt":"edit","duration":-1,"operation":"`+op+`","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"`+clip5s+`"}}]}`))
		ctx20.Request.Header.Set("Content-Type", "application/json")
		require.False(t, VideoChannelAllowsRequest(ctx20, "企业", "seedance-2.0", pro20Ch), op)
	}

	// <2s and >30s edit clips also stay on Tencent WAND during admission and get
	// rejected with explicit 4–30s Chinese copy instead of 503 无可用渠道.
	for _, secs := range []float64{1.5, 31.0} {
		ctxOut, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctxOut.Set("token_site_scope", "enterprise")
		ctxOut.Set("measured_reference_video_metadata", map[string]ReferenceVideoMetadata{
			"https://example.com/edge.mp4": {Width: 1280, Height: 720, DurationSeconds: secs, FrameRate: 24, VideoCodec: "avc1", SizeBytes: 4096},
		})
		ctxOut.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.5","prompt":"edit","duration":-1,"operation":"inpaint","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.com/edge.mp4"}}]}`))
		ctxOut.Request.Header.Set("Content-Type", "application/json")
		require.True(t, VideoChannelAllowsRequest(ctxOut, "企业", "seedance-2.5", proCh))
		require.ErrorContains(t, ValidateWandEditVideoDuration(ctxOut, []map[string]string{{"Category": "Video", "Url": "https://example.com/edge.mp4"}}), "视频编辑需要 4–30 秒")
	}
	ctxTotal, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctxTotal.Set("measured_reference_video_metadata", map[string]ReferenceVideoMetadata{
		"https://example.com/20s.mp4": {Width: 1280, Height: 720, DurationSeconds: 20, FrameRate: 24, VideoCodec: "avc1", SizeBytes: 4096},
	})
	require.ErrorContains(t, ValidateWandEditVideoDuration(ctxTotal, []map[string]string{
		{"Category": "Video", "Url": "https://example.com/20s.mp4"},
		{"Category": "Video", "Url": "https://example.com/20s.mp4"},
	}), "参考视频总时长为 40.000 秒，当前模型最多支持 30 秒")

	editCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	editCtx.Request = httptest.NewRequest("POST", "/v1/videos", nil)
	refs2s := []map[string]string{{"Category": "Video", "Url": clip2s}}
	_, err = WandVideoReferenceBilling(editCtx, "1.5-pro", refs2s)
	require.NoError(t, err)
	err = ValidateWandEditVideoDuration(editCtx, refs2s)
	require.ErrorContains(t, err, "第 1 个参考视频时长为 2.000 秒，视频编辑需要 4–30 秒；请裁剪或更换素材后再提交")
}

func TestWandH3ContentReferencesUseSameAdmissionAsGroupedArrays(t *testing.T) {
	video, err := os.ReadFile("testdata/wand-reference-2s.mp4")
	require.NoError(t, err)
	unsupported := bytes.ReplaceAll(video, []byte("avc1"), []byte("mp4v"))
	require.NotEqual(t, video, unsupported)
	for _, content := range []bool{false, true} {
		for _, valid := range []bool{false, true} {
			data := unsupported
			if valid {
				data = video
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set("token_site_scope", "enterprise")
			source := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(data)
			fields := map[string]any{"reference_video_urls": []any{source}}
			if content {
				fields = map[string]any{"content": []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": source}}}}
			}
			fields["model"], fields["duration"], fields["resolution"] = "minimax-h3", 5, "480p"
			body, err := common.Marshal(fields)
			require.NoError(t, err)
			c.Request = httptest.NewRequest("POST", "/v1/video/generations", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			// The previous H3 parser accepts this duration-valid MP4, while
			// Tencent requires H264/H265. Admission must preserve that fallback.
			_, err = MeasureReferenceVideo(c.Request.Context(), data)
			require.NoError(t, err)
			mapping := common.MapToJsonStr(map[string]any{"minimax-h3": rc.WandVideoMapping("minimax-h3")})
			require.Equal(t, valid, VideoChannelAllowsRequest(c, "企业", "minimax-h3", &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &mapping}))
		}
	}
}

func TestWandH3AcceptsBeefTVDefaultControlsOnBothVideoInterfaces(t *testing.T) {
	for _, path := range []string{"/v1/videos", "/v1/video/generations"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("token_site_scope", "enterprise")
		c.Request = httptest.NewRequest("POST", path, strings.NewReader(`{"model":"minimax-h3","prompt":"An adult smiles gently","seconds":"5","resolution":"480p","first_frame_url":"https://example.com/adult.jpg","enable_safety_checker":true,"sync_mode":false,"prompt_expansion_mode":"balanced"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		mapping := common.MapToJsonStr(map[string]interface{}{"minimax-h3": rc.WandVideoMapping("minimax-h3")})
		ch := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &mapping}
		require.True(t, VideoChannelAllowsRequest(c, "企业", "minimax-h3", ch), path)
	}
}

func TestWandH3InlineImagesRemainEligibleButOtherInlineMediaDoNot(t *testing.T) {
	for _, tc := range []struct {
		source  string
		allowed bool
	}{{"data:image/png;base64,AQID", true}, {"data:video/mp4;base64,AQID", false}, {"asset://someone-else", false}} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("token_site_scope", "enterprise")
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"minimax-h3","prompt":"smile","first_frame_url":"`+tc.source+`"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		mapping := common.MapToJsonStr(map[string]interface{}{"minimax-h3": rc.WandVideoMapping("minimax-h3")})
		require.Equal(t, tc.allowed, VideoChannelAllowsRequest(c, "企业", "minimax-h3", &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &mapping}))
	}
}

// VOD exposes prompt expansion as EnhancePrompt on/off only. The fal dial is a
// mapping detail, never a reason to move an otherwise eligible request off the
// enterprise Tencent route.
func TestWandH3PromptExpansionModesKeepTencentRoute(t *testing.T) {
	for _, mode := range []string{"disabled", "balanced", "quality"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("token_site_scope", "enterprise")
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"minimax-h3","prompt":"cube","duration":15,"resolution":"768p","enable_safety_checker":true,"sync_mode":false,"prompt_expansion_mode":"`+mode+`"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		mapping := common.MapToJsonStr(map[string]interface{}{"minimax-h3": rc.WandVideoMapping("minimax-h3")})
		ch := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &mapping}
		require.True(t, VideoChannelAllowsRequest(c, "企业", "minimax-h3", ch), mode)
	}
	// Controls VOD cannot express keep their original supplier.
	for _, params := range []string{
		`"prompt_expansion_mode":"quality","target_audio_url":"https://example.com/a.mp3"`,
		`"prompt_expansion_mode":"quality","reference_conditions":[{"type":"image","url":"https://example.com/a.png"}]`,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("token_site_scope", "enterprise")
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"minimax-h3","prompt":"cube","duration":5,"resolution":"480p",`+params+`}`))
		c.Request.Header.Set("Content-Type", "application/json")
		mapping := common.MapToJsonStr(map[string]interface{}{"minimax-h3": rc.WandVideoMapping("minimax-h3")})
		ch := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &mapping}
		require.False(t, VideoChannelAllowsRequest(c, "企业", "minimax-h3", ch), params)
	}
}

// VOD documents no prompt length for CreateAigcVideoTask and has accepted long
// prompts, so a length the gateway merely guessed at must never move a request
// off the enterprise Tencent route.
func TestWandH3LongPromptKeepsTencentRoute(t *testing.T) {
	long := strings.Repeat("镜", 12000)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("token_site_scope", "enterprise")
	body, err := common.Marshal(map[string]any{"model": "minimax-h3", "prompt": long, "duration": 5, "resolution": "480p"})
	require.NoError(t, err)
	c.Request = httptest.NewRequest("POST", "/v1/videos", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	mapping := common.MapToJsonStr(map[string]interface{}{"minimax-h3": rc.WandVideoMapping("minimax-h3")})
	ch := &model.Channel{Type: constant.ChannelTypeTencent, ModelMapping: &mapping}
	require.True(t, VideoChannelAllowsRequest(c, "企业", "minimax-h3", ch))
}
