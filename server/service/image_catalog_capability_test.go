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
		{8, constant.ChannelTypeTencent, 1, "midjourney-v8.2", "member", `{"midjourney-v8.2":"vod/MJ/v8.2"}`, `{}`, 0},
		{9, constant.ChannelTypeTencent, 1, "midjourney-v8.2", "member", `{"midjourney-v8.2":"vod/MJ/v8.2"}`, `{}`, 0},
		{10, constant.ChannelTypeTencent, 1, "mj-route-ratios", "member", `{}`, string(mjRouteSettings), 0},
	} {
		mapping, setting := row.mapping, row.setting
		require.NoError(t, db.Create(&model.Channel{Id: row.id, Type: row.typ, Status: row.status, Models: row.name, Group: row.group, ModelMapping: &mapping, Setting: &setting, CooldownUntil: row.cooldown}).Error)
		require.NoError(t, db.Create(&model.Ability{Model: row.name, Group: row.group, ChannelId: row.id, Enabled: true}).Error)
	}
	caps, err := ResolveImageCatalogCapabilities([]string{"member"})
	require.NoError(t, err)
	require.Len(t, caps, 6)
	require.Equal(t, []string{"1K", "1.5K", "2K"}, caps["dola-seedream-5-5-261028"].Size.Values)
	require.Equal(t, 1, caps["dola-seedream-5-5-261028"].MaxOutputs)
	require.Equal(t, 10, caps["dola-seedream-5-5-261028"].References.MaxImages)
	require.True(t, caps["dola-seedream-5-5-261028"].TransparentBackground.Supported)
	require.False(t, caps["dola-seedream-5-5-261028"].SequentialGeneration.Supported)
	require.NotNil(t, caps["dola-seedream-5-5-261028"].DirectDelivery)
	require.True(t, caps["dola-seedream-5-5-261028"].DirectDelivery.Supported)
	require.Nil(t, caps["audit-opaque-20261029"].DirectDelivery)
	require.Nil(t, caps["unseen-supplier-id"].DirectDelivery)
	require.Nil(t, caps["gpt-image-2.6-sunburst"].DirectDelivery)
	require.Nil(t, caps["midjourney-v8.2"].DirectDelivery)
	require.Nil(t, caps["mj-route-ratios"].DirectDelivery)
	require.Equal(t, 3, caps["audit-opaque-20261029"].References.MaxImages)
	require.Equal(t, "1024x1024", caps["audit-opaque-20261029"].Size.Default)
	require.Equal(t, 0, caps["unseen-supplier-id"].References.MaxImages)
	require.Zero(t, caps["unseen-supplier-id"].References.MaxImageBytes)
	require.Equal(t, "1400x1400", caps["unseen-supplier-id"].Size.Default)
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, caps["gpt-image-2.6-sunburst"].Quality.Values)
	require.Equal(t, "medium", caps["gpt-image-2.6-sunburst"].Quality.Default)

	expectedPresets := dto.MidjourneyV82SizePresets()
	mj := caps["midjourney-v8.2"]
	require.NotNil(t, mj)
	require.Equal(t, 1, mj.References.MaxImages)
	require.Equal(t, 4, mj.MaxOutputs)
	require.Equal(t, 4, mj.FixedOutputs)
	require.Equal(t, []int{4, 8, 12}, mj.GenerationOutputs)
	require.Equal(t, "size", mj.Size.Parameter)
	require.Equal(t, "1024x1024", mj.Size.Default)
	require.False(t, mj.Size.AllowCustom)
	require.Equal(t, expectedPresets, mj.Size.Presets)
	for _, preset := range expectedPresets {
		require.Contains(t, mj.Size.Values, preset.Size)
		require.Contains(t, mj.Size.Values, preset.Ratio)
	}

	mjRoute := caps["mj-route-ratios"]
	require.NotNil(t, mjRoute)
	require.Len(t, mjRoute.Size.Presets, 2)
	require.Equal(t, "1024x1024", mjRoute.Size.Default)
	require.Contains(t, mjRoute.Size.Values, "1024x1024")
	require.Contains(t, mjRoute.Size.Values, "1456x816")
	require.Contains(t, mjRoute.Size.Values, "1:1")
	require.Contains(t, mjRoute.Size.Values, "16:9")

	var routeCfg dto.ChannelSettings
	require.NoError(t, common.Unmarshal(mjRouteSettings, &routeCfg))
	for _, candidateSize := range []string{"1456x816", "16:9"} {
		upstream, managed, routeErr := routeCfg.ResolveImageRoute("mj-route-ratios", dto.ImageRouteInput{Quality: "", Size: candidateSize, Operation: "generate", Outputs: 4})
		require.NoError(t, routeErr)
		require.True(t, managed)
		require.Equal(t, "vod/MJ/v8.2", upstream)
	}
}
