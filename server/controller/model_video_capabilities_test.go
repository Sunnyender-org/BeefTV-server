package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestKlingCapabilityUsesConfiguredLimitsAndOpaqueModelID(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling)
	spec.ID = "future-video-model"
	spec.Images.Max = 0
	spec.Resolutions = []string{"1080p", "720p"}
	spec.Seconds.Min, spec.Seconds.Max = 5, 10
	entry := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilities(&entry, spec)
	require.NotNil(t, entry.VideoCapabilities)
	require.Len(t, entry.VideoCapabilitiesVersion, 64)
	require.Contains(t, entry.SupportedEndpointTypes, constant.EndpointTypeOpenAIVideo)
	require.Equal(t, []string{"text_to_video"}, entry.VideoCapabilities["operations"])
	require.Equal(t, "1080p", entry.VideoCapabilities["defaultResolution"])
	require.Equal(t, 0, entry.VideoCapabilities["references"].(map[string]any)["maxImages"])
	require.Equal(t, 10, entry.VideoCapabilities["duration"].(map[string]any)["max"])
	version := entry.VideoCapabilitiesVersion
	spec.Images.Max = 1
	projectVideoModelCapabilities(&entry, spec)
	require.Equal(t, []string{"text_to_video", "image_to_video"}, entry.VideoCapabilities["operations"])
	require.NotEqual(t, version, entry.VideoCapabilitiesVersion)
	spec.Images.Max = 9
	spec.Seconds.Min, spec.Seconds.Max, spec.Seconds.Default = 1, 30, 1
	spec.Resolutions = []string{"480p", "720p"}
	projectVideoModelCapabilities(&entry, spec)
	require.Equal(t, 1, entry.VideoCapabilities["references"].(map[string]any)["maxImages"])
	require.Equal(t, map[string]any{"selection": "range", "min": 3, "max": 15, "step": 1, "default": 3}, entry.VideoCapabilities["duration"])
	require.Equal(t, []string{"720p"}, entry.VideoCapabilities["resolutions"])
	spec.Images.Min = 1
	projectVideoModelCapabilities(&entry, spec)
	require.Equal(t, []string{"image_to_video"}, entry.VideoCapabilities["operations"])
	require.Equal(t, "image_to_video", entry.VideoCapabilities["defaultOperation"])
}

func TestSeedanceTaskConstraintsAreDeclaredByCatalogNotModelName(t *testing.T) {
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID = "opaque-video-model"
	spec.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	entry := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilities(&entry, spec)
	require.Equal(t, true, entry.VideoCapabilities["taskTypeConstraints"])
	require.Equal(t, map[string]any{"supported": false, "default": false}, entry.VideoCapabilities["draft"])
	require.Equal(t, map[string]any{"supported": true, "default": false}, entry.VideoCapabilities["returnLastFrame"])
	require.Contains(t, entry.SupportedEndpointTypes, constant.EndpointTypeOpenAIVideo)
	version := entry.VideoCapabilitiesVersion
	spec.TaskTypes = nil
	projectVideoModelCapabilities(&entry, spec)
	require.Equal(t, false, entry.VideoCapabilities["taskTypeConstraints"])
	require.NotEqual(t, version, entry.VideoCapabilitiesVersion)

	spec.ID = "seedance-2.5"
	spec.Pricing.Mode = "tokens"
	spec.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	spec.Resolutions = []string{"480p", "720p"}
	spec.WebSearch = true
	projectVideoModelCapabilities(&entry, spec)
	require.Equal(t, map[string]any{"supported": true, "default": false}, entry.VideoCapabilities["draft"])
	require.Equal(t, map[string]any{"supported": true, "default": false}, entry.VideoCapabilities["webSearch"])
	require.Contains(t, entry.VideoCapabilities["operations"], "draft_to_final")
}

