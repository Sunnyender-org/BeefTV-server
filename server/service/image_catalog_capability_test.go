package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
	"time"
)

func TestImageCatalogCapabilitiesUseMappedUpstreamGroupAndDeclaredOpaqueModel(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old; conn.Close() })
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}))
	custom := dto.ImageCapabilityConfig{References: dto.ImageReferenceConfig{PromptMaxChars: 900, MaxImages: 0, MaxImageBytes: 123}, Size: dto.ImageSizeConfig{Parameter: "size", Values: []string{"1400x1400"}, Default: "1400x1400"}, Quality: dto.ImageQualityConfig{Values: []string{}, Default: "auto"}, MaxOutputs: 2}
	settings, _ := common.Marshal(dto.ChannelSettings{ImageCapabilities: map[string]dto.ImageCapabilityConfig{"unseen-supplier-id": custom}})
	mjRouteSettings, _ := common.Marshal(dto.ChannelSettings{ImageRoutes: map[string][]dto.ImageRoute{"mj-route-ratios": {{UpstreamModel: "vod/MJ/v8.2", Qualities: []string{"default"}, Sizes: []string{"1:1", "16:9"}, Operations: []string{"generate"}, MaxOutputs: 4}}}})
	mjLegacy2KRouteSettings, _ := common.Marshal(dto.ChannelSettings{ImageRoutes: map[string][]dto.ImageRoute{"mj-legacy-2k-route": {{UpstreamModel: "vod/MJ/v8.2", Qualities: []string{"default"}, Sizes: []string{"3360x1440"}, Operations: []string{"generate"}, MaxOutputs: 4}}}})
	ogFixed2KAutoRouteSettings, _ := common.Marshal(dto.ChannelSettings{ImageRoutes: map[string][]dto.ImageRoute{"og-route-2k-auto": {{UpstreamModel: "vod/OG/image2.6_high/2K", Qualities: []string{"high"}, Sizes: []string{"2048x2048", "auto"}, Operations: []string{"generate"}, MaxOutputs: 1}}}})
	for _, row := range []struct {
		id, typ, status               int
		name, group, mapping, setting string
		cooldown                      int64
	}{
		{1, constant.ChannelTypeTencent, 1, "audit-opaque-20261029", "member", `{"audit-opaque-20261029":"hy-image-v3"}`, `{}`, 0},
		{2, constant.ChannelTypeOpenAI, 1, "unseen-supplier-id", "member", `{}`, string(settings), 0},
		{3, constant.ChannelTypeVolcEngine, 1, "secret-model", "other", `{"secret-model":"dola-seedream-5-0-flash-260915"}`, `{}`, 0},
		{4, constant.ChannelTypeTencent, 2, "disabled", "member", `{"disabled":"hy-image-v3"}`, `{}`, 0},
		{5, constant.ChannelTypeTencent, 1, "cooling", "member", `{"cooling":"hy-image-v3"}`, `{}`, time.Now().Add(time.Hour).Unix()},
		{6, constant.ChannelTypeTencent, 1, "gpt-image-2.6-sunburst", "member", `{"gpt-image-2.6-sunburst":"vod/OG/image2.6_sunburst"}`, `{}`, 0},
		{7, constant.ChannelTypeVolcEngine, 1, "dola-seedream-5-5-261028", "member", `{}`, `{}`, 0},
		{20, constant.ChannelTypeVolcEngine, 1, "dola-seedream-5-5-261028", "member", `{}`, `{}`, 0},
		{8, constant.ChannelTypeTencent, 1, "midjourney-v8.2", "member", `{"midjourney-v8.2":"vod/MJ/v8.2"}`, `{}`, 0},
		{9, constant.ChannelTypeTencent, 1, "midjourney-v8.2", "member", `{"midjourney-v8.2":"vod/MJ/v8.2"}`, `{}`, 0},
		{10, constant.ChannelTypeTencent, 1, "mj-route-ratios", "member", `{}`, string(mjRouteSettings), 0},
		{11, constant.ChannelTypeTencent, 1, "gpt-image-2.5-flare", "member", `{"gpt-image-2.5-flare":"vod/OG/image2.5_flare"}`, `{}`, 0},
		{12, constant.ChannelTypeTencent, 1, "gpt-image-2.6-fixed-2k", "member", `{"gpt-image-2.6-fixed-2k":"vod/OG/image2.6_high/2K"}`, `{}`, 0},
		{13, constant.ChannelTypeVolcEngine, 1, "seedream-5-0-260128", "member", `{}`, `{}`, 0},
		{14, constant.ChannelTypeTencent, 1, "mj-legacy-2k-route", "member", `{}`, string(mjLegacy2KRouteSettings), 0},
		{15, constant.ChannelTypeTencent, 1, "gpt-image-2.6-fixed-1k", "member", `{"gpt-image-2.6-fixed-1k":"vod/OG/image2.6_high/1K"}`, `{}`, 0},
		{16, constant.ChannelTypeTencent, 1, "gpt-image-2-legacy", "member", `{"gpt-image-2-legacy":"vod/OG/image2"}`, `{}`, 0},
		{17, constant.ChannelTypeTencent, 1, "tokenhub-og-26", "member", `{"tokenhub-og-26":"custom-model-og-v2.6-f"}`, `{}`, 0},
		{18, constant.ChannelTypeTencent, 1, "og-route-2k-auto", "member", `{}`, string(ogFixed2KAutoRouteSettings), 0},
		{19, constant.ChannelTypeVolcEngine, 1, "dola-seedream-5-0-pro-260628", "member", `{}`, `{}`, 0},
	} {
		mapping, setting := row.mapping, row.setting
		require.NoError(t, db.Create(&model.Channel{Id: row.id, Type: row.typ, Status: row.status, Models: row.name, Group: row.group, ModelMapping: &mapping, Setting: &setting, CooldownUntil: row.cooldown}).Error)
		require.NoError(t, db.Create(&model.Ability{Model: row.name, Group: row.group, ChannelId: row.id, Enabled: true}).Error)
	}
	caps, err := ResolveImageCatalogCapabilities([]string{"member"})
	require.NoError(t, err)
	require.Len(t, caps, 15)
	seedream55 := caps["dola-seedream-5-5-261028"]
	require.Equal(t, []string{"1K", "1.5K", "2K"}, seedream55.Size.Values)
	require.Equal(t, []string{"1K", "1.5K", "2K"}, seedream55.Size.Tiers)
	require.Equal(t, int64(921600), seedream55.Size.MinPixels)
	require.Equal(t, int64(4624220), seedream55.Size.MaxPixels)
	require.Equal(t, dto.SeedreamSizePresets("5.5"), seedream55.Size.Presets)

	seedream50Lite := caps["seedream-5-0-260128"]
	require.NotNil(t, seedream50Lite)
	require.Equal(t, []string{"2K", "3K", "4K"}, seedream50Lite.Size.Tiers)
	require.Equal(t, int64(3686400), seedream50Lite.Size.MinPixels)
	require.Equal(t, int64(16777216), seedream50Lite.Size.MaxPixels)
	require.Equal(t, 1, seedream55.MaxOutputs)
	require.Equal(t, 10, seedream55.References.MaxImages)
	require.True(t, seedream55.TransparentBackground.Supported)
	require.NotNil(t, seedream55.Background)
	require.True(t, seedream55.Background.Supported)
	require.Equal(t, []string{"auto", "transparent", "opaque"}, seedream55.Background.Values)
	require.Equal(t, "auto", seedream55.Background.Default)
	require.False(t, seedream55.Background.RequiresAlphaInputImage)
	require.Nil(t, seedream50Lite.Background)
	seedream50Pro := caps["dola-seedream-5-0-pro-260628"]
	require.NotNil(t, seedream50Pro)
	require.NotNil(t, seedream50Pro.Background)
	require.Equal(t, []string{"transparent", "opaque"}, seedream50Pro.Background.Values)
	require.Equal(t, "opaque", seedream50Pro.Background.Default)
	require.True(t, seedream50Pro.Background.RequiresAlphaInputImage)
	require.False(t, seedream55.SequentialGeneration.Supported)
	require.Equal(t, []string{"png", "jpeg"}, seedream55.OutputFormat.Values)
	require.Equal(t, "png", seedream55.OutputFormat.Default)
	require.Contains(t, seedream55.Controls, "layer_decomposition")
	require.Contains(t, seedream55.Controls, "layer_decomposition_options.max_images")
	require.Contains(t, seedream55.Controls, "layer_decomposition_options.text_recognition")
	require.Contains(t, seedream55.Controls, "watermark")
	require.Contains(t, seedream55.Controls, "optimize_prompt_options.mode")
	require.NotNil(t, seedream55.DirectDelivery)
	require.True(t, seedream55.DirectDelivery.Supported)
	require.Nil(t, caps["audit-opaque-20261029"].DirectDelivery)
	require.Nil(t, caps["unseen-supplier-id"].DirectDelivery)
	require.Nil(t, caps["gpt-image-2.6-sunburst"].DirectDelivery)
	require.Nil(t, caps["midjourney-v8.2"].DirectDelivery)
	require.Nil(t, caps["mj-route-ratios"].DirectDelivery)

	hy := caps["audit-opaque-20261029"]
	require.Equal(t, 3, hy.References.MaxImages)
	require.Equal(t, "1024x1024", hy.Size.Default)
	require.Equal(t, []string{"1K"}, hy.Size.Tiers)
	require.Equal(t, dto.HunyuanImageV3MinPixels, hy.Size.MinPixels)
	require.Equal(t, dto.HunyuanImageV3MaxPixels, hy.Size.MaxPixels)
	require.Equal(t, dto.HunyuanImageV3SizePresets(), hy.Size.Presets)
	require.Contains(t, hy.Size.Values, "auto")
	require.Contains(t, hy.Size.Values, "576x1344")
	require.Equal(t, 16, hy.Controls["footnote"].MaxChars)
	require.Contains(t, hy.Controls, "revise")
	require.Contains(t, hy.Controls, "seed")

	require.Equal(t, 0, caps["unseen-supplier-id"].References.MaxImages)
	require.Zero(t, caps["unseen-supplier-id"].References.MaxImageBytes)
	require.Equal(t, "1400x1400", caps["unseen-supplier-id"].Size.Default)
	require.Empty(t, caps["unseen-supplier-id"].Size.Tiers)

	gpt26 := caps["gpt-image-2.6-sunburst"]
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, gpt26.Quality.Values)
	require.Equal(t, "medium", gpt26.Quality.Default)
	require.Len(t, gpt26.Size.Presets, 31)
	require.Equal(t, []string{"1K", "2K", "4K"}, gpt26.Size.Tiers)
	require.Equal(t, dto.TencentOGImageMinPixels, gpt26.Size.MinPixels)
	require.Equal(t, dto.TencentOGImageMaxPixels, gpt26.Size.MaxPixels)
	require.Contains(t, gpt26.Size.Values, "auto")
	require.Contains(t, gpt26.Size.Values, "1536x864")
	require.Contains(t, gpt26.Size.Values, "2560x1440")
	require.Contains(t, gpt26.Size.Values, "3840x2160")
	require.Equal(t, []string{"png", "jpeg", "gif", "svg"}, gpt26.OutputFormat.Values)
	require.Equal(t, "png", gpt26.OutputFormat.Default)
	require.NotNil(t, gpt26.Background)
	require.Equal(t, []string{"auto", "transparent", "opaque"}, gpt26.Background.Values)
	require.Equal(t, "auto", gpt26.Background.Default)
	require.Contains(t, gpt26.Controls, "complexity")
	require.Equal(t, map[string]any{"output_format": "gif"}, gpt26.Controls["frame_count"].VisibleWhen)
	require.Equal(t, map[string]any{"output_format": "gif"}, gpt26.Controls["frame_duration_ms"].VisibleWhen)
	require.Equal(t, map[string]any{"output_format": "svg"}, gpt26.Controls["svg.reasoning.effort"].VisibleWhen)

	gpt25 := caps["gpt-image-2.5-flare"]
	require.Len(t, gpt25.Size.Presets, 31)
	require.Contains(t, gpt25.Size.Values, "auto")
	require.Equal(t, []string{"1K", "2K", "4K"}, gpt25.Size.Tiers)
	require.Equal(t, []string{"png", "jpeg"}, gpt25.OutputFormat.Values)
	require.NotNil(t, gpt25.Background)
	require.Equal(t, []string{"auto", "transparent", "opaque"}, gpt25.Background.Values)
	require.Nil(t, hy.Background)
	require.Empty(t, gpt25.Controls)

	gpt26Fixed2K := caps["gpt-image-2.6-fixed-2k"]
	require.Len(t, gpt26Fixed2K.Size.Presets, 11)
	require.NotContains(t, gpt26Fixed2K.Size.Values, "auto")

	gpt26Fixed1K := caps["gpt-image-2.6-fixed-1k"]
	require.NotNil(t, gpt26Fixed1K)
	require.Contains(t, gpt26Fixed1K.Size.Values, "auto")
	require.NotContains(t, caps["gpt-image-2-legacy"].Size.Values, "auto")
	require.NotContains(t, caps["tokenhub-og-26"].Size.Values, "auto")
	require.NotContains(t, caps["og-route-2k-auto"].Size.Values, "auto")
	var og2kRouteCfg dto.ChannelSettings
	require.NoError(t, common.Unmarshal(ogFixed2KAutoRouteSettings, &og2kRouteCfg))
	_, managed2k, routeErr2k := og2kRouteCfg.ResolveImageRoute("og-route-2k-auto", dto.ImageRouteInput{Quality: "high", Size: "auto", Operation: "generate", Outputs: 1})
	require.True(t, managed2k)
	require.Error(t, routeErr2k)
	nonTencentAutoRoute := dto.ChannelSettings{ImageRoutes: map[string][]dto.ImageRoute{
		"gpt-image-2-all": {{UpstreamModel: "gpt-image-2-all", Qualities: []string{"default"}, Sizes: []string{"1024x1024", "auto"}, Operations: []string{"generate"}, MaxOutputs: 1}},
	}}
	upstreamAuto, managedAuto, errAuto := nonTencentAutoRoute.ResolveImageRoute("gpt-image-2-all", dto.ImageRouteInput{Size: "auto", Operation: "generate", Outputs: 1})
	require.NoError(t, errAuto)
	require.True(t, managedAuto)
	require.Equal(t, "gpt-image-2-all", upstreamAuto)
	require.Equal(t, []string{"2K"}, gpt26Fixed2K.Size.Tiers)
	require.Zero(t, gpt26Fixed2K.Size.MinPixels)
	require.Zero(t, gpt26Fixed2K.Size.MaxPixels)
	require.Equal(t, "2048x2048", gpt26Fixed2K.Size.Default)
	require.Equal(t, []string{"high"}, gpt26Fixed2K.Quality.Values)
	require.Equal(t, []string{"png", "jpeg", "svg"}, gpt26Fixed2K.OutputFormat.Values)
	require.NotContains(t, gpt26Fixed2K.Controls, "frame_count")
	require.NotContains(t, gpt26Fixed2K.Controls, "frame_duration_ms")
	require.Contains(t, gpt26Fixed2K.Controls, "complexity")

	expectedPresets := dto.MidjourneyV82SizePresets()
	mj := caps["midjourney-v8.2"]
	require.NotNil(t, mj)
	require.Len(t, expectedPresets, 30)
	require.Contains(t, expectedPresets, dto.ImageSizePreset{Tier: "1k", Ratio: "4:5", Size: "960x1200", Width: 960, Height: 1200})
	require.Contains(t, expectedPresets, dto.ImageSizePreset{Tier: "2k", Ratio: "4:5", Size: "1968x2464", Width: 1968, Height: 2464})
	require.Contains(t, expectedPresets, dto.ImageSizePreset{Tier: "1k", Ratio: "5:4", Size: "1200x960", Width: 1200, Height: 960})
	require.Contains(t, expectedPresets, dto.ImageSizePreset{Tier: "2k", Ratio: "5:4", Size: "2464x1968", Width: 2464, Height: 1968})
	require.Contains(t, expectedPresets, dto.ImageSizePreset{Tier: "1k", Ratio: "9:21", Size: "720x1680", Width: 720, Height: 1680})
	require.Contains(t, expectedPresets, dto.ImageSizePreset{Tier: "2k", Ratio: "9:21", Size: "1440x3376", Width: 1440, Height: 3376})
	require.Contains(t, expectedPresets, dto.ImageSizePreset{Tier: "2k", Ratio: "21:9", Size: "3376x1440", Width: 3376, Height: 1440})
	require.Contains(t, expectedPresets, dto.ImageSizePreset{Tier: "1k", Ratio: "8:1", Size: "3072x384", Width: 3072, Height: 384})
	for _, preset := range mj.Size.Presets {
		if preset.Tier == "2k" {
			require.NotContains(t, []string{"4:1", "1:4", "8:1", "1:8"}, preset.Ratio)
		}
	}
	require.Equal(t, 1, mj.References.MaxImages)
	require.Equal(t, 4, mj.MaxOutputs)
	require.Equal(t, 4, mj.FixedOutputs)
	require.Equal(t, []int{4, 8, 12}, mj.GenerationOutputs)
	require.Equal(t, "size", mj.Size.Parameter)
	require.Equal(t, "1024x1024", mj.Size.Default)
	require.NotContains(t, mj.Size.Values, "auto")
	require.False(t, mj.Size.AllowCustom)
	require.Equal(t, []string{"1K", "2K"}, mj.Size.Tiers)
	require.Zero(t, mj.Size.MinPixels)
	require.Zero(t, mj.Size.MaxPixels)
	require.Equal(t, expectedPresets, mj.Size.Presets)
	for _, preset := range expectedPresets {
		require.Contains(t, mj.Size.Values, preset.Size)
		if preset.Tier == "1k" {
			require.Contains(t, mj.Size.Values, preset.Ratio)
		}
	}

	mjRoute := caps["mj-route-ratios"]
	require.NotNil(t, mjRoute)
	require.Len(t, mjRoute.Size.Presets, 2)
	require.Equal(t, []string{"1K"}, mjRoute.Size.Tiers)
	require.Zero(t, mjRoute.Size.MinPixels)
	require.Zero(t, mjRoute.Size.MaxPixels)
	for _, preset := range mjRoute.Size.Presets {
		require.Equal(t, "1k", preset.Tier)
	}
	require.Equal(t, "1024x1024", mjRoute.Size.Default)
	require.Contains(t, mjRoute.Size.Values, "1024x1024")
	require.Contains(t, mjRoute.Size.Values, "1456x816")
	require.Contains(t, mjRoute.Size.Values, "1:1")
	require.Contains(t, mjRoute.Size.Values, "16:9")
	require.NotContains(t, mjRoute.Size.Values, "2048x2048")
	require.NotContains(t, mjRoute.Size.Values, "2944x1648")

	mjLegacy2K := caps["mj-legacy-2k-route"]
	require.NotNil(t, mjLegacy2K)
	require.Equal(t, []dto.ImageSizePreset{{Tier: "2k", Ratio: "21:9", Size: "3376x1440", Width: 3376, Height: 1440}}, mjLegacy2K.Size.Presets)
	require.Equal(t, "3376x1440", mjLegacy2K.Size.Default)
	require.Equal(t, []string{"3376x1440"}, mjLegacy2K.Size.Values)
	require.NotContains(t, mjLegacy2K.Size.Values, "3360x1440")
	var legacyRouteCfg dto.ChannelSettings
	require.NoError(t, common.Unmarshal(mjLegacy2KRouteSettings, &legacyRouteCfg))
	for _, candidateSize := range []string{"3360x1440", "3376x1440"} {
		upstream, managed, routeErr := legacyRouteCfg.ResolveImageRoute("mj-legacy-2k-route", dto.ImageRouteInput{Size: candidateSize, Operation: "generate", Outputs: 4})
		require.NoError(t, routeErr, "size=%s", candidateSize)
		require.True(t, managed)
		require.Equal(t, "vod/MJ/v8.2", upstream)
	}

	var routeCfg dto.ChannelSettings
	require.NoError(t, common.Unmarshal(mjRouteSettings, &routeCfg))
	for _, candidateSize := range []string{"1456x816", "16:9"} {
		upstream, managed, routeErr := routeCfg.ResolveImageRoute("mj-route-ratios", dto.ImageRouteInput{Quality: "", Size: candidateSize, Operation: "generate", Outputs: 4})
		require.NoError(t, routeErr)
		require.True(t, managed)
		require.Equal(t, "vod/MJ/v8.2", upstream)
	}
	// Prompt-level --hd or disallowed --ar cannot bypass 1K-only / restricted image_routes.
	_, managed, routeErr := routeCfg.ResolveImageRoute("mj-route-ratios", dto.ImageRouteInput{Quality: "", Size: "1024x1024", Prompt: "cube --hd", Operation: "generate", Outputs: 4})
	require.True(t, managed)
	require.Error(t, routeErr)
	_, managed, routeErr = routeCfg.ResolveImageRoute("mj-route-ratios", dto.ImageRouteInput{Quality: "", Size: "1024x1024", Prompt: "cube --ar 21:9", Operation: "generate", Outputs: 4})
	require.True(t, managed)
	require.Error(t, routeErr)
}

