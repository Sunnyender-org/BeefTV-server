package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
	"time"
)

func TestManagedMediaCatalogUsesMappedRoutesAndAdmissionFlags(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old; conn.Close() })
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	for i, row := range []struct {
		name, group, upstream string
		kind, status          int
		cooldown              int64
	}{
		{"opaque-speech", "member", "minimax-speech-2.8-hd", constant.ChannelTypeTencent, 1, 0},
		{"opaque-music", "member", "vod/Mureka/song_9", constant.ChannelTypeTencent, 1, 0},
		{ratio_setting.TopazWonder, "member", ratio_setting.TopazWonder, constant.ChannelTypeFal, 1, 0},
		{"other-project", "other", "minimax-music-v3.0", constant.ChannelTypeTencent, 1, 0},
		{"cooling", "member", "minimax-music-v3.0", constant.ChannelTypeTencent, 1, time.Now().Add(time.Hour).Unix()},
		{"disabled", "member", "minimax-music-v3.0", constant.ChannelTypeTencent, 2, 0},
	} {
		mapping, err := common.Marshal(map[string]string{row.name: row.upstream})
		require.NoError(t, err)
		value := string(mapping)
		require.NoError(t, db.Create(&model.Channel{Id: i + 1, Type: row.kind, Status: row.status, Models: row.name, Group: row.group, ModelMapping: &value, CooldownUntil: row.cooldown}).Error)
		require.NoError(t, db.Create(&model.Ability{Model: row.name, Group: row.group, ChannelId: i + 1, Enabled: true}).Error)
	}
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("MANAGED_UPSCALE_TASKS_ENABLED", "true")
	t.Setenv("MANAGED_AUDIO_TASKS_ENABLED", "true")
	caps, err := ResolveMediaCatalogCapabilities([]string{"member"})
	require.NoError(t, err)
	require.Len(t, caps, 3)
	require.Equal(t, []string{"synthesize"}, caps["opaque-speech"]["audio"].Operations)
	require.Equal(t, []string{"lyrics"}, caps["opaque-music"]["audio"].Options)
	require.Contains(t, caps[ratio_setting.TopazWonder]["upscale"].Options, "enhancement_strength")
	wonder := caps[ratio_setting.TopazWonder]["upscale"]
	require.Equal(t, "generative", wonder.Mode)
	require.Equal(t, []string{"png", "jpeg"}, wonder.OutputFormats)
	require.Equal(t, []any{"low", "medium", "high"}, wonder.Controls["enhancement_strength"].Enum)
	require.Equal(t, 4.0, *wonder.Controls["upscale_factor"].Max)
	require.Equal(t, []string{"mp3"}, caps["opaque-speech"]["audio"].OutputFormats)
	require.Equal(t, "male-qn-qingse", caps["opaque-speech"]["audio"].Controls["voice"].Default)
	require.GreaterOrEqual(t, len(caps["opaque-speech"]["audio"].Controls["voice"].Enum), 14)
	require.Equal(t, "青涩青年", caps["opaque-speech"]["audio"].Controls["voice"].Labels["male-qn-qingse"])
	require.Equal(t, "开心", caps["opaque-speech"]["audio"].Controls["emotion"].Labels["happy"])
	require.True(t, caps["opaque-music"]["audio"].Controls["lyrics"].Required)

	seed10 := ManagedAudioCapability(constant.ChannelTypeTencent, "seed-audio-1.0")
	require.NotNil(t, seed10)
	require.Equal(t, "auto", seed10.Controls["voice"].Default)
	require.Equal(t, "自动（全能参考）", seed10.Controls["voice"].Labels["auto"])
	require.Equal(t, "灿灿女声", seed10.Controls["voice"].Labels["zh_female_cancan_uranus_bigtts"])

	mureka := ManagedAudioCapability(constant.ChannelTypeTencent, "mureka-music-v9.5")
	require.NotNil(t, mureka)
	require.Equal(t, map[string]any{"reference_kind": "audio"}, mureka.Controls["lyrics"].RequiredWhen)
	require.Equal(t, map[string]any{"is_instrumental": false}, mureka.Controls["gender"].VisibleWhen)
	require.Equal(t, map[string]any{"is_instrumental": false}, mureka.Controls["styles"].VisibleWhen)

	transSpec, ok := ratio_setting.SeedAudioForModel(ratio_setting.SeedAudio15VideoTranslation)
	require.True(t, ok)
	transCap := ManagedSeedAudioCapability(transSpec)
	require.Equal(t, "OGG Opus", transCap.Controls["output_format"].Labels["ogg_opus"])
	require.Equal(t, "中", transCap.Controls["dialogue_enhancement"].Labels["medium"])
	require.Equal(t, "简体中文 (zh)", transCap.Controls["target_language"].Labels["zh"])
	require.Len(t, transCap.Controls["target_language"].Labels, len(ratio_setting.SeedAudioTranslationLanguages))
	t.Setenv("MANAGED_AUDIO_TASKS_ENABLED", "false")
	caps, err = ResolveMediaCatalogCapabilities([]string{"member"})
	require.NoError(t, err)
	require.Len(t, caps, 1)
	t.Setenv("MANAGED_UPSCALE_TASKS_ENABLED", "false")
	caps, err = ResolveMediaCatalogCapabilities([]string{"member"})
	require.NoError(t, err)
	require.Empty(t, caps)
}