func TestVideoModelCapabilitiesFollowCatalogAndGroup(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID, s.Label, s.SourceGroup = "test-seedance", "Test", "seedance"
	s.Audios.Max = 0
	s.Videos.Max = 0
	s.Resolutions = []string{"720p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 20, Input: 12}}}
	save := func() {
		b, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateVideoCatalog(string(b)))
	}
	save()
	e := dto.OpenAIModels{Id: s.ID}
	applyVideoModelCapabilities(&e, "seedance")
	require.NotEmpty(t, e.VideoCapabilitiesVersion)
	refs := e.VideoCapabilities["references"].(map[string]any)
	require.Equal(t, 0, refs["promptMaxChars"], "catalog must not invent a prompt ceiling absent from submit validation")
	require.Equal(t, 0, refs["maxVideos"])
	require.Equal(t, 0, refs["maxAudios"])
	version := e.VideoCapabilitiesVersion
	s.Pricing.Rates["720p"] = ratio_setting.VideoRate{Output: 30, Input: 18}
	save()
	applyVideoModelCapabilities(&e, "seedance")
	require.Equal(t, version, e.VideoCapabilitiesVersion, "price-only changes do not change capabilities")
	s.Images.Max = 3
	save()
	applyVideoModelCapabilities(&e, "seedance")
	require.NotEqual(t, version, e.VideoCapabilitiesVersion)
	s.Seconds.Auto = true
	s.Seconds.Default = -1
	save()
	applyVideoModelCapabilities(&e, "seedance")
	duration := e.VideoCapabilities["duration"].(map[string]any)
	require.Equal(t, "enum", duration["selection"])
	require.Equal(t, -1, duration["default"])
	require.Contains(t, duration["values"], -1)
	require.Contains(t, duration["values"], s.Seconds.Min)
	require.Contains(t, duration["values"], s.Seconds.Max)
	applyVideoModelCapabilities(&e, "global")
	require.Nil(t, e.VideoCapabilities)
	require.Empty(t, e.VideoCapabilitiesVersion, "another account must not inherit capabilities")
}

func TestSeedancePromptLimitIsUnspecifiedAcrossVariants(t *testing.T) {
	for _, id := range []string{
		"seedance-2.0", "seedance-2.0-fast", "seedance-2.0-mini", "seedance-2.5",
		"seedance-2.0-portrait", "seedance-2.5-portrait",
		"doubao-seedance-2-0-260128", "dreamina-seedance-2-0-fast-260128",
	} {
		t.Run(id, func(t *testing.T) {
			spec := ratio_setting.VideoTemplate("seedance")
			spec.ID = id
			entry := dto.OpenAIModels{Id: id}
			projectVideoModelCapabilities(&entry, spec)
			refs := entry.VideoCapabilities["references"].(map[string]any)
			require.Equal(t, 0, refs["promptMaxChars"])
			raw, err := common.Marshal(entry.VideoCapabilities)
			require.NoError(t, err)
			require.Contains(t, string(raw), `"promptMaxChars":0`, "zero must be explicit so clients can replace a cached ceiling")
		})
	}
}

