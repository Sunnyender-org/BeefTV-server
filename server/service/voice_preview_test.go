package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestVoicePreviewCatalogAllowlistAndURLs(t *testing.T) {
	t.Run("seed-audio-1.0 advertises 8 preview URLs and omits auto", func(t *testing.T) {
		cap := ManagedAudioCapability(constant.ChannelTypeTencent, "seed-audio-1.0")
		require.NotNil(t, cap)
		voiceCtrl := cap.Controls["voice"]
		require.Len(t, voiceCtrl.Enum, 9)
		require.Len(t, voiceCtrl.PreviewURLs, 8)
		require.NotContains(t, voiceCtrl.PreviewURLs, "auto")
		require.Equal(t,
			"https://beeftv.cn/v1/audio/voice-previews/seed-audio/zh_female_cancan_uranus_bigtts.mp3",
			voiceCtrl.PreviewURLs["zh_female_cancan_uranus_bigtts"],
		)
	})

	t.Run("minimax-speech advertises all 14 preview URLs", func(t *testing.T) {
		cap := ManagedAudioCapability(constant.ChannelTypeTencent, "minimax-speech-2.8-hd")
		require.NotNil(t, cap)
		voiceCtrl := cap.Controls["voice"]
		require.Len(t, voiceCtrl.Enum, 14)
		require.Len(t, voiceCtrl.PreviewURLs, 14)
		require.Equal(t,
			"https://beeftv.cn/v1/audio/voice-previews/minimax-speech/male-qn-qingse.mp3",
			voiceCtrl.PreviewURLs["male-qn-qingse"],
		)
	})

	t.Run("qwen3-tts-beeftv shares one source of truth and advertises 9 preview URLs omitting auto", func(t *testing.T) {
		require.Len(t, SelfHostedQwen3TTSSpeakers, len(qwen3TTSVoiceOptions))
		for i, opt := range qwen3TTSVoiceOptions {
			require.Equal(t, opt.Value, SelfHostedQwen3TTSSpeakers[i])
		}
		cap := ManagedAudioCapability(constant.ChannelTypeOpenAI, SelfHostedQwen3TTSModel)
		require.NotNil(t, cap)
		voiceCtrl := cap.Controls["voice"]
		require.Len(t, voiceCtrl.Enum, 10)
		require.Len(t, voiceCtrl.PreviewURLs, 9)
		require.NotContains(t, voiceCtrl.PreviewURLs, "auto")
		require.Equal(t,
			"https://beeftv.cn/v1/audio/voice-previews/qwen3-tts/ryan.mp3",
			voiceCtrl.PreviewURLs["ryan"],
		)
	})

	t.Run("rejects auto, unknown voices, missing suffix, and path traversal", func(t *testing.T) {
		for _, tc := range [][2]string{
			{"seed-audio", "auto.mp3"},
			{"seed-audio", "unknown.mp3"},
			{"seed-audio", "../minimax-speech/male-qn-qingse.mp3"},
			{"unknown", "vivian.mp3"},
			{"qwen3-tts", "vivian"},
		} {
			_, err := SignVoicePreviewURL(context.Background(), tc[0], tc[1])
			require.ErrorIs(t, err, ErrVoicePreviewNotFound, "pair=%v", tc)
		}
	})

	t.Run("COSObjectStore.SignStaticReadURL signs allowlisted key without lease and rejects arbitrary or non-canonical keys", func(t *testing.T) {
		store, _, _ := setupCOSObjectFixture(t)
		t.Cleanup(SetCOSObjectStoreForTest(store))
		prevOverride := voicePreviewSignOverride
		voicePreviewSignOverride = nil
		t.Cleanup(func() { voicePreviewSignOverride = prevOverride })

		got, err := SignVoicePreviewURL(context.Background(), "seed-audio", "zh_male_dayi_uranus_bigtts.mp3")
		require.NoError(t, err)
		require.Contains(t, got, "static/voice-previews/v1/seed-audio/zh_male_dayi_uranus_bigtts.mp3")

		var leaseCount int64
		require.NoError(t, model.DB.Model(&model.COSObjectLease{}).Count(&leaseCount).Error)
		require.Zero(t, leaseCount, "static voice preview signing must never insert transient COSObjectLease rows")

		for _, badKey := range []string{
			"transient/video/job/clip.mp3",
			"static/voice-previews/v1/seed-audio/auto.mp3",
			"static/voice-previews/v1/seed-audio/../qwen3-tts/ryan.mp3",
			"static/voice-previews/v1/QWEN3-TTS/ryan.mp3",
			"static/voice-previews/v1/qwen3-tts/ ryan.mp3",
		} {
			_, err := store.SignStaticReadURL(context.Background(), badKey, voicePreviewSignTTL)
			require.Error(t, err, "badKey=%s", badKey)
		}
	})

	t.Run("ResolveVoicePreviewAPIBase enforces canonical beeftv.cn, safe loopback, and env override", func(t *testing.T) {
		require.Equal(t, "http://127.0.0.1:18300/v1", ResolveVoicePreviewAPIBase("127.0.0.1:18300"))
		require.Equal(t, "http://localhost:3000/v1", ResolveVoicePreviewAPIBase("localhost:3000"))
		require.Equal(t, "http://[::1]/v1", ResolveVoicePreviewAPIBase("::1"))
		require.Equal(t, "http://[::1]:18300/v1", ResolveVoicePreviewAPIBase("[::1]:18300"))
		require.Equal(t, "https://beeftv.cn/v1", ResolveVoicePreviewAPIBase("beeftv.cn"))
		require.Equal(t, "https://beeftv.cn/v1", ResolveVoicePreviewAPIBase("beeftv.app"))
		require.Equal(t, "https://beeftv.cn/v1", ResolveVoicePreviewAPIBase("beeftv.xyz"))
		require.Equal(t, "https://beeftv.cn/v1", ResolveVoicePreviewAPIBase(""))
		t.Setenv("VOICE_PREVIEW_BASE_URL", "https://cdn-api.beeftv.cn/v1/")
		require.Equal(t, "https://cdn-api.beeftv.cn/v1", ResolveVoicePreviewAPIBase("beeftv.cn"))
	})
}