func TestNativeImageCatalogCapabilityForMappedSeedreamRoutes(t *testing.T) {
	direct := nativeImageCatalogCapabilityForRoute(constant.ChannelTypeVolcEngine, "dola-seedream-5-0-pro-260628", "dola-seedream-5-0-pro-260628")
	require.NotNil(t, direct)

	domestic := nativeImageCatalogCapabilityForRoute(constant.ChannelTypeVolcEngine, "dola-seedream-5-0-pro-260628", "doubao-seedream-5-0-pro-260628")
	require.Equal(t, direct, domestic)

	endpoint := nativeImageCatalogCapabilityForRoute(constant.ChannelTypeVolcEngine, "dola-seedream-5-0-pro-260628", "ep-20261210-pro")
	require.Equal(t, direct, endpoint)

	crossFamily := nativeImageCatalogCapabilityForRoute(constant.ChannelTypeVolcEngine, "dola-seedream-5-0-flash-260915", "doubao-seedream-5-5-261028")
	require.Nil(t, crossFamily)

	unknownUpstream := nativeImageCatalogCapabilityForRoute(constant.ChannelTypeVolcEngine, "dola-seedream-5-0-pro-260628", "doubao-chat")
	require.Nil(t, unknownUpstream)
}

func TestNativeImageCatalogCapabilityForVODGG40(t *testing.T) {
	cap := nativeImageCatalogCapabilityForRoute(constant.ChannelTypeTencent, constant.NanoBanana3Model, "vod/GG/4.0")
	require.NotNil(t, cap)
	require.Equal(t, 14, cap.References.MaxImages)
	require.False(t, cap.References.MaskSupported)
	require.Equal(t, 1, cap.MaxOutputs)
	require.Equal(t, "1024x1024", cap.Size.Default)
	require.False(t, cap.Size.AllowCustom)
	require.Len(t, cap.Size.Presets, 56)
	require.Equal(t, []string{"1K", "2K", "4K", "8K"}, cap.Size.Tiers)
	require.True(t, cap.TransparentBackground.Supported)
	require.NotNil(t, cap.Background)
	require.Equal(t, []string{"auto", "transparent", "opaque"}, cap.Background.Values)
	require.Equal(t, []string{"png", "jpeg", "svg"}, cap.OutputFormat.Values)
	require.True(t, cap.ResponseFormat.Supported)
	require.Equal(t, "url", cap.ResponseFormat.Value)
	require.Nil(t, cap.DirectDelivery)
	arCtrl, ok := cap.Controls["aspect_ratio"]
	require.True(t, ok)
	require.Equal(t, "string", arCtrl.Type)
	require.Equal(t, "auto", arCtrl.Default)
	require.Len(t, arCtrl.Enum, 15)
	require.Contains(t, arCtrl.Enum, "8:1")
	ctrl, ok := cap.Controls["thinking_level"]
	require.True(t, ok)
	require.Equal(t, "string", ctrl.Type)
	require.Equal(t, []any{"minimal", "medium", "high"}, ctrl.Enum)
	require.Equal(t, "medium", ctrl.Default)
	// thinking_level and task are model-scoped in /v1/media/tasks and rejected for non-nano models.
	_, _, _, err := DecodeMediaTaskRequest([]byte(`{"media_type":"image","model":"gpt-image-2","operation":"generate","input":{"prompt":"cat"},"options":{"thinking_level":"high"}}`))
	require.Error(t, err)
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"media_type":"image","model":"gpt-image-2","operation":"generate","input":{"prompt":"cat"},"options":{"task":"svg_layering"}}`))
	require.Error(t, err)
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"media_type":"image","model":"nano-banana-3","operation":"generate","input":{"prompt":"cat"},"options":{"thinking_level":"high","task":"svg_layering"}}`))
	require.NoError(t, err)
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"media_type":"image","model":"dashscope-image-sample","operation":"generate","input":{"prompt":"cat"},"options":{"prompt_extend":true,"prompt_extend_mode":"agent","enable_thinking":false,"negative_prompt":"blurry","force_rgba":true}}`))
	require.NoError(t, err)
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"media_type":"image","model":"dashscope-image-sample","operation":"edit","input":{"prompt":"change coat","references":[{"kind":"image","role":"reference","url":"https://example.com/in.png"}]},"options":{"consistent_edit":true}}`))
	require.NoError(t, err)
}