func TestPortraitQuoteUsesConfiguredMarketPriceAndClearsOnMissingModel(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID, s.Label = "seedance-2.5-portrait", "Seedance 2.5 真人素材版"
	s.Resolutions = []string{"720p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 105, Input: 63}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	entry := dto.OpenAIModels{Id: s.ID}
	applyVideoModelCapabilities(&entry, "seedance")
	require.Equal(t, s.Label, entry.DisplayName)
	require.Equal(t, "CNY", entry.VideoPricing["currency"])
	require.Equal(t, s.Pricing.Rates, entry.VideoPricing["rates"])
	applyVideoModelCapabilities(&entry, "global")
	require.Nil(t, entry.VideoPricing)
}

func TestUnifiedSeedanceQuotePreservesConfiguredPrices(t *testing.T) {
	for _, id := range []string{"seedance-2.0", "seedance-2.5", "seedance-2.0-portrait", "seedance-2.5-portrait"} {
		s := ratio_setting.VideoTemplate("seedance")
		s.ID, s.Label = id, "Seedance"
		s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{
			"4k":    {Output: 26, Input: 16},
			"1080p": {Output: 51, Input: 31},
			"720p":  {Output: 46, Input: 28},
			"480p":  {Output: 46, Input: 28},
		}}
		entry := dto.OpenAIModels{Id: id}
		projectVideoModelCapabilities(&entry, s)
		require.Equal(t, id, entry.Id)
		require.Equal(t, s.Pricing.Rates, entry.VideoPricing["rates"])
		require.Equal(t, []string{
			"480p：无视频输入 ¥46，含视频输入 ¥28 / 百万视频 Token",
			"720p：无视频输入 ¥46，含视频输入 ¥28 / 百万视频 Token",
			"1080p：无视频输入 ¥51，含视频输入 ¥31 / 百万视频 Token",
			"4k：无视频输入 ¥26，含视频输入 ¥16 / 百万视频 Token",
		}, entry.VideoPricing["display_lines"])
	}
}

func TestEnterpriseVideoCapabilitiesUseActivePricebookWithoutLegacyGroups(t *testing.T) {
	oldCatalog, oldBook, oldGroups := ratio_setting.VideoCatalogJSON(), ratio_setting.EnterpriseCNYPricebookJSON(), ratio_setting.EnterpriseModelGroupsJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(oldGroups))
	})
	s := ratio_setting.VideoTemplate("seedance")
	s.ID, s.Label, s.SourceGroup = "enterprise-seedance-test", "Test", "seedance"
	s.Resolutions = []string{"720p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 20, Input: 12}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	raw, err = common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{s.ID: {VideoPricing: &s.Pricing}})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(raw)))
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups("{}"))
	entry := dto.OpenAIModels{Id: s.ID}
	applyEnterpriseVideoModelCapabilities(&entry)
	require.NotEmpty(t, entry.VideoCapabilitiesVersion)
	require.NotNil(t, entry.VideoCapabilities)
	entry.Id = "not-in-enterprise-book"
	applyEnterpriseVideoModelCapabilities(&entry)
	require.Nil(t, entry.VideoCapabilities)
	require.Empty(t, entry.VideoCapabilitiesVersion)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook("{}"))
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{"enterprise-seedance-test":"seedance"}`))
	entry.Id = s.ID
	applyEnterpriseVideoModelCapabilities(&entry)
	require.NotEmpty(t, entry.VideoCapabilitiesVersion)
}

// The H3 mute capability follows the route the group actually uses: Tencent
// VOD turns audio off on request, fal cannot, and a mixed pool stays
// conservative.
func TestH3AudioCapabilityFollowsRoute(t *testing.T) {
	db := setupVideoLifecycleControllerDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}))
	priorityHigh, priorityLow := int64(50), int64(0)
	seed := func(channelType int, priority int64) {
		t.Helper()
		id := 20 + channelType
		require.NoError(t, db.Create(&model.Channel{Id: id, Type: channelType, Key: "synthetic", Status: 1}).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "minimax-h3", ChannelId: id, Enabled: true, Priority: &priority, Weight: 1}).Error)
	}
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.ID = "minimax-h3"
	capability := func() any {
		entry := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilitiesForGroup(&entry, spec, "企业")
		require.NotNil(t, entry.VideoCapabilities)
		return entry.VideoCapabilities["generateAudio"].(map[string]any)["supported"]
	}
	require.Equal(t, false, capability(), "no route resolved yet")

	seed(constant.ChannelTypeTencent, priorityHigh)
	require.Equal(t, true, capability(), "Tencent-only route can mute")

	seed(constant.ChannelTypeFal, priorityLow)
	require.Equal(t, true, capability(), "a lower priority fal channel never serves first")

	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 20+constant.ChannelTypeFal).Update("priority", priorityHigh).Error)
	require.Equal(t, false, capability(), "a tied fal channel makes the pool mixed")

	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 20+constant.ChannelTypeFal).Update("enabled", false).Error)
	require.Equal(t, true, capability(), "disabled channels leave the pool")
}

func TestWanRatiosFollowRoute(t *testing.T) {
	oldBook, oldGroups := ratio_setting.EnterpriseCNYPricebookJSON(), ratio_setting.EnterpriseModelGroupsJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(oldGroups))
	})

	ratiosFor := func(group string) []string {
		entry := dto.OpenAIModels{Id: ratio_setting.Wan3VideoModel}
		applyVideoModelCapabilities(&entry, group)
		require.NotNil(t, entry.VideoCapabilities)
		return entry.VideoCapabilities["ratios"].([]string)
	}
	enterpriseRatios := func() []string {
		entry := dto.OpenAIModels{Id: ratio_setting.Wan3VideoModel}
		applyEnterpriseVideoModelCapabilities(&entry)
		require.NotNil(t, entry.VideoCapabilities)
		return entry.VideoCapabilities["ratios"].([]string)
	}

	prevDB := model.DB
	model.DB = nil
	require.Equal(t, ratio_setting.Wan3Ratios(), ratiosFor("企业"), "nil DB keeps standalone Ali defaults")
	model.DB = prevDB

	db := setupVideoLifecycleControllerDB(t)
	require.Equal(t, ratio_setting.Wan3VODRatios(), ratiosFor("企业"), "ability query error stays conservative")

	require.NoError(t, db.AutoMigrate(&model.Ability{}))
	require.Equal(t, ratio_setting.Wan3VODRatios(), ratiosFor(""), "empty group stays conservative")
	require.Equal(t, ratio_setting.Wan3VODRatios(), ratiosFor("auto"), "virtual auto group stays conservative")
	require.Equal(t, ratio_setting.Wan3Ratios(), ratiosFor("企业"), "unconfigured DB keeps standalone Ali defaults")

	fixed := 0.1
	rawBook, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		ratio_setting.Wan3VideoModel: {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &fixed}},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(rawBook)))

	priorityHigh, priorityLow := int64(50), int64(0)
	seed := func(group string, idOffset, channelType int, priority int64) {
		t.Helper()
		id := idOffset + channelType
		require.NoError(t, db.Create(&model.Channel{Id: id, Type: channelType, Key: "synthetic", Status: 1}).Error)
		require.NoError(t, db.Create(&model.Ability{Group: group, Model: ratio_setting.Wan3VideoModel, ChannelId: id, Enabled: true, Priority: &priority, Weight: 1}).Error)
	}

	seed("企业", 100, constant.ChannelTypeTencent, priorityHigh)
	require.Equal(t, ratio_setting.Wan3VODRatios(), ratiosFor("企业"), "Tencent VOD route omits unsupported 21:9")
	require.Equal(t, ratio_setting.Wan3VODRatios(), enterpriseRatios(), "enterprise CNY route omits unsupported 21:9")
	require.NotContains(t, enterpriseRatios(), "21:9")

	seed("企业", 100, constant.ChannelTypeAli, priorityLow)
	require.Equal(t, ratio_setting.Wan3VODRatios(), ratiosFor("企业"), "lower-priority Ali channel does not widen top Tencent VOD route")

	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 100+constant.ChannelTypeAli).Update("priority", priorityHigh).Error)
	require.Equal(t, ratio_setting.Wan3VODRatios(), ratiosFor("企业"), "tied mixed pool stays conservative")
	require.Equal(t, ratio_setting.Wan3VODRatios(), enterpriseRatios(), "enterprise tied mixed pool stays conservative")

	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 100+constant.ChannelTypeTencent).Update("enabled", false).Error)
	require.Equal(t, ratio_setting.Wan3Ratios(), ratiosFor("企业"), "Ali-only route advertises 21:9")
	require.Equal(t, ratio_setting.Wan3Ratios(), enterpriseRatios(), "enterprise Ali-only route advertises 21:9")

	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook("{}"))
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{"wan3.0-video":"wan-legacy"}`))
	seed("wan-legacy", 200, constant.ChannelTypeTencent, priorityHigh)
	require.Equal(t, ratio_setting.Wan3VODRatios(), enterpriseRatios(), "legacy enterprise source group follows Tencent VOD route")
}