func TestAliAsyncImageCatalogCapability(t *testing.T) {
	capCfg := aliAsyncImageCatalogCapability()
	require.Equal(t, 10, capCfg.References.MaxImages)
	require.False(t, capCfg.References.MaskSupported)
	require.Equal(t, 6, capCfg.MaxOutputs)
	require.True(t, capCfg.TransparentBackground.Supported)
	require.False(t, capCfg.TransparentBackground.Default)
	require.Equal(t, []string{"1K", "2K"}, capCfg.Size.Tiers)
	require.True(t, capCfg.Size.AllowCustom)
	require.Equal(t, int64(512*512), capCfg.Size.MinPixels)
	require.Equal(t, int64(2048*2048), capCfg.Size.MaxPixels)
	require.Len(t, capCfg.Size.Presets, 22)
	require.Equal(t, false, capCfg.Controls["prompt_extend"].Default)
	require.Equal(t, map[string]any{"prompt_extend": true}, capCfg.Controls["prompt_extend_mode"].VisibleWhen)
	require.Equal(t, map[string]any{"prompt_extend": true}, capCfg.Controls["enable_thinking"].VisibleWhen)
	require.Equal(t, false, capCfg.Controls["enable_thinking"].Default)
	require.Equal(t, false, capCfg.Controls["consistent_edit"].Default)
	require.Equal(t, 500, capCfg.Controls["negative_prompt"].MaxChars)
}