func TestSeedanceDirectDeliveryCapabilityFollowsExclusiveOfficialRoute(t *testing.T) {
	db := setupVideoLifecycleControllerDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}))

	specFor := func(modelID string) ratio_setting.VideoModelSpec {
		spec := ratio_setting.VideoTemplate("seedance")
		spec.ID = modelID
		return spec
	}
	hasDirect := func(modelID, group string) bool {
		entry := dto.OpenAIModels{Id: modelID}
		projectVideoModelCapabilitiesForGroup(&entry, specFor(modelID), group)
		require.NotNil(t, entry.VideoCapabilities)
		raw, ok := entry.VideoCapabilities["directDelivery"].(map[string]any)
		return ok && raw["supported"] == true
	}

	high, low := int64(50), int64(10)
	seed := func(id int, chType, status int, baseURL, group, modelName string, enabled bool, priority int64) {
		t.Helper()
		b := baseURL
		require.NoError(t, db.Create(&model.Channel{Id: id, Type: chType, Key: "k", Status: status, BaseURL: &b}).Error)
		require.NoError(t, db.Create(&model.Ability{Group: group, Model: modelName, ChannelId: id, Enabled: enabled, Priority: &priority, Weight: 1}).Error)
	}

	// Empty DB / empty group / auto group all stay false.
	require.False(t, hasDirect("seedance-2.0-fast", "企业"))
	require.False(t, hasDirect("seedance-2.0-fast", ""))
	require.False(t, hasDirect("seedance-2.0-fast", "auto"))

	// Official BytePlus top route enables directDelivery for fast & mini, but NEVER for seedance-2.0 or seedance-2.5.
	seed(101, constant.ChannelTypeDoubaoVideo, common.ChannelStatusEnabled, "https://ark.ap-southeast.bytepluses.com/api/v3", "企业", "seedance-2.0-fast", true, high)
	seed(102, constant.ChannelTypeDoubaoVideo, common.ChannelStatusEnabled, "https://ark.cn-beijing.volces.com/api/v3", "企业", "seedance-2.0-mini", true, high)
	seed(103, constant.ChannelTypeDoubaoVideo, common.ChannelStatusEnabled, "https://ark.ap-southeast.bytepluses.com/api/v3", "企业", "seedance-2.0", true, high)
	seed(104, constant.ChannelTypeDoubaoVideo, common.ChannelStatusEnabled, "https://ark.ap-southeast.bytepluses.com/api/v3", "企业", "seedance-2.5", true, high)

	require.True(t, hasDirect("seedance-2.0-fast", "企业"))
	require.True(t, hasDirect("seedance-2.0-mini", "企业"))
	require.False(t, hasDirect("seedance-2.0", "企业"))
	require.False(t, hasDirect("seedance-2.5", "企业"))

	// Lower-priority non-official fallback does not invalidate an exclusive top official tier.
	seed(105, constant.ChannelTypeTencent, common.ChannelStatusEnabled, "https://vod.tencentcloudapi.com", "企业", "seedance-2.0-fast", true, low)
	require.True(t, hasDirect("seedance-2.0-fast", "企业"))

	// Tying a non-official channel at the top tier disables directDelivery.
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ? AND model = ?", 105, "seedance-2.0-fast").Update("priority", high).Error)
	require.False(t, hasDirect("seedance-2.0-fast", "企业"))

	// Disabling the tied non-official channel restores directDelivery.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 105).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.True(t, hasDirect("seedance-2.0-fast", "企业"))

	// Third-party proxy DoubaoVideo channel at top tier disables directDelivery.
	seed(106, constant.ChannelTypeDoubaoVideo, common.ChannelStatusEnabled, "https://proxy.example/v1", "企业", "seedance-2.0-mini", true, high)
	require.False(t, hasDirect("seedance-2.0-mini", "企业"))

	// Disabling the only official channel leaves no active top route -> false.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 101).Update("status", common.ChannelStatusAutoDisabled).Error)
	require.False(t, hasDirect("seedance-2.0-fast", "企业"))
}

func TestSeedance25FlashCapabilitiesAndVODDiscovery(t *testing.T) {
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })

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
	// Even when Unsupported omits "draft", SupportsDraft480p must exclude flash variants.
	spec.Unsupported = []string{"seed", "camera_fixed", "frames"}
	require.False(t, spec.SupportsDraft480p())
	spec.Unsupported = []string{"seed", "camera_fixed", "frames", "draft"}
	rawCatalog, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{"seedance-2.5-flash": spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(rawCatalog)))

	// Capabilities expose DisplayName, VideoPricing, audio_to_video, no draft, no draft_to_final,
	// and unified flash reference-video pixel bounds.
	entry := dto.OpenAIModels{Id: "seedance-2.5-flash"}
	projectVideoModelCapabilitiesForGroup(&entry, spec, "企业")
	require.Equal(t, "Seedance 2.5 Flash", entry.DisplayName)
	require.NotNil(t, entry.VideoPricing)
	require.Equal(t, map[string]any{"supported": false, "default": false}, entry.VideoCapabilities["draft"])
	refs := entry.VideoCapabilities["references"].(map[string]any)
	require.Equal(t, int64(407696), refs["minVideoPixels"])
	require.Equal(t, int64(8847360), refs["maxVideoPixels"])
	ops := entry.VideoCapabilities["operations"].([]string)
	require.Contains(t, ops, "audio_to_video")
	require.Contains(t, ops, "extend")
	require.Contains(t, ops, "inpaint")
	require.NotContains(t, ops, "draft_to_final")

	// /api/video-models discovers seedance-2.5-flash ONLY on an enterprise Tencent vod| channel
	// with a valid mapping; unmapped, non-vod TokenHub, and non-enterprise group rows are excluded.
	db := setupVideoLifecycleControllerDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}))
	prio := int64(50)
	baseURL := "https://vod.tencentcloudapi.com"
	unmapped := `{}`
	require.NoError(t, db.Create(&model.Channel{Id: 201, Type: constant.ChannelTypeTencent, Key: "vod|1|a|b", Status: common.ChannelStatusEnabled, Group: "企业", BaseURL: &baseURL, ModelMapping: &unmapped}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "seedance-2.5-flash", ChannelId: 201, Enabled: true, Priority: &prio, Weight: 1}).Error)
	rows, err := availableVideoModels("企业", nil, false)
	require.NoError(t, err)
	require.Empty(t, rows, "unmapped Tencent channel must not expose token Seedance model")

	mapped := `{"seedance-2.5-flash":"vod/wand-vega-video/1.5-flash"}`
	// Non-vod TokenHub key with mapping must still be rejected.
	require.NoError(t, db.Create(&model.Channel{Id: 202, Type: constant.ChannelTypeTencent, Key: "sk-tokenhub-key", Status: common.ChannelStatusEnabled, Group: "企业", BaseURL: &baseURL, ModelMapping: &mapped}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "seedance-2.5-flash", ChannelId: 202, Enabled: true, Priority: &prio, Weight: 1}).Error)
	rows, err = availableVideoModels("企业", nil, false)
	require.NoError(t, err)
	require.Empty(t, rows, "non-vod Tencent channel must not expose token Seedance model")

	// Non-enterprise group with vod| key and mapping must NOT expose WAND route.
	require.NoError(t, db.Create(&model.Channel{Id: 203, Type: constant.ChannelTypeTencent, Key: "vod|1|a|b", Status: common.ChannelStatusEnabled, Group: "default", BaseURL: &baseURL, ModelMapping: &mapped}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "seedance-2.5-flash", ChannelId: 203, Enabled: true, Priority: &prio, Weight: 1}).Error)
	rows, err = availableVideoModels("default", nil, false)
	require.NoError(t, err)
	require.Empty(t, rows, "non-enterprise group must not expose WAND Seedance route")

	// Enterprise vod| channel with valid mapping exposes seedance-2.5-flash.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 201).Update("model_mapping", mapped).Error)
	rows, err = availableVideoModels("企业", nil, false)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "seedance-2.5-flash", rows[0].ID)
}

func TestSeedance20FastAndMiniProjectEditOperations(t *testing.T) {
	oldCatalog, oldBook := ratio_setting.VideoCatalogJSON(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
	})
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"seedance-2.0-fast":{"video_pricing":{"mode":"tokens","rates":{"480p":{"output":30,"reference_video":18},"720p":{"output":30,"reference_video":18}}}},
		"seedance-2.0-mini":{"video_pricing":{"mode":"tokens","rates":{"480p":{"output":20,"reference_video":12},"720p":{"output":20,"reference_video":12}}}}
	}`))
	for _, id := range []string{"seedance-2.0-fast", "seedance-2.0-mini"} {
		entry := dto.OpenAIModels{Id: id}
		applyEnterpriseVideoModelCapabilities(&entry)
		require.NotNil(t, entry.VideoCapabilities, id)
		require.Equal(t, true, entry.VideoCapabilities["taskTypeConstraints"], id)
		ops := entry.VideoCapabilities["operations"].([]string)
		require.Contains(t, ops, "inpaint", id)
		require.Contains(t, ops, "replace_element", id)
		require.Contains(t, ops, "style_transfer", id)
		require.Contains(t, ops, "extend", id)
		require.Equal(t, false, entry.VideoCapabilities["frameRatioAdaptive"], id)
	}
}

func TestAllVideoFamiliesDeclareExplicitFrameRatioAdaptive(t *testing.T) {
	db := setupVideoLifecycleControllerDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}))

	oldCatalog, oldBook := ratio_setting.VideoCatalogJSON(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
	})

	cases := []struct {
		name               string
		buildSpec          func() ratio_setting.VideoModelSpec
		group              string
		wantFrameAdaptive  bool
		wantTaskConstraint any
	}{
		{
			name: "tokenhub_kling",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling)
				s.ID = "kling-video-v3"
				return s
			},
			wantFrameAdaptive:  true,
			wantTaskConstraint: false,
		},
		{
			name: "tokenhub_previs",
			buildSpec: func() ratio_setting.VideoModelSpec {
				return ratio_setting.WandVegaPrevisTemplate(ratio_setting.WandVegaPrevisProModel)
			},
			wantFrameAdaptive:  false,
			wantTaskConstraint: nil,
		},
		{
			name: "fal_h3",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
				s.ID = ratio_setting.FalH3BaseModel
				return s
			},
			group:              "企业",
			wantFrameAdaptive:  true,
			wantTaskConstraint: nil,
		},
		{
			name: "fal_h3_style_vhs",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
				s.ID = "minimax-h3-max-style-vhs"
				s.Images.Max = 1
				s.Videos = ratio_setting.VideoReferenceLimits{}
				s.Audios = ratio_setting.VideoReferenceLimits{}
				s.Ratios = []string{"16:9", "9:16", "1:1", "21:9", "4:3", "3:4"}
				s.Pricing = ratio_setting.VideoPricing{Mode: "seconds", Rates: map[string]ratio_setting.VideoRate{"768p": {Output: 0.8}}}
				return s
			},
			group:              "企业",
			wantFrameAdaptive:  true,
			wantTaskConstraint: nil,
		},
		{
			name: "sandai_magi2",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
				s.ID = "magi-2"
				return s
			},
			group:              "企业",
			wantFrameAdaptive:  false,
			wantTaskConstraint: nil,
		},
		{
			name: "higgsfield_magi2",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate(ratio_setting.PayloadHiggsfieldMagi2)
				s.ID = "magi-2-hf"
				return s
			},
			group:              "企业",
			wantFrameAdaptive:  false,
			wantTaskConstraint: nil,
		},
		{
			name: "kling_45_preview",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
				s.ID = ratio_setting.KlingV45PreviewModel
				return s
			},
			group:              "企业",
			wantFrameAdaptive:  true,
			wantTaskConstraint: nil,
		},
		{
			name: "kling_40",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
				s.ID = ratio_setting.KlingV4Model
				return s
			},
			group:              "企业",
			wantFrameAdaptive:  false,
			wantTaskConstraint: nil,
		},
		{
			name: "kling_40_flash",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
				s.ID = ratio_setting.KlingV4FlashModel
				return s
			},
			group:              "企业",
			wantFrameAdaptive:  false,
			wantTaskConstraint: nil,
		},
		{
			name: "seedance_20_explicit_i2v_ratio",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate("seedance")
				s.ID = "seedance-2.0-fast"
				s.TaskTypes = []string{"auto", "reference", "edit", "extend"}
				s.FrameRatioAdaptive = false
				return s
			},
			group:              "企业",
			wantFrameAdaptive:  false,
			wantTaskConstraint: true,
		},
		{
			name: "seedance_25_adaptive_i2v_ratio",
			buildSpec: func() ratio_setting.VideoModelSpec {
				s := ratio_setting.VideoTemplate("seedance")
				s.ID = "seedance-2.5"
				s.TaskTypes = []string{"auto", "reference", "edit", "extend"}
				s.FrameRatioAdaptive = true
				return s
			},
			group:              "企业",
			wantFrameAdaptive:  true,
			wantTaskConstraint: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := tc.buildSpec()
			entry := dto.OpenAIModels{Id: spec.ID}
			projectVideoModelCapabilitiesForGroup(&entry, spec, tc.group)
			require.NotNil(t, entry.VideoCapabilities)
			gotFrame, ok := entry.VideoCapabilities["frameRatioAdaptive"]
			require.True(t, ok, "frameRatioAdaptive must always be explicitly emitted")
			require.Equal(t, tc.wantFrameAdaptive, gotFrame)
			if tc.wantTaskConstraint == nil {
				_, exists := entry.VideoCapabilities["taskTypeConstraints"]
				require.False(t, exists)
			} else {
				require.Equal(t, tc.wantTaskConstraint, entry.VideoCapabilities["taskTypeConstraints"])
			}
		})
	}

	// Wan 3.0 & HappyWan families emit explicit frameRatioAdaptive: false.
	for _, wanCase := range []struct {
		id                 string
		wantTaskConstraint bool
	}{
		{id: ratio_setting.Wan3VideoModel, wantTaskConstraint: false},
		{id: ratio_setting.Wan3VideoPrimeModel, wantTaskConstraint: false},
		{id: ratio_setting.HappyWanVideoModel, wantTaskConstraint: true},
		{id: ratio_setting.HappyWanVideoPrimeModel, wantTaskConstraint: true},
	} {
		t.Run(wanCase.id, func(t *testing.T) {
			entry := dto.OpenAIModels{Id: wanCase.id}
			require.True(t, projectWanVideoCapabilities(&entry, "企业"))
			require.NotNil(t, entry.VideoCapabilities)
			gotFrame, ok := entry.VideoCapabilities["frameRatioAdaptive"]
			require.True(t, ok)
			require.Equal(t, false, gotFrame)
			require.Equal(t, wanCase.wantTaskConstraint, entry.VideoCapabilities["taskTypeConstraints"])
		})
	}
}
